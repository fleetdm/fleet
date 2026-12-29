package mysql

// Apple Business device (DEP/ADE) assignments in the datastore.
//
// Belongs here: creating hosts from a DEP sync, host DEP assignments (upsert, lookup, delete,
// restore of pending hosts), the results of assigning DEP profiles with their cooldowns and
// retries, serials to assign, and MDM migration completion.
//
// Does not belong here: Apple Business tokens (apple_bm.go), the setup assistant profiles being
// assigned (apple_mdm_setup.go), and hosts created by a device check-in (apple_mdm_enrollment.go).

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"

	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) IngestMDMAppleDevicesFromDEPSync(
	ctx context.Context,
	devices []godep.Device,
	abmTokenID uint,
	defaultTeams fleet.ABDefaultTeams,
) (createdCount int64, err error) {
	if len(devices) < 1 {
		ds.logger.DebugContext(ctx, "ingesting devices from DEP received < 1 device, skipping", "len(devices)", len(devices))
		return 0, nil
	}
	migrationDeadlinesBySerial := make(map[string]time.Time, len(devices))
	for _, device := range devices {
		if device.MDMMigrationDeadline != nil {
			migrationDeadlinesBySerial[device.SerialNumber] = *device.MDMMigrationDeadline
		}
	}

	// A default team configured on the token may have been deleted since; in that
	// case we still ingest the device, it just lands in "Unassigned".
	resolveTeamID := func(team *fleet.Team) (*uint, error) {
		if team == nil {
			return nil, nil
		}

		exists, err := ds.TeamExists(ctx, team.ID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "ingest mdm apple host get team by name")
		}
		if exists {
			return &team.ID, nil
		}

		// If the team doesn't exist, we still ingest the device, but it won't
		// belong to any team.
		ds.logger.DebugContext(ctx, "ingesting devices from ABM: unable to find default fleet assigned in config, the devices won't be assigned to a fleet", "fleet_id", team)
		return nil, nil
	}

	var teamIDs appleMDMDefaultTeamIDs
	for _, resolve := range []struct {
		team *fleet.Team
		dest **uint
	}{
		{defaultTeams.MacOS, &teamIDs.macOS},
		{defaultTeams.IOS, &teamIDs.iOS},
		{defaultTeams.IPadOS, &teamIDs.iPadOS},
		{defaultTeams.TvOS, &teamIDs.tvOS},
	} {
		id, err := resolveTeamID(resolve.team)
		if err != nil {
			return 0, err
		}
		*resolve.dest = id
	}

	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		htc := make([]hostToCreateFromMDM, len(devices))
		for i, d := range devices {
			htc[i] = hostToCreateFromMDM{
				HardwareSerial: d.SerialNumber,
				HardwareModel:  d.Model,
				PlatformHint:   d.DeviceFamily,
			}
		}

		n, hosts, err := createHostFromMDMDB(
			ctx,
			tx,
			ds.logger,
			htc,
			appleMDMInfoFromDEPSync,
			fleet.PersonalEnrollmentTypeNone,
			teamIDs,
		)
		if err != nil {
			return err
		}
		createdCount = n

		migrationDeadlinesByHostID := make(map[uint]time.Time, len(devices))
		for _, host := range hosts {
			if migrationDeadline, ok := migrationDeadlinesBySerial[host.HardwareSerial]; ok {
				migrationDeadlinesByHostID[host.ID] = migrationDeadline
			}
		}

		if err := upsertHostDEPAssignmentsDB(ctx, tx, hosts, abmTokenID, migrationDeadlinesByHostID); err != nil {
			return ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert DEP assignments")
		}

		return nil
	})

	return createdCount, err
}

func (ds *Datastore) UpsertMDMAppleHostDEPAssignments(ctx context.Context, hosts []fleet.Host, abmTokenID uint, mdmMigrationDeadlinesByHostID map[uint]time.Time) error {
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		if err := upsertHostDEPAssignmentsDB(ctx, tx, hosts, abmTokenID, mdmMigrationDeadlinesByHostID); err != nil {
			return ctxerr.Wrap(ctx, err, "upsert host DEP assignments")
		}

		return nil
	})
}

