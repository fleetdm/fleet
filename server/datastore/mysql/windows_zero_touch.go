package mysql

import (
	"context"
	"crypto/sha512"
	"crypto/subtle"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

// windowsZeroTouchNotHeld is a SQL condition that's true unless the host whose ID is hostIDColumn is held for Windows zero-touch setup.
func windowsZeroTouchNotHeld(hostIDColumn string) string {
	return `NOT EXISTS (SELECT 1 FROM windows_zero_touch_hosts wzt WHERE wzt.host_id = ` + hostIDColumn + ` AND wzt.status = '` +
		string(fleet.WindowsZeroTouchAwaitingSignIn) + `')`
}

const windowsZeroTouchHostColumns = `host_id, status, sign_in_token, hold_ended_at, created_at, updated_at`

// windowsWipeRefAcknowledged is a SQL condition on host_mdm_actions that's true once the host's own MDM enrollment acknowledged the reset
// or wipe in wipe_ref, as windowsResetAckDB counts it.
const windowsWipeRefAcknowledged = `EXISTS (
	SELECT 1 FROM windows_mdm_command_results wmcr
	JOIN mdm_windows_enrollments mwe ON mwe.id = wmcr.enrollment_id
	JOIN hosts h ON h.uuid = mwe.host_uuid
	WHERE wmcr.command_uuid = host_mdm_actions.wipe_ref AND h.id = host_mdm_actions.host_id AND wmcr.status_code LIKE '2%')`

// clearAcknowledgedWindowsWipeStmt forgets a reset or wipe the host already acknowledged, and keeps its other MDM actions.
const clearAcknowledgedWindowsWipeStmt = `UPDATE host_mdm_actions SET wipe_ref = NULL WHERE host_id = ? AND ` + windowsWipeRefAcknowledged

// windowsZeroTouchDeletedHostRetentionDays is how long only fleetd can create a host again that was deleted during zero-touch setup.
const windowsZeroTouchDeletedHostRetentionDays = 30

// recordDeletedWindowsZeroTouchHostsDB remembers the hosts still in zero-touch setup, before their delete. osquery enrolls again within
// seconds and fleetd after a minute, and Fleet only holds a host again if fleetd's enrollment creates it.
func recordDeletedWindowsZeroTouchHostsDB(ctx context.Context, tx sqlx.ExtContext, hostIDs []uint) error {
	// Most deleted hosts have no zero-touch row, and the plain read skips the locking insert for them.
	stmt, args, err := sqlx.In(`
SELECT h.uuid FROM hosts h JOIN windows_zero_touch_hosts wzt ON wzt.host_id = h.id
WHERE h.id IN (?) AND h.uuid <> '' AND wzt.status <> ?`, hostIDs, fleet.WindowsZeroTouchCompleted)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build select of deleted windows zero-touch hosts")
	}
	var hostUUIDs []string
	if err := sqlx.SelectContext(ctx, tx, &hostUUIDs, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "select deleted windows zero-touch hosts")
	}
	for _, hostUUID := range hostUUIDs {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO windows_zero_touch_deleted_hosts (host_uuid) VALUES (?) ON DUPLICATE KEY UPDATE deleted_at = NOW(6)`, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "record deleted windows zero-touch host")
		}
	}
	return nil
}

// windowsZeroTouchDeletedHostDB reports whether one of these UUIDs was deleted during zero-touch setup and fleetd hasn't enrolled it since.
func windowsZeroTouchDeletedHostDB(ctx context.Context, tx sqlx.QueryerContext, hostUUIDs ...string) (bool, error) {
	hostUUIDs = slices.DeleteFunc(slices.Clone(hostUUIDs), func(hostUUID string) bool { return strings.TrimSpace(hostUUID) == "" })
	if len(hostUUIDs) == 0 {
		return false, nil
	}
	stmt, args, err := sqlx.In(`
SELECT EXISTS (
	SELECT 1 FROM windows_zero_touch_deleted_hosts WHERE host_uuid IN (?) AND deleted_at > NOW(6) - INTERVAL ? DAY
)`, hostUUIDs, windowsZeroTouchDeletedHostRetentionDays)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "build check for deleted windows zero-touch host")
	}
	var deleted bool
	if err := sqlx.GetContext(ctx, tx, &deleted, stmt, args...); err != nil {
		return false, ctxerr.Wrap(ctx, err, "check for deleted windows zero-touch host")
	}
	return deleted, nil
}

// forgetDeletedWindowsZeroTouchHostDB lets osquery enroll the host again, once fleetd's enrollment created it.
func forgetDeletedWindowsZeroTouchHostDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string) error {
	// Most hosts have no row, and the plain read skips the locking delete for them.
	var recorded bool
	if err := sqlx.GetContext(ctx, tx, &recorded, `SELECT EXISTS (SELECT 1 FROM windows_zero_touch_deleted_hosts WHERE host_uuid = ?)`,
		hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "check record of deleted windows zero-touch host")
	}
	if !recorded {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM windows_zero_touch_deleted_hosts WHERE host_uuid = ?`, hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "forget deleted windows zero-touch host")
	}
	return nil
}

