package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	notifications_api "github.com/fleetdm/fleet/v4/server/notifications/api"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/jmoiron/sqlx"
)

func cleanupPatchNotificationsOnTeamChange(ctx context.Context, tx sqlx.ExtContext, hostIDs []uint, teamID *uint) error {
	// A locking read sees apps a host lock callback committed while the transfer waited on the host rows, which the
	// transaction's snapshot predates. The forced indexes and join order keep its locks on the moved hosts' notifications.
	selectStmt, args, err := sqlx.In(`
SELECT pna.notification_uuid, pna.software_title_id
FROM notifications_end_user neu FORCE INDEX (idx_notifications_end_user_host)
	STRAIGHT_JOIN patch_notification_apps pna FORCE INDEX (PRIMARY) ON pna.notification_uuid = neu.uuid
	LEFT JOIN software_installers si ON si.id = pna.software_installer_id
WHERE neu.host_id IN (?)
	AND (
		neu.status IN (?, ?)
		OR (neu.status = ? AND pna.install_queued = 0 AND pna.updated_in_inventory = 0)
	)
	AND (si.id IS NULL OR si.global_or_team_id <> ?)
FOR UPDATE OF neu, pna
`, hostIDs, notifications_api.EndUserNotificationPending, notifications_api.EndUserNotificationDispatched,
		notifications_api.EndUserNotificationActed, ptr.ValOrZero(teamID))
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build select patch notification apps outside fleet statement")
	}
	var apps []struct {
		NotificationUUID string `db:"notification_uuid"`
		SoftwareTitleID  uint   `db:"software_title_id"`
	}
	if err := sqlx.SelectContext(ctx, tx, &apps, selectStmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "select patch notification apps outside fleet")
	}
	if len(apps) == 0 {
		return nil
	}

	// Keep these small, because MySQL falls back to a full scan, which locks every row, when an IN list is long
	// for the size of the table.
	const writeBatchSize = 1000

	notificationUUIDs := make([]string, 0, len(apps))
	for batch := range slices.Chunk(apps, writeBatchSize) {
		deleteArgs := make([]any, 0, 2*len(batch))
		for _, app := range batch {
			notificationUUIDs = append(notificationUUIDs, app.NotificationUUID)
			deleteArgs = append(deleteArgs, app.NotificationUUID, app.SoftwareTitleID)
		}
		deleteStmt := `DELETE FROM patch_notification_apps WHERE (notification_uuid, software_title_id) IN (` +
			strings.TrimSuffix(strings.Repeat("(?, ?),", len(batch)), ",") + `)`
		if _, err := tx.ExecContext(ctx, deleteStmt, deleteArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "delete patch notification apps outside fleet")
		}
	}

	slices.Sort(notificationUUIDs)
	// Written here rather than through the notifications service so it commits with the transfer.
	// Render would fail a pending one anyway, but only after the host ran the script for it.
	for batch := range slices.Chunk(slices.Compact(notificationUUIDs), writeBatchSize) {
		failStmt, args, err := sqlx.In(`
UPDATE notifications_end_user neu
SET neu.status = ?, neu.last_reason = ?
WHERE neu.uuid IN (?)
	AND neu.status IN (?, ?)
	AND NOT EXISTS (SELECT 1 FROM patch_notification_apps pna WHERE pna.notification_uuid = neu.uuid)
`, notifications_api.EndUserNotificationFailed, notifications_api.EndUserNotificationReasonNothingToShow, batch,
			notifications_api.EndUserNotificationPending, notifications_api.EndUserNotificationDispatched)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build fail patch notifications with no apps statement")
		}
		if _, err := tx.ExecContext(ctx, failStmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "fail patch notifications with no apps")
		}
	}
	return nil
}