func upsertHostDEPAssignmentsDB(ctx context.Context, tx sqlx.ExtContext, hosts []fleet.Host, abmTokenID uint, migrationDeadlinesByHostID map[uint]time.Time) error {
	if len(hosts) == 0 {
		return nil
	}

	stmt := `
		INSERT INTO host_dep_assignments (host_id, abm_token_id, mdm_migration_deadline, hardware_serial)
		VALUES %s
		ON DUPLICATE KEY UPDATE
			added_at = CURRENT_TIMESTAMP,
			deleted_at = NULL,
			abm_token_id = VALUES(abm_token_id),
			mdm_migration_deadline = VALUES(mdm_migration_deadline),
			hardware_serial = VALUES(hardware_serial)`

	hostIDs := []uint{}
	args := []any{}
	values := []string{}
	for _, host := range hosts {
		var deadline *time.Time
		if d, ok := migrationDeadlinesByHostID[host.ID]; ok {
			deadline = &d
		}
		args = append(args, host.ID, abmTokenID, deadline, host.HardwareSerial)
		values = append(values, "(?, ?, ?, ?)")

		hostIDs = append(hostIDs, host.ID)
	}

	_, err := tx.ExecContext(ctx, fmt.Sprintf(stmt, strings.Join(values, ",")), args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert host dep assignments")
	}

	// Cover a case where an ADE enrolled host enrolls before the DEP sync comes in and fix previous installed_from_dep=0 if set.
	stmt, args, err = sqlx.In(`UPDATE host_mdm hm
JOIN mobile_device_management_solutions mdms ON mdms.id = hm.mdm_id
SET hm.installed_from_dep = 1
WHERE hm.host_id IN (?)
  AND hm.enrolled = 1
  AND hm.is_personal_enrollment = 0
  AND mdms.name = 'Fleet'`, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert host dep assignments update installed_from_dep")
	}
	_, err = tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert host dep assignments update installed_from_dep")
	}

	// null any renewal_excluded_at for the given hosts
	stmt, args, err = sqlx.In(`UPDATE nano_cert_auth_associations ncaa
		JOIN hosts h ON h.uuid = ncaa.id
		SET ncaa.renewal_excluded_at = NULL
		WHERE h.id IN (?)`, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert host dep assignments null renewal_excluded_at")
	}
	_, err = tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert host dep assignments null renewal_excluded_at")
	}

	return nil
}

func (ds *Datastore) GetHostDEPAssignment(ctx context.Context, hostID uint) (*fleet.HostDEPAssignment, error) {
	var res fleet.HostDEPAssignment
	err := sqlx.GetContext(ctx, ds.reader(ctx), &res, `
		SELECT host_id, added_at, deleted_at, abm_token_id, mdm_migration_deadline, mdm_migration_completed,
		       profile_uuid, assign_profile_response, response_updated_at, throttled_retry_after, hardware_serial, device_family
		FROM host_dep_assignments hdep WHERE hdep.host_id = ?`, hostID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("HostDEPAssignment").WithID(hostID))
		}
		return nil, ctxerr.Wrapf(ctx, err, "getting host dep assignments")
	}
	return &res, nil
}

func (ds *Datastore) GetHostDEPAssignmentsBySerial(ctx context.Context, serial string) ([]*fleet.HostDEPAssignment, error) {
	var res []*fleet.HostDEPAssignment
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &res, `
		SELECT host_id, added_at, deleted_at, abm_token_id, mdm_migration_deadline, mdm_migration_completed, device_family
		FROM host_dep_assignments hdep
		WHERE hdep.hardware_serial = ? AND hdep.deleted_at IS NULL`, serial)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "getting host dep assignments by serial")
	}
	return res, nil
}

func (ds *Datastore) SetHostDEPAssignmentsDeviceFamily(ctx context.Context, abmTokenID uint, deviceFamily string, serials []string) error {
	if len(serials) == 0 {
		return nil
	}
	stmt, args, err := sqlx.In(`
		UPDATE host_dep_assignments
		SET device_family = ?
		WHERE abm_token_id = ? AND hardware_serial IN (?)`, deviceFamily, abmTokenID, serials)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building query to set host dep assignments device family")
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "set host dep assignments device family")
	}
	return nil
}

