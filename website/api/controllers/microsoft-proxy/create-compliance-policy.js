module.exports = {


  friendlyName: 'Create compliance policy',


  description: 'Makes sure a connected Microsoft compliance tenant has a partner compliance policy for a platform, assigned to the "Fleet conditional access" Entra ID group.',


  extendedDescription: 'Setup creates the macOS and iOS policies. The Fleet server calls this endpoint when an admin turns on conditional access for a platform, so tenants that connected before that platform was supported don\'t need to reconnect. Calling it again for a tenant that already has the policy reassigns the existing one.',


  inputs: {
    entraTenantId: {
      type: 'string',
      required: true,
      regex: /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i,
    },
    fleetServerSecret: {
      type: 'string',
      required: true,
    },
    platform: {
      type: 'string',
      required: true,
      isIn: ['macOS', 'iOS', 'android'],// Microsoft's spellings, which its API requires.
    },
  },


  exits: {
    success: { description: 'The tenant has a compliance policy for this platform, assigned to the "Fleet conditional access" group.' },
    unauthorized: { description: 'A request contained an invalid entraTenantId/fleetServerSecret combination.', responseType: 'unauthorized' },
    setupNotCompleted: { description: 'This Microsoft compliance tenant has an incomplete setup.', responseType: 'badRequest' },
    groupNotFound: { description: 'No "Fleet conditional access" Entra ID group was found on this Entra tenant.', responseType: 'notFound' },
    microsoftApiError: { description: 'A Microsoft API failed or returned an unexpected response.' },
  },


  fn: async function ({entraTenantId, fleetServerSecret, platform}) {

    // Records are matched on the exact tenant ID string, so normalize its case.
    entraTenantId = entraTenantId.toLowerCase();

    let informationAboutThisTenant = await MicrosoftComplianceTenant.findOne({entraTenantId: entraTenantId, fleetServerSecret: fleetServerSecret});
    if(!informationAboutThisTenant) {
      throw 'unauthorized';
    }

    if(!informationAboutThisTenant.setupCompleted) {
      throw 'setupNotCompleted';
    }

    let policyId = await sails.helpers.microsoftProxy.createAndAssignCompliancePolicy.with({
      complianceTenantRecordId: informationAboutThisTenant.id,
      platform: platform,
    })
    .intercept('groupNotFound', 'groupNotFound')
    .intercept('microsoftApiError', (err)=>{
      sails.log.warn(`An error occurred when creating and assigning the ${platform} compliance policy on a Microsoft compliance tenant (entra tenant id: ${entraTenantId}). Error: ${err.raw}`);
      return 'microsoftApiError';
    });

    return {
      policy_id: policyId,// eslint-disable-line camelcase
    };

  }


};