func (ds *Datastore) CleanupWindowsZeroTouchDeletedHosts(ctx context.Context) error {
	if _, err := ds.writer(ctx).ExecContext(ctx, `DELETE FROM windows_zero_touch_deleted_hosts WHERE deleted_at <= NOW(6) - INTERVAL ? DAY`,
		windowsZeroTouchDeletedHostRetentionDays); err != nil {
		return ctxerr.Wrap(ctx, err, "clean up deleted windows zero-touch hosts")
	}
	return nil
}

// windowsZeroTouchInstallKeyOf is the install key an orbit enrollment proves itself with. Only a Windows enrollment can use the key.
func windowsZeroTouchInstallKeyOf(hostInfo fleet.OrbitHostInfo) string {
	if hostInfo.Platform != "windows" {
		return ""
	}
	return hostInfo.WindowsZeroTouchInstallKey
}

// windowsZeroTouchInstallKeyHash is the SHA-384 of a zero-touch fleetd install's install key, or nil without one.
func windowsZeroTouchInstallKeyHash(installKey string) []byte {
	if installKey == "" {
		return nil
	}
	sum := sha512.Sum384([]byte(installKey))
	return sum[:]
}

// saveWindowsZeroTouchInstallKeyDB keeps the key hash of the install whose enrollment was just accepted, or clears it when that install
// sent none, so only that install can enroll again while the host is held. askedForHold is true when this enrollment asked for the
// hold, so holdWindowsZeroTouchHostDB ensured the row.
func saveWindowsZeroTouchInstallKeyDB(ctx context.Context, tx sqlx.ExtContext, hostID uint, installKey string, askedForHold bool) error {
	// The hold ensured the row with a current read, which the plain read below can miss: it reads this transaction's snapshot. Most
	// other hosts have no row, and the plain read skips the locking update for them.
	if !askedForHold {
		var zeroTouch bool
		const zeroTouchStmt = `SELECT EXISTS (SELECT 1 FROM windows_zero_touch_hosts WHERE host_id = ?)`
		if err := sqlx.GetContext(ctx, tx, &zeroTouch, zeroTouchStmt, hostID); err != nil {
			return ctxerr.Wrap(ctx, err, "check windows zero-touch host for install key")
		}
		if !zeroTouch {
			return nil
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE windows_zero_touch_hosts SET install_key_hash = ? WHERE host_id = ?`,
		windowsZeroTouchInstallKeyHash(installKey), hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "save windows zero-touch install key")
	}
	return nil
}

// rejectSharedSecretOverWindowsZeroTouchHoldDB refuses a shared enroll secret for a host that's waiting for its end user's IdP sign-in
// once its fleetd has enrolled. The host's orbit config carries its sign-in token, so anyone else with the shared secret and the host's
// UUID could otherwise enroll as the host and sign in first. The fleetd install that enrolled last proves itself with its install key, so
// it can enroll again when it never got Fleet's response. A device back from an acknowledged wipe or reset lost its fleetd, so it's let
// in.
func rejectSharedSecretOverWindowsZeroTouchHoldDB(ctx context.Context, tx sqlx.ExtContext, hostID uint, installKey string) error {
	held, sameInstall, err := windowsZeroTouchHeldInstallDB(ctx, tx, hostID, installKey)
	if err != nil || !held || sameInstall {
		return err
	}
	if _, reset, err := windowsResetAckDB(ctx, tx, hostID); err != nil || reset {
		return err
	}
	return ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedWindowsZeroTouchHostEnrolled, HostID: &hostID},
		"shared enroll secret presented for an enrolled windows zero-touch host")
}

// windowsZeroTouchHeldInstallDB reports whether the host waits for its end user's IdP sign-in, and whether installKey is the key of
// the fleetd install that enrolled it last.
func windowsZeroTouchHeldInstallDB(ctx context.Context, tx sqlx.QueryerContext, hostID uint, installKey string) (held, sameInstall bool,
	err error,
) {
	var keyHash []byte
	err = sqlx.GetContext(ctx, tx, &keyHash, `SELECT install_key_hash FROM windows_zero_touch_hosts WHERE host_id = ? AND status = ?`,
		hostID, fleet.WindowsZeroTouchAwaitingSignIn)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, false, nil
	case err != nil:
		return false, false, ctxerr.Wrap(ctx, err, "check windows zero-touch hold for enrollment")
	}
	presented := windowsZeroTouchInstallKeyHash(installKey)
	return true, presented != nil && len(keyHash) == sha512.Size384 && subtle.ConstantTimeCompare(presented, keyHash) == 1, nil
}

// holdWindowsZeroTouchHostDB holds a host that asked for zero-touch at its orbit enrollment. A host that enrolls again during setup
// keeps its hold and token, so a sign-in page that's already open keeps working. The caller asks only for a host in Windows setup (see
// WindowsZeroTouchHoldAllowed), so a host whose last setup ended was set up again from the start, and is held again with a new token.
// A Windows reset forgets the end user, so with WindowsZeroTouchEnrollHoldAfterReset a host that's setting up is held again too.
func holdWindowsZeroTouchHostDB(ctx context.Context, tx sqlx.ExtContext, hostID uint, hold fleet.WindowsZeroTouchEnrollHold) error {
	token, err := server.GenerateRandomURLSafeText(32)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "generate windows zero-touch sign-in token")
	}
	// Insert before reading: a locking read of a missing row takes a gap lock, which deadlocks concurrent first enrollments.
	res, err := tx.ExecContext(ctx, `INSERT IGNORE INTO windows_zero_touch_hosts (host_id, status, sign_in_token) VALUES (?, ?, ?)`,
		hostID, fleet.WindowsZeroTouchAwaitingSignIn, token)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "hold windows zero-touch host")
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return ctxerr.Wrap(ctx, err, "rows affected by windows zero-touch hold")
	}
	if inserted > 0 {
		return checkWindowsZeroTouchHostUUIDFreeDB(ctx, tx, hostID)
	}

	var status fleet.WindowsZeroTouchStatus
	if err := sqlx.GetContext(ctx, tx, &status, `SELECT status FROM windows_zero_touch_hosts WHERE host_id = ? FOR UPDATE`, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "get windows zero-touch hold")
	}
	if status == fleet.WindowsZeroTouchAwaitingSignIn ||
		(status == fleet.WindowsZeroTouchSettingUp && hold != fleet.WindowsZeroTouchEnrollHoldAfterReset) {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE windows_zero_touch_hosts SET status = ?, sign_in_token = ?, hold_ended_at = NULL, created_at = NOW(6) WHERE host_id = ?`,
		fleet.WindowsZeroTouchAwaitingSignIn, token, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "hold windows zero-touch host again")
	}
	return checkWindowsZeroTouchHostUUIDFreeDB(ctx, tx, hostID)
}

