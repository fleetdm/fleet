package mysql

import (
	"context"
	"database/sql"
	"errors"

	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) HoldWindowsZeroTouchHost(ctx context.Context, hostID uint, restart bool) error {
	return holdWindowsZeroTouchHostDB(ctx, ds.writer(ctx), hostID, restart)
}

func holdWindowsZeroTouchHostDB(ctx context.Context, exec sqlx.ExecerContext, hostID uint, restart bool) error {
	// A re-enroll mid-setup keeps the row and its token; a reset starts a new sign-in with a new token.
	token, err := server.GenerateRandomURLSafeText(32)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "generate windows zero-touch sign-in token")
	}
	stmt := `INSERT IGNORE INTO windows_zero_touch_hosts (host_id, status, sign_in_token) VALUES (?, ?, ?)`
	if restart {
		stmt = `INSERT INTO windows_zero_touch_hosts (host_id, status, sign_in_token) VALUES (?, ?, ?)
			ON DUPLICATE KEY UPDATE status = VALUES(status), sign_in_token = VALUES(sign_in_token), released_at = NULL, created_at = NOW(6)`
	}
	if _, err := exec.ExecContext(ctx, stmt, hostID, fleet.WindowsZeroTouchAwaitingSignIn, token); err != nil {
		return ctxerr.Wrap(ctx, err, "hold windows zero-touch host")
	}
	return nil
}

func (ds *Datastore) GetWindowsZeroTouchHost(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
	const stmt = `SELECT host_id, status, sign_in_token, released_at, created_at, updated_at FROM windows_zero_touch_hosts WHERE host_id = ?`
	var h fleet.WindowsZeroTouchHost
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &h, stmt, hostID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("WindowsZeroTouchHost").WithID(hostID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get windows zero-touch host")
	}
	return &h, nil
}

func (ds *Datastore) GetWindowsZeroTouchHostByHostUUID(ctx context.Context, hostUUID string) (*fleet.WindowsZeroTouchHost, error) {
	// Hosts can share a UUID (cloned VMs); a held one decides, since the sign-in only exists for it.
	const stmt = `
SELECT wzt.host_id, wzt.status, wzt.sign_in_token, wzt.released_at, wzt.created_at, wzt.updated_at
FROM hosts h
JOIN windows_zero_touch_hosts wzt ON wzt.host_id = h.id
WHERE h.uuid = ? AND h.platform = 'windows'
ORDER BY wzt.status = ? DESC, h.id DESC
LIMIT 1`
	var h fleet.WindowsZeroTouchHost
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &h, stmt, hostUUID, fleet.WindowsZeroTouchAwaitingSignIn); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("WindowsZeroTouchHost").WithName(hostUUID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get windows zero-touch host by host uuid")
	}
	return &h, nil
}

func (ds *Datastore) SetWindowsZeroTouchHostStatus(ctx context.Context, hostID uint, status fleet.WindowsZeroTouchStatus) (bool, error) {
	from := fleet.WindowsZeroTouchTransitionFrom(status)
	if len(from) == 0 {
		return false, ctxerr.Errorf(ctx, "invalid windows zero-touch status %q", status)
	}
	updateStmt, args, err := sqlx.In(`
UPDATE windows_zero_touch_hosts
SET status = ?, sign_in_token = NULL, released_at = COALESCE(released_at, NOW(6))
WHERE host_id = ? AND status IN (?)`, status, hostID, from)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "build windows zero-touch status update")
	}

	var changed bool
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		res, err := tx.ExecContext(ctx, updateStmt, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "set windows zero-touch host status")
		}
		n, _ := res.RowsAffected()
		changed = n > 0
		if !changed {
			return nil
		}
		// Scripts and installs queued while the host was held start now. For a host that was already released this
		// finds the queue running and does nothing.
		if _, err := ds.activateNextUpcomingActivity(ctx, tx, hostID, ""); err != nil {
			return ctxerr.Wrap(ctx, err, "activate next upcoming activity after windows zero-touch hold")
		}
		// fleetd acts on the new status as soon as it sees it.
		ds.notifyOrbitConfig(ctx, tx, "windows_zero_touch", hostID)
		return nil
	})
	return changed, err
}