func (ds *Datastore) PatchNotificationExistsForApp(ctx context.Context, hostID uint, softwareTitleID uint) (bool, error) {
	const selectStmt = `
SELECT 1
FROM patch_notification_apps pna
	JOIN notifications_end_user neu ON neu.uuid = pna.notification_uuid
	LEFT JOIN policies p ON p.id = pna.policy_id AND p.pending_deletion = 0
WHERE neu.host_id = ?
	AND neu.status IN (?, ?)
	AND pna.software_title_id = ?
	-- skip a notification that no longer patches the app because its policy changed patch option
	AND IF(neu.kind = ?, p.patch_deadline <=> 1, p.id IS NULL OR p.notify_before_patching = 1)
LIMIT 1
`

	var exists bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &exists, selectStmt,
		hostID, notifications_api.EndUserNotificationPending, notifications_api.EndUserNotificationDispatched,
		softwareTitleID, fleet.PatchDeadlineNotificationKind,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, ctxerr.Wrap(ctx, err, "check patch notification exists for app")
	}
	return exists, nil
}

func (ds *Datastore) GetHostPatchDeadlineAt(ctx context.Context, hostID uint) (*time.Time, error) {
	// install_at is set once the first toast displays, until then the toast is due 1 hour before the deadline
	const selectStmt = `
SELECT COALESCE(pn.install_at, neu.next_attempt_at + INTERVAL 1 HOUR) AS patch_deadline_at
FROM notifications_end_user neu
	JOIN patch_notifications pn ON pn.notification_uuid = neu.uuid
WHERE neu.host_id = ?
	AND neu.kind = ?
	AND neu.status IN (?, ?)
	-- an app left to patch, whose policy still has the deadline
	AND EXISTS (
		SELECT 1
		FROM patch_notification_apps pna
			JOIN policies p ON p.id = pna.policy_id
		WHERE pna.notification_uuid = neu.uuid AND p.patch_deadline = 1
	)
ORDER BY patch_deadline_at
LIMIT 1
`

	var at *time.Time
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &at, selectStmt, hostID, fleet.PatchDeadlineNotificationKind,
		notifications_api.EndUserNotificationPending, notifications_api.EndUserNotificationDispatched,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "get host patch deadline at")
	}
	return at, nil
}

func (ds *Datastore) DisplayedPatchNotificationExistsForApp(ctx context.Context, hostID uint, softwareTitleID uint) (bool, error) {
	// match only a displayed notification, displayed_at is what sets install_at
	const selectStmt = `
SELECT 1
FROM patch_notification_apps pna
	JOIN notifications_end_user neu ON neu.uuid = pna.notification_uuid
	LEFT JOIN policies p ON p.id = pna.policy_id AND p.pending_deletion = 0
WHERE neu.host_id = ?
	AND neu.status = ?
	AND neu.displayed_at IS NOT NULL
	AND pna.software_title_id = ?
	-- skip a notification that no longer patches the app because its policy changed patch option
	AND IF(neu.kind = ?, p.patch_deadline <=> 1, p.id IS NULL OR p.notify_before_patching = 1)
LIMIT 1
`

	var exists bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &exists, selectStmt,
		hostID, notifications_api.EndUserNotificationDispatched, softwareTitleID, fleet.PatchDeadlineNotificationKind,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, ctxerr.Wrap(ctx, err, "check displayed patch notification exists for app")
	}
	return exists, nil
}

func (ds *Datastore) NewPatchNotification(ctx context.Context, notificationUUID string) error {
	const insertStmt = `INSERT INTO patch_notifications (notification_uuid) VALUES (?)`

	if _, err := ds.writer(ctx).ExecContext(ctx, insertStmt, notificationUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "insert patch notification")
	}
	return nil
}

func (ds *Datastore) AddPatchNotificationApp(ctx context.Context, notificationUUID string, app fleet.PatchNotificationApp) error {
	// Two skips for the same app can pass PatchNotificationExistsForApp before either has inserted,
	// so a duplicate is a no-op rather than an error. Not INSERT IGNORE, which would also swallow
	// a bad notification_uuid or a deleted software title.
	const insertStmt = `
INSERT INTO patch_notification_apps
	(notification_uuid, policy_id, software_title_id, software_installer_id)
VALUES (?, ?, ?, ?)
ON DUPLICATE KEY UPDATE software_title_id = software_title_id
`

	if _, err := ds.writer(ctx).ExecContext(ctx, insertStmt,
		notificationUUID, app.PolicyID, app.SoftwareTitleID, app.SoftwareInstallerID,
	); err != nil {
		return ctxerr.Wrap(ctx, err, "insert patch notification app")
	}
	return nil
}

