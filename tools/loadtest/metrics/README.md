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
  restart health, and [Fleet cron timings](#cron-timings) (each schedule's runs and jobs,
  and the vulnerabilities cron's phases). Each CloudWatch metric records a `data_coverage`
  ratio (fraction of the window with datapoints) so partial-window runs are detectable.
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
| `-c, --category`  | File the run under a category: `baseline` \| `migration` \| `mdm`. |
| `-n, --note`      | Free-form note about the run, embedded as `metadata.note`. Shown in the synopsis and dashboard; never compared. |
| `-o, --output`    | Override the output file path. |
| `-r, --region`    | AWS region. Default `us-east-2`. |

Output lands in `runs/[<category>/]<workspace>/<workspace>-<timestamp>-<interval>.json`
alongside a matching `.md` synopsis. The timestamp is the **end of the window**, not the
moment the script ran, so historical collections are self-describing and sort in window
order; the wall-clock run time is recorded separately as `metadata.collected_at`.

> The `--workspace` value is not free-form — `collect-metrics.sh` derives AWS resource
> names from it (`fleet-<ws>-backend`, `fleetdm-<ws>-mysql`, `fleet-<ws>-redis`,
> `fleet-<ws>-apns-mock`, …), so it must match the actual Terraform workspace.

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
  per-hour normalization, and noise floors as `compare-metrics.sh`), worst first.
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