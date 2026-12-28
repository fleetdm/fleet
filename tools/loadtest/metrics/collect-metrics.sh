#!/usr/bin/env bash
#
# collect-metrics.sh - Collect AWS CloudWatch metrics for a Fleet load test environment.
#
# Usage:
#   ./collect-metrics.sh --workspace <name> [options]
#
# Options:
#   -w, --workspace NAME  Terraform workspace name (required)
#   -i, --interval RANGE  Window length. Accepts <N>h, <N>m, or a bare integer (treated as hours). Default: 3h
#   -e, --end WHEN        End of the window. Accepts an absolute UTC timestamp
#                         (2026-08-28T02:28:58Z) or a relative age (<N>h / <N>m / bare
#                         integer hours, meaning "that long ago"). Default: now.
#                         Combine with --interval to grab an arbitrary past range, e.g.
#                         "--interval 90m --end 2h" = the 90 minutes ending 2 hours ago.
#   -f, --from WHEN       Start of the window, as an absolute UTC timestamp. Use instead of
#                         --interval: "--from 2026-10-01T17:45:00Z --to 2026-10-01T19:30:00Z".
#   -t, --to WHEN         End of the window, as an absolute UTC timestamp: --end with a timestamp.
#   -c, --category CAT    Run category for filing output: baseline | migration | mdm | long-running | ticket.
#                         Files output under runs/<category>/<workspace>/. Omit to use runs/<workspace>/.
#   -n, --note TEXT       Free-form note about this collection (e.g. what was being exercised).
#                         Embedded as metadata.note; omitted from the JSON when not given.
#   -o, --output FILE     Output file path (default: runs/[<category>/]<workspace>/<workspace>-<date>Z-<interval>.json)
#   -r, --region REGION   AWS region (default: us-east-2)
#   -k, --known-issues FILE  Failures that open fleetdm/fleet issues already cover (default:
#                         known-issues.json next to this script; "none" turns them off). A
#                         matched failure is KNOWN and doesn't fail the run; once its issue is
#                         closed the check counts again.
#   --notify-url-env VAR  Post the verdict to the webhook URL in environment variable VAR
#                         (Slack incoming webhook or Workflow webhook, {"text": ...}).
#   -h, --help            Show this help message
#
# The script discovers AWS resources by naming convention from the Terraform workspace name,
# then collects CloudWatch metrics averaged over the window [end - interval, end]. An
# instance that has been torn down is found from its CloudWatch metrics instead, so a past
# window can still be collected. Windows that start more than 63 days ago are refused:
# CloudWatch keeps only hourly data after that.
#
# Exit status: 0 when every threshold passes, 2 when any fails (the verdict says which),
# 1 on usage or discovery errors. Deadlocks fail at 5 or more per hour; Fleet server errors fail
# at 1,000 or more per 4 hours and warn at any (the goal is 0). Warnings, including long cron
# jobs, are listed but never fail the run.
# Thresholds are calibrated on lt2-longrunning-10k (README, "Verdict and outages").
#
# Required: aws cli v2, jq

set -euo pipefail

# ---------------------------------------------------------------------------
# Dependency check
# ---------------------------------------------------------------------------
for cmd in aws jq; do
  command -v "$cmd" >/dev/null 2>&1 || { echo "Error: '$cmd' is required but not found in PATH." >&2; exit 1; }
done

usage() {
  sed -n '3,/^# Required/p' "$0" | sed 's/^# \?//'
  exit "${1:-0}"
}

# ---------------------------------------------------------------------------
# Parse arguments
# ---------------------------------------------------------------------------
WORKSPACE=""
OUTPUT=""
REGION="us-east-2"
INTERVAL_INPUT="3h"
INTERVAL_GIVEN=false
END_INPUT=""
FROM_INPUT=""
TO_INPUT=""
CATEGORY=""
NOTE=""
KNOWN_FILE=""
NOTIFY_ENV=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    -w|--workspace)  WORKSPACE="$2"; shift 2 ;;
    -i|--interval)   INTERVAL_INPUT="$2"; INTERVAL_GIVEN=true; shift 2 ;;
    -e|--end)        END_INPUT="$2"; shift 2 ;;
    -f|--from)       FROM_INPUT="$2"; shift 2 ;;
    -t|--to)         TO_INPUT="$2"; shift 2 ;;
    -c|--category)   CATEGORY="$2"; shift 2 ;;
    -n|--note)       NOTE="$2"; shift 2 ;;
    -o|--output)     OUTPUT="$2"; shift 2 ;;
    -r|--region)     REGION="$2"; shift 2 ;;
    -k|--known-issues) KNOWN_FILE="$2"; shift 2 ;;
    --notify-url-env) NOTIFY_ENV="$2"; shift 2 ;;
    -h|--help)       usage 0 ;;
    -*)              echo "Unknown option: $1" >&2; usage 1 ;;
    *)               echo "Unknown argument: $1. Use --workspace to specify the workspace name." >&2; usage 1 ;;
  esac
done

if [[ -z "$WORKSPACE" ]]; then
  echo "Error: --workspace is required." >&2
  usage 1
fi

# The workspace name is interpolated into output file paths, so constrain it to a
# conservative slug. This rejects path separators / "../" (no writes outside runs/)
# and matches the Terraform workspace naming conventions documented in the README.
if [[ ! "$WORKSPACE" =~ ^[A-Za-z0-9][A-Za-z0-9_-]*$ ]]; then
  echo "Error: --workspace must match ^[A-Za-z0-9][A-Za-z0-9_-]*$ (letters, digits, '-', '_'). Got: '$WORKSPACE'" >&2
  exit 1
fi

if [[ -n "$CATEGORY" ]]; then
  case "$CATEGORY" in
    baseline|migration|mdm|long-running|ticket) ;;
    *) echo "Error: --category must be one of: baseline, migration, mdm, long-running, ticket. Got: '$CATEGORY'" >&2; exit 1 ;;
  esac
fi

# The note is free-form prose, but it is embedded in JSON that gets committed and
# rendered in the dashboard, so reject control characters (newlines included) and
# cap the length to keep runs greppable and the run list legible.
if [[ -n "$NOTE" ]]; then
  if [[ "$NOTE" == *$'\n'* || "$NOTE" =~ [[:cntrl:]] ]]; then
    echo "Error: --note must be a single line without control characters." >&2
    exit 1
  fi
  if [[ "${#NOTE}" -gt 500 ]]; then
    echo "Error: --note must be 500 characters or fewer (got ${#NOTE})." >&2
    exit 1
  fi
fi

# Parse interval: accept "<N>h", "<N>m", or a bare integer (interpreted as hours).
if [[ "$INTERVAL_INPUT" =~ ^([0-9]+)([hm]?)$ ]]; then
  INTERVAL_NUM="${BASH_REMATCH[1]}"
  INTERVAL_UNIT="${BASH_REMATCH[2]:-h}"
else
  echo "Error: --interval must be of the form '3h', '30m', or a bare positive integer (hours). Got: '$INTERVAL_INPUT'" >&2
  exit 1
fi

if [[ "$INTERVAL_NUM" -lt 1 ]]; then
  echo "Error: --interval must be a positive integer." >&2
  exit 1
fi

case "$INTERVAL_UNIT" in
  h) INTERVAL_SECONDS=$((INTERVAL_NUM * 3600)) ;;
  m) INTERVAL_SECONDS=$((INTERVAL_NUM * 60)) ;;
esac
INTERVAL_LABEL="${INTERVAL_NUM}${INTERVAL_UNIT}"

if [[ -n "$TO_INPUT" ]]; then
  if [[ -n "$END_INPUT" ]]; then
    echo "Error: use --to or --end, not both." >&2
    exit 1
  fi
  if [[ ! "$TO_INPUT" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]]; then
    echo "Error: --to must be a UTC timestamp (2026-08-28T02:28:58Z). Got: '$TO_INPUT'" >&2
    exit 1
  fi
  END_INPUT="$TO_INPUT"
fi

# Resolve the end of the window: now, an absolute UTC timestamp, or a relative age.
if [[ -z "$END_INPUT" ]]; then
  END_TIME=$(date -u +"%Y-%m-%dT%H:%M:%SZ")
elif [[ "$END_INPUT" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]]; then
  END_TIME="$END_INPUT"
elif [[ "$END_INPUT" =~ ^([0-9]+)([hm]?)$ ]]; then
  end_num="${BASH_REMATCH[1]}"; end_unit="${BASH_REMATCH[2]:-h}"
  if [[ "$(uname)" == "Darwin" ]]; then
    case "$end_unit" in
      h) END_TIME=$(date -u -v-${end_num}H +"%Y-%m-%dT%H:%M:%SZ") ;;
      m) END_TIME=$(date -u -v-${end_num}M +"%Y-%m-%dT%H:%M:%SZ") ;;
    esac
  else
    case "$end_unit" in
      h) END_TIME=$(date -u -d "${end_num} hours ago" +"%Y-%m-%dT%H:%M:%SZ") ;;
      m) END_TIME=$(date -u -d "${end_num} minutes ago" +"%Y-%m-%dT%H:%M:%SZ") ;;
    esac
  fi
else
  echo "Error: --end must be a UTC timestamp (2026-08-28T02:28:58Z) or a relative age ('2h', '90m', or a bare integer meaning hours). Got: '$END_INPUT'" >&2
  exit 1
fi

# --from replaces --interval: the window runs from it to the end. CloudWatch periods are
# whole minutes, so the window is trimmed to one.
if [[ -n "$FROM_INPUT" ]]; then
  if [[ "$INTERVAL_GIVEN" == true ]]; then
    echo "Error: use --from or --interval, not both." >&2
    exit 1
  fi
  if [[ ! "$FROM_INPUT" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]]; then
    echo "Error: --from must be a UTC timestamp (2026-08-28T02:28:58Z). Got: '$FROM_INPUT'" >&2
    exit 1
  fi
  if [[ "$(uname)" == "Darwin" ]]; then
    from_epoch=$(date -j -u -f "%Y-%m-%dT%H:%M:%SZ" "$FROM_INPUT" +%s)
    end_epoch=$(date -j -u -f "%Y-%m-%dT%H:%M:%SZ" "$END_TIME" +%s)
  else
    from_epoch=$(date -u -d "$FROM_INPUT" +%s)
    end_epoch=$(date -u -d "$END_TIME" +%s)
  fi
  INTERVAL_SECONDS=$(( (end_epoch - from_epoch) / 60 * 60 ))
  if (( INTERVAL_SECONDS < 60 )); then
    echo "Error: --from must be at least a minute before the end of the window." >&2
    exit 1
  fi
  if (( INTERVAL_SECONDS % 3600 == 0 )); then
    INTERVAL_LABEL="$((INTERVAL_SECONDS / 3600))h"
  else
    INTERVAL_LABEL="$((INTERVAL_SECONDS / 60))m"
  fi
fi

TIMESTAMP="$END_TIME"
# Wall-clock time this run actually executed. Distinct from the window end once
# --end is used to collect a historical range.
COLLECTED_AT=$(date -u +"%Y-%m-%dT%H:%M:%SZ")
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# Runs are filed under runs/[<category>/]<workspace>/. compare-metrics.sh discovers
# them recursively, so the category subfolder is purely for human organization.
METRICS_DIR="${SCRIPT_DIR}/runs${CATEGORY:+/$CATEGORY}/${WORKSPACE}"
mkdir -p "$METRICS_DIR"
END_STAMP="${END_TIME//:/}"
END_STAMP="${END_STAMP/T/-}"
OUTPUT="${OUTPUT:-${METRICS_DIR}/${WORKSPACE}-${END_STAMP}-${INTERVAL_LABEL}.json}"

# ---------------------------------------------------------------------------
# Known issues: failures that an open fleetdm/fleet issue already covers (known-issues.json).
# A matched failure is reported as KNOWN and doesn't fail the run. When the issue is closed the
# entry stops matching, so the check counts again and the synopsis says to remove the entry.
# Unreachable GitHub: entries count as open, and the synopsis says the state wasn't checked.
# ---------------------------------------------------------------------------
KNOWN_FILE="${KNOWN_FILE:-$SCRIPT_DIR/known-issues.json}"
KNOWN_ACTIVE="[]"
KNOWN_CLOSED="[]"
# issue_state <owner/repo#N>: {"state", "closed_at", "milestone"}, or nothing if GitHub can't be reached.
issue_state() {
  local repo="${1%%#*}" n="${1##*#}" out=""
  if command -v gh >/dev/null 2>&1; then
    out=$(gh api "repos/$repo/issues/$n" 2>/dev/null || true)
  fi
  if [[ -z "$out" ]]; then
    out=$(curl -fsS -m 10 -H 'Accept: application/vnd.github+json' "https://api.github.com/repos/$repo/issues/$n" 2>/dev/null || true)
  fi
  [[ -n "$out" ]] && echo "$out" | jq -c '{state, closed_at, milestone: (.milestone.title // null)}' 2>/dev/null || true
}
if [[ "$KNOWN_FILE" != none && -f "$KNOWN_FILE" ]]; then
  known_entries=$(jq -c --arg ws "$WORKSPACE" '[.entries[] | select((.workspaces // []) == [] or (.workspaces | index($ws)))]' "$KNOWN_FILE") \
    || { echo "Error: can't read $KNOWN_FILE" >&2; exit 1; }
  known_states="{}"
  for ref in $(echo "$known_entries" | jq -r '.[].issue' | sort -u); do
    st=$(issue_state "$ref")
    known_states=$(jq -n --argjson s "$known_states" --arg r "$ref" --argjson v "${st:-null}" '$s + {($r): $v}')
  done
  KNOWN_ACTIVE=$(jq -n --argjson e "$known_entries" --argjson s "$known_states" \
    '[$e[] | . + {state: ($s[.issue].state // "unchecked")} | select(.state != "closed")]')
  KNOWN_CLOSED=$(jq -n --argjson e "$known_entries" --argjson s "$known_states" \
    '[$e[] | select($s[.issue].state == "closed") | . + {closed_at: $s[.issue].closed_at, milestone: $s[.issue].milestone}]')
  echo "Known issues ($KNOWN_FILE): $(echo "$KNOWN_ACTIVE" | jq length) open, $(echo "$KNOWN_CLOSED" | jq length) closed, $(echo "$KNOWN_ACTIVE" | jq '[.[] | select(.state == "unchecked")] | length') unchecked"
elif [[ "$KNOWN_FILE" != none ]]; then
  echo "Known issues: $KNOWN_FILE not found, none applied" >&2
fi
# Ensure the parent dir exists even when a custom --output path is given.
mkdir -p "$(dirname "$OUTPUT")"

# ---------------------------------------------------------------------------
# Time window: <interval> ending now
# ---------------------------------------------------------------------------
# START_TIME is END_TIME minus the interval, so an explicit --end shifts the whole
# window into the past rather than just changing its length.
if [[ "$(uname)" == "Darwin" ]]; then
  END_EPOCH_TMP=$(date -j -u -f "%Y-%m-%dT%H:%M:%SZ" "$END_TIME" +%s)
  START_TIME=$(date -u -r $((END_EPOCH_TMP - INTERVAL_SECONDS)) +"%Y-%m-%dT%H:%M:%SZ")
else
  END_EPOCH_TMP=$(date -u -d "$END_TIME" +%s)
  START_TIME=$(date -u -d "@$((END_EPOCH_TMP - INTERVAL_SECONDS))" +"%Y-%m-%dT%H:%M:%SZ")
fi

# Epoch equivalents of the window bounds, used by Logs Insights and ECS stopped-task
# filtering. The -u flag matters on macOS: without it, `date -j -f` parses the UTC
# timestamp as local wall time and the epoch is off by the UTC offset.
if [[ "$(uname)" == "Darwin" ]]; then
  START_EPOCH=$(date -j -u -f "%Y-%m-%dT%H:%M:%SZ" "$START_TIME" +%s)
  END_EPOCH=$(date -j -u -f "%Y-%m-%dT%H:%M:%SZ" "$END_TIME" +%s)
else
  START_EPOCH=$(date -u -d "$START_TIME" +%s)
  END_EPOCH=$(date -u -d "$END_TIME" +%s)
fi

# Max 5-min data points expected in this window (minimum 1 to avoid div-by-zero
# on sub-5-minute intervals).
MAX_POINTS=$(( INTERVAL_SECONDS / 300 ))

# CloudWatch keeps 1-minute data for 15 days, 5-minute data until 63 days, then hourly, and
# a request whose period isn't a multiple of what's kept returns nothing. Most checks need
# 5-minute data, so an older window would come back almost empty and could still pass.
WINDOW_AGE_DAYS=$(( ($(date -u +%s) - START_EPOCH) / 86400 ))
if (( WINDOW_AGE_DAYS >= 63 )); then
  echo "Error: the window starts $WINDOW_AGE_DAYS days ago. CloudWatch keeps 5-minute data for 63 days and only hourly data after that, which the checks can't use." >&2
  exit 1
fi

# Period for the whole-window aggregates: the window, rounded up to a period CloudWatch still has.
WINDOW_PERIOD=$INTERVAL_SECONDS
if (( WINDOW_AGE_DAYS >= 15 )); then
  WINDOW_PERIOD=$(( (INTERVAL_SECONDS + 299) / 300 * 300 ))
fi

# Resolution for the outage signals (tasks running vs desired). A request is capped at 1,440
# datapoints.
if (( WINDOW_AGE_DAYS < 15 && INTERVAL_SECONDS / 60 <= 1440 )); then
  FINE_PERIOD=60
elif (( WINDOW_AGE_DAYS < 63 && INTERVAL_SECONDS / 300 <= 1440 )); then
  FINE_PERIOD=300
else
  FINE_PERIOD=3600
fi

# Performance Insights aligns the requested window to a multiple of
# --period-in-seconds. With period=3600 a sub-hour window collapses (aligned
# start == aligned end, zero datapoints) and a 30m window can expand to 2h, so
# Top SQL silently comes back empty or for the wrong time range. Keep the period
# small enough that alignment error stays bounded, while capping the datapoint
# count for long windows. Valid PI periods: 1, 60, 300, 3600, 86400.
if (( INTERVAL_SECONDS <= 21600 )); then
  PI_PERIOD=300      # <= 6h: at most 72 points, alignment error <= 5m
else
  PI_PERIOD=3600     # longer windows: hour alignment is a small relative skew
fi
[[ $MAX_POINTS -lt 1 ]] && MAX_POINTS=1

echo "Collecting metrics for workspace: $WORKSPACE"
echo "Region: $REGION"
echo "Interval: ${INTERVAL_LABEL}"
echo "Time range: $START_TIME → $END_TIME"
echo ""

# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------

# get_metric <namespace> <metric_name> <dimensions> <period> <statistics...>
# Returns JSON with Datapoints
get_metric() {
  local ns="$1" metric="$2" dims="$3" period="$4"
  shift 4
  local stats=("$@")

  aws cloudwatch get-metric-statistics \
    --namespace "$ns" \
    --metric-name "$metric" \
    --dimensions $dims \
    --start-time "$START_TIME" \
    --end-time "$END_TIME" \
    --period "$period" \
    --statistics "${stats[@]}" \
    --region "$REGION" \
    --output json 2>/dev/null || echo '{"Datapoints":[],"failed":true}'
}

# collect_metric <namespace> <metric_name> <dimensions> <statistics...>
# Returns JSON object with the metric values and data_coverage info.
# Uses the full interval as one period for the aggregate, plus 5-min periods
# to count actual data points for coverage reporting.
# Note: data_coverage is a 0-1 ratio (1.0 == full coverage), not a percentage.
collect_metric() {
  local ns="$1" metric="$2" dims="$3"
  shift 3
  local stats=("$@")

  local result fine
  result=$(get_metric "$ns" "$metric" "$dims" "$WINDOW_PERIOD" "${stats[@]}")
  fine=$(get_metric "$ns" "$metric" "$dims" 300 SampleCount)

  local dp_count
  dp_count=$(echo "$fine" | jq '[.Datapoints[]] | length')

  # Extract the single datapoint, rounding numbers to 4 decimal places.
  # 4 (not 2) because seconds-scale metrics like ALB TargetResponseTime average
  # in the 0.001-0.05s range — 2-decimal rounding flattened them to 0.
  local datapoint
  datapoint=$(echo "$result" | jq '.Datapoints[0] // null | if . then with_entries(if .value | type == "number" then .value = (.value * 10000 | round / 10000) else . end) else null end')

  jq -n \
    --argjson dp "$datapoint" \
    --argjson dp_count "$dp_count" \
    --argjson max_points "$MAX_POINTS" \
    'if $dp then $dp + {"data_points": $dp_count, "max_points": $max_points, "data_coverage": (if $dp_count > 0 then ($dp_count / $max_points * 100 | round / 100) else 0 end)} else null end'
}

