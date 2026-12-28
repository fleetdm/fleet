# Load test metrics

Collect and compare AWS CloudWatch metrics for Fleet load test environments. Use these
scripts to capture a point-in-time synopsis of a running load test and to diff runs
against each other to catch regressions release-over-release.

- `collect-metrics.sh` — discovers a load test environment's AWS resources from its
  Terraform workspace name, pulls CloudWatch metrics averaged over a lookback interval,
  and writes a `.json` data file plus a human-readable `.md` synopsis (with threshold alerts).
  Covers ECS (Fleet server + loadtest containers), RDS writer/readers (including
  Performance Insights top SQL and active sessions), Redis, ALB (avg/p95/p99 latency,
  target and ELB 5xx, request/traffic volume), Fleet server log errors, container
  restart health, [software installer egress](#software-installer-egress) and its estimated
  CDN cost, and [Fleet cron timings](#cron-timings) (each schedule's runs and jobs, and the
  vulnerabilities cron's phases). Each CloudWatch metric records a `data_coverage`
  ratio (fraction of the window with datapoints) so partial-window runs are detectable.
  Each run ends with a verdict: PASS, or FAIL with the thresholds that failed, and the
  exit status is 2 on FAIL.
- `compare-metrics.sh` — diffs two or more runs side by side and flags deltas as
  `ok` / `WARN` / `ALERT`. Count metrics (requests, 5xx, evictions, log errors) are
  normalized to per-hour rates using each run's interval, so runs with different
  lookback windows compare fairly. Grading has per-metric materiality floors —
  large percentage swings on near-zero values are not flagged. Values collected
  with <75% datapoint coverage are marked with `*`. Performance Insights top SQL
  is diffed across runs (matched on the full tokenized statement): new statements
  entering the top-N are flagged `NEW`, and load increases ≥50%/≥100% for an
  existing statement are graded WARN/ALERT. Cron jobs are diffed per job (see
  [Cron timings](#cron-timings)).

## Menus: `metrics.sh`

```bash
./metrics.sh            # menu
./metrics.sh collect    # or jump straight to a flow: collect, compare, show, dashboard
```

`metrics.sh` asks instead of making you type flags, then prints the plain
`collect-metrics.sh` or `compare-metrics.sh` command and runs it, so anything you do in
the menus can be rerun or scripted. The scripts below still work on their own.

- **Collect:** pick a load test (running ones from ECS, and ones torn down in the last two
  weeks), a window (the last 1, 3, 6 or 24 hours; since
  the last Fleet deploy; the hours before teardown; or a custom start and end, as UTC
  timestamps or "90m ago"), and a category. The category is always asked, never guessed from
  the name. A ticket run also asks for the issue and puts it in the note. Afterwards you can
  compare the new run with an earlier one.
- **Compare:** pick a category, then the newest run of the last two instances (release over
  release), of the last few, the latest two runs of any instance (one instance week over
  week), or pick runs from a list.
- **Read a run:** the synopsis of any saved run.

With [fzf](https://github.com/junegunn/fzf) installed, lists filter as you type, Tab picks
several runs, and a preview shows each run's synopsis. Without it, or with
`METRICS_NO_FZF=1`, lists are numbered.

## Requirements

- [AWS CLI v2](https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html),
  authenticated against the account hosting the load test environment.
- [`jq`](https://jqlang.github.io/jq/)

## Collecting metrics

```bash
# 3h lookback (default) for the "486loadtest" workspace
./collect-metrics.sh --workspace 486loadtest

# 1h lookback, filed under the mdm category
./collect-metrics.sh --workspace 483applemdm --interval 1h --category mdm

# An arbitrary past window: the 90 minutes ending 2 hours ago
./collect-metrics.sh --workspace 486loadtest --interval 90m --end 2h

# Or pin the end to an exact UTC timestamp
./collect-metrics.sh --workspace 486loadtest --interval 15m --end 2026-08-28T02:28:58Z

# Or give both ends
./collect-metrics.sh --workspace 493loadtest --from 2026-10-01T17:45:00Z --to 2026-10-01T19:30:00Z
# annotate what the run was exercising
./collect-metrics.sh --workspace 483applemdm --category mdm \
  --note "300k hosts, APNs push storm at t+40m"
```

Key flags (`--help` for the full list):

| Flag | Meaning |
|------|---------|
| `-w, --workspace` | Terraform workspace name (required). AWS resource names are derived from it. |
| `-i, --interval`  | Window length: `<N>h`, `<N>m`, or a bare integer (hours). Default `3h`. |
| `-e, --end`       | End of the window: an absolute UTC timestamp (`2026-08-28T02:28:58Z`) or a relative age (`2h`, `90m`). Default: now. Combine with `--interval` to collect any past range. |
| `-f, --from`      | Start of the window, as an absolute UTC timestamp. Use instead of `--interval`. |
| `-t, --to`        | End of the window, as an absolute UTC timestamp: `--end` with a timestamp. |
| `-c, --category`  | File the run under a category: `baseline` \| `migration` \| `mdm` \| `long-running` \| `ticket`. |
| `-n, --note`      | Free-form note about the run, embedded as `metadata.note`. Shown in the synopsis and dashboard; never compared. |
| `-o, --output`    | Override the output file path. |
| `-r, --region`    | AWS region. Default `us-east-2`. |

Output lands in `runs/[<category>/]<workspace>/<workspace>-<timestamp>-<interval>.json`
alongside a matching `.md` synopsis. The timestamp is the **end of the window**, not the
moment the script ran, so historical collections are self-describing and sort in window
order; the wall-clock run time is recorded separately as `metadata.collected_at`.

### Verdict and outages

The synopsis ends with a verdict: **PASS** when every threshold holds, or **FAIL** with the
thresholds that failed. The verdict is also stored in the JSON (`verdict`), and the script
exits with status 2 on FAIL so a driver can act on it. Besides the averages, these checks
catch outages that averages and error logs miss (an OOM kill logs no error):

- **Tasks below desired.** `fleet_server.task_availability` and
  `loadtest_containers.task_availability` compare running with desired tasks across the window,
  from Container Insights. A crash loop shows up here even after ECS has forgotten the stopped
  tasks (about an hour). Periods where desired changed or a deployment ran don't count.
- **Hottest task.** `fleet_server.per_task` is the busiest single Fleet task's CPU and memory.
  The service-wide averages hide one task at 100%, which is the one that gets OOM-killed.
- **5xx per hour.** `alb.http_5xx_per_hour_all` adds target and load-balancer 5xx on every load
  balancer of the instance (`alb.load_balancers` lists each one); `alb.http_5xx_per_hour` is the
  busiest one's. The public load balancer carries little traffic, but its 5xx are what admins and
  API clients get. Rejected connections are summed the same way. When a CloudWatch request fails
  (`alb.failed_requests`), the total is null and the `_at_least` sum of the others is checked:
  over the threshold it fails, under it it's a warning rather than a pass.
- **Replica lag (max).** Around 10 ms at idle; seconds mean readers serve stale data.
- **Writer CPU (max).** A saturated writer queues every write, even when the average looks fine.
- **Row-lock stalls.** `rds_writer_extended.row_lock_waits` counts sessions waiting on InnoDB
  row locks every second (Performance Insights), since a minute average flattens a 20-second
  pile-up. A stall is consecutive seconds with 5 or more sessions waiting; the run fails on a
  stall of 30 seconds or more. `longest_wait_seconds` is the longest run of seconds with any
  session waiting, which catches one statement stuck behind another's lock (a live query behind
  a host transfer waited 50 s and failed); the run fails at 30 seconds, below InnoDB's 50-second
  lock wait timeout. Both are provisional until calibrated on more load tests. Windows up to
  6 hours use per-second data; longer ones use minute data, where a "second" of waiting is a
  minute in which sessions averaged at least half a session waiting. A minute's average can't
  tell a short pile-up from a long wait, so minute data only warns (30 or more) and isn't judged.
  When a Performance Insights request fails (`row_lock_waits.failed_requests`), a stall or wait
  that already fails still fails, and one under 30 is a warning rather than a pass.
- **Load balancer connections.** Rejected connections must stay at 0. `http_elb_4xx_count`
  includes 460s (the client gave up before Fleet answered), which have no metric of their own.
- **Stopped tasks.** `container_health` counts Fleet and osquery-perf tasks that stopped
  abnormally in the window, and `stop_kinds` says why: `oom` (killed for memory), `health_check`
  (replaced after failing a health check, even with exit code 0) or `exit_code` (any other
  non-zero exit). `stopped_tasks` keeps up to 10 of them with ECS's reason. ECS forgets stopped
  tasks after about an hour, so only a run that ends near "now" sees them; for older windows,
  "tasks below desired" is what shows a crash loop.
- **Installer re-downloads.** See [Software installer egress](#software-installer-egress).
- **Deadlocks per hour.** `rds_writer.deadlocks_per_hour` (and `deadlocks_count`; CloudWatch
  reports deadlocks as a per-second rate each minute, so the count is the Sum times 60). The run
  fails at 5 or more an hour. Calibrated on lt2-longrunning-10k over 7 days with its incidents
  left out: no deadlock in 148 of 159 hours and one in the rest. 5 keeps a single deadlock in a
  15-minute window (4 an hour) passing.

- **Fleet server errors per 4 hours.** `fleet_server_errors.errors_per_4h` fails at 1,000 or more.
  Any error at all is a warning: the goal is 0. Benchmark from the saved runs (errors per 4 hours):

  | Releases | Runs with a count | At 0 | Highest |
  |---|---|---|---|
  | 4.63–4.84 | 28 | 28 | 0 |
  | 4.85–4.87 | 11 | 8 | 13,862 (486loadtest), 3,235 (485to486mig), 426 (487loadtest) |
  | 4.89–4.92 | 40 | 36 | 816 (a QA ticket's 10-minute windows), 12 (490to491mig3) |
  | 4.93–4.95, 5.0 RC | 17 | 5 | 254 steady (493loadtest-3); 1,136 (495apple, push storm) |
  | MDM profile storms (mock-apns) | 5 | 1 | 678,072 |

  Runs sat at 0 through 4.92 apart from 4.86–4.87 and one QA ticket; since 4.93 a steady run logs
  up to ~250. On
  lt2-longrunning-10k (7 days, 4-hour windows) every window had at least one error: at most 183
  outside the minutes when a live query to every host exhausts Fleet's Redis pool
  (fleetdm/fleet#56357, 1,000–6,600 errors in that minute). Those minutes put 9 of 42 windows over
  1,000, so until #56357 is fixed, an lt2 window with such a live query fails. At these levels, 78
  of the 101 saved runs pass, 17 warn and 6 fail (4.86's baseline and migration, three MDM
  profile storms, the 4.95 push storm). A 15-minute window needs 63 errors to fail.

**Warnings** are listed in the synopsis and in `verdict.warnings`, but never fail the run:

- **Fleet server errors** below 1,000 per 4 hours. The synopsis lists the latest error messages.
- **Cron jobs** over 10 minutes in a schedule that runs hourly or more often (see
  [Cron timings](#cron-timings)).

`context_canceled` counts Fleet's "context canceled" log lines per endpoint, with IDs collapsed
and tokens redacted. They're the server side of a client giving up, so the top endpoints are
the slow ones. It isn't a threshold: deploys produce them too.

When an instance has several load balancers (the infra module has a public one and an internal
`-int` one that carries the hosts), the collector uses the one that served the most requests in
the window for latency and traffic and records it as `alb.load_balancer`. Only `fleet-<ws>`, `fleet-<ws>-int`
and `fleet-<ws>-internal` count, so a workspace like `493loadtest-3` never leaks into `493loadtest`. osquery-perf runs as one service per container
when `stable_host_identities` is on (`osquery_perf_0`, `osquery_perf_1`, ...), and the collector
sums them.

### Collecting after teardown

A torn-down instance is found from its CloudWatch metrics, so its windows can still be collected:
1-minute data for 15 days, then 5-minute data until 63 days. After that CloudWatch keeps only
hourly data, which the checks can't use, so the collector refuses a window that starts more than
63 days ago (on any instance, running or not). Stopped tasks, ECS service events
and task uptime come only from the live ECS API, so those checks are skipped and the synopsis
says so. Teardown also deletes the Fleet log group, so there are no log error counts or cron
timings (`cron_collection.status` is `no_log_group`). After two weeks CloudWatch no longer lists the metrics, so the collector assumes the
infra module's names (cluster `fleet-<ws>`, DB instances `fleet-<ws>-one`, ...); the load balancer
can't be guessed, so ALB checks are skipped.

> The `--workspace` value is not free-form — `collect-metrics.sh` derives AWS resource
> names from it (`fleet-<ws>-backend`, `fleetdm-<ws>-mysql`, `fleet-<ws>-redis`,
> `fleet-<ws>-apns-mock`, …), so it must match the actual Terraform workspace.

### Known issues

A failure that an open fleetdm/fleet issue already covers shouldn't fail every run until it's
fixed, but it shouldn't disappear either. [`known-issues.json`](known-issues.json) lists them, and
each run checks every entry's issue on GitHub (`gh api`, or the public REST API without it):

- **Open:** the matched failure is reported as **KNOWN** in the synopsis ("Known issues") and in
  `verdict.known_failures` (issue, check, value, what was set apart). The run passes if nothing
  else failed (exit status 0).
- **Closed:** the entry stops matching and the check counts again. The synopsis and
  `verdict.reenabled` say "fleetdm/fleet#N closed <date> (milestone M): check re-enabled; remove
  the entry". An instance running a build without the fix still fails it.
- **GitHub unreachable:** entries count as open, and the synopsis and
  `verdict.known_issues_unchecked` say their state wasn't checked.

Each entry names one `check` and how its failure is recognized, so it sets apart only its own
failure and any other failure of the same check still counts:

| `check` | `match` | How |
|---|---|---|
| `fleet_errors` | regex on the error message | Matching errors are counted per issue (`fleet_server_errors.known`); the threshold and the warning use the rest (`judged_count`, `judged_per_4h`). |
| `row_locks` | regex on the waiting statement | Performance Insights splits the row-lock wait load by statement (`db.sql_tokenized`). It's the statement that waits, not the one holding the lock. The stall and longest-wait checks use the rest (`row_lock_waits.judged`); `row_lock_waits.known` lists what was set apart. |
| any other check id | none | The whole check, while its value stays below `max` (optional), so a much worse failure still fails. A lower bound (a failed request) under `max` isn't covered: it's a warning. |

Optional `workspaces` limits an entry to some instances. Optional `requires` (`fleet_errors` or
`row_locks`) applies an entry only in a window where the same issue's entry for that check set
something apart, for a failure that has other causes too: the lt2 `alb_5xx` entry needs #56357's
Redis pool errors, and "waiting for listener" needs #59921's row-lock waits. Check ids are `fleet_errors`,
`row_lock_stall`, `row_lock_wait`, `alb_5xx`, `alb_rejected`, `replica_lag`, `deadlocks`,
`writer_cpu_avg`, `writer_cpu_max`, `writer_threads_running`, `fleet_tasks_below_desired`, `osquery_perf_tasks_below_desired`,
`fleet_hottest_memory`, `fleet_hottest_cpu`, `abnormal_stops`, `fleet_abnormal_stops`,
`failed_health_checks` and `installer_redownloads`; any other check is its label in lower case with
`_` for spaces and punctuation. Add an entry only for an open issue in the public fleetdm/fleet
repo, and remove it when the run says it was re-enabled. `--known-issues none` turns the file off.

`--notify-url-env VAR` posts the verdict to the webhook URL in environment variable `VAR` as
`{"text": ...}` (a Slack incoming webhook, or a Slack Workflow webhook with a `text` variable): the
instance and window, the verdict, failed checks, known failures with links to their issues, and
re-enabled checks. `compare-metrics.sh` marks a known failure with ᴷ and lists them under the table,
and the dashboard shows "known #N" on its card instead of grading it.

### Software installer egress

`egress` measures the software installers Fleet serves to hosts, and what they would cost a
customer serving them from a CDN. In fleetdm/fleet#51086, continuous policy automations
re-downloaded a ~300 MB installer about 3 times per host per hour, tens of TB a day, and only the
CloudFront bill showed it.

- **Bytes and requests** (`egress.installer_downloads`) come from the load balancers' access
  logs, through the instance's Athena workgroup (`fleet-<ws>-logs`, table
  `partitioned_alb_logs`): downloads from `/api/fleet/orbit/software_install/package`, their bytes
  and largest response, plus admin downloads from the UI or API (`admin_downloads`). Athena
  bills per byte scanned, and each UTC day in the window is one partition: about 12 GB a day at
  10k hosts, ~$0.06 (`athena_scanned_gb`).
- **Hosts that keep downloading** (`egress.hosts`) come from Fleet's request log lines, which
  carry `host_id`. They're debug-level, so this needs debug logging (the load test default). A
  host is repeating when it averaged 2 or more downloads an hour across the window, and at least
  6 (`repeat_min_downloads`). A 1-hour window can't tell 3 downloads an hour from a host
  installing 3 apps, so use 3 hours or more to see a #51086-style loop, and compare the share of
  repeating hosts only between windows of the same length.
- **Cost** (`egress.est_cdn_cost`) is an estimate at CloudFront's US price for the first 10 TB a
  month ($0.085/GB, AWS Price List API, December 2026; larger volumes are cheaper):
  `usd_per_day` for all installer bytes at the window's rate, `repeats_usd_per_day` for the
  repeating hosts' downloads (their count times the average download size). On the load test
  itself the bytes stay inside the VPC and cost little.

The verdict fails when `repeats_usd_per_day` is $50 or more (provisional); #51086's loop cost
thousands a day. osquery-perf's policies return random results, so continuous automations keep
reinstalling on some hosts every hour even after a successful install: expect repeating hosts on
a load test, and look at their cost. If Fleet hands out CloudFront URLs
(`FLEET_S3_SOFTWARE_INSTALLERS_CLOUDFRONT_URL`; `cloudfront_serves_installers` is `true` when the
live task definition sets it), orbit downloads from CloudFront and falls back to Fleet only when
that fails, so the counts cover only what Fleet itself served. Load tests don't use CloudFront by
default. When Fleet's logs show no installer downloads while the access logs do (debug logging
off), `repeats_usd_per_day` is null and the check is skipped, with a note.

### MDM runs

Two extra sections appear when the deployment enabled Apple MDM
(`var.enable_apple_mdm`); both are absent otherwise, and `compare-metrics.sh` drops
sections with no data.

`apns_mock` covers the [mock APNs server](../../../cmd/apple-apns-mock), which scales
horizontally (`var.apple_apns_mock_instance_count`):

- `cpu_utilization` / `memory_utilization` — Sum(Utilized)/Sum(Reserved) across every
  running task, i.e. the service-wide average.
- `per_task` — the mean and hottest single container. Worth watching alongside the
  average: one saturated task drops every SSE stream it holds while the service-wide
  figure still looks healthy. A large `spread_pct` means the ALB is not distributing
  connections evenly.
- `network` — RX/TX bytes. Held SSE streams make traffic volume a better throughput
  proxy here than the ALB's request count.
- `container_health` — abnormal stops and start spread, scoped to this service. An
  OOM-killed task disconnects its devices, which then reconnect elsewhere.

`apns_mock_redis` covers the mock's dedicated ElastiCache. Load tracks the push rate and
instance count rather than the connection count — each task holds one subscribe
connection plus a small command pool:

- `cpu_utilization` — `EngineCPUUtilization`. Redis runs commands on one thread, so this
  saturates well before host CPU does.
- `curr_items` — pending pushes awaiting claim, plus one stats key per instance. A rising
  floor means devices are not connecting to collect them.
- `evictions` — must stay at zero. An eviction is a pending push dropped before its
  device reconnected.
- `string_based_cmds` / `pubsub_based_cmds` — SET/GETDEL/INCR and PUBLISH/SUBSCRIBE
  volume, the push throughput as Redis saw it.

### Cron timings

Long-running cron jobs don't show up in CPU or latency averages: at 100k hosts with 200
scheduled reports, the hourly `query_aggregated_stats` job took 13–17 minutes and no other
metric moved. So `collect-metrics.sh` also times every Fleet cron schedule seen in the
window, from the Fleet server log group (CloudWatch Logs Insights):

- A schedule logs `pending` when a run begins, `starting` with a `jobID` as each job
  begins, and `run finished` (`completed` before 4.90) when the run ends. Jobs in a
  schedule run one after another on one container, so a job's duration is the gap to the
  next event of the same schedule in the same log stream; the last job ends at
  `run finished`. A run that finishes as `canceled` (Fleet shutting down) counts as
  `interrupted`, not as a completed run.
- A run claimed from the trigger queue (`fleetctl trigger`) logs no `pending`. With debug
  logging, its first job start right after the previous run's end marks its start; without
  debug logging such runs have no whole-run timing.
- The query starts 1h before the window so runs already in progress at the window start
  are measured in full. Only runs and jobs that **end** inside the window are counted.
  At 100k hosts the vulnerabilities scan job (`cron_vulnerabilities`) runs longer than
  that; when its start line is out of range, its start is estimated from its
  `all phases completed` line minus `total_elapsed` (the scan starts just after the job),
  and so is the run's start when its `pending` line is out of range too. Any other job that
  started more than 1h before the window is not measured.
- A job or run still going at the window end is recorded as `unfinished_s`, a lower bound
  (time from its start to the window end). One cut short because its container went away
  (another container picked up the schedule later) counts as `interrupted`. A container
  killed without logging (OOM, SIGKILL during an upgrade) whose schedule no other container
  had picked up by the window end still reads as running, so it can show a false
  "still running" WARN and an ungraded `≥` delta.
- `interval_s` is the schedule's interval, read from Fleet's `pending job might still be
  running, wait <interval>` / `exceeded schedule interval (<interval>)` lines or the
  vulnerabilities job's `periodicity` field, or else the shortest gap between run starts.
  It is `null` when none of those are in range.
- The vulnerabilities cron's `phase completed` (`phase`, `elapsed`) and
  `all phases completed` (`total_elapsed`) lines give per-phase and total scan times. The
  host-count update that runs after the phases, inside the same job, is recorded as the
  `host_counts_update` phase (from `vulnerability host counts updated`, `took`); it is not
  part of `total`.

| JSON key | Shape |
|----------|-------|
| `cron_schedules` | `{<schedule>: {runs, avg_s, max_s, interval_s[, unfinished_s, interrupted]}}` — whole runs, start to finish |
| `cron_jobs` | `{<schedule>: {<job>: {runs, avg_s, max_s[, unfinished_s, interrupted]}}}` |
| `vuln_phases` | `{phases: {<phase>: {runs, avg_s, max_s}}, total: {runs, avg_s, max_s}}` |
| `cron_collection` | `{status, rows, job_lines, lookback_s, truncated, failed_queries, clipped_s}` — `lookback_s` is the lookback actually queried; `clipped_s` is how much of the start of the window the log group holds no logs for |

Caveats:

- **`starting` lines are debug-level.** Without debug logging there is no `cron_jobs` data;
  `cron_schedules` and `vuln_phases` (info-level lines) still are. `cron_collection.job_lines`
  is 0 in that case.
- When nothing is found the run still completes: the cron keys are `{}` and
  `cron_collection.status` says why — `no_data` (no cron lines in the window),
  `query_failed`, `parse_failed`, or `no_log_group`. The synopsis prints "No cron data".
- Logs Insights scans the whole window plus the 1h lookback twice: once for the cron lines
  and once for the interval lines. At 100k hosts with debug logging that is roughly 9 GB per
  hour of range per scan. A query still running after ~5 minutes is stopped and counted in
  `failed_queries`.
  Results are capped at 10,000 rows per query, so the range is queried in 1h chunks and a
  chunk that still overflows is split; `truncated: true` means some events were still lost.
  Two events on either side of a failed or truncated range are never paired into a
  duration, but a job or run that fell inside it is missing from the counts.
- Logs Insights can't query before the log group was created or past its retention, so a
  window that reaches back further is cut short: `clipped_s` says by how much, the synopsis
  notes it, and the run counts as partial.
- Runs collected before cron timings were added have none of these keys; `compare-metrics.sh`
  shows `—` for them and skips the section when no run has cron data.

`compare-metrics.sh` prints a cron section with avg/max per run for each schedule and job
(rows where every run stays under 10s are hidden), graded on the max — or, if longer,
`unfinished_s` — between the two most recent runs:

- **WARN** when it grew more than 50% and more than 60s; **ALERT** at 100% or more (and more
  than 60s).
- A value still running at its window end is a lower bound. When the older value is one,
  the real growth is at most the delta (`≤+N%`) and a WARN/ALERT isn't graded; when the newer
  value is one, it is at least the delta (`≥+N%`) and an `ok` isn't graded; when both are,
  the change is unknown (`?`).
- Growth isn't graded when either run's collection was partial (`failed_queries`,
  `truncated` or `clipped_s`; a note names the run). The dashboard's Cron cards follow the
  same rules.
- **WARN** (`⚠` on the cell) for any job over 10 minutes in a schedule that runs hourly or
  more often, in every run where it happens, using that run's own `interval_s`. Whole runs
  are graded only for schedules without per-job data.
- Vulnerabilities phases get the same growth grading.

`collect-metrics.sh` applies the same 10-minute check in its own Threshold Checks.

## Comparing runs

```bash
# Compare the 2 most recent runs across all categories
./compare-metrics.sh

# Last 4 baseline releases, one run per workspace
./compare-metrics.sh --filter loadtest --depth 4 --unique

# Two specific files
./compare-metrics.sh runs/baseline/485loadtest/485*.json runs/baseline/486loadtest/486*.json
```

`compare-metrics.sh` searches `runs/` **recursively**, so category subfolders are included
automatically. The `--filter` flag matches on the workspace name, which — thanks to the
naming conventions below — doubles as a category selector (`--filter loadtest`, `--filter mig`).

## Visualizing runs

Open [`dashboard.html`](dashboard.html) in a browser and drop the `runs/` folder onto the
page (or use the folder picker). Everything is parsed and rendered locally — no server, no
network, nothing leaves the browser.

- **Overview** — one sparkline card per metric across the selected runs, colored by the
  latest release-over-release movement (green/amber/red, using the same thresholds,
  per-hour normalization, and noise floors as `compare-metrics.sh`), worst first. A card is
  red when the collector failed that check in the newest run, and Fleet errors are amber at
  any value above 0, as in `compare-metrics.sh`.
- **Detail** — click any card (or pick from the metric dropdown) for a full line chart
  with the absolute threshold drawn in. Any numeric path in the JSON can also be charted
  via the raw-path input.
- Runs are selectable individually, grouped by category; baselines are selected by
  default since migration/MDM runs exercise different workloads.
- A run collected with `--note` shows that note under its entry in the run list and in
  the detail-chart tooltip. Notes are display-only — never charted or diffed.

The dashboard's metric registry mirrors the definitions in `compare-metrics.sh` — keep
them in sync when adding metrics.

## Run organization

Historical runs live under `runs/`, grouped by what the load test exercised:

| Category | `runs/` subfolder | Workspace naming convention | Examples |
|----------|-------------------|-----------------------------|----------|
| **Baseline** — per-release branch load test | `runs/baseline/`  | `<version>loadtest`            | `486loadtest` |
| **Migration** — n-1 → n schema migration    | `runs/migration/` | `<n-1>to<n>mig`                | `485to486mig` |
| **MDM** — platform-specific MDM load test   | `runs/mdm/`       | `<version><platform>` / `<platform>-release` | `483applemdm`, `486-windows` |
| **Long-running** — the instance that runs for months (workload, storms, RC upgrades) | `runs/long-running/` | any | compared with its own earlier windows, not with baselines |
| **Ticket** — QA of one issue or PR on a load test | `runs/ticket/` | any | put the issue in `--note`, e.g. `fleetdm/fleet#54925` |
| **Historical** — backfilled from the manual results spreadsheet (4.63–4.85) | `runs/historical/` | as recorded in the sheet | `4630loadtestbl` — see [runs/historical/README.md](runs/historical/README.md) |

The category subfolder is purely for human organization; the scripts don't depend on it.
Keeping workspace names to these conventions is what makes `--filter` a reliable category
selector.

## Known caveats in historical runs

Runs collected before August 2026 (≤ 4.89) have two data quirks from since-fixed
collection bugs:

- `alb.target_response_time.Average` is `0` — an over-aggressive rounding step
  flattened seconds-scale averages. Use p95/p99 (present in newer runs) going forward.
- `container_health` start-spread/uptime fields are `null`/empty, and on macOS the
  `fleet_server_errors` window was shifted by the collector's UTC offset.

## Submitting results

After a load test, commit the run so the history stays useful for future comparisons:

1. Collect with the right category so the files land in the correct folder, e.g.
   `./collect-metrics.sh --workspace 486loadtest --category baseline`.
2. **Review `fleet_server_errors.sample_messages` in the `.json` before committing.**
   These are raw server log lines headed for a public repo. The collector redacts
   token-like strings automatically, but eyeball them anyway — don't commit
   anything that looks like a secret, customer data, or an internal URL.
3. Commit both the `.json` (data) and `.md` (synopsis) for the run under `runs/<category>/<workspace>/`.
   For multi-step tests (e.g. MDM), a short `REPORT.md` summarizing the runs is welcome too.
4. Open a PR against `main` with the new files. Keep it to the run artifacts — no script changes.