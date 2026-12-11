module.exports = {


  friendlyName: 'Check Google conditional access connection status',


  description: 'Tells a Fleet server whether the connection for its secret is pending or connected.',


  extendedDescription: 'Fleet servers ask this when they didn\'t get an answer to finishing a connection.',


  inputs: {
  },


  exits: {
    success: { description: 'The status of the connection has been returned to a Fleet instance.' },
    unknownConnection: { description: 'Nothing matches the secret, or the pending connection expired.', statusCode: 404 },
  },


  fn: async function () {

    let authHeader = this.req.get('authorization') || '';
    let fleetServerSecret = authHeader.startsWith('Bearer ') ? authHeader.slice('Bearer '.length) : '';

    if(fleetServerSecret) {
      if(await GoogleConditionalAccessServer.findOne({fleetServerSecret, status: 'connected'})) {
        return {status: 'connected'};
      }
      let pendingConnection = await GoogleConditionalAccessServer.findOne({fleetServerSecret, status: 'pending'});
      if(pendingConnection && pendingConnection.expiresAt >= Date.now()) {
        return {status: 'pending'};
      }
    }

    throw {unknownConnection: {error: 'unknown_connection'}};

  }


};
