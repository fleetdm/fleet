#!/bin/bash
# Script used in this guide: https://fleetdm.com/guides/reinstall-fleetd-on-hosts-that-stop-reporting
# Finds macOS hosts that still check in over MDM but whose fleetd hasn't reported for
# STALE_DAYS, then sends each one an InstallEnterpriseApplication command for fleetd.
# Set RESEND_FLEETD_PROFILE=true if mdm.apple_one_time_enroll_secrets is on, so each host
# also gets a new one-time enroll secret. Set DRY_RUN=true to list hosts without sending
# anything. Needs curl and jq.
set -euo pipefail

FLEET_URL="${FLEET_URL:?Set FLEET_URL, for example https://fleet.example.com}"
FLEET_API_TOKEN="${FLEET_API_TOKEN:?Set FLEET_API_TOKEN}"
STALE_DAYS="${STALE_DAYS:-7}"
# MDM check-ins newer than this mean the Mac is on and managed, so fleetd is the problem.
MDM_RECENT_DAYS="${MDM_RECENT_DAYS:-1}"
RESEND_FLEETD_PROFILE="${RESEND_FLEETD_PROFILE:-false}"
DRY_RUN="${DRY_RUN:-false}"

api() {
  curl -fsS --connect-timeout 10 --max-time 120 \
    -H "Authorization: Bearer $FLEET_API_TOKEN" "$@"
}

# Each enqueue needs its own CommandUUID, or Fleet rejects the command.
install_command() {
  cat <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CommandUUID</key>
  <string>$1</string>
  <key>Command</key>
  <dict>
    <key>ManifestURL</key>
    <string>https://download.fleetdm.com/stable/fleetd-base-manifest.plist</string>
    <key>RequestType</key>
    <string>InstallEnterpriseApplication</string>
  </dict>
</dict>
</plist>
EOF
}

new_uuid() {
  if command -v uuidgen >/dev/null; then uuidgen; else cat /proc/sys/kernel/random/uuid; fi
}

now=$(date +%s)
page=0
targets="[]"
while :; do
  batch=$(api "$FLEET_URL/api/v1/fleet/hosts?per_page=500&page=$page" | jq '.hosts')
  [ "$(jq length <<<"$batch")" -eq 0 ] && break
  # Fleet's timestamps can include fractional seconds, which fromdateiso8601 rejects.
  found=$(jq --argjson now "$now" --argjson stale "$((STALE_DAYS * 86400))" \
    --argjson recent "$((MDM_RECENT_DAYS * 86400))" '
    def epoch: if . == null then 0 else sub("\\.[0-9]+"; "") | fromdateiso8601 end;
    [.[] | select(.platform == "darwin")
         | select(($now - (.seen_time | epoch)) > $stale)
         | select(($now - (.last_mdm_checked_in_at | epoch)) < $recent)
         | {id, uuid, display_name}]' <<<"$batch")
  targets=$(jq -s 'add' <(echo "$targets") <(echo "$found"))
  page=$((page + 1))
done

if [ "$(jq length <<<"$targets")" -eq 0 ]; then
  echo "No macOS hosts with a missing fleetd."
  exit 0
fi

jq -r '.[] | "fleetd missing: \(.display_name) (host ID \(.id))"' <<<"$targets"
[ "$DRY_RUN" = "true" ] && exit 0

total=$(jq length <<<"$targets")
batch_size=500
failed_total=0
for ((start = 0; start < total; start += batch_size)); do
  command_uuid=$(new_uuid)
  command_b64=$(install_command "$command_uuid" | base64 | tr -d '\n')
  echo "Sending the fleetd install command (command UUID $command_uuid)."
  # Send the body on stdin so a large host list doesn't hit the argument size limit.
  if ! result=$(jq -c --arg cmd "$command_b64" --argjson start "$start" --argjson size "$batch_size" \
    '{command: $cmd, host_uuids: [.[$start:$start + $size][].uuid]}' <<<"$targets" |
    api -X POST -H "Content-Type: application/json" --data-binary @- \
      "$FLEET_URL/api/v1/fleet/commands/run"); then
    # Fleet returns an error when every push fails, but the command is still queued.
    echo "The request failed, but Fleet might have queued the command anyway. Check with" \
      "'fleetctl get mdm-command-results --id=$command_uuid' before you run this script again." >&2
    exit 1
  fi
  # Fleet returns success when push delivery fails for only some hosts. The command stays
  # queued for those hosts, so don't resend it. They get it at their next MDM check-in.
  failed=$(jq -c '.failed_uuids // []' <<<"$result")
  jq -r --argjson failed "$failed" \
    '.[] | select(.uuid | IN($failed[])) | "Push notification failed: \(.display_name) (host ID \(.id))"' \
    <<<"$targets" >&2
  failed_total=$((failed_total + $(jq length <<<"$failed")))
done
echo "Queued the fleetd install command for $total host(s)."
if [ "$failed_total" -gt 0 ]; then
  echo "$failed_total host(s) didn't get a push notification and will get the command at their next MDM check-in." >&2
fi

if [ "$RESEND_FLEETD_PROFILE" = "true" ]; then
  for id in $(jq -r '.[].id' <<<"$targets"); do
    profile_uuid=$(api "$FLEET_URL/api/v1/fleet/hosts/$id" |
      jq -r '.host.mdm.profiles[]? | select(.name == "Fleetd configuration") | .profile_uuid')
    if [ -z "$profile_uuid" ]; then
      echo "Host ID $id has no Fleetd configuration profile, skipping the resend." >&2
      continue
    fi
    api -X POST "$FLEET_URL/api/v1/fleet/hosts/$id/configuration_profiles/$profile_uuid/resend" >/dev/null
    echo "Resent the Fleetd configuration profile to host ID $id."
  done
fi
