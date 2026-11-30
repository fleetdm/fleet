module.exports = {


  friendlyName: 'Authenticate Fleet server',


  description: 'Identify the Fleet server asking the configuration profile generator for a profile, from its Fleet Premium license key or its registration secret.',


  extendedDescription: 'A Fleet Premium license is counted on a registration of its own, made on its first request.',


  inputs: {

    req: {
      type: 'ref',
      required: true,
      description: 'The request, for its Authorization header.',
    },

    fleetLicenseKey: {
      type: 'string',
      description: 'The license key the Fleet server sent, if any.',
    },

  },


  exits: {

    success: {
      outputFriendlyName: 'Fleet server',
      outputDescription: 'The registration to limit (`registration`): a Fleet Premium license\'s, or a Fleet Free registration.',
      outputType: 'ref',
    },

    couldNotAuthenticate: {
      description: 'Neither a valid Fleet Premium license key nor a known registration secret was sent.',
    },

  },


  fn: async function ({req, fleetLicenseKey}) {

    let crypto = require('crypto');

    if(fleetLicenseKey) {
      let license;
      try {
        // Tier and expiry come from the verified license, never from anything else Fleet sends.
        license = require('jsonwebtoken').verify(
          fleetLicenseKey,
          sails.config.custom.licenseKeyGeneratorPublicKey,
          { algorithms: ['ES256'], issuer: 'Fleet Device Management Inc.' }
        );
      } catch(err) {
        sails.log.info('The configuration profile generator could not verify a Fleet license:', err.name, err.message);
      }
      // "basic" is the deprecated name for Fleet Premium, and still appears on older licenses.
      if(license && _.contains(['premium', 'trial', 'basic'], license.tier)) {
        let credentialHash = crypto.createHash('sha256').update(fleetLicenseKey.split('.').slice(0, 2).join('.')).digest('hex');
        let registration = await ProfileGeneratorRegistration.findOne({ tier: 'premium', credentialHash });
        if(!registration) {
          // Fleet asks for a profile and for its name and description at the same time, so two first requests
          // for one license arrive together.  The one that loses the race reads the registration the other made.
          registration = await ProfileGeneratorRegistration.create({
            tier: 'premium',
            credentialHash,
            organization: _.isString(license.sub) ? license.sub : '',
          }).fetch()
          .tolerate('E_UNIQUE');
          if(!registration) {
            registration = await ProfileGeneratorRegistration.findOne({ tier: 'premium', credentialHash });
          }
        }
        return { registration };
      }
    }

    let authHeader = req.get('authorization');
    // Authentication schemes are case-insensitive.
    if(!authHeader || !/^bearer /i.test(authHeader)) {
      throw 'couldNotAuthenticate';
    }
    let fleetServerSecret = authHeader.replace(/^bearer /i, '').trim();
    if(!fleetServerSecret) {
      throw 'couldNotAuthenticate';
    }
    let registration = await ProfileGeneratorRegistration.findOne({
      // Without the tier, a license key's header and payload sent as a secret would match its license's
      // registration, with no check of the license's signature or expiry.
      tier: 'free',
      credentialHash: crypto.createHash('sha256').update(fleetServerSecret).digest('hex'),
    });
    if(!registration) {
      throw 'couldNotAuthenticate';
    }
    return { registration };

  }


};
