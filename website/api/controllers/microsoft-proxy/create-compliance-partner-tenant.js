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

    // If this entra tenant has a connection that completed setup, return a 409 response. (The user will need to delete the existing integration in the Fleet UI before creating a new one.)
    // Note: Records that have not completed setup do not block a new one. This endpoint can't tell who controls an Entra tenant,
    // so if they did, anyone could block a tenant from connecting by registering it first. A tenant can have any number of
    // incomplete records; the one that completes setup wins (see receive-redirect-from-microsoft), and the send-entra-heartbeat-requests script removes old ones.
    let completedRecordsForThisTenant = await MicrosoftComplianceTenant.find({entraTenantId, setupCompleted: true}).limit(1);
    if(completedRecordsForThisTenant.length > 0) {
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
    // Note: This only happens while the production database still has its unique index on entraTenantId.
    .intercept('E_UNIQUE', 'connectionAlreadyExists');


    return {
      fleet_server_secret: newTenant.fleetServerSecret,// eslint-disable-line camelcase
      entra_tenant_id: entraTenantId,// eslint-disable-line camelcase
    };

  }


};
