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
| [App Store apps](https://fleetdm.com/guides/install-app-store-apps) and [`.ipa` apps](https://fleetdm.com/guides/deploy-software-packages) | Reports |
| [Setup experience software](https://fleetdm.com/guides/setup-experience#install-software) (App Store apps and `.ipa` apps) | Policies |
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

## Configure Apple TVs

Add configuration profiles and declarations to the Apple TV fleet the same way you would for iPhones and iPads. Learn how in the [custom OS settings guide](https://fleetdm.com/guides/custom-os-settings).

> **Note:** Apple TVs only support device-scoped profiles. A profile with a payload that tvOS doesn't support fails on the device.

## Install apps

To install App Store apps on Apple TVs, add the tvOS version of the app to the fleet. Learn how in the [App Store apps guide](https://fleetdm.com/guides/install-app-store-apps).

> In GitOps, an app under [`app_store_apps`](https://fleetdm.com/docs/configuration/yaml-files#app-store-apps) without a `platform` is added for every platform the app supports, including tvOS. The tvOS version isn't added if `self_service` is `true`. To keep an app off Apple TVs, list it once for each `platform` you want.

To install an `.ipa` app built for tvOS, add it as a custom package. Learn how in the [deploy software guide](https://fleetdm.com/guides/deploy-software-packages).

To install apps while an Apple TV goes through Setup Assistant, go to **Controls > Setup experience > 4. Install software**, select the **tvOS** tab, and add them. Learn more in the [setup experience guide](https://fleetdm.com/guides/setup-experience#install-software).

> **Note:** Self-service isn't available on Apple TVs. Install apps during setup, or from the Apple TV's **Host details** page.

## Troubleshoot

> **Warning:** If an Apple TV was assigned to Fleet before you upgraded to Fleet 5.1, transfer it to a fleet that doesn't require IdP authentication before it re-enrolls. Otherwise its enrollment is rejected, and reassigning it doesn't fix it. Learn more about [rejected automatic enrollments](https://fleetdm.com/guides/setup-experience#rejected-automatic-enrollments).

**Profile that uses IdP variables fails**

No end user is linked to the Apple TV. Link an IdP user to the host in the UI by going to **Host details > User card > Add user**. Alternatively, you can use the [Update human-device mapping](https://fleetdm.com/docs/rest-api/rest-api#update-human-device-mapping) API endpoint, or remove the IdP variables from the profile.

<meta name="articleTitle" value="Manage Apple TVs with Fleet">
<meta name="authorFullName" value="Mel Pike">
<meta name="authorGitHubUsername" value="melpike">
<meta name="publishedOn" value="2026-11-30">
<meta name="category" value="guides">
<meta name="description" value="Enroll Apple TVs through Apple Business, then manage their settings, apps, and OS updates with Fleet.">
