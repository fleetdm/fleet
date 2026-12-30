module.exports = {


  friendlyName: 'View hardware device',


  description: 'Display "Hardware device" page.',


  inputs: {
    manufacturer: { type: 'string', required: true },
    deviceName: { type: 'string', required: true },
  },


  exits: {

    success: {
      viewTemplatePath: 'pages/hardware/hardware-device'
    },

    badConfig: { responseType: 'badConfig' },

    notFound: { responseType: 'notFound' },

  },


  fn: async function ({manufacturer, deviceName}) {

    if (!_.isObject(sails.config.builtStaticContent) || !_.isObject(sails.config.builtStaticContent.hardware)) {
      throw {badConfig: 'builtStaticContent.hardware'};
    }
    let hardwareConfig = sails.config.builtStaticContent.hardware;
    let productLine = hardwareConfig.productLines[manufacturer + '/' + deviceName];
    if (!productLine) {
      throw 'notFound';
    }
    let maker = hardwareConfig.makers[manufacturer];
    let formFactor = hardwareConfig.formFactors[productLine.formFactorId] || { name: productLine.formFactorId, hasPage: false, url: '' };

    let longestModelNameLength = _.max(productLine.models.map((modelName)=>modelName.length)) || 0;
    let numberOfModelColumns = longestModelNameLength <= 16 ? 4 : longestModelNameLength <= 26 ? 3 : 2;

    // Tools are listed as text, not logos (legal, and we don't advertise competitors). Fleet first, then Microsoft.
    let managementTools = [];
    if (!productLine.makerLocked) {
      managementTools.push({ name: 'Fleet' });
    }
    for (let mdmId of _.sortBy(productLine.mdmIds.filter((mdmId)=>mdmId !== 'fleet'), (mdmId)=>mdmId === 'microsoft' ? 0 : 1)) {
      managementTools.push({ name: hardwareConfig.mdmNames[mdmId] });
    }

    let frequentlyAskedQuestions = [];
    if (productLine.howToTell) {
      // Letter names like MC9x and L10 are read aloud with a vowel sound ("an MC9x").
      frequentlyAskedQuestions.push({ q: `How to tell what management software is running on ${productLine.isPlural ? productLine.nameInSentence : productLine.nameInSentence.replace(/^the (.*)$/, (match, nameWithoutArticle)=>((/^[aeiou]/i.test(nameWithoutArticle) || /^[FHLMNRSX][A-Z0-9]/.test(nameWithoutArticle)) ? 'an ' : 'a ') + nameWithoutArticle)}`, a: productLine.howToTell });
    }
    frequentlyAskedQuestions = frequentlyAskedQuestions.concat(productLine.faq);

    // Other product lines with the same form factor: the ones used in the most of the same places first, then the most widely used.
    let subSegmentIdsForThisProductLine = _.pluck(productLine.subSegments, 'id');
    let otherProductLinesWithThisFormFactor = [];
    if (formFactor.productLineKeysWithPages) {
      otherProductLinesWithThisFormFactor = formFactor.productLineKeysWithPages.filter((productLineKey)=>productLineKey !== productLine.key).map((productLineKey)=>hardwareConfig.productLines[productLineKey]);
    }
    let relatedProductLines = _.sortByAll(otherProductLinesWithThisFormFactor, [
      (otherProductLine)=>-otherProductLine.subSegments.filter((subSegment)=>subSegmentIdsForThisProductLine.includes(subSegment.id)).length,
      (otherProductLine)=>-otherProductLine.unitsMillions,
    ]).slice(0, 4).map((otherProductLine)=>({ name: otherProductLine.displayName, url: '/hardware/' + otherProductLine.key }));

    return {
      productLine,
      maker: { name: maker.name, url: maker.url },
      formFactor: { name: formFactor.name, nameInSentence: formFactor.nameInSentence, url: formFactor.url },
      numberOfModelColumns,
      managementTools,
      frequentlyAskedQuestions,
      relatedProductLines,
      // Headings use the line's own name; the page title keeps the maker for search.
      pageTitleForMeta: `${productLine.displayName}`,
      pageDescriptionForMeta: productLine.usedFor,
    };

  }


};
