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

command_b64=$(base64 <<'EOF' | tr -d '\n'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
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
)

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

uuids=$(jq -c '[.[].uuid]' <<<"$targets")
api -X POST -H "Content-Type: application/json" \
  -d "$(jq -n --arg cmd "$command_b64" --argjson uuids "$uuids" '{command: $cmd, host_uuids: $uuids}')" \
  "$FLEET_URL/api/v1/fleet/commands/run" >/dev/null
echo "Sent the fleetd install command to $(jq length <<<"$targets") host(s)."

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
