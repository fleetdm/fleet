# Find unused devices with Fleet and Claude

Devices that nobody uses still cost money. Fleet Premium is licensed per host, and so are many other tools on the same computers. They're also a security risk: a laptop that belongs to someone who left the company, and still checks in, is a laptop you don't control. This guide sets up a Claude scheduled task that runs every month or quarter. It reads your hosts from the Fleet API, checks each owner's Slack and Google Calendar activity, and posts a list of devices to review for unenrollment.

> This is an example of what Gartner calls autonomous device management, and some people call "agentic". I just call it "Claude with cron".

The task only reads. It never deletes, locks, or wipes a host. You decide what to unenroll.

## How it works

On each run, Claude:

1. Lists every host in Fleet, with its last check-in time and the person it's assigned to.
2. Looks up each person in Slack and Google Calendar.
3. Sorts the hosts into four groups and posts them to a Slack channel:

| Group | What it means | Why it matters |
|:--|:--|:--|
| Owner is gone, device still checks in | The person's Slack account is deactivated, or they're not in Slack at all, but the device checked in recently. | Security. Someone outside the company may still have the device and your data. Retrieve, lock, or wipe it. |
| Device is idle, owner is active | The device hasn't checked in for 30 days, but its owner sends Slack messages and has meetings. | Cost. The person probably moved to a new device. Retrieve the old one and delete its host. |
| Device and owner are both idle | No check-ins, no Slack messages, and no meetings for 30 days. | Check with HR. The person may be on leave, or may have left without being offboarded. |
| No owner | Fleet has no person assigned to the device. | Find an owner or retire it. A device nobody owns is a device nobody watches. |

## Prerequisites

