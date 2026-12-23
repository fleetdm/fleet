module.exports = {


  friendlyName: 'Get tenants admin consent status',


  description: 'Updates the admin consent status of a MicrosoftComplianceTenant record and if the admin consented, completes the setup of the new tenant.',


  inputs: {
    tenant: {
      type: 'string',
      description: 'The entra tenant ID of a Microsoft Compliance Partner tenant',
      regex: /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i,
    },
    state: {
      type: 'string',
      description: 'A token used to authenticate this request for a provided entra tenant.',
      required: true,
    },
    error: {
      type: 'string',
      description: 'This value is only present if an entra admin did approve the permissions for the compliance partner policy'
    },
    error_description: {// eslint-disable-line camelcase
      type: 'string',
      description: 'This value is only present if an entra admin did approve the permissions for the compliance partner policy'
    }
  },


  exits: {
    success: { description: 'The admin consent status of compliance tenant was successfully updated.', responseType: 'redirect'},
    redirect: { responseType: 'redirect' },
    adminDidNotConsent: { description: 'An entra admin did not grant permissions to the Fleet compliance partner application for entra', responseType: 'ok'},
    noMatchingTenant: { description: 'This request did not match any existing Microsoft compliance tenant', responseType: 'notFound'},
    badRequest: { description: 'This request is missing a tenant or state value', responseType: 'badRequest'}
  },


  fn: async function ({tenant, state, error, error_description}) {// eslint-disable-line camelcase

    // If an error or error_description are provided, then the admin did not consent, and we will return a 200 response.
    if(error || error_description) {// eslint-disable-line camelcase
      // If an admin did not consent (or a user who started connecting the integration does not have admin permissions), try to match the provided state to a MicrosoftComplianceTenant record, and redirect to that.
      // IMPORTANT: Don't change the below setupError value. The error string is checked by the Fleet UI frontend.
      let newSetupError = 'A Microsoft Entra admin did not consent to the permissions requested by the conditional access integration.';
      let tenantRecordWithThisState = await MicrosoftComplianceTenant.findOne({stateTokenForAdminConsent: state});
      // If we couldn't find a MicrosoftComplianceTenant record with this state, return a notFound response.
      // Note: This can happen if a user visits the conditional access integration page on their Fleet instance.
      // FUTURE: handle edge cases where the state stored on the database record is regenerated during the admin consent flow.
      if(!tenantRecordWithThisState) {
        throw 'noMatchingTenant';
      } else {
        await MicrosoftComplianceTenant.updateOne({id: tenantRecordWithThisState.id}).set({setupError: newSetupError});
        throw {redirect: tenantRecordWithThisState.fleetInstanceUrl + '/settings/integrations/conditional-access'};
      }
    } else if (!tenant) {
      throw 'badRequest';
    }

    // Records are matched on the exact tenant ID string, so normalize its case.
    tenant = tenant.toLowerCase();

    let informationAboutThisTenant = await MicrosoftComplianceTenant.findOne({entraTenantId: tenant, stateTokenForAdminConsent: state});
    // If no tenant was found that matches the provided tenant id and state, return a not found response.
    if(!informationAboutThisTenant) {
      throw 'noMatchingTenant';
    } else {
      let fleetInstanceUrlToRedirectTo = informationAboutThisTenant.fleetInstanceUrl + '/settings/integrations/conditional-access';

      // Use the microsoftProcy.getAccessTokenAndApiUrls helper to get an access token and API urls for this tenant.
      let accessTokenAndApiUrls = await sails.helpers.microsoftProxy.getAccessTokenAndApiUrls.with({
        complianceTenantRecordId: informationAboutThisTenant.id
      }).intercept(async (err)=>{
        // IMPORTANT: Don't change the below setupError value. The error string is checked by the Fleet UI frontend.
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError:  `Error occurred when retrieving API tokens and URLs for a new tenant. Full error: ${require('util').inspect(err, {depth: null})}`});
        sails.log.warn(`When retrieving API tokens and the URLs of API endpoints to provision new Microsoft compliance tenant, the getAccessTokenAndApiUrls helper returned an error. Full error: ${require('util').inspect(err, {depth: 3})}`);
        return {redirect: fleetInstanceUrlToRedirectTo };
      });

      let manageApiAccessToken = accessTokenAndApiUrls.manageApiAccessToken;
      // Unused until the Entra admin role check that reads it lands; then remove this eslint-disable.
      let graphAccessToken = accessTokenAndApiUrls.graphAccessToken;// eslint-disable-line no-unused-vars
      let tenantDataSyncUrl = accessTokenAndApiUrls.tenantDataSyncUrl;
      // let partnerCompliancePoliciesUrl = accessTokenAndApiUrls.partnerCompliancePoliciesUrl;

      // Send a request to provision the new compliance tenant.
      let complianceTenantProvisionResponse = await sails.helpers.http.sendHttpRequest.with({
        method: 'PUT',
        url: `${tenantDataSyncUrl}/PartnerTenants(guid'${informationAboutThisTenant.entraTenantId}')?api-version=1.6`,
        headers: {
          'Authorization': `Bearer ${manageApiAccessToken}`,
          'Prefer': 'return-content'
        },
        body: {
          Provisioned: 1,// 1 = provisioned, 2 = deprovisioned.
          PartnerEnrollmentUrl: `https://fleetdm.com/microsoft-compliance-partner/enroll`,
          PartnerRemediationUrl: `https://fleetdm.com/microsoft-compliance-partner/remediate`,
        }
      }).intercept(async (err)=>{
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError:  `${require('util').inspect(err, {depth: null})}`});
        sails.log.warn(`an error occurred when provisioning a new Microsoft compliance tenant. Full error: ${require('util').inspect(err, {depth: 3})}`);
        return {redirect: fleetInstanceUrlToRedirectTo };
      });
      // Log responses from Micrsoft APIs for Fleet's integration
      if(informationAboutThisTenant.fleetInstanceUrl === 'https://dogfood.fleetdm.com') {
        sails.log.info(`Microsoft proxy: receive-redirect-from-microsoft provisioned a new tenant: ${complianceTenantProvisionResponse.body}`);
      }
      // Example response:
      // HTTP/1.1 200 OK
      // {
      //   "Key": "bd0d0eec-06a2-4a0f-9296-184e76f67e5a",
      //   "ContextId": "<Entra tenant id>", // This is the Entra ID tenant ID
      //   "Provisioned": 1,
      //   "HttpStatusCode": 200,
      //   "ErrorDetail": null
      // }

      // Microsoft can respond with a 200 status code and report a provisioning failure in the response body.
      // If we continued, the request to create a compliance policy would be silently ignored (204 + an all-zero policy ID).
      if(!complianceTenantProvisionResponse.body) {
        sails.log.warn(`Microsoft's PartnerTenants API returned an empty response body when provisioning tenant ${informationAboutThisTenant.entraTenantId}. Status: ${complianceTenantProvisionResponse.statusCode}. Response headers: ${require('util').inspect(complianceTenantProvisionResponse.headers, {depth: 1})}`);
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: `Provisioning failed: Microsoft's PartnerTenants API returned an empty response (HTTP ${complianceTenantProvisionResponse.statusCode}) when provisioning Fleet as a compliance partner on this Entra tenant.`});
        throw {redirect: fleetInstanceUrlToRedirectTo };
      }
      let parsedProvisionResponse;
      try {
        parsedProvisionResponse = JSON.parse(complianceTenantProvisionResponse.body);
      } catch(err){
        sails.log.warn(`An error occured when parsing the JSON response body from the PartnerTenants endpoint for a microsoft compliance tenant. Status: ${complianceTenantProvisionResponse.statusCode}. Body length: ${complianceTenantProvisionResponse.body.length}. Body snippet: ${String(complianceTenantProvisionResponse.body).slice(0, 200)}. Full error:`, err);
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError:  `Provisioning failed: Could not parse response from Microsoft's PartnerTenants API (HTTP ${complianceTenantProvisionResponse.statusCode}). Underlying error: ${require('util').inspect(err, {depth: null})}`});
        throw {redirect: fleetInstanceUrlToRedirectTo };
      }
      if(!_.isObject(parsedProvisionResponse) || parsedProvisionResponse.Provisioned !== 1 || parsedProvisionResponse.ErrorDetail !== null) {
        sails.log.warn(`Microsoft's PartnerTenants API did not report that tenant ${informationAboutThisTenant.entraTenantId} was provisioned. Status: ${complianceTenantProvisionResponse.statusCode}. Response headers: ${require('util').inspect(complianceTenantProvisionResponse.headers, {depth: 1})}. Response body: ${require('util').inspect(parsedProvisionResponse, {depth: 3})}`);
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: `Provisioning failed: Microsoft's PartnerTenants API did not provision Fleet as a compliance partner on this Entra tenant (HTTP ${complianceTenantProvisionResponse.statusCode}). Provisioned: ${_.isObject(parsedProvisionResponse) ? parsedProvisionResponse.Provisioned : undefined}. ErrorDetail: ${require('util').inspect(_.isObject(parsedProvisionResponse) ? parsedProvisionResponse.ErrorDetail : parsedProvisionResponse, {depth: 3})}`});
        throw {redirect: fleetInstanceUrlToRedirectTo };
      }


      // Create (or find) the macOS and iOS compliance policies and assign them to the "Fleet conditional access" group.
      // Note: Tenants that connected before the iOS policy was added here get it from create-compliance-policy, when the Fleet server turns on iOS/iPadOS.
      // Other platforms (e.g., Android) are only added through create-compliance-policy, so setup doesn't create policies for platforms the tenant's Fleet server doesn't support.
      for(let platform of ['macOS', 'iOS']) {
        await sails.helpers.microsoftProxy.createAndAssignCompliancePolicy.with({
          complianceTenantRecordId: informationAboutThisTenant.id,
          platform: platform,
        })
        .intercept('groupNotFound', async ()=>{
          sails.log.warn(`When an Entra tenant (${informationAboutThisTenant.fleetInstanceUrl}) tried setting up a conditional access integration, no "Fleet conditional access" Entra ID group was found on this Entra tenant.`);
          // IMPORTANT: Don't change the below setupError value. The error string is checked by the Fleet UI frontend.
          await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError:  `No "Fleet conditional access" Entra ID group was found on this Entra tenant.`});
          return {redirect: fleetInstanceUrlToRedirectTo};
        })
        .intercept('microsoftApiError', async (err)=>{
          await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: err.raw});
          sails.log.warn(`An error occurred when creating and assigning the ${platform} compliance policy on a Microsoft compliance tenant (entra tenant id: ${informationAboutThisTenant.entraTenantId}). Error: ${err.raw}`);
          return {redirect: fleetInstanceUrlToRedirectTo};
        });
      }

      // Update the database record to show that setup was completed for this compliance tenant.
      await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({
        setupCompleted: true,
        adminConsented: true,
        stateTokenForAdminConsent: undefined,
      });

      // Redirect the user to their Fleet instance.
      return fleetInstanceUrlToRedirectTo;
    }

  }


};