func (ds *Datastore) ListDEPSerialsWithDeviceFamily(ctx context.Context, deviceFamily string, serials []string) ([]string, error) {
	if len(serials) == 0 {
		return nil, nil
	}
	stmt, args, err := sqlx.In(`
		SELECT DISTINCT hardware_serial
		FROM host_dep_assignments
		WHERE device_family = ? AND deleted_at IS NULL AND hardware_serial IN (?)`, deviceFamily, serials)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query to list dep serials with device family")
	}
	var res []string
	// read from the primary: this decides which enrollment profile a just-synced device is assigned
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &res, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list dep serials with device family")
	}
	return res, nil
}

func (ds *Datastore) ReconcileDuplicateDEPHostOnDelete(ctx context.Context, serial, platform string, deletedHostID uint) (duplicateExists bool, err error) {
	if serial == "" || platform == "" {
		return false, nil
	}
	type candidate struct {
		HostID              uint `db:"host_id"`
		HasActiveAssignment bool `db:"has_active_assignment"`
		HasAnyAssignment    bool `db:"has_any_assignment"`
	}
	var candidates []candidate
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &candidates, `
		SELECT
			h.id AS host_id,
			EXISTS (
				SELECT 1 FROM host_dep_assignments a
				WHERE a.host_id = h.id AND a.hardware_serial = h.hardware_serial AND a.deleted_at IS NULL
			) AS has_active_assignment,
			EXISTS (
				SELECT 1 FROM host_dep_assignments a WHERE a.host_id = h.id
			) AS has_any_assignment
		FROM hosts h
		WHERE h.hardware_serial = ? AND h.platform = ? AND h.id != ?`, serial, platform, deletedHostID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "find surviving dep hosts")
	}

	if len(candidates) == 0 {
		return false, nil
	}

	// If any survivor already owns an active assignment for this serial, the ABM
	// relationship is already preserved and there's nothing to do.
	for _, c := range candidates {
		if c.HasActiveAssignment {
			return true, nil
		}
	}

	// Otherwise transfer the deleted host's assignment to a survivor that has no
	// assignment row of its own. host_id is the primary key, so a survivor that
	// already has a (soft-deleted) row can't be a transfer target.
	for _, c := range candidates {
		if !c.HasAnyAssignment {
			if _, err := ds.writer(ctx).ExecContext(
				ctx,
				`UPDATE host_dep_assignments SET host_id = ? WHERE host_id = ? AND hardware_serial = ? AND deleted_at IS NULL`,
				c.HostID, deletedHostID, serial,
			); err != nil {
				return true, ctxerr.Wrap(ctx, err, "transfer dep assignment to surviving host")
			}
			return true, nil
		}
	}

	// No survivor can take the assignment; leave the deleted host's row in place.
	return true, nil
}

func (ds *Datastore) SetHostMDMMigrationCompleted(ctx context.Context, hostID uint) error {
	_, err := ds.writer(ctx).ExecContext(
		ctx, `
		UPDATE host_dep_assignments
		SET mdm_migration_completed = mdm_migration_deadline
		WHERE host_id = ?`, hostID,
	)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "set mdm migration completed for host_id %d", hostID)
	}
	return nil
}

func (ds *Datastore) DeleteHostDEPAssignmentsFromAnotherABM(ctx context.Context, abmTokenID uint, serials []string) error {
	if len(serials) == 0 {
		return nil
	}

	type depAssignment struct {
		HardwareSerial string `db:"hardware_serial"`
		ABMTokenID     uint   `db:"abm_token_id"`
	}
	selectStmt, selectArgs, err := sqlx.In(`
		SELECT h.hardware_serial, hdep.abm_token_id
		FROM hosts h
		JOIN host_dep_assignments hdep ON h.id = hdep.host_id
		WHERE hdep.abm_token_id != ? AND h.hardware_serial IN (?)`, abmTokenID, serials)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building IN statement for selecting host serials")
	}
	var others []depAssignment
	// FIXME: Should we use the writer here? Should we use a transaction?
	if err = sqlx.SelectContext(ctx, ds.reader(ctx), &others, selectStmt, selectArgs...); err != nil {
		return ctxerr.Wrap(ctx, err, "selecting host serials")
	}
	tokenToSerials := map[uint][]string{}
	for _, other := range others {
		tokenToSerials[other.ABMTokenID] = append(tokenToSerials[other.ABMTokenID], other.HardwareSerial)
	}
	for otherTokenID, otherSerials := range tokenToSerials {
		if err := ds.DeleteHostDEPAssignments(ctx, otherTokenID, otherSerials); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting DEP assignments for other ABM")
		}
	}
	return nil
}

func (ds *Datastore) DeleteHostDEPAssignments(ctx context.Context, abmTokenID uint, serials []string) error {
	if len(serials) == 0 {
		return nil
	}

	selectStmt, selectArgs, err := sqlx.In(`
		SELECT h.id, h.hardware_serial, hmdm.enrollment_status
		FROM hosts h
		JOIN host_dep_assignments hdep ON h.id = hdep.host_id
		LEFT JOIN host_mdm hmdm ON h.id = hmdm.host_id
		WHERE hdep.abm_token_id = ? AND h.hardware_serial IN (?)`, abmTokenID, serials)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building IN statement for selecting host IDs")
	}

	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		type hostWithEnrollmentStatus struct {
			ID               uint    `db:"id"`
			HardwareSerial   string  `db:"hardware_serial"`
			EnrollmentStatus *string `db:"enrollment_status"`
		}
		var hosts []hostWithEnrollmentStatus
		if err = sqlx.SelectContext(ctx, tx, &hosts, selectStmt, selectArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "selecting host IDs")
		}
		if len(hosts) == 0 {
			// Nothing to delete. Hosts may have already been transferred to another ABM.
			return nil
		}

		hostIDs := make([]uint, 0, len(hosts))
		pendingHostIDs := make([]uint, 0)
		byStatus := make(map[string][]string)
		for _, host := range hosts {
			hostIDs = append(hostIDs, host.ID)
			if host.EnrollmentStatus == nil {
				byStatus["unexpected_nil_status"] = append(byStatus["unexpected_nil_status"], host.HardwareSerial)
			} else {
				byStatus[*host.EnrollmentStatus] = append(byStatus[*host.EnrollmentStatus], host.HardwareSerial)
				if *host.EnrollmentStatus == fleet.MDMEnrollmentStatusPending {
					pendingHostIDs = append(pendingHostIDs, host.ID)
				}
			}
		}
		var logs []any
		for status, serials := range byStatus {
			logs = append(logs, status, fmt.Sprintf("%+v", serials))
		}
		ds.logger.InfoContext(ctx, "preparing to delete host DEP assignments: select hosts with enrollment status", logs...)

		ds.logger.InfoContext(ctx, "deleting host DEP assignments", "host_ids", fmt.Sprintf("%+v", hostIDs))

		stmt, args, err := sqlx.In(`
          UPDATE host_dep_assignments
          SET deleted_at = NOW(),
		  mdm_migration_deadline = NULL,
		  mdm_migration_completed = NULL
          WHERE host_id IN (?)`, hostIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building IN statement")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting DEP assignment by host_id")
		}

		// If pending host is no longer in ABM, we should delete it because it will never enroll in Fleet.
		// If the host is later re-added to ABM, it will be re-created.
		if len(byStatus[fleet.MDMEnrollmentStatusPending]) == 0 {
			return nil
		}
		ds.logger.InfoContext(ctx, "deleting pending hosts that are no longer in ABM", "host_ids", fmt.Sprintf("%+v", pendingHostIDs), "serials", fmt.Sprintf("%+v", byStatus[fleet.MDMEnrollmentStatusPending]))

		return deleteHosts(ctx, tx, pendingHostIDs)
	})
}