- A Fleet server that knows who uses each host. The task reads each host's `end_users`. With Fleet Premium and an [identity provider (IdP) integration](https://fleetdm.com/guides/foreign-vitals-map-idp-users-to-hosts), that's the IdP username. Without it, Fleet uses emails it collects from the device, such as Google Chrome profiles.
- A Claude plan with [cloud scheduled tasks](https://code.claude.com/docs/en/routines): Pro, Max, Ultra, Team, or Enterprise.
- The Slack and Google Calendar connectors connected to your Claude account at [claude.ai/customize/connectors](https://claude.ai/customize/connectors).
- A GitHub repository connected to Claude Code, such as your GitOps repository. The task doesn't change it, but selecting one makes the task a Claude Code session that can call the Fleet API.

> **Note:** A scheduled task runs as you. Slack and Google Calendar return only what your accounts can see. If you can't see a coworker's calendar, Claude can't either. Free/busy access is enough to tell whether someone has meetings.

## Step 1: Create a read-only API-only user

The task only reads hosts, so give it a user that can do nothing else:

1. In Fleet, go to **Settings > Users**, click **Create user**, and select **API-only**.
2. Assign the global **Observer** role.
3. Under API access, select **Specific API endpoints**, then select only [List hosts](https://fleetdm.com/docs/rest-api/rest-api#list-hosts) (`GET /api/v1/fleet/hosts`).
4. Save the user and copy its API token.

An observer can't change anything in Fleet. Any other request from this user gets a `403`.

## Step 2: Create a cloud environment

The task runs in a [cloud environment](https://code.claude.com/docs/en/cloud-environments) that can reach your Fleet server and holds the token as a network secret. Claude's proxy adds the token to requests for your Fleet server, so the token never enters the session.

1. Go to [claude.ai/code](https://claude.ai/code). Under the message box, open the environment selector and select **New environment**.
2. Name it `Fleet device audit`.
3. Under **Network access**, select **Limited** and add your Fleet server's host to **Allowed domains**, for example `fleet.example.com`. Enter the host only, without `https://` or a path.
4. Select **Add environment**.
5. Open the environment's settings, select the **Network secrets** row, and select **Add secret**.
6. Keep the **Bearer** secret type. Under **Allowed websites**, add your Fleet server's host. In the **Custom headers** row, leave `Authorization` and `Bearer` as they are, and paste the API-only user's token as the **Value**.
7. Select **Add**.

> **Note:** If your Fleet server only accepts connections from your network, the task can't reach it. Requests leave from Anthropic's network.

## Step 3: Create the scheduled task

1. Go to [claude.ai/code/routines](https://claude.ai/code/routines) and click **New task**. If a menu asks how to create it, select **Set up manually**.
2. Name the task `Fleet device audit`.
3. Paste the prompt below, and change the four values under "Settings" to match your organization.
4. Under **Trigger**, select **Schedule** and pick any preset for now. You set the real schedule in step 4.
5. Under **Repositories**, select the repository from the prerequisites.
6. Under **Cloud environment**, select `Fleet device audit`.
7. Expand **Advanced settings** and open the **Connectors** tab. Remove every connector except Slack and Google Calendar.
8. Click **Create**.

> **Warning:** A new task includes all your connectors by default, with write access. Remove the ones this task doesn't need, like mail or file storage, so it can't reach data that has nothing to do with this audit.

```
Audit Fleet for devices that may need to be unenrolled. Only read data and
post a report. Never delete, lock, wipe, or change a host, and never message
the people you look up.

Settings
- Fleet server: https://fleet.example.com
- Idle after: 30 days
- Lookback window for Slack and calendar activity: the last 30 days
- Post the report to Slack channel: #it-devices

1. Get every host from Fleet with curl:
   GET <Fleet server>/api/v1/fleet/hosts?populate_end_users=true&per_page=50&page=<n>
   Start at page 0 and stop when a page returns fewer than 50 hosts. Don't add
   an Authorization header; the environment adds it. If a request fails, stop
   and post the error to the Slack channel instead of a report.
2. Skip hosts whose mdm.enrollment_status is "Pending". They're assigned in
   Apple Business but haven't enrolled yet.
3. For each host, keep: id, display_name, hardware_serial, platform,
   fleet_name, seen_time, and the owner's email. The owner's email is
   end_users[0].idp_username. If that's empty, use the first email in
   end_users[0].other_emails. If both are empty, the host has no owner.
4. A host is idle if seen_time is older than the idle setting.
5. For each owner email, check once (cache results, since one person can own
   several hosts):
   - Slack: find the user by email. Note whether the account exists and
     whether it's deactivated. If it's active, search for messages from them
     in the lookback window.
   - Google Calendar: list events on their calendar in the lookback window.
     If you can't read their calendar, record "no access", not "no events".
   The owner is active if they sent a Slack message or have a calendar event
   in the lookback window.
6. Put each host in exactly one group, checking in this order:
   A. Owner is gone, device still checks in: the host isn't idle, and the
      owner's Slack account is deactivated or doesn't exist.
   B. Device is idle, owner is active.
   C. Device and owner are both idle.
   D. No owner.
   Leave out hosts that aren't idle and whose owner is active.
7. Post one message to the Slack channel. Title it "Fleet device audit" with
   today's date. List groups A, B, C, and D in that order, each with a count
   and a table of: display name, serial, platform, fleet, last check-in, owner,
   and what you found in Slack and Calendar. Link each host to
   <Fleet server>/hosts/<id>. If a group is empty, say "None". End with the
   total number of hosts checked and how many you couldn't check, and why.
```

If you'd rather get the report as a direct message, change the last setting to your name and ask for a DM in step 7.

## Step 4: Set the schedule

Presets cover hourly, daily, and weekly runs. For a monthly or quarterly run, use a cron expression:

1. Open the task, open the menu next to its name, and select **Edit**.
2. In the **Trigger** row, open the schedule and select **Custom**.
3. Enter a cron expression and click **Save changes**.

| How often | Cron expression |
|:--|:--|
| Monthly, on the 1st at 9:17 AM Eastern | `CRON_TZ=America/New_York 17 9 1 * *` |
| Quarterly, on the 1st of January, April, July, and October | `CRON_TZ=America/New_York 17 9 1 1,4,7,10 *` |
| Every Monday at 9:17 AM Eastern | `CRON_TZ=America/New_York 17 9 * * 1` |

Change the time zone to yours. Without the `CRON_TZ=` prefix, the hours are in UTC.

## Verify

1. On the task's page, click **Run now**.
2. Open the run from the **History** list and read what Claude did. Check that it fetched every page of hosts and didn't get a `403` from Fleet.
3. Check your Slack channel for the report.
4. Spot-check one host in each group in the Fleet UI. Make sure its last check-in and owner match the report.

## Unenroll a device

When you decide a device should go, unenroll it before you delete its host. A deleted host with fleetd still installed re-enrolls on its next check-in.

1. If the device is in your hands, on the host's details page select **Actions > Turn off MDM**, then [uninstall fleetd](https://fleetdm.com/guides/how-to-uninstall-fleetd).
2. If the device is missing and its owner is gone (group A), [lock or wipe it](https://fleetdm.com/guides/lock-wipe-hosts) first.
3. Delete the host from **Hosts** in the Fleet UI. It no longer counts toward your license.

> **Note:** Remove the device from Apple Business or Windows Autopilot too, if it's there. Otherwise, it enrolls again the next time someone sets it up.

## Troubleshoot

**The report says Fleet returned a `403`**

The API-only user can only call List hosts. Check that the prompt calls `GET /api/v1/fleet/hosts` and nothing else, and that the user has the **Observer** role.

**The run can't reach the Fleet server**

Check that your Fleet server's host is in the environment's **Allowed domains** and in the network secret's **Allowed websites**. Enter the host only, without `https://`.

**Every owner shows "no access" for Calendar**

Your Google account can't see coworkers' calendars. Ask your Google Workspace admin to share at least free/busy information within your organization.

**Many hosts land in "No owner"**

Fleet has no email for them. Connect an IdP so Fleet can map users to hosts, or set each host's email with the [Update human-device mapping](https://fleetdm.com/docs/rest-api/rest-api#update-human-device-mapping) API endpoint.

**People who left still show as active**

Their Slack account is still active. Deactivate Slack accounts during offboarding so this task, and everything else, can tell they're gone.

## Further reading

- [Claude Code scheduled tasks](https://code.claude.com/docs/en/routines)
- [Claude Code cloud environments](https://code.claude.com/docs/en/cloud-environments)
- [Create an API-only user](https://fleetdm.com/guides/fleetctl#create-api-only-user)
- [Build DEX dashboards with Fleet and Claude](https://fleetdm.com/guides/build-dex-dashboards-with-fleet-and-claude)

<meta name="articleTitle" value="Find unused devices with Fleet and Claude">
<meta name="authorFullName" value="[author name]">
<meta name="authorGitHubUsername" value="[github username]">
<meta name="publishedOn" value="[YYYY-MM-DD]">
<meta name="category" value="guides">
<meta name="description" value="Run a monthly Claude task that checks Fleet, Slack, and Google Calendar for devices to unenroll, to cut license costs and catch offboarding gaps.">
