module.exports = {


  friendlyName: 'Check connection proof',


  description: 'Checks a Fleet server\'s proof that a Google Workspace admin delegated read-only device access to its service account, and returns the service account\'s client ID.',


  extendedDescription: 'The proof is a Google token request (a JWT-bearer assertion) that the Fleet server signed with its service account key. This checks what the request asks for, redeems it at Google, lists one device of the customer with the token, reads the token\'s info, and revokes the token. Neither the request nor the token is logged or stored.',


  inputs: {
    googleCustomerId: {
      type: 'string',
      description: 'The customer ID of the pending connection, with the leading "C".',
      required: true,
    },
    assertion: {
      type: 'string',
      description: 'The signed token request. An empty one is refused as invalid.',
      defaultsTo: '',
    },
    nonce: {
      type: 'string',
      description: 'The nonce of the pending connection, which the request must carry as its jti claim.',
      required: true,
    },
  },


  exits: {
    success: {
      outputFriendlyName: 'Service account client ID',
      outputType: 'string',
    },
    proofInvalid: {
      description: 'The signed request doesn\'t ask for what a proof must ask for.',
    },
    proofRefused: {
      description: 'Google refused the signed request, or the token it issued can\'t list the customer\'s devices.',
    },
    googleUnavailable: {
      description: 'Google could not be reached or answered with an error.',
    },
  },


  fn: async function ({googleCustomerId, assertion, nonce}) {

    const READ_ONLY_DEVICES_SCOPE = 'https://www.googleapis.com/auth/cloud-identity.devices.readonly';
    const GOOGLE_TOKEN_URL = 'https://oauth2.googleapis.com/token';
    // What Fleet signs. A later Fleet version may only shorten it.
    const MAX_PROOF_LIFETIME_SECONDS = 120;
    const MAX_CLOCK_SKEW_SECONDS = 60;
    // Four requests at most, so a finish answers within Heroku's 30-second limit, while the Fleet server still waits.
    const GOOGLE_REQUEST_TIMEOUT_MS = 5000;

    let refuse = (exitName, reason)=>{
      sails.log.warn(`Refused a Google conditional access connection proof for ${googleCustomerId}: ${reason}`);
      throw exitName;
    };

    // Check the claims. The signature is checked by Google when the request is redeemed.
    let segments = assertion.split('.');
    // A signed proof is under 2 KB.
    if(assertion.length > 8192 || segments.length !== 3 || !segments.every((segment)=>/^[A-Za-z0-9_-]+$/.test(segment))) {
      refuse('proofInvalid', 'not three base64url segments');
    }
    let header;
    let claims;
    let claimsJson = Buffer.from(segments[1], 'base64url').toString();
    try {
      header = JSON.parse(Buffer.from(segments[0], 'base64url').toString());
      claims = JSON.parse(claimsJson);
    } catch(unusedErr) {
      refuse('proofInvalid', 'header or claims aren\'t JSON');
    }
    let now = Math.floor(Date.now() / 1000);
    if(!_.isObject(header) || header.alg !== 'RS256') {
      refuse('proofInvalid', 'header alg isn\'t RS256');
    } else if(!_.isPlainObject(claims) || hasDuplicateKey(claimsJson)) {
      // Parsers resolve a key that appears twice differently, so Google could read another value than this check.
      refuse('proofInvalid', 'claims aren\'t a JSON object with unique keys');
    } else if(!_.isString(claims.iss) || !claims.iss || !_.isString(claims.sub) || !claims.sub) {
      refuse('proofInvalid', 'iss or sub missing');
    } else if(claims.scope !== READ_ONLY_DEVICES_SCOPE) {
      refuse('proofInvalid', 'scope isn\'t exactly the read-only devices scope');
    } else if(claims.aud !== GOOGLE_TOKEN_URL) {
      refuse('proofInvalid', 'aud isn\'t the token URL');
    } else if(!Number.isInteger(claims.iat) || !Number.isInteger(claims.exp)) {
      refuse('proofInvalid', 'iat or exp missing');
    } else if(claims.exp <= now) {
      refuse('proofInvalid', 'expired');
    } else if(claims.iat > now + MAX_CLOCK_SKEW_SECONDS) {
      refuse('proofInvalid', 'issued in the future');
    } else if(claims.exp - claims.iat > MAX_PROOF_LIFETIME_SECONDS) {
      refuse('proofInvalid', 'lives too long');
    } else if(claims.jti !== nonce) {
      refuse('proofInvalid', 'jti isn\'t the connection\'s nonce');
    }

    // Errors from these requests aren't logged, because they include the request and the token.
    let sendToGoogle = async (requestOptions)=>{
      return await sails.helpers.http.sendHttpRequest.with(requestOptions)
      .timeout(GOOGLE_REQUEST_TIMEOUT_MS)
      .tolerate('non200Response', (err)=>err.raw)
      .tolerate(['requestFailed', {name: 'TimeoutError'}], ()=>({statusCode: 0, body: ''}));
    };
    // A 4xx other than a 429 means Google answered and said no.
    let isRefusal = (statusCode)=>statusCode >= 400 && statusCode < 500 && statusCode !== 429;

    let tokenResponse = await sendToGoogle({
      method: 'POST',
      url: GOOGLE_TOKEN_URL,
      enctype: 'application/x-www-form-urlencoded',
      body: {
        grant_type: 'urn:ietf:params:oauth:grant-type:jwt-bearer',// eslint-disable-line camelcase
        assertion: assertion,
      },
    });
    if(isRefusal(tokenResponse.statusCode)) {
      refuse('proofRefused', `token request refused (${tokenResponse.statusCode})`);
    } else if(tokenResponse.statusCode !== 200) {
      refuse('googleUnavailable', `token request failed (${tokenResponse.statusCode})`);
    }
    let accessToken;
    try {
      accessToken = JSON.parse(tokenResponse.body).access_token;
    } catch(unusedErr) {}
    if(!_.isString(accessToken) || !accessToken) {
      refuse('googleUnavailable', 'token response has no access token');
    }

    try {
      // The customer is always the pending connection's own, so a token for another Workspace is refused.
      let devicesResponse = await sendToGoogle({
        method: 'GET',
        url: 'https://cloudidentity.googleapis.com/v1/devices?' + new URLSearchParams({
          customer: `customers/${googleCustomerId.replace(/^C/, '')}`,
          pageSize: '1',
          fields: 'nextPageToken',
        }).toString(),
        headers: {
          'Authorization': `Bearer ${accessToken}`
        },
      });
      if([400, 403, 404].includes(devicesResponse.statusCode)) {
        refuse('proofRefused', `device listing refused (${devicesResponse.statusCode})`);
      } else if(devicesResponse.statusCode !== 200) {
        refuse('googleUnavailable', `device listing failed (${devicesResponse.statusCode})`);
      }

      // Sent in the body, so the token stays out of URLs and their logs.
      let tokenInfoResponse = await sendToGoogle({
        method: 'POST',
        url: 'https://oauth2.googleapis.com/tokeninfo',
        enctype: 'application/x-www-form-urlencoded',
        body: {
          access_token: accessToken,// eslint-disable-line camelcase
        },
      });
      if(isRefusal(tokenInfoResponse.statusCode)) {
        refuse('proofRefused', `token info refused (${tokenInfoResponse.statusCode})`);
      } else if(tokenInfoResponse.statusCode !== 200) {
        refuse('googleUnavailable', `token info failed (${tokenInfoResponse.statusCode})`);
      }
      let tokenInfo;
      try {
        tokenInfo = JSON.parse(tokenInfoResponse.body);
      } catch(unusedErr) {}
      // A service account's client ID (azp) is all digits.
      if(!_.isObject(tokenInfo) || tokenInfo.scope !== READ_ONLY_DEVICES_SCOPE || !_.isString(tokenInfo.azp) || !/^[0-9]+$/.test(tokenInfo.azp)) {
        refuse('proofRefused', 'token info isn\'t a read-only devices token of a service account');
      }
      return tokenInfo.azp;
    } finally {
      // Best effort: the token expires on its own within an hour.
      try {
        await sendToGoogle({
          method: 'POST',
          url: 'https://oauth2.googleapis.com/revoke',
          enctype: 'application/x-www-form-urlencoded',
          body: {
            token: accessToken,
          },
        });
      } catch(unusedErr) {}
    }

  }


};


// Returns whether a JSON object has a key twice at its top level.
function hasDuplicateKey(json) {
  let keys = {};
  let depth = 0;
  for(let i = 0; i < json.length; i++) {
    let character = json[i];
    if(character === '"') {
      let end = i + 1;
      while(end < json.length && json[end] !== '"') {
        end += json[end] === '\\' ? 2 : 1;
      }
      let next = end + 1;
      while(/\s/.test(json[next] || '')) {
        next++;
      }
      if(depth === 1 && json[next] === ':') {
        let key = JSON.parse(json.slice(i, end + 1));
        if(_.has(keys, key)) {
          return true;
        }
        keys[key] = true;
      }
      i = end;
    } else if(character === '{' || character === '[') {
      depth++;
    } else if(character === '}' || character === ']') {
      depth--;
    }
  }
  return false;
}
