package mysql

// Apple MDM commands in the datastore.
//
// Belongs here: command lookups and results, pending and cancelled commands, tracking and cleanup
// of refetch commands, devices due for a refetch, and the state left by lock and lost mode
// commands, including device location.
//
// Does not belong here: retention cleanup of nanoMDM commands (apple_mdm_cleanups.go), the lock and
// wipe status of a host (scripts.go), and certificate renewal commands (apple_mdm_cert_renewal.go).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"

	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

// hostMDMCommandsBatchSize bounds the rows per statement when inserting or deleting host MDM
// commands. This is a var so that it can be modified in tests.
var hostMDMCommandsBatchSize = 10000

func (ds *Datastore) GetMDMAppleCommandRequestType(ctx context.Context, commandUUID string) (string, error) {
	var rt string
	err := sqlx.GetContext(ctx, ds.reader(ctx), &rt, `SELECT request_type FROM nano_commands WHERE command_uuid = ?`, commandUUID)
	if err == sql.ErrNoRows {
		return "", ctxerr.Wrap(ctx, notFound("MDMAppleCommand").WithName(commandUUID))
	}
	return rt, err
}

func (ds *Datastore) IsMDMAppleCommandQueuedForEnrollment(ctx context.Context, enrollmentID, commandUUID string) (bool, error) {
	var exists bool
	// primary, like nanomdm's StoreCommandReport, so a just-enqueued command isn't missed due to replica lag
	err := sqlx.GetContext(ctx, ds.writer(ctx), &exists,
		`SELECT EXISTS(SELECT 1 FROM nano_enrollment_queue WHERE id = ? AND command_uuid = ?)`, enrollmentID, commandUUID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "check command queued for enrollment")
	}
	return exists, nil
}

func (ds *Datastore) GetVPPCommandResults(ctx context.Context, commandUUID string, hostUUID string) ([]*fleet.MDMCommandResult, error) {
	var results []*fleet.MDMCommandResult
	err := sqlx.SelectContext(
		ctx,
		ds.reader(ctx),
		&results,
		`
SELECT
	ncr.id as host_uuid,
	ncr.command_uuid,
	ncr.status,
	ncr.result,
	ncr.updated_at,
	nc.request_type,
	nc.command as payload,
	nc.name
FROM
	nano_command_results ncr
INNER JOIN
	nano_commands nc ON ncr.command_uuid = nc.command_uuid AND ncr.id = ? AND ncr.command_uuid = ?
LEFT JOIN
	host_vpp_software_installs hvsi ON ncr.command_uuid = hvsi.command_uuid
LEFT JOIN
	upcoming_activities ua ON ncr.command_uuid = ua.execution_id AND ua.activity_type = 'software_install'
WHERE
	ua.id IS NOT NULL OR
	hvsi.id IS NOT NULL
`, hostUUID, commandUUID,
	)

	if err == sql.ErrNoRows || len(results) == 0 {
		var validCommandExists bool
		err = sqlx.GetContext(
			ctx,
			ds.reader(ctx),
			&validCommandExists,
			`SELECT COUNT(*) > 0 command_exists
					FROM hosts h
					LEFT JOIN host_vpp_software_installs hvsi ON h.id = hvsi.host_id AND hvsi.command_uuid = ?
					LEFT JOIN upcoming_activities ua ON h.id = ua.host_id AND ua.execution_id = ?
					WHERE h.uuid = ? AND (hvsi.id IS NOT NULL OR ua.id IS NOT NULL)`,
			commandUUID,
			commandUUID,
			hostUUID,
		)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get vpp command existence")
		}
		if validCommandExists {
			return nil, nil // no results, but command did reference a VPP install
		}
		return nil, notFound("HostMDMCommand").WithName(commandUUID)
	}

	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get vpp command results")
	}
	return results, nil
}

