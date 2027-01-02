# Activity driver

Runs a load-test instance's admin workload all day: the action specs in `../scenarios`, each as a Poisson arrival
stream at its rate, shaped by a business-hours curve, and watches the instance with the check specs. It writes one
JSON line per action and per check reading to stdout (and `-events`), so server metrics can be sliced by what was
running.

```sh
go build -o driver ./tools/loadtest/qa/driver

# What the schedule would do over a day, without calling Fleet:
./driver -scenarios tools/loadtest/qa/scenarios -profile ~/private/profile.yaml -dry_run 24h

# Each spec once, in order, then exit (checks read one window each):
FLEET_DRIVER_TOKEN=... ./driver -fleet_url https://fleet.example.com -scenarios tools/loadtest/qa/scenarios -once

# The workload, until interrupted:
FLEET_DRIVER_TOKEN=... ./driver -fleet_url https://fleet.example.com -scenarios tools/loadtest/qa/scenarios \
  -profile ~/private/profile.yaml -events events.jsonl -stop_file STOP -on_trip 'notify.sh'

# Per action: runs, verdicts, success rate, p50/p95/max over the last day:
./driver -summary events.jsonl -since 24h
```

The token is an admin API token, read from `$FLEET_DRIVER_TOKEN` (`-token_env` to change the variable).

## Rates and the profile

Each spec has `rate: {start: <guess>, profile: <key>, share: <0-1>}`. With `-profile`, the driver uses the
profile's rate for the key, times its `growth`, times the spec's `share`; without one, or for a key the profile
doesn't have, it uses the start guess. [`../profiles/large-fleet.yaml`](../profiles/large-fleet.yaml) is the
measured activity of a large production deployment, rounded, and is what the load tests run. A profile with exact
customer numbers stays outside the repository: the driver never puts its numbers in events or logs, but the
`-dry_run` table shows them.

```yaml
growth: 1.3                       # target = measured × growth
rates:
  activity.live_query: 100/day    # keys name Fleet activity types
curve:                            # optional; overrides the defaults below field by field
  zones: [America/New_York, America/Chicago, America/Los_Angeles]
  open: 9
  close: 17
  off_hours: 0.05                 # weekday activity outside business hours, relative to business hours
  weekend: 0.1
  busy_hours: [10, 14]            # weekday local hours in the first zone
  busy_x: 3                       # a busy hour runs at 3× the weekday hourly average
```