func (ds *Datastore) SetPatchNotificationAppsQueued(ctx context.Context, notificationUUID string, softwareTitleIDs []uint) error {
	if len(softwareTitleIDs) == 0 {
		return nil
	}

	stmt, args, err := sqlx.In(`
UPDATE patch_notification_apps SET install_queued = 1
WHERE notification_uuid = ? AND software_title_id IN (?)
`, notificationUUID, softwareTitleIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build set patch notification apps queued update")
	}

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "set patch notification apps queued")
	}
	return nil
}

func (ds *Datastore) SetPatchNotificationAppsUpdatedInInventory(ctx context.Context, notificationUUID string, softwareTitleIDs []uint) error {
	if len(softwareTitleIDs) == 0 {
		return nil
	}

	stmt, args, err := sqlx.In(`
UPDATE patch_notification_apps SET updated_in_inventory = 1
WHERE notification_uuid = ? AND software_title_id IN (?)
`, notificationUUID, softwareTitleIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build set patch notification apps updated in inventory update")
	}

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "set patch notification apps updated in inventory")
	}
	return nil
}

func (ds *Datastore) DeletePatchNotificationApps(ctx context.Context, notificationUUID string, softwareTitleIDs []uint) error {
	if len(softwareTitleIDs) == 0 {
		return nil
	}

	stmt, args, err := sqlx.In(`
DELETE FROM patch_notification_apps
WHERE notification_uuid = ? AND software_title_id IN (?)
`, notificationUUID, softwareTitleIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build delete patch notification apps statement")
	}

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "delete patch notification apps")
	}
	return nil
}

func (ds *Datastore) FailPatchNotificationWithNoApps(ctx context.Context, notificationUUID string) error {
	// The apps are checked in the update itself, so an app that joined after the caller found none keeps the
	// notification open. A failed row with url_unresolved is one this already closed: the stand-in result of a
	// duplicate script fetch records that reason over nothing_to_show.
	const failStmt = `
UPDATE notifications_end_user neu
SET neu.status = ?, neu.last_reason = ?
WHERE neu.uuid = ?
	AND (neu.status IN (?, ?) OR (neu.status = ? AND neu.last_reason = ?))
	AND NOT EXISTS (SELECT 1 FROM patch_notification_apps pna WHERE pna.notification_uuid = neu.uuid)
`

	if _, err := ds.writer(ctx).ExecContext(ctx, failStmt,
		notifications_api.EndUserNotificationFailed, notifications_api.EndUserNotificationReasonNothingToShow, notificationUUID,
		notifications_api.EndUserNotificationPending, notifications_api.EndUserNotificationDispatched,
		notifications_api.EndUserNotificationFailed, notifications_api.EndUserNotificationReasonURLUnresolved,
	); err != nil {
		return ctxerr.Wrap(ctx, err, "fail patch notification with no apps")
	}
	return nil
}

func (ds *Datastore) GetPatchNotification(ctx context.Context, notificationUUID string) (*fleet.PatchNotification, error) {
	const selectStmt = `SELECT notification_uuid, install_at FROM patch_notifications WHERE notification_uuid = ?`

	var patchNotification fleet.PatchNotification
	// reads the primary because the display that sets the deadline can be seconds old
	err := sqlx.GetContext(ctx, ds.writer(ctx), &patchNotification, selectStmt, notificationUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "get patch notification")
	}
	return &patchNotification, nil
}