func (ds *Datastore) GetMDMAppleCommandResults(ctx context.Context, commandUUID string, hostUUID string) ([]*fleet.MDMCommandResult, error) {
	query := `
SELECT
	nq.id AS host_uuid,
	nc.command_uuid,
	COALESCE(ncr.updated_at, nc.created_at) AS updated_at,
	COALESCE(ncr.status, 'Pending') AS status,
	request_type,
	nc.command AS payload,
	COALESCE(ncr.result, '') AS result,
	nc.name
FROM
	nano_enrollment_queue nq
	JOIN nano_commands nc ON nq.command_uuid = nc.command_uuid
	LEFT JOIN nano_command_results ncr ON nq.id = ncr.id
		AND nc.command_uuid = ncr.command_uuid
WHERE
	nq.active = 1
	AND nc.command_uuid = ?`

	args := []any{commandUUID}
	if hostUUID != "" {
		query += " AND nq.id = ?"
		args = append(args, hostUUID)
	}

	var results []*fleet.MDMCommandResult
	err := sqlx.SelectContext(
		ctx,
		ds.reader(ctx),
		&results,
		query,
		args...,
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get command results")
	}
	return results, nil
}

// MDMLockCleanupMinutes is the minimum number of minutes that must have elapsed
// since unlock_ref was set before CleanAppleMDMLock will clear the lock state.
// This prevents the trailing Idle check-in (sent by the device right after
// acknowledging the lock command) from prematurely clearing the lock state.
const MDMLockCleanupMinutes = 1

func (ds *Datastore) CleanAppleMDMLock(ctx context.Context, hostUUID string) error {
	stmt := fmt.Sprintf(`
UPDATE host_mdm_actions hma
JOIN hosts h ON hma.host_id = h.id
SET hma.unlock_ref = NULL,
    hma.lock_ref = NULL,
    hma.unlock_pin = NULL
WHERE h.uuid = ? AND (
	(hma.unlock_ref IS NOT NULL AND hma.unlock_pin IS NOT NULL AND h.platform = 'darwin'
		AND (STR_TO_DATE(hma.unlock_ref, '%%Y-%%m-%%d %%H:%%i:%%s') IS NULL
			OR STR_TO_DATE(hma.unlock_ref, '%%Y-%%m-%%d %%H:%%i:%%s') <= UTC_TIMESTAMP() - INTERVAL %d MINUTE))
	OR (hma.unlock_ref IS NOT NULL AND (h.platform = 'ios' OR h.platform = 'ipados'))
)`, MDMLockCleanupMinutes)

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "cleaning up macOS lock")
	}

	return nil
}

// ListIOSAndIPadOSToRefetch returns up to `limit` iPhones/iPads that should be
// refetched (their details haven't been updated in the given `interval`, or
// they were just enrolled and have refetch_requested=1 still waiting to be
// cleared by the DeviceInformation ack), longest-waiting first. Hosts that
// already have every refetch command outstanding are skipped.
func (ds *Datastore) ListIOSAndIPadOSToRefetch(ctx context.Context, interval time.Duration, limit int) (devices []fleet.AppleDevicesToRefetch,
	err error,
) {
	// The detail_updated_at staleness check alone skips freshly-enrolled hosts
	// (their timestamp is set to the enroll time), which would otherwise wait
	// up to `interval` before getting their first inventory. The
	// refetch_requested branch lets the next cron tick pick up brand-new
	// BYOD/manual iOS hosts (set during MDMAppleUpsertHost) and gets cleared
	// by the DeviceInformation ack handler, so we don't end up resending on
	// every tick after the first refetch.
	//
	// Offline devices never ack, so they keep their tracking rows and stale
	// detail_updated_at; without the "< 3 outstanding" filter they would fill
	// every batch. Each branch is a single (platform, refetch_requested) range
	// of idx_hosts_platform_refetch_detail read in detail_updated_at order, so
	// it stops at the limit instead of scanning every mobile host.
	const branchSelect = `
	(SELECT h.id, h.uuid, h.platform, h.refetch_requested, h.detail_updated_at
	FROM hosts h FORCE INDEX (idx_hosts_platform_refetch_detail)
		INNER JOIN nano_enrollments ne ON ne.id = h.uuid AND ne.enabled = 1
	WHERE TRIM(h.uuid) != ''
		AND (SELECT COUNT(*) FROM host_mdm_commands hmc
			WHERE hmc.host_id = h.id AND hmc.command_type IN (?)) < ?`
	const requestedBranch = branchSelect + `
		AND h.platform = ? AND h.refetch_requested = 1
	ORDER BY h.detail_updated_at
	LIMIT ?)`
	const staleBranch = branchSelect + `
		AND h.platform = ? AND h.refetch_requested = 0
		AND h.detail_updated_at < NOW() - INTERVAL ? SECOND
	ORDER BY h.detail_updated_at
	LIMIT ?)`
	const hostsStmt = `
SELECT
	c.id as host_id,
	c.uuid as uuid,
	c.platform,
	hmdm.installed_from_dep,
	hmdm.is_personal_enrollment,
	(SELECT JSON_ARRAYAGG(hmc.command_type) FROM host_mdm_commands hmc
		WHERE hmc.host_id = c.id AND hmc.command_type IN (?)) as commands_already_sent
FROM (%s
) c
	INNER JOIN host_mdm hmdm ON hmdm.host_id = c.id
ORDER BY c.refetch_requested DESC, c.detail_updated_at, c.id
LIMIT ?`

	refetchTypes := []string{
		fleet.RefetchAppsCommandUUIDPrefix,
		fleet.RefetchCertsCommandUUIDPrefix,
		fleet.RefetchDeviceCommandUUIDPrefix,
	}
	args := []any{refetchTypes}
	var branches []string
	for _, platform := range []string{"ios", "ipados", "tvos"} {
		branches = append(branches, requestedBranch, staleBranch)
		args = append(
			args,
			refetchTypes, len(refetchTypes), platform, limit,
			refetchTypes, len(refetchTypes), platform, int(interval.Seconds()), limit,
		)
	}
	args = append(args, limit)
	stmt, args, err := sqlx.In(fmt.Sprintf(hostsStmt, strings.Join(branches, " UNION ALL ")), args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "sqlx.In for list iOS and iPadOS to refetch")
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &devices, stmt, args...); err != nil {
		return nil, err
	}

	return devices, nil
}

