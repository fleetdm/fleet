# Fleet 5.1.0 | Microsoft Store apps on Windows, Apple TV enrollment, zero-touch-only Android enrollment, and more...

<!--
<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/TODO" allowfullscreen></iframe>
</div>
-->

Fleet 5.1.0 is now available. See the complete [changelog](https://github.com/fleetdm/fleet/releases/tag/fleet-v5.1.0) or read on for highlights. For upgrade instructions, visit the [upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs.

Fleet 5.1.0 includes a breaking change. Please review [Changes that may require action](#changes-that-may-require-action) before you upgrade.

## Highlights

- [Install Microsoft Store apps on Windows](#install-microsoft-store-apps-on-windows)
- [Enroll Apple TVs](#enroll-apple-tvs)
- [Allow only zero-touch enrollment for Android](#allow-only-zero-touch-enrollment-for-android)
- [Public IP and location for iOS, iPadOS, and tvOS hosts](#public-ip-and-location-for-ios-ipados-and-tvos-hosts)
- [Per-app VPN for iOS and iPadOS apps](#per-app-vpn-for-ios-and-ipados-apps)

### Install Microsoft Store apps on Windows

IT admins can now deploy Microsoft Store apps to Windows hosts. This covers apps that aren't available as Fleet-maintained apps or custom packages. Fleet supports modern (MSIX) apps. Apps that use their own installer, such as an MSI or EXE, still need to be added as a Fleet-maintained app or custom package.

Copy the app's ID from the end of its Microsoft Store URL. In Fleet, go to **Software**, select a fleet, then select **Add software > App store** and choose Windows. You can also turn on **Self-service** to show the app on **My device**, and target specific hosts with labels. In GitOps, add the app under `app_store_apps` with `platform: windows`. This is a Fleet Premium feature.

Learn how in the [App Store apps guide](https://fleetdm.com/guides/install-app-store-apps).

GitHub issue: [#43493](https://github.com/fleetdm/fleet/issues/43493)

### Enroll Apple TVs

IT admins can now enroll Apple TVs to Fleet. Apple TVs assigned to Fleet in Apple Business enroll automatically and appear as `tvos` hosts. From there, you can deploy configuration profiles, enforce OS updates, and install App Store (VPP) apps.

Each Apple Business token has a tvOS default fleet, and there's a new built-in **tvOS** label. Fleet refetches vitals and installed apps over MDM every hour, or when you select **Refetch**. Apple TVs enroll without end user authentication, even in fleets that require it, because tvOS can't complete it during Setup Assistant. In GitOps, use `controls.tvos_updates` for OS updates and `org_settings.mdm.apple_business[].tvos_fleet` for the default fleet. This is a Fleet Premium feature.

Before you upgrade, check the compatibility notes in [Changes that may require action](#changes-that-may-require-action). Learn more in the [Enroll hosts guide](https://fleetdm.com/guides/enroll-hosts).

GitHub issue: [#38791](https://github.com/fleetdm/fleet/issues/38791)

### Allow only zero-touch enrollment for Android

IT admins can now make sure only company-owned Android devices enroll. When the new setting is on, Fleet blocks fully managed enrollment with the QR code and work profile enrollment. Only devices that enroll through Android zero-touch can enroll.

Turn it on in the Fleet UI (TODO: confirm the UI path), or set `controls.only_allow_android_zero_touch_enrollment` to `true` in GitOps. The API setting is `mdm.only_allow_android_zero_touch_enrollment` in `PATCH /api/v1/fleet/config`. When it's on, Fleet adds activities when the setting is enabled or disabled.

Learn more in the [Android zero-touch enrollment guide](https://fleetdm.com/guides/android-zero-touch-enrollment).

GitHub issue: [#56446](https://github.com/fleetdm/fleet/issues/56446)

### Public IP and location for iOS, iPadOS, and tvOS hosts

IT admins who manage iPhones, iPads, and Apple TVs across several offices can now see where each host is connecting from. Fleet shows the public IP address and location on the **Host details** page and returns `public_ip` and `geolocation` from `GET /api/v1/fleet/hosts` and `GET /api/v1/fleet/hosts/:id`.

**Location** now links to Google Maps for every platform. If an iOS or iPadOS host reports an exact location (for example, in Lost Mode), the link opens that pin. Otherwise, it searches for the city and state or region shown. The `geolocation` object also has new `source` and `region_iso` fields. Android support is coming in a later release.

Learn more in the REST API docs (TODO: confirm the link).

GitHub issue: [#58204](https://github.com/fleetdm/fleet/issues/58204)

### Per-app VPN for iOS and iPadOS apps

IT admins can now set up per-app VPN for iOS and iPadOS App Store (VPP) and `.ipa` apps. In the app's install command, set `VPNUUID` under `Attributes` to point to the VPN configuration profile that holds the per-app VPN settings.

You can also set `ManagementFlags` to `0` in the install command. The app then stays on the device after unenrollment, so end users keep their personal data.

Learn more in the [App Store apps guide](https://fleetdm.com/guides/install-app-store-apps) (TODO: confirm the section link).

GitHub issue: [#53444](https://github.com/fleetdm/fleet/issues/53444)

## Changes

### Changes that may require action

- Fleet now fails to start without a [server private key](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-private-key) (`server_private_key` or `server_private_key_arn`), so it can always encrypt sensitive data in its database. If you don't have one, generate one with `openssl rand -base64 32` and add it before you upgrade. If you do, keep using it. This breaking change ships in a minor version under Fleet's [security exception](https://fleetdm.com/docs/deploying/upgrading-fleet#compatibility) to semantic versioning.
- If an iOS, iPadOS, or tvOS app's configuration has `Command` as its only root key, Fleet now reads it as [install options](https://fleetdm.com/guides/install-app-store-apps#apple-vpp3). If you saved a configuration like this before 5.1 for an app that uses its own `Command` key, the app installs without its configuration, usually with no error. To fix it, put the whole old configuration, including its `Command` key, under `Command` > `Configuration` and save it again.
- TODO

### TODO

- TODO

### Bug fixes and improvements

- TODO

## Ready to upgrade?

Visit our [Upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs to update to Fleet 5.1.0.

<meta name="category" value="releases">
<meta name="authorFullName" value="Luke Heath">
<meta name="authorGitHubUsername" value="lukeheath">
<meta name="publishedOn" value="2026-12-28">
<meta name="articleTitle" value="Fleet 5.1.0 | Microsoft Store apps on Windows, Apple TV enrollment, zero-touch-only Android enrollment, and more...">
<meta name="articleImageUrl" value="../website/assets/images/articles/fleet-5.1.0-1600x900@2x.png">
