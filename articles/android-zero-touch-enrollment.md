# Android zero-touch enrollment

_Available in Fleet Premium_

Connect Fleet to the Android zero-touch portal so that company-owned Android devices automatically enroll on first boot.

> Zero-touch enrollment requires devices purchased from an [authorized zero-touch reseller](https://androidenterprisepartners.withgoogle.com/devices/) and claimed to your organization's [zero-touch customer account](https://enterprise.google.com/android/zero-touch/customers). You also need [Android MDM turned on](https://fleetdm.com/guides/android-mdm-setup) in Fleet.

## Step 1: Copy the name and DPC extras

1. In Fleet, head to **Settings > Integrations > Mobile device management (MDM)**.
2. Under **Android zero-touch**, select **Setup**.
3. Pick the fleet that hosts will enroll to. The default is **Unassigned**.
4. Copy the **Name** and the **DPC extras** JSON.

> **Upgrading to Fleet 4.96.0 or later:** Copy the new DPC extras for each fleet into its configuration in the zero-touch portal. Configurations created before 4.96.0 still enroll hosts, but the end user isn't asked for a passcode during setup.

## Step 2: Create a configuration

1. Sign in to the [Android zero-touch portal](https://enterprise.google.com/android/zero-touch/customers).
2. Select **Configurations**, then select **+ Add Configuration**.
3. Paste the name you copied from Fleet into **Configuration name**.
4. For **EMM DPC**, select **Android Device Policy**.
5. Paste the DPC extras JSON into the **DPC extras** field.
6. Fill in your **Company name**, **Support email address**, and **Support phone number**.
7. Select **Add**.

## Step 3: Apply the configuration to devices

Devices claimed by your reseller appear under **Devices** in the zero-touch portal. Each device shows its current **Configuration** (or "None" if unassigned).

To apply your configuration to a device, select **Edit** next to the device and choose the configuration you created above.

To automatically apply the configuration to new devices your organization purchases in the future, set it as the default configuration.

### Enroll hosts to multiple fleets

Each configuration enrolls hosts to one fleet. To enroll hosts to more than one fleet:

1. Repeat [Step 1](#step-1-copy-the-name-and-dpc-extras) and [Step 2](#step-2-create-a-configuration) for each fleet, picking a different fleet each time.
2. Apply each device's configuration based on the fleet it should enroll to.

The device's configuration in the zero-touch portal at first boot determines its fleet. Only one configuration can be the default for new devices.

## Step 4: Register devices

Usually, your reseller registers devices in the zero-touch portal.

To register devices you already own:
1. If you haven't already, in the [zero-touch portal](https://enterprise.google.com/android/zero-touch/customers), add **OEM Test Reseller** as a reseller in the **Resellers** tab by navigating to **Other resellers**, finding **OEM Test Reseller**, then hitting **Enroll**.
2. Submit [Google's device registration form](https://docs.google.com/forms/d/1zQGYyNcK1B5Q2FGF3b95Oqvs9dSAIW-lmQc_nCcc7Y8/viewform?edit_requested=true) with the device's IMEI or serial number and **OEM Test Reseller** as the Reseller. From there, apply your configuration as described above.

## Step 5: Verify

After a device is factory reset or unboxed and connected to a network: The device enrolls to Fleet and appears on the **Hosts** page in the fleet you picked in Step 1.

> Zero-touch enrollment doesn't support [end-user authentication (EUA)](https://fleetdm.com/guides/setup-experience#end-user-authentication). There's no browser-based identity provider (IdP) sign-in during zero-touch provisioning, so IdP variables in certificates won't work on these hosts.

## Allow only Android zero-touch enrollments

To allow only devices provisioned with your zero-touch configuration to enroll, turn on **Allow only Android zero-touch enrollments** in **Settings > Organization settings > Advanced options**. This setting applies to all fleets.

If you use GitOps, set `only_allow_android_zero_touch_enrollment: true` under [`controls`](https://fleetdm.com/docs/configuration/yaml-files#controls) in `default.yml`. You can't set it in a specific fleet's YAML file.

When it's on:

- Only devices provisioned with your zero-touch configuration can enroll. The configuration uses the DPC extras from [Step 1](#step-1-copy-the-name-and-dpc-extras). Anyone with them can enroll a device to Fleet, so keep them private.
- Hosts that are already enrolled stay enrolled.
- The enrollment page doesn't show a QR code for company-owned devices or a link to add a work profile on personal devices.

If someone wipes a company-owned device that isn't registered in the zero-touch portal, they can't re-enroll it with a QR code. To enroll it, [register the device in the zero-touch portal](#step-4-register-devices) or turn the setting off.

## Troubleshoot

**Device does not enter zero-touch setup**

Check the [zero-touch portal](https://enterprise.google.com/android/zero-touch/customers) to confirm the device appears under **Devices** with a configuration assigned. The device may not be claimed to your zero-touch customer account.

If your reseller entered the device's info incorrectly, Google won't recognize the device and it won't boot into zero-touch enrollment. Ask your reseller to correct the device record.

**Device enters setup but fails to enroll**

Confirm that Android MDM is turned on in Fleet (**Settings > Integrations > MDM**). If Android MDM was turned off and back on, the DPC extras have changed. Copy the new JSON from Fleet and update the configuration in the zero-touch portal.

**End user isn't asked for a passcode, or sees "Blocked by work policy" during setup**

The configuration in the zero-touch portal was likely created before Fleet 4.96.0 and uses old DPC extras. The end user isn't asked for a passcode during setup. If the fleet's passcode profile uses `blockAfterDays: 0`, the end user sees "Blocked by work policy" at the legal terms screen. Copy the DPC extras from **Settings > Integrations > Mobile device management (MDM) > Android zero-touch** and update each configuration in the zero-touch portal.

**Host enrolls to Unassigned instead of the fleet you picked**

If the fleet was deleted after you created the configuration, hosts using that configuration enroll to **Unassigned**. Pick an existing fleet in Fleet, then update the configuration's name and DPC extras in the zero-touch portal.

**Device skips zero-touch and boots normally**

If the device has no network connection during setup, zero-touch is skipped. The device will factory reset itself after it connects to the internet. Ensure the device has Wi-Fi or cellular during initial setup.

## Further reading

- [Android MDM setup](https://fleetdm.com/guides/android-mdm-setup)
- [Enroll hosts](https://fleetdm.com/guides/enroll-hosts)
- [Google's zero-touch enrollment overview](https://support.google.com/work/android/answer/7514005)

<meta name="articleTitle" value="Android zero-touch enrollment">
<meta name="authorFullName" value="Konstantin Sykulev">
<meta name="authorGitHubUsername" value="ksykulev">
<meta name="publishedOn" value="2026-09-28">
<meta name="category" value="guides">
<meta name="description" value="Set up Android zero-touch enrollment so company-owned devices automatically enroll to Fleet on first boot.">
