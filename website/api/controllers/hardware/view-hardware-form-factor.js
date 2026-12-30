module.exports = {


  friendlyName: 'View hardware form factor',


  description: 'Display "Hardware form factor" page.',


  inputs: {
    formFactorId: { type: 'string', required: true },
  },


  exits: {

    success: {
      viewTemplatePath: 'pages/hardware/hardware-form-factor'
    },

    badConfig: { responseType: 'badConfig' },

    notFound: { responseType: 'notFound' },

  },


  fn: async function ({formFactorId}) {

    if (!_.isObject(sails.config.builtStaticContent) || !_.isObject(sails.config.builtStaticContent.hardware)) {
      throw {badConfig: 'builtStaticContent.hardware'};
    }
    let hardwareConfig = sails.config.builtStaticContent.hardware;
    let formFactor = hardwareConfig.formFactors[formFactorId];
    if (!formFactor || !formFactor.hasPage) {
      throw 'notFound';
    }
    let formFactorClass = hardwareConfig.formFactorClasses[formFactor.classId] || { name: '' };
    let productLinesWithThisFormFactor = formFactor.productLineKeysWithPages.map((productLineKey)=>hardwareConfig.productLines[productLineKey]);

    let productLineCards = [];
    for (let productLine of productLinesWithThisFormFactor) {
      productLineCards.push({
        name: productLine.displayName,
        url: '/hardware/' + productLine.key,
        models: productLine.models,
        operatingSystems: productLine.operatingSystems,
        isLegacy: productLine.status === 'legacy',
        drawingUrl: productLine.drawingUrl,
      });
    }

    // The places these product lines are used, with the most devices first.
    let subSegmentTotalsById = {};
    for (let productLine of productLinesWithThisFormFactor) {
      for (let subSegment of productLine.subSegments) {
        subSegmentTotalsById[subSegment.id] = subSegmentTotalsById[subSegment.id] || _.extend({ unitsMillions: 0 }, _.pick(subSegment, ['name', 'segmentName', 'plain', 'situation']));
        subSegmentTotalsById[subSegment.id].unitsMillions += subSegment.unitsMillions;
      }
    }
    let subSegments = _.sortBy(_.values(subSegmentTotalsById), (subSegment)=>-subSegment.unitsMillions);

    let numberOfProductLinesByMdmId = _.countBy(_.flatten(_.pluck(productLinesWithThisFormFactor, 'mdmIds')));
    // Tools are listed as text, not logos (legal, and we don't advertise competitors). Fleet first, then Microsoft, then by how many lines list them.
    let mdmIdsOtherThanFleet = _.sortBy(_.keys(numberOfProductLinesByMdmId).filter((mdmId)=>mdmId !== 'fleet'), (mdmId)=>mdmId === 'microsoft' ? -Infinity : -numberOfProductLinesByMdmId[mdmId]);

    // Fleet is only offered if it can manage at least one of these product lines.
    let fleetCanManageThisFormFactor = _.any(productLinesWithThisFormFactor, (productLine)=>!productLine.makerLocked);
    let managementTools = mdmIdsOtherThanFleet.map((mdmId)=>({ name: hardwareConfig.mdmNames[mdmId] }));
    if (fleetCanManageThisFormFactor) {
      managementTools.unshift({ name: 'Fleet' });
    }

    let otherFormFactorsInThisClass = [];
    for (let otherFormFactor of _.values(hardwareConfig.formFactors)) {
      if (otherFormFactor.classId === formFactor.classId && otherFormFactor.id !== formFactorId && otherFormFactor.hasPage) {
        otherFormFactorsInThisClass.push({ name: otherFormFactor.name, url: otherFormFactor.url });
      }
    }

    return {
      formFactor: { id: formFactorId, name: formFactor.name, nameInSentence: formFactor.nameInSentence, description: formFactor.description },
      formFactorClassName: formFactorClass.name,
      drawingUrl: formFactor.drawingUrl,
      productLinesHeading: 'Product lines for ' + formFactor.nameInSentence,
      productLineCards,
      subSegments,
      fleetCanManageThisFormFactor,
      managementTools,
      otherFormFactorsInThisClass,
      pageTitleForMeta: `${formFactor.name}`,
      pageDescriptionForMeta: formFactor.description,
    };

  }


};
