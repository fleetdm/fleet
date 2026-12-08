module.exports = {


  friendlyName: 'View hardware maker',


  description: 'Display "Hardware maker" page.',


  inputs: {
    makerId: { type: 'string', required: true },
  },


  exits: {

    success: {
      viewTemplatePath: 'pages/hardware/hardware-maker'
    },

    notFound: { responseType: 'notFound' },

    redirect: { responseType: 'redirect' },

  },


  fn: async function ({makerId}) {

    let data = await sails.helpers.hardware.getData();
    let maker = data.makers[makerId];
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

    let lines = maker.lineKeysWithPages.map((key)=>data.lines[key]);
    let linesByFormFactor = _.groupBy(lines, 'formFactorId');
    let groups = [];
    for (let formFactorId of _.sortBy(_.keys(linesByFormFactor), (id)=>-_.sum(linesByFormFactor[id], 'unitsMillions'))) {
      let formFactor = data.formFactors[formFactorId] || { name: formFactorId, url: '' };
      let cards = [];
      for (let line of linesByFormFactor[formFactorId]) {
        cards.push({
          name: line.name,
          url: '/hardware/' + line.key,
          models: line.models,
          operatingSystems: line.operatingSystems,
          isLegacy: line.status === 'legacy',
          drawingUrl: line.image || await sails.helpers.hardware.getDrawingUrl.with({ formFactorId, makerId, lineId: line.id, lineName: line.name }),
        });
      }
      groups.push({
        heading: maker.name + ' ' + formFactor.nameInSentence,
        formFactorUrl: formFactor.url,
        intro: maker.formFactorIntros[formFactorId] || '',
        cards,
      });
    }

    let mdmCounts = _.countBy(_.flatten(lines.map((line)=>line.mdmIds)));
    let fleetIsListed = !!mdmCounts.fleet;
    // Tools are listed as text, not logos (legal, and we don't advertise competitors). Fleet first, then Microsoft, then by how many lines list them.
    let otherMdmIds = _.sortBy(_.keys(mdmCounts).filter((id)=>id !== 'fleet'), (id)=>id === 'microsoft' ? -Infinity : -mdmCounts[id]);
    let makerTools = _.uniq(_.flatten(lines.map((line)=>line.makerTools)));

    // Other makers: the biggest makers in this maker's largest sub-segment.
    let unitsBySub = {};
    for (let line of lines) {
      for (let sub of line.subSegments) {
        unitsBySub[sub.id] = unitsBySub[sub.id] || { name: sub.name, units: 0 };
        unitsBySub[sub.id].units += sub.unitsMillions;
      }
    }
    let topSubId = _.max(_.keys(unitsBySub), (id)=>unitsBySub[id].units);
    let otherMakerUnits = {};
    if (unitsBySub[topSubId]) {
      for (let key in data.lines) {
        let other = data.lines[key];
        if (other.makerId === makerId || !other.hasPage) {
          continue;
        }
        let sub = _.find(other.subSegments, { id: topSubId });
        if (sub) {
          otherMakerUnits[other.makerId] = (otherMakerUnits[other.makerId] || 0) + sub.unitsMillions;
        }
      }
    }
    let otherMakers = _.sortBy(_.keys(otherMakerUnits), (id)=>-otherMakerUnits[id]).slice(0, 3).map((id)=>({ name: data.makers[id].name, url: data.makers[id].url }));

    return {
      maker: { id: makerId, name: maker.name, description: maker.description },
      logoUrl: await sails.helpers.hardware.getLogoUrl.with({ vendorId: makerId }),
      groups,
      toolRows: [{ name: 'Fleet', isFleet: true, isListed: fleetIsListed }].concat(otherMdmIds.map((id)=>({ name: data.mdmNames[id] }))),
      makerTools,
      otherMakersHeading: unitsBySub[topSubId] ? 'Other makers of ' + unitsBySub[topSubId].name.replace(/^[A-Z][^A-Z\s]*(?=\s|$)/, (word)=>word.toLowerCase()) : '',
      otherMakers,
      pageTitleForMeta: `${maker.name} devices`,
      pageDescriptionForMeta: maker.description || `The ${maker.name} devices companies use, what they run, and how they're managed.`,
    };

  }


};
