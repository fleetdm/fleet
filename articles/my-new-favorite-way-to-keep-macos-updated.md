# My new favorite way to keep macOS updated

*macOS already knows how to update itself overnight. The trick is making sure it has what it needs before everyone goes home.*

## Key takeaways

- **The best update prompt is the one nobody sees.** macOS can download an update, wait until the Mac is locked and idle, install it, and reopen the user's apps by morning.
- **You don't have to wait for Apple's staged rollout.** One preference tells macOS to treat an update as if the user had picked "Update Tonight", so it can download right away.
- **A typed password is the piece everyone misses.** Touch ID can't authorize an overnight install. A Mac that only sees fingerprints can sit on a downloaded update for days.
- **Your screen lock policy can do the asking.** Most organizations already require a password after a few idle minutes. Clear one date, and macOS should ask for the password instead of a fingerprint at the next unlock.
- **Deadlines still have a job.** Declarative device management (DDM) makes a good backstop for the Macs that miss every night. It doesn't have to be the main event.

<a purpose="cta-button" href="https://fleetdm.com/guides/policy-automation-run-script">Run scripts with policies</a>

I've spent years trying to get people to update their Macs. Most of that effort went into better ways to interrupt them: more notifications, bigger windows, and firmer deadlines. Then I read [Samuel Keeley's research on AFP548](https://www.afp548.com/2026/11/09/bypass-the-ramp-update-tonight-faster-macos-updates-with-autoinstallproductkeys/), and I stopped trying to interrupt anyone.

Samuel is the original inspiration for everything here. He worked out how macOS decides to install an update overnight, and he keeps publishing what he finds, including what breaks. This article covers how we built on that work at Fleet, and why I now prefer it to the two approaches I used before.

## Why I moved on from DDM and Nudge

### DDM notifications get lost

Apple's DDM lets you set a version and a deadline, and macOS does the rest. The enforcement works. My problem is everything before the deadline.

The reminders are standard macOS notifications, so they land in Notification Center next to calendar alerts and chat messages. People swipe them away or never see them. Then the deadline arrives, macOS force quits their apps, and the restart feels like it came out of nowhere. You did warn them, but they didn't notice.

### Nudge is one more thing to manage

[Nudge](https://github.com/macadmins/nudge) solves the visibility problem. It puts a window in front of the user that's hard to ignore, and Fleet used it on our own Macs until November 2026. It's a well-made open source tool, and I'm grateful to the people who maintain it.

It's also another tool to deploy, configure, and update. It's mostly hands-off once it's running, but getting a good experience takes advanced configuration. By default, Nudge can ask someone to update before the update has downloaded. They click the button, then they wait.

Wes Whetstone showed a clever fix in his MacDevOpsYUL 2026 talk, ["But you called me?"](https://www.youtube.com/watch?v=SggxxPCDCSI). A DDM activation can hold back Nudge's configuration until macOS reports that an update is ready to install:

```json
{
  "Type": "com.apple.activation.simple",
  "Identifier": "com.example.activation.nudge",
  "Payload": {
    "StandardConfigurations": ["com.example.config.nudge"],
    "Predicate": "@status(softwareupdate.install-state) == 'prepared'"
  }
}
```

We ran a version of this at Fleet. Behind that one predicate was a Nudge profile wrapped in a legacy profile declaration, a URL to host the profile, a separate profile for the background task, and a second copy of the settings for Macs that couldn't use the activation. It was a lot of machinery to show a window at the right time.

## Use what macOS already has

When someone clicks "Update Tonight" in System Settings, macOS adds the update's product key to a list called `AutoInstallProductKeys` in `/Library/Preferences/com.apple.SoftwareUpdate.plist`. Samuel found that you can write to that list yourself.

This matters because Apple stages macOS updates. By Samuel's account, Macs on automatic updates don't get a new release on day one. Some get it after about a week, and the rest about a week after that. An update on the `AutoInstallProductKeys` list skips that wait.

At Fleet, a policy checks whether the latest minor update is on the list. If it isn't, the policy runs [a script](https://github.com/fleetdm/fleet/blob/main/it-and-security/lib/macos/scripts/queue-macos-minor-update.sh) that adds it. Here's the policy in GitOps, with the query left out:

```yaml
- name: macOS update scheduled overnight
  platform: darwin
  hidden: true
  continuous_automations_enabled: true
  run_script:
    path: ../scripts/queue-macos-minor-update.sh
```

There's no app to install and no window to design. This needs macOS 15 or later, with automatic downloads turned on. The `continuous_automations_enabled` option, which reruns the script until the policy passes, is available in Fleet Premium.

## The password is the hard part

An overnight install needs permission from someone who can authorize it. For this kind of install, that permission is a password typed at the lock screen. macOS captures it when the user unlocks, holds it, and uses it for the restart that night.

There are several moving pieces, and they have to happen in order:

1. macOS downloads and prepares the update.
2. The Mac locks.
3. The user unlocks with a typed password. Touch ID doesn't count, because it never gives macOS the password.
4. macOS captures the password and schedules the install.
5. The Mac stays locked with the display off for about 2 hours. The install starts later that night, usually after 1am.

A password typed before the update is ready doesn't help. A restart between steps 4 and 5 throws the captured password away.

Here's how it looked in the install log on my own Mac when it updated to macOS 26.5.1:

| Time | What happened |
| --- | --- |
| 12:15:25pm | The lock screen required a password |
| 12:15:34pm | macOS captured the password |
| 12:15:44pm | macOS scheduled the install |
| 12:55am | The Mac restarted to install the update |

I typed my password once around noon, and the Mac did the rest that night.

## Let your lock screen ask for you

macOS knows it needs a password, so it asks for one. When an update is ready, the lock screen turns off Touch ID for that unlock. To avoid annoying people, it only does this if the last captured password is more than 48 hours old, or 24 hours once the update has been out for a week.

That wait works against you when a restart loses the password, or when Apple ships two updates close together. macOS remembers that it asked recently, but it no longer has what it asked for.

The date it checks is in the same preference file, and you can clear it:

```bash
sudo defaults delete /Library/Preferences/com.apple.SoftwareUpdate LastCollectedLoginCredentialDate
```

This removes a date, not a password. With the date gone, macOS has no reason to wait, so it should require a password at the next unlock after an update is ready.

You're likely already enforcing the other half. If your Macs lock after 15 idle minutes, every coffee break is a chance to capture the password. The user sees a normal lock screen and types a password they already know.

You can see where each Mac stands with a report on the same file:

```sql
WITH prefs AS (
  SELECT key, subkey, value
  FROM plist
  WHERE path = '/Library/Preferences/com.apple.SoftwareUpdate.plist'
),
queued AS (
  SELECT DISTINCT split(value, '_', 2) AS build, split(value, '_', 4) AS version
  FROM prefs
  WHERE key = 'AutoInstallProductKeys' AND value LIKE 'MSU_UPDATE_%'
)
SELECT
  o.version AS current_version,
  q.version AS queued_version,
  (
    SELECT datetime(MIN(CAST(value AS INTEGER)), 'unixepoch')
    FROM prefs
    WHERE key = 'FirstInstallTonightDateDictionary'
      AND split(subkey, '_', 2) = q.build
  ) AS first_scheduled_utc,
  (
    SELECT datetime(value, 'unixepoch')
    FROM prefs
    WHERE key = 'LastLoginWindowHarvestDate'
  ) AS password_captured_utc
FROM os_version o
LEFT JOIN queued q;
```

If `current_version` matches `queued_version`, the update is installed. If they differ and `first_scheduled_utc` is empty, the Mac hasn't scheduled that update yet. It may still need a typed password, or the update may still be downloading.

At Fleet, a second policy looks for Macs in that state and runs [a script that clears the date](https://github.com/fleetdm/fleet/blob/main/it-and-security/lib/macos/scripts/require-password-for-macos-update.sh). The script won't clear it again within a day of a captured password unless the Mac restarted, so nobody gets asked at every unlock.

## What can still go wrong

None of these preference keys are documented by Apple. Apple can change or remove them in any release, so test each new version of macOS. The date-clearing step is also new. I confirmed that macOS 26.5.1 checks the date this way, but we haven't yet proven it across our own Macs.

A Mac can also do everything right and still miss a night:

- An app that won't quit stops the restart. Word or Excel with unsaved work, a terminal running a job, and JetBrains IDEs are common causes.
- Low memory can cancel the install before it starts. Samuel covers this in [his December article](https://www.afp548.com/2026/12/18/welcome-to-the-ram-crisis-when-memory-pressure-cancels-tonights-macos-update/).
- A Mac that's shut down or in a bag all week won't install anything overnight.

A missed night isn't the end of it. The Mac can try again the next night.

If you must have a guarantee, use DDM as a backstop. Set the deadline a week or two after the release, so it only reaches the Macs that missed every night. Test the two together first, since Samuel has documented [cases where a declaration interferes](https://www.afp548.com/2026/11/13/the-morning-after-autoinstallproductkeys-waking-up-to-the-same-macos-a-field-guide/) with an overnight install. If you run more than one major version of macOS, [enforce updates per major version](https://fleetdm.com/guides/enforce-macos-updates-per-major-version) so the deadline doesn't force an upgrade.

## Updates nobody notices

In theory, this gets most of your Macs updated within a day or two of a release, without their users noticing. Someone unlocks their Mac after lunch, types their password, and comes back the next morning to a newer version of macOS with their apps open.

We got here because Samuel Keeley took macOS apart and wrote down what he found. Follow [his work on AFP548](https://www.afp548.com/author/keeleysam/). It's ongoing, and it's the best writing on this topic I've read.

## See it live

- [Enforce OS updates](https://fleetdm.com/guides/enforce-os-updates): set up the DDM backstop in Fleet.
- [Get a demo](https://fleetdm.com/contact): see policies and scripts work together on your own Macs.
- [Join a GitOps training session](https://fleetdm.com/gitops-workshop): manage all of this as code.

<meta name="articleTitle" value="My new favorite way to keep macOS updated">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-24">
<meta name="category" value="articles">
<meta name="description" value="Use built-in macOS features to install updates overnight, without Nudge or DDM reminders. The key is one typed password.">
