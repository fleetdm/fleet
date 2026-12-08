# Name Android devices in TeamViewer with Fleet variables

When an Android device is mounted in equipment or otherwise out of reach, it's hard to tell which TeamViewer entry belongs to which device. TeamViewer's managed configuration lets you set the name it shows for a device. With Fleet variables, Fleet fills in that name for each host, using its serial number, a custom host vital like an asset tag, or other host data.

## Prerequisites

- Fleet with [Android MDM turned on](https://fleetdm.com/guides/android-mdm-setup).
- Company-owned (fully managed) Android hosts. On personal hosts with a work profile, `$FLEET_VAR_HOST_HARDWARE_SERIAL` is the enrollment ID, not the serial number.
- A TeamViewer Corporate or Tensor license. TeamViewer only supports managed configuration on these plans.
- The TeamViewer app's Google Play ID: `com.teamviewer.host.market` for TeamViewer Host, or `com.teamviewer.quicksupport.market` for TeamViewer QuickSupport.
- The values TeamViewer needs to assign devices to your account, like `ConfigurationID` or `AssignmentID`, from the TeamViewer Management Console.
- To use a custom host vital: Fleet Premium, Fleet 4.91.0 or later, and a [custom host vital](https://fleetdm.com/guides/custom-host-vitals) with a value set on every host you'll target.

## Choose the device name

TeamViewer reads the device name from the `partnerListDeviceName` key. Set it to any built-in host variable or custom host vital that works in Android managed app configuration:

| Name source | Variable |
|---|---|
| Serial number | `$FLEET_VAR_HOST_HARDWARE_SERIAL` |
| Custom host vital (for example, an asset tag) | `$FLEET_HOST_VITAL_<id>` |
| End user's IdP full name | `$FLEET_VAR_HOST_END_USER_IDP_FULL_NAME` |
| End user's IdP username | `$FLEET_VAR_HOST_END_USER_IDP_USERNAME` |

You can add fixed text before a variable, for example `FIELD-$FLEET_VAR_HOST_HARDWARE_SERIAL`. Find a custom host vital's ID in the **Variable** column of **Controls > Variables > Custom host vitals**. For every supported variable, see [Variables](https://fleetdm.com/guides/fleet-variables).

> **Warning:** If Fleet can't fill in a variable for a host, for example a custom host vital with no value, Fleet doesn't send the app or its new configuration to that host. A host that already has the app keeps its previous configuration. Set the value on every targeted host before you add the variable.

## Add the configuration in Fleet

1. Go to **Software** and select the fleet in the fleets dropdown.
2. If TeamViewer isn't added yet, select **Add software > App store**, choose the Android platform, and enter the app's Google Play ID.
3. Open the TeamViewer app's **Software details** page, expand the version, and click the pencil (edit) icon.
4. In **Configuration**, add `partnerListDeviceName` alongside the TeamViewer keys you already use:

```json
{
  "managedConfiguration": {
    "ConfigurationID": "<your-configuration-id>",
    "partnerListDeviceName": "$FLEET_VAR_HOST_HARDWARE_SERIAL"
  }
}
```

5. Click **Save**.

Replace `<your-configuration-id>` with your value from TeamViewer, or swap it for the assignment keys your TeamViewer setup uses. To use a different name, replace `$FLEET_VAR_HOST_HARDWARE_SERIAL` with any variable from the table above.

Fleet sends the new configuration to targeted hosts without reinstalling the app. When a custom host vital's value changes, Fleet resends the configuration to that host automatically.

### GitOps

Reference a configuration file from the app's version in your fleet's YAML:

```yaml
software:
  app_store_apps:
    - app_store_id: com.teamviewer.host.market
      platform: android
      versions:
        - name: Default version
          configuration:
            path: ./teamviewer-host.json
```

Put the same JSON from the previous step in `teamviewer-host.json`. The path is relative to the YAML file. For all app options, see [app_store_apps](https://fleetdm.com/docs/configuration/yaml-files#app-store-apps).

## Verify

1. In Fleet, open a targeted host and go to **Software**. TeamViewer shows "Pending" until the host applies the configuration.
2. In the TeamViewer Management Console, find the device and confirm it shows the expected name.

<!-- TODO: confirm in the TeamViewer test instance what the device list shows, and add a screenshot. -->

## Troubleshoot

**Some hosts don't get the configuration**

The variable has no value on those hosts. For a custom host vital, open the host in Fleet, go to **Details > Vitals**, and set the value.

**TeamViewer shows the variable name instead of a value**

The variable isn't supported in Android managed app configuration. For example, Fleet sends custom variables (`$FLEET_SECRET_*`) as written. Use a variable from the table above.

**Devices already in TeamViewer keep their old name**

TeamViewer uses `partnerListDeviceName` when it adds a device. <!-- TODO: confirm in testing whether a changed value renames an existing device, and document the fix if it doesn't. -->

## Further reading

- [Variables](https://fleetdm.com/guides/fleet-variables)
- [Custom host vitals](https://fleetdm.com/guides/custom-host-vitals)
- [Managed configuration for App Store and Google Play apps](https://fleetdm.com/guides/install-app-store-apps#managed-configuration)
- [TeamViewer: Configure Android apps with MDM](https://www.teamviewer.com/en/global/support/knowledge-base/teamviewer-classic/deployment/mobile/configure-android-apps-with-mdm/)

<meta name="articleTitle" value="Name Android devices in TeamViewer with Fleet variables">
<meta name="authorFullName" value="[author name]">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="publishedOn" value="[YYYY-MM-DD]">
<meta name="category" value="guides">
<meta name="description" value="Use Fleet variables, like serial number or a custom host vital, to set the name TeamViewer shows for each Android device.">
