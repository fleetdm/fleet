module.exports = {


  friendlyName: 'Get logo URL',


  description: 'Return the URL of an existing website logo for a maker, or an empty string when the site has none yet.',


  inputs: {
    vendorId: { type: 'string', required: true },
  },


  exits: {
    success: { outputFriendlyName: 'Logo URL', outputType: 'string' },
  },


  fn: async function ({vendorId}) {

    let fs = require('fs');
    let path = require('path');
    if (!sails.hardwareLogoFileNames) {
      sails.hardwareLogoFileNames = fs.readdirSync(path.resolve(sails.config.appPath, 'assets/images')).filter((fileName)=>_.startsWith(fileName, 'logo-'));
    }
    let match = _.find(sails.hardwareLogoFileNames, (fileName)=>new RegExp('^logo-' + _.escapeRegExp(vendorId) + '-\\d+x\\d+(@2x)?\\.(png|svg)$').test(fileName));
    return match ? '/images/' + match : '';

  }


};