func (ds *Datastore) MarkHostDEPAssignmentDeleted(ctx context.Context, hostID uint) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `
		UPDATE host_dep_assignments
		SET deleted_at = NOW(), mdm_migration_deadline = NULL, mdm_migration_completed = NULL
		WHERE host_id = ? AND deleted_at IS NULL`, hostID)
	return ctxerr.Wrap(ctx, err, "mark host dep assignment deleted")
}

func (ds *Datastore) MarkHostDEPAssignmentsDeleted(ctx context.Context, hostIDs []uint) error {
	if len(hostIDs) == 0 {
		return nil
	}

	stmt, args, err := sqlx.In(`
		UPDATE host_dep_assignments
		SET deleted_at = NOW(), mdm_migration_deadline = NULL, mdm_migration_completed = NULL
		WHERE host_id IN (?) AND deleted_at IS NULL`, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building IN statement for marking host dep assignments deleted")
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "mark host dep assignments deleted")
	}
	return nil
}

func (ds *Datastore) RestoreMDMApplePendingDEPHost(ctx context.Context, host *fleet.Host) error {
	ac, err := ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "restore pending dep host get app config")
	}

	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		// Insert a new host row with the same ID as the host that was deleted. We set only a
		// limited subset of fields just as if the host were initially ingested from DEP sync;
		// however, we also restore the UUID. Note that we are explicitly not restoring the
		// osquery_host_id.
		stmt := `
INSERT INTO hosts (
	id,
	uuid,
	hardware_serial,
	hardware_model,
	platform,
	last_enrolled_at,
	detail_updated_at,
	osquery_host_id,
	refetch_requested,
	team_id
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

		// Handle zero time values by converting them to nil for SQL NULL
		var lastEnrolledAt, detailUpdatedAt any
		if !host.LastEnrolledAt.IsZero() {
			lastEnrolledAt = host.LastEnrolledAt
		}
		if !host.DetailUpdatedAt.IsZero() {
			detailUpdatedAt = host.DetailUpdatedAt
		}

		args := []any{
			host.ID,
			host.UUID,
			host.HardwareSerial,
			host.HardwareModel,
			host.Platform,
			lastEnrolledAt,
			detailUpdatedAt,
			nil, // osquery_host_id is not restored
			host.RefetchRequested,
			host.TeamID,
		}

		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "restore pending dep host")
		}

		// Upsert related host tables for the restored host just as if it were initially ingested
		// from DEP sync. Note we are not upserting host_dep_assignments in order to preserve the
		// existing timestamps.
		if err := upsertHostDisplayNames(ctx, tx, *host); err != nil {
			// TODO: Why didn't this work as expected?
			return ctxerr.Wrap(ctx, err, "restore pending dep host display name")
		}
		if err := upsertMDMAppleHostLabelMembershipDB(ctx, tx, ds.logger, *host); err != nil {
			return ctxerr.Wrap(ctx, err, "restore pending dep host label membership")
		}
		if err := upsertMDMAppleHostMDMInfoDB(ctx, tx, ac, appleMDMInfoFromDEPSync, fleet.PersonalEnrollmentTypeNone, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert MDM info")
		}

		return nil
	})
}

func (ds *Datastore) ListMDMAppleDEPSerialsInTeam(ctx context.Context, teamID *uint) ([]string, error) {
	var args []any
	teamCond := `h.team_id IS NULL`
	if teamID != nil {
		teamCond = `h.team_id = ?`
		args = append(args, *teamID)
	}

	stmt := fmt.Sprintf(`
SELECT
	h.hardware_serial
FROM
	hosts h
	JOIN host_dep_assignments hda ON hda.host_id = h.id
WHERE
	h.hardware_serial != '' AND
	-- team_id condition
	%s AND
	hda.deleted_at IS NULL
`, teamCond)

	var serials []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &serials, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list mdm apple dep serials")
	}
	return serials, nil
}

func (ds *Datastore) ListMDMAppleDEPSerialsInHostIDs(ctx context.Context, hostIDs []uint) ([]string, error) {
	if len(hostIDs) == 0 {
		return nil, nil
	}

	stmt := `
SELECT
	h.hardware_serial
FROM
	hosts h
	JOIN host_dep_assignments hda ON hda.host_id = h.id
