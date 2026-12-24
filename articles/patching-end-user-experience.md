# Patching end user experience

<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/AXlzPls6ecQ" frameborder="0" allowfullscreen></iframe>
</div>

When a patch policy for a Fleet-maintained app fails, Fleet can update the app for you. Each patch option gives your end users a different experience. 

## Choose a patch option

1. Go to **Software**, select a fleet, and select **Add software**.
2. Select **Add** next to the app you want.
3. Check **Patch** and choose an option.
4. Select **Add software**.

For an app you've already added, open the app's details page and select **Actions > Deploy**. You'll see the same options.

Here's what the end user sees with each option:

| Option | End user experience |
|:-------|:-----------------------|
| **Patch when app is closed** (default) | The app is patched silently only when the app isn't running. |
| **Force patch** > **Patch immediately** | The patch installs as soon as the policy fails. It can interrupt the end user without notice. |
| **Force patch** > **Notify before patching** | If the app is running, end user sees a notification that the app will close and update in 1 hour. If the app isn't running it's patched silently. |
| **Force patch** > **Deadline** | If the app is running, the end user sees a notification 1 hour before the fleet's next patch deadline. The app closes and updates at the deadline. If the app isn't running, it's patched silently. |
| **End user initiated (manual)** | Nothing installs on its own. The end user updates the app from Fleet Desktop > Self service when they choose. |

