module.exports = {


  friendlyName: 'View hardware device',


  description: 'Display "Hardware device" page.',


  inputs: {
    makerId: { type: 'string', required: true },
    lineId: { type: 'string', required: true },
  },


  exits: {

    success: {
      viewTemplatePath: 'pages/hardware/hardware-device'
    },

    notFound: { responseType: 'notFound' },

  },


  fn: async function ({makerId, lineId}) {

    let data = await sails.helpers.hardware.getData();
    let line = data.lines[makerId + '/' + lineId];
    if (!line || !line.hasPage) {
      throw 'notFound';
    }
    let maker = data.makers[makerId];
    let formFactor = data.formFactors[line.formFactorId] || { name: line.formFactorId, hasPage: false, url: '' };

    let drawingUrl = line.image || await sails.helpers.hardware.getDrawingUrl.with({ formFactorId: line.formFactorId, makerId, lineId, lineName: line.name });

    let longestModelName = _.max(line.models.map((model)=>model.length)) || 0;
    let modelColumns = longestModelName <= 16 ? 4 : longestModelName <= 26 ? 3 : 2;

    let fleetIsListed = line.mdmIds.includes('fleet');
    // Tools are listed as text, not logos (legal, and we don't advertise competitors). Fleet first, then Microsoft.
    let managementTiles = [{ name: 'Fleet', isFleet: true, isListed: fleetIsListed }];
    for (let mdmId of _.sortBy(line.mdmIds.filter((id)=>id !== 'fleet'), (id)=>id === 'microsoft' ? 0 : 1)) {
      managementTiles.push({ name: data.mdmNames[mdmId], isFleet: false });
    }

    let subSegmentGroups = line.subSegments.map((sub, index)=>_.extend({ isOpen: line.subSegments.length <= 3 || index < 3 }, sub));

    let faq = [];
    if (line.howToTell) {
      // Letter names like MC9x and L10 are read aloud with a vowel sound ("an MC9x").
      faq.push({ q: `How to tell what management software is running on ${line.isPlural ? line.nameInSentence : line.nameInSentence.replace(/^the (.*)$/, (match, name)=>((/^[aeiou]/i.test(name) || /^[FHLMNRSX][A-Z0-9]/.test(name)) ? 'an ' : 'a ') + name)}`, a: line.howToTell });
    }
    faq = faq.concat(line.faq);

    let mySubIds = line.subSegments.map((sub)=>sub.id);
    let related = _.sortByAll(
      formFactor.lineKeysWithPages ? formFactor.lineKeysWithPages.filter((key)=>key !== line.key).map((key)=>data.lines[key]) : [],
      [(other)=>-other.subSegments.filter((sub)=>mySubIds.includes(sub.id)).length, (other)=>-other.unitsMillions]
    ).slice(0, 4);
    let relatedCards = [];
    for (let other of related) {
      relatedCards.push({ name: other.displayName, url: '/hardware/' + other.key, drawingUrl: other.image || await sails.helpers.hardware.getDrawingUrl.with({ formFactorId: other.formFactorId, makerId: other.makerId, lineId: other.id, lineName: other.name }) });
    }

    return {
      line,
      maker: { name: maker.name, url: maker.url },
      formFactor: { name: formFactor.name, nameInSentence: formFactor.nameInSentence, url: formFactor.url },
      drawingUrl,
      modelColumns,
      toolRows: managementTiles,
      subSegmentGroups,
      faq,
      relatedCards,
      // Headings use the line's own name; the page title keeps the maker for search.
      pageTitleForMeta: `${line.displayName}`,
      pageDescriptionForMeta: line.usedFor,
    };

  }


};
