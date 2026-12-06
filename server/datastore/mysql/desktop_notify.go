package mysql

import (
	"context"

	"github.com/fleetdm/fleet/v4/server/fleet"
)

// WithDesktopNotifier sets the notifier that tells connected agents to refresh
// Fleet Desktop after a write changing its summary. Unset, no notifications
// are sent (Fleet Desktop relies on polling).
func (ds *Datastore) WithDesktopNotifier(n fleet.AgentCheckInNotifier) {
	ds.desktopNotifier = n
}

// notifyDesktop tells hostIDs to refresh Fleet Desktop. Call it once the
// change is committed. Errors are logged: Fleet Desktop's fallback poll still
// picks the change up.
func (ds *Datastore) notifyDesktop(ctx context.Context, reason string, hostIDs ...uint) {
	if ds.desktopNotifier == nil || len(hostIDs) == 0 {
		return
	}
	if err := ds.desktopNotifier.NotifyDesktopHosts(context.WithoutCancel(ctx), hostIDs, reason); err != nil {
		ds.logger.ErrorContext(ctx, "notify desktop change", "reason", reason, "err", err)
	}
}