# collect_ecs_utilization <cluster> <services> <utilized_metric> <reserved_metric>
# Computes utilization as Sum(Utilized) / Sum(Reserved) * 100 using Container Insights.
# This matches the ECS Performance Dashboard formula and gives accurate service-wide
# percentages. <services> is one service or a space-separated list, summed together
# (osquery-perf runs one service per container with stable host identities). Returns
# JSON with Average, Minimum, Maximum as percentages, plus data_coverage info.
collect_ecs_utilization() {
  local cluster="$1" services="$2" util_metric="$3" resv_metric="$4"
  local svc dims dir i=0

  # Get utilized and reserved at 5-min granularity using Sum stat. Each service's points go
  # to a file: a day of them for a dozen services is too big for shell arguments.
  dir=$(mktemp -d)
  for svc in $services; do
    i=$((i + 1))
    dims="Name=ClusterName,Value=$cluster Name=ServiceName,Value=$svc"
    get_metric "ECS/ContainerInsights" "$util_metric" "$dims" 300 Sum > "$dir/util-$i.json"
    get_metric "ECS/ContainerInsights" "$resv_metric" "$dims" 300 Sum > "$dir/resv-$i.json"
  done
  local sum_by_ts='{Datapoints: ([.[].Datapoints // [] | .[]] | group_by(.Timestamp) | map({Timestamp: .[0].Timestamp, Sum: (map(.Sum) | add)}))}'
  local util_raw resv_raw
  util_raw=$(jq -s "$sum_by_ts" "$dir"/util-*.json 2>/dev/null || echo '{"Datapoints":[]}')
  resv_raw=$(jq -s "$sum_by_ts" "$dir"/resv-*.json 2>/dev/null || echo '{"Datapoints":[]}')
  rm -rf "$dir"

  # Compute utilization percentage per 5-min period, then derive avg/min/max.
  # As above, data_coverage is a 0-1 ratio (1.0 == full coverage), not a percentage.
  jq -n \
    --argjson util "$util_raw" \
    --argjson resv "$resv_raw" \
    --argjson max_points "$MAX_POINTS" \
    '
    # Build lookup of reserved by timestamp
    ($resv.Datapoints | map({(.Timestamp): .Sum}) | add // {}) as $resv_map |
    # Calculate percentage for each utilized datapoint where reserved exists
    [($util.Datapoints // [])[] |
      . as $dp |
      ($resv_map[$dp.Timestamp] // null) as $r |
      select($r != null and $r > 0) |
      ($dp.Sum / $r * 100)
    ] |
    if length > 0 then
      {
        Average: (add / length * 100 | round / 100),
        Minimum: (min * 100 | round / 100),
        Maximum: (max * 100 | round / 100),
        Unit: "Percent",
        data_points: length,
        max_points: $max_points,
        data_coverage: (length / $max_points * 100 | round / 100)
      }
    else null end'
}

# collect_ecs_per_task <cluster> <service> <utilized_metric> <reserved_metric>
# Container Insights emits one datapoint per task per period, so at the service
# dimension Average is the mean task and Maximum is the hottest. Both divided by
# the per-task reservation give the spread across containers, which the
# service-wide Sum/Sum figure in collect_ecs_utilization averages away. A large
# spread means the load balancer is not distributing evenly.
collect_ecs_per_task() {
  local cluster="$1" service="$2" util_metric="$3" resv_metric="$4"
  local dims="Name=ClusterName,Value=$cluster Name=ServiceName,Value=$service"

  local util_raw resv_raw
  util_raw=$(get_metric "ECS/ContainerInsights" "$util_metric" "$dims" 300 Average Maximum)
  resv_raw=$(get_metric "ECS/ContainerInsights" "$resv_metric" "$dims" 300 Average)

  jq -n --argjson util "$util_raw" --argjson resv "$resv_raw" '
    ([($resv.Datapoints // [])[].Average] | if length > 0 then (add / length) else null end) as $reserved |
    [($util.Datapoints // [])[].Average] as $avgs |
    [($util.Datapoints // [])[].Maximum] as $maxs |
    if $reserved == null or $reserved <= 0 or ($avgs | length) == 0 then null
    else
      (($avgs | add / length) / $reserved * 100) as $a |
      (($maxs | max) / $reserved * 100) as $m |
      {
        avg_pct: ($a * 100 | round / 100),
        max_pct: ($m * 100 | round / 100),
        spread_pct: (($m - $a) * 100 | round / 100)
      }
    end'
}

# describe_tasks <cluster> <arn>...: describe-tasks takes at most 100 tasks a call.
describe_tasks() {
  local cluster="$1"
  shift
  while (( $# > 0 )); do
    aws ecs describe-tasks --cluster "$cluster" --tasks "${@:1:100}" \
      --region "$REGION" --output json 2>/dev/null || echo '{"tasks":[]}'
    shift $(( $# < 100 ? $# : 100 ))
  done | jq -s '{tasks: [.[].tasks[]?]}'
}

# collect_service_health <cluster> <service>
# Abnormal stops and start spread scoped to one service. Unlike the
# cluster-wide loadtest check further down, this filters by service so a
# restart elsewhere in the cluster is not attributed here.
collect_service_health() {
  local cluster="$1" service="$2"
  local stopped stopped_arns details abnormal=0

  stopped=$(aws ecs list-tasks --cluster "$cluster" --service-name "$service" --desired-status STOPPED \
    --region "$REGION" --output json 2>/dev/null || echo '{"taskArns":[]}')
  stopped_arns=$(echo "$stopped" | jq -r '.taskArns[]')

  if [[ -n "$stopped_arns" ]]; then
    details=$(describe_tasks "$cluster" $stopped_arns)
    # The CLI prints timestamps with a local offset, so compare instants, not strings.
    abnormal=$(echo "$details" | jq --argjson start "$START_EPOCH" --argjson wend "$END_EPOCH" \
      "$JQ_TS_EPOCH$JQ_STOP_DEFS"'
      [.tasks[] | select(.stoppedAt) | (.stoppedAt | ts_epoch) as $t
        | select($t >= $start and $t <= $wend) | select(stop_kind != null)] | length')
  fi

  local running running_arns
  running=$(aws ecs list-tasks --cluster "$cluster" --service-name "$service" --desired-status RUNNING \
    --region "$REGION" --output json 2>/dev/null || echo '{"taskArns":[]}')
  running_arns=$(echo "$running" | jq -r '.taskArns[]')

  details='{"tasks":[]}'
  if [[ -n "$running_arns" ]]; then
    details=$(describe_tasks "$cluster" $running_arns)
  fi

  echo "$details" | jq --argjson now "$END_EPOCH" --argjson abnormal "${abnormal:-0}" "$JQ_TS_EPOCH"'
    [.tasks[] | select(.startedAt) | (.startedAt | ts_epoch) as $e | {
      task_id: (.taskArn | split("/") | last),
      started_at: .startedAt,
      started_epoch: $e,
      uptime_min: (($now - $e) / 60 * 100 | round / 100)
    }] | sort_by(.started_epoch) | map(del(.started_epoch)) as $tasks |
    (if ($tasks | length) > 1
     then (($tasks | first.uptime_min) - ($tasks | last.uptime_min)) * 100 | round / 100
     else 0 end) as $spread |
    {
      abnormal_stops: $abnormal,
      running_tasks: ($tasks | length),
      start_spread_min: $spread,
      start_spread_alert: ($spread > 10),
      tasks: $tasks
    }' 2>/dev/null || echo '{"abnormal_stops": null, "running_tasks": null}'
}

# jq helper: parse AWS CLI timestamps to epoch seconds. The CLI renders
# datetimes as ISO 8601 with fractional seconds and a UTC *or local* offset
# (e.g. "2026-07-10T10:00:00.123000-05:00"), so neither plain strptime nor
# lexicographic comparison against a "...Z" string is safe.
JQ_TS_EPOCH='def ts_epoch:
  sub("\\.[0-9]+"; "") |
  if endswith("Z") then strptime("%Y-%m-%dT%H:%M:%SZ") | mktime
  else capture("(?<t>.+)(?<s>[+-])(?<h>[0-9]{2}):?(?<m>[0-9]{2})$") |
    ((.t | strptime("%Y-%m-%dT%H:%M:%S") | mktime)
     - (if .s == "+" then 1 else -1 end) * ((.h | tonumber) * 3600 + (.m | tonumber) * 60))
  end;'

# jq helper: why an ECS task stopped, or null for a normal stop. An OOM kill (exit 137,
# "OutOfMemoryError: Container killed due to memory usage") and a health-check replacement
# ("Task failed ELB health checks", which can exit 0) are abnormal; so is any other
# non-zero exit.
JQ_STOP_DEFS='def stop_why: ([.stoppedReason // "", (.containers[]? | .reason // "")] | join(" "));
def stop_kind:
  stop_why as $why
  | if ($why | test("OutOfMemory"; "i")) then "oom"
    elif ($why | test("health check"; "i")) then "health_check"
    elif ([.containers[]? | select(.exitCode != null and .exitCode > 0)] | length > 0) then "exit_code"
    else null end;'

# collect_task_availability <cluster> <service...>
# Running vs desired tasks across the window, from Container Insights. ECS forgets
# stopped tasks after about an hour, so this is what still shows a crash loop afterwards,
# even once the instance is torn down. Periods where desired changed or a deployment ran
# don't count, and neither does the period after a change while new tasks start, so a
# deliberate scale or redeploy isn't an outage. A dip counts as a whole period, cut to the
# window: CloudWatch rounds the start down, so the first period can begin before it.
# A day of 1-minute data for several services is too big for shell arguments, so the
# datapoints go through files.
collect_task_availability() {
  local cluster="$1"; shift
  local svc dims dir i=0
  dir=$(mktemp -d)
  echo '[]' > "$dir/points-0.json"
  for svc in "$@"; do
    i=$((i + 1))
    dims="Name=ClusterName,Value=$cluster Name=ServiceName,Value=$svc"
    get_metric "ECS/ContainerInsights" "RunningTaskCount" "$dims" "$FINE_PERIOD" Minimum > "$dir/r"
    get_metric "ECS/ContainerInsights" "DesiredTaskCount" "$dims" "$FINE_PERIOD" Minimum Maximum > "$dir/d"
    get_metric "ECS/ContainerInsights" "DeploymentCount" "$dims" "$FINE_PERIOD" Maximum > "$dir/x"
    jq -n --slurpfile r "$dir/r" --slurpfile d "$dir/d" --slurpfile x "$dir/x" '
      ($d[0].Datapoints | map({(.Timestamp): .}) | add // {}) as $dm |
      ($x[0].Datapoints | map({(.Timestamp): .Maximum}) | add // {}) as $xm |
      [$r[0].Datapoints[] | select($dm[.Timestamp]) | {
        t: .Timestamp, running: .Minimum,
        desired_min: $dm[.Timestamp].Minimum, desired_max: $dm[.Timestamp].Maximum,
        deploys: ($xm[.Timestamp] // 1)}]' > "$dir/points-$i.json"
  done
  # Steady state and deficits are judged per service, then combined per period: summed first,
  # one service's extra task (ECS starts a replacement before stopping an unhealthy task)
  # would hide another's missing one.
  jq -s --argjson period "$FINE_PERIOD" --argjson ws "$START_EPOCH" --argjson we "$END_EPOCH" "$JQ_TS_EPOCH"'
    [.[] | map(. + {e: (.t | ts_epoch)}) | sort_by(.e) as $s
      | range(0; $s | length) as $i | $s[$i] + {
        steady: ($s[$i].desired_min == $s[$i].desired_max and $s[$i].deploys <= 1 and $s[$i].desired_max > 0
                 and ($i == 0 or $s[$i - 1].desired_max == $s[$i].desired_max))}]
    | [group_by(.e)[] | {
        e: .[0].e, running: (map(.running) | add), desired_max: (map(.desired_max) | add), steady: all(.steady),
        steady_desired: (map(select(.steady) | .desired_max) | add // 0),
        deficit: (map(select(.steady) | [.desired_max - .running, 0] | max) | add // 0)}] as $all |
    [$all[] | select(.steady_desired > 0)] as $judged |
    if ($all | length) == 0 then null else {
      desired: ([$all[].desired_max] | max),
      running_min: ([$all[] | select(.steady) | .running] | min),
      below_desired_minutes: ([$judged[] | select(.deficit > 0)
        | ([.e + $period, $we] | min) - ([.e, $ws] | max) | if . > 0 then . else 0 end]
        | add // 0 | . / 60 | ceil),
      worst_deficit_pct: ([$judged[] | .deficit / .steady_desired * 100] | max // 0 | . * 100 | round / 100),
      steady_periods: ($judged | length),
      periods: ($all | length),
      period_seconds: $period
    } end' "$dir"/points-*.json
  rm -rf "$dir"
}

# collect_lock_waits <dbi_resource_id>
# Sessions waiting on InnoDB row locks, per second, from Performance Insights. A row-lock
# pile-up lasts seconds, and a minute average spreads 30 waiting sessions over 20 seconds
# into a small number. A stall is a run of consecutive periods with at least
# LOCK_STALL_SESSIONS sessions waiting. longest_wait_seconds is the longest run of seconds
# with any session waiting: one statement stuck behind another's lock (a live query behind a
# host transfer waited 50 s and failed with "Lock wait timeout") never makes a pile-up.
# Falls back to 1-minute data when per-second data isn't available; resolution_seconds
# says which. PI pages its results, and per-second
# pages for a long window are too big for shell arguments, so they go to files.
LOCK_STALL_SESSIONS=5
collect_lock_waits() {
  local rid="$1" period periods chunk cs ce token page_dir n=0 failed=0
  local query='[{"Metric":"db.load.avg","GroupBy":{"Group":"db.wait_event","Dimensions":["db.wait_event.name"],"Limit":10}}]'
  # PI returns its series even where it has no data, as datapoints without a Value.
  local has_values='[.[].MetricList[]?.DataPoints[]? | select(.Value != null)] | length > 0'
  page_dir=$(mktemp -d)
  # PI returns a few hundred points per request, the last ones of the range (600 at 1 s,
  # about 6 hours at 60 s), so the window is fetched in chunks. Per-second data for windows
  # up to 6 hours; minute data beyond that, or when per-second data isn't there.
  periods="60"
  (( INTERVAL_SECONDS <= 21600 )) && periods="1 60"
  for period in $periods; do
    rm -f "$page_dir"/*.json
    failed=0
    chunk=$(( period == 1 ? 600 : 18000 ))
    cs=$START_EPOCH
    while (( cs < END_EPOCH && n < 400 )); do
      ce=$(( cs + chunk < END_EPOCH ? cs + chunk : END_EPOCH ))
      token=""
      while :; do
        n=$((n + 1))
        aws pi get-resource-metrics --service-type RDS --identifier "$rid" \
          --start-time "$cs" --end-time "$ce" --period-in-seconds "$period" \
          --metric-queries "$query" ${token:+--next-token "$token"} \
          --region "$REGION" --output json > "$page_dir/$n.json" 2>/dev/null \
          || { rm -f "$page_dir/$n.json"; failed=$((failed + 1)); break; }
        token=$(jq -r '.NextToken // empty' "$page_dir/$n.json")
        [[ -z "$token" || $n -ge 400 ]] && break
      done
      cs=$ce
    done
    jq -e -s "$has_values" "$page_dir"/*.json >/dev/null 2>&1 && break
  done
  if ! jq -e -s "$has_values" "$page_dir"/*.json >/dev/null 2>&1; then
    rm -rf "$page_dir"
    echo null
    return
  fi
  local stats raw ev known sql_dir cs2 ce2 token2 m=0
  stats='def lock_stats($pts; $period; $n):
    (reduce $pts[] as $p ({run: 0, longest: 0, stalls: 0, last: null};
      if $p.v >= $n then
        (if .run > 0 and .last != null and ($p.t - .last) == $period then .run += 1 else .run = 1 | .stalls += 1 end)
        | .longest = ([.longest, .run] | max) | .last = $p.t
      else .run = 0 | .last = $p.t end)) as $r
    | (reduce $pts[] as $p ({run: 0, longest: 0, last: null};
      if $p.v >= 0.5 then
        (if .run > 0 and .last != null and ($p.t - .last) == $period then .run += 1 else .run = 1 end)
        | .longest = ([.longest, .run] | max) | .last = $p.t
      else .run = 0 | .last = $p.t end)) as $w
    | {
        peak_sessions: ([$pts[].v] | max // 0 | . * 100 | round / 100),
        stall_seconds: ([$pts[] | select(.v >= $n)] | length * $period),
        longest_stall_seconds: ($r.longest * $period),
        stalls: $r.stalls,
        longest_wait_seconds: ($w.longest * $period)
      };'
  # Row-lock wait load per second, every row_lock_wait event summed; the judged series below
  # is this minus the known statements' load.
  jq -s "$JQ_TS_EPOCH"'
    [.[].MetricList // [] | .[] | (.Key.Dimensions["db.wait_event.name"] // "") as $ev | select($ev | test("row_lock_wait"))
     | .DataPoints[] | select(.Value != null) | {e: $ev, t: (.Timestamp | ts_epoch), v: .Value}]
    | unique_by([.e, .t]) | group_by(.t) | map({t: .[0].t, v: (map(.v) | add)}) | sort_by(.t)' \
    "$page_dir"/*.json > "$page_dir/points.raw" 2>/dev/null || echo '[]' > "$page_dir/points.raw"
  raw=$(jq --argjson period "$period" --argjson n "$LOCK_STALL_SESSIONS" --argjson failed "$failed" "$stats"'
    . as $pts | {resolution_seconds: $period, stall_sessions: $n} + lock_stats($pts; $period; $n)
    + (if $failed > 0 then {failed_requests: $failed} else {} end)' "$page_dir/points.raw" 2>/dev/null || echo null)

  # Known issues with a statement signature: Performance Insights gives the row-lock wait
  # load per statement (the statement that waits, not the one holding the lock). The known
  # statements' load is set apart and the checks are judged on the rest ("judged").
  known=$(echo "$KNOWN_ACTIVE" | jq -c '[.[] | select(.check == "row_locks" and .match != null)]')
  ev=$(jq -r -s '[.[].MetricList // [] | .[] | .Key.Dimensions["db.wait_event.name"] // empty | select(test("row_lock_wait"))] | unique | first // empty' "$page_dir"/*.json 2>/dev/null || true)
  if [[ "$raw" != null && -n "$ev" && "$(echo "$known" | jq length)" -gt 0 ]]; then
    sql_dir=$(mktemp -d)
    local sql_query
    sql_query=$(jq -nc --arg ev "$ev" '[{Metric: "db.load.avg", GroupBy: {Group: "db.sql_tokenized", Dimensions: ["db.sql_tokenized.statement"], Limit: 25}, Filter: {"db.wait_event.name": $ev}}]')
    cs2=$START_EPOCH
    while (( cs2 < END_EPOCH && m < 400 )); do
      ce2=$(( cs2 + chunk < END_EPOCH ? cs2 + chunk : END_EPOCH ))
      token2=""
      while :; do
        m=$((m + 1))
        aws pi get-resource-metrics --service-type RDS --identifier "$rid" \
          --start-time "$cs2" --end-time "$ce2" --period-in-seconds "$period" \
          --metric-queries "$sql_query" ${token2:+--next-token "$token2"} \
          --region "$REGION" --output json > "$sql_dir/$m.json" 2>/dev/null || { rm -f "$sql_dir/$m.json"; break; }
        token2=$(jq -r '.NextToken // empty' "$sql_dir/$m.json")
        [[ -z "$token2" || $m -ge 400 ]] && break
      done
      cs2=$ce2
    done
    if ls "$sql_dir"/*.json >/dev/null 2>&1; then
      # Only known load is taken off the raw series, so an attribution request that failed, or
      # a row_lock_wait event other than $ev, leaves its waits in the judged series.
      raw=$(jq -s --argjson raw "$raw" --argjson known "$known" --argjson period "$period" --argjson n "$LOCK_STALL_SESSIONS" \
        --slurpfile pts "$page_dir/points.raw" "$JQ_TS_EPOCH$stats"'
        [.[].MetricList // [] | .[]] as $ml
        | $pts[0] as $total
        | [$ml[] | select((.Key.Dimensions // {})["db.sql_tokenized.statement"] != null)] as $stm
        | ($known | map(.match) | join("|")) as $any
        | ([$stm[] | .Key.Dimensions["db.sql_tokenized.statement"] as $s | select($s | test($any))
            | .DataPoints[] | select(.Value != null) | {s: $s, t: (.Timestamp | ts_epoch), v: .Value}]
           | unique_by([.s, .t]) | group_by(.t) | map({key: (.[0].t | tostring), value: (map(.v) | add)}) | from_entries) as $kt
        | [$total[] | {t, v: ([.v - ($kt[.t | tostring] // 0), 0] | max)}] | sort_by(.t) as $rest
        | $raw + {
            judged: lock_stats($rest; $period; $n),
            known: [$known[] | .match as $re | {issue, match,
              session_seconds: ([$stm[] | select(.Key.Dimensions["db.sql_tokenized.statement"] | test($re)) | .DataPoints[] | .Value // 0] | add // 0
                                | . * $period | round),
              statements: [$stm[] | .Key.Dimensions["db.sql_tokenized.statement"] | select(test($re)) | .[0:80]] | unique}]
          }' "$sql_dir"/*.json 2>/dev/null || echo "$raw")
    fi
    rm -rf "$sql_dir"
  fi
  echo "$raw"
  rm -rf "$page_dir"
}

# ---------------------------------------------------------------------------
# max_iops_for_class <instance_class>
# Returns the max IOPS for a given Aurora instance class. Echoes 0 if unknown.
# Source: https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/AuroraMySQL.Managing.Performance.html
max_iops_for_class() {
  case "$1" in
    db.r6g.large)     echo 10000 ;;
    db.r6g.xlarge)    echo 15000 ;;
    db.r6g.2xlarge)   echo 20000 ;;
    db.r6g.4xlarge)   echo 20000 ;;
    db.r6g.8xlarge)   echo 40000 ;;
    db.r6g.12xlarge)  echo 40000 ;;
    db.r6g.16xlarge)  echo 80000 ;;
    db.r7g.large)     echo 10000 ;;
    db.r7g.xlarge)    echo 15000 ;;
    db.r7g.2xlarge)   echo 20000 ;;
    db.r7g.4xlarge)   echo 20000 ;;
    db.r7g.8xlarge)   echo 40000 ;;
    db.r7g.12xlarge)  echo 40000 ;;
    db.r7g.16xlarge)  echo 80000 ;;
    *)                echo 0 ;;
  esac
}

# calc_iops_util <riops_json> <wiops_json> <instance_class>
# Returns a JSON object with IOPS utilization details.
calc_iops_util() {
  local riops="$1" wiops="$2" inst_class="$3"
  local max_iops
  max_iops=$(max_iops_for_class "$inst_class")
  jq -n \
    --argjson riops "$riops" \
    --argjson wiops "$wiops" \
    --argjson max_iops "$max_iops" \
    --arg instance_class "${inst_class:-unknown}" \
    '{
      instance_class: $instance_class,
      max_iops: $max_iops,
      read_iops_avg: ($riops.Average // null),
      write_iops_avg: ($wiops.Average // null),
      total_iops_avg: (if ($riops.Average // null) and ($wiops.Average // null) then (($riops.Average + $wiops.Average) * 100 | round / 100) else null end),
      utilization_pct: (if $max_iops > 0 and ($riops.Average // null) and ($wiops.Average // null) then ((($riops.Average + $wiops.Average) / $max_iops * 100) * 100 | round / 100) else null end)
    }'
}

# vcpus_for_class <instance_class>
# Returns the vCPU count for a given Aurora instance class. Echoes 0 if unknown.
# Source: https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/Concepts.DBInstanceClass.html
vcpus_for_class() {
  case "$1" in
    db.r6g.large)     echo 2 ;;
    db.r6g.xlarge)    echo 4 ;;
    db.r6g.2xlarge)   echo 8 ;;
    db.r6g.4xlarge)   echo 16 ;;
    db.r6g.8xlarge)   echo 32 ;;
    db.r6g.12xlarge)  echo 48 ;;
    db.r6g.16xlarge)  echo 64 ;;
    db.r7g.large)     echo 2 ;;
    db.r7g.xlarge)    echo 4 ;;
    db.r7g.2xlarge)   echo 8 ;;
    db.r7g.4xlarge)   echo 16 ;;
    db.r7g.8xlarge)   echo 32 ;;
    db.r7g.12xlarge)  echo 48 ;;
    db.r7g.16xlarge)  echo 64 ;;
    *)                echo 0 ;;
  esac
}

# ---------------------------------------------------------------------------
# Resource name derivation
# ---------------------------------------------------------------------------
# Two possible naming schemes:
#   Root config:  cluster = fleet-<ws>-backend, rds = fleetdm-<ws>-mysql, redis = fleet-<ws>-redis
#   Infra module: cluster = fleet-<ws>,         rds = fleet-<ws>,         redis = fleet-<ws>

PREFIX="fleet-${WORKSPACE}"
# Aurora instance suffixes: the infra module's fleet-terraform names them one ... sixteen.
RDS_INSTANCE_KEYS="one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen"

# ---------------------------------------------------------------------------
# Discovery: find actual resource names
# ---------------------------------------------------------------------------
# Match whole names, never prefixes or substrings: workspace 493loadtest must not pick up
# 493loadtest-3's resources, live or in CloudWatch.
echo "Discovering resources..."

# ECS clusters — try both naming patterns
ECS_CLUSTER=""
for candidate in "${PREFIX}-backend" "${PREFIX}"; do
  if aws ecs describe-clusters --clusters "$candidate" --region "$REGION" \
       --query "clusters[?status=='ACTIVE'].clusterName" --output text 2>/dev/null | grep -q .; then
    ECS_CLUSTER="$candidate"
    break
  fi
done

# A torn-down instance has no cluster left, but CloudWatch keeps its Container Insights
# metrics, and list-metrics sees them for two weeks. Collect from those and skip what only
# the live ECS API knows: stopped tasks, service events and task uptime.
ECS_LIVE=true
if [[ -n "$ECS_CLUSTER" ]]; then
  echo "  ECS Cluster: $ECS_CLUSTER"
  ECS_SERVICE_NAMES=$(aws ecs list-services --cluster "$ECS_CLUSTER" --region "$REGION" --output json 2>/dev/null \
    | jq -r '.serviceArns[] | split("/") | last' || true)
else
  ECS_LIVE=false
  ECS_SERVICE_NAMES=""
  for candidate in "${PREFIX}" "${PREFIX}-backend"; do
    ECS_SERVICE_NAMES=$(aws cloudwatch list-metrics --namespace ECS/ContainerInsights --metric-name DesiredTaskCount \
      --dimensions Name=ClusterName,Value="$candidate" --region "$REGION" --output json 2>/dev/null \
      | jq -r '[.Metrics[].Dimensions[] | select(.Name == "ServiceName") | .Value] | unique | .[]' || true)
    if [[ -n "$ECS_SERVICE_NAMES" ]]; then
      ECS_CLUSTER="$candidate"
      break
    fi
  done
  if [[ -z "$ECS_CLUSTER" ]]; then
    # Older than list-metrics looks back: take the name with Fleet task counts in the window.
    for candidate in "${PREFIX}" "${PREFIX}-backend"; do
      samples=$(get_metric "ECS/ContainerInsights" "DesiredTaskCount" "Name=ClusterName,Value=$candidate Name=ServiceName,Value=fleet" \
        "$WINDOW_PERIOD" SampleCount | jq '[.Datapoints[].SampleCount] | add // 0')
      if [[ "$samples" != "0" ]]; then
        ECS_CLUSTER="$candidate"
        ECS_SERVICE_NAMES=$'fleet\nosquery_perf'
        break
      fi
    done
    # With stable_host_identities each osquery-perf container is its own service, numbered from 0.
    n=0
    while [[ -n "$ECS_CLUSTER" && $n -lt 200 ]]; do
      samples=$(get_metric "ECS/ContainerInsights" "DesiredTaskCount" "Name=ClusterName,Value=$ECS_CLUSTER Name=ServiceName,Value=osquery_perf_$n" \
        "$WINDOW_PERIOD" SampleCount | jq '[.Datapoints[].SampleCount] | add // 0')
      [[ "$samples" == "0" ]] && break
      ECS_SERVICE_NAMES+=$'\n'"osquery_perf_$n"
      n=$((n + 1))
    done
  fi
  if [[ -z "$ECS_CLUSTER" ]]; then
    # Without it every check would be skipped and the run would pass on nothing.
    echo "Error: workspace '$WORKSPACE' has no ECS cluster, and CloudWatch has no Fleet task counts for one in this window." >&2
    exit 1
  fi
  echo "  ECS Cluster: $ECS_CLUSTER (not running; collecting from CloudWatch only)"
fi

FLEET_SERVICE=""
APNS_MOCK_SERVICE=""
OSQUERY_PERF_SERVICES=()
LOADTEST_SERVICES=()

for svc in $ECS_SERVICE_NAMES; do
  case "$svc" in
    fleet)                        FLEET_SERVICE="$svc" ;;
    # osquery_perf_<n>: one service per container when stable_host_identities is on.
    osquery_perf|osquery_perf_*)  OSQUERY_PERF_SERVICES+=("$svc") ;;
    *apple-apns-mock)             APNS_MOCK_SERVICE="$svc" ;;
    loadtest-*)                   LOADTEST_SERVICES+=("$svc") ;;
  esac
done
OSQUERY_PERF_SERVICE="${OSQUERY_PERF_SERVICES[0]:-}"

echo "  Fleet Service: ${FLEET_SERVICE:-<not found>}"
echo "  osquery-perf Services: ${#OSQUERY_PERF_SERVICES[@]} found"
echo "  apns-mock Service: ${APNS_MOCK_SERVICE:-<not found>}"
echo "  Loadtest Services: ${#LOADTEST_SERVICES[@]} found"

# RDS — try both naming patterns
RDS_CLUSTER_ID=""
for candidate in "fleetdm-${WORKSPACE}-mysql" "${PREFIX}"; do
  if aws rds describe-db-clusters --db-cluster-identifier "$candidate" --region "$REGION" \
       --query "DBClusters[0].DBClusterIdentifier" --output text 2>/dev/null | grep -q .; then
    RDS_CLUSTER_ID="$candidate"
    break
  fi
done
echo "  RDS Cluster: ${RDS_CLUSTER_ID:-<not found>}"

# Get RDS instance identifiers (writer + readers)
RDS_WRITER_INSTANCE=""
RDS_READER_INSTANCES=()
if [[ -n "$RDS_CLUSTER_ID" ]]; then
  RDS_MEMBERS_JSON=$(aws rds describe-db-clusters --db-cluster-identifier "$RDS_CLUSTER_ID" --region "$REGION" \
    --query "DBClusters[0].DBClusterMembers" --output json 2>/dev/null || echo "[]")
  RDS_WRITER_INSTANCE=$(echo "$RDS_MEMBERS_JSON" | jq -r '.[] | select(.IsClusterWriter==true) | .DBInstanceIdentifier' | head -1)
  while IFS= read -r inst; do
    [[ -n "$inst" ]] && RDS_READER_INSTANCES+=("$inst")
  done < <(echo "$RDS_MEMBERS_JSON" | jq -r '.[] | select(.IsClusterWriter==false) | .DBInstanceIdentifier')
  echo "  RDS Writer: ${RDS_WRITER_INSTANCE:-<not found>}"
  echo "  RDS Readers: ${RDS_READER_INSTANCES[*]:-<none>}"
elif [[ "$ECS_LIVE" == false ]]; then
  # Torn down: find the instances from their CloudWatch metrics. Only readers report
  # AuroraReplicaLag, which tells the writer apart.
  while IFS= read -r inst; do
    [[ -z "$inst" ]] && continue
    lag=$(get_metric "AWS/RDS" "AuroraReplicaLag" "Name=DBInstanceIdentifier,Value=$inst" "$WINDOW_PERIOD" SampleCount \
      | jq '[.Datapoints[].SampleCount] | add // 0')
    if [[ "$lag" == "0" ]]; then
      RDS_WRITER_INSTANCE="$inst"
    else
      RDS_READER_INSTANCES+=("$inst")
    fi
  done < <(aws cloudwatch list-metrics --namespace AWS/RDS --metric-name CPUUtilization --region "$REGION" --output json 2>/dev/null \
    | jq -r --arg a "${PREFIX}" --arg b "fleetdm-${WORKSPACE}-mysql" --arg keys "${RDS_INSTANCE_KEYS// /|}" \
      '[.Metrics[].Dimensions[] | select(.Name == "DBInstanceIdentifier") | .Value
        | select(test("^(" + $a + "|" + $b + ")-(" + $keys + ")$"))] | unique | .[]' || true)
  if [[ -z "$RDS_WRITER_INSTANCE" && ${#RDS_READER_INSTANCES[@]} -eq 0 ]]; then
    # Older than list-metrics looks back: try both configs' instance names (a workspace uses one).
    for family in "${PREFIX}" "fleetdm-${WORKSPACE}-mysql"; do
      for n in $RDS_INSTANCE_KEYS; do
        inst="$family-$n"
        cpu=$(get_metric "AWS/RDS" "CPUUtilization" "Name=DBInstanceIdentifier,Value=$inst" "$WINDOW_PERIOD" SampleCount \
          | jq '[.Datapoints[].SampleCount] | add // 0')
        [[ "$cpu" == "0" ]] && continue
        lag=$(get_metric "AWS/RDS" "AuroraReplicaLag" "Name=DBInstanceIdentifier,Value=$inst" "$WINDOW_PERIOD" SampleCount \
          | jq '[.Datapoints[].SampleCount] | add // 0')
        if [[ "$lag" == "0" ]]; then RDS_WRITER_INSTANCE="$inst"; else RDS_READER_INSTANCES+=("$inst"); fi
      done
      if [[ -n "$RDS_WRITER_INSTANCE" || ${#RDS_READER_INSTANCES[@]} -gt 0 ]]; then break; fi
    done
  fi
  echo "  RDS Writer: ${RDS_WRITER_INSTANCE:-<not found>} (from CloudWatch)"
  echo "  RDS Readers: ${RDS_READER_INSTANCES[*]:-<none>}"
fi

# RDS instance class (for IOPS utilization calculation)
RDS_WRITER_INSTANCE_CLASS=""
if [[ -n "$RDS_WRITER_INSTANCE" ]]; then
  RDS_WRITER_INSTANCE_CLASS=$(aws rds describe-db-instances --db-instance-identifier "$RDS_WRITER_INSTANCE" --region "$REGION" \
    --query "DBInstances[0].DBInstanceClass" --output text 2>/dev/null || echo "")
fi

# RDS DbiResourceId for Performance Insights
RDS_WRITER_DBI_RESOURCE_ID=""
if [[ -n "$RDS_WRITER_INSTANCE" ]]; then
  RDS_WRITER_DBI_RESOURCE_ID=$(aws rds describe-db-instances --db-instance-identifier "$RDS_WRITER_INSTANCE" --region "$REGION" \
    --query "DBInstances[0].DbiResourceId" --output text 2>/dev/null || echo "")
fi

RDS_READER_DBI_RESOURCE_IDS=()
# Guard the expansion: bash 3.2 (macOS default) treats "${arr[@]}" on an empty
# array as an unbound-variable error under `set -u`.
if [[ ${#RDS_READER_INSTANCES[@]} -gt 0 ]]; then
  for reader in "${RDS_READER_INSTANCES[@]}"; do
    rid=$(aws rds describe-db-instances --db-instance-identifier "$reader" --region "$REGION" \
      --query "DBInstances[0].DbiResourceId" --output text 2>/dev/null || echo "")
    [[ -n "$rid" ]] && RDS_READER_DBI_RESOURCE_IDS+=("$rid")
  done
fi

# ElastiCache Redis — try both naming patterns
REDIS_REPLICATION_GROUP=""
for candidate in "${PREFIX}-redis" "${PREFIX}"; do
  if aws elasticache describe-replication-groups --replication-group-id "$candidate" --region "$REGION" \
       --query "ReplicationGroups[0].ReplicationGroupId" --output text 2>/dev/null | grep -q .; then
    REDIS_REPLICATION_GROUP="$candidate"
    break
  fi
done
echo "  Redis Replication Group: ${REDIS_REPLICATION_GROUP:-<not found>}"

REDIS_NODE_IDS=()
if [[ -n "$REDIS_REPLICATION_GROUP" ]]; then
  while IFS= read -r nid; do
    [[ -n "$nid" ]] && REDIS_NODE_IDS+=("$nid")
  done < <(aws elasticache describe-replication-groups --replication-group-id "$REDIS_REPLICATION_GROUP" --region "$REGION" \
    --query "ReplicationGroups[0].MemberClusters[]" --output json 2>/dev/null | jq -r '.[]')
  echo "  Redis Nodes: ${REDIS_NODE_IDS[*]:-<none>}"
fi

# Torn down: the node ids are <group>-001, -002, ... in CloudWatch.
CW_CACHE_CLUSTERS=""
if [[ "$ECS_LIVE" == false ]]; then
  CW_CACHE_CLUSTERS=$(aws cloudwatch list-metrics --namespace AWS/ElastiCache --metric-name EngineCPUUtilization \
    --region "$REGION" --output json 2>/dev/null \
    | jq -r '[.Metrics[].Dimensions[] | select(.Name == "CacheClusterId") | .Value] | unique | .[]' || true)
fi
if [[ -z "$REDIS_REPLICATION_GROUP" && "$ECS_LIVE" == false ]]; then
  for candidate in "${PREFIX}-redis" "${PREFIX}"; do
    while IFS= read -r nid; do
      [[ -n "$nid" ]] && REDIS_NODE_IDS+=("$nid")
    done < <(echo "$CW_CACHE_CLUSTERS" | grep -E "^${candidate}-[0-9]+$" || true)
    if [[ ${#REDIS_NODE_IDS[@]} -gt 0 ]]; then
      REDIS_REPLICATION_GROUP="$candidate"
      break
    fi
  done
  if [[ ${#REDIS_NODE_IDS[@]} -eq 0 ]]; then
    # Older than list-metrics looks back: try the infra module's node names.
    for n in 001 002 003 004 005; do
      cpu=$(get_metric "AWS/ElastiCache" "EngineCPUUtilization" "Name=CacheClusterId,Value=${PREFIX}-$n" "$WINDOW_PERIOD" SampleCount \
        | jq '[.Datapoints[].SampleCount] | add // 0')
      [[ "$cpu" != "0" ]] && REDIS_NODE_IDS+=("${PREFIX}-$n")
    done
    [[ ${#REDIS_NODE_IDS[@]} -gt 0 ]] && REDIS_REPLICATION_GROUP="${PREFIX}"
  fi
  echo "  Redis Nodes: ${REDIS_NODE_IDS[*]:-<none>} (from CloudWatch)"
fi

# The mock APNs server runs its own ElastiCache rather than sharing Fleet's, so
# a full-fleet push wave does not perturb the system under test. Only exists
# when the deployment enabled Apple MDM.
APNS_REDIS_REPLICATION_GROUP=""
if aws elasticache describe-replication-groups --replication-group-id "${PREFIX}-apns-mock" --region "$REGION" \
     --query "ReplicationGroups[0].ReplicationGroupId" --output text 2>/dev/null | grep -q .; then
  APNS_REDIS_REPLICATION_GROUP="${PREFIX}-apns-mock"
fi

APNS_REDIS_NODE_IDS=()
if [[ -n "$APNS_REDIS_REPLICATION_GROUP" ]]; then
  while IFS= read -r nid; do
    [[ -n "$nid" ]] && APNS_REDIS_NODE_IDS+=("$nid")
  done < <(aws elasticache describe-replication-groups --replication-group-id "$APNS_REDIS_REPLICATION_GROUP" --region "$REGION" \
    --query "ReplicationGroups[0].MemberClusters[]" --output json 2>/dev/null | jq -r '.[]')
elif [[ -n "$CW_CACHE_CLUSTERS" ]]; then
  while IFS= read -r nid; do
    [[ -n "$nid" ]] && APNS_REDIS_NODE_IDS+=("$nid")
  done < <(echo "$CW_CACHE_CLUSTERS" | grep -E "^${PREFIX}-apns-mock-[0-9]+$" || true)
  [[ ${#APNS_REDIS_NODE_IDS[@]} -gt 0 ]] && APNS_REDIS_REPLICATION_GROUP="${PREFIX}-apns-mock"
fi
echo "  apns-mock Redis: ${APNS_REDIS_REPLICATION_GROUP:-<not found>} (${APNS_REDIS_NODE_IDS[*]:-<none>})"

# ALB discovery. An instance can have several (the infra module has a public one and an
# internal "-int" one that carries the hosts), so take the one that served the most
# requests in the window. A torn-down instance's load balancers come from CloudWatch.
ALB_ARN_SUFFIX=""
ALB_TG_ARN_SUFFIX=""
ALB_CANDIDATES=$(aws elbv2 describe-load-balancers --region "$REGION" --output json 2>/dev/null \
  | jq -r --arg p "$PREFIX" '.LoadBalancers[] | select(.LoadBalancerName | IN($p, $p + "-int", $p + "-internal"))
    | .LoadBalancerArn | capture("(?<s>(app|net)/.*)").s' || true)
if [[ -z "$ALB_CANDIDATES" ]]; then
  # The dimension is app/<name>/<id>.
  ALB_CANDIDATES=$(aws cloudwatch list-metrics --namespace AWS/ApplicationELB --metric-name RequestCount \
    --region "$REGION" --output json 2>/dev/null \
    | jq -r --arg p "$PREFIX" '[.Metrics[].Dimensions[] | select(.Name == "LoadBalancer") | .Value
      | select(split("/")[1] | IN($p, $p + "-int", $p + "-internal"))] | unique | .[]' || true)
fi
alb_best=-1
for candidate in $ALB_CANDIDATES; do
  reqs=$(get_metric "AWS/ApplicationELB" "RequestCount" "Name=LoadBalancer,Value=$candidate" "$WINDOW_PERIOD" Sum \
    | jq '[.Datapoints[].Sum] | add // 0')
  if awk -v a="$reqs" -v b="$alb_best" 'BEGIN { exit !(a > b) }'; then
    alb_best="$reqs"
    ALB_ARN_SUFFIX="$candidate"
  fi
done
ALB_ARN=""
if [[ -n "$ALB_ARN_SUFFIX" ]]; then
  ALB_ARN=$(aws elbv2 describe-load-balancers --region "$REGION" --output json 2>/dev/null \
    | jq -r --arg s "$ALB_ARN_SUFFIX" '.LoadBalancers[] | select(.LoadBalancerArn | endswith($s)) | .LoadBalancerArn' || true)
  echo "  ALB: $ALB_ARN_SUFFIX"
fi
if [[ -n "$ALB_ARN" ]]; then

  # Find the target group for the fleet service (the internal load balancer also routes the APNs mock)
  ALB_TG_ARN=$(aws elbv2 describe-target-groups --load-balancer-arn "$ALB_ARN" --region "$REGION" --output json 2>/dev/null \
    | jq -r '[.TargetGroups[] | select(.TargetGroupName | test("apns") | not)][0].TargetGroupArn // empty' || echo "")
  if [[ -n "$ALB_TG_ARN" ]]; then
    ALB_TG_ARN_SUFFIX=$(echo "$ALB_TG_ARN" | grep -o 'targetgroup/.*')
    echo "  ALB Target Group: $ALB_TG_ARN_SUFFIX"
  fi
elif [[ -z "$ALB_ARN_SUFFIX" ]]; then
  echo "  ALB: <not found>"
fi

# Discover CloudWatch log group for Fleet server
# Try exact name matches first, then fall back to a broad search.
# Patterns: /ecs/<prefix>-backend/fleet, /ecs/<prefix>/fleet, <prefix> (bare)
FLEET_LOG_GROUP=""
for candidate in "/ecs/${PREFIX}-backend/fleet" "/ecs/${PREFIX}/fleet" "${PREFIX}"; do
  if aws logs describe-log-groups --log-group-name-prefix "$candidate" --region "$REGION" \
       --query "logGroups[0].logGroupName" --output text 2>/dev/null | grep -qxF "$candidate"; then
    FLEET_LOG_GROUP="$candidate"
    break
  fi
done
if [[ -z "$FLEET_LOG_GROUP" ]]; then
  # Broad search: a log group with fleet-<ws> or fleet-<ws>-backend as a path segment,
  # excluding Container Insights groups (which are metrics, not application logs).
  FLEET_LOG_GROUP=$(aws logs describe-log-groups --region "$REGION" --output json 2>/dev/null \
    | jq -r --arg p "$PREFIX" '.logGroups[].logGroupName | select(split("/") | any(. == $p or . == $p + "-backend")) | select(contains("containerinsights") | not)' \
    | head -1)
fi
echo "  Fleet Log Group: ${FLEET_LOG_GROUP:-<not found>}"

# Discover CloudWatch log group for apns-mock server
# Pattern: <prefix>-apple-apns-mock (bare name, not under /ecs/)
APNS_LOG_GROUP=""
if [[ -n "$APNS_MOCK_SERVICE" ]]; then
  candidate="${PREFIX}-apple-apns-mock"
  if aws logs describe-log-groups --log-group-name-prefix "$candidate" --region "$REGION" \
       --query "logGroups[0].logGroupName" --output text 2>/dev/null | grep -qxF "$candidate"; then
    APNS_LOG_GROUP="$candidate"
  fi
  # Fallback: broad search for a log group with fleet-<ws>-apple-apns-mock or fleet-<ws>-apns-mock
  # as a path segment, excluding Container Insights groups (which are metrics, not application logs).
  if [[ -z "$APNS_LOG_GROUP" ]]; then
    APNS_LOG_GROUP=$(aws logs describe-log-groups --region "$REGION" --output json 2>/dev/null \
      | jq -r --arg p "$PREFIX" '.logGroups[].logGroupName | select(split("/") | any(. == $p + "-apple-apns-mock" or . == $p + "-apns-mock")) | select(contains("containerinsights") | not)' \
      | head -1)
  fi
fi
echo "  apns-mock Log Group: ${APNS_LOG_GROUP:-<not found>}"

echo ""
echo "Collecting CloudWatch metrics..."

# ---------------------------------------------------------------------------
# Collect ECS Fleet Server metrics
FLEET_SERVER_METRICS="{}"
if [[ -n "$FLEET_SERVICE" ]]; then
  echo "  Fleet Server: CPU Utilization (Container Insights)..."
  fleet_cpu=$(collect_ecs_utilization "$ECS_CLUSTER" "$FLEET_SERVICE" "CpuUtilized" "CpuReserved")

  echo "  Fleet Server: Memory Utilization (Container Insights)..."
  fleet_mem=$(collect_ecs_utilization "$ECS_CLUSTER" "$FLEET_SERVICE" "MemoryUtilized" "MemoryReserved")

  # The service-wide figures above average a task at 100% with healthy ones; an OOM kill
  # happens to the hottest task.
  echo "  Fleet Server: Hottest task CPU/Memory..."
  fleet_cpu_task=$(collect_ecs_per_task "$ECS_CLUSTER" "$FLEET_SERVICE" "CpuUtilized" "CpuReserved")
  fleet_mem_task=$(collect_ecs_per_task "$ECS_CLUSTER" "$FLEET_SERVICE" "MemoryUtilized" "MemoryReserved")

  echo "  Fleet Server: Tasks running vs desired (Container Insights)..."
  fleet_avail=$(collect_task_availability "$ECS_CLUSTER" "$FLEET_SERVICE")

  # Running task count at collection time from describe-services (no Container Insights needed)
  fleet_tasks=$(aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$FLEET_SERVICE" --region "$REGION" \
    --query "services[0].{runningCount:runningCount,desiredCount:desiredCount}" --output json 2>/dev/null || echo '{}')
  [[ -z "$fleet_tasks" || "$fleet_tasks" == "null" || "$ECS_LIVE" == false ]] && fleet_tasks='{}'

  FLEET_SERVER_METRICS=$(jq -n \
    --argjson cpu "$fleet_cpu" \
    --argjson mem "$fleet_mem" \
    --argjson cpu_task "$fleet_cpu_task" \
    --argjson mem_task "$fleet_mem_task" \
    --argjson avail "$fleet_avail" \
    --argjson tasks "$fleet_tasks" \
    '{cpu_utilization: $cpu, memory_utilization: $mem, per_task: {cpu: $cpu_task, memory: $mem_task},
      task_availability: $avail, task_counts: $tasks}')
fi

# ---------------------------------------------------------------------------
# Collect ECS osquery-perf / loadtest container metrics
# ---------------------------------------------------------------------------
LOADTEST_METRICS="{}"

# osquery-perf service(s) (infra module path)
if [[ ${#OSQUERY_PERF_SERVICES[@]} -gt 0 ]]; then
  echo "  osquery-perf: CPU Utilization (Container Insights, ${#OSQUERY_PERF_SERVICES[@]} services)..."
  oqp_cpu=$(collect_ecs_utilization "$ECS_CLUSTER" "${OSQUERY_PERF_SERVICES[*]}" "CpuUtilized" "CpuReserved")

  echo "  osquery-perf: Memory Utilization (Container Insights)..."
  oqp_mem=$(collect_ecs_utilization "$ECS_CLUSTER" "${OSQUERY_PERF_SERVICES[*]}" "MemoryUtilized" "MemoryReserved")

  # A stopped osquery-perf task takes its hosts offline, which changes the load under test.
  echo "  osquery-perf: Tasks running vs desired (Container Insights)..."
  oqp_avail=$(collect_task_availability "$ECS_CLUSTER" "${OSQUERY_PERF_SERVICES[@]}")

  oqp_running=0
  oqp_desired=0
  for svc in "${OSQUERY_PERF_SERVICES[@]}"; do
    counts=$(aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$svc" --region "$REGION" \
      --query "services[0].{r:runningCount,d:desiredCount}" --output json 2>/dev/null || echo '{}')
    oqp_running=$((oqp_running + $(echo "$counts" | jq '.r // 0')))
    oqp_desired=$((oqp_desired + $(echo "$counts" | jq '.d // 0')))
  done

  LOADTEST_METRICS=$(jq -n \
    --argjson cpu "$oqp_cpu" \
    --argjson mem "$oqp_mem" \
    --argjson avail "$oqp_avail" \
    --argjson running "$([[ "$ECS_LIVE" == true ]] && echo "$oqp_running" || echo null)" \
    --argjson desired "$([[ "$ECS_LIVE" == true ]] && echo "$oqp_desired" || echo null)" \
    --argjson count "${#OSQUERY_PERF_SERVICES[@]}" \
    '{cpu_utilization: $cpu, memory_utilization: $mem, task_availability: $avail,
      task_counts: {runningCount: $running, desiredCount: $desired, serviceCount: $count}}')

# Loadtest services (root config path — services named loadtest-0, loadtest-1, etc.)
elif [[ ${#LOADTEST_SERVICES[@]} -gt 0 ]]; then
  first_svc="${LOADTEST_SERVICES[0]}"
  echo "  loadtest containers: CPU Utilization (${#LOADTEST_SERVICES[@]} services)..."

  lt_running=0
  lt_desired=0
  for svc in "${LOADTEST_SERVICES[@]}"; do
    counts=$(aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$svc" --region "$REGION" \
      --query "services[0].{r:runningCount,d:desiredCount}" --output json 2>/dev/null || echo '{"r":0,"d":0}')
    lt_running=$((lt_running + $(echo "$counts" | jq '.r // 0')))
    lt_desired=$((lt_desired + $(echo "$counts" | jq '.d // 0')))
  done

  lt_cpu=$(collect_ecs_utilization "$ECS_CLUSTER" "$first_svc" "CpuUtilized" "CpuReserved")

  lt_mem=$(collect_ecs_utilization "$ECS_CLUSTER" "$first_svc" "MemoryUtilized" "MemoryReserved")

  LOADTEST_METRICS=$(jq -n \
    --argjson cpu "$lt_cpu" \
    --argjson mem "$lt_mem" \
    --arg running "$lt_running" \
    --arg desired "$lt_desired" \
    --arg count "${#LOADTEST_SERVICES[@]}" \
    '{cpu_utilization: $cpu, memory_utilization: $mem, task_counts: {runningCount: ($running|tonumber), desiredCount: ($desired|tonumber), serviceCount: ($count|tonumber)}}')
fi

# ---------------------------------------------------------------------------
# Collect ECS apple-apns-mock metrics
#
# The service only exists when the deployment enabled Apple MDM, so an empty
# object here means "not deployed", not "collection failed".
#
# The mock scales horizontally (var.apple_apns_mock_instance_count), so
# cpu_utilization/memory_utilization are Sum(Utilized)/Sum(Reserved) across
# every running task -- the service-wide average. per_task carries the mean and
# hottest single task alongside it, because one saturated container behind a
# healthy-looking average still drops the SSE streams it holds.
# ---------------------------------------------------------------------------
APNS_MOCK_METRICS="{}"
if [[ -n "$APNS_MOCK_SERVICE" ]]; then
  echo "  apns-mock: CPU Utilization (Container Insights)..."
  apnsm_cpu=$(collect_ecs_utilization "$ECS_CLUSTER" "$APNS_MOCK_SERVICE" "CpuUtilized" "CpuReserved")

  echo "  apns-mock: Memory Utilization (Container Insights)..."
  apnsm_mem=$(collect_ecs_utilization "$ECS_CLUSTER" "$APNS_MOCK_SERVICE" "MemoryUtilized" "MemoryReserved")

  echo "  apns-mock: Per-task CPU/Memory spread..."
  apnsm_cpu_task=$(collect_ecs_per_task "$ECS_CLUSTER" "$APNS_MOCK_SERVICE" "CpuUtilized" "CpuReserved")
  apnsm_mem_task=$(collect_ecs_per_task "$ECS_CLUSTER" "$APNS_MOCK_SERVICE" "MemoryUtilized" "MemoryReserved")

  # Every SSE stream is a held connection, so network volume tracks the fan-out
  # rather than the request count the ALB reports.
  echo "  apns-mock: Network RX/TX (Container Insights)..."
  apnsm_rx=$(collect_metric "ECS/ContainerInsights" "NetworkRxBytes" \
    "Name=ClusterName,Value=$ECS_CLUSTER Name=ServiceName,Value=$APNS_MOCK_SERVICE" Sum Average)
  apnsm_tx=$(collect_metric "ECS/ContainerInsights" "NetworkTxBytes" \
    "Name=ClusterName,Value=$ECS_CLUSTER Name=ServiceName,Value=$APNS_MOCK_SERVICE" Sum Average)

  apnsm_tasks=$(aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$APNS_MOCK_SERVICE" --region "$REGION" \
    --query "services[0].{runningCount:runningCount,desiredCount:desiredCount}" --output json 2>/dev/null || echo '{}')

  # An OOM-killed task takes every stream it held with it, and the devices
  # reconnect elsewhere, so a restart shows up as a step change in the
  # remaining tasks rather than an obvious failure.
  echo "  apns-mock: Container health..."
  apnsm_health=null
  [[ "$ECS_LIVE" == true ]] && apnsm_health=$(collect_service_health "$ECS_CLUSTER" "$APNS_MOCK_SERVICE")

  [[ "$ECS_LIVE" == false ]] && apnsm_tasks='{}'
  apnsm_running=$(echo "$apnsm_tasks" | jq -r '.runningCount // 0')
  apnsm_stops=$(echo "$apnsm_health" | jq -r '.abnormal_stops // 0')
  echo "  apns-mock: $apnsm_running running tasks, $apnsm_stops abnormal stops"

  APNS_MOCK_METRICS=$(jq -n \
    --argjson cpu "$apnsm_cpu" \
    --argjson mem "$apnsm_mem" \
    --argjson cpu_task "$apnsm_cpu_task" \
    --argjson mem_task "$apnsm_mem_task" \
    --argjson rx "$apnsm_rx" \
    --argjson tx "$apnsm_tx" \
    --argjson tasks "$apnsm_tasks" \
    --argjson health "$apnsm_health" \
    --arg service "$APNS_MOCK_SERVICE" \
    '{
      service: $service,
      cpu_utilization: $cpu,
      memory_utilization: $mem,
      per_task: {cpu: $cpu_task, memory: $mem_task},
      network: {network_rx_bytes: $rx, network_tx_bytes: $tx},
      task_counts: $tasks,
      container_health: $health
    }')
fi

# ---------------------------------------------------------------------------
# Collect RDS Writer metrics
# ---------------------------------------------------------------------------
RDS_WRITER_METRICS="{}"
if [[ -n "$RDS_WRITER_INSTANCE" ]]; then
  echo "  RDS Writer: CPU Utilization..."
  rds_w_cpu=$(collect_metric "AWS/RDS" "CPUUtilization" \
    "Name=DBInstanceIdentifier,Value=$RDS_WRITER_INSTANCE" \
    Average Maximum Minimum)

  echo "  RDS Writer: Database Connections..."
  rds_w_conns=$(collect_metric "AWS/RDS" "DatabaseConnections" \
    "Name=DBInstanceIdentifier,Value=$RDS_WRITER_INSTANCE" \
    Average Maximum Minimum)

  echo "  RDS Writer: Read IOPS..."
  rds_w_riops=$(collect_metric "AWS/RDS" "ReadIOPS" \
    "Name=DBInstanceIdentifier,Value=$RDS_WRITER_INSTANCE" \
    Average Maximum)

  echo "  RDS Writer: Write IOPS..."
  rds_w_wiops=$(collect_metric "AWS/RDS" "WriteIOPS" \
    "Name=DBInstanceIdentifier,Value=$RDS_WRITER_INSTANCE" \
    Average Maximum)

  echo "  RDS Writer: Deadlocks..."
  rds_w_deadlocks=$(collect_metric "AWS/RDS" "Deadlocks" \
    "Name=DBInstanceIdentifier,Value=$RDS_WRITER_INSTANCE" \
    Sum Average Maximum)

  RDS_WRITER_METRICS=$(jq -n \
    --argjson cpu "$rds_w_cpu" \
    --argjson conns "$rds_w_conns" \
    --argjson riops "$rds_w_riops" \
    --argjson wiops "$rds_w_wiops" \
    --argjson deadlocks "$rds_w_deadlocks" \
    --argjson hours "$(awk -v s="$INTERVAL_SECONDS" 'BEGIN { print s / 3600 }')" \
    '{instance: "writer", cpu_utilization: $cpu, database_connections: $conns, read_iops: $riops, write_iops: $wiops,
      deadlocks: $deadlocks,
      # CloudWatch reports Deadlocks as a per-second rate each minute, so the count is Sum x 60.
      deadlocks_count: (if $deadlocks.Sum != null then ($deadlocks.Sum * 60 | round) else null end),
      deadlocks_per_hour: (if $deadlocks.Sum != null then ($deadlocks.Sum * 60 / $hours * 100 | round / 100) else null end)}')
fi

# ---------------------------------------------------------------------------
# Collect RDS Reader metrics (standard + extended in one pass)
# ---------------------------------------------------------------------------
RDS_READER_METRICS="[]"
RDS_READERS_EXT="[]"
if [[ ${#RDS_READER_INSTANCES[@]} -gt 0 ]]; then
  reader_arr="[]"
  readers_ext_arr="[]"
  reader_idx=1
  for reader in "${RDS_READER_INSTANCES[@]}"; do
    reader_label="reader-${reader_idx}"
    echo "  RDS $reader_label: CPU, Connections, IOPS..."

    rds_r_cpu=$(collect_metric "AWS/RDS" "CPUUtilization" \
      "Name=DBInstanceIdentifier,Value=$reader" \
      Average Maximum Minimum)

    rds_r_conns=$(collect_metric "AWS/RDS" "DatabaseConnections" \
      "Name=DBInstanceIdentifier,Value=$reader" \
      Average Maximum Minimum)

    rds_r_riops=$(collect_metric "AWS/RDS" "ReadIOPS" \
      "Name=DBInstanceIdentifier,Value=$reader" \
      Average Maximum)

    rds_r_wiops=$(collect_metric "AWS/RDS" "WriteIOPS" \
      "Name=DBInstanceIdentifier,Value=$reader" \
      Average Maximum)

    reader_obj=$(jq -n \
      --arg instance "$reader_label" \
      --argjson cpu "$rds_r_cpu" \
      --argjson conns "$rds_r_conns" \
      --argjson riops "$rds_r_riops" \
      --argjson wiops "$rds_r_wiops" \
      '{instance: $instance, cpu_utilization: $cpu, database_connections: $conns, read_iops: $riops, write_iops: $wiops}')
    reader_arr=$(echo "$reader_arr" | jq --argjson obj "$reader_obj" '. + [$obj]')

    # Extended metrics for this reader
    echo "  RDS $reader_label: AuroraReplicaLag, FreeableMemory, BufferCacheHitRatio, SelectLatency..."

    # AuroraReplicaLag: Replication delay (milliseconds) between the writer
    # and this reader. Values above 20-50ms under load may cause stale reads.
    # A rising trend across releases indicates the reader can't keep up with
    # write volume.
    rds_r_lag=$(collect_metric "AWS/RDS" "AuroraReplicaLag" \
      "Name=DBInstanceIdentifier,Value=$reader" \
      Average Maximum)

    # FreeableMemory: Tracks available RAM on the reader.
    rds_r_freemem=$(collect_metric "AWS/RDS" "FreeableMemory" \
      "Name=DBInstanceIdentifier,Value=$reader" \
      Average Minimum)

    # BufferCacheHitRatio: Readers often have different cache profiles since
    # they serve read-heavy query patterns. Investigate if below 99%.
    rds_r_cache=$(collect_metric "AWS/RDS" "BufferCacheHitRatio" \
      "Name=DBInstanceIdentifier,Value=$reader" \
      Average Minimum)

    # SelectLatency: Readers only serve SELECT queries, so this is their
    # primary latency indicator.
    rds_r_select_lat=$(collect_metric "AWS/RDS" "SelectLatency" \
      "Name=DBInstanceIdentifier,Value=$reader" \
      Average Maximum)

    # IOPS utilization: Combined read+write IOPS as a percentage of the
    # reader's instance class maximum.
    echo "  RDS $reader_label: IOPS Utilization..."
    rds_r_inst_class=$(aws rds describe-db-instances --db-instance-identifier "$reader" --region "$REGION" \
      --query "DBInstances[0].DBInstanceClass" --output text 2>/dev/null || echo "")
    rds_r_iops_util=$(calc_iops_util "$rds_r_riops" "$rds_r_wiops" "$rds_r_inst_class")

    # Threads Running (active sessions via PI): Same as writer — average
    # active sessions on this reader. db.load.avg without GroupBy returns
    # the total Average Active Sessions (AAS).
    rds_r_threads="null"
    reader_dbi_idx=$((reader_idx - 1))
    if [[ $reader_dbi_idx -lt ${#RDS_READER_DBI_RESOURCE_IDS[@]} ]] && [[ -n "${RDS_READER_DBI_RESOURCE_IDS[$reader_dbi_idx]:-}" ]]; then
      echo "  RDS $reader_label: Threads Running (active sessions via PI)..."
      pi_r_threads_raw=$(aws pi get-resource-metrics \
        --service-type RDS \
        --identifier "${RDS_READER_DBI_RESOURCE_IDS[$reader_dbi_idx]}" \
        --start-time "$START_TIME" \
        --end-time "$END_TIME" \
        --period-in-seconds 300 \
        --metric-queries '[{"Metric":"db.load.avg"}]' \
        --region "$REGION" \
        --output json 2>/dev/null || echo '{}')
      rds_r_vcpus=$(vcpus_for_class "$rds_r_inst_class")
      rds_r_threads=$(echo "$pi_r_threads_raw" | jq --argjson vcpus "$rds_r_vcpus" '
        (.MetricList // [])[0].DataPoints
        | if . and length > 0 then
            [.[].Value | select(. != null)] |
            if length > 0 then
              { average: (add / length * 100 | round / 100),
                maximum: (max * 100 | round / 100),
                vcpus: $vcpus }
            else null end
          else null end')
    fi

    reader_ext=$(jq -n \
      --arg instance "$reader_label" \
      --argjson lag "$rds_r_lag" \
      --argjson freemem "$rds_r_freemem" \
      --argjson cache "$rds_r_cache" \
      --argjson select_lat "$rds_r_select_lat" \
      --argjson iops_util "$rds_r_iops_util" \
      --argjson threads "$rds_r_threads" \
      '{
        instance: $instance,
        aurora_replica_lag: $lag,
        freeable_memory: $freemem,
        buffer_cache_hit_ratio: $cache,
        select_latency: $select_lat,
        iops_utilization: $iops_util,
        threads_running: $threads
      }')
    readers_ext_arr=$(echo "$readers_ext_arr" | jq --argjson obj "$reader_ext" '. + [$obj]')

    reader_idx=$((reader_idx + 1))
  done
  RDS_READER_METRICS="$reader_arr"
  RDS_READERS_EXT="$readers_ext_arr"
fi

# ---------------------------------------------------------------------------
# Helper: extract flattened top SQL from a raw PI get-resource-metrics response.
# Input: raw JSON from aws pi get-resource-metrics
# Output: array of {rank, sql, load_avg} sorted by load descending
#
# PI response structure: MetricList[] where [0] is the aggregate and [1..N]
# are per-SQL entries. Each entry has .Key.Dimensions["db.sql_tokenized.statement"]
# and .DataPoints[].Value. We average the DataPoints for the load value.
# ---------------------------------------------------------------------------
flatten_top_sql() {
  local raw="$1"
  echo "$raw" | jq '
    [(.MetricList // [])[1:] | .[] |
      select(.Key.Dimensions["db.sql_tokenized.statement"] | . and (. | length > 0)) |
      # Filter to only datapoints that have a Value field (PI omits Value when load is zero)
      (.DataPoints | [.[] | select(.Value)]) as $valid_points |
      select($valid_points | length > 0) |
      {
        sql: .Key.Dimensions["db.sql_tokenized.statement"],
        load_avg: ([$valid_points[].Value] | add / length * 100 | round / 100)
      }
    ] | sort_by(-.load_avg) | to_entries | map({rank: (.key + 1)} + .value)
  ' 2>/dev/null || echo '[]'
}

# ---------------------------------------------------------------------------
# Collect RDS Performance Insights — Top SQL by Load (writer)
# ---------------------------------------------------------------------------
RDS_PI_WRITER="[]"
if [[ -n "$RDS_WRITER_DBI_RESOURCE_ID" ]]; then
  echo "  RDS Performance Insights: Top SQL (writer)..."
  pi_raw=$(aws pi get-resource-metrics \
    --service-type RDS \
    --identifier "$RDS_WRITER_DBI_RESOURCE_ID" \
    --start-time "$START_TIME" \
    --end-time "$END_TIME" \
    --period-in-seconds "$PI_PERIOD" \
    --metric-queries '[{"Metric":"db.load.avg","GroupBy":{"Group":"db.sql_tokenized","Limit":5}}]' \
    --region "$REGION" \
    --output json 2>/dev/null || echo '{}')

  RDS_PI_WRITER=$(flatten_top_sql "$pi_raw")
  if [[ "$(echo "$RDS_PI_WRITER" | jq 'length')" -eq 0 ]]; then
    echo "    [!] no Top SQL returned for the writer — window aligned to $(echo "$pi_raw" | jq -r '.AlignedStartTime // "?"') .. $(echo "$pi_raw" | jq -r '.AlignedEndTime // "?"')"
  fi
fi

# Performance Insights for reader(s)
RDS_PI_READERS="[]"
if [[ ${#RDS_READER_DBI_RESOURCE_IDS[@]} -gt 0 ]]; then
  pi_reader_arr="[]"
  idx=0
  for rid in "${RDS_READER_DBI_RESOURCE_IDS[@]}"; do
    reader_label="reader-$((idx + 1))"
    echo "  RDS Performance Insights: Top SQL ($reader_label)..."

    pi_raw=$(aws pi get-resource-metrics \
      --service-type RDS \
      --identifier "$rid" \
      --start-time "$START_TIME" \
      --end-time "$END_TIME" \
      --period-in-seconds "$PI_PERIOD" \
      --metric-queries '[{"Metric":"db.load.avg","GroupBy":{"Group":"db.sql_tokenized","Limit":5}}]' \
      --region "$REGION" \
      --output json 2>/dev/null || echo '{}')

    pi_flat=$(flatten_top_sql "$pi_raw")
    if [[ "$(echo "$pi_flat" | jq 'length')" -eq 0 ]]; then
      echo "    [!] no Top SQL returned for $reader_label — window aligned to $(echo "$pi_raw" | jq -r '.AlignedStartTime // "?"') .. $(echo "$pi_raw" | jq -r '.AlignedEndTime // "?"')"
    fi
    pi_reader_obj=$(jq -n --arg inst "$reader_label" --argjson sql "$pi_flat" '{instance: $inst, top_sql: $sql}')
    pi_reader_arr=$(echo "$pi_reader_arr" | jq --argjson obj "$pi_reader_obj" '. + [$obj]')
    idx=$((idx + 1))
  done
  RDS_PI_READERS="$pi_reader_arr"
fi

# ---------------------------------------------------------------------------
# Collect ElastiCache Redis metrics (standard + extended in one pass)
# ---------------------------------------------------------------------------
REDIS_METRICS="[]"
REDIS_EXT="[]"
if [[ ${#REDIS_NODE_IDS[@]} -gt 0 ]]; then
  redis_arr="[]"
  redis_ext_arr="[]"
  redis_idx=1
  for node_id in "${REDIS_NODE_IDS[@]}"; do
    redis_label="redis-${redis_idx}"
    echo "  $redis_label: CPU, Memory, Connections, Evictions, CacheHitRate..."

    redis_cpu=$(collect_metric "AWS/ElastiCache" "EngineCPUUtilization" \
      "Name=CacheClusterId,Value=$node_id" \
      Average Maximum Minimum)

    redis_mem=$(collect_metric "AWS/ElastiCache" "DatabaseMemoryUsagePercentage" \
      "Name=CacheClusterId,Value=$node_id" \
      Average Maximum Minimum)

    node_obj=$(jq -n \
      --arg node "$redis_label" \
      --argjson cpu "$redis_cpu" \
      --argjson mem "$redis_mem" \
      '{node: $node, cpu_utilization: $cpu, memory_utilization: $mem}')
    redis_arr=$(echo "$redis_arr" | jq --argjson obj "$node_obj" '. + [$obj]')

    # Extended metrics for this node

    # CurrConnections: Number of active client connections. A rising trend
    # across runs with the same container count may indicate connection leaks.
    redis_conns=$(collect_metric "AWS/ElastiCache" "CurrConnections" \
      "Name=CacheClusterId,Value=$node_id" \
      Average Maximum)

    # Evictions: Keys evicted due to memory pressure. Any non-zero value means
    # Redis is dropping data to stay within its memory limit.
    redis_evictions=$(collect_metric "AWS/ElastiCache" "Evictions" \
      "Name=CacheClusterId,Value=$node_id" \
      Sum Maximum)

    # CacheHitRate: Percentage of key lookups that found data. A declining
    # trend means more cache misses pushing load to the database.
    redis_hitrate=$(collect_metric "AWS/ElastiCache" "CacheHitRate" \
      "Name=CacheClusterId,Value=$node_id" \
      Average Minimum)

    node_ext=$(jq -n \
      --arg node "$redis_label" \
      --argjson conns "$redis_conns" \
      --argjson evictions "$redis_evictions" \
      --argjson hitrate "$redis_hitrate" \
      '{
        node: $node,
        curr_connections: $conns,
        evictions: $evictions,
        cache_hit_rate: $hitrate
      }')
    redis_ext_arr=$(echo "$redis_ext_arr" | jq --argjson obj "$node_ext" '. + [$obj]')

    redis_idx=$((redis_idx + 1))
  done
  REDIS_METRICS="$redis_arr"
  REDIS_EXT="$redis_ext_arr"
fi

# ---------------------------------------------------------------------------
# Collect ElastiCache metrics for the mock APNs server's dedicated Redis
#
# Every push costs a SET plus a PUBLISH on the receiving instance and a GETDEL
# on the instance holding the stream, and the announcement fans out to every
# instance. Load here therefore tracks the push rate and the instance count,
# not the connection count -- each mock task holds only one subscribe
# connection plus a small command pool.
# ---------------------------------------------------------------------------
APNS_REDIS_METRICS="[]"
if [[ ${#APNS_REDIS_NODE_IDS[@]} -gt 0 ]]; then
  apns_redis_arr="[]"
  apns_redis_idx=1
  for node_id in "${APNS_REDIS_NODE_IDS[@]}"; do
    apns_redis_label="apns-redis-${apns_redis_idx}"
    echo "  $apns_redis_label: CPU, Memory, Connections, Items, Commands..."

    # Redis executes commands on one thread, so EngineCPUUtilization saturates
    # well before the host-level CPUUtilization does.
    ar_cpu=$(collect_metric "AWS/ElastiCache" "EngineCPUUtilization" \
      "Name=CacheClusterId,Value=$node_id" Average Maximum Minimum)

    ar_mem=$(collect_metric "AWS/ElastiCache" "DatabaseMemoryUsagePercentage" \
      "Name=CacheClusterId,Value=$node_id" Average Maximum Minimum)

    ar_conns=$(collect_metric "AWS/ElastiCache" "CurrConnections" \
      "Name=CacheClusterId,Value=$node_id" Average Maximum)

    # Pending pushes waiting to be claimed, plus one stats key per instance.
    # A rising floor means devices are not connecting to collect them.
    ar_items=$(collect_metric "AWS/ElastiCache" "CurrItems" \
      "Name=CacheClusterId,Value=$node_id" Average Maximum)

    # Any eviction is a pending push silently dropped before its device
    # reconnected, so this must stay at zero.
    ar_evictions=$(collect_metric "AWS/ElastiCache" "Evictions" \
      "Name=CacheClusterId,Value=$node_id" Sum Maximum)

    # SET/GETDEL/INCR land in StringBasedCmds; PUBLISH/SUBSCRIBE in
    # PubSubBasedCmds. Together they are the push throughput as Redis saw it.
    ar_string_cmds=$(collect_metric "AWS/ElastiCache" "StringBasedCmds" \
      "Name=CacheClusterId,Value=$node_id" Sum Average)

    ar_pubsub_cmds=$(collect_metric "AWS/ElastiCache" "PubSubBasedCmds" \
      "Name=CacheClusterId,Value=$node_id" Sum Average)

    # Grows with the instance count: every announcement is delivered to every
    # subscribed instance.
    ar_net_out=$(collect_metric "AWS/ElastiCache" "NetworkBytesOut" \
      "Name=CacheClusterId,Value=$node_id" Sum Average)

    apns_node_obj=$(jq -n \
      --arg node "$apns_redis_label" \
      --argjson cpu "$ar_cpu" \
      --argjson mem "$ar_mem" \
      --argjson conns "$ar_conns" \
      --argjson items "$ar_items" \
      --argjson evictions "$ar_evictions" \
      --argjson string_cmds "$ar_string_cmds" \
      --argjson pubsub_cmds "$ar_pubsub_cmds" \
      --argjson net_out "$ar_net_out" \
      '{
        node: $node,
        cpu_utilization: $cpu,
        memory_utilization: $mem,
        curr_connections: $conns,
        curr_items: $items,
        evictions: $evictions,
        string_based_cmds: $string_cmds,
        pubsub_based_cmds: $pubsub_cmds,
        network_bytes_out: $net_out
      }')
    apns_redis_arr=$(echo "$apns_redis_arr" | jq --argjson obj "$apns_node_obj" '. + [$obj]')

    apns_redis_idx=$((apns_redis_idx + 1))
  done
  APNS_REDIS_METRICS="$apns_redis_arr"
fi

# ---------------------------------------------------------------------------
# ALB metrics
# Provides API-level latency and error rates from the load balancer's
# perspective — the closest proxy to end-user experience.
# -------------------------------------------------------------------------
ALB_METRICS="{}"
if [[ -n "$ALB_ARN_SUFFIX" ]]; then
  # TargetResponseTime: Average time (seconds) for the target (Fleet server)
  # to respond to a request. Tracks API latency as seen by the ALB. Rising
  # values across releases indicate server-side performance degradation.
  echo "  ALB: TargetResponseTime (API latency)..."
  alb_latency=$(collect_metric "AWS/ApplicationELB" "TargetResponseTime" \
    "Name=LoadBalancer,Value=$ALB_ARN_SUFFIX" \
    Average Maximum Minimum)

  # TargetResponseTime percentiles: the Average hides tail latency and the
  # Maximum is a single slowest request (noisy). p95/p99 are the stable
  # regression signals. Percentiles require --extended-statistics, which the
  # API doesn't allow in the same call as --statistics.
  echo "  ALB: TargetResponseTime p95/p99 (tail latency)..."
  alb_pcts_raw=$(aws cloudwatch get-metric-statistics \
    --namespace "AWS/ApplicationELB" \
    --metric-name "TargetResponseTime" \
    --dimensions "Name=LoadBalancer,Value=$ALB_ARN_SUFFIX" \
    --start-time "$START_TIME" \
    --end-time "$END_TIME" \
    --period "$WINDOW_PERIOD" \
    --extended-statistics p95 p99 \
    --region "$REGION" \
    --output json 2>/dev/null || echo '{"Datapoints":[]}')
  alb_percentiles=$(echo "$alb_pcts_raw" | jq '.Datapoints[0].ExtendedStatistics // null
    | if . then with_entries(.value = (.value * 10000 | round / 10000)) else null end')

  # HTTPCode_Target_5XX_Count: Total number of HTTP 5xx responses from Fleet
  # server containers. Non-zero values indicate server errors. Track over time
  # to catch regressions that introduce error-producing code paths.
  echo "  ALB: HTTPCode_Target_5XX_Count (server errors)..."
  alb_5xx=$(collect_metric "AWS/ApplicationELB" "HTTPCode_Target_5XX_Count" \
    "Name=LoadBalancer,Value=$ALB_ARN_SUFFIX" \
    Sum)
  # CloudWatch only publishes 5xx datapoints when errors occur, so "no data"
  # genuinely means zero. Record 0 instead of null so comparisons can grade it.
  [[ "$alb_5xx" == "null" ]] && alb_5xx='{"Sum": 0, "Unit": "Count", "no_datapoints": true}'

  # HTTPCode_ELB_5XX_Count: 5xx generated by the ALB itself (target connection
  # failures, timeouts, no healthy targets). These never reach Fleet server
  # logs, so target-5xx alone misses them.
  echo "  ALB: HTTPCode_ELB_5XX_Count (ALB-generated errors)..."
  alb_elb_5xx=$(collect_metric "AWS/ApplicationELB" "HTTPCode_ELB_5XX_Count" \
    "Name=LoadBalancer,Value=$ALB_ARN_SUFFIX" \
    Sum)
  [[ "$alb_elb_5xx" == "null" ]] && alb_elb_5xx='{"Sum": 0, "Unit": "Count", "no_datapoints": true}'

  # RequestCount: Total HTTP requests handled by the ALB during the interval.
  # Useful for normalizing other metrics (e.g. errors per request) and verifying
  # the load test is generating expected traffic volume.
  echo "  ALB: RequestCount (total throughput)..."
  alb_requests=$(collect_metric "AWS/ApplicationELB" "RequestCount" \
    "Name=LoadBalancer,Value=$ALB_ARN_SUFFIX" \
    Sum)

  # ProcessedBytes: Total bytes processed by the ALB (request + response).
  # Tracks the volume of data flowing through the load balancer. Useful for
  # detecting unexpected payload size changes across releases (e.g. a new
  # API response that's much larger than before).
  echo "  ALB: ProcessedBytes (traffic volume)..."
  alb_bytes=$(collect_metric "AWS/ApplicationELB" "ProcessedBytes" \
    "Name=LoadBalancer,Value=$ALB_ARN_SUFFIX" \
    Sum)

  # Connection-level signals. HTTPCode_ELB_4XX includes 460 (the client closed the
  # connection before the target answered, e.g. an agent timing out), which CloudWatch
  # has no metric of its own for. Rejected connections mean the ALB hit its limit.
  echo "  ALB: Connections (active, new, rejected) and ELB 4xx..."
  alb_dims="Name=LoadBalancer,Value=$ALB_ARN_SUFFIX"
  # ActiveConnectionCount is only meaningful as a per-minute Sum (concurrent connections).
  alb_active=$(get_metric "AWS/ApplicationELB" "ActiveConnectionCount" "$alb_dims" "$FINE_PERIOD" Sum \
    | jq --argjson minutes "$((FINE_PERIOD / 60))" '[.Datapoints[].Sum / $minutes] |
      if length > 0 then {Maximum: (max | round), Average: (add / length | round)} else null end')
  alb_new=$(collect_metric "AWS/ApplicationELB" "NewConnectionCount" "$alb_dims" Sum)
  alb_rejected=$(collect_metric "AWS/ApplicationELB" "RejectedConnectionCount" "$alb_dims" Sum)
  [[ "$alb_rejected" == "null" ]] && alb_rejected='{"Sum": 0, "Unit": "Count", "no_datapoints": true}'
  alb_elb_4xx=$(collect_metric "AWS/ApplicationELB" "HTTPCode_ELB_4XX_Count" "$alb_dims" Sum)
  [[ "$alb_elb_4xx" == "null" ]] && alb_elb_4xx='{"Sum": 0, "Unit": "Count", "no_datapoints": true}'

  ALB_METRICS=$(jq -n \
    --argjson active "$alb_active" \
    --argjson new_conns "$alb_new" \
    --argjson rejected "$alb_rejected" \
    --argjson elb_4xx "$alb_elb_4xx" \
    --argjson latency "$alb_latency" \
    --argjson percentiles "$alb_percentiles" \
    --argjson errors_5xx "$alb_5xx" \
    --argjson elb_5xx "$alb_elb_5xx" \
    --argjson requests "$alb_requests" \
    --argjson bytes "$alb_bytes" \
    --arg lb "$ALB_ARN_SUFFIX" \
    --argjson hours "$(awk -v s="$INTERVAL_SECONDS" 'BEGIN { print s / 3600 }')" \
    '((($errors_5xx.Sum // 0) + ($elb_5xx.Sum // 0))) as $e5 |
    {
      load_balancer: $lb,
      # Target and ALB-generated 5xx together, per hour so windows of any length compare.
      http_5xx_per_hour: ($e5 / $hours | . * 100 | round / 100),
      http_5xx_pct: (if ($requests.Sum // 0) > 0 then ($e5 / $requests.Sum * 100 | . * 10000 | round / 10000) else null end),
      target_response_time: $latency,
      target_response_time_percentiles: $percentiles,
      http_5xx_count: $errors_5xx,
      http_elb_5xx_count: $elb_5xx,
      request_count: $requests,
      processed_bytes: $bytes,
      http_elb_4xx_count: $elb_4xx,
      active_connections: $active,
      new_connections: $new_conns,
      rejected_connections: $rejected
    }')

  # The metrics above are the busiest load balancer's. The others carry less traffic but
  # count too: the public one serves the UI and the API, so its 5xx are what admins see.
  alb_all="[]"
  for candidate in $ALB_CANDIDATES; do
    lb_sums=$(for m in RequestCount HTTPCode_Target_5XX_Count HTTPCode_ELB_5XX_Count HTTPCode_ELB_4XX_Count RejectedConnectionCount; do
      get_metric "AWS/ApplicationELB" "$m" "Name=LoadBalancer,Value=$candidate" "$WINDOW_PERIOD" Sum \
        | jq --arg m "$m" '{($m): (if .failed then null else [.Datapoints[].Sum] | add // 0 end)}'
    done | jq -s --arg lb "$candidate" 'add | {load_balancer: $lb, requests: .RequestCount,
      http_5xx: .HTTPCode_Target_5XX_Count, elb_5xx: .HTTPCode_ELB_5XX_Count, elb_4xx: .HTTPCode_ELB_4XX_Count,
      rejected: .RejectedConnectionCount}')
    alb_all=$(jq -n --argjson a "$alb_all" --argjson b "$lb_sums" '$a + [$b]')
  done
  ALB_METRICS=$(echo "$ALB_METRICS" | jq --argjson all "$alb_all" \
    --argjson hours "$(awk -v s="$INTERVAL_SECONDS" 'BEGIN { print s / 3600 }')" '
    . + {
      load_balancers: $all,
      # Target and ALB-generated 5xx on every load balancer of the instance, per hour. A failed
      # request makes the total unknown (null), not 0; what the others counted is a lower bound.
      http_5xx_per_hour_all: (if any($all[]; .http_5xx == null or .elb_5xx == null) then null
        else ([$all[] | .http_5xx + .elb_5xx] | add // 0) / $hours | . * 100 | round / 100 end),
      rejected_connections_all: (if any($all[]; .rejected == null) then null else [$all[].rejected] | add // 0 end)
    }
    | [$all[] | .load_balancer as $lb | to_entries[] | select(.value == null) | "\($lb | split("/")[1]) \(.key)"] as $failed
    | if $failed == [] then . else . + {
        failed_requests: $failed,
        http_5xx_per_hour_all_at_least: (([$all[] | (.http_5xx // 0) + (.elb_5xx // 0)] | add // 0) / $hours | . * 100 | round / 100),
        rejected_connections_all_at_least: ([$all[] | .rejected // 0] | add // 0)
      } end')
  failed=$(echo "$ALB_METRICS" | jq -r '.failed_requests // [] | join(", ")')
  [[ -n "$failed" ]] && echo "  Warning: CloudWatch requests failed ($failed): the all-load-balancer totals they feed are lower bounds." >&2
fi

# -------------------------------------------------------------------------
# CloudWatch Logs Insights — "context canceled" per endpoint
# The error query below drops these as deploy noise, but under load they are the server
# side of a client giving up: an agent or the ALB timed out while Fleet was still working.
# Grouped by endpoint, they show which requests are too slow. IDs are collapsed and tokens
# redacted, because device endpoints carry the device token in the path.
# -------------------------------------------------------------------------
CTX_CANCELED="{}"
if [[ -n "$FLEET_LOG_GROUP" ]]; then
  echo "  CloudWatch Logs: Counting \"context canceled\" per endpoint..."
  ctx_query_id=$(aws logs start-query \
    --log-group-name "$FLEET_LOG_GROUP" \
    --start-time "$START_EPOCH" \
    --end-time "$END_EPOCH" \
    --query-string 'filter @message like /context canceled/
| stats count(*) as n by uri
| sort n desc
| limit 1000' \
    --region "$REGION" \
    --output text --query 'queryId' 2>/dev/null || echo "")
  if [[ -n "$ctx_query_id" ]]; then
    ctx_status="Running"
    ctx_attempts=0
    while [[ "$ctx_status" == "Running" || "$ctx_status" == "Scheduled" ]] && [[ $ctx_attempts -lt 30 ]]; do
      sleep 2
      ctx_result=$(aws logs get-query-results --query-id "$ctx_query_id" --region "$REGION" --output json 2>/dev/null || echo '{"status":"Failed"}')
      ctx_status=$(echo "$ctx_result" | jq -r '.status')
      ctx_attempts=$((ctx_attempts + 1))
    done
    if [[ "$ctx_status" == "Complete" ]]; then
      CTX_CANCELED=$(echo "$ctx_result" | jq '
        [.results[] | (map({(.field): .value}) | add) | {
          endpoint: ((.uri // "(no uri)") | sub("\\?.*$"; "")
            | gsub("[A-Za-z0-9_-]{32,}"; "<token>") | gsub("/[0-9]+(?=/|$)"; "/:id")),
          n: ((.n // "0") | tonumber)}]
        | group_by(.endpoint) | map({endpoint: .[0].endpoint, count: (map(.n) | add)})
        | sort_by(-.count) as $e
        | {total: ([$e[].count] | add // 0), by_endpoint: $e[0:15]}')
    else
      CTX_CANCELED='{"total": null, "query_status": "'"$ctx_status"'"}'
    fi
  fi
fi

# -------------------------------------------------------------------------
# CloudWatch Logs Insights — Fleet server error query
# Queries the Fleet server log group for error-level log entries, filtering
# out known noise:
#   - fleet_detail_query_software errors (osquery-perf has a default 50%
#     failure rate for software queries)
#   - "context canceled" errors (normal during container deployments)
#
# Returns the total error count and up to 10 sample error messages for
# manual review. The expected value is 0 errors over at least 1 hour.
# -------------------------------------------------------------------------
LOGS_ERRORS="{}"
if [[ -n "$FLEET_LOG_GROUP" ]]; then
  echo "  CloudWatch Logs: Querying Fleet server errors..."
  # Start the Logs Insights query (async)
  LOGS_QUERY_ID=$(aws logs start-query \
    --log-group-name "$FLEET_LOG_GROUP" \
    --start-time "$START_EPOCH" \
    --end-time "$END_EPOCH" \
    --query-string 'fields @timestamp, @message
| filter ispresent(error) or ispresent(err) or level = "error"
| filter @message not like /fleet_detail_query_software/
| filter @message not like /context canceled/
| filter level != "debug"
| filter level != "info"
| sort @timestamp desc
| limit 10000' \
    --region "$REGION" \
    --output text --query 'queryId' 2>/dev/null || echo "")

  if [[ -n "$LOGS_QUERY_ID" ]]; then
    # Poll for query completion (typically takes 5-15 seconds)
    echo "  CloudWatch Logs: Waiting for query results..."
    logs_status="Running"
    logs_attempts=0
    while [[ "$logs_status" == "Running" || "$logs_status" == "Scheduled" ]] && [[ $logs_attempts -lt 30 ]]; do
      sleep 2
      logs_result=$(aws logs get-query-results --query-id "$LOGS_QUERY_ID" --region "$REGION" --output json 2>/dev/null || echo '{"status":"Failed"}')
      logs_status=$(echo "$logs_result" | jq -r '.status')
      logs_attempts=$((logs_attempts + 1))
    done

    if [[ "$logs_status" == "Complete" ]]; then
      # Count total matched records and extract sample messages.
      # Sample messages are raw server log lines and the run artifacts get
      # committed to the public repo, so redact anything that looks like a
      # secret (long base64/hex/token runs) before writing. Short identifiers,
      # paths, and error text survive — enough for triage.
      logs_total=$(echo "$logs_result" | jq '.statistics.recordsMatched // 0')
      logs_samples=$(echo "$logs_result" | jq '
        def redact_secrets:
          gsub("[A-Za-z0-9+/=]{40,}"; "<redacted>")
          | gsub("\\b[A-Fa-f0-9]{32,}\\b"; "<redacted>")
          | gsub("[A-Za-z0-9_-]{32,}"; "<redacted>");
        [.results[:10][] | [.[] | select(.field == "@message") | .value] | first // empty | redact_secrets]')

      LOGS_ERRORS=$(jq -n \
        --argjson total "$logs_total" \
        --argjson samples "$logs_samples" \
        --argjson hours "$(awk -v s="$INTERVAL_SECONDS" 'BEGIN { print s / 3600 }')" \
        '{
          error_count: $total,
          errors_per_4h: ($total / $hours * 4 * 10 | round / 10),
          sample_messages: $samples
        }')
      echo "  CloudWatch Logs: Found $logs_total errors"
    else
      echo "  CloudWatch Logs: Query did not complete (status: $logs_status)" >&2
      LOGS_ERRORS='{"error_count": null, "query_status": "'"$logs_status"'"}'
    fi
  else
    echo "  CloudWatch Logs: Failed to start query" >&2
  fi
fi

# -------------------------------------------------------------------------
# CloudWatch Logs Insights — apns-mock server error query
# Queries the apns-mock log group for error-level log entries, filtering
# out known noise.
#
# Returns the total error count and up to 10 sample error messages for
# manual review. The expected value is 0 errors over at least 1 hour.
# -------------------------------------------------------------------------
APNS_LOGS_ERRORS="{}"
if [[ -n "$APNS_LOG_GROUP" ]]; then
  echo "  CloudWatch Logs: Querying apns-mock server errors..."
  # Start the Logs Insights query (async)
  APNS_LOGS_QUERY_ID=$(aws logs start-query \
    --log-group-name "$APNS_LOG_GROUP" \
    --start-time "$START_EPOCH" \
    --end-time "$END_EPOCH" \
    --query-string 'fields @timestamp, @message
| filter @message like /level=(ERROR|error)/
| sort @timestamp desc
| limit 10000' \
    --region "$REGION" \
    --output text --query 'queryId' 2>/dev/null || echo "")

  if [[ -n "$APNS_LOGS_QUERY_ID" ]]; then
    # Poll for query completion (typically takes 5-15 seconds)
    echo "  CloudWatch Logs: Waiting for apns-mock query results..."
    apns_logs_status="Running"
    apns_logs_attempts=0
    while [[ "$apns_logs_status" == "Running" || "$apns_logs_status" == "Scheduled" ]] && [[ $apns_logs_attempts -lt 30 ]]; do
      sleep 2
      apns_logs_result=$(aws logs get-query-results --query-id "$APNS_LOGS_QUERY_ID" --region "$REGION" --output json 2>/dev/null || echo '{"status":"Failed"}')
      apns_logs_status=$(echo "$apns_logs_result" | jq -r '.status')
      apns_logs_attempts=$((apns_logs_attempts + 1))
    done

    if [[ "$apns_logs_status" == "Complete" ]]; then
      # Count total matched records and extract sample messages
      apns_logs_total=$(echo "$apns_logs_result" | jq '.statistics.recordsMatched // 0')
      apns_logs_samples=$(echo "$apns_logs_result" | jq '[.results[:10][] | [.[] | select(.field == "@message") | .value] | first // empty]')

      APNS_LOGS_ERRORS=$(jq -n \
        --argjson total "$apns_logs_total" \
        --argjson samples "$apns_logs_samples" \
        '{
          error_count: $total,
          sample_messages: $samples
        }')
      echo "  CloudWatch Logs: Found $apns_logs_total apns-mock errors"
    else
      echo "  CloudWatch Logs: Query did not complete (status: $apns_logs_status)" >&2
      APNS_LOGS_ERRORS='{"error_count": null, "query_status": "'"$apns_logs_status"'"}'
    fi
  else
    echo "  CloudWatch Logs: Failed to start apns-mock query" >&2
  fi
fi

# -------------------------------------------------------------------------
# Fleet cron timings (CloudWatch Logs Insights)
#
# Every schedule logs "pending" when a run begins, "starting" (with jobID) as
# each job begins, and "run finished" ("completed" before 4.90) when the run
# ends. Jobs in a schedule run one after another on one container, so a job's
# duration is the gap to the next event of the same schedule in the same log
# stream. "starting" is debug-level: without debug logging only whole-run
# timings are available. The vulnerabilities cron also logs per-phase
# ("phase completed") and total ("all phases completed") elapsed times, then
# the host-count update that follows the scan ("vulnerability host counts
# updated", recorded as the host_counts_update phase).
#
# The query starts CRON_LOOKBACK_SECONDS before the window so runs already in
# progress at the window start are measured in full; only jobs and runs that
# end inside the window are counted. A job or run still going at the window
# end is recorded as unfinished_s (a lower bound).
#
# Output JSON:
#   cron_schedules:  {schedule: {runs, avg_s, max_s, interval_s[, unfinished_s, interrupted]}}
#   cron_jobs:       {schedule: {job: {runs, avg_s, max_s[, unfinished_s, interrupted]}}}
#   vuln_phases:     {phases: {phase: {runs, avg_s, max_s}}, total: {runs, avg_s, max_s}}
#   cron_collection: {status, rows, job_lines, lookback_s, truncated, failed_queries, clipped_s}
# -------------------------------------------------------------------------
CRON_LOOKBACK_SECONDS=3600
# jq helpers for printing cron durations ("45.2s", "13m02s", "1h32m") and
# schedule intervals ("30s", "1m", "1h").
JQ_FMT_DUR='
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
'
CRON_SCHEDULES="{}"
CRON_JOBS="{}"
VULN_PHASES="{}"
CRON_COLLECTION='{"status": "no_log_group"}'

# Pairs consecutive cron events per (schedule, log stream) into job and run
# durations. Inputs: $rows (Logs Insights rows), $hints (interval hint rows),
# $ws/$we (window bounds, epoch seconds), $gaps ([[start_ms, end_ms]] ranges
# whose query failed or was truncated).
CRON_JQ=$(cat <<'JQ'
def ts_ms:
  (.[0:19] | strptime("%Y-%m-%d %H:%M:%S") | mktime) * 1000
  + (.[20:23] | if . == "" then 0 else ((. + "00")[0:3] | tonumber) end);
# Go duration string ("1h15m2.9s", "176.07ms"); builds before durations were
# rendered as strings logged raw nanoseconds.
def go_dur_s:
  if . == null then null
  elif test("^[0-9]+$") then tonumber / 1e9
  else [scan("([0-9]+(?:\\.[0-9]+)?)(ns|us|µs|μs|ms|h|m|s)")
        | (.[0] | tonumber) * {"ns": 1e-9, "us": 1e-6, "µs": 1e-6, "μs": 1e-6, "ms": 0.001, "h": 3600, "m": 60, "s": 1}[.[1]]]
       | if length > 0 then add else null end
  end;
def r3: . * 1000 | round / 1000;
def stat: {runs: length,
           avg_s: (if length > 0 then (add / length | r3) else null end),
           max_s: (if length > 0 then (max | r3) else null end)};
def krank: {"begin": 0, "start": 1, "end": 2}[.k];
# True when ($a, $b) overlaps a range whose query failed or was truncated: the
# events between them may be missing, so they are not consecutive.
def crosses($a; $b): any($gaps[]; .[0] < $b and .[1] > $a);

($ws * 1000) as $wsm | ($we * 1000) as $wem
| [ $rows[]
    | select(.sched != null and .["@logStream"] != null and .["@timestamp"] != null)
    | (if .msg == "starting" and .jobID != null then "start"
       elif .msg == "pending" then "begin"
       elif .msg == "run finished" or .msg == "completed" then "end"
       else empty end) as $k
    | {t: (.["@timestamp"] | ts_ms), s: .["@logStream"], sc: .sched, k: $k, j: .jobID,
       c: ($k == "end" and .status == "canceled")} ] as $ev
| ($ev | group_by(.sc) | map({key: .[0].sc, value: (map(.t) | max)}) | from_entries) as $schedLast
# Events share millisecond timestamps (a job that took <1ms), and Logs Insights
# does not keep their order. Break ties with each job's average offset from
# its run's start ("pending"), which follows the schedule's fixed job order.
| ([ $ev | group_by([.sc, .s])[] | sort_by([.t, krank])
     | foreach .[] as $e ({rb: null};
         (if $e.k == "begin" then .rb = $e.t elif $e.k == "end" then .rb = null else . end) | .e = $e;
         if .e.k == "start" and .rb != null then {sc: .e.sc, j: .e.j, off: (.e.t - .rb)} else empty end) ]
   | group_by([.sc, .j])
   | reduce .[] as $g ({}; .[$g[0].sc][$g[0].j] = ($g | map(.off) | add / length))) as $order
# At scale the vulnerabilities scan job outlasts the lookback. Its "all phases
# completed" line carries the scan's total time (which starts just after the
# job does), so estimate the job's start from it when that start line is out
# of range, and the run's start when its "pending" line is. The job estimate is
# only added when the stream has debug job lines to pair it with.
| ([ $rows[]
     | select(.msg == "all phases completed" and .sched == "vulnerabilities" and .total_elapsed != null
              and .["@logStream"] != null and .["@timestamp"] != null)
     | {t: (.["@timestamp"] | ts_ms), s: .["@logStream"], e: (.total_elapsed | go_dur_s)} | select(.e != null)
     | . as $a | ($a.t - ($a.e * 1000 | round)) as $t0
     | [ $ev[] | select(.s == $a.s and .sc == "vulnerabilities") ] as $se
     | ([ $se[] | select(.k != "start" and .t < $a.t) ] | max_by(.t)) as $lastBoundary
     | (if any($se[]; .k == "start")
           and ([ $se[] | select(.k == "start" and .j == "cron_vulnerabilities"
                                 and .t >= $t0 - 300000 and .t <= $a.t) ] | length == 0)
        then {t: $t0, s: $a.s, sc: "vulnerabilities", k: "start", j: "cron_vulnerabilities", c: false}
        else empty end),
       (if $lastBoundary == null or $lastBoundary.k != "begin"
        then {t: ($t0 - ($order["vulnerabilities"]["cron_vulnerabilities"] // 0 | round)), s: $a.s,
              sc: "vulnerabilities", k: "begin", j: null, c: false}
        else empty end) ]) as $synth
| [ $ev + $synth | group_by([.sc, .s])[] | sort_by([.t, krank, ($order[.sc][.j // ""] // 0)]) ] as $streams
# A job ends at the next event in its stream ("pending", or a run finished as
# canceled, means it never completed). Something still open at the end of a
# stream is running at the window end, unless the schedule logged later in
# another stream: then the container went away mid-job. A pair that spans a
# failed or truncated query range is dropped ("gap").
| def pair_status($e; $n; $last):
    if $n == null then
      (if crosses($e.t; $wem) then "gap" elif $schedLast[$e.sc] > $last then "interrupted" else "running" end)
    elif crosses($e.t; $n.t) then "gap"
    elif $n.k == "begin" or $n.c then "interrupted"
    else "done" end;
  [ $streams[] | . as $s | (.[-1].t) as $last
    | (range(0; length) as $i | $s[$i] as $e | select($e.k == "start") | $s[$i + 1] as $n
       | {type: "job", sc: $e.sc, j: $e.j, start: $e.t, end: $n.t, status: pair_status($e; $n; $last)}),
      # A run claimed from the trigger queue logs no "pending"; with debug lines
      # its first job start right after the previous run's end marks its start.
      ([ range(0; length) as $i | $s[$i]
         | select(.k != "start" or ($i > 0 and $s[$i - 1].k == "end" and (crosses($s[$i - 1].t; .t) | not)))
         | if .k == "start" then .k = "begin" else . end ] as $b
       | range(0; $b | length) as $i | $b[$i] as $e | select($e.k == "begin") | $b[$i + 1] as $n
       | {type: "run", sc: $e.sc, start: $e.t, end: $n.t, status: pair_status($e; $n; $last)}) ] as $recs
| def summarize:
    ([ .[] | select(.status == "done" and .end >= $wsm and .end <= $wem) | (.end - .start) / 1000 ] | stat)
    + ([ .[] | select(.status == "running") | ($wem - .start) / 1000 ] | if length > 0 then {unfinished_s: (max | r3)} else {} end)
    + ([ .[] | select(.status == "interrupted" and (.end // .start) >= $wsm) ] | if length > 0 then {interrupted: length} else {} end);
  def in_window: map(select((.status == "running") or ((.end // .start) >= $wsm and (.end // .start) <= $wem)));
# Schedule interval: from the "wait <interval>" / "exceeded schedule interval
# (<interval>)" info lines, or the vulnerabilities job's "periodicity" field,
# when present; else the shortest gap between run starts (equal to the
# interval whenever a run fit inside it).
  ([ $hints[] | select(.sched != null)
     | {sc: .sched, n: ((.n // "1") | tonumber),
        iv: ([.periodicity // empty,
              (.msg // "" | capture("wait (?<x>[^ ]+)$") | .x),
              (.msg // "" | capture("exceeded schedule interval [(](?<x>[^)]+)[)]") | .x)][0] | go_dur_s)}
     | select(.iv != null) ]
   | group_by(.sc)
   | map({key: .[0].sc, value: (group_by(.iv) | max_by(map(.n) | add) | .[0].iv | round)})
   | from_entries) as $hintIv
| ($ev | map(select(.k == "begin")) | group_by(.sc)
   | map({key: .[0].sc,
          value: (map(.t) | sort | [range(1; length) as $i | .[$i] - .[$i - 1]]
                  | if length > 0 then (min / 1000 | round) else null end)})
   | from_entries) as $gapIv
| {
    cron_schedules: (($recs | in_window) as $win
      | [ $win[].sc ] | unique
      | map(. as $sc | {key: $sc, value: (($win | map(select(.type == "run" and .sc == $sc)) | summarize)
                                          + {interval_s: ($hintIv[$sc] // $gapIv[$sc])})})
      | from_entries),
    cron_jobs: ($recs | map(select(.type == "job")) | in_window | group_by(.sc)
      | map({key: .[0].sc, value: (group_by(.j) | map({key: .[0].j, value: summarize}) | from_entries)})
      | from_entries),
    vuln_phases: (
      ([ $rows[] | select(.msg == "phase completed" and .phase != null and .elapsed != null and .["@timestamp"] != null)
         | {t: (.["@timestamp"] | ts_ms), p: .phase, d: (.elapsed | go_dur_s)}
         | select(.t >= $wsm and .t <= $wem and .d != null) ]
         + [ $rows[] | select(.msg == "vulnerability host counts updated" and .took != null and .["@timestamp"] != null)
             | {t: (.["@timestamp"] | ts_ms), p: "host_counts_update", d: (.took | go_dur_s)}
             | select(.t >= $wsm and .t <= $wem and .d != null) ]
       | group_by(.p) | map({key: .[0].p, value: (map(.d) | stat)}) | from_entries) as $phases
      | ([ $rows[] | select(.msg == "all phases completed" and .total_elapsed != null and .["@timestamp"] != null)
           | {t: (.["@timestamp"] | ts_ms), d: (.total_elapsed | go_dur_s)}
           | select(.t >= $wsm and .t <= $wem and .d != null) | .d ] | stat) as $total
      | if ($phases | length) == 0 and $total.runs == 0 then {} else {phases: $phases, total: $total} end),
    rows: ($ev | length),
    job_lines: ($ev | map(select(.k == "start")) | length)
  }
JQ
)

# Poll Logs Insights query ids until done, for up to ~5 minutes; print each
# result to "$dir/<id>.json".
insights_wait() {
  local dir="$1"; shift
  local id status attempts=0 remaining=("$@")
  while [[ ${#remaining[@]} -gt 0 && $attempts -lt 150 ]]; do
    sleep 2
    attempts=$((attempts + 1))
    local still=()
    for id in "${remaining[@]}"; do
      aws logs get-query-results --query-id "$id" --region "$REGION" --output json \
        > "$dir/$id.json" 2>/dev/null || echo '{"status":"Failed"}' > "$dir/$id.json"
      status=$(jq -r '.status' "$dir/$id.json")
      if [[ "$status" == "Running" || "$status" == "Scheduled" ]]; then
        still+=("$id")
      fi
    done
    remaining=()
    if [[ ${#still[@]} -gt 0 ]]; then remaining=("${still[@]}"); fi
  done
  # A query still running at the cap is counted as failed by the caller. Stop
  # it so it doesn't keep scanning, or hold one of the account's concurrent
  # query slots while more chunks are started.
  for id in ${remaining[@]+"${remaining[@]}"}; do
    aws logs stop-query --query-id "$id" --region "$REGION" >/dev/null 2>&1 || true
  done
}

if [[ -n "$FLEET_LOG_GROUP" ]]; then
  echo "  CloudWatch Logs: Querying Fleet cron timings..."
  CRON_TMP=$(mktemp -d)
  trap 'rm -rf "$CRON_TMP"' EXIT

  CRON_QUERY='filter ispresent(schedule) or ispresent(cron)
| filter (msg = "starting" and ispresent(jobID)) or msg in ["pending", "run finished", "completed", "phase completed", "all phases completed", "vulnerability host counts updated"]
| fields @timestamp, @logStream, coalesce(schedule, cron) as sched, msg, jobID, status, phase, elapsed, total_elapsed, took
| sort @timestamp asc
| limit 10000'
  CRON_HINT_QUERY='filter ispresent(schedule) or ispresent(cron)
| filter msg like /^pending job might still be running, wait / or msg like /exceeded schedule interval/
    or ispresent(periodicity)
| stats count(*) as n by coalesce(schedule, cron) as sched, msg, periodicity
| limit 10000'

  # Logs Insights rejects a query that ends before the log group was created or
  # past its retention, so query only the part of the range the group can hold
  # (a long --interval on a fresh load test reaches back before it existed).
  lg_info=$(aws logs describe-log-groups --log-group-name-prefix "$FLEET_LOG_GROUP" --region "$REGION" \
    --query "logGroups[?logGroupName=='${FLEET_LOG_GROUP}'] | [0].[creationTime, retentionInDays]" \
    --output text 2>/dev/null || echo "")
  read -r lg_created lg_retention <<< "$lg_info"
  lg_first=0
  [[ "$lg_created" =~ ^[0-9]+$ ]] && lg_first=$((lg_created / 1000))
  if [[ "$lg_retention" =~ ^[0-9]+$ ]] && [[ $(( $(date -u +%s) - lg_retention * 86400 )) -gt $lg_first ]]; then
    lg_first=$(( $(date -u +%s) - lg_retention * 86400 ))
  fi
  cron_qstart=$((START_EPOCH - CRON_LOOKBACK_SECONDS))
  cron_gaps=()
  cron_clipped_s=0
  if [[ $cron_qstart -lt $lg_first ]]; then
    # The cut-off part is uncovered: never pair across it, and report how much
    # of the window itself is missing so comparisons treat the run as partial.
    cron_gaps+=("$cron_qstart:$lg_first")
    cron_qstart=$lg_first
    if [[ $cron_qstart -gt $START_EPOCH ]]; then
      cron_clipped_s=$(( (cron_qstart < END_EPOCH ? cron_qstart : END_EPOCH) - START_EPOCH ))
    fi
  fi
  cron_lookback_s=$(( START_EPOCH > cron_qstart ? START_EPOCH - cron_qstart : 0 ))
  hint_start=$cron_qstart

  hint_id=""
  if [[ $hint_start -lt $END_EPOCH ]]; then
    hint_id=$(aws logs start-query --log-group-name "$FLEET_LOG_GROUP" \
      --start-time "$hint_start" --end-time "$END_EPOCH" --query-string "$CRON_HINT_QUERY" \
      --region "$REGION" --output text --query 'queryId' 2>/dev/null || echo "")
  fi

  # Logs Insights returns at most 10,000 rows per query, so the range is queried
  # in 1h chunks; a chunk that still overflows is split in four and re-queried.
  cron_queue=()
  t=$cron_qstart
  while [[ $t -lt $END_EPOCH ]]; do
    e=$((t + 3600)); [[ $e -gt $END_EPOCH ]] && e=$END_EPOCH
    cron_queue+=("$t:$e"); t=$e
  done
  cron_head=0
  cron_failed=0
  cron_truncated=false
  : > "$CRON_TMP/rows.jsonl"
  while [[ $cron_head -lt ${#cron_queue[@]} ]]; do
    batch_ids=(); batch_ranges=()
    while [[ $cron_head -lt ${#cron_queue[@]} && ${#batch_ids[@]} -lt 6 ]]; do
      range="${cron_queue[$cron_head]}"; cron_head=$((cron_head + 1))
      qid=$(aws logs start-query --log-group-name "$FLEET_LOG_GROUP" \
        --start-time "${range%%:*}" --end-time "${range##*:}" --query-string "$CRON_QUERY" \
        --region "$REGION" --output text --query 'queryId' 2>/dev/null || echo "")
      if [[ -z "$qid" ]]; then cron_failed=$((cron_failed + 1)); cron_gaps+=("$range"); continue; fi
      batch_ids+=("$qid"); batch_ranges+=("$range")
    done
    [[ ${#batch_ids[@]} -eq 0 ]] && continue
    insights_wait "$CRON_TMP" "${batch_ids[@]}"
    for i in "${!batch_ids[@]}"; do
      res="$CRON_TMP/${batch_ids[$i]}.json"
      if [[ "$(jq -r '.status' "$res")" != "Complete" ]]; then
        cron_failed=$((cron_failed + 1)); cron_gaps+=("${batch_ranges[$i]}"); continue
      fi
      cs="${batch_ranges[$i]%%:*}"; ce="${batch_ranges[$i]##*:}"
      if jq -e '(.statistics.recordsMatched // 0) > (.results | length)' "$res" >/dev/null; then
        if [[ $((ce - cs)) -ge 240 ]]; then
          step=$(( (ce - cs) / 4 ))
          cron_queue+=("$cs:$((cs + step))" "$((cs + step)):$((cs + 2 * step))" \
            "$((cs + 2 * step)):$((cs + 3 * step))" "$((cs + 3 * step)):$ce")
          continue
        fi
        cron_truncated=true
        cron_gaps+=("$cs:$ce")
      fi
      jq -c '.results[] | map({(.field): .value}) | add' "$res" >> "$CRON_TMP/rows.jsonl"
    done
  done

  echo '[]' > "$CRON_TMP/hints.json"
  if [[ -n "$hint_id" ]]; then
    insights_wait "$CRON_TMP" "$hint_id"
    if [[ "$(jq -r '.status' "$CRON_TMP/$hint_id.json")" == "Complete" ]]; then
      jq '[.results[] | map({(.field): .value}) | add]' "$CRON_TMP/$hint_id.json" > "$CRON_TMP/hints.json"
    fi
  fi

  # Ranges whose events may be missing (failed or truncated queries), in ms.
  cron_gaps_json=$(for g in ${cron_gaps[@]+"${cron_gaps[@]}"}; do echo "$g"; done \
    | jq -R -s -c '[split("\n")[] | select(length > 0) | split(":") | map(tonumber * 1000)]')

  # Adjacent chunks share their boundary second, so drop duplicate events.
  if cron_out=$(jq -n --slurpfile rows_raw "$CRON_TMP/rows.jsonl" --slurpfile hints_raw "$CRON_TMP/hints.json" \
       --argjson ws "$START_EPOCH" --argjson we "$END_EPOCH" --argjson gaps "$cron_gaps_json" \
       '($rows_raw | unique_by(.["@ptr"])) as $rows | $hints_raw[0] as $hints | '"$CRON_JQ"); then
    CRON_SCHEDULES=$(echo "$cron_out" | jq '.cron_schedules')
    CRON_JOBS=$(echo "$cron_out" | jq '.cron_jobs')
    VULN_PHASES=$(echo "$cron_out" | jq '.vuln_phases')
    cron_rows=$(echo "$cron_out" | jq '.rows')
    cron_job_lines=$(echo "$cron_out" | jq '.job_lines')
    if [[ "$cron_rows" -gt 0 || "$(echo "$VULN_PHASES" | jq 'length')" -gt 0 ]]; then
      cron_status="ok"
    elif [[ $cron_failed -gt 0 ]]; then
      cron_status="query_failed"
    else
      cron_status="no_data"
    fi
  else
    cron_status="parse_failed"; cron_rows=0; cron_job_lines=0
  fi
  CRON_COLLECTION=$(jq -n --arg status "$cron_status" --argjson rows "$cron_rows" \
    --argjson job_lines "$cron_job_lines" --argjson lookback "$cron_lookback_s" \
    --argjson truncated "$cron_truncated" --argjson failed "$cron_failed" --argjson clipped "$cron_clipped_s" \
    '{status: $status, rows: $rows, job_lines: $job_lines, lookback_s: $lookback,
      truncated: $truncated, failed_queries: $failed, clipped_s: $clipped}')
  echo "  CloudWatch Logs: cron timings $cron_status — $(echo "$CRON_SCHEDULES" | jq 'length') schedule(s), $cron_job_lines job start line(s)"
  if [[ "$cron_status" == "ok" && "$cron_job_lines" -eq 0 ]]; then
    echo "  CloudWatch Logs: no cron job start lines (debug-level) — whole-run timings only" >&2
  fi
fi

# -------------------------------------------------------------------------
# Aurora MySQL extended metrics (writer)
# These track database health indicators that degrade slowly over time
# and are easy to miss in a single load test run.
# -------------------------------------------------------------------------
RDS_WRITER_EXT="{}"
if [[ -n "$RDS_WRITER_INSTANCE" ]]; then
  # FreeableMemory: Available RAM (bytes) on the DB instance. A downward
  # trend across releases can indicate memory leaks in queries, growing
  # working sets, or the need to upsize the instance class.
  echo "  RDS Writer: FreeableMemory (available RAM)..."
  rds_w_freemem=$(collect_metric "AWS/RDS" "FreeableMemory" \
    "Name=DBInstanceIdentifier,Value=$RDS_WRITER_INSTANCE" \
    Average Minimum)

  # BufferCacheHitRatio: Percentage of requests served from the Aurora buffer
  # cache vs reading from disk. Values near 100% are ideal. A decline over
  # time means more queries are hitting disk, increasing latency. Investigate
  # if this drops below 99%.
  echo "  RDS Writer: BufferCacheHitRatio (cache efficiency)..."
  rds_w_cache=$(collect_metric "AWS/RDS" "BufferCacheHitRatio" \
    "Name=DBInstanceIdentifier,Value=$RDS_WRITER_INSTANCE" \
    Average Minimum)

  # VolumeBytesUsed: Total storage consumed by the Aurora cluster (bytes).
  # Track over time for capacity planning. Sharp increases may indicate
  # unexpected data growth from new features or logging changes.
  echo "  RDS Writer: VolumeBytesUsed (disk usage)..."
  rds_w_disk=$(collect_metric "AWS/RDS" "VolumeBytesUsed" \
    "Name=DBClusterIdentifier,Value=$RDS_CLUSTER_ID" \
    Average Maximum)

  # SelectLatency: Average latency (milliseconds) of SELECT queries on the writer.
  # Rising values indicate query performance degradation, possibly due to
  # missing indexes, growing table sizes, or lock contention.
  echo "  RDS Writer: SelectLatency..."
  rds_w_select_lat=$(collect_metric "AWS/RDS" "SelectLatency" \
    "Name=DBInstanceIdentifier,Value=$RDS_WRITER_INSTANCE" \
    Average Maximum)

  # InsertLatency: Average latency (milliseconds) of INSERT queries on the writer.
  # Fleet's workload is insert-heavy (host checkins, software inventory).
  # Rising values may indicate index bloat or lock contention.
  echo "  RDS Writer: InsertLatency..."
  rds_w_insert_lat=$(collect_metric "AWS/RDS" "InsertLatency" \
    "Name=DBInstanceIdentifier,Value=$RDS_WRITER_INSTANCE" \
    Average Maximum)

  # DMLLatency: Average latency (milliseconds) of all DML operations (INSERT,
  # UPDATE, DELETE). Provides a single overall write-path health indicator.
  echo "  RDS Writer: DMLLatency..."
  rds_w_dml_lat=$(collect_metric "AWS/RDS" "DMLLatency" \
    "Name=DBInstanceIdentifier,Value=$RDS_WRITER_INSTANCE" \
    Average Maximum)

  # DatabaseConnections via Performance Insights — "threads running" metric.
  # This is distinct from CloudWatch DatabaseConnections (which counts all
  # connections including idle ones). Threads running counts only actively
  # executing queries. Expected: <= vCPUs on the instance (e.g.
  # db.r6g.4xlarge has 16 vCPUs). Sustained values above vCPU count indicate
  # CPU saturation from query concurrency.
  echo "  RDS Writer: Threads Running (active sessions via PI)..."
  rds_w_threads="null"
  if [[ -n "$RDS_WRITER_DBI_RESOURCE_ID" ]]; then
    pi_threads_raw=$(aws pi get-resource-metrics \
      --service-type RDS \
      --identifier "$RDS_WRITER_DBI_RESOURCE_ID" \
      --start-time "$START_TIME" \
      --end-time "$END_TIME" \
      --period-in-seconds 300 \
      --metric-queries '[{"Metric":"db.load.avg"}]' \
      --region "$REGION" \
      --output json 2>/dev/null || echo '{}')
    # db.load.avg without GroupBy returns the total Average Active Sessions
    # (AAS), which equals the average number of threads running.
    # Expected: average <= vCPUs on the instance. Sustained values above
    # vCPU count indicate CPU saturation from query concurrency.
    rds_w_vcpus=$(vcpus_for_class "$RDS_WRITER_INSTANCE_CLASS")
    rds_w_threads=$(echo "$pi_threads_raw" | jq --argjson vcpus "$rds_w_vcpus" '
      (.MetricList // [])[0].DataPoints
      | if . and length > 0 then
          [.[].Value | select(. != null)] |
          if length > 0 then
            { average: (add / length * 100 | round / 100),
              maximum: (max * 100 | round / 100),
              vcpus: $vcpus }
          else null end
        else null end')
  fi

  echo "  RDS Writer: Row-lock waits per second (PI)..."
  rds_w_locks="null"
  if [[ -n "$RDS_WRITER_DBI_RESOURCE_ID" ]]; then
    rds_w_locks=$(collect_lock_waits "$RDS_WRITER_DBI_RESOURCE_ID")
  fi

  # IOPS utilization: Combined read+write IOPS as a percentage of the instance
  # class maximum. Values above 80% indicate I/O saturation risk.
  echo "  RDS Writer: IOPS Utilization..."
  rds_w_iops_util=$(calc_iops_util "$rds_w_riops" "$rds_w_wiops" "$RDS_WRITER_INSTANCE_CLASS")

  RDS_WRITER_EXT=$(jq -n \
    --argjson freemem "$rds_w_freemem" \
    --argjson cache "$rds_w_cache" \
    --argjson disk "$rds_w_disk" \
    --argjson select_lat "$rds_w_select_lat" \
    --argjson insert_lat "$rds_w_insert_lat" \
    --argjson dml_lat "$rds_w_dml_lat" \
    --argjson threads "$rds_w_threads" \
    --argjson iops_util "$rds_w_iops_util" \
    --argjson locks "$rds_w_locks" \
    '{
      row_lock_waits: $locks,
      freeable_memory: $freemem,
      buffer_cache_hit_ratio: $cache,
      volume_bytes_used: $disk,
      select_latency: $select_lat,
      insert_latency: $insert_lat,
      dml_latency: $dml_lat,
      threads_running: $threads,
      iops_utilization: $iops_util
    }')
fi



# -------------------------------------------------------------------------
# ECS Network traffic (Container Insights)
# NetworkRxBytes / NetworkTxBytes measure the total bytes received/sent by
# Fleet server containers. Useful for detecting unexpected traffic changes
# (e.g. a new feature that increases payload sizes). Requires Container
# Insights to be enabled on the ECS cluster.
# -------------------------------------------------------------------------
NETWORK_METRICS="{}"
if [[ -n "$FLEET_SERVICE" ]]; then
  echo "  Fleet Server: Network RX (Container Insights)..."
  net_rx=$(collect_metric "ECS/ContainerInsights" "NetworkRxBytes" \
    "Name=ClusterName,Value=$ECS_CLUSTER Name=ServiceName,Value=$FLEET_SERVICE" \
    Sum Average)

  echo "  Fleet Server: Network TX (Container Insights)..."
  net_tx=$(collect_metric "ECS/ContainerInsights" "NetworkTxBytes" \
    "Name=ClusterName,Value=$ECS_CLUSTER Name=ServiceName,Value=$FLEET_SERVICE" \
    Sum Average)

  NETWORK_METRICS=$(jq -n \
    --argjson rx "$net_rx" \
    --argjson tx "$net_tx" \
    '{
      network_rx_bytes: $rx,
      network_tx_bytes: $tx
    }')
fi

# -------------------------------------------------------------------------
# Software installer egress
#
# Hosts download installers from Fleet (POST /api/fleet/orbit/software_install/package),
# which streams them from S3, unless Fleet hands out CloudFront URLs. In
# fleetdm/fleet#51086 continuous policy automations re-downloaded a ~300 MB installer about
# 3 times per host per hour, tens of TB a day, and only the CDN bill showed it.
#
#   - Requests and bytes: the load balancers' access logs, through the instance's Athena
#     workgroup (fleet-<ws>-logs). Athena bills per byte scanned, and each day in the window
#     is one partition (about 12 GB a day at 10k hosts, ~$0.06).
#   - Hosts that keep downloading: Fleet's request log lines carry host_id. They're
#     debug-level, so this needs debug logging (the load test default). A host "repeats"
#     when it averaged 2 or more downloads an hour across the window (at least 6).
#   - Cost: an estimate at CloudFront's first-tier US price, i.e. what a customer serving
#     these bytes from a CDN would pay. On the load test itself they stay in the VPC.
#     The verdict checks the repeats' cost per day.
# -------------------------------------------------------------------------
# CloudFront data transfer out to the internet, US, first 10 TB a month (AWS Price List
# API, usage type US-DataTransfer-Out-Bytes, 2026-12-02). Higher volumes are cheaper.
CDN_PRICE_PER_GB=0.085
INSTALLER_PATH="/api/fleet/orbit/software_install/package"
EGRESS="{}"
egress_hours=$(awk -v s="$INTERVAL_SECONDS" 'BEGIN { printf "%.4f", s / 3600 }')
egress_repeat_min=$(awk -v h="$egress_hours" 'BEGIN { m = 2 * h; m = (m == int(m) ? m : int(m) + 1); print (m < 6 ? 6 : m) }')
egress_notes=()

# Bytes and requests from the access logs.
egress_alb="null"
athena_wg="${PREFIX}-logs"
athena_db="${PREFIX//-/_}_alb_logs"
if aws athena get-work-group --work-group "$athena_wg" --region "$REGION" >/dev/null 2>&1; then
  echo "  Egress: installer downloads from the ALB access logs (Athena)..."
  egress_days=""
  d=$((START_EPOCH / 86400 * 86400))
  while (( d <= END_EPOCH )); do
    if [[ "$(uname)" == "Darwin" ]]; then day=$(date -u -r "$d" +%Y/%m/%d); else day=$(date -u -d "@$d" +%Y/%m/%d); fi
    egress_days+="${egress_days:+,}'$day'"
    d=$((d + 86400))
  done
  # Access log times are "2026-12-02T23:57:23.123456Z", so bounds without the Z compare right.
  athena_sql="SELECT elb,
      CASE WHEN strpos(request_url, '${INSTALLER_PATH}') > 0 THEN 'hosts' ELSE 'admin' END AS path,
      count(*) AS requests,
      sum(CASE WHEN elb_status_code BETWEEN 200 AND 299 THEN 1 ELSE 0 END) AS ok,
      coalesce(sum(sent_bytes), 0) AS bytes,
      coalesce(max(sent_bytes), 0) AS max_bytes
    FROM partitioned_alb_logs
    WHERE day IN (${egress_days})
      AND time >= '${START_TIME%Z}' AND time < '${END_TIME%Z}'
      AND (strpos(request_url, '${INSTALLER_PATH}') > 0
           OR regexp_like(request_url, '/api/[^/]+/fleet/software/titles/[0-9]+/package'))
    GROUP BY 1, 2"
  athena_id=$(aws athena start-query-execution --work-group "$athena_wg" --region "$REGION" \
    --query-execution-context "Database=$athena_db" --query-string "$athena_sql" \
    --query QueryExecutionId --output text 2>/dev/null || echo "")
  athena_state=""
  if [[ -n "$athena_id" ]]; then
    for _ in $(seq 1 150); do
      athena_state=$(aws athena get-query-execution --query-execution-id "$athena_id" --region "$REGION" \
        --query 'QueryExecution.Status.State' --output text 2>/dev/null || echo "FAILED")
      [[ "$athena_state" == "SUCCEEDED" || "$athena_state" == "FAILED" || "$athena_state" == "CANCELLED" ]] && break
      sleep 2
    done
  fi
  if [[ "$athena_state" == "SUCCEEDED" ]]; then
    athena_scanned=$(aws athena get-query-execution --query-execution-id "$athena_id" --region "$REGION" \
      --query 'QueryExecution.Statistics.DataScannedInBytes' --output text 2>/dev/null || echo 0)
    egress_alb=$(aws athena get-query-results --query-execution-id "$athena_id" --region "$REGION" --output json 2>/dev/null \
      | jq --argjson scanned "${athena_scanned:-0}" '
        [.ResultSet.Rows[1:][] | [.Data[].VarCharValue] | {
          load_balancer: .[0], path: .[1], requests: (.[2] | tonumber), ok: (.[3] | tonumber),
          bytes: (.[4] | tonumber), max_bytes: (.[5] | tonumber)}] as $rows
        | ($rows | map(select(.path == "hosts"))) as $h
        | {
            requests: ($h | map(.requests) | add // 0),
            ok: ($h | map(.ok) | add // 0),
            bytes: ($h | map(.bytes) | add // 0),
            max_bytes: ($h | map(.max_bytes) | max // 0),
            admin_downloads: ($rows | map(select(.path == "admin") | .requests) | add // 0),
            admin_bytes: ($rows | map(select(.path == "admin") | .bytes) | add // 0),
            by_load_balancer: $rows,
            athena_scanned_gb: ($scanned / 1e9 * 100 | round / 100)
          }' 2>/dev/null || echo "null")
  else
    egress_notes+=("access-log query ${athena_state:-not started}")
  fi
else
  egress_notes+=("no Athena workgroup $athena_wg (ALB access logs not set up, or torn down)")
fi

# Hosts that keep downloading, from Fleet's request logs.
egress_hosts="null"
if [[ -n "$FLEET_LOG_GROUP" ]]; then
  echo "  Egress: installer downloads per host (Fleet logs)..."
  egress_qid=$(aws logs start-query --log-group-name "$FLEET_LOG_GROUP" --region "$REGION" \
    --start-time "$START_EPOCH" --end-time "$END_EPOCH" --output text --query queryId \
    --query-string "filter uri like /\\/api\\/fleet\\/orbit\\/software_install\\/package/ and ispresent(host_id)
| stats count(*) as n by host_id
| fields n >= ${egress_repeat_min} as r, if(n >= ${egress_repeat_min}, n, 0) as rn, n
| stats count(*) as hosts, sum(n) as downloads, max(n) as max_per_host, sum(r) as repeating_hosts, sum(rn) as repeating_downloads" \
    2>/dev/null || echo "")
  if [[ -n "$egress_qid" ]]; then
    egress_dir=$(mktemp -d)
    insights_wait "$egress_dir" "$egress_qid"
    if [[ "$(jq -r '.status' "$egress_dir/$egress_qid.json")" == "Complete" ]]; then
      egress_hosts=$(jq --argjson min "$egress_repeat_min" '
        (.results[0] // [] | map({(.field): (.value | tonumber)}) | add // {}) as $r
        | {
            downloads: ($r.downloads // 0), hosts: ($r.hosts // 0), max_per_host: ($r.max_per_host // 0),
            repeating_hosts: ($r.repeating_hosts // 0), repeating_downloads: ($r.repeating_downloads // 0),
            repeat_min_downloads: $min
          }' "$egress_dir/$egress_qid.json" 2>/dev/null || echo "null")
    else
      egress_notes+=("Fleet log query $(jq -r '.status' "$egress_dir/$egress_qid.json")")
    fi
    rm -rf "$egress_dir"
  fi
fi

# Fleet hands out CloudFront URLs instead of serving the bytes when this is set. Orbit then
# downloads from CloudFront and comes to Fleet only when that fails, so the logs see only those
# fallbacks, as full downloads. Whatever the setting during the window, they count what Fleet served.
egress_cdn=false
if [[ -n "$FLEET_SERVICE" && "$ECS_LIVE" == true ]]; then
  fleet_td=$(aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$FLEET_SERVICE" --region "$REGION" \
    --query 'services[0].taskDefinition' --output text 2>/dev/null || echo "")
  if [[ -n "$fleet_td" && "$fleet_td" != "None" ]] && aws ecs describe-task-definition --task-definition "$fleet_td" \
      --region "$REGION" --output json 2>/dev/null \
      | jq -e '[.taskDefinition.containerDefinitions[].environment[]? | select(.name == "FLEET_S3_SOFTWARE_INSTALLERS_CLOUDFRONT_URL" and .value != "")] | length > 0' >/dev/null; then
    egress_cdn=true
    egress_notes+=("installers are served from CloudFront now: the logs see only what Fleet served, so CloudFront's repeats aren't counted")
  fi
fi

# Repeats are unknown, not $0, when Fleet's logs see none of the downloads the access logs
# saw (no debug logging).
EGRESS=$(jq -n --argjson alb "$egress_alb" --argjson hosts "$egress_hosts" --argjson hours "$egress_hours" \
  --argjson price "$CDN_PRICE_PER_GB" --argjson cdn "$egress_cdn" \
  --argjson notes "$(printf '%s\n' ${egress_notes[@]+"${egress_notes[@]}"} | jq -R . | jq -s 'map(select(. != ""))')" '
  def r2: . * 100 | round / 100;
  ($alb.bytes // null) as $bytes
  | (if $alb != null and ($alb.requests // 0) > 0 then $alb.bytes / $alb.requests else null end) as $avg
  | ($hosts != null and ($hosts.downloads // 0) == 0 and ($alb.requests // 0) > 0) as $no_host_logs
  | (if $hosts != null and $avg != null and ($no_host_logs | not)
     then $hosts.repeating_downloads * $avg else null end) as $rbytes
  | (if $no_host_logs
     then $notes + ["Fleet logs show no installer downloads but the access logs show \($alb.requests) (debug logging off?): repeats not estimated"]
     else $notes end) as $notes
  | {
      installer_downloads: $alb,
      hosts: $hosts,
      gb: (if $bytes != null then ($bytes / 1e9 | r2) else null end),
      gb_per_hour: (if $bytes != null then ($bytes / 1e9 / $hours | r2) else null end),
      avg_mb: (if $avg != null then ($avg / 1e6 | r2) else null end),
      repeating_hosts_pct: (if $hosts != null and $hosts.hosts > 0 then ($hosts.repeating_hosts / $hosts.hosts * 100 | r2) else null end),
      repeat_gb_per_day: (if $rbytes != null then ($rbytes / 1e9 / $hours * 24 | r2) else null end),
      est_cdn_cost: {
        price_per_gb: $price,
        price_source: "CloudFront US data transfer out, first 10 TB/month (AWS Price List API, 2026-12-02)",
        usd_per_day: (if $bytes != null then ($bytes / 1e9 / $hours * 24 * $price | r2) else null end),
        repeats_usd_per_day: (if $rbytes != null then ($rbytes / 1e9 / $hours * 24 * $price | r2) else null end)
      },
      cloudfront_serves_installers: $cdn,
      notes: $notes
    }')
egress_gb=$(echo "$EGRESS" | jq -r '.gb // "N/A"')
echo "  Egress: installers ${egress_gb} GB, repeats est. \$$(echo "$EGRESS" | jq -r '.est_cdn_cost.repeats_usd_per_day // "N/A"')/day at CDN prices"

# -------------------------------------------------------------------------
# osquery-perf / loadtest container health
#
# Checks three things:
#   1. Stopped tasks — any tasks with non-zero exit codes during the interval
#      indicate crashes or OOM kills. Expected: 0. (ECS only retains stopped
#      tasks ~1h, so this only sees recent crashes.)
#   2. ECS service events — the scheduler's own event log (last 100 events per
#      service) is a longer-lived record. Health-check failures and placement
#      failures are genuine problems; deliberate restarts (e.g. a server
#      migration rolling the containers) emit only start/stop events and are
#      NOT counted, so migration runs don't false-positive.
#   3. Running task uptime — each running task's startedAt and uptime, kept as
#      context for spotting stragglers manually.
#
# Output JSON:
#   abnormal_stops:        loadtest/osquery_perf tasks stopped abnormally: OOM-killed, failed a
#                          health check, or exited non-zero
#   fleet_abnormal_stops:  the same for the Fleet server's tasks
#   stop_kinds:            abnormal stops by kind {oom, health_check, exit_code}
#   stopped_tasks:         up to 10 of them [{group, kind, stopped_at, reason, exit_codes}]
#   running_tasks:         number of currently running tasks
#   failed_health_checks:  service events reporting failed/unhealthy health checks
#   unable_to_place:       service events reporting task placement failures
#   service_events:        the matching failure events [{service, at, message}]
#   tasks:                 array of {task_id, started_at, uptime_min} per task
# -------------------------------------------------------------------------
CONTAINER_HEALTH="{}"
LOADTEST_SVC="${OSQUERY_PERF_SERVICE:-${LOADTEST_SERVICES[0]:-}}"

# The ECS API is the only source for these, so a torn-down instance has none.
if [[ -n "$LOADTEST_SVC" && "$ECS_LIVE" == true ]]; then
  echo "  Loadtest: Checking for container restarts..."
  # List stopped tasks in the cluster from the interval and count non-zero exit
  # codes, split into loadtest tasks vs the Fleet server itself. Note: ECS only
  # retains stopped tasks for about an hour, so over a long interval this
  # undercounts — treat it as "recent crashes", not a full-window total.
  stopped_tasks=$(aws ecs list-tasks --cluster "$ECS_CLUSTER" --desired-status STOPPED \
    --region "$REGION" --output json 2>/dev/null || echo '{"taskArns":[]}')
  stopped_arns=$(echo "$stopped_tasks" | jq -r '.taskArns[]')

  restart_count=0
  fleet_restart_count=0
  STOP_KINDS='{"oom":0,"health_check":0,"exit_code":0}'
  STOP_SAMPLES="[]"
  if [[ -n "$stopped_arns" ]]; then
    task_details=$(describe_tasks "$ECS_CLUSTER" $stopped_arns)

    abnormal_stops_json=$(echo "$task_details" | jq \
      --argjson start "$START_EPOCH" --argjson wend "$END_EPOCH" --arg fsvc "service:${FLEET_SERVICE:-fleet}" \
      "$JQ_TS_EPOCH$JQ_STOP_DEFS"'
      [.tasks[]
        | select(.stoppedAt) | (.stoppedAt | ts_epoch) as $t | select($t >= $start and $t <= $wend)
        | stop_kind as $k | select($k != null)
        | {group: (.group // ""), kind: $k, stopped_at: .stoppedAt, reason: (stop_why | .[0:200]),
           exit_codes: [.containers[]? | .exitCode]}] as $s |
      {
        loadtest: [$s[] | select(.group | test("^service:(loadtest|osquery_perf)"))] | length,
        fleet:    [$s[] | select(.group == $fsvc)] | length,
        kinds:    ({oom: 0, health_check: 0, exit_code: 0} + ($s | group_by(.kind) | map({key: .[0].kind, value: length}) | from_entries)),
        samples:  ($s | sort_by(.stopped_at) | .[0:10])
      }' 2>/dev/null || echo '{"loadtest":0,"fleet":0,"kinds":{"oom":0,"health_check":0,"exit_code":0},"samples":[]}')
    restart_count=$(echo "$abnormal_stops_json" | jq '.loadtest')
    fleet_restart_count=$(echo "$abnormal_stops_json" | jq '.fleet')
    STOP_KINDS=$(echo "$abnormal_stops_json" | jq '.kinds')
    STOP_SAMPLES=$(echo "$abnormal_stops_json" | jq '.samples')
  fi
  echo "  Loadtest: $restart_count abnormal loadtest stops, $fleet_restart_count abnormal fleet stops detected"

  # Query running tasks for uptime analysis
  echo "  Loadtest: Checking container uptime..."
  running_tasks=$(aws ecs list-tasks --cluster "$ECS_CLUSTER" --service-name "$LOADTEST_SVC" \
    --desired-status RUNNING --region "$REGION" --output json 2>/dev/null || echo '{"taskArns":[]}')
  running_arns=$(echo "$running_tasks" | jq -r '.taskArns[]')
  running_count=$(echo "$running_tasks" | jq '.taskArns | length')

  uptime_json="[]"
  if [[ -n "$running_arns" ]] && [[ "$running_count" -gt 0 ]]; then
    running_details=$(describe_tasks "$ECS_CLUSTER" $running_arns)

    # Extract task start times and compute uptime in minutes. startedAt comes
    # back with fractional seconds and a timezone offset, so parse via ts_epoch.
    uptime_json=$(echo "$running_details" | jq --argjson now "$END_EPOCH" \
      "$JQ_TS_EPOCH"'
      [.tasks[] | select(.startedAt) | (.startedAt | ts_epoch) as $e | {
        task_id: (.taskArn | split("/") | last),
        started_at: .startedAt,
        started_epoch: $e,
        uptime_min: (($now - $e) / 60 * 100 | round / 100)
      }] | sort_by(.started_epoch)
    ' 2>/dev/null || echo '[]')
  fi

  echo "  Loadtest: $running_count running tasks"

  # ECS service events — scan the scheduler's event log for genuine failures
  # in the collection window. Health-check and placement failures alert;
  # ordinary start/stop events (including deliberate migration restarts) don't.
  SERVICES_TO_CHECK=()
  [[ -n "$FLEET_SERVICE" ]] && SERVICES_TO_CHECK+=("$FLEET_SERVICE")
  if [[ ${#OSQUERY_PERF_SERVICES[@]} -gt 0 ]]; then
    SERVICES_TO_CHECK+=("${OSQUERY_PERF_SERVICES[@]}")
  fi
  if [[ ${#LOADTEST_SERVICES[@]} -gt 0 ]]; then
    SERVICES_TO_CHECK+=("${LOADTEST_SERVICES[@]}")
  fi

  SERVICE_EVENTS="[]"
  failed_health_checks=0
  unable_to_place=0
  if [[ ${#SERVICES_TO_CHECK[@]} -gt 0 ]]; then
    echo "  Loadtest: Scanning ECS service events for failures..."
    for svc in "${SERVICES_TO_CHECK[@]:0:60}"; do
      svc_events=$(aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$svc" --region "$REGION" \
        --query "services[0].events" --output json 2>/dev/null || echo '[]')
      # NB: "end" is a reserved keyword in jq, so the window-end variable is $wend.
      svc_fail=$(echo "$svc_events" | jq --arg svc "$svc" --argjson start "$START_EPOCH" --argjson wend "$END_EPOCH" \
        "$JQ_TS_EPOCH"'
        [(. // [])[] | select(.createdAt)
         | select((.createdAt | ts_epoch) >= $start and (.createdAt | ts_epoch) <= $wend)
         | select(.message | test("health check|unhealthy|unable to|failed"; "i"))
         | {service: $svc, at: .createdAt, message: .message}]' 2>/dev/null || echo '[]')
      SERVICE_EVENTS=$(jq -n --argjson a "$SERVICE_EVENTS" --argjson b "$svc_fail" '$a + $b')
    done
    failed_health_checks=$(echo "$SERVICE_EVENTS" | jq '[.[] | select(.message | test("health check|unhealthy"; "i"))] | length')
    unable_to_place=$(echo "$SERVICE_EVENTS" | jq '[.[] | select(.message | test("unable to"; "i"))] | length')
    echo "  Loadtest: $failed_health_checks health-check failure event(s), $unable_to_place placement failure event(s)"
  fi

  CONTAINER_HEALTH=$(jq -n \
    --argjson abnormal_stops "$restart_count" \
    --argjson fleet_abnormal_stops "$fleet_restart_count" \
    --argjson running_tasks "$running_count" \
    --argjson failed_health_checks "$failed_health_checks" \
    --argjson unable_to_place "$unable_to_place" \
    --argjson service_events "$SERVICE_EVENTS" \
    --argjson tasks "$uptime_json" \
    --argjson stop_kinds "$STOP_KINDS" \
    --argjson stopped "$STOP_SAMPLES" \
    '{
      abnormal_stops: $abnormal_stops,
      fleet_abnormal_stops: $fleet_abnormal_stops,
      stop_kinds: $stop_kinds,
      stopped_tasks: $stopped,
      running_tasks: $running_tasks,
      failed_health_checks: $failed_health_checks,
      unable_to_place: $unable_to_place,
      service_events: ($service_events | sort_by(.at) | .[0:20]),
      tasks: $tasks
    }')
fi


# ---------------------------------------------------------------------------
# Known Fleet errors: errors whose message matches a known issue's regex are counted per
# issue, and the errors threshold is judged on the rest ("judged_count").
# ---------------------------------------------------------------------------
# An entry that requires row_locks counts only if the same issue's row-lock waits are in the window.
known_err=$(echo "$KNOWN_ACTIVE" | jq -c --argjson locks "${rds_w_locks:-null}" '[.[] | select(.check == "fleet_errors" and .match != null)
  | .issue as $i | select(.requires != "row_locks" or ([$locks.known[]? | select(.issue == $i) | .session_seconds] | add // 0) > 0)]')
if [[ -n "$FLEET_LOG_GROUP" && "$(echo "$known_err" | jq length)" -gt 0 ]] \
    && [[ "$(echo "$LOGS_ERRORS" | jq '.error_count // 0 | . > 0')" == true ]]; then
  echo "  CloudWatch Logs: Counting known errors ($(echo "$known_err" | jq length) known issue(s))..."
  err_base='filter ispresent(error) or ispresent(err) or level = "error"
| filter @message not like /fleet_detail_query_software/
| filter @message not like /context canceled/
| filter level != "debug"
| filter level != "info"'
  known_err_dir=$(mktemp -d)
  known_err_ids=()
  rest_q="$err_base"
  for i in $(seq 0 $(( $(echo "$known_err" | jq length) - 1 ))); do
    re=$(echo "$known_err" | jq -r --argjson i "$i" '.[$i].match | gsub("/"; "\\/")')
    qid=$(aws logs start-query --log-group-name "$FLEET_LOG_GROUP" --region "$REGION" \
      --start-time "$START_EPOCH" --end-time "$END_EPOCH" --output text --query queryId \
      --query-string "$err_base
| filter @message like /$re/
| stats count(*) as n" 2>/dev/null || echo "")
    known_err_ids+=("${qid:-none}")
    rest_q+="
| filter @message not like /$re/"
  done
  rest_id=$(aws logs start-query --log-group-name "$FLEET_LOG_GROUP" --region "$REGION" \
    --start-time "$START_EPOCH" --end-time "$END_EPOCH" --output text --query queryId \
    --query-string "$rest_q
| stats count(*) as n" 2>/dev/null || echo "")
  wait_ids=()
  for qid in "${known_err_ids[@]}" "$rest_id"; do [[ -n "$qid" && "$qid" != none ]] && wait_ids+=("$qid"); done
  [[ ${#wait_ids[@]} -gt 0 ]] && insights_wait "$known_err_dir" "${wait_ids[@]}"
  count_of() {
    [[ -s "$known_err_dir/$1.json" ]] || return 0
    jq -r 'if .status == "Complete" then ([.results[0][]? | select(.field == "n") | .value | tonumber] | first // 0) else empty end' "$known_err_dir/$1.json" || true
  }
  known_counts="[]"
  for i in "${!known_err_ids[@]}"; do
    c=$(count_of "${known_err_ids[$i]}")
    known_counts=$(jq -n --argjson a "$known_counts" --argjson e "$(echo "$known_err" | jq -c --argjson i "$i" '.[$i]')" --arg c "${c:-}" \
      '$a + [{issue: $e.issue, match: $e.match, count: (if $c == "" then null else ($c | tonumber) end)}]')
  done
  rest_n=$(count_of "$rest_id")
  # A known issue's query that didn't complete would leave its errors in neither count.
  if [[ -n "$rest_n" && "$(echo "$known_counts" | jq 'all(.count != null)')" == true ]]; then
    LOGS_ERRORS=$(echo "$LOGS_ERRORS" | jq --argjson known "$known_counts" --argjson judged "$rest_n" \
      --argjson hours "$(awk -v s="$INTERVAL_SECONDS" 'BEGIN { print s / 3600 }')" \
      '. + {known: $known, judged_count: $judged, judged_per_4h: ($judged / $hours * 4 * 10 | round / 10)}')
    echo "  CloudWatch Logs: $rest_n errors not covered by a known issue"
  else
    echo "  CloudWatch Logs: known-error queries didn't complete; errors judged in full" >&2
  fi
  rm -rf "$known_err_dir"
fi

# ---------------------------------------------------------------------------
# Assemble final JSON output
# ---------------------------------------------------------------------------
echo ""
echo "Assembling results..."

jq -n \
  --arg workspace "$WORKSPACE" \
  --arg collected_at "$COLLECTED_AT" \
  --arg region "$REGION" \
  --arg interval "${INTERVAL_LABEL}" \
  --arg note "$NOTE" \
  --arg start_time "$START_TIME" \
  --arg end_time "$END_TIME" \
  --argjson fleet_server "$FLEET_SERVER_METRICS" \
  --argjson loadtest_containers "$LOADTEST_METRICS" \
  --argjson apns_mock "$APNS_MOCK_METRICS" \
  --argjson rds_writer "$RDS_WRITER_METRICS" \
  --argjson rds_readers "$RDS_READER_METRICS" \
  --argjson rds_pi_writer "$RDS_PI_WRITER" \
  --argjson rds_pi_readers "$RDS_PI_READERS" \
  --argjson redis "$REDIS_METRICS" \
  --argjson apns_mock_redis "$APNS_REDIS_METRICS" \
  --argjson alb "$ALB_METRICS" \
  --argjson fleet_server_errors "$LOGS_ERRORS" \
  --argjson context_canceled "$CTX_CANCELED" \
  --argjson apns_mock_errors "$APNS_LOGS_ERRORS" \
  --argjson rds_writer_ext "$RDS_WRITER_EXT" \
  --argjson rds_readers_ext "$RDS_READERS_EXT" \
  --argjson redis_ext "$REDIS_EXT" \
  --argjson network "$NETWORK_METRICS" \
  --argjson egress "$EGRESS" \
  --argjson container_health "$CONTAINER_HEALTH" \
  --argjson cron_schedules "$CRON_SCHEDULES" \
  --argjson cron_jobs "$CRON_JOBS" \
  --argjson vuln_phases "$VULN_PHASES" \
  --argjson cron_collection "$CRON_COLLECTION" \
  '{
    # note is only present when --note was passed, so un-annotated runs stay
    # byte-identical to before.
    metadata: ({
      workspace: $workspace,
      collected_at: $collected_at,
      region: $region,
      interval: $interval,
      time_window: {start: $start_time, end: $end_time}
    } + (if $note == "" then {} else {note: $note} end)),
    fleet_server: $fleet_server,
    loadtest_containers: $loadtest_containers,
    apns_mock: $apns_mock,
    rds_writer: $rds_writer,
    rds_readers: $rds_readers,
    rds_performance_insights: {
      writer: $rds_pi_writer,
      readers: $rds_pi_readers
    },
    redis: $redis,
    apns_mock_redis: $apns_mock_redis,
    alb: $alb,
    fleet_server_errors: $fleet_server_errors,
    context_canceled: $context_canceled,
    apns_mock_errors: $apns_mock_errors,
    rds_writer_extended: $rds_writer_ext,
    rds_readers_extended: $rds_readers_ext,
    redis_extended: $redis_ext,
    network: $network,
    egress: $egress,
    container_health: $container_health,
    cron_schedules: $cron_schedules,
    cron_jobs: $cron_jobs,
    vuln_phases: $vuln_phases,
    cron_collection: $cron_collection
  }' > "$OUTPUT"

echo "Done! Metrics written to: $OUTPUT"

# Markdown synopsis file — same name as JSON but .md extension
MD_OUTPUT="${OUTPUT%.json}.md"
ALERTS_FILE=$(mktemp)
WARNS_FILE=$(mktemp)
KNOWN_FAILS_FILE=$(mktemp)

# Start building synopsis (goes to both stdout and markdown file)
{
echo "# Metrics Synopsis: ${WORKSPACE}"
echo ""
echo "- **Collected:** ${COLLECTED_AT}"
echo "- **Interval:** ${INTERVAL_LABEL}"
echo "- **Window:** ${START_TIME} to ${END_TIME}"
[[ -n "$NOTE" ]] && echo "- **Note:** ${NOTE}"
echo ""
echo "## Summary (${INTERVAL_LABEL} averages)"
echo ""
echo '```'

# Print a quick summary table to stdout
if jq -e '.fleet_server.cpu_utilization' "$OUTPUT" >/dev/null 2>&1; then
  fleet_cpu_avg=$(jq -r '.fleet_server.cpu_utilization.Average // "N/A"' "$OUTPUT")
  fleet_mem_avg=$(jq -r '.fleet_server.memory_utilization.Average // "N/A"' "$OUTPUT")
  fleet_running=$(jq -r '.fleet_server.task_counts.runningCount // "N/A"' "$OUTPUT")
  printf "Fleet Server:  CPU=%s%%  Mem=%s%%  Containers=%s\n" "$fleet_cpu_avg" "$fleet_mem_avg" "$fleet_running"
  printf "               HottestTask CPU=%s%% Mem=%s%%  %s\n" \
    "$(jq -r '.fleet_server.per_task.cpu.max_pct // "N/A"' "$OUTPUT")" \
    "$(jq -r '.fleet_server.per_task.memory.max_pct // "N/A"' "$OUTPUT")" \
    "$(jq -r '.fleet_server.task_availability // empty
      | "Tasks desired=\(.desired) min_running=\(.running_min) below_desired=\(.below_desired_minutes)min worst=\(.worst_deficit_pct)%"' "$OUTPUT")"
fi

if jq -e '.loadtest_containers.task_counts' "$OUTPUT" >/dev/null 2>&1; then
  lt_cpu_avg=$(jq -r '.loadtest_containers.cpu_utilization.Average // "N/A"' "$OUTPUT")
  lt_mem_avg=$(jq -r '.loadtest_containers.memory_utilization.Average // "N/A"' "$OUTPUT")
  lt_running=$(jq -r '.loadtest_containers.task_counts.runningCount // "N/A"' "$OUTPUT")
  printf "Loadtest:      CPU=%s%%  Mem=%s%%  Containers=%s  %s\n" "$lt_cpu_avg" "$lt_mem_avg" "$lt_running" \
    "$(jq -r '.loadtest_containers.task_availability // empty
      | "Tasks desired=\(.desired) min_running=\(.running_min) below_desired=\(.below_desired_minutes)min"' "$OUTPUT")"
fi

if jq -e '.apns_mock.task_counts' "$OUTPUT" >/dev/null 2>&1; then
  apnsm_cpu_avg=$(jq -r '.apns_mock.cpu_utilization.Average // "N/A"' "$OUTPUT")
  apnsm_mem_avg=$(jq -r '.apns_mock.memory_utilization.Average // "N/A"' "$OUTPUT")
  apnsm_running=$(jq -r '.apns_mock.task_counts.runningCount // "N/A"' "$OUTPUT")
  printf "apns-mock:     CPU=%s%%  Mem=%s%%  Containers=%s  (averaged across containers)\n" \
    "$apnsm_cpu_avg" "$apnsm_mem_avg" "$apnsm_running"

  apnsm_tcpu_avg=$(jq -r '.apns_mock.per_task.cpu.avg_pct // "N/A"' "$OUTPUT")
  apnsm_tcpu_max=$(jq -r '.apns_mock.per_task.cpu.max_pct // "N/A"' "$OUTPUT")
  apnsm_tmem_avg=$(jq -r '.apns_mock.per_task.memory.avg_pct // "N/A"' "$OUTPUT")
  apnsm_tmem_max=$(jq -r '.apns_mock.per_task.memory.max_pct // "N/A"' "$OUTPUT")
  printf "               PerTask CPU avg=%s%% max=%s%%   Mem avg=%s%% max=%s%%\n" \
    "$apnsm_tcpu_avg" "$apnsm_tcpu_max" "$apnsm_tmem_avg" "$apnsm_tmem_max"

  apnsm_rx_mb=$(jq -r '.apns_mock.network.network_rx_bytes.Sum // "N/A" | if type == "number" then (. / 1048576 * 100 | round / 100 | tostring) + "MB" else . end' "$OUTPUT")
  apnsm_tx_mb=$(jq -r '.apns_mock.network.network_tx_bytes.Sum // "N/A" | if type == "number" then (. / 1048576 * 100 | round / 100 | tostring) + "MB" else . end' "$OUTPUT")
  apnsm_h_stops=$(jq -r '.apns_mock.container_health.abnormal_stops // 0' "$OUTPUT")
  apnsm_h_spread=$(jq -r '.apns_mock.container_health.start_spread_min // "N/A"' "$OUTPUT")
  printf "               RX=%s  TX=%s  AbnormalStops=%s  StartSpread=%smin" \
    "$apnsm_rx_mb" "$apnsm_tx_mb" "$apnsm_h_stops" "$apnsm_h_spread"
  if [[ "$(jq -r '.apns_mock.container_health.start_spread_alert // false' "$OUTPUT")" == "true" ]]; then
    printf "  ⚠ STAGGERED STARTS"
  fi
  printf "\n"
fi

if jq -e '.apns_mock_redis[0].cpu_utilization' "$OUTPUT" >/dev/null 2>&1; then
  ar_cpu_avg=$(jq -r '.apns_mock_redis[0].cpu_utilization.Average // "N/A"' "$OUTPUT")
  ar_cpu_max=$(jq -r '.apns_mock_redis[0].cpu_utilization.Maximum // "N/A"' "$OUTPUT")
  ar_mem_avg=$(jq -r '.apns_mock_redis[0].memory_utilization.Average // "N/A"' "$OUTPUT")
  ar_conns_avg=$(jq -r '.apns_mock_redis[0].curr_connections.Average // "N/A"' "$OUTPUT")
  ar_items_avg=$(jq -r '.apns_mock_redis[0].curr_items.Average // "N/A"' "$OUTPUT")
  ar_evict=$(jq -r '.apns_mock_redis[0].evictions.Sum // 0' "$OUTPUT")
  printf "apns Redis:    CPU=%s%% (max %s%%)  Mem=%s%%  Conns=%s  PendingItems=%s  Evictions=%s\n" \
    "$ar_cpu_avg" "$ar_cpu_max" "$ar_mem_avg" "$ar_conns_avg" "$ar_items_avg" "$ar_evict"

  ar_str_cmds=$(jq -r '.apns_mock_redis[0].string_based_cmds.Sum // "N/A"' "$OUTPUT")
  ar_ps_cmds=$(jq -r '.apns_mock_redis[0].pubsub_based_cmds.Sum // "N/A"' "$OUTPUT")
  ar_net_out=$(jq -r '.apns_mock_redis[0].network_bytes_out.Sum // "N/A" | if type == "number" then (. / 1048576 * 100 | round / 100 | tostring) + "MB" else . end' "$OUTPUT")
  printf "               StringCmds=%s  PubSubCmds=%s  NetOut=%s\n" \
    "$ar_str_cmds" "$ar_ps_cmds" "$ar_net_out"
fi

if jq -e '.rds_writer.cpu_utilization' "$OUTPUT" >/dev/null 2>&1; then
  rds_w_cpu_avg=$(jq -r '.rds_writer.cpu_utilization.Average // "N/A"' "$OUTPUT")
  rds_w_conns_avg=$(jq -r '.rds_writer.database_connections.Average // "N/A"' "$OUTPUT")
  rds_w_deadlocks=$(jq -r 'if .rds_writer.deadlocks_count != null then "\(.rds_writer.deadlocks_count) (\(.rds_writer.deadlocks_per_hour)/h)" else "N/A" end' "$OUTPUT")
  printf "RDS Writer:    CPU=%s%%  Connections=%s  Deadlocks=%s\n" "$rds_w_cpu_avg" "$rds_w_conns_avg" "$rds_w_deadlocks"
fi

for reader_label in $(jq -r '.rds_readers[].instance // empty' "$OUTPUT" 2>/dev/null); do
  rds_r_cpu_avg=$(jq -r --arg inst "$reader_label" '.rds_readers[] | select(.instance==$inst) | .cpu_utilization.Average // "N/A"' "$OUTPUT")
  rds_r_conns_avg=$(jq -r --arg inst "$reader_label" '.rds_readers[] | select(.instance==$inst) | .database_connections.Average // "N/A"' "$OUTPUT")
  printf "RDS %s:  CPU=%s%%  Connections=%s\n" "$reader_label" "$rds_r_cpu_avg" "$rds_r_conns_avg"
done

if jq -e '.redis[0].cpu_utilization' "$OUTPUT" >/dev/null 2>&1; then
  redis_cpu_avg=$(jq -r '.redis[0].cpu_utilization.Average // "N/A"' "$OUTPUT")
  redis_mem_avg=$(jq -r '.redis[0].memory_utilization.Average // "N/A"' "$OUTPUT")
  printf "Redis:         CPU=%s%%  Mem=%s%%\n" "$redis_cpu_avg" "$redis_mem_avg"
fi

# Print top SQL for writer
if jq -e '.rds_performance_insights.writer | length > 0' "$OUTPUT" >/dev/null 2>&1; then
  printf "\nTop SQL (writer):\n"
  jq -r '.rds_performance_insights.writer[] | "  #\(.rank) load=\(.load_avg)  \(.sql[:80])"' "$OUTPUT"
fi

# Print top SQL for each reader
for reader_label in $(jq -r '.rds_performance_insights.readers[].instance // empty' "$OUTPUT" 2>/dev/null); do
  printf "\nTop SQL (%s):\n" "$reader_label"
  jq -r --arg inst "$reader_label" '.rds_performance_insights.readers[] | select(.instance==$inst) | .top_sql[] | "  #\(.rank) load=\(.load_avg)  \(.sql[:80])"' "$OUTPUT"
done

if jq -e '.alb.target_response_time' "$OUTPUT" >/dev/null 2>&1; then
  alb_lat=$(jq -r '.alb.target_response_time.Average // "N/A"' "$OUTPUT")
  alb_p95=$(jq -r '.alb.target_response_time_percentiles.p95 // "N/A"' "$OUTPUT")
  alb_p99=$(jq -r '.alb.target_response_time_percentiles.p99 // "N/A"' "$OUTPUT")
  alb_5xx=$(jq -r '.alb.http_5xx_count.Sum // 0' "$OUTPUT")
  alb_elb_5xx=$(jq -r '.alb.http_elb_5xx_count.Sum // 0' "$OUTPUT")
  alb_reqs=$(jq -r '.alb.request_count.Sum // "N/A"' "$OUTPUT")
  alb_bytes=$(jq -r '.alb.processed_bytes.Sum // "N/A" | if type == "number" then (. / 1048576 * 100 | round / 100 | tostring) + "MB" else . end' "$OUTPUT")
  printf "ALB:           Latency avg=%ss p95=%ss p99=%ss\n" "$alb_lat" "$alb_p95" "$alb_p99"
  printf "               Target5xx=%s  ELB5xx=%s  5xx/h=%s  Requests=%s  Traffic=%s  (%s)\n" "$alb_5xx" "$alb_elb_5xx" \
    "$(jq -r '.alb.http_5xx_per_hour // "N/A"' "$OUTPUT")" "$alb_reqs" "$alb_bytes" "$(jq -r '.alb.load_balancer // ""' "$OUTPUT")"
  printf "               Connections active(peak)=%s  new=%s  rejected=%s  ELB4xx(incl. 460)=%s\n" \
    "$(jq -r '.alb.active_connections.Maximum // "N/A"' "$OUTPUT")" "$(jq -r '.alb.new_connections.Sum // "N/A"' "$OUTPUT")" \
    "$(jq -r '.alb.rejected_connections.Sum // "N/A"' "$OUTPUT")" "$(jq -r '.alb.http_elb_4xx_count.Sum // "N/A"' "$OUTPUT")"
  jq -r '.alb.load_balancers // [] | select(length > 1) | .[] |
    "  · \(.load_balancer | split("/")[1]): requests=\(.requests)  5xx=\(.http_5xx + .elb_5xx)  ELB4xx=\(.elb_4xx)  rejected=\(.rejected)"' "$OUTPUT"
fi

if jq -e '.context_canceled.total' "$OUTPUT" >/dev/null 2>&1; then
  printf "Ctx canceled:  Total=%s  Top: %s\n" "$(jq -r '.context_canceled.total' "$OUTPUT")" \
    "$(jq -r '[.context_canceled.by_endpoint[0:3][] | "\(.endpoint) \(.count)"] | join(", ")' "$OUTPUT")"
fi

if jq -e '.fleet_server_errors.error_count' "$OUTPUT" >/dev/null 2>&1; then
  err_count=$(jq -r '.fleet_server_errors.error_count // "N/A"' "$OUTPUT")
  err_samples=$(jq -r '.fleet_server_errors.sample_messages // [] | length' "$OUTPUT")
  printf "Fleet Errors:  Count=%s (%s per 4 h)\n" "$err_count" "$(jq -r '.fleet_server_errors.errors_per_4h // "N/A"' "$OUTPUT")"
  # Show a few sample messages inline so the synopsis is actionable without
  # opening the JSON (which holds up to 10 full samples). Structured (JSON)
  # log lines are summarized to timestamp + endpoint + error detail; anything
  # else is shown truncated.
  if [[ "$err_samples" -gt 0 ]]; then
    jq -r '.fleet_server_errors.sample_messages[:3][] |
      ((fromjson? | [(.ts // ""), (.uri // ""), (."ingestion-err" // .err // .msg // "")] | map(select(. != "")) | join("  ")) // .) as $line |
      "  · " + $line[0:220] + (if ($line | length) > 220 then "…" else "" end)' "$OUTPUT"
    if [[ "$err_samples" -gt 3 ]]; then
      printf "  (%s samples total in the .json)\n" "$err_samples"
    fi
  fi
fi

if jq -e '.apns_mock_errors.error_count' "$OUTPUT" >/dev/null 2>&1; then
  apns_err_count=$(jq -r '.apns_mock_errors.error_count // "N/A"' "$OUTPUT")
  printf "apns-mock Errors: Count=%s\n" "$apns_err_count"
fi

if jq -e '.rds_writer_extended.freeable_memory' "$OUTPUT" >/dev/null 2>&1; then
  rds_freemem=$(jq -r '.rds_writer_extended.freeable_memory.Average // "N/A" | if type == "number" then (. / 1073741824 * 100 | round / 100 | tostring) + "GB" else . end' "$OUTPUT")
  rds_cache=$(jq -r '.rds_writer_extended.buffer_cache_hit_ratio.Average // "N/A"' "$OUTPUT")
  rds_disk=$(jq -r '.rds_writer_extended.volume_bytes_used.Average // "N/A" | if type == "number" then (. / 1073741824 * 100 | round / 100 | tostring) + "GB" else . end' "$OUTPUT")
  rds_sel_lat=$(jq -r '.rds_writer_extended.select_latency.Average // "N/A"' "$OUTPUT")
  rds_ins_lat=$(jq -r '.rds_writer_extended.insert_latency.Average // "N/A"' "$OUTPUT")
  rds_threads=$(jq -r '.rds_writer_extended.threads_running.average // "N/A"' "$OUTPUT")
  # IOPS is reported as raw ops/sec first (the format used historically to
  # track load test results) with utilization percent as context.
  rds_iops_total=$(jq -r '.rds_writer_extended.iops_utilization.total_iops_avg // "N/A" | if type == "number" then round else . end' "$OUTPUT")
  rds_iops_pct=$(jq -r '.rds_writer_extended.iops_utilization.utilization_pct // "N/A"' "$OUTPUT")
  printf "RDS Writer:    FreeMem=%s  CacheHit=%s%%  Disk=%s  Threads=%s  IOPS=%s (%s%% of max)\n" \
    "$rds_freemem" "$rds_cache" "$rds_disk" "$rds_threads" "$rds_iops_total" "$rds_iops_pct"
  printf "               SelectLat=%sms  InsertLat=%sms\n" "$rds_sel_lat" "$rds_ins_lat"
fi

for reader_label in $(jq -r '.rds_readers_extended[].instance // empty' "$OUTPUT" 2>/dev/null); do
  rlag=$(jq -r --arg i "$reader_label" '.rds_readers_extended[] | select(.instance==$i) | .aurora_replica_lag.Average // "N/A"' "$OUTPUT")
  rcache=$(jq -r --arg i "$reader_label" '.rds_readers_extended[] | select(.instance==$i) | .buffer_cache_hit_ratio.Average // "N/A"' "$OUTPUT")
  rfreemem=$(jq -r --arg i "$reader_label" '.rds_readers_extended[] | select(.instance==$i) | .freeable_memory.Average // "N/A" | if type == "number" then (. / 1073741824 * 100 | round / 100 | tostring) + "GB" else . end' "$OUTPUT")
  rthreads=$(jq -r --arg i "$reader_label" '.rds_readers_extended[] | select(.instance==$i) | .threads_running.average // "N/A"' "$OUTPUT")
  rsel_lat=$(jq -r --arg i "$reader_label" '.rds_readers_extended[] | select(.instance==$i) | .select_latency.Average // "N/A"' "$OUTPUT")
  riops_total=$(jq -r --arg i "$reader_label" '.rds_readers_extended[] | select(.instance==$i) | .iops_utilization.total_iops_avg // "N/A" | if type == "number" then round else . end' "$OUTPUT")
  riops_pct=$(jq -r --arg i "$reader_label" '.rds_readers_extended[] | select(.instance==$i) | .iops_utilization.utilization_pct // "N/A"' "$OUTPUT")
  printf "RDS %s: FreeMem=%s  CacheHit=%s%%  ReplicaLag=%sms  Threads=%s  IOPS=%s (%s%% of max)\n" \
    "$reader_label" "$rfreemem" "$rcache" "$rlag" "$rthreads" "$riops_total" "$riops_pct"
  printf "               SelectLat=%sms\n" "$rsel_lat"
done

if jq -e '.redis_extended[0].curr_connections' "$OUTPUT" >/dev/null 2>&1; then
  r_conns=$(jq -r '.redis_extended[0].curr_connections.Average // "N/A"' "$OUTPUT")
  r_evict=$(jq -r '.redis_extended[0].evictions.Sum // 0' "$OUTPUT")
  r_hit=$(jq -r '.redis_extended[0].cache_hit_rate.Average // "N/A"' "$OUTPUT")
  printf "Redis:         Connections=%s  Evictions=%s  CacheHit=%s%%\n" "$r_conns" "$r_evict" "$r_hit"
fi

if jq -e '.network.network_rx_bytes' "$OUTPUT" >/dev/null 2>&1; then
  net_rx_mb=$(jq -r '.network.network_rx_bytes.Sum // "N/A" | if type == "number" then (. / 1048576 * 100 | round / 100 | tostring) + "MB" else . end' "$OUTPUT")
  net_tx_mb=$(jq -r '.network.network_tx_bytes.Sum // "N/A" | if type == "number" then (. / 1048576 * 100 | round / 100 | tostring) + "MB" else . end' "$OUTPUT")
  printf "Network:       RX=%s  TX=%s\n" "$net_rx_mb" "$net_tx_mb"
fi

if jq -e '.egress.installer_downloads != null or .egress.hosts != null' "$OUTPUT" >/dev/null 2>&1; then
  printf "Installers:    Downloads=%s  GB=%s (%s/h, avg %s MB)  Est. CDN \$/day=%s\n" \
    "$(jq -r '.egress.installer_downloads.requests // "N/A"' "$OUTPUT")" "$(jq -r '.egress.gb // "N/A"' "$OUTPUT")" \
    "$(jq -r '.egress.gb_per_hour // "N/A"' "$OUTPUT")" "$(jq -r '.egress.avg_mb // "N/A"' "$OUTPUT")" \
    "$(jq -r '.egress.est_cdn_cost.usd_per_day // "N/A"' "$OUTPUT")"
  printf "               Hosts=%s  MaxPerHost=%s  Repeating=%s (%s%%, >= %s downloads)  Repeats: %s GB/day, est. CDN \$/day=%s\n" \
    "$(jq -r '.egress.hosts.hosts // "N/A"' "$OUTPUT")" "$(jq -r '.egress.hosts.max_per_host // "N/A"' "$OUTPUT")" \
    "$(jq -r '.egress.hosts.repeating_hosts // "N/A"' "$OUTPUT")" "$(jq -r '.egress.repeating_hosts_pct // "N/A"' "$OUTPUT")" \
    "$(jq -r '.egress.hosts.repeat_min_downloads // "N/A"' "$OUTPUT")" "$(jq -r '.egress.repeat_gb_per_day // "N/A"' "$OUTPUT")" \
    "$(jq -r '.egress.est_cdn_cost.repeats_usd_per_day // "N/A"' "$OUTPUT")"
fi
jq -r '.egress.notes // [] | .[] | "  · installers: " + .' "$OUTPUT"

if jq -e '.container_health.abnormal_stops != null' "$OUTPUT" >/dev/null 2>&1; then
  ch_stops=$(jq -r '.container_health.abnormal_stops // 0' "$OUTPUT")
  ch_fleet_stops=$(jq -r '.container_health.fleet_abnormal_stops // 0' "$OUTPUT")
  ch_running=$(jq -r '.container_health.running_tasks // 0' "$OUTPUT")
  ch_hc=$(jq -r '.container_health.failed_health_checks // 0' "$OUTPUT")
  ch_place=$(jq -r '.container_health.unable_to_place // 0' "$OUTPUT")
  printf "Containers:    Running=%s  AbnormalStops=%s  FleetStops=%s  FailedHealthChecks=%s  PlacementFailures=%s  Why=%s\n" \
    "$ch_running" "$ch_stops" "$ch_fleet_stops" "$ch_hc" "$ch_place" \
    "$(jq -r '.container_health.stop_kinds // {} | to_entries | map(select(.value > 0) | "\(.key) \(.value)") | join(", ") | if . == "" then "-" else . end' "$OUTPUT")"
  jq -r '.container_health.stopped_tasks // [] | .[:3][] | "  · " + .stopped_at + "  " + .group + " (" + .kind + "): " + .reason[0:140]' "$OUTPUT"
  # Show the failure events themselves so the synopsis is actionable.
  jq -r '.container_health.service_events // [] | .[:3][] | "  · " + .at + "  " + .service + ": " + .message[0:160]' "$OUTPUT"
fi

echo '```'
echo ""
echo "## Cron timings"
echo ""
echo '```'
jq -r "$JQ_FMT_DUR"'
  (.cron_collection // {}) as $c
  | def lb: if .unfinished_s != null and (.max_s == null or .unfinished_s > .max_s)
            then "  still running at window end (≥" + (.unfinished_s | fmt_d) + ")" else "" end;
    def line: "runs=\(.runs)  avg=\(.avg_s | fmt_d)  max=\(.max_s | fmt_d)" + lb
              + (if .interrupted then "  interrupted=\(.interrupted)" else "" end);
  if ($c.status // "") != "ok" then
    "No cron data (status: \($c.status // "not collected")). Cron lines come from the Fleet log group; job start lines need debug logging."
  else
    "Schedules with a run or job over 1s (whole run, start to finish):",
    ( .cron_schedules | to_entries
      | map(select(([.value.max_s, .value.unfinished_s] | map(. // 0) | max) >= 1))
      | sort_by(-([.value.max_s, .value.unfinished_s] | map(. // 0) | max))[]
      | "  \(.key | pad(44))  every \(.value.interval_s | fmt_iv | pad(4))  " + (.value | line) ),
    "",
    ( if $c.job_lines == 0 then "No job start lines (debug-level): per-job timings need debug logging."
      else
        "Slowest jobs (max ≥ 1s, top 20):",
        ( [ .cron_jobs | to_entries[] | .key as $s | .value | to_entries[]
            | {name: ($s + " / " + .key), v: .value,
               eff: ([.value.max_s, .value.unfinished_s] | map(. // 0) | max)} ]
          | map(select(.eff >= 1)) | sort_by(-.eff) | .[:20][]
          | "  \(.name | pad(64))  " + (.v | line) )
      end ),
    ( if (.vuln_phases | length) > 0 then
        "",
        "Vulnerabilities cron phases:",
        "  \("all phases (total)" | pad(28))  " + (.vuln_phases.total | line),
        ( .vuln_phases.phases | to_entries | sort_by(-(.value.max_s // 0))[]
          | "  \(.key | pad(28))  " + (.value | line) )
      else empty end ),
    ( if $c.truncated then "", "Note: a Logs Insights chunk still hit the 10,000-row limit; some cron events are missing." else empty end ),
    ( if ($c.failed_queries // 0) > 0 then "", "Note: \($c.failed_queries) Logs Insights quer(ies) failed; timings may be incomplete." else empty end ),
    ( if ($c.clipped_s // 0) > 0 then "", "Note: the log group holds no logs for the first \($c.clipped_s | fmt_d) of the window (created later or past retention); timings cover the rest." else empty end )
  end' "$OUTPUT" || {
  echo "Warning: cron timings summary skipped: jq failed (error above)." >&2
  echo "Cron timings summary failed; the data is in the .json."
}
echo '```'
echo ""
echo "## Threshold Checks"
echo ""
echo '```'

# ---------------------------------------------------------------------------
# Threshold alerts
#
# Based on expected values from the load test key metrics document.
# Thresholds are checked against the collected data and violations are
# printed as alerts.
#
# Thresholds:
#   Fleet Server CPU          < 80% avg
#   Fleet Server Memory       < 80% avg
#   RDS Writer CPU            < 80% avg
#   RDS Reader CPU            < 90% avg
#   RDS Writer deadlocks      < 5 per hour (lt2's normal: 0-1 an hour)
#   Redis CPU                 < 80% avg
#   Redis Memory              < 70% avg
#   Loadtest CPU              < 90% avg
#   Loadtest Memory           < 90% avg
#   apns-mock CPU             < 90% avg (service-wide)
#   apns-mock Memory          < 80% avg (service-wide)
#   apns-mock hottest task CPU < 95%
#   apns-mock hottest task Mem < 90%
#   apns-mock Abnormal Stops   == 0
#   apns-mock Start Spread    < 10 min
#   apns-mock Redis CPU       < 80% avg
#   apns-mock Redis Memory    < 70% avg
#   apns-mock Redis Evictions  == 0
#   Fleet server errors       < 1,000 per 4 hours; any error is a WARN (the goal is 0)
#   apns-mock Errors          == 0
#   IOPS Utilization          < 80% avg
#   Container Abnormal Stops   == 0 (loadtest and fleet server, separately)
#   Failed Health Check Events == 0 (ECS service events; deliberate restarts
#                              during migrations emit only start/stop events
#                              and are not counted)
#   Placement Failure Events   == 0
#   Installer re-downloads    < $50/day at CloudFront prices (hosts averaging 2+ downloads
#                              an hour; fleetdm/fleet#51086)
#   Data coverage (key metrics) >= 0.9 — low coverage means the averages above
#                              describe only part of the window
#   Fleet / osquery-perf tasks below desired == 0 min (crash loops, OOM kills,
#                              health-check replacements; deliberate scaling excluded)
#   Fleet hottest task Memory < 90%, CPU < 95% (the averages hide one task at 100%)
#   RDS Writer CPU            < 95% max (a saturated writer queues every write)
#   RDS Writer row-lock stall < 30 s (5+ sessions waiting on row locks, per second
#                              from Performance Insights; provisional)
#   RDS Writer row-lock wait  < 30 s (any session waiting, seconds in a row; provisional)
#   ALB 5xx (target + ALB)    < 60 per hour
#   ALB Rejected Connections  == 0 (the load balancer hit its connection limit)
#   RDS reader replica lag    < 1000 ms max (~10 ms at idle)
#   Cron job duration         < 10 min in a schedule that runs hourly or more
#                              often (WARN, not ALERT)
# ---------------------------------------------------------------------------
ALERT_COUNT=0
WARN_COUNT=0
warn() {
  printf "  ⚠️  WARN: %s\n" "$1"
  WARN_COUNT=$((WARN_COUNT + 1))
  jq -n --arg w "$1" '$w' >> "$WARNS_FILE"
}
# CHECK_INCOMPLETE: why the data behind the next checks is partial. A value that already
# fails still fails; one that passes is a warning, not a pass.
CHECK_INCOMPLETE=""

# fails <value> <op> <threshold>: "true" when the value breaks the threshold.
fails() {
  case "$2" in
    lt) echo "$1 $3" | awk '{print ($1 >= $2) ? "true" : "false"}' ;;
    eq) echo "$1 $3" | awk '{print ($1 != $2) ? "true" : "false"}' ;;
    gt) echo "$1 $3" | awk '{print ($1 > $2) ? "true" : "false"}' ;;
    ge) echo "$1 $3" | awk '{print ($1 < $2) ? "true" : "false"}' ;;
  esac
}

# known_failure <label> <check id> <value> <issues JSON [{issue, state}]> <absorbed text>
known_failure() {
  printf "  🟡 KNOWN: %s = %s (%s; %s)\n" "$1" "$3" "$(echo "$4" | jq -r 'map(.issue + " " + (.state // "open")) | join(", ")')" "$5"
  jq -n --arg l "$1" --arg c "$2" --arg v "$3" --argjson i "$4" --arg a "$5" \
    '{check: $c, label: $l, value: ($v | tonumber? // $v), issues: $i, absorbed: $a}' >> "$KNOWN_FAILS_FILE"
}

# check_threshold <label> <jq path> <op> <threshold> [check id]. The id names the check in
# known-issues.json; without one it's the label in lower case with _ for other characters.
check_threshold() {
  local label="$1" jq_path="$2" op="$3" threshold="$4" id="${5:-}"
  [[ -z "$id" ]] && id=$(echo "$label" | tr '[:upper:]' '[:lower:]' | sed -E 's/[^a-z0-9]+/_/g; s/^_+|_+$//g')
  local value
  value=$(jq -r "$jq_path" "$OUTPUT" 2>/dev/null)

  # Skip if value is null, N/A, or empty
  if [[ -z "$value" || "$value" == "null" || "$value" == "N/A" ]]; then
    return
  fi

  local failed
  failed=$(fails "$value" "$op" "$threshold")

  if [[ "$failed" == "true" ]]; then
    # A known issue that covers the whole check (no signature), while the value stays under its cap
    # and, with requires, the same issue's errors are in the window.
    local known
    known=$(echo "$KNOWN_ACTIVE" | jq -c --arg id "$id" --arg v "$value" --slurpfile o "$OUTPUT" \
      '[.[] | select(.check == $id and .match == null and (.max == null or ($v | tonumber) < .max))
        | .issue as $i | select(.requires != "fleet_errors" or ([$o[0].fleet_server_errors.known[]? | select(.issue == $i) | .count // 0] | add // 0) > 0)
        | {issue, state, capped: (.max != null)}]')
    # A lower bound under a known issue's cap doesn't show the total is under it.
    if [[ -n "$CHECK_INCOMPLETE" && "$(echo "$known" | jq 'any(.capped)')" == true ]]; then
      known=$(echo "$known" | jq -c 'map(select(.capped | not))')
      if [[ "$known" == "[]" ]]; then
        warn "$label is at least $value, under a known issue's cap, but $CHECK_INCOMPLETE, so it isn't judged"
        return
      fi
    fi
    known=$(echo "$known" | jq -c 'map(del(.capped))')
    if [[ "$known" != "[]" ]]; then
      known_failure "$label" "$id" "$value" "$known" "the whole check$(echo "$KNOWN_ACTIVE" | jq -r --arg id "$id" '[.[] | select(.check == $id and .max != null) | .max] | first // empty | " while under \(.)"')"
      return
    fi
    local is="="
    [[ -n "$CHECK_INCOMPLETE" ]] && is="≥"
    case "$op" in
      lt) printf "  🔴 ALERT: %s %s %s (expected < %s)\n" "$label" "$is" "$value" "$threshold" ;;
      eq) printf "  🔴 ALERT: %s %s %s (expected %s)\n" "$label" "$is" "$value" "$threshold" ;;
      gt) printf "  🔴 ALERT: %s %s %s (expected <= %s)\n" "$label" "$is" "$value" "$threshold" ;;
      ge) printf "  🔴 ALERT: %s %s %s (expected >= %s)\n" "$label" "$is" "$value" "$threshold" ;;
    esac
    ALERT_COUNT=$((ALERT_COUNT + 1))
    jq -n --arg l "$label" --arg id "$id" --arg v "$value" --arg o "$op" --arg t "$threshold" \
      '{check: $l, id: $id, value: ($v | tonumber? // $v), op: $o, threshold: ($t | tonumber? // $t)}' >> "$ALERTS_FILE"
  elif [[ -n "$CHECK_INCOMPLETE" ]]; then
    warn "$label is at least $value, but $CHECK_INCOMPLETE, so it isn't judged"
  fi
}

# check_judged <label> <raw path> <judged path> <op> <threshold> <check id> <known path>: judges
# what's left after a known issue's signature (judged path) and, when only the raw value fails,
# reports a KNOWN failure for the issues at <known path> ([{issue, count|session_seconds}]).
check_judged() {
  local label="$1" raw_path="$2" judged_path="$3" op="$4" threshold="$5" id="$6" known_path="$7" raw judged issues
  judged=$(jq -r "$judged_path // empty" "$OUTPUT")
  if [[ -z "$judged" ]]; then
    check_threshold "$label" "$raw_path" "$op" "$threshold" "$id"
    return
  fi
  check_threshold "$label" "$judged_path" "$op" "$threshold" "$id"
  raw=$(jq -r "$raw_path // empty" "$OUTPUT")
  if [[ -n "$raw" && "$(fails "$raw" "$op" "$threshold")" == true && "$(fails "$judged" "$op" "$threshold")" == false ]]; then
    issues=$(jq -c --argjson a "$KNOWN_ACTIVE" "[$known_path | select((.count // .session_seconds // 0) > 0)] | map(.issue as \$i | {issue: \$i, state: ([\$a[] | select(.issue == \$i) | .state] | first // \"open\")}) | unique" "$OUTPUT")
    known_failure "$label" "$id" "$raw" "$issues" "$judged without them"
  fi
}

# Standard thresholds
check_threshold "Fleet Server CPU avg"     '.fleet_server.cpu_utilization.Average'        lt 80
check_threshold "Fleet Server Memory avg"  '.fleet_server.memory_utilization.Average'     lt 80
check_threshold "RDS Writer CPU avg"       '.rds_writer.cpu_utilization.Average'          lt 80 writer_cpu_avg
check_threshold "RDS Writer CPU max"       '.rds_writer.cpu_utilization.Maximum'          lt 95 writer_cpu_max
# lt2 over 7 days (incidents left out): 0 deadlocks in 148 of 159 hours, 1 in the rest.
check_threshold "RDS Writer deadlocks per hour" '.rds_writer.deadlocks_per_hour'          lt 5 deadlocks
# Saved runs sat at 0 errors through 4.92; steady runs since log up to ~250 per 4 hours, and lt2
# up to 183 outside its Redis pool bursts (fleetdm/fleet#56357, 1,000-6,600 errors in a minute).
# 1,000 fails the runs that were abnormal: 4.86's baseline, MDM profile storms, a push storm.
check_judged "Fleet server errors per 4 h" '.fleet_server_errors.errors_per_4h' '.fleet_server_errors.judged_per_4h' \
  lt 1000 fleet_errors '.fleet_server_errors.known[]?' 
# Durations need per-second data: a minute's average can't tell 6 s at 5 sessions from
# 60 s at 0.5. Minute data (windows over 6 hours) is shown, and warns, but isn't judged.
lock_res=$(jq -r '.rds_writer_extended.row_lock_waits.resolution_seconds // empty' "$OUTPUT")
if [[ "$lock_res" == 1 ]]; then
  CHECK_INCOMPLETE=$(jq -r '.rds_writer_extended.row_lock_waits.failed_requests // empty | "\(.) Performance Insights requests failed"' "$OUTPUT")
  # Provisional: calibrate on the next load test with Performance Insights.
  check_judged "RDS Writer longest row-lock stall (s)" '.rds_writer_extended.row_lock_waits.longest_stall_seconds' \
    '.rds_writer_extended.row_lock_waits.judged.longest_stall_seconds' lt 30 row_lock_stall '.rds_writer_extended.row_lock_waits.known[]?'
  # InnoDB gives up on a lock wait after 50 s (innodb_lock_wait_timeout).
  check_judged "RDS Writer longest row-lock wait (s)" '.rds_writer_extended.row_lock_waits.longest_wait_seconds' \
    '.rds_writer_extended.row_lock_waits.judged.longest_wait_seconds' lt 30 row_lock_wait '.rds_writer_extended.row_lock_waits.known[]?'
  CHECK_INCOMPLETE=""
elif [[ -n "$lock_res" ]]; then
  for f in stall wait; do
    v=$(jq -r --arg f "longest_${f}_seconds" '.rds_writer_extended.row_lock_waits | .judged[$f] // .[$f] // empty' "$OUTPUT")
    if [[ -n "$v" && "$(fails "$v" lt 30)" == true ]]; then
      warn "RDS Writer longest row-lock $f ≈ $v s from ${lock_res}-second averages, so it isn't judged (per-second data covers windows up to 6 hours)"
    fi
  done
fi
check_threshold "Redis CPU avg"            '.redis[0].cpu_utilization.Average'            lt 80
check_threshold "Redis Memory avg"         '.redis[0].memory_utilization.Average'         lt 70
check_threshold "Loadtest CPU avg"         '.loadtest_containers.cpu_utilization.Average'  lt 90
check_threshold "Loadtest Memory avg"      '.loadtest_containers.memory_utilization.Average' lt 90

# apns-mock — no-ops when the service was not deployed (check_threshold skips nulls).
# Memory is held tighter than the loadtest containers: GOMEMLIMIT sits at 90% of the
# task limit, and an OOM kill drops every open SSE stream at once.
check_threshold "apns-mock CPU avg"        '.apns_mock.cpu_utilization.Average'            lt 90
check_threshold "apns-mock Memory avg"     '.apns_mock.memory_utilization.Average'         lt 80

# The service-wide averages above hide a single saturated container, which is
# the failure that actually matters: it drops every SSE stream it was holding.
check_threshold "apns-mock hottest task CPU"    '.apns_mock.per_task.cpu.max_pct'          lt 95
check_threshold "apns-mock hottest task Memory" '.apns_mock.per_task.memory.max_pct'       lt 90
check_threshold "apns-mock Abnormal Stops"      '.apns_mock.container_health.abnormal_stops'   eq 0
check_threshold "apns-mock Start Spread (min)"  '.apns_mock.container_health.start_spread_min' lt 10

# The mock's dedicated Redis. An eviction is a pending push dropped before its
# device reconnected, so it is never acceptable.
check_threshold "apns-mock Redis CPU avg"    '.apns_mock_redis[0].cpu_utilization.Average'    lt 80
check_threshold "apns-mock Redis Memory avg" '.apns_mock_redis[0].memory_utilization.Average' lt 70
check_threshold "apns-mock Redis Evictions"  '.apns_mock_redis[0].evictions.Sum'              eq 0

# Check each reader
for reader_label in $(jq -r '.rds_readers[].instance // empty' "$OUTPUT" 2>/dev/null); do
  check_threshold "RDS $reader_label CPU avg" \
    ".rds_readers[] | select(.instance==\"$reader_label\") | .cpu_utilization.Average" lt 90
  check_threshold "RDS $reader_label IOPS Utilization" \
    ".rds_readers_extended[] | select(.instance==\"$reader_label\") | .iops_utilization.utilization_pct" lt 80
done

check_threshold "apns-mock Errors"         '.apns_mock_errors.error_count' eq 0
check_threshold "IOPS Utilization"         '.rds_writer_extended.iops_utilization.utilization_pct' lt 80
check_threshold "Container Abnormal Stops"  '.container_health.abnormal_stops' eq 0 abnormal_stops
check_threshold "Fleet Server Abnormal Stops" '.container_health.fleet_abnormal_stops' eq 0 fleet_abnormal_stops
check_threshold "Failed Health Check Events" '.container_health.failed_health_checks' eq 0 failed_health_checks
# fleetdm/fleet#51086's loop cost thousands of dollars a day. Provisional.
check_threshold "Installer re-downloads, est. CDN USD/day" '.egress.est_cdn_cost.repeats_usd_per_day' lt 50 installer_redownloads
check_threshold "Placement Failure Events"  '.container_health.unable_to_place' eq 0

# Outages: these come from CloudWatch, so they still work for past windows and torn-down
# instances, after ECS has forgotten the stopped tasks.
check_threshold "Fleet tasks below desired (min)"        '.fleet_server.task_availability.below_desired_minutes' eq 0 fleet_tasks_below_desired
check_threshold "osquery-perf tasks below desired (min)" '.loadtest_containers.task_availability.below_desired_minutes' eq 0 osquery_perf_tasks_below_desired
check_threshold "Fleet hottest task Memory"  '.fleet_server.per_task.memory.max_pct' lt 90 fleet_hottest_memory
check_threshold "Fleet hottest task CPU"     '.fleet_server.per_task.cpu.max_pct'    lt 95 fleet_hottest_cpu
# Runs from before the all-load-balancer totals fall back to the busiest one's. When a request
# behind a total failed, the total is unknown and what the other requests counted is a lower bound.
# alb_incomplete <counter>...: the failed requests among these counters, as a CHECK_INCOMPLETE reason.
alb_incomplete() {
  jq -r --arg keys "$*" '[.alb.failed_requests[]? | select(split(" ") | last | IN($keys | split(" ")[]))]
    | if . == [] then empty else "CloudWatch requests failed (\(join(", ")))" end' "$OUTPUT"
}
CHECK_INCOMPLETE=$(alb_incomplete http_5xx elb_5xx)
check_threshold "ALB 5xx per hour (all load balancers)" \
  'if .alb | has("http_5xx_per_hour_all") then .alb.http_5xx_per_hour_all // .alb.http_5xx_per_hour_all_at_least else .alb.http_5xx_per_hour end' lt 60 alb_5xx
CHECK_INCOMPLETE=$(alb_incomplete rejected)
check_threshold "ALB Rejected Connections (all)" \
  'if .alb | has("rejected_connections_all") then .alb.rejected_connections_all // .alb.rejected_connections_all_at_least else .alb.rejected_connections.Sum end' eq 0 alb_rejected
CHECK_INCOMPLETE=""
for reader_label in $(jq -r '.rds_readers_extended[].instance // empty' "$OUTPUT" 2>/dev/null); do
  check_threshold "RDS $reader_label Replica Lag max (ms)" \
    ".rds_readers_extended[] | select(.instance==\"$reader_label\") | .aurora_replica_lag.Maximum" lt 1000 replica_lag
done

# Data coverage: if key metrics only have datapoints for part of the window,
# the averages above are misleading (e.g. interval longer than the test ran).
check_threshold "Fleet Server CPU data coverage" '.fleet_server.cpu_utilization.data_coverage' ge 0.9
check_threshold "RDS Writer CPU data coverage"   '.rds_writer.cpu_utilization.data_coverage' ge 0.9
check_threshold "ALB Requests data coverage"     '.alb.request_count.data_coverage' ge 0.9

# Threads running vs vCPU count — dynamic threshold per instance
# Average active sessions should be <= vCPUs. Above that means CPU saturation.
writer_vcpus=$(jq -r '.rds_writer_extended.threads_running.vcpus // 0' "$OUTPUT")
if [[ "$writer_vcpus" -gt 0 ]]; then
  check_threshold "RDS Writer Threads Running (vCPUs=$writer_vcpus)" \
    '.rds_writer_extended.threads_running.average' lt "$writer_vcpus" writer_threads_running
fi

for reader_label in $(jq -r '.rds_readers_extended[].instance // empty' "$OUTPUT" 2>/dev/null); do
  reader_vcpus=$(jq -r --arg i "$reader_label" '.rds_readers_extended[] | select(.instance==$i) | .threads_running.vcpus // 0' "$OUTPUT")
  if [[ "$reader_vcpus" -gt 0 ]]; then
    check_threshold "RDS $reader_label Threads Running (vCPUs=$reader_vcpus)" \
      ".rds_readers_extended[] | select(.instance==\"$reader_label\") | .threads_running.average" lt "$reader_vcpus"
  fi
done

# Any Fleet server error warns: the goal is 0. 1,000 or more per 4 hours fails (above).
# Errors a known issue covers don't warn either (judged_count is what's left).
errs_n=$(jq -r '.fleet_server_errors.judged_count // .fleet_server_errors.error_count // empty' "$OUTPUT")
errs_4h=$(jq -r '.fleet_server_errors.judged_per_4h // .fleet_server_errors.errors_per_4h // empty' "$OUTPUT")
if [[ -n "$errs_n" && -n "$errs_4h" ]] && awk -v n="$errs_n" -v v="$errs_4h" 'BEGIN { exit !(n > 0 && v < 1000) }'; then
  warn "Fleet server errors = $errs_n ($errs_4h per 4 h$(jq -r 'if .fleet_server_errors.judged_count != null then " not covered by a known issue" else "" end' "$OUTPUT"); the goal is 0, 1,000 per 4 h fails; messages under Fleet Errors above)"
fi

# Cron: a job over 10 minutes in a schedule that runs hourly or more often
# (unfinished_s counts: a job still running at the window end). Whole runs are
# checked only for schedules without per-job data (no debug logging).
cron_warns=$(jq -r "$JQ_FMT_DUR"'
  def eff: [.max_s, .unfinished_s] | map(. // 0) | max;
  def took: (eff | fmt_d) + (if (.unfinished_s // 0) > (.max_s // 0) then "+ (still running at window end)" else "" end);
  (.cron_jobs // {}) as $jobs
  | (.cron_schedules // {}) | to_entries[] | .key as $s | .value.interval_s as $iv
  | select($iv != null and $iv <= 3660)
  | if ($jobs[$s] // {} | length) > 0 then
      $jobs[$s] | to_entries[] | select(.value | eff > 600)
      | "Cron job \($s)/\(.key) took \(.value | took) (schedule runs every \($iv | fmt_iv); expected < 10m)"
    else
      select(.value | eff > 600)
      | "Cron run \($s) took \(.value | took) (schedule runs every \($iv | fmt_iv); expected < 10m)"
    end' "$OUTPUT") || {
  echo "Warning: cron threshold checks skipped: jq failed (error above)." >&2
  cron_warns=""
}
while IFS= read -r cron_warn; do
  [[ -z "$cron_warn" ]] && continue
  warn "$cron_warn"
done <<< "$cron_warns"

if [[ $ALERT_COUNT -eq 0 && $WARN_COUNT -eq 0 ]]; then
  echo "  ✅ All metrics within expected thresholds"
elif [[ $WARN_COUNT -eq 0 ]]; then
  echo ""
  printf "  ⚠ %d alert(s) detected\n" "$ALERT_COUNT"
else
  echo ""
  printf "  ⚠ %d alert(s), %d warning(s) detected\n" "$ALERT_COUNT" "$WARN_COUNT"
fi
echo '```'
echo ""
echo "## Verdict"
echo ""
if [[ $ALERT_COUNT -eq 0 ]]; then
  echo "**PASS**: every threshold held."
else
  echo "**FAIL**: $ALERT_COUNT threshold(s) failed:"
  echo ""
  jq -r -s '.[] | "- \(.check) = \(.value)"' "$ALERTS_FILE"
fi
if [[ $WARN_COUNT -gt 0 ]]; then
  echo ""
  echo "Warnings (not part of the verdict):"
  echo ""
  jq -r -s '.[] | "- " + .' "$WARNS_FILE"
fi
if [[ -s "$KNOWN_FAILS_FILE" || "$KNOWN_ACTIVE" != "[]" || "$KNOWN_CLOSED" != "[]" ]]; then
  echo ""
  echo "## Known issues"
  echo ""
  if [[ -s "$KNOWN_FAILS_FILE" ]]; then
    echo "Failed, but filed and open, so not part of the verdict:"
    echo ""
    jq -r -s '.[] | "- \(.label) = \(.value): \(.issues | map(.issue + (if .state == "unchecked" then " (state not checked)" else "" end)) | join(", ")) (\(.absorbed))"' "$KNOWN_FAILS_FILE"
    echo ""
  fi
  jq -r '[.fleet_server_errors.known[]? | select((.count // 0) > 0) | "- \(.issue): \(.count) Fleet errors matching /\(.match)/ set apart"]
    + [.rds_writer_extended.row_lock_waits.known[]? | select(.session_seconds > 0) | "- \(.issue): \(.session_seconds) session-seconds of row-lock waits by \(.statements | join("; ")) set apart"]
    | .[]' "$OUTPUT"
  echo "$KNOWN_CLOSED" | jq -r '.[] | "- \(.issue) closed \(.closed_at[0:10])\(if .milestone then " (milestone \(.milestone))" else "" end): \(.check) re-enabled. Remove the entry from known-issues.json. An instance on a build without the fix still fails it."'
  if [[ "$(echo "$KNOWN_ACTIVE" | jq '[.[] | select(.state == "unchecked")] | length')" -gt 0 ]]; then
    echo "- GitHub wasn't reachable: $(echo "$KNOWN_ACTIVE" | jq -r '[.[] | select(.state == "unchecked") | .issue] | unique | join(", ")') counted as open without checking."
  fi
fi
if [[ "$ECS_LIVE" == false ]]; then
  echo ""
  echo "_Collected after teardown: stopped tasks, service events and task uptime come only from the live ECS API, so they aren't checked._"
fi
} | tee "$MD_OUTPUT"

# The threshold checks ran in the pipeline's subshell, so the verdict comes back from the file.
VERDICT_ALERTS=$(jq -s '.' "$ALERTS_FILE")
VERDICT_WARNS=$(jq -s '.' "$WARNS_FILE")
VERDICT_KNOWN=$(jq -s '.' "$KNOWN_FAILS_FILE")
rm -f "$ALERTS_FILE" "$WARNS_FILE" "$KNOWN_FAILS_FILE"
jq --argjson alerts "$VERDICT_ALERTS" --argjson warns "$VERDICT_WARNS" --argjson live "$ECS_LIVE" \
  --argjson known "$VERDICT_KNOWN" --argjson closed "$KNOWN_CLOSED" --argjson active "$KNOWN_ACTIVE" \
  '. + {verdict: {result: (if ($alerts | length) == 0 then "pass" else "fail" end), failed_checks: $alerts,
    known_failures: $known,
    reenabled: [$closed[] | {issue, check, closed_at, milestone}],
    known_issues_unchecked: ([$active[] | select(.state == "unchecked") | .issue] | unique),
    warnings: $warns, ecs_api: $live}}' \
  "$OUTPUT" > "$OUTPUT.tmp" && mv "$OUTPUT.tmp" "$OUTPUT"

# --notify-url-env: post the verdict to a webhook ({"text": ...}: Slack incoming webhook or a
# Workflow webhook with a "text" variable).
if [[ -n "$NOTIFY_ENV" ]]; then
  notify_url="${!NOTIFY_ENV:-}"
  if [[ -z "$notify_url" ]]; then
    echo "Warning: --notify-url-env $NOTIFY_ENV is empty; nothing posted." >&2
  else
    notify_body=$(jq -c '
      def link: "<https://github.com/" + (split("#") | .[0]) + "/issues/" + (split("#") | .[1]) + "|" + . + ">";
      .verdict as $v | .metadata as $m
      | ("Load test metrics: *" + $m.workspace + "*, " + $m.time_window.start + " → " + $m.time_window.end + " (" + $m.interval + "): *" + ($v.result | ascii_upcase) + "*"
         + (if ($v.known_failures | length) > 0 and $v.result == "pass" then " with known failures" else "" end)
         + (if ($v.failed_checks | length) > 0 then "\nFailed:\n" + ([$v.failed_checks[] | "• \(.check) = \(.value)"] | join("\n")) else "" end)
         + (if ($v.known_failures | length) > 0 then "\nKnown (filed, not failing the run):\n" + ([$v.known_failures[] | "• \(.label) = \(.value): " + ([.issues[].issue | link] | join(", "))] | join("\n")) else "" end)
         + (if ($v.reenabled | length) > 0 then "\nRe-enabled (issue closed, remove from known-issues.json):\n" + ([$v.reenabled[] | "• \(.check): " + (.issue | link) + " closed \(.closed_at[0:10])"] | join("\n")) else "" end)
         + (if ($v.known_issues_unchecked | length) > 0 then "\nIssue states not checked (GitHub unreachable): " + ($v.known_issues_unchecked | join(", ")) else "" end)
         + (if ($v.warnings | length) > 0 then "\nWarnings: \($v.warnings | length)" else "" end)) as $t
      | {text: $t}' "$OUTPUT")
    if curl -fsS -m 15 -H 'Content-Type: application/json' -d "$notify_body" "$notify_url" >/dev/null 2>&1; then
      echo "Verdict posted to the webhook in \$$NOTIFY_ENV."
    else
      echo "Warning: posting the verdict to the webhook in \$$NOTIFY_ENV failed." >&2
    fi
  fi
fi

echo ""
echo "Synopsis written to: $MD_OUTPUT"
if [[ "$(echo "$VERDICT_ALERTS" | jq 'length')" -gt 0 ]]; then
  exit 2
fi
