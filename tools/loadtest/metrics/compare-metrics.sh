#!/usr/bin/env bash
#
# compare-metrics.sh - Compare metrics across Fleet load test runs to detect regressions.
#
# Usage:
#   ./compare-metrics.sh [options]
#   ./compare-metrics.sh <file1.json> <file2.json>
#
# Options:
#   -f, --filter PATTERN   Only include runs whose workspace name contains PATTERN.
#                          Run-naming conventions make this a category selector, e.g.
#                          "loadtest" → baselines, "mig" → migrations.
#   -d, --depth N          Number of most recent runs to compare (default: 2)
#   -u, --unique           Deduplicate by workspace — keep only the most recent run
#                          per workspace. Useful for release-over-release comparison.
#   -m, --metrics-dir DIR  Path to runs directory (default: runs/ next to this script;
#                          searched recursively, so category subfolders are included)
#   -h, --help             Show this help message
#
# Examples:
#   ./compare-metrics.sh                                       # compare 2 most recent runs
#   ./compare-metrics.sh --filter loadtest --depth 4 --unique  # last 4 baseline releases
#   ./compare-metrics.sh file-a.json file-b.json               # compare two specific files
#
# Required: jq

set -euo pipefail

command -v jq >/dev/null 2>&1 || { echo "Error: 'jq' is required but not found in PATH." >&2; exit 1; }

usage() {
  sed -n '3,23p' "$0" | sed 's/^# \?//'
  exit "${1:-0}"
}

# ---------------------------------------------------------------------------
# Parse arguments
# ---------------------------------------------------------------------------
FILTER=""
DEPTH=2
UNIQUE=false
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
METRICS_DIR="${SCRIPT_DIR}/runs"
EXPLICIT_FILES=()

while [[ $# -gt 0 ]]; do
  case "$1" in
    -f|--filter)      [[ $# -ge 2 ]] || { echo "Error: $1 requires a value." >&2; exit 1; }; FILTER="$2"; shift 2 ;;
    -d|--depth)       [[ $# -ge 2 ]] || { echo "Error: $1 requires a value." >&2; exit 1; }; DEPTH="$2"; shift 2 ;;
    -u|--unique)      UNIQUE=true; shift ;;
    -m|--metrics-dir) [[ $# -ge 2 ]] || { echo "Error: $1 requires a value." >&2; exit 1; }; METRICS_DIR="$2"; shift 2 ;;
    -h|--help)        usage 0 ;;
    -*)               echo "Unknown option: $1" >&2; usage 1 ;;
    *.json)           EXPLICIT_FILES+=("$1"); shift ;;
    *)                echo "Unknown argument: $1" >&2; usage 1 ;;
  esac
done

if ! [[ "$DEPTH" =~ ^[0-9]+$ ]] || [[ "$DEPTH" -lt 2 ]]; then
  echo "Error: --depth must be an integer >= 2." >&2
  exit 1
fi

# ---------------------------------------------------------------------------
# Discover and select JSON files to compare
# ---------------------------------------------------------------------------

# Collect all candidate files, newest window first. A run is placed by the end of its window,
# so a past window collected today sorts where it happened (collected_at for older runs).
gather_files() {
  local dir="$1"
  if [[ ! -d "$dir" ]]; then
    echo "Error: Metrics directory '$dir' does not exist." >&2
    exit 1
  fi

  # Find all .json files, extract the window end, sort descending by timestamp
  local tmpfile
  tmpfile=$(mktemp)
  trap 'rm -f "$tmpfile"' EXIT

  while IFS= read -r f; do
    # Skip files that aren't valid metric files
    local ts workspace
    ts=$(jq -r '.metadata.time_window.end // .metadata.collected_at // empty' "$f" 2>/dev/null) || continue
    workspace=$(jq -r '.metadata.workspace // empty' "$f" 2>/dev/null) || continue
    [[ -z "$ts" || -z "$workspace" ]] && continue

    # Apply filter if specified
    if [[ -n "$FILTER" ]] && [[ "$workspace" != *"$FILTER"* ]]; then
      continue
    fi

    echo "${ts}|${workspace}|${f}"
  done < <(find "$dir" -name '*.json' -type f 2>/dev/null) | sort -t'|' -k1,1 -r > "$tmpfile"

  if [[ "$UNIQUE" == true ]]; then
    # Keep only the most recent file per workspace (first occurrence since sorted desc)
    awk -F'|' '!seen[$2]++' "$tmpfile"
  else
    cat "$tmpfile"
  fi
}

