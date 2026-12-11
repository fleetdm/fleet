module.exports = {


  friendlyName: 'Start Google conditional access connection',


  description: 'Starts a connection for a Fleet server and returns the secret it authenticates with and the nonce it signs into its proof.',


  extendedDescription: 'The answer is the same whether the Google customer ID is registered or not, and no other connection is changed. The registration is only created when the Fleet server finishes the connection with a proof.',


  inputs: {
    googleCustomerId: {
      type: 'string',
      description: 'The Google Workspace customer ID, with the leading "C".',
    },
  },


  exits: {
    success: { description: 'A pending connection was created, and its secret and nonce have been returned to a Fleet instance.' },
    invalidRequest: { description: 'The Google customer ID is missing or not in canonical form.', statusCode: 400 },
    invalidOrigin: { description: 'The Origin header is missing or not a Fleet server URL in canonical form.', statusCode: 400 },
  },


  fn: async function ({googleCustomerId}) {

    // One form of customer ID only, so a Workspace can't be registered twice under two spellings or an alias such as my_customer.
    if(!googleCustomerId || !/^C[0-9A-Za-z]{6,32}$/.test(googleCustomerId)) {
      throw {invalidRequest: {error: 'invalid_request'}};
    }

    // Its own code, so a Fleet server can tell its admin that the server URL is what has to change.
    if(!this.req.get('origin')) {
      throw {invalidOrigin: {error: 'invalid_origin'}};
    }
    let fleetInstanceUrl = await sails.helpers.googleProxy.getCanonicalFleetServerUrl.with({origin: this.req.get('origin')})
    .intercept('invalidOrigin', ()=>{
      return {invalidOrigin: {error: 'invalid_origin'}};
    });

    let nowAt = Date.now();
    await GoogleConditionalAccessServer.destroy({status: 'pending', expiresAt: {'<': nowAt}});

    let fleetServerSecret = require('node:crypto').randomBytes(15).toString('hex');
    let nonce = require('node:crypto').randomBytes(16).toString('hex');
    await GoogleConditionalAccessServer.create({
      status: 'pending',
      googleCustomerId,
      fleetServerSecret,
      fleetInstanceUrl,
      nonce,
      expiresAt: nowAt + (10 * 60 * 1000),
    });

    return {
      fleetServerSecret,
      nonce,
    };

  }


};
