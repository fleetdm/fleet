module.exports = {


  friendlyName: 'Get hardware data',


  description: 'Load the market research hardware data and work out which hardware pages exist.',


  extendedDescription: 'Prototype only. The YAML is confidential, so it is read from a local folder that git ignores (HARDWARE_DATA_DIR, or website/.hardware-data). It is cached until the files change.',


  exits: {

    success: {
      outputFriendlyName: 'Hardware data',
    },

  },


  fn: async function () {

    let path = require('path');
    let fs = require('fs');
    let YAML = require('js-yaml');

    let dataDir = process.env.HARDWARE_DATA_DIR || path.resolve(sails.config.appPath, '.hardware-data');
    let filePaths = ['hardware.yml', 'segments.yml', 'vendors.yml'].map((fileName)=>path.join(dataDir, fileName));
    for (let filePath of filePaths) {
      if (!fs.existsSync(filePath)) {
        throw new Error(`Missing hardware data file: ${filePath}. Copy hardware.yml, segments.yml and vendors.yml from the market research data into ${dataDir}, or set HARDWARE_DATA_DIR.`);
      }
    }
    let overlayFilePath = path.join(dataDir, 'overlay.yml');
    let cacheKey = filePaths.concat(fs.existsSync(overlayFilePath) ? [overlayFilePath] : []).map((filePath)=>fs.statSync(filePath).mtimeMs).join('|');
    if (sails.hardwarePrototypeCache && sails.hardwarePrototypeCache.cacheKey === cacheKey) {
      return sails.hardwarePrototypeCache.data;
    }

    let hardware = YAML.load(fs.readFileSync(filePaths[0], 'utf8'));
    let segments = YAML.load(fs.readFileSync(filePaths[1], 'utf8'));
    let vendors = YAML.load(fs.readFileSync(filePaths[2], 'utf8'));
    let overlayPath = path.join(dataDir, 'overlay.yml');
    let overlay = fs.existsSync(overlayPath) ? (YAML.load(fs.readFileSync(overlayPath, 'utf8')) || {}) : {};

    // Sub-segments, keyed by "<maker-id>/<series-id>". A segment without sub-segments carries the same keys itself.
    let subSegmentsBySeriesKey = {};
    for (let segmentId in segments) {
      let segment = segments[segmentId];
      if (!segment || typeof segment !== 'object' || !segment.name) {
        continue;
      }
      let subSegments = segment.sub_segments ? _.map(segment.sub_segments, (sub, subId)=>_.extend({id: subId}, sub)) : [_.extend({id: segmentId}, segment)];
      for (let sub of subSegments) {
        for (let seriesKey in (sub.hardware_units_millions || {})) {
          subSegmentsBySeriesKey[seriesKey] = subSegmentsBySeriesKey[seriesKey] || [];
          subSegmentsBySeriesKey[seriesKey].push({
            id: sub.id,
            segmentName: segment.name,
            name: sub.name,
            plain: sub.plain || '',
            situation: sub.situation || '',
            unitsMillions: sub.hardware_units_millions[seriesKey] || 0,
          });
        }
      }
    }

    let formFactorClasses = _.mapValues(hardware.form_factor_classes, (formFactorClass, id)=>({id, name: formFactorClass.name, plain: formFactorClass.plain || ''}));
    let formFactors = _.mapValues(hardware.form_factors, (formFactor, id)=>({
      id,
      name: formFactor.name,
      classId: formFactor.class,
      plain: formFactor.plain || '',
      // Mid-sentence form: "Other laptops", but "Other POS terminals" and "Other Wi-Fi access points" keep their capitals.
      nameInSentence: formFactor.name.replace(/^[A-Z][^A-Z\s]*(?=\s|$)/, (word)=>word.toLowerCase()),
      description: (overlay.form_factor_descriptions || {})[id] || '',
      lineKeys: [],
      lineKeysWithPages: [],
    }));

    // Words from the type and segment names. A series named only with these ("Self-checkout", "POS terminals") is generic, so headings add the maker: "NCR self-checkout".
    let genericWords = _.flatten(_.pluck(_.values(formFactors), 'name').concat(_.pluck(_.flatten(_.values(subSegmentsBySeriesKey)), 'name'), _.pluck(_.flatten(_.values(subSegmentsBySeriesKey)), 'segmentName')).map((name)=>name.toLowerCase().split(/[\s,()\/-]+/))).map((word)=>word.replace(/(s|ed)$/, ''));
    // A name two or more makers use ("Education Chromebooks", "ATMs") is generic too.
    let seriesNameCounts = _.countBy(_.flatten(_.map(hardware.manufacturers, (manufacturer, makerId)=>_.map(manufacturer.series || {}, (series, seriesId)=>(((overlay.series || {})[makerId + '/' + seriesId] || {}).name || series.name).toLowerCase()))));
    let makers = {};
    let lines = {};
    for (let makerId in hardware.manufacturers) {
      let vendor = vendors[makerId] || {};
      let makerName = vendor.short_name || vendor.name || hardware.manufacturers[makerId].name || makerId;
      makers[makerId] = {
        id: makerId,
        name: makerName,
        description: vendor.description || (overlay.maker_descriptions || {})[makerId] || '',
        formFactorIntros: (overlay.form_factor_intros || {})[makerId] || {},
        lineKeys: [],
        lineKeysWithPages: [],
      };
      for (let seriesId in (hardware.manufacturers[makerId].series || {})) {
        let key = makerId + '/' + seriesId;
        // overlay.yml can also correct the data's name, number, status, operating systems, and models, for review before they move into hardware.yml.
        let series = _.extend({}, hardware.manufacturers[makerId].series[seriesId], _.pick((overlay.series || {})[key] || {}, 'name', 'plural', 'status', 'operating_systems', 'models'));
        let managedWith = series.managed_with || {};
        let subSegments = _.sortBy(subSegmentsBySeriesKey[key] || [], (sub)=>-sub.unitsMillions);
        // A line gets a page when it has page copy and isn't marked out of scope.
        let hasPage = !!(series.used_for || series.imagine) && !series.out_of_scope;
        lines[key] = {
          key,
          id: seriesId,
          makerId,
          makerName,
          name: series.name,
          displayName: _.startsWith(series.name.toLowerCase(), makerName.toLowerCase().split(' ')[0]) ? series.name : makerName + ' ' + series.name,
          isGenericName: !_.startsWith(series.name.toLowerCase(), makerName.toLowerCase().split(' ')[0]) && (seriesNameCounts[series.name.toLowerCase()] > 1 || series.name.toLowerCase().split(/[\s-]+/).every((word)=>_.contains(genericWords, word.replace(/(s|ed)$/, '')))),
          formFactorId: series.form_factor,
          status: series.status || 'current',
          operatingSystems: series.operating_systems || [],
          models: series.models || [],
          looksLike: series.looks_like || '',
          imagine: series.imagine || '',
          usedFor: series.used_for || '',
          facts: series.facts || [],
          priceUsd: series.price_usd || null,
          priceNote: series.price_note || '',
          licenseNote: /licen[cs]e|subscription|upgrade/i.test(series.price_note || '') ? series.price_note : '',
          makerLocked: series.maker_locked || '',
          mdmIds: managedWith.mdm || [],
          makerTools: managedWith.maker_tools || [],
          enrollment: managedWith.enrollment || '',
          howToTell: series.how_to_tell || '',
          faq: series.faq || [],
          image: series.image || '',
          subSegments,
          unitsMillions: _.sum(subSegments, (sub)=>sub.unitsMillions),
          hasPage,
          // The data has no grammatical number yet, so guess: a list of models ("CT40 and CT45") or a plural last word ("cameras" yes, "T series" no). A `plural` field in the data wins.
          isPlural: series.plural !== undefined ? !!series.plural : /,| and /.test(series.name.replace(/\s*\(.*?\)/g, '')) || (/[a-rt-zA-RT-Z]s$/.test(_.last(series.name.replace(/\s*\(.*?\)/g, '').split(' '))) && !/series$/i.test(series.name)),
        };
        // For headings like "What is the Zebra TC7x?", "What are Panasonic Toughbook tablets?" and "What are the Brady CT40 and CT45?".
        if (lines[key].isGenericName) {
          lines[key].displayName = makerName + ' ' + series.name.replace(/^[A-Z][^A-Z\s]*(?=[\s-]|$)/, (word)=>(/[A-Z]/.test(series.name.slice(word.length)) || !_.contains(genericWords, word.toLowerCase().split('-')[0].replace(/(s|ed)$/, '')) ? word : word.toLowerCase()));
        }
        // Headings name the maker too ("What is the Dell Latitude?"). `display_name` in overlay.yml fixes names the rules get wrong, like "Lenovo Motorola moto g".
        lines[key].displayName = ((overlay.series || {})[key] || {}).display_name || lines[key].displayName;
        // Cloud services are products, not things, so no article: "What is Microsoft Dev Box?"
        lines[key].nameInSentence = ((lines[key].isPlural && !/,| and /.test(series.name.replace(/\s*\(.*?\)/g, ''))) || (formFactors[series.form_factor] && formFactors[series.form_factor].classId === 'virtual') ? '' : 'the ') + lines[key].displayName;
        // Copy drafts in overlay.yml use the data's own field names, so they can move into hardware.yml as-is once approved.
        let draft = (overlay.series || {})[key] || {};
        _.extend(lines[key], _.pick({ looksLike: draft.looks_like, usedFor: draft.used_for, imagine: draft.imagine, facts: draft.facts, faq: draft.faq, howToTell: draft.how_to_tell }, (value)=>value !== undefined));
        makers[makerId].lineKeys.push(key);
        if (formFactors[series.form_factor]) {
          formFactors[series.form_factor].lineKeys.push(key);
        }
        if (hasPage) {
          makers[makerId].lineKeysWithPages.push(key);
          if (formFactors[series.form_factor]) {
            formFactors[series.form_factor].lineKeysWithPages.push(key);
          }
        }
      }
    }

    // Only devices Fleet manages get pages (agreed in the Dec 4 review): the line lists Fleet, or runs an OS Fleet manages.
    // The OS test covers iPhone, Android, ChromeOS and similar lines that the data doesn't list Fleet for yet.
    // Embedded Linux, AOSP Android (no Google services), firmware and RTOS appliances don't count.
    let fleetManagedOs = /^(macOS|iOS|iPadOS|Windows|Windows Server|Windows IoT Enterprise|Android|ChromeOS|Linux|Ubuntu|Pop!_OS|SUSE Linux Enterprise|Raspberry Pi OS|DGX OS)$/;
    for (let formFactorId in formFactors) {
      let formFactor = formFactors[formFactorId];
      let typeLines = formFactor.lineKeysWithPages.map((key)=>lines[key]);
      let droppedLines = typeLines.filter((line)=>!line.mdmIds.includes('fleet') && !line.operatingSystems.some((os)=>fleetManagedOs.test(os)));
      formFactor.droppedLineCount = droppedLines.length;
      formFactor.droppedOperatingSystems = _.uniq(_.flatten(droppedLines.map((line)=>line.operatingSystems)));
      formFactor.isDropped = droppedLines.length > 0 && droppedLines.length === typeLines.length;
      for (let line of droppedLines) {
        line.hasPage = false;
        makers[line.makerId].lineKeysWithPages = _.without(makers[line.makerId].lineKeysWithPages, line.key);
        formFactor.lineKeysWithPages = _.without(formFactor.lineKeysWithPages, line.key);
      }
    }

    // Page rules agreed in the Figma review (#59348):
    // - maker page when 2+ of its lines have pages; exactly 1 → temporary redirect to that device page.
    // - form factor page when 5+ lines have pages.
    for (let makerId in makers) {
      let maker = makers[makerId];
      maker.lineKeysWithPages = _.sortBy(maker.lineKeysWithPages, (key)=>-lines[key].unitsMillions);
      maker.unitsMillions = _.sum(maker.lineKeysWithPages, (key)=>lines[key].unitsMillions);
      maker.hasPage = maker.lineKeysWithPages.length >= 2;
      maker.redirectTo = maker.lineKeysWithPages.length === 1 ? '/hardware/' + maker.lineKeysWithPages[0] : '';
      maker.url = maker.hasPage ? '/hardware/' + makerId : maker.redirectTo;
    }
    for (let formFactorId in formFactors) {
      let formFactor = formFactors[formFactorId];
      formFactor.lineKeysWithPages = _.sortBy(formFactor.lineKeysWithPages, (key)=>-lines[key].unitsMillions);
      formFactor.hasPage = formFactor.lineKeysWithPages.length >= 1;
      // Prototype: pages with fewer than 5 device pages are flagged for review.
      formFactor.isThin = formFactor.lineKeysWithPages.length < 5;
      formFactor.url = formFactor.hasPage ? '/hardware/type/' + formFactorId : '';
    }

    // Management tiles name the product, not the company, for vendors that sell more than one thing.
    let productNames = { microsoft: 'Microsoft Intune', omnissa: 'Omnissa Workspace ONE', google: 'Google endpoint management', ibm: 'IBM MaaS360', hcl: 'HCL BigFix', samsung: 'Samsung Knox' };
    let mdmNames = {};
    for (let key in lines) {
      for (let mdmId of lines[key].mdmIds) {
        mdmNames[mdmId] = productNames[mdmId] || (vendors[mdmId] && (vendors[mdmId].short_name || vendors[mdmId].name)) || mdmId;
      }
    }

    let data = {formFactorClasses, formFactors, makers, lines, mdmNames};
    sails.hardwarePrototypeCache = {cacheKey, data};
    return data;

  }


};