// checkWindowsZeroTouchHostUUIDFreeDB fails the enrollment of a host it's about to hold if another host has its UUID, since the sign-in
// finds its host by UUID. WindowsZeroTouchHoldAllowed checked this before; the locking read also waits for a concurrent enrollment that
// adds a host with the UUID. fleetd enrolls again, and that check then sees the other host, so the enrollment goes ahead without a hold.
func checkWindowsZeroTouchHostUUIDFreeDB(ctx context.Context, tx sqlx.ExtContext, hostID uint) error {
	var taken bool
	if err := sqlx.GetContext(ctx, tx, &taken, `
SELECT EXISTS (
	SELECT 1 FROM hosts h JOIN hosts held ON held.id = ? WHERE h.uuid = held.uuid AND h.id <> held.id FOR SHARE
)`, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "check windows zero-touch host uuid in enrollment")
	}
	if taken {
		return ctxerr.New(ctx, "another host has the uuid of the windows zero-touch host")
	}
	return nil
}

func (ds *Datastore) WindowsZeroTouchHoldAllowed(ctx context.Context, hostInfo fleet.OrbitHostInfo, isMDMEnabled, afterReset bool) (bool,
	string, error,
) {
	// It decides whether the host gets end user authentication at enrollment or at the sign-in screen, so it reads what was just written.
	ctx = ctxdb.RequirePrimary(ctx, true)
	matched, err := matchHostDuringEnrollment(ctx, ds.reader(ctx), orbitEnroll, isMDMEnabled, hostInfo.OsqueryIdentifier,
		hostInfo.HardwareUUID, hostInfo.HardwareSerial, hostInfo.AutopilotDeviceID, hostInfo.Platform)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ds.windowsZeroTouchHoldIfUUIDFree(ctx, hostInfo.HardwareUUID, 0)
	case err != nil:
		return false, "", ctxerr.Wrap(ctx, err, "match host for windows zero-touch hold")
	}
	// Autopilot sets up its own devices: a host it registered is never a zero-touch device, however this enrollment matched it.
	var autopilot bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &autopilot,
		`SELECT EXISTS (SELECT 1 FROM host_autopilot_devices WHERE host_id = ? AND deleted_at IS NULL)`, matched.ID); err != nil {
		return false, "", ctxerr.Wrap(ctx, err, "check autopilot registration for windows zero-touch hold")
	}
	if autopilot {
		return false, fleet.WindowsZeroTouchRefusedAutopilot, nil
	}
	// Zero-touch status and setup are given only to a host stored as Windows, and enrollment doesn't change the stored platform.
	if matched.Platform != "windows" {
		return false, fleet.WindowsZeroTouchRefusedOtherPlatform, nil
	}
	// fleetd enrolls again during setup, for example after a restart, and keeps its status.
	var status fleet.WindowsZeroTouchStatus
	err = sqlx.GetContext(ctx, ds.reader(ctx), &status, `SELECT status FROM windows_zero_touch_hosts WHERE host_id = ?`, matched.ID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return false, "", ctxerr.Wrap(ctx, err, "get windows zero-touch status for hold")
	case status == fleet.WindowsZeroTouchAwaitingSignIn || (status == fleet.WindowsZeroTouchSettingUp && !afterReset):
		return true, "", nil
	}
	// A reset host is in Windows setup again, and gets a new hold.
	if afterReset {
		return ds.windowsZeroTouchHoldIfUUIDFree(ctx, hostInfo.HardwareUUID, matched.ID)
	}
	// Orbit and MDM enrollment create a host with the "never enrolled" sentinel. Only osquery enrollment moves it, so a host that
	// moved it has been running outside of Windows setup.
	if matched.LastEnrolledAt.After(common_mysql.GetDefaultNonZeroTime()) {
		return false, fleet.WindowsZeroTouchRefusedEnrolledBefore, nil
	}
	// Work that already started isn't held back, so it would reach the host before its end user signs in.
	var started bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &started,
		`SELECT EXISTS (SELECT 1 FROM upcoming_activities WHERE host_id = ? AND activated_at IS NOT NULL)`, matched.ID); err != nil {
		return false, "", ctxerr.Wrap(ctx, err, "check started work for windows zero-touch hold")
	}
	if started {
		return false, fleet.WindowsZeroTouchRefusedWorkStarted, nil
	}
	return ds.windowsZeroTouchHoldIfUUIDFree(ctx, hostInfo.HardwareUUID, matched.ID)
}

