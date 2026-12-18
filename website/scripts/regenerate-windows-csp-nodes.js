module.exports = {


  friendlyName: 'Regenerate Windows CSP nodes',


  description: 'Scrape Microsoft\'s published CSP reference and save every node\'s LocURI, format, access type, and allowed values to pkg/profilegenerator/schema/windows-csp-nodes.json.',


  extendedDescription:
`The configuration profile generator has an embedded schema for .mobileconfig payloads and DDM
declarations, but until now nothing for Windows CSP -- it was given a documentation URL and asked to
recall node paths from memory.  It recalled them wrong: the wrong area segment (System/AllowClipboardHistory
for Experience/AllowClipboardHistory), a truncated prefix (./DeviceLock/DevicePasswordEnabled), and
inverted booleans on nodes where 0 means enabled.

Microsoft publishes the format, access type, default, allowed values and dependencies for every node on
the per-area Policy CSP pages, so this walks all of them and writes the result out as data.  The scrape
is the only way in: the markdown behind those pages lives in MicrosoftDocs/windows-docs-pr, which is private.

Every other CSP (WiFi, Firewall, BitLocker, VPNv2, ...) is read from its "DDF file" page instead of its
reference page.  About a third of those reference pages predate the generated format and are prose that
names a node by its leaf alone, while the DDF page embeds the device description framework XML that the
node tree is defined by, so paths come out exact for all of them.

Because it parses rendered HTML, it fails loudly rather than quietly: if a page's markup changes shape,
the sanity check at the end refuses to overwrite the committed file.  Re-run it when Windows ships a new
policy surface, and read the diff before committing.`,


  inputs: {

    dry: {
      type: 'boolean',
      defaultsTo: false,
      description: 'Parse and report, but do not write the output file.'
    },

  },


  fn: async function ({dry}) {

    let path = require('path');
    let fs = require('fs');
    let os = require('os');
    let crypto = require('crypto');
    let childProcess = require('child_process');
    let LEARN_BASE_URL = 'https://learn.microsoft.com/en-us/windows/client-management/mdm';

    // Windows' own ADMX templates, the only place the <data> elements of its ADMX-backed policies are defined.
    // Microsoft publishes a new package with each feature update, on a page titled "Administrative Templates
    // (.admx) for Windows 11 <version>"; to move to one, update both values.
    let WINDOWS_ADMX_PACKAGE = {
      url: 'https://download.microsoft.com/download/9159cafd-e6a0-4053-bb43-289376d5f1a7/Administrative%20Templates%20(.admx)%20for%20Windows%2011%20Sep%202026%20Update.msi',
      sha256: 'fc12f24bb87f0d27d4c5a50a3dc1fef59df2bed25ef364ea97afe63a38b6b66c',
    };

    // Where Microsoft's DDF names the wrong ADMX policy for a node, the policy it should have named.  A DDF
    // reference has no registry key to catch this with, as the Policy CSP pages' mapping tables do.
    let ADMX_POLICIES_MICROSOFT_MISNAMES = {
      // Named RDVDenyWriteAccess_Name, removable drives' write access, rather than the encryption methods it sets.
      './Device/Vendor/MSFT/BitLocker/EncryptionMethodByDriveType': 'EncryptionMethodWithXts_Name',
    };

    // Where Microsoft's .adml gives an element another's label, the right one: the generator reads a label as
    // what its element is for.  App-V's file and registry exclusions have each other's.
    let ADMX_ELEMENT_LABELS_MICROSOFT_SWAPPED = {
      './Device/Vendor/MSFT/Policy/Config/AppVirtualization/AllowRoamingFileExclusions': {'Integration_Roaming_File_Exclusions_Prompt': 'Roaming File Exclusions'},
      './Device/Vendor/MSFT/Policy/Config/AppVirtualization/AllowRoamingRegistryExclusions': {'Integration_Roaming_Registry_Exclusions_Prompt': 'Roaming Registry Exclusions'},
    };

    // Policies whose checkboxes the generator fills in unchecked rather than as the Group Policy editor starts them.
    // Each box here removes an app, and the editor starts seven checked, so filling those in would remove apps the
    // request never named.
    let ADMX_POLICIES_WITH_CHECKBOXES_TO_LEAVE_UNCHECKED = [
      './Device/Vendor/MSFT/Policy/Config/ApplicationManagement/RemoveDefaultMicrosoftStorePackages',
    ];

    // What a range node's special value does, where Microsoft's page shows only the range.  Read as a number in
    // range, 0 on MaxInactivityTimeDeviceLock looks like "lock immediately" when it turns the inactivity lock off.
    let RANGE_VALUES_MICROSOFT_LEAVES_UNEXPLAINED = {
      './Device/Vendor/MSFT/Policy/Config/DeviceLock/MaxInactivityTimeDeviceLock': {'0': 'no timeout, never locks'},
    };

    // Every node the profile generator's own test cases depend on, plus one from each shape of DDF page
    // (TenantLockdown's has no MgmtTree wrapper, WiFi's has dynamic nodes in both scopes), plus three retired
    // Policy nodes, plus ADMX-backed policies with and without <data> elements.  These are the assertions that
    // were failing before this file existed, so if the parser stops finding any of them it has regressed in
    // exactly the way that matters, whatever the total node count says.
    let NODES_THAT_MUST_PARSE = {
      './Device/Vendor/MSFT/Policy/Config/DeviceLock/DevicePasswordEnabled': {format: 'int'},
      './Device/Vendor/MSFT/Policy/Config/DeviceLock/MinDevicePasswordLength': {format: 'int'},
      './Device/Vendor/MSFT/Policy/Config/DeviceLock/MaxDevicePasswordFailedAttempts': {format: 'int'},
      './Device/Vendor/MSFT/Policy/Config/Storage/RemovableDiskDenyWriteAccess': {format: 'int'},
      './Device/Vendor/MSFT/Policy/Config/Experience/AllowClipboardHistory': {format: 'int'},
      './Device/Vendor/MSFT/Policy/Config/System/AllowTelemetry': {format: 'int'},
      './Device/Vendor/MSFT/Policy/Config/ApplicationManagement/AllowAppStoreAutoUpdate': {format: 'int'},
      './Device/Vendor/MSFT/Policy/Config/WindowsAI/DisableAIDataAnalysis': {format: 'int'},
      './Device/Vendor/MSFT/Policy/Config/LocalPoliciesSecurityOptions/InteractiveLogon_MessageTextForUsersAttemptingToLogOn': {format: 'chr'},
      './Vendor/MSFT/Firewall/MdmStore/DomainProfile/EnableFirewall': {format: 'bool'},
      './Vendor/MSFT/Firewall/MdmStore/DomainProfile/AllowLocalPolicyMerge': {format: 'bool'},
      './Device/Vendor/MSFT/WiFi/Profile/{SSID}/WlanXml': {format: 'chr'},
      './User/Vendor/MSFT/WiFi/Profile/{SSID}/WlanXml': {format: 'chr'},
      './Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption': {format: 'int'},
      './Device/Vendor/MSFT/VPNv2/{ProfileName}/ProfileXML': {format: 'chr'},
      './Vendor/MSFT/TenantLockdown/RequireNetworkInOOBE': {format: 'bool'},
      './Device/Vendor/MSFT/Defender/Configuration/HideExclusionsFromLocalUsers': {format: 'int'},
      './Device/Vendor/MSFT/Defender/Configuration/EnableFileHashComputation': {format: 'int'},
      './Vendor/MSFT/Firewall/MdmStore/DomainProfile/DefaultInboundAction': {format: 'int'},
      './Vendor/MSFT/Firewall/MdmStore/PublicProfile/AllowLocalIpsecPolicyMerge': {format: 'bool'},
      './Device/Vendor/MSFT/PassportForWork/Biometrics/FacialFeaturesUseEnhancedAntiSpoofing': {format: 'bool'},
      './Device/Vendor/MSFT/Policy/Config/ApplicationManagement/AllowStore': {format: 'int', deprecated: true},
      './User/Vendor/MSFT/Policy/Config/WindowsAI/TurnOffWindowsCopilot': {format: 'int', deprecated: true},
      './Device/Vendor/MSFT/Policy/Config/DataUsage/SetCost3G': {format: 'chr', deprecated: true},
      './User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut': {format: 'chr', admxDataIds: ['ScreenSaverTimeOutFreqSpin']},
      './Device/Vendor/MSFT/Policy/Config/ADMX_AuditSettings/IncludeCmdLine': {format: 'chr', admxDataIds: []},
      './Device/Vendor/MSFT/BitLocker/EncryptionMethodByDriveType': {format: 'chr', admxDataIds: ['EncryptionMethodWithXtsOsDropDown_Name', 'EncryptionMethodWithXtsFdvDropDown_Name', 'EncryptionMethodWithXtsRdvDropDown_Name'], admxDefaults: {'EncryptionMethodWithXtsOsDropDown_Name': '6', 'EncryptionMethodWithXtsRdvDropDown_Name': '3'}},
      './Device/Vendor/MSFT/Policy/Config/ADMX_W32Time/W32TIME_POLICY_CONFIGURE_NTPCLIENT': {format: 'chr', admxDefaults: {'W32TIME_NtpServer': 'time.windows.com,0x9', 'W32TIME_Type': 'NT5DS', 'W32TIME_SpecialPollInterval': '1024'}},
      './Device/Vendor/MSFT/Policy/Config/ApplicationManagement/RemoveDefaultMicrosoftStorePackages': {format: 'chr', admxDefaults: {BingNews: 'false'}},
    };

    // A scrape that half-works is worse than one that fails, because it writes a file that looks fine and
    // is missing a third of the surface.  Sized off the current published set (269 Policy areas, ~3,200
    // Policy nodes; 77 other CSPs, ~2,500 nodes) with enough headroom that Microsoft adding or retiring
    // policies does not trip it.
    let MINIMUM_PLAUSIBLE_AREA_COUNT = 200;
    let MINIMUM_PLAUSIBLE_NODE_COUNT = 2500;
    let MINIMUM_PLAUSIBLE_OTHER_CSP_COUNT = 60;
    let MINIMUM_PLAUSIBLE_OTHER_CSP_NODE_COUNT = 1800;
    // ~2,090 nodes are ADMX-backed, and Windows' templates define ~2,050 of them.
    let MINIMUM_PLAUSIBLE_ADMX_BACKED_NODE_COUNT = 1800;
    let MINIMUM_PLAUSIBLE_ADMX_ELEMENTS_NODE_COUNT = 1800;

    let tableOfContents = await getTableOfContents(LEARN_BASE_URL);
    let areaSlugs = getPolicyAreaSlugs(tableOfContents);
    let ddfSlugsByCspSlug = getDdfSlugsByCspSlug(tableOfContents);
    sails.log(`Found ${areaSlugs.length} Policy CSP area pages and ${Object.keys(ddfSlugsByCspSlug).length} other CSPs.`);

    // Microsoft's CDN throttles a sustained burst rather than a fast one: at eight concurrent it starts
    // erroring a third of the way into a 269-page run, and even at four the last twenty areas fail.  So
    // the first pass goes wide and a second pass picks up whatever it dropped, one at a time with long
    // waits.  A dropped page is indistinguishable from an area with no nodes once parsed, which is why
    // this has to be reliable here rather than checked downstream.
    let nodes = [];
    let otherCspNodes = [];
    let cspsWithoutNodeReference = [];
    let CONCURRENCY = 4;

    let fetchArea = async (areaSlug)=>{
      let pageHtml = await fetchFromLearn(`${LEARN_BASE_URL}/policy-csp-${areaSlug}`);
      if(!pageHtml) {
        return false;
      }
      nodes = nodes.concat(parseAreaPage(pageHtml));
      return true;
    };

    let fetchDdfPage = async (ddfSlug)=>{
      let pageHtml = await fetchFromLearn(`${LEARN_BASE_URL}/${ddfSlug}`);
      if(!pageHtml) {
        return false;
      }
      let parsed = parseDdfPage(pageHtml);
      if(parsed.deprecatedInFavorOf !== undefined) {
        // DeviceLock, Storage and VPN: each superseded wholesale (by Policy and VPNv2), and each with nodes
        // named exactly like the live ones that replaced them, so listing them would hand the generator a
        // second, dead DevicePasswordEnabled to choose.
        cspsWithoutNodeReference.push({page: ddfSlug, reason: `deprecated -- use ${parsed.deprecatedInFavorOf}`});
      } else if(parsed.nodes.length === 0) {
        cspsWithoutNodeReference.push({page: ddfSlug, reason: 'DDF page has no parseable node tree'});
      }
      otherCspNodes = otherCspNodes.concat(parsed.nodes);
      return true;
    };

    let pagesToFetch = _.map(areaSlugs, (areaSlug)=>{ return {label: `policy-csp-${areaSlug}`, fetch: ()=>fetchArea(areaSlug)}; });
    for (let cspSlug of Object.keys(ddfSlugsByCspSlug).sort()) {
      let ddfSlugs = ddfSlugsByCspSlug[cspSlug];
      if(ddfSlugs.length === 0) {
        // Mostly the OMA Client Provisioning CSPs (NAP, PXLOGICAL, w4 APPLICATION, ...), whose pages are
        // prose with no DDF behind them.  Recorded rather than dropped so their absence reads as known.
        cspsWithoutNodeReference.push({page: cspSlug, reason: 'no DDF page published'});
      }
      for (let ddfSlug of ddfSlugs) {
        pagesToFetch.push({label: ddfSlug, fetch: ()=>fetchDdfPage(ddfSlug)});
      }
    }

    let pagesToRetry = [];
    let pagesFetchedSoFar = 0;
    for (let batch of _.chunk(pagesToFetch, CONCURRENCY)) {
      await sails.helpers.flow.simultaneouslyForEach(batch, async (page)=>{
        if(!await page.fetch()) {
          pagesToRetry.push(page);
        }
      });
      pagesFetchedSoFar += batch.length;
      if(pagesFetchedSoFar % 40 < CONCURRENCY || pagesFetchedSoFar === pagesToFetch.length) {
        sails.log(`  ...${pagesFetchedSoFar}/${pagesToFetch.length} pages`);
      }
    }

    let pagesThatFailed = [];
    if(pagesToRetry.length > 0) {
      sails.log(`Retrying ${pagesToRetry.length} page(s) the first pass could not fetch, one at a time...`);
      for (let page of pagesToRetry) {
        let fetched = false;
        for (let attempt = 1; attempt <= 5 && !fetched; attempt++) {
          await sails.helpers.flow.pause(2000 * attempt);
          fetched = await page.fetch();
        }
        if(!fetched) {
          pagesThatFailed.push(page.label);
        }
      }
    }

    // Hard failure, not a warning.  A page that never arrived parses as zero nodes, so letting the run
    // continue writes a file that is quietly missing a chunk of the CSP surface.
    if(pagesThatFailed.length > 0) {
      throw new Error(
        `Refusing to overwrite the committed node file: ${pagesThatFailed.length} page(s) could not be ` +
        `fetched, even after retrying them individually:\n  ${pagesThatFailed.join('\n  ')}\n\n` +
        `If those say 429, this is rate limiting rather than anything wrong with the script -- one full run ` +
        `is ~350 requests, and Microsoft starts refusing for several minutes after a couple of runs ` +
        `back to back.  Wait, then run it again.`
      );
    }

    // Every real node documents a format.  A section with a path but no format is prose that happens to
    // mention a LocURI -- the UserRights page's "General example" heading, for one -- so the format is
    // what separates a policy from a worked example, not the path.
    let nodesWithAPath = _.filter(nodes, (node)=>{ return node.locUri && node.format; });
    let areaNames = _.uniq(_.pluck(nodesWithAPath, 'area'));
    sails.log(`Parsed ${nodesWithAPath.length} Policy CSP nodes across ${areaNames.length} areas.`);

    // A few DDF pages embed the same tree more than once (EnterpriseAPN has one per OS release), and
    // the later copy is the current one.
    let otherCspNodesByLocUri = {};
    for (let node of otherCspNodes) {
      otherCspNodesByLocUri[node.locUri] = node;
    }
    let otherCspNodesWithAPath = _.filter(_.values(otherCspNodesByLocUri), (node)=>{ return node.format; });
    let otherCspNames = _.uniq(_.pluck(otherCspNodesWithAPath, 'csp'));
    sails.log(`Parsed ${otherCspNodesWithAPath.length} nodes across ${otherCspNames.length} other CSPs.`);
    for (let skipped of cspsWithoutNodeReference) {
      sails.log(`  Skipped ${skipped.page}: ${skipped.reason}`);
    }

    let allNodes = nodesWithAPath.concat(otherCspNodesWithAPath);

    // Microsoft's reference names the .admx file and policy behind each ADMX-backed node, but not the <data>
    // elements the policy takes, which only the .admx defines.  Given nothing, the generator wrote ids from
    // memory, and a wrong one is accepted everywhere until the device sees it.  So they are read from Windows'
    // own templates, shaped the way regenerate-windows-admx-templates records a third-party app's.
    let nodesNamingAnAdmxPolicy = _.filter(allNodes, 'admxPolicy');
    let unmatchedAdmxPolicies = [];
    let workDir = fs.mkdtempSync(path.join(os.tmpdir(), 'windows-admx-'));
    try {
      sails.log(`Downloading ${WINDOWS_ADMX_PACKAGE.url}...`);
      let response = await fetch(WINDOWS_ADMX_PACKAGE.url);// eslint-disable-line no-undef
      if(!response.ok) {
        throw new Error(`Downloading Windows' ADMX templates from ${WINDOWS_ADMX_PACKAGE.url} failed with status ${response.status}.`);
      }
      let packageBytes = Buffer.from(await response.arrayBuffer());
      let packageSha256 = crypto.createHash('sha256').update(packageBytes).digest('hex');
      if(packageSha256 !== WINDOWS_ADMX_PACKAGE.sha256) {
        throw new Error(
          `Windows' ADMX template package at ${WINDOWS_ADMX_PACKAGE.url} has sha256 ${packageSha256}, not the pinned ` +
          `${WINDOWS_ADMX_PACKAGE.sha256}.  Microsoft replaced the file behind that URL: check its download page, then ` +
          `update WINDOWS_ADMX_PACKAGE.`
        );
      }
      let packagePath = path.join(workDir, 'package.msi');
      fs.writeFileSync(packagePath, packageBytes);
      try {
        childProcess.execFileSync('msiextract', ['-C', workDir, packagePath], {stdio: 'ignore'});
      } catch (err) {
        throw new Error(
          `Could not extract Windows' ADMX templates with msiextract, which comes with msitools: \`brew install msitools\` ` +
          `on macOS, \`apt-get install msitools\` on Debian or Ubuntu.  Full error: ${err.message}`
        );
      }
      // The package installs to Program Files/Microsoft Group Policy/<release>/PolicyDefinitions.
      let policyDefinitionsEntry = _.find(fs.readdirSync(workDir, {recursive: true}), (entry)=>{ return path.basename(entry) === 'PolicyDefinitions'; });
      if(!policyDefinitionsEntry) {
        throw new Error(`Windows' ADMX template package has no PolicyDefinitions folder, so Microsoft has changed how it is laid out.`);
      }
      let policyDefinitionsDir = path.join(workDir, policyDefinitionsEntry);
      let policyDefinitionsEntries = fs.readdirSync(policyDefinitionsDir);
      let enUsDir = path.join(policyDefinitionsDir, _.find(policyDefinitionsEntries, (entry)=>{ return entry.toLowerCase() === 'en-us'; }) || 'en-US');
      let enUsEntries = fs.existsSync(enUsDir) ? fs.readdirSync(enUsDir) : [];

      // Most of the files are UTF-8, but a few ship as UTF-16LE with a BOM.
      let readTemplateFile = (filePath)=>{
        let bytes = fs.readFileSync(filePath);
        let text = (bytes[0] === 0xFF && bytes[1] === 0xFE) ? bytes.slice(2).toString('utf16le') : bytes.toString('utf8');
        return text.replace(/^\uFEFF/, '').replace(/\r\n/g, '\n');
      };
      let attributesOf = (attributeText)=>{
        let attributes = {};
        let attributeRegExp = /([\w:]+)\s*=\s*"([^"]*)"/g;
        let attributeMatch;
        while ((attributeMatch = attributeRegExp.exec(attributeText || '')) !== null) {
          attributes[attributeMatch[1]] = decodeEntities(attributeMatch[2]);
        }
        return attributes;
      };

      // Without backslashes or spaces: the pages' markdown drops the backslash before a {GUID} segment.
      let comparableRegistryKey = (key)=>{ return String(key).replace(/^\s*(?:HKLM|HKCU|HKEY_LOCAL_MACHINE|HKEY_CURRENT_USER)\\/i, '').replace(/[\\\s]/g, '').toLowerCase(); };

      let elementsByPolicyNameByAdmxFile = {};
      for (let lowercaseAdmxFile of _.uniq(_.map(nodesNamingAnAdmxPolicy, (node)=>{ return node.admxPolicy.file.toLowerCase(); }))) {
        let admxFile = _.find(policyDefinitionsEntries, (entry)=>{ return entry.toLowerCase() === lowercaseAdmxFile; });
        if(!admxFile) {
          continue;
        }
        let admxText = readTemplateFile(path.join(policyDefinitionsDir, admxFile));
        let admlFile = _.find(enUsEntries, (entry)=>{ return entry.toLowerCase() === lowercaseAdmxFile.replace(/\.admx$/, '.adml'); });
        let admlText = admlFile ? readTemplateFile(path.join(enUsDir, admlFile)) : '';

        let strings = {};
        let stringRegExp = /<string\s+id="([^"]+)"\s*>([\s\S]*?)<\/string>/g;
        let match;
        while ((match = stringRegExp.exec(admlText)) !== null) {
          strings[match[1]] = decodeEntities(match[2]).trim();
        }
        // An element's label is the text beside its box in the Group Policy editor -- often the only thing that
        // gives its unit, as in "Seconds:".
        let labelsByPresentationId = {};
        // The control also holds the value the Group Policy editor starts its element at.
        let controlsByPresentationId = {};
        let presentationRegExp = /<presentation\s+id="([^"]+)"\s*>([\s\S]*?)<\/presentation>/g;
        while ((match = presentationRegExp.exec(admlText)) !== null) {
          let labels = {};
          let controls = {};
          let controlRegExp = /<(\w+)\b((?:[^>"]|"[^"]*")*?)(?:\/>|>([\s\S]*?)<\/\1>)/g;
          let control;
          while ((control = controlRegExp.exec(match[2])) !== null) {
            let controlAttributes = attributesOf(control[2]);
            let refId = controlAttributes.refId;
            if(!refId) {
              continue;
            }
            let inner = control[3] || '';
            let label = (inner.match(/<label\b[^>]*>([\s\S]*?)<\/label>/) || [])[1] || inner.replace(/<[^>]+>[\s\S]*?<\/[^>]+>/g, ' ').replace(/<[^>]+>/g, ' ');
            labels[refId] = decodeEntities(label).replace(/\s+/g, ' ').trim();
            controls[refId] = {type: control[1], attributes: controlAttributes, inner};
          }
          labelsByPresentationId[match[1]] = labels;
          controlsByPresentationId[match[1]] = controls;
        }

        let elementsByPolicyName = {};
        let policyRegExp = /<policy\b((?:[^>"]|"[^"]*")*?)(?:\/>|>([\s\S]*?)<\/policy>)/g;
        while ((match = policyRegExp.exec(admxText)) !== null) {
          let policyAttributes = attributesOf(match[1]);
          let presentationId = (String(policyAttributes.presentation || '').match(/^\$\(presentation\.([^)]+)\)$/) || [])[1];
          let labels = labelsByPresentationId[presentationId] || {};
          let controls = controlsByPresentationId[presentationId] || {};
          let registryKeys = _.compact([policyAttributes.key]);
          let elements = [];
          let elementsBody = (String(match[2] || '').match(/<elements>([\s\S]*?)<\/elements>/) || [])[1] || '';
          let elementRegExp = /<(text|decimal|longDecimal|boolean|enum|list|multiText)\b((?:[^>"]|"[^"]*")*?)(?:\/>|>([\s\S]*?)<\/\1>)/g;
          let elementMatch;
          while ((elementMatch = elementRegExp.exec(elementsBody)) !== null) {
            let elementAttributes = attributesOf(elementMatch[2]);
            if(elementAttributes.key) {
              registryKeys.push(elementAttributes.key);
            }
            let element = {
              type: elementMatch[1],
              id: elementAttributes.id,
              label: labels[elementAttributes.id] || undefined,
              required: elementAttributes.required === 'true' || undefined,
            };
            // Written out even when the .admx leaves them to the ADMX schema's defaults of 0 and 9999, since
            // Windows enforces those all the same.
            if(element.type === 'decimal' || element.type === 'longDecimal') {
              element.min = elementAttributes.minValue !== undefined ? Number(elementAttributes.minValue) : 0;
              element.max = elementAttributes.maxValue !== undefined ? Number(elementAttributes.maxValue) : 9999;
            }
            if(element.type === 'text' && elementAttributes.maxLength !== undefined) {
              element.maxLength = Number(elementAttributes.maxLength);
            }
            if(element.type === 'list') {
              element.explicitValue = elementAttributes.explicitValue === 'true' || undefined;
              // The MDM writes whatever names it is sent, so the generator has to send the ones Group Policy
              // would: without a valuePrefix, that is each entry's own value rather than 1, 2, 3.
              element.namedByValue = (!element.explicitValue && elementAttributes.valuePrefix === undefined) || undefined;
              if(elementAttributes.valuePrefix) {
                throw new Error(`${policyAttributes.name} in ${lowercaseAdmxFile} has a list, ${elementAttributes.id}, whose entries are named ${elementAttributes.valuePrefix}1, ${elementAttributes.valuePrefix}2, and so on, which the generator's prompt has no way to show.  Teach the scraper and the prompt that naming before regenerating.`);
              }
            }
            if(element.type === 'enum') {
              element.items = [];
              let itemRegExp = /<item\b((?:[^>"]|"[^"]*")*?)>([\s\S]*?)<\/item>/g;
              let itemMatch;
              // A choice's <valueList> holds more registry writes, as <item>s of their own that are not choices.
              let itemsBody = (elementMatch[3] || '').replace(/<valueList\b[\s\S]*?<\/valueList>/g, ' ');
              while ((itemMatch = itemRegExp.exec(itemsBody)) !== null) {
                let valueBody = (itemMatch[2].match(/<value>([\s\S]*?)<\/value>/) || [])[1] || '';
                let value = (valueBody.match(/<(?:decimal|longDecimal)\s+value="([^"]*)"/) || [])[1];
                if(value === undefined) {
                  value = decodeEntities((valueBody.match(/<string>([\s\S]*?)<\/string>/) || [])[1] || '');
                }
                let displayName = attributesOf(itemMatch[1]).displayName;
                let labelReference = (String(displayName || '').match(/^\$\(string\.([^)]+)\)$/) || [])[1];
                element.items.push({value, label: labelReference ? strings[labelReference] : displayName});
              }
            }
            // An enabled policy without a <data> element for each of its elements fails on the device, so the
            // generator fills in any the request leaves out with the value the Group Policy editor starts it at.
            // Defaults when the .adml says nothing come from the ADMX schema: an unchecked box, a number of 1, and
            // empty text or list unless the element is required.  A required text and a drop-down without a
            // defaultItem have none, so the request has to give them.
            let elementControl = controls[elementAttributes.id] || {attributes: {}, inner: ''};
            if(element.type === 'boolean') {
              element.defaultValue = elementControl.attributes.defaultChecked === 'true' ? 'true' : 'false';
            } else if(element.type === 'decimal' || element.type === 'longDecimal') {
              let defaultNumber = elementControl.attributes.defaultValue !== undefined ? Number(elementControl.attributes.defaultValue) : 1;
              element.defaultValue = defaultNumber >= element.min && defaultNumber <= element.max ? String(defaultNumber) : undefined;
            } else if(element.type === 'enum') {
              let defaultItem = elementControl.attributes.defaultItem !== undefined ? element.items[Number(elementControl.attributes.defaultItem)] : undefined;
              element.defaultValue = defaultItem ? defaultItem.value : undefined;
            } else if(element.type === 'text') {
              // A textBox gives its default as <defaultValue>, a comboBox as <default>.
              let defaultText = (elementControl.inner.match(/<(defaultValue|default)>([\s\S]*?)<\/\1>/) || [])[2];
              element.defaultValue = defaultText !== undefined ? decodeEntities(defaultText) : (element.required ? undefined : '');
            } else {
              element.defaultValue = element.required ? undefined : '';
            }
            elements.push(_.omit(element, _.isUndefined));
          }
          elementsByPolicyName[policyAttributes.name] = {elements, registryKeys};
        }
        elementsByPolicyNameByAdmxFile[lowercaseAdmxFile] = elementsByPolicyName;
      }

      for (let node of nodesNamingAnAdmxPolicy) {
        let elementsByPolicyName = elementsByPolicyNameByAdmxFile[node.admxPolicy.file.toLowerCase()];
        if(!elementsByPolicyName) {
          unmatchedAdmxPolicies.push(`${node.locUri} -- ${node.admxPolicy.file} is not in the package`);
          continue;
        }
        let wantedPolicyName = ADMX_POLICIES_MICROSOFT_MISNAMES[node.locUri] || node.admxPolicy.name;
        let policyName = _.find(Object.keys(elementsByPolicyName), (name)=>{ return name.toLowerCase() === wantedPolicyName.toLowerCase(); });
        if(policyName === undefined) {
          unmatchedAdmxPolicies.push(`${node.locUri} -- ${node.admxPolicy.file} has no policy named ${wantedPolicyName}`);
          continue;
        }
        // Microsoft's mapping tables are copied between policies by hand, and a wrong one would hand the
        // generator another policy's ids with full confidence.  The registry key it names is the check.
        if(node.admxPolicy.registryKey && !_.contains(_.map(elementsByPolicyName[policyName].registryKeys, comparableRegistryKey), comparableRegistryKey(node.admxPolicy.registryKey))) {
          unmatchedAdmxPolicies.push(`${node.locUri} -- its page says ${node.admxPolicy.registryKey}, but ${policyName} in ${node.admxPolicy.file} writes ${elementsByPolicyName[policyName].registryKeys.join(', ')}`);
          continue;
        }
        let correctedLabels = ADMX_ELEMENT_LABELS_MICROSOFT_SWAPPED[node.locUri] || {};
        let leavesCheckboxesUnchecked = _.contains(ADMX_POLICIES_WITH_CHECKBOXES_TO_LEAVE_UNCHECKED, node.locUri);
        node.admxElements = _.map(elementsByPolicyName[policyName].elements, (element)=>{
          return _.extend({}, element, correctedLabels[element.id] ? {label: correctedLabels[element.id]} : {}, leavesCheckboxesUnchecked && element.type === 'boolean' ? {defaultValue: 'false'} : {});
        });
      }
    } finally {
      fs.rmSync(workDir, {recursive: true, force: true});
    }
    for (let node of nodesNamingAnAdmxPolicy) {
      delete node.admxPolicy;
    }
    for (let node of allNodes) {
      node.rangeValueMeanings = RANGE_VALUES_MICROSOFT_LEAVES_UNEXPLAINED[node.locUri];
    }
    for (let node of _.filter(allNodes, (node)=>{ return node.admxBacked && !_.contains(nodesNamingAnAdmxPolicy, node); })) {
      unmatchedAdmxPolicies.push(`${node.locUri} -- its page names no ADMX policy`);
    }
    let admxBackedNodeCount = _.filter(allNodes, 'admxBacked').length;
    let admxElementsNodeCount = _.filter(allNodes, 'admxElements').length;
    sails.log(`Read the <data> elements of ${admxElementsNodeCount} of ${admxBackedNodeCount} ADMX-backed nodes from Windows' ADMX templates.`);
    for (let unmatched of unmatchedAdmxPolicies) {
      sails.log(`  No elements for ${unmatched}`);
    }
    if(admxBackedNodeCount < MINIMUM_PLAUSIBLE_ADMX_BACKED_NODE_COUNT || admxElementsNodeCount < MINIMUM_PLAUSIBLE_ADMX_ELEMENTS_NODE_COUNT) {
      throw new Error(
        `Refusing to overwrite the committed node file: this run found ${admxBackedNodeCount} ADMX-backed nodes and read ` +
        `<data> elements for ${admxElementsNodeCount}, below the ${MINIMUM_PLAUSIBLE_ADMX_BACKED_NODE_COUNT}/${MINIMUM_PLAUSIBLE_ADMX_ELEMENTS_NODE_COUNT} floor.  ` +
        `Either the pages' ADMX mapping tables or the template package changed shape, so the parser needs updating.`
      );
    }

    let missing = [];
    for (let expectedLocUri of Object.keys(NODES_THAT_MUST_PARSE)) {
      let found = _.find(allNodes, {locUri: expectedLocUri});
      let expectedAdmxDataIds = NODES_THAT_MUST_PARSE[expectedLocUri].admxDataIds;
      let expectedAdmxDefaults = NODES_THAT_MUST_PARSE[expectedLocUri].admxDefaults;
      if(!found) {
        missing.push(`${expectedLocUri} -- not found at all`);
      } else if(found.format !== NODES_THAT_MUST_PARSE[expectedLocUri].format) {
        missing.push(`${expectedLocUri} -- parsed format "${found.format}", expected "${NODES_THAT_MUST_PARSE[expectedLocUri].format}"`);
      } else if(NODES_THAT_MUST_PARSE[expectedLocUri].deprecated && !found.deprecated) {
        missing.push(`${expectedLocUri} -- not parsed as deprecated`);
      } else if(expectedAdmxDataIds && (!found.admxElements || !_.isEqual(_.pluck(found.admxElements, 'id'), expectedAdmxDataIds))) {
        missing.push(`${expectedLocUri} -- ADMX <data> ids ${JSON.stringify(_.pluck(found.admxElements, 'id'))}, expected ${JSON.stringify(expectedAdmxDataIds)}`);
      } else if(expectedAdmxDefaults && !_.isEqual(_.pick(_.object(_.pluck(found.admxElements || [], 'id'), _.pluck(found.admxElements || [], 'defaultValue')), _.keys(expectedAdmxDefaults)), expectedAdmxDefaults)) {
        missing.push(`${expectedLocUri} -- ADMX defaults ${JSON.stringify(_.object(_.pluck(found.admxElements || [], 'id'), _.pluck(found.admxElements || [], 'defaultValue')))}, expected ${JSON.stringify(expectedAdmxDefaults)}`);
      }
    }

    if(areaNames.length < MINIMUM_PLAUSIBLE_AREA_COUNT || nodesWithAPath.length < MINIMUM_PLAUSIBLE_NODE_COUNT) {
      throw new Error(
        `Refusing to overwrite the committed node file: this run parsed ${nodesWithAPath.length} Policy CSP ` +
        `nodes across ${areaNames.length} areas, below the ${MINIMUM_PLAUSIBLE_NODE_COUNT}/${MINIMUM_PLAUSIBLE_AREA_COUNT} floor.  ` +
        `Microsoft has most likely changed the markup these pages are built from, so the parser needs updating ` +
        `rather than the data.`
      );
    }
    if(otherCspNames.length < MINIMUM_PLAUSIBLE_OTHER_CSP_COUNT || otherCspNodesWithAPath.length < MINIMUM_PLAUSIBLE_OTHER_CSP_NODE_COUNT) {
      throw new Error(
        `Refusing to overwrite the committed node file: this run parsed ${otherCspNodesWithAPath.length} nodes ` +
        `across ${otherCspNames.length} non-Policy CSPs, below the ${MINIMUM_PLAUSIBLE_OTHER_CSP_NODE_COUNT}/${MINIMUM_PLAUSIBLE_OTHER_CSP_COUNT} floor.  ` +
        `Microsoft has most likely changed how DDF pages embed their XML, so the parser needs updating rather ` +
        `than the data.`
      );
    }
    if(missing.length > 0) {
      throw new Error(
        `Refusing to overwrite the committed node file: ${missing.length} node(s) the profile generator's ` +
        `test cases depend on did not parse as expected:\n  ${missing.join('\n  ')}`
      );
    }

    let outputPath = path.resolve(sails.config.appPath, '../pkg/profilegenerator/schema/windows-csp-nodes.json');
    if(dry) {
      sails.log(`Dry run -- not writing.  Would have written ${allNodes.length} nodes to ${outputPath}.`);
      return;
    }

    // Sorted so a regeneration produces a readable diff instead of reshuffling thousands of lines whenever
    // Microsoft reorders a page.
    let sortedNodes = _.sortBy(allNodes, (node)=>{ return node.csp === 'Policy' ? `Policy/${node.area}/${node.name}` : `${node.csp}/${node.locUri}`; });
    await sails.helpers.fs.writeJson.with({
      destination: outputPath,
      json: {
        generatedAt: (new Date()).toISOString(),
        source: `${LEARN_BASE_URL}/`,
        admxTemplateSource: WINDOWS_ADMX_PACKAGE.url,
        cspsWithoutNodeReference: _.sortBy(cspsWithoutNodeReference, 'page'),
        nodes: sortedNodes,
      },
      force: true
    });

    sails.log(`\nWrote ${sortedNodes.length} CSP nodes to ${outputPath}.`);
    sails.log(`Read the diff before committing -- this file is scraped from rendered HTML, so a markup change shows up as content.`);

  }


};


/**
 * Fetch the MDM table of contents, which is the only index of the CSP and Policy CSP area pages.
 *
 * @param  {String} learnBaseUrl
 * @returns {Dictionary}
 */
async function getTableOfContents(learnBaseUrl) {

  // Retried like the other pages are.  This is one request out of ~350, but it is the one that decides
  // whether the run happens at all, and losing it to a throttled moment fails the script with a bare
  // "non200Response" rather than anything a reader could act on.
  let tableOfContents = await fetchFromLearn(`${learnBaseUrl}/toc.json`, 5);
  if(!tableOfContents) {
    throw new Error(
      `Could not fetch the MDM table of contents at ${learnBaseUrl}/toc.json, so there is no list of ` +
      `CSP pages to walk.  A 429 here means rate limiting rather than anything wrong with the ` +
      `script: a full run is ~350 requests and Microsoft refuses for several minutes after a couple of ` +
      `runs back to back.  Wait, then try again.`
    );
  }
  return tableOfContents;
}


/**
 * Get the slug of every Policy CSP area page from the MDM table of contents.
 *
 * @param  {Dictionary} tableOfContents
 * @returns {Array} area slugs, e.g. ['devicelock', 'storage', ...]
 */
function getPolicyAreaSlugs(tableOfContents) {

  // The tree is deeply nested and its shape is not contractual, so collect hrefs wherever they appear
  // rather than walking a fixed path to them.
  let hrefs = [];
  let collectHrefs = (branch)=>{
    if(_.isArray(branch)) {
      _.each(branch, collectHrefs);
    } else if(_.isObject(branch)) {
      if(_.isString(branch.href)) {
        hrefs.push(branch.href);
      }
      _.each(_.values(branch), collectHrefs);
    }
  };
  collectHrefs(tableOfContents);

  // Anchored to the start of the href on purpose.  Five pages are named "policies-in-policy-csp-supported-by-…"
  // -- roundups of which policies apply to HoloLens and Surface Hub, not area pages -- and an unanchored
  // match pulls "supported-by-hololens2" out of them and then 404s on it.
  let slugs = [];
  for (let href of hrefs) {
    let slugMatch = href.match(/^policy-csp-([a-z0-9-]+)$/);
    if(slugMatch) {
      slugs.push(slugMatch[1]);
    }
  }
  return _.uniq(slugs);
}


/**
 * Map every CSP reference page other than Policy's to the DDF page(s) the table of contents nests under it.
 *
 * @param  {Dictionary} tableOfContents
 * @returns {Dictionary} e.g. {'wifi-csp': ['wifi-ddf-file'], 'nap-csp': [], ...}
 */
function getDdfSlugsByCspSlug(tableOfContents) {

  // DDF slugs are not derivable from the CSP's (wifi-ddf-file, defender-ddf, applicationcontrol-csp-ddf
  // all occur), so they are read off the entry's children.  A CSP can appear more than once -- DMClient
  // and DeclaredConfiguration are also listed, childless, under "Declared Configuration" -- so children
  // are merged across every appearance rather than taken from the first.
  let ddfSlugsByCspSlug = {};
  let walk = (branch)=>{
    if(_.isArray(branch)) {
      _.each(branch, walk);
    } else if(_.isObject(branch)) {
      if(_.isString(branch.href) && /^[a-z0-9-]+-csp$/.test(branch.href) && !_.startsWith(branch.href, 'policy-csp-')) {
        let childHrefs = _.filter(_.pluck(_.isArray(branch.children) ? branch.children : [], 'href'), (href)=>{
          return _.isString(href) && _.contains(href, 'ddf');
        });
        ddfSlugsByCspSlug[branch.href] = _.uniq((ddfSlugsByCspSlug[branch.href] || []).concat(childHrefs));
      }
      _.each(_.values(branch), walk);
    }
  };
  walk(tableOfContents);
  return ddfSlugsByCspSlug;
}


/**
 * GET a learn.microsoft.com URL, retrying when the CDN refuses.
 *
 * Rate limiting is the normal failure here, not the exception: a full run is 270 requests and Microsoft
 * answers 429 for minutes afterwards.  A 429 carries Retry-After often enough to be worth reading, and
 * waiting what the server asks for beats guessing -- whereas any other non-2xx is likely permanent for
 * this URL, so it gets one quick retry rather than the patient treatment.
 *
 * @param  {String} url
 * @param  {Number} attempts
 * @returns {String|Dictionary|undefined}  undefined when every attempt failed
 */
async function fetchFromLearn(url, attempts = 3) {
  for (let attempt = 1; attempt <= attempts; attempt++) {
    // A successful GET always resolves to a string or dictionary, so undefined is a safe "it failed"
    // sentinel and the wait is decided by whichever tolerate handler ran.
    let secondsToWait = 2;
    let responseBody = await sails.helpers.http.get(url)
    .tolerate('non200Response', (serverResponse)=>{
      if(serverResponse.statusCode === 429) {
        let retryAfter = serverResponse.headers ? serverResponse.headers['retry-after'] : undefined;
        secondsToWait = Math.min(Number(retryAfter) || 10, 60);
      }
      return undefined;
    })
    .tolerate(()=>{
      return undefined;
    });

    if(responseBody !== undefined) {
      return responseBody;
    }
    if(attempt < attempts) {
      await sails.helpers.flow.pause(secondsToWait * 1000 * attempt);
    }
  }
  return undefined;
}


/**
 * Parse one rendered Policy CSP area page into its nodes.
 *
 * Each node on these pages is an <h2> whose section carries a "Description framework properties" table
 * (Format, Access Type, Default Value), an optional "Allowed values" table, and an optional dependency
 * block.  Tags are replaced with a separator and the text read as a flat run of cells, because the
 * surrounding markup differs between the table and definition-list renderings of the same facts while
 * the cell order does not.
 *
 * @param  {String} pageHtml
 * @returns {Array} nodes
 */
function parseAreaPage(pageHtml) {

  const SKIPPED_HEADINGS = ['In this article', 'Related articles', 'Feedback', 'Additional resources'];
  // Deliberately narrow: an allowed-value cell is a number, a hex literal, or a short token, optionally
  // marked as the default.  Anything longer is prose belonging to the value above it.
  const LOOKS_LIKE_A_VALUE_CELL = /^[0-9A-Fa-fxX.-]{1,12}( \(Default\))?$/;

  let stripTags = (fragment)=>{
    // Taken whole, before tags: a comment Microsoft's authors left in the page can hold a markdown note, and
    // stripped as a tag, everything after the note's first ">" would read as page text.  Like a tag, it ends a cell.
    // Repeated until nothing changes, so removing one comment or script can't leave another behind.
    let withoutScripts = fragment;
    let previous;
    do {
      previous = withoutScripts;
      withoutScripts = withoutScripts.replace(/<!--[\s\S]*?-->/g, '\u0000').replace(/<(script|style)[^>]*>[\s\S]*?<\/\1>/gi, '');
    } while (withoutScripts !== previous);
    return _.filter(
      _.map(withoutScripts.replace(/<[^>]+>/g, '\u0000').split('\u0000'), (cell)=>{ return cell.trim(); }),
      (cell)=>{ return cell !== ''; }
    );
  };
  // Most area pages put one node per <h2>, but a couple -- Update, LocalUsersAndGroups -- group their
  // nodes into <h2> categories and put the nodes themselves at <h3>.  Both levels are collected and a
  // section runs to the next heading of either level, so a category's own section ends before the first
  // node under it rather than swallowing that node's properties table.  Update alone has 94 nodes that
  // an <h2>-only parser misses entirely.
  let nodes = [];
  let headings = [];
  let headingRegExp = /<h([23])[^>]*id="([^"]+)"[^>]*>([\s\S]*?)<\/h\1>/g;
  let headingMatch;
  while ((headingMatch = headingRegExp.exec(pageHtml)) !== null) {
    headings.push({name: headingMatch[3].replace(/[<>]/g, '').trim(), endsAt: headingRegExp.lastIndex, startsAt: headingMatch.index});
  }

  for (let idx = 0; idx < headings.length; idx++) {
    let heading = headings[idx];
    if(_.contains(SKIPPED_HEADINGS, heading.name)) {
      continue;
    }
    let sectionHtml = pageHtml.slice(heading.endsAt, idx + 1 < headings.length ? headings[idx + 1].startsAt : pageHtml.length);
    let cells = _.map(stripTags(sectionHtml), decodeEntities);

    // Property labels render bare in tables and with a trailing colon in definition lists, and the colon
    // sometimes lands in a cell of its own -- so match either and step over it.
    let propertyNamed = (label)=>{
      for (let cellIdx = 0; cellIdx < cells.length; cellIdx++) {
        if(cells[cellIdx].replace(/:$/, '') === label) {
          for (let candidate of cells.slice(cellIdx + 1, cellIdx + 3)) {
            if(candidate !== ':') {
              return candidate;
            }
          }
        }
      }
      return undefined;
    };

    let locUris = _.uniq(sectionHtml.match(/\.\/(?:Device|User)\/Vendor\/MSFT\/Policy\/Config\/[A-Za-z0-9_\-/]+/g) || []);
    let deviceScoped = _.filter(locUris, (locUri)=>{ return _.startsWith(locUri, './Device/'); });
    let userScoped = _.filter(locUris, (locUri)=>{ return _.startsWith(locUri, './User/'); });
    // A node published in both scopes lists both paths.  Device is what an MDM-delivered profile targets,
    // so it wins; a User-only node keeps its own path and is flagged, since writing it under ./Device/
    // deploys cleanly and enforces nothing.
    let locUri = _.first(deviceScoped) || _.first(userScoped);
    if(!locUri) {
      continue;
    }

    // A value's description can run to several paragraphs and pick up trailing notes, so cells are
    // attributed to the value above them rather than read at a fixed stride.
    let allowedValues = [];
    let allowedValuesAt = _.indexOf(cells, 'Allowed values');
    if(allowedValuesAt !== -1) {
      let afterLabel = cells.slice(allowedValuesAt);
      let descriptionAt = _.indexOf(afterLabel.slice(0, 6), 'Description');
      if(descriptionAt !== -1) {
        let current;
        for (let cell of afterLabel.slice(descriptionAt + 1)) {
          if(_.contains(['Group policy mapping', 'Description framework properties', 'Note'], cell)) {
            break;
          }
          if(LOOKS_LIKE_A_VALUE_CELL.test(cell)) {
            current = {value: cell.replace(' (Default)', ''), isDefault: _.contains(cell, '(Default)'), description: []};
            allowedValues.push(current);
          } else if(current) {
            current.description.push(cell);
          } else {
            break;
          }
        }
      }
    }

    // The prose between the node's LocURI and its properties table says what the node does.  Without it
    // the generator chose between lookalikes by name alone -- NotifyPasswordReuse for a malicious-site
    // warning, since both it and NotifyMalicious only document "0=Disabled 1=Enabled".
    let lastLocUriCellAt = _.findLastIndex(cells, (cell)=>{ return /^\.\/(?:Device|User)\/Vendor\/MSFT\/Policy\/Config\//.test(cell); });
    let propertiesTableAt = _.indexOf(cells, 'Description framework properties');
    let descriptionCells = (lastLocUriCellAt !== -1 && propertiesTableAt > lastLocUriCellAt) ? cells.slice(lastLocUriCellAt + 1, propertiesTableAt) : [];
    let description = summarizeDescription(descriptionCells.join(' '));

    // A retired policy says so in a note above its applicability table (TurnOffWindowsCopilot, whose description never
    // does), at the start of its description, or in a note after it (DataUsage/SetCost3G).
    let isDeprecated = _.any(propertiesTableAt === -1 ? cells : cells.slice(0, propertiesTableAt), (cell)=>{
      return /^This policy(?: setting)? (?:is|has been) deprecated\b/i.test(cell);
    });

    // An int node's bounds sit in the properties table as "Allowed Values | Range: | [4-16]" -- capital V,
    // unlike the "Allowed values" heading of the enum table above -- and the label and the bracket are
    // usually separate cells, so the next few cells are read together.
    let allowedValuesPropertyAt = _.findIndex(cells, (cell)=>{ return cell.replace(/:$/, '') === 'Allowed Values'; });
    let rangeMatch = allowedValuesPropertyAt === -1 ? null : cells.slice(allowedValuesPropertyAt + 1, allowedValuesPropertyAt + 4).join(' ').match(/Range:\s*(\[[^\]]+\])/);

    // Not the "Group policy mapping" table: a native node has one too, naming an .admx it shares a setting with.
    let admxMappingAt = _.findIndex(cells, (cell)=>{ return cell.replace(/:$/, '') === 'ADMX mapping'; });
    let admxPolicy;
    if(admxMappingAt !== -1) {
      let mappingCells = cells.slice(admxMappingAt + 1);
      let policyNameAt = _.findIndex(mappingCells, (cell, cellIdx)=>{ return cell === 'Name' && mappingCells[cellIdx + 1] !== 'Value'; });
      let admxFileAt = _.indexOf(mappingCells, 'ADMX File Name');
      let registryKeyAt = _.indexOf(mappingCells, 'Registry Key Name');
      if(policyNameAt !== -1 && admxFileAt !== -1) {
        admxPolicy = {name: mappingCells[policyNameAt + 1], file: mappingCells[admxFileAt + 1], registryKey: registryKeyAt !== -1 ? mappingCells[registryKeyAt + 1] : undefined};
      }
    }

    let dependsOnUri = propertyNamed('Dependency URI');
    nodes.push({
      csp: 'Policy',
      area: locUri.split('/')[6],
      name: heading.name,
      locUri,
      description,
      scopes: (deviceScoped.length > 0 ? ['Device'] : []).concat(userScoped.length > 0 ? ['User'] : []),
      format: propertyNamed('Format'),
      accessType: propertyNamed('Access Type'),
      defaultValue: propertyNamed('Default Value'),
      allowedValues: _.map(allowedValues, (allowedValue)=>{
        return {value: allowedValue.value, isDefault: allowedValue.isDefault, description: allowedValue.description.join(' ')};
      }),
      allowedRange: rangeMatch ? rangeMatch[1] : undefined,
      dependsOn: dependsOnUri ? {locUri: dependsOnUri, allowedValue: propertyNamed('Dependency Allowed Value')} : undefined,
      // Ten nodes carry this, all of them passcode policy.  Getting it wrong is a delivery failure rather
      // than a silent no-op, which makes it worth the byte it costs.
      mustBeWrappedInAtomic: _.contains(sectionHtml, 'must be wrapped in an Atomic command'),
      deprecated: isDeprecated || undefined,
      admxBacked: (admxMappingAt !== -1 || _.any(cells, (cell)=>{ return /^This is an ADMX-backed policy\b/.test(cell); })) || undefined,
      admxPolicy,
    });
  }

  return nodes;
}


/**
 * Keep the leading sentences of a node's description that fit in 200 characters.
 *
 * Whole sentences only, dropping the first that does not fit rather than cutting it: a description cut
 * mid-sentence can say something the full text does not, which is what happened to the Apple schema's
 * minLength ("independent of the value for…").  Only a first sentence too long on its own is cut.
 *
 * @param  {String} text
 * @returns {String|undefined}
 */
function summarizeDescription(text) {
  const MAX_LENGTH = 200;
  let squashed = String(text || '').replace(/\s+/g, ' ').trim();
  if(!squashed) {
    return undefined;
  }
  let sentences = squashed.split(/(?<=[a-z0-9)]\.)\s+(?=[A-Z])/);
  let kept = [_.first(sentences)];
  for (let sentence of _.rest(sentences)) {
    if(kept.concat(sentence).join(' ').length > MAX_LENGTH) {
      break;
    }
    kept.push(sentence);
  }
  let summary = kept.join(' ');
  return summary.length <= MAX_LENGTH ? summary : summary.slice(0, MAX_LENGTH).replace(/\s+\S*$/, '') + '…';
}


