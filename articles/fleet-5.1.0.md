# Fleet 5.1.0 | Windows zero-touch without Autopilot, Microsoft Store apps, Apple TV management, and more...

<!--
<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/TODO" allowfullscreen></iframe>
</div>
-->

Fleet 5.1.0 is now available. See the complete [changelog](https://github.com/fleetdm/fleet/releases/tag/fleet-v5.1.0) or read on for highlights. For upgrade instructions, visit the [upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs.

Fleet 5.1.0 includes breaking changes. Fleet follows semantic versioning, but [makes exceptions](https://fleetdm.com/docs/deploying/upgrading-fleet#compatibility) for security and new reserved names. Please review [Changes that may require action](#changes-that-may-require-action) before you upgrade.

## Highlights

- [Windows zero-touch without Autopilot](#windows-zero-touch-without-autopilot)
- [Install Microsoft Store apps on Windows](#install-microsoft-store-apps-on-windows)
- [A better Windows lock](#a-better-windows-lock)
- [Allow only zero-touch enrollment for Android](#allow-only-zero-touch-enrollment-for-android)
- [Manage Apple TVs](#manage-apple-tvs)
- [Public IP and location for mobile hosts and Apple TVs](#public-ip-and-location-for-mobile-hosts-and-apple-tvs)
- [Per-app VPN for iOS and iPadOS apps](#per-app-vpn-for-ios-and-ipados-apps)

### Windows zero-touch without Autopilot

IT admins can now ship a new Windows computer straight to an end user, without Windows Autopilot or Microsoft Entra ID. The end user turns it on, connects to Wi-Fi, and signs in with your identity provider (IdP), such as Okta or Google Workspace. Fleet installs their software before they reach the desktop.

To get computers ready, add a provisioning package and an `Unattend.xml` file, or have your OEM or partner do it. To set up a computer again for a new end user, select **Actions > Reset** on its **Host details** page. This is a Fleet Premium feature.

Learn how in the [Windows zero-touch guide](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot).

GitHub issue: [#57796](https://github.com/fleetdm/fleet/issues/57796)

### Install Microsoft Store apps on Windows

IT admins can now deploy Microsoft Store apps to Windows hosts. This covers apps that aren't available as Fleet-maintained apps or custom packages. Fleet supports modern (MSIX) apps. Apps that use their own installer, such as an MSI or EXE, still need to be added as a Fleet-maintained app or custom package.

Copy the app's ID from the end of its Microsoft Store URL. In Fleet, go to **Software**, select a fleet, then select **Add software > App store** and choose Windows. You can also turn on **Self-service** to show the app on **My device**, and target specific hosts with labels. In GitOps, add the app under `app_store_apps` with `platform: windows`. This is a Fleet Premium feature.

Learn how in the [App Store apps guide](https://fleetdm.com/guides/install-app-store-apps).

GitHub issue: [#43493](https://github.com/fleetdm/fleet/issues/43493)

### A better Windows lock

IT admins can now lock a Windows host without stranding remote end users after the unlock. Before, Fleet's lock turned off cached logins, so remote end users with an Active Directory account couldn't sign in until their computer reached a domain controller.

Now, the lock blocks all sign-ins with Windows' "deny log on" policies and restarts the host. Unlock puts the previous settings back, and end users can sign in right away.

Learn more in [How Fleet 5.1.0 changes Windows lock](https://fleetdm.com/articles/how-fleet-locks-windows-hosts-now).

GitHub issue: [#52076](https://github.com/fleetdm/fleet/issues/52076)

### Allow only zero-touch enrollment for Android

IT admins can now make sure only company-owned Android devices enroll. When the new setting is on, Fleet blocks fully managed enrollment with the QR code and work profile enrollment. Only devices that enroll through Android zero-touch can enroll.

Go to **Settings > Organization settings > Advanced** and turn on **Allow only Android zero-touch enrollments**. In GitOps, set `controls.only_allow_android_zero_touch_enrollment` to `true` in `default.yml`. The setting applies to all fleets, and hosts that are already enrolled stay enrolled. This is a Fleet Premium feature.

Learn more in the [Android zero-touch enrollment guide](https://fleetdm.com/guides/android-zero-touch-enrollment#allow-only-android-zero-touch-enrollments).

GitHub issue: [#56446](https://github.com/fleetdm/fleet/issues/56446)

### Manage Apple TVs

IT admins can now manage Apple TVs in Fleet. You can deploy configuration profiles, enforce OS updates, install App Store (VPP) and `.ipa` apps, and wipe Apple TVs. Apple TVs assigned to Fleet in Apple Business enroll automatically and appear as `tvos` hosts.

Each Apple Business token has a tvOS default fleet, and there's a new built-in **tvOS** label. Fleet refetches vitals and installed apps over MDM every hour, or when you select **Refetch**. Apple TVs enroll without end user authentication, even in fleets that require it, because tvOS can't complete it during Setup Assistant. In GitOps, use `controls.tvos_updates` for OS updates and `org_settings.mdm.apple_business[].tvos_fleet` for the default fleet. This is a Fleet Premium feature.

Before you upgrade, check the compatibility notes in [Changes that may require action](#changes-that-may-require-action). Learn more in the [Apple TV guide](https://fleetdm.com/guides/manage-apple-tvs-with-fleet).

GitHub issue: [#38791](https://github.com/fleetdm/fleet/issues/38791)

### Public IP and location for mobile hosts and Apple TVs

IT admins who manage devices across several offices can now see where each iPhone, iPad, Android device, and Apple TV is connecting from. Fleet shows the public IP address and location on the **Host details** page and returns `public_ip` and `geolocation` in the API. Android hosts need Fleet's Android agent. Location requires a [GeoIP database](https://fleetdm.com/docs/configuration/fleet-server-configuration#geoip).

**Location** now links to Google Maps for every platform. If an iOS or iPadOS host reports its exact location in Lost Mode, the link opens that pin. Otherwise, it searches for the city and the state or region shown. The `geolocation` object also has new `source` and `region_iso` fields.

Learn more in the [REST API docs](https://fleetdm.com/docs/rest-api/rest-api#get-host).

GitHub issues: [#58204](https://github.com/fleetdm/fleet/issues/58204), [#56095](https://github.com/fleetdm/fleet/issues/56095)

### Per-app VPN for iOS and iPadOS apps

IT admins can now set up per-app VPN for iOS and iPadOS App Store (VPP) and `.ipa` apps. In the app's **Configuration**, set `VPNUUID` under `Command` > `Attributes` to the `VPNUUID` in the configuration profile that holds the per-app VPN settings.

You can also set `ManagementFlags` to `0` under `Command`. On company-owned hosts, the app then stays on the device after it unenrolls. On personal (BYOD) hosts, Apple always removes managed apps.

Learn more in the [App Store apps guide](https://fleetdm.com/guides/install-app-store-apps#managed-configuration).

GitHub issue: [#53444](https://github.com/fleetdm/fleet/issues/53444)

## Changes

### Changes that may require action

- **Breaking change:** Fleet now fails to start without a [server private key](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-private-key) (`server_private_key` or `server_private_key_arn`), so it can always encrypt sensitive data in its database. If you're a managed-cloud customer, you don't need to do anything. If you self-host Fleet and don't have a key, generate one with `openssl rand -base64 32` and add it before you upgrade. If you already have a key, keep using it. If you run `fleet prepare db` in a separate job, give that job the same key. This ships in a minor version under Fleet's [security exception](https://fleetdm.com/docs/deploying/upgrading-fleet#compatibility) to semantic versioning.
- **Breaking change:** This only affects you if an iOS, iPadOS, or tvOS app's configuration looks like this, with `Command` as the only top-level key and the app's own settings directly under it:

  ```xml
  <dict>
    <key>Command</key>
    <dict>
      <key>serverURL</key>
      <string>https://example.com</string>
    </dict>
  </dict>
  ```

  If none of your configurations look like this, you don't need to do anything. We haven't found any apps that use this format, but it's possible.

  Fleet now uses `Command` for [install options](https://fleetdm.com/guides/install-app-store-apps#apple-vpp3), like per-app VPN. It's the same key Apple uses to hold these options in its [InstallApplication MDM command](https://developer.apple.com/documentation/devicemanagement/install-application-command). This ships in a minor version under Fleet's [exception for new reserved names](https://fleetdm.com/docs/deploying/upgrading-fleet#compatibility). If your configuration looks like the example, Fleet now installs the app without it, usually with no error. To fix it, put the whole old configuration under `Command` > `Configuration` and save it again:

  ```xml
  <dict>
    <key>Command</key>
    <dict>
      <key>Configuration</key>
      <dict>
        <key>Command</key>
        <dict>
          <key>serverURL</key>
          <string>https://example.com</string>
        </dict>
      </dict>
    </dict>
  </dict>
  ```

- **Breaking change:** This affects you if your Windows hosts [automatically enroll](https://fleetdm.com/guides/windows-mdm-setup#automatic-enrollment) without Autopilot. If you erase a host without using Fleet (for example, with a USB drive or **Reset this PC**), Fleet now blocks it from automatically enrolling again. To fix this, [delete the host in Fleet](https://fleetdm.com/guides/delete-and-re-enroll-hosts), then enroll it again. Hosts you wipe or reset from Fleet aren't affected. If you use Autopilot, this only affects you if you haven't finished connecting Fleet to [Microsoft Entra](https://fleetdm.com/guides/windows-mdm-setup#step-2-connect-fleet-to-microsoft-entra-id) and [Microsoft Graph](https://fleetdm.com/guides/windows-mdm-setup#connect-fleet-to-microsoft-graph). This also ships in a minor version under Fleet's [security exception](https://fleetdm.com/docs/deploying/upgrading-fleet#compatibility).
- **Breaking change:** If you use Microsoft Entra conditional access for Windows hosts, update fleetd to 1.66.0 or later on those hosts. Until you do, Fleet doesn't report their compliance to Entra.
- **Breaking change:** If you have a label named "tvOS", Fleet renames it to "tvOS 2" during the upgrade, because "tvOS" is now a built-in label. If you use GitOps, update the name in your YAML, or your next run fails. This ships in a minor version under Fleet's [exception for new reserved names](https://fleetdm.com/docs/deploying/upgrading-fleet#compatibility).
- If you list apps under `app_store_apps` in GitOps without a `platform`, Fleet now also adds the tvOS version when the app supports it, unless `self_service` is on. To keep an app off Apple TVs, list it once for each `platform` you want.

### TODO

- TODO

### Bug fixes and improvements

- TODO

## Ready to upgrade?

Visit our [Upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs to update to Fleet 5.1.0.

<meta name="category" value="releases">
<meta name="authorFullName" value="Luke Heath">
<meta name="authorGitHubUsername" value="lukeheath">
<meta name="publishedOn" value="2027-01-04">
<meta name="articleTitle" value="Fleet 5.1.0 | Windows zero-touch without Autopilot, Microsoft Store apps, Apple TV management, and more...">
<meta name="articleImageUrl" value="../website/assets/images/articles/fleet-5.1.0-1600x900@2x.png">
