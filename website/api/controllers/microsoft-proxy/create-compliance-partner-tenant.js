module.exports = {


  friendlyName: 'Create compliance partner tenant',


  description: 'Creates a new Microsoft compliance partner tenant record for a provided tenant ID and returns a generated secret.',


  inputs: {
    entraTenantId: {
      type: 'string',
      required: true,
      regex: /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i,
    },
  },


  exits: {
    success: { description: 'Details about a new Microsoft compliance tenant have been returned to a Fleet instance' },
    connectionAlreadyExists: {description: 'A Microsoft compliance tenant already exists for the provided entra tenant id.', statusCode: 409},
    missingOriginHeader: { description: 'No Origin header set', responseType: 'badRequest'},
  },


  fn: async function ({entraTenantId}) {

    // Records are matched on the exact tenant ID string, so normalize its case.
    entraTenantId = entraTenantId.toLowerCase();

    // Return a badRequest response if the origin header is missing.
    if(!this.req.get('origin')) {// Note: req.get() is case insensitive.
      throw 'missingOriginHeader';
    }

    // Look for an existing microsoftComplianceTenant record using the provided entraTenantId.
    let existingComplianceTenant = await MicrosoftComplianceTenant.findOne({entraTenantId});
    // If we have a record for this entra tenant ID, return a 409 response. (The user will need to delete the existing integration in the Fleet UI before creating a new one.)
    if(existingComplianceTenant) {
      throw 'connectionAlreadyExists';
    }

    // Create a new database record for this tenant.
    let newTenant = await MicrosoftComplianceTenant.create({
      fleetServerSecret: sails.helpers.strings.random.with({len: 30}),
      entraTenantId: entraTenantId,
      fleetInstanceUrl: this.req.get('origin'),
      setupCompleted: false,
    })
    .fetch()
    .intercept('E_UNIQUE', 'connectionAlreadyExists');


    return {
      fleet_server_secret: newTenant.fleetServerSecret,// eslint-disable-line camelcase
      entra_tenant_id: entraTenantId,// eslint-disable-line camelcase
    };

  }


};