func (ds *Datastore) GetEnrollmentIDsWithPendingMDMAppleCommands(ctx context.Context) (uuids []string, err error) {
	const stmt = `
SELECT DISTINCT
    neq.id
FROM
    nano_enrollment_queue neq
    LEFT JOIN nano_command_results ncr ON ncr.command_uuid = neq.command_uuid
    AND ncr.id = neq.id
WHERE
    neq.active = 1
    AND ncr.status IS NULL
    AND neq.created_at >= NOW() - INTERVAL 7 DAY
    AND neq.priority IN (0, 1)
ORDER BY RAND()
LIMIT 500
`

	var deviceUUIDs []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &deviceUUIDs, stmt); err != nil {
		return nil, err
	}

	return deviceUUIDs, nil
}

func (ds *Datastore) AddHostMDMCommands(ctx context.Context, commands []fleet.HostMDMCommand) error {
	if len(commands) == 0 {
		return nil
	}

	// A UUID-less writer must not downgrade a recorded UUID to NULL: that
	// would strip the row of its ack-matching protection and reintroduce the
	// duplicate-enqueue bug for whichever flow recorded it.
	const baseStmt = `
		INSERT INTO host_mdm_commands (host_id, command_type, command_uuid)
		VALUES %s
		ON DUPLICATE KEY UPDATE
		command_uuid = COALESCE(NULLIF(VALUES(command_uuid), ''), command_uuid)`

	// All batches commit together: callers track commands before enqueueing
	// them, so a partially applied insert would leave rows for commands that
	// were never sent.
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		for i := 0; i < len(commands); i += hostMDMCommandsBatchSize {
			start := i
			end := min(i+hostMDMCommandsBatchSize, len(commands))
			totalToProcess := end - start
			const numberOfArgsPerInsert = 3 // number of ? in each VALUES clause
			// NULLIF keeps rows from non-adopting flows on the legacy NULL
			// semantics instead of storing an empty string.
			values := strings.TrimSuffix(
				strings.Repeat("(?,?,NULLIF(?, '')),", totalToProcess), ",",
			)
			stmt := fmt.Sprintf(baseStmt, values)
			args := make([]any, 0, totalToProcess*numberOfArgsPerInsert)
			for j := start; j < end; j++ {
				item := commands[j]
				args = append(
					args, item.HostID, item.CommandType, item.CommandUUID,
				)
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "insert into host_mdm_commands")
			}
		}
		return nil
	})
}

func (ds *Datastore) GetHostMDMCommands(ctx context.Context, hostID uint) (commands []fleet.HostMDMCommand, err error) {
	const stmt = `SELECT host_id, command_type, COALESCE(command_uuid, '') AS command_uuid FROM host_mdm_commands WHERE host_id = ?`
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &commands, stmt, hostID); err != nil {
		return nil, err
	}
	return commands, nil
}

