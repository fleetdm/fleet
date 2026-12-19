#!/bin/bash

# Applies the ownership and permissions of Mozilla's .pkg installer (root:admin,
# group-writable) so Firefox can update itself without prompting for its helper tool.

APPDIR="/Applications/"
TMPDIR=$(dirname "$(realpath "$INSTALLER_PATH")")

app_process_running() {
  local bundle_id="$1" app
  while IFS= read -r app; do
    grep -qixF -- "$bundle_id" <<< "$(defaults read "$app/Contents/Info" CFBundleIdentifier 2>/dev/null)" && return 0
  done < <(ps -axo comm= | sed -n 's|^ *\(.*\.app\)/Contents/MacOS/.*|\1|p' | sort -u)
  return 1
}

attach_dmg() {
  local major minor
  IFS=. read -r major minor _ <<< "$(sw_vers -productVersion)"
  if [[ "$major" -gt 27 || ( "$major" -eq 27 && "$minor" -ge 2 ) ]]; then
    { yes || true; } | diskutil image attach --plist --readOnly --mountOptions nobrowse --mountPoint "$2" "$1"
  else
    { yes || true; } | hdiutil attach -plist -nobrowse -readonly -mountpoint "$2" "$1"
  fi
}

detach_dmg() {
  local mount_point="$1" disk major minor
  IFS=. read -r major minor _ <<< "$(sw_vers -productVersion)"
  if [[ "$major" -gt 27 || ( "$major" -eq 27 && "$minor" -ge 2 ) ]]; then
    disk=$(diskutil info -plist "$mount_point" 2>/dev/null | plutil -extract ParentWholeDisk raw -o - - 2>/dev/null) || disk=""
    diskutil eject "$mount_point" || { sleep 2; diskutil eject "$mount_point"; } ||
      { [[ "$disk" =~ ^disk[0-9]+$ ]] && diskutil unmount force "$mount_point" && diskutil eject "$disk"; } || true
  else
    hdiutil detach "$mount_point" || { sleep 2; hdiutil detach "$mount_point"; } || hdiutil detach -force "$mount_point" || true
  fi
}

