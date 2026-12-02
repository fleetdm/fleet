#!/bin/bash

quit_app() {
  b="$1"
  # try a friendly quit if a GUI user is active
  app_running=$(osascript -e 'on run argv' -e 'return application id (item 1 of argv) is running' -e 'end run' -- "$b" 2>/dev/null)
  if [ "$app_running" = "true" ]; then
    cu="$(stat -f "%Su" /dev/console 2>/dev/null || true)"
    if [ "$(id -u)" -ne 0 ] || [ "$cu" != "root" ]; then
      i=0
      while [ "$i" -lt 10 ]; do
        osascript -e 'on run argv' -e 'tell application id (item 1 of argv) to quit' -e 'end run' -- "$b" >/dev/null 2>&1 || true
        sleep 1
        if still_running=$(osascript -e 'on run argv' -e 'return application id (item 1 of argv) is running' -e 'end run' -- "$b" 2>/dev/null) && [ "$still_running" = "false" ]; then break; fi
        i=$((i+1))
      done
    fi
  fi
}

# hard stop anything still running from an app bundle removed below
kill_app_at_path() {
  pattern="^$1/Contents/"
  pgrep -f "$pattern" >/dev/null 2>&1 || return 0
  pkill -TERM -f "$pattern" >/dev/null 2>&1 || true
  i=0
  while [ "$i" -lt 5 ]; do
    sleep 1
    pgrep -f "$pattern" >/dev/null 2>&1 || return 0
    i=$((i+1))
  done
  pkill -KILL -f "$pattern" >/dev/null 2>&1 || true
}