func (ds *Datastore) windowsZeroTouchHoldIfUUIDFree(ctx context.Context, hostUUID string, hostID uint) (bool, string, error) {
	free, err := ds.windowsZeroTouchHostUUIDFree(ctx, hostUUID, hostID)
	if err != nil || free {
		return free, "", err
	}
	return false, fleet.WindowsZeroTouchRefusedUUID, nil
}

// windowsZeroTouchHostUUIDFree reports whether no host other than hostID has the UUID: the sign-in finds its held host by UUID. A
// UUID that MySQL compares equal to an empty one doesn't name a host. Enrollment keeps a stored UUID, so that's the one hostID gets.
func (ds *Datastore) windowsZeroTouchHostUUIDFree(ctx context.Context, hostUUID string, hostID uint) (bool, error) {
	var taken bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &taken, `
SELECT ? = '' OR EXISTS (
	SELECT 1 FROM hosts WHERE uuid = COALESCE((SELECT NULLIF(uuid, '') FROM hosts WHERE id = ?), ?) AND id <> ?
)`, hostUUID, hostID, hostUUID, hostID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "check windows zero-touch host uuid")
	}
	return !taken, nil
}

func (ds *Datastore) GetWindowsZeroTouchHost(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
	var h fleet.WindowsZeroTouchHost
	err := sqlx.GetContext(ctx, ds.reader(ctx), &h,
		`SELECT `+windowsZeroTouchHostColumns+` FROM windows_zero_touch_hosts WHERE host_id = ?`, hostID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("WindowsZeroTouchHost").WithID(hostID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get windows zero-touch host")
	}
	return &h, nil
}

func (ds *Datastore) GetWindowsZeroTouchHostByHostUUID(ctx context.Context, hostUUID string) (*fleet.WindowsZeroTouchHost, error) {
	// Hosts can share a UUID, for example clones. A held one decides, because the sign-in only exists for it.
	const stmt = `
SELECT wzt.host_id, wzt.status, wzt.sign_in_token, wzt.hold_ended_at, wzt.created_at, wzt.updated_at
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
	if status == fleet.WindowsZeroTouchSettingUp {
		return false, ctxerr.New(ctx, "a windows zero-touch host starts setting up only at its end user's sign-in")
	}
	var changed bool
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error
		changed, err = ds.setWindowsZeroTouchHostStatusDB(ctx, tx, hostID, status)
		return err
	})
	return changed, err
}

func (ds *Datastore) SignInWindowsZeroTouchHost(ctx context.Context, hostID uint, signInToken, idpAcctUUID string) (bool, string, error) {
	var signedIn bool
	var previousAcctUUID string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		signedIn, previousAcctUUID = false, ""
		var zt fleet.WindowsZeroTouchHost
		err := sqlx.GetContext(ctx, tx, &zt,
			`SELECT `+windowsZeroTouchHostColumns+` FROM windows_zero_touch_hosts WHERE host_id = ? FOR UPDATE`, hostID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get windows zero-touch host to sign in")
		}
		// Checked under the row lock, so a token signs in only one end user.
		if !zt.SignInTokenMatches(signInToken) {
			return nil
		}

		var hostUUID string
		if err := sqlx.GetContext(ctx, tx, &hostUUID, `SELECT uuid FROM hosts WHERE id = ?`, hostID); err != nil {
			return ctxerr.Wrap(ctx, err, "get uuid of windows zero-touch host")
		}
		// The host enrolled before its end user signed in, so the sign-in records the end user the way orbit enrollment does.
		if previousAcctUUID, err = associateHostMDMIdPAccountDB(ctx, tx, hostUUID, idpAcctUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "associate windows zero-touch host with idp account")
		}
		// Returned rather than logged: after a deadlock MySQL has already rolled the transaction back, and ending the hold anyway would use up
		// the token without recording the end user.
		if _, err := reconcileHostEmailsFromMdmIdpAccountsDB(ctx, tx, ds.logger, hostID); err != nil {
			return ctxerr.Wrap(ctx, err, "reconcile idp emails of windows zero-touch host")
		}
		signedIn, err = ds.setWindowsZeroTouchHostStatusDB(ctx, tx, hostID, fleet.WindowsZeroTouchSettingUp)
		return err
	})
	if err != nil {
		return false, "", err
	}
	return signedIn, previousAcctUUID, nil
}

func (ds *Datastore) setWindowsZeroTouchHostStatusDB(ctx context.Context, tx sqlx.ExtContext, hostID uint,
	status fleet.WindowsZeroTouchStatus,
) (bool, error) {
	from := fleet.WindowsZeroTouchTransitionFrom(status)
	if len(from) == 0 {
		return false, ctxerr.Errorf(ctx, "invalid windows zero-touch status %q", status)
	}
	stmt, args, err := sqlx.In(`
UPDATE windows_zero_touch_hosts
SET status = ?, sign_in_token = NULL, hold_ended_at = COALESCE(hold_ended_at, NOW(6))
WHERE host_id = ? AND status IN (?)`, status, hostID, from)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "build windows zero-touch status update")
	}
	res, err := tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "set windows zero-touch host status")
	}
	// The status always changes when the row matches, so the matched count that clientFoundRows reports is the changed count.
	n, err := res.RowsAffected()
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "rows affected by windows zero-touch status update")
	}
	if n == 0 {
		return false, nil
	}
	// Scripts and installs queued while the host was held start now. For a host whose queue is already running, this does nothing.
	if _, err := ds.activateNextUpcomingActivity(ctx, tx, hostID, ""); err != nil {
		return false, ctxerr.Wrap(ctx, err, "activate next upcoming activity after windows zero-touch hold")
	}
	ds.notifyOrbitConfig(ctx, tx, fleet.AgentWSReasonMDM, hostID)
	return true, nil
}
