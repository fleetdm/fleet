module.exports = {


  friendlyName: 'View hardware index',


  description: 'Display "Hardware index" page.',


  exits: {

    success: {
      viewTemplatePath: 'pages/hardware/hardware-index'
    },

    badConfig: { responseType: 'badConfig' },

  },


  fn: async function () {

    if (!_.isObject(sails.config.builtStaticContent) || !_.isObject(sails.config.builtStaticContent.hardware)) {
      throw {badConfig: 'builtStaticContent.hardware'};
    }
    let hardwareConfig = sails.config.builtStaticContent.hardware;

    // Class order from the Figma design: most relevant to Fleet first. Links sort by number of device pages.
    let formFactorClassIdsInDisplayOrder = ['personal-computers', 'handhelds-and-wearables', 'physical-servers', 'virtual', 'displays-and-terminals', 'machines-and-gadgets', 'network-appliances'];
    let formFactorClassesInDisplayOrder = _.sortBy(_.values(hardwareConfig.formFactorClasses), (formFactorClass)=>formFactorClassIdsInDisplayOrder.indexOf(formFactorClass.id) === -1 ? 99 : formFactorClassIdsInDisplayOrder.indexOf(formFactorClass.id));
    let formFactorsWithPages = _.sortBy(_.values(hardwareConfig.formFactors).filter((formFactor)=>formFactor.hasPage), (formFactor)=>-formFactor.productLineKeysWithPages.length);
    let formFactorClassGroups = [];
    for (let formFactorClass of formFactorClassesInDisplayOrder) {
      let formFactorLinks = [];
      for (let formFactor of formFactorsWithPages) {
        if (formFactor.classId === formFactorClass.id) {
          formFactorLinks.push({ name: formFactor.name, url: formFactor.url, drawingUrl: formFactor.drawingUrl });
        }
      }
      if (formFactorLinks.length) {
        formFactorClassGroups.push({ name: formFactorClass.name, formFactorLinks });
      }
    }

    let makersWithUrls = _.sortBy(_.values(hardwareConfig.makers).filter((maker)=>maker.url), (maker)=>maker.name.toLowerCase());
    // Makers whose name doesn't start with a letter are listed under "#".
    let makersByFirstLetter = _.groupBy(makersWithUrls, (maker)=>/[a-z]/i.test(maker.name.charAt(0)) ? maker.name.charAt(0).toUpperCase() : '#');
    let firstLettersOfMakers = _.keys(makersByFirstLetter).sort();

    // Search covers types, makers, product lines and model numbers, in that order (the page shows the first 12 matches).
    let searchIndex = formFactorsWithPages.map((formFactor)=>({ label: formFactor.name, kind: 'Type', url: formFactor.url, searchableText: formFactor.name.toLowerCase() }));
    // Makers with one device page have no page of their own (their url is that device page), so only the device is listed; it matches the maker name too.
    searchIndex = searchIndex.concat(makersWithUrls.filter((maker)=>maker.hasPage).map((maker)=>({ label: maker.name, kind: 'Maker', url: maker.url, searchableText: maker.name.toLowerCase() })));
    // Lines also match their type's name (so "tablet" finds iPad), most widely used first.
    for (let productLine of _.sortBy(_.values(hardwareConfig.productLines), (productLine)=>-productLine.unitsMillions)) {
      let formFactorName = (hardwareConfig.formFactors[productLine.formFactorId] || {}).name || '';
      searchIndex.push({ label: productLine.displayName, kind: 'Product line', url: '/hardware/' + productLine.key, searchableText: (productLine.displayName + ' ' + productLine.makerName + ' ' + formFactorName + ' ' + productLine.models.join(' ')).toLowerCase() });
    }

    return {
      formFactorClassGroups,
      firstLettersOfMakers,
      makersByFirstLetter: _.mapValues(makersByFirstLetter, (makersWithThisFirstLetter)=>makersWithThisFirstLetter.map((maker)=>({ name: maker.name, url: maker.url }))),
      searchIndex,
      pageTitleForMeta: 'Hardware',
      pageDescriptionForMeta: 'The devices companies use, what they run, and how they\'re managed.',
    };

  }


};