remove_launchctl_service() {
  local service="$1"
  local booleans=("true" "false")
  local plist_status
  local paths
  local should_sudo

  echo "Removing launchctl service ${service}"

  local console_user
  local console_uid=""
  if [[ $EUID -eq 0 ]]; then
    console_user=$(stat -f "%Su" /dev/console)
    if [[ -n "$console_user" && "$console_user" != "root" && "$console_user" != "loginwindow" ]]; then
      console_uid=$(id -u "$console_user")
    fi
  fi

  # A wildcard label can't be used with launchctl or as a plist name, so expand
  # it to the labels of currently loaded services that match the pattern.
  local services=("$service")
  if [[ "$service" == *"*"* ]]; then
    local regex
    # Escape regex metacharacters, turn '*' into '.*', and anchor the pattern so
    # it matches a full label rather than a substring.
    regex=$(printf '%s' "$service" | sed -e 's/[][(){}.^$+?|\\]/\\&/g' -e 's/\*/.*/g')
    regex="^${regex}$"
    services=()
    local id
    # Match every loaded job by label regardless of PID; launchctl list reports
    # loaded-but-not-running jobs with a "-" in the PID column.
    while read -r _ _ id; do
      [[ "$id" =~ $regex ]] && services+=("$id")
    done < <(
      launchctl list 2>/dev/null | tail -n +2
      if [[ -n "$console_uid" ]]; then
        launchctl print "gui/${console_uid}" 2>/dev/null | awk '/^\tservices = [{]$/ { f = 1; next } f && /^\t[}]$/ { f = 0 } f'
      fi
    )
    if [[ ${#services[@]} -eq 0 ]]; then
      echo "No loaded launchctl service matches ${service}"
      return
    fi
  fi

  local service_label
  for service_label in "${services[@]}"; do
    for should_sudo in "${booleans[@]}"; do
      if [[ $should_sudo == "false" && -n "$console_uid" ]]; then
        if launchctl print "gui/${console_uid}/${service_label}" &>/dev/null; then
          launchctl bootout "gui/${console_uid}/${service_label}"
          sleep 1
        fi
      else
        plist_status=$(launchctl list "${service_label}" 2>/dev/null)

        if [[ $plist_status == \{* ]]; then
          if [[ $should_sudo == "true" ]]; then
            sudo launchctl remove "${service_label}"
          else
            launchctl remove "${service_label}"
          fi
          sleep 1
        fi
      fi

      paths=(
        "/Library/LaunchAgents/${service_label}.plist"
        "/Library/LaunchDaemons/${service_label}.plist"
      )

      # if not using sudo, prepend the home directory to the paths
      if [[ $should_sudo == "false" ]]; then
        local user_home="${HOME}"
        if [[ -n "$console_uid" ]]; then
          user_home="/Users/${console_user}"
        fi
        for i in "${!paths[@]}"; do
          paths[i]="${user_home}${paths[i]}"
        done
      fi

      for path in "${paths[@]}"; do
        if [[ -e "$path" ]]; then
          if [[ $should_sudo == "true" ]]; then
            sudo rm -f -- "$path"
          else
            rm -f -- "$path"
          fi
        fi
      done
    done
  done
}

BUNDLE_ID="com.adobe.acc.AdobeCreativeCloud"
quit_app "$BUNDLE_ID"
kill_app_at_path "/Applications/Adobe Creative Cloud.app"
kill_app_at_path "/Applications/Creative Cloud.app"
kill_app_at_path "/Applications/Utilities/Adobe Creative Cloud/ACC/Creative Cloud.app"

# Try the official Adobe Creative Cloud Uninstaller.app first
UNINST_APP=""
for p in \
  "/Applications/Utilities/Adobe Creative Cloud/Utils/Creative Cloud Uninstaller.app" \
  "/Applications/Adobe Creative Cloud/Utils/Creative Cloud Uninstaller.app" \
  "/Applications/Utilities/Adobe Creative Cloud/Creative Cloud Uninstaller.app"
do
  [ -d "$p" ] && { UNINST_APP="$p"; break; }
done
[ -z "$UNINST_APP" ] && UNINST_APP="$(/usr/bin/find /Applications /Applications/Utilities -maxdepth 5 -type d -iname '*creative*cloud*uninstaller*.app' -print -quit 2>/dev/null)"

if [ -n "$UNINST_APP" ] && [ -d "$UNINST_APP" ]; then
  BIN="$(/usr/bin/find "$UNINST_APP/Contents/MacOS" -maxdepth 1 -type f -perm -111 -print -quit 2>/dev/null)"
  [ -n "$BIN" ] && { "$BIN" -uninstall --force >/dev/null 2>&1 || "$BIN" >/dev/null 2>&1 || true; }
fi

# The uninstaller above may still need its privileged helper, so remove it only now.
remove_launchctl_service 'com.adobe.acc.installer'
remove_launchctl_service 'com.adobe.acc.installer.v2'
rm -f "/Library/PrivilegedHelperTools/com.adobe.acc.installer" \
      "/Library/PrivilegedHelperTools/com.adobe.acc.installer.v2" >/dev/null 2>&1 || true

# Remove app bundles
rm -rf "/Applications/Adobe Creative Cloud.app" \
       "/Applications/Creative Cloud.app" \
       "/Applications/Utilities/Adobe Creative Cloud/ACC/Creative Cloud.app" >/dev/null 2>&1 || true

# System support files
rm -rf "/Library/Application Support/Adobe/Creative Cloud" \
       "/Library/Application Support/Adobe/Adobe Desktop Common" >/dev/null 2>&1 || true
rm -f  "/Library/Preferences/com.adobe.acc.AdobeCreativeCloud.plist" >/dev/null 2>&1 || true
rm -f  /var/db/receipts/com.adobe.acc*.bom /var/db/receipts/com.adobe.acc*.plist >/dev/null 2>&1 || true

# Per-user cleanup
for udir in /Users/* /var/root; do
  [ -d "$udir/Library" ] || continue
  rm -rf "$udir/Library/Application Support/Adobe/Creative Cloud" \
         "$udir/Library/Caches/com.adobe.acc.AdobeCreativeCloud" \
         "$udir/Library/Logs/Adobe/Creative Cloud" >/dev/null 2>&1 || true
  rm -f  "$udir/Library/Preferences/com.adobe.acc.AdobeCreativeCloud.plist" >/dev/null 2>&1 || true
done

echo "adobe creative cloud uninstalled"
