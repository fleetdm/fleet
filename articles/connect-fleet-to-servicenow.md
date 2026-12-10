# Connect Fleet to ServiceNow

_Available in Fleet Premium._

> **Coming soon:** The ServiceNow integration is planned for [Fleet 5.2.0](https://github.com/fleetdm/fleet/issues/38864). Some fields in this guide depend on other features that are also coming soon. See [What's available and what's coming soon](#whats-available-and-whats-coming-soon).

Fleet can sync host vitals (hardware, end user, and software inventory) to ServiceNow so your configuration management database (CMDB) and software asset management (SAM) records stay current without a custom integration.

This guide covers:

- [What's available and what's coming soon](#whats-available-and-whats-coming-soon)
- [How the integration works](#how-the-integration-works)
- [Prepare ServiceNow](#prepare-servicenow)
- [Run alongside an existing integration](#run-alongside-an-existing-integration)
- [Computers](#computers)
- [End user (Assigned to)](#end-user-assigned-to)
- [Software installations](#software-installations)
- [Sync schedule and host lifecycle](#sync-schedule-and-host-lifecycle)
- [Field mapping reference](#field-mapping-reference)

## What's available and what's coming soon

| Feature | Status | Tracking issue |
| --- | --- | --- |
| ServiceNow integration for macOS, Windows, and Linux hosts (computers, end users, and software installations) | Coming soon in Fleet 5.2.0 | [#38864](https://github.com/fleetdm/fleet/issues/38864) |
| iPhones, iPads, and Android hosts in the ServiceNow integration | Coming soon | [#61439](https://github.com/fleetdm/fleet/issues/61439) |
| Software publisher on every platform, shown in Fleet's UI, API, and CSV export | Coming soon in Fleet 5.2.0 | [#54914](https://github.com/fleetdm/fleet/issues/54914) |
| Software install date (or "first seen" date) for each software item on each host | Coming soon in Fleet 5.2.0 | [#54912](https://github.com/fleetdm/fleet/issues/54912) |
| Collect the end user's IdP information when they sign in to Fleet Desktop | Coming soon in Fleet 5.3.0 | [#51472](https://github.com/fleetdm/fleet/issues/51472) |
| IdP username used to match end users | Available now | |

Until publisher and install date ship, the integration leaves those ServiceNow fields blank (or partially filled) instead of guessing. Learn more in [Software installations](#software-installations).

## How the integration works

In Fleet, head to **Settings > Integrations > Asset management**, select **Add tool**, choose **ServiceNow**, and enter your ServiceNow instance URL and API key, the same way you connect Fleet's other integrations. Fleet tests the connection when you save. To change the URL later, enter the API key again.

Fleet syncs host vitals for macOS, Windows, and Linux hosts in every fleet. iPhones, iPads, and Android hosts are coming soon ([#61439](https://github.com/fleetdm/fleet/issues/61439)). Fleet syncs every hour. The first sync sends all hosts and software. After that, each sync sends only what changed. If a sync fails, Fleet records an activity. Learn more in [Sync schedule and host lifecycle](#sync-schedule-and-host-lifecycle).

Fleet writes every record through ServiceNow's [Identification and Reconciliation Engine (IRE)](https://www.servicenow.com/docs/csh?topicname=identification-reconciliation.html) with **Fleet** as the discovery source. IRE matches Fleet's data to existing configuration items (CIs) instead of creating duplicates. A CI is ServiceNow's record for a computer, software install, or other asset. IRE also lets Fleet run alongside other discovery sources such as SCCM, Intune, or Jamf.

## Prepare ServiceNow

Before you connect Fleet, a ServiceNow admin should complete these steps. Fleet uses the exact table and field names in this guide. There's no field mapping setting.

1. **Create a discovery source** named `Fleet`. In ServiceNow, open **All**, enter `sys_choice.list`, and select **New**. Set **Table** to `Configuration Item [cmdb_ci]`, **Element** to `discovery_source`, **Label** to `Fleet`, and **Value** to `Fleet`. Without it, ServiceNow rejects every record Fleet sends.
2. **Check that the identification rule for computers** includes serial number. ServiceNow's default rule does. The first time Fleet sends a host, ServiceNow uses this rule to match it to an existing computer. Fleet sends the serial number with its type, so rules that match on the Serial Number table (`cmdb_serial_number`) work too. After the first sync, ServiceNow matches the host by its hardware UUID, which Fleet sends with every record. You don't need to change your identification rules for Fleet.
3. **Create an integration user and API key.**
    1. Create a user for Fleet (for example, `fleet.integration`) and set **Identity type** to **Machine**. On older ServiceNow releases, select **Web service access only** instead. Assign the `sam_developer` role. Fleet needs it to delete the records of uninstalled software. If you don't use ServiceNow Software Asset Management (SAM), assign `itil` instead.
    2. Head to **All > System Web Services > API Access Policies > Inbound Authentication Profiles**, select **New**, then **Create API Key authentication profiles**. Name it and choose the **x-sn-apikey: Auth Header** auth parameter.
    3. Head to **All > System Web Services > API Access Policies > REST API Key**, select **New**, choose the user, and submit. Reopen the record and copy the **Token**. This is the API key you'll enter in Fleet.
    4. Head to **All > System Web Services > REST API Access Policies** and create two policies: one for the **Identification and Reconciliation** API and one for the **Table API**. In each, leave **Global** unselected, select the **Apply to all** options, and add the profile from the second step.
    5. If other integrations already call the Table API, add their authentication profiles to the Table API policy so they keep working.

> **Warning:** Hosts with no serial number are matched by your other identification rules the first time. With ServiceNow's default rules, a host can match an existing computer that has the same name.

> **Note:** Fleet checks for the `Fleet` discovery source when you save the connection. With the `itil` role alone, the integration user can't read choice lists, so Fleet skips the check. A missing discovery source then shows up as a failed first sync.

## Run alongside an existing integration

If you already sync Fleet data to ServiceNow with your own integration, you can move to Fleet's integration without losing data.

- **Nothing changes until you turn it on.** Fleet doesn't write to ServiceNow until you add ServiceNow under **Settings > Integrations > Asset management**.
- **Existing CIs are updated, not duplicated.** IRE matches Fleet's records to your existing computers by serial number, so the CIs your integration created are updated in place. Fleet only sends the fields in the [field mapping reference](#field-mapping-reference), and only when it has a value, so fields like the asset tag are left as they are. The CI's **Discovery source** changes to `Fleet`, because ServiceNow shows the source that wrote last.
- **Existing software installation records are updated, not duplicated.** If your integration already created a record for the same computer, name, and version, Fleet updates that record, and its discovery source changes to `Fleet`.
- **Both integrations can run at once.** Each writes with its own discovery source. Use IRE [reconciliation rules](https://www.servicenow.com/docs/csh?topicname=reconciliation-rules.html) to decide which source owns each field while you compare results.

To switch over:

1. Complete [Prepare ServiceNow](#prepare-servicenow).
2. Add ServiceNow in Fleet and let it sync for at least one cycle (one hour).
3. Compare a sample of computers and software installation records written by both sources.
4. Set reconciliation rules so the `Fleet` discovery source is authoritative for the fields Fleet sends.
5. Turn off your own integration.
6. Optional: delete the software installation records your integration left behind. After Fleet's first sync, the records your integration created for software that's still installed have `Fleet` as their discovery source. The ones that still have another discovery source are for software Fleet doesn't report as installed. Don't delete by creator alone, because the records Fleet took over keep your integration's user as their creator.

## Computers

Fleet writes one computer record (`cmdb_ci_computer`) per macOS, Windows, and Linux host, using data from the [Get host](https://fleetdm.com/docs/rest-api/rest-api#get-host) API endpoint. A host that matches an existing CI keeps that CI's class, so a Linux server stays a Linux server. New Linux and Windows Server hosts are created as computers. iPhones, iPads, and Android hosts are coming soon ([#61439](https://github.com/fleetdm/fleet/issues/61439)).

The first time Fleet sends a host, ServiceNow matches it to an existing computer with your identification rules, by serial number in the default rules. After that, ServiceNow matches the host by its hardware UUID. Blank or placeholder serial numbers (common on virtual machines) aren't used for matching.

Fleet doesn't set the manufacturer, hardware model, or department. A computer that already has them keeps them. A computer that Fleet creates shows ServiceNow's `Unknown` model until you set one.

See every field in the [field mapping reference](#field-mapping-reference).

## End user (Assigned to)

Fleet sets **Assigned to** by matching the host's IdP username to a ServiceNow user's email (`sys_user.email`), ignoring capitalization. Requires [IdP host vitals](https://fleetdm.com/guides/foreign-vitals-map-idp-users-to-hosts). If there's no match, **Assigned to** is left unchanged. Fleet never clears it.

To improve match rates:

- **Use IdP host vitals (best practice).** Fleet collects the IdP username when an end user authenticates during enrollment, and on Windows hosts joined to Microsoft Entra ID. Coming soon in Fleet 5.3.0, Fleet will also collect it when an end user signs in to Fleet Desktop ([#51472](https://github.com/fleetdm/fleet/issues/51472)). Fleet only fills in IdP information when none exists, and never collects it from an admin previewing an end user's **My device** page.
- **Backfill hosts that enrolled before you required IdP authentication.** On the **Host details** page, add the end user's IdP username.
- **Check that IdP usernames are email addresses.** Fleet compares the IdP username to the email in ServiceNow. With Microsoft Entra ID, the username is the user principal name (UPN), which can differ from the user's mail address.

## Software installations

Fleet writes one software installation record per software version installed on each host, using data from the [Get host's software](https://fleetdm.com/docs/rest-api/rest-api#get-hosts-software) API endpoint. Fleet writes to the software installation table (`cmdb_sam_sw_install`), which requires ServiceNow SAM. If your instance doesn't have SAM, Fleet syncs computers and skips software. With SAM Professional, normalization matches or creates the discovery model from the name, version, and publisher.

ServiceNow identifies an installation by its name and version on a computer. If two inventory items on a host have the same name and version, they become one record.

Two fields are limited until other features ship:

- **Publisher:** Today, Fleet collects the publisher for Windows apps, RPM packages, and VS Code extensions. On macOS, Fleet collects the Apple Developer Team ID, not the publisher name, and doesn't send it to ServiceNow. Publisher isn't available for DEB packages or ChromeOS. Publisher on more platforms is coming soon in Fleet 5.2.0 ([#54914](https://github.com/fleetdm/fleet/issues/54914)).
- **Install date:** Today, Fleet doesn't collect install dates for software inventory, so `install_date` is left blank instead of guessed. Install date (or the date Fleet first saw the software) is coming soon in Fleet 5.2.0 ([#54912](https://github.com/fleetdm/fleet/issues/54912)).

Learn which software Fleet collects on each platform in the [software inventory reference](https://fleetdm.com/guides/software-inventory-reference).

## Sync schedule and host lifecycle

- **Schedule:** Fleet syncs to ServiceNow every hour. Fleet refreshes host vitals on the same interval by default (`FLEET_OSQUERY_DETAIL_UPDATE_INTERVAL`, default `1h`), so ServiceNow is at most about two hours behind the host.
- **Offline hosts:** **Most recent discovery** (`last_discovered`) stops updating. Use it to find stale CIs. It's the time Fleet last saw the host, as of Fleet's last write. Fleet re-sends each online host's computer record at least once a day, so the value can be up to a day behind.
- **Deleted hosts:** When a host is deleted from Fleet, Fleet stops updating its CI but doesn't delete it, so your audit history stays intact. Use your normal CMDB process to retire it.
- **Removed software:** When software is no longer installed, Fleet deletes its installation record. Fleet only deletes records whose discovery source is `Fleet`, so records from other sources are left alone. This requires the `sam_developer` role.
- **Changes only:** The first sync sends all hosts and software. After that, each hourly sync sends only the computers and software installation records that changed since the last successful sync. Every write goes through IRE, so this keeps the load on your ServiceNow instance low. If a sync fails, the next sync catches up on everything that changed since the last success. **Last used** is compared by day, so an app opened many times in one day is updated at most once. Fleet also re-sends each online host's computer record once a day, so **Most recent discovery** stays current.
- **Failed syncs:** If a sync fails, Fleet records a `failed_servicenow_sync` activity in the activity feed with ServiceNow's error response. A sync fails when Fleet can't connect or ServiceNow rejects every record. If ServiceNow rejects only some records, Fleet logs them and retries them on the next sync. To avoid noise, Fleet records the activity once when syncs start failing, not on every hourly run. Fleet records it again only if a sync succeeds and then fails again. Fleet keeps retrying every hour, and the Fleet server logs include details for debugging. To get alerts, [stream activities](https://fleetdm.com/docs/configuration/fleet-server-configuration#activity-enable-audit-log) to your log destination or SIEM.

## Field mapping reference

| Section | Fleet field (API) | ServiceNow field | Role or match | Notes | Availability |
| --- | --- | --- | --- | --- | --- |
| Computers | `hardware_serial` | `serial_number`, and `serial_number` with `serial_number_type` in the Serial Number table (`cmdb_serial_number`) | Identifier for the first match | Sent with its serial number type so IRE can match on serial number and type. Blank or placeholder serials (virtual machines, some Linux hosts) aren't used for matching. | Coming soon (5.2.0) |
| Computers | `uuid` | Fleet's key for the record, stored in ServiceNow's source table (`sys_object_source`) | Identifier after the first sync | ServiceNow matches on this key before your identification rules. | Coming soon (5.2.0) |
| Computers | `computer_name` | `name` | Attribute | | Coming soon (5.2.0) |
| Computers | `hostname` | `fqdn`, and `host_name` on server classes | Attribute | `fqdn` is set when the hostname is a fully qualified name. The computer class has no `host_name` field. | Coming soon (5.2.0) |
| Computers | `platform`, `os_version` | `os`, `os_version` | Attribute | Fleet sends its platform name (for example, `darwin`, `windows`, or `ubuntu`). It isn't one of ServiceNow's default choices for `os`, so ServiceNow shows it as is. | Coming soon (5.2.0) |
| Computers | `primary_ip` | `ip_address` | Attribute | | Coming soon (5.2.0) |
| Computers | `primary_mac` | `mac_address` | Attribute | | Coming soon (5.2.0) |
| Computers | `cpu_brand` | `cpu_type` | Attribute | | Coming soon (5.2.0) |
| Computers | `memory` | `ram` | Attribute | Fleet reports bytes. Converted to MB (divided by 1,048,576). | Coming soon (5.2.0) |
| Computers | `gigs_total_disk_space` | `disk_space` | Attribute | GB. | Coming soon (5.2.0) |
| Computers | `seen_time` | `last_discovered` | Attribute | Use to find stale CIs instead of deleting them. Updated when Fleet writes the host, at least once a day while it's online. | Coming soon (5.2.0) |
| Computers | `end_users[0].idp_username` | `assigned_to` | Reference lookup | Matched as described in [End user (Assigned to)](#end-user-assigned-to). | Coming soon (5.2.0) |
| Software installations | `name` | `display_name` | Attribute | If the name has no visible characters (a few macOS system apps), Fleet sends the bundle identifier instead. | Coming soon (5.2.0) |
| Software installations | `installed_versions[].version` | `version` | Attribute | One record per installed version. | Coming soon (5.2.0) |
| Software installations | The host's computer record | `installed_on` | Reference | | Coming soon (5.2.0) |
| Software installations | `name`, `version`, and publisher | `discovery_model` | Reference lookup | Requires SAM Professional. Its normalization matches or creates the discovery model. | Coming soon (5.2.0) |
| Software installations | `vendor` | `publisher` | Attribute | Windows apps, RPM packages, and VS Code extensions only. More platforms in [#54914](https://github.com/fleetdm/fleet/issues/54914). | Coming soon (5.2.0). Partial until #54914 ships. |
| Software installations | `installed_versions[].installed_paths` | `install_location` | Attribute | The first path in alphanumeric order. ServiceNow keeps the first 100 characters. | Coming soon (5.2.0) |
| Software installations | Not collected yet | `install_date` | Attribute | Left blank until [#54912](https://github.com/fleetdm/fleet/issues/54912) ships. Fleet doesn't guess a date. | Coming soon (5.2.0) |
| Software installations | `installed_versions[].last_opened_at` | `last_used` | Attribute | Reliable on macOS. Approximate on Windows and Linux. Compared by day, so it's updated at most once a day. | Coming soon (5.2.0) |
| Software installations | Present in Fleet's latest inventory | `active` | Attribute | Always `true`. When the software is no longer installed, Fleet deletes the record. | Coming soon (5.2.0) |
| Software installations | `Fleet` | `discovery_source` | Attribute | | Coming soon (5.2.0) |
| Software installations | `detail_updated_at` (host) | `last_scanned` | Attribute | The date Fleet last wrote the record. Not updated while the installation is unchanged. | Coming soon (5.2.0) |
| End user | `end_users[0].idp_username` | `sys_user.email` | Match | Ignores capitalization. Also collected at Fleet Desktop sign-in in Fleet 5.3.0 ([#51472](https://github.com/fleetdm/fleet/issues/51472)). | Coming soon (5.2.0) |
| End user | None | | No match | **Assigned to** is left unchanged. Fleet never clears it. | Coming soon (5.2.0) |

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="noahtalerman">
<meta name="authorFullName" value="Noah Talerman">
<meta name="publishedOn" value="2026-11-11">
<meta name="articleTitle" value="Connect Fleet to ServiceNow">
<meta name="description" value="Sync host vitals, end users, and software inventory from Fleet to ServiceNow, including how to switch from an existing integration.">