WHERE
	h.hardware_serial != '' AND
	h.id IN (?) AND
	hda.deleted_at IS NULL
`

	var serials []string
	if err := common_mysql.BatchProcessSimple(hostIDs, hostIDsFanoutBatchSize, func(batch []uint) error {
		inStmt, args, err := sqlx.In(stmt, batch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "prepare statement arguments")
		}
		var batchSerials []string
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &batchSerials, inStmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "list mdm apple dep serials")
		}
		serials = append(serials, batchSerials...)
		return nil
	}); err != nil {
		return nil, err
	}
	return serials, nil
}

func (ds *Datastore) UpdateHostDEPAssignProfileResponses(ctx context.Context, payload *godep.ProfileResponse, abmTokenID uint) error {
	return ds.updateHostDEPAssignProfileResponses(ctx, payload, &abmTokenID)
}

func (ds *Datastore) UpdateHostDEPAssignProfileResponsesSameABM(ctx context.Context, payload *godep.ProfileResponse) error {
	return ds.updateHostDEPAssignProfileResponses(ctx, payload, nil)
}

func (ds *Datastore) updateHostDEPAssignProfileResponses(ctx context.Context, payload *godep.ProfileResponse, abmTokenID *uint) error {
	if payload == nil {
		// caller should ensure this does not happen
		ds.logger.DebugContext(ctx, "update host dep assign profiles responses received nil payload")
		return nil
	}

	// we expect all devices to success so pre-allocate just the success slice
	success := make([]string, 0, len(payload.Devices))
	var (
		notAccessible []string
		failed        []string
		throttled     []string
	)

	for serial, status := range payload.Devices {
		switch status {
		case string(fleet.DEPAssignProfileResponseSuccess):
			success = append(success, serial)
		case string(fleet.DEPAssignProfileResponseNotAccessible):
			notAccessible = append(notAccessible, serial)
		case string(fleet.DEPAssignProfileResponseFailed):
			failed = append(failed, serial)
		case string(fleet.DEPAssignProfileResponseThrottled):
			throttled = append(throttled, serial)
		default:
			// this should never happen unless Apple changes the response format, so we log it for
			// future debugging
			ds.logger.DebugContext(ctx, "unrecognized assign profile response", "serial", serial, "status", status)
		}
	}

	// Without a wait from Apple, throttled hosts fall back to depThrottledCooldownPeriod.
	var throttledRetryAfterSeconds *int64
	if payload.RetryAfterSeconds > 0 {
		throttledRetryAfterSeconds = new(min(int64(payload.RetryAfterSeconds), int64(depThrottledMaxRetryAfter.Seconds())))
		if int64(payload.RetryAfterSeconds) > *throttledRetryAfterSeconds {
			ds.logger.WarnContext(ctx, "capping Apple's retry_after_seconds for throttled profile assignments",
				"retry_after_seconds", payload.RetryAfterSeconds, "capped_to", *throttledRetryAfterSeconds)
		}
	}

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if err := updateHostDEPAssignProfileResponses(ctx, tx, ds.logger, payload.ProfileUUID, success,
			string(fleet.DEPAssignProfileResponseSuccess), abmTokenID, nil); err != nil {
			return err
		}
		if err := updateHostDEPAssignProfileResponses(ctx, tx, ds.logger, payload.ProfileUUID, notAccessible,
			string(fleet.DEPAssignProfileResponseNotAccessible), abmTokenID, nil); err != nil {
			return err
		}
		if err := updateHostDEPAssignProfileResponses(ctx, tx, ds.logger, payload.ProfileUUID, failed,
			string(fleet.DEPAssignProfileResponseFailed), abmTokenID, nil); err != nil {
			return err
		}
		if err := updateHostDEPAssignProfileResponses(ctx, tx, ds.logger, payload.ProfileUUID, throttled,
			string(fleet.DEPAssignProfileResponseThrottled), abmTokenID, throttledRetryAfterSeconds); err != nil {
			return err
		}
		return nil
	})
}

func updateHostDEPAssignProfileResponses(ctx context.Context, tx sqlx.ExtContext, logger *slog.Logger, profileUUID string, serials []string,
	status string, abmTokenID *uint, retryAfterSeconds *int64,
) error {
	if len(serials) == 0 {
		return nil
	}

	setABMTokenID := ""
	if abmTokenID != nil {
		setABMTokenID = "abm_token_id = ?," //nolint:gosec // G101 false positive
	}
	stmt := fmt.Sprintf(`
