#!/bin/bash
# Makes macOS ask for a password instead of Touch ID at the next lock, so it can install
# a downloaded update overnight. macOS skips asking if it collected a password in the last
# 48 hours, even if a restart lost it. Clearing the collection date removes that wait.
# The date is undocumented by Apple. It isn't a credential, and nothing else is changed.

PREFS="/Library/Preferences/com.apple.SoftwareUpdate"
KEY="LastCollectedLoginCredentialDate"

# plutil fails the same way for a missing key and an unreadable file, so rule out the second.
if ! /usr/bin/plutil -lint -s "$PREFS.plist" >/dev/null 2>&1; then
    echo "Couldn't read $PREFS.plist."
    exit 1
fi

# The update may have been installed or withdrawn since the policy failed.
build=$(/usr/bin/sw_vers -buildVersion)
count=$(/usr/bin/plutil -extract RecommendedUpdates raw -o - "$PREFS.plist" 2>/dev/null) || count=0
waiting=""
for (( i = 0; i < count; i++ )); do
    product=$(/usr/bin/plutil -extract "RecommendedUpdates.$i.Product Key" raw -o - "$PREFS.plist" 2>/dev/null) || continue
    if [[ "$product" == MSU_UPDATE_*_minor && "$product" != "MSU_UPDATE_${build}_"* ]]; then
        waiting="$product"
        break
    fi
done
if [[ -z "$waiting" ]]; then
    echo "No macOS minor update is waiting."
    exit 0
fi

if ! collected=$(/usr/bin/plutil -extract "$KEY" raw -o - "$PREFS.plist" 2>/dev/null); then
    echo "No collection date to clear. macOS decides when to ask for a password."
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
# Read the whole domain, so a failed read isn't mistaken for a cleared date.
if ! remaining=$(/usr/bin/defaults read "$PREFS" 2>/dev/null) || [[ "$remaining" == *"$KEY"* ]]; then
    echo "Couldn't confirm that $KEY was cleared."
    exit 1
fi
echo "Cleared the collection date for $waiting. macOS should ask for a password at the next lock once the update is ready."
