module.exports = {


  friendlyName: 'Finish Google conditional access connection',


  description: 'Registers a Fleet server for a Google customer ID once its proof of the Google Workspace admin\'s approval is checked.',


  extendedDescription: 'Each pending connection gets one attempt, whatever its outcome. A Fleet server that asks again after its connection was registered (e.g. because the first answer was lost) is told it is connected.',


  inputs: {
    googleCustomerId: {
      type: 'string',
      description: 'The Google Workspace customer ID of the pending connection.',
    },
    assertion: {
      type: 'string',
      description: 'A Google token request for the read-only devices scope, signed by the Fleet server\'s service account, with the connection\'s nonce as its jti claim.',
    },
  },


  exits: {
    success: { description: 'The Fleet server is registered for this Google customer ID.' },
    invalidRequest: { description: 'The Google customer ID is missing or not the pending connection\'s.', statusCode: 400 },
    unknownConnection: { description: 'No pending connection matches the secret, or it expired.', statusCode: 404 },
    alreadyConnected: { description: 'Another Fleet server is registered for this Google customer ID.', statusCode: 409 },
    proofInvalid: { description: 'The signed request doesn\'t ask for what a proof must ask for.', statusCode: 400 },
    proofRefused: { description: 'Google refused the signed request, or its token can\'t list the customer\'s devices.', statusCode: 403 },
    googleUnavailable: { description: 'Google could not be reached or answered with an error.', statusCode: 502 },
  },


  fn: async function ({googleCustomerId, assertion}) {

    let authHeader = this.req.get('authorization') || '';
    let fleetServerSecret = authHeader.startsWith('Bearer ') ? authHeader.slice('Bearer '.length) : '';

    if(!googleCustomerId) {
      throw {invalidRequest: {error: 'invalid_request'}};
    }

    if(fleetServerSecret) {
      let existingRegistration = await GoogleConditionalAccessServer.findOne({googleCustomerId, fleetServerSecret, status: 'connected'});
      if(existingRegistration) {
        return {result: 'connected'};
      }
    }

    let pendingConnection = fleetServerSecret ? await GoogleConditionalAccessServer.findOne({fleetServerSecret, status: 'pending'}) : undefined;
    if(!pendingConnection || pendingConnection.expiresAt < Date.now()) {
      throw {unknownConnection: {error: 'unknown_connection'}};
    }
    if(googleCustomerId !== pendingConnection.googleCustomerId) {
      throw {invalidRequest: {error: 'invalid_request'}};
    }

    // One attempt per pending connection, whatever happens next. Of two finishes at once, only one deletes the row.
    if(!await GoogleConditionalAccessServer.destroyOne({id: pendingConnection.id, status: 'pending'})) {
      throw {unknownConnection: {error: 'unknown_connection'}};
    }

    if(await GoogleConditionalAccessServer.findOne({googleCustomerId, status: 'connected'})) {
      sails.log.warn(`Refused a Google conditional access connection for ${googleCustomerId} from ${pendingConnection.fleetInstanceUrl}: the customer is already registered.`);
      throw {alreadyConnected: {error: 'already_connected'}};
    }

    let serviceAccountClientId = await sails.helpers.googleProxy.checkConnectionProof.with({
      googleCustomerId,
      assertion,
      nonce: pendingConnection.nonce,
    })
    .intercept('proofInvalid', ()=>{
      return {proofInvalid: {error: 'proof_invalid'}};
    })
    .intercept('proofRefused', ()=>{
      return {proofRefused: {error: 'proof_refused'}};
    })
    .intercept('googleUnavailable', ()=>{
      return {googleUnavailable: {error: 'google_unavailable'}};
    });

    // Another connection for this customer may have finished while Google was called.
    await GoogleConditionalAccessServer.create({
      googleCustomerId,
      fleetServerSecret: pendingConnection.fleetServerSecret,
      fleetInstanceUrl: pendingConnection.fleetInstanceUrl,
      serviceAccountClientId,
    })
    .intercept('E_UNIQUE', ()=>{
      return {alreadyConnected: {error: 'already_connected'}};
    });

    // Not `sails.log.info()`, which production's log level leaves out.
    sails.log(`Registered a Fleet server (${pendingConnection.fleetInstanceUrl}) for Google conditional access customer ${googleCustomerId}, with service account client ID ${serviceAccountClientId}.`);

    return {result: 'connected'};

  }


};
