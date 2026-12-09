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

    badConfig: { responseType: 'badConfig' },

    notFound: { responseType: 'notFound' },

  },


  fn: async function ({makerId, lineId}) {

    if (!_.isObject(sails.config.builtStaticContent) || !_.isObject(sails.config.builtStaticContent.hardware)) {
      throw {badConfig: 'builtStaticContent.hardware'};
    }
    let data = sails.config.builtStaticContent.hardware;
    let line = data.lines[makerId + '/' + lineId];
    if (!line) {
      throw 'notFound';
    }
    let maker = data.makers[makerId];
    let formFactor = data.formFactors[line.formFactorId] || { name: line.formFactorId, hasPage: false, url: '' };

    let longestModelName = _.max(line.models.map((model)=>model.length)) || 0;
    let modelColumns = longestModelName <= 16 ? 4 : longestModelName <= 26 ? 3 : 2;

    // Tools are listed as text, not logos (legal, and we don't advertise competitors). Fleet first, then Microsoft.
    let managementTiles = [{ name: 'Fleet' }];
    for (let mdmId of _.sortBy(line.mdmIds.filter((id)=>id !== 'fleet'), (id)=>id === 'microsoft' ? 0 : 1)) {
      managementTiles.push({ name: data.mdmNames[mdmId] });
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
    let relatedCards = related.map((other)=>({ name: other.displayName, url: '/hardware/' + other.key }));

    return {
      line,
      maker: { name: maker.name, url: maker.url },
      formFactor: { name: formFactor.name, nameInSentence: formFactor.nameInSentence, url: formFactor.url },
      drawingUrl: line.drawingUrl,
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
