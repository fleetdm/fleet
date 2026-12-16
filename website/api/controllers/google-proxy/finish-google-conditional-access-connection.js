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
      description: 'A Google token request for the read-only devices scope, signed by the Fleet server\'s service account, with the connection\'s nonce as its jti claim. An empty one is refused as invalid.',
      defaultsTo: '',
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

    // The proof is a Google token request (a JWT-bearer assertion) that the Fleet server signed with its service
    // account key. Below, what the request asks for is checked, it is redeemed at Google, one device of the customer
    // is listed with the token, the token's info is read, and the token is revoked. Neither the request nor the token
    // is logged or stored.
    const READ_ONLY_DEVICES_SCOPE = 'https://www.googleapis.com/auth/cloud-identity.devices.readonly';
    const GOOGLE_TOKEN_URL = 'https://oauth2.googleapis.com/token';
    // What Fleet signs. A later Fleet version may only shorten it.
    const MAX_PROOF_LIFETIME_SECONDS = 120;
    const MAX_CLOCK_SKEW_SECONDS = 60;
    // Four requests at most, so a finish answers within Heroku's 30-second limit, while the Fleet server still waits.
    const GOOGLE_REQUEST_TIMEOUT_MS = 5000;

    // Check the claims. The signature is checked by Google when the request is redeemed.
    let reasonProofIsInvalid;
    let segments = assertion.split('.');
    let header;
    let claims;
    let claimsJson;
    // A signed proof is under 2 KB.
    if(assertion.length > 8192 || segments.length !== 3 || !segments.every((segment)=>/^[A-Za-z0-9_-]+$/.test(segment))) {
      reasonProofIsInvalid = 'not three base64url segments';
    } else {
      claimsJson = Buffer.from(segments[1], 'base64url').toString();
      try {
        header = JSON.parse(Buffer.from(segments[0], 'base64url').toString());
        claims = JSON.parse(claimsJson);
      } catch(unusedErr) {
        reasonProofIsInvalid = 'header or claims aren\'t JSON';
      }
    }

    // Look for a key that appears twice at the top level of the claims. Parsers resolve such a key differently, so
    // Google could read another value than this check.
    let claimsHaveDuplicateKey = false;
    if(!reasonProofIsInvalid && _.isPlainObject(claims)) {
      let keysSeen = {};
      let depth = 0;
      for(let i = 0; i < claimsJson.length && !claimsHaveDuplicateKey; i++) {
        let character = claimsJson[i];
        if(character === '"') {
          let end = i + 1;
          while(end < claimsJson.length && claimsJson[end] !== '"') {
            end += claimsJson[end] === '\\' ? 2 : 1;
          }
          let next = end + 1;
          while(/\s/.test(claimsJson[next] || '')) {
            next++;
          }
          if(depth === 1 && claimsJson[next] === ':') {
            let key = JSON.parse(claimsJson.slice(i, end + 1));
            if(_.has(keysSeen, key)) {
              claimsHaveDuplicateKey = true;
            }
            keysSeen[key] = true;
          }
          i = end;
        } else if(character === '{' || character === '[') {
          depth++;
        } else if(character === '}' || character === ']') {
          depth--;
        }
      }
    }

    if(!reasonProofIsInvalid) {
      let now = Math.floor(Date.now() / 1000);
      if(!_.isObject(header) || header.alg !== 'RS256') {
        reasonProofIsInvalid = 'header alg isn\'t RS256';
      } else if(!_.isPlainObject(claims) || claimsHaveDuplicateKey) {
        reasonProofIsInvalid = 'claims aren\'t a JSON object with unique keys';
      } else if(!_.isString(claims.iss) || !claims.iss || !_.isString(claims.sub) || !claims.sub) {
        reasonProofIsInvalid = 'iss or sub missing';
      } else if(claims.scope !== READ_ONLY_DEVICES_SCOPE) {
        reasonProofIsInvalid = 'scope isn\'t exactly the read-only devices scope';
      } else if(claims.aud !== GOOGLE_TOKEN_URL) {
        reasonProofIsInvalid = 'aud isn\'t the token URL';
      } else if(!Number.isInteger(claims.iat) || !Number.isInteger(claims.exp)) {
        reasonProofIsInvalid = 'iat or exp missing';
      } else if(claims.exp <= now) {
        reasonProofIsInvalid = 'expired';
      } else if(claims.iat > now + MAX_CLOCK_SKEW_SECONDS) {
        reasonProofIsInvalid = 'issued in the future';
      } else if(claims.exp - claims.iat > MAX_PROOF_LIFETIME_SECONDS) {
        reasonProofIsInvalid = 'lives too long';
      } else if(claims.jti !== pendingConnection.nonce) {
        reasonProofIsInvalid = 'jti isn\'t the connection\'s nonce';
      }
    }
    if(reasonProofIsInvalid) {
      sails.log.warn(`Refused a Google conditional access connection proof for ${googleCustomerId}: ${reasonProofIsInvalid}`);
      throw {proofInvalid: {error: 'proof_invalid'}};
    }

    // Errors from the requests to Google aren't logged, because they include the request and the token.
    // A 4xx other than a 429 means Google answered and said no.
    let tokenResponse = await sails.helpers.http.sendHttpRequest.with({
      method: 'POST',
      url: GOOGLE_TOKEN_URL,
      enctype: 'application/x-www-form-urlencoded',
      body: {
        grant_type: 'urn:ietf:params:oauth:grant-type:jwt-bearer',// eslint-disable-line camelcase
        assertion: assertion,
      },
    })
    .timeout(GOOGLE_REQUEST_TIMEOUT_MS)
    .tolerate('non200Response', (err)=>err.raw)
    .tolerate(['requestFailed', {name: 'TimeoutError'}], ()=>({statusCode: 0, body: ''}));
    if(tokenResponse.statusCode >= 400 && tokenResponse.statusCode < 500 && tokenResponse.statusCode !== 429) {
      sails.log.warn(`Refused a Google conditional access connection proof for ${googleCustomerId}: token request refused (${tokenResponse.statusCode})`);
      throw {proofRefused: {error: 'proof_refused'}};
    } else if(tokenResponse.statusCode !== 200) {
      sails.log.warn(`Refused a Google conditional access connection proof for ${googleCustomerId}: token request failed (${tokenResponse.statusCode})`);
      throw {googleUnavailable: {error: 'google_unavailable'}};
    }
    let accessToken;
    try {
      accessToken = JSON.parse(tokenResponse.body).access_token;
    } catch(unusedErr) {}
    if(!_.isString(accessToken) || !accessToken) {
      sails.log.warn(`Refused a Google conditional access connection proof for ${googleCustomerId}: token response has no access token`);
      throw {googleUnavailable: {error: 'google_unavailable'}};
    }

    let serviceAccountClientId;
    try {
      // The customer is always the pending connection's own, so a token for another Workspace is refused.
      let devicesResponse = await sails.helpers.http.sendHttpRequest.with({
        method: 'GET',
        url: 'https://cloudidentity.googleapis.com/v1/devices?' + new URLSearchParams({
          customer: `customers/${googleCustomerId.replace(/^C/, '')}`,
          pageSize: '1',
          fields: 'nextPageToken',
        }).toString(),
        headers: {
          'Authorization': `Bearer ${accessToken}`
        },
      })
      .timeout(GOOGLE_REQUEST_TIMEOUT_MS)
      .tolerate('non200Response', (err)=>err.raw)
      .tolerate(['requestFailed', {name: 'TimeoutError'}], ()=>({statusCode: 0, body: ''}));
      if([400, 403, 404].includes(devicesResponse.statusCode)) {
        sails.log.warn(`Refused a Google conditional access connection proof for ${googleCustomerId}: device listing refused (${devicesResponse.statusCode})`);
        throw {proofRefused: {error: 'proof_refused'}};
      } else if(devicesResponse.statusCode !== 200) {
        sails.log.warn(`Refused a Google conditional access connection proof for ${googleCustomerId}: device listing failed (${devicesResponse.statusCode})`);
        throw {googleUnavailable: {error: 'google_unavailable'}};
      }

      // Sent in the body, so the token stays out of URLs and their logs.
      let tokenInfoResponse = await sails.helpers.http.sendHttpRequest.with({
        method: 'POST',
        url: 'https://oauth2.googleapis.com/tokeninfo',
        enctype: 'application/x-www-form-urlencoded',
        body: {
          access_token: accessToken,// eslint-disable-line camelcase
        },
      })
      .timeout(GOOGLE_REQUEST_TIMEOUT_MS)
      .tolerate('non200Response', (err)=>err.raw)
      .tolerate(['requestFailed', {name: 'TimeoutError'}], ()=>({statusCode: 0, body: ''}));
      if(tokenInfoResponse.statusCode >= 400 && tokenInfoResponse.statusCode < 500 && tokenInfoResponse.statusCode !== 429) {
        sails.log.warn(`Refused a Google conditional access connection proof for ${googleCustomerId}: token info refused (${tokenInfoResponse.statusCode})`);
        throw {proofRefused: {error: 'proof_refused'}};
      } else if(tokenInfoResponse.statusCode !== 200) {
        sails.log.warn(`Refused a Google conditional access connection proof for ${googleCustomerId}: token info failed (${tokenInfoResponse.statusCode})`);
        throw {googleUnavailable: {error: 'google_unavailable'}};
      }
      let tokenInfo;
      try {
        tokenInfo = JSON.parse(tokenInfoResponse.body);
      } catch(unusedErr) {}
      // A service account's client ID (azp) is all digits.
      if(!_.isObject(tokenInfo) || tokenInfo.scope !== READ_ONLY_DEVICES_SCOPE || !_.isString(tokenInfo.azp) || !/^[0-9]+$/.test(tokenInfo.azp)) {
        sails.log.warn(`Refused a Google conditional access connection proof for ${googleCustomerId}: token info isn't a read-only devices token of a service account`);
        throw {proofRefused: {error: 'proof_refused'}};
      }
      serviceAccountClientId = tokenInfo.azp;
    } finally {
      // Best effort: the token expires on its own within an hour.
      await sails.helpers.http.sendHttpRequest.with({
        method: 'POST',
        url: 'https://oauth2.googleapis.com/revoke',
        enctype: 'application/x-www-form-urlencoded',
        body: {
          token: accessToken,
        },
      })
      .timeout(GOOGLE_REQUEST_TIMEOUT_MS)
      .tolerate(()=>{});
    }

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
