# Show the Fleet Desktop icon in the Windows taskbar

On Windows 11, new tray icons land in the hidden overflow menu by default. End users have to click the **^** arrow to find Fleet Desktop, so they miss it when IT asks them to check **My device**. This guide uses a Fleet script to pin the Fleet Desktop icon to the visible part of the taskbar for every logged-in user, then a policy to keep it there.

## Prerequisites

- Windows 11 hosts with fleetd and Fleet Desktop installed. Windows 10 doesn't store per-icon settings in the registry, so the script has nothing to change there.
- fleetd deployed with [scripts enabled](https://fleetdm.com/guides/scripts). Scripts are on by default when MDM is turned on.

> **Note:** Windows creates the Fleet Desktop tray entry the first time Fleet Desktop runs in a user's session. On a freshly enrolled host, the script reports that the entry wasn't found until a user has logged in at least once.

## Add the script

The script finds each logged-in user's registry hive under `HKEY_USERS`, looks for the Fleet Desktop entry under `Control Panel\NotifyIconSettings`, and sets `IsPromoted` to `1`. It writes to each user's hive directly because Fleet runs scripts as SYSTEM, where `HKCU` points at the SYSTEM profile instead of the user's.

1. Download [`show-fleet-desktop-tray-icon.ps1`](https://github.com/fleetdm/fleet/blob/main/docs/solutions/windows/scripts/show-fleet-desktop-tray-icon.ps1). You don't need to change anything in it.
2. In Fleet, go to **Controls > Scripts**, select your fleet, and upload the script.

To try it on one host first, go to **Hosts**, select a Windows host, then select **Actions > Run script** and run `show-fleet-desktop-tray-icon.ps1`.

> **Note:** The script only changes users who are logged in when it runs, because Windows only loads a user's registry hive while they're signed in. It exits with an error if no user is logged in or no logged-in user has a Fleet Desktop tray entry yet.

## Keep the icon visible with a policy

Users can still drag the icon back into the overflow menu, and new users won't have it pinned. A policy catches both cases and reruns the script.

1. Go to **Policies**, select your fleet, and select **Add policy**.
2. Paste this query, set the platform to **Windows**, and save it as "Fleet Desktop icon visible in taskbar":

   ```sql
   SELECT 1 WHERE NOT EXISTS (
     SELECT 1 FROM registry e
     LEFT JOIN registry p ON p.key = e.key AND p.name = 'IsPromoted'
     WHERE e.key LIKE 'HKEY_USERS\%\Control Panel\NotifyIconSettings\%'
       AND e.name = 'ExecutablePath'
       AND e.data LIKE '%\Orbit\bin\desktop\windows%\%\fleet-desktop.exe'
       AND (p.data IS NULL OR p.data != '1')
   );
   ```

   The policy fails when any logged-in user has a Fleet Desktop tray entry that isn't pinned.

3. On the **Policies** page, select the pencil icon in the policy's **Automation** column.
4. In the **Automation** dropdown, choose **Run script**, select `show-fleet-desktop-tray-icon.ps1`, and select **Save**.

Fleet runs the script when the policy starts failing on a host. Because the policy only fails when a logged-in user has an unpinned entry, the script only runs when there's a user to fix it for. For details on retries, see [Automatically run scripts](https://fleetdm.com/guides/policy-automation-run-script).

If you manage Fleet with GitOps, add the policy to your fleet's YAML file with `run_script` pointing to the script. See [policies in GitOps](https://fleetdm.com/docs/configuration/yaml-files#policies).

## Verify

1. On a host, go to **Hosts**, select the host, and open the **Policies** tab. "Fleet Desktop icon visible in taskbar" passes after the next policy check.
2. Open the **Activity** card on the same page to see the script's output. A successful run prints "Fleet Desktop icon shown for" followed by the user's SID.
3. Ask the end user to look at the right side of their taskbar. The Fleet icon appears next to the clock without opening the overflow menu.

> **Note:** Windows Explorer may not redraw the tray right away. If the icon is still hidden, have the user sign out and back in.

## Troubleshoot

**"No logged-in users found"**

No one was signed in when you ran the script. Run it again while a user is logged in, or rely on the policy automation, which only runs the script when a user needs the fix.

**"Fleet Desktop tray entry not found for any logged-in user"**

Fleet Desktop hasn't started in the user's session yet, or the host runs Windows 10. Confirm Fleet Desktop is running for that user, then rerun the script.

<meta name="articleTitle" value="Show the Fleet Desktop icon in the Windows taskbar">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="publishedOn" value="2026-12-10">
<meta name="category" value="guides">
<meta name="description" value="Pin the Fleet Desktop icon to the Windows 11 taskbar for every user with a Fleet script, and keep it there with a policy.">
