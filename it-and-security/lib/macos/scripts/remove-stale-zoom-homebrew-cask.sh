#!/bin/bash
# Removes a stale Homebrew cask record for Zoom that is older than the version
# that fixes CVE-2025-49462. Only Homebrew's bookkeeping (Caskroom metadata and
# the cached installer) is removed. Zoom itself (/Applications/zoom.us.app) is
# left in place and stays managed by Fleet.

FIXED_VERSION="6.4.5"
APP="/Applications/zoom.us.app"

# Returns 0 when $1 is a lower version than $2.
version_lt() {
    [ "$1" = "$2" ] && return 1
    lowest=$(printf '%s\n%s\n' "$1" "$2" | /usr/bin/sort -t. -k1,1n -k2,2n -k3,3n -k4,4n | /usr/bin/head -n1)
    [ "$lowest" = "$1" ]
}

# Don't hide a real finding: if the installed app is itself vulnerable, leave
# the cask record alone and fail so the host keeps failing the policy.
if [ -d "$APP" ]; then
    app_version=$(/usr/bin/defaults read "$APP/Contents/Info" CFBundleShortVersionString 2>/dev/null)
    app_version="${app_version%% *}"
    if [ -z "$app_version" ] || version_lt "$app_version" "$FIXED_VERSION"; then
        echo "Zoom.app is version '${app_version:-unknown}', which is older than $FIXED_VERSION. Update Zoom first. Homebrew cask record left in place."
        exit 1
    fi
    echo "Zoom.app is version $app_version."
fi

failed=0
for caskroom in /opt/homebrew/Caskroom/zoom /usr/local/Caskroom/zoom; do
    [ -d "$caskroom" ] || continue
    stale=0
    for version_dir in "$caskroom"/*/; do
        [ -d "$version_dir" ] || continue
        cask_version=$(/usr/bin/basename "$version_dir")
        if version_lt "$cask_version" "$FIXED_VERSION"; then
            stale=1
            echo "Found stale Zoom cask record $cask_version in $caskroom."
        fi
    done
    [ "$stale" -eq 1 ] || continue
    /bin/rm -rf "$caskroom"
    if [ -e "$caskroom" ]; then
        echo "Could not remove $caskroom."
        failed=1
    else
        echo "Removed $caskroom."
    fi
done

if [ "$failed" -ne 0 ]; then
    exit 1
fi
echo "No stale Zoom Homebrew cask record remains."