Curves: `business_hours` (above, normalized so a week averages the spec's rate), `flat`, and `nightly`
(01:00–05:00 in the first zone).

`regions` instead of `zones` makes a global day: each region gets the whole business-hours shape (its zones weighted
equally, busy hours in its first zone) at `weight` (default 1) times the spec's rate, and the regions add up. Three
regions of weight 1 run three times the daily volume, around the clock. `large-fleet.yaml` does this (Americas,
EMEA, APAC): a global customer whose admins in every region act like the measured deployment's.

```yaml
curve:
  regions:
    - zones: [America/New_York, America/Chicago, America/Los_Angeles]
    - zones: [Europe/Berlin, Europe/London, Asia/Dubai]
    - zones: [Asia/Singapore, Asia/Kolkata, Australia/Sydney]
```

## Verbs

| Verb | What it does | `with` |
|---|---|---|
| `live_query` | An ad-hoc live query through the campaign API and the results websocket, waiting until every online target answers | `target: hosts\|all`, `hosts: 1-50`, `timeout: 60s` |
| `users.login` | Logs one of the driver's password users in, loads `/me`, logs out sometimes; with `fail`, a wrong password expecting 401 | `logout: 0.3`, `fail: false` |
| `hosts.idp` | Sets a host's IdP user (`PUT /hosts/{id}/device_mapping`, source `idp`; Premium) | `users: 5000` (distinct emails) |
| `labels.membership` | Adds a host to, or removes one from, one of the driver's manual labels through `POST/DELETE /hosts/{id}/labels`, keeping each label near its size | `route: api`, `labels: 10`, `hosts: 200`, `band: 50`, `prefix` |
| `fleets.agent_options` | Changes one fleet's agent options through `POST /fleets/{id}/agent_options` (one option alternates between two values), the route that writes `edited_agent_options` for a fleet | `option: distributed_tls_max_attempts`, `values: 3,4` |
| `software.uninstall` | Uninstalls a Fleet-managed package from an online host where it's installed | `tries: 10` (hosts to look at) |
| `profiles.resend` | Resends one delivered configuration profile to an online host | `platform: darwin`, `tries: 10` |
| `hosts.transfer` | Moves a few hosts between the listed fleets, so they pick up the other fleet's config | `hosts: 1-20`, `fleets: [names]` |
| `software.install` | Pushes a package that's available and not installed on an online host to it and to other online hosts of its fleet, one install request per host (a host that refuses it is counted, not an error) | `hosts: 1-20`, `tries: 10` |
| `scripts.run` | Runs one of a fleet's saved scripts in a batch (`POST /scripts/run/batch`): on a few online hosts that can run it, or with `target: label` on every host of the fleet in the platform's built-in label (macOS for `.sh`, MS Windows for `.ps1`), skipping fleets with more than 5,000 of them, Fleet's batch limit | `target: hosts\|label`, `hosts: 1-20` |
| `hosts.refetch` | Asks an online host to refetch its vitals | |
| `api.read` | Reads list endpoints as an integration polls them, one path per run in turn: the next page at `per_page`, or with `per_page: 0` the whole list in one response. Rows and bytes are counted as the body streams in | `paths: {path: rows field}`, `per_page: 100`, `skip_while` (a marker file to wait out), `skip_for: 45m` |
| `probes.change` | Swaps the fleets of two probe hosts, or moves one in or out of a label that scopes a report of its fleet | `change: fleet` or `label`, `prefix` |
| `gitops.apply` | A CI run on a GitOps repo: a small real change, then the repo's apply command (see below) | `repo`, `command`, `pause_file`, `busy_file`, `timeout: 45m`, `scripts: 3`, `profiles`, `profiles_glob`, `agent_options`, `agent_option`, `agent_option_values: 3,4`, `global_agent_options_file`, `max_drift: 20`, `labels`, `labels_file`, `label_hosts: 200`, `label_change: 2` |

Verdicts per action: `ok`, `slow` (over `check.request.took`, or a late outcome such as a live query that some
online targets never answered), `broken` (an error), `skipped` (paused, the previous run still going, or nothing
to act on). An arrival that can't run is logged as skipped and not made up later, so a pause never turns into a
burst.

Verbs that first look up what to act on (`software.uninstall` reads hosts' software until it finds an installed
package, `profiles.resend` reads hosts' profiles, `fleets.agent_options` reads the fleet) report the action's own
request in `took_ms` and judge it against the budget; the lookups go in `detail` (`lookups`, `lookup_ms`,
`lookup_max_ms`, and `total_ms` for the whole run).

## GitOps runs

`gitops.apply` works on an operator's GitOps repo (`repo`, usually from an env var, because a real repo holds
private config) and runs `command` in it (for example `fleetctl gitops -f default.yml -f fleets/a.yml ...`). Before
each run it changes a few files. At most `max_drift` (default 20) objects of each kind differ from the original repo:
past that, a run undoes old changes instead of making new ones, so the load stays what the repo describes.

- `scripts` script files (`scripts_glob`, default `lib/*/scripts/*`) get a trailing `# fleet-driver edit <time>`.
- `profiles` macOS profiles, one per directory (`profiles_glob`), get a `<!-- fleet-driver edit <time> -->`
  comment: the checksum changes, so Fleet re-delivers the profile to the fleet's Macs.
- `agent_options` fleet files (`fleets_glob`) alternate one agent option (`agent_option`) between two values, and
  so does `global_agent_options_file` (e.g. `default.yml`) on every run. Only the global change writes an
  `edited_agent_options` activity; a GitOps fleet apply changes a fleet's agent options without one.
- `labels` manual labels in `labels_file` (include it from `default.yml` with `labels: [{path: ...}]`) of about
  `label_hosts` hosts each (UUIDs), with `label_change` hosts swapped on each label every run. Hosts Fleet no longer
  has are dropped and replaced, so a repo whose list went stale fills up again on the first run. This is the GitOps
  route to `edited_label`; give the repo's other manual labels no `hosts` key so GitOps leaves their membership alone.

The wider diff (all off by default; counts are per run):

- `policy_sql` policies get a new leading `/* fleet-driver edit <time> */` comment, so Fleet clears their results.
  Patch policies (`type: patch`) are left alone.
- `policy_scope` label-scoped policies without automations swap `labels_include_any` and `labels_exclude_any`.
- `policy_automation` policies lose their `install_software`/`run_script` automation, or get it back. The detached
  YAML is kept in `.fleet-driver-state.json` in the repo, with the original values of everything else that changed.
- `report_edit` reports get a query comment, an interval one second longer or shorter, or `discard_data` flipped.
- `report_scope` and `software_scope` reports get `labels_include_any`, and packages and Fleet-maintained apps
  `labels_exclude_any`, of one of the driver's GitOps labels, or lose it. Objects that have their own labels are
  left alone.
- Pools of the driver's own objects: `policy_pool` and `report_pool` (in random fleet files, named
  `driver-gitops-policy-`/`driver-gitops-report-<time>`), `script_pool` and `profile_pool` (files
  `fleet-driver-pool-<time>` in the scripts and profile folders, so every fleet that lists the folder gets them), and
  `dynamic_labels` in the labels file. Each run adds `pool_churn` (dynamic labels: `dynamic_label_churn`, both
  default 1) and deletes the oldest past the pool's size; a size of 0 deletes them all.