FILES=()
EXPLICIT_MODE=false
if [[ ${#EXPLICIT_FILES[@]} -gt 0 ]]; then
  EXPLICIT_MODE=true
  # Explicit files provided — use them directly (in the order given)
  for f in "${EXPLICIT_FILES[@]}"; do
    if [[ ! -f "$f" ]]; then
      echo "Error: File not found: $f" >&2
      exit 1
    fi
    FILES+=("$f")
  done
  if [[ ${#FILES[@]} -lt 2 ]]; then
    echo "Error: Need at least 2 files to compare." >&2
    exit 1
  fi
else
  # Auto-discover from metrics directory
  while IFS='|' read -r _ts _ws filepath; do
    FILES+=("$filepath")
    [[ ${#FILES[@]} -ge $DEPTH ]] && break
  done < <(gather_files "$METRICS_DIR")

  if [[ ${#FILES[@]} -lt 2 ]]; then
    echo "Error: Found ${#FILES[@]} metric file(s) in '$METRICS_DIR' (need at least 2)." >&2
    [[ -n "$FILTER" ]] && echo "  Filter: '$FILTER'" >&2
    [[ "$UNIQUE" == true ]] && echo "  Unique: enabled" >&2
    exit 1
  fi
fi

# For auto-discovered files, reverse so oldest is first (they come sorted newest-first).
# For explicit files, keep the user-provided order (assumed oldest → newest).
ORDERED_FILES=()
if [[ "$EXPLICIT_MODE" == true ]]; then
  ORDERED_FILES=("${FILES[@]}")
else
  for (( i=${#FILES[@]}-1; i>=0; i-- )); do
    ORDERED_FILES+=("${FILES[$i]}")
  done
fi

# Lookback hours per file, used to normalize count metrics (request totals,
# 5xx, evictions, error counts) to per-hour rates. Runs are collected with
# different intervals (16h vs 20h etc.), so raw sums aren't comparable.
interval_hours() {
  local iv="$1"
  if [[ "$iv" =~ ^([0-9]+)m$ ]]; then
    awk -v n="${BASH_REMATCH[1]}" 'BEGIN { printf "%.4f", n / 60 }'
  elif [[ "$iv" =~ ^([0-9]+)h?$ ]]; then
    echo "${BASH_REMATCH[1]}"
  else
    echo 1
  fi
}

FILE_HOURS=()
INTERVALS_DIFFER=false
echo "Comparing ${#ORDERED_FILES[@]} runs (oldest → newest):"
echo ""
for f in "${ORDERED_FILES[@]}"; do
  ws=$(jq -r '.metadata.workspace' "$f")
  ts=$(jq -r '.metadata.collected_at' "$f")
  interval=$(jq -r '.metadata.interval // "1h"' "$f")
  FILE_HOURS+=("$(interval_hours "$interval")")
  printf "  %s  (%s, %s)\n" "$(basename "$f")" "$ws" "$interval"
done
if [[ "$(printf '%s\n' "${FILE_HOURS[@]}" | sort -u | wc -l)" -gt 1 ]]; then
  INTERVALS_DIFFER=true
fi
echo ""
echo "Count metrics (…/h) are normalized by each run's lookback interval."
[[ "$INTERVALS_DIFFER" == true ]] && echo "Note: runs have DIFFERENT intervals — un-normalized sums would not be comparable."
echo "Delta and Status compare the two most recent runs."
echo ""

# ---------------------------------------------------------------------------
# Metric definitions: JSON path, display name, format, thresholds
#
# Format: path|name|unit|warn_pct|alert_pct|zero_alert|abs_op|abs_threshold|rate
#   - warn_pct:       percentage change (delta) that triggers a ⚠️  warning
#   - alert_pct:      percentage change (delta) that triggers a 🔴 alert
#   - zero_alert:     "true" if going from 0 to non-zero is always an alert
#   - abs_op:         absolute threshold operator: "lt" (value must be < threshold),
#                     "eq" (value must equal threshold), "warn" (like lt, but only a
#                     warning, and the change is graded WARN at most), "lt0" (like lt,
#                     plus a warning for any value above 0), or "" for none
#   - abs_threshold:  the absolute threshold value. Each individual column value
#                     is checked against this — a 🔴 appears inline next to any
#                     value that violates. Delta/Status only reflects relative change.
#   - rate:           "rate" to divide the value by the run's interval hours before
#                     display/comparison. Use for window-length-dependent counters
#                     (sums) so runs with different intervals stay comparable.
#   - check:          (optional, 11th field) the collect-metrics.sh check id. A run whose
#                     verdict lists that check under known_failures (an open fleetdm/fleet
#                     issue covers it) shows the value as known (ᴷ), not as a failure.
#   - min_grade:      minimum absolute |new − old| change (in the metric's own
#                     unit) required before WARN/ALERT grading kicks in. Guards
#                     against huge-percentage noise on near-zero values (e.g.
#                     read IOPS going 1.2 → 5.1 is +197% but meaningless on an
#                     instance rated for 15000+). Empty = always grade.
# ---------------------------------------------------------------------------
FLEET_DEFS=(
  ".fleet_server.cpu_utilization.Average|Fleet CPU|%|10|30|false|lt|80||5"
  ".fleet_server.cpu_utilization.Maximum|Fleet CPU (max)|%|20|40|false||||5"
  ".fleet_server.memory_utilization.Average|Fleet Memory|%|15|30|false|lt|80||5"
  # The hottest task is what gets OOM-killed; the averages above hide it.
  ".fleet_server.per_task.cpu.max_pct|Fleet CPU (hottest task)|%|20|40|false|lt|95||5"
  ".fleet_server.per_task.memory.max_pct|Fleet Memory (hottest task)|%|20|40|false|lt|90||5"
  ".fleet_server.task_availability.below_desired_minutes|Fleet Tasks Below Desired|min|0|0|true|eq|0|||fleet_tasks_below_desired"
  ".fleet_server.task_counts.runningCount|Fleet Containers||0|0|false||||"
)

# Loadtest containers — context for everything else: server-side numbers only
# compare cleanly when the simulated-host load was equivalent.
LOADTEST_DEFS=(
  ".loadtest_containers.cpu_utilization.Average|Loadtest CPU|%|20|40|false|lt|90||5"
  ".loadtest_containers.memory_utilization.Average|Loadtest Memory|%|20|40|false|lt|90||5"
  ".loadtest_containers.task_availability.below_desired_minutes|Loadtest Tasks Below Desired|min|0|0|true|eq|0|||osquery_perf_tasks_below_desired"
  ".loadtest_containers.task_counts.runningCount|Loadtest Containers||0|0|false||||"
)

RDS_WRITER_DEFS=(
  ".rds_writer.cpu_utilization.Average|RDS Writer CPU|%|15|30|false|lt|80||5"
  ".rds_writer.cpu_utilization.Maximum|RDS Writer CPU (max)|%|20|40|false|lt|95||5|writer_cpu_max"
  ".rds_writer.database_connections.Average|RDS Writer Conns||50|100|false||||50"
  ".rds_writer.read_iops.Average|RDS Writer Read IOPS||50|100|false||||200"
  # Historically very stable (≤4% release-over-release) and proportional to
  # workload volume, so graded tighter than the other IOPS metrics.
  ".rds_writer.write_iops.Average|RDS Writer Write IOPS||20|40|false||||300"
  # Deadlocks per hour: CloudWatch's per-second Sum x 60 is the count. collect-metrics.sh fails at 5/h.
  "(.rds_writer.deadlocks.Sum // empty) * 60|RDS Deadlocks/h||50|100|false|lt|5|rate|1|deadlocks"
)

REDIS_DEFS=(
  ".redis[0].cpu_utilization.Average|Redis CPU|%|20|40|false|lt|80||5"
  ".redis[0].memory_utilization.Average|Redis Memory|%|15|30|false|lt|70||5"
)

# Fleet server container network traffic (Container Insights). Average is
# bytes/sec, so runs with different intervals stay comparable (Sum scales with
# the window). A TX jump at the same load usually means a response payload grew.
NETWORK_DEFS=(
  ".network.network_rx_bytes.Average|Fleet Network RX|bytes/s|50|100|false||"
  ".network.network_tx_bytes.Average|Fleet Network TX|bytes/s|50|100|false||"
)

# apple-apns-mock (MDM runs only). Absent from non-MDM runs; compare_metric_set
# drops any def that is null in the last two files and suppresses the whole
# section when nothing has data, so no extra guard is needed here.
# cpu/memory are the service-wide averages across every running container;
# per_task.*.max_pct is the hottest single one, which the average hides.
APNS_MOCK_DEFS=(
  ".apns_mock.cpu_utilization.Average|apns-mock CPU|%|15|30|false|lt|90||"
  ".apns_mock.memory_utilization.Average|apns-mock Memory|%|15|30|false|lt|80||"
  ".apns_mock.per_task.cpu.max_pct|apns-mock CPU (hottest task)|%|20|40|false|lt|95||"
  ".apns_mock.per_task.memory.max_pct|apns-mock Memory (hottest task)|%|20|40|false|lt|90||"
  ".apns_mock.task_counts.runningCount|apns-mock Containers||0|0|false||||"
  ".apns_mock.network.network_rx_bytes.Average|apns-mock Network RX|bytes/s|50|100|false||||"
  ".apns_mock.network.network_tx_bytes.Average|apns-mock Network TX|bytes/s|50|100|false||||"
  ".apns_mock.container_health.abnormal_stops|apns-mock Stops||0|0|true|eq|0||"
)

# The mock's dedicated Redis. Load tracks the push rate and instance count, not
# the connection count -- each task holds one subscribe connection plus a small
# pool. An eviction is a pending push dropped before its device reconnected.
APNS_REDIS_DEFS=(
  ".apns_mock_redis[0].cpu_utilization.Average|apns Redis CPU|%|20|40|false|lt|80||"
  ".apns_mock_redis[0].cpu_utilization.Maximum|apns Redis CPU (max)|%|20|40|false||||"
  ".apns_mock_redis[0].memory_utilization.Average|apns Redis Memory|%|15|30|false|lt|70||"
  ".apns_mock_redis[0].curr_connections.Average|apns Redis Conns||50|100|false||||"
  ".apns_mock_redis[0].curr_items.Average|apns Redis Pending Items||50|100|false||||"
  ".apns_mock_redis[0].evictions.Sum|apns Redis Evictions||0|0|true|eq|0||"
  ".apns_mock_redis[0].string_based_cmds.Sum|apns Redis String Cmds||50|100|false||||"
  ".apns_mock_redis[0].pubsub_based_cmds.Sum|apns Redis PubSub Cmds||50|100|false||||"
)

# ALB metrics. Percentiles only exist in runs collected after they were added;
# older runs show N/A. (Note: pre-existing runs also recorded ALB Latency avg
# as 0 due to an over-aggressive rounding bug in collect-metrics.sh — treat
# their averages as missing, and lean on p95/p99 going forward.)
ALB_DEFS=(
  ".alb.target_response_time.Average|ALB Latency (avg)|s|50|100|false||||0.05"
  ".alb.target_response_time_percentiles.p95|ALB Latency (p95)|s|50|100|false||||0.1"
  ".alb.target_response_time_percentiles.p99|ALB Latency (p99)|s|50|100|false||||0.25"
  ".alb.target_response_time.Maximum|ALB Latency (max)|s|50|100|false||||2"
  ".alb.http_5xx_count.Sum|ALB Target 5xx/h||0|0|true|eq|0|rate|"
  ".alb.http_elb_5xx_count.Sum|ALB ELB 5xx/h||0|0|true|eq|0|rate|"
  # Target + ALB 5xx, already per hour. collect-metrics.sh fails a run at 60/h.
  # Every load balancer of the instance (older runs: the busiest one only; null: a request failed).
  ".alb.http_5xx_per_hour_all // (if .alb.load_balancers then null else .alb.http_5xx_per_hour end)|ALB 5xx/h (total)||50|100|true|lt|60|||alb_5xx"
  ".alb.request_count.Sum|ALB Requests/h||0|0|false|||rate|"
  ".alb.rejected_connections.Sum|ALB Rejected Conns||0|0|true|eq|0||"
  ".alb.rejected_connections_all|ALB Rejected Conns (all LBs)||0|0|true|eq|0|||alb_rejected"
  # Includes 460: the client closed the connection before Fleet answered.
  ".alb.http_elb_4xx_count.Sum|ALB ELB 4xx/h (incl. 460)||50|100|false|||rate|100"
  ".alb.active_connections.Maximum|ALB Active Conns (peak)||25|50|false||||1000"
  ".alb.new_connections.Sum|ALB New Conns/h||50|100|false|||rate|1000"
  ".alb.processed_bytes.Sum|ALB Traffic/h|bytes|0|0|false|||rate|"
)

# RDS Writer extended
RDS_WRITER_EXT_DEFS=(
  ".rds_writer_extended.buffer_cache_hit_ratio.Average|RDS Cache Hit Ratio|%|1|3|false||||0.5"
  ".rds_writer_extended.freeable_memory.Average|RDS Freeable Memory|bytes|15|30|false||||1073741824"
  ".rds_writer_extended.select_latency.Average|RDS Select Latency|ms|50|100|false||||2"
  # Fleet's write path (host check-ins, inventory) — historically ≤10% noise,
  # so graded tighter than SELECT latency, which swings much more run-to-run.
  ".rds_writer_extended.insert_latency.Average|RDS Insert Latency|ms|25|50|false||||2"
  ".rds_writer_extended.dml_latency.Average|RDS DML Latency|ms|25|50|false||||2"
  ".rds_writer_extended.threads_running.average|RDS Writer Active Sessions||25|50|false||||2"
  ".rds_writer_extended.iops_utilization.utilization_pct|IOPS Utilization|%|15|30|false|lt|80||5"
  # Per-second sessions waiting on InnoDB row locks (Performance Insights).
  ".rds_writer_extended.row_lock_waits.peak_sessions|Row-lock Waits (peak)||50|100|false||||5"
  ".rds_writer_extended.row_lock_waits.longest_stall_seconds|Row-lock Stall (longest)|s|50|100|true|lt|30||5|row_lock_stall"
  ".rds_writer_extended.row_lock_waits.longest_wait_seconds|Row-lock Wait (longest)|s|50|100|false|lt|30||5|row_lock_wait"
)

# RDS Reader extended (first reader). The collector checks each reader's maximum lag, so that
# row is the worst reader's (reduce: defs can't hold a pipe).
RDS_READER_EXT_DEFS=(
  ".rds_readers_extended[0].aurora_replica_lag.Average|Aurora Replica Lag|ms|50|100|false||||5"
  "reduce .rds_readers_extended[]?.aurora_replica_lag.Maximum as \$v (null; if \$v != null and (. == null or \$v > .) then \$v else . end)|Replica Lag (worst reader)|ms|50|100|false|lt|1000||50|replica_lag"
  ".rds_readers_extended[0].buffer_cache_hit_ratio.Average|Reader Cache Hit Ratio|%|1|3|false||||0.5"
  ".rds_readers_extended[0].iops_utilization.utilization_pct|Reader IOPS Utilization|%|15|30|false|lt|80||5"
)

# Redis extended (first node)
REDIS_EXT_DEFS=(
  ".redis_extended[0].curr_connections.Average|Redis Connections||50|100|false||||50"
  ".redis_extended[0].evictions.Sum|Redis Evictions/h||0|0|true|eq|0|rate|"
  ".redis_extended[0].cache_hit_rate.Average|Redis Cache Hit Rate|%|5|15|false||||5"
)

# Other
OTHER_DEFS=(
  # Errors per 4 hours: 1,000 or more fails, any warns (the goal is 0). Errors a known issue
  # covers are left out (judged_count), as in the collector's verdict.
  "((.fleet_server_errors.judged_count // .fleet_server_errors.error_count) // empty) * 4|Fleet Errors/4h||50|100|false|lt0|1000|rate|50|fleet_errors"
  ".context_canceled.total|Context Canceled/h||50|100|false|||rate|60"
  ".apns_mock_errors.error_count|apns-mock Errors||0|0|true|eq|0||"
  ".container_health.abnormal_stops|Container Stops||0|0|true|eq|0||"
  ".container_health.fleet_abnormal_stops|Fleet Container Stops||0|0|true|eq|0||"
  ".container_health.failed_health_checks|Failed Health Checks||0|0|true|eq|0||"
  ".container_health.unable_to_place|Placement Failures||0|0|true|eq|0||"
  ".container_health.stop_kinds.oom|OOM Kills||0|0|true|eq|0||"
  # Software installer downloads (ALB access logs + Fleet logs); fleetdm/fleet#51086.
  ".egress.gb_per_hour|Installer GB/h||50|100|false||||0.5"
  ".egress.repeating_hosts_pct|Installer Repeating Hosts|%|50|100|false||||5"
  ".egress.est_cdn_cost.usd_per_day|Installers est. CDN USD/day||50|100|false||||5"
  ".egress.est_cdn_cost.repeats_usd_per_day|Re-downloads est. CDN USD/day||50|100|false|lt|50||5"
)

# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------

# Portable last/second-to-last element accessors (macOS bash 3 lacks [-1])
arr_last()  { local arr=("$@"); echo "${arr[$((${#arr[@]}-1))]}"; }
arr_prev()  { local arr=("$@"); echo "${arr[$((${#arr[@]}-2))]}"; }

# Extract a metric value from a file, returning "null" if not present
get_val() {
  local file="$1" path="$2"
  jq -r "$path // \"null\"" "$file" 2>/dev/null || echo "null"
}

# Format a number for display
fmt_val() {
  local val="$1" unit="$2"
  if [[ "$val" == "null" || -z "$val" ]]; then
    echo "N/A"
    return
  fi
  case "$unit" in
    bytes|bytes/s)
      # Convert to human-readable
      local suffix=""
      [[ "$unit" == "bytes/s" ]] && suffix="/s"
      echo "$val" | awk -v sfx="$suffix" '{
        if ($1 >= 1073741824) printf "%.1fGB%s", $1/1073741824, sfx
        else if ($1 >= 1048576) printf "%.1fMB%s", $1/1048576, sfx
        else if ($1 >= 1024) printf "%.1fKB%s", $1/1024, sfx
        else printf "%d B%s", $1, sfx
      }'
      ;;
    %)  printf "%.1f%%" "$val" ;;
    s)  printf "%.3fs" "$val" ;;
    ms) printf "%.1fms" "$val" ;;
    min) printf "%.1fmin" "$val" ;;
    *)
      # Show extra precision for small nonzero values so e.g. a deadlock sum
      # of 0.002 doesn't render as a self-contradictory "0.0 🔴".
      awk -v v="$val" 'BEGIN {
        av = (v < 0) ? -v : v
        if (av != 0 && av < 0.1) printf "%.4f", v
        else printf "%.1f", v
      }'
      ;;
  esac
}

# Calculate percentage change between two values
# For "inverse" metrics (cache hit ratio) where lower is worse,
# the caller handles interpretation.
pct_change() {
  local old="$1" new="$2"
  if [[ "$old" == "null" || "$new" == "null" ]]; then
    echo "null"
    return
  fi
  awk -v o="$old" -v n="$new" 'BEGIN {
    if (o == 0 && n == 0) { print 0; exit }
    if (o == 0) { print 999; exit }
    printf "%.1f", ((n - o) / (o < 0 ? -o : o)) * 100
  }'
}

# Determine status icon based on change and thresholds
# For metrics where decrease is bad (cache hit ratio), pass "invert"
status_icon() {
  local change="$1" warn="$2" alert="$3" zero_alert="$4" old_val="$5" new_val="$6" direction="${7:-normal}"

  if [[ "$change" == "null" ]]; then
    echo "  —"
    return
  fi

  # Informational metrics (e.g. request counts) are reported but never graded.
  if [[ "$direction" == "info" ]]; then
    echo "  —"
    return
  fi

  # Zero-alert: value went from 0 to non-zero
  if [[ "$zero_alert" == "true" && "$old_val" != "null" && "$new_val" != "null" ]]; then
    local is_old_zero is_new_nonzero
    is_old_zero=$(awk -v v="$old_val" 'BEGIN { print (v == 0) ? "true" : "false" }')
    is_new_nonzero=$(awk -v v="$new_val" 'BEGIN { print (v != 0) ? "true" : "false" }')
    if [[ "$is_old_zero" == "true" && "$is_new_nonzero" == "true" ]]; then
      echo "  ALERT"
      return
    fi
  fi

  # old == 0, new != 0 on a non-zero-alert metric: the percentage is undefined
  # (pct_change returns the 999 sentinel), so don't grade — 0 usually means the
  # metric wasn't captured in the older run rather than a real regression.
  if [[ "$change" == "999" ]]; then
    echo "  —"
    return
  fi

  # For inverted metrics (higher is better, like cache hit ratio),
  # flip the sign for threshold comparison
  local abs_change
  if [[ "$direction" == "invert" ]]; then
    abs_change=$(awk -v c="$change" 'BEGIN { print -c }')
  else
    abs_change="$change"
  fi

  # Only flag increases (or decreases for inverted metrics)
  local is_regression
  is_regression=$(awk -v c="$abs_change" 'BEGIN { print (c > 0) ? "true" : "false" }')

  if [[ "$is_regression" == "true" ]]; then
    local exceeds_alert exceeds_warn
    exceeds_alert=$(awk -v c="$abs_change" -v t="$alert" 'BEGIN { print (c >= t) ? "true" : "false" }')
    exceeds_warn=$(awk -v c="$abs_change" -v t="$warn" 'BEGIN { print (c >= t) ? "true" : "false" }')

    if [[ "$exceeds_alert" == "true" ]]; then
      echo "  ALERT"
    elif [[ "$exceeds_warn" == "true" ]]; then
      echo "  WARN"
    else
      echo "  ok"
    fi
  else
    echo "  ok"
  fi
}

# Check a value against an absolute threshold, return icon suffix or empty string
# Usage: abs_icon=$(check_abs_threshold "$val" "$abs_op" "$abs_threshold")
check_abs_threshold() {
  local val="$1" op="$2" threshold="$3"
  if [[ -z "$op" || -z "$threshold" || "$val" == "null" ]]; then
    echo ""
    return
  fi
  local violated=false
  case "$op" in
    lt) violated=$(awk -v v="$val" -v t="$threshold" 'BEGIN { print (v >= t) ? "true" : "false" }') ;;
    eq) violated=$(awk -v v="$val" -v t="$threshold" 'BEGIN { print (v != t) ? "true" : "false" }') ;;
    gt) violated=$(awk -v v="$val" -v t="$threshold" 'BEGIN { print (v > t) ? "true" : "false" }') ;;
    warn) violated=$(awk -v v="$val" -v t="$threshold" 'BEGIN { print (v >= t) ? "true" : "false" }') ;;
    lt0)
      violated=$(awk -v v="$val" -v t="$threshold" 'BEGIN { print (v >= t) ? "true" : "false" }')
      if [[ "$violated" == "false" ]] && awk -v v="$val" 'BEGIN { exit !(v > 0) }'; then
        echo " ⚠️"
        return
      fi ;;
  esac
  if [[ "$violated" == "true" && "$op" == "warn" ]]; then
    echo " ⚠️"
  elif [[ "$violated" == "true" ]]; then
    echo " 🔴"
  else
    echo ""
  fi
}

# below_min_grade <prev> <last> <floor> — true when |last − prev| is under the
# metric's materiality floor, i.e. the change is too small to grade.
below_min_grade() {
  awk -v a="$1" -v b="$2" -v m="$3" 'BEGIN { d = b - a; if (d < 0) d = -d; exit !(d < m) }'
}

# ---------------------------------------------------------------------------
# Compare metrics across all files
# ---------------------------------------------------------------------------

# Track totals and individual findings for synopsis
TOTAL_ALERTS=0
TOTAL_WARNINGS=0
# Each entry: "severity|metric_name|detail"
# severity: 1=ALERT, 2=WARN (for sort: 1 sorts first = highest severity)
ALERT_LOG=()

log_alert() {
  local severity="$1" name="$2" detail="$3"
  ALERT_LOG+=("${severity}|${name}|${detail}")
  if [[ "$severity" == "1" ]]; then
    TOTAL_ALERTS=$((TOTAL_ALERTS + 1))
  else
    TOTAL_WARNINGS=$((TOTAL_WARNINGS + 1))
  fi
}

LOW_COVERAGE_SEEN=false
KNOWN_NOTES=()

compare_metric_set() {
  local label="$1"
  shift
  local defs=("$@")
  local has_data=false
  local section_output=""

  for def in "${defs[@]}"; do
    IFS='|' read -r path name unit warn alert zero_alert abs_op abs_threshold rate min_grade check_id <<< "$def"

    # Sibling data_coverage path for CloudWatch-statistic values. A value with
    # low coverage was averaged over only part of the window — mark it.
    local cov_path=""
    case "$path" in
      # The worst reader's lag: the coverage of the reader it came from.
      "reduce .rds_readers_extended[]?.aurora_replica_lag.Maximum"*)
        cov_path='(reduce .rds_readers_extended[]? as $r (null; if $r.aurora_replica_lag.Maximum != null
          and (. == null or $r.aurora_replica_lag.Maximum > .aurora_replica_lag.Maximum) then $r else . end)).aurora_replica_lag.data_coverage' ;;
      *.Average|*.Maximum|*.Minimum|*.Sum) cov_path="${path%.*}.data_coverage" ;;
    esac
    # A total with a failed request: what the other requests counted is a lower bound (≥).
    local lb_path=""
    case "$path" in
      ".alb.http_5xx_per_hour_all "*) lb_path=".alb.http_5xx_per_hour_all_at_least" ;;
      ".alb.rejected_connections_all") lb_path=".alb.rejected_connections_all_at_least" ;;
    esac

    # Extract (and rate-normalize) the value from every file up front.
    local vals=() covs=() lbs=() i
    for (( i=0; i<${#ORDERED_FILES[@]}; i++ )); do
      local val lb=false
      val=$(get_val "${ORDERED_FILES[$i]}" "$path")
      if [[ "$val" == "null" && -n "$lb_path" ]]; then
        val=$(get_val "${ORDERED_FILES[$i]}" "$lb_path")
        [[ "$val" != "null" ]] && lb=true
      fi
      lbs+=("$lb")
      if [[ "$rate" == "rate" && "$val" != "null" ]]; then
        val=$(awk -v v="$val" -v h="${FILE_HOURS[$i]}" 'BEGIN { printf "%.4f", v / h }')
      fi
      vals+=("$val")
      if [[ -n "$cov_path" ]]; then
        covs+=("$(get_val "${ORDERED_FILES[$i]}" "$cov_path")")
      else
        covs+=("null")
      fi
    done

    local last_val prev_val
    last_val=$(arr_last "${vals[@]}")
    prev_val=$(arr_prev "${vals[@]}")

    if [[ "$last_val" == "null" && "$prev_val" == "null" ]]; then
      continue
    fi
    has_data=true

    # Determine grading direction:
    #   invert — decrease is the regression (higher is better)
    #   info   — context values (throughput, container counts); shown but never graded
    local direction="normal"
    case "$name" in
      *"Cache Hit"*|*"Freeable Memory"*) direction="invert" ;;
      *"Requests"*|*"Traffic"*|*"Containers"*) direction="info" ;;
    esac

    # Build the row: name, then value for each file, then delta + status
    local row
    row=$(printf "  %-28s" "$name")

    # Values for each file — check each against absolute threshold
    local last_known=""
    for (( i=0; i<${#ORDERED_FILES[@]}; i++ )); do
      local val="${vals[$i]}" ws_name display
      ws_name=$(jq -r '.metadata.workspace' "${ORDERED_FILES[$i]}")
      display=$(fmt_val "$val" "$unit")
      [[ "${lbs[$i]}" == true ]] && display="≥$display"
      # Mark values whose underlying datapoint coverage was < 75% of the window
      if [[ "${covs[$i]}" != "null" ]] && awk -v c="${covs[$i]}" 'BEGIN { exit !(c < 0.75) }'; then
        display+="*"
        LOW_COVERAGE_SEEN=true
      fi
      local abs_icon known=""
      abs_icon=$(check_abs_threshold "$val" "$abs_op" "$abs_threshold")
      # A failure an open issue covers (verdict.known_failures) is shown as known, not failed,
      # if this value is the one that failed: a judged value (what's left after the known
      # issues) keeps its own grade.
      if [[ -n "$check_id" && ( -z "$abs_op" || "$abs_icon" == *🔴* ) ]]; then
        known=$(jq -r --arg c "$check_id" '[.verdict.known_failures[]? | select(.check == $c) | .issues[].issue] | unique | join(", ")' "${ORDERED_FILES[$i]}" 2>/dev/null || true)
      fi
      [[ $i -eq $(( ${#ORDERED_FILES[@]} - 1 )) ]] && last_known="$known"
      if [[ -n "$known" ]]; then
        row+=$(printf "  %12s" "${display}ᴷ")
        KNOWN_NOTES+=("$name = $display in $ws_name ($(basename "${ORDERED_FILES[$i]}")): known, $known")
      elif [[ -n "$abs_icon" ]]; then
        row+=$(printf "  %9s%s" "$display" "$abs_icon")
        if [[ "$abs_op" == "lt0" && "$abs_icon" == *⚠️* ]]; then
          log_alert 2 "$name" "$display in $ws_name (goal 0; fails at ${abs_threshold})"
        elif [[ "$abs_op" == "warn" ]]; then
          log_alert 2 "$name" "$display in $ws_name (warning at ${abs_threshold})"
        else
          log_alert 1 "$name" "$display in $ws_name (threshold: ${abs_op%0} ${abs_threshold})"
        fi
      else
        row+=$(printf "  %12s" "$display")
      fi
    done

    # Delta between last two
    local change delta
    change=$(pct_change "$prev_val" "$last_val")
    if [[ "$change" == "999" ]]; then
      # old value was 0 — percentage undefined
      delta="0→new"
    elif [[ "$change" != "null" ]]; then
      local sign=""
      local is_positive
      is_positive=$(awk -v c="$change" 'BEGIN { print (c > 0) ? "true" : "false" }')
      [[ "$is_positive" == "true" ]] && sign="+"
      delta="${sign}${change}%"
    else
      delta="—"
    fi

    # Status (relative change). Skip grading when the absolute change is below
    # the metric's materiality floor — percentage deltas on near-zero values
    # are noise, not regressions. Zero-alert metrics are exempt from the floor
    # so a 0 → non-zero regression can never be suppressed by one.
    local icon
    if [[ -n "$min_grade" && "$zero_alert" != "true" && "$prev_val" != "null" && "$last_val" != "null" && "$direction" != "info" ]] && \
       below_min_grade "$prev_val" "$last_val" "$min_grade"; then
      icon="  ok"
    else
      icon=$(status_icon "$change" "$warn" "$alert" "$zero_alert" "$prev_val" "$last_val" "$direction")
    fi
    # A newer lower bound floors the change ("≥": an "ok" is unproven), an older one caps it
    # ("≤": a rise is unproven), and with both the change is unknown — as in the cron table.
    local last_lb prev_lb
    last_lb=$(arr_last "${lbs[@]}"); prev_lb=$(arr_prev "${lbs[@]}")
    if [[ "$change" != "null" && "$last_lb" == true && "$prev_lb" == true ]]; then
      delta="?"; icon="  —"
    elif [[ "$change" != "null" && "$last_lb" == true ]]; then
      delta="≥$delta"; [[ "$icon" == *ok* ]] && icon="  —"
    elif [[ "$change" != "null" && "$prev_lb" == true ]]; then
      delta="≤$delta"; [[ "$icon" == *ALERT* || "$icon" == *WARN* ]] && icon="  —"
    fi
    row+=$(printf "  %9s" "$delta")
    # Warning-only metrics never grade past WARN; a known failure in the newest run isn't graded.
    [[ "$abs_op" == "warn" && "$icon" == *ALERT* ]] && icon="  WARN"
    [[ -n "$last_known" && "$icon" == *ALERT* || -n "$last_known" && "$icon" == *WARN* ]] && icon="  KNOWN"
    row+="$icon"

    case "$icon" in
      *ALERT*) log_alert 1 "$name" "delta ${change}% (threshold: ${alert}%)" ;;
      *WARN*)  log_alert 2 "$name" "delta ${change}% (threshold: ${warn}%)" ;;
    esac

    section_output+="${row}"$'\n'
  done

  if [[ "$has_data" == true ]]; then
    echo "$label"
    echo "$section_output"
  fi
}

# Print header
header=$(printf "  %-28s" "Metric")
for f in "${ORDERED_FILES[@]}"; do
  ws=$(jq -r '.metadata.workspace' "$f")
  header+=$(printf "  %12s" "$ws")
done
header+=$(printf "  %9s" "Delta")
header+="  Status"
echo "$header"

separator=""
for (( i=0; i < ${#header}; i++ )); do separator+="-"; done
echo "$separator"

compare_metric_set "Fleet Server" "${FLEET_DEFS[@]}"
compare_metric_set "Fleet Server Network" "${NETWORK_DEFS[@]}"
compare_metric_set "Loadtest Containers" "${LOADTEST_DEFS[@]}"
compare_metric_set "RDS Writer" "${RDS_WRITER_DEFS[@]}"
compare_metric_set "Redis" "${REDIS_DEFS[@]}"
compare_metric_set "apns-mock" "${APNS_MOCK_DEFS[@]}"
compare_metric_set "apns-mock Redis" "${APNS_REDIS_DEFS[@]}"
compare_metric_set "ALB" "${ALB_DEFS[@]}"
compare_metric_set "RDS Writer (extended)" "${RDS_WRITER_EXT_DEFS[@]}"
compare_metric_set "Aurora Replication" "${RDS_READER_EXT_DEFS[@]}"
compare_metric_set "Redis (extended)" "${REDIS_EXT_DEFS[@]}"
compare_metric_set "Errors & Restarts" "${OTHER_DEFS[@]}"

# ---------------------------------------------------------------------------
# RDS Reader comparison (dynamic — one row per reader across files)
# ---------------------------------------------------------------------------
# Readers are trickier since different workspaces may have different reader
# counts. We compare by position (first reader vs first reader).
has_readers=false
for f in "${ORDERED_FILES[@]}"; do
  if jq -e '.rds_readers | length > 0' "$f" >/dev/null 2>&1; then
    has_readers=true
    break
  fi
done

if [[ "$has_readers" == true ]]; then
  echo "RDS Readers"
  for idx in 0 1 2; do
    last_file=$(arr_last "${ORDERED_FILES[@]}")
    if ! jq -e ".rds_readers[$idx]" "$last_file" >/dev/null 2>&1; then
      continue
    fi

    for metric_pair in \
      "cpu_utilization.Average|Reader $((idx+1)) CPU|%|15|30|lt|90|5" \
      "database_connections.Average|Reader $((idx+1)) Conns||50|100|||50" \
      "read_iops.Average|Reader $((idx+1)) Read IOPS||50|100|||200"; do
      IFS='|' read -r mpath mname munit mwarn malert mabs_op mabs_threshold mmin_grade <<< "$metric_pair"
      full_path=".rds_readers[$idx].$mpath"

      row=$(printf "  %-28s" "$mname")
      local_vals=()
      for f in "${ORDERED_FILES[@]}"; do
        val=$(get_val "$f" "$full_path")
        local_vals+=("$val")
        ws_name=$(jq -r '.metadata.workspace' "$f")
        abs_icon=$(check_abs_threshold "$val" "$mabs_op" "$mabs_threshold")
        if [[ -n "$abs_icon" ]]; then
          row+=$(printf "  %9s%s" "$(fmt_val "$val" "$munit")" "$abs_icon")
          log_alert 1 "$mname" "$(fmt_val "$val" "$munit") in $ws_name (threshold: ${mabs_op} ${mabs_threshold})"
        else
          row+=$(printf "  %12s" "$(fmt_val "$val" "$munit")")
        fi
      done

      prev_val=$(arr_prev "${local_vals[@]}")
      last_val=$(arr_last "${local_vals[@]}")
      change=$(pct_change "$prev_val" "$last_val")
      if [[ "$change" != "null" ]]; then
        sign=""
        is_positive=$(awk -v c="$change" 'BEGIN { print (c > 0) ? "true" : "false" }')
        [[ "$is_positive" == "true" ]] && sign="+"
        row+=$(printf "  %8s%%" "${sign}${change}")
      else
        row+=$(printf "  %9s" "—")
      fi

      if [[ -n "$mmin_grade" && "$prev_val" != "null" && "$last_val" != "null" ]] && \
         below_min_grade "$prev_val" "$last_val" "$mmin_grade"; then
        icon="  ok"
      else
        icon=$(status_icon "$change" "$mwarn" "$malert" "false" "$prev_val" "$last_val")
      fi
      row+="$icon"
      case "$icon" in
        *ALERT*) log_alert 1 "$mname" "delta ${change}% (threshold: ${malert}%)" ;;
        *WARN*)  log_alert 2 "$mname" "delta ${change}% (threshold: ${mwarn}%)" ;;
      esac
      echo "$row"
    done
  done
  echo ""
fi


# ---------------------------------------------------------------------------
# Top SQL comparison (Performance Insights, load by average active sessions)
# ---------------------------------------------------------------------------
# The historical expectation is "same as previous load test": the set of top
# statements should stay stable release over release. A NEW statement entering
# the top-N, or a large load increase for an existing one, usually points at a
# query regression or a new hot code path.
#
# Statements are matched across runs by their full tokenized SQL text (stable
# because Performance Insights normalizes literals to placeholders). Rows are
# ordered by the newest run's ranking, then statements only seen in older runs.
print_top_sql_section() {
  local label="$1" src="$2"

  # One jq pass over all files. TSV rows: flag, delta, sql, then one
  # "load #rank" cell per run ("—" when the statement isn't in that run's top-N).
  local tsv
  tsv=$(jq -s -r --arg src "$src" '
    [ .[] | (if $src == "writer"
             then .rds_performance_insights.writer
             else .rds_performance_insights.readers[0].top_sql
             end) // [] ] as $runs
    | ($runs | length) as $n
    | $runs[$n-1] as $newest
    | $runs[$n-2] as $prev
    | if ($newest | length) == 0 or ($prev | length) == 0 then empty
      else
        ( ($newest + ($runs | add)) | map(.sql)
          | reduce .[] as $s ([]; if index($s) then . else . + [$s] end)
        ) as $keys
        | $keys[] as $sql
        | [ $runs[] | (map(select(.sql == $sql)) | .[0]) ] as $entries
        | $entries[$n-1] as $ne
        | $entries[$n-2] as $pe
        | ( if $ne == null or $pe == null or ($pe.load_avg // 0) <= 0 then null
            else (($ne.load_avg - $pe.load_avg) / $pe.load_avg * 100 * 10 | round / 10)
            end ) as $delta
        | ( if $ne != null and $pe == null then "NEW"
            elif $ne == null then "-"
            elif $delta == null then "ok"
            elif $delta >= 100 then "ALERT"
            elif $delta >= 50 then "WARN"
            else "ok" end ) as $flag
        | [ $flag,
            (if $flag == "NEW" then "new"
             elif $delta == null then "-"
             else (if $delta > 0 then "+" else "" end) + ($delta | tostring) + "%" end),
            ($sql | gsub("\\s+"; " ") | .[0:44]),
            ($entries[] | if . then "\(.load_avg) #\(.rank)" else "-" end)
          ] | @tsv
      end
  ' "${ORDERED_FILES[@]}" 2>/dev/null) || tsv=""
  [[ -z "$tsv" ]] && return

  echo "$label (load by AAS; matched on full tokenized SQL)"
  local hdr f
  hdr=$(printf "  %-46s" "Statement")
  for f in "${ORDERED_FILES[@]}"; do
    hdr+=$(printf "  %13s" "$(jq -r '.metadata.workspace' "$f")")
  done
  hdr+=$(printf "  %8s  %s" "Delta" "Status")
  echo "$hdr"

  local line
  while IFS= read -r line; do
    local fields
    IFS=$'\t' read -r -a fields <<< "$line"
    local flag="${fields[0]}" delta="${fields[1]}" sql="${fields[2]}"
    local row
    row=$(printf "  %-46s" "$sql")
    local i
    for (( i=3; i<${#fields[@]}; i++ )); do
      row+=$(printf "  %13s" "${fields[$i]}")
    done
    row+=$(printf "  %8s  %s" "$delta" "$flag")
    echo "$row"
    case "$flag" in
      ALERT) log_alert 1 "$label" "load delta ${delta} for: ${sql}" ;;
      WARN)  log_alert 2 "$label" "load delta ${delta} for: ${sql}" ;;
      NEW)   log_alert 2 "$label" "new statement in top-N: ${sql}" ;;
    esac
  done <<< "$tsv"
  echo ""
}

print_top_sql_section "Top SQL — RDS Writer" writer
print_top_sql_section "Top SQL — RDS Reader 1" reader

# ---------------------------------------------------------------------------
# Cron timings (cron_schedules / cron_jobs / vuln_phases)
# ---------------------------------------------------------------------------
# Graded on each job's max duration (or, if longer, how long it had been
# running at the window end) between the two most recent runs:
#   WARN  — max grew > 50% and > 60s;  ALERT — grew ≥ 100% and > 60s.
# Also WARN for any job over 10 minutes in a schedule that runs hourly or more
# often: the hourly query_aggregated_stats job took 13–17 min at 100k hosts
# with 200 scheduled reports and no other metric moved. Whole runs are graded
# only for schedules without per-job data (no debug logging). Rows where every
# run stays under 10s are hidden. Runs collected before cron timings existed
# have no cron keys and show "—". The duration helpers below are a copy of
# JQ_FMT_DUR in collect-metrics.sh (each script runs standalone): change both.
CRON_COMPARE_JQ='
def pad2: tostring | if length < 2 then "0" + . else . end;
def fmt_d:
  if . == null then "—"
  elif . < 1 then "\(. * 1000 | round)ms"
  elif . < 10 then (. * 100 | round) as $c | "\($c / 100 | floor).\($c % 100 | pad2)s"
  elif . < 60 then (. * 10 | round) as $c | "\($c / 10 | floor).\($c % 10)s"
  elif . < 3600 then round as $r | "\($r / 60 | floor)m\($r % 60 | pad2)s"
  else round as $r | "\($r / 3600 | floor)h\($r % 3600 / 60 | floor | pad2)m" end;
def fmt_iv:
  if . == null then "?"
  elif . >= 3600 and (. % 3600) == 0 then "\(. / 3600)h"
  elif . >= 60 and (. % 60) == 0 then "\(. / 60)m"
  else "\(.)s" end;
def pad($n): tostring | if length < $n then . + " " * ($n - length) else . end;
def lpad($n): tostring | if length < $n then " " * ($n - length) + . else . end;
def eff: if . == null then null
         else [.max_s, .unfinished_s] | map(select(. != null)) | if length > 0 then max else null end end;
def is_lb: . != null and .unfinished_s != null and (.max_s == null or .unfinished_s > .max_s);
def cell: if . == null then "—" else (.avg_s | fmt_d) + "/" + (if is_lb then "≥" else "" end) + (eff | fmt_d) end;
def growth($p; $l):
  ($p | eff) as $pe | ($l | eff) as $le
  | if $pe == null and $le == null then {d: "—", s: "—"}
    elif $pe == null then {d: "new", s: "—"}
    elif $le == null then {d: "gone", s: "—"}
    else ($le - $pe) as $abs
      | (if $pe > 0 then $abs / $pe * 100 else null end) as $pct
      | ($p | is_lb) as $pLb | ($l | is_lb) as $lLb
      | {d: (if $pct == null then (if $abs > 0 then "0→new" else "0%" end)
             else (if $pct > 0 then "+" else "" end) + ($pct | round | tostring) + "%" end),
         s: (if $abs <= 60 then "ok" elif $pct == null or $pct >= 100 then "ALERT" elif $pct > 50 then "WARN" else "ok" end),
         from: ((if $pLb then "≥" else "" end) + ($pe | fmt_d)),
         to: ((if $lLb then "≥" else "" end) + ($le | fmt_d))}
      # A value still running at its window end is a lower bound. An older bound
      # caps the real growth (≤: a WARN/ALERT is unproven), a newer bound floors
      # it (≥: an "ok" is unproven), and with both the change is unknown.
      | if $pLb and $lLb then .d = "?" | .s = "—"
        elif $pLb then .d = "≤" + .d | (if .s == "WARN" or .s == "ALERT" then .s = "—" else . end)
        elif $lLb then .d = "≥" + .d | (if .s == "ok" then .s = "—" else . end)
        else . end
    end;

. as $runs | ($runs | length) as $n
| [ $runs[] | .metadata.workspace ] as $ws
| [ $runs[] | (.cron_schedules // {}) ] as $S
| [ $runs[] | (.cron_jobs // {}) ] as $J
| [ $runs[] | (.vuln_phases // {}) ] as $V
| select(([ $S[], $J[], $V[] | length ] | add) > 0)
# Growth between two runs is not graded when either collection missed data
# (failed or truncated queries, or a window the log group only partly holds):
# the missing range could hold the real max.
| [ $runs[] | .cron_collection // {} | ((.failed_queries // 0) > 0 or .truncated == true or (.clipped_s // 0) > 0) ] as $partialRuns
| ($partialRuns[-1] or $partialRuns[-2]) as $partial
| def grade($p; $l): growth($p; $l) | if $partial and (.s == "ok" or .s == "WARN" or .s == "ALERT") then .s = "—" else . end;
  def row($name; $cells; $g): {name: $name, cells: $cells, d: $g.d, s: $g.s};
  def logs($name; $g; $hourly):
    (if $g.s == "ALERT" or $g.s == "WARN" then
       "L\t\(if $g.s == "ALERT" then 1 else 2 end)\t\($name)\tmax \($g.from) → \($g.to) (\($g.d))"
     else empty end),
    ($hourly[] | "L\t2\t\($name)\t\(if .lb then "still running at window end after " else "took " end)\(.v | fmt_d) in \(.ws) (schedule runs every \(.iv | fmt_iv); expected < 10m)");
  # Runs whose value is over 10 minutes in an hourly-or-faster schedule.
  def hourly_flags($vals; $ivs; $on):
    [ range(0; $n) as $i | select($on[$i]) | ($vals[$i] | eff) as $v | $ivs[$i] as $iv
      | select($v != null and $iv != null and $iv <= 3660 and $v > 600)
      | {i: $i, v: $v, iv: $iv, ws: $ws[$i], lb: ($vals[$i] | is_lb)} ];
  def cells($vals; $flags): [ range(0; $n) as $i | ($vals[$i] | cell) + (if any($flags[]; .i == $i) then " ⚠" else "" end) ];
  def shown($vals; $g; $flags): ($flags | length) > 0 or $g.s == "WARN" or $g.s == "ALERT"
                                or any($vals[]; (eff // 0) >= 10);

  [
  "T\tCron — avg/max per run  (≥ still running at window end; ⚠ over 10m in an hourly-or-faster schedule)",
  {hdr: true},
  ( range(0; $n) as $i | $runs[$i]
    | select(($S[$i] | length) == 0 and ($J[$i] | length) == 0)
    | if ($V[$i] | length) > 0 then "T\t  (no schedule or job timings in \($ws[$i]); vulnerabilities phases only)"
      else "T\t  (no cron data in \($ws[$i]): \(.cron_collection.status // "collected before cron timings were added"))" end ),
  ( range(0; $n) as $i | $runs[$i].cron_collection // {}
    | select((.failed_queries // 0) > 0 or .truncated == true or (.clipped_s // 0) > 0)
    | "T\t  (partial cron data in \($ws[$i]): \([ (if (.failed_queries // 0) > 0 then "\(.failed_queries) failed quer(ies)" else empty end),
                                                   (if .truncated then "truncated" else empty end),
                                                   (if (.clipped_s // 0) > 0 then "first \(.clipped_s | fmt_d) of the window not in the log group" else empty end) ] | join(", ")) — growth vs this run not graded)" ),
  ( [ $S[], $J[] | keys[] ] | unique
    | map(. as $sc | {sc: $sc, top: ([ ($S[-1][$sc] | eff), ($J[-1][$sc] // {} | .[] | eff) ] | map(. // 0) | max)})
    | sort_by(-.top, .sc)[] | .sc as $sc
    | [ $S[] | .[$sc] ] as $runVals
    # Each run is checked against its own interval; the heading shows the latest known one.
    | [ $S[] | .[$sc].interval_s ] as $ivs
    | [ $J[] | (.[$sc] // {} | length) > 0 ] as $hasJobs
    | ($hasJobs[-1] or $hasJobs[-2]) as $jobsGraded
    | ([ $J[] | (.[$sc] // {}) | keys[] ] | unique) as $jobs
    | [ $jobs[] as $j | [ $J[] | .[$sc][$j] ] as $vals
        | grade($vals[-2]; $vals[-1]) as $g
        | hourly_flags($vals; $ivs; [ range(0; $n) | true ]) as $f
        | select(shown($vals; $g; $f))
        | {j: $j, vals: $vals, g: $g, f: $f, top: ($vals[-1] | eff // 0)} ] as $shownJobs
    | (if $jobsGraded then {d: "", s: ""} else grade($runVals[-2]; $runVals[-1]) end) as $rg
    | hourly_flags($runVals; $ivs; [ $hasJobs[] | not ]) as $rf
    | select(($shownJobs | length) > 0 or shown($runVals; $rg; $rf))
    | row("\($sc) [every \([ $ivs[] | select(. != null) ] | last | fmt_iv)]"; cells($runVals; $rf); $rg),
      logs("Cron run \($sc)"; $rg; $rf),
      ( $shownJobs | sort_by(-.top, .j)[]
        | row("  " + .j; cells(.vals; .f); .g),
          logs("Cron job \($sc)/\(.j)"; .g; .f) ),
      ( ($jobs | length) - ($shownJobs | length) | select(. > 0)
        | "T\t    (\(.) more job(s) under 10s in every run)" ) ),
  "T\t",
  ( select(([ $V[] | length ] | add) > 0)
    | "T\tVulnerabilities cron phases — avg/max per run",
      ( [ $V[] | .total ] as $vals | grade($vals[-2]; $vals[-1]) as $g
        | row("all phases (total)"; cells($vals; []); $g), logs("Vuln phases total"; $g; []) ),
      ( [ $V[] | (.phases // {}) | keys[] ] | unique | .[] as $p
        | [ $V[] | .phases[$p] ] as $vals | grade($vals[-2]; $vals[-1]) as $g
        | select(shown($vals; $g; []))
        | row("  " + $p; cells($vals; []); $g), logs("Vuln phase \($p)"; $g; []) ),
      "T\t" )
  ] as $out
  | ([ $out[] | objects | .name // empty | length ] + [20] | max + 2) as $w
  | $out[]
  | if type == "string" then .
    elif .hdr then "T\t  " + ("Schedule (whole run) / job" | pad($w)) + ([ $ws[] | lpad(17) ] | join(""))
                   + "  " + ("Δmax" | lpad(7)) + "  Status"
    else "T\t  " + (.name | pad($w)) + (.cells | map(lpad(17)) | join("")) + "  " + (.d | lpad(7)) + "  " + .s end
'

print_cron_section() {
  local out line sev name detail
  if ! out=$(jq -s -r "$CRON_COMPARE_JQ" "${ORDERED_FILES[@]}"); then
    echo "Warning: cron timings section skipped: jq failed (error above)." >&2
    return
  fi
  [[ -z "$out" ]] && return
  while IFS= read -r line; do
    case "$line" in
      T$'\t'*) echo "${line#T$'\t'}" ;;
      L$'\t'*)
        IFS=$'\t' read -r _ sev name detail <<< "$line"
        log_alert "$sev" "$name" "$detail"
        ;;
    esac
  done <<< "$out"
}

print_cron_section

if [[ "$LOW_COVERAGE_SEEN" == true ]]; then
  echo "* value had <75% datapoint coverage in that run's window — treat with caution"
  echo ""
fi
if [[ ${#KNOWN_NOTES[@]} -gt 0 ]]; then
  echo "ᴷ failed, but an open fleetdm/fleet issue covers it, so that run didn't fail on it:"
  printf '  %s\n' "${KNOWN_NOTES[@]}"
  echo ""
fi

# ---------------------------------------------------------------------------
# Synopsis — all alerts and warnings sorted by severity (highest first)
# ---------------------------------------------------------------------------
echo "==============================="
if [[ ${#ALERT_LOG[@]} -gt 0 ]]; then
  printf "Synopsis: %d alert(s), %d warning(s)\n\n" "$TOTAL_ALERTS" "$TOTAL_WARNINGS"
  # Sort by severity field (1=ALERT before 2=WARN)
  printf '%s\n' "${ALERT_LOG[@]}" | sort -t'|' -k1,1n | while IFS='|' read -r sev name detail; do
    if [[ "$sev" == "1" ]]; then
      printf "  🔴 ALERT: %s — %s\n" "$name" "$detail"
    else
      printf "  ⚠️  WARN:  %s — %s\n" "$name" "$detail"
    fi
  done
else
  echo "✅ All metrics within thresholds"
fi