UPDATE
	host_dep_assignments
JOIN
	hosts ON id = host_id
SET
	%s
	profile_uuid = ?,
	assign_profile_response = ?,
	response_updated_at = CURRENT_TIMESTAMP,
	throttled_retry_after = DATE_ADD(CURRENT_TIMESTAMP, INTERVAL ? SECOND),
	retry_job_id = 0
WHERE
	hosts.hardware_serial IN (?)
`, setABMTokenID)
	var args []any
	var err error
	if abmTokenID != nil {
		stmt, args, err = sqlx.In(stmt, abmTokenID, profileUUID, status, retryAfterSeconds, serials)
	} else {
		stmt, args, err = sqlx.In(stmt, profileUUID, status, retryAfterSeconds, serials)
	}
	if err != nil {
		return ctxerr.Wrap(ctx, err, "prepare statement arguments")
	}
	res, err := tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "update host dep assignments")
	}

	n, _ := res.RowsAffected()
	attrs := []any{"profile_uuid", profileUUID, "status", status, "devices", n, "serials", fmt.Sprintf("%s", serials), "abm_token_id", abmTokenID}
	if retryAfterSeconds != nil {
		attrs = append(attrs, "retry_after_seconds", *retryAfterSeconds)
	}
	logger.InfoContext(ctx, "update host dep assign profile responses", attrs...)

	return nil
}

// depFailedCooldownPeriod is the waiting period following a failed DEP assign profile request for a host.
const (
	depFailedCooldownPeriod    = 1 * time.Hour // TODO: Make this a test config option?
	depThrottledCooldownPeriod = 24 * time.Hour
	// depThrottledMaxRetryAfter caps Apple's retry_after_seconds so that a bad value can't keep a
	// host from being assigned for longer than this.
	depThrottledMaxRetryAfter = 7 * 24 * time.Hour
)

func (ds *Datastore) ScreenDEPAssignProfileSerialsForCooldown(ctx context.Context, serials []string) (skipSerialsByOrgName map[string][]string, serialsByOrgName map[string][]string, err error) {
	if len(serials) == 0 {
		return skipSerialsByOrgName, serialsByOrgName, nil
	}

	stmt := `
SELECT
	CASE WHEN (assign_profile_response = ? AND (response_updated_at > DATE_SUB(NOW(), INTERVAL ? SECOND) OR retry_job_id != 0)) OR
	(assign_profile_response = ? AND (COALESCE(throttled_retry_after, DATE_ADD(response_updated_at, INTERVAL ? SECOND)) > NOW() OR retry_job_id != 0)) THEN
		'skip'
	ELSE
		'assign'
	END AS status,
	h.hardware_serial,
	abm.organization_name
FROM
	host_dep_assignments hda
	JOIN hosts h ON h.id = hda.host_id
	JOIN abm_tokens abm ON abm.id = hda.abm_token_id
WHERE
	h.hardware_serial IN (?)