app_pids() {
  local bundle_id="$1" uid out pid puid exe
  uid=$(id -u "$2") || return 1
  out=$(ps -axo pid=,uid=,comm=) || return 1
  while read -r pid puid exe; do
    [[ "$puid" == "$uid" && "$exe" == *.app/Contents/MacOS/* ]] || continue
    if grep -qixF -- "$bundle_id" <<< "$(defaults read "${exe%/Contents/MacOS/*}/Contents/Info" CFBundleIdentifier 2>/dev/null)"; then
      echo "$pid"
    fi
  done <<< "$out"
}

force_quit_application() {
  local bundle_id="$1" console_user="$2" pids kill_cmd=(kill)
  [[ $EUID -ne 0 ]] || kill_cmd=(sudo -u "$console_user" kill)
  if ! pids=$(app_pids "$bundle_id" "$console_user"); then
    echo "Couldn't check whether application '$bundle_id' is running."
    return 1
  fi
  if [[ -z "$pids" ]]; then
    if ! app_process_running "$bundle_id" &&
      [[ "$(osascript -e 'on run argv' -e 'return application id (item 1 of argv) is running' -e 'end run' -- "$bundle_id" 2>/dev/null)" == "false" ]]; then
      echo "Application '$bundle_id' is no longer running."
      return 0
    fi
    echo "Found no process to stop for application '$bundle_id'."
    return 1
  fi
  echo "Stopping application '$bundle_id'..."
  "${kill_cmd[@]}" -TERM $pids 2>/dev/null
  for _ in {1..10}; do
    sleep 1
    if pids=$(app_pids "$bundle_id" "$console_user") && [[ -z "$pids" ]]; then
      echo "Application '$bundle_id' stopped."
      return 0
    fi
  done
  if [[ -n "$pids" ]]; then
    echo "Application '$bundle_id' didn't stop; forcing it to quit."
    "${kill_cmd[@]}" -KILL $pids 2>/dev/null
    for _ in {1..5}; do
      sleep 1
      if pids=$(app_pids "$bundle_id" "$console_user") && [[ -z "$pids" ]]; then
        echo "Application '$bundle_id' stopped."
        return 0
      fi
    done
  fi
  echo "Application '$bundle_id' did not stop."
  return 1
}

quit_and_track_application() {
  local bundle_id="$1"
  local var_name="APP_WAS_RUNNING_${bundle_id//[^[:alnum:]_]/_}"
  local timeout_duration=10

  local app_running
  app_running=$(osascript -e 'on run argv' -e 'return application id (item 1 of argv) is running' -e 'end run' -- "$bundle_id" 2>/dev/null)
  if [[ "$app_running" != "true" ]]; then
    eval "export $var_name=0"
    return
  fi

  local console_user
  console_user=$(stat -f "%Su" /dev/console)
  if [[ -z "$console_user" || "$console_user" == "root" || "$console_user" == "loginwindow" ]]; then
    echo "Not logged into a non-root GUI; skipping quitting application ID '$bundle_id'."
    eval "export $var_name=0"
    return
  fi

  eval "export $var_name=1"
  echo "Application '$bundle_id' was running; will relaunch after installation."

  echo "Quitting application '$bundle_id'..."

  local quit_success=false quit_sent=false still_running quit_error
  SECONDS=0
  while (( SECONDS < timeout_duration )); do
    quit_error=$(osascript -e 'on run argv' -e 'tell application id (item 1 of argv) to quit' -e 'end run' -- "$bundle_id" 2>&1 >/dev/null)
    if [[ "$quit_error" == *"(-600)" ]] && ! app_process_running "$bundle_id"; then
      if [[ "$quit_sent" == false ]]; then
        eval "export $var_name=0"
        echo "Application '$bundle_id' isn't running; it won't be relaunched."
      else
        echo "Application '$bundle_id' quit successfully."
      fi
      quit_success=true
      break
    fi
    quit_sent=true
    sleep 1
    if still_running=$(osascript -e 'on run argv' -e 'return application id (item 1 of argv) is running' -e 'end run' -- "$bundle_id" 2>/dev/null) && [[ "$still_running" == "false" ]]; then
      echo "Application '$bundle_id' quit successfully."
      quit_success=true
      break
    fi
  done

  if [[ "$quit_success" = false ]]; then
    echo "Application '$bundle_id' did not quit."
    [[ -z "$quit_error" ]] || echo "Last quit error: $quit_error"
    force_quit_application "$bundle_id" "$console_user" || return 1
  fi
}


relaunch_application() {
  local bundle_id="$1"
  local app_path="${2:-}"
  local var_name="APP_WAS_RUNNING_${bundle_id//[^[:alnum:]_]/_}"
  local was_running

  # Check if the app was running before installation. Default the variable so a
  # script running under 'set -u' doesn't abort when the quit helper never ran.
  eval "was_running=\${$var_name:-0}"
  if [[ "$was_running" != "1" ]]; then
    return
  fi

  local console_user
  console_user=$(stat -f "%Su" /dev/console)
  if [[ -z "$console_user" || "$console_user" == "root" || "$console_user" == "loginwindow" ]]; then
    echo "Not logged into a non-root GUI; skipping relaunching application ID '$bundle_id'."
    return
  fi

  echo "Relaunching application '$bundle_id'..."

  # Launch the app in the logged-in user's GUI session. Apps launched by root
  # won't register with the user's Dock/GUI, so run 'open' as the console user.
  # Use 'launchctl asuser' to bootstrap into the console user's Mach namespace
  # and GUI session — 'sudo -u' alone doesn't do this, which can cause
  # LSOpenURLsWithRole() failures even when 'open' exits 0.
  local open_args=(-b "$bundle_id")
  [[ -z "$app_path" ]] || open_args=("$app_path")
  local timeout_duration=30
  local attempt=0 delay=2 open_status open_output
  SECONDS=0
  while true; do
    attempt=$((attempt + 1))
    open_status=0
    if [[ $EUID -eq 0 ]]; then
      local console_uid
      console_uid=$(id -u "$console_user")
      open_output=$(/bin/launchctl asuser "$console_uid" sudo -u "$console_user" open "${open_args[@]}" 2>&1) || open_status=$?
    else
      open_output=$(open "${open_args[@]}" 2>&1) || open_status=$?
    fi

    if [[ $open_status -eq 0 ]]; then
      echo "Application '$bundle_id' relaunched successfully."
      return
    fi
    echo "Attempt $attempt to relaunch application '$bundle_id' failed (exit $open_status): $open_output"
    # Back off 2, 4, 8, then 10 seconds. The budget bounds when the last
    # attempt may start, not how long one takes: a slow 'open' is usually
    # Gatekeeper checking the newly copied bundle, which is worth waiting out.
    (( SECONDS + delay <= timeout_duration )) || break
    sleep "$delay"
    # sleep only guarantees at least $delay, so a late wake-up — the Mac
    # suspending mid-sleep, say — can land past the budget. Check again rather
    # than trusting the estimate above; landing exactly on it still retries.
    (( SECONDS <= timeout_duration )) || break
    delay=$(( delay * 2 > 10 ? 10 : delay * 2 ))
  done
  echo "Failed to relaunch application '$bundle_id'."
}


# Firefox reopens the previous windows and tabs once when this pref is set,
# as it does after restarting for its own updates.
firefox_profiles_in_use() {
  local bundle_id="$1" uid pid puid exe
  uid=$(id -u "$(stat -f "%Su" /dev/console)") || return 0
  while read -r pid puid exe; do
    [[ "$puid" == "$uid" && "$exe" == *.app/Contents/MacOS/* ]] || continue
    grep -qixF -- "$bundle_id" <<< "$(defaults read "${exe%/Contents/MacOS/*}/Contents/Info" CFBundleIdentifier 2>/dev/null)" || continue
    lsof -p "$pid" -Fn 2>/dev/null | sed -nE 's#^n(/.+)/(\.parentlock|places\.sqlite)$#\1#p'
  done < <(ps -axo pid=,uid=,comm=) | sort -u
}

restore_firefox_session_once() {
  local bundle_id="$1" profiles="$2" console_user profile was_running
  local var_name="APP_WAS_RUNNING_${bundle_id//[^[:alnum:]_]/_}"
  eval "was_running=\${$var_name:-0}"
  [[ "$was_running" == "1" && -n "$profiles" ]] || return 0
  console_user=$(stat -f "%Su" /dev/console)
  local writer=(/bin/sh -c '[ -f "$1/prefs.js" ] && printf "\nuser_pref(\"browser.sessionstore.resume_session_once\", true);\n" >> "$1/prefs.js"' _)
  [[ $EUID -ne 0 ]] || writer=(sudo -u "$console_user" "${writer[@]}")
  while IFS= read -r profile; do
    if "${writer[@]}" "$profile"; then
      echo "Firefox will reopen its windows and tabs for profile '$profile'."
    else
      echo "Couldn't set Firefox to reopen its windows and tabs for profile '$profile'."
    fi
  done <<< "$profiles"
}


MOUNT_POINT=$(mktemp -d /tmp/dmg_mount_XXXXXX)
attach_dmg "$INSTALLER_PATH" "$MOUNT_POINT" || exit 1
if ! cp -R "$MOUNT_POINT"/* "$TMPDIR"; then
	detach_dmg "$MOUNT_POINT"
	exit 1
fi
detach_dmg "$MOUNT_POINT"
rm -rf "$APPDIR/.Firefox Developer Edition.app.fleet-new" || exit 1
if ! mkdir "$APPDIR/.Firefox Developer Edition.app.fleet-new" || ! cp -R "$TMPDIR/Firefox Developer Edition.app" "$APPDIR/.Firefox Developer Edition.app.fleet-new/Firefox Developer Edition.app"; then
	rm -rf "$APPDIR/.Firefox Developer Edition.app.fleet-new"
	exit 1
fi
FIREFOX_PROFILES=$(firefox_profiles_in_use 'org.mozilla.firefoxdeveloperedition')
quit_and_track_application 'org.mozilla.firefoxdeveloperedition' || { rm -rf "$APPDIR/.Firefox Developer Edition.app.fleet-new"; exit 1; }
restore_firefox_session_once 'org.mozilla.firefoxdeveloperedition' "$FIREFOX_PROFILES"
if [ -d "$APPDIR/Firefox Developer Edition.app" ] && ! mv "$APPDIR/Firefox Developer Edition.app" "$TMPDIR/Firefox Developer Edition.app.bkp"; then
	rm -rf "$APPDIR/.Firefox Developer Edition.app.fleet-new"
	exit 1
fi
if ! mv "$APPDIR/.Firefox Developer Edition.app.fleet-new/Firefox Developer Edition.app" "$APPDIR"; then
	rm -rf "$APPDIR/.Firefox Developer Edition.app.fleet-new"
	if [ -e "$APPDIR/Firefox Developer Edition.app" ]; then
		echo "Firefox Developer Edition.app was put back while it was being replaced, likely by its own updater. Leaving it in place."
	elif [ -d "$TMPDIR/Firefox Developer Edition.app.bkp" ]; then
		mv "$TMPDIR/Firefox Developer Edition.app.bkp" "$APPDIR/Firefox Developer Edition.app"
	fi
	exit 1
fi
rmdir "$APPDIR/.Firefox Developer Edition.app.fleet-new"
if ! chown -R root:admin "$APPDIR/Firefox Developer Edition.app" || ! chmod -R a+rX,a-st,ug+w,o-w "$APPDIR/Firefox Developer Edition.app"; then
	echo "Failed to set ownership and permissions on Firefox Developer Edition.app; Firefox will prompt for its helper tool before it can update."
fi

relaunch_application 'org.mozilla.firefoxdeveloperedition' "$APPDIR/Firefox Developer Edition.app"
