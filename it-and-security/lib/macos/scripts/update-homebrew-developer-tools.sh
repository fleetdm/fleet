#!/bin/bash
# update-homebrew-developer-tools.sh
# Update Homebrew formulae on Macs in the "Macs with Homebrew developer tool updates" label.
#   1. Runs brew update, then brew upgrade --formula, as the Homebrew owner (Fleet runs
#      scripts as root, and brew refuses to run as root).
#   2. Prints the ffmpeg, node, sqlite, and openssl@3 versions before and after, because the
#      "macOS - Homebrew developer tools updated" policy checks those four.
#   3. Flags formulae that are still outdated afterwards (pinned, or the upgrade failed).
# Casks aren't upgraded. Running processes keep the old code until they restart.
# Idempotent: safe to re-run. Built for Fleet "Run script" (runs as root).
# Exit: 0 = updated or nothing to do, 2 = something needs a look (read output), 1 = error.

set -u
export PATH="/usr/bin:/bin:/usr/sbin:/sbin"
EXIT=0

log()  { echo "$*"; }
warn() { echo "WARN: $*"; EXIT=2; }

main() {
    local brew owner outdated remaining
    for brew in /opt/homebrew/bin/brew /usr/local/bin/brew; do [ -x "$brew" ] && break; brew=""; done
    if [ -z "$brew" ]; then
        log "Homebrew is not installed; nothing to do."
        exit 0
    fi

    # /usr/local is root-owned on Intel Macs; the Homebrew repository is owned by the brew user.
    owner=$(dirname "$(dirname "$brew")")
    [ -d "$owner/Homebrew" ] && owner="$owner/Homebrew"
    owner=$(stat -f %Su "$owner")
    if [ -z "$owner" ] || [ "$owner" = "root" ]; then
        echo "ERROR: could not find a non-root Homebrew owner; brew refuses to run as root."
        exit 1
    fi

    run_brew() {
        # sudo resets the environment, so pass Homebrew settings through env explicitly.
        if [ "$(id -un)" = "$owner" ]; then (cd /tmp && env HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_ENV_HINTS=1 NONINTERACTIVE=1 "$brew" "$@")
        else (cd /tmp && sudo -u "$owner" -H env HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_ENV_HINTS=1 NONINTERACTIVE=1 "$brew" "$@"); fi
    }
    show_checked() {
        run_brew list --formula --versions 2>/dev/null | awk '$1 == "ffmpeg" || $1 == "node" || $1 == "sqlite" || $1 == "openssl@3" { print "FORMULA: " $1, $NF }'
    }

    log "----- checked formulae before -----"
    show_checked

    run_brew update >/dev/null 2>&1 || warn "brew update failed (network or git issue); upgrading from the current tap"

    outdated=$(run_brew outdated --formula --quiet 2>/dev/null)
    if [ -z "$outdated" ]; then
        log "No outdated formulae; nothing to upgrade."
    else
        log "----- outdated formulae -----"
        echo "$outdated" | sed 's/^/OUTDATED: /'
        run_brew upgrade --formula >/dev/null 2>&1 || warn "brew upgrade reported an error; run it by hand as $owner"
    fi

    log "----- checked formulae after -----"
    show_checked

    remaining=$(run_brew outdated --formula --quiet 2>/dev/null)
    if [ -n "$remaining" ]; then
        warn "still outdated (pinned, or the upgrade failed): $(echo "$remaining" | tr '\n' ' ')"
    fi

    if [ "$EXIT" -eq 0 ]; then
        log "DONE: the Fleet policy re-checks formula versions on its next run."
    else
        log "DONE with warnings (exit 2): read the lines above."
    fi
    exit "$EXIT"
}

main "$@"