func (ds *Datastore) RemoveHostMDMCommand(ctx context.Context, command fleet.HostMDMCommand) error {
	// Without a UUID the caller can't say which command it means, so the row
	// goes regardless — the pre-UUID semantics, kept for flows that don't
	// record UUIDs yet.
	if command.CommandUUID == "" {
		const stmt = `
			DELETE FROM host_mdm_commands
			WHERE host_id = ? AND command_type = ?`
		if _, err := ds.writer(ctx).ExecContext(ctx, stmt, command.HostID, command.CommandType); err != nil {
			return ctxerr.Wrap(ctx, err, "delete from host_mdm_commands")
		}
		return nil
	}
	// With a UUID, only the matching row is cleared: an ack of a stale
	// duplicate must not clear the tracking for the newest command still in
	// the queue. NULL rows predate UUID recording and any ack clears them.
	const stmt = `
		DELETE FROM host_mdm_commands
		WHERE host_id = ? AND command_type = ? AND (command_uuid = ? OR command_uuid IS NULL)`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, command.HostID, command.CommandType, command.CommandUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "delete from host_mdm_commands by uuid")
	}
	return nil
}

func (ds *Datastore) RemoveHostMDMCommands(ctx context.Context, hostIDs []uint, commandType, commandUUID string) error {
	if len(hostIDs) == 0 {
		return nil
	}
	// Batched so the IN list stays under MySQL's 65,535 placeholder limit.
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return common_mysql.BatchProcessSimple(hostIDs, hostMDMCommandsBatchSize, func(batch []uint) error {
			// An empty commandUUID keeps the pre-UUID semantics: rows go
			// regardless. With a UUID, only rows tracking that command (or
			// pre-UUID rows) are removed, so a rollback can't delete a row
			// another flow legitimately tracked in the meantime.
			query := `
				DELETE FROM host_mdm_commands
				WHERE host_id IN (?) AND command_type = ?`
			queryArgs := []any{batch, commandType}
			if commandUUID != "" {
				query += ` AND (command_uuid = ? OR command_uuid IS NULL)`
				queryArgs = append(queryArgs, commandUUID)
			}
			stmt, args, err := sqlx.In(query, queryArgs...)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build delete from host_mdm_commands")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "batch delete from host_mdm_commands")
			}
			return nil
		})
	})
}

func (ds *Datastore) RemoveHostMDMCommandByHostUUID(ctx context.Context, hostUUID, commandType string) error {
	// A join and not `host_id = (SELECT id FROM hosts WHERE uuid = ?)`: hosts.uuid carries only a
	// non-unique index, so cloned VMs and double-enrolled devices can share one, and a scalar
	// subselect would raise ER_SUBQUERY_NO_1_ROW on exactly those hosts. Clearing the command for
	// every host holding that UUID is right anyway, since the MDM enrollment is keyed by UUID.
	const stmt = `
		DELETE hmc FROM host_mdm_commands hmc
		JOIN hosts h ON h.id = hmc.host_id
		WHERE h.uuid = ? AND hmc.command_type = ?`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID, commandType); err != nil {
		return ctxerr.Wrap(ctx, err, "delete from host_mdm_commands by host uuid")
	}
	return nil
}

