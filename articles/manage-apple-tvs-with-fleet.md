# Manage Apple TVs with Fleet

Fleet manages Apple TVs (tvOS) the same way it manages iPhones and iPads: over MDM, through Apple Business. This guide covers what Fleet supports on Apple TVs, how to set up a fleet for them, and what to do when an Apple TV gets stuck during enrollment.

## Requirements

- Fleet Premium.
- [Apple MDM turned on](https://fleetdm.com/guides/apple-mdm-setup#turn-on-apple-mdm) and Fleet [connected to Apple Business](https://fleetdm.com/guides/apple-mdm-setup#apple-business-ab).
- Apple TVs in Apple Business.
- tvOS 17 or later.
- To [enforce OS updates](https://fleetdm.com/guides/enforce-os-updates): tvOS 18.4 or later.
- To use [hardware attestation](https://fleetdm.com/guides/what-is-device-attestation): Apple TV 4K (2nd generation) or later.
- To install App Store apps: Fleet [connected to Apple's Volume Purchasing Program (VPP)](https://fleetdm.com/guides/apple-mdm-setup#volume-purchasing-program-vpp).

## What Fleet supports on Apple TVs

| Supported | Not supported |
|:---|:---|
| Automatic enrollment through Apple Business | Manual enrollment |
| [Configuration profiles and declarations](https://fleetdm.com/guides/custom-os-settings) | Lock and Lost Mode |
| [OS updates](https://fleetdm.com/guides/enforce-os-updates) | Self-service software |
| [App Store apps](https://fleetdm.com/guides/install-app-store-apps) | Reports |
| [Setup experience software](https://fleetdm.com/guides/setup-experience#install-software) (App Store apps) | Policies |
| [Wipe](https://fleetdm.com/guides/lock-wipe-hosts) | Scripts |
| Turn off MDM | |
| [Host name templates](https://fleetdm.com/guides/rename-hosts-with-a-naming-template) | |

Fleet collects the apps installed on an Apple TV over MDM. They appear in the host's software inventory with the `tvos_apps` source.

## Create a fleet for Apple TVs

Apple TVs enroll without end user authentication, including in fleets that require it. tvOS can't complete end user authentication during Setup Assistant.

An Apple TV in a fleet with **Require IdP authentication** turned on still enrolls, and it gets every profile and app scoped to that fleet. Put Apple TVs in their own fleet so that profiles meant for authenticated end users aren't delivered to them.

1. [Create a fleet](https://fleetdm.com/guides/fleets) for your Apple TVs, for example "Apple TVs".
2. Go to **Settings > Integrations > MDM** and select **Edit** under **Apple Business (AB)**.
3. Select the **Actions** dropdown for your AB token, then select **Edit fleets**.
4. Set the **tvOS** default fleet to the fleet you created, then select **Save**. Repeat for each AB token that has Apple TVs. Learn more about [default fleets](https://fleetdm.com/guides/apple-mdm-setup#set-a-default-fleet-for-hosts-that-automatically-enroll).
5. In Apple Business, assign your Apple TVs to the Fleet MDM server.

Apple TVs appear in Fleet as **Pending** until they enroll. They enroll the next time they go through Setup Assistant.

> **Note:** No end user is linked to an Apple TV at enrollment. Profiles that use [end user IdP variables](https://fleetdm.com/guides/fleet-variables), like `$FLEET_VAR_HOST_END_USER_IDP_USERNAME`, fail on an Apple TV unless an admin links an IdP user to the host with the [Update human-device mapping](https://fleetdm.com/docs/rest-api/rest-api#update-human-device-mapping) API endpoint.

## Configure Apple TVs

Add configuration profiles and declarations to the Apple TV fleet the same way you would for iPhones and iPads. Learn how in the [custom OS settings guide](https://fleetdm.com/guides/custom-os-settings).

> **Note:** Apple TVs only support device-scoped profiles. A profile with a payload that tvOS doesn't support fails on the device.

## Install apps

To install App Store apps on Apple TVs, add the tvOS version of the app to the fleet. Learn how in the [App Store apps guide](https://fleetdm.com/guides/install-app-store-apps).

To install apps while an Apple TV goes through Setup Assistant, go to **Controls > Setup experience > 4. Install software**, select the **tvOS** tab, and add them. Learn more in the [setup experience guide](https://fleetdm.com/guides/setup-experience#install-software).

> **Note:** Self-service isn't available on Apple TVs. Install apps during setup, or from the Apple TV's **Host details** page.

## Troubleshoot

**Apple TV is stuck during enrollment**

Apple TV 4K models have no USB port, so they can't be restored from a computer. To start enrollment again:

1. In Apple Business, unassign the Apple TV from the Fleet MDM server.
2. Assign the Apple TV to the Fleet MDM server again.
3. Restart the Apple TV.

> **Warning:** If an Apple TV was assigned to Fleet before you upgraded to Fleet 5.1, transfer it to a fleet that doesn't require IdP authentication before it re-enrolls. Otherwise its enrollment is rejected, and reassigning it doesn't fix it. Learn more about [rejected automatic enrollments](https://fleetdm.com/guides/setup-experience#rejected-automatic-enrollments).

**Profile that uses IdP variables fails**

No end user is linked to the Apple TV. Link an IdP user to the host with the [Update human-device mapping](https://fleetdm.com/docs/rest-api/rest-api#update-human-device-mapping) API endpoint, or remove the IdP variables from the profile.

<meta name="articleTitle" value="Manage Apple TVs with Fleet">
<meta name="authorFullName" value="Mel Pike">
<meta name="authorGitHubUsername" value="melpike">
<meta name="publishedOn" value="[YYYY-MM-DD]">
<meta name="category" value="guides">
<meta name="description" value="Enroll Apple TVs through Apple Business, then manage their settings, apps, and OS updates with Fleet.">
