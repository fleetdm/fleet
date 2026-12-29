#!/bin/sh

# Restore only the accounts linux_lock.sh recorded locking: P had a password, NP had an empty one.
LOCKED_USERS=/etc/fleet.locked-users
if [ -f "$LOCKED_USERS" ]; then
    # Accounts that fail to restore stay recorded, so the next lock and unlock retries them.
    (umask 077 && : > "$LOCKED_USERS.retry")
    retry() { echo "$1 $2" >> "$LOCKED_USERS.retry" || retry_failed=1; }
    while read -r user state
    do
        [ "$user" = "root" ] && continue
        # Only undo Fleet's lock: leave an account alone if it was unlocked or given a new password since.
        current=$(awk -F':' -v u="$user" '$1 == u { print $2; exit }' /etc/shadow) || { retry "$user" "$state"; continue; }
        case "$state:$current" in
            P:!*)
                echo "Unlocking password for $user"
                passwd -u "$user" || retry "$user" "$state"
                ;;
            NP:! | NP:!!)
                echo "Restoring empty password for $user"
                passwd -d "$user" || retry "$user" "$state"
                ;;
        esac
    done < "$LOCKED_USERS"
    # Kept even when empty, so a replayed unlock can't take the fallback below. If the retry list is incomplete, keep the full
    # record instead: replaying it skips accounts already restored.
    if [ -z "$retry_failed" ]; then
        mv "$LOCKED_USERS.retry" "$LOCKED_USERS"
    else
        rm -f "$LOCKED_USERS.retry"
    fi
else
    # No record: locked by an older lock script. Deleting a password here would empty accounts that never had one.
    awk -F':' '{ if ($3 >= 1000 && $3 < 60000) print $1 }' /etc/passwd | while read user
    do
        if [ "$user" != "root" ]; then
            echo "Unlocking password for $user"
            passwd -u "$user"
        fi
    done
fi

# Remove the pam_nologin files
[ -f /etc/nologin ] && rm /etc/nologin
[ -f /run/nologin ] && rm /run/nologin

# Remove GDM banner if we set one
if [ -f /etc/dconf/db/gdm.d/99-fleet-lock-banner ]; then
    echo "Removing GDM lock banner"
    rm /etc/dconf/db/gdm.d/99-fleet-lock-banner
    dconf update 2>/dev/null || true
fi

# Remove our custom lock message service
if [ -f /etc/systemd/system/fleet-lock-message.service ]; then
    systemctl stop fleet-lock-message.service 2>/dev/null || true
    systemctl disable fleet-lock-message.service 2>/dev/null
    rm /etc/systemd/system/fleet-lock-message.service
    systemctl daemon-reload
fi

# Enable systemd-user-sessions, a service that deletes /etc/nologin
if [ -f /usr/lib/systemd/system/systemd-user-sessions.service ]; then
    systemctl unmask systemd-user-sessions
    systemctl daemon-reload
    /usr/lib/systemd/systemd-user-sessions start
fi

# Check if we switched to text mode during lock and restore GUI if needed
if [ -f /etc/fleet.text-mode-lock ]; then
    echo "Restoring graphical mode"
    
    # Restore the original systemd target
    if [ -f /etc/fleet.systemd-target.backup ]; then
        TARGET=$(cat /etc/fleet.systemd-target.backup)
        systemctl set-default "$TARGET" 2>/dev/null
        rm /etc/fleet.systemd-target.backup
    else
        # Default to graphical target if no backup found
        systemctl set-default graphical.target
    fi
    
    # Clean up marker file
    rm /etc/fleet.text-mode-lock
    
    # System needs reboot to properly restore GUI
fi

echo "All non-root users have been unlocked."

# Schedule a reboot to resolve UI issues (e.g., password prompt not fully visible in LightDM+Ubuntu24.04)
# We schedule it instead of immediate reboot to ensure the script completes and reports success to Fleet
echo "Scheduling system reboot in 10 seconds to complete unlock process..."
systemd-run --on-active=10s --timer-property=AccuracySec=100ms /sbin/reboot
exit 0