/**
 * Decode the entities found in rendered Learn pages.
 *
 * The rendered pages are the only source available, so entities have to be decoded by hand rather than
 * by whatever parsed the markdown.  Only the five that XML defines plus the numeric forms appear here.
 *
 * @param  {String} str
 * @returns {String}
 */
function decodeEntities(str) {
  return str
    .replace(/&#(\d+);/g, (unusedMatch, code)=>{ return String.fromCharCode(Number(code)); })
    .replace(/&#x([0-9a-fA-F]+);/g, (unusedMatch, code)=>{ return String.fromCharCode(parseInt(code, 16)); })
    .replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"')
    .replace(/&#39;|&apos;/g, '\'').replace(/&nbsp;/g, ' ').replace(/&amp;/g, '&');
}


/**
 * Parse one rendered CSP "DDF file" page into its nodes.
 *
 * The page embeds the CSP's device description framework: a tree of <Node> elements, each with a
 * <NodeName>, an optional <Path> (on the root only), and a <DFProperties> block holding its access type,
 * format, default and, on the newer DDFs, MSFT:AllowedValues and MSFT:DependencyBehavior.  A node's LocURI
 * is its ancestors' names joined onto the root's <Path>.  <DFProperties> never contains a <Node>, so the
 * tree is walked as a flat run of open, close, name, path and properties tokens rather than parsed as XML
 * -- the website has no XML parser as a direct dependency, and a couple of these pages ship fragments
 * that are not well-formed documents anyway (WindowsAutopilot's opens at a bare <NodeName>).
 *
 * @param  {String} pageHtml
 * @returns {Dictionary} {nodes, deprecatedInFavorOf}
 */
function parseDdfPage(pageHtml) {

  let mainHtml = pageHtml.slice(Math.max(0, pageHtml.indexOf('<main')));

  // A deprecated CSP's DDF page opens with the notice and then embeds its XML unescaped, which the page
  // renders as a run of bare text.  Nothing below would parse it anyway, but reporting it by name keeps a
  // deprecation from reading as a parser regression.
  let beforeFirstCodeBlock = mainHtml.indexOf('<pre') === -1 ? mainHtml : mainHtml.slice(0, mainHtml.indexOf('<pre'));
  let deprecationMatch = beforeFirstCodeBlock.match(/(?:CSP|configuration service provider|policy) is deprecated\.\s*Use\s*([\s\S]{0,200}?)\s*instead/i);
  if(deprecationMatch) {
    return {nodes: [], deprecatedInFavorOf: decodeEntities(deprecationMatch[1].replace(/<[^>]+>/g, '')).replace(/\s+/g, ' ').trim()};
  }

  let xmlBlocks = [];
  let codeBlockRegExp = /<pre[^>]*>\s*<code[^>]*>([\s\S]*?)<\/code>\s*<\/pre>/g;
  let codeBlockMatch;
  while ((codeBlockMatch = codeBlockRegExp.exec(mainHtml)) !== null) {
    let xml = decodeEntities(codeBlockMatch[1]);
    if(_.contains(xml, '<NodeName')) {
      xmlBlocks.push(xml);
    }
  }

  // Text inside the XML is XML-escaped in its own right, underneath the HTML escaping that was just
  // removed, so values and descriptions are decoded a second time on the way out.
  let textOf = (fragment)=>{
    return fragment === undefined ? undefined : decodeEntities(fragment.replace(/<!\[CDATA\[([\s\S]*?)\]\]>/g, '$1')).replace(/\s+/g, ' ').trim();
  };
  let firstMatch = (fragment, regExp)=>{
    let match = fragment.match(regExp);
    return match ? match[1] : undefined;
  };

  let nodes = [];
  for (let xml of xmlBlocks) {
    let stack = [];
    let tokenRegExp = /<Node>|<\/Node>|<NodeName\s*\/>|<NodeName>([\s\S]*?)<\/NodeName>|<Path>([\s\S]*?)<\/Path>|<DFProperties>([\s\S]*?)<\/DFProperties>/g;
    let token;
    while ((token = tokenRegExp.exec(xml)) !== null) {
      if(token[0] === '<Node>') {
        stack.push({});
      } else if(token[0] === '</Node>') {
        stack.pop();
      } else if(_.startsWith(token[0], '<NodeName')) {
        if(stack.length === 0) {
          stack.push({});
        }
        _.last(stack).name = (token[1] || '').trim();
      } else if(_.startsWith(token[0], '<Path>')) {
        if(stack.length > 0) {
          _.last(stack).path = token[2].trim();
        }
      } else if(stack.length > 0) {
        let current = _.last(stack);
        let parent = stack.length > 1 ? stack[stack.length - 2] : undefined;
        let properties = token[3];

        // A dynamic node -- one instance per SSID, per VPN profile, per firewall rule -- has an empty
        // <NodeName> and names its placeholder in <DFTitle>.  Microsoft's reference pages write the
        // placeholder in braces, and so does everything that reads this file.
        let nodeName = current.name;
        if(!nodeName) {
          nodeName = `{${textOf(firstMatch(properties, /<DFTitle>([\s\S]*?)<\/DFTitle>/)) || 'NodeName'}}`;
        }
        let parentLocUri = current.path !== undefined ? current.path : (parent ? parent.locUri : undefined);
        if(parentLocUri === undefined) {
          continue;
        }
        current.locUri = `${parentLocUri.replace(/\/$/, '')}/${nodeName}`;
        current.rootLocUri = parent ? parent.rootLocUri : current.locUri;
        current.csp = parent ? parent.csp : nodeName;

        let allowedValues = [];
        let allowedRange;
        let allowedValuesMatch = properties.match(/<MSFT:AllowedValues\s+ValueType="([^"]+)"[^>]*>([\s\S]*?)<\/MSFT:AllowedValues>/);
        let defaultValue = textOf(firstMatch(properties, /<DefaultValue>([\s\S]*?)<\/DefaultValue>/));
        if(allowedValuesMatch && allowedValuesMatch[1] === 'ENUM') {
          let enumRegExp = /<MSFT:Enum>([\s\S]*?)<\/MSFT:Enum>/g;
          let enumMatch;
          while ((enumMatch = enumRegExp.exec(allowedValuesMatch[2])) !== null) {
            let value = textOf(firstMatch(enumMatch[1], /<MSFT:Value>([\s\S]*?)<\/MSFT:Value>/));
            allowedValues.push({
              value,
              isDefault: value !== undefined && value === defaultValue,
              description: textOf(firstMatch(enumMatch[1], /<MSFT:ValueDescription>([\s\S]*?)<\/MSFT:ValueDescription>/)) || '',
            });
          }
        } else if(allowedValuesMatch && allowedValuesMatch[1] === 'Range') {
          allowedRange = textOf(firstMatch(allowedValuesMatch[2], /<MSFT:Value>([\s\S]*?)<\/MSFT:Value>/));
        }
        // e.g. <MSFT:AdmxBacked Area="..." Name="EncryptionMethodWithXts_Name" File="VolumeEncryption.admx" />
        let admxBackedAttributes = allowedValuesMatch && allowedValuesMatch[1] === 'ADMX' ? firstMatch(allowedValuesMatch[2], /<MSFT:AdmxBacked\b([^>]*)>/) : undefined;
        let admxPolicyName = admxBackedAttributes !== undefined ? textOf(firstMatch(admxBackedAttributes, /\bName="([^"]*)"/)) : undefined;
        let admxFile = admxBackedAttributes !== undefined ? textOf(firstMatch(admxBackedAttributes, /\bFile="([^"]*)"/)) : undefined;

        let accessTypeFragment = firstMatch(properties, /<AccessType>([\s\S]*?)<\/AccessType>/) || '';
        let accessTypes = _.uniq(_.map(accessTypeFragment.match(/<(Add|Delete|Exec|Get|Replace)\s*\/>/g) || [], (tag)=>{ return tag.replace(/[<>/\s]/g, ''); })).sort();

        let dependsOnUri = textOf(firstMatch(properties, /<MSFT:DependencyUri>([\s\S]*?)<\/MSFT:DependencyUri>/));
        // An ENUM-typed dependency wraps its value in the same <MSFT:Enum> shape as AllowedValues does.
        let dependencyAllowedValue = firstMatch(properties, /<MSFT:DependencyAllowedValue[^>]*>([\s\S]*?)<\/MSFT:DependencyAllowedValue>/);
        if(dependencyAllowedValue !== undefined && _.contains(dependencyAllowedValue, '<MSFT:Value>')) {
          dependencyAllowedValue = firstMatch(dependencyAllowedValue, /<MSFT:Value>([\s\S]*?)<\/MSFT:Value>/);
        }
        // An ADMX-typed one holds an <MSFT:AdmxBacked> reference rather than a value, so it records only
        // that the dependency exists.
        dependencyAllowedValue = textOf(dependencyAllowedValue);
        if(dependencyAllowedValue === '' || _.startsWith(dependencyAllowedValue, '<')) {
          dependencyAllowedValue = undefined;
        }
        let scopeSegment = current.rootLocUri.split('/')[1];
        nodes.push({
          csp: current.csp,
          name: current.locUri === current.rootLocUri ? current.csp : current.locUri.slice(current.rootLocUri.length + 1),
          locUri: current.locUri,
          description: summarizeDescription(textOf(firstMatch(properties, /<Description>([\s\S]*?)<\/Description>/))),
          // A root at ./Vendor/MSFT (Firewall, TenantLockdown, UEFI, ...) predates the scoped paths and is
          // device-wide.
          scopes: scopeSegment === 'User' ? ['User'] : ['Device'],
          format: firstMatch(properties, /<DFFormat>\s*<([A-Za-z0-9]+)\s*\/>/),
          accessType: accessTypes.length > 0 ? accessTypes.join(', ') : undefined,
          defaultValue,
          allowedValues,
          allowedRange,
          dependsOn: dependsOnUri ? {locUri: dependsOnUri, allowedValue: dependencyAllowedValue} : undefined,
          mustBeWrappedInAtomic: /<MSFT:AtomicRequired\s*\/>/.test(properties),
          deprecated: /<MSFT:Deprecated\b/.test(properties) || undefined,
          admxBacked: admxBackedAttributes !== undefined || undefined,
          admxPolicy: admxPolicyName && admxFile ? {name: admxPolicyName, file: admxFile} : undefined,
        });
      }
    }
  }

  return {nodes, deprecatedInFavorOf: undefined};
}
