module.exports = {


  friendlyName: 'Receive one devices compliance status',


  description: 'Receives compliance information about a device and sends it to a tenant\'s Entra instance for processing.',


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
    deviceId: {
      type: 'string',
      description: 'The devices ID in entra',
      required: true,
    },
    deviceManagementState: {
      type: 'boolean',
      description: 'Whether or not this device is enrolled in an MDM.',
      required: true,
    },
    deviceName: {
      type: 'string',
      description: 'The device\'s  display name in Fleet.',
      required: true,
    },
    os: {
      type: 'string',
      required: true,
    },
    osVersion: {
      type: 'string',
      required: true,
    },
    deviceType: {
      type: 'string',
      description: 'The type of iOS/iPadOS device. Required if os is "iOS".',
      isIn: ['iPhone', 'iPad'],
    },
    userPrincipalName: {
      type: 'string',
    },
    compliant: {
      type: 'boolean',
      required: true,
    },
    lastCheckInTime: {
      type: 'number',
      description: 'The device\'s last sync with Fleet in Unix seconds',
      required: true,
    },
  },


  exits: {
    success: { description: 'A devices compliance status was successfully sent to an entra tenants instance'},
    missingUserPrincipalName: { description: 'A request to update a macOS, iOS, iPadOS or Android device\'s compliance status was missing a userPrincipalName value.', responseType: 'badRequest'},
    missingDeviceType: { description: 'A request to update an iOS or iPadOS device\'s compliance status was missing a deviceType value.', responseType: 'badRequest'},
    unauthorized: { description: 'A request contained an invalid entraTenantId/fleetServerSecret combination.', responseType: 'unauthorized'},
    userNotFound: {description: 'No user matching the provided userPrincipalName was found in the tenant\'s Microsoft Entra directory.', responseType: 'notFound'},
    deviceNotFound: {description: 'No device matching the provided deviceId was found in the tenant\'s Microsoft Entra directory.', responseType: 'notFound'},
    microsoftApiRequestFailed: {description: 'An error occurred when sending a request to the Microsoft API.'},
    microsoftApiError: {description: 'The Microsoft API returned an unexpected response.'},
    setupNotCompleted: {description: 'This Microsoft complaince tenant has an incomplete setup.', responseType: 'badRequest'},
  },


  fn: async function ({entraTenantId, fleetServerSecret, deviceId, deviceManagementState, deviceName, os, osVersion, deviceType, userPrincipalName, compliant, lastCheckInTime}) {

    // Records are matched on the exact tenant ID string, so normalize its case.
    entraTenantId = entraTenantId.toLowerCase();

    let informationAboutThisTenant = await MicrosoftComplianceTenant.findOne({entraTenantId: entraTenantId, fleetServerSecret: fleetServerSecret});
    if(!informationAboutThisTenant) {
      throw 'unauthorized';
    }

    if(!informationAboutThisTenant.setupCompleted){
      throw 'setupNotCompleted';
    }


    if(os.toLowerCase() === 'windows') {
      // If this request is for a Windows device, get a graph API token for this tenant to send the compliance status update request.
      // Note: the getAccessTokenAndApiUrls helper returns cached tokens when possible, so most requests make no token request to Microsoft.
      let tokenAndApiUrls = await sails.helpers.microsoftProxy.getAccessTokenAndApiUrls.with({
        complianceTenantRecordId: informationAboutThisTenant.id
      })
      .intercept('microsoftApiRequestFailed', 'microsoftApiRequestFailed')
      .intercept('microsoftApiError', 'microsoftApiError');
      let graphAccessToken = tokenAndApiUrls.graphAccessToken;

      // Send the compliance status update.
      await sails.helpers.http.sendHttpRequest.with({
        method: 'PATCH',
        url: `https://graph.microsoft.com/v1.0/devices(deviceId='${encodeURIComponent(deviceId)}')`,
        headers: {
          'Authorization': `Bearer ${graphAccessToken}`
        },
        body: {
          displayName: deviceName,
          operatingSystemVersion: osVersion,
          isManaged: deviceManagementState,
          isCompliant: compliant
        }
      })
      .intercept({raw: {statusCode: 404}}, 'deviceNotFound')
      .intercept({raw: {statusCode: 401}}, async (err)=>{
        // If the Microsoft API rejected the cached access token, clear this tenant's cached tokens and URLs to force re-authentication on the next request.
        await sails.helpers.microsoftProxy.clearCacheForTenant.with({entraTenantId});
        sails.log.warn(`When sending a request to sync a Windows device's compliance status for a Microsoft compliance tenant, the cached access token was rejected. Full error: ${require('util').inspect(err, {depth: 3})}`);
        return 'microsoftApiError';
      }).intercept((err)=>{
        return new Error(`An error occurred when sending a request to sync a Windows device's compliance status for a Microsoft compliance tenant. Full error: ${require('util').inspect(err, {depth: 3})}`);
      });

      // Return a 200 response to the Fleet server.
      return {
        message_id: '',// eslint-disable-line camelcase
      };

    } else {
      // Microsoft's partner API only accepts its own spellings of these platforms (e.g., "android", not "Android").
      os = {macos: 'macOS', ios: 'iOS', android: 'android'}[os.toLowerCase()] || os;

      // If this is a compliance update for a macOS, iOS, iPadOS or Android device, we'll need to use the getAccessTokenAndApiUrls helper to get an API URL and token for this request.
      let tokenAndApiUrls = await sails.helpers.microsoftProxy.getAccessTokenAndApiUrls.with({
        complianceTenantRecordId: informationAboutThisTenant.id
      })
      .intercept('microsoftApiRequestFailed', 'microsoftApiRequestFailed')
      .intercept('microsoftApiError', 'microsoftApiError');
      let graphAccessToken = tokenAndApiUrls.graphAccessToken;
      let accessToken = tokenAndApiUrls.manageApiAccessToken;
      let deviceDataSyncUrl = tokenAndApiUrls.deviceDataSyncUrl;

      // If a request is missing a userPrincipalName value, return a missingUserPrincipalName (badRequest) response.
      if(!userPrincipalName){
        throw 'missingUserPrincipalName';
      }

      // Microsoft rejects reports for iOS and iPadOS devices that don't have a device type.
      if(os === 'iOS' && !deviceType){
        throw 'missingDeviceType';
      }

      // [?]: https://learn.microsoft.com/en-us/graph/api/resources/users
      // Get the GUID for this user using the UserPrincipalName
      let informationAboutThisUser = await sails.helpers.http.get.with({
        url: `https://graph.microsoft.com/v1.0/users('${userPrincipalName}')`,
        headers: {
          'Authorization': `Bearer ${graphAccessToken}`
        }
      })
      .intercept({raw: {statusCode: 404}}, 'userNotFound')
      .intercept({raw: {statusCode: 401}}, async (err)=>{
        // If the Microsoft API rejected the cached access token, clear this tenant's cached tokens and URLs to force re-authentication on the next request.
        // The Fleet server retries this request upon error for up to a minute, and if it times out then the host will retry in 1 hour (policy interval).
        await sails.helpers.microsoftProxy.clearCacheForTenant.with({entraTenantId});
        sails.log.warn(`When getting a user ID from a user principal name for a compliance status update (entra tenant id: ${entraTenantId}), the cached access token was rejected. Full error: ${require('util').inspect(err, {depth: 3})}`);
        return 'microsoftApiError';
      })
      .intercept((err)=>{
        return new Error(`An error occurred when getting a user ID from a user principal name for a compliance status update (entra tenant id: ${entraTenantId}). Full error: ${require('util').inspect(err, {depth: 3})}`);
      });

      if(!informationAboutThisUser.id) {
        throw new Error(`An error occurred when getting information about a user for a compliance status update (entra tenant id: ${entraTenantId}). The response from the Microsoft graph API did not include an ID.`);
      }

      let lastUpdateTime = new Date().toISOString();

      // Build the compliance report for this device:
      let complianceUpdateContent = [
        {
          EntityType: 1, // EntityType 1 = Device inventory data.
          TenantId: informationAboutThisTenant.entraTenantId,
          DeviceManagementState: deviceManagementState ? 'managed' : 'notManaged',
          DeviceId: deviceId,
          DeviceName: deviceName,
          UserId: informationAboutThisUser.id,
          // LastCheckInTime is a global timestamp indicating the time of device sync with partner service.
          LastCheckInTime: new Date(lastCheckInTime * 1000).toISOString(),
          // LastUpdateTime is a global timestamp indicating the order of messages.
          LastUpdateTime: lastUpdateTime,
          Os: os,
          OsVersion: osVersion,
          DeviceType: os === 'iOS' ? deviceType : undefined,// Only applies to iOS and iPadOS devices.
          EasIds: [],// This field is required but can be sent as an empty array.
          State: 0,
        },
        {
          EntityType: 4, // EntityType 4 = compliance data
          TenantId: informationAboutThisTenant.entraTenantId,
          DeviceId: deviceId,
          UserId: informationAboutThisUser.id,
          // LastUpdateTime is a global timestamp indicating the order of messages.
          LastUpdateTime: lastUpdateTime,
          complianceStatus: compliant ? 'compliant' : 'notCompliant',
        }
      ];

      // Generate a UUID for this compliance update.
      let messageId = sails.helpers.strings.uuid();

      let complianceUpdateResponse = await sails.helpers.http.sendHttpRequest.with({
        method: 'PUT',
        url: `${deviceDataSyncUrl}/DataUploadMessages(guid'${encodeURIComponent(messageId)}')?api-version=1.2`,
        headers: {
          'Authorization': `Bearer ${accessToken}`
        },
        body: {
          TenantId: informationAboutThisTenant.entraTenantId,
          UploadTime: new Date().toISOString(),
          Content: JSON.stringify(complianceUpdateContent),
        }
      })
      .intercept('requestFailed', async ()=>{
        // If a request to the microsoft API fails with a requestFailed error, the cached data sync URL for this tenant may be stale,
        // so clear this tenant's cached tokens and URLs to force re-discovery, and return a microsoftApiRequestFailed response to the Fleet server.
        // The Fleet server retries this request upon error for up to a minute, and if it times out then the host will retry in 1 hour (policy interval).
        await sails.helpers.microsoftProxy.clearCacheForTenant.with({entraTenantId});
        return 'microsoftApiRequestFailed';
      })
      .intercept({raw: {statusCode: 401}}, async (err)=>{
        // If the Microsoft API rejected the cached access token, clear this tenant's cached tokens and URLs to force re-authentication on the next request.
        // The Fleet server retries this request upon error for up to a minute, and if it times out then the host will retry in 1 hour (policy interval).
        await sails.helpers.microsoftProxy.clearCacheForTenant.with({entraTenantId});
        sails.log.warn(`When sending a request to sync a device's compliance status for a Microsoft compliance tenant, the cached access token was rejected. Full error: ${require('util').inspect(err, {depth: 3})}`);
        return 'microsoftApiError';
      })
      .intercept((err)=>{
        // If the request to the Microsoft API returns a non-2xx response, log a warning and return a microsoftApiError response
        sails.log.warn(`An error occurred when sending a request to sync a device's compliance status for a Microsoft compliance tenant. Full error: ${require('util').inspect(err, {depth: 3})}`);
        return 'microsoftApiError';
      });

      // Log responses from Micrsoft APIs for Fleet's integration
      if(informationAboutThisTenant.fleetInstanceUrl === 'https://dogfood.fleetdm.com') {
        sails.log.info(`Microsoft proxy: update-one-devices-compliance-status sent a compliance update: ${complianceUpdateResponse.body}`);
      }

      // The upload channel reports validation errors in-band: a 200 response whose body has an ErrorCode
      // other than 202 ("accepted") means the message was not accepted. (Top-level HTTP errors are handled
      // by the intercepts above.)
      let parsedComplianceUpdateResponse;
      try {
        parsedComplianceUpdateResponse = JSON.parse(complianceUpdateResponse.body);
      } catch(unusedErr) {
        // If the response body could not be parsed, continue and let the Fleet server's status query surface any failure.
      }
      // Note: Microsoft's examples show ErrorCode as both a string ("202") and a number (404), so normalize it before comparing.
      let inBandErrorCode = parsedComplianceUpdateResponse ? Number(parsedComplianceUpdateResponse.ErrorCode) : undefined;
      if(inBandErrorCode && inBandErrorCode !== 202) {
        if(inBandErrorCode === 404) {
          // An in-band 404 means "A matching tenant could not be found at this endpoint. The tenant may have been
          // moved or deleted." — the cached data sync URL may point at the tenant's old location, so clear this
          // tenant's cached tokens and URLs to force endpoint re-discovery on the next request.
          await sails.helpers.microsoftProxy.clearCacheForTenant.with({entraTenantId});
        }
        // Note: don't log the full response body here — successful responses echo the uploaded content, which can include a userPrincipalName.
        sails.log.warn(`When sending a request to sync a device's compliance status for a Microsoft compliance tenant (entra tenant id: ${entraTenantId}), the Microsoft API did not accept the message. Error code: ${parsedComplianceUpdateResponse.ErrorCode}, error detail: ${parsedComplianceUpdateResponse.ErrorDetail}`);
        throw 'microsoftApiError';
      }

      return {
        message_id: messageId,// eslint-disable-line camelcase
      };
    }
  }


};