func (ds *Datastore) SetPatchNotificationInstallAt(ctx context.Context, notificationUUID string, installAt time.Time) (time.Time, error) {
	// GREATEST means the deadline only ever moves later, so every notice the end user actually sees
	// gets its full lead time even when the toast takes a while to reach the screen.
	//
	// The insert makes the deadline recordable even for a notification with no patch_notifications
	// row. Creation writes that row first so it is always there, and a notification without one would
	// otherwise display to the end user and never be patched.
	const upsertStmt = `
INSERT INTO patch_notifications (notification_uuid, install_at) VALUES (?, ?)
ON DUPLICATE KEY UPDATE install_at = GREATEST(COALESCE(install_at, VALUES(install_at)), VALUES(install_at))
`

	if _, err := ds.writer(ctx).ExecContext(ctx, upsertStmt, notificationUUID, installAt); err != nil {
		return time.Time{}, ctxerr.Wrap(ctx, err, "set patch notification install at")
	}

	const selectStmt = `SELECT install_at FROM patch_notifications WHERE notification_uuid = ?`

	var stored *time.Time
	if err := sqlx.GetContext(ctx, ds.writer(ctx), &stored, selectStmt, notificationUUID); err != nil {
		return time.Time{}, ctxerr.Wrap(ctx, err, "get patch notification install at")
	}
	// only reachable if the deadline was cleared between the two statements
	if stored == nil {
		return time.Time{}, ctxerr.Errorf(ctx, "patch notification %s has no install at", notificationUUID)
	}
	return *stored, nil
}

func (ds *Datastore) ListPatchNotificationsDue(ctx context.Context, cutoff time.Time, limit int) ([]fleet.PatchNotificationDue, error) {
	// host_online matches the online status on the host list: the shorter check-in interval, plus a grace period for a late check-in
	selectStmt := fmt.Sprintf(`
SELECT
	pn.notification_uuid,
	pn.install_at,
	neu.host_id,
	neu.status,
	neu.payload,
	neu.displayed_at,
	DATE_ADD(
		COALESCE(hst.seen_time, h.created_at),
		INTERVAL LEAST(h.distributed_interval, h.config_tls_refresh) + %d SECOND
	) > NOW(6) AS host_online
FROM
	patch_notifications pn
	JOIN notifications_end_user neu ON neu.uuid = pn.notification_uuid
	JOIN hosts h ON h.id = neu.host_id
	LEFT JOIN host_seen_times hst ON hst.host_id = h.id
WHERE
	pn.install_at IS NOT NULL
	AND pn.install_at <= ?
	AND (
		-- still being delivered
		neu.status IN (?, ?)
		-- status is acted (user clicked update now) and left with an app whose install never queued, skipping apps the inventory showed as updated
		OR (
			neu.status = ?
			AND EXISTS (
				SELECT 1
				FROM patch_notification_apps unhandled
				WHERE unhandled.notification_uuid = pn.notification_uuid AND unhandled.install_queued = 0 AND unhandled.updated_in_inventory = 0
			)
		)
	)
	-- For 5 minute reminder: 1 hour notification was displayed
	-- For force installs: 5 minute reminder was displayed
	AND neu.displayed_at IS NOT NULL
ORDER BY pn.install_at
LIMIT ?
`, fleet.OnlineIntervalBuffer)

	var due []fleet.PatchNotificationDue
	// reads the primary because the display that sets the deadline can be seconds old
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &due, selectStmt,
		cutoff, notifications_api.EndUserNotificationPending, notifications_api.EndUserNotificationDispatched,
		notifications_api.EndUserNotificationActed, limit,
	); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list patch notifications due")
	}
	return due, nil
}

func (ds *Datastore) ListPatchNotificationApps(ctx context.Context, notificationUUID string) ([]fleet.PatchNotificationAppDetail, error) {
	const selectStmt = `
SELECT
	p.id AS policy_id,
	pna.software_title_id,
	pna.software_installer_id,
	pna.install_queued,
	pna.updated_in_inventory,
	pna.created_at,
	COALESCE(st.name, '') AS name,
	COALESCE(NULLIF(stdn.display_name, ''), st.name, '') AS display_name,
	NULLIF(stdn.display_name, '') AS display_name_override,
	COALESCE(si.version, '') AS installer_version,
	sti.software_title_id IS NOT NULL AS has_icon,
	NOT IF(neu.kind = ?, p.patch_deadline <=> 1, p.id IS NULL OR p.notify_before_patching = 1) AS policy_option_changed
FROM patch_notification_apps pna
	JOIN notifications_end_user neu ON neu.uuid = pna.notification_uuid
	JOIN hosts h ON h.id = neu.host_id
	LEFT JOIN policies p ON p.id = pna.policy_id AND p.pending_deletion = 0
	LEFT JOIN software_titles st ON st.id = pna.software_title_id
	LEFT JOIN software_installers si ON si.id = pna.software_installer_id
	LEFT JOIN software_title_display_names stdn
		ON stdn.software_title_id = pna.software_title_id AND stdn.team_id = COALESCE(h.team_id, 0)
	LEFT JOIN software_title_icons sti
		ON sti.software_title_id = pna.software_title_id AND sti.team_id = COALESCE(h.team_id, 0)
WHERE pna.notification_uuid = ?
ORDER BY display_name, pna.software_title_id
`

	var apps []fleet.PatchNotificationAppDetail
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &apps, selectStmt, fleet.PatchDeadlineNotificationKind, notificationUUID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list patch notification apps")
	}
	return apps, nil
}