The fleet files are rewritten by a YAML encoder on the first edit (same content, its formatting). A task that restarts
unpacks the original repo again, so its first apply undoes every edit at once: up to `max_drift` of each kind.

`pause_file` skips a run while it exists; `busy_file` exists while a run is going. A non-zero exit is `broken`, logged
with the output's `Error:` lines and the `--- <name>` header before each, and only a gateway error (502-504) counts
toward the broken-actions trip.

## Objects the driver owns

It creates them on first use and reuses them after:

- `-users` password users, `<user_prefix>NNN@example.com` (default `driver-user-`), with mixed global roles. The
  passwords are kept only in `-state_dir` (default `~/.fleet-driver/<fleet host>/users.json`, mode 0600) and never
  logged; a pool user whose password the state file doesn't have is deleted and created again.
- Manual labels `<prefix>NN` (default `driver-api-label-`). If GitOps owns the instance's global labels, list them
  in `default.yml` without a `hosts` key, so GitOps keeps them and leaves their membership to the driver.
- With `-probe_fleets`, one Linux host per listed fleet, `driver-probe-N` (see Probe hosts). A restarted driver enrolls
  the same hosts again.

To clean up, delete the users, labels and hosts with those prefixes.

## Probe hosts

`-probe_fleets "Fleet A,Fleet B"` enrolls one host in each listed fleet, with the fleet's own enroll secret, to see what
Fleet serves an agent. A probe host asks for its osquery config once a minute the way osquery does: it sends the ETag
of the config it holds, and keeps that config when Fleet answers that it's unchanged. `config.staleness` compares what it
holds with what the admin API says about its fleet, its labels, the agent options and the reports, and is the age of
the oldest difference. A host that can't get a config is still compared, by the one it holds. Each report and the agent
options have their own clock, which starts over when the API's value changes again.

`reverted` in the reading counts items that were right a minute ago and are out of date again without an edit. After an edit
that can be Fleet's caches: each server keeps its own for up to a minute, so a host can get the new config, the old one,
and the new one again. The budget leaves room for it.

List a fleet whose reports are scoped to labels and one whose reports aren't: Fleet caches the config per host for the
first and per fleet for the second. GitOps runs put each probe host in half of the driver's labels and change
`label_change` of them every run, and `probes.change` moves the hosts between their fleets and in and out of those labels.

The hosts count as online, answer live queries with no rows, and report nothing else (no details, software or
policies). The driver's other actions never pick them. Only one driver per Fleet server can use them.

## Checks

`kind: check` specs (in `../scenarios/checks`) watch a metric all the time: every `every` (default: the window), the
driver reads the last `window` and compares it with `budget` (`<= 2s`, `< 60%`, `== 0`). `breach` windows over budget
in a row hold a breach: with `trip: true` it trips the workload (below), otherwise it's a warning in the log. A metric
without a budget is only recorded. Every reading is a `kind: check` event with the value and the window, and checks keep
reading while the workload is paused, so recovery is on record too.

