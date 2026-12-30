# Configuration profiles

In Fleet you can use configuration profiles to enforce OS settings like security restrictions, screen lock, Wi-Fi, etc., on your macOS, iOS, iPadOS, Windows, and Android hosts.

## Create configuration profile

Describe the setting you want, and Fleet's AI-native profile builder writes the Apple or Windows profile. Learn how in [Enforce](#enforce). Support for Android is [coming soon](https://github.com/fleetdm/fleet/issues/54801).

By default, the builder uses Fleet's AI. To use your company's approved LLM instead, see [Bring your own (BYO) AI](https://fleetdm.com/guides/byo-ai).

You can also [use your own AI tool](https://fleetdm.com/guides/build-configuration-profiles-with-ai), like Copilot or Claude.

For third-party macOS apps, like Google Chrome or Zoom, use [iMazing Profile Editor](https://imazing.com/profile-editor). Builder support is [coming soon](https://github.com/fleetdm/fleet/issues/57412).

Fleet signs Apple profiles for you. If you have self-signed profiles, run this command to unsign them: `/usr/bin/security cms -D -i  /path/to/profile/profile.mobileconfig | xmllint --format -`

For Android hosts, copy this [Android configuration profile template](https://fleetdm.com/learn-more-about/example-android-profile) and update the profile using the options available in [Android Management API](https://developers.google.com/android/management/reference/rest/v1/enterprises.policies#resource:-policy). To learn how, watch [this video](https://youtu.be/Jk4Zcb2sR1w). To learn more about the different settings availabe for fully managed vs. BYOD Android devices, see [Google's documentation](https://support.google.com/work/android/topic/9621435?hl=en&ref_topic=6151012,6090502,6090491,&sjid=13375704519136380831-NA).

> When you add or edit a configuration profile, Fleet checks that each setting it recognizes has a value of the expected type. For example, a setting Apple or Microsoft documents as a number must be a number. Settings and payload types Fleet doesn't recognize are allowed.
> To skip this check, turn off **Profile validation** in **Organization settings > Advanced options**.

### Apple declaration (DDM) profiles

For Apple hosts, Fleet supports uploading declaration (DDM) profiles as `.json` files. Fleet supports the following types:

#### Configurations (`com.apple.configuration.*`)

Enforce settings like passcode policies, account configurations, and more.

The following configurations are not supported:

- com.apple.configuration.management.status-subscriptions
- com.apple.configuration.watch.enrollment
- com.apple.configuration.package

> `com.apple.configuration.app.managed` is supported. For App Store apps, install the app with Fleet first so the host has a license. For in-house apps (.ipa), host the app and its manifest yourself and set `ManifestURL` in the declaration.

#### Activations (`com.apple.activation.simple`)

For advanced setups, you can provide a custom activation instead of having Fleet automatically create the activation when you upload a configuration profile.

The activation must include `Type`, `Identifier`, and `Payload` key. `Payload` must have a `StandardConfiguration` containing a reference to a **single** configuration profile that already exists in Fleet. Adding a `Predicate` is allowed, however, best practices is to use labels for scoping.

Example:

```json
{
  "Type": "com.apple.activation.simple",
  "Identifier": "myIdentifier",
  "Payload": {
    "StandardConfigurations": [
	  "myConfigurationIdentifier"
	]
  }
}
```

#### Assets (`com.apple.asset.*`)

Deploy credentials, certificates, and other assets referenced by configurations.

Each asset must include a `Type`, `Identifier`, and `Payload` key. 

Example:

```json
{
  "Type": "com.apple.asset.data",
  "Identifier": "com.example.sudo-config-asset",
  "Payload": {
    "Reference": {
      "DataURL": "https://mdm.yourcompany.com/assets/sudo-config.zip",
      "ContentType": "application/zip"
    }
  }
}
```

To upload an asset declaration, use the same workflow (UI, API, or GitOps) as configuration profiles. 

For more complex workflows, such as deploying an in-house app package (`.ipa`), the recommended approach is to host the manifest and package on your own infrastructure and upload the corresponding asset declaration to Fleet. Asset files are raw JSON following Apple's [DDM schema](https://developer.apple.com/documentation/devicemanagement).

### Third-party apps in the AI-native profile builder

When you describe settings for a supported third-party macOS app, the AI-native configuration profile builder generates a `.mobileconfig` with a payload for that app's preference domain. For example, "Set the homepage to https://example.com in Chrome" generates a profile for `com.google.Chrome`.

If your instructions target a third-party app that isn't supported, the builder doesn't generate a profile. Create that profile manually and upload it on the **Add profile** page. Fleet accepts third-party payloads for any app on upload.

Supported apps are based on [ProfileManifests](https://github.com/ProfileManifests/ProfileManifests/tree/master/Manifests/ManagedPreferencesApplications). Fleet updates its copy of these manifests periodically, so settings an app added very recently may not be available yet.

Supported apps:

| App | Preference domain |
|---|---|
| 1Password 8 | `com.1password.1password` |
| AirServer | `com.pratikkumar.airserver-mac` |
| BBEdit | `com.barebones.bbedit` |
| Brave Browser | `com.brave.Browser` |
| ChatGPT / Codex | `com.openai.codex` |
| Citrix Receiver | `com.citrix.receiver.nomas` |
| Claude Desktop | `com.anthropic.claudefordesktop` |
| Cloudflare WARP Client | `com.cloudflare.warp` |
| CrowdStrike Falcon | `com.crowdstrike.falcon` |
| Cursor | `com.todesktop.230313mzl4w4u92` |
| DFU Blaster Pro | `com.twocanoes.dfu-blaster-pro` |
| Dialpad | `com.electron.dialpad` |
| Docker Desktop | `com.docker.config` |
| Firefox | `org.mozilla.firefox` |
| Front | `com.frontapp.Front` |
| Google Chrome | `com.google.Chrome` |
| Google Drive for desktop | `com.google.drivefs.settings` |
| Google Software Updates | `com.google.Keystone` |
| Grammarly | `com.grammarly.ProjectLlama` |
| Granola | `com.granola.app` |
| Handbrake | `fr.handbrake.HandBrake` |
| iMazing Profile Editor | `com.DigiDNA.iMazingProfileEditorMac` |
| Jamf Connect Login (OIDC) | `com.jamf.connect.login-OpenID` |
| Jamf Connect Login (Okta) | `com.jamf.connect.login-Okta` |
| Jamf Connect Shares | `com.jamf.connect.shares` |
| Jamf Connect Sync | `com.jamf.connect.sync` |
| Jamf Connect Verify | `com.jamf.connect.verify` |
| Keeper Security Password Manager | `com.keepersecurity.passwordmanager` |
| macOS LAPS | `edu.psu.macoslaps` |
| Microsoft AutoUpdate | `com.microsoft.autoupdate2` |
| Microsoft AutoUpdate FBA | `com.microsoft.autoupdate.fba` |
| Microsoft Defender for Endpoint | `com.microsoft.wdav` |
| Microsoft Edge | `com.microsoft.Edge` |
| Microsoft Error Reporting | `com.microsoft.errorreporting` |
| Microsoft Excel | `com.microsoft.Excel` |
| Microsoft Office | `com.microsoft.office` |
| Microsoft Office 365 Service | `com.microsoft.Office365ServiceV2` |
| Microsoft OneDrive | `com.microsoft.OneDrive` |
| Microsoft OneDrive Updater | `com.microsoft.OneDriveUpdater` |
| Microsoft OneNote | `com.microsoft.onenote.mac` |
| Microsoft Outlook | `com.microsoft.Outlook` |
| Microsoft PowerPoint | `com.microsoft.Powerpoint` |
| Microsoft Word | `com.microsoft.Word` |
| Missive | `com.missiveapp.osx` |
| Munki | `ManagedInstalls` |
| Notion | `notion.id` |
| Nudge | `com.github.macadmins.Nudge` |
| Okta Verify | `com.okta.mobile` |
| Okta Verify (SSO Extension) | `com.okta.mobile.auth-service-extension` |
| Outset | `io.macadmins.Outset` |
| Parallels Desktop for Mac | `com.parallels.desktop.managedprefs` |
| Platypus | `org.sveinbjorn.Platypus` |
| Santa (North Pole Security) | `com.northpolesec.santa` |
| SAP Privileges | `corp.sap.privileges` |
| SentinelOne | `com.sentinelone.registration-token` |
| Slack | `com.tinyspeck.slackmacgap` |
| Support Companion | `com.github.macadmins.SupportCompanion` |
| Tailscale (MAS) | `io.tailscale.ipn.macos` |
| Tailscale (Standalone) | `io.tailscale.ipn.macsys` |
| The Unarchiver (Standalone) | `com.macpaw.site.theunarchiver` |
| Twingate | `com.twingate.macos` |
| Visual Studio Code | `com.microsoft.VSCode` |
| VLC | `org.videolan.vlc` |
| VPN Tracker | `com.vpntracker.365mac-config` |
| WhatsApp | `net.whatsapp.WhatsApp` |
| Windows App | `com.microsoft.rdc.macos` |
| XCreds | `com.twocanoes.xcreds` |
| Zoom | `us.zoom.config` |
| Zscaler Client Connector | `com.zscaler.installparams` |

## Enforce

You can enforce OS settings using the Fleet UI, Fleet API, or [GitOps](https://fleetdm.com/docs/configuration/yaml-files).

Fleet UI:

1. In the Fleet UI, head to the **Controls > OS settings > Configuration profiles** page.

2. Choose which fleet you want to add a configuration profile to by selecting the desired fleet in the fleets dropdown in the upper left corner. Fleets are available in Fleet Premium.

3. Add a configuration profile or an asset:
  - To add a configuration profile, select **Add profile**.
  - To add an asset, select **Advanced** (next to **Add profile**) and choose your asset in the **Add asset** modal.

4. Create the profile with AI or manually:
  - **With AI (Apple and Windows):** choose the **Platform**, describe the setting you want in **Instructions** (for example, "Require a passcode with at least 8 characters"), and select the arrow to generate the profile. Fleet fills in the name, description, and profile contents. You can edit the name and description while the profile generates. To stop, select the stop button. To change your instructions and generate again, edit them below the profile and select **Retry**.
  - **Manually:** select **Create manually**. Then select **Upload a profile** or paste your profile into the editor. Fleet detects the profile type from its contents. You can enter a **Name** and **Description** (optional). If you leave **Name** empty, Fleet uses the profile's `PayloadDisplayName` (.mobileconfig) or file name (.json and .xml).

  > Write your instructions in English. Other languages aren't supported, and the generated profile might not do what you asked.
  >
  > AI can make mistakes. Review the generated profile before you add it. Fleet checks the profile with the same [profile validation](#create-configuration-profile) it runs on uploads, but it can't confirm the profile does what you asked.

5. Select **Edit targets** to target all hosts or custom labels. Targeting is available in Fleet Premium. You can edit targets while a profile generates.

6. Optional: select **Advanced options** to choose how the profile is delivered. Advanced options are available in Fleet Premium.
  - **Deploy:** choose **Force install** or **End user initiated (manual)**. Only `.mobileconfig` profiles can be end user initiated. Learn more about [self-service profiles](#self-service).
  - **Hide from end user:** install the profile but hide it from the end user's default list of profiles in Fleet Desktop. Learn more about [hidden profiles](#hidden-profiles).

7. Select **Add profile**.

Once the profile is saved, you can edit it. Hover over the profile row and select the **pencil/edit button** to open the **Edit profile** page, where you can edit the following:

  - Name and description.
  - Targets (all hosts or custom). For custom targets, you can edit the labels (include and/or exclude).
  - Configuration profile. Edit the profile in the editor, or select **Upload a profile** to upload a replacement file.
  > The replacement must match the original:
  > - **DDM profiles:** same declaration identifier
  > - **.mobileconfig profiles:** same `PayloadIdentifier`

  Select **Update profile** to save your changes. Changing only the name or description doesn't resend the profile to hosts.

Fleet API: Use the [Create configuration profile endpoint](https://fleetdm.com/docs/rest-api/rest-api#create-configuration-profile) in the Fleet API.

### When the AI view isn't available

**Add profile** opens the manual view instead when:

- **Generative AI** is turned off in **Settings > Organization settings > Advanced options**. Learn more about [what Fleet sends to the LLM](#what-fleet-sends-to-the-llm).
- [GitOps mode](https://fleetdm.com/learn-more-about/ui-gitops-mode) is on.
- Only Android MDM is turned on. AI generation supports Apple and Windows profiles. The **Platform** dropdown lists only the platforms with MDM turned on.

If generation takes longer than 10 seconds, Fleet opens the manual view so you can upload or paste a profile instead. This is common for requests that name a third-party app. Select your browser's back button to return to the AI view.

Some requests are declined, for example a certificate (SCEP) request or Platform SSO setup. Fleet shows the reason. Create these profiles manually.

### What Fleet sends to the LLM

When you generate a profile, your Fleet server sends only your instructions and the platform you chose to fleetdm.com, which uses a large language model (LLM) to write the profile. Fleet doesn't send host data, labels, or your existing profiles, and it doesn't use this data to train models. If you [bring your own AI](https://fleetdm.com/guides/byo-ai), Fleet sends them to your provider instead. For the model provider and full details, see [AI in Fleet](https://fleetdm.com/guides/ai-in-fleet).

To turn off AI profile generation, turn off **Generative AI** in **Settings > Organization settings > Advanced options**. This also turns off [AI-assisted policy descriptions and resolutions](https://fleetdm.com/guides/fleet-ai-assisted-policy-descriptions-and-resolutions). In GitOps, set `server_settings.ai_features_disabled: true`.

### Target hosts with labels

A configuration profile only applies to hosts on the platform it's built for. A macOS, iOS, or iPadOS profile (`.mobileconfig` or `.json`) never installs on Windows or Android hosts, and a Windows profile (`.xml`) never installs on Apple hosts. You don't need a label to keep a profile on the right platform.

On Fleet Premium, you can use labels to scope a profile to a subset of those hosts. There are three targeting modes. Each profile can use one include mode (**Include all** or **Include any**), **Exclude any**, or one include mode combined with **Exclude any**:

- **Include all:** the profile applies to hosts that have all of the selected labels.
- **Include any:** the profile applies to hosts that have any of the selected labels.
- **Exclude any:** the profile applies to hosts that have none of the selected labels.

When you combine an include mode with **Exclude any**, the profile applies to hosts that match the include labels and have none of the exclude labels. A label can't appear in both lists.

If you don't select any labels, the profile applies to all hosts that support its platform.

On Android, passcode profiles (`passwordPolicies` or `passwordRequirements`) are applied during setup, so the end user sets a passcode before they reach the home screen. Passcode profiles scoped with labels are applied after setup instead, because a host doesn't have labels until it enrolls.

Fleet UI: on the **Add profile** or **Edit profile** page, select **Edit targets**, select **Custom**, then select labels on the **Include** tab (choose **Any** or **All**), the **Exclude** tab, or both.

GitOps: on the profile, set `labels_include_all` or `labels_include_any`, and/or `labels_exclude_any`. Each takes a list of label names. See the [YAML reference](https://fleetdm.com/docs/configuration/yaml-files) for the full syntax.

```yaml
controls:
  windows_settings:
    configuration_profiles:
      - paths: ../lib/windows/profiles/*.xml
        labels_include_any:
          - Engineering
          - Design
```

Fleet API: pass the same fields to the [Create configuration profile endpoint](https://fleetdm.com/docs/rest-api/rest-api#create-configuration-profile).

### Removal behavior

When a configuration profile is removed from Fleet or a host changes fleets, Fleet reverses the settings that were applied by the profile:

- **macOS, iOS, iPadOS, and Android:** Removing a configuration profile removes enforcement of the OS setting on the host.

- **Windows:** Fleet sends SyncML `<Delete>` commands to reverse the settings applied by the profile. This is best-effort: most common CSPs (Policy, VPNv2) support `<Delete>` and revert to their defaults, but some CSPs (e.g. Firewall, WDATP) only accept `<Replace>` and return an error for `<Delete>`. Fleet treats these errors as success since the profile is no longer managed. The setting remains on the device at its last configured value but is no longer enforced by Fleet.

If two Windows profiles configure the same setting (LocURI) and one is removed, Fleet preserves the setting on hosts where the other profile still applies. When the remaining profile is label-scoped, Fleet checks per-host whether it applies and only sends `<Delete>` to hosts outside the label scope. In rare cases involving batch operations that simultaneously add new label-scoped profiles and remove or edit existing ones, Fleet may be conservative and skip the `<Delete>` even on hosts where the new profile does not apply. The setting remains enforced on those hosts. To work around this rare case, re-add and then remove the setting in a separate operation.

### Device and user scope

Currently, on macOS and Windows hosts, Fleet supports enforcing OS settings at the device (device scoped) and user (user scoped) levels. The iOS, iPadOS, and Android platforms only support device-scoped configuration profiles.

If a macOS host is automatically enrolled (via [ADE](https://support.apple.com/en-us/102300)), user-scoped profiles are delivered to the user that was created during first time setup. For Macs that enrolled and turned on MDM manually, user-scoped profiles are delivered to the user that turned on MDM on the **Fleet Desktop > My device** page.

On Windows, Fleet delivers each user-scoped profile to one user per host. Fleet doesn't support user-scoped profiles for every user of a host shared by multiple users. Which user receives them depends on how the host enrolled:

- **Hosts enrolled through Microsoft Entra ID** (Windows Autopilot, Entra join, or **Settings > Accounts > Access work or school**): Fleet delivers user-scoped profiles after an Entra user signs in. Windows applies them to the Entra user who is signed in when Fleet delivers them. Entra users who sign in later don't receive profiles that Fleet already delivered. Local (non-Entra) accounts on the host never receive user-scoped profiles.
- **Hosts enrolled by installing fleetd**: Windows ties the MDM enrollment to the local account that was signed in when MDM turned on. Only that account receives user-scoped profiles, and they stay **Pending** while that account isn't signed in. Other accounts on the host, including accounts created later, don't receive them. If an IT admin was signed in when MDM turned on, the IT admin's account receives the user-scoped profiles, not the end user's.

> On hosts enrolled by installing fleetd, deleting the account and profile of the user that MDM was turned on for removes the host from MDM. Windows deletes the enrollment, stops enforcing the settings Fleet applied, and removes the certificates Fleet installed. Fleet still shows MDM as "On" for the host.

How to deliver user-scoped configuration profiles:

#### macOS

For `.mobileconfig` configuration profiles:

Open the configuration profile in a text editor, find or add the `PayloadScope` key, and set the value to `User`. If you use iMazing Profile Editor, select the **General** tab and set **Payload Scope** to **User** instead. Here's an example `.mobileconfig` snippet:

```
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	...
	<key>PayloadScope</key>
	<string>User</string>
</dict>
</plist>
```

For declaration (DDM) profiles add the `"PayloadScope"` key and set it to `"User"`.

Here's an example DDM (`com.apple.configuration.*`) snippet:

```json
{
    "Type": "com.apple.configuration.passcode.settings",
    "PayloadScope": "User",
    "Identifier": "EB13EE2B-5D63-4EBA-810F-5B81D07F5017",
    "ServerToken": "E180CA9A-F089-4FA3-BBDF-94CC159C4AE8",
    "Payload": {
        "RequirePasscode": true,
        "RequireComplexPasscode": true,
        "MinimumLength": 10,
        "MaximumInactivityInMinutes": 1
    }
}
```

#### Windows

1. Head to the [Windows configuration profiles (CSPs) documentation](https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-configuration-service-provider) to verify that all the settings in your Windows profile support the user scope. For example, the [SCEP setting](https://learn.microsoft.com/en-us/windows/client-management/mdm/clientcertificateinstall-csp#devicescep) supports both the device and user scope.

2. To make your Windows configuration profiles user scoped, replace `./Device` with `./User` in all `<LocURI>` elements.

Fleet delivers user-scoped profiles after an end user signs in to the host. Until then, they show **Pending**. Which user receives them depends on how the host enrolled. Learn more in [Device and user scope](#device-and-user-scope). If a profile includes both `./Device` and `./User` settings, Fleet delivers the whole profile after an end user signs in, so put device-scoped settings in a separate profile to deliver them right away.

#### Upgrading from below 4.71.0

Fleet added support for user-scoped macOS configuration profiles in Fleet 4.71.0. If you're upgrading Fleet from a version below 4.71.0, here's how to prepare your already enrolled hosts for macOS user-scoped configuration profiles:

1. If the host automatically enrolled to Fleet (via ADE), you don't need to take action. Fleet added support for the user-scoped configuration profiles on these hosts.

2. To deliver user-scoped profiles to hosts that manually enrolled and turned on MDM, first turn off MDM and ask end user to [turn on MDM](https://fleetdm.com/guides/mdm-migration#migrate-hosts:~:text=If%20the%20host%20is%20not%20assigned%20to%20Fleet%20in%20ABM%20(manual%20enrollment)%2C%20the%20end%20user%20will%20be%20given%20the%20option%20to%20download%20the%20MDM%20enrollment%20profile%20on%20their%20My%20device%20page.) through the **My device** page.

Edit user-scoped configuration profiles that are already installed on hosts:

1. Check for profiles with `PayloadScope` set to `User`. Already deployed profiles with `PayloadScope` set to `User` won’t be re-installed on hosts automatically.

2. To change them to the user-scope, update the `PayloadIdentifier`, re-add the profile to Fleet, and delete the old profile. This will uninstall the device-scope profile and install the profile in the user scope. If you're using [GitOps](https://fleetdm.com/docs/configuration/yaml-files), just update the `PayloadIdentifier` and run GitOps.

In versions older than 4.71.0, Fleet always delivered configuration profiles to the device scope (even when the profile's `PayloadScope` was set to `User`)

If you want to make sure the profile stays device-scoped, update `PayloadScope` to `System` or remove `PayloadScope` entirely. The default scope in Fleet is `System`. 

### Self-service

_Available in Fleet Premium_

By default, configuration profiles are enforced when Fleet automatically installs and removes them on targeted hosts. You can instead make a profile self-service (opt-in), so it appears on the end user's **My device > Controls** tab and is only installed when the user chooses to install it.

Self-service profiles are available for macOS `.mobileconfig` profiles. Support for iOS and iPadOS is [coming soon](https://github.com/fleetdm/fleet/issues/52841). They are not supported for Windows (`.xml`), Android (`.json`), or DDM declaration (`.json`) profiles.

When a profile is self-service:
- Fleet does **not** automatically install it on targeted hosts.
- The end user sees the profile on the **My device > Controls** tab and can install or uninstall it on demand.
- Label scoping still controls which hosts *see* the profile in self-service, but does not force-install it.
- When the user uninstalls a self-service profile, Fleet sends the appropriate removal command (e.g., `RemoveProfile` on Apple platforms).

Fleet UI: 

1. In the Fleet UI, head to the **Controls > OS settings > Configuration profiles** page.

2. Select **Add profile**, select **Create manually**, then upload or paste a `.mobileconfig` configuration profile. AI-generated Apple profiles can be a `.mobileconfig` or a declaration (DDM). Only a `.mobileconfig` can be self-service.

3. Expand **Advanced options** and select **End user initiated (manual)** in the **Deploy** dropdown.

4. Select **Add profile**.

GitOps: 

Set `self_service: true` on the profile:

```yaml
controls:
  apple_settings:
    configuration_profiles:
      - paths: ../lib/macos/profiles/*.mobileconfig
        self_service: true
```

Fleet API:

Pass `"self_service": true` to the Create configuration profile endpoint.

#### Hidden profiles

You can also mark an enforced (`self_service: false`) profile as hidden. Hidden profiles are installed automatically but are hidden from the end user on the **My device > Controls** tab by default. End users can toggle "Show hidden profiles" to view them, but these profiles do not require the end user to take any action.

`self_service` must be `false` to use hidden.

GitOps: set `hidden: true` on the profile. Fleet API: pass `"hidden": true`.

## See status

In the Fleet UI, head to the **Controls > OS settings** tab.

To see the status of a specific setting, hover over the setting's row in the **Configuration profiles** table and select the information (**i**) icon.

When editing a profile via Fleet's GitOps workflow, the profile's status will begin updating to "Pending" within 30 seconds. In larger installations, it may take a few minutes for the status to apply to all hosts.

Editing a profile's labels sets the status to "Pending" for newly targeted hosts.

### Verified

Hosts that applied all OS settings.

For macOS configuration profiles, Fleet verified by running an osquery query. It can take up to 1 hour ([configurable](https://fleetdm.com/docs/configuration/fleet-server-configuration#osquery-detail-update-interval)) for these profiles to move from "Verifying" to "Verified".

macOS declarations (DDM) profiles are verified with a [DDM StatusReport](https://developer.apple.com/documentation/devicemanagement/statusreport).

All Windows profiles are "Verified" after Fleet gets a [200 response](https://learn.microsoft.com/en-us/windows/client-management/oma-dm-protocol-support#syncml-response-status-codes) from the Windows MDM protocol.

iOS and iPadOS hosts are "Verified" after they acknowledge all MDM commands to apply OS settings. Android hosts are "Verified" after Fleet verifies that the settings is applied in the next [status report](https://developers.google.com/android/management/reference/rest/v1/enterprises.devices).

### Verifying

Hosts that acknowledged all MDM commands to apply OS settings. Fleet is verifying. If the profile wasn't delivered, Fleet will redeliver the profile.

### Pending

Hosts that are running MDM commands or will run MDM commands to apply OS settings when they come online.

### Failed

> Apple MDM profiles and Android certificates are automatically attempted up to 4 times (1 initial attempt + 3 retries) before entering the "Failed" state.

Hosts that failed to apply OS settings. For Windows profiles, status codes are listed in [Microsoft's OMA DM docs](https://learn.microsoft.com/en-us/windows/client-management/oma-dm-protocol-support#syncml-response-status-codes).

macOS, iOS, or iPadOS hosts may display OS settings as "Failed" even when MDM is turned off. This can happen if MDM was previously enabled and the enrollment profile was deleted while the host was offline. Because Fleet never received [confirmation](https://developer.apple.com/documentation/devicemanagement/check-out) that the enrollment profile was removed, it continues sending MDM commands and checking their status, which always fails. 

To resolve this issue, turn MDM back on, then select **Actions > Turn off MDM** while the host is online.

### Special Windows behavior

For Windows configuration profiles with the [Win32 and Desktop Bridge app ADMX policies](https://learn.microsoft.com/en-us/windows/client-management/win32-and-centennial-app-policy-configuration), Fleet only verifies that the host returned a success status code in response to the MDM command to install the configuration profile. You can report on the registry keys defined by the ADMX policy. For instance, if an ADMX file defines the following policy:
```
      <policy name="Subteam" class="Machine" displayName="Subteam" key="Software\Policies\employee\Attributes" explainText="Subteam" presentation="String">
         <parentCategory ref="DefaultCategory" />
         <supportedOn ref="SUPPORTED_WIN10" />
         <elements>
            <text id="Subteam" valueName="Subteam" />
         </elements>
      </policy>
```

To verify that the OS setting is applied, run the following report:
```
SELECT data FROM registry WHERE path = 'HKEY_LOCAL_MACHINE\Software\Policies\employee\Attributes\Subteam';
```

> If your Windows profile fails with the following error: "The MDM protocol returned a success but the result couldn’t be verified by osquery", and the profile includes `[!CDATA []]` sections, [escape the XML](https://www.freeformatter.com/xml-escape.html) instead of using CDATA. For example, `[!CDATA[<enabled/>]]>` should be changed to `&lt;enabled/&gt;`.


#### Conflicting settings in multiple profiles

If two Windows profiles set the same setting (`<LocURI>`) to different values, Fleet accepts both and doesn't show a warning. The host ends up with the value from whichever profile it processes last. The order isn't guaranteed, so the result can differ between hosts.

Only the overlapping setting is affected. For example, if one profile sets the camera and microphone settings, and a second profile only sets the camera, the microphone setting from the first profile still applies. Both profiles show as "Verified" because Fleet only checks that the host returned a success status code, not which value is in effect. If you delete one of the profiles, Fleet doesn't remove the shared setting because the other profile still enforces it. The host keeps its current value, which can be the value from the profile you deleted.

To avoid unexpected results, make sure each setting is in only one profile that applies to a host. If you need different values for different hosts, use [labels](#target-hosts-with-labels) to target each profile.


### Special Android behavior

On Android, if some settings from the profile fail (e.g. incompatible device), other settings from the profile will still be applied. Failed settings will be surfaced on **Host > OS settings**.
If multiple profiles include the same setting, Fleet applies them in alphabetical order by name, so the profile whose name sorts last wins. The other profiles show as "Failed", with an error that names the overridden setting. To avoid conflicts, put each setting in only one profile per host. Use [labels](#target-hosts-with-labels) to target different hosts.

The error message will provide the reason from the Android Management API (AMAPI) for why certain settings are not applied. Possible reasons are listed in the [AMAPI docs](https://developers.google.com/android/management/reference/rest/v1/NonComplianceReason).

Note that the "Resend" button is only available for certificates. Fleet pushes certificates via Fleet's Android app. Other configuration profiles don't have the "Resend" button because they are sent via a different mechanism: the host checks in for these profiles periodically similarly to Apple declaration (DDM) profiles, rather than Fleet pushing them. 

To retry a "Failed" profile, delete it and add it again. Fleet sends it to all hosts it's scoped to. In GitOps, remove the profile and run GitOps, then add it back and run GitOps again. Resending Android configuration profiles is [coming soon](https://github.com/fleetdm/fleet/issues/62366).

#### Biometric unlock on personally-owned (BYOD) hosts

Android applies the biometric values of `keyguardDisabledFeatures` to the work profile lock. By default, the end user has one lock for both the work profile and the host ("Use one lock"). There is no separate work profile lock to restrict, so Android restricts the host's lock instead. The profile below turns off fingerprint and face unlock for the whole host, including the end user's personal apps:

```json
{
  "keyguardDisabledFeatures": [
    "FACE",
    "BIOMETRICS"
  ]
}
```

To restrict biometric unlock on the work profile only, require a separate work profile lock in the same profile:

```json
{
  "keyguardDisabledFeatures": [
    "FACE",
    "BIOMETRICS"
  ],
  "passwordPolicies": [
    {
      "passwordScope": "SCOPE_PROFILE",
      "unifiedLockSettings": "REQUIRE_SEPARATE_WORK_LOCK"
    }
  ]
}
```

Android then asks the end user to set a work profile lock. Until they set it, Android reports `passwordPolicies` with a reason of `USER_ACTION`, and Fleet shows the profile as "Failed" on **Host > OS settings**. The profile moves to "Verified" after the end user sets the lock.

`unifiedLockSettings` requires Android 9 or later, and Android rejects the policy unless `passwordScope` is `SCOPE_PROFILE`.

## Broken profiles

If one or more labels included in the profile's scope are deleted, the profile will not apply to new hosts that enroll.

On macOS, iOS, iPadOS, and Windows, a broken profile will not remove the enforcement of the OS settings applied to existing hosts. To enforce the OS setting on new hosts, delete it and upload it again.

On Android hosts, a broken profile will remove the enforcement of the OS settings for existing hosts. To enforce the OS setting on existing and new hosts, delete it and upload it again.

## Unmanaged profiles

macOS, iOS, and iPadOS profiles installed manually by the end user aren't managed by Fleet. They're not visible and can't be removed from the host via Fleet. 

If a backup is migrated to a new host using [Apple’s Migration Assistant](https://support.apple.com/en-us/102613) and includes configuration profiles, those profiles aren’t managed. Migration Assistant also restores the enrollment profile, but without a valid private key, which breaks communication with Fleet. Fleet still shows MDM as turned on. If this happens, the end user will have to manually turn MDM off and back on.

To manually remove unmanaged profiles, ask the end user to go to **System Settings > General > Device Management**, select the profile, and select the **- (minus)** button at the bottom of the list.

## Stuck user-channel profiles

Configuration profiles scoped to the user channel only deliver to the host's enrolled managed local account. If that account is deleted, the user channel has no account to deliver to. In Fleet, the profile can show as **Pending** or **Enforcing** even though no MDM command was ever queued or sent.

To check which account a profile is scoped to, go to a host's **Host details > OS settings** and hover over the user icon next to the profile's name.

To resolve this, run `sudo profiles renew -type enrollment` on the host. This re-enrolls the user channel under the account that's currently logged in.


<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="noahtalerman">
<meta name="authorFullName" value="Noah Talerman">
<meta name="publishedOn" value="2026-07-16">
<meta name="articleTitle" value="Configuration profiles">
<meta name="description" value="Learn how to enforce custom settings on macOS and Window hosts using Fleet's configuration profiles.">