func (ds *Datastore) CleanupHostMDMCommands(ctx context.Context) error {
	// A row with a UUID lives while that command is still outstanding in the nano
	// queue, using nano's own test (active, no result or only a NotNow) so the two
	// never disagree; matched on device_id so user-channel commands count. The
	// 1-hour grace covers a producer writing its row before enqueueing. Rows
	// without a UUID keep the old 1-day rule.
	const selectStmt = `
		SELECT hmc.host_id, hmc.command_type, hmc.command_uuid
		FROM host_mdm_commands AS hmc
		LEFT JOIN hosts h ON h.id = hmc.host_id
		WHERE h.id IS NULL
		OR (hmc.command_uuid IS NULL AND hmc.updated_at < NOW() - INTERVAL 1 DAY)
		OR (
			hmc.command_uuid IS NOT NULL
			AND hmc.updated_at < NOW() - INTERVAL 1 HOUR
			AND NOT EXISTS (
				SELECT 1
				FROM nano_enrollment_queue neq
				JOIN nano_enrollments ne ON ne.id = neq.id
				LEFT JOIN nano_command_results ncr
					ON ncr.id = neq.id AND ncr.command_uuid = neq.command_uuid
				WHERE neq.command_uuid = hmc.command_uuid
					AND ne.device_id = h.uuid
					AND neq.active = 1
					AND (ncr.status IS NULL OR ncr.status = 'NotNow')
			)
		)
		LIMIT 50000`

	type staleRow struct {
		HostID      uint    `db:"host_id"`
		CommandType string  `db:"command_type"`
		CommandUUID *string `db:"command_uuid"`
	}
	var stale []staleRow
	// Select from the primary and delete in short batches keyed on the row's full
	// identity, so a run never holds one long DELETE and a row re-tracked since the
	// select is left alone. The LIMIT just bounds a run; the next one takes the rest.
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &stale, selectStmt); err != nil {
		return ctxerr.Wrap(ctx, err, "select stale host_mdm_commands")
	}

	const deleteStmt = `DELETE FROM host_mdm_commands WHERE %s`
	return common_mysql.BatchProcessSimple(stale, hostMDMCommandsBatchSize, func(batch []staleRow) error {
		const numberOfArgsPerRow = 3
		conds := strings.TrimSuffix(
			strings.Repeat("(host_id = ? AND command_type = ? AND command_uuid <=> ?) OR ", len(batch)), " OR ",
		)
		args := make([]any, 0, len(batch)*numberOfArgsPerRow)
		for _, r := range batch {
			args = append(args, r.HostID, r.CommandType, r.CommandUUID)
		}
		if _, err := ds.writer(ctx).ExecContext(ctx, fmt.Sprintf(deleteStmt, conds), args...); err != nil {
			return ctxerr.Wrap(ctx, err, "batch delete stale host_mdm_commands")
		}
		return nil
	})
}

func (ds *Datastore) CleanupStaleNanoRefetchCommands(ctx context.Context, enrollmentID string, commandUUIDPrefix string, currentCommandUUID string, olderThan time.Duration) error {
	// Step 1: Get up to 3 old command UUIDs from nano_enrollment_queue for this
	// enrollment. The PK is (id, command_uuid) so filtering by id first is efficient,
	// and the LIKE prefix on command_uuid narrows within that enrollment's entries.
	// 3 may seem like too few but in load testing because of how often this runs it
	// was found that larger numbers can cause too much contention
	const selectOldCmds = `
		SELECT command_uuid FROM nano_enrollment_queue
		WHERE id = ?
		  AND command_uuid LIKE ?
		  AND command_uuid != ?
		  AND created_at < NOW() - INTERVAL ? SECOND
		LIMIT 3`

	var oldCmdUUIDs []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &oldCmdUUIDs, selectOldCmds, enrollmentID, commandUUIDPrefix+"%", currentCommandUUID, int(olderThan.Seconds())); err != nil {
		return ctxerr.Wrap(ctx, err, "select old nano refetch commands")
	}
	if len(oldCmdUUIDs) == 0 {
		return nil
	}

	// Step 2: From ncr, find which of those command UUIDs have been acknowledged or
	// errored for this enrollment. The PK (id, command_uuid) makes this efficient
	// since we provide both id and the command_uuid IN list. The result must be
	// old too: a late answer to an old command is a fresh row.
	selectAckQuery, args, err := sqlx.In(`
		SELECT command_uuid FROM nano_command_results
		WHERE id = ? AND command_uuid IN (?) AND status IN ('Acknowledged', 'Error')
		  AND updated_at < NOW() - INTERVAL ? SECOND`,
		enrollmentID, oldCmdUUIDs, int(olderThan.Seconds()))
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build IN query for nano command results")
	}

	var ackCmdUUIDs []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ackCmdUUIDs, selectAckQuery, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "select acknowledged nano command results")
	}
	if len(ackCmdUUIDs) == 0 {
		return nil
	}

	// Step 3: Delete from neq and ncr in the same transaction, scoped to this enrollment. We may not
	// need to delete in a transaction here but it's the easiest way to ensure we cleanup ncr and further
	// we absolutely must ensure we don't delete from ncr before deleting from neq to avoid command resends
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		deleteNEQ, delArgs, err := sqlx.In(
			`DELETE FROM nano_enrollment_queue WHERE id = ? AND command_uuid IN (?)`,
			enrollmentID, ackCmdUUIDs,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build delete neq query")
		}
		if _, err := tx.ExecContext(ctx, deleteNEQ, delArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "delete stale nano enrollment queue entries")
		}

		deleteNCR, delArgs, err := sqlx.In(
			`DELETE FROM nano_command_results WHERE id = ? AND command_uuid IN (?)`,
			enrollmentID, ackCmdUUIDs,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build delete ncr query")
		}
		if _, err := tx.ExecContext(ctx, deleteNCR, delArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "delete stale nano command results entries")
		}

		return nil
	})
}

