module.exports = {


  friendlyName: 'Receive redirect from Microsoft device sign-in',


  description: 'Exchanges the code from an iOS/iPadOS end user\'s Microsoft sign-in for an ID token, sends it to the Fleet server, and redirects to a result page. A failed sign-in still sends its one-time token to the Fleet server.',


  inputs: {
    code: {
      type: 'string',
      description: 'The authorization code from Microsoft sign-in.',
    },
    state: {
      type: 'string',
      description: 'The values from the start sign-in request, carried through Microsoft sign-in.',
    },
    error: {
      type: 'string',
      description: 'This value is only present if sign-in failed or the end user cancelled it.',
    },
    error_description: {// eslint-disable-line camelcase
      type: 'string',
      description: 'This value is only present if sign-in failed or the end user cancelled it.',
    },
  },


  exits: {
    success: { description: 'The end user was redirected to a result page.', responseType: 'redirect' },
    redirect: { responseType: 'redirect' },
  },


  fn: async function ({code, state, error, error_description}) {// eslint-disable-line camelcase

    let errorPageUrl = '/microsoft-conditional-access/error';

    if(error || !code) {
      // Both values come from the browser, so only an OAuth error code and Microsoft's AADSTS code are logged.
      let errorCode = _.isString(error) ? (error.match(/^[a-z_]{1,50}$/) || [])[0] : undefined;
      let aadstsCode = _.isString(error_description) ? (error_description.match(/AADSTS\d+/) || [])[0] : undefined;// eslint-disable-line camelcase
      sails.log.warn(`A Microsoft device sign-in for Entra conditional access failed. Error: ${errorCode || 'none, or not an error code'}. AADSTS code: ${aadstsCode || 'none'}`);
    }

    let valuesFromSignIn;
    try {
      valuesFromSignIn = JSON.parse(Buffer.from(state || '', 'base64url').toString());
    } catch(unusedErr) {
      return errorPageUrl;
    }
    if(!_.isObject(valuesFromSignIn) || !_.isString(valuesFromSignIn.entraTenantId) || !_.isString(valuesFromSignIn.token) || !valuesFromSignIn.token) {
      return errorPageUrl;
    }

    let informationAboutThisTenant = await MicrosoftComplianceTenant.findOne({entraTenantId: valuesFromSignIn.entraTenantId.toLowerCase(), setupCompleted: true});
    if(!informationAboutThisTenant) {
      return errorPageUrl;
    }

    // This server's secret is sent to the Fleet instance URL, so it must be an HTTPS URL for a public hostname (except in local development).
    // It was saved from the Origin header when the tenant connected, without any of these checks.
    if(sails.config.environment !== 'development') {
      let parsedFleetInstanceUrl;
      try {
        parsedFleetInstanceUrl = new URL(informationAboutThisTenant.fleetInstanceUrl);
      } catch(unusedErr) {
        parsedFleetInstanceUrl = undefined;
      }
      if(!parsedFleetInstanceUrl
        || parsedFleetInstanceUrl.protocol !== 'https:'
        || parsedFleetInstanceUrl.username || parsedFleetInstanceUrl.password
        // Percent-encoding is refused because new URL() decodes it in the hostname, so the checks below wouldn't see it.
        || /[?#%\\\s]/.test(informationAboutThisTenant.fleetInstanceUrl)
        // The request below parses its URL another way and ends the hostname at characters like ";".
        || !/^[a-z0-9._-]+$/i.test(parsedFleetInstanceUrl.hostname)
        || parsedFleetInstanceUrl.hostname.endsWith('.')
        || !parsedFleetInstanceUrl.hostname.includes('.')
        || parsedFleetInstanceUrl.hostname.endsWith('.localhost')
        || require('node:net').isIP(parsedFleetInstanceUrl.hostname) !== 0
      ) {
        sails.log.warn(`A Microsoft device sign-in was refused because the Fleet instance URL saved for its Entra tenant (${informationAboutThisTenant.entraTenantId}) is not an HTTPS URL for a public hostname.`);
        return errorPageUrl;
      }
    }

    // Errors from these requests can carry the code, the ID token, the one-time token, or a secret, so only their exit, status and error code are logged.
    // For Microsoft, the error code is the AADSTS code in the response body.
    let idToken;
    if(!error && code) {
      let tokenResponse = await sails.helpers.http.sendHttpRequest.with({
        method: 'POST',
        url: `https://login.microsoftonline.com/${encodeURIComponent(informationAboutThisTenant.entraTenantId)}/oauth2/v2.0/token`,
        enctype: 'application/x-www-form-urlencoded',
        body: {
          client_id: sails.config.custom.compliancePartnerClientId,// eslint-disable-line camelcase
          client_secret: sails.config.custom.compliancePartnerClientSecret,// eslint-disable-line camelcase
          grant_type: 'authorization_code',// eslint-disable-line camelcase
          code: code,
          redirect_uri: `${sails.config.custom.baseUrl}/api/v1/microsoft-compliance-partner/device-sign-in/callback`,// eslint-disable-line camelcase
          scope: 'openid profile',
          claims: JSON.stringify({id_token: {deviceid: {essential: true}}}),// eslint-disable-line camelcase
        }
      })
      .timeout(10000)
      .tolerate((err)=>{
        let aadstsCode;
        if(err.raw && _.isString(err.raw.body)) {
          aadstsCode = (err.raw.body.match(/AADSTS\d+/) || [])[0];
        }
        sails.log.warn(`When exchanging an authorization code for a Microsoft device sign-in (Entra tenant ID: ${informationAboutThisTenant.entraTenantId}), an error occurred. Exit: ${err.exit || err.name}. Status: ${err.raw && err.raw.statusCode}. AADSTS code: ${aadstsCode || 'none'}`);
      });

      if(tokenResponse) {
        try {
          idToken = JSON.parse(tokenResponse.body).id_token;
          if(!_.isString(idToken) || !idToken) {
            idToken = undefined;
            sails.log.warn(`Microsoft's token endpoint returned no ID token for a Microsoft device sign-in (Entra tenant ID: ${informationAboutThisTenant.entraTenantId}).`);
          }
        } catch(unusedErr) {
          sails.log.warn(`Could not parse the response from Microsoft's token endpoint for a Microsoft device sign-in (Entra tenant ID: ${informationAboutThisTenant.entraTenantId}).`);
        }
      }
    }

    // The Fleet server verifies the ID token, so it's sent as-is.
    // A sign-in that failed sends its one-time token alone. Using the token up resets the host's sign-in attempts,
    // so a sign-in that fails doesn't count toward locking the host out.
    let registerResponse = await sails.helpers.http.sendHttpRequest.with({
      method: 'POST',
      url: `${informationAboutThisTenant.fleetInstanceUrl}/api/v1/fleet/microsoft_conditional_access/register`,
      headers: {
        'Authorization': `Bearer ${informationAboutThisTenant.fleetServerSecret}`
      },
      body: idToken ? {
        token: valuesFromSignIn.token,
        id_token: idToken,// eslint-disable-line camelcase
      } : {
        token: valuesFromSignIn.token,
      }
    })
    .timeout(10000)
    .tolerate((err)=>{
      sails.log.warn(`When sending a Microsoft device sign-in to a Fleet instance (${informationAboutThisTenant.fleetInstanceUrl}), an error occurred. Exit: ${err.exit || err.name}. Status: ${err.raw && err.raw.statusCode}. Error code: ${err.raw && err.raw.code}`);
    });

    if(!idToken || !registerResponse) {
      return errorPageUrl;
    }

    let registrationResult;
    try {
      registrationResult = JSON.parse(registerResponse.body).result;
    } catch(unusedErr) {
      sails.log.warn(`Could not parse the response from a Fleet instance (${informationAboutThisTenant.fleetInstanceUrl}) for a Microsoft device sign-in. Status: ${registerResponse.statusCode}`);
      return errorPageUrl;
    }

    if(registrationResult === 'done') {
      return '/microsoft-conditional-access/done';
    } else if(registrationResult === 'not_allowed') {
      return '/microsoft-conditional-access/not-allowed';
    } else {
      // The result comes from the Fleet instance, so it's only logged if it looks like a result code.
      let resultCode = _.isString(registrationResult) ? (registrationResult.match(/^[a-z_]{1,50}$/) || [])[0] : undefined;
      sails.log.warn(`A Fleet instance (${informationAboutThisTenant.fleetInstanceUrl}) returned an unknown result for a Microsoft device sign-in. Status: ${registerResponse.statusCode}. Result: ${resultCode || 'none, or not a result code'}`);
      return errorPageUrl;
    }

  }


};
