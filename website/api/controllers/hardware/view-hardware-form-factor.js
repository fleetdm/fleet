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

    notFound: { responseType: 'notFound' },

  },


  fn: async function ({formFactorId}) {

    let data = await sails.helpers.hardware.getData();
    let formFactor = data.formFactors[formFactorId];
    if (!formFactor || !formFactor.hasPage) {
      throw 'notFound';
    }
    let formFactorClass = data.formFactorClasses[formFactor.classId] || { name: '' };
    let lines = formFactor.lineKeysWithPages.map((key)=>data.lines[key]);

    let cards = [];
    for (let line of lines) {
      cards.push({
        name: line.displayName,
        url: '/hardware/' + line.key,
        models: line.models,
        operatingSystems: line.operatingSystems,
        isLegacy: line.status === 'legacy',
        drawingUrl: line.image || await sails.helpers.hardware.getDrawingUrl.with({ formFactorId, makerId: line.makerId, lineId: line.id, lineName: line.name }),
      });
    }

    let unitsBySub = {};
    for (let line of lines) {
      for (let sub of line.subSegments) {
        unitsBySub[sub.id] = unitsBySub[sub.id] || _.extend({ units: 0 }, _.pick(sub, ['name', 'segmentName', 'plain', 'situation']));
        unitsBySub[sub.id].units += sub.unitsMillions;
      }
    }
    let subSegments = _.sortBy(_.values(unitsBySub), (sub)=>-sub.units);

    let mdmCounts = _.countBy(_.flatten(lines.map((line)=>line.mdmIds)));
    let fleetIsListed = !!mdmCounts.fleet;
    // Tools are listed as text, not logos (legal, and we don't advertise competitors). Fleet first, then Microsoft, then by how many lines list them.
    let otherMdmIds = _.sortBy(_.keys(mdmCounts).filter((id)=>id !== 'fleet'), (id)=>id === 'microsoft' ? -Infinity : -mdmCounts[id]);

    let siblings = [];
    for (let other of _.values(data.formFactors)) {
      if (other.classId === formFactor.classId && other.id !== formFactorId && other.hasPage) {
        siblings.push({ name: other.name, url: other.url, drawingUrl: await sails.helpers.hardware.getDrawingUrl.with({ formFactorId: other.id }) });
      }
    }

    return {
      formFactor: { id: formFactorId, name: formFactor.name, nameInSentence: formFactor.nameInSentence, plain: formFactor.plain, description: formFactor.description, isThin: formFactor.isThin, devicePageCount: formFactor.lineKeysWithPages.length },
      formFactorClassName: formFactorClass.name,
      drawingUrl: await sails.helpers.hardware.getDrawingUrl.with({ formFactorId }),
      productLinesHeading: (formFactor.name.replace(/s$/, '')) + ' product lines',
      cards,
      subSegments,
      toolRows: [{ name: 'Fleet', isFleet: true, isListed: fleetIsListed }].concat(otherMdmIds.map((id)=>({ name: data.mdmNames[id] }))),
      siblings,
      pageTitleForMeta: `${formFactor.name}`,
      pageDescriptionForMeta: formFactor.description || formFactor.plain,
    };

  }


};
