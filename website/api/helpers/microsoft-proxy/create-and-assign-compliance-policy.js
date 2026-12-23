module.exports = {


  friendlyName: 'Create and assign compliance policy',


  description: 'Makes sure a Microsoft compliance tenant has a partner compliance policy for a platform, and assigns it to the "Fleet conditional access" Entra ID group.',


  extendedDescription: 'An existing policy for the platform is reused, so this helper can be called again for a tenant that already has one. Each call replaces the policy\'s group assignments with the "Fleet conditional access" group.',


  sideEffects: 'idempotent',


  inputs: {
    complianceTenantRecordId: {
      type: 'number',
      required: true,
    },
    platform: {
      type: 'string',
      required: true,
      isIn: ['macOS', 'iOS'],
    },
  },


  exits: {

    success: {
      outputFriendlyName: 'Policy ID',
      outputDescription: 'The ID of the partner compliance policy that was assigned.',
    },

    groupNotFound: {
      description: 'The tenant has no "Fleet conditional access" Entra ID group.',
    },

    microsoftApiError: {
      description: 'A Microsoft API failed or returned an unexpected response.',
      outputFriendlyName: 'Error detail',
      outputDescription: 'A description of the failure that can be shown to an admin.',
    },

  },


  fn: async function ({complianceTenantRecordId, platform}) {

    let informationAboutThisTenant = await MicrosoftComplianceTenant.findOne({id: complianceTenantRecordId});
    if(!informationAboutThisTenant) {
      throw new Error(`No matching tenant record could be found with the specified ID. (${complianceTenantRecordId})`);
    }
    let entraTenantId = informationAboutThisTenant.entraTenantId;

    let accessTokenAndApiUrls = await sails.helpers.microsoftProxy.getAccessTokenAndApiUrls.with({
      complianceTenantRecordId: informationAboutThisTenant.id
    }).intercept((err)=>{
      return {microsoftApiError: `Error occurred when retrieving API tokens and URLs for this tenant. Full error: ${require('util').inspect(err, {depth: null})}`};
    });
    let manageApiAccessToken = accessTokenAndApiUrls.manageApiAccessToken;
    let graphAccessToken = accessTokenAndApiUrls.graphAccessToken;
    let tenantDataSyncUrl = accessTokenAndApiUrls.tenantDataSyncUrl;

    // Look for this tenant's existing policy for this platform, and create one if there is none.
    // Note: A tenant can have one policy per platform, so the list is filtered by platform.
    // If creating returns 409, a policy for this platform was created since it was listed (e.g., by a concurrent request), so list again.
    let policyId;
    let alreadyTriedCreatingPolicy = false;
    while(!policyId) {
      let getPoliciesResponse = await sails.helpers.http.sendHttpRequest.with({
        method: 'GET',
        url: `${tenantDataSyncUrl}/PartnerCompliancePolicies?api-version=1.6`,
        headers: {
          'Authorization': `Bearer ${manageApiAccessToken}`,
          'Content-Type': 'application/json'
        }
      }).intercept((err)=>{
        return {microsoftApiError: `An error occurred when listing the compliance policies of this tenant. Full error: ${require('util').inspect(err, {depth: null})}`};
      });
      let parsedPoliciesResponse;
      // An empty body can mean a partial setup state from a previous attempt, or missing API permissions on the enterprise app registration.
      if(!getPoliciesResponse.body) {
        sails.log.warn(`Microsoft's PartnerCompliancePolicies API returned an empty response body for tenant ${entraTenantId}. Status: ${getPoliciesResponse.statusCode}. Response headers: ${require('util').inspect(getPoliciesResponse.headers, {depth: 1})}`);
        throw {microsoftApiError: `Microsoft's PartnerCompliancePolicies API returned an empty response (HTTP ${getPoliciesResponse.statusCode}). This may indicate a partial setup state from a previous attempt, or missing API permissions on the Fleet enterprise app registration.`};
      }
      try {
        parsedPoliciesResponse = JSON.parse(getPoliciesResponse.body);
      } catch(err) {
        sails.log.warn(`An error occured when parsing the JSON response body from the PartnerCompliancePolicies endpoint for a microsoft compliance tenant (entra tenant id: ${entraTenantId}). Status: ${getPoliciesResponse.statusCode}. Body snippet: ${String(getPoliciesResponse.body).slice(0, 200)}. Full error:`, err);
        throw {microsoftApiError: `Could not parse response from Microsoft's PartnerCompliancePolicies API (HTTP ${getPoliciesResponse.statusCode}).`};
      }
      if(!_.isObject(parsedPoliciesResponse) || !Array.isArray(parsedPoliciesResponse.value)) {
        sails.log.warn(`The response body from PartnerCompliancePolicies did not contain the expected 'value' array for tenant ${entraTenantId}. Parsed response: ${require('util').inspect(parsedPoliciesResponse, {depth: 2})}`);
        throw {microsoftApiError: `Microsoft's PartnerCompliancePolicies API returned an unexpected response shape (missing 'value' array). This may indicate a partial setup state or missing API permissions on the Fleet enterprise app registration.`};
      }
      let existingPolicyForThisPlatform = _.find(parsedPoliciesResponse.value, (policy)=>{
        return typeof policy.Platform === 'string' && policy.Platform.toLowerCase() === platform.toLowerCase();
      });
      if(existingPolicyForThisPlatform) {
        policyId = existingPolicyForThisPlatform.Id;
        break;
      }
      if(alreadyTriedCreatingPolicy) {
        throw {microsoftApiError: `Microsoft's PartnerCompliancePolicies API reported that a compliance policy already exists (HTTP 409), but no ${platform} policy was found on this tenant.`};
      }
      alreadyTriedCreatingPolicy = true;

      let createPolicyResponse = await sails.helpers.http.sendHttpRequest.with({
        method: 'POST',
        url: `${tenantDataSyncUrl}/PartnerCompliancePolicies?api-version=1.6`,
        headers: {
          'Authorization': `Bearer ${manageApiAccessToken}`,
          'Content-Type': 'application/json'
        },
        body: {
          DisplayName: platform === 'macOS' ? 'Fleet compliance policy' : `Fleet compliance policy (${platform})`,
          Description: 'Compliance policy managed by Fleet',
          Platform: platform,
          PartnerManagedCompliance: true
        }
      })
      .tolerate({raw:{statusCode: 409}}, ()=>{
        return {statusCode: 409};
      })
      .intercept((err)=>{
        return {microsoftApiError: `An error occurred when creating a ${platform} compliance policy on this tenant. Full error: ${require('util').inspect(err, {depth: null})}`};
      });

      if(createPolicyResponse.statusCode === 409) {
        continue;
      } else if(createPolicyResponse.statusCode === 204) {
        // Microsoft can answer this request with a 204 and no body, pointing to the created policy in the Location header instead.
        // e.g., https://<tenantDataSyncUrl host>/StatelessPartnerTenantDataSyncService/PartnerCompliancePolicies(guid'<policy id>')
        let locationHeader = createPolicyResponse.headers ? createPolicyResponse.headers.location : undefined;
        let policyIdMatchFromLocationHeader = typeof locationHeader === 'string' ? locationHeader.match(/\/PartnerCompliancePolicies\(guid'([0-9a-fA-F-]{36})'\)$/) : null;
        if(!policyIdMatchFromLocationHeader) {
          sails.log.warn(`Microsoft's PartnerCompliancePolicies API returned a 204 response without a usable Location header for tenant ${entraTenantId}. Location header: ${locationHeader}. Response headers: ${require('util').inspect(createPolicyResponse.headers, {depth: 1})}`);
          throw {microsoftApiError: `Microsoft's PartnerCompliancePolicies API returned an empty response (HTTP 204) without a Location header that identifies the created compliance policy.`};
        }
        policyId = policyIdMatchFromLocationHeader[1];
      } else {
        let parsedCreatePolicyResponse;
        if(!createPolicyResponse.body) {
          sails.log.warn(`Microsoft's PartnerCompliancePolicies API returned an empty response body after creating a ${platform} compliance policy for tenant ${entraTenantId}. Status: ${createPolicyResponse.statusCode}. Response headers: ${require('util').inspect(createPolicyResponse.headers, {depth: 1})}`);
          throw {microsoftApiError: `Microsoft's PartnerCompliancePolicies API returned an empty response (HTTP ${createPolicyResponse.statusCode}). This may indicate a partial setup state from a previous attempt, or missing API permissions on the Fleet enterprise app registration.`};
        }
        try {
          parsedCreatePolicyResponse = JSON.parse(createPolicyResponse.body);
        } catch(err) {
          sails.log.warn(`An error occured when parsing the JSON response body after creating a ${platform} compliance policy for a microsoft compliance tenant (entra tenant id: ${entraTenantId}). Status: ${createPolicyResponse.statusCode}. Body snippet: ${String(createPolicyResponse.body).slice(0, 200)}. Full error:`, err);
          throw {microsoftApiError: `Could not parse response from Microsoft's PartnerCompliancePolicies API (HTTP ${createPolicyResponse.statusCode}).`};
        }
        policyId = _.isObject(parsedCreatePolicyResponse) ? parsedCreatePolicyResponse.Id : undefined;
        if(!policyId) {
          sails.log.warn(`Microsoft's PartnerCompliancePolicies API did not return the ID of a created ${platform} compliance policy for tenant ${entraTenantId}. Parsed response: ${require('util').inspect(parsedCreatePolicyResponse, {depth: 2})}`);
          throw {microsoftApiError: `Microsoft's PartnerCompliancePolicies API did not return the ID of the created compliance policy (HTTP ${createPolicyResponse.statusCode}).`};
        }
      }
    }

    // The nil GUID is the default 'no ID' value, not a generated policy ID, so don't try to assign it.
    if(policyId === '00000000-0000-0000-0000-000000000000') {
      sails.log.warn(`Microsoft's PartnerCompliancePolicies API returned an all-zero ${platform} policy ID for tenant ${entraTenantId}.`);
      throw {microsoftApiError: `Microsoft's PartnerCompliancePolicies API returned an all-zero compliance policy ID.`};
    }

    // Use the Microsoft Graph API to retreive the ID of the "Fleet conditional access" Entra ID group that the customer created to assign the policy to.
    let groupResponse = await sails.helpers.http.sendHttpRequest.with({
      method: 'GET',
      url: `https://graph.microsoft.com/v1.0/groups?$filter=${encodeURIComponent(`displayName eq 'Fleet conditional access'`)}`,
      headers: {
        'Authorization': `Bearer ${graphAccessToken}`
      }
    }).intercept((err)=>{
      return {microsoftApiError: `An error occurred when searching for the "Fleet conditional access" Entra ID group. Full error: ${require('util').inspect(err, {depth: null})}`};
    });
    let parsedGroupResponse;
    try {
      parsedGroupResponse = JSON.parse(groupResponse.body);
    } catch(err) {
      sails.log.warn(`An error occured when parsing the JSON response body returned by the Microsoft graph API for a Microsoft compliance tenant (entra tenant id: ${entraTenantId}). Status: ${groupResponse.statusCode}. Body snippet: ${String(groupResponse.body).slice(0, 200)}. Full error:`, err);
      throw {microsoftApiError: `Could not parse response from Microsoft's Graph API (HTTP ${groupResponse.statusCode}) when searching for the "Fleet conditional access" group.`};
    }
    if(!_.isObject(parsedGroupResponse) || !Array.isArray(parsedGroupResponse.value) || parsedGroupResponse.value.length === 0) {
      throw 'groupNotFound';
    }
    let groupId = parsedGroupResponse.value[0].id;

    // Note: This replaces any existing assignments of the policy.
    let assignPolicyResponse = await sails.helpers.http.sendHttpRequest.with({
      method: 'POST',
      url: `${tenantDataSyncUrl}/PartnerCompliancePolicies(guid'${encodeURIComponent(policyId)}')/Assign?api-version=1.6`,
      headers: {
        'Authorization': `Bearer ${manageApiAccessToken}`,
        'Content-Type': 'application/json'
      },
      body: {
        assignments: [
          groupId
        ]
      }
    }).intercept((err)=>{
      return {microsoftApiError: `An error occurred when assigning the ${platform} compliance policy to the "Fleet conditional access" group. Full error: ${require('util').inspect(err, {depth: null})}`};
    });

    // Log responses from Micrsoft APIs for Fleet's integration.
    if(informationAboutThisTenant.fleetInstanceUrl === 'https://dogfood.fleetdm.com') {
      sails.log.info(`Microsoft proxy: assigned the ${platform} compliance policy ${policyId} to group ${groupId}: ${assignPolicyResponse.body}`);
    }

    return policyId;
  }


};
