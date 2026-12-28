module.exports = {


  friendlyName: 'View hardware maker',


  description: 'Display "Hardware maker" page.',


  inputs: {
    manufacturer: { type: 'string', required: true },
  },


  exits: {

    success: {
      viewTemplatePath: 'pages/hardware/hardware-maker'
    },

    badConfig: { responseType: 'badConfig' },

    notFound: { responseType: 'notFound' },

    redirect: { responseType: 'redirect' },

  },


  fn: async function ({manufacturer}) {

    if (!_.isObject(sails.config.builtStaticContent) || !_.isObject(sails.config.builtStaticContent.hardware)) {
      throw {badConfig: 'builtStaticContent.hardware'};
    }
    let hardwareConfig = sails.config.builtStaticContent.hardware;
    let maker = hardwareConfig.makers[manufacturer];
    if (!maker) {
      throw 'notFound';
    }
    // One line with a page: send people to it (302, so it flips back once a second line gets copy).
    if (!maker.hasPage && maker.redirectTo) {
      throw { redirect: maker.redirectTo };
    }
    if (!maker.hasPage) {
      throw 'notFound';
    }

    let productLinesFromThisMaker = maker.productLineKeysWithPages.map((productLineKey)=>hardwareConfig.productLines[productLineKey]);
    let productLinesByFormFactorId = _.groupBy(productLinesFromThisMaker, 'formFactorId');
    let formFactorIdsByUnitsInUse = _.sortBy(_.keys(productLinesByFormFactorId), (formFactorId)=>-_.sum(productLinesByFormFactorId[formFactorId], 'unitsMillions'));
    let productLineGroups = [];
    for (let formFactorId of formFactorIdsByUnitsInUse) {
      let formFactor = hardwareConfig.formFactors[formFactorId] || { name: formFactorId, url: '' };
      let productLineCards = [];
      for (let productLine of productLinesByFormFactorId[formFactorId]) {
        productLineCards.push({
          name: productLine.name,
          url: '/hardware/' + productLine.key,
          models: productLine.models,
          operatingSystems: productLine.operatingSystems,
          isLegacy: productLine.status === 'legacy',
          drawingUrl: productLine.drawingUrl,
        });
      }
      productLineGroups.push({
        heading: maker.name + ' ' + formFactor.nameInSentence,
        formFactorUrl: formFactor.url,
        intro: maker.formFactorIntros[formFactorId] || '',
        productLineCards,
      });
    }

    let numberOfProductLinesByMdmId = _.countBy(_.flatten(_.pluck(productLinesFromThisMaker, 'mdmIds')));
    // Tools are listed as text, not logos (legal, and we don't advertise competitors). Fleet first, then Microsoft, then by how many lines list them.
    let mdmIdsOtherThanFleet = _.sortBy(_.keys(numberOfProductLinesByMdmId).filter((mdmId)=>mdmId !== 'fleet'), (mdmId)=>mdmId === 'microsoft' ? -Infinity : -numberOfProductLinesByMdmId[mdmId]);
    let makerTools = _.uniq(_.flatten(_.pluck(productLinesFromThisMaker, 'makerTools')));

    // Other makers: the biggest makers in this maker's largest sub-segment.
    let subSegmentTotalsById = {};
    for (let productLine of productLinesFromThisMaker) {
      for (let subSegment of productLine.subSegments) {
        subSegmentTotalsById[subSegment.id] = subSegmentTotalsById[subSegment.id] || { name: subSegment.name, unitsMillions: 0 };
        subSegmentTotalsById[subSegment.id].unitsMillions += subSegment.unitsMillions;
      }
    }
    let largestSubSegmentId = _.max(_.keys(subSegmentTotalsById), (subSegmentId)=>subSegmentTotalsById[subSegmentId].unitsMillions);
    let largestSubSegment = subSegmentTotalsById[largestSubSegmentId];
    let unitsMillionsByOtherMakerId = {};
    if (largestSubSegment) {
      for (let otherProductLine of _.values(hardwareConfig.productLines)) {
        if (otherProductLine.makerId === manufacturer) {
          continue;
        }
        let matchingSubSegment = _.find(otherProductLine.subSegments, { id: largestSubSegmentId });
        if (matchingSubSegment) {
          unitsMillionsByOtherMakerId[otherProductLine.makerId] = (unitsMillionsByOtherMakerId[otherProductLine.makerId] || 0) + matchingSubSegment.unitsMillions;
        }
      }
    }
    let otherMakerIds = _.sortBy(_.keys(unitsMillionsByOtherMakerId), (otherMakerId)=>-unitsMillionsByOtherMakerId[otherMakerId]).slice(0, 3);
    let otherMakers = otherMakerIds.map((otherMakerId)=>({ name: hardwareConfig.makers[otherMakerId].name, url: hardwareConfig.makers[otherMakerId].url }));

    return {
      maker: { id: manufacturer, name: maker.name, description: maker.description },
      logoUrl: maker.logoUrl,
      productLineGroups,
      managementTools: [{ name: 'Fleet' }].concat(mdmIdsOtherThanFleet.map((mdmId)=>({ name: hardwareConfig.mdmNames[mdmId] }))),
      makerTools,
      otherMakersHeading: largestSubSegment ? 'Other makers of ' + largestSubSegment.name.replace(/^[A-Z][^A-Z\s]*(?=\s|$)/, (firstWord)=>firstWord.toLowerCase()) : '',
      otherMakers,
      pageTitleForMeta: `${maker.name} devices`,
      pageDescriptionForMeta: maker.description || `The ${maker.name} devices companies use, what they run, and how they're managed.`,
    };

  }


};
