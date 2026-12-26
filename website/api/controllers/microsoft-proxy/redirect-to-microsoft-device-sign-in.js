module.exports = {


  friendlyName: 'Redirect to Microsoft device sign-in',


  description: 'Redirects an end user on an iOS/iPadOS host to Microsoft sign-in, so the Fleet server can get the host\'s Entra device ID.',


  inputs: {
    entraTenantId: {
      type: 'string',
      required: true,
    },
    token: {
      type: 'string',
      description: 'A short-lived, single-use token that the Fleet server issued for this host.',
      required: true,
    },
  },


  exits: {
    success: { description: 'The end user was redirected to Microsoft sign-in.', responseType: 'redirect' },
    tenantNotFound: { description: 'The provided Entra tenant ID has no completed Microsoft compliance tenant.', responseType: 'notFound' },
  },


  fn: async function ({entraTenantId, token}) {

    // Records are matched on the exact tenant ID string, so normalize its case.
    entraTenantId = entraTenantId.toLowerCase();

    let informationAboutThisTenant = await MicrosoftComplianceTenant.findOne({entraTenantId, setupCompleted: true});
    if(!informationAboutThisTenant) {
      throw 'tenantNotFound';
    }

    let state = Buffer.from(JSON.stringify({entraTenantId, token})).toString('base64url');

    // The Fleet server checks that the ID token's nonce matches the one-time token, which ties this sign-in to its registration.
    let nonce = require('crypto').createHash('sha256').update(token).digest('hex');

    let signInParams = new URLSearchParams({
      client_id: sails.config.custom.compliancePartnerClientId,// eslint-disable-line camelcase
      response_type: 'code',// eslint-disable-line camelcase
      response_mode: 'query',// eslint-disable-line camelcase
      scope: 'openid profile',
      redirect_uri: `${sails.config.custom.baseUrl}/api/v1/microsoft-compliance-partner/device-sign-in/callback`,// eslint-disable-line camelcase
      state: state,
      nonce: nonce,
      // Makes Microsoft fail the sign-in instead of leaving the device ID out of the ID token.
      claims: JSON.stringify({id_token: {deviceid: {essential: true}}}),// eslint-disable-line camelcase
    });

    return `https://login.microsoftonline.com/${encodeURIComponent(informationAboutThisTenant.entraTenantId)}/oauth2/v2.0/authorize?${signInParams.toString()}`;

  }


};
