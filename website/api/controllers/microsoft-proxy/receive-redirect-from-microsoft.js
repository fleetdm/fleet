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
    code: {
      type: 'string',
      description: 'The authorization code Microsoft sends after an Entra user signs in to the tenant. Only present on the second redirect to this endpoint.',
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


  fn: async function ({tenant, state, code, error, error_description}) {// eslint-disable-line camelcase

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
    } else if (!tenant && !code) {
      throw 'badRequest';
    }

    let redirectUriForThisEndpoint = `${sails.config.custom.baseUrl}/api/v1/microsoft-compliance-partner/adminconsent`;

    // Microsoft's admin consent redirect carries no proof that it came from Microsoft, so it does not complete setup.
    // Instead, send the user to sign in to this tenant, and complete setup when they come back with an authorization code.
    if(!code) {
      // Records are matched on the exact tenant ID string, so normalize its case.
      tenant = tenant.toLowerCase();
      let tenantRecordForThisConsent = await MicrosoftComplianceTenant.findOne({entraTenantId: tenant, stateTokenForAdminConsent: state});
      if(!tenantRecordForThisConsent) {
        throw 'noMatchingTenant';
      }
      // The nonce is derived from the state token so the ID token can be tied to this record without storing another value.
      let nonceForThisSignIn = require('crypto').createHash('sha256').update(state).digest('hex');
      throw {redirect: `https://login.microsoftonline.com/${tenant}/oauth2/v2.0/authorize?client_id=${encodeURIComponent(sails.config.custom.compliancePartnerClientId)}&response_type=code&response_mode=query&scope=openid%20profile&state=${encodeURIComponent(state)}&nonce=${nonceForThisSignIn}&redirect_uri=${encodeURIComponent(redirectUriForThisEndpoint)}`};
    }

    let informationAboutThisTenant = await MicrosoftComplianceTenant.findOne({stateTokenForAdminConsent: state});
    // If no tenant was found that matches the provided state, return a not found response.
    if(!informationAboutThisTenant) {
      throw 'noMatchingTenant';
    } else {
      let fleetInstanceUrlToRedirectTo = informationAboutThisTenant.fleetInstanceUrl + '/settings/integrations/conditional-access';

      // Exchange the authorization code for an ID token.
      // Note: The token endpoint is specific to this record's tenant, so a code issued for another tenant is rejected by Microsoft.
      let signInTokenResponse = await sails.helpers.http.sendHttpRequest.with({
        method: 'POST',
        url: `https://login.microsoftonline.com/${informationAboutThisTenant.entraTenantId}/oauth2/v2.0/token`,
        enctype: 'application/x-www-form-urlencoded',
        body: {
          client_id: sails.config.custom.compliancePartnerClientId,// eslint-disable-line camelcase
          client_secret: sails.config.custom.compliancePartnerClientSecret,// eslint-disable-line camelcase
          grant_type: 'authorization_code',// eslint-disable-line camelcase
          code: code,
          redirect_uri: redirectUriForThisEndpoint,// eslint-disable-line camelcase
          scope: 'openid profile',
        }
      }).intercept(async (err)=>{
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: 'Could not verify the Microsoft Entra sign-in for this tenant.'});
        sails.log.warn(`When exchanging an authorization code for a Microsoft compliance tenant (entra tenant id: ${informationAboutThisTenant.entraTenantId}), an error occurred. Full error: ${require('util').inspect(err, {depth: 3})}`);
        return {redirect: fleetInstanceUrlToRedirectTo };
      });

      // The ID token came directly from Microsoft's token endpoint over TLS, so its signature is not checked here.
      let signInClaims;
      try {
        signInClaims = JSON.parse(Buffer.from(JSON.parse(signInTokenResponse.body).id_token.split('.')[1], 'base64url').toString());
      } catch(err) {
        sails.log.warn(`When parsing the ID token returned for a Microsoft compliance tenant (entra tenant id: ${informationAboutThisTenant.entraTenantId}), an error occurred. Full error: ${require('util').inspect(err)}`);
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: 'Could not verify the Microsoft Entra sign-in for this tenant.'});
        throw {redirect: fleetInstanceUrlToRedirectTo };
      }

      let expectedNonce = require('crypto').createHash('sha256').update(state).digest('hex');
      if(signInClaims.tid !== informationAboutThisTenant.entraTenantId || signInClaims.nonce !== expectedNonce || signInClaims.aud !== sails.config.custom.compliancePartnerClientId) {
        sails.log.warn(`A sign-in for a Microsoft compliance tenant (entra tenant id: ${informationAboutThisTenant.entraTenantId}) did not match this tenant. tid: ${signInClaims.tid}, aud: ${signInClaims.aud}, nonce matched: ${signInClaims.nonce === expectedNonce}`);
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: 'The Microsoft Entra sign-in did not match this tenant.'});
        throw {redirect: fleetInstanceUrlToRedirectTo };
      }

      // If another record for this tenant has already completed setup, don't provision this one.
      // Note: The sign-in redirect has no tenant parameter, so use the tenant ID from the record.
      let completedRecordsForThisTenant = await MicrosoftComplianceTenant.find({entraTenantId: informationAboutThisTenant.entraTenantId, setupCompleted: true, id: {'!=': informationAboutThisTenant.id}}).limit(1);
      if(completedRecordsForThisTenant.length > 0) {
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: 'This Entra tenant is already connected to a Fleet instance.'});
        throw {redirect: fleetInstanceUrlToRedirectTo };
      }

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
      let graphAccessToken = accessTokenAndApiUrls.graphAccessToken;
      let tenantDataSyncUrl = accessTokenAndApiUrls.tenantDataSyncUrl;
      // let partnerCompliancePoliciesUrl = accessTokenAndApiUrls.partnerCompliancePoliciesUrl;

      // Only a Global Administrator or Privileged Role Administrator of the tenant can complete setup.
      // Note: The user's roles are read from the Graph API because Microsoft does not include them in the ID token unless the app registration is configured to.
      // [?]: https://learn.microsoft.com/en-us/graph/api/user-list-transitivememberof
      // [?]: https://learn.microsoft.com/en-us/entra/identity/role-based-access-control/permissions-reference
      let entraAdminRoleTemplateIds = ['62e90394-69f5-4237-9190-012177145e10', 'e8611ab8-c189-46e8-94e1-60213ab1f814'];
      let roleTemplateIdsOfSignedInUser = [];
      if(typeof signInClaims.oid === 'string' && signInClaims.oid.match(/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i)) {
        let directoryRolesResponse = await sails.helpers.http.get.with({
          url: `https://graph.microsoft.com/v1.0/users/${signInClaims.oid}/transitiveMemberOf/microsoft.graph.directoryRole?$count=true`,
          headers: {
            'Authorization': `Bearer ${graphAccessToken}`,
            'ConsistencyLevel': 'eventual',
          }
        }).intercept(async (err)=>{
          await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: 'Could not verify the Microsoft Entra sign-in for this tenant.'});
          sails.log.warn(`When getting the directory roles of the signed-in user for a Microsoft compliance tenant (entra tenant id: ${informationAboutThisTenant.entraTenantId}), an error occurred. Full error: ${require('util').inspect(err, {depth: 3})}`);
          return {redirect: fleetInstanceUrlToRedirectTo };
        });
        roleTemplateIdsOfSignedInUser = _.pluck(directoryRolesResponse.value, 'roleTemplateId');
      }
      if(_.intersection(roleTemplateIdsOfSignedInUser, entraAdminRoleTemplateIds).length === 0) {
        sails.log.warn(`A sign-in for a Microsoft compliance tenant (entra tenant id: ${informationAboutThisTenant.entraTenantId}) was not by a Global Administrator or Privileged Role Administrator. oid: ${signInClaims.oid}, role template IDs: ${require('util').inspect(roleTemplateIdsOfSignedInUser)}`);
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: 'The Microsoft Entra user who signed in is not a Global Administrator or Privileged Role Administrator of this tenant.'});
        throw {redirect: fleetInstanceUrlToRedirectTo };
      }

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


      // (2025-05-14) Testing note: If a request after this request fails, the request to create a policy will return a 409 error on subsequent runs.
      // Now send a request to create a new compliance policy on the tenant.
      let createPolicyResponse = await sails.helpers.http.sendHttpRequest.with({
        method: 'POST',
        url: `${tenantDataSyncUrl}/PartnerCompliancePolicies?api-version=1.6`,
        headers: {
          'Authorization': `Bearer ${manageApiAccessToken}`,
          'Content-Type': 'application/json'
        },
        body: {
          DisplayName: 'Fleet compliance policy',
          Description: 'Compliance policy managed by Fleet',
          Platform: 'macOS',
          PartnerManagedCompliance: true
        }
      }).tolerate({raw:{statusCode: 409}}, async ()=>{
        // If a partner compliance policy already exists, send a request to get all policies and return the previously created policy.
        let getPoliciesResponse = await sails.helpers.http.sendHttpRequest.with({
          method: 'GET',
          url: `${tenantDataSyncUrl}/PartnerCompliancePolicies?api-version=1.6`,
          headers: {
            'Authorization': `Bearer ${manageApiAccessToken}`,
            'Content-Type': 'application/json'
          }
        });
        return getPoliciesResponse;
      }).intercept(async (err)=>{
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError:  `${require('util').inspect(err, {depth: null})}`});
        sails.log.warn(`An error occurred when creating a new compliance policy on a Microsoft compliance tenant. Full error: ${require('util').inspect(err, {depth: 3})}`);
        return {redirect: fleetInstanceUrlToRedirectTo };
      });

      // Log responses from Micrsoft APIs for Fleet's integration
      if(informationAboutThisTenant.fleetInstanceUrl === 'https://dogfood.fleetdm.com') {
        sails.log.info(`Microsoft proxy: receive-redirect-from-microsoft created/found a compliance policy: ${createPolicyResponse.body}`);
      }

      // Example response:
      // HTTP/1.1 201 Created
      // {
      //   “odata.metadata”: “…”,
      //   “odata.id”: “…”,
      //   “odata.etag”: “…”,
      //   “Id”: “<GuidValue>”
      //   "DisplayName": "Partner compliance policy",
      //   “Description”: “Policy description”,
      //   “Platform”: “iOS”,
      //   “PartnerPolicyId”: “<GuidValue>”,
      //   “PartnerManagedCompliance”: true
      // }

      // Get the id of the new policy from the API response.
      let createdPolicyId;
      if(createPolicyResponse.statusCode === 204) {
        // Microsoft can answer this request with a 204 and no body, pointing to the created policy in the Location header instead.
        // e.g., https://<tenantDataSyncUrl host>/StatelessPartnerTenantDataSyncService/PartnerCompliancePolicies(guid'<policy id>')
        let locationHeader = createPolicyResponse.headers ? createPolicyResponse.headers.location : undefined;
        let policyIdMatchFromLocationHeader = typeof locationHeader === 'string' ? locationHeader.match(/\/PartnerCompliancePolicies\(guid'([0-9a-fA-F-]{36})'\)$/) : null;
        if(!policyIdMatchFromLocationHeader) {
          sails.log.warn(`Microsoft's PartnerCompliancePolicies API returned a 204 response without a usable Location header for tenant ${informationAboutThisTenant.entraTenantId}. Location header: ${locationHeader}. Response headers: ${require('util').inspect(createPolicyResponse.headers, {depth: 1})}`);
          await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: `Microsoft's PartnerCompliancePolicies API returned an empty response (HTTP 204) without a Location header that identifies the created compliance policy.`});
          throw {redirect: fleetInstanceUrlToRedirectTo };
        }
        createdPolicyId = policyIdMatchFromLocationHeader[1];
      } else {
        let parsedPoliciesResponse;
        // If Microsoft returned an empty body, surface a friendlier error rather than blowing up on JSON.parse.
        // This can happen when the tenant is in a partial-setup state from a previous attempt, or when required API permissions haven't been consented on the enterprise app registration.
        if(!createPolicyResponse.body) {
          sails.log.warn(`Microsoft's PartnerCompliancePolicies API returned an empty response body for tenant ${informationAboutThisTenant.entraTenantId}. Status: ${createPolicyResponse.statusCode}. Response headers: ${require('util').inspect(createPolicyResponse.headers, {depth: 1})}`);
          await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: `Microsoft's PartnerCompliancePolicies API returned an empty response (HTTP ${createPolicyResponse.statusCode}). This may indicate a partial setup state from a previous attempt, or missing API permissions on the Fleet enterprise app registration.`});
          throw {redirect: fleetInstanceUrlToRedirectTo };
        }
        try {
          parsedPoliciesResponse = JSON.parse(createPolicyResponse.body);
        } catch(err){
          sails.log.warn(`An error occured when parsing the JSON response body from the PartnerCompliancePolicies endpoint for a microsoft compliance tenant. Status: ${createPolicyResponse.statusCode}. Body length: ${createPolicyResponse.body.length}. Body snippet: ${String(createPolicyResponse.body).slice(0, 200)}. Full error:`, err);
          await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError:  `Could not parse response from Microsoft's PartnerCompliancePolicies API (HTTP ${createPolicyResponse.statusCode}). Underlying error: ${require('util').inspect(err, {depth: null})}`});
          throw {redirect: fleetInstanceUrlToRedirectTo };
        }
        // Defensive check: Microsoft may return a well-formed but unexpected response shape (missing `value` array) for certain tenant configurations.
        if(!parsedPoliciesResponse.value || !Array.isArray(parsedPoliciesResponse.value) || parsedPoliciesResponse.value.length === 0){
          sails.log.warn(`The response body from PartnerCompliancePolicies did not contain the expected 'value' array for tenant ${informationAboutThisTenant.entraTenantId}. Parsed response: ${require('util').inspect(parsedPoliciesResponse, {depth: 2})}`);
          await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: `Microsoft's PartnerCompliancePolicies API returned an unexpected response shape (missing 'value' array). This may indicate a partial setup state or missing API permissions on the Fleet enterprise app registration.`});
          throw {redirect: fleetInstanceUrlToRedirectTo };
        }
        createdPolicyId = parsedPoliciesResponse.value[0].Id;
      }
      // The nil GUID is the default 'no ID' value, not a generated policy ID, so don't try to assign it.
      if(createdPolicyId === '00000000-0000-0000-0000-000000000000') {
        sails.log.warn(`Microsoft's PartnerCompliancePolicies API returned an all-zero policy ID for tenant ${informationAboutThisTenant.entraTenantId}. Status: ${createPolicyResponse.statusCode}. Response headers: ${require('util').inspect(createPolicyResponse.headers, {depth: 1})}`);
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: `Microsoft's PartnerCompliancePolicies API returned an all-zero compliance policy ID (HTTP ${createPolicyResponse.statusCode}).`});
        throw {redirect: fleetInstanceUrlToRedirectTo };
      }

      // Use the Microsoft Graph API to retreive the ID of the "Fleet conditional access" Entra ID group that the customer created to assign the policy to.
      let groupResponse = await sails.helpers.http.sendHttpRequest.with({
        method: 'GET',
        url: `https://graph.microsoft.com/v1.0/groups?$filter=${encodeURIComponent(`displayName eq 'Fleet conditional access'`)}`,
        headers: {
          'Authorization': `Bearer ${graphAccessToken}`
        }
      }).intercept(async (err)=>{
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError:  `${require('util').inspect(err, {depth: null})}`});
        sails.log.warn(`An error occurred when sending a request to find the "Fleet conditional access" Entra ID group on a Microsoft compliance tenant. Full error: ${require('util').inspect(err, {depth: 3})}`);
        return {redirect: fleetInstanceUrlToRedirectTo };
      });

      // Log responses from Micrsoft APIs for Fleet's integration.
      if(informationAboutThisTenant.fleetInstanceUrl === 'https://dogfood.fleetdm.com') {
        sails.log.info(`Microsoft proxy: receive-redirect-from-microsoft created/found a entra ID group: ${groupResponse.body}`);
      }
      // Get the ID returned in the response.
      let parsedGroupResponse;
      // If Microsoft's Graph API returned an empty body, surface a friendlier error rather than blowing up on JSON.parse.
      if(!groupResponse.body) {
        sails.log.warn(`Microsoft's Graph API returned an empty response body when searching for the "Fleet conditional access" group on tenant ${informationAboutThisTenant.entraTenantId}. Status: ${groupResponse.statusCode}. Response headers: ${require('util').inspect(groupResponse.headers, {depth: 1})}`);
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: `Microsoft's Graph API returned an empty response (HTTP ${groupResponse.statusCode}) when searching for the "Fleet conditional access" group. This may indicate missing API permissions on the Fleet enterprise app registration.`});
        throw {redirect: fleetInstanceUrlToRedirectTo };
      }
      try {
        parsedGroupResponse = JSON.parse(groupResponse.body);
      } catch(err){
        sails.log.warn(`An error occured when parsing the JSON response body returned by the Microsoft graph API for a new Microsoft compliance tenant. Status: ${groupResponse.statusCode}. Body length: ${groupResponse.body.length}. Body snippet: ${String(groupResponse.body).slice(0, 200)}. Full error:`, err);
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError:  `Could not parse response from Microsoft's Graph API (HTTP ${groupResponse.statusCode}). Underlying error: ${require('util').inspect(err, {depth: null})}`});
        throw {redirect: fleetInstanceUrlToRedirectTo };
      }

      // If the response from the Microsoft Graph API did not contain any groups, log a warning and save a setup error on the database record for this tenant.
      if(!parsedGroupResponse.value || !Array.isArray(parsedGroupResponse.value) || parsedGroupResponse.value.length === 0){
        sails.log.warn(`When an Entra tenant (${informationAboutThisTenant.fleetInstanceUrl}) tried setting up a conditional access integration, no "Fleet conditional access" Entra ID group was found on this Entra tenant.`);
        // IMPORTANT: Don't change the below setupError value. The error string is checked by the Fleet UI frontend.
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError:  `No "Fleet conditional access" Entra ID group was found on this Entra tenant.`});
        throw {redirect: fleetInstanceUrlToRedirectTo };
      }

      let groupId = parsedGroupResponse.value[0].id;


      // Send a request to assign the new compliance policy to the "Fleet conditional access" group.
      let assignPolicyResponse = await sails.helpers.http.sendHttpRequest.with({
        method: 'POST',
        url: `${tenantDataSyncUrl}/PartnerCompliancePolicies(guid'${encodeURIComponent(createdPolicyId)}')/Assign?api-version=1.6`,
        headers: {
          'Authorization': `Bearer ${manageApiAccessToken}`,
          'Content-Type': 'application/json'
        },
        body: {
          assignments: [
            groupId
          ]
        }
      }).intercept(async (err)=>{
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError:  `${require('util').inspect(err, {depth: null})}`});
        sails.log.warn(`An error occurred when sending a assign a new compliance policy to "Fleet conditional access" group on a Microsoft compliance tenant. Full error: ${require('util').inspect(err, {depth: 3})}`);
        return {redirect: fleetInstanceUrlToRedirectTo };
      });
      // Example response:
      // {
      //   “odata.metadata”: “…”,
      //   "value": “{\”assignments\":[\"GuidValue\",\"GuidValue\"]}”
      // }

      // Log responses from Micrsoft APIs for Fleet's integration.
      if(informationAboutThisTenant.fleetInstanceUrl === 'https://dogfood.fleetdm.com') {
        sails.log.info(`Microsoft proxy: receive-redirect-from-microsoft assigned a compliance policy: ${assignPolicyResponse.body}`);
      }

      // Update the database record to show that setup was completed for this compliance tenant.
      // Note: In production, a partial unique index allows only one completed record per Entra tenant, so this fails if another record for this tenant completed setup while this one was being provisioned.
      await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({
        setupCompleted: true,
        adminConsented: true,
        stateTokenForAdminConsent: undefined,
      })
      .intercept('E_UNIQUE', async ()=>{
        await MicrosoftComplianceTenant.updateOne({id: informationAboutThisTenant.id}).set({setupError: 'This Entra tenant is already connected to a Fleet instance.'});
        return {redirect: fleetInstanceUrlToRedirectTo};
      });

      // Now that this record has completed setup, remove this tenant's other records that have not.
      await MicrosoftComplianceTenant.destroy({entraTenantId: informationAboutThisTenant.entraTenantId, setupCompleted: false, id: {'!=': informationAboutThisTenant.id}});

      // Redirect the user to their Fleet instance.
      return fleetInstanceUrlToRedirectTo;
    }

  }


};
