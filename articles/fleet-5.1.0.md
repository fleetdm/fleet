# Fleet 5.1.0 | Windows zero-touch without Autopilot, Microsoft Store apps, Apple TV management, and more...

<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/SrIC7N7Fxsw" allowfullscreen></iframe>
</div>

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

<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/pir9jn_gBxQ" allowfullscreen></iframe>
</div>

_Available in Fleet Premium_

IT admins can now ship a new Windows computer straight to an end user, without Windows Autopilot or Microsoft Entra ID. The end user turns it on, connects to Wi-Fi, and signs in with your identity provider (IdP), such as Okta or Google Workspace. Fleet installs their software before they reach the desktop.

Learn how in the [Windows zero-touch guide](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot).

Coming soon:

- Windows password that matches the end user's IdP password ([#57799](https://github.com/fleetdm/fleet/issues/57799)) and stays in sync ([#61582](https://github.com/fleetdm/fleet/issues/61582))
- Current setup step on the host's page, and a way to release a stuck computer ([#61484](https://github.com/fleetdm/fleet/issues/61484))
- Zero-touch logs ([#59615](https://github.com/fleetdm/fleet/issues/59615)) and activities ([#61569](https://github.com/fleetdm/fleet/issues/61569))
- Multiple end users on one computer ([#62483](https://github.com/fleetdm/fleet/issues/62483))

GitHub issue: [#57796](https://github.com/fleetdm/fleet/issues/57796)

### Install Microsoft Store apps on Windows

_Available in Fleet Premium_

IT admins can now deploy Microsoft Store apps to Windows hosts. Learn how in the [App Store apps guide](https://fleetdm.com/guides/install-app-store-apps).

GitHub issue: [#43493](https://github.com/fleetdm/fleet/issues/43493)

### A better Windows lock

_Available in Fleet Premium_

IT admins can now lock a Windows host without stranding remote end users after the unlock. Before, Fleet's lock turned off cached logins, so remote end users with an Active Directory account couldn't sign in until their computer reached a domain controller.

Now, the lock blocks all sign-ins with Windows' "deny log on" policies and restarts the host. Unlock puts the previous settings back, and end users can sign in right away.

Learn more in [How Fleet 5.1.0 changes Windows lock](https://fleetdm.com/articles/how-fleet-locks-windows-hosts-now).

GitHub issue: [#52076](https://github.com/fleetdm/fleet/issues/52076)

### Allow only zero-touch enrollment for Android

_Available in Fleet Premium_

IT admins can now make sure only company-owned Android devices enroll. When the new setting is on, Fleet blocks fully managed enrollment with the QR code and work profile enrollment. Only devices that enroll through Android zero-touch can enroll.

Learn more in the [Android zero-touch enrollment guide](https://fleetdm.com/guides/android-zero-touch-enrollment#allow-only-android-zero-touch-enrollments).

GitHub issue: [#56446](https://github.com/fleetdm/fleet/issues/56446)

### Manage Apple TVs

_Available in Fleet Premium_

IT admins can now manage Apple TVs in Fleet. You can deploy configuration profiles, enforce OS updates, install App Store (VPP) and `.ipa` apps, and wipe Apple TVs. Apple TVs assigned to Fleet in Apple Business enroll automatically and appear as `tvos` hosts.

Before you upgrade, check the compatibility notes in [Changes that may require action](#changes-that-may-require-action). Learn more in the [Apple TV guide](https://fleetdm.com/guides/manage-apple-tvs-with-fleet).

GitHub issue: [#38791](https://github.com/fleetdm/fleet/issues/38791)

### Public IP and location for mobile hosts and Apple TVs

IT admins who manage devices across several offices can now see the public IP address and location of each iPhone, iPad, Android device, and Apple TV. Location requires a [GeoIP database](https://fleetdm.com/docs/configuration/fleet-server-configuration#geoip).

Learn more in the [REST API docs](https://fleetdm.com/docs/rest-api/rest-api#get-host).

GitHub issues: [#58204](https://github.com/fleetdm/fleet/issues/58204), [#56095](https://github.com/fleetdm/fleet/issues/56095)

### Per-app VPN for iOS and iPadOS apps

_Available in Fleet Premium_

IT admins can now set up per-app VPN for iOS and iPadOS App Store (VPP) and `.ipa` apps. You can also keep an app on company-owned hosts after they unenroll.

Learn more in the [App Store apps guide](https://fleetdm.com/guides/install-app-store-apps#managed-configuration).

GitHub issue: [#53444](https://github.com/fleetdm/fleet/issues/53444)

## Changes

### Changes that may require action

- **Breaking change:** Fleet now fails to start without a [server private key](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-private-key) (`server_private_key` or `server_private_key_arn`), so it can always encrypt sensitive data in its database. If you're a managed-cloud customer, you don't need to do anything. If you self-host Fleet and don't have a key, generate one with `openssl rand -base64 32` and add it before you upgrade. If you already have a key, keep using it. If you run `fleet prepare db` in a separate job, give that job the same key. This ships in a minor version under Fleet's [security exception](https://fleetdm.com/docs/deploying/upgrading-fleet#compatibility) to semantic versioning.
- **Breaking change:** This only affects you if an iOS or iPadOS app's configuration looks like this, with `Command` as the only top-level key and the app's own settings directly under it:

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
