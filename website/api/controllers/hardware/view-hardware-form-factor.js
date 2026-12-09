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
    let data = sails.config.builtStaticContent.hardware;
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
        drawingUrl: line.drawingUrl,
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
    // Tools are listed as text, not logos (legal, and we don't advertise competitors). Fleet first, then Microsoft, then by how many lines list them.
    let otherMdmIds = _.sortBy(_.keys(mdmCounts).filter((id)=>id !== 'fleet'), (id)=>id === 'microsoft' ? -Infinity : -mdmCounts[id]);

    let siblings = [];
    for (let other of _.values(data.formFactors)) {
      if (other.classId === formFactor.classId && other.id !== formFactorId && other.hasPage) {
        siblings.push({ name: other.name, url: other.url });
      }
    }

    return {
      formFactor: { id: formFactorId, name: formFactor.name, nameInSentence: formFactor.nameInSentence, description: formFactor.description },
      formFactorClassName: formFactorClass.name,
      drawingUrl: formFactor.drawingUrl,
      productLinesHeading: (formFactor.name.replace(/s$/, '')) + ' product lines',
      cards,
      subSegments,
      toolRows: [{ name: 'Fleet' }].concat(otherMdmIds.map((id)=>({ name: data.mdmNames[id] }))),
      siblings,
      pageTitleForMeta: `${formFactor.name}`,
      pageDescriptionForMeta: formFactor.description,
    };

  }


};