func (ds *Datastore) ListPatchNotificationAppInstallStatuses(ctx context.Context, notificationUUID string) (map[uint]fleet.SoftwareInstallerStatus, error) {
	// Match every installer the title has, not the nullable host_software_installs.software_title_id,
	// so an install recorded against a different installer id for the title still reports. Skip installs
	// older than the app's row, which patched an earlier version. Read execution_status rather than
	// status, which nulls out once the app leaves the host's inventory, so uninstalling a patched app
	// does not put its row back to installing. Leave out installs that carry the app open query unless they
	// installed, because a skip while the app is open is recorded as a failed install.
	const selectStmt = `
SELECT
	pna.software_title_id,
	hsi.execution_status AS status
FROM patch_notification_apps pna
	JOIN notifications_end_user neu ON neu.uuid = pna.notification_uuid
	JOIN software_installers si ON si.title_id = pna.software_title_id
	JOIN host_software_installs hsi ON hsi.software_installer_id = si.id
		AND hsi.host_id = neu.host_id
		AND hsi.updated_at > pna.created_at
		AND (hsi.override_pre_install_query = 0 OR hsi.execution_status = ?)
		AND hsi.execution_status IS NOT NULL
WHERE pna.notification_uuid = ?
ORDER BY hsi.id
`

	var rows []struct {
		SoftwareTitleID uint                          `db:"software_title_id"`
		Status          fleet.SoftwareInstallerStatus `db:"status"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, selectStmt, fleet.SoftwareInstalled, notificationUUID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list patch notification app install statuses")
	}

	// Keep the newest install for each title, which the oldest-first ordering leaves last in the map.
	statuses := make(map[uint]fleet.SoftwareInstallerStatus, len(rows))
	for _, row := range rows {
		statuses[row.SoftwareTitleID] = row.Status
	}
	return statuses, nil
}

// ListPatchNotificationAppsForNotifications leaves out the names and icons the toast is built from,
// because RemindAndInstallDuePatches matches versions and queues installs without displaying anything.
func (ds *Datastore) ListPatchNotificationAppsForNotifications(ctx context.Context, notificationUUIDs []string) (map[string][]fleet.PatchNotificationAppDetail, error) {
	if len(notificationUUIDs) == 0 {
		return nil, nil
	}

	stmt, args, err := sqlx.In(`
SELECT
	pna.notification_uuid,
	p.id AS policy_id,
	pna.software_title_id,
	pna.software_installer_id,
	pna.install_queued,
	pna.updated_in_inventory,
	pna.created_at,
	COALESCE(si.version, '') AS installer_version,
	NOT IF(neu.kind = ?, p.patch_deadline <=> 1, p.id IS NULL OR p.notify_before_patching = 1) AS policy_option_changed
FROM patch_notification_apps pna
	JOIN notifications_end_user neu ON neu.uuid = pna.notification_uuid
	LEFT JOIN software_installers si ON si.id = pna.software_installer_id
	LEFT JOIN policies p ON p.id = pna.policy_id AND p.pending_deletion = 0
WHERE pna.notification_uuid IN (?)
`, fleet.PatchDeadlineNotificationKind, notificationUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build list patch notification apps for notifications statement")
	}

	var apps []fleet.PatchNotificationAppDetail
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &apps, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list patch notification apps for notifications")
	}

	byNotification := make(map[string][]fleet.PatchNotificationAppDetail, len(notificationUUIDs))
	for _, app := range apps {
		byNotification[app.NotificationUUID] = append(byNotification[app.NotificationUUID], app)
	}
	return byNotification, nil
}
