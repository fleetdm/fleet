module.exports = {


  friendlyName: 'Get drawing URL',


  description: 'Return the URL of the device drawing for a form factor or product line, or an empty string when there is no drawing yet.',


  extendedDescription: 'The drawings come from the market research explorer, which draws one per kind of device. Its map was written for an older form factor list, so this maps today\'s form factor ids by hand and leaves anything without a clear fit empty, so the gaps show up.',


  inputs: {
    formFactorId: { type: 'string', required: true },
    makerId: { type: 'string', defaultsTo: '' },
    lineId: { type: 'string', defaultsTo: '' },
    lineName: { type: 'string', defaultsTo: '' },
  },


  exits: {
    success: { outputFriendlyName: 'Drawing URL', outputType: 'string' },
  },


  fn: async function ({formFactorId, makerId, lineId, lineName}) {

    let lineText = (makerId + '/' + lineId + ' ' + lineName).toLowerCase();
    // Each entry: [form factor id, [[pattern on maker/line name, kind], ...], default kind]
    let kindsByFormFactor = {
      'laptops': [[], 'laptops'],
      'rugged-laptops': [[], 'laptops'],
      'desktops': [[[/workstation|thinkstation|precision|mac-pro|mac-studio|z-by-hp/, 'workstations'], [/chromebox/, 'media-players']], 'desktops'],
      'deskside-compute-boxes': [[], 'workstations'],
      'smartphones': [[], 'smartphones'],
      'tablets': [[], 'tablets'],
      'rugged-tablets': [[], 'tablets'],
      'work-handhelds': [[], 'handhelds'],
      'ultra-rugged-handhelds': [[], 'handhelds'],
      'wearable-computers': [[], 'wearables'],
      'vehicle-mount-computers': [[], 'vehicle-mounts'],
      'pos-terminals': [[], 'pos-terminals'],
      'self-service-kiosks': [[], 'kiosks'],
      'atms': [[], 'atms'],
      'displays': [[], 'displays'],
      'interactive-flat-panels': [[], 'displays'],
      'media-players': [[], 'media-players'],
      'physical-servers': [[[/edge/, 'edge-computers']], 'servers'],
      'industrial-pcs-and-edge-gateways': [[], 'edge-computers'],
      'switches': [[], 'network'],
      'industrial-switches': [[], 'network'],
      'routers-and-sd-wan': [[], 'network'],
      'firewalls': [[], 'network'],
      'virtual-servers': [[], 'virtual'],
      'virtual-desktops': [[], 'virtual'],
      'security-cameras': [[], 'cameras'],
      'desk-and-conference-phones': [[], 'phones'],
      'room-systems': [[], 'room-systems'],
      'mobile-robots': [[], 'robot'],
      'other-embedded': [[[/raspberry-pi/, 'single-board-computers']], 'embedded'],
    };
    let entry = kindsByFormFactor[formFactorId];
    if (!entry) {
      return '';
    }
    let kind = entry[1];
    for (let [pattern, patternKind] of entry[0]) {
      if (pattern.test(lineText)) {
        kind = patternKind;
        break;
      }
    }
    // Rugged lines get the dark body with bumpers, as in the explorer.
    let isRugged = /^rugged-|^ultra-rugged-/.test(formFactorId) || ['zebra', 'brady', 'panasonic', 'getac'].includes(makerId) || /rugged|toughbook|xcover|active/.test(lineText);
    let fs = require('fs');
    let path = require('path');
    let fileName = 'hardware-drawing-' + kind + (isRugged ? '-rugged' : '') + '-160x104.svg';
    if (isRugged && !fs.existsSync(path.resolve(sails.config.appPath, 'assets/images', fileName))) {
      fileName = 'hardware-drawing-' + kind + '-160x104.svg';
    }
    return '/images/' + fileName;

  }


};
