# Fix patch policies that keep failing because of duplicate app copies

A patch policy fails if any copy of an app on a host is older than the target version. When a host has two copies, like Slack in `/Applications` and an older Slack in `~/Downloads`, Fleet updates one copy and the other stays old. The policy keeps failing, Fleet keeps reinstalling, and nothing changes. This guide shows you how to find those extra copies with a report, remove them, and add a policy that asks end users to remove them on their own. It covers macOS and Windows.

> **Note:** Fleet doesn't limit patch policies to `/Applications` or `Program Files`, because an old copy anywhere on the device is still vulnerable. Learn [why patch policies check every copy of an app](https://fleetdm.com/handbook/company/why-this-way#why-do-patch-policies-check-every-copy-of-an-app).

## Prerequisites

- The admin or maintainer role in Fleet, so you can add reports and policies.
- macOS or Windows hosts running fleetd. The Windows queries use the `package_family_name` column in the `programs` table and were tested with osquery 5.23 and 5.24.
- A patch policy that keeps failing on a host after Fleet installs the update. This is the clearest sign of a duplicate copy.

## Add the duplicate app copies report

The report lists each app that has more than one copy on a host, with every copy's path and version. Use one report per platform.

1. Copy the report YAML for [macOS](https://github.com/fleetdm/fleet/blob/main/it-and-security/lib/macos/reports/collect-duplicate-app-copies.yml) and [Windows](https://github.com/fleetdm/fleet/blob/main/it-and-security/lib/windows/reports/collect-duplicate-app-copies.yml) into your GitOps repository.
2. Add both files under `reports:` in `default.yml`, so they run on hosts in every fleet:

   ```yaml
   reports:
     - path: ./lib/macos/reports/collect-duplicate-app-copies.yml
     - path: ./lib/windows/reports/collect-duplicate-app-copies.yml
   ```

3. Run GitOps to apply the change.

If you don't use GitOps, go to **Reports**, select **Add report**, and paste the query from each file.

The report runs once a day. To see results right away, open the report and select **Live report**, then target the host whose patch policy is failing.

## Find the stale copy

Each row is one app on one host:

- **name**: the app's name.
- **bundle_identifier** (macOS only): the ID that patch policies match on.
- **copies**: how many copies the host has.
- **paths**: each copy's location and version, like `/Applications/Slack.app (4.53.304); /Users/jane/Downloads/Slack.app (4.40.1)`.

Compare each version to the version in the failing patch policy. The copy with the older version is the one keeping the policy from passing.

What the report leaves out:

- **macOS:** copies under `/System`, like the second Safari that every Mac has, and apps whose copies are all inside other apps, like Chrome's helper apps. Those update with the app that contains them. The report does include copies that other apps or updaters keep in Library folders or `/opt`, like the Claude Code versions Claude Desktop keeps in `~/Library/Application Support`, because an old copy is still vulnerable wherever it is.
- **Windows:** Microsoft Store packages and installer bundle entries in `Package Cache`. An installer bundle and its MSI each write an entry with the same name, but they're one install, not two copies.

## Remove the extra copy

### macOS

- **Copy in a home folder** (Downloads, Desktop, Documents, or `~/Applications`): ask the end user to move it to the Trash. osquery stops reporting the copy as soon as it's in the Trash, so they don't need to empty it.
- **Copy on a mounted volume** (a path that starts with `/Volumes/`): ask the end user to eject the installer disk image or drive.
- **Copy in a Library folder**: another app usually manages it, like an updater's rollback copy. Check what put it there before deleting it. If it comes back, see the troubleshooting section below.

### Windows

- **Copy under a user's `AppData` folder**: this is a per-user install. Ask that user to open **Settings > Apps > Installed apps** and uninstall the older copy. Only that user's account can see it there.
- **Copy under `Program Files`, or an `MsiExec.exe` uninstall command**: this is a per-machine install. Uninstall it from Fleet or as an administrator.
- **Copy under `C:\Windows\system32\config\systemprofile`**: an installer ran as SYSTEM and installed the app for the SYSTEM account. Uninstall it with a script that runs as SYSTEM.

## Ask end users to remove extra copies

The "No duplicate app copies" policy fails when a host has an extra copy the end user can remove. End users see it on the **My device** page in Fleet Desktop, with steps to fix it.

1. Copy the policy YAML for [macOS](https://github.com/fleetdm/fleet/blob/main/it-and-security/lib/macos/policies/no-duplicate-app-copies.yml) and [Windows](https://github.com/fleetdm/fleet/blob/main/it-and-security/lib/windows/policies/no-duplicate-app-copies.yml) into your GitOps repository.
2. Add both files under `policies:` in the fleet file for your end users' devices, for example `fleets/workstations.yml`:

   ```yaml
   policies:
     - path: ../lib/macos/policies/no-duplicate-app-copies.yml
     - path: ../lib/windows/policies/no-duplicate-app-copies.yml
   ```

3. Run GitOps to apply the change.

The policy counts fewer copies than the report, because it only counts copies an end user can remove:

- **macOS:** copies in `/Applications`, in home folders, and on mounted volumes. It ignores copies in Library folders, in hidden folders, and inside other apps.
- **Windows:** the same programs as the report. End users can uninstall per-user copies, and the policy tells them to contact IT if Windows asks for an administrator password.

> **Note:** A policy only passes or fails, so it can't tell the end user which app has the extra copy. Its resolution lists the usual places to look. If an end user can't find it, look up their host in the report and send them the path.

## Verify

1. Go to **Hosts**, select the host, and select **Refetch**. This reruns the host's policies.
2. Check that the app's patch policy and the "No duplicate app copies" policy both pass.
3. Run the report as a **Live report** on the host and confirm the app is no longer listed.

## Troubleshoot

**The extra copy comes back after you delete it**

The app's own updater probably creates it, for example as a backup during a self-update. Check the copy's path. Some Fleet-maintained app install scripts already remove known backup copies, like `Docker.app.back`. If you find a new one, [open an issue](https://github.com/fleetdm/fleet/issues/new/choose) with the app name and path.

**The report lists many copies in Library folders or `/opt`**

Some apps and updaters keep several versions of themselves, like Claude Desktop's Claude Code versions or Google's updater. The report shows them because an old version is still on the device. To troubleshoot one patch policy, filter the report by the bundle ID in the policy's query. If an updater keeps leaving old copies behind for a Fleet-maintained app, [open an issue](https://github.com/fleetdm/fleet/issues/new/choose) so its install script can remove them.

**A Windows app appears twice in Installed apps, but the report doesn't list it**

The report skips installer bundles and their MSI entries on purpose, because they share a name but are one install. Microsoft Store apps are skipped too.

**The Windows report fails to run**

Older osquery versions don't have the `package_family_name` column in the `programs` table. Update fleetd on the host, or remove the `AND package_family_name = ''` line from the query.

## Further reading

- [How to use policies for patch management in Fleet](https://fleetdm.com/guides/how-to-use-policies-for-patch-management-in-fleet)
- [Reports](https://fleetdm.com/guides/reports)
- [Why patch policies check every copy of an app](https://fleetdm.com/handbook/company/why-this-way#why-do-patch-policies-check-every-copy-of-an-app)

<meta name="articleTitle" value="Fix patch policies that keep failing because of duplicate app copies">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-16">
<meta name="category" value="guides">
<meta name="description" value="Find and remove extra copies of an app that keep a patch policy failing, using a report for admins and a policy end users can resolve.">