func (ds *Datastore) CancelHostMDMCommand(ctx context.Context, host *fleet.Host, commandUUID string) (string, error) {
	var requestType string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Cancelable command types are only ever enqueued on the device
		// channel, whose enrollment id is the host UUID — scoping on it also
		// makes another host's command a not-found.
		var cmd struct {
			RequestType       string `db:"request_type"`
			Active            bool   `db:"active"`
			HasTerminalResult bool   `db:"has_terminal_result"`
		}
		const selStmt = `
SELECT
	nc.request_type,
	neq.active,
	EXISTS (
		SELECT 1 FROM nano_command_results ncr
		WHERE ncr.id = neq.id AND ncr.command_uuid = neq.command_uuid AND ncr.status != 'NotNow'
	) AS has_terminal_result
FROM nano_enrollment_queue neq
JOIN nano_commands nc ON nc.command_uuid = neq.command_uuid
WHERE neq.id = ? AND neq.command_uuid = ?`
		switch err := sqlx.GetContext(ctx, tx, &cmd, selStmt, host.UUID, commandUUID); {
		case errors.Is(err, sql.ErrNoRows):
			return ctxerr.Wrap(ctx, notFound("HostMDMCommand"))
		case err != nil:
			return ctxerr.Wrap(ctx, err, "get mdm command to cancel")
		}
		if !cmd.Active {
			// consistent with the unified queue, a second cancel of the same
			// command is a not-found
			return ctxerr.Wrap(ctx, notFound("HostMDMCommand"))
		}
		if _, ok := fleet.CancelableAppleMDMRequestTypes[cmd.RequestType]; !ok {
			return ctxerr.Wrap(ctx, &fleet.BadRequestError{
				Message: "Couldn't cancel. Only lock, wipe, and clear passcode commands can be canceled.",
			})
		}
		if cmd.HasTerminalResult {
			return ctxerr.Wrap(ctx, &fleet.BadRequestError{
				Message: "Couldn't cancel. The command has already run on the host.",
			})
		}
		requestType = cmd.RequestType

		// The terminal-result guard is re-checked inside the UPDATE because
		// StoreCommandReport writes nano_command_results without touching the
		// queue row, so an in-flight result can land between the SELECT above
		// and here. Whichever lands first wins: result first → the cancel
		// aborts below and the normal ack pipeline proceeds untouched;
		// deactivation first → the late ack takes the restore path in
		// UpdateHostLockWipeStatusFromAppleMDMResult.
		const cancelStmt = `
UPDATE nano_enrollment_queue neq
SET neq.active = 0
WHERE neq.id = ? AND neq.command_uuid = ? AND neq.active = 1
	AND NOT EXISTS (
		SELECT 1 FROM nano_command_results ncr
		WHERE ncr.id = neq.id AND ncr.command_uuid = neq.command_uuid AND ncr.status != 'NotNow'
	)`
		res, err := tx.ExecContext(ctx, cancelStmt, host.UUID, commandUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "deactivate mdm command to cancel")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			// lost a race since the SELECT: either a terminal result landed
			// (the command ran) or a concurrent cancel deactivated the row
			var terminal bool
			if err := sqlx.GetContext(ctx, tx, &terminal,
				`SELECT EXISTS (SELECT 1 FROM nano_command_results WHERE id = ? AND command_uuid = ? AND status != 'NotNow')`,
				host.UUID, commandUUID); err != nil {
				return ctxerr.Wrap(ctx, err, "disambiguate mdm command cancel conflict")
			}
			if terminal {
				return ctxerr.Wrap(ctx, &fleet.BadRequestError{
					Message: "Couldn't cancel. The command has already run on the host.",
				})
			}
			return ctxerr.Wrap(ctx, notFound("HostMDMCommand"))
		}

		// Clear the host's pending lock/wipe bookkeeping, but only when it
		// points at this very command: raw commands sent via POST /commands/run
		// never write host_mdm_actions, and a ref set by a newer command must
		// not be touched. Only the matched columns are NULLed so the rest of
		// the row (fleet_platform, other refs) survives.
		var clearStmt string
		switch cmd.RequestType {
		case "DeviceLock", fleet.EnableLostModeCmdName:
			clearStmt = `UPDATE host_mdm_actions SET lock_ref = NULL, unlock_pin = NULL WHERE host_id = ? AND lock_ref = ?`
		case "EraseDevice":
			clearStmt = `UPDATE host_mdm_actions SET wipe_ref = NULL WHERE host_id = ? AND wipe_ref = ?`
		default:
			// ClearPasscode has no host_mdm_actions reference on Apple hosts
			return nil
		}
		if _, err := tx.ExecContext(ctx, clearStmt, host.ID, commandUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "clear host_mdm_actions ref for canceled mdm command")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return requestType, nil
}

