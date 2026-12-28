#!/usr/bin/env bash
#
# metrics.sh - Collect and compare load test metrics from menus.
#
# Usage:
#   ./metrics.sh            Menu
#   ./metrics.sh collect    Collect metrics from a load test
#   ./metrics.sh compare    Compare saved runs
#   ./metrics.sh show       Read a saved run's synopsis
#   ./metrics.sh dashboard  Open the dashboard
#
# Each flow ends in a plain collect-metrics.sh or compare-metrics.sh command, printed
# before it runs, so it can be rerun or scripted without the menus. Both scripts still
# take their usual flags. With fzf installed, lists can be filtered by typing, Tab picks
# several, and a preview shows each run's synopsis. Without fzf, or with
# METRICS_NO_FZF=1, lists are numbered.
#
# Required: jq. Collecting also needs aws cli v2, signed in (aws sso login).

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
cd "$SCRIPT_DIR"
REGION="${AWS_REGION:-us-east-2}"
CATEGORIES=(baseline migration mdm long-running ticket)

command -v jq >/dev/null 2>&1 || { echo "Error: jq is required." >&2; exit 1; }
USE_FZF=false
if [[ "${METRICS_NO_FZF:-}" != 1 ]] && command -v fzf >/dev/null 2>&1; then
  USE_FZF=true
fi

die() { echo "Error: $*" >&2; exit 1; }

# Prompts read the user's answers from fd 3, because the run pickers get their lists
# on stdin.
exec 3<&0

# ---------------------------------------------------------------------------
# Prompts
# ---------------------------------------------------------------------------

# ask <prompt> -> the answer (empty if none)
ask() {
  local answer=""
  read -r -p "$1 " answer <&3 || true
  echo "$answer"
}

