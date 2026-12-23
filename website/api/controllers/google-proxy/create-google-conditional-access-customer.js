module.exports = {


  friendlyName: 'Create Google conditional access customer',// TODO: update this name to be create-or-update-google-conditional-access-customer


  description: 'Registers a Fleet server for a provided Google customer ID and returns a generated secret.',


  inputs: {
    googleCustomerId: {
      type: 'string',
      required: true,
    },
  },


  exits: {
    success: { description: 'Details about a Google conditional access registration have been returned to a Fleet instance' },
    connectionAlreadyExists: { description: 'The provided Google customer ID is already registered from another Origin.', statusCode: 409 },
    missingOriginHeader: { description: 'No Origin header set', responseType: 'badRequest' },
    invalidOriginHeader: { description: 'The Origin header is not an HTTPS URL.', responseType: 'badRequest' },
    fleetInstanceNotOnAllowlist: {description: 'This Fleet instance is not on the allowlist.', responseType: 'unauthorized' }
  },


  fn: async function ({googleCustomerId}) {

    // Google's device APIs use the customer ID without the leading "C", so accept either form and store it with one.
    googleCustomerId = 'C' + googleCustomerId.replace(/^C/, '');

    // Return a badRequest response if the origin header is missing.
    if(!this.req.get('origin')) {// Note: req.get() is case insensitive.
      throw 'missingOriginHeader';
    }

    // The OAuth callback sends this server's secret to the Origin, so it must be an HTTPS URL for a public hostname (except in local development).
    if(sails.config.environment !== 'development') {
      let origin = this.req.get('origin');
      let parsedOrigin;
      try {
        parsedOrigin = new URL(origin);
      } catch(unusedErr) {
        throw 'invalidOriginHeader';
      }
      let hostname = parsedOrigin.hostname;
      if(parsedOrigin.protocol !== 'https:'
        || parsedOrigin.username || parsedOrigin.password
        || /[?#\\\s]/.test(origin)
        || !hostname.includes('.')
        || hostname.endsWith('.localhost')
        || require('node:net').isIP(hostname) !== 0
      ) {
        throw 'invalidOriginHeader';
      }
    }

    // Return a fleetInstanceNotOnAllowlist response if this server url has not been added to sails.config.custom.googleConditionalAccessAllowedOrigins
    if(!sails.config.custom.googleConditionalAccessAllowedOrigins.includes(this.req.get('origin'))) {
      throw 'fleetInstanceNotOnAllowlist';
    }

    let fleetServerSecret = require('node:crypto').randomBytes(15).toString('hex');

    let existingRegistration = await GoogleConditionalAccessServer.findOne({googleCustomerId, status: 'connected'});
    if(existingRegistration) {
      // Only the Fleet server that registered this customer ID can re-create its registration, which replaces the secret.
      if(existingRegistration.fleetInstanceUrl !== this.req.get('origin')) {
        throw 'connectionAlreadyExists';
      }
      // Currently, this approach requires treating your Google Customer ID as a secret. In the upcoming GA release of this feature, you will be able to treat your Google Customer ID as a less sensitive credential.
      await GoogleConditionalAccessServer.updateOne({id: existingRegistration.id}).set({fleetServerSecret});
    } else {
      await GoogleConditionalAccessServer.create({
        fleetServerSecret: fleetServerSecret,
        googleCustomerId: googleCustomerId,
        fleetInstanceUrl: this.req.get('origin'),
      })
      .intercept('E_UNIQUE', 'connectionAlreadyExists');
    }

    return {
      fleetServerSecret: fleetServerSecret,
    };

  }


};
