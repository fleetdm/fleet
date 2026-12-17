# Detect jailbroken iPhones and iPads with Fleet

Apple doesn't report whether an iPhone or iPad is jailbroken, and no MDM command asks for it. Jailbreak status is a conclusion you reach from signals: the OS version, the hardware, the apps on the device, or the verdict of a security app running on it. This guide shows you how to collect each signal with features Fleet has today. You'll then group suspect devices under one label and respond. A built-in jailbreak status in Fleet is [coming soon](https://github.com/fleetdm/fleet/issues/62046).

## Prerequisites

Check these before you start:

- Fleet with Apple MDM turned on and iPhones or iPads enrolled. See [Apple MDM setup](https://fleetdm.com/guides/apple-mdm-setup).
- Fleet Premium, for OS update enforcement and label scoping.
- A global admin or maintainer role, and a [Fleet API token](https://fleetdm.com/docs/rest-api/rest-api#authentication) if you'll set values with the API.
- For step 4: Volume Purchasing (VPP) connected in Fleet so you can deploy a security app. See [install App Store apps](https://fleetdm.com/guides/install-app-store-apps).

> **Note:** Several signals below need company-owned iPhones and iPads enrolled through Automated Device Enrollment (ADE). On personal (BYOD) hosts, Apple limits what MDM can see: Fleet reports only the apps it installed, and you can't lock the device remotely.

## Step 1: Keep devices off jailbreakable iOS versions

Most public jailbreaks only work on older iOS and iPadOS versions. Requiring a recent version closes that window for most of your devices, so start here.

1. Go to **Controls > OS updates**.
2. Select the **iOS** tab, enter a **Minimum version** and a **Deadline**, and click **Save**.
3. Repeat for the **iPadOS** tab.

After the deadline, end users can't use their iPhone or iPad until the update is installed. To set this with GitOps, use [`ios_updates`](https://fleetdm.com/docs/configuration/yaml-files#ios-updates) and [`ipados_updates`](https://fleetdm.com/docs/configuration/yaml-files#ipados-updates). Learn more in [enforce OS updates](https://fleetdm.com/guides/enforce-os-updates).

To find devices that are still behind, go to **Software > OS**, select an older iOS or iPadOS version, and click its host count.

> **Note:** Jailbreak tools change often, so this guide doesn't list which versions they support. Check the tool's own project page for a specific device and build before you decide a version is safe.

## Step 2: Find hardware that updates can't protect

iPhones and iPads with an A11 chip or older have a flaw in the boot ROM, called checkm8, that Apple can't fix with a software update. Tools like [palera1n](https://github.com/palera1n/palera1n) use it to jailbreak these devices on any iOS or iPadOS version they support. Plan to retire them.

Fleet shows each device's model identifier, like `iPhone10,3`, as its **Hardware model**. Checkm8 affects iPhones with an identifier of `iPhone10,x` or lower (iPhone X and older) and iPads with an identifier of `iPad7,x` or lower.

1. Go to **Hosts** and filter by the built-in **iOS** or **iPadOS** label.
2. Click **Edit columns**, turn on **Hardware model**, and sort by it.

To list them with the API, run:

```sh
curl -s -H "Authorization: Bearer <your-api-token>" \
  "https://<your-fleet-url>/api/v1/fleet/hosts?per_page=10000" |
  jq -r '.hosts[]
    | select(.hardware_model | test("^iPhone([1-9]|10),|^iPad[1-7],"))
    | [.id, .display_name, .hardware_model, .os_version] | @tsv'
```

If you have more than 10,000 hosts, use the `page` parameter to get the rest.

## Step 3: Look for jailbreak apps in software inventory

Jailbreaks usually install a package manager or a file browser that the App Store doesn't allow. On company-owned hosts, Fleet asks for every installed app, so these can show up in software inventory.

1. Go to **Software**.
2. Search for a jailbreak app name, such as `Sileo`, `Zebra`, `Cydia`, `Filza`, `TrollStore`, or `Dopamine`.
3. Click a result, then click its host count to see which hosts have it.

> **Warning:** Apple doesn't document whether MDM reports apps installed outside the App Store. A jailbreak can register its apps as system apps, which might keep them out of this list. Treat a match as strong evidence, but don't treat an empty result as proof that a device is clean.

## Step 4: Deploy an app that checks for jailbreaks

The most reliable jailbreak check runs on the device itself. Identity providers and mobile threat defense (MTD) apps run these checks and act on the result. Fleet deploys and configures the app for you.

- **Okta Verify:** Okta's iOS device assurance policies include a jailbreak check that denies access from jailbroken devices. Deploy Okta Verify with Fleet and mark your devices as managed with [Okta management attestation](https://fleetdm.com/guides/configure-okta-management-attestation-for-mobile-devices). Then [add a device assurance policy](https://help.okta.com/oie/en-us/content/topics/identity-engine/devices/device-assurance-add.htm) for iOS with the jailbreak check selected.
- **MTD apps:** Products like Microsoft Defender for Endpoint, Lookout, Zimperium, and CrowdStrike Falcon for Mobile check for jailbreaks. Deploy the app as an [App Store app](https://fleetdm.com/guides/install-app-store-apps) and set its managed app configuration with the keys your vendor documents.

To learn more about what these products check, see [mobile threat defense: what it detects and how it works](https://fleetdm.com/articles/what-is-mobile-threat-defense).

## Step 5: Group suspect devices under one label

Bring the signals together in Fleet so you can see suspect devices in one place and act on them. A [custom host vital](https://fleetdm.com/guides/custom-host-vitals) holds the verdict, and a Host vitals label groups every host that matches.

### Create the custom host vital

1. Go to **Controls > Variables > Custom host vitals** and click **Add vital**.
2. Name it `Jailbroken` and click **Save**.
3. Note the vital's ID from the **Variable** column. For example, `$FLEET_HOST_VITAL_21` has an ID of `21`.

### Create the label

1. Select your avatar in the top navigation, then select **Labels**.
2. Click **Add label** and select **Host vitals**.
3. Choose `Jailbroken` as the criteria and enter `Suspected` as the value.
4. Name the label `Jailbreak suspected` and click **Save**.

To create these with GitOps, see [`custom_host_vitals`](https://fleetdm.com/docs/configuration/yaml-files#custom-host-vitals) and [labels](https://fleetdm.com/docs/configuration/yaml-files#labels).

### Set the value on suspect hosts

When a signal from steps 2-4 flags a host, set its `Jailbroken` value to `Suspected`. To do it by hand, go to the host's **Details > Vitals**, click the pencil icon next to **Jailbroken**, and enter the value.

To set it from a script or from your MTD vendor's alerts, use the API:

```sh
curl -X PUT "https://<your-fleet-url>/api/v1/fleet/hosts/<host_id>/custom_host_vitals/<vital_id>" \
  -H "Authorization: Bearer <your-api-token>" \
  -H "Content-Type: application/json" \
  -d '{"value": "Suspected"}'
```

Set the value to `No` after you investigate a host and rule out a jailbreak. The host leaves the label because it no longer matches.

To give every host a value, set `No` on iPhones and iPads with no jailbreak signals and `N/A` on all other hosts. A script that runs on a schedule can do this with the same API call.

## Step 6: Respond to a suspected jailbreak

With the label in place, you can limit what a suspect device can reach automatically, then investigate.

- **Remove access automatically:** Scope the configuration profiles that grant access, like Wi-Fi, VPN, and certificates, with **Exclude any** set to `Jailbreak suspected`. Fleet removes those profiles from hosts that join the label. Learn more in [custom OS settings](https://fleetdm.com/guides/custom-os-settings).
- **Lock the device:** On the host's details page, select **Actions > Lock**. Locking works on company-owned iPhones and iPads only.
- **Wipe the device:** Select **Actions > Wipe** to erase the device.

Learn more in [lock and wipe hosts](https://fleetdm.com/guides/lock-wipe-hosts).

## Further reading

- [Enforce OS updates](https://fleetdm.com/guides/enforce-os-updates)
- [Custom host vitals](https://fleetdm.com/guides/custom-host-vitals)
- [Managing labels in Fleet](https://fleetdm.com/guides/managing-labels-in-fleet)
- [Software inventory reference](https://fleetdm.com/guides/software-inventory-reference)

<meta name="articleTitle" value="Detect jailbroken iPhones and iPads with Fleet">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-17">
<meta name="category" value="guides">
<meta name="description" value="Use OS version, hardware model, app inventory, and on-device checks to find jailbroken iPhones and iPads with Fleet.">
