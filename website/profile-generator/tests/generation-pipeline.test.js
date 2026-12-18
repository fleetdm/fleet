/**
 * What the generation pipeline does with a model's answer -- whether it is the kind of profile that was asked for,
 * and when a failed call is retried -- checked without calling a model: every call to the prompt helper is stubbed.
 */
const assert = require('assert');


describe('configuration profile generation pipeline', function() {

  let originalPromptHelper;
  let originalNow;
  // What each generation call does, in order: a response, an error to throw, or `refused`.
  let generationOutcomes = [];
  let generationCalls = 0;
  let windowsAreasTheLookupNames;

  before(function() {
    originalPromptHelper = sails.helpers.ai.prompt;
    originalNow = Date.now;
    sails.helpers.ai.prompt = {
      with(inputs) {
        // Told apart by the user prompt: a .mobileconfig generation's system prompt can carry the same schema
        // text as the Apple lookup's.
        let isGeneration = /^Given these instructions from an IT admin, generate/.test(inputs.prompt || '');
        let outcome;
        if(isGeneration) {
          generationCalls++;
          outcome = generationOutcomes.shift();
        } else if(/Windows CSP node a profile can set/.test(inputs.systemPrompt || '')) {
          outcome = { areas: windowsAreasTheLookupNames };
        } else {
          outcome = { payloadTypes: ['com.apple.applicationaccess'] };
        }
        let settled = Promise.resolve().then(()=>{
          if(_.isFunction(outcome)) {
            return outcome();
          }
          if(outcome === 'refused') {
            throw { exit: 'refused' };
          }
          if(_.isError(outcome)) {
            throw outcome;
          }
          return outcome;
        });
        // Like a machine's: `.tolerate(exitName, handler)` handles only that exit, and a bare handler every error.
        settled.tolerate = (exitName, handler)=>{
          if(_.isFunction(exitName)) {
            return settled.catch(exitName);
          }
          return settled.catch((err)=>{
            if(err && err.exit === exitName) {
              return handler(err);
            }
            throw err;
          });
        };
        settled.intercept = ()=>{ return settled; };
        return settled;
      },
    };
  });

  beforeEach(function() {
    generationOutcomes = [];
    generationCalls = 0;
    windowsAreasTheLookupNames = ['Storage'];
  });

  afterEach(function() {
    Date.now = originalNow;
  });

  after(function() {
    sails.helpers.ai.prompt = originalPromptHelper;
  });

  let generate = async (profileType, forFleet = false, naturalLanguageInstructions = 'Turn off the camera')=>{
    return await sails.helpers.generateConfigurationProfile.with({ profileType, naturalLanguageInstructions, useApplePayloadTypeLookup: false, forFleet });
  };
  let responseWith = (configurationProfile)=>{
    return { configurationProfile, profileFilename: 'profile', deliveryNotes: '', settingsEnforced: [{ name: 'setting', value: 'value' }] };
  };
  let apiError = (statusCode)=>{
    return _.extend(new Error(`The LLM API responded with a ${statusCode} status code`), { statusCode });
  };
  let declaration = JSON.stringify({ Type: 'com.apple.configuration.passcode.settings', Identifier: 'passcode', Payload: { MinimumLength: 8 } });

  describe('writes a .mobileconfig from the payload settings the model returns', function() {

    it('fails a generation whose settings cannot be written, even when the model also wrote a document of its own', async function() {
      let ownDocument = { configurationProfile: '<?xml version="1.0"?><plist version="1.0"><dict/></plist>', settingsEnforced: [{ name: 'allowCamera', value: 'disabled' }] };
      generationOutcomes = [_.extend({ profileFilename: 'camera.mobileconfig', deliveryNotes: '', payloads: [{ payloadType: 'com.apple.applicationaccess', settings: { allowCamera: 'disabled' } }] }, ownDocument)];
      let result = await generate('mobileconfig');
      assert.strictEqual(result.couldNotGenerateProfile, true);
      assert.ok(/allowCamera takes true or false/.test(result.reasonWhyAProfileCouldNotBeGenerated), result.reasonWhyAProfileCouldNotBeGenerated);
      generationOutcomes = [{ profileFilename: 'scan.xml', deliveryNotes: '', commands: [{ verb: 'Exec', locURI: './Device/Vendor/MSFT/Defender/Scan/Quick' }], configurationProfile: '<Exec><Item><Target><LocURI>./Device/Vendor/MSFT/Defender/Scan/Quick</LocURI></Target></Item></Exec>', settingsEnforced: [{ name: 'Scan/Quick', value: '' }] }];
      let windows = await generate('csp');
      assert.strictEqual(windows.couldNotGenerateProfile, true);
      assert.ok(/runs a one-time command/.test(windows.reasonWhyAProfileCouldNotBeGenerated), windows.reasonWhyAProfileCouldNotBeGenerated);
    });

    it('ends the root PayloadIdentifier with a segment that differs between two generations of the same request', async function() {
      let settingsResponse = { profileFilename: 'camera.mobileconfig', profileDisplayName: 'Camera Disabled', deliveryNotes: '', payloads: [{ payloadType: 'com.apple.applicationaccess', settings: { allowCamera: false } }] };
      generationOutcomes = [settingsResponse, settingsResponse];
      let rootIdentifiers = [];
      for (let generation of [await generate('mobileconfig'), await generate('mobileconfig')]) {
        assert.strictEqual(generation.couldNotGenerateProfile, false);
        let identifiers = Array.from(generation.generatedProfile.profile.matchAll(/<key>PayloadIdentifier<\/key>\s*<string>([^<]*)<\/string>/g), (match)=>{ return match[1]; });
        let root = _.find(identifiers, (identifier)=>{ return /^com\.example\.camera\.[0-9a-f]{8}$/.test(identifier); });
        assert.ok(root, identifiers.join(', '));
        rootIdentifiers.push(root);
      }
      assert.notStrictEqual(rootIdentifiers[0], rootIdentifiers[1]);
    });

  });

  describe('takes a platform from Fleet in place of a profile type', function() {

    it('generates a Windows CSP profile for the windows platform', async function() {
      generationOutcomes = [{ profileFilename: 'camera.xml', deliveryNotes: '', commands: [{ verb: 'Replace', locURI: './Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera', data: 0 }] }];
      let result = await sails.helpers.generateConfigurationProfile.with({ platform: 'windows', forFleet: true, naturalLanguageInstructions: 'Turn off the camera' });
      assert.strictEqual(result.couldNotGenerateProfile, false, result.reasonWhyAProfileCouldNotBeGenerated);
      assert.strictEqual(result.profileType, 'csp');
      assert.deepStrictEqual(result.windowsCspAreasProvided, ['Storage']);
      assert.ok(/<LocURI>\.\/Device\/Vendor\/MSFT\/Policy\/Config\/Camera\/AllowCamera<\/LocURI>/.test(result.generatedProfile.profile), result.generatedProfile.profile);
    });

  });

  describe('checks that the content is the kind of profile that was asked for', function() {

    it('rejects prose as a Windows profile', async function() {
      generationOutcomes = [responseWith('Set Camera/AllowCamera to 0 to turn the camera off.')];
      let result = await generate('csp');
      assert.strictEqual(result.couldNotGenerateProfile, true);
      assert.strictEqual(result.contentDidNotMatchProfileType, true);
    });

    it('accepts a Windows profile that opens with a command', async function() {
      generationOutcomes = [responseWith('<Replace>\n  <Item>\n    <Target>\n      <LocURI>./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera</LocURI>\n    </Target>\n    <Data>0</Data>\n  </Item>\n</Replace>')];
      let result = await generate('csp');
      assert.strictEqual(result.couldNotGenerateProfile, false);
    });

    it('rejects a declaration as an Android policy', async function() {
      generationOutcomes = [responseWith(declaration)];
      let result = await generate('android');
      assert.strictEqual(result.contentDidNotMatchProfileType, true);
    });

    it('accepts an Android policy', async function() {
      generationOutcomes = [responseWith('{"cameraDisabled": true}')];
      let result = await generate('android');
      assert.strictEqual(result.couldNotGenerateProfile, false);
    });

    it('accepts a property list as a .mobileconfig', async function() {
      generationOutcomes = [responseWith('<?xml version="1.0" encoding="UTF-8"?>\n<plist version="1.0">\n<dict>\n</dict>\n</plist>')];
      let result = await generate('mobileconfig');
      assert.strictEqual(result.couldNotGenerateProfile, false);
    });

    it('accepts a declaration as a DDM profile', async function() {
      generationOutcomes = [responseWith(declaration)];
      let result = await generate('ddm');
      assert.strictEqual(result.couldNotGenerateProfile, false);
    });

  });

  describe('keeps a declaration\'s Identifier within the 64 bytes Apple allows', function() {

    let osUpdate = {
      Type: 'com.apple.configuration.softwareupdate.enforcement.specific',
      Identifier: 'com.example.configuration.softwareupdate.enforcement.specific.ios-18-4-0',
      Payload: { TargetOSVersion: '18.4', TargetLocalDateTime: '2026-12-26T00:00:00' },
    };

    it('replacing a longer one with one derived from the declaration type', async function() {
      generationOutcomes = [responseWith(JSON.stringify(osUpdate))];
      let result = await generate('ddm', true);
      assert.strictEqual(result.couldNotGenerateProfile, false);
      let declaration = JSON.parse(result.generatedProfile.profile);
      assert.match(declaration.Identifier, /^com\.example\.softwareupdate\.enforcement\.specific\.[0-9a-f]{8}$/);
      assert.deepStrictEqual(declaration.Payload, osUpdate.Payload);
    });

    it('replacing them differently for two declarations of the same type, which an MDM would otherwise reject as one', async function() {
      let laterUpdate = Object.assign({}, osUpdate, { Payload: { TargetOSVersion: '27.1', TargetLocalDateTime: '2027-01-31T00:00:00' } });
      generationOutcomes = [responseWith(JSON.stringify(osUpdate)), responseWith(JSON.stringify(laterUpdate))];
      let identifiers = [];
      for (let result of [await generate('ddm', true), await generate('ddm', true)]) {
        identifiers.push(JSON.parse(result.generatedProfile.profile).Identifier);
      }
      assert.notStrictEqual(identifiers[0], identifiers[1]);
    });

    it('replacing one that fits but leaves no room for the random segment', async function() {
      let noRoom = Object.assign({}, osUpdate, { Identifier: `com.acme.${'a'.repeat(50)}` });
      generationOutcomes = [responseWith(JSON.stringify(noRoom))];
      let result = await generate('ddm', true);
      assert.match(JSON.parse(result.generatedProfile.profile).Identifier, /^com\.example\.softwareupdate\.enforcement\.specific\.[0-9a-f]{8}$/);
    });

    it('adding one when there is none, cut without an empty segment for a Type longer than any Apple publishes', async function() {
      generationOutcomes = [responseWith(JSON.stringify({ Type: `com.apple.configuration.${'a'.repeat(42)}.${'b'.repeat(30)}`, Payload: {} }))];
      let result = await generate('ddm');
      assert.match(JSON.parse(result.generatedProfile.profile).Identifier, /^com\.example\.a{42}\.[0-9a-f]{8}$/);
    });

  });

  describe('ends a declaration\'s Identifier with a segment that differs between two generations of the same request', function() {

    let passcode = { Type: 'com.apple.configuration.passcode.settings', Identifier: 'com.acme.passcode', Payload: { MinimumLength: 8 } };

    it('appending it to the one the model wrote', async function() {
      generationOutcomes = [responseWith(JSON.stringify(passcode)), responseWith(JSON.stringify(passcode))];
      let identifiers = [];
      for (let result of [await generate('ddm', true), await generate('ddm', true)]) {
        let declaration = JSON.parse(result.generatedProfile.profile);
        assert.match(declaration.Identifier, /^com\.acme\.passcode\.[0-9a-f]{8}$/);
        assert.deepStrictEqual(declaration.Payload, passcode.Payload);
        identifiers.push(declaration.Identifier);
      }
      assert.notStrictEqual(identifiers[0], identifiers[1]);
    });

    it('leaving out one the admin named', async function() {
      let named = JSON.stringify(passcode);
      generationOutcomes = [responseWith(named)];
      let result = await generate('ddm', false, 'Require a passcode of at least 8 characters, with the identifier com.acme.passcode.');
      assert.strictEqual(result.generatedProfile.profile, named);
    });

    it('not taking a word, the declaration type, or part of a longer name from the instructions for one the admin named', async function() {
      generationOutcomes = [
        responseWith(JSON.stringify(Object.assign({}, passcode, { Identifier: 'passcode' }))),
        responseWith(JSON.stringify(Object.assign({}, passcode, { Identifier: passcode.Type }))),
        responseWith(JSON.stringify(Object.assign({}, passcode, { Identifier: 'com.apple.configuration.passcode' }))),
      ];
      let word = await generate('ddm', false, 'Require a passcode of at least 8 characters');
      let type = await generate('ddm', false, 'Write a com.apple.configuration.passcode.settings declaration requiring 8 characters');
      let partOfType = await generate('ddm', false, 'Write a com.apple.configuration.passcode.settings declaration requiring 8 characters');
      assert.match(JSON.parse(word.generatedProfile.profile).Identifier, /^passcode\.[0-9a-f]{8}$/);
      assert.match(JSON.parse(type.generatedProfile.profile).Identifier, /^com\.apple\.configuration\.passcode\.settings\.[0-9a-f]{8}$/);
      assert.match(JSON.parse(partOfType.generatedProfile.profile).Identifier, /^com\.apple\.configuration\.passcode\.[0-9a-f]{8}$/);
    });

  });

  describe('the declaration schema Fleet is given', function() {

    it('has no asset references at any depth, and keeps the rest of a type that only nests them', async function() {
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'ddm', naturalLanguageInstructions: 'Configure a managed app', forFleet: true });
      // Only the rule that forbids them names them.
      assert.doesNotMatch(configuration.systemPrompt.replace(/Never write a key that ends in AssetReference[^\n]*/, ''), /AssetReference/);
      assert.match(configuration.systemPrompt, /com\.apple\.configuration\.app\.managed/);
      assert.doesNotMatch(configuration.systemPrompt, /com\.apple\.configuration\.security\.certificate\b/);
    });

    it('marks a declaration type that only works on supervised devices', async function() {
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'ddm', naturalLanguageInstructions: 'Turn off Genmoji', forFleet: true });
      assert.match(configuration.systemPrompt, /com\.apple\.configuration\.intelligence\.settings {2}\[iOS 26\.4\+ supervised, macOS 26\.4\+, visionOS 26\.4\+ supervised\]/);
    });

  });

  describe('the .mobileconfig schema', function() {

    let schemaFor = async (forFleet)=>{
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({
        profileType: 'mobileconfig',
        naturalLanguageInstructions: 'Add a web clip and turn off AirDrop',
        applePayloadTypes: ['com.apple.webClip.managed', 'com.apple.screensaver', 'com.apple.applicationaccess'],
        forFleet,
      });
      return configuration.systemPrompt;
    };

    it('marks a key that only works on supervised devices', async function() {
      assert.match(await schemaFor(false), /allowAirDrop\[only iOS, macOS, visionOS; iOS supervised; visionOS supervised\]/);
    });

    it('says what to do with a key that needs supervision only when the instructions say the devices are not supervised', async function() {
      let configurationFor = async (profileType, naturalLanguageInstructions)=>{
        return await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType, naturalLanguageInstructions });
      };
      for (let instructions of ['Turn off Genmoji on our BYOD iPhones', 'Block AirDrop on iPads that aren’t supervised', 'Disable the camera on unsupervised iPhones', 'Block AirDrop on personally-owned phones']) {
        let configuration = await configurationFor('ddm', instructions);
        assert.match(configuration.systemPrompt, /When the instructions say the devices are not supervised/, instructions);
        assert.strictEqual(configuration.systemPromptIsTheSameForEveryRequest, false, instructions);
      }
      for (let instructions of ['Turn off Genmoji', 'Block AirDrop on our supervised iPhones']) {
        let configuration = await configurationFor('ddm', instructions);
        assert.doesNotMatch(configuration.systemPrompt, /When the instructions say the devices are not supervised/, instructions);
        assert.strictEqual(configuration.systemPromptIsTheSameForEveryRequest, true, instructions);
      }
    });

    it('marks a payload type that a Mac only installs on one channel, when Fleet asks', async function() {
      let fleetSchema = await schemaFor(true);
      assert.match(fleetSchema, /^com\.apple\.webClip\.managed {2}\[[^\]]*\] {2}\(on macOS: user channel only\)$/m);
      assert.match(fleetSchema, /^com\.apple\.screensaver {2}\[[^\]]*\] {2}\(on macOS: device channel only\)$/m);
      assert.doesNotMatch(await schemaFor(false), /\(on macOS: (user|device) channel only\)/);
    });

  });

  describe('the Windows CSP reference', function() {

    it('leaves out the CSPs a profile must not write, even when the lookup names them', async function() {
      windowsAreasTheLookupNames = ['AppLocker CSP', 'DMClient CSP', 'Storage'];
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'csp', naturalLanguageInstructions: 'Block notepad.exe with AppLocker' });
      assert.deepStrictEqual(_.intersection(configuration.windowsCspAreasProvided, windowsAreasTheLookupNames), ['Storage']);
      assert.doesNotMatch(configuration.systemPrompt, /\/MSFT\/(AppLocker|DMClient)\//);
    });

    it('includes the radio switch when the lookup only finds Bluetooth discovery and pairing', async function() {
      windowsAreasTheLookupNames = ['Bluetooth'];
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'csp', naturalLanguageInstructions: 'Block USB storage and disable Bluetooth' });
      assert(configuration.windowsCspAreasProvided.includes('Connectivity'));
      assert.match(configuration.systemPrompt, /AllowBluetooth int 0=Disallow Bluetooth/);
      assert.match(configuration.systemPrompt, /Connectivity\/AllowBluetooth to 0/);
    });

    it('keeps the unrestricted fallback and radio guidance when no Windows areas are found', async function() {
      windowsAreasTheLookupNames = [];
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'csp', naturalLanguageInstructions: 'Disable Bluetooth and require a PIN to unlock the device' });
      assert.deepStrictEqual(configuration.windowsCspAreasProvided, []);
      assert.match(configuration.systemPrompt, /Connectivity\/AllowBluetooth to 0/);
      assert.doesNotMatch(configuration.systemPrompt, /the nodes for this request are provided below/);
    });

    it('recognizes bt:off even when the lookup only finds the other settings', async function() {
      windowsAreasTheLookupNames = ['DeviceLock'];
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'csp', naturalLanguageInstructions: 'firewall:on; bt:off; idle-lock:600s' });
      assert(configuration.windowsCspAreasProvided.includes('Connectivity'));
    });

    it('distinguishes pairing restrictions from disabling the radio without duplicating Connectivity', async function() {
      windowsAreasTheLookupNames = ['Bluetooth', 'Connectivity'];
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'csp', naturalLanguageInstructions: 'Disable Bluetooth pairing only' });
      assert.strictEqual(configuration.windowsCspAreasProvided.filter((area)=>{ return area === 'Connectivity'; }).length, 1);
      assert.match(configuration.systemPrompt, /Do not turn off the radio when only discovery or pairing is restricted/);
    });

    it('gives the account lockout format, and keeps the failed-attempt limit for wiping the device', async function() {
      windowsAreasTheLookupNames = ['DeviceLock'];
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'csp', naturalLanguageInstructions: 'Lock the account after 5 failed sign-in attempts' });
      assert.match(configuration.systemPrompt, /AccountLockoutPolicy's value is exactly AccountLockoutDuration:<minutes>, AccountLockoutThreshold:<attempts>, ResetAccountLockoutCounterAfter:<minutes>/);
      assert.match(configuration.systemPrompt, /Never use MaxDevicePasswordFailedAttempts for it/);
      assert.match(configuration.systemPrompt, /a duration other than 0 to be at least the reset time[^\n]* the reset time is never 0/);
      assert.match(configuration.systemPrompt, /Never change a number the request gives, even when the request's own duration is shorter than its reset time/);
    });

    it('shows the fragment an ADMX-backed policy takes, and marks one whose <data> ids are not known', async function() {
      windowsAreasTheLookupNames = ['ADMX_ControlPanelDisplay', 'MSSLegacy'];
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'csp', naturalLanguageInstructions: 'screen saver timeout 10 minutes' });
      assert.match(configuration.systemPrompt, /^ {2}CPL_Personalization_ScreenSaverTimeOut chr @User <enabled\/><data id="ScreenSaverTimeOutFreqSpin" value="\{number 0-599940: Seconds:\}"\/> -- /m);
      assert.match(configuration.systemPrompt, /^ {2}CPL_Personalization_NoDesktopBackgroundUI chr @User <enabled\/> -- /m);
      assert.match(configuration.systemPrompt, /^ {2}IPSourceRoutingProtectionLevel chr admx -- /m);
      assert.match(configuration.systemPrompt, /Encode each value by the kind its placeholder names/);
    });

    it('shows which ADMX lists name their entries by value', async function() {
      windowsAreasTheLookupNames = ['ADMX_ErrorReporting', 'DeviceInstallation'];
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'csp', naturalLanguageInstructions: 'Exclude notepad.exe from error reporting' });
      assert.match(configuration.systemPrompt, /<data id="WerExlusionList" value="\{list of value,value: List of applications to be excluded\}"\/>/);
      assert.match(configuration.systemPrompt, /<data id="DeviceInstall_Classes_Deny_List" value="\{list: /);
      assert.match(configuration.systemPrompt, /for a list of value,value, name each entry by its own value/);
    });

    it('shows a text element\'s max length', async function() {
      windowsAreasTheLookupNames = ['BitLocker CSP'];
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'csp', naturalLanguageInstructions: 'Show a help desk number on the BitLocker recovery screen' });
      assert.match(configuration.systemPrompt, /<data id="RecoveryMessage_Input" value="\{text max 900: Custom recovery message option:\}"\/><data id="RecoveryUrl_Input" value="\{text max 500: Custom recovery URL option:\}"\/>/);
    });

    it('says a time server needs the NTP sync type, whose default ignores it', async function() {
      windowsAreasTheLookupNames = ['ADMX_W32Time'];
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'csp', naturalLanguageInstructions: 'Set the NTP time server to pool.ntp.org' });
      assert.match(configuration.systemPrompt, /A request that names a time server sets W32TIME_Type to NTP/);
    });

    it('marks the ADMX elements that have no default to be filled in with', async function() {
      windowsAreasTheLookupNames = ['MozillaFirefox~Policy~firefox~Homepage'];
      let configuration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'csp', naturalLanguageInstructions: 'Set the Firefox homepage to https://example.com' });
      assert.match(configuration.systemPrompt, /<data id="HomepageURL" value="\{text: URL:\}"\/>\*<data id="HomepageLocked" value="\{boolean: Don't allow the homepage to be changed\.\}"\/> -- /);
      assert.match(configuration.systemPrompt, /drop the rest, which are set to their Group Policy defaults/);
    });

  });

  describe('refuses a Windows profile that writes to a CSP the reference leaves out', function() {

    it('when written from commands', async function() {
      generationOutcomes = [{ profileFilename: 'block-notepad.xml', deliveryNotes: '', commands: [{ verb: 'Replace', locURI: './Vendor/MSFT/AppLocker/ApplicationLaunchRestrictions/Notepad/EXE/Policy', data: '<RuleCollection Type="Exe" EnforcementMode="Enabled"/>' }] }];
      let result = await generate('csp');
      assert.strictEqual(result.couldNotGenerateProfile, true);
      assert.match(result.reasonWhyAProfileCouldNotBeGenerated, /^AppLocker rules can't be generated here\./);
    });

    it('when the model wrote the profile itself', async function() {
      generationOutcomes = [responseWith('<Replace><Item><Meta><Format xmlns="syncml:metinf">int</Format></Meta><Target><LocURI>./Vendor/MSFT/DMClient/Provider/MS%20DM%20Server/Poll/IntervalForRemainingScheduledRetries</LocURI></Target><Data>5</Data></Item></Replace>')];
      let result = await generate('csp');
      assert.strictEqual(result.couldNotGenerateProfile, true);
      assert.match(result.reasonWhyAProfileCouldNotBeGenerated, /^The DMClient CSP can't be written here\./);
    });

    it('whatever whitespace its LocURI tag carries', async function() {
      generationOutcomes = [responseWith('<Replace><Item><Meta><Format xmlns="syncml:metinf">chr</Format></Meta><Target><LocURI >./Vendor/MSFT/AppLocker/ApplicationLaunchRestrictions/Notepad/EXE/Policy</LocURI></Target><Data>x</Data></Item></Replace>')];
      let result = await generate('csp');
      assert.strictEqual(result.couldNotGenerateProfile, true);
      assert.match(result.reasonWhyAProfileCouldNotBeGenerated, /^AppLocker rules can't be generated here\./);
    });

    it('but not for a LocURI quoted in a value', async function() {
      generationOutcomes = [{ profileFilename: 'sign-in-message.xml', deliveryNotes: '', commands: [{ verb: 'Replace', locURI: './Device/Vendor/MSFT/Policy/Config/LocalPoliciesSecurityOptions/InteractiveLogon_MessageTextForUsersAttemptingToLogOn', data: 'Ask IT before changing <LocURI>./Vendor/MSFT/AppLocker/ApplicationLaunchRestrictions</LocURI>.' }] }];
      let result = await generate('csp');
      assert.strictEqual(result.couldNotGenerateProfile, false);
    });

  });

  describe('notes the Windows nodes that may do nothing', function() {

    let policy = (locUri, format, data)=>{
      return `<Replace><Item><Meta><Format xmlns="syncml:metinf">${format}</Format></Meta><Target><LocURI>${locUri}</LocURI></Target><Data>${data}</Data></Item></Replace>`;
    };
    const STORE_NOTE = 'Turning off the Microsoft Store works only on Windows Enterprise, Education, and IoT Enterprise. On Windows Pro, the Store stays available, and blocking it there takes an AppLocker rule.';

    it('naming each deprecated node once, after the model\'s own note', async function() {
      generationOutcomes = [{ profileFilename: 'store.xml', deliveryNotes: 'A note from the model.', commands: [
        { verb: 'Replace', locURI: './Device/Vendor/MSFT/Policy/Config/ApplicationManagement/AllowStore', data: 0 },
        { verb: 'Replace', locURI: './User/Vendor/MSFT/Policy/Config/WindowsAI/TurnOffWindowsCopilot', data: 1 },
        { verb: 'Replace', locURI: './Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera', data: 0 },
        { verb: 'Replace', locURI: './Device/Vendor/MSFT/Policy/Config/ApplicationManagement/AllowStore', data: 0 },
      ] }];
      let result = await generate('csp');
      assert.strictEqual(result.generatedProfile.deliveryNotes, 'A note from the model. Microsoft has deprecated ApplicationManagement/AllowStore and WindowsAI/TurnOffWindowsCopilot, so they may have no effect on current versions of Windows.');
    });

    it('when the model wrote the profile itself', async function() {
      generationOutcomes = [responseWith(policy('./User/Vendor/MSFT/Policy/Config/WindowsAI/TurnOffWindowsCopilot', 'int', 1) + policy('./Device/Vendor/MSFT/Policy/Config/ADMX_WindowsStore/RemoveWindowsStore_2', 'chr', '&lt;enabled/&gt;'))];
      let result = await generate('csp');
      assert.strictEqual(result.generatedProfile.deliveryNotes, `Microsoft has deprecated WindowsAI/TurnOffWindowsCopilot, so it may have no effect on current versions of Windows. ${STORE_NOTE}`);
    });

    it('that turning off the Store does nothing on Windows Pro, in either scope', async function() {
      for (let locURI of ['./Device/Vendor/MSFT/Policy/Config/ADMX_WindowsStore/RemoveWindowsStore_2', './User/Vendor/MSFT/Policy/Config/ADMX_WindowsStore/RemoveWindowsStore_1']) {
        generationOutcomes = [{ profileFilename: 'store.xml', deliveryNotes: '', commands: [{ verb: 'Replace', locURI, data: '<enabled/>' }] }];
        assert.strictEqual((await generate('csp')).generatedProfile.deliveryNotes, STORE_NOTE);
      }
    });

    it('naming a <data> id Windows\' ADMX template for the policy does not define', async function() {
      generationOutcomes = [{ profileFilename: 'screen-saver.xml', deliveryNotes: '', commands: [
        { verb: 'Replace', locURI: './User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut', data: '<enabled/><data id="ScreenSaverTimeOutPrompt" value="600"/>' },
        { verb: 'Replace', locURI: './User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_SetScreenSaver', data: '<enabled/><data id="ScreenSaverFilename" value="scrnsave.scr"/>' },
      ] }];
      assert.strictEqual((await generate('csp')).generatedProfile.deliveryNotes, 'Check the <data> id ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut: ScreenSaverTimeOutPrompt: not in Windows\' ADMX templates, so the device will reject its policy.');
    });

    it('naming a <data> id the model escaped rather than wrapped in CDATA', async function() {
      generationOutcomes = [responseWith(policy('./User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut', 'chr', '&lt;enabled/&gt;&lt;data id=&quot;ScreenSaverTimeOutPolicy_Value&quot; value=&quot;600&quot;/&gt;'))];
      assert.strictEqual((await generate('csp')).generatedProfile.deliveryNotes, 'Check the <data> id ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut: ScreenSaverTimeOutPolicy_Value: not in Windows\' ADMX templates, so the device will reject its policy.');
    });

    it('naming a <data> id whatever its attributes\' order, quotes, or spacing', async function() {
      generationOutcomes = [{ profileFilename: 'screen-saver.xml', deliveryNotes: '', commands: [
        { verb: 'Replace', locURI: './User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut', data: '<enabled/><data value="600" id=\'ScreenSaverTimeOutPrompt\'/>' },
        { verb: 'Replace', locURI: './User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_SetScreenSaver', data: '<enabled/><data id = "ScreenSaverFilename_Name" value="scrnsave.scr"/>' },
      ] }];
      assert.strictEqual((await generate('csp')).generatedProfile.deliveryNotes, 'Check the <data> ids ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut: ScreenSaverTimeOutPrompt, ADMX_ControlPanelDisplay/CPL_Personalization_SetScreenSaver: ScreenSaverFilename_Name: not in Windows\' ADMX templates, so the device will reject their policies.');
    });

    it('naming a <data> id on an ADMX-backed policy that Windows\' templates leave out', async function() {
      generationOutcomes = [{ profileFilename: 'source-routing.xml', deliveryNotes: '', commands: [
        { verb: 'Replace', locURI: './Device/Vendor/MSFT/Policy/Config/MSSLegacy/IPSourceRoutingProtectionLevel', data: '<enabled/><data id="DisableIPSourceRoutingProtection" value="2"/>' },
      ] }];
      assert.strictEqual((await generate('csp')).generatedProfile.deliveryNotes, 'Check the <data> id MSSLegacy/IPSourceRoutingProtectionLevel: DisableIPSourceRoutingProtection: its policy isn\'t in Windows\' ADMX templates, so it couldn\'t be checked.');
    });

    it('but not for nodes that do what they say', async function() {
      generationOutcomes = [{ profileFilename: 'store.xml', deliveryNotes: '', commands: [
        { verb: 'Replace', locURI: './Device/Vendor/MSFT/Policy/Config/ADMX_WindowsStore/RemoveWindowsStore_2', data: '<disabled/>' },
        { verb: 'Replace', locURI: './Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera', data: 0 },
        { verb: 'Replace', locURI: './Device/Vendor/MSFT/Policy/Config/MSSLegacy/IPSourceRoutingProtectionLevel', data: '<disabled/>' },
      ] }];
      assert.strictEqual((await generate('csp')).generatedProfile.deliveryNotes, '');
    });

  });

  describe('fills in the ADMX elements an enabled policy leaves out', function() {

    let policy = (locUri, data)=>{
      return `<Replace><Item><Meta><Format xmlns="syncml:metinf">chr</Format></Meta><Target><LocURI>${locUri}</LocURI></Target><Data>${data}</Data></Item></Replace>`;
    };
    const FIREFOX_HOMEPAGE_URL = './Device/Vendor/MSFT/Policy/Config/MozillaFirefox~Policy~firefox~Homepage/HomepageURL';
    const NTP_CLIENT = './Device/Vendor/MSFT/Policy/Config/ADMX_W32Time/W32TIME_POLICY_CONFIGURE_NTPCLIENT';

    it('with the default of a template\'s policy, naming no default that changes nothing', async function() {
      generationOutcomes = [responseWith(policy(FIREFOX_HOMEPAGE_URL, '<![CDATA[<enabled/><data id="HomepageURL" value="https://example.com"/>]]>'))];
      let result = await generate('csp', true, 'Set the Firefox homepage to https://example.com');
      assert.match(result.generatedProfile.profile, /<!\[CDATA\[<enabled\/><data id="HomepageURL" value="https:\/\/example\.com"\/><data id="HomepageLocked" value="false"\/>\]\]>/);
      assert.doesNotMatch(result.generatedProfile.deliveryNotes, /Group Policy default/);
    });

    it('naming each default that sets something, by its label for a choice', async function() {
      generationOutcomes = [{ profileFilename: 'ntp.xml', deliveryNotes: '', commands: [
        { verb: 'Replace', locURI: NTP_CLIENT, data: '<enabled/><data id="W32TIME_NtpServer" value="time.windows.com,0x9"/>' },
      ] }];
      let result = await generate('csp');
      assert.match(result.generatedProfile.profile, /<data id="W32TIME_NtpServer" value="time\.windows\.com,0x9"\/><data id="W32TIME_Type" value="NT5DS"\/><data id="W32TIME_CrossSiteSyncFlags" value="2"\/>/);
      assert.strictEqual(result.generatedProfile.deliveryNotes, 'Windows rejects an ADMX policy that leaves out any of its values, so the ones not asked for are set to their Group Policy defaults: W32TIME_Type = NT5DS, W32TIME_CrossSiteSyncFlags = 2, W32TIME_ResolvePeerBackoffMinutes = 15, W32TIME_ResolvePeerBackoffMaxTimes = 7, W32TIME_SpecialPollInterval = 1024, W32TIME_NtpClientEventLogFlags = 0.');
    });

    it('escaping what it adds to a fragment the model escaped rather than wrapped in CDATA', async function() {
      generationOutcomes = [responseWith(policy(FIREFOX_HOMEPAGE_URL, '&lt;enabled/&gt;&lt;data id=&quot;HomepageURL&quot; value=&quot;https://example.com&quot;/&gt;'))];
      let result = await generate('csp', true, 'Set the Firefox homepage to https://example.com');
      assert.match(result.generatedProfile.profile, /value=&quot;https:\/\/example\.com&quot;\/&gt;&lt;data id="HomepageLocked" value="false"\/&gt;<\/Data>/);
    });

    it('and names an element with no default for the admin to add', async function() {
      generationOutcomes = [{ profileFilename: 'lock-screen.xml', deliveryNotes: '', commands: [
        { verb: 'Replace', locURI: './Device/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_ForceDefaultLockScreen', data: '<enabled/><data id="LockScreenOverlaysDisabled" value="true"/>' },
      ] }];
      let result = await generate('csp');
      assert.doesNotMatch(result.generatedProfile.profile, /LockScreenImage/);
      assert.strictEqual(result.generatedProfile.deliveryNotes, 'Add the <data> element ADMX_ControlPanelDisplay/CPL_Personalization_ForceDefaultLockScreen: LockScreenImage: it has no default, and the device rejects an ADMX policy that leaves one out.');
    });

    it('but not to a policy that is complete, disabled, or names an id it does not define', async function() {
      let complete = policy(FIREFOX_HOMEPAGE_URL, '<![CDATA[<enabled/><data id="HomepageURL" value="https://example.com"/><data id="HomepageLocked" value="true"/>]]>');
      let disabled = policy(NTP_CLIENT, '<![CDATA[<disabled/>]]>');
      let misnamed = policy('./User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut', '<![CDATA[<enabled/><data id="ScreenSaverTimeOutPrompt" value="600"/>]]>');
      generationOutcomes = [responseWith(complete + disabled + misnamed)];
      let result = await generate('csp', true, 'Set the Firefox homepage to https://example.com');
      assert.match(result.generatedProfile.profile, /value="true"\/>\]\]>/);
      assert.match(result.generatedProfile.profile, /<!\[CDATA\[<disabled\/>\]\]>/);
      assert.match(result.generatedProfile.profile, /value="600"\/>\]\]>/);
      assert.doesNotMatch(result.generatedProfile.deliveryNotes, /Group Policy default|Add the <data>/);
    });

  });

  describe('keeps links out of a decline reason', function() {

    for (let [reason, expected] of [
      ['Edge has no CSP nodes. See https://learn.microsoft.com/en-us/deployedge/ for its ADMX templates.', 'Edge has no CSP nodes. See for its ADMX templates.'],
      ['Use the [Edge ADMX templates](https://learn.microsoft.com/deployedge) instead.', 'Use the Edge ADMX templates instead.'],
      ['No such setting (www.example.com).', 'No such setting.'],
      ['No such setting.', 'No such setting.'],
      ['Installing Chrome takes a software package, not a .mobileconfig payload.', 'Installing Chrome takes a software package, not a .mobileconfig payload.'],
      ['Deploy a .pkg (https://fleetdm.com/docs) , not a .plist file.', 'Deploy a .pkg, not a .plist file.'],
    ]) {
      it(JSON.stringify(reason), async function() {
        generationOutcomes = [{ couldNotGenerateProfile: true, reasonWhyAProfileCouldNotBeGenerated: reason }];
        let result = await generate('csp');
        assert.strictEqual(result.couldNotGenerateProfile, true);
        assert.strictEqual(result.reasonWhyAProfileCouldNotBeGenerated, expected);
      });
    }

  });

  describe('scopes a user-channel-only declaration to the user', function() {

    let calDav = JSON.stringify({ Type: 'com.apple.configuration.account.caldav', Identifier: 'caldav', Payload: { HostName: 'cal.acme.example' } });

    it('when Fleet asks', async function() {
      generationOutcomes = [responseWith(calDav)];
      let result = await generate('ddm', true);
      assert.strictEqual(JSON.parse(result.generatedProfile.profile).PayloadScope, 'User');
      assert.match(result.generatedProfile.deliveryNotes, /label/);
      assert.match(result.generatedProfile.deliveryNotes, /user channel/);
      assert.match(result.generatedProfile.deliveryNotes, /one user per Mac/);
    });

    it('with who gets it and how to scope it, when the model only names the channel', async function() {
      generationOutcomes = [_.extend(responseWith(calDav), { deliveryNotes: 'Install this through the user channel.' })];
      let result = await generate('ddm', true);
      assert.match(result.generatedProfile.deliveryNotes, /one user per Mac/);
      assert.match(result.generatedProfile.deliveryNotes, /label/);
    });

    it('in place of another scope, which would deliver it to the device channel', async function() {
      generationOutcomes = [responseWith(JSON.stringify(Object.assign(JSON.parse(calDav), { PayloadScope: 'System' })))];
      let result = await generate('ddm', true);
      assert.strictEqual(JSON.parse(result.generatedProfile.profile).PayloadScope, 'User');
    });

    it('but not when the request names only iPhones or iPads, where Fleet fails a User-scoped declaration', async function() {
      generationOutcomes = [responseWith(calDav)];
      let result = await generate('ddm', true, 'Add our CardDAV server cal.acme.example on iPhones');
      assert.strictEqual(JSON.parse(result.generatedProfile.profile).PayloadScope, undefined);
      assert.doesNotMatch(result.generatedProfile.deliveryNotes || '', /label/);
    });

    it('but not otherwise', async function() {
      generationOutcomes = [responseWith(calDav)];
      let result = await generate('ddm');
      assert.strictEqual(JSON.parse(result.generatedProfile.profile).PayloadScope, undefined);
    });

  });

  describe('scopes a .mobileconfig with a user-channel-only payload to the user', function() {

    let webClip = { payloadType: 'com.apple.webClip.managed', settings: { URL: 'https://help.example.com', Label: 'IT Help' } };
    let settingsResponse = (payloads, profileSettings = {})=>{
      return { profileFilename: 'web-clip.mobileconfig', profileDisplayName: 'IT Help Web Clip', deliveryNotes: '', profileSettings, payloads };
    };
    let payloadScopeOf = (result)=>{
      let match = result.generatedProfile.profile.match(/<key>PayloadScope<\/key>\s*<string>([^<]*)<\/string>/);
      return match ? match[1] : undefined;
    };

    it('when Fleet asks', async function() {
      generationOutcomes = [settingsResponse([webClip])];
      let result = await generate('mobileconfig', true, 'Add a web clip for our IT help portal for every user on our Macs');
      assert.strictEqual(result.couldNotGenerateProfile, false, result.reasonWhyAProfileCouldNotBeGenerated);
      assert.strictEqual(payloadScopeOf(result), 'User');
      assert.match(result.generatedProfile.deliveryNotes, /one user per Mac/);
      assert.match(result.generatedProfile.deliveryNotes, /label/);
    });

    it('in place of another scope, beside a payload that installs on either channel', async function() {
      generationOutcomes = [settingsResponse([webClip, { payloadType: 'com.apple.applicationaccess', settings: { allowCamera: false } }], { PayloadScope: 'System' })];
      let result = await generate('mobileconfig', true);
      assert.strictEqual(payloadScopeOf(result), 'User');
    });

    it('but not when the request names only iPhones or iPads, where a web clip installs on the device channel', async function() {
      generationOutcomes = [settingsResponse([webClip])];
      let result = await generate('mobileconfig', true, 'Add a web clip for our IT help portal on iPhones');
      assert.strictEqual(payloadScopeOf(result), undefined);
      assert.doesNotMatch(result.generatedProfile.deliveryNotes || '', /label/);
    });

    it('but not for the profile generator page', async function() {
      generationOutcomes = [settingsResponse([webClip])];
      let result = await generate('mobileconfig');
      assert.strictEqual(payloadScopeOf(result), undefined);
    });

    it('and fails a profile that also has a payload Apple only installs on the device channel', async function() {
      generationOutcomes = [settingsResponse([webClip, { payloadType: 'com.apple.screensaver', settings: { moduleName: 'Flurry', idleTime: 600 } }])];
      let result = await generate('mobileconfig', true);
      assert.strictEqual(result.couldNotGenerateProfile, true);
      assert.strictEqual(result.reasonWhyAProfileCouldNotBeGenerated, 'On a Mac, Apple installs Web Clip only for one user and Screensaver only for the whole Mac, so they can\'t share a profile. Generate each one on its own.');
    });

    it('and fails one with com.apple.MCX settings from an entry Apple only installs on the device channel', async function() {
      generationOutcomes = [settingsResponse([webClip, { payloadType: 'com.apple.MCX', settings: { timeServer: 'time.example.com' } }])];
      let result = await generate('mobileconfig', true);
      assert.strictEqual(result.couldNotGenerateProfile, true);
      assert.strictEqual(result.reasonWhyAProfileCouldNotBeGenerated, 'On a Mac, Apple installs Web Clip only for one user and Time Server only for the whole Mac, so they can\'t share a profile. Generate each one on its own.');
    });

    it('with who gets it and how to scope it, when the model only names the channel', async function() {
      generationOutcomes = [_.extend(settingsResponse([webClip]), { deliveryNotes: 'Install this through the user channel.' })];
      let result = await generate('mobileconfig', true);
      assert.match(result.generatedProfile.deliveryNotes, /one user per Mac/);
      assert.match(result.generatedProfile.deliveryNotes, /label/);
    });

  });

  describe('notes what a Chrome homepage needs to take effect', function() {

    let chromeStartupPolicy = (name, data, recommended = false)=>{
      let area = recommended ? 'googlechrome_recommended~Startup_recommended' : 'googlechrome~Startup';
      return `<Replace><Item><Meta><Format xmlns="syncml:metinf">chr</Format></Meta><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/GoogleChrome~Policy~${area}/${name}${recommended ? '_recommended' : ''}</LocURI></Target><Data><![CDATA[${data}]]></Data></Item></Replace>`;
    };
    let homepageLocation = chromeStartupPolicy('HomepageLocation', '<enabled/><data id="HomepageLocation" value="https://fleetdm.com"/>');
    let generateWindows = async (profile, deliveryNotes = '')=>{
      generationOutcomes = [Object.assign(responseWith(profile), { deliveryNotes })];
      return await generate('csp', true, 'Set the Google Chrome homepage to https://fleetdm.com');
    };

    it('when the profile only sets the homepage URL', async function() {
      let result = await generateWindows(homepageLocation);
      assert.match(result.generatedProfile.deliveryNotes, /disable HomepageIsNewTabPage/);
      assert.match(result.generatedProfile.deliveryNotes, /enable ShowHomeButton/);
      assert.match(result.generatedProfile.deliveryNotes, /RestoreOnStartupURLs/);
    });

    it('naming only what is missing', async function() {
      let result = await generateWindows(homepageLocation + chromeStartupPolicy('HomepageIsNewTabPage', '<disabled/>'));
      assert.doesNotMatch(result.generatedProfile.deliveryNotes, /HomepageIsNewTabPage/);
      assert.match(result.generatedProfile.deliveryNotes, /enable ShowHomeButton/);
    });

    it('for the recommended homepage too', async function() {
      let result = await generateWindows(chromeStartupPolicy('HomepageLocation', '<enabled/><data id="HomepageLocation" value="https://fleetdm.com"/>', true));
      assert.match(result.generatedProfile.deliveryNotes, /disable HomepageIsNewTabPage/);
    });

    it('but not when the profile sets everything', async function() {
      let result = await generateWindows(homepageLocation +
        chromeStartupPolicy('HomepageIsNewTabPage', '<disabled/>') +
        chromeStartupPolicy('ShowHomeButton', '<enabled/>') +
        chromeStartupPolicy('RestoreOnStartup', '<enabled/><data id="RestoreOnStartup" value="4"/>') +
        chromeStartupPolicy('RestoreOnStartupURLs', '<enabled/><data id="RestoreOnStartupURLsDesc" value="1&#xF000;https://fleetdm.com"/>'));
      assert.doesNotMatch(result.generatedProfile.deliveryNotes, /HomepageIsNewTabPage|ShowHomeButton|RestoreOnStartup/);
    });

    it('when startup does not open the URLs', async function() {
      let homeButtonShown = homepageLocation + chromeStartupPolicy('HomepageIsNewTabPage', '<disabled/>') + chromeStartupPolicy('ShowHomeButton', '<enabled/>');
      for (let startup of [
        chromeStartupPolicy('RestoreOnStartup', '<enabled/><data id="RestoreOnStartup" value="1"/>') + chromeStartupPolicy('RestoreOnStartupURLs', '<enabled/><data id="RestoreOnStartupURLsDesc" value="1&#xF000;https://fleetdm.com"/>'),
        chromeStartupPolicy('RestoreOnStartup', '<enabled/><data id="RestoreOnStartup" value="4"/>'),
      ]) {
        let result = await generateWindows(homeButtonShown + startup);
        assert.match(result.generatedProfile.deliveryNotes, /RestoreOnStartupURLs/);
        assert.match(result.generatedProfile.deliveryNotes, /\bRestoreOnStartup to 4\b/);
        assert.doesNotMatch(result.generatedProfile.deliveryNotes, /ShowHomeButton/);
      }
    });

    it('going by the mandatory policy when its recommended twin differs, in either order', async function() {
      let mandatoryOn = chromeStartupPolicy('HomepageIsNewTabPage', '<enabled/>');
      let recommendedOff = chromeStartupPolicy('HomepageIsNewTabPage', '<disabled/>', true);
      for (let pair of [mandatoryOn + recommendedOff, recommendedOff + mandatoryOn]) {
        let result = await generateWindows(homepageLocation + pair);
        assert.match(result.generatedProfile.deliveryNotes, /disable HomepageIsNewTabPage/);
      }
    });

    it('even when the model mentions the New Tab page for something else', async function() {
      let result = await generateWindows(homepageLocation, 'Startup opens the New Tab page unless RestoreOnStartup is set.');
      assert.match(result.generatedProfile.deliveryNotes, /disable HomepageIsNewTabPage/);
    });

    it('but not when the model already explained it', async function() {
      let modelNote = 'Chrome uses the New Tab page as the homepage unless HomepageIsNewTabPage is disabled.';
      let result = await generateWindows(homepageLocation, modelNote);
      assert.strictEqual(result.generatedProfile.deliveryNotes.split('HomepageIsNewTabPage').length - 1, 1);
      // The rest still applies.
      assert.match(result.generatedProfile.deliveryNotes, /enable ShowHomeButton/);
      assert.match(result.generatedProfile.deliveryNotes, /RestoreOnStartupURLs/);
    });

    it('but not when the homepage policy is disabled', async function() {
      let result = await generateWindows(chromeStartupPolicy('HomepageLocation', '<disabled/>'));
      assert.doesNotMatch(result.generatedProfile.deliveryNotes || '', /HomepageIsNewTabPage/);
    });

  });

  describe('notes which set of password nodes a Windows profile used', function() {

    let deviceLockPolicy = (name, data)=>{
      return `<Replace><Item><Meta><Format xmlns="syncml:metinf">int</Format></Meta><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/DeviceLock/${name}</LocURI></Target><Data>${data}</Data></Item></Replace>`;
    };
    let generateWindows = async (profile, deliveryNotes = '')=>{
      generationOutcomes = [Object.assign(responseWith(profile), { deliveryNotes })];
      return await generate('csp', false, 'Require passwords to be at least 10 characters long');
    };

    it('for the account password policy, after the model\'s own note', async function() {
      let result = await generateWindows(deviceLockPolicy('MinimumPasswordLength', 10) + deviceLockPolicy('PasswordComplexity', 1), 'A note from the model.');
      assert.match(result.generatedProfile.deliveryNotes, /^A note from the model\. These are Windows' password policy settings for user accounts/);
      assert.match(result.generatedProfile.deliveryNotes, /Windows 11, version 22H2 or 23H2 with KB5053657/);
      assert.match(result.generatedProfile.deliveryNotes, /ask for the device lock's password settings/);
    });

    it('for the device lock\'s password rules', async function() {
      let result = await generateWindows(`<Atomic>${deviceLockPolicy('DevicePasswordEnabled', 0)}${deviceLockPolicy('MinDevicePasswordLength', 10)}</Atomic>`);
      assert.match(result.generatedProfile.deliveryNotes, /^These are the device lock's password settings/);
      assert.match(result.generatedProfile.deliveryNotes, /ask for an account password policy/);
    });

    it('for the device lock\'s password rules asked for as a PIN, offering Windows Hello for Business instead of the account policy', async function() {
      generationOutcomes = [responseWith(`<Atomic>${deviceLockPolicy('DevicePasswordEnabled', 0)}${deviceLockPolicy('MinDevicePasswordLength', 6)}</Atomic>`)];
      let result = await generate('csp', false, 'Require a 6 digit pin for unlock');
      assert.match(result.generatedProfile.deliveryNotes, /^These are the device lock's password settings/);
      assert.match(result.generatedProfile.deliveryNotes, /Windows Hello for Business PIN policy on devices joined to Microsoft Entra/);
      assert.match(result.generatedProfile.deliveryNotes, /ask again with your Entra tenant ID/);
      assert.doesNotMatch(result.generatedProfile.deliveryNotes, /account password policy/);
    });

    it('for both, without offering either as an alternative, when a profile sets both', async function() {
      let result = await generateWindows(`<Atomic>${deviceLockPolicy('DevicePasswordEnabled', 0)}${deviceLockPolicy('MinDevicePasswordLength', 6)}${deviceLockPolicy('PasswordComplexity', 1)}</Atomic>`);
      assert.match(result.generatedProfile.deliveryNotes, /^This profile sets both Windows' password policy for user accounts and the device lock's password settings/);
      assert.match(result.generatedProfile.deliveryNotes, /Windows 11, version 22H2 or 23H2 with KB5053657/);
      assert.match(result.generatedProfile.deliveryNotes, /every local account change its password at next sign-in/);
      assert.doesNotMatch(result.generatedProfile.deliveryNotes, /ask for/);
    });

    it('but not for device lock settings that have no account policy counterpart', async function() {
      let result = await generateWindows(`<Atomic>${deviceLockPolicy('DevicePasswordEnabled', 0)}${deviceLockPolicy('MaxInactivityTimeDeviceLock', 15)}</Atomic>`);
      assert.strictEqual(result.generatedProfile.deliveryNotes, '');
    });

    it('nor for a lookalike node name', async function() {
      let result = await generateWindows(deviceLockPolicy('MinimumPasswordLengthAudit', 12));
      assert.strictEqual(result.generatedProfile.deliveryNotes, '');
    });

  });

  describe('notes what a Windows profile does after failed sign-in attempts', function() {

    let deviceLockPolicy = (name, format, data)=>{
      return `<Replace><Item><Meta><Format xmlns="syncml:metinf">${format}</Format></Meta><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/DeviceLock/${name}</LocURI></Target><Data>${data}</Data></Item></Replace>`;
    };
    let accountLockout = (data)=>{
      return deviceLockPolicy('AccountLockoutPolicy', 'chr', data);
    };
    let generateWindows = async (profile, deliveryNotes = '')=>{
      generationOutcomes = [Object.assign(responseWith(profile), { deliveryNotes })];
      return await generate('csp', false, 'Lock the account after 5 failed sign-in attempts');
    };

    it('listing the account lockout values, after the model\'s own note', async function() {
      let result = await generateWindows(accountLockout('AccountLockoutDuration:15, AccountLockoutThreshold:5, ResetAccountLockoutCounterAfter:15'), 'A note from the model.');
      assert.match(result.generatedProfile.deliveryNotes, /^A note from the model\. Accounts lock for 15 minutes after 5 failed sign-in attempts, and the count of failed attempts goes back to 0 after 15 minutes without one\./);
      assert.match(result.generatedProfile.deliveryNotes, /Account lockout settings apply only on Windows 11, version 22H2 or 23H2 with KB5053657/);
      assert.match(result.generatedProfile.deliveryNotes, /Removing this profile doesn't turn account lockout off[\s\S]* set AccountLockoutThreshold to 0 in this profile instead\.$/);
    });

    it('saying when accounts stay locked until an administrator unlocks them', async function() {
      let result = await generateWindows(accountLockout('AccountLockoutDuration:0, AccountLockoutThreshold:3, ResetAccountLockoutCounterAfter:30'));
      assert.match(result.generatedProfile.deliveryNotes, /^Accounts lock until an administrator unlocks them after 3 failed sign-in attempts/);
    });

    it('saying when the profile turns account lockout off', async function() {
      let result = await generateWindows(accountLockout('AccountLockoutDuration:15, AccountLockoutThreshold:0, ResetAccountLockoutCounterAfter:15'));
      assert.match(result.generatedProfile.deliveryNotes, /^Account lockout is off/);
      assert.doesNotMatch(result.generatedProfile.deliveryNotes, /Removing this profile/);
    });

    it('alongside the note on the account password policy, without repeating the Windows versions', async function() {
      let result = await generateWindows(deviceLockPolicy('MinimumPasswordLength', 'int', 14) + accountLockout('AccountLockoutDuration:15, AccountLockoutThreshold:5, ResetAccountLockoutCounterAfter:15'));
      assert.match(result.generatedProfile.deliveryNotes, /^These are Windows' password policy settings for user accounts[\s\S]* Accounts lock for 15 minutes after 5 failed sign-in attempts[\s\S]* Account lockout has the same Windows requirement\./);
      assert.strictEqual(result.generatedProfile.deliveryNotes.match(/KB5053657/g).length, 1);
    });

    it('asking for a value outside the format or limits Windows takes to be checked', async function() {
      for (let data of [
        '<AccountLockoutThreshold>5</AccountLockoutThreshold>',
        'BadLogonAttempts=10',
        'AccountLockoutThreshold:5',
        'AccountLockoutDuration:15, AccountLockoutThreshold:1000, ResetAccountLockoutCounterAfter:15',
        'AccountLockoutDuration:15, AccountLockoutThreshold:5, ResetAccountLockoutCounterAfter:0',
      ]) {
        let result = await generateWindows(accountLockout(data));
        assert.match(result.generatedProfile.deliveryNotes, /^Check the value of AccountLockoutPolicy: Windows takes AccountLockoutDuration:<minutes>, AccountLockoutThreshold:<attempts>, ResetAccountLockoutCounterAfter:<minutes>[\s\S]* a duration of either 0, which keeps accounts locked until an administrator unlocks them, or 1 to 99999 minutes and at least the reset time\.$/, data);
        assert.doesNotMatch(result.generatedProfile.deliveryNotes, /Accounts lock/, data);
      }
    });

    it('naming the two ways to fix a duration shorter than the reset time, even with lockout off', async function() {
      for (let data of ['AccountLockoutDuration:5, AccountLockoutThreshold:5, ResetAccountLockoutCounterAfter:30', 'AccountLockoutDuration:5, AccountLockoutThreshold:0, ResetAccountLockoutCounterAfter:30']) {
        let result = await generateWindows(accountLockout(data));
        assert.strictEqual(result.generatedProfile.deliveryNotes, 'Change AccountLockoutPolicy before deploying it: Windows rejects a lockout duration (5 minutes) shorter than the reset time (30 minutes), so raise AccountLockoutDuration to at least 30 or lower ResetAccountLockoutCounterAfter to at most 5.', data);
      }
    });

    it('with the BitLocker recovery a failed-attempt limit forces on a PC, ahead of the model\'s own note', async function() {
      let result = await generateWindows(`<Atomic>${deviceLockPolicy('DevicePasswordEnabled', 'int', 0)}${deviceLockPolicy('MaxDevicePasswordFailedAttempts', 'int', 10)}</Atomic>`, 'A note from the model.');
      assert.match(result.generatedProfile.deliveryNotes, /^After 10 failed attempts to unlock it, a Windows PC restarts into BitLocker recovery[\s\S]* ask for an account lockout policy\. A note from the model\.$/);
    });

    it('but not when the failed-attempt limit is off', async function() {
      let result = await generateWindows(`<Atomic>${deviceLockPolicy('DevicePasswordEnabled', 'int', 0)}${deviceLockPolicy('MaxDevicePasswordFailedAttempts', 'int', 0)}</Atomic>`);
      assert.strictEqual(result.generatedProfile.deliveryNotes, '');
    });

  });

  describe('notes that a Windows Hello for Business profile applies only to its tenant', function() {

    let tenantId = 'AAAAAAAA-BBBB-4CCC-8DDD-EEEEEEEEEEEE';
    let pinComplexity = (locUriTenant, name, data)=>{
      return `<Replace><Item><Meta><Format xmlns="syncml:metinf">int</Format></Meta><Target><LocURI>./Device/Vendor/MSFT/PassportForWork/${locUriTenant}/Policies/PINComplexity/${name}</LocURI></Target><Data>${data}</Data></Item></Replace>`;
    };

    it('naming the tenant once, however many of its nodes the profile sets', async function() {
      generationOutcomes = [responseWith(pinComplexity(tenantId, 'MinimumPINLength', 6) + pinComplexity(tenantId, 'Digits', 1))];
      let result = await generate('csp', false, `Require a Windows Hello PIN of at least 6 digits for Entra tenant ${tenantId}`);
      assert.strictEqual(result.generatedProfile.deliveryNotes, `These Windows Hello for Business settings apply only to devices joined to the Microsoft Entra tenant ${tenantId.toLowerCase()}, so scope this profile to those devices.`);
    });

    it('but not for a PassportForWork node outside a tenant', async function() {
      generationOutcomes = [responseWith('<Replace><Item><Meta><Format xmlns="syncml:metinf">bool</Format></Meta><Target><LocURI>./Device/Vendor/MSFT/PassportForWork/Biometrics/FacialFeaturesUseEnhancedAntiSpoofing</LocURI></Target><Data>true</Data></Item></Replace>')];
      let result = await generate('csp', false, 'Require enhanced anti-spoofing for Windows Hello face recognition.');
      assert.strictEqual(result.generatedProfile.deliveryNotes, '');
    });

  });

  describe('notes that a wallpaper lock needs an image', function() {

    let userPolicy = (area, name, data)=>{
      return `<Replace><Item><Meta><Format xmlns="syncml:metinf">chr</Format></Meta><Target><LocURI>./User/Vendor/MSFT/Policy/Config/${area}/${name}</LocURI></Target><Data><![CDATA[${data}]]></Data></Item></Replace>`;
    };
    let wallpaperLock = userPolicy('ADMX_ControlPanelDisplay', 'CPL_Personalization_NoDesktopBackgroundUI', '<enabled/>');
    let desktopImageUrl = (data)=>{
      return `<Replace><Item><Meta><Format xmlns="syncml:metinf">chr</Format></Meta><Target><LocURI>./Vendor/MSFT/Personalization/DesktopImageUrl</LocURI></Target><Data>${data}</Data></Item></Replace>`;
    };
    let generateWindows = async (profile, deliveryNotes = '')=>{
      generationOutcomes = [Object.assign(responseWith(profile), { deliveryNotes })];
      return await generate('csp', true, 'Prevent users from changing the desktop wallpaper');
    };

    it('when the profile only locks it, after the model\'s own note', async function() {
      let result = await generateWindows(wallpaperLock, 'A note from the model.');
      assert.match(result.generatedProfile.deliveryNotes, /^A note from the model\. Users can still change the wallpaper/);
      assert.match(result.generatedProfile.deliveryNotes, /ADMX_Desktop\/Wallpaper/);
      assert.match(result.generatedProfile.deliveryNotes, /DesktopImageUrl/);
    });

    it('but not when the profile also sets an image, either way', async function() {
      for (let image of [userPolicy('ADMX_Desktop', 'Wallpaper', '<enabled/><data id="WallpaperName" value="C:\\Wallpaper\\corp.jpg"/>'), desktopImageUrl('https://example.com/wallpaper.jpg')]) {
        let result = await generateWindows(wallpaperLock + image);
        assert.doesNotMatch(result.generatedProfile.deliveryNotes, /Users can still change the wallpaper/);
      }
    });

    it('even when the image URL is blank', async function() {
      for (let blank of ['', '<![CDATA[ ]]>']) {
        let result = await generateWindows(wallpaperLock + desktopImageUrl(blank));
        assert.match(result.generatedProfile.deliveryNotes, /^Users can still change the wallpaper/, JSON.stringify(blank));
      }
    });

    it('even when the model\'s own note names one of the image settings', async function() {
      let result = await generateWindows(wallpaperLock, 'DesktopImageUrl is not needed for this profile.');
      assert.match(result.generatedProfile.deliveryNotes, /^DesktopImageUrl is not needed for this profile\. Users can still change the wallpaper/);
    });

    it('but not when the lock is disabled', async function() {
      let result = await generateWindows(userPolicy('ADMX_ControlPanelDisplay', 'CPL_Personalization_NoDesktopBackgroundUI', '<disabled/>'));
      assert.strictEqual(result.generatedProfile.deliveryNotes, '');
    });

  });

  describe('warns that a failed-attempt limit erases iPhones and iPads', function() {

    let passcodeDeclaration = (payload)=>{
      return JSON.stringify({ Type: 'com.apple.configuration.passcode.settings', Identifier: 'com.example.passcode', Payload: payload });
    };
    let passcodeSettings = (settings)=>{
      return { profileFilename: 'passcode.mobileconfig', profileDisplayName: 'Passcode', deliveryNotes: '', payloads: [{ payloadType: 'com.apple.mobiledevice.passwordpolicy', settings }] };
    };
    let warning = /^iPhones and iPads erase all of their data after 10 failed passcode attempts\. Macs lock instead\./;

    it('in a declaration, before the model\'s own note, whatever platforms the instructions name', async function() {
      generationOutcomes = [Object.assign(responseWith(passcodeDeclaration({ MinimumLength: 6, MaximumFailedAttempts: 10 })), { deliveryNotes: 'Devices lock out after 10 incorrect attempts.' })];
      let result = await generate('ddm', true, 'Require a passcode on our Macs, and lock people out after 10 wrong tries');
      assert.match(result.generatedProfile.deliveryNotes, warning);
      assert.match(result.generatedProfile.deliveryNotes, /Macs lock instead\. Devices lock out after 10 incorrect attempts\./);
    });

    it('in a .mobileconfig', async function() {
      generationOutcomes = [passcodeSettings({ minLength: 6, maxFailedAttempts: 10 })];
      let result = await generate('mobileconfig', true, 'Require a passcode and lock people out after 10 wrong tries');
      assert.strictEqual(result.couldNotGenerateProfile, false, result.reasonWhyAProfileCouldNotBeGenerated);
      assert.match(result.generatedProfile.deliveryNotes, warning);
    });

    it('and tells the model so, naming only the key of the profile type it is writing', async function() {
      let instructions = 'Lock people out after 10 wrong tries';
      let declaration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'ddm', naturalLanguageInstructions: instructions, forFleet: true });
      let mobileconfig = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({ profileType: 'mobileconfig', naturalLanguageInstructions: instructions, applePayloadTypes: ['com.apple.mobiledevice.passwordpolicy'], forFleet: true });
      assert.match(declaration.systemPrompt, /MaximumFailedAttempts erases all data on an iPhone or iPad/);
      assert.doesNotMatch(declaration.systemPrompt, /maxFailedAttempts/);
      assert.match(mobileconfig.systemPrompt, /maxFailedAttempts erases all data on an iPhone or iPad/);
    });

    it('but not for a passcode policy without one', async function() {
      generationOutcomes = [responseWith(passcodeDeclaration({ MinimumLength: 6 })), passcodeSettings({ minLength: 6 })];
      for (let result of [await generate('ddm', true, 'Require a passcode'), await generate('mobileconfig', true, 'Require a passcode')]) {
        assert.strictEqual(result.couldNotGenerateProfile, false, result.reasonWhyAProfileCouldNotBeGenerated);
        assert.doesNotMatch(result.generatedProfile.deliveryNotes, /erase/);
      }
    });

  });

  describe('retries a failed generation once', function() {

    for (let statusCode of [429, 529, 500]) {
      it(`after a ${statusCode}`, async function() {
        generationOutcomes = [apiError(statusCode), responseWith(declaration)];
        let result = await generate('ddm');
        assert.strictEqual(generationCalls, 2);
        assert.strictEqual(result.couldNotGenerateProfile, false);
      });
    }

    it('but not after an error in the request itself', async function() {
      generationOutcomes = [apiError(400), responseWith(declaration)];
      await assert.rejects(generate('ddm'), (err)=>{ return /400/.test(err.message); });
      assert.strictEqual(generationCalls, 1);
    });

    it('but not after a refusal, which is a decline', async function() {
      generationOutcomes = ['refused', responseWith(declaration)];
      let result = await generate('ddm');
      assert.strictEqual(generationCalls, 1);
      assert.strictEqual(result.couldNotGenerateProfile, true);
    });

    it('but not once too little of the latency budget is left for it', async function() {
      // The first call fails after the clock has moved on far enough that a retry would finish too late.
      generationOutcomes = [()=>{
        let startedLateAt = originalNow() + 5000;
        Date.now = ()=>{ return startedLateAt; };
        throw apiError(529);
      }, responseWith(declaration)];
      await assert.rejects(generate('ddm'), (err)=>{ return /529/.test(err.message); });
      assert.strictEqual(generationCalls, 1);
    });

  });

});


describe('reading a model\'s JSON answer', function() {

  let originalHttpPost;
  let originalSecret;
  let replyText;

  before(function() {
    originalHttpPost = sails.helpers.http.post;
    originalSecret = sails.config.custom.anthropicSecret;
    sails.config.custom.anthropicSecret = 'not-a-real-key';
    // Like the HTTP helper's deferred: `.intercept()` chains, and awaiting it gives the API's response body.
    sails.helpers.http.post = ()=>{
      let response = Promise.resolve({ 'stop_reason': 'end_turn', content: [{ type: 'text', text: replyText }] });
      response.intercept = ()=>{ return response; };
      return response;
    };
  });

  after(function() {
    sails.helpers.http.post = originalHttpPost;
    sails.config.custom.anthropicSecret = originalSecret;
  });

  let answerTo = async (text)=>{
    replyText = text;
    return await sails.helpers.ai.prompt.with({ prompt: 'Generate something.', baseModel: 'claude-sonnet-5-5', expectJson: true });
  };

  it('reads a plain JSON answer', async function() {
    assert.deepStrictEqual(await answerTo('{"profileFilename": "camera.mobileconfig"}'), { profileFilename: 'camera.mobileconfig' });
  });

  it('reads a JSON answer in a code fence', async function() {
    assert.deepStrictEqual(await answerTo('```json\n{"a": 1}\n```'), { a: 1 });
  });

  it('reads the JSON when a note follows it', async function() {
    assert.deepStrictEqual(await answerTo('{"a": "}"}\n\nNote: the brace in the value is text.'), { a: '}' });
  });

  it('reads the corrected answer when a second one follows the first', async function() {
    assert.deepStrictEqual(await answerTo('{"a": 1}\nCorrected output:\n{"a": 2}'), { a: 2 });
  });

  it('fails when there is no JSON object at all', async function() {
    await assert.rejects(answerTo('I cannot help with that.'), /Expecting JSON result from LLM/);
  });

});
