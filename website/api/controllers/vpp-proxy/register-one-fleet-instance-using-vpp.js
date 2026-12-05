module.exports = {


  friendlyName: 'Register one Fleet instance for using VPP',


  description: 'Creates a registration for a Fleet instance in the website\'s database and returns a generated secret to authenticate future requests.',



  inputs: {
    fleetServerUrl: {
      type: 'string',
      required: true,
    },
    fleetLicenseKey: {
      type: 'string',
      required: true,
    }
  },


  exits: {
    success: {
      description: 'A Fleet instance\'s VPP proxy registration was successfully submitted.',
      outputType: {
        fleetServerSecret: 'string',
      },
    },
    couldNotVerifyLicense: {
      description: 'The Fleet license key could not be verified.',
      responseType: 'unauthorized',
    },
    invalidFleetServerUrl: {
      description: 'The provided Fleet server URL does not appear to be a URL.',
      responseType: 'badRequest',
    },
  },


  fn: async function ({fleetServerUrl, fleetLicenseKey}) {

    // Validate provided fleetLicenseKey
    let license;
    try {
      license = require('jsonwebtoken').verify(
        fleetLicenseKey,
        sails.config.custom.licenseKeyGeneratorPublicKey,
        { algorithms: ['ES256'], issuer: 'Fleet Device Management Inc.' }
      );
    } catch(err) {
      // If a license could not be verified, log the error name and message
      sails.log.info('VPP proxy could not verify Fleet license:', err.name, err.message);

      // If there is an error parsing the provided fleetLicenseKey, return a couldNotVerifyLicense response.
      throw 'couldNotVerifyLicense';
    }

    // validate Fleet server URL
    try {
      new URL(fleetServerUrl);
    } catch(unusedErr) {
      throw 'invalidFleetServerUrl';
    }


    // Generate a new FleetServerSecret for this Fleet instance.
    // The secret lasts for a year, or until the license expires if that is sooner. Fleet registers again when its secret expires.
    let nowAtInSeconds = Math.floor(Date.now() / 1000);
    let expiresAtInSeconds = nowAtInSeconds + (60 * 60 * 24 * 365);
    if(_.isNumber(license.exp)) {
      expiresAtInSeconds = Math.min(expiresAtInSeconds, license.exp);
    }

    let fleetServerSecret = require('jsonwebtoken').sign(
      {
        iss: 'Fleet VPP proxy',
        exp: expiresAtInSeconds,
        iat: nowAtInSeconds,
        ...(_.isString(license.sub) && license.sub ? { sub: license.sub } : {}),
      },
      {
        key: sails.config.custom.vppProxyAuthenticationPrivateKey,
        passphrase: sails.config.custom.vppProxyAuthenticationPassphrase
      },
      {
        algorithm: 'ES256',
      }
    );

    // Return the generated fleetServerSecret
    return {
      fleetServerSecret,
    };

  }


};