`

	stmt, args, err := sqlx.In(stmt, string(fleet.DEPAssignProfileResponseFailed), depFailedCooldownPeriod.Seconds(), string(fleet.DEPAssignProfileResponseThrottled), depThrottledCooldownPeriod.Seconds(), serials)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "screen dep serials: prepare statement arguments")
	}

	var rows []struct {
		Status         string `db:"status"`
		HardwareSerial string `db:"hardware_serial"`
		ABMOrgName     string `db:"organization_name"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "screen dep serials: get rows")
	}

	serialsByOrgName = make(map[string][]string)
	skipSerialsByOrgName = make(map[string][]string)

	for _, r := range rows {
		switch r.Status {
		case "assign":
			serialsByOrgName[r.ABMOrgName] = append(serialsByOrgName[r.ABMOrgName], r.HardwareSerial)
		case "skip":
			skipSerialsByOrgName[r.ABMOrgName] = append(skipSerialsByOrgName[r.ABMOrgName], r.HardwareSerial)
		default:
			return nil, nil, ctxerr.New(ctx, fmt.Sprintf("screen dep serials: %s unrecognized status: %s", r.HardwareSerial, r.Status))
		}
	}

	var totalProcessed int
	for _, serials := range skipSerialsByOrgName {
		totalProcessed += len(serials)
	}
	for _, serials := range serialsByOrgName {
		totalProcessed += len(serials)
	}
	if totalProcessed != len(serials) {
		ds.logger.WarnContext(ctx, fmt.Sprintf("screen dep serials: expected to process %d serials but processed %d", len(serials), totalProcessed))
	}

	return skipSerialsByOrgName, serialsByOrgName, nil
}

func (ds *Datastore) GetDEPAssignProfileExpiredCooldowns(ctx context.Context) (map[uint][]string, error) {
	const stmt = `
SELECT
	COALESCE(team_id, 0) AS team_id,
	h.hardware_serial
FROM
	host_dep_assignments
	JOIN hosts h ON h.id = host_id
	LEFT JOIN jobs j ON j.id = retry_job_id
WHERE
	(assign_profile_response = ?
	AND(retry_job_id = 0 OR j.state = ?)
	AND(response_updated_at IS NULL
		OR response_updated_at <= DATE_SUB(NOW(), INTERVAL ? SECOND))
) OR (assign_profile_response = ?
	AND(retry_job_id = 0 OR j.state = ?)
	AND(response_updated_at IS NULL
		OR COALESCE(throttled_retry_after, DATE_ADD(response_updated_at, INTERVAL ? SECOND)) <= NOW()))
ORDER BY response_updated_at ASC
LIMIT ?`

	var rows []struct {
		TeamID         uint   `db:"team_id"`
		HardwareSerial string `db:"hardware_serial"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, string(fleet.DEPAssignProfileResponseFailed), string(fleet.JobStateFailure), depFailedCooldownPeriod.Seconds(), string(fleet.DEPAssignProfileResponseThrottled), string(fleet.JobStateFailure), depThrottledCooldownPeriod.Seconds(), apple_mdm.DEPSyncLimit); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host dep assign profile expired cooldowns")
	}

	serialsByTeamID := make(map[uint][]string, len(rows))
	for _, r := range rows {
		serialsByTeamID[r.TeamID] = append(serialsByTeamID[r.TeamID], r.HardwareSerial)
	}
	return serialsByTeamID, nil
}

func (ds *Datastore) UpdateDEPAssignProfileRetryPending(ctx context.Context, jobID uint, serials []string) error {
	if len(serials) == 0 {
		return nil
	}

	stmt := `
UPDATE
	host_dep_assignments
JOIN
	hosts ON id = host_id
SET
	retry_job_id = ?
WHERE
	hosts.hardware_serial IN (?)`

	stmt, args, err := sqlx.In(stmt, jobID, serials)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "prepare statement arguments")
	}

	res, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "update dep assign profile retry pending")
	}

	n, _ := res.RowsAffected()
	ds.logger.InfoContext(ctx, "update dep assign profile retry pending", "job_id", jobID, "devices", n, "serials", fmt.Sprintf("%s", serials))

	return nil
}

func (ds *Datastore) GetHostDEPAssignmentsByHostIDs(ctx context.Context, hostIDs []uint) ([]*fleet.HostDEPAssignment, error) {
	if len(hostIDs) == 0 {
		return []*fleet.HostDEPAssignment{}, nil
	}

	var res []*fleet.HostDEPAssignment
	query, args, err := sqlx.In(`SELECT host_id, added_at, deleted_at, abm_token_id, mdm_migration_deadline, mdm_migration_completed, hardware_serial
		FROM host_dep_assignments hdep
		WHERE hdep.host_id IN (?) AND hdep.deleted_at IS NULL`, hostIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query for host dep assignments by host IDs")
	}
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &res, query, args...)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "getting host dep assignments by host IDs")
	}
	return res, nil
}