# pick <prompt> <option...> -> the chosen option, empty if cancelled
pick() {
  local prompt="$1"
  shift
  if [[ "$USE_FZF" == true ]]; then
    printf '%s\n' "$@" | fzf --prompt="$prompt > " --height=~40% --reverse --no-multi | head -1 || true
    return
  fi
  local i=1 opt answer
  echo "$prompt" >&2
  for opt in "$@"; do
    printf '  %2d) %s\n' "$i" "$opt" >&2
    i=$((i + 1))
  done
  while :; do
    read -r -p "Choose 1-$#: " answer <&3 || return 0
    if [[ "$answer" =~ ^[0-9]+$ ]] && ((answer >= 1 && answer <= $#)); then
      echo "${!answer}"
      return
    fi
  done
}

# pick_runs <prompt> <multi: true|false>
# Reads "label<TAB>path" lines on stdin and echoes the chosen paths.
pick_runs() {
  local prompt="$1" multi="$2" lines
  lines=$(cat)
  [[ -z "$lines" ]] && return 0
  if [[ "$USE_FZF" == true ]]; then
    local opts=(--prompt="$prompt > " --height=~80% --reverse --delimiter=$'\t' --with-nth=1
      --preview="f={2}; sed -n '/^## Summary/,\$p' \"\${f%.json}.md\" 2>/dev/null || jq -C .metadata \"\$f\""
      --preview-window=down,60%,wrap)
    if [[ "$multi" == true ]]; then
      opts+=(--multi --header="Tab picks a run, Enter when done")
    fi
    echo "$lines" | fzf "${opts[@]}" | cut -f2 || true
    return
  fi
  local i=0 answer n
  echo "$prompt" >&2
  while IFS=$'\t' read -r label _; do
    i=$((i + 1))
    printf '  %3d) %s\n' "$i" "$label" >&2
  done <<<"$lines"
  if [[ "$multi" == true ]]; then
    answer=$(ask "Numbers, separated by spaces:")
  else
    answer=$(ask "Choose 1-$i:")
  fi
  for n in $answer; do
    [[ "$n" =~ ^[0-9]+$ ]] && ((n >= 1 && n <= i)) && echo "$lines" | sed -n "${n}p" | cut -f2
  done
  return 0
}

# show_cmd <arg...>: print a command the way it would be typed, quoting what needs it
show_cmd() {
  local a q="'"
  printf '\n  $'
  for a in "$@"; do
    if [[ "$a" =~ ^[A-Za-z0-9_./:=@#%+,-]+$ ]]; then
      printf ' %s' "$a"
    else
      printf " '%s'" "${a//$q/$q\\$q$q}"
    fi
  done
  printf '\n\n'
}

# page: page long output on a terminal, pass it through otherwise
page() {
  if [[ -t 1 ]]; then less -RFX; else cat; fi
}

# ---------------------------------------------------------------------------
# Saved runs
# ---------------------------------------------------------------------------

# runs_tsv <category|all>
# One line per saved run, newest window first: end, category, workspace, interval,
# verdict, note, path. The category is the runs/ subfolder ("other" for a run filed
# without one); the workspace comes from the run itself, since folder names vary.
runs_tsv() {
  local category="$1" files
  files=$(find runs -name '*.json' -not -name '.*' 2>/dev/null | sort)
  [[ -z "$files" ]] && return 0
  echo "$files" | tr '\n' '\0' | xargs -0 jq -r --arg cat "$category" '
    (input_filename | split("/")) as $p |
    (if ($p | length) > 3 then $p[1] else "other" end) as $c |
    select($cat == "all" or $c == $cat) |
    [((.metadata.time_window.end // .metadata.collected_at // "") | .[0:16] | sub("T"; " ")),
     $c, (.metadata.workspace // "?"), (.metadata.interval // "?"),
     ((.verdict.result // "") | ascii_upcase), ((.metadata.note // "") | .[0:70]),
     input_filename] | @tsv' 2>/dev/null | sort -r
}

# label_runs: raw TSV on stdin -> "label<TAB>path"
label_runs() {
  awk -F'\t' '{ printf "%-16s  %-12s  %-28s  %-5s  %-4s  %s\t%s\n", $1, $2, $3, $4, $5, $6, $7 }'
}

# newest_per_workspace: raw TSV on stdin (newest first) -> the newest run of each workspace
newest_per_workspace() {
  awk -F'\t' '!seen[$3]++'
}

# oldest_first <path...>: the paths ordered by window end, oldest first, as compare-metrics.sh expects
oldest_first() {
  local p
  for p in "$@"; do
    printf '%s\t%s\n' "$(jq -r '.metadata.time_window.end // .metadata.collected_at // ""' "$p")" "$p"
  done | sort | cut -f2
}

run_compare() {
  local files=()
  while IFS= read -r f; do
    [[ -n "$f" ]] && files+=("$f")
  done < <(oldest_first "$@")
  if [[ ${#files[@]} -lt 2 ]]; then
    echo "Pick at least two runs to compare." >&2
    return 1
  fi
  local cmd=(./compare-metrics.sh "${files[@]}")
  show_cmd "${cmd[@]}"
  "${cmd[@]}" 2>&1 | page
}

# ---------------------------------------------------------------------------
# Compare
# ---------------------------------------------------------------------------
compare_flow() {
  local category mode runs n chosen=()
  category=$(pick "Which runs" "${CATEGORIES[@]}" historical all)
  [[ -z "$category" ]] && return 0
  runs=$(runs_tsv "$category")
  [[ -z "$runs" ]] && { echo "No saved $category runs." >&2; return 0; }

  mode=$(pick "Compare" \
    "Newest run of the last 2 instances (release over release)" \
    "Newest run of the last few instances" \
    "Latest 2 runs, any instance (e.g. one instance week over week)" \
    "Pick runs")
  case "$mode" in
    "Newest run of the last 2"*)
      while IFS= read -r f; do chosen+=("$f"); done < <(echo "$runs" | newest_per_workspace | head -2 | cut -f7)
      ;;
    "Newest run of the last few"*)
      n=$(ask "How many instances? [4]")
      [[ "$n" =~ ^[0-9]+$ ]] || n=4
      while IFS= read -r f; do chosen+=("$f"); done < <(echo "$runs" | newest_per_workspace | head -"$n" | cut -f7)
      ;;
    "Latest 2 runs"*)
      while IFS= read -r f; do chosen+=("$f"); done < <(echo "$runs" | head -2 | cut -f7)
      ;;
    "Pick runs")
      while IFS= read -r f; do
        [[ -n "$f" ]] && chosen+=("$f")
      done < <(echo "$runs" | label_runs | pick_runs "Runs to compare" true)
      ;;
    *) return 0 ;;
  esac
  [[ ${#chosen[@]} -eq 0 ]] && return 0
  run_compare "${chosen[@]}"
}

# ---------------------------------------------------------------------------
# Show
# ---------------------------------------------------------------------------
show_flow() {
  local category f
  category=$(pick "Which runs" "${CATEGORIES[@]}" historical all)
  [[ -z "$category" ]] && return 0
  f=$(runs_tsv "$category" | label_runs | pick_runs "Run" false | head -1)
  [[ -z "$f" ]] && return 0
  if [[ -f "${f%.json}.md" ]]; then
    page <"${f%.json}.md"
  else
    jq . "$f" | page
  fi
}

# ---------------------------------------------------------------------------
# Collect
# ---------------------------------------------------------------------------

# to_epoch <UTC timestamp>
to_epoch() {
  if [[ "$(uname)" == "Darwin" ]]; then
    date -j -u -f "%Y-%m-%dT%H:%M:%SZ" "$1" +%s 2>/dev/null
  else
    date -u -d "$1" +%s 2>/dev/null
  fi
}

# to_iso <epoch>
to_iso() {
  if [[ "$(uname)" == "Darwin" ]]; then
    date -u -r "$1" +"%Y-%m-%dT%H:%M:%SZ"
  else
    date -u -d "@$1" +"%Y-%m-%dT%H:%M:%SZ"
  fi
}

# parse_when <text> -> epoch. Accepts a UTC timestamp, "90m ago", "2h ago" or "now".
parse_when() {
  local text="$1" now
  now=$(date -u +%s)
  if [[ "$text" == "" || "$text" == "now" ]]; then
    echo "$now"
  elif [[ "$text" =~ ^([0-9]+)\ ?([mh])(\ ago)?$ ]]; then
    case "${BASH_REMATCH[2]}" in
      m) echo $((now - BASH_REMATCH[1] * 60)) ;;
      h) echo $((now - BASH_REMATCH[1] * 3600)) ;;
    esac
  elif [[ "$text" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]]; then
    to_epoch "$text"
  fi
}

# interval_label <seconds> -> "3h" or "95m"
interval_label() {
  local mins=$(($1 / 60))
  if ((mins % 60 == 0)); then echo "$((mins / 60))h"; else echo "${mins}m"; fi
}

# cw_epoch <CLI timestamp>: the CLI prints timestamps with a local offset ("...-06:00").
cw_epoch() {
  if [[ "$(uname)" == "Darwin" ]]; then
    date -j -f "%Y-%m-%dT%H:%M:%S%z" "$(echo "$1" | sed -E 's/\.[0-9]+//; s/([+-][0-9]{2}):([0-9]{2})$/\1\2/; s/Z$/+0000/')" +%s 2>/dev/null
  else
    date -d "$1" +%s 2>/dev/null
  fi
}

# last_datapoint <cluster> <start epoch> <end epoch> <period> -> epoch of the last datapoint
last_datapoint() {
  local t
  t=$(aws cloudwatch get-metric-statistics --namespace ECS/ContainerInsights --metric-name DesiredTaskCount \
    --dimensions Name=ClusterName,Value="$1" Name=ServiceName,Value=fleet \
    --start-time "$(to_iso "$2")" --end-time "$(to_iso "$3")" \
    --period "$4" --statistics Maximum --region "$REGION" --output json 2>/dev/null \
    | jq -r '[.Datapoints[].Timestamp] | max // empty' || true)
  [[ -n "$t" ]] && cw_epoch "$t"
}

# last_seen <workspace> -> epoch of the instance's last minute of data in the past 15 days.
# Hourly first (a request is capped at 1,440 points), then minutes within that hour.
last_seen() {
  local cluster hour now
  now=$(date -u +%s)
  for cluster in "fleet-$1" "fleet-$1-backend"; do
    hour=$(last_datapoint "$cluster" $((now - 15 * 86400)) "$now" 3600)
    if [[ -n "$hour" ]]; then
      last_datapoint "$cluster" "$hour" $((hour + 3600)) 60
      return
    fi
  done
}

collect_flow() {
  command -v aws >/dev/null 2>&1 || die "aws cli v2 is required to collect."
  aws sts get-caller-identity --region "$REGION" >/dev/null 2>&1 || die "AWS isn't signed in. Run: aws sso login"

  echo "Looking for load tests..." >&2
  local live gone="" options=() choice ws state
  live=$(aws ecs list-clusters --region "$REGION" --output json 2>/dev/null \
    | jq -r '.clusterArns[] | split("/") | last' | sed -n 's/^fleet-//p' | sed 's/-backend$//' | sort -u || true)
  # Torn-down instances still have CloudWatch metrics for about two weeks.
  gone=$(aws cloudwatch list-metrics --namespace ECS/ContainerInsights --metric-name DesiredTaskCount \
    --dimensions Name=ServiceName,Value=fleet --region "$REGION" --output json 2>/dev/null \
    | jq -r '[.Metrics[].Dimensions[] | select(.Name == "ClusterName") | .Value] | unique | .[]' \
    | sed -n 's/^fleet-//p' | sed 's/-backend$//' | sort -u || true)
  for ws in $live; do options+=("$ws  (running)"); done
  for ws in $gone; do
    echo "$live" | grep -qxF "$ws" || options+=("$ws  (torn down, CloudWatch only)")
  done
  options+=("Type a workspace name")
  choice=$(pick "Load test" "${options[@]}")
  [[ -z "$choice" ]] && return 0
  if [[ "$choice" == "Type a workspace name" ]]; then
    ws=$(ask "Workspace:")
    state="unknown"
  else
    ws="${choice%%  *}"
    state="${choice#*  (}"
    state="${state%%)*}"
    state="${state%%,*}"
  fi
  [[ "$ws" =~ ^[A-Za-z0-9][A-Za-z0-9_-]*$ ]] || die "Not a workspace name: '$ws'"

  # Window
  local window_opts=() window end_epoch start_epoch base
  base=$(date -u +%s)
  if [[ "$state" == "torn down" ]]; then
    base=$(last_seen "$ws")
    [[ -z "$base" ]] && die "No CloudWatch data for $ws in the past 15 days."
    echo "  $ws last reported at $(to_iso "$base")." >&2
    window_opts=("Last hour before teardown" "Last 3 hours before teardown" "Last 24 hours before teardown")
  else
    window_opts=("Last hour" "Last 3 hours" "Last 6 hours" "Last 24 hours")
    [[ "$state" == "running" ]] && window_opts+=("Since the last Fleet deploy")
  fi
  window_opts+=("Custom start and end")
  window=$(pick "Window" "${window_opts[@]}")
  end_epoch="$base"
  case "$window" in
    "Last hour"*) start_epoch=$((base - 3600)) ;;
    "Last 3 hours"*) start_epoch=$((base - 3 * 3600)) ;;
    "Last 6 hours"*) start_epoch=$((base - 6 * 3600)) ;;
    "Last 24 hours"*) start_epoch=$((base - 24 * 3600)) ;;
    "Since the last Fleet deploy")
      local cluster deployed
      cluster=$(aws ecs list-clusters --region "$REGION" --output json \
        | jq -r --arg a "fleet-$ws" --arg b "fleet-$ws-backend" '.clusterArns[] | split("/") | last | select(. == $a or . == $b)' | head -1)
      deployed=$(aws ecs describe-services --cluster "$cluster" --services fleet --region "$REGION" \
        --query 'services[0].deployments[?status==`PRIMARY`].createdAt | [0]' --output text 2>/dev/null || true)
      [[ -z "$deployed" || "$deployed" == "None" ]] && die "Couldn't find the last Fleet deploy on $cluster."
      start_epoch=$(echo "$deployed" | cut -d. -f1)
      [[ "$start_epoch" =~ ^[0-9]+$ ]] || start_epoch=$(date -j -f "%Y-%m-%dT%H:%M:%S" "${deployed:0:19}" +%s 2>/dev/null || date -d "$deployed" +%s)
      ;;
    "Custom start and end")
      start_epoch=$(parse_when "$(ask "Start (UTC like 2026-11-05T01:57:00Z, or '90m ago'):")")
      end_epoch=$(parse_when "$(ask "End (Enter for now; same formats):")")
      [[ -z "$start_epoch" || -z "$end_epoch" ]] && die "Couldn't read that time."
      ;;
    *) return 0 ;;
  esac
  local seconds=$(((end_epoch - start_epoch) / 60 * 60))
  ((seconds >= 60)) || die "The window must be at least a minute."

  # Category: asked, never guessed from the name.
  local category note issue
  category=$(pick "Category (files the run under runs/<category>/)" "${CATEGORIES[@]}")
  [[ -z "$category" ]] && return 0
  if [[ "$category" == "ticket" ]]; then
    issue=$(ask "Issue or PR (e.g. fleetdm/fleet#54925):")
    [[ -z "$issue" ]] && die "A ticket run needs the issue it's for."
  fi
  note=$(ask "Note (what the window covers; Enter to skip):")
  [[ -n "${issue:-}" ]] && note="${issue}${note:+: $note}"

  local cmd=(./collect-metrics.sh --workspace "$ws" --region "$REGION")
  # A window with a fixed start keeps it, however long the prompts below take.
  case "$window" in
    "Since the last Fleet deploy" | "Custom start and end") cmd+=(--from "$(to_iso "$start_epoch")") ;;
    *) cmd+=(--interval "$(interval_label "$seconds")") ;;
  esac
  # A window ending now needs no --end, which keeps the command short and rerunnable. A custom
  # window keeps the end it was given.
  if [[ "$window" == "Custom start and end" ]] || ((end_epoch < $(date -u +%s) - 60)); then
    cmd+=(--end "$(to_iso "$end_epoch")")
  fi
  cmd+=(--category "$category")
  [[ -n "$note" ]] && cmd+=(--note "$note")
  show_cmd "${cmd[@]}"
  [[ "$(ask "Run it? [Y/n]")" =~ ^[Nn] ]] && return 0

  local log status=0 out
  log=$(mktemp)
  "${cmd[@]}" 2>&1 | tee "$log" || status=$?
  out=$(sed -n 's/^Done! Metrics written to: //p' "$log" | tail -1)
  rm -f "$log"
  # The collector exits 2 on a failed verdict, 1 on an error; `collect` passes it on to its caller.
  [[ -z "$out" ]] && return "$status"
  out="${out#"$SCRIPT_DIR"/}"

  if [[ "$(ask "Compare it with an earlier $category run? [y/N]")" =~ ^[Yy] ]]; then
    local earlier
    earlier=$(runs_tsv "$category" | awk -F'\t' -v me="$out" '$7 != me' | label_runs \
      | pick_runs "Earlier run" false | head -1)
    [[ -n "$earlier" ]] && run_compare "$earlier" "$out"
  fi
  return "$status"
}

dashboard_flow() {
  local opener=xdg-open
  [[ "$(uname)" == "Darwin" ]] && opener=open
  echo "Opening dashboard.html. Drop the runs/ folder onto the page to load every run." >&2
  "$opener" "$SCRIPT_DIR/dashboard.html"
}

# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------
case "${1:-}" in
  collect) collect_flow ;;
  compare) compare_flow ;;
  show) show_flow ;;
  dashboard) dashboard_flow ;;
  -h | --help) sed -n '3,/^# Required/p' "$0" | sed 's/^# \{0,1\}//' ;;
  "")
    while :; do
      choice=$(pick "Load test metrics" "Collect metrics from a load test" "Compare saved runs" "Read a saved run" \
        "Open the dashboard" "Quit")
      case "$choice" in
        Collect*) collect_flow || true ;;
        Compare*) compare_flow ;;
        Read*) show_flow ;;
        Open*) dashboard_flow ;;
        *) break ;;
      esac
      echo ""
    done
    ;;
  *) die "Unknown command '$1'. Use collect, compare, show, dashboard, or no argument for the menu." ;;
esac
