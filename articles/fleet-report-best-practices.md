# Ask better questions: Fleet report best practices

A good report answers one question, returns a small result, and runs only on the hosts that need it. The tips below come from patterns we see in customer environments. They’ll help you get useful data without putting extra load on your hosts.

```mermaid
graph TD;
    q1{"Is the answer yes or no?"} -- Yes --> policy["Use a policy"];
    q1 -- No --> q2{"Already answered in Fleet?"};
    q2 -- Yes --> existing["Use the existing report or host data"];
    q2 -- No --> q3{"A quick, one-time question?"};
    q3 -- Yes --> live["Run a live report (interval: 0)"];
    q3 -- No --> schedule["Schedule a report (see below):<br>test live, set platform and labels,<br>and start with a 6-hour interval"];
    schedule --> q4{"Who needs the results?"};
    q4 -- "People in Fleet" --> fleet["Snapshot, cache results,<br>automations off"];
    q4 -- "A SIEM or data lake" --> siem["Automations on, differential,<br>caching off"];
    q4 -- "Both" --> both["Snapshot, automations on,<br>caching on"];
```

A policy, an existing report, or a live report answers most questions. Schedule a new report when you need data over time.

## Prerequisites

- The Maintainer or Admin role, globally or on the fleet, to create and edit reports. GitOps users manage reports in YAML instead. See [role-based access](https://fleetdm.com/guides/role-based-access).
- Fleet Premium, to target reports with labels.
- The Admin role, to change `server_settings.report_cap`.

## Start with a question

Write down the question before you write any SQL. “Which Macs have a local admin other than IT?” leads to a better report than “collect user data”.

- If the answer is yes or no, [use a policy instead](https://fleetdm.com/securing/what-are-fleet-policies). Policies handle pass/fail checks and are easier to act on.
- Check what already exists before you add a report. If another report or Fleet’s built-in host data (like software inventory) already answers the question, use that. Every duplicate adds load on hosts and splits the same data across two places. A second report is worth it only with a clear reason, like sending the same data to a different destination.

## Name and describe reports clearly

A clear name and description help the next person understand a report and decide whether it’s still needed.

- Name the data, not the project. “Local administrators (macOS)” still makes sense a year from now. “Security audit query” doesn’t.
- Use a consistent pattern, like the data first and the platform in parentheses. Consistent names are easier to scan and sort in the Fleet UI.
- Keep names stable. The name shows up in your log destination, so renaming a report breaks searches and alerts built on it.
- Use the `description` to say what one row means, who uses the data, and why the report exists. For example: “One row per admin user. Used by Security for quarterly access reviews”.

## Test live before you schedule

Run every new report [live on a few hosts](https://fleetdm.com/guides/get-current-telemetry-from-your-devices-with-live-queries) first. It takes a minute and catches most problems before they reach every host.

- Check the row count. If a host returns more rows than you expected, find out why before you schedule it.
- Include a column that tells rows apart, like `username` or `path`. Joins on `users` return one row per user, and joins on `logged_in_users` return one row per session (its user column is `user`). Without an identifier, those rows look like duplicates.
- Select only the columns you need. Skip `SELECT *`.
- If a scheduled report suddenly goes quiet, run it live again. New osquery versions sometimes remove or rename tables. A live run shows a “no such table” error right away.

## Keep live reports for quick questions

[Live reports answer](https://fleetdm.com/guides/get-current-telemetry-from-your-devices-with-live-queries) “what’s true right now?” They aren’t a replacement for a schedule.

- Set `interval: 0` for reports you only run on demand.
- Expect answers only from online hosts, and give them a few seconds.
- Leave `observer_can_run: false` unless observers need on-demand results. Live reports hit every online host they target.

## Keep hosts running smoothly

A scheduled report runs on every targeted host, over and over. If osquery uses too much CPU or memory while a report runs, [the osquery watchdog restarts osquery](https://fleetdm.com/guides/osquery-watchdog) and disables that report on that host for a day.

- Don’t scan large directories. A [recursive wildcard](https://osquery.readthedocs.io/en/stable/deployment/file-integrity-monitoring/) like `/Users/%%` in the `file` or `hash` tables can walk millions of files. Point at the exact folder instead, like `/Users/%/Library/LaunchAgents/%.plist`.
- Hash as few files as possible. Filter the `file` table first, then hash what’s left.
- Check the performance impact in the Fleet UI after a report has run for a while. If it says “considerable” or “excessive”, narrow the query or the targeting.
- If a report keeps getting disabled, look for a pattern across hosts. The watchdog measures all of osquery, not one report, and disables whichever report was running when it stepped in. One hit doesn’t always mean that report is the culprit.
- Add new reports a few at a time. If CPU, memory, or database load goes up, you’ll know which report caused it. Adding many at once makes that hard to untangle, especially since the watchdog can blame a report that didn't cause the load.
- For a closer look before rollout, try osquery’s [performance profiling tools](https://osquery.readthedocs.io/en/stable/deployment/performance-safety/). The `profile.py` script in the osquery repo estimates a report’s CPU and memory use. After rollout, run `SELECT * FROM osquery_schedule` on a host to see per-report stats like `wall_time_ms`, `user_time`, and `average_memory`.

## Target only the hosts that need it

Every extra host adds load and noise. Start narrow and widen later.

- Always set `platform`. A macOS-only report has no reason to run on Windows.
- Set `min_osquery_version` when you use a newer table or column, so older hosts skip the report instead of erroring.
- [Use labels](https://fleetdm.com/guides/managing-labels-in-fleet) (Fleet Premium) to scope by role or team. `labels_include_any` is the usual choice. Use `labels_include_all` when a host must match every label.
- Roll out heavy or new reports to a small test label first.

## Pick an interval your hosts can keep up with

Match the interval to how often the data changes and how quickly someone needs to act on a change. For most data, that’s every 6 hours (`interval: 21600`).

> **Note:** Intervals count host uptime, not clock time. Hosts that aren’t on 24/7, like laptops and workstations that sleep at night, fall behind long schedules.

- Data that changes fast and that someone acts on quickly, like a security signal: 5 to 60 minutes.
- Data that changes now and then, like installed software or local admins: 6 to 12 hours. A 24-hour interval can take 3 to 5 days to report on hosts that aren’t always on.
- Data that rarely changes: still 6 to 12 hours, cached in Fleet, rather than a schedule weeks apart. Hosts that sleep or restart often may rarely reach a long interval.
- Reports can’t run at a set time of day. To see when a host last ran one, run `SELECT name, interval, last_executed FROM osquery_schedule` as a live report.

## Decide who needs the results

Think about who uses the results and how long they need them. That sets `discard_data`, `automations_enabled`, and `logging`.

| If people need… | Do this |
| --- | --- |
| The current state, in the Fleet UI or API | Cache in Fleet (`discard_data: false`, `logging: snapshot`), automations off |
| History, alerts, or analysis in a SIEM or data lake | Automations on, `discard_data: true` |
| Both | Automations on, `discard_data: false`, `logging: snapshot` |

> **Note:** Fleet caches results only for `snapshot` reports. With `differential` logging, Fleet ignores **Store data**, and a differential report with automations off doesn’t run at all.

- Set up [a log destination](https://fleetdm.com/guides/log-destinations) before you turn on automations. Otherwise, the Fleet server writes results to a local file (`/tmp/osquery_result` by default). That file isn’t rotated unless you turn on `filesystem_enable_log_rotation`.
- Do several reports join the same table for an identifier, like serial number? Consider adding it as [a decorator](https://fleetdm.com/docs/configuration/agent-configuration#decorators) in `agent_options` instead. Decorators add their values to every scheduled report’s log output, so each report stays focused on its own question. Keep the list short, since every decoration adds to every log line.
- Turn off caching when no one browses the results in Fleet. It saves database load.

> **Warning:** Hosts keep a local copy of every scheduled report’s results, even when automations are off. Set [`logger_rotate`](https://osquery.readthedocs.io/en/stable/installation/cli-flags/) in your agent options so those files don’t fill up local disks.

### Know the cache limits

If you cache results in Fleet, aim for one row per host. Fleet caps how much it stores, and a report that returns many rows per host fills up fast.

| Limit | What happens when you hit it |
| --- | --- |
| Rows per report: your host count, or 1,000 if you have fewer hosts | Fleet clips the report. Hosts already in it keep updating, but Fleet stops adding new hosts. |
| 1,000 rows per host | Fleet doesn’t store that host’s result and keeps its previous one, if any. |
| 512 KB per host | Fleet doesn’t store that host’s result, and the report shows no data for it. |

> **Warning:** If a host returns more than 1,000 rows, Fleet doesn’t store its result and doesn’t mark the report as clipped. If it’s the host’s first result, the host doesn’t appear in the report at all.

- Admins can raise the 1,000-row report minimum with [`server_settings.report_cap`](https://fleetdm.com/docs/rest-api/rest-api#server-settings). It doesn’t change the per-host limits. If you raise it, turn on caching for one report at a time and watch your database load.
- To start a clipped report fresh, uncheck **Store data** in the report’s **Advanced options**, save, then check it and save again.
- Need every row from a large result? Run a live report, which isn’t limited, or send the data to your log destination.

### Choose snapshot or differential logging

For results headed to automations, `differential` is usually a good place to start. It [sends only what changed](https://osquery.readthedocs.io/en/stable/deployment/logging/), which keeps volume down and makes changes easy to spot. `snapshot` is the better fit when your destination needs the full picture on every run.

- `snapshot`
  - Sends: The full result, every run.
  - Use when: Results are small and your destination needs the full picture each time.
  - Watch out for: Volume adds up: rows × hosts × runs.
- `differential`
  - Sends: Only rows added or removed since the last run.
  - Use when: You alert on or track change.
  - Watch out for: Each added or removed row is its own log line. Without an identifying column, these look like duplicates. The first run sends every row as “added”, with a `counter` of 0, so you can filter those rows out.
- `differential_ignore_removals`
  - Sends: Only rows added since the last run.
  - Use when: You track event-style data, where only new rows matter.

## Manage reports with GitOps

If you manage Fleet with GitOps, reports live in the [`reports` section](https://fleetdm.com/docs/configuration/yaml-files#reports) of your YAML.

### Organize report files

Once you have more than a handful of reports, move them out of `default.yml` into files in `lib/`. Smaller files are easier to review and faster to apply.

- Group reports by topic or audience, like `lib/macos-security.reports.yml`.
- Use `paths` [with a glob](https://fleetdm.com/docs/configuration/yaml-files#tips) to pick up a whole folder. Paths are relative to the file you’re editing, so use `./lib/` from `default.yml` and `../lib/` from a file in `fleets/`.
- Set labels on each report inside the file. Fleet ignores labels set on a `path` or `paths` entry.
- Don’t let a glob match a file you also list with `path`. Fleet reads that file twice and fails with a `duplicate report names` error.

```yaml
# default.yml
reports:
  - paths: ./lib/*.reports.yml
```

```yaml
# lib/macos-security.reports.yml
- name: Local administrators (macOS)
  query: SELECT u.username FROM users u JOIN user_groups ug USING (uid) WHERE ug.gid = 80;
  platform: darwin
  interval: 21600
  labels_include_any:
    - Workstations
```

### Review reports in pull requests

Add this checklist to your pull request template, so every new report gets the same check. Keep each pull request to a few new reports. If load goes up after a GitOps run, you’ll know which change caused it.

```markdown
- [ ] The report answers one clear question (and isn't a yes/no check better suited to a policy)
- [ ] No existing report or built-in host data already answers the question
- [ ] The name follows your naming pattern, and the description says what one row means, who uses the data, and why
- [ ] The report was tested live, and the row count looks right
- [ ] Results include a column that tells rows apart
- [ ] No recursive scans of large directories
- [ ] This PR adds only a few new reports, so any load change is easy to trace
- [ ] The platform is set, and labels limit the report to the hosts that need it
- [ ] The interval matches how often the data changes (6 to 12 hours for most data)
- [ ] Shared identifiers (like serial number) come from decorators, not repeated joins, where that makes sense
- [ ] Someone knows where the data goes: cached, automations, or both
```

## Troubleshooting

These issues come up often in support conversations.

### Timing

**Results take days to arrive**

The report has a 24-hour interval, and hosts that aren’t always on fall behind it. Use a 6- or 12-hour interval.

**A report never seems to run**

The interval is a month or longer. Intervals count osquery uptime, so hosts that sleep or restart often may rarely reach it. Cache results on a short interval and pull them when you need them.

### Missing or unexpected data

**A report suddenly stops returning data**

A new osquery version removed or renamed a table the report uses. Run it as a live report to see the error, then update the query or set `min_osquery_version`.

**A host is missing from a cached report, or shows no data**

The host returned more than 1,000 rows or 512 KB, or the report hit its row limit. Return fewer rows per host, or send the data to your log destination instead.

**Rows look like duplicates in your logs**

The report joins `users` without a column that tells rows apart. Add `username` or `path` to the results.

**Searches or alerts in your log destination stop matching**

Someone renamed the report, which changes its name in every log line. Keep report names stable. If you do rename one, update your saved searches and alerts.

### Load and logs

**The watchdog keeps stopping a report**

The report scans a home or system folder recursively. Target the exact folder or file.

**Log files fill up local disks**

Hosts keep a local copy of every scheduled report’s results, and nothing rotates them. Set `logger_rotate` in your agent options.

**Log volume is much higher than expected**

A large snapshot report runs on a short interval. Use differential logging, or a longer interval.

**Database load climbs after you add reports**

Fleet is caching results for reports no one browses, or `report_cap` was raised. Turn off caching for reports that only feed your log destination, and add new reports a few at a time.

**No one acts on a report’s data**

The report answers a yes/no question. Use a policy instead.

## Further reading

- [YAML files: reports](https://fleetdm.com/docs/configuration/yaml-files#reports)
- [Create report API parameters](https://fleetdm.com/docs/rest-api/rest-api#create-report)
- [Reports guide](https://fleetdm.com/guides/reports)
- [Convert osquery packs to Fleet reports](https://fleetdm.com/guides/convert-osquery-packs-to-fleet-reports)

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="rynsatterlee">
<meta name="authorFullName" value="Ryn Satterlee">
<meta name="publishedOn" value="2026-12-16">
<meta name="articleTitle" value="Ask better questions: Fleet report best practices">
<meta name="description" value="Write Fleet reports that answer one question, keep hosts running smoothly, and send data where it's needed.">
