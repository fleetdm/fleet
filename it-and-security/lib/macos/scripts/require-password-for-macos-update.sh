#!/bin/bash
# Makes macOS ask for a password instead of Touch ID at the next lock, so it can install
# a downloaded update overnight. macOS skips asking if it collected a password in the last
# 48 hours, even if a restart lost it. Clearing the collection date removes that wait.
# The date is undocumented by Apple. It isn't a credential, and nothing else is changed.

PREFS="/Library/Preferences/com.apple.SoftwareUpdate"
KEY="LastCollectedLoginCredentialDate"

collected=$(/usr/bin/plutil -extract "$KEY" raw -o - "$PREFS.plist" 2>/dev/null)
if [[ -z "$collected" ]]; then
    echo "macOS already asks for a password once an update is ready."
    exit 0
fi

collected_at=$(/bin/date -j -u -f "%Y-%m-%dT%H:%M:%SZ" "$collected" +%s 2>/dev/null)
booted_at=$(/usr/sbin/sysctl -n kern.boottime | /usr/bin/sed -E 's/^\{ sec = ([0-9]+).*/\1/')
if [[ ! "$collected_at" =~ ^[0-9]+$ || ! "$booted_at" =~ ^[0-9]+$ ]]; then
    echo "Couldn't read when macOS last collected a password ($collected)."
    exit 1
fi

# The policy can keep failing after a password is collected. Without this limit, each
# policy check would make the user type their password again.
if (( collected_at > booted_at && $(/bin/date +%s) - collected_at < 86400 )); then
    echo "macOS collected a password in the last day. Not asking again yet."
    exit 0
fi

/usr/bin/defaults delete "$PREFS" "$KEY" || exit 1
if /usr/bin/defaults read "$PREFS" "$KEY" >/dev/null 2>&1; then
    echo "Couldn't clear $KEY."
    exit 1
fi
echo "macOS will ask for a password at the next lock once an update is ready."