```yaml
kind: check
id: C-HOST-01
title: Host check-ins stay fast
metrics:
  - {metric: host.distributed_write.p99, window: 5m, budget: "<= 2s", breach: 3}
  - {metric: checkin.errors, window: 5m}
```

FORMAT.md's single-metric shape (`metric`, `window`, `budget`, `breach` at the top) works too; invariant checks
(`compare`) and relative budgets (trailing baselines) aren't run yet.

| Metric | Unit | Source |
|---|---|---|
| `healthz.p99` | seconds | the driver's own `/healthz` readings, one a minute |
| `hosts.online_drop` | percent | online hosts below their highest count in the window (`/host_summary`) |
| `config.staleness` | seconds | how long a probe host has held osquery config the API says is out of date (needs `-probe_fleets`) |
| `fleet.memory.max`, `fleet.cpu.max` | percent | ECS service metrics, highest minute |
| `fleet.tasks_missing` | count | the Fleet service's desired minus running tasks |
| `fleet.task_stops` | count | Fleet tasks stopped in the window, with their reasons |
| `alb.5xx_pct` | percent | the device load balancer's 5xx (targets' and its own) per request |
| `writer.cpu`, `reader.cpu` | percent | Aurora CPU by role, window average |
| `host.distributed_write.p99`, `osquery.config.p99`, `orbit.config.p99` | seconds | Fleet's request log (`took`), through Logs Insights |
| `checkin.errors` | count | the busiest minute's `context canceled` errors in Fleet's log |

Every metric but the first three reads AWS, so it needs `-lt fleet-<workspace>` (the load-test terraform names the ECS
cluster, the Aurora cluster and the log group after it) and credentials from the default chain that can read ECS,
CloudWatch metrics and Logs Insights; without `-lt` those metrics are dropped at start. The log-based metrics cost a
few cents a day in Logs Insights scans at 10k hosts.

## Pausing and trips

While the `-stop_file` exists, every arrival is skipped. The driver creates the file on a trip and runs `-on_trip`
once (with `DRIVER_TRIP_REASON` in its environment). It trips on Fleet's own symptoms:

- `/healthz` failing or taking 2 s or more 3 minutes in a row;
- 10 of the last 20 actions getting a 5xx or no response;
- a check metric with `trip: true` whose breach holds.

After its own trip, the driver resumes by itself once Fleet has been healthy for `-auto_resume` (default 30m): every
healthz reading OK and under 2 s, and no check with `trip: true` over budget. It removes the marker only if it still
holds the line the trip wrote, so to keep the workload paused, write your own reason over it. More than
`-auto_resume_trips` (default 3) trips within 24 hours means the workload may be what breaks Fleet, so the next trip
waits for a person; a person removing the marker starts the count over. `-auto_resume 0` turns it off: only removing
the marker resumes.

AWS replaces ECS tasks for its own maintenance, and a replaced `osquery_perf` task takes its simulated hosts offline
until their ramp ends. So when `hosts.online_drop` trips, the driver (with `-lt`) looks for `osquery_perf` tasks that
stopped in the window. If the drop is no more than their share of the hosts plus the budget, the notification names
them and ECS's reason, and the trip doesn't count toward `-auto_resume_trips`. A bigger drop counts as Fleet's, and so
does any other wire that fires during that pause: it's counted and posted like any trip.

A wire that fires while the workload is already paused by someone else's marker (a redeploy, say) doesn't trip: it's
one `warn` event, with no `-on_trip` run and no notification. With `-notify_url_env`, a trip posts its reason and
whether it will resume by itself, and the resume after it (by itself or by hand) posts too.

A request that gets no response at all counts against Fleet only while `-net_probe_url` (a non-Fleet URL) answers:
when the driver's own machine has no network (a laptop asleep or off the network), healthz readings aren't counted and
failed actions are logged as skipped ("driver offline"). A gap of more than three healthz intervals (the machine slept)
resets the healthz streak, and both are `warn` events.

Database load alone doesn't trip it. Watch that separately: a busy reader during a vulnerabilities run is normal at
a large population.