func (ds *Datastore) GetLatestAppleMDMCommandOfType(ctx context.Context, hostUUID string, commandType string) (*fleet.MDMCommand, error) {
	const stmt = `
	SELECT id as host_uuid, command_uuid, request_type FROM nano_view_queue WHERE id = ? AND request_type = ? ORDER BY created_at DESC LIMIT 1
	`

	var cmd fleet.MDMCommand
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &cmd, stmt, hostUUID, commandType); err != nil {
		if err == sql.ErrNoRows {
			return nil, notFound("MDMCommand")
		}
		return nil, ctxerr.Wrap(ctx, err, "get latest apple mdm command of type")
	}

	return &cmd, nil
}

func (ds *Datastore) SetLockCommandForLostModeCheckin(ctx context.Context, hostID uint, commandUUID string) error {
	// We know we can insert here, as this is only called when processing a
	// a new iphone/ipad checkin with lost mode enabled.
	const stmt = `
	INSERT INTO host_mdm_actions (host_id, lock_ref)
	VALUES (?, ?)
	`
	_, err := ds.writer(ctx).ExecContext(ctx, stmt, hostID, commandUUID)
	return ctxerr.Wrap(ctx, err, "set lock ref for lost mode checkin")
}

func (ds *Datastore) InsertHostLocationData(ctx context.Context, locData fleet.HostLocationData) error {
	const stmt = `
		INSERT INTO host_last_known_locations
			(host_id, latitude, longitude)
		VALUES (?, ?, ?)
		ON DUPLICATE KEY UPDATE
			latitude = VALUES(latitude),
			longitude = VALUES(longitude)
	`
	_, err := ds.writer(ctx).ExecContext(ctx, stmt, locData.HostID, locData.Latitude, locData.Longitude)
	return ctxerr.Wrap(ctx, err, "insert host location data")
}

func (ds *Datastore) GetHostLocationData(ctx context.Context, hostID uint) (*fleet.HostLocationData, error) {
	var ret fleet.HostLocationData

	err := sqlx.GetContext(ctx, ds.reader(ctx), &ret, "SELECT host_id, latitude, longitude FROM host_last_known_locations WHERE host_id = ?", hostID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("HostLocation"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get host location data")
	}

	return &ret, nil
}

func (ds *Datastore) DeleteHostLocationData(ctx context.Context, hostID uint) error {
	const stmt = `
	 	DELETE FROM host_last_known_locations WHERE host_id = ?
	`
	_, err := ds.writer(ctx).ExecContext(ctx, stmt, hostID)
	return ctxerr.Wrap(ctx, err, "delete host location data")
}

func (ds *Datastore) isAppleMDMCommandPending(ctx context.Context, hostUUID, cmdUUID string) (bool, error) {
	var cmd struct {
		Active            bool `db:"active"`
		HasTerminalResult bool `db:"has_terminal_result"`
	}
	err := sqlx.GetContext(ctx, ds.reader(ctx), &cmd, `
SELECT
	neq.active,
	EXISTS (
		SELECT 1 FROM nano_command_results ncr
		WHERE ncr.id = neq.id AND ncr.command_uuid = neq.command_uuid AND ncr.status != 'NotNow'
	) AS has_terminal_result
FROM nano_enrollment_queue neq
WHERE neq.id = ? AND neq.command_uuid = ?`, hostUUID, cmdUUID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, ctxerr.Wrap(ctx, err, "check apple mdm command pending")
	}
	return cmd.Active && !cmd.HasTerminalResult, nil
}