> The Fleet Desktop app is required to notify end users on macOS and Windows. Add it as a [Fleet-maintained app](https://fleetdm.com/guides/fleet-maintained-apps#add-a-fleet-maintained-app) for each platform. If app is missing and **Notify before patching** or **Deadline** is selected, Fleet will skip patching on hosts that are missing Fleet Desktop. To keep the app installed but out of sight on macOS, see [Hide the Fleet Desktop app in Finder](#hide-the-fleet-desktop-app-in-finder).

This chart shows what happens after a patch policy fails:

![Flow chart: after a patch policy fails, Patch when app is closed installs the patch if the app isn't running and skips the install if it is. Force patch with Patch immediately installs right away with no notification. Force patch with Notify before patching installs silently if the app isn't running, or notifies the end user and installs 1 hour later if it is. Force patch with Deadline installs silently if the app isn't running, or notifies the end user 1 hour before the deadline and installs at the deadline if it is. End user initiated installs nothing on its own.](../website/assets/images/articles/patching-end-user-experience-patch-options-1200x930@2x.png)


## Patch when app is closed

This is the default option. End users don't see anything.

When the patch policy fails, Fleet checks whether the app is running:

- If the app isn't running, Fleet will patch the app silently.
- If the app is running, Fleet skips the patch and tries again on the [next policy run](https://fleetdm.com/guides/automations#policy-automations).

You'll see the skipped install in the host's activity feed.

Best used for productivity and content creation apps such as Word, PowerPoint, Creative Suite, etc. The apps that are open for a purpose to create something, and closing them can cause loss of data. In the case of a critical vulnerability, it's best to switch to **Force patch: notify before patching**.

## Force patch: patch immediately

End users aren't notified. Fleet installs the patch as soon as the policy fails. Fleet doesn't check whether the app is running first.

Choose this option for urgent patches (e.g., critical vulnerabilities) or to update security tools and utilities with classified data, where the risk of unsaved changes is minimal (e.g. 1Password, Santa, Okta Verify, etc).

## Force patch: notify before patching

> Notify before patching is available on macOS and Windows.

This option gives end users 1 hour to save their work before Fleet closes and patch the app.

When the patch policy fails, Fleet checks whether the app is running:

- If the app isn't running, Fleet installs the patch. The end user isn't notified, since there's nothing to interrupt.
- If the app is running, Fleet skips the install and Fleet Desktop shows a notification.

The notification shows your organization's logo from **Settings > Organization settings > Organization info**.

The end user has two choices:

- **Remind me 5 minutes before** closes the notification. 55 minutes later, a second notification appears. The end user can select **Hide** or **Update now**. If they select **Hide**, the update still happens in the background when the hour is up.
- **Update now** starts updating all listed apps right away. After that, only **Hide** is available. Updates keep running after the end user hides the notification.

If the notification is still open when the hour is up, the updates start for each app.

The 1-hour timer starts only after the notification appears on screen. If the notification can't be shown, nothing installs. See [When notifications aren't shown](#when-notifications-arent-shown).

Break glass keyboard combination to close the notification is **Cmd+Shift+X** on macOS and **Ctrl+Shift+X** on Windows.

### Multiple apps

When several apps are waiting on the same timer, they appear together in one notification.

If the end user updates one of the listed apps from self-service during the hour, Fleet drops it from the 5-minute reminder and doesn't install it again.

If another patch policy fails while a timer is running, that app gets its own notification and its own 1-hour timer.


## Force patch: deadline

> Deadline is available on macOS and Windows.

This option patches apps at a deadline you choose, in each host's local time. End users get 1 hour's notice before Fleet closes and patches the app.

### Set the deadline

1. Go to **Software**, select a fleet, and select **Library**.
2. Select **Settings**, then **Patch deadline**.
3. Choose the **Days** and **Time** of the deadline.
4. Select **Save**.

The default deadline is Tuesday at 17:00. Each fleet, and "Unassigned," has its own deadline. You can also set it with the [`patch_deadline_settings`](https://fleetdm.com/docs/configuration/yaml-files#patch-deadline-settings) GitOps key.

### What the end user sees

When the patch policy fails, Fleet checks whether the app is running:

- If the app isn't running, Fleet installs the patch. The end user isn't notified.
- If the app is running, Fleet skips the install and waits for the next deadline. 1 hour before the deadline, Fleet Desktop shows a notification.

If the install is skipped less than 1 hour before a deadline, Fleet waits for the deadline after that one.

The notification is the same one end users see with [**Notify before patching**](#force-patch-notify-before-patching), and it has the same choices. All apps waiting on the same deadline appear together in one notification.

Like **Notify before patching**, the 1-hour timer starts only after the notification appears on screen. If the host is offline when the notification is due, Fleet notifies the end user when the host comes back online, and patches the app 1 hour later. See [When notifications aren't shown](#when-notifications-arent-shown).

> Fleet needs the host's timezone to schedule the deadline. Until Fleet collects it, apps with **Deadline** aren't patched while they're running. On macOS, this requires osquery 5.17.0 or later.

To see a host's next deadline, go to **Hosts**, select the host, and check **Patch deadline**.

## When notifications aren't shown

Fleet only starts the 1-hour timer after the end user sees the notification. Here's what happens when Fleet can't show it:

- **The host is offline when the patch is due.** Fleet skips the patch. When the host comes back online, Fleet notifies the end user again, and the patch is forced 1 hour later.
- **The screen is locked, another notification is already showing, or the notification couldn't load.** Nothing is shown and nothing installs. Fleet tries again on the next policy run.
- **No one is logged in.** Nothing installs. The notification appears after the end user logs in.
- **The end user is connected to a Windows host remotely.** Remote Desktop and cloud PC sessions aren't supported yet. Fleet only shows the notification to the end user signed in at the computer itself.
- **The Fleet Desktop app is missing, or older than 1.5.0 on macOS.** There's no notification and Fleet skips the patch. You'll see a "failed to notify" activity telling you to deploy Fleet Desktop.


### Installs via self-service and setup experience

Fleet doesn't show a notification, and ignores the pre-install query, when the install starts from:

- Self-service, when the end user installs or updates the app
- **Host details > Software > Library**, when IT installs the app
- The setup experience


## End user initiated (manual)

Fleet creates the patch policy with no software automation, so nothing installs on its own. The policy tells you which hosts run an outdated version.

End users update the app when they choose. If the app is available in [self-service](https://fleetdm.com/guides/software-self-service), they select the Fleet icon in the menu bar (macOS) or system tray (Windows), select **Self service**, and update the app from there.


## Hide the Fleet Desktop app in Finder

Some organizations want end users to keep using the Fleet Desktop menu bar icon, or their own branded desktop app, instead of the Fleet Desktop app. The Fleet Desktop app is still required for notifications, but you can hide it in Finder. Notifications keep working, because Fleet runs the app from `/Applications/Fleet Desktop.app` by its path.

1. [Deploy the Fleet Desktop app](https://fleetdm.com/guides/fleet-desktop#deploy-fleet-desktop) as a Fleet-maintained app, and don't make it available in **Self-service**.
2. Under **Advanced options**, add this post-install script. It runs again after every update, so the new version stays hidden.

```zsh
#!/bin/zsh
APP="/Applications/Fleet Desktop.app"

if [[ ! -d "$APP" ]]; then
  echo "Fleet Desktop app not present, nothing to hide"
  exit 0
fi

/usr/bin/chflags hidden "$APP" || { echo "chflags failed"; exit 1; }
echo "Hidden: $(/bin/ls -lOd "$APP")"
```

3. To hide the install policy from end users on **My device**, set [`hidden: true`](https://fleetdm.com/docs/configuration/yaml-files#policies) on it (Fleet 4.94 or later).

Don't move or rename the app. Fleet only looks for it at `/Applications/Fleet Desktop.app`.

<meta name="articleTitle" value="Patching end user experience">
<meta name="authorFullName" value="Marko Lisica">
<meta name="authorGitHubUsername" value="marko-lisica">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-11-20">
<meta name="description" value="See what end users experience for each Fleet-maintained app patch option, including notifications before Fleet closes and updates apps.">
