# Install app store apps

_Available in Fleet Premium_

In Fleet, you can install Apple App Store apps on your macOS, iOS, iPadOS, and tvOS hosts, including custom apps.

> Self-service isn't available for tvOS apps. Apple TVs have no browser and no **My device** page.

You can also manage which Google Play Store apps are available for self-service in your end user's Android work profiles. Google only allows free Google Play Store apps. [Paid apps aren't supported](https://www.androidenterprise.community/discussions/conversations/distributing-paid-apps/653).

On Windows hosts, you can install Microsoft Store apps.

## Add an app

### Apple (VPP)

> Before using Fleet to manage VPP apps, you must first [turn on Apple MDM](https://fleetdm.com/guides/apple-mdm-setup#turn-on-apple-mdm) and Apple's [Volume Purchasing Program (VPP)](https://fleetdm.com/guides/apple-mdm-setup#volume-purchasing-program-vpp). Once you've completed that setup, you can follow the directions below for each app.

1. Sign in to [Apple Business](https://business.apple.com), select **Apps & Services > App Store**, and find the app. For a custom app you own, select **Custom Apps** instead.

2. Add the app to your library:
   - **Free apps**: Select **Add**. Under **Organizational Units**, choose the units whose content token you uploaded to Fleet, select **Review**, and then select **Add to Library**. Free apps don't have a license limit.
   - **Paid apps**: Select the app's price. Under **Licence Type**, choose **Managed Licences**. Under **Organizational Units**, choose the unit whose content token you uploaded to Fleet, and enter the number of licenses to buy. Then select **Review** and complete the purchase. Learn more in [Apple's documentation](https://support.apple.com/en-gb/guide/business/welcome/web).

3. In Fleet, head to the **Software** page and select a fleet in the fleets dropdown.

4. Select **Add software > App store**, then select the app you just added.

> To see which organizational units can use an app and how many licenses are in use, in Apple Business, select **Apps & Services > Library** and select the app.

> If the developer drops support for a platform (e.g., removes the iPad version), Fleet still shows that platform on fleets where the app was already added, but other fleets can only add the currently supported platforms. To match what Apple currently supports, delete the app from the fleet and add it again.
>
> If you install the app on an iPad from a fleet where iPadOS is still listed, Apple installs the iPhone-only version, which runs in compatibility mode (the iPhone layout scaled up for iPad).

### Google Play (Android)

> Before using Fleet to manage Google Play Store apps, you must first [turn on Android MDM](https://fleetdm.com/guides/android-mdm-setup). Once you've completed that setup, you can follow the directions below for each app.

1. Head to the [Google Play Store](https://play.google.com/store/apps), find the app, and copy the ID at the end of the URL (e.g. "com.android.chrome")

2. In Fleet, head to the **Software** page and select a fleet in the fleets dropdown.

3. Select **Add software > App store**, choose the Android platform, then enter the application ID.

4. Optionally, use the **Target** option to limit which hosts can install the app. Choose **Custom**, then include or exclude hosts with specific labels.

> Dynamic (query) labels don't apply to Android hosts: including one targets no Android hosts, and excluding one has no effect. Use manual or host vitals labels to target Android apps.

#### Install Android web app (web clip)

> Before deploying web apps, make sure to [add Google Chrome](#google-play-android) first. This applies to both work profile (BYO) and fully-managed Android devices. If Chrome isn’t installed, the end user will be prompted to install it and redirected to the Google Play Store.

To add an Android web app, first create the web app using the Fleet API. Send a request to the [`Create Android web app`](https://fleetdm.com/docs/rest-api/rest-api#create-android-web-app).

The response includes an `app_store_id` (e.g. `com.google.enterprise.webapp.x1c41e22ab611cb98`). Use this ID as the application ID in **Add software > App store** (step 3 above).

**Example request**

```sh
curl -X POST https://<your_fleet_server_url>/api/v1/fleet/software/web_apps \
  -H "Authorization: Bearer <your_fleet_api_token>" \
  -F 'title=Acme web app' \
  -F 'url=https://app.acme.com' \
  -F 'icon=@/path/to/app-icon.png'
```

### Microsoft Store (Windows)

1. Head to the [Microsoft Store](https://apps.microsoft.com), find the app, and copy the ID at the end of the URL (e.g. "9PLM9XGG6VKS" from `https://apps.microsoft.com/detail/9PLM9XGG6VKS`).

2. In Fleet, head to the **Software** page and select a fleet in the fleets dropdown.

3. Select **Add software > App store**, choose the Windows platform, then enter the application ID.

4. Optionally, turn on **Self-service**, use the **Target** option to limit which hosts can install the app, and expand **Advanced options** to edit the pre-install query and the install, post-install, and uninstall scripts.

Fleet adds default install and uninstall scripts that install and uninstall the app for all users on the host through the Microsoft Store. In the scripts, Fleet replaces `$MICROSOFT_STORE_ID` with the app's Microsoft Store ID and `$PACKAGE_ID` with its package family name. To go back to the default scripts, delete the app and add it again.

> If an app is also available as a [Fleet-maintained app](https://fleetdm.com/guides/fleet-maintained-apps), use the Fleet-maintained app. Fleet knows its version, and you can [patch it](https://fleetdm.com/guides/patching-end-user-experience).


#### Supported Microsoft Store apps

Fleet supports modern (MSIX) apps from the Microsoft Store. Some apps in the Microsoft Store use their own installer (e.g. MSI or EXE) instead, and Fleet can't add them. To install one of these apps, add it as a [Fleet-maintained app](https://fleetdm.com/guides/fleet-maintained-apps) or a [custom package](https://fleetdm.com/guides/deploy-software-packages).

To check an app before you add it, look at the ID at the end of its Microsoft Store URL:

- IDs that start with `9` (e.g. `9PLM9XGG6VKS`) are usually MSIX apps.
- IDs that start with `XP` (e.g. `XP99J3KP4XZ4VV`) are usually apps with their own installer.

> Some Microsoft Store listings can't be installed by Fleet because Microsoft doesn't provide a package for them. This is common for games and for apps that are no longer available in the Microsoft Store.

## Edit or delete the app

1. In Fleet, head to the **Software** page and select a fleet in the fleets dropdown.

2. Search for the app you want to remove and select the app to head to its **Software details** page.

3. To edit the app icon and display name, click **Edit appearance**.

4. To configure the app's self-service categories or change which hosts can install the app, expand the app's version and click the pencil (edit) icon.

5. To remove the app, expand the app's version and click the trash can (delete) icon. If the app has more than one version, delete each version.

## Update apps

### Apple (VPP)

You can configure automatic updates for iOS, iPadOS, and tvOS apps:

1. In Fleet, head to the **Software** page and select a fleet in the fleets dropdown.

2. Search for the app you want to configure and select the app to head to its **Software details** page, then find the version you want to configure.

3. Expand the version and click the pencil (edit) icon.

4. In the modal dialog that opens, click **Enable auto updates** and configure an update window of at least one hour.

### Google Play (Android)

Google Play updates Android apps automatically, or the end user can update them from the Play Store. By default, Google Play only updates an app when the host is charging, connected to an unmetered network, and not in use. Hosts that don't meet all three conditions can stay on an old version for days.

To update an app as soon as a new version is available, add this to the app's [configuration](#managed-configuration):

```json
{
  "autoUpdateMode": "AUTO_UPDATE_HIGH_PRIORITY"
}
```

Google Play then updates the app without waiting for the host to charge, connect to an unmetered network, or go idle.

High-priority updates can use cellular data and battery during the day. Use them for apps that need to stay current, like browsers and security apps.

`autoUpdateMode` also accepts:

- `AUTO_UPDATE_DEFAULT`: Google Play updates the app when the host is charging, on an unmetered network (like Wi-Fi), and not in use.
- `AUTO_UPDATE_POSTPONED`: Google Play doesn't update the app for up to 90 days after a new version is released.

#### Update built-in apps after setup

Company-owned Android hosts come with Google apps, like Chrome, already installed at the version that shipped with the device. To update them as soon as the host finishes setup:

1. Add each app to the fleet as a [Google Play app](#google-play-android), using its application ID from the table below.
2. On the app's **Software details** page, expand the version, click the pencil (edit) icon, and add the high-priority configuration above.
3. Go to **Controls > Setup experience > Install software**, select the **Android** tab, and add the apps.

| App | Application ID |
|---|---|
| Google Chrome | `com.android.chrome` |
| Android System WebView | `com.google.android.webview` |
| Google | `com.google.android.googlequicksearchbox` |
| Gmail | `com.google.android.gm` |
| Google Calendar | `com.google.android.calendar` |
| Google Drive | `com.google.android.apps.docs` |
| Google Meet | `com.google.android.apps.tachyon` |
| Google Maps | `com.google.android.apps.maps` |
| Google Photos | `com.google.android.apps.photos` |
| YouTube | `com.google.android.youtube` |
| YouTube Music | `com.google.android.apps.youtube.music` |
| Google Messages | `com.google.android.apps.messaging` |
| Gemini | `com.google.android.apps.bard` |

### Microsoft Store (Windows)

The Microsoft Store doesn't share version numbers for modern (MSIX) apps, so Fleet shows **Latest** as the app's version. Each install gets the latest version available in the Microsoft Store.

The Microsoft Store updates apps automatically. To make sure automatic updates stay on, [deploy the Windows configuration profile](https://fleetdm.com/guides/custom-os-settings) below:

```xml
<Replace>
  <Item>
    <Meta>
      <Format xmlns="syncml:metinf">int</Format>
    </Meta>
    <Target>
      <LocURI>./Device/Vendor/MSFT/Policy/Config/ApplicationManagement/AllowAppStoreAutoUpdate</LocURI>
    </Target>
    <Data>1</Data>
  </Item>
</Replace>
```

After the profile is applied, **App updates** in the Microsoft Store's **Settings** is turned on and grayed out, so end users can't turn it off. To let end users turn automatic updates on or off again, delete the profile.

To update an app right away (if a new version is available), select **Reinstall** on the host's **Host details** page. Fleet installs the latest version from the Microsoft Store.

## Managed configuration

Currently, managed configuration isn't supported for Microsoft Store apps.

### Apple (VPP)

Currently, configuration for Apple hosts is supported on iOS, iPadOS, and tvOS. Managed configuration is often referred to as App Config.

The **Configuration** field does more than set the app's managed configuration (App Config). It can also set options in the install command Fleet sends to the host, like per-app VPN or keeping the app after the host unenrolls.

New or updated configuration isn't applied until the end user fully quits and reopens the app. If the app is in the foreground when the configuration is sent and a newer version of the app is available, the end user sees a prompt to update the app. The configuration is applied whether or not the end user accepts the prompt.

For App Store apps, Fleet sends the updated configuration to hosts in scope when you save it. For [in-house apps (.ipa)](https://fleetdm.com/guides/deploy-software-packages), the field works the same way, but changes apply only the next time the app is installed or updated on each host.

Write the configuration as a `<dict>` whose only key is `Command`. Put the app's managed configuration under `Configuration`, and add install options next to it.

Fleet supports any managed configuration option provided by the app's developer. Each app supports different options. To find the supported options, check the app documentation.

This example Zoom configuration ensures that the end user has only the SSO login option, and it pre-populates the login URL to `example.zoom.us`. For more information, visit [Zoom docs](https://support.zoom.com/hc/en/article?id=zm_kb&sysparm_article=KB0064102). It also keeps Zoom on the host after it unenrolls, and sends Zoom's traffic through a per-app VPN.

```xml
<dict>
  <key>Command</key>
  <dict>
    <key>Configuration</key>
    <dict>
      <key>ForceLoginWithSSO</key>
      <true />
      <key>SetSSOURL</key>
      <string>example</string>
    </dict>
    <key>ManagementFlags</key>
    <integer>0</integer>
    <key>Attributes</key>
    <dict>
      <key>VPNUUID</key>
      <string>5C2F8F4E-2B7A-4C3D-9E1F-0A6B8D3C7E21</string>
    </dict>
  </dict>
</dict>
```

You can use [built-in variables](https://fleetdm.com/guides/fleet-variables) (`$FLEET_VAR_HOST_*`) and [custom host vitals](https://fleetdm.com/guides/custom-host-vitals) (`$FLEET_HOST_VITAL_*`) in the configuration. Fleet fills them in for each host when it sends the app.

`Command` supports these keys. Fleet rejects any other key.

| Key | What it does |
| --- | ------------ |
| `Configuration` | The app's managed configuration, as a `<dict>`. |
| `ManagementFlags` | What happens to the app when the host unenrolls. `1` (default) removes the app. `0` keeps it. `4` prevents backup of the app's data, and `5` does both `1` and `4`. |
| `Attributes` | App attributes from Apple's [InstallApplication command](https://developer.apple.com/documentation/devicemanagement/install-application-command), as a `<dict>`: `VPNUUID`, `DNSProxyUUID`, `ContentFilterUUID`, `RelayUUID`, `CellularSliceUUID`, `AssociatedDomains`, `AssociatedDomainsEnableDirectDownloads`, `Removable`, `Hideable`, `Lockable`, and `TapToPayScreenLock`. |

If you leave out a key, Fleet uses its default. Fleet always sets the rest of the install command itself, like the app's ID and `ChangeManagementState`.

<details>
<summary>Fleet's default install command</summary>

This is the `InstallApplication` command Fleet sends to install an app. Keys you set in `Command` replace or add to these keys. Fleet fills in the placeholders:

- `APP_STORE_ID` is the app's App Store ID. For [in-house apps (.ipa)](https://fleetdm.com/guides/deploy-software-packages), Fleet sends `ManifestURL` instead of `iTunesStoreID`.
- `Configuration` is the `Configuration` from your `Command`. If you don't set one, Fleet leaves it out.
- `COMMAND_UUID` is a unique ID Fleet generates for each command.

On personal (BYOD) hosts, Fleet leaves out `ChangeManagementState`, because Apple rejects it there.

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Command</key>
  <dict>
    <key>InstallAsManaged</key>
    <true/>
    <key>ManagementFlags</key>
    <integer>1</integer>
    <key>ChangeManagementState</key>
    <string>Managed</string>
    <key>Options</key>
    <dict>
      <key>PurchaseMethod</key>
      <integer>1</integer>
    </dict>
    <key>Configuration</key>
    <dict>
      <!-- The app's managed configuration -->
    </dict>
    <key>RequestType</key>
    <string>InstallApplication</string>
    <key>iTunesStoreID</key>
    <integer>APP_STORE_ID</integer>
  </dict>
  <key>CommandUUID</key>
  <string>COMMAND_UUID</string>
</dict>
</plist>
```

</details>

> **Note:** On personal (BYOD) hosts, Apple always removes managed apps when the host unenrolls, even if `ManagementFlags` is `0`.

> **Note:** Fleet sends attributes even if the host's iOS or iPadOS version doesn't support them yet. If the host rejects the install, the error shows in the install details on **Host details > Activity**.

### Google Play (Android)

All options from [ApplicationPolicy - Android Management API](https://developers.google.com/android/management/reference/rest/v1/enterprises.policies#ApplicationPolicy) are supported except `packageName` and `installType`, which Fleet sets for you.

Each option is a top-level key in the configuration JSON. You can combine options in one configuration. The examples below cover the most common ones.

#### Customize end user experience

`managedConfiguration` supports any option provided by the app's developer. Each app supports different options. To find the supported options, check the app documentation.

**Example (GlobalProtect)**

This configuration makes it so the end user won't have to type the portal hostname the first time they open GlobalProtect. It also disables "always on VPN," meaning GlobalProtect won't automatically connect when the host is online. The end user has to tap **Connect**.

```json
{
  "managedConfiguration": {
    "portal": "example.portal.com",
    "connect_method": "on-demand"
  }
}
```

Options for GlobalProtect can be found in their [documentation](https://docs.paloaltonetworks.com/globalprotect/administration/globalprotect-apps/deploy-the-globalprotect-app-on-mobiles/manage-the-globalprotect-app-using-other-third-party-mdms/configure-the-globalprotect-app-for-android).

**Example (Google Calendar)**

This configuration allows end users to add widgets from the Google Calendar in their work profile to their home screen.

```json
{
  "workProfileWidgets": "WORK_PROFILE_WIDGETS_ALLOWED"
}
```

**Example (1Password)**

On Android 14 and above, third-party credential providers are blocked in the work profile unless the app is explicitly allowed. This configuration allows end users to select 1Password as their autofill and passkey (credential) provider in the work profile.

```json
{
  "credentialProviderPolicy": "CREDENTIAL_PROVIDER_ALLOWED"
}
```

#### Grant permissions

Use `permissionGrants` to grant or deny specific runtime permissions, so the end user isn't prompted. Use `defaultPermissionPolicy` to set what happens for every other permission the app requests: `PROMPT`, `GRANT`, or `DENY`.

This configuration turns on notifications for the app without prompting the end user, and denies all other runtime permissions.

```json
{
  "permissionGrants": [
    {
      "permission": "android.permission.POST_NOTIFICATIONS",
      "policy": "GRANT"
    }
  ],
  "defaultPermissionPolicy": "DENY"
}
```

> On Android 12 and above, location, camera, microphone, and other sensor-related permissions can only be granted automatically on fully managed (company-owned) hosts. On personally-owned hosts, the end user is prompted. Learn more in [Google's docs](https://developers.google.com/android/management/reference/rest/v1/enterprises.policies#PermissionPolicy).

#### Enable auto updates

To control when Google Play updates the app with `autoUpdateMode`, see [Update apps](#update-apps).

### Variables

You can use [built-in variables](https://fleetdm.com/guides/fleet-variables) (`$FLEET_VAR_HOST_*`) in managed configurations. On Android, you can also use [custom host vitals](https://fleetdm.com/guides/custom-host-vitals) (`$FLEET_HOST_VITAL_*`). Fleet fills them in for each host when it sends the app. [Custom variables](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles) (`$FLEET_SECRET_*`) aren't supported in managed configurations.

If Fleet can't fill in a variable for a host, what happens depends on the platform. For example, `$FLEET_VAR_HOST_END_USER_IDP_DEPARTMENT` can't be filled in when the host's IdP user has no department.

- **iOS and iPadOS:** Fleet doesn't send the install and marks it as failed. The reason appears in **Host details > Activity** and in the install details.
- **Android:** Fleet doesn't send the app or its updated configuration to that host. If the app was already available on the host, it stays available with its previous configuration. Showing an error for this in Fleet is [coming soon](https://github.com/fleetdm/fleet/issues/52825).

## Multiple app instances

You can add more than one instance (version) of the same app to a fleet. Each version has its own settings and targets, so different groups of hosts can get different settings without a separate fleet. Fleet always installs the latest version available in the store, so versions don't differ by the app version that's installed.

Use multiple versions to:

- Give each group a different managed configuration on iOS, iPadOS, and Android. For example, a VPN app with a different VPN configuration for each department.
- Run a different install or post-install script for each group on Windows. For example, a post-install script that applies department-specific settings.
- Make the app available in self service for some hosts and install it automatically on others.
- [Test a change on a few hosts](#test-a-change-on-a-few-hosts-first) before you apply it to all of them.

Each host gets the settings of the version it's targeted by. If a host is targeted by more than one version, Fleet installs the version that was added first.

### Add a version

1. In Fleet, head to the **Software** page, select a fleet in the fleets dropdown, then search for the app and select it to head to its **Software title** page. The first version of the app is named "Default version".

2. Click **Add version** and enter a **Name**. The name must be unique for the app in the fleet.

3. Set the version's options, like **Configuration** on iOS, iPadOS, and Android, or the scripts in **Advanced options** on Windows. Then select which hosts the version targets and click **Add**.

### Edit or delete a version

1. Find the version that you want to edit or delete, and click on it to expand it.

2. To edit the version, click on the pencil (edit) icon to the right. Alternatively, click on the self-service or the label icon.

3. To delete the version, click on the trash (delete) icon to the right.

### Test a change on a few hosts first

To try a new configuration or script on a few hosts before all of them get it:

1. [Create a label](https://fleetdm.com/guides/managing-labels-in-fleet) for the test hosts (e.g. your IT team's hosts).

2. Edit the existing version and change its target to exclude the test label. Otherwise the existing version, which was added first, wins on the test hosts.

3. Add a version with the new configuration or script that targets only the test label.

4. When the change works as expected, apply it to the existing version, remove the label exclusion, and delete the test version.

On iOS, iPadOS, and Android, Fleet sends the new configuration to hosts that already have the app. On Windows, new scripts run the next time the app is installed on a host. To run them right away, select **Reinstall** on the host's **Host details** page.

## Install an app

### Apple (VPP)

Apps can be installed manually on each host's **Host details** page. For macOS apps, apps can also be installed via self-service on the end user's **Fleet Desktop > My device** page or [automatically via policy automation](https://fleetdm.com/guides/automatic-software-install-in-fleet).

> If the install fails with `ErrorCode` 301 and a `LocalizedDescription` of "Invalid Status Code The response has an invalid status code" it may be because the app has a minimum OS version higher than what the targeted host is running.
> 
> To find the minimum OS version for the app, visit the [App Store](https://apps.apple.com/), find the app, scroll to the bottom, and look for **Compatibility** under **Information**.

> VPP app installs are automatically attempted up to 4 times (1 initial attempt + 3 retries) to handle intermittent issues.

Currently, Fleet doesn't have a built-in way to uninstall Apple App Store (VPP) apps. If the app is uninstalled by the end user, or when the host is unenrolled, the license won't be revoked. To uninstall an app and get its license back:

1. Uninstall the app by sending the [RemoveApplication](https://fleetdm.com/mdm-commands/apple-remove-application) command as a [custom MDM command](https://fleetdm.com/guides/mdm-commands). Set `Identifier` to the app's bundle ID.
2. Revoke the license by running [this script](https://github.com/fleetdm/fleet/blob/main/docs/solutions/macos/scripts/revoke-vpp-licenses.sh). Before you run it, replace the placeholders (`{vpp_token}`, `adamId`, and the serial numbers) with your own values. The comments at the top of the script explain where to find each one.

> VPP apps on iOS/iPadOS hosts will be uninstalled when the host has MDM features turned off.

#### Convert unmanaged iOS and iPadOS apps to managed

If an end user already installed an app from the App Store, you can take over management by installing the same app through Fleet. Managing the app lets you apply [managed configuration](#managed-configuration) and makes sure the app is removed when the host is unenrolled.

On company-owned hosts (enrolled automatically via Apple Business (AB)), the app becomes managed silently. On BYOD hosts and hosts that are manually enrolled, the end user is prompted to allow management. If the end user declines, the app stays unmanaged.

> **Warning:** Fleet can't currently tell that the end user declined. Apple returns the app in the `InstalledApplicationList` MDM command as if it were managed, so Fleet reports the install as successful and lists the app in the host's software inventory. The app may drop out of inventory within minutes, or stay for up to 24 hours. In the meantime, managed configuration isn't applied and the app won't be removed when the host is unenrolled. Fleet plans to use the app's real management status to report these installs as failed. Follow [this issue](https://github.com/fleetdm/fleet/issues/52923) for progress.

To confirm whether an app is actually managed, send [ManagedApplicationList](https://developer.apple.com/documentation/devicemanagement/managed-application-list-command) as a [custom MDM command](https://fleetdm.com/guides/mdm-commands). The response includes a `Status` for each app Fleet tried to manage:

- `Managed`: the app is managed by Fleet.
- `PromptingForManagement`: the end user hasn't answered the prompt yet.
- `ManagementRejected`: the end user declined the prompt, and the app is not managed.

If the end user declined, installing the app again from **Host details** usually prompts them again. Sometimes the prompt doesn't show up, and Apple acknowledges the command without doing anything. If that happens, ask the end user to delete the app, then install it through Fleet again.

> **Note:** If the app wasn't already installed and the end user declines the prompt, the app never appears in the host's software inventory, and the install fails verification after 10 minutes.

#### Updating iOS and iPadOS apps in Single App Mode (kiosk)

[AppLock](https://developer.apple.com/documentation/devicemanagement/applock) forces the selected app to open on the supervised device and prevents the use of other apps.

Apps can't be updated while in Single App Mode. To update iOS and iPadOS apps, temporarily disable Single App Mode. You can use an automation tool like [Tines](https://www.tines.com/) and leverage our [API](https://fleetdm.com/docs/rest-api/rest-api#os-settings) to delete the AppLock configuration profile during the scheduled update window.

### Google Play (Android)

Android apps can be installed via self-service in the end user's managed Google Play Store (work profile).

### Microsoft Store (Windows)

Apps can be installed and uninstalled manually on each host's **Host details** page, via self-service on the end user's **Fleet Desktop > My device** page, or [automatically via policy automation](https://fleetdm.com/guides/automatic-software-install-in-fleet). They can also be installed during [setup experience](https://fleetdm.com/guides/setup-experience).

Fleet runs the install, post-install, and uninstall scripts as the system, like other software. Apps are installed for all users on the host, including users who sign in later. No user needs to be logged in. The first time a user signs in after an install, the app can take a few seconds to appear in their Start menu. Uninstalling an app removes it for all users. If the app is open, Fleet closes it before uninstalling.

If an end user already installed the app themselves, Fleet installs it for all users, so you don't need to uninstall it first. When you select **Reinstall**, Fleet installs the latest version from the Microsoft Store. App settings and data are kept.

If the app is open during a reinstall, the Microsoft Store closes it to install the update. The app doesn't open again on its own.

Only free apps are supported. Paid apps fail to install with a licensing error.

Fleet uses the **Microsoft Store** app on the host to install apps, so keep it installed. If it's removed (for example, by a script that removes built-in Windows apps), installs fail with error `0x803FB01A`. To stop end users from using the Microsoft Store, [block it with a configuration profile](#let-end-users-install-only-the-apps-you-allow) instead. If it was already removed, [reinstall it](#reinstall-the-microsoft-store-app).

#### Let end users install only the apps you allow

To prevent end users from installing apps themselves, you can block access to the Microsoft Store. [Deploy the Windows configuration profile](https://fleetdm.com/guides/custom-os-settings) below to block it. Then add the apps you allow to self-service, so end users install them from **Fleet Desktop > My device**.

> This profile is only supported on Windows Enterprise and Education.

```xml
<Replace>
  <Item>
    <Meta>
      <Format xmlns="syncml:metinf">chr</Format>
    </Meta>
    <Target>
      <LocURI>./Device/Vendor/MSFT/Policy/Config/ADMX_WindowsStore/RemoveWindowsStore_2</LocURI>
    </Target>
    <Data><![CDATA[<enabled/>]]></Data>
  </Item>
</Replace>
```

#### Reinstall the Microsoft Store app

If the **Microsoft Store** app was removed from a host, reinstall it before you install Microsoft Store apps on that host. Microsoft's [supported way](https://learn.microsoft.com/en-us/troubleshoot/windows-client/shell-experience/cannot-remove-uninstall-or-reinstall-microsoft-store-app) to get it back is to reset or reinstall Windows. You can also reinstall it with [scripts](https://fleetdm.com/guides/scripts):

1. Run the script below on the host. It downloads the Microsoft Store app again, but doesn't set it up for any user yet.

```powershell
wsreset.exe -i
```

2. Wait a few minutes for the download to finish. Then, while the end user is signed in to the host directly (not over Remote Desktop), run the script below. Fleet runs scripts as the system, so the script uses a scheduled task to set up the Microsoft Store app for the signed-in user.

```powershell
$user = (Get-CimInstance -ClassName Win32_ComputerSystem).UserName
if (-not $user) {
    Write-Output "No user is signed in. Run this script again while a user is signed in."
    exit 1
}

$taskName = "Fleet - Set up Microsoft Store"
$command = "Add-AppxPackage -RegisterByFamilyName -MainPackage Microsoft.WindowsStore_8wekyb3d8bbwe"
$action = New-ScheduledTaskAction -Execute "powershell.exe" -Argument "-NoProfile -WindowStyle Hidden -Command $command"
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
$task = New-ScheduledTask -Action $action -Principal $principal -Settings $settings
Register-ScheduledTask -TaskName $taskName -InputObject $task -Force | Out-Null
Start-ScheduledTask -TaskName $taskName

# Wait up to 3 minutes for the task to finish. Fleet stops scripts after 5 minutes.
$deadline = (Get-Date).AddMinutes(3)
do {
    Start-Sleep -Seconds 5
    $result = (Get-ScheduledTaskInfo -TaskName $taskName).LastTaskResult
    # 267009: the task is running. 267011: the task hasn't started yet.
} while ($result -in 267009, 267011 -and (Get-Date) -lt $deadline)
Unregister-ScheduledTask -TaskName $taskName -Confirm:$false

if ($result -ne 0) {
    Write-Output ("Couldn't set up the Microsoft Store app for $user (0x{0:X8})." -f $result)
    exit 1
}
Write-Output "Set up the Microsoft Store app for $user."
```

After that, Fleet can install Microsoft Store apps on the host again.

> The Microsoft Store app comes back only for the user who was signed in when the second script ran. Other users on the host, including users who sign in later, don't get it back.


## API and GitOps

Fleet also provides a REST API for managing app store apps programmatically. Learn more in the API [reference docs](https://fleetdm.com/docs/rest-api/rest-api#add-app-store-app).

To manage App Store apps using Fleet's best practice GitOps, check out the `app_store_apps` key in [the GitOps reference documentation](https://fleetdm.com/docs/using-fleet/gitops#app-store-apps).

<meta name="articleTitle" value="Install app store apps">
<meta name="authorFullName" value="Jahziel Villasana-Espinoza">
<meta name="authorGitHubUsername" value="jahzielv">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-01-08">
<meta name="description" value="Install Apple App Store, Google Play Store, and Microsoft Store apps on macOS, iOS, iPadOS, tvOS, Android, and Windows hosts.">
