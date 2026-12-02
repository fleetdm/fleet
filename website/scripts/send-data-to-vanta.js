const userAgent = 'Fleet/Vanta Updater';

module.exports = {


  friendlyName: 'Send data to vanta',


  description: 'An hourly script that gathers and formats host and user data from Fleet instances sends it to Vanta on behalf of a Vanta user.',


  fn: async function () {
    let util = require('util');

    // Find all VantaConnection records with isConnectedToVanta: true
    let allActiveVantaConnections = await VantaConnection.find({isConnectedToVanta: true});

    sails.log('Syncing Fleet instance data with Vanta for '+allActiveVantaConnections.length+(allActiveVantaConnections.length > 1 ? ' connections.' : ' connection.'));

    // Create an empty object to store caught errors. We don't want this script to stop running if there is an error with a single Vanta integration, so instead, we'll store any errors that occur and bail early for that connection if any occur, and we'll log them individually before the script is done.
    let errorReportById = {};
    // Create a second empty object to store errors from the hosts/:id endpoint. If a there is an error getting detailed information about a host, then the script will continue and the host will not be included in the hosts sent to Vanta.
    let hostApiErrorReportById = {};

    // use sails.helpers.flow.simutaniouslyForEach to send data for each connection record.
    await sails.helpers.flow.simultaneouslyForEach(allActiveVantaConnections, async (vantaConnection)=>{
      let connectionIdAsString = String(vantaConnection.id);
      hostApiErrorReportById[connectionIdAsString] = [];
      //  ┬─┐┌─┐┌─┐┬─┐┌─┐┌─┐┬ ┬  ╦  ╦┌─┐┌┐┌┌┬┐┌─┐  ┌┬┐┌─┐┬┌─┌─┐┌┐┌
      //  ├┬┘├┤ ├┤ ├┬┘├┤ └─┐├─┤  ╚╗╔╝├─┤│││ │ ├─┤   │ │ │├┴┐├┤ │││
      //  ┴└─└─┘└  ┴└─└─┘└─┘┴ ┴   ╚╝ ┴ ┴┘└┘ ┴ ┴ ┴   ┴ └─┘┴ ┴└─┘┘└┘
      let authorizationTokenRefreshResponse = await sails.helpers.http.post.with({
        url:'https://api.vanta.com/oauth/token',
        data: {
          client_id: sails.config.custom.vantaAuthorizationClientId, // eslint-disable-line camelcase
          client_secret: sails.config.custom.vantaAuthorizationClientSecret,// eslint-disable-line camelcase
          refresh_token: vantaConnection.vantaRefreshToken,// eslint-disable-line camelcase
          grant_type: 'refresh_token',// eslint-disable-line camelcase
        },
        headers: { accept: 'application/json' }
      })
      .retry({raw:{statusCode: 503}})// Retry requests that respond with "503: Service temporarily unavailable"
      .retry({raw:{statusCode: 504}})// Retry requests that respond with "504: Endpoint request timed out"
      .tolerate((err)=>{
        // If an error occurs while sending a request to Vanta, we'll add the error to the errorReportById object, with this connections ID set as the key.
        errorReportById[connectionIdAsString] = new Error(`Could not refresh the token for Vanta connection (id: ${connectionIdAsString}). Full error: ${err}`);
      });

      if(errorReportById[connectionIdAsString]){// If there was an error with the previous request, bail early for this Vanta connection.
        return;
      }

      // Save the new authorization and refresh tokens in the database.
      let updatedRecord = await VantaConnection.updateOne({ id: vantaConnection.id }).set({
        vantaAuthToken: authorizationTokenRefreshResponse.access_token,
        vantaAuthTokenExpiresAt: Date.now() + (authorizationTokenRefreshResponse.expires_in * 1000),
        vantaRefreshToken: authorizationTokenRefreshResponse.refresh_token,
      });

      //  ╔═╗┬  ┌─┐┌─┐┌┬┐  ┬ ┬┌─┐┌─┐┬─┐┌─┐
      //  ╠╣ │  ├┤ ├┤  │   │ │└─┐├┤ ├┬┘└─┐
      //  ╚  ┴─┘└─┘└─┘ ┴   └─┘└─┘└─┘┴└─└─┘
      // Request user data from the Fleet instance to send to Vanta.
      // Note: this request is in a try-catch block so we can handle errors sent from the retry() method
      let responseFromUserEndpoint;
      try {
        responseFromUserEndpoint = await sails.helpers.http.get(
          updatedRecord.fleetInstanceUrl + '/api/v1/fleet/users',
          {},
          {'Authorization': 'Bearer '+updatedRecord.fleetApiKey, 'User-Agent': userAgent }
        )
        .retry()
        .tolerate((err)=>{// If an error occurs while sending a request to the Fleet instance, we'll add the error to the errorReportById object, with this connections ID set as the key.
          errorReportById[connectionIdAsString] = new Error(`When sending a request to the /users endpoint of a Fleet instance for a VantaConnection (id: ${connectionIdAsString}), the Fleet instance returned an Error: ${util.inspect(err.raw)}`);
        });
      } catch(error) {
        errorReportById[connectionIdAsString] = new Error(`When sending a request to the /users endpoint of a Fleet instance for a VantaConnection (id: ${connectionIdAsString}), the Fleet instance returned an Error: ${util.inspect(error.raw)}`);
      }

      if(errorReportById[connectionIdAsString]){// If there was an error with the previous request, bail early for this Vanta connection.
        return;
      }

      // If the response from the Fleet instance's /users endpoint did not return an array of users, add an error to the errorReportById object, with this connections ID set as the key, and bail early for this Vanta connection.
      if(!responseFromUserEndpoint || !_.isArray(responseFromUserEndpoint.users)) {
        errorReportById[connectionIdAsString] = new Error(`When sending a request to the /users endpoint of a Fleet instance for a VantaConnection (id: ${connectionIdAsString}), the Fleet instance returned an unexpected response that did not contain an array of users.`);
        return;
      }

      let usersToSyncWithVanta = [];
      // Iterate through the users list, creating user objects to send to Vanta.
      for(let user of responseFromUserEndpoint.users) {

        let authMethod;
        let mfaEnabled = false;
        let mfaMethods = [];
        if(user.sso_enabled && !user.api_only) { // If the user has sso_enabled: true, set the authMethod to SSO.
          authMethod = 'SSO';
        } else if(user.api_only) { // If the user is an api-only user, set the authMethod to 'TOKEN'
          authMethod = 'TOKEN';
          mfaMethods = ['UNSUPPORTED'];
        } else {// Otherwise, set the authMethod to 'PASSWORD'
          authMethod = 'PASSWORD';
          mfaMethods = ['DISABLED'];
        }

        // Set the permissionLevel using the user's global_role value.
        let permissionLevel = 'BASE';
        if(user.global_role === 'admin'){
          permissionLevel = 'ADMIN';
        } else if(user.global_role === 'maintainer'){
          permissionLevel = 'EDITOR';
        }

        // Create a user object for this Fleet user.
        let userToSyncWithVanta = {
          displayName: user.name,
          uniqueId: String(user.id),// Vanta requires this value to be a string.
          fullName: user.name,
          accountName: user.name,
          email: user.email,
          createdTimestamp: user.created_at,
          status: 'ACTIVE',// Always set to 'ACTIVE', if a user is removed from the Fleet instance, it will not be included in the response from the Fleet instance's /users endpoint.
          mfaEnabled,
          mfaMethods,
          externalUrl: vantaConnection.fleetInstanceUrl,// Setting externalUrl (Required by Vanta) for all users to be the Fleet instance url.
          authMethod,
          permissionLevel,
        };

        // Add the user object to the array of users to sync with Vanta.
        usersToSyncWithVanta.push(userToSyncWithVanta);
      }


      //  ┌─┐┌─┐┌┬┐  ┬ ┬┌─┐┌─┐┌┬┐┌─┐
      //  │ ┬├┤  │   ├─┤│ │└─┐ │ └─┐
      //  └─┘└─┘ ┴   ┴ ┴└─┘└─┘ ┴ └─┘
      // Get all hosts on the Fleet instance.
      let pageNumberForPossiblePaginatedResults = 0;
      let numberOfHostsPerRequest = 100;
      let allHostsOnThisFleetInstance = [];

      // Start sending requests to the Fleet instance's /hosts endpoint until we have all hosts.
      await sails.helpers.flow.until(async ()=>{
        let getHostsResponse = await sails.helpers.http.get(
          `${updatedRecord.fleetInstanceUrl}/api/v1/fleet/hosts?per_page=${numberOfHostsPerRequest}&page=${pageNumberForPossiblePaginatedResults}`,
          {},
          {'Authorization': 'bearer '+updatedRecord.fleetApiKey, 'User-Agent': userAgent},
        )
        .retry();
        // Add the results to the allHostsOnThisFleetInstance array.
        allHostsOnThisFleetInstance = allHostsOnThisFleetInstance.concat(getHostsResponse.hosts);
        // Increment the page of results we're requesting.
        pageNumberForPossiblePaginatedResults++;
        // If we recieved less results than we requested, we've reached the last page of the results.
        return getHostsResponse.hosts.length !== numberOfHostsPerRequest;
      }, 90000)// 90s Timeout
      .tolerate(()=>{// If an error occurs while sending a request to the Fleet instance, we'll add the error to the errorReportById object, with this connections ID set as the key.
        errorReportById[connectionIdAsString] = new Error(`When requesting all hosts from a Fleet instance for a VantaConnection (id: ${connectionIdAsString}), the Fleet instance did not respond with all of it's hosts in the set amount of time.`);
      });

      if(errorReportById[connectionIdAsString]){// If an error occured in the previous request, we'll bail early for this connection.
        return;
      }

      // If this is Fleet's Vanta connection, exclude hosts on the "🧪 Testing & QA" team.
      // See https://github.com/fleetdm/fleet/issues/19312 for more information.
      if(vantaConnection.id === 64){
        allHostsOnThisFleetInstance = allHostsOnThisFleetInstance.filter((host)=>{
          return [275].includes(host.team_id);
        });
      } else if(vantaConnection.id === 77) {// [?]: https://github.com/fleetdm/confidential/issues/14218
        allHostsOnThisFleetInstance = allHostsOnThisFleetInstance.filter((host)=>{
          return [3].includes(host.team_id);
        });
      }

      let macOsHosts = allHostsOnThisFleetInstance.filter((host)=>{
        return host.platform === 'darwin';
      });

      let windowsHosts = allHostsOnThisFleetInstance.filter((host)=>{
        return host.platform === 'windows';
      });

      let macHostsToSyncWithVanta = [];
      let windowsHostsToSyncWithVanta = [];

      // Batch the macOS hosts in smaller groups of 25 hosts.
      let batchesOfMacOsHosts = _.chunk(macOsHosts, 25);
      for(let batchOfMacOsHosts of batchesOfMacOsHosts) {
        await sails.helpers.flow.simultaneouslyForEach(batchOfMacOsHosts, async (host) => {
          let hostIdAsString = String(host.id);
          // Start building the host resource to send to Vanta, using information we get from the Fleet instance's get Hosts endpoint
          let macOsHostToSyncWithVanta = {
            displayName: host.display_name,
            uniqueId: hostIdAsString,
            externalUrl: updatedRecord.fleetInstanceUrl + '/hosts/'+encodeURIComponent(hostIdAsString),
            collectedTimestamp: host.updated_at,
            osName: 'macOS', // Setting the osName for all macOS hosts to 'macOS'. Different versions of macOS have different prefixes, (e.g., a macOS host running 12.6 would be returned as "macOS 12.6.1", while a mac running version 10.15.7 would be displayed as "Mac OS X 10.15.7")
            osVersion: host.os_version.replace(/^([\D]+)\s(.+)/g, '$2'), // removing everything but the version number (XX.XX.XX) from the host's os_version value.
            hardwareUuid: host.uuid,
            serialNumber: host.hardware_serial,
            applications: [],
            browserExtensions: [],
            drives: [],
            users: [],// Sending an empty array of users.
            systemScreenlockPolicies: [],// Sending an empty array of screenlock policies.
            isManaged: false, // Defaulting to false
            autoUpdatesEnabled: false, // Always sending this value as false
            owner: null, // Defaults to null. If the Fleet instance knows the email of this host's end user, we'll set this value to that email.
          };

          // If the host has an mdm property, set the `isManaged` parameter to true if the hosts's mdm enrollment_status is either "On (automatic)" or "On (manual)")
          if(host.mdm !== undefined && host.mdm.enrollment_status !== null) {
            if(host.mdm.enrollment_status === 'On (automatic)' || host.mdm.enrollment_status === 'On (manual)'){
              macOsHostToSyncWithVanta.isManaged = true;
            }
            // If this host's MDM status is pending (MDM is not yet fully turned on for this host), then it doesn't have comprehensive vitals nor a complete host details page thus we'll exclude it from the hosts we sync with Vanta.
            // More info about pending hosts: https://github.com/fleetdm/fleet/blob/3cc7c971c2c24e28d06323c329475ae32e9a8198/docs/Using-Fleet/MDM-setup.md#pending-hosts
            if(host.mdm.enrollment_status === 'Pending') {
              return;
            }
          }

          // Send a request to this host's API endpoint to get the required information about this host.
          // Note: this section is in a try-catch block so we can handle errors sent from the retry() method.
          let detailedInformationAboutThisHost;
          try {
            detailedInformationAboutThisHost = await sails.helpers.http.get(
              updatedRecord.fleetInstanceUrl + '/api/v1/fleet/hosts/'+encodeURIComponent(hostIdAsString),
              {},
              {'Authorization': 'bearer '+updatedRecord.fleetApiKey, 'User-Agent': userAgent}
            )
            .retry();
          } catch(error) {
            hostApiErrorReportById[connectionIdAsString].push(new Error(`When sending a request to the Fleet instance's /hosts/${host.id} endpoint for a Vanta connection (id: ${connectionIdAsString}), an error occurred: ${util.inspect(error.raw)}`));
          }
          // If an error occured when sending a request to get detailed information about a host, skip this host for this run.
          if(!detailedInformationAboutThisHost) {
            return;
          }

          // Set the owner of this host to the email address of the host's end user.
          // We'll use the first email address we find in this order of preference: the IdP username, then an email set via the API or a custom installer.
          let endUsersOfThisMacOsHost = detailedInformationAboutThisHost.host.end_users || [];
          let idpEndUserOfThisMacOsHost = _.find(endUsersOfThisMacOsHost, (endUser)=>{
            return _.isString(endUser.idp_username) && endUser.idp_username.includes('@');
          });
          if(idpEndUserOfThisMacOsHost) {
            macOsHostToSyncWithVanta.owner = idpEndUserOfThisMacOsHost.idp_username;
          } else {
            let otherEmailsOfThisMacOsHost = _.flatten(_.map(endUsersOfThisMacOsHost, (endUser)=>{
              return endUser.other_emails || [];
            }));
            let customEmailForThisMacOsHost = _.find(otherEmailsOfThisMacOsHost, (otherEmail)=>{
              return otherEmail.source === 'custom' && _.isString(otherEmail.email) && otherEmail.email.includes('@');
            });
            if(customEmailForThisMacOsHost) {
              macOsHostToSyncWithVanta.owner = customEmailForThisMacOsHost.email;
            }
          }

          if (detailedInformationAboutThisHost.host.disk_encryption_enabled !== undefined && detailedInformationAboutThisHost.host.disk_encryption_enabled !== null) {
            // Build a drive object for this host, using the host's disk_encryption_enabled value to set the boolean values for `encrytped` and `filevaultEnabled`
            let driveInformationForThisHost = {
              name: 'Hard drive',
              encrypted: detailedInformationAboutThisHost.host.disk_encryption_enabled,
              filevaultEnabled: detailedInformationAboutThisHost.host.disk_encryption_enabled,
            };
            macOsHostToSyncWithVanta.drives.push(driveInformationForThisHost);
          }

          // Iterate through the array of software on a host to populate this hosts applications and
          // browserExtensions arrays.
          const softwareList = detailedInformationAboutThisHost.host.software;
          if (softwareList) {
            for (let software of softwareList) {
              let softwareToAdd = {
                name: software.name,
              };
              if(software.source === 'firefox_addons' || software.source === 'chrome_extensions') {
                softwareToAdd.browser = software.source.toUpperCase().split('_')[0];// Get the uppercased first word of the software source, this will either be CHROME or FIREFOX.
                softwareToAdd.extensionId = software.name + ' ' + software.version;// Set the extensionId to be the software's name and the software version.
                if(software.extension_id !== undefined && software.extension_id !== null) {// If the Fleet instance reported an extension_id for the extension, we'll use that value.
                  softwareToAdd.extensionId = software.extension_id;
                }
                macOsHostToSyncWithVanta.browserExtensions.push(softwareToAdd);
              } else if(software.source === 'apps'){
                // Note: We're exclude most built-in macOS applications from the device inventory to reduce the size of the request sent to Vanta (which has a 10MB limit).
                // With built-in software included, the request body size is ~2.5mb for 81 hosts and 32848 software items, when these items are excluded, it is reduced to 0.76 MB.
                // See https://github.com/fleetdm/fleet/issues/39380 for more information about this.
                if(_.startsWith(software.bundle_identifier, 'com.apple')) {
                  // Note: Xprotect is included in the applications list becasue it is in the list of Antivirus solutions that Vanta detects (https://help.vanta.com/en/articles/11346109-antivirus-solutions-detected-by-vanta)
                  // Note: Keychain is not included because Vanta does not consider it a password manager (https://help.vanta.com/en/articles/11346116-frequently-asked-questions-what-password-managers-does-vanta-detect)
                  if(software.bundle_identifier !== 'com.apple.XProtectFramework.XProtect'){
                    continue;
                  }
                }
                softwareToAdd.name += ' '+software.version;// Add the version to the software name
                softwareToAdd.bundleId = software.bundle_identifier ? software.bundle_identifier : ' '; // If the software is missing a bundle identifier, we'll set it to a blank string.
                macOsHostToSyncWithVanta.applications.push(softwareToAdd);
              }
            }
          }

          // Add the host to the array of macOS hosts to sync with Vanta
          macHostsToSyncWithVanta.push(macOsHostToSyncWithVanta);
        }).tolerate((err)=>{// If an error occurs while sending requests for each host, add the error to the errorReportById object.
          errorReportById[connectionIdAsString] = new Error(`When building an array of macOS hosts for a Vanta connection (id: ${connectionIdAsString}), an error occured: ${err}`);
        });// After every macOS host

        if(errorReportById[connectionIdAsString]){// If an error occured (that was not related to an API request) while gathering detailed host information, we'll bail early for this connection.
          return;
        }

      }//∞ After every batch of 25 macOS hosts

      // For Fleet's own Vanta connection, read Windows Security Center data from a report on the Fleet instance.
      // Vanta reads Windows antivirus from windowsSecurityProducts, not from the programs list, so built-in Microsoft Defender is never detected without it.
      // This is limited to Fleet's connection while we confirm that Vanta's antivirus test passes with this data.
      let windowsSecurityCenterRowsByHostId = {};
      if(vantaConnection.id === 64) {
        let windowsSecurityCenterReportName = 'Collect Windows Security Center status';
        try {
          let listReportsResponse = await sails.helpers.http.get(
            `${updatedRecord.fleetInstanceUrl}/api/v1/fleet/reports?query=${encodeURIComponent(windowsSecurityCenterReportName)}`,
            {},
            {'Authorization': 'bearer '+updatedRecord.fleetApiKey, 'User-Agent': userAgent}
          )
          .retry();
          let windowsSecurityCenterReport = _.find(listReportsResponse.reports, {name: windowsSecurityCenterReportName});
          if(windowsSecurityCenterReport) {
            let reportResultsResponse = await sails.helpers.http.get(
              `${updatedRecord.fleetInstanceUrl}/api/v1/fleet/reports/${encodeURIComponent(windowsSecurityCenterReport.id)}/report`,
              {},
              {'Authorization': 'bearer '+updatedRecord.fleetApiKey, 'User-Agent': userAgent}
            )
            .retry();
            windowsSecurityCenterRowsByHostId = _.groupBy(reportResultsResponse.results, 'host_id');
          } else {
            hostApiErrorReportById[connectionIdAsString].push(new Error(`When looking for the "${windowsSecurityCenterReportName}" report on the Fleet instance for a Vanta connection (id: ${connectionIdAsString}), no report with that name was found. Windows hosts will be sent to Vanta without Windows Security Center data.`));
          }
        } catch(error) {
          hostApiErrorReportById[connectionIdAsString].push(new Error(`When requesting the "${windowsSecurityCenterReportName}" report from the Fleet instance for a Vanta connection (id: ${connectionIdAsString}), an error occurred. Windows hosts will be sent to Vanta without Windows Security Center data. Full error: ${util.inspect(error.raw || error)}`));
        }
      }

      // Batch the Windows hosts in smaller groups of 25 hosts.
      let batchesOfWindowsHosts = _.chunk(windowsHosts, 25);
      for(let batchOfWindowsHosts of batchesOfWindowsHosts) {
        await sails.helpers.flow.simultaneouslyForEach(batchOfWindowsHosts, async (host) => {
          let hostIdAsString = String(host.id);
          // Start building the host resource to send to Vanta, using information we get from the Fleet instance's get Hosts endpoint
          let windowsHostToSyncWithVanta = {
            displayName: host.display_name,
            uniqueId: hostIdAsString,
            externalUrl: updatedRecord.fleetInstanceUrl + '/hosts/'+encodeURIComponent(hostIdAsString),
            collectedTimestamp: host.updated_at,
            osName: 'Windows',
            osVersion: host.code_name,
            hardwareUuid: host.uuid,
            serialNumber: host.hardware_serial,
            programs: [],
            browserExtensions: [],
            drives: [],
            users: [],
            systemScreenlockPolicies: [],
            isManaged: false, // Defaulting to false, if the host is enrolled in an MDM, we'll set this value to true.
            autoUpdatesEnabled: false, // Defaulting this value to false.
            lastEnrolledTimestamp: host.last_enrolled_at,
            owner: null, // Defaults to null. If the Fleet instance knows the email of this host's end user, we'll set this value to that email.
          };

          // If the host has an mdm property, set the `isManaged` parameter to true if the hosts's mdm enrollment_status is either "On (automatic)" or "On (manual)")
          if(host.mdm !== undefined && host.mdm.enrollment_status !== null){
            if(host.mdm.enrollment_status === 'On (automatic)' || host.mdm.enrollment_status === 'On (manual)'){
              windowsHostToSyncWithVanta.isManaged = true;
            }
          }

          // Send a request to this host's API endpoint to get the required information about this host.
          let detailedInformationAboutThisHost;
          try {
            detailedInformationAboutThisHost = await sails.helpers.http.get(
              updatedRecord.fleetInstanceUrl + '/api/v1/fleet/hosts/'+encodeURIComponent(hostIdAsString),
              {},
              {'Authorization': 'bearer '+updatedRecord.fleetApiKey, 'User-Agent': userAgent}
            )
            .retry();
          } catch(error) {
            hostApiErrorReportById[connectionIdAsString].push(new Error(`When sending a request to the Fleet instance's /hosts/${host.id} endpoint for a Vanta connection (id: ${connectionIdAsString}), an error occurred: ${util.inspect(error.raw)}`));
          }
          // If an error occured when sending a request to get detailed information about a host, add an error to the array of errors for this Vanta connection, and skip this host.
          if(!detailedInformationAboutThisHost) {
            return;
          }

          // Set the owner of this host to the email address of the host's end user.
          // We'll use the first email address we find in this order of preference: the IdP username (which includes the Entra join user), then an email set via the API or a custom installer.
          let endUsersOfThisWindowsHost = detailedInformationAboutThisHost.host.end_users || [];
          let idpEndUserOfThisWindowsHost = _.find(endUsersOfThisWindowsHost, (endUser)=>{
            return _.isString(endUser.idp_username) && endUser.idp_username.includes('@');
          });
          if(idpEndUserOfThisWindowsHost) {
            windowsHostToSyncWithVanta.owner = idpEndUserOfThisWindowsHost.idp_username;
          } else {
            let otherEmailsOfThisWindowsHost = _.flatten(_.map(endUsersOfThisWindowsHost, (endUser)=>{
              return endUser.other_emails || [];
            }));
            let customEmailForThisWindowsHost = _.find(otherEmailsOfThisWindowsHost, (otherEmail)=>{
              return otherEmail.source === 'custom' && _.isString(otherEmail.email) && otherEmail.email.includes('@');
            });
            if(customEmailForThisWindowsHost) {
              windowsHostToSyncWithVanta.owner = customEmailForThisWindowsHost.email;
            }
          }

          if (detailedInformationAboutThisHost.host.disk_encryption_enabled !== undefined && detailedInformationAboutThisHost.host.disk_encryption_enabled !== null) {
            // Build a drive object for this host, using the host's disk_encryption_enabled value to set the boolean values for `encrytped` and `filevaultEnabled`
            let driveInformationForThisHost = {
              name: 'Hard drive',
              encrypted: detailedInformationAboutThisHost.host.disk_encryption_enabled,
            };
            windowsHostToSyncWithVanta.drives.push(driveInformationForThisHost);
          }

          // Iterate through the array of software on a host to populate this hosts applications and
          // browserExtensions arrays.
          const softwareList = detailedInformationAboutThisHost.host.software;
          if (softwareList) {
            for (let software of softwareList) {
              let softwareToAdd = {
                name: software.name,
              };
              if (software.source === 'firefox_addons' || software.source === 'chrome_extensions') {
                softwareToAdd.browser = software.source.toUpperCase().split('_')[0];// Get the uppercased first word of the software source, this will either be CHROME or FIREFOX.
                softwareToAdd.extensionId = software.name + ' ' + software.version;// Set the extensionId to be the software's name and the software version.
                if(software.extension_id !== undefined && software.extension_id !== null) {// If the Fleet instance reported an extension_id for this extension, we'll use that value.
                  softwareToAdd.extensionId = software.extension_id;
                }
                windowsHostToSyncWithVanta.browserExtensions.push(softwareToAdd);
              } else if (software.source === 'programs') {
                windowsHostToSyncWithVanta.programs.push(softwareToAdd);
              }
            }
          }

          // Add Windows Security Center data from the report results, if this host has any.
          let windowsSecurityCenterRowsForThisHost = windowsSecurityCenterRowsByHostId[hostIdAsString];
          if(windowsSecurityCenterRowsForThisHost && windowsSecurityCenterRowsForThisHost.length > 0) {
            windowsHostToSyncWithVanta.windowsSecurityProducts = [];
            for(let row of windowsSecurityCenterRowsForThisHost) {
              let productCategory = _.isString(row.columns.type) ? row.columns.type.toUpperCase() : '';
              if(!['FIREWALL', 'ANTIVIRUS', 'ANTISPYWARE'].includes(productCategory)) {
                continue;
              }
              let productState = _.isString(row.columns.state) ? row.columns.state.toUpperCase() : '';
              windowsHostToSyncWithVanta.windowsSecurityProducts.push({
                name: row.columns.name,
                category: productCategory,
                state: ['ON', 'OFF'].includes(productState) ? productState : 'UNKNOWN',
                stateTimestamp: row.last_fetched,
                signaturesUpToDate: row.columns.signatures_up_to_date === '1',
              });
            }
            // Security Center health is the same on every row for a host, so we use the first row. osquery reports values like "Good" and "Not Monitored".
            let firstRowColumns = windowsSecurityCenterRowsForThisHost[0].columns;
            let windowsSecurityCenterHealth = _.mapValues({
              firewall: firstRowColumns.wsc_firewall,
              autoupdate: firstRowColumns.wsc_autoupdate,
              antivirus: firstRowColumns.wsc_antivirus,
              internetSetting: firstRowColumns.wsc_internet_settings,
              userAccountControl: firstRowColumns.wsc_user_account_control,
              windowsSecurityCenterService: firstRowColumns.wsc_windows_security_center_service,
            }, (value)=>{
              return _.isString(value) ? value.toUpperCase().replace(/ /g, '_') : '';
            });
            // Vanta requires every health value, so only send them if all of them are values Vanta accepts.
            let allHealthValuesAreValid = _.values(windowsSecurityCenterHealth).every((value)=>{
              return ['GOOD', 'POOR', 'SNOOZED', 'NOT_MONITORED', 'ERROR'].includes(value);
            });
            if(allHealthValuesAreValid) {
              windowsHostToSyncWithVanta.windowsSecurityCenter = windowsSecurityCenterHealth;
            }
          }
          // Add the host to the array of macOS hosts to sync with Vanta
          windowsHostsToSyncWithVanta.push(windowsHostToSyncWithVanta);
        }).tolerate((err)=>{// If an error occurs while sending requests for each host, add the error to the errorReportById object.
          errorReportById[connectionIdAsString] = new Error(`When building an array of Windows hosts for a Vanta connection (id: ${connectionIdAsString}), an error occured: ${err}`);
        });// After every Windows host

        if(errorReportById[connectionIdAsString]) {// If an error occured (that was not related to an API request) while gathering detailed host information, we'll bail early for this connection.
          return;
        }
      }//∞ After every batch of 25 Windows hosts

      //  ┌─┐┬ ┬┌┐┌┌─┐  ┬ ┬┌─┐┌─┐┬─┐┌─┐  ┬ ┬┬┌┬┐┬ ┬  ╦  ╦┌─┐┌┐┌┌┬┐┌─┐
      //  └─┐└┬┘││││    │ │└─┐├┤ ├┬┘└─┐  ││││ │ ├─┤  ╚╗╔╝├─┤│││ │ ├─┤
      //  └─┘ ┴ ┘└┘└─┘  └─┘└─┘└─┘┴└─└─┘  └┴┘┴ ┴ ┴ ┴   ╚╝ ┴ ┴┘└┘ ┴ ┴ ┴
      // Note: this request is in a try-catch block so we can handle errors sent from the retry() method
      try {
        await sails.helpers.http.sendHttpRequest.with({
          method: 'PUT',
          url: 'https://api.vanta.com/v1/resources/user_account/sync_all',
          body: {
            sourceId: vantaConnection.sourceId,
            resourceId: '63868a88d436911435a94035',
            resources: usersToSyncWithVanta,
          },
          headers: {
            'accept': 'application/json',
            'authorization': 'Bearer '+updatedRecord.vantaAuthToken,
            'content-type': 'application/json',
          },
        })
        .retry();
      } catch(error) {
        errorReportById[connectionIdAsString] = new Error(`vantaError: When sending a PUT request to the Vanta's '/user_account/sync_all' endpoint for a Vanta connection (id: ${connectionIdAsString}), an error occurred: ${util.inspect(error.raw)}`);
      }

      if(errorReportById[connectionIdAsString]){// If an error occured in the previous request, we'll bail early for this connection.
        return;
      }

      //  ╔═╗┬ ┬┌┐┌┌─┐  ┌┬┐┌─┐┌─┐╔═╗╔═╗  ┬ ┬┌─┐┌─┐┌┬┐┌─┐  ┬ ┬┬┌┬┐┬ ┬  ╦  ╦┌─┐┌┐┌┌┬┐┌─┐
      //  ╚═╗└┬┘││││    │││├─┤│  ║ ║╚═╗  ├─┤│ │└─┐ │ └─┐  ││││ │ ├─┤  ╚╗╔╝├─┤│││ │ ├─┤
      //  ╚═╝ ┴ ┘└┘└─┘  ┴ ┴┴ ┴└─┘╚═╝╚═╝  ┴ ┴└─┘└─┘ ┴ └─┘  └┴┘┴ ┴ ┴ ┴   ╚╝ ┴ ┴┘└┘ ┴ ┴ ┴
      // Note: this request is in a try-catch block so we can handle errors sent from the retry() method
      try {
        await sails.helpers.http.sendHttpRequest.with({
          method: 'PUT',
          url: 'https://api.vanta.com/v1/resources/macos_user_computer/sync_all',
          body: {
            sourceId: vantaConnection.vantaSourceId,
            resourceId: '63868a569c18bd7adc6b7907',
            resources: macHostsToSyncWithVanta,
          },
          headers: {
            'accept': 'application/json',
            'authorization': 'Bearer '+updatedRecord.vantaAuthToken,
            'content-type': 'application/json',
          },
        })
        .retry();
      } catch (error) {
        errorReportById[connectionIdAsString] = new Error(`vantaError: When sending a PUT request to the Vanta's '/macos_user_computer/sync_all' endpoint for a Vanta connection (id: ${connectionIdAsString}), an error occurred: ${util.inspect(error.raw)}`);
      }

      if(errorReportById[connectionIdAsString]){// If an error occured in the previous request, we'll bail early for this connection.
        return;
      }

      //  ╔═╗┬ ┬┌┐┌┌─┐  ╦ ╦┬┌┐┌┌┬┐┌─┐┬ ┬┌─┐  ┬ ┬┌─┐┌─┐┌┬┐┌─┐  ┬ ┬┬┌┬┐┬ ┬  ╦  ╦┌─┐┌┐┌┌┬┐┌─┐
      //  ╚═╗└┬┘││││    ║║║││││ │││ ││││└─┐  ├─┤│ │└─┐ │ └─┐  ││││ │ ├─┤  ╚╗╔╝├─┤│││ │ ├─┤
      //  ╚═╝ ┴ ┘└┘└─┘  ╚╩╝┴┘└┘─┴┘└─┘└┴┘└─┘  ┴ ┴└─┘└─┘ ┴ └─┘  └┴┘┴ ┴ ┴ ┴   ╚╝ ┴ ┴┘└┘ ┴ ┴ ┴
      // Note: this request is in a try-catch block so we can handle errors sent from the retry() method
      try {
        await sails.helpers.http.sendHttpRequest.with({
          method: 'PUT',
          url: 'https://api.vanta.com/v1/resources/windows_user_computer/sync_all',
          body: {
            sourceId: vantaConnection.vantaSourceId,
            resourceId: '64012c3f4bd5adc73b133459',
            resources: windowsHostsToSyncWithVanta,
          },
          headers: {
            'accept': 'application/json',
            'authorization': 'Bearer '+updatedRecord.vantaAuthToken,
            'content-type': 'application/json',
          },
        })
        .retry();
      } catch (error) {
        errorReportById[connectionIdAsString] = new Error(`vantaError: When sending a PUT request to the Vanta's '/macos_user_computer/sync_all' endpoint for a Vanta connection (id: ${connectionIdAsString}), an error occurred: ${util.inspect(error.raw)}`);
      }

      if(errorReportById[connectionIdAsString]){// If an error occured in the previous request, we'll bail early for this connection.
        return;
      }

      errorReportById[connectionIdAsString] = false;
    });//∞ After every active VantaConnection

    let numberOfLoggedErrors = 0;

    // After we've sent requests for all active Vanta connections, log any errors that occured.
    for (let connectionIdAsString of Object.keys(errorReportById)) {
      if (false === errorReportById[connectionIdAsString]) {
        // If data was sent to Vanta sucessfully, do nothing.
      } else {
        // If an error was logged for a VantaConnection, log the error, and increment the numberOfLoggedErrors
        numberOfLoggedErrors++;
        sails.log.warn('p1: An error occurred while syncing the vanta connection for VantaCustomer with id '+connectionIdAsString+'. Logged error:\n'+errorReportById[connectionIdAsString]);
      }
    }//∞

    // Then log any non-critical errors related to failed API requests to the hosts/:id endpoint
    for (let connectionIdAsString of Object.keys(hostApiErrorReportById)) {
      if (hostApiErrorReportById[connectionIdAsString].length === 0) {
        // If data was sent to Vanta sucessfully, do nothing.
      } else {
        // If an error was logged for a VantaConnection, log the error, and increment the numberOfLoggedErrors
        for(let error of hostApiErrorReportById[connectionIdAsString]){
          sails.log.warn('p1: An error occurred while sending API requests to get information about a host for a VantaCustomer with id '+connectionIdAsString+'. Logged error:\n'+error);
        }
      }
    }//∞

    sails.log('Information has been sent to Vanta for '+(allActiveVantaConnections.length - numberOfLoggedErrors)+(allActiveVantaConnections.length - numberOfLoggedErrors > 1 || numberOfLoggedErrors === allActiveVantaConnections.length ? ' connections.' : ' connection.'));

  }


};

