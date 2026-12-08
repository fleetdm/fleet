module.exports = {


  friendlyName: 'View hardware missing assets',


  description: 'Display "Hardware missing assets" page: a prototype-only report of the drawings, logos and copy the hardware pages still need.',


  exits: {

    success: {
      viewTemplatePath: 'pages/hardware/hardware-missing-assets'
    }

  },


  fn: async function () {

    let data = await sails.helpers.hardware.getData();
    let linesWithPages = _.values(data.lines).filter((line)=>line.hasPage);

    let drawingsByFormFactor = _.groupBy(linesWithPages, 'formFactorId');
    let missingDrawings = [];
    for (let formFactorId in drawingsByFormFactor) {
      if (!await sails.helpers.hardware.getDrawingUrl.with({ formFactorId })) {
        let formFactor = data.formFactors[formFactorId] || { name: formFactorId, url: '' };
        missingDrawings.push({ name: formFactor.name, url: formFactor.url, lineCount: drawingsByFormFactor[formFactorId].length, examples: drawingsByFormFactor[formFactorId].slice(0, 3).map((line)=>({ name: line.displayName, url: '/hardware/' + line.key })) });
      }
    }
    missingDrawings = _.sortBy(missingDrawings, (row)=>-row.lineCount);

    let makersWithPages = _.sortBy(_.values(data.makers).filter((maker)=>maker.hasPage), (maker)=>-maker.unitsMillions);
    let missingMakerLogos = [];
    for (let maker of makersWithPages) {
      if (!await sails.helpers.hardware.getLogoUrl.with({ vendorId: maker.id })) {
        missingMakerLogos.push({ name: maker.name, url: maker.url });
      }
    }

    let missingMakerDescriptions = makersWithPages.filter((maker)=>!maker.description).map((maker)=>({ name: maker.name, url: maker.url }));
    let formFactorsWithPages = _.values(data.formFactors).filter((formFactor)=>formFactor.hasPage);
    let missingFormFactorDescriptions = formFactorsWithPages.filter((formFactor)=>!formFactor.description).map((formFactor)=>({ name: formFactor.name, url: formFactor.url }));
    // Review flags (the red tags on the pages).
    let thinFormFactors = _.sortBy(formFactorsWithPages.filter((formFactor)=>formFactor.isThin), (formFactor)=>formFactor.lineKeysWithPages.length).map((formFactor)=>({ name: formFactor.name, url: formFactor.url, devicePageCount: formFactor.lineKeysWithPages.length }));
    let droppedFormFactors = _.sortBy(_.values(data.formFactors).filter((formFactor)=>formFactor.droppedLineCount), (formFactor)=>-formFactor.droppedLineCount).map((formFactor)=>({ name: formFactor.name, url: formFactor.url, lineCount: formFactor.droppedLineCount, isWholeType: formFactor.isDropped, operatingSystems: formFactor.droppedOperatingSystems }));
    let devicePagesWithoutFleet = linesWithPages.filter((line)=>!line.mdmIds.includes('fleet')).length;
    let missingIntroCount = _.sum(makersWithPages, (maker)=>_.uniq(maker.lineKeysWithPages.map((key)=>data.lines[key].formFactorId)).filter((id)=>!maker.formFactorIntros[id]).length);

    return {
      counts: {
        linesWithPages: linesWithPages.length,
        makersWithPages: makersWithPages.length,
        formFactorsWithPages: formFactorsWithPages.length,
        productPhotos: linesWithPages.filter((line)=>line.image).length,
        missingIntroCount,
      },
      missingDrawings,
      missingMakerLogos,
      missingMakerDescriptions,
      missingFormFactorDescriptions,
      thinFormFactors,
      droppedFormFactors,
      droppedLineCount: _.sum(droppedFormFactors, 'lineCount'),
      devicePagesWithoutFleet,
    };

  }


};
