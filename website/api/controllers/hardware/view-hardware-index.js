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
    let data = sails.config.builtStaticContent.hardware;

    // Class order from the Figma design: most relevant to Fleet first. Links sort by number of device pages.
    let classOrder = ['personal-computers', 'handhelds-and-wearables', 'physical-servers', 'virtual', 'displays-and-terminals', 'machines-and-gadgets', 'network-appliances'];
    let classGroups = [];
    for (let formFactorClass of _.sortBy(_.values(data.formFactorClasses), (formFactorClass)=>classOrder.indexOf(formFactorClass.id) === -1 ? 99 : classOrder.indexOf(formFactorClass.id))) {
      let links = [];
      for (let formFactor of _.sortBy(_.values(data.formFactors), (formFactor)=>-formFactor.lineKeysWithPages.length)) {
        if (formFactor.classId === formFactorClass.id && formFactor.hasPage) {
          links.push({ name: formFactor.name, url: formFactor.url, drawingUrl: formFactor.drawingUrl });
        }
      }
      if (links.length) {
        classGroups.push({ name: formFactorClass.name, links });
      }
    }

    let makersWithUrls = _.sortBy(_.values(data.makers).filter((maker)=>maker.url), (maker)=>maker.name.toLowerCase());
    let makersByLetter = _.groupBy(makersWithUrls, (maker)=>/[a-z]/i.test(maker.name.charAt(0)) ? maker.name.charAt(0).toUpperCase() : '#');
    let letters = _.keys(makersByLetter).sort();

    // Search covers types, makers, product lines and model numbers, in that order (the page shows the first 12 matches).
    let searchIndex = _.sortBy(_.values(data.formFactors).filter((formFactor)=>formFactor.hasPage), (formFactor)=>-formFactor.lineKeysWithPages.length).map((formFactor)=>({ label: formFactor.name, kind: 'Type', url: formFactor.url, text: formFactor.name.toLowerCase() }));
    // Makers with one device page have no page of their own (their url is that device page), so only the device is listed; it matches the maker name too.
    searchIndex = searchIndex.concat(makersWithUrls.filter((maker)=>maker.hasPage).map((maker)=>({ label: maker.name, kind: 'Maker', url: maker.url, text: maker.name.toLowerCase() })));
    // Lines also match their type's name (so "tablet" finds iPad), most widely used first.
    for (let line of _.sortBy(_.values(data.lines), (line)=>-line.unitsMillions)) {
      let formFactorName = (data.formFactors[line.formFactorId] || {}).name || '';
      searchIndex.push({ label: line.displayName, kind: 'Product line', url: '/hardware/' + line.key, text: (line.displayName + ' ' + line.makerName + ' ' + formFactorName + ' ' + line.models.join(' ')).toLowerCase() });
    }

    return {
      classGroups,
      letters,
      makersByLetter: _.mapValues(makersByLetter, (makers)=>makers.map((maker)=>({ name: maker.name, url: maker.url }))),
      searchIndex,
      pageTitleForMeta: 'Hardware',
      pageDescriptionForMeta: 'The devices companies use, what they run, and how they\'re managed.',
    };

  }


};
