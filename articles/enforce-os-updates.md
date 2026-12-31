# Enforce OS updates

_Available in Fleet Premium_

In Fleet, you can enforce OS updates on your macOS, Windows, iOS, iPadOS, Android, and Linux hosts remotely using the Fleet UI, Fleet API, or Fleet's GitOps workflow.

For Apple (macOS, iOS, and iPadOS) hosts, Apple requires that the OS version is one from the [list of available OS versions](https://sofa.macadmins.io/). The update will only be enforced if you use a version in that list.

For Android, you can enforce OS updates on company-owned hosts only. See [Android](#android) below.

For Linux hosts, you can enforce OS updates using a policy and a script. See [Linux](#linux) below.

## Fleet-managed OS updates vs. custom profiles

Fleet provides two approaches to enforce OS updates:

1. **Fleet-managed settings** — Use the Fleet UI, API, or GitOps YAML to set a minimum version and deadline (or, for Android, when updates install). Fleet generates and deploys the appropriate enforcement profile automatically.

2. **Custom profiles** — Upload your own [Apple DDM declaration](https://developer.apple.com/documentation/devicemanagement/softwareupdateenforcementspecific), [Windows Update CSP](https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-update) profile, or [Android `systemUpdate`](https://developers.google.com/android/management/reference/rest/v1/enterprises.policies#SystemUpdate) profile for full control over enforcement parameters (e.g., custom enforcement time).

These two approaches are **mutually exclusive** per platform. If Fleet-managed OS update settings are configured, you cannot upload a custom OS update profile (and vice versa). You must remove one before configuring the other.

> Custom OS update profiles are a Fleet Premium feature.

## Enforce (Fleet-managed)

You can enforce OS settings using the Fleet UI, Fleet API, or [GitOps](https://fleetdm.com/docs/configuration/yaml-files).

1. Head to the **Controls** > **OS updates** tab.

2. To enforce OS updates for enrolled Apple hosts, select the **macOS**, **iOS**, or **iPadOS** tab and choose an option:

   - **Custom version** — Set a specific **Minimum version** (e.g., `15.4.1`) and an absolute **Deadline** (date). Hosts below this version will be prompted to update by the deadline.
   - **Latest version** — Fleet automatically enforces the latest macOS version available for each host's hardware. Set **Days after release** to control how long hosts have to update after Apple publishes a new version.

3. For Windows, select **Windows** and set **Days after release** and **Grace period** (in days). Fleet also applies other [default settings](#windows-default-settings) that you can't change here.

4. For Android, select **Android** and choose an option:

   - **No updates enforced**: End users choose when to install updates.
   - **Latest** > **As soon as available**: Updates install as soon as they're available.
   - **Latest** > **Maintenance window**: Updates install during a daily window. Set **Window start** and **Window end** in the host's local time, at least 30 minutes apart. The window can span midnight (e.g., `21:00` to `05:00`).

5. *macOS only*: To update new hosts to the latest macOS version during automatic (ADE) enrollment, check **Update new hosts to latest**. Which hosts update depends on what you chose in step 2:

   - **No updates enforced**: All new hosts.
   - **Custom version**: Only new hosts below the **Minimum version**.
   - **Latest version**: All new hosts. The checkbox is always on.

Use the [update fleet endpoint](https://fleetdm.com/docs/rest-api/rest-api#update-fleet) to turn on minimum OS version enforcement. The relevant payload keys in the `mdm` object are:
+ `macos_updates`
+ `ios_updates`
+ `ipados_updates`
+ `windows_updates`
+ `android_updates`

## GitOps

OS version enforcement options are declared within the [controls](https://fleetdm.com/docs/configuration/yaml-files#controls) section of a Fleet GitOps YAML file, using the following keys: 
+ [macos_updates](https://fleetdm.com/docs/configuration/yaml-files#macos-updates)
+ [ios_updates](https://fleetdm.com/docs/configuration/yaml-files#ios-updates)
+ [ipados_updates](https://fleetdm.com/docs/configuration/yaml-files#ipados-updates)
+ [windows_updates](https://fleetdm.com/docs/configuration/yaml-files#windows-updates)
+ [android_updates](https://fleetdm.com/docs/configuration/yaml-files#android-updates)

### Apple (macOS, iOS, and iPadOS) examples
_Examples also work with ios_updates and ipados_updates._

Custom version with an absolute deadline:
```yaml
controls:
  macos_updates:
    minimum_version: "15.4.1"
    deadline: "2025-07-01"
```

Automatically enforce the latest macOS version, giving hosts 14 days after Apple releases it:
```yaml
controls:
  macos_updates:
    minimum_version: "latest"
    deadline_days: 14
```

> `deadline` (a date) is used with a specific version number. `deadline_days` (an integer) is used with automatic option (`latest`). These cannot be mixed.

### Android examples

Install updates as soon as they're available:
```yaml
controls:
  android_updates:
    type: "automatic"
```

Install updates during a daily maintenance window:
```yaml
controls:
  android_updates:
    type: "windowed"
    update_window_start: "21:00"
    update_window_end: "05:00"
```

## Custom OS update profiles

Instead of using Fleet-managed settings, you can upload a custom profile for more granular control over OS update enforcement. This is useful when you want to customize parameters that Fleet doesn't expose, such as the enforcement time (Fleet defaults to noon local time for Apple).

### Apple (macOS, iOS, iPadOS)

Upload a custom DDM declaration of type `com.apple.configuration.softwareupdate.enforcement.specific`. For example, to enforce macOS 15.4.1 with a deadline of 7 PM local time:

```json
{
  "Type": "com.apple.configuration.softwareupdate.enforcement.specific",
  "Identifier": "com.example.my-os-update-enforcement",
  "Payload": {
    "TargetOSVersion": "15.4.1",
    "TargetLocalDateTime": "2025-07-01T19:00:00"
  }
}
```

See Apple's [SoftwareUpdateEnforcementSpecific](https://developer.apple.com/documentation/devicemanagement/softwareupdateenforcementspecific) documentation for all available payload keys.

If you're using GitOps with a custom DDM update profile, and still want newly enrolled hosts to update to the latest OS, set `macos_updates` up this way:

```yaml
  macos_updates:
    deadline: ""
    minimum_version: ""
    update_new_hosts: true
```

Also see our [Enforce macOS updates per major version using custom DDM declarations](https://fleetdm.com/guides/enforce-macos-updates-per-major-version) guide for more complex usage of this and tips for deployment.


### Windows

Upload a custom Windows XML profile targeting the [Update CSP](https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-update) (`./Device/Vendor/MSFT/Policy/Config/Update`). For example, to set custom deadline and grace period values:

```xml
<Atomic>
  <Replace>
    <Item>
      <Target>
        <LocURI>./Device/Vendor/MSFT/Policy/Config/Update/ConfigureDeadlineForFeatureUpdates</LocURI>
      </Target>
      <Meta>
        <Type xmlns="syncml:metinf">text/plain</Type>
        <Format xmlns="syncml:metinf">int</Format>
      </Meta>
      <Data>5</Data>
    </Item>
  </Replace>
  <Replace>
    <Item>
      <Target>
        <LocURI>./Device/Vendor/MSFT/Policy/Config/Update/ConfigureDeadlineForQualityUpdates</LocURI>
      </Target>
      <Meta>
        <Type xmlns="syncml:metinf">text/plain</Type>
        <Format xmlns="syncml:metinf">int</Format>
      </Meta>
      <Data>3</Data>
    </Item>
  </Replace>
  <Replace>
    <Item>
      <Target>
        <LocURI>./Device/Vendor/MSFT/Policy/Config/Update/ConfigureDeadlineGracePeriod</LocURI>
      </Target>
      <Meta>
        <Type xmlns="syncml:metinf">text/plain</Type>
        <Format xmlns="syncml:metinf">int</Format>
      </Meta>
      <Data>2</Data>
    </Item>
  </Replace>
</Atomic>
```

See Microsoft's [Update CSP documentation](https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-update) for all available settings.

### Android custom profile

Upload a custom Android configuration profile using the [`systemUpdate`](https://developers.google.com/android/management/reference/rest/v1/enterprises.policies#SystemUpdate) setting. Learn how to create a configuration profile in the [custom OS settings guide](https://fleetdm.com/guides/custom-os-settings).

For example, use a custom profile to block updates on specific dates, such as a holiday freeze:

1. In Fleet, go to **Controls > OS updates > Android**, select **No updates enforced**, and click **Save**.

2. Download [os-updates-maintenance-window-and-freeze-period.json](https://github.com/fleetdm/fleet/blob/main/docs/solutions/android/configuration-profiles/os-updates-maintenance-window-and-freeze-period.json). It installs updates between 9 PM and 5 AM, and blocks them from December 15 to January 5 every year.

3. Edit these values:

   - `startMinutes` and `endMinutes`: The maintenance window, in minutes after midnight in the host's local time. For example, `1260` is 9 PM.
   - `startDate` and `endDate`: The first and last day of the freeze period. A freeze period can be up to 90 days. If you add more than one, leave at least 60 days between them.

4. Go to **Controls > OS settings > Configuration profiles** and add the profile.

> **Warning:** During a freeze period, Android blocks all system updates, including security patches.



## Linux

Linux doesn't have a Fleet-managed OS update setting or an MDM protocol. Instead, use a [policy](https://fleetdm.com/docs/configuration/yaml-files#policies) to find hosts that are out of date and a [script](https://fleetdm.com/guides/scripts) to update them. Fleet can run the script automatically on hosts that fail the policy.

### Prerequisites

- Hosts run fleetd with scripts enabled. See the [Scripts guide](https://fleetdm.com/guides/scripts).
- Hosts use systemd. The script runs the package manager in a systemd unit so it isn't interrupted if the script times out.

### Step 1: Add the policy

Add the [Operating system up to date (Linux)](https://github.com/fleetdm/fleet/blob/main/it-and-security/lib/linux/policies/latest-linux.yml) policy. It passes when a host is on the latest release of a supported series for its distribution:

| Distribution | Passes on | Automatically resolve with script |
| --- | --- | --- |
| Ubuntu | Latest point release of 24.04 LTS or 26.04 LTS | Yes |
| Debian | Latest point release of 13 | Yes |
| Fedora | Latest release | Only within a release. It can't upgrade Fedora 43 to 44. |
| Red Hat Enterprise Linux, Rocky Linux, and AlmaLinux | Latest minor release of 9 or 10 | Yes |
| NixOS | Latest stable release | No |
| openSUSE Leap | Latest release (16 or later) | No |
| AMD Ryzen AI Developer Platform | Latest platform update | Yes |

The policy only has rules for the series in the table, so hosts on any other series, such as Ubuntu 22.04, Debian 12, or RHEL 8, fail it. To cover another series, add a rule for it to the policy's query. Rolling-release distributions (Arch and openSUSE Tumbleweed) and distributions without a rule always pass.

> **Note:** The policy's query contains the latest versions. Update them whenever a distribution ships a new release.

### Step 2: Add the script

Add the [update-linux-os.sh](https://github.com/fleetdm/fleet/blob/main/docs/solutions/linux/scripts/update-linux-os.sh) script. It installs all pending package updates (`apt-get upgrade` on Debian-based hosts and `dnf upgrade` on Fedora and Red Hat-based hosts). On these distributions, the point release is a package, so hosts pass the policy once the script finishes.

The script never reboots the host, removes packages, or upgrades to a new release (for example, Ubuntu 24.04 to 26.04, or Fedora 43 to 44).

The script can't update NixOS or openSUSE Leap hosts (see the table in Step 1). It exits with an error, so these hosts keep failing the policy until an admin updates them manually, as described in the policy's resolution.

> **Note:** The script updates any Debian-based or Red Hat-based host, but the policy only checks the distributions in Step 1. Hosts on other distributions, like Linux Mint or CentOS Stream, always pass the policy, so the script never runs on them.

### Step 3: Run the script when the policy fails

Add these keys to the policy from Step 1. `run_script` runs the script when the policy fails. `continuous_automations_enabled` makes Fleet run it again if an update is deferred:

```yaml
policies:
  - name: Operating system up to date (Linux)
    platform: linux
    # query, description, and resolution from Step 1
    run_script:
      path: ../scripts/update-linux-os.sh
    continuous_automations_enabled: true
```

> **Note:** The script can only fix hosts on a release the policy covers. It can't fix hosts that fail the policy for another reason, like Ubuntu 22.04, Fedora 43, NixOS, or openSUSE Leap. With `continuous_automations_enabled`, Fleet runs the script every time one of these hosts fails the policy, and the policy never passes. To avoid this, use `labels_exclude_any` to leave those hosts out of the policy, or remove `continuous_automations_enabled`. See [policy automations](https://fleetdm.com/guides/automations) for how retries work.

See the [GitOps reference](https://fleetdm.com/docs/configuration/yaml-files#policies) for all policy options.

## Apple (macOS, iOS, and iPadOS) end user experience

On macOS hosts, when a minimum version is enforced, end users see a native macOS notification (DDM) once per day. Users can choose to update ahead of the deadline or schedule it for that night. 24 hours before the deadline, the notification appears hourly and ignores Do Not Disturb. One hour before the deadline, the notification appears every 30 minutes and then every 10 minutes.

> Certain user preferences may suppress macOS update notifications. To prevent users from being surprised by a forced update or unexpected restart, consider communicating OS update deadlines through additional channels.

On iOS and iPadOS hosts, end users will see a notification in their Notification Center after the deadline. They can’t use their iPhone or iPad until the OS update is installed.

If the host was turned off when the deadline passed, the update will be scheduled an hour after it’s turned on.

If you set a past date (ex. yesterday) as the deadline, the end user will immediately be prompted to install the update. If they don't, the update will automatically install in one hour. Similarly, if you set the deadline to today, end users will experience the same behavior if it's after 12 PM (end user local time).

### Update new hosts to latest

You can require hosts that automatically enroll via ADE to update to the latest version before they enroll to Fleet (during Setup Assistant).

For macOS hosts, in Fleet, head to **Controls > OS updates** and check the **Update new hosts to latest** checkbox. 

If **Update new hosts to latest** is checked, hosts below the minimum version are updated to the latest version during Setup Assistant. If a minimum version isn’t set, all hosts get updated.

For iOS/iPadOS hosts, set a minimum version and deadline. New iOS/iPadOS hosts will always update to the latest version (not the minimum version specified). On already enrolled hosts, updates are only enforced if the host is [below the minimum version](#apple-macos-ios-and-ipados-end-user-experience).

> Rarely, even without OS updates configured, macOS, iOS and iPadOS hosts enrolling via ADE may automatically update during enrollment. This happens when Apple determines the OS version the host is running has a critical bug that may impair MDM enrollment or management. This behavior cannot be controlled by Fleet.

## Windows

End users are encouraged to update Windows via the native Windows dialog.

|                                           | Before deadline | Past deadline |
| ----------------------------------------- | ----------------| ------------- |
| End user can defer automatic restart      | ✅              | ❌            |

If an end user was on vacation when the deadline passed, the end user is given a grace period (configured) before the host automatically restarts.

Fleet enforces OS updates for [quality and feature updates](https://github.com/fleetdm/fleet/blob/ca865af01312728997ea6526c548246ab98955fb/ee/server/service/mdm_profiles.go#L106). Microsoft provides documentation on [types of Windows updates](https://learn.microsoft.com/en-us/windows/deployment/update/get-started-updates-channels-tools#types-of-updates).


### Windows default settings

When you enforce Windows updates with Fleet-managed settings, Fleet deploys a profile with these [Windows Update policies](https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-update):

| Setting | Value | What it does |
| ------- | ----- | ------------ |
| `ConfigureDeadlineForQualityUpdates` and `ConfigureDeadlineForFeatureUpdates` | The **Days after release** you set | Number of days before quality and feature updates install automatically, regardless of active hours. |
| `ConfigureDeadlineGracePeriod` | The **Grace period** you set | Minimum number of days from when an update installs until the host restarts automatically. |
| `AllowAutoUpdate` | `1` | Installs updates automatically, then prompts the end user to restart. |
| `SetDisablePauseUXAccess` | `1` | Removes the **Pause updates** option from Windows Settings. |
| `ConfigureDeadlineNoAutoReboot` | `1` | Doesn't restart the host automatically until both the deadline and the grace period have passed. |

Fleet sets all of these on every Windows host that gets the profile. To change any setting other than the deadline and grace period, use a [custom Windows profile](#custom-os-update-profiles) instead of Fleet-managed settings.


## Android

What end users see depends on the option you choose in **Controls > OS updates > Android**:

| Option | End user experience |
| ------ | ------------------- |
| **No updates enforced** | End users are notified when an update is available and choose when to install it. |
| **As soon as available** | Updates install without asking the end user. This can happen during work hours. |
| **Maintenance window** | Updates install during the window, without asking the end user. |

The maintenance window also applies to Google Play app updates. Apps with `autoUpdateMode` set to `AUTO_UPDATE_HIGH_PRIORITY` ignore the window and update as soon as possible. Learn more about [updating Android apps](https://fleetdm.com/guides/install-app-store-apps#update-apps).

To block updates on specific dates, use an [Android custom profile](#android-custom-profile).

Support depends on how the Android host is managed:

- **Company-owned (fully-managed) hosts**: supported. `systemUpdate` controls the whole device, and Android only exposes it on fully-managed hosts.
- **Personal (BYOD) hosts**: not supported. Android has no work profile equivalent of `systemUpdate`, since the setting applies to the whole device rather than just the work profile.
- **OEMConfig hosts (Knox Service Plugin, Zebra, etc.)**: not supported. Fleet doesn't support [OEMConfig](https://support.google.com/work/android/answer/9388447?hl=en).
- **[Android Open Source (AOSP)](https://source.android.com/) hosts**: not supported. Fleet's Android MDM runs on the [Android Management API](https://developers.google.com/android/management), which requires Google Mobile Services. Hosts without Google Mobile Services, like Huawei devices and other China-market Android, can't enroll in Fleet at all.


<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="noahtalerman">
<meta name="authorFullName" value="Noah Talerman">
<meta name="publishedOn" value="2026-12-29">
<meta name="articleTitle" value="Enforce OS updates">
<meta name="description" value="Learn how to manage OS updates on macOS, Windows, iOS, iPadOS, Android, and Linux hosts.">
