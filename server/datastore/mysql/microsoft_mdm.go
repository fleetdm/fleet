package mysql

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/str"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// windowsMDMCommandQueueBatchSize is the number of enrollments/hosts to process per batch when enqueuing Windows MDM commands, resolving
// their enrollment IDs, and recomputing the denormalized has_pending_commands flag for the affected enrollments.
const windowsMDMCommandQueueBatchSize = 10000

// windowsProfilesStatusRollupBatchSize bounds how many host UUIDs are recomputed per statement in
// updateWindowsProfilesStatusRollupDB and per page in ReconcileWindowsProfilesStatus.
const windowsProfilesStatusRollupBatchSize = 1000

func isWindowsHostConnectedToFleetMDM(ctx context.Context, q sqlx.QueryerContext, h *fleet.Host) (bool, error) {
	var unused string

	// safe to use with interpolation rather than prepared statements because we're using a numeric ID here
	err := sqlx.GetContext(ctx, q, &unused, fmt.Sprintf(`
	  SELECT mwe.host_uuid
	  FROM mdm_windows_enrollments mwe
	    JOIN hosts h ON h.uuid = mwe.host_uuid
	    JOIN host_mdm hm ON hm.host_id = h.id
	  WHERE h.id = %d
	    AND h.uuid != ''
	    AND mwe.device_state = '`+microsoft_mdm.MDMDeviceStateEnrolled+`'
	    AND hm.enrolled = 1
	    AND `+hostIsWindowsMDMOwner+` LIMIT 1
	`, h.ID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}

		return false, err
	}

	return true, nil
}

const mdmWindowsEnrolledDeviceColumns = `
		id,
		mdm_device_id,
		mdm_hardware_id,
		device_state,
		device_type,
		device_name,
		enroll_type,
		enroll_user_id,
		enroll_proto_version,
		enroll_client_version,
		not_in_oobe,
		awaiting_configuration,
		awaiting_configuration_at,
		credentials_hash,
		credentials_acknowledged,
		poll_schedule_relaxed,
		fleetd_sync_capable,
		has_pending_commands,
		hardware_serial,
		ztd_registration_id,
		COALESCE(BIN_TO_UUID(entra_device_id), '') AS entra_device_id,
		last_login_status,
		last_login_status_at,
		account_sid,
		enrolled_activity_at,
		deleted_host_team_id,
		fleetd_present_at,
		created_at,
		updated_at,
		host_uuid,
		-- A subquery rather than a join, so hosts sharing a UUID do not multiply the row. The UUID's owner when it has one.
		(SELECT h.id FROM hosts h WHERE h.uuid = mdm_windows_enrollments.host_uuid AND mdm_windows_enrollments.host_uuid != ''
			AND h.platform = 'windows' ORDER BY ` + hostIsWindowsMDMOwner + ` DESC, h.id DESC LIMIT 1) AS linked_host_id
`

// MDMWindowsGetEnrolledDeviceWithDeviceID receives a Windows MDM device id and
// returns the device information.
func (ds *Datastore) MDMWindowsGetEnrolledDeviceWithDeviceID(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
	// Only fetch the most recently enrolled entry which matches the one we enqueue commands for
	stmt := `SELECT ` + mdmWindowsEnrolledDeviceColumns + `
		FROM mdm_windows_enrollments WHERE mdm_device_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`

	var winMDMDevice fleet.MDMWindowsEnrolledDevice
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &winMDMDevice, stmt, mdmDeviceID); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice").WithMessage(mdmDeviceID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get MDMWindowsGetEnrolledDeviceWithDeviceID")
	}
	return &winMDMDevice, nil
}

// MDMWindowsGetEnrolledDeviceWithHardwareID returns the enrollment held by a Windows MDM hardware ID (HWDevID).
func (ds *Datastore) MDMWindowsGetEnrolledDeviceWithHardwareID(ctx context.Context, mdmHardwareID string) (*fleet.MDMWindowsEnrolledDevice, error) {
	stmt := `SELECT ` + mdmWindowsEnrolledDeviceColumns + `
		FROM mdm_windows_enrollments WHERE mdm_hardware_id = ?`

	var winMDMDevice fleet.MDMWindowsEnrolledDevice
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &winMDMDevice, stmt, mdmHardwareID); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice").WithMessage(mdmHardwareID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get MDMWindowsGetEnrolledDeviceWithHardwareID")
	}
	return &winMDMDevice, nil
}

// SetMDMWindowsEnrollmentLoginStatus records the com.microsoft/MDM/LoginStatus value the device reported for this enrollment.
func (ds *Datastore) SetMDMWindowsEnrollmentLoginStatus(ctx context.Context, enrollmentID uint, status *fleet.WindowsMDMLoginStatus) error {
	if status != nil && !status.IsValid() {
		// Defense in depth: the caller maps unknown values to nil, but an unrecognized value must never be persisted,
		// or a future Windows build could silently release the user-scoped profile gate.
		return ctxerr.Errorf(ctx, "invalid windows mdm login status %q", *status)
	}
	if _, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET last_login_status = ?, last_login_status_at = NOW(6) WHERE id = ?`,
		status, enrollmentID); err != nil {
		return ctxerr.Wrap(ctx, err, "set mdm windows enrollment login status")
	}
	return nil
}

// SetMDMWindowsEnrollmentAccountSID records the account that fleetd moved a Windows MDM enrollment to. The enrollment must still
// have the enrolled user the caller checked, or it returns a not found error, so that fleetd reports it again.
func (ds *Datastore) SetMDMWindowsEnrollmentAccountSID(ctx context.Context, enrollmentID uint, enrollUserID, accountSID string) error {
	res, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET account_sid = ? WHERE id = ? AND enroll_user_id = ?`,
		accountSID, enrollmentID, enrollUserID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "set mdm windows enrollment account sid")
	}
	// The connection uses clientFoundRows, so an enrollment that already has this SID still counts.
	if matched, _ := res.RowsAffected(); matched == 0 {
		return ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice").WithID(enrollmentID))
	}
	return nil
}

// GetMDMWindowsUserContextByHostUUID returns, for each of the given hosts, the enrollment facts the user-scoped profile gate
// needs: the enrolled user identity, the last observed LoginStatus, and the account fleetd moved the enrollment to. Hosts with
// no Windows MDM enrollment are absent from the result. A host can accumulate several enrollment rows. This takes the newest
// row per host.
func (ds *Datastore) GetMDMWindowsUserContextByHostUUID(ctx context.Context, hostUUIDs []string) (map[string]fleet.WindowsEnrollmentUserContext, error) {
	if len(hostUUIDs) == 0 {
		return map[string]fleet.WindowsEnrollmentUserContext{}, nil
	}

	stmt, args, err := sqlx.In(`
		SELECT host_uuid, enroll_user_id, last_login_status, account_sid
		FROM (
			SELECT
				host_uuid,
				enroll_user_id,
				last_login_status,
				account_sid,
				ROW_NUMBER() OVER (PARTITION BY host_uuid ORDER BY created_at DESC, id DESC) AS rn
			FROM mdm_windows_enrollments
			WHERE host_uuid IN (?)
		) newest
		WHERE rn = 1`, hostUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building windows user context query")
	}

	var rows []fleet.WindowsEnrollmentUserContext
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting windows enrollment user context")
	}

	byHost := make(map[string]fleet.WindowsEnrollmentUserContext, len(rows))
	for _, r := range rows {
		byHost[r.HostUUID] = r
	}
	return byHost, nil
}

// setMDMWindowsEnrollmentPollScheduleRelaxedDB records the intended DMClient poll schedule for the given Windows MDM enrollment (relaxed vs
// the aggressive default), written within the caller's transaction. The management session re-enqueues a poll Replace only when the desired
// schedule differs from this, so it is written once per intended change; delivery/acknowledgment of the Replace is handled by the command queue.
func (ds *Datastore) setMDMWindowsEnrollmentPollScheduleRelaxedDB(ctx context.Context, tx sqlx.ExtContext, enrollmentID uint, relaxed bool) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET poll_schedule_relaxed = ? WHERE id = ?`, relaxed, enrollmentID); err != nil {
		return ctxerr.Wrap(ctx, err, "set mdm windows enrollment poll schedule relaxed")
	}
	return nil
}

// MDMWindowsEnqueuePollScheduleCommand enqueues the DMClient poll-schedule Replace command and records the intended relaxed state for the
// enrollment in a single transaction.
func (ds *Datastore) MDMWindowsEnqueuePollScheduleCommand(
	ctx context.Context, enrollmentID uint, cmd *fleet.MDMWindowsCommand, relaxed bool,
) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if err := ds.mdmWindowsInsertCommandForEnrollmentIDsDB(ctx, tx, []uint{enrollmentID}, cmd); err != nil {
			return ctxerr.Wrap(ctx, err, "enqueue windows MDM poll schedule command")
		}
		if err := ds.setMDMWindowsEnrollmentPollScheduleRelaxedDB(ctx, tx, enrollmentID, relaxed); err != nil {
			return ctxerr.Wrap(ctx, err, "record windows MDM poll schedule intended")
		}
		return nil
	})
}

// SetMDMWindowsEnrollmentFleetdSyncCapable persists the last-observed CapabilityWindowsMDMSync value for the host's most recent Windows MDM
// enrollment. The orbit-config endpoint calls it on-change (the live capability header is only present on that request), so the OMA-DM
// management session, which has no such header, can gate poll relaxation on the stored value.
func (ds *Datastore) SetMDMWindowsEnrollmentFleetdSyncCapable(ctx context.Context, hostUUID string, capable bool) error {
	if _, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET fleetd_sync_capable = ? WHERE host_uuid = ? ORDER BY created_at DESC, id DESC LIMIT 1`,
		capable, hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "set mdm windows enrollment fleetd sync capable")
	}
	return nil
}

// SetMDMWindowsEnrollmentFleetdBitLockerPINCapable persists the last-observed CapabilityWindowsBitLockerPIN value for the host's most recent
// Windows MDM enrollment.
func (ds *Datastore) SetMDMWindowsEnrollmentFleetdBitLockerPINCapable(ctx context.Context, hostUUID string, capable bool) error {
	if _, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET fleetd_bitlocker_pin_capable = ? WHERE host_uuid = ? ORDER BY created_at DESC, id DESC LIMIT 1`,
		capable, hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "set mdm windows enrollment fleetd bitlocker pin capable")
	}
	return nil
}

// SetMDMWindowsManagedLocalAccountEscrowed records whether the host has escrowed a managed local account password for
// its current enrollment. It reports whether the value actually changed.
func (ds *Datastore) SetMDMWindowsManagedLocalAccountEscrowed(ctx context.Context, hostUUID string, escrowed bool) (bool, error) {
	res, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET managed_local_account_escrowed = ?
		 WHERE host_uuid = ? AND managed_local_account_escrowed != ?
		 ORDER BY created_at DESC, id DESC LIMIT 1`,
		escrowed, hostUUID, escrowed)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "set mdm windows enrollment managed local account escrowed")
	}
	changed, _ := res.RowsAffected()
	return changed > 0, nil
}

// ClearMDMWindowsManagedLocalAccountRotationRequest retires an outstanding rotation request once the device has
// escrowed the replacement password or reported a failure. Reporting whether one was outstanding lets the escrow
// endpoint tell a rotation from a first-time creation without a separate read.
func (ds *Datastore) ClearMDMWindowsManagedLocalAccountRotationRequest(ctx context.Context, hostUUID string) (bool, error) {
	// Pinned to the current enrollment by id so a stale enrollment row is never the one cleared.
	res, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET managed_local_account_rotation_requested = 0
		 WHERE managed_local_account_rotation_requested = 1
		   AND id = (SELECT id FROM (
		       SELECT id FROM mdm_windows_enrollments WHERE host_uuid = ?
		       ORDER BY created_at DESC, id DESC LIMIT 1
		   ) cur)`,
		hostUUID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "clear mdm windows enrollment managed local account rotation request")
	}
	cleared, _ := res.RowsAffected()
	return cleared > 0, nil
}

// MDMWindowsGetEnrolledDeviceByID returns the enrollment with the given row id.
func (ds *Datastore) MDMWindowsGetEnrolledDeviceByID(ctx context.Context, enrollmentID uint) (*fleet.MDMWindowsEnrolledDevice, error) {
	stmt := `SELECT
		id,
		mdm_device_id,
		mdm_hardware_id,
		device_state,
		device_type,
		device_name,
		enroll_type,
		enroll_user_id,
		enroll_proto_version,
		enroll_client_version,
		not_in_oobe,
		awaiting_configuration,
		awaiting_configuration_at,
		credentials_hash,
		credentials_acknowledged,
		hardware_serial,
		ztd_registration_id,
		enrolled_activity_at,
		created_at,
		updated_at,
		host_uuid
		FROM mdm_windows_enrollments WHERE id = ?`

	var winMDMDevice fleet.MDMWindowsEnrolledDevice
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &winMDMDevice, stmt, enrollmentID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice").WithID(enrollmentID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get windows mdm enrollment by id")
	}
	return &winMDMDevice, nil
}

func (ds *Datastore) MDMWindowsGetEnrolledDeviceWithHostUUID(ctx context.Context, hostUUID string) (*fleet.MDMWindowsEnrolledDevice, error) {
	// No host owns a whitespace-only UUID, so it can't identify one.
	if isBlankHostUUID(hostUUID) {
		return nil, ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice").WithMessage(hostUUID))
	}
	// use the writer because this is sometimes fetched soon after updating the host UUID
	return mdmWindowsGetEnrolledDeviceWithHostUUIDDB(ctx, ds.writer(ctx), hostUUID)
}

// mdmWindowsGetEnrolledDeviceWithHostUUIDDB fetches only the most recently enrolled entry, which matches the one we enqueue commands
// for. An unlinked enrollment has an empty host_uuid, which a blank UUID would otherwise match.
func mdmWindowsGetEnrolledDeviceWithHostUUIDDB(ctx context.Context, q sqlx.QueryerContext, hostUUID string) (*fleet.MDMWindowsEnrolledDevice, error) {
	stmt := `SELECT
		id,
		mdm_device_id,
		mdm_hardware_id,
		device_state,
		device_type,
		device_name,
		enroll_type,
		enroll_user_id,
		enroll_proto_version,
		enroll_client_version,
		not_in_oobe,
		awaiting_configuration,
		awaiting_configuration_at,
		credentials_hash,
		credentials_acknowledged,
		hardware_serial,
		ztd_registration_id,
		enrolled_activity_at,
		last_login_status,
		last_login_status_at,
		account_sid,
		created_at,
		updated_at,
		host_uuid
		FROM mdm_windows_enrollments WHERE host_uuid = ? AND host_uuid <> '' ORDER BY created_at DESC, id DESC LIMIT 1`

	var winMDMDevice fleet.MDMWindowsEnrolledDevice
	if err := sqlx.GetContext(ctx, q, &winMDMDevice, stmt, hostUUID); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice").WithMessage(hostUUID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get MDMWindowsGetEnrolledDeviceWithHostUUID")
	}
	return &winMDMDevice, nil
}

// MDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName fetches the most recent Windows MDM enrollment whose host_uuid is
// not yet populated and whose device_name matches the given computer name. This is the BYOD-before-osquery-ingest
// fallback used by callers (e.g. the setup-experience cancel flow) that need to consult enrollment state during the
// brief window between orbit/enroll and osquery's directIngestMDMDeviceIDWindows linking host_uuid. Constraining on
// the empty host_uuid avoids matching rows already linked to a different host that happens to share the same Windows
// computer name.
func (ds *Datastore) MDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName(ctx context.Context, deviceName string) (*fleet.MDMWindowsEnrolledDevice, error) {
	if deviceName == "" {
		return nil, ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice").WithMessage("empty device name"))
	}
	stmt := `SELECT
		id,
		mdm_device_id,
		mdm_hardware_id,
		device_state,
		device_type,
		device_name,
		enroll_type,
		enroll_user_id,
		enroll_proto_version,
		enroll_client_version,
		not_in_oobe,
		awaiting_configuration,
		awaiting_configuration_at,
		credentials_hash,
		credentials_acknowledged,
		hardware_serial,
		ztd_registration_id,
		enrolled_activity_at,
		created_at,
		updated_at,
		host_uuid
		FROM mdm_windows_enrollments
		WHERE device_name = ? AND host_uuid = ''
		ORDER BY created_at DESC, id DESC LIMIT 1`

	var winMDMDevice fleet.MDMWindowsEnrolledDevice
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &winMDMDevice, stmt, deviceName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice").WithMessage(deviceName))
		}
		return nil, ctxerr.Wrap(ctx, err, "get MDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName")
	}
	return &winMDMDevice, nil
}

// WindowsHostLiteByHardwareSerial looks up a Windows host by its hardware_serial. If multiple Windows hosts share the
// same serial (e.g. VM gold images that did not regenerate SMBIOS), the caller cannot pick safely so we return NotFound.
//
// The read honors ctxdb.RequirePrimary: a caller linking a just-enrolled host (whose hosts row may have been inserted
// seconds ago) must pass a primary-required context, otherwise replica lag can return a false NotFound.
func (ds *Datastore) WindowsHostLiteByHardwareSerial(ctx context.Context, hardwareSerial string) (*fleet.HostLite, error) {
	if hardwareSerial == "" {
		return nil, ctxerr.Wrap(ctx, notFound("Host").WithMessage("empty hardware serial"))
	}
	const stmt = `
		SELECT ` + hostLiteColumns + `
		FROM hosts h
		LEFT JOIN host_seen_times hst ON h.id = hst.host_id
		WHERE h.hardware_serial = ? AND h.platform = 'windows'
		LIMIT 2`
	var hosts []*fleet.HostLite
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, stmt, hardwareSerial); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select windows host by hardware serial")
	}
	if len(hosts) != 1 {
		return nil, ctxerr.Wrap(ctx, notFound("Host").WithMessage(hardwareSerial))
	}
	return hosts[0], nil
}

// WindowsHostLiteByUUID looks up a Windows host by UUID. Hosts can share a UUID, so it picks the one an enrollment's linked_host_id
// resolves to: the UUID's Windows MDM owner, else the highest id.
func (ds *Datastore) WindowsHostLiteByUUID(ctx context.Context, hostUUID string) (*fleet.HostLite, error) {
	const stmt = `
		SELECT ` + hostLiteColumns + `
		FROM hosts h
		LEFT JOIN host_seen_times hst ON h.id = hst.host_id
		WHERE h.uuid = ? AND h.platform = 'windows'
		ORDER BY ` + hostIsWindowsMDMOwner + ` DESC, h.id DESC LIMIT 1`
	var host fleet.HostLite
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &host, stmt, hostUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("Host").WithName(hostUUID))
		}
		return nil, ctxerr.Wrap(ctx, err, "select windows host by uuid")
	}
	return &host, nil
}

// MDMWindowsSaveUnlinkedEnrollmentHardwareSerial stores the SMBIOS serial reported over OMA-DM (DevDetail) on the most
// recent still-unlinked (host_uuid = "") enrollment row for the device. Written when the DevDetail linking path gets a
// serial but no matching hosts row exists yet, so a one-time enroll secret minted for the enrollment captures it.
func (ds *Datastore) MDMWindowsSaveUnlinkedEnrollmentHardwareSerial(ctx context.Context, mdmDeviceID string, hardwareSerial string) error {
	if _, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET hardware_serial = ?
		 WHERE mdm_device_id = ? AND host_uuid = ''
		 ORDER BY created_at DESC, id DESC LIMIT 1`,
		hardwareSerial, mdmDeviceID); err != nil {
		return ctxerr.Wrap(ctx, err, "save unlinked windows enrollment hardware serial")
	}
	return nil
}

// MDMWindowsClaimEnrolledActivity claims the right to record the mdm_enrolled activity for the given enrollment,
// returning true exactly once per enrollment row. The claim is the UPDATE itself: enrolled_activity_at only moves from
// NULL to a timestamp, so only the first one to get here sees rows affected.
func (ds *Datastore) MDMWindowsClaimEnrolledActivity(ctx context.Context, mdmHardwareID string, claimedAt time.Time) (bool, error) {
	res, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET enrolled_activity_at = ?
		 WHERE mdm_hardware_id = ? AND enrolled_activity_at IS NULL`,
		claimedAt, mdmHardwareID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "claim windows mdm enrolled activity")
	}
	aff, err := res.RowsAffected()
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "checking rows affected when claiming windows mdm enrolled activity")
	}
	return aff > 0, nil
}

// MDMWindowsReleaseEnrolledActivityClaim undoes a claim whose activity could not be recorded, so a later session retries.
func (ds *Datastore) MDMWindowsReleaseEnrolledActivityClaim(ctx context.Context, mdmHardwareID string, claimedAt time.Time) error {
	if _, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET enrolled_activity_at = NULL
		 WHERE mdm_hardware_id = ? AND enrolled_activity_at = ?`,
		mdmHardwareID, claimedAt); err != nil {
		return ctxerr.Wrap(ctx, err, "release windows mdm enrolled activity claim")
	}
	return nil
}

// MDMWindowsSetEnrollmentFleetdPresent records that fleetd was seen present for the enrollment, linked to hostUUID when checked. It is
// cleared when the enrollment is relinked or its host is deleted. Otherwise the management session can skip re-checking.
func (ds *Datastore) MDMWindowsSetEnrollmentFleetdPresent(ctx context.Context, enrollmentID uint, hostUUID string) error {
	if _, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET fleetd_present_at = NOW(6)
		 WHERE id = ? AND fleetd_present_at IS NULL AND host_uuid = ?
		   AND (host_uuid = '' OR EXISTS (
		       SELECT 1 FROM hosts h WHERE h.uuid = mdm_windows_enrollments.host_uuid AND h.platform = 'windows'))`,
		enrollmentID, hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "set mdm windows enrollment fleetd present")
	}
	return nil
}

// MDMWindowsEnrollSecretPolicySentSinceDelete implements fleet.Datastore. An install still in the queue counts, because the session
// that first sees fleetd can carry the install's result, which is saved after the session is handled. One the device rejected, or
// that Fleet failed as undeliverable, doesn't. Commands are ordered by id: created_at has only second precision.
func (ds *Datastore) MDMWindowsEnrollSecretPolicySentSinceDelete(ctx context.Context, enrollmentID uint, installLocURI, policyLocURI string) (bool, error) {
	var sent bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &sent, `
		SELECT EXISTS (
			SELECT 1 FROM windows_mdm_commands c JOIN (
				SELECT command_uuid FROM windows_mdm_command_queue WHERE enrollment_id = ? AND acked_at IS NULL
				UNION
				SELECT command_uuid FROM windows_mdm_command_results WHERE enrollment_id = ? AND status_code LIKE '2%'
			) ec ON ec.command_uuid = c.command_uuid
			WHERE c.target_loc_uri = ? AND LOCATE(?, c.raw_command) > 0
				AND c.id > (
					SELECT COALESCE(MAX(d.id), 0) FROM windows_mdm_commands d JOIN (
						SELECT command_uuid FROM windows_mdm_command_queue WHERE enrollment_id = ?
						UNION
						SELECT command_uuid FROM windows_mdm_command_results WHERE enrollment_id = ?
					) ed ON ed.command_uuid = d.command_uuid
					WHERE d.target_loc_uri = ?))`,
		enrollmentID, enrollmentID, installLocURI, policyLocURI, enrollmentID, enrollmentID, policyLocURI); err != nil {
		return false, ctxerr.Wrap(ctx, err, "check windows mdm enroll secret policy sent")
	}
	return sent, nil
}

// MDMWindowsGetCommandAttempts implements fleet.Datastore. It reads the results too, because answered commands leave the queue after
// an hour.
func (ds *Datastore) MDMWindowsGetCommandAttempts(ctx context.Context, enrollmentID uint, targetLocURI string) (*fleet.MDMWindowsCommandAttempts, error) {
	var attempts fleet.MDMWindowsCommandAttempts
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &attempts, `
		SELECT
			COUNT(DISTINCT c.command_uuid) AS attempts,
			COALESCE(MAX(ec.pending), FALSE) AS has_pending,
			MAX(GREATEST(c.created_at, COALESCE(r.created_at, c.created_at))) AS last_attempt_at,
			COALESCE(SUBSTRING_INDEX(GROUP_CONCAT(r.status_code ORDER BY c.id DESC), ',', 1), '') AS last_status
		FROM (
			SELECT command_uuid, acked_at IS NULL AS pending FROM windows_mdm_command_queue WHERE enrollment_id = ?
			UNION
			SELECT command_uuid, FALSE AS pending FROM windows_mdm_command_results WHERE enrollment_id = ?
		) ec
		JOIN windows_mdm_commands c ON c.command_uuid = ec.command_uuid
		LEFT JOIN windows_mdm_command_results r ON r.enrollment_id = ? AND r.command_uuid = ec.command_uuid
		WHERE c.target_loc_uri = ?`,
		enrollmentID, enrollmentID, enrollmentID, targetLocURI); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get windows mdm command attempts")
	}
	return &attempts, nil
}

// MDMWindowsConflictingEnrollmentHardwareID reports whether hostUUID is already claimed by an enrollment belonging to
// hardware other than mdmHardwareID. The returned ID is only for logging which device holds the host; conflicted is the
// answer, because an enrollment may carry an empty mdm_hardware_id and would otherwise be indistinguishable from "no
// incumbent".
//
// A device re-enrolling never conflicts with itself: MDMWindowsDeleteEnrolledDeviceOnReenrollment removes its previous
// row by hardware ID before the new one is inserted, so its claim on the host is gone before any linking runs. That
// holds because the hardware ID is stable across a wipe (even when enrolling with a different Entra ID).
func (ds *Datastore) MDMWindowsConflictingEnrollmentHardwareID(ctx context.Context, hostUUID string, mdmHardwareID string) (conflicted bool, conflictingHardwareID string, err error) {
	if hostUUID == "" {
		return false, "", nil
	}

	const stmt = `
		SELECT mdm_hardware_id
		FROM mdm_windows_enrollments
		WHERE host_uuid = ? AND mdm_hardware_id != ?
		ORDER BY id DESC
		LIMIT 1`

	err = sqlx.GetContext(ctx, ds.reader(ctx), &conflictingHardwareID, stmt, hostUUID, mdmHardwareID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, "", nil
	case err != nil:
		return false, "", ctxerr.Wrap(ctx, err, "get conflicting windows mdm enrollment hardware id")
	}
	return true, conflictingHardwareID, nil
}

// GetWindowsEnrollmentDefaultFleet returns the configured default fleet for new user-driven Windows MDM enrollments.
// Returns (nil, "") when no default is configured (including when the referenced fleet was deleted, which nulls the FK).
func (ds *Datastore) GetWindowsEnrollmentDefaultFleet(ctx context.Context) (*uint, string, error) {
	return getWindowsEnrollmentDefaultFleetDB(ctx, ds.reader(ctx))
}

func getWindowsEnrollmentDefaultFleetDB(ctx context.Context, q sqlx.QueryerContext) (*uint, string, error) {
	var row struct {
		TeamID   *uint   `db:"default_team_id"`
		TeamName *string `db:"team_name"`
	}
	err := sqlx.GetContext(ctx, q, &row, `
		SELECT mwec.default_team_id, t.name AS team_name
		FROM mdm_windows_enrollment_config mwec
		LEFT JOIN teams t ON t.id = mwec.default_team_id
		WHERE mwec.id = 1`)
	if err != nil {
		// The migration seeds the singleton row, so this is only reachable if it was deleted out from under us.
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", nil
		}
		return nil, "", ctxerr.Wrap(ctx, err, "get windows enrollment default fleet")
	}
	if row.TeamID == nil || row.TeamName == nil {
		return nil, "", nil
	}
	return row.TeamID, *row.TeamName, nil
}

// SetWindowsEnrollmentDefaultFleet sets (or clears, with nil) the default fleet for new user-driven Windows MDM enrollments.
func (ds *Datastore) SetWindowsEnrollmentDefaultFleet(ctx context.Context, fleetID *uint) error {
	res, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollment_config SET default_team_id = ? WHERE id = 1`, fleetID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "set windows enrollment default fleet")
	}
	rows, _ := res.RowsAffected()
	if rows != 1 {
		return ctxerr.Wrap(ctx, fmt.Errorf("set windows enrollment default fleet: expected 1 row updated, got %d", rows))
	}
	return nil
}

// HasWindowsSetupExperienceItemsForTeam returns true if any active Windows setup-experience software
// installers with install_during_setup=TRUE are configured for the given team. teamID=0 means "no team /
// global", matching the value EnqueueSetupExperienceItems passes in for hosts on no team.
func (ds *Datastore) HasWindowsSetupExperienceItemsForTeam(ctx context.Context, teamID uint) (bool, error) {
	const stmt = `
SELECT EXISTS (
	SELECT 1 FROM software_installers
	WHERE platform = 'windows'
		AND install_during_setup = TRUE
		AND global_or_team_id = ?
		AND is_active = TRUE
)`
	var hasItems bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &hasItems, stmt, teamID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "check setup experience items configured")
	}
	return hasItems, nil
}

// GetMDMWindowsHostConfigState returns the Windows MDM per-host state read on each orbit config check-in for a connected Windows host: the
// Autopilot ESP awaiting-configuration value and whether the host's most recent enrollment has queued, unacknowledged commands. This is a
// single indexed row read; has_pending_commands is a denormalized flag maintained in the enqueue/ack transactions (set directly on a
// non-poll enqueue, recomputed via EXISTS on acknowledgment), so the hot polling path never recomputes an EXISTS across the command queue.
// Internal poll-schedule Replaces are excluded from the flag, so tuning the poll cadence does not itself request an on-demand wake. Reader-backed;
// wrap the context with ctxdb.RequirePrimary for primary-routed reads.
func (ds *Datastore) GetMDMWindowsHostConfigState(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
	const stmt = `
		SELECT
			awaiting_configuration,
			has_pending_commands,
			fleetd_sync_capable,
			fleetd_bitlocker_pin_capable,
			bitlocker_pin_request_pending,
			managed_local_account_escrowed,
			managed_local_account_rotation_requested,
			id,
			created_at,
			account_sid
		FROM mdm_windows_enrollments
		WHERE host_uuid = ?
		ORDER BY created_at DESC, id DESC
		LIMIT 1`
	var row struct {
		AwaitingConfiguration                fleet.WindowsMDMAwaitingConfiguration `db:"awaiting_configuration"`
		HasPendingCommands                   bool                                  `db:"has_pending_commands"`
		FleetdSyncCapable                    bool                                  `db:"fleetd_sync_capable"`
		FleetdBitLockerPINCapable            bool                                  `db:"fleetd_bitlocker_pin_capable"`
		BitLockerPINRequestPending           bool                                  `db:"bitlocker_pin_request_pending"`
		ManagedLocalAccountEscrowed          bool                                  `db:"managed_local_account_escrowed"`
		ManagedLocalAccountRotationRequested bool                                  `db:"managed_local_account_rotation_requested"`
		EnrollmentID                         uint                                  `db:"id"`
		EnrolledAt                           time.Time                             `db:"created_at"`
		AccountSID                           string                                `db:"account_sid"`
	}
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &row, stmt, hostUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice").WithMessage(hostUUID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get MDMWindowsHostConfigState")
	}
	return &fleet.MDMWindowsHostConfigState{
		AwaitingConfiguration:                row.AwaitingConfiguration,
		HasPendingCommands:                   row.HasPendingCommands,
		FleetdSyncCapable:                    row.FleetdSyncCapable,
		FleetdBitLockerPINCapable:            row.FleetdBitLockerPINCapable,
		BitLockerPINRequestPending:           row.BitLockerPINRequestPending,
		ManagedLocalAccountEscrowed:          row.ManagedLocalAccountEscrowed,
		ManagedLocalAccountRotationRequested: row.ManagedLocalAccountRotationRequested,
		EnrollmentID:                         row.EnrollmentID,
		EnrolledAt:                           row.EnrolledAt,
		AccountSID:                           row.AccountSID,
	}, nil
}

// windowsMDMHasPendingCommandsExpr computes whether an enrollment (aliased e) has queued, unacknowledged commands other than internal
// poll-schedule Replaces. It backs the denormalized mdm_windows_enrollments.has_pending_commands flag. The single ? placeholder is the
// poll-schedule LocURI to exclude.
//
// Pending is "queued with acked_at still NULL": the ack transaction stamps acked_at on the rows it records results for
// (soft dequeue), so this is an index probe on (enrollment_id, acked_at) over only the actually-pending rows.
const windowsMDMHasPendingCommandsExpr = `EXISTS (
	SELECT 1
	FROM windows_mdm_command_queue q
	JOIN windows_mdm_commands c ON c.command_uuid = q.command_uuid
	WHERE q.enrollment_id = e.id
		AND q.acked_at IS NULL
		AND c.target_loc_uri <> ?
)`

// recomputeMDMWindowsHasPendingCommandsByEnrollmentIDs refreshes the has_pending_commands flag for the given enrollments by evaluating the
// full EXISTS. Call it inside the transaction that may have cleared an enrollment's last pending command (acknowledgment) so the flag can
// flip back to false. The enqueue paths do NOT use this: inserting a non-poll command can only set the flag true, so they call the cheaper
// markMDMWindowsHasPendingCommandsBy* helpers instead of recomputing the EXISTS.
func (ds *Datastore) recomputeMDMWindowsHasPendingCommandsByEnrollmentIDs(ctx context.Context, tx sqlx.ExtContext, enrollmentIDs []uint) error {
	if len(enrollmentIDs) == 0 {
		return nil
	}
	// Batch to match the bounded queue-insert path; a single IN (...) over a large fan-out could exceed MySQL's placeholder limit.
	return common_mysql.BatchProcessSimple(enrollmentIDs, windowsMDMCommandQueueBatchSize, func(batch []uint) error {
		// The has_pending_commands = 1 guard is defense-in-depth, not the primary idle-path optimization: the management
		// session already skips the refresh entirely (no statement at all) when the flag loaded at session start is 0,
		// so this clause only matters for callers that do not pre-gate, or when the loaded flag was stale. It is safe
		// because the refresh only exists for the 1 -> 0 transition - the enqueue paths own 0 -> 1 by setting the flag
		// directly.
		stmt, args, err := sqlx.In(
			`UPDATE mdm_windows_enrollments e SET e.has_pending_commands = `+windowsMDMHasPendingCommandsExpr+
				` WHERE e.id IN (?) AND e.has_pending_commands = 1`,
			syncml.DMClientPollIntervalLocURI, batch,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build recompute has_pending_commands by enrollment ids")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "recompute has_pending_commands by enrollment ids")
		}
		return nil
	})
}

// MDMWindowsRefreshHasPendingCommands recomputes the denormalized has_pending_commands flag for one enrollment on the
// writer. The management session flow calls it at most once per OMA-DM session: only when the pending-commands fetch for
// the reply comes back empty (the session has drained the queue, so the flag may flip to 0). Mid-session messages skip it
// entirely. The flag provably stays 1 while commands remain queued, having been set by the enqueue paths. Running it
// outside the ack transaction is safe: the EXISTS recompute is authoritative against the writer, so a concurrent enqueue
// between the fetch and this refresh still lands on has_pending_commands = 1.
func (ds *Datastore) MDMWindowsRefreshHasPendingCommands(ctx context.Context, enrollmentID uint) error {
	return ds.recomputeMDMWindowsHasPendingCommandsByEnrollmentIDs(ctx, ds.writer(ctx), []uint{enrollmentID})
}

// markMDMWindowsHasPendingCommandsByEnrollmentIDs sets has_pending_commands = 1 for the given enrollments without recomputing the EXISTS.
// The enqueue paths use it because inserting a non-poll command means a pending command now exists by construction; only the acknowledgment
// path, which can clear the last pending command, needs the full recompute.
func (ds *Datastore) markMDMWindowsHasPendingCommandsByEnrollmentIDs(ctx context.Context, tx sqlx.ExtContext, enrollmentIDs []uint) error {
	if len(enrollmentIDs) == 0 {
		return nil
	}
	// Batch to match the bounded queue-insert path; a single IN (...) over a large fan-out could exceed MySQL's placeholder limit.
	return common_mysql.BatchProcessSimple(enrollmentIDs, windowsMDMCommandQueueBatchSize, func(batch []uint) error {
		stmt, args, err := sqlx.In(`UPDATE mdm_windows_enrollments SET has_pending_commands = 1 WHERE id IN (?)`, batch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build mark has_pending_commands by enrollment ids")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "mark has_pending_commands by enrollment ids")
		}
		return ds.notifyOrbitConfigWindowsMDMSync(ctx, tx, batch)
	})
}

// MDMWindowsInsertEnrolledDevice inserts a new MDMWindowsEnrolledDevice in the
// database.
func (ds *Datastore) MDMWindowsInsertEnrolledDevice(ctx context.Context, device *fleet.MDMWindowsEnrolledDevice) error {
	stmt := `
		INSERT INTO mdm_windows_enrollments (
			mdm_device_id,
			mdm_hardware_id,
			device_state,
			device_type,
			device_name,
			enroll_type,
			enroll_user_id,
			enroll_proto_version,
			enroll_client_version,
			not_in_oobe,
			awaiting_configuration,
			awaiting_configuration_at,
			host_uuid,
			credentials_hash,
			credentials_acknowledged,
			ztd_registration_id,
			entra_device_id)
		VALUES
			(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, UUID_TO_BIN(NULLIF(?, '')))
		ON DUPLICATE KEY UPDATE
			mdm_device_id         = VALUES(mdm_device_id),
			device_state          = VALUES(device_state),
			device_type           = VALUES(device_type),
			device_name           = VALUES(device_name),
			enroll_type           = VALUES(enroll_type),
			enroll_user_id        = VALUES(enroll_user_id),
			enroll_proto_version  = VALUES(enroll_proto_version),
			enroll_client_version = VALUES(enroll_client_version),
			not_in_oobe           = VALUES(not_in_oobe),
			awaiting_configuration = VALUES(awaiting_configuration),
			awaiting_configuration_at = VALUES(awaiting_configuration_at),
			host_uuid             = VALUES(host_uuid),
			credentials_hash      = VALUES(credentials_hash),
			credentials_acknowledged = VALUES(credentials_acknowledged),
			-- A re-enrollment may not have ztd id, so don't overwrite.
			ztd_registration_id   = IF(VALUES(ztd_registration_id) = '', ztd_registration_id, VALUES(ztd_registration_id)),
			entra_device_id       = VALUES(entra_device_id),
			-- Windows ties a new enrollment to the account that made it.
			account_sid           = '',
			fleetd_present_at     = NULL
	`
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if device.HostUUID != "" && device.LinkedHostID != nil {
			if err := claimWindowsMDMUUIDOwnerDB(ctx, tx, device.HostUUID, *device.LinkedHostID, device.MDMHardwareID,
				windowsMDMOwnerClaimedByEnrollment); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(
			ctx,
			stmt,
			device.MDMDeviceID,
			device.MDMHardwareID,
			device.MDMDeviceState,
			device.MDMDeviceType,
			device.MDMDeviceName,
			device.MDMEnrollType,
			device.MDMEnrollUserID,
			device.MDMEnrollProtoVersion,
			device.MDMEnrollClientVersion,
			device.MDMNotInOOBE,
			device.AwaitingConfiguration,
			device.AwaitingConfigurationAt,
			device.HostUUID,
			device.CredentialsHash,
			device.CredentialsAcknowledged,
			device.ZTDRegistrationID,
			device.EntraDeviceID,
		)
		if err != nil {
			if IsDuplicate(err) {
				return ctxerr.Wrap(ctx, alreadyExists("MDMWindowsEnrolledDevice", device.MDMHardwareID))
			}
			return ctxerr.Wrap(ctx, err, "inserting MDMWindowsEnrolledDevice")
		}
		return nil
	})
}

// forgetEndUserAfterWindowsResetDB clears the previous end user of a host coming back from a reset, before the reset status goes.
func forgetEndUserAfterWindowsResetDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string) error {
	var hostID uint
	err := sqlx.GetContext(ctx, tx, &hostID, windowsHostIDOfUUIDOwnerFirst, hostUUID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return ctxerr.Wrap(ctx, err, "get host for end user clear")
	}
	_, err = clearEndUserAfterWindowsResetDB(ctx, tx, hostID)
	return err
}

// windowsWipeAcknowledged is true while the host aliased h has a wipe or reset that one of its own enrollments acknowledged, as in
// windowsResetAckDB.
const windowsWipeAcknowledged = `EXISTS (
	SELECT 1 FROM host_mdm_actions hma
	JOIN windows_mdm_command_results wmcr ON wmcr.command_uuid = hma.wipe_ref
	JOIN mdm_windows_enrollments mwe ON mwe.id = wmcr.enrollment_id AND mwe.host_uuid = h.uuid
	WHERE hma.host_id = h.id AND wmcr.status_code LIKE '2%'
)`

// forgetAgentAfterWindowsWipeDB clears the node keys of a host coming back from a wipe or reset it acknowledged, and the install key
// of its zero-touch fleetd install, before that status goes, since the device lost its agent. The device can then claim the host
// again like one no agent has enrolled as, and end user authentication treats fleetd's next enrollment as new. The mysqlredis wrapper
// of MDMWindowsDeleteEnrolledDeviceOnReenrollment invalidates the host cache.
func forgetAgentAfterWindowsWipeDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string) error {
	if hostUUID == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE windows_zero_touch_hosts wzt JOIN hosts h ON h.id = wzt.host_id SET wzt.install_key_hash = NULL
		WHERE h.uuid = ? AND `+windowsWipeAcknowledged, hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear windows zero-touch install key after wipe")
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE hosts h SET h.orbit_node_key = NULL, h.node_key = NULL
		WHERE h.uuid = ? AND `+windowsWipeAcknowledged, hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear node keys after wipe")
	}
	return nil
}

// forgetOsqueryAfterWindowsWipeDB clears osquery's node key, and the one-time secrets orbit used, of a host whose fleetd enrolls with a
// shared secret after a wipe or reset the host acknowledged, before EnrollOrbit clears that status. The device lost both, so osquery's
// next enrollment counts as its first after orbit's (see rejectSharedSecretForMDMManagedWindowsHost).
func forgetOsqueryAfterWindowsWipeDB(ctx context.Context, tx sqlx.ExtContext, hostID uint) error {
	var wiped bool
	if err := sqlx.GetContext(ctx, tx, &wiped, `SELECT `+windowsWipeAcknowledged+` FROM hosts h WHERE h.id = ?`, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "check acknowledged wipe at orbit enrollment")
	}
	if !wiped {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hosts SET node_key = NULL WHERE id = ?`, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear osquery node key after wipe")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM host_one_time_enroll_secrets WHERE host_id = ? AND orbit_used_at IS NOT NULL`,
		hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "delete one-time enroll secrets used before wipe")
	}
	return nil
}

// MDMWindowsDeleteEnrolledDeviceOnReenrollment deletes a Windows device
// enrollment entry from the database using the device's hardware ID as it is
// re-enrolling. It also cleans up host_mdm_windows_profiles so profile
// delivery statuses are reset for the new enrollment.
// It returns the host UUID the deleted enrollment was linked to, if any.
func (ds *Datastore) MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx context.Context, mdmDeviceHWID string) (string, error) {
	const (
		delStmt         = "DELETE FROM mdm_windows_enrollments WHERE mdm_hardware_id = ?"
		loadStmt        = "SELECT host_uuid FROM mdm_windows_enrollments WHERE mdm_hardware_id = ? LIMIT 1"
		delActionsStmt  = "DELETE FROM host_mdm_actions WHERE host_id = (" + windowsHostIDOfUUIDOwnerFirst + ")"
		delProfilesStmt = "DELETE FROM host_mdm_windows_profiles WHERE host_uuid = ?"
		// setup_experience_status_results.host_uuid is keyed by fleet.HostUUIDForSetupExperience; for Windows that's the
		// host's OsqueryHostID, NOT the Fleet host UUID stored on the MDM enrollment. Resolve via JOIN so we delete by
		// whichever identifier matches (works for both shapes).
		delSetupExpStmt = `DELETE ser FROM setup_experience_status_results ser
			JOIN hosts h ON ser.host_uuid = h.osquery_host_id OR ser.host_uuid = h.uuid
			WHERE h.uuid = ?`
		// The steps of a setup that goes on (see setupRunsStmt) stay. Their priority tells them apart from the moment they're queued.
		delUpcomingStmt = `DELETE ua FROM upcoming_activities ua JOIN hosts h ON h.id = ua.host_id
			WHERE h.uuid = ? AND NOT (? AND ua.priority = ?)`
		// The device enrolls again while its zero-touch setup runs and without a wipe: the same install, as when fleetd unenrolls
		// from an enrollment that Windows never finished. Nothing would queue the setup's steps again.
		setupRunsStmt = `SELECT EXISTS (SELECT 1 FROM windows_zero_touch_hosts wzt JOIN hosts h ON h.id = wzt.host_id
			WHERE h.uuid = ? AND wzt.status = ? AND NOT ` + windowsWipeAcknowledged + `)`
	)

	// Assigned inside the transaction, which withRetryTxx may run more than once, so it is reset on every attempt.
	var deletedHostUUID string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		deletedHostUUID = ""

		var hostUUID sql.NullString
		switch err := sqlx.GetContext(ctx, tx, &hostUUID, loadStmt, mdmDeviceHWID); err {
		case nil:
			if hostUUID.Valid {
				deletedHostUUID = hostUUID.String

				var setupRuns bool
				if err := sqlx.GetContext(ctx, tx, &setupRuns, setupRunsStmt, hostUUID.String,
					fleet.WindowsZeroTouchSettingUp); err != nil {
					return ctxerr.Wrap(ctx, err, "check windows zero-touch setup on re-enrollment")
				}
				if err := forgetEndUserAfterWindowsResetDB(ctx, tx, hostUUID.String); err != nil {
					return err
				}
				if err := forgetAgentAfterWindowsWipeDB(ctx, tx, hostUUID.String); err != nil {
					return err
				}
				// Clear lock/wipe status
				if _, err := tx.ExecContext(ctx, delActionsStmt, hostUUID.String); err != nil {
					return ctxerr.Wrap(ctx, err, "delete host_mdm_actions for host")
				}
				// Clear profile delivery statuses so they get re-delivered
				// on the new enrollment.
				if _, err := tx.ExecContext(ctx, delProfilesStmt, hostUUID.String); err != nil {
					return ctxerr.Wrap(ctx, err, "delete host_mdm_windows_profiles for host")
				}
				// Drop the now-orphaned per-host profile status rollup row.
				if err := updateWindowsProfilesStatusRollupDB(ctx, tx, []string{hostUUID.String}, false); err != nil {
					return ctxerr.Wrap(ctx, err, "clearing windows profiles status rollup on re-enrollment")
				}
				if !setupRuns {
					// Clear setup experience results so they get re-enqueued on the new enrollment.
					if _, err := tx.ExecContext(ctx, delSetupExpStmt, hostUUID.String); err != nil {
						return ctxerr.Wrap(ctx, err, "delete setup_experience_status_results for host")
					}
				}
				// Clear ALL stale upcoming activities (any activity_type) so they don't block new activities on re-enrollment.
				if _, err := tx.ExecContext(ctx, delUpcomingStmt, hostUUID.String, setupRuns,
					fleet.SetupExperienceActivityPriority); err != nil {
					return ctxerr.Wrap(ctx, err, "delete upcoming_activities for host")
				}
				// Retire the escrowed managed local account password.
				if err := softDeleteManagedLocalAccountPasswordDB(ctx, tx, hostUUID.String); err != nil {
					return ctxerr.Wrap(ctx, err, "soft delete managed local account password on re-enrollment")
				}
			}

		case sql.ErrNoRows:
			// nothing to delete, return early
			return ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice"))

		default:
			return ctxerr.Wrap(ctx, err, "load host_uuid for MDMWindowsEnrolledDevice")
		}

		res, err := tx.ExecContext(ctx, delStmt, mdmDeviceHWID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete MDMWindowsEnrolledDevice")
		}

		deleted, _ := res.RowsAffected()
		if deleted == 1 {
			return nil
		}

		return ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice"))
	})
	if err != nil {
		return "", err
	}
	return deletedHostUUID, nil
}

// MDMWindowsDeleteEnrolledDeviceWithDeviceID deletes a given
// MDMWindowsEnrolledDevice entry from the database using the device id.
// It also cleans up all host_mdm_windows_profiles rows for the host since
// the device can no longer receive MDM commands after unenrollment.
func (ds *Datastore) MDMWindowsDeleteEnrolledDeviceWithDeviceID(ctx context.Context, mdmDeviceID string) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Look up host_uuid before deleting the enrollment so we can clean up profile rows.
		// Use sql.NullString since host_uuid may be NULL if the enrollment hasn't been linked to a host yet.
		var hostUUID sql.NullString
		err := sqlx.GetContext(ctx, tx,
			&hostUUID, `SELECT host_uuid FROM mdm_windows_enrollments WHERE mdm_device_id = ? ORDER BY created_at DESC LIMIT 1`, mdmDeviceID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice"))
			}
			return ctxerr.Wrap(ctx, err, "looking up host_uuid for enrolled device")
		}

		res, err := tx.ExecContext(ctx, `DELETE FROM mdm_windows_enrollments WHERE mdm_device_id = ?`, mdmDeviceID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "deleting Windows enrolled device")
		}

		deleted, _ := res.RowsAffected()
		if deleted != 1 {
			return ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice"))
		}

		// Clean up all host_mdm_windows_profiles rows for this host since it can no longer receive MDM commands.
		if hostUUID.Valid && hostUUID.String != "" {
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM host_mdm_windows_profiles WHERE host_uuid = ?`, hostUUID.String); err != nil {
				return ctxerr.Wrap(ctx, err, "cleaning up Windows host MDM profiles after unenrollment")
			}
			// Drop the now-orphaned per-host profile status rollup row.
			if err := updateWindowsProfilesStatusRollupDB(ctx, tx, []string{hostUUID.String}, false); err != nil {
				return ctxerr.Wrap(ctx, err, "clearing windows profiles status rollup on unenrollment")
			}
		}

		return nil
	})
}

// MDMWindowsBulkInsertCommands inserts multiple MDM commands in a single
// multi-row INSERT. Duplicate commands are silently ignored. Complementary to
// MDMWindowsEnqueueCommandAndUpsertHostProfiles
func (ds *Datastore) MDMWindowsBulkInsertCommands(ctx context.Context, cmds []*fleet.MDMWindowsCommand) error {
	if len(cmds) == 0 {
		return nil
	}

	var sb strings.Builder
	var args []any
	for i, cmd := range cmds {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString("(?, ?, ?)")
		args = append(args, cmd.CommandUUID, cmd.RawCommand, cmd.TargetLocURI)
	}

	stmt := fmt.Sprintf(`
		INSERT INTO windows_mdm_commands (command_uuid, raw_command, target_loc_uri)
		VALUES %s
		ON DUPLICATE KEY UPDATE command_uuid = command_uuid`, sb.String())
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "bulk inserting MDMWindowsCommands")
	}
	return nil
}

// this function inserts both the host_mdm_windows_profile entries and the actual mdm_windows_command_queue entries for a given command and list of hosts.
// We do the host-targeting pieces in a transaction to ensure that we don't end up with queued commands that don't have corresponding host profile entries,
// which would previously cause issues when processing responses from the device if there was a long delay between enqueing the command and the host profile
// entry insertion. It is done in batches for performance reasons and the command itself is inserted before the batches begin. It need not be one big tranasaction
// as long as a given host's command queue entry and host profile entry are inserted in the same transaction. Note that unlike the insert command function below
// this does not work with device IDs, only host UUIDs
func (ds *Datastore) MDMWindowsInsertCommandAndUpsertHostProfilesForHosts(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand, payload []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
	if len(hostUUIDs) == 0 {
		return nil
	}

	// Insert the command once, outside of the batched transactions.
	cmdStmt := `
		INSERT INTO windows_mdm_commands (command_uuid, raw_command, target_loc_uri)
		VALUES (?, ?, ?)
		ON DUPLICATE KEY UPDATE command_uuid = command_uuid
	`
	if _, err := ds.writer(ctx).ExecContext(ctx, cmdStmt, cmd.CommandUUID, cmd.RawCommand, cmd.TargetLocURI); err != nil {
		return ctxerr.Wrap(ctx, err, "inserting MDMWindowsCommand")
	}

	return ds.MDMWindowsEnqueueCommandAndUpsertHostProfiles(ctx, hostUUIDs, cmd, payload)
}

// maxMDMWindowsProfileDetailLen is the byte capacity of host_mdm_windows_profiles.detail, a TEXT column.
const maxMDMWindowsProfileDetailLen = 65535

// truncateMDMWindowsProfileDetail clips a profile detail to what the DB column can hold.
func truncateMDMWindowsProfileDetail(detail string) string {
	return str.TruncateBytes(detail, maxMDMWindowsProfileDetailLen, "... (truncated)")
}

// RefreshMDMWindowsProfilesStatusRollup recomputes the per-host profile status rollup for the given hosts, one autocommit statement
// per batch so no locks are held across batches.
func (ds *Datastore) RefreshMDMWindowsProfilesStatusRollup(ctx context.Context, hostUUIDs []string) error {
	return updateWindowsProfilesStatusRollupDB(ctx, ds.writer(ctx), hostUUIDs, true)
}

// MDMWindowsEnqueueCommandAndUpsertHostProfiles enqueues a command for hosts
// and upserts their profile tracking rows. The command must already exist in
// windows_mdm_commands (inserted via MDMWindowsBulkInsertCommands or
// MDMWindowsInsertCommandAndUpsertHostProfilesForHosts). The per-host profile status rollup is not refreshed here: recomputing it
// per command re-aggregates every profile row of the hosts each time, so the caller refreshes it once per host window instead.
func (ds *Datastore) MDMWindowsEnqueueCommandAndUpsertHostProfiles(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand, payload []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
	if len(hostUUIDs) == 0 {
		return nil
	}

	const defaultBatchSize = 1000
	batchSize := defaultBatchSize
	if ds.testUpsertMDMDesiredProfilesBatchSize > 0 {
		batchSize = ds.testUpsertMDMDesiredProfilesBatchSize
	}

	// Build a map from host UUID to its corresponding profile payload for quick lookup.
	payloadByHostUUID := make(map[string]*fleet.MDMWindowsBulkUpsertHostProfilePayload, len(payload))
	for _, p := range payload {
		payloadByHostUUID[p.HostUUID] = p
	}

	// Insert command queue entries and host profile entries in batches.
	// The queue INSERT ... SELECT silently skips hosts without an
	// enrollment; profile rows are upserted for all hosts in the batch.
	var (
		queueHostUUIDs []string
		profileArgs    []any
		profileSB      strings.Builder
		batchCount     int
	)

	executeBatch := func() error {
		return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
			// Enqueuing the command and flagging the affected enrollments both need the latest enrollment id per host UUID
			// (SELECT MAX(id) ... GROUP BY host_uuid).
			if len(queueHostUUIDs) > 0 {
				// Hosts whose enrollment was deleted resolve to no id and are silently skipped.
				enrollmentIDs, err := ds.getEnrollmentIDsByHostUUIDDB(ctx, tx, queueHostUUIDs)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "resolving enrollment ids for MDMWindowsCommandQueue insert")
				}
				if len(enrollmentIDs) > 0 {
					// Plain VALUES insert keyed by the resolved enrollment ids; the unique (enrollment_id, command_uuid) key still
					// surfaces a duplicate the same way the INSERT ... SELECT did.
					if err := common_mysql.BatchProcessSimple(enrollmentIDs, windowsMDMCommandQueueBatchSize, func(batch []uint) error {
						valuesPart := strings.TrimSuffix(strings.Repeat("(?, ?),", len(batch)), ",")
						args := make([]any, 0, len(batch)*2)
						for _, eid := range batch {
							args = append(args, eid, cmd.CommandUUID)
						}
						if _, err := tx.ExecContext(ctx,
							`INSERT INTO windows_mdm_command_queue (enrollment_id, command_uuid) VALUES `+valuesPart, args...); err != nil {
							if IsDuplicate(err) {
								return ctxerr.Wrap(ctx, alreadyExists("MDMWindowsCommandQueue", cmd.CommandUUID))
							}
							return ctxerr.Wrap(ctx, err, "batch inserting MDMWindowsCommandQueue")
						}
						return nil
					}); err != nil {
						return err
					}

					// A pending command now exists, so set the flag directly in this same transaction. Flag by the enrollment ids we already
					// resolved.
					if cmd.TargetLocURI != syncml.DMClientPollIntervalLocURI {
						if err := ds.markMDMWindowsHasPendingCommandsByEnrollmentIDs(ctx, tx, enrollmentIDs); err != nil {
							return err
						}
					}
				}
			}

			// Should never happen
			if len(profileArgs) == 0 {
				return nil
			}

			// Upsert host profile entries.
			profileStmt := fmt.Sprintf(
				`
				INSERT INTO host_mdm_windows_profiles (
					profile_uuid, host_uuid, status, operation_type,
					detail, command_uuid, profile_name, checksum
				)
				VALUES %s
				ON DUPLICATE KEY UPDATE
					status = VALUES(status),
					operation_type = VALUES(operation_type),
					detail = VALUES(detail),
					profile_name = VALUES(profile_name),
					checksum = VALUES(checksum),
					command_uuid = VALUES(command_uuid)`,
				strings.TrimSuffix(profileSB.String(), ","),
			)
			if _, err := tx.ExecContext(ctx, profileStmt, profileArgs...); err != nil {
				return ctxerr.Wrap(ctx, err, "batch upserting host_mdm_windows_profiles")
			}

			return nil
		})
	}

	resetBatch := func() {
		batchCount = 0
		queueHostUUIDs = queueHostUUIDs[:0]
		profileArgs = profileArgs[:0]
		profileSB.Reset()
	}

	for _, hostUUID := range hostUUIDs {
		// This may seem odd running the batch up front but it helps ensure we don't run oversized batches if for instance a caller
		// makes an error leading to the warning below about mismatch host profile/command entries
		if batchCount >= batchSize {
			if err := executeBatch(); err != nil {
				return err
			}
			resetBatch()
		}

		// Host profile entry.
		p := payloadByHostUUID[hostUUID]

		if p == nil {
			ds.logger.WarnContext(ctx, "skipping host with no corresponding profile payload", "host_uuid", hostUUID, "command_uuid", cmd.CommandUUID)
			continue
		}

		batchCount++
		queueHostUUIDs = append(queueHostUUIDs, hostUUID)
		profileSB.WriteString("(?, ?, ?, ?, ?, ?, ?, ?),")
		profileArgs = append(profileArgs, p.ProfileUUID, p.HostUUID, p.Status, p.OperationType, truncateMDMWindowsProfileDetail(p.Detail), p.CommandUUID, p.ProfileName, p.Checksum)

	}

	if batchCount > 0 {
		if err := executeBatch(); err != nil {
			return err
		}
	}

	return nil
}

func (ds *Datastore) MDMWindowsInsertCommandForHosts(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand) error {
	if len(hostUUIDs) == 0 {
		return nil
	}

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return ds.mdmWindowsInsertCommandForHostUUIDsDB(ctx, tx, hostUUIDs, cmd)
	})
}

// MDMWindowsInsertCommandForHostUUIDs is the fire-and-forget enqueue used by the profile-manager cron to deliver supplemental
// <Delete> commands (e.g. LocURIs removed from an edited profile) to a bounded batch of hosts. The command stands alone and is
// not tracked per host.
func (ds *Datastore) MDMWindowsInsertCommandForHostUUIDs(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand) error {
	if len(hostUUIDs) == 0 {
		return nil
	}
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return ds.mdmWindowsInsertCommandForHostUUIDsDB(ctx, tx, hostUUIDs, cmd)
	})
}

// MDMWindowsInsertCommandsForEnrollment atomically inserts a batch of Windows MDM commands for one enrollment: either every row is
// committed or none, so a partial write followed by a fresh-UUID retry can't leave orphan rows in the queue. A missing enrollment
// fails the queue insert's foreign key and rolls back the batch.
func (ds *Datastore) MDMWindowsInsertCommandsForEnrollment(ctx context.Context, enrollmentID uint, cmds []*fleet.MDMWindowsCommand) error {
	if len(cmds) == 0 {
		return nil
	}
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		for _, cmd := range cmds {
			if err := ds.mdmWindowsInsertCommandForEnrollmentIDsDB(ctx, tx, []uint{enrollmentID}, cmd); err != nil {
				return err
			}
		}
		return nil
	})
}

// mdmWindowsInsertCommandForHostUUIDsDB queues the command for each host's latest enrollment. Never resolve a host by mdm_device_id: the
// enrolling client chooses it, so it can equal another host's UUID.
func (ds *Datastore) mdmWindowsInsertCommandForHostUUIDsDB(ctx context.Context, tx sqlx.ExtContext, hostUUIDs []string, cmd *fleet.MDMWindowsCommand) error {
	enrollmentIDs, err := ds.getEnrollmentIDsByHostUUIDDB(ctx, tx, hostUUIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "fetching enrollment IDs by host UUID")
	}
	return ds.mdmWindowsInsertCommandForEnrollmentIDsDB(ctx, tx, enrollmentIDs, cmd)
}

// mdmWindowsInsertCommandForEnrollmentIDsDB inserts the command and queues it
// for the given enrollment IDs.
func (ds *Datastore) mdmWindowsInsertCommandForEnrollmentIDsDB(ctx context.Context, tx sqlx.ExtContext, enrollmentIDs []uint, cmd *fleet.MDMWindowsCommand) error {
	// Create the command entry.
	stmt := `INSERT INTO windows_mdm_commands (command_uuid, raw_command, target_loc_uri) VALUES (?, ?, ?)`
	if _, err := tx.ExecContext(ctx, stmt, cmd.CommandUUID, cmd.RawCommand, cmd.TargetLocURI); err != nil {
		if IsDuplicate(err) {
			return ctxerr.Wrap(ctx, alreadyExists("MDMWindowsCommand", cmd.CommandUUID))
		}
		return ctxerr.Wrap(ctx, err, "inserting MDMWindowsCommand")
	}

	if len(enrollmentIDs) == 0 {
		return nil
	}

	// Batch insert into command queue.
	if err := common_mysql.BatchProcessSimple(enrollmentIDs, windowsMDMCommandQueueBatchSize, func(batch []uint) error {
		valuesPart := strings.Repeat("(?, ?),", len(batch))
		valuesPart = strings.TrimSuffix(valuesPart, ",")

		args := make([]any, 0, len(batch)*2)
		for _, eid := range batch {
			args = append(args, eid, cmd.CommandUUID)
		}

		batchStmt := `INSERT INTO windows_mdm_command_queue (enrollment_id, command_uuid) VALUES ` + valuesPart
		if _, err := tx.ExecContext(ctx, batchStmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "batch inserting MDMWindowsCommandQueue")
		}
		return nil
	}); err != nil {
		return err
	}

	if cmd.TargetLocURI == syncml.DMClientPollIntervalLocURI {
		return nil
	}
	return ds.markMDMWindowsHasPendingCommandsByEnrollmentIDs(ctx, tx, enrollmentIDs)
}

// getEnrollmentIDsByHostUUIDDB fetches enrollment IDs for a list of host UUIDs
// using an indexed batch query. Returns the most recent enrollment per host.
func (ds *Datastore) getEnrollmentIDsByHostUUIDDB(ctx context.Context, tx sqlx.ExtContext, hostUUIDs []string) ([]uint, error) {
	hostUUIDs = withoutEmptyWindowsMDMIdentifiers(hostUUIDs)
	var allIDs []uint
	err := common_mysql.BatchProcessSimple(hostUUIDs, windowsMDMCommandQueueBatchSize, func(batch []string) error {
		stmt, args, err := sqlx.In(
			`SELECT MAX(id) FROM mdm_windows_enrollments WHERE host_uuid IN (?) GROUP BY host_uuid`,
			batch,
		)
		if err != nil {
			return err
		}
		var ids []uint
		if err := sqlx.SelectContext(ctx, tx, &ids, stmt, args...); err != nil {
			return err
		}
		allIDs = append(allIDs, ids...)
		return nil
	})
	return allIDs, err
}

// withoutEmptyWindowsMDMIdentifiers drops blank host UUIDs and device IDs: an unlinked enrollment has an empty host_uuid, so a blank
// identifier would resolve to another device's enrollment.
func withoutEmptyWindowsMDMIdentifiers(ids []string) []string {
	if !slices.ContainsFunc(ids, isBlankHostUUID) {
		return ids
	}
	return slices.DeleteFunc(slices.Clone(ids), isBlankHostUUID)
}

// MDMWindowsGetPendingCommands retrieves all commands awaiting execution for the given enrollment.
func (ds *Datastore) MDMWindowsGetPendingCommands(ctx context.Context, enrollmentID uint) ([]*fleet.MDMWindowsCommand, error) {
	// Fast path: probe the queue. An MDM management session runs this query on every check-in, and the overwhelming majority of
	// devices have nothing queued, so short-circuit before paying for the fetch JOIN. SELECT EXISTS always returns a row, so the idle
	// path does not go through a sql.ErrNoRows branch. This is an index probe on (enrollment_id, acked_at).
	const probe = `SELECT EXISTS(
		SELECT 1 FROM windows_mdm_command_queue wmcq
		WHERE wmcq.enrollment_id = ? AND wmcq.acked_at IS NULL
	)`
	var hasPending bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &hasPending, probe, enrollmentID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "probe pending Windows MDM commands")
	}
	if !hasPending {
		return nil, nil
	}

	// created_at first, then id: created_at is second-resolution, so id breaks same-second ties, while rows that
	// predate the id column were backfilled in primary-key order and must keep their chronological order.
	const query = `
SELECT
	wmc.command_uuid,
	wmc.raw_command,
	wmc.target_loc_uri,
	wmc.created_at,
	wmc.updated_at
FROM
	windows_mdm_command_queue wmcq
INNER JOIN
	windows_mdm_commands wmc
ON
	wmc.command_uuid = wmcq.command_uuid
WHERE
	wmcq.enrollment_id = ? AND
	wmcq.acked_at IS NULL
ORDER BY
	wmc.created_at ASC, wmc.id ASC
`

	var commands []*fleet.MDMWindowsCommand
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &commands, query, enrollmentID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get pending Windows MDM commands by enrollment id")
	}

	return commands, nil
}

// MDMWindowsGetESPReleaseAckStatus summarizes the delivery state of ESP release commands targeting the given LocURI for
// the enrollment. Attempts are matched on BOTH the target LocURI and the command_uuid prefix Fleet stamps on its own
// release attempts, so an admin-enqueued raw command that happens to target the same LocURI can neither trigger the
// resend phase nor complete the ESP.
func (ds *Datastore) MDMWindowsGetESPReleaseAckStatus(ctx context.Context, enrollmentID uint, targetLocURI, cmdUUIDPrefix string) (*fleet.MDMWindowsESPReleaseAckStatus, error) {
	const query = `
SELECT
	COUNT(*) > 0 AS attempted,
	COALESCE(MAX(r.status_code = '200'), FALSE) AS acked200,
	COALESCE(MAX(wmcq.acked_at IS NULL), FALSE) AS has_unacked,
	COALESCE(SUBSTRING_INDEX(GROUP_CONCAT(r.status_code ORDER BY wmcq.acked_at DESC), ',', 1), '') AS latest_status
FROM
	windows_mdm_command_queue wmcq
INNER JOIN
	windows_mdm_commands wmc ON wmc.command_uuid = wmcq.command_uuid
LEFT JOIN
	windows_mdm_command_results r ON r.enrollment_id = wmcq.enrollment_id AND r.command_uuid = wmcq.command_uuid
WHERE
	wmcq.enrollment_id = ? AND wmc.target_loc_uri = ? AND wmc.command_uuid LIKE CONCAT(?, '%')
`
	var row struct {
		Attempted    bool   `db:"attempted"`
		Acked200     bool   `db:"acked200"`
		HasUnacked   bool   `db:"has_unacked"`
		LatestStatus string `db:"latest_status"`
	}
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &row, query, enrollmentID, targetLocURI, cmdUUIDPrefix); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get Windows ESP release ack status")
	}
	return &fleet.MDMWindowsESPReleaseAckStatus{
		Attempted:    row.Attempted,
		Acked200:     row.Acked200,
		HasUnacked:   row.HasUnacked,
		LatestStatus: row.LatestStatus,
	}, nil
}

// compressWindowsMDMResponse gzip-compresses a full SyncML response envelope
func compressWindowsMDMResponse(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// decompressWindowsMDMResponse reverses compressWindowsMDMResponse.
func decompressWindowsMDMResponse(stored []byte) ([]byte, error) {
	if len(stored) == 0 {
		return stored, nil
	}
	gr, err := gzip.NewReader(bytes.NewReader(stored))
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	return io.ReadAll(gr)
}

func (ds *Datastore) MDMWindowsSaveResponse(ctx context.Context, enrolledDevice *fleet.MDMWindowsEnrolledDevice, enrichedSyncML fleet.EnrichedSyncML, commandIDsBeingResent []string) (*fleet.MDMWindowsSaveResponseResult, error) {
	if len(enrichedSyncML.Raw) == 0 {
		return nil, ctxerr.New(ctx, "empty raw response")
	}
	if enrolledDevice == nil {
		return nil, ctxerr.New(ctx, "enrolled device is nil")
	}

	var result *fleet.MDMWindowsSaveResponseResult
	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		result = nil

		// store the full response, gzip-compressed to shrink the row and reduce redo-log/commit-quorum pressure on this hot path
		compressedResp, err := compressWindowsMDMResponse(enrichedSyncML.Raw)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "compressing full response")
		}
		const saveFullRespStmt = `INSERT INTO windows_mdm_responses (enrollment_id, raw_response_gz) VALUES (?, ?)`
		sqlResult, err := tx.ExecContext(ctx, saveFullRespStmt, enrolledDevice.ID, compressedResp)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "saving full response")
		}
		responseID, _ := sqlResult.LastInsertId()

		// find commands we sent that match the UUID responses we've got
		findCommandsStmt := `SELECT command_uuid, raw_command, target_loc_uri FROM windows_mdm_commands WHERE command_uuid IN (?)`
		stmt, params, err := sqlx.In(findCommandsStmt, enrichedSyncML.CmdRefUUIDs)
		if len(commandIDsBeingResent) > 0 {
			// If we're resending any commands, avoid selecting them here
			placeholders := make([]string, len(commandIDsBeingResent))
			for i, id := range commandIDsBeingResent {
				placeholders[i] = "?"
				params = append(params, id)
			}
			stmt += fmt.Sprintf(" AND command_uuid NOT IN (%s)", strings.Join(placeholders, ","))

		}
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building IN to search matching commands")
		}
		var matchingCmds []fleet.MDMWindowsCommand
		err = sqlx.SelectContext(ctx, tx, &matchingCmds, stmt, params...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "selecting matching commands")
		}

		if len(matchingCmds) == 0 {
			// Suppress the warning when the only CmdRefs in the message are Fleet-internal commands that are
			// intentionally absent from windows_mdm_commands (e.g. the DevDetail/SMBIOSSerialNumber Get used for
			// unlinked-enrollment linkage). Without this filter, an unlinked Windows enrollment with no other pending
			// commands warns on every session until linkage completes.
			externalCmdRefs := make([]string, 0, len(enrichedSyncML.CmdRefUUIDs))
			for _, u := range enrichedSyncML.CmdRefUUIDs {
				if !fleet.IsFleetInternalCmdID(u) {
					externalCmdRefs = append(externalCmdRefs, u)
				}
			}
			if len(commandIDsBeingResent) == 0 && len(externalCmdRefs) > 0 {
				// Only log if not resending commands as we then can expect no matching commands
				ds.logger.WarnContext(ctx, "unmatched Windows MDM commands", "uuids", strings.Join(externalCmdRefs, ","), "mdm_device_id",
					enrolledDevice.MDMDeviceID)
			}
			return nil
		}

		// for all the matching UUIDs, try to find any <Status> or
		// <Result> entries to track them as responses.
		var (
			args                     []any
			sb                       strings.Builder
			potentialProfilePayloads []*fleet.MDMWindowsProfilePayload
			scepStatusProbes         []fleet.MDMWindowsCommand

			wipeCmdUUID   string
			wipeCmdStatus string
			wipeCmdReset  bool
		)

		// Look up operation types for matching commands so we can pass isRemoveOperation to BuildMDMWindowsProfilePayloadFromMDMResponse.
		cmdOperationTypes := make(map[string]fleet.MDMOperationType)
		matchingCmdUUIDs := make([]string, 0, len(matchingCmds))
		for _, cmd := range matchingCmds {
			matchingCmdUUIDs = append(matchingCmdUUIDs, cmd.CommandUUID)
		}
		const getOpTypesStmt = `SELECT command_uuid, operation_type FROM host_mdm_windows_profiles WHERE host_uuid = ? AND command_uuid IN (?)`
		opStmt, opArgs, opErr := sqlx.In(getOpTypesStmt, enrolledDevice.HostUUID, matchingCmdUUIDs)
		if opErr != nil {
			return ctxerr.Wrap(ctx, opErr, "building IN for operation types")
		}
		var opResults []struct {
			CommandUUID   string                 `db:"command_uuid"`
			OperationType fleet.MDMOperationType `db:"operation_type"`
		}
		if err := sqlx.SelectContext(ctx, tx, &opResults, opStmt, opArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "selecting operation types for matching commands")
		}
		for _, r := range opResults {
			cmdOperationTypes[r.CommandUUID] = r.OperationType
		}

		for _, cmd := range matchingCmds {
			isSCEPStatusProbe := fleet.IsWindowsSCEPStatusProbeCmdUUID(cmd.CommandUUID)
			statusCode := ""
			if status, ok := enrichedSyncML.CmdRefUUIDToStatus[cmd.CommandUUID]; ok && status.Data != nil {
				statusCode = *status.Data
				// A SCEP status probe isn't a profile command; its answer is applied below.
				if status.Cmd != nil && !isSCEPStatusProbe {
					// Use the command as stored, custom variables unexpanded: the payload's detail quotes it.
					pp, err := fleet.BuildMDMWindowsProfilePayloadFromMDMResponse(cmd, enrichedSyncML.CmdRefUUIDToStatus,
						enrolledDevice.HostUUID, cmdOperationTypes[cmd.CommandUUID] == fleet.MDMOperationTypeRemove)
					if err != nil {
						return ctxerr.Wrap(ctx, err, "building profile payload from MDM response")
					}
					potentialProfilePayloads = append(potentialProfilePayloads, pp)
				}
			}

			rawResult := []byte{}
			if result, ok := enrichedSyncML.CmdRefUUIDToResults[cmd.CommandUUID]; ok && result.Data != nil {
				var err error
				rawResult, err = xml.Marshal(result)
				if err != nil {
					ds.logger.ErrorContext(ctx, "marshaling command result", "err", err, "cmd_uuid", cmd.CommandUUID)
				}
			}
			args = append(args, enrolledDevice.ID, cmd.CommandUUID, rawResult, responseID, statusCode)
			sb.WriteString("(?, ?, ?, ?, ?),")

			// if the command is a Wipe, keep track of it so we can update host_mdm_actions accordingly.
			if fleet.LocURITargetsReservedNode(cmd.TargetLocURI, syncml.FleetRemoteWipeTargetLocURI) {
				wipeCmdUUID = cmd.CommandUUID
				wipeCmdStatus = statusCode
				wipeCmdReset = cmd.TargetLocURI ==
					fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipePersistProvisionedData)
			}

			if isSCEPStatusProbe {
				scepStatusProbes = append(scepStatusProbes, cmd)
			}
		}

		scepVerifying, err := updateMDMWindowsHostProfileStatusFromResponseDB(ctx, tx, potentialProfilePayloads,
			microsoft_mdm.WindowsUserContextStateFromDevice(enrolledDevice),
			enrolledDevice != nil && microsoft_mdm.IsValidUPN(enrolledDevice.MDMEnrollUserID))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "updating host profile status")
		}

		// A proxied SCEP install the host just ACKed waits in "verifying" until the device reports the certificate, so ask
		// it. The SCEP CSP enrolls after it ACKs, so the service holds the probe back for fleet.WindowsSCEPStatusProbeDelay.
		if len(scepVerifying) > 0 {
			// The host profile row doesn't record the SCEP node's scope; the install command we just matched does, and it is already in memory.
			installRawCmds := make(map[string][]byte, len(matchingCmds))
			for _, cmd := range matchingCmds {
				installRawCmds[cmd.CommandUUID] = cmd.RawCommand
			}
			for _, install := range scepVerifying {
				probe := windowsSCEPStatusProbeCommand(install.CommandUUID, install.ProfileUUID,
					isUserScopedWindowsSCEPInstall(installRawCmds[install.CommandUUID]), 1)
				if err := ds.enqueueWindowsSCEPStatusProbeDB(ctx, tx, enrolledDevice.ID, probe); err != nil {
					return err
				}
			}
		}

		var scepProbeChangedProfile bool
		for _, probe := range scepStatusProbes {
			installCmdUUID, _, ok := parseWindowsSCEPStatusProbeCmdUUID(probe.CommandUUID)
			if !ok {
				continue
			}
			var results *fleet.SyncMLCmd
			if r, ok := enrichedSyncML.CmdRefUUIDToResults[probe.CommandUUID]; ok {
				results = &r
			}
			changed, waiting, err := applyWindowsSCEPStatusProbeResultDB(ctx, tx, enrolledDevice.HostUUID, installCmdUUID, results)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "applying windows scep status probe result")
			}
			scepProbeChangedProfile = scepProbeChangedProfile || changed
			if waiting {
				if next := nextWindowsSCEPStatusProbeCommand(probe); next != nil {
					if err := ds.enqueueWindowsSCEPStatusProbeDB(ctx, tx, enrolledDevice.ID, next); err != nil {
						return err
					}
				}
			}
		}
		if scepProbeChangedProfile {
			if err := updateWindowsProfilesStatusRollupDB(ctx, tx, []string{enrolledDevice.HostUUID}, true); err != nil {
				return ctxerr.Wrap(ctx, err, "updating windows profiles status rollup after scep status probe")
			}
		}

		// store the command results. updated_at is set explicitly because an
		// identical re-ack changes no column and MySQL would leave it alone; the
		// retention sweep reads it as the last time the device spoke about the
		// command.
		const insertResultsStmt = `
INSERT INTO windows_mdm_command_results
    (enrollment_id, command_uuid, raw_result, response_id, status_code)
VALUES %s
ON DUPLICATE KEY UPDATE
    raw_result = COALESCE(VALUES(raw_result), raw_result),
    status_code = COALESCE(VALUES(status_code), status_code),
    updated_at = CURRENT_TIMESTAMP
`
		// Only a reset's first result can track it again after a wipe replaced it; a repeated status changes nothing.
		var resetFirstResult bool
		if wipeCmdUUID != "" && wipeCmdReset {
			if err := sqlx.GetContext(ctx, tx, &resetFirstResult, `
				SELECT NOT EXISTS (SELECT 1 FROM windows_mdm_command_results WHERE enrollment_id = ? AND command_uuid = ?)`,
				enrolledDevice.ID, wipeCmdUUID); err != nil {
				return ctxerr.Wrap(ctx, err, "check for an earlier reset result")
			}
		}

		stmt = fmt.Sprintf(insertResultsStmt, strings.TrimSuffix(sb.String(), ","))
		if _, err = tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting command results")
		}

		// if we received a Wipe command result, update the host's status
		if wipeCmdUUID != "" {
			wipeSucceeded := strings.HasPrefix(wipeCmdStatus, "2")
			rowsAffected, err := updateHostLockWipeStatusFromResultAndHostUUID(
				ctx, tx, enrolledDevice.HostUUID,
				"wipe_ref", wipeCmdUUID, wipeSucceeded, false,
			)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "updating wipe command result in host_mdm_actions")
			}
			if rowsAffected == 0 && wipeCmdReset && wipeSucceeded && resetFirstResult && enrolledDevice.HostUUID != "" {
				rowsAffected, err = retrackReplacedWindowsResetDB(ctx, tx, enrolledDevice.HostUUID, wipeCmdUUID)
				if err != nil {
					return err
				}
			}

			if wipeCmdStatus != "" && rowsAffected > 0 {
				if wipeSucceeded {
					result = &fleet.MDMWindowsSaveResponseResult{
						WipeSucceeded: &fleet.MDMWindowsWipeResult{
							HostUUID: enrolledDevice.HostUUID,
							Reset:    wipeCmdReset,
						},
					}
				} else {
					result = &fleet.MDMWindowsSaveResponseResult{
						WipeFailed: &fleet.MDMWindowsWipeResult{
							HostUUID: enrolledDevice.HostUUID,
							Reset:    wipeCmdReset,
						},
					}
				}
			}
		}

		// Soft-dequeue the commands we just recorded results for: stamp acked_at on exactly those queue rows, in the
		// same transaction as the results insert so "has a result row" and "acked_at set" can never disagree. The only
		// other path that inserts windows_mdm_command_results, MDMWindowsFailUndeliverableCommand, does the same; any new
		// one must too, or the rows will look pending forever under the acked_at IS NULL predicates. The periodic GC
		// range-deletes stamped rows after an hour. COALESCE preserves the first ack time on duplicate acks so the GC age
		// floor is measured from the original acknowledgment.
		//
		// The has_pending_commands recompute deliberately does NOT happen here: it runs at most once per OMA-DM session (in
		// getManagementResponse, when the reply-building pending-commands fetch finds no non-poll commands remaining and the flag was
		// loaded as 1 at session start), not once per message.
		markStmt, markArgs, err := sqlx.In(
			`UPDATE windows_mdm_command_queue SET acked_at = COALESCE(acked_at, NOW(6)) WHERE enrollment_id = ? AND command_uuid IN (?)`,
			enrolledDevice.ID, matchingCmdUUIDs,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build acked_at stamp for queue rows")
		}
		if _, err := tx.ExecContext(ctx, markStmt, markArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "stamp acked_at on queue rows")
		}

		return nil
	}); err != nil {
		return nil, err
	}
	return result, nil
}

// MDMWindowsFailUndeliverableCommand records a failed result, with reason as its response, for a pending command Fleet can't
// deliver to the enrollment, so it leaves the queue instead of staying pending. A profile behind the command is failed or
// retried as if the device had rejected it. It does nothing if the command is no longer pending.
func (ds *Datastore) MDMWindowsFailUndeliverableCommand(ctx context.Context, enrolledDevice *fleet.MDMWindowsEnrolledDevice, commandUUID, reason string) error {
	if enrolledDevice == nil {
		return ctxerr.New(ctx, "enrolled device is nil")
	}
	rawResponse, err := fabricateWindowsFailureResponse(commandUUID, reason)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building undeliverable command response")
	}
	compressedResp, err := compressWindowsMDMResponse(rawResponse)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "compressing undeliverable command response")
	}

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Stamped first so that a concurrent session that already recorded the command leaves nothing to record.
		res, err := tx.ExecContext(ctx,
			`UPDATE windows_mdm_command_queue SET acked_at = NOW(6) WHERE enrollment_id = ? AND command_uuid = ? AND acked_at IS NULL`,
			enrolledDevice.ID, commandUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "stamp acked_at on undeliverable command")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}

		res, err = tx.ExecContext(ctx, `INSERT INTO windows_mdm_responses (enrollment_id, raw_response_gz) VALUES (?, ?)`,
			enrolledDevice.ID, compressedResp)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "saving undeliverable command response")
		}
		responseID, _ := res.LastInsertId()
		const insertResultStmt = `
INSERT INTO windows_mdm_command_results
    (enrollment_id, command_uuid, raw_result, response_id, status_code)
VALUES (?, ?, '', ?, ?)
ON DUPLICATE KEY UPDATE
    raw_result = VALUES(raw_result),
    response_id = VALUES(response_id),
    status_code = VALUES(status_code),
    updated_at = CURRENT_TIMESTAMP
`
		if _, err := tx.ExecContext(ctx, insertResultStmt, enrolledDevice.ID, commandUUID, responseID, syncml.CmdStatusBadRequest); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting undeliverable command result")
		}

		// Profiles are tracked per host, so an enrollment not linked to one yet has none.
		if enrolledDevice.HostUUID == "" {
			return nil
		}
		failed := fleet.MDMDeliveryFailed
		payload := &fleet.MDMWindowsProfilePayload{HostUUID: enrolledDevice.HostUUID, CommandUUID: commandUUID, Status: &failed, Detail: reason}
		if _, err := updateMDMWindowsHostProfileStatusFromResponseDB(ctx, tx, []*fleet.MDMWindowsProfilePayload{payload},
			microsoft_mdm.WindowsUserContextStateFromDevice(enrolledDevice), microsoft_mdm.IsValidUPN(enrolledDevice.MDMEnrollUserID)); err != nil {
			return ctxerr.Wrap(ctx, err, "updating host profile status for undeliverable command")
		}
		return nil
	})
}

// xmlTextEscaper escapes only what element content requires. xml.EscapeText also escapes quotes, which shows up as "can&#39;t"
// where the raw response is displayed.
var xmlTextEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// fabricateWindowsFailureResponse builds the response Fleet records in the device's place for a command it couldn't deliver: a
// failed <Status> carrying the reason, in a SyncML envelope like a device's response.
func fabricateWindowsFailureResponse(commandUUID, reason string) ([]byte, error) {
	msg := fleet.SyncML{
		Xmlns:   syncml.SyncCmdNamespace,
		SyncHdr: fleet.SyncHdr{VerDTD: syncml.SyncMLSupportedVersion, VerProto: syncml.SyncMLVerProto},
	}
	msg.AppendCommand(fleet.MDMRaw, fleet.SyncMLCmd{
		XMLName: xml.Name{Local: fleet.CmdStatus},
		CmdID:   fleet.CmdID{Value: "1"},
		CmdRef:  &commandUUID,
		Data:    new(syncml.CmdStatusBadRequest),
		// RawXmlData is inner XML, so the reason is escaped here.
		Items: []fleet.CmdItem{{Data: &fleet.RawXmlData{Content: xmlTextEscaper.Replace(reason)}}},
	})
	return xml.Marshal(msg)
}

// renewalIDManagedCertProfileUUIDsDB returns, among the given profile UUIDs, those that have a managed-certificate row
// for the host whose CA type carries a renewal-ID marker (custom SCEP proxy, NDES, Smallstep, or conditional access).
func renewalIDManagedCertProfileUUIDsDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string, profileUUIDs []string) (map[string]struct{}, error) {
	if len(profileUUIDs) == 0 {
		return nil, nil
	}
	caTypes := fleet.ListCATypesWithRenewalIDSupport()
	caTypeStrs := make([]string, 0, len(caTypes))
	for _, t := range caTypes {
		caTypeStrs = append(caTypeStrs, string(t))
	}
	stmt, args, err := sqlx.In(`
		SELECT profile_uuid
		FROM host_mdm_managed_certificates
		WHERE host_uuid = ? AND profile_uuid IN (?) AND type IN (?)`,
		hostUUID, profileUUIDs, caTypeStrs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building managed cert profile query")
	}
	var uuids []string
	if err := sqlx.SelectContext(ctx, tx, &uuids, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting renewal-ID managed cert profile uuids")
	}
	result := make(map[string]struct{}, len(uuids))
	for _, u := range uuids {
		result[u] = struct{}{}
	}
	return result, nil
}

// updateMDMWindowsHostProfileStatusFromResponseDB takes a slice of potential
// profile payloads and updates the corresponding `status` and `detail` columns
// in `host_mdm_windows_profiles`. It returns the proxied SCEP installs it moved to
// "verifying", which wait for a certificate status probe.
// TODO(roberto): much of this logic should be living in the service layer,
// would be nice to get the time to properly plan and implement.
func updateMDMWindowsHostProfileStatusFromResponseDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	payloads []*fleet.MDMWindowsProfilePayload,
	userContextState fleet.WindowsUserContextState,
	// userBoundEnrollment selects the hold detail wording: user-bound (Entra) enrollments wait for their enrolled user,
	// device-bound ones for any user.
	userBoundEnrollment bool,
) ([]windowsSCEPVerifyingInstall, error) {
	if len(payloads) == 0 {
		return nil, nil
	}

	// this statement will act as a batch-update, no new host profiles
	// should be inserted from a device MDM response, so we first check for
	// matching entries and then perform the INSERT ... ON DUPLICATE KEY to
	// update their detail and status.
	const updateHostProfilesStmt = `
		INSERT INTO host_mdm_windows_profiles
			(host_uuid, profile_uuid, detail, status, retries, command_uuid, checksum)
		VALUES %s
		ON DUPLICATE KEY UPDATE
			checksum = VALUES(checksum),
			detail = VALUES(detail),
			status = VALUES(status),
			retries = VALUES(retries)`

	// MySQL will use the `host_uuid` part of the primary key as a first
	// pass, and then filter that subset by `command_uuid`.
	const getMatchingHostProfilesStmt = `
		SELECT host_uuid, profile_uuid, command_uuid, retries, checksum, operation_type, status
		FROM host_mdm_windows_profiles
		WHERE host_uuid = ? AND command_uuid IN (?)`

	// grab command UUIDs to find matching entries using `getMatchingHostProfilesStmt`
	commandUUIDs := make([]string, 0, len(payloads))
	// also grab the payloads keyed by the command uuid, so we can easily
	// grab the corresponding `Detail` and `Status` from the matching
	// command later on.
	uuidsToPayloads := make(map[string]*fleet.MDMWindowsProfilePayload, len(payloads))
	hostUUID := payloads[0].HostUUID
	for _, payload := range payloads {
		if payload.HostUUID != hostUUID {
			return nil, errors.New("all payloads must be for the same host uuid")
		}
		commandUUIDs = append(commandUUIDs, payload.CommandUUID)
		uuidsToPayloads[payload.CommandUUID] = payload
	}

	// find the matching entries for the given host_uuid, command_uuid combinations.
	stmt, args, err := sqlx.In(getMatchingHostProfilesStmt, hostUUID, commandUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building sqlx.In query")
	}
	var matchingHostProfiles []fleet.MDMWindowsProfilePayload
	if err := sqlx.SelectContext(ctx, tx, &matchingHostProfiles, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "running query to get matching profiles")
	}

	// Proxied SCEP profiles must not report "verified" off the device's SyncML ACK alone: a 2xx ACK only means the
	// SCEP <Exec> was accepted by the CSP, not that a certificate was issued (the exchange runs asynchronously after).
	// Downgrade those installs to "verifying" and let UpdateHostCertificates flip them to "verified" once the matching
	// certificate is observed on the host. Detect them by an existing renewal-ID-backed managed-certificate row (custom
	// SCEP proxy, NDES, or Smallstep).
	var verifiedInstallProfileUUIDs []string
	for _, hp := range matchingHostProfiles {
		payload := uuidsToPayloads[hp.CommandUUID]
		if payload == nil {
			continue
		}
		if hp.OperationType == fleet.MDMOperationTypeInstall && payload.Status != nil && *payload.Status == fleet.MDMDeliveryVerified {
			verifiedInstallProfileUUIDs = append(verifiedInstallProfileUUIDs, hp.ProfileUUID)
		}
	}
	var scepVerifying []windowsSCEPVerifyingInstall
	scepProxyProfileUUIDs, err := renewalIDManagedCertProfileUUIDsDB(ctx, tx, hostUUID, verifiedInstallProfileUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "checking for proxied SCEP managed certificate profiles")
	}

	// Partition matching entries into upsert and delete buckets.
	var sb strings.Builder
	args = args[:0]
	var deleteCommandUUIDs []string
	for _, hp := range matchingHostProfiles {
		payload := uuidsToPayloads[hp.CommandUUID]
		if payload == nil {
			continue
		}
		if hp.OperationType == fleet.MDMOperationTypeInstall && payload.Status != nil && *payload.Status == fleet.MDMDeliveryVerified {
			if _, ok := scepProxyProfileUUIDs[hp.ProfileUUID]; ok {
				// Only the first ACK of a delivery moves it out of pending. A late or repeated one arrives after Fleet already
				// resolved the delivery (verified, failed, or reset for a retry) and must leave the row as it is.
				if hp.Status == nil || *hp.Status != fleet.MDMDeliveryPending {
					continue
				}
				verifying := fleet.MDMDeliveryVerifying
				payload.Status = &verifying
				scepVerifying = append(scepVerifying, windowsSCEPVerifyingInstall{ProfileUUID: hp.ProfileUUID, CommandUUID: hp.CommandUUID})
			}
		}
		// The device rejected a user-channel write while it has no MDM user context yet. That is not a failure of the profile, it is
		// Fleet having acted too early. A NULL status returns the row to the reconciler, which holds it behind the same user-context gate
		// instead of re-sending it. This is checked ahead of the failure handling below because it has to cover removals too, and a
		// rejected removal does not look like a failure. Reaching here at all means the gate deliberately sent the command, so the
		// rejection is the narrow race where the user signed out, or fleetd moved the enrollment to SYSTEM, in between.
		if payload.UserChannelRejected && userContextState.HoldsUserScope() {
			payload.Status = nil
			payload.Detail = fleet.WindowsUserScopeHoldDetailFor(hp.OperationType, userContextState, userBoundEnrollment)
		}

		if payload.Status != nil && *payload.Status == fleet.MDMDeliveryFailed {
			// Don't retry remove operations; removal is best-effort. Only retry install operations up to the max retry count.
			switch {
			case hp.OperationType == fleet.MDMOperationTypeRemove:
				// best-effort, no retry

			case hp.Retries < mdm.MaxWindowsProfileRetries:
				// if we haven't hit the max retries, we set
				// the host profile status to nil (which causes
				// an install profile command to be enqueued
				// the next time the profile manager cron runs)
				// and increment the retry count
				payload.Status = nil
				hp.Retries++
				// A NULL status reads as "pending" everywhere it surfaces, so the attempt that just failed must not
				// leave its error behind in the Details column while Fleet is still retrying.
				payload.Detail = ""
			}
		}

		// Delete bucket: remove operations that resolved to a terminal state.
		// Removes are best-effort; both verified and failed are terminal since
		// failed removes are non-retryable and should not surface as host-level
		// failures in profile summaries.
		if hp.OperationType == fleet.MDMOperationTypeRemove && payload.Status != nil &&
			(*payload.Status == fleet.MDMDeliveryVerified || *payload.Status == fleet.MDMDeliveryFailed) {
			deleteCommandUUIDs = append(deleteCommandUUIDs, hp.CommandUUID)
			continue
		}

		args = append(args, hp.HostUUID, hp.ProfileUUID, truncateMDMWindowsProfileDetail(payload.Detail), payload.Status, hp.Retries, hp.Checksum)
		sb.WriteString("(?, ?, ?, ?, ?, command_uuid, ?),")
	}

	// Execute batched UPSERT for the upsert bucket.
	values := strings.TrimSuffix(sb.String(), ",")
	if len(values) > 0 {
		stmt = fmt.Sprintf(updateHostProfilesStmt, values)
		if _, err = tx.ExecContext(ctx, stmt, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "updating host profiles")
		}
	}

	// Execute batched DELETE for terminal remove operations.
	if len(deleteCommandUUIDs) > 0 {
		deleteStmt, deleteArgs, err := sqlx.In(`
			DELETE FROM host_mdm_windows_profiles
			WHERE host_uuid = ? AND command_uuid IN (?)`,
			hostUUID, deleteCommandUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "building IN for remove cleanup")
		}
		if _, err = tx.ExecContext(ctx, deleteStmt, deleteArgs...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "cleaning up completed remove profiles")
		}
	}

	// Only the terminal remove cleanup above deletes profile rows; when it did not run, no rollup row
	// can have been orphaned and the orphan-delete is safely skipped (the common case for check-ins).
	if err := updateWindowsProfilesStatusRollupDB(ctx, tx, []string{hostUUID}, len(deleteCommandUUIDs) == 0); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "updating windows profiles status rollup from response")
	}

	return scepVerifying, nil
}

// SetMDMWindowsHostProfileFailedOrRetry records a failure Fleet observed itself rather than one the host reported, which
// today means only an error Fleet's SCEP proxy saw from the upstream CA. While the profile has retries left it is put
// back in the pending state so the profile manager redelivers it on its next tick. With onlyIfVerifying, only a
// delivery the host acknowledged and is still verifying is charged.
func (ds *Datastore) SetMDMWindowsHostProfileFailedOrRetry(ctx context.Context, hostUUID string, profileUUID string, detail string,
	onlyIfVerifying bool,
) (changed bool, retried bool, err error) {
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		c, r, err := failOrRetryWindowsHostProfileDB(ctx, tx, hostUUID, profileUUID, "", onlyIfVerifying, detail)
		if err != nil {
			return err
		}
		changed, retried = c, r
		if !changed {
			return nil
		}
		// This path only updates a profile row, so no rollup row can be orphaned.
		if err := updateWindowsProfilesStatusRollupDB(ctx, tx, []string{hostUUID}, true); err != nil {
			return ctxerr.Wrap(ctx, err, "updating windows profiles status rollup after profile failure")
		}
		return nil
	})
	if err != nil {
		return false, false, err
	}
	return changed, retried, nil
}

// failOrRetryWindowsHostProfileDB puts a failed install back in the pending state while it has retries left and marks
// it failed otherwise. When verifyingCmdUUID is set, the row is only touched while it is still "verifying" for that
// install command, so a failure reported about an earlier delivery can't charge a newer one. onlyIfVerifying requires
// "verifying" without naming the command. The caller refreshes the rollup when changed is true.
func failOrRetryWindowsHostProfileDB(ctx context.Context, tx sqlx.ExtContext, hostUUID, profileUUID, verifyingCmdUUID string,
	onlyIfVerifying bool, detail string,
) (changed bool, retried bool, err error) {
	// Only touch an existing install row (a removed profile is not resurrected). Never overwrite a row that already
	// reached "verified" (the certificate was observed, so a late/stale upstream error must not regress it).
	loadStmt := `
		SELECT status, retries, COALESCE(detail, '') AS detail
		FROM host_mdm_windows_profiles
		WHERE host_uuid = ? AND profile_uuid = ? AND operation_type = ?`
	loadArgs := []any{hostUUID, profileUUID, fleet.MDMOperationTypeInstall}
	if verifyingCmdUUID != "" {
		loadStmt += ` AND command_uuid = ?`
		loadArgs = append(loadArgs, verifyingCmdUUID)
	}
	if verifyingCmdUUID != "" || onlyIfVerifying {
		loadStmt += ` AND status = ?`
		loadArgs = append(loadArgs, fleet.MDMDeliveryVerifying)
	}
	loadStmt += ` FOR UPDATE`

	const retryStmt = `
		UPDATE host_mdm_windows_profiles
		SET status = NULL, detail = '', retries = retries + 1
		WHERE host_uuid = ? AND profile_uuid = ? AND operation_type = ?`

	const failStmt = `
		UPDATE host_mdm_windows_profiles
		SET status = ?, detail = ?
		WHERE host_uuid = ? AND profile_uuid = ? AND operation_type = ?`

	var row struct {
		Status  *fleet.MDMDeliveryStatus `db:"status"`
		Retries uint                     `db:"retries"`
		Detail  string                   `db:"detail"`
	}
	switch err := sqlx.GetContext(ctx, tx, &row, loadStmt, loadArgs...); {
	case errors.Is(err, sql.ErrNoRows):
		return false, false, nil
	case err != nil:
		return false, false, ctxerr.Wrap(ctx, err, "loading windows host profile to record failure")
	}

	switch {
	case row.Status == nil:
		// A delivery is already queued for this profile, so nothing to record.
		return false, false, nil
	case *row.Status == fleet.MDMDeliveryVerified:
		return false, false, nil
	case row.Retries < mdm.MaxWindowsProfileRetries:
		if _, err := tx.ExecContext(ctx, retryStmt, hostUUID, profileUUID, fleet.MDMOperationTypeInstall); err != nil {
			return false, false, ctxerr.Wrap(ctx, err, "retrying windows host profile after failure")
		}
		return true, true, nil
	case *row.Status == fleet.MDMDeliveryFailed && row.Detail == truncateMDMWindowsProfileDetail(detail):
		return false, false, nil
	default:
		if _, err := tx.ExecContext(
			ctx, failStmt,
			fleet.MDMDeliveryFailed, truncateMDMWindowsProfileDetail(detail), hostUUID, profileUUID, fleet.MDMOperationTypeInstall,
		); err != nil {
			return false, false, ctxerr.Wrap(ctx, err, "set windows host profile failed")
		}
		return true, false, nil
	}
}

// ResendWindowsHostCertificateProfile queues a Windows certificate profile for redelivery after Fleet turned a SCEP
// request away: an NDES challenge that aged past its window before the device got to PKIOperation, or a custom SCEP
// challenge Fleet would not accept. The host never had a usable profile to install, so this is not one of the failures
// the retry budget exists to bound, and nothing is charged for it.
//
// A row that already reached a terminal state ("verified" or "failed") is left alone. An admin-initiated Resend is the
// supported way out of a terminal state, and it comes through ResendHostMDMProfile instead.
func (ds *Datastore) ResendWindowsHostCertificateProfile(ctx context.Context, hostUUID string, profUUID string) error {
	const stmt = `
		UPDATE host_mdm_windows_profiles
		SET status = NULL, detail = ''
		WHERE host_uuid = ? AND profile_uuid = ? AND operation_type = ?
			AND (status IS NULL OR status NOT IN (?, ?))`

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		res, err := tx.ExecContext(ctx, stmt, hostUUID, profUUID, fleet.MDMOperationTypeInstall,
			fleet.MDMDeliveryVerified, fleet.MDMDeliveryFailed)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "resending windows host certificate profile")
		}
		if rows, _ := res.RowsAffected(); rows == 0 {
			// Expected, not exceptional: the row is already queued with no detail (the common case, since the CSP
			// re-drives the exchange with the superseded challenge after every redelivery), or it has settled into a
			// terminal state the guard above protects, or the profile was removed.
			ds.logger.DebugContext(ctx, "resend windows certificate profile: no row changed",
				"host_uuid", hostUUID, "profile_uuid", profUUID)
			return nil
		}

		// This path only updates a profile row, so no rollup row can be orphaned.
		if err := updateWindowsProfilesStatusRollupDB(ctx, tx, []string{hostUUID}, true); err != nil {
			return ctxerr.Wrap(ctx, err, "updating windows profiles status rollup after certificate profile resend")
		}
		return nil
	})
}

func (ds *Datastore) GetMDMWindowsCommandResults(ctx context.Context, commandUUID string, hostUUID string) ([]*fleet.MDMCommandResult, error) {
	// The enrollments come from the command's results, plus the ones still waiting in its queue (acked_at IS NULL), which report as
	// pending even when other enrollments already replied. Every join after that is on the full (enrollment_id, command_uuid) key.
	const hostFilter = ` JOIN mdm_windows_enrollments mwe_filter ON mwe_filter.id = %s.enrollment_id AND mwe_filter.host_uuid = ?`
	var queueHostFilter, resultsHostFilter string
	var args []any
	if hostUUID != "" {
		queueHostFilter = fmt.Sprintf(hostFilter, "wmcq")
		resultsHostFilter = fmt.Sprintf(hostFilter, "wmcr")
		args = append(args, hostUUID)
	}
	args = append(args, commandUUID)
	if hostUUID != "" {
		args = append(args, hostUUID)
	}
	args = append(args, commandUUID, commandUUID)

	query := fmt.Sprintf(`SELECT
    mwe.host_uuid,
    wmc.command_uuid,
    COALESCE(wmcr.status_code, '101') AS status,
    COALESCE(
        wmcr.updated_at,
        wmc.updated_at
    ) as updated_at,
    wmc.target_loc_uri AS request_type,
    COALESCE(wmr.raw_response_gz, '') AS result,
    wmc.raw_command AS payload
FROM
    windows_mdm_commands wmc
    JOIN (
        SELECT wmcq.enrollment_id FROM windows_mdm_command_queue wmcq%s WHERE wmcq.command_uuid = ? AND wmcq.acked_at IS NULL
        UNION
        SELECT wmcr.enrollment_id FROM windows_mdm_command_results wmcr%s WHERE wmcr.command_uuid = ?
    ) pairs ON TRUE
    JOIN mdm_windows_enrollments mwe ON mwe.id = pairs.enrollment_id
    LEFT JOIN windows_mdm_command_results wmcr ON wmcr.command_uuid = wmc.command_uuid AND wmcr.enrollment_id = pairs.enrollment_id
    LEFT JOIN windows_mdm_responses wmr ON wmr.id = wmcr.response_id
WHERE
    wmc.command_uuid = ?`, queueHostFilter, resultsHostFilter)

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

	// raw_response_gz is stored gzip-compressed; restore the original envelope for the API response.
	for _, r := range results {
		decompressed, err := decompressWindowsMDMResponse(r.Result)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "decompressing windows mdm response")
		}
		r.Result = decompressed
	}

	return results, nil
}

func (ds *Datastore) UpdateMDMWindowsEnrollmentsHostUUID(ctx context.Context, hostID uint, hostUUID, mdmDeviceID string) (bool, error) {
	// The first condition ensures we only update when the host UUID differs (change detection) or the enrollment carries a
	// deleted-host marker (re-link after host deletion).
	//
	// The live-host guard prevents a rogue agent from hijacking an enrollment already linked to another host: when the
	// enrollment is bound to a host that still exists in the hosts table, the relink is refused. This check uses only
	// server-side state (host record existence), not agent-supplied values, so it cannot be bypassed by a crafted agent
	// payload. The relink is allowed when the enrollment is unlinked (host_uuid = ''), is already linked to this same
	// host (covers the deleted-host-marker re-link path without opening a window for other hosts), or the linked host
	// record no longer exists (deleted by an admin or aged out).
	stmt := `UPDATE mdm_windows_enrollments mwe SET mwe.host_uuid = ?, mwe.fleetd_present_at = NULL
		WHERE mwe.mdm_device_id = ?
		AND (mwe.host_uuid <> ? OR mwe.deleted_host_team_id IS NOT NULL)
		AND (mwe.host_uuid = '' OR mwe.host_uuid = ?
			OR NOT EXISTS (SELECT 1 FROM hosts h WHERE h.uuid = mwe.host_uuid))`
	var updated bool
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		updated = false
		var enrollments []struct {
			HostUUID   string `db:"host_uuid"`
			HardwareID string `db:"mdm_hardware_id"`
		}
		if err := sqlx.SelectContext(ctx, tx, &enrollments,
			`SELECT host_uuid, mdm_hardware_id FROM mdm_windows_enrollments WHERE mdm_device_id = ? FOR UPDATE`, mdmDeviceID); err != nil {
			return ctxerr.Wrap(ctx, err, "lock windows enrollment to link")
		}
		res, err := tx.ExecContext(ctx, stmt, hostUUID, mdmDeviceID, hostUUID, hostUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "setting host_uuid for windows enrollment")
		}
		aff, err := res.RowsAffected()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "checking rows affected when setting host_uuid for windows enrollment")
		}
		updated = aff > 0
		// Claim only when the enrollment ends up linked to this host, or an unlinked UUID would lock out the host that has one. Claimed
		// even when the link is unchanged, so a linked UUID left without an owner, or an owner without a hardware ID, gets it on the next
		// osquery check-in. A refused claim rolls back the link. EqualFold matches the case-insensitive collation of host_uuid.
		var linkedHardwareIDs []string
		for _, e := range enrollments {
			if strings.EqualFold(e.HostUUID, hostUUID) && !slices.Contains(linkedHardwareIDs, e.HardwareID) {
				linkedHardwareIDs = append(linkedHardwareIDs, e.HardwareID)
			}
		}
		if len(linkedHardwareIDs) == 0 && !updated {
			return nil
		}
		if updated {
			linkedHardwareIDs = nil
			if err := sqlx.SelectContext(ctx, tx, &linkedHardwareIDs,
				`SELECT DISTINCT mdm_hardware_id FROM mdm_windows_enrollments WHERE mdm_device_id = ? AND host_uuid = ?`,
				mdmDeviceID, hostUUID); err != nil {
				return ctxerr.Wrap(ctx, err, "load hardware ids of linked windows enrollments")
			}
		}
		// The owner records the linked enrollment's hardware ID. When the device ID's linked enrollments are from more than one, which
		// is the host's device is unknown, so it records none and keeps what it had.
		var hardwareID string
		if len(linkedHardwareIDs) == 1 {
			hardwareID = linkedHardwareIDs[0]
		}
		return claimWindowsMDMUUIDOwnerDB(ctx, tx, hostUUID, hostID, hardwareID, windowsMDMOwnerClaimedByLink)
	})
	if err != nil {
		return false, err
	}
	return updated, nil
}

func (ds *Datastore) MDMWindowsClearDeletedHostTeam(ctx context.Context, mdmDeviceID string) error {
	if _, err := ds.writer(ctx).ExecContext(ctx, `
		UPDATE mdm_windows_enrollments SET deleted_host_team_id = NULL
		WHERE mdm_device_id = ? AND deleted_host_team_id IS NOT NULL`, mdmDeviceID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear deleted host team of windows enrollment")
	}
	return nil
}

func (ds *Datastore) SetMDMWindowsAwaitingConfiguration(ctx context.Context, mdmDeviceID string, expectFrom, to fleet.WindowsMDMAwaitingConfiguration) (bool, error) {
	stmt := `UPDATE mdm_windows_enrollments SET awaiting_configuration = ? WHERE mdm_device_id = ? AND awaiting_configuration = ?`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, to, mdmDeviceID, expectFrom)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "set windows awaiting configuration")
	}
	aff, err := res.RowsAffected()
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "rows affected for set windows awaiting configuration")
	}
	return aff > 0, nil
}

// whereBitLockerStatus returns a string suitable for inclusion within a SQL WHERE clause to filter by
// the given status. The caller is responsible for ensuring the status is valid. In the case of an invalid
// status, the function will return the string "FALSE". The caller should also ensure that the query in
// which this is used joins the following tables with the specified aliases:
// - host_disk_encryption_keys: hdek
// - host_mdm: hmdm
// - host_disks: hd
func (ds *Datastore) whereBitLockerStatus(ctx context.Context, status fleet.DiskEncryptionStatus, bitLockerPINRequired bool) string {
	const (
		whereNotServer        = `(hmdm.is_server IS NOT NULL AND hmdm.is_server = 0)`
		whereKeyAvailable     = `(hdek.base64_encrypted IS NOT NULL AND hdek.base64_encrypted != '' AND hdek.decryptable IS NOT NULL AND hdek.decryptable = 1)`
		whereEncrypted        = `(hd.encrypted IS NOT NULL AND hd.encrypted = 1)`
		whereHostDisksUpdated = `(hd.updated_at IS NOT NULL AND hdek.updated_at IS NOT NULL AND hd.updated_at >= hdek.updated_at)`
		whereClientError      = `(hdek.client_error IS NOT NULL AND hdek.client_error != '')`
		withinGracePeriod     = `(hdek.updated_at IS NOT NULL AND hdek.updated_at >= DATE_SUB(NOW(6), INTERVAL 1 HOUR))`
		whereProtectionOn     = `(hd.bitlocker_protection_status IS NULL OR hd.bitlocker_protection_status != 0)`
		whereProtectionOff    = `(hd.bitlocker_protection_status = 0)`
		// Set only when the agent tried to restore protection and could not, or deliberately deferred.
		whereProtectionError = `(hd.bitlocker_protection_error IS NOT NULL AND hd.bitlocker_protection_error != '')`
		// Protectors can be deleted while protection stays on, leaving a volume that boots to the recovery prompt.
		whereBootProtectorSet     = `(hd.bitlocker_boot_protector_set IS NULL OR hd.bitlocker_boot_protector_set = 1)`
		whereBootProtectorMissing = `(hd.bitlocker_boot_protector_set IS NOT NULL AND hd.bitlocker_boot_protector_set = 0)`
	)

	whereBitLockerPINSet := `TRUE`
	if bitLockerPINRequired {
		whereBitLockerPINSet = `(hd.tpm_pin_set = true)`
	}

	// TODO: what if windows sends us a key for an already encrypted volumne? could it get stuck
	// in pending or verifying? should we modify SetOrUpdateHostDiskEncryption to ensure that we
	// increment the updated_at timestamp on the host_disks table for all encrypted volumes
	// host_disks if the hdek timestamp is newer? What about SetOrUpdateHostDiskEncryptionKey?

	switch status {
	case fleet.DiskEncryptionVerified:
		// Verified requires protection to be on (or unknown/NULL for backward compatibility), and requires something
		// on the volume to be able to unseal at boot.
		return whereNotServer + `
AND NOT ` + whereClientError + `
AND ` + whereKeyAvailable + `
AND ` + whereEncrypted + `
AND ` + whereHostDisksUpdated + `
AND ` + whereProtectionOn + `
AND ` + whereBootProtectorSet + `
AND ` + whereBitLockerPINSet

	case fleet.DiskEncryptionVerifying:
		// Possible verifying scenarios:
		// - we have the key and host_disks already encrypted before the key but hasn't been updated yet
		// - we have the key and host_disks reported unencrypted during the 1-hour grace period after key was updated
		// Protection must be on for encrypted disks. For the grace period path (encryption
		// still in progress), protection is expected to be off so we don't check it.
		return whereNotServer + `
AND NOT ` + whereClientError + `
AND ` + whereKeyAvailable + `
AND (
    (` + whereEncrypted + ` AND NOT ` + whereHostDisksUpdated + ` AND ` + whereProtectionOn + ` AND ` + whereBootProtectorSet + `)
    OR (NOT ` + whereEncrypted + ` AND ` + whereHostDisksUpdated + ` AND ` + withinGracePeriod + `)
)
AND ` + whereBitLockerPINSet

	case fleet.DiskEncryptionActionRequired:
		// Action required means a person has to do something. Three ways to get here:
		// 1. We _would_ be in verified/verifying but a PIN is required and not set, which only the end user can fix, OR
		// 2. The disk is encrypted with protection off AND the agent reported it cannot restore it, either because
		//    policy forbids a TPM-only protector, or the TPM is not ready, or it is deferring until a staged restart, OR
		// 3. The disk is encrypted with protection on but nothing can unseal it at boot AND the agent reported it
		//    cannot add a protector, so the next restart lands on the recovery prompt and only a person can prevent it.
		// Protection being off on its own is NOT action required: Fleet repairs that itself, so it belongs in enforcing.
		// All three need an encrypted volume. A PIN especially cannot be created while one is still encrypting, because
		// Windows only offers PIN setup on a protected volume, so that host is Fleet's work to finish.
		return whereNotServer + `
AND NOT ` + whereClientError + `
AND ` + whereKeyAvailable + `
AND ` + whereEncrypted + `
AND ((NOT ` + whereBitLockerPINSet + ` AND NOT ` + whereBootProtectorMissing + `)
     OR (` + whereProtectionOff + ` AND ` + whereProtectionError + `)
     OR (` + whereProtectionOn + ` AND ` + whereBootProtectorMissing + ` AND ` + whereProtectionError + `))`

	case fleet.DiskEncryptionEnforcing:
		// Possible enforcing scenarios:
		// - we don't have the key
		// - we have the key and host_disks reported unencrypted before the key was updated or outside the 1-hour grace period after key was updated
		// - the disk is encrypted but protection is off and the agent has not reported a problem, so Fleet is restoring
		//   it and no one needs to be told to act
		// - the disk is encrypted and protection is on, but nothing can unseal it at boot, so Fleet is adding a protector
		return whereNotServer + `
AND NOT ` + whereClientError + `
AND (
    NOT ` + whereKeyAvailable + `
    OR (` + whereKeyAvailable + `
        AND (NOT ` + whereEncrypted + `
            AND (NOT ` + whereHostDisksUpdated + ` OR NOT ` + withinGracePeriod + `
                 OR NOT ` + whereBitLockerPINSet + `)
		)
	)
    OR (` + whereKeyAvailable + `
        AND ` + whereEncrypted + `
        AND ` + whereProtectionOff + `
        AND NOT ` + whereProtectionError + `
        AND ` + whereBitLockerPINSet + `
    )
    OR (` + whereKeyAvailable + `
        AND ` + whereEncrypted + `
        AND ` + whereProtectionOn + `
        AND ` + whereBootProtectorMissing + `
        AND NOT ` + whereProtectionError + `
    )
)`

	case fleet.DiskEncryptionFailed:
		return whereNotServer + ` AND ` + whereClientError

	default:
		ds.logger.DebugContext(ctx, "unknown bitlocker status", "status", status)
		return "FALSE"
	}
}

func (ds *Datastore) GetMDMWindowsBitLockerSummary(ctx context.Context, teamID *uint) (*fleet.MDMWindowsBitLockerSummary, error) {
	diskEncryptionConfig, err := ds.GetConfigEnableDiskEncryption(ctx, teamID)
	if err != nil {
		return nil, err
	}
	if !diskEncryptionConfig.WindowsEnabled {
		return &fleet.MDMWindowsBitLockerSummary{}, nil
	}

	// Note removing_enforcement is not applicable to Windows hosts
	sqlFmt := `
SELECT
    COUNT(if((%s), 1, NULL)) AS verified,
    COUNT(if((%s), 1, NULL)) AS verifying,
    COUNT(if((%s), 1, NULL)) AS action_required,
    COUNT(if((%s), 1, NULL)) AS enforcing,
    COUNT(if((%s), 1, NULL)) AS failed,
    0 AS removing_enforcement
FROM
    hosts h
    JOIN host_mdm hmdm ON h.id = hmdm.host_id
    JOIN mdm_windows_enrollments mwe ON h.uuid = mwe.host_uuid
    LEFT JOIN host_disk_encryption_keys hdek ON h.id = hdek.host_id
    LEFT JOIN host_disks hd ON h.id = hd.host_id
WHERE
    mwe.device_state = '%s' AND
    h.platform = 'windows' AND
    hmdm.is_server = 0 AND
    hmdm.enrolled = 1 AND ` + hostIsWindowsMDMOwner + ` AND
    %s`

	var args []interface{}
	teamFilter := "h.team_id IS NULL"
	if teamID != nil && *teamID > 0 {
		teamFilter = "h.team_id = ?"
		args = append(args, *teamID)
	}

	var res fleet.MDMWindowsBitLockerSummary
	stmt := fmt.Sprintf(
		sqlFmt,
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionVerified, diskEncryptionConfig.BitLockerPINRequired),
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionVerifying, diskEncryptionConfig.BitLockerPINRequired),
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionActionRequired, diskEncryptionConfig.BitLockerPINRequired),
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionEnforcing, diskEncryptionConfig.BitLockerPINRequired),
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionFailed, diskEncryptionConfig.BitLockerPINRequired),
		microsoft_mdm.MDMDeviceStateEnrolled,
		teamFilter,
	)
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &res, stmt, args...); err != nil {
		return nil, err
	}

	return &res, nil
}

func (ds *Datastore) GetMDMWindowsBitLockerStatus(ctx context.Context, host *fleet.Host) (*fleet.HostMDMDiskEncryption, error) {
	if host == nil {
		return nil, ctxerr.New(ctx, "cannot get bitlocker status for nil host")
	}

	if host.Platform != "windows" {
		// the caller should have already checked this
		return nil, ctxerr.Errorf(ctx, "cannot get bitlocker status for non-windows host %d", host.ID)
	}

	mdmInfo, err := ds.GetHostMDM(ctx, host.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, ctxerr.Wrap(ctx, err, "cannot get bitlocker status because mdm info lookup failed")
	}
	if mdmInfo == nil {
		ds.logger.DebugContext(ctx, "no bitlocker status for host without mdm info", "host_id", host.ID)
		return nil, nil
	}

	if mdmInfo.IsServer {
		// It is currently expected that server hosts do not have a bitlocker status so we can skip
		// the query and return nil. We log for potential debugging in case this changes in the future.
		ds.logger.DebugContext(ctx, "no bitlocker status for server host", "host_id", host.ID)
		return nil, nil
	}

	diskEncryptionConfig, err := ds.GetConfigEnableDiskEncryption(ctx, host.TeamID)
	if err != nil {
		return nil, err
	}
	if !diskEncryptionConfig.WindowsEnabled {
		return nil, nil
	}

	// Like the summary and the list filters, ignore hosts that are not connected to Fleet MDM (for example, third-party MDM).
	if !mdmInfo.ConnectedToFleet {
		ds.logger.DebugContext(ctx, "no bitlocker status for host not connected to fleet mdm", "host_id", host.ID)
		return nil, nil
	}

	stmt := fmt.Sprintf(
		`
SELECT
	CASE
		WHEN (%s) THEN '%s'
		WHEN (%s) THEN '%s'
		WHEN (%s) THEN '%s'
		WHEN (%s) THEN '%s'
		WHEN (%s) THEN '%s'
		ELSE ''
	END AS status,
	CASE
		WHEN COALESCE(client_error, '') != '' THEN client_error
		WHEN hdek.decryptable = 0 AND hdek.base64_encrypted != '' THEN ?
		ELSE ''
	END AS detail,
	hd.bitlocker_protection_status,
	COALESCE(hd.tpm_pin_set, false) as tpm_pin_set,
	hd.bitlocker_boot_protector_set,
	COALESCE(hd.bitlocker_protection_error, '') as bitlocker_protection_error,
	COALESCE(hd.bitlocker_protection_outcome, '') as bitlocker_protection_outcome
FROM
	host_mdm hmdm
	LEFT JOIN host_disk_encryption_keys hdek ON hmdm.host_id = hdek.host_id
	LEFT JOIN host_disks hd ON hmdm.host_id = hd.host_id
WHERE
	hmdm.host_id = ?`,
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionActionRequired, diskEncryptionConfig.BitLockerPINRequired),
		fleet.DiskEncryptionActionRequired,
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionVerified, diskEncryptionConfig.BitLockerPINRequired),
		fleet.DiskEncryptionVerified,
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionVerifying, diskEncryptionConfig.BitLockerPINRequired),
		fleet.DiskEncryptionVerifying,
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionEnforcing, diskEncryptionConfig.BitLockerPINRequired),
		fleet.DiskEncryptionEnforcing,
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionFailed, diskEncryptionConfig.BitLockerPINRequired),
		fleet.DiskEncryptionFailed,
	)

	var dest struct {
		Status            fleet.DiskEncryptionStatus `db:"status"`
		Detail            string                     `db:"detail"`
		ProtectionStatus  *int                       `db:"bitlocker_protection_status"`
		TpmPinSet         bool                       `db:"tpm_pin_set"`
		BootProtectorSet  *bool                      `db:"bitlocker_boot_protector_set"`
		ProtectionError   string                     `db:"bitlocker_protection_error"`
		ProtectionOutcome string                     `db:"bitlocker_protection_outcome"`
	}
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &dest, stmt, fleet.BitLockerKeyUndecryptableDetail, host.ID); err != nil {
		if err != sql.ErrNoRows {
			return &fleet.HostMDMDiskEncryption{}, err
		}
		// At this point we know disk encryption is enabled so if there are no rows for the
		// host then we treat it as enforcing and log for potential debugging
		ds.logger.DebugContext(ctx, "no bitlocker status found for host", "host_id", host.ID)
		dest.Status = fleet.DiskEncryptionEnforcing
	}

	if dest.Status == "" {
		// This is unexpected. We know that disk encryption is enabled so we treat it failed to draw
		// attention to the issue and log potential debugging
		ds.logger.DebugContext(ctx, "no bitlocker status found for host", "host_id", host.ID)
		dest.Status = fleet.DiskEncryptionFailed
	}

	protectionOff := dest.ProtectionStatus != nil && *dest.ProtectionStatus == fleet.BitLockerProtectionStatusOff
	pinMissing := diskEncryptionConfig.BitLockerPINRequired && !dest.TpmPinSet
	// nil means the host has not reported, which reads as "no problem".
	bootProtectorMissing := dest.BootProtectorSet != nil && !*dest.BootProtectorSet

	deferred := dest.ProtectionOutcome == string(fleet.DiskEncryptionProtectionDeferred)

	var actionRequired *fleet.ActionRequiredState
	if dest.Status == fleet.DiskEncryptionActionRequired {
		switch {
		// The agent is waiting on a restart it will not perform itself, so restarting is the action, and it takes
		// precedence: nothing else can proceed until it happens.
		case deferred:
			actionRequired = new(fleet.ActionRequiredRestart)
		// Creating a PIN goes through "Change how the drive is unlocked at startup", which Windows only offers on a
		// protected volume that already has a TPM protector. While protection is off, or while the volume has no
		// protector able to unseal at boot, the option is simply not there, so there is nothing for the end user to do
		// and the reason belongs in the detail instead. Fleet adds the missing protector, which puts the option back.
		case pinMissing && !protectionOff && !bootProtectorMissing:
			actionRequired = new(fleet.ActionRequiredCreatePIN)
		}
	}

	// Build a meaningful detail message for action_required when there's no client error.
	if dest.Status == fleet.DiskEncryptionActionRequired && dest.Detail == "" {
		switch {
		case protectionOff && deferred:
			dest.Detail = "BitLocker protection is off. Fleet will turn it back on after this host restarts."
		case protectionOff && dest.ProtectionError != "":
			dest.Detail = fmt.Sprintf("BitLocker protection is off. Fleet could not turn it back on: %s", dest.ProtectionError)
		case protectionOff && pinMissing:
			dest.Detail = "BitLocker protection is off and a startup PIN is required. Windows only offers PIN setup while the volume is protected, so the end user cannot create one until protection is restored."
		case protectionOff:
			dest.Detail = "BitLocker protection is off. The disk is encrypted but the TPM protector is not active. This may be due to a suspended BitLocker state or a TPM configuration issue."
		case bootProtectorMissing && dest.ProtectionError != "":
			dest.Detail = fmt.Sprintf("BitLocker has no protector that can unlock this disk at startup, so the next restart will ask for the recovery key. Fleet could not repair it: %s", dest.ProtectionError)
		case bootProtectorMissing && pinMissing:
			dest.Detail = "BitLocker has no protector that can unlock this disk at startup, so the next restart will ask for the recovery key. Windows only offers PIN setup once a TPM protector exists, so the end user cannot create one yet. Fleet is adding a protector."
		case pinMissing:
			dest.Detail = "A required BitLocker startup PIN is not set. The disk is encrypted but a PIN must be configured for compliance."
		}
	}

	return &fleet.HostMDMDiskEncryption{
		Status:         &dest.Status,
		Detail:         dest.Detail,
		ActionRequired: actionRequired,
	}, nil
}

func (ds *Datastore) GetMDMWindowsConfigProfile(ctx context.Context, profileUUID string) (*fleet.MDMWindowsConfigProfile, error) {
	stmt := `
SELECT
	profile_uuid,
	team_id,
	name,
	description,
	syncml,
	hidden,
	created_at,
	uploaded_at
FROM
	mdm_windows_configuration_profiles
WHERE
	profile_uuid=?`

	var res fleet.MDMWindowsConfigProfile
	err := sqlx.GetContext(ctx, ds.reader(ctx), &res, stmt, profileUUID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMWindowsProfile").WithName(profileUUID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get mdm windows config profile")
	}

	labels, err := ds.listProfileLabelsForProfiles(ctx, []string{res.ProfileUUID}, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	for _, lbl := range labels {
		switch {
		case lbl.Exclude && lbl.RequireAll:
			// this should never happen so log it for debugging
			ds.logger.DebugContext(
				ctx, "unsupported profile label: cannot be both exclude and require all",
				"profile_uuid", lbl.ProfileUUID,
				"label_name", lbl.LabelName,
			)
		case lbl.Exclude && !lbl.RequireAll:
			res.LabelsExcludeAny = append(res.LabelsExcludeAny, lbl)
		case !lbl.Exclude && !lbl.RequireAll:
			res.LabelsIncludeAny = append(res.LabelsIncludeAny, lbl)
		default:
			// default include all
			res.LabelsIncludeAll = append(res.LabelsIncludeAll, lbl)
		}
	}

	return &res, nil
}

func (ds *Datastore) DeleteMDMWindowsConfigProfile(ctx context.Context, profileUUID string) error {
	var affectedHostUUIDs []string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Retain the profile's content so the profile-manager cron can build <Delete> commands after the definition is gone.
		// This must run before the definition row is deleted. deleteMDMWindowsConfigProfile returns notFound if it does not exist.
		if err := ds.retainWindowsProfilePriorContentDB(ctx, tx, []string{profileUUID}); err != nil {
			return err
		}
		if err := snapshotProfileNamesForDeletionDB(ctx, tx, windowsProfileNameTables, "p.profile_uuid IN (?)", []string{profileUUID}); err != nil {
			return err
		}
		if err := deleteMDMWindowsConfigProfile(ctx, tx, profileUUID); err != nil {
			return err
		}
		hosts, err := ds.cancelWindowsHostInstallsForDeletedMDMProfiles(ctx, tx, []string{profileUUID})
		if err != nil {
			return err
		}
		affectedHostUUIDs = hosts
		return nil
	})
	if err != nil {
		return err
	}
	ds.dispatchWindowsProfilesStatusRollupRefresh(ctx, affectedHostUUIDs)
	return nil
}

func deleteMDMWindowsConfigProfile(ctx context.Context, tx sqlx.ExtContext, profileUUID string) error {
	res, err := tx.ExecContext(ctx, `DELETE FROM mdm_windows_configuration_profiles WHERE profile_uuid=?`, profileUUID)
	if err != nil {
		if isMySQLForeignKey(err) {
			if strings.Contains(err.Error(), "fk_policies_resend_windows_profile") {
				return ctxerr.Wrap(ctx, &fleet.ConflictError{Message: "Couldn't delete. Policy automations use this profile. Please disable policy automations for this profile and try again."})
			}
		}
		return ctxerr.Wrap(ctx, err)
	}

	deleted, _ := res.RowsAffected() // cannot fail for mysql
	if deleted != 1 {
		return ctxerr.Wrap(ctx, notFound("MDMWindowsProfile").WithName(profileUUID))
	}
	return nil
}

// cancelWindowsHostInstallsForDeletedMDMProfiles does the cheap, request-path-safe host_mdm_windows_profiles cleanup when config
// profiles are deleted. It drops the install commands still queued for hosts that haven't fetched them, then in a single statement
// removes the rows the cron does not need to act on: already-resolved removes (operation_type=remove, status verified/failed/verifying)
// and never-sent installs (operation_type=install, status IS NULL).
// Everything else (sent installs, pending removes) is left for the profile-manager cron, which classifies the surviving rows as
// removes (current-not-desired) and generates the <Delete> commands asynchronously in its bounded batches.
// It returns the host UUIDs that had rows for the deleted profiles. The per-host profile status rollup is NOT refreshed here.
func (ds *Datastore) cancelWindowsHostInstallsForDeletedMDMProfiles(
	ctx context.Context, tx sqlx.ExtContext, profileUUIDs []string,
) ([]string, error) {
	if len(profileUUIDs) == 0 {
		return nil, nil
	}

	// Delete the host-profile rows the cron does not need to act on, in one pass:
	//   - in-flight removes (status = verifying): the <Delete> is already on the wire, so it is safe to drop. Windows removals are
	//     best-effort and their results are not persisted (BulkUpsertMDMWindowsHostProfiles deletes a remove row once its <Delete>
	//     resolves), so a remove row only ever persists while verifying.
	//   - never-sent installs (status IS NULL): nothing was delivered, so no <Delete> is needed.
	// Sent installs and pending removes are left untouched for the reconciler.

	// Capture the hosts that currently have rows for these profiles before the delete; the tx owner refreshes their per-host profile
	// status rollup after commit.
	var affectedHostUUIDs []string
	selHostsStmt, selHostsArgs, err := sqlx.In(
		`SELECT DISTINCT host_uuid FROM host_mdm_windows_profiles WHERE profile_uuid IN (?)`, profileUUIDs,
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building IN for affected hosts of deleted profiles")
	}
	if err := sqlx.SelectContext(ctx, tx, &affectedHostUUIDs, selHostsStmt, selHostsArgs...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting affected hosts for deleted profiles")
	}

	// Drop the install commands of these profiles that are still queued and unacknowledged. The cron sets a host's row to pending
	// when it queues the install, so a host that hasn't checked in since (an offline laptop) still has the command in its queue, and
	// would apply the deleted profile when it comes back. The host rows stay pending installs, so the cron still sends a <Delete> in
	// case the command was already on its way to the host. Scoped to each host's own queue row, because the hosts of a profile without
	// Fleet variables share one command.
	const queuedInstallsWhere = `
		FROM windows_mdm_command_queue wmcq
		JOIN mdm_windows_enrollments mwe ON mwe.id = wmcq.enrollment_id
		JOIN host_mdm_windows_profiles hmwp ON hmwp.host_uuid = mwe.host_uuid AND hmwp.command_uuid = wmcq.command_uuid
		WHERE hmwp.profile_uuid IN (?) AND hmwp.operation_type = ? AND hmwp.status = ? AND wmcq.acked_at IS NULL`
	var queuedEnrollmentIDs []uint
	selQueuedStmt, selQueuedArgs, err := sqlx.In(`SELECT DISTINCT wmcq.enrollment_id`+queuedInstallsWhere,
		profileUUIDs, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryPending)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building IN for queued installs of deleted profiles")
	}
	if err := sqlx.SelectContext(ctx, tx, &queuedEnrollmentIDs, selQueuedStmt, selQueuedArgs...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting enrollments with queued installs of deleted profiles")
	}
	if len(queuedEnrollmentIDs) > 0 {
		delQueuedStmt, delQueuedArgs, err := sqlx.In(`DELETE wmcq`+queuedInstallsWhere,
			profileUUIDs, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryPending)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "building IN for dequeuing installs of deleted profiles")
		}
		if _, err := tx.ExecContext(ctx, delQueuedStmt, delQueuedArgs...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "dequeuing installs of deleted profiles")
		}
		if err := ds.recomputeMDMWindowsHasPendingCommandsByEnrollmentIDs(ctx, tx, queuedEnrollmentIDs); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "recompute has_pending_commands after dequeuing installs of deleted profiles")
		}
	}

	delStmt, delArgs, err := sqlx.In(`
	DELETE FROM host_mdm_windows_profiles
	WHERE profile_uuid IN (?)
		AND ((operation_type = ? AND status = ?) OR (operation_type = ? AND status IS NULL))`,
		profileUUIDs, fleet.MDMOperationTypeRemove, fleet.MDMDeliveryVerifying, fleet.MDMOperationTypeInstall)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building IN for deleted-profile host-row cleanup")
	}
	if _, err := tx.ExecContext(ctx, delStmt, delArgs...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "cleaning up host rows for deleted profiles")
	}

	return affectedHostUUIDs, nil
}

// windowsRollupAsyncRefreshTimeout bounds a single async rollup refresh
const windowsRollupAsyncRefreshTimeout = 15 * time.Minute

// dispatchWindowsProfilesStatusRollupRefresh refreshes the per-host Windows profile status rollup for the given hosts
// asynchronously. Bulk admin operations (profile deletion, batch set, batch resend) use it so their request latency does not
// scale with fleet size. If the process dies before or during the refresh, the hourly windows_profiles_status_reconcile cron
// heals the drift.
func (ds *Datastore) dispatchWindowsProfilesStatusRollupRefresh(ctx context.Context, hostUUIDs []string) {
	if len(hostUUIDs) == 0 {
		return
	}
	if ds.testSynchronousWindowsRollupDispatch {
		if err := updateWindowsProfilesStatusRollupDB(ctx, ds.writer(ctx), hostUUIDs, false); err != nil {
			ds.logger.ErrorContext(ctx, "synchronous windows profiles status rollup refresh failed", "hosts", len(hostUUIDs), "err", err)
		}
		return
	}
	go func() {
		// Detach from the request context so the refresh outlives the HTTP request that triggered it.
		bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), windowsRollupAsyncRefreshTimeout)
		defer cancel()
		if err := updateWindowsProfilesStatusRollupDB(bgCtx, ds.writer(bgCtx), hostUUIDs, false); err != nil {
			ds.logger.ErrorContext(bgCtx, "async windows profiles status rollup refresh failed; hourly reconcile will heal",
				"hosts", len(hostUUIDs), "err", err)
		}
	}()
}

// retainWindowsProfilePriorContentDB retains the CURRENT live content of the given Windows config profiles, keyed by
// (profile_uuid, checksum), so the profile-manager cron can build <Delete> commands from the exact version a host has after the
// live definition is gone (delete) or overwritten (edit).
func (ds *Datastore) retainWindowsProfilePriorContentDB(ctx context.Context, tx sqlx.ExtContext, profileUUIDs []string) error {
	if len(profileUUIDs) == 0 {
		return nil
	}
	stmt, args, err := sqlx.In(`
		INSERT IGNORE INTO mdm_windows_configuration_profiles_prior_content (profile_uuid, checksum, syncml)
		SELECT profile_uuid, checksum, syncml
		FROM mdm_windows_configuration_profiles
		WHERE profile_uuid IN (?)`, profileUUIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building IN for prior-content retention")
	}
	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "retaining windows config profile prior content")
	}
	return nil
}

// GetWindowsMDMProfilePriorContents returns the retained syncml for the given (profile_uuid, checksum) version keys.
// Reader-backed; callers that cannot tolerate a replica-lag miss (the reconcile pass consumes each modify-install once) wrap the
// context with ctxdb.RequirePrimary.
func (ds *Datastore) GetWindowsMDMProfilePriorContents(ctx context.Context, keys []fleet.MDMWindowsProfileVersionKey) ([]fleet.MDMWindowsProfilePriorContent, error) {
	if len(keys) == 0 {
		return nil, nil
	}

	// Composite (profile_uuid, checksum) IN ((?,?),...). The placeholder structure is constant, so this is a parameterized query.
	placeholders := strings.TrimSuffix(strings.Repeat("(?,?),", len(keys)), ",")
	stmt := `SELECT profile_uuid, checksum, syncml
		FROM mdm_windows_configuration_profiles_prior_content
		WHERE (profile_uuid, checksum) IN (` + placeholders + `)`
	args := make([]any, 0, len(keys)*2)
	for _, k := range keys {
		args = append(args, k.ProfileUUID, k.Checksum)
	}

	var rows []fleet.MDMWindowsProfilePriorContent
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting windows profile prior content")
	}
	return rows, nil
}

func (ds *Datastore) ListMDMWindowsConfigProfilesByName(ctx context.Context, name string) ([]*fleet.MDMWindowsConfigProfile, error) {
	var profiles []*fleet.MDMWindowsConfigProfile
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &profiles,
		`SELECT profile_uuid, NULLIF(team_id, 0) AS team_id, name FROM mdm_windows_configuration_profiles WHERE name = ?`,
		name); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list windows configuration profiles by name")
	}
	return profiles, nil
}

func (ds *Datastore) DeleteMDMWindowsConfigProfileByTeamAndName(ctx context.Context, teamID *uint, profileName string) error {
	var globalOrTeamID uint
	if teamID != nil {
		globalOrTeamID = *teamID
	}

	// Read the profile UUID before the transaction to keep it short.
	var profile struct {
		ProfileUUID string `db:"profile_uuid"`
	}
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &profile,
		`SELECT profile_uuid FROM mdm_windows_configuration_profiles WHERE team_id=? AND name=?`,
		globalOrTeamID, profileName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil // nothing to delete
		}
		return ctxerr.Wrap(ctx, err, "reading profile before deletion")
	}

	var affectedHostUUIDs []string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Retain the profile's content for the cron to build <Delete> commands from, before the definition row is deleted (#46993).
		if err := ds.retainWindowsProfilePriorContentDB(ctx, tx, []string{profile.ProfileUUID}); err != nil {
			return err
		}
		if err := snapshotProfileNamesForDeletionDB(ctx, tx, windowsProfileNameTables, "p.profile_uuid IN (?)", []string{profile.ProfileUUID}); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM mdm_windows_configuration_profiles WHERE profile_uuid=?`, profile.ProfileUUID); err != nil {
			return ctxerr.Wrap(ctx, err)
		}
		hosts, err := ds.cancelWindowsHostInstallsForDeletedMDMProfiles(ctx, tx, []string{profile.ProfileUUID})
		if err != nil {
			return err
		}
		affectedHostUUIDs = hosts
		return nil
	})
	if err != nil {
		return err
	}
	ds.dispatchWindowsProfilesStatusRollupRefresh(ctx, affectedHostUUIDs)
	return nil
}

// sqlJoinMDMWindowsProfilesStatus returns a SQL snippet that joins the maintained host_mdm_windows_profiles_status
// rollup, which holds one aggregate status bucket per host.
func sqlJoinMDMWindowsProfilesStatus() string {
	return `
	LEFT JOIN host_mdm_windows_profiles_status hmwps ON hmwps.host_uuid = h.uuid
`
}

// windowsHostProfileStatusCaseExpr returns the SQL CASE expression (and its as-yet-unexpanded args) that reduces a group of
// host_mdm_windows_profiles rows to a single status bucket. It is the single source of truth for the Windows
// profile status priority logic (failed > pending > verifying > verified, reserved profiles excluded, install-only for
// verifying/verified, NULL treated as pending).
func windowsHostProfileStatusCaseExpr() (string, []any) {
	reserved := mdm.ListFleetReservedWindowsProfileNames()

	stmt := `CASE
            WHEN SUM(CASE WHEN hmwp.status = ? AND hmwp.profile_name NOT IN (?) THEN 1 ELSE 0 END) > 0
                THEN 'failed'
            WHEN SUM(CASE WHEN (hmwp.status IS NULL OR hmwp.status = ?) AND hmwp.profile_name NOT IN (?) THEN 1 ELSE 0 END) > 0
                THEN 'pending'
            WHEN SUM(CASE WHEN hmwp.operation_type = ? AND hmwp.status = ? AND hmwp.profile_name NOT IN (?) THEN 1 ELSE 0 END) > 0
                THEN 'verifying'
            WHEN SUM(CASE WHEN hmwp.operation_type = ? AND hmwp.status = ? AND hmwp.profile_name NOT IN (?) THEN 1 ELSE 0 END) > 0
                THEN 'verified'
            ELSE ''
        END`

	args := []any{
		fleet.MDMDeliveryFailed, reserved,
		fleet.MDMDeliveryPending, reserved,
		fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying, reserved,
		fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified, reserved,
	}

	return stmt, args
}

// windowsProfilesStatusUpsertStmtAndArgs returns the upsert statement (and its leading args) that recomputes
// host_mdm_windows_profiles_status rows for a set of hosts from their current host_mdm_windows_profiles rows.
func windowsProfilesStatusUpsertStmtAndArgs() (string, []any) {
	caseExpr, caseArgs := windowsHostProfileStatusCaseExpr()
	stmt := fmt.Sprintf(`
INSERT INTO host_mdm_windows_profiles_status (host_uuid, status)
SELECT hmwp.host_uuid, %s
FROM host_mdm_windows_profiles hmwp
WHERE hmwp.host_uuid IN (?)
GROUP BY hmwp.host_uuid
ON DUPLICATE KEY UPDATE status = VALUES(status)`, caseExpr)
	return stmt, caseArgs
}

// windowsProfilesStatusOrphanDeleteStmt drops rollup rows for hosts in the IN (?) batch that no longer have any
// host_mdm_windows_profiles rows. The NOT EXISTS checks the orphan condition at execution time.
const windowsProfilesStatusOrphanDeleteStmt = `
DELETE FROM host_mdm_windows_profiles_status
WHERE host_uuid IN (?)
	AND NOT EXISTS (
		SELECT 1 FROM host_mdm_windows_profiles hmwp
		WHERE hmwp.host_uuid = host_mdm_windows_profiles_status.host_uuid
	)`

// updateWindowsProfilesStatusRollupDB recomputes the host_mdm_windows_profiles_status rollup rows for the given hosts from their
// current host_mdm_windows_profiles rows. Every path that inserts, updates, or deletes rows in host_mdm_windows_profiles MUST
// call this, on the same transaction/connection that made the change, with the affected host UUIDs. This keeps the per-host
// rollup consumed by GetMDMWindowsProfilesSummary current.
func updateWindowsProfilesStatusRollupDB(ctx context.Context, ext sqlx.ExtContext, hostUUIDs []string, skipOrphanDelete bool) error {
	if len(hostUUIDs) == 0 {
		return nil
	}

	// Dedupe and drop empties so batches stay tight and we never pass an empty IN list.
	seen := make(map[string]struct{}, len(hostUUIDs))
	uniqueHostUUIDs := make([]string, 0, len(hostUUIDs))
	for _, u := range hostUUIDs {
		if u == "" {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		uniqueHostUUIDs = append(uniqueHostUUIDs, u)
	}
	if len(uniqueHostUUIDs) == 0 {
		return nil
	}

	upsertStmt, caseArgs := windowsProfilesStatusUpsertStmtAndArgs()

	return common_mysql.BatchProcessSimple(uniqueHostUUIDs, windowsProfilesStatusRollupBatchSize, func(batch []string) error {
		args := make([]any, 0, len(caseArgs)+1)
		args = append(args, caseArgs...)
		args = append(args, batch)
		stmt, inArgs, err := sqlx.In(upsertStmt, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building upsert for windows profiles status rollup")
		}
		if _, err := ext.ExecContext(ctx, stmt, inArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "upserting windows profiles status rollup rows")
		}

		if skipOrphanDelete {
			return nil
		}

		delStmt, delArgs, err := sqlx.In(windowsProfilesStatusOrphanDeleteStmt, batch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building orphan-delete for windows profiles status rollup")
		}
		if _, err := ext.ExecContext(ctx, delStmt, delArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting orphan windows profiles status rollup rows")
		}
		return nil
	})
}

func (ds *Datastore) GetMDMWindowsProfilesSummary(ctx context.Context, teamID *uint) (*fleet.MDMProfilesSummary, error) {
	diskEncryptionConfig, err := ds.GetConfigEnableDiskEncryption(ctx, teamID)
	if err != nil {
		return nil, err
	}

	var counts []statusCounts
	if !diskEncryptionConfig.WindowsEnabled {
		counts, err = getMDMWindowsStatusCountsProfilesOnlyDB(ctx, ds, teamID)
	} else {
		counts, err = getMDMWindowsStatusCountsProfilesAndBitLockerDB(ctx, ds, teamID, diskEncryptionConfig.BitLockerPINRequired)
	}
	if err != nil {
		return nil, err
	}

	var res fleet.MDMProfilesSummary
	// Note that hosts with "BitLocker action required" are counted as pending.
	for _, c := range counts {
		switch c.Status {
		case "failed":
			res.Failed = c.Count
		case "pending":
			res.Pending += c.Count
		case "verifying":
			res.Verifying = c.Count
		case "verified":
			res.Verified = c.Count
		case "action_required":
			res.Pending += c.Count
		case "":
			ds.logger.DebugContext(ctx, fmt.Sprintf("counted %d windows hosts on fleet %v with mdm turned on but no profiles or bitlocker status", c.Count, teamID))
		default:
			return nil, ctxerr.New(ctx, fmt.Sprintf("unexpected mdm windows status count: status=%s, count=%d", c.Status, c.Count))
		}
	}

	return &res, nil
}

// ReconcileWindowsProfilesStatus recomputes host_mdm_windows_profiles_status from host_mdm_windows_profiles for every host and
// removes rollup rows for hosts that no longer have any profile rows. Both passes page by host_uuid in bounded batches, one
// statement per page.
func (ds *Datastore) ReconcileWindowsProfilesStatus(ctx context.Context) error {
	batchSize := windowsProfilesStatusRollupBatchSize
	if ds.testWindowsProfilesStatusReconcileBatchSize > 0 {
		batchSize = ds.testWindowsProfilesStatusReconcileBatchSize
	}

	upsertStmt, upsertArgs := windowsProfilesStatusUpsertStmtAndArgs()

	// Pass 1: recompute the rollup for every host that currently has profile rows.
	var rowsChanged int64
	cursor := ""
	for {
		var hostUUIDs []string
		if err := sqlx.SelectContext(ctx, ds.writer(ctx), &hostUUIDs, `
SELECT DISTINCT host_uuid FROM host_mdm_windows_profiles WHERE host_uuid > ? ORDER BY host_uuid LIMIT ?`,
			cursor, batchSize); err != nil {
			return ctxerr.Wrap(ctx, err, "paging hosts with windows profiles for status reconcile")
		}
		if len(hostUUIDs) == 0 {
			break
		}

		args := make([]any, 0, len(upsertArgs)+1)
		args = append(args, upsertArgs...)
		args = append(args, hostUUIDs)
		stmt, inArgs, err := sqlx.In(upsertStmt, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building windows profiles status reconcile upsert")
		}
		res, err := ds.writer(ctx).ExecContext(ctx, stmt, inArgs...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "reconciling windows profiles status rollup")
		}
		batchRowsChanged, _ := res.RowsAffected()
		rowsChanged += batchRowsChanged

		if len(hostUUIDs) < batchSize {
			break // short page = last page; skip the extra empty fetch
		}
		cursor = hostUUIDs[len(hostUUIDs)-1]
	}

	// Pass 2: remove rollup rows for hosts that no longer have any profile rows. Candidates come from a non-locking read; the DELETE
	// re-checks NOT EXISTS at execution time.
	var orphansRemoved int64
	cursor = ""
	for {
		var candidateUUIDs []string
		if err := sqlx.SelectContext(ctx, ds.writer(ctx), &candidateUUIDs, `
SELECT hmwps.host_uuid
FROM host_mdm_windows_profiles_status hmwps
LEFT JOIN host_mdm_windows_profiles hmwp ON hmwp.host_uuid = hmwps.host_uuid
WHERE hmwps.host_uuid > ? AND hmwp.host_uuid IS NULL
ORDER BY hmwps.host_uuid LIMIT ?`,
			cursor, batchSize); err != nil {
			return ctxerr.Wrap(ctx, err, "paging orphan windows profiles status rollup rows")
		}
		if len(candidateUUIDs) == 0 {
			break
		}

		delStmt, delArgs, err := sqlx.In(windowsProfilesStatusOrphanDeleteStmt, candidateUUIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building windows profiles status reconcile orphan-delete")
		}
		res, err := ds.writer(ctx).ExecContext(ctx, delStmt, delArgs...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "removing orphan windows profiles status rollup rows")
		}
		batchOrphansRemoved, _ := res.RowsAffected()
		orphansRemoved += batchOrphansRemoved

		if len(candidateUUIDs) < batchSize {
			break // short page = last page; skip the extra empty fetch
		}
		cursor = candidateUUIDs[len(candidateUUIDs)-1]
	}

	if rowsChanged > 0 || orphansRemoved > 0 {
		ds.logger.InfoContext(ctx, "reconciled windows profiles status rollup",
			"rows_changed", rowsChanged, "orphans_removed", orphansRemoved)
	}
	return nil
}

type statusCounts struct {
	Status string `db:"final_status"`
	Count  uint   `db:"count"`
}

func getMDMWindowsStatusCountsProfilesOnlyDB(ctx context.Context, ds *Datastore, teamID *uint) ([]statusCounts, error) {
	var args []any

	teamFilter := "h.team_id IS NULL"
	if teamID != nil && *teamID > 0 {
		teamFilter = "h.team_id = ?"
		args = append(args, *teamID)
	}

	// The per-host profile status bucket ('failed'|'pending'|'verifying'|'verified'|empty) is maintained in
	// host_mdm_windows_profiles_status, so this is an O(hosts) grouped read.
	stmt := fmt.Sprintf(
		`
SELECT
    COALESCE(hmwps.status, '') AS final_status,
    SUM(1) AS count
FROM
    hosts h
    JOIN host_mdm hmdm ON h.id = hmdm.host_id
    JOIN mdm_windows_enrollments mwe ON h.uuid = mwe.host_uuid
    LEFT JOIN host_mdm_windows_profiles_status hmwps ON hmwps.host_uuid = h.uuid
WHERE
    mwe.device_state = '%s' AND
    h.platform = 'windows' AND
    hmdm.is_server = 0 AND
    hmdm.enrolled = 1 AND `+hostIsWindowsMDMOwner+` AND
    %s
GROUP BY
    final_status`,
		microsoft_mdm.MDMDeviceStateEnrolled,
		teamFilter,
	)

	var counts []statusCounts
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &counts, stmt, args...); err != nil {
		return nil, err
	}
	return counts, nil
}

func getMDMWindowsStatusCountsProfilesAndBitLockerDB(ctx context.Context, ds *Datastore, teamID *uint, bitLockerPINRequired bool) ([]statusCounts, error) {
	var args []any

	teamFilter := "h.team_id IS NULL"
	if teamID != nil && *teamID > 0 {
		teamFilter = "h.team_id = ?"
		args = append(args, *teamID)
	}

	bitlockerStatus := fmt.Sprintf(
		`
            CASE WHEN (%s) THEN
                'bitlocker_verified'
            WHEN (%s) THEN
                'bitlocker_verifying'
            WHEN (%s) THEN
                'bitlocker_action_required'
            WHEN (%s) THEN
                'bitlocker_pending'
            WHEN (%s) THEN
                'bitlocker_failed'
            ELSE
                ''
            END`,
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionVerified, bitLockerPINRequired),
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionVerifying, bitLockerPINRequired),
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionActionRequired, bitLockerPINRequired),
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionEnforcing, bitLockerPINRequired),
		ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionFailed, bitLockerPINRequired),
	)

	// The per-host profile status bucket is read from the maintained host_mdm_windows_profiles_status rollup.
	stmt := fmt.Sprintf(
		`
SELECT
    CASE COALESCE(hmwps.status, '')
    WHEN 'failed' THEN
        'failed'
    WHEN 'pending' THEN (
        CASE (%s)
        WHEN 'bitlocker_failed' THEN
            'failed'
        ELSE
            'pending'
        END)
    WHEN 'verifying' THEN (
        CASE (%s)
        WHEN 'bitlocker_failed' THEN
            'failed'
        WHEN 'bitlocker_pending' THEN
            'pending'
        WHEN 'bitlocker_action_required' THEN
            'pending'
        ELSE
            'verifying'
        END)
    WHEN 'verified' THEN (
        CASE (%s)
        WHEN 'bitlocker_failed' THEN
            'failed'
        WHEN 'bitlocker_pending' THEN
            'pending'
        WHEN 'bitlocker_action_required' THEN
            'pending'
        WHEN 'bitlocker_verifying' THEN
            'verifying'
        ELSE
            'verified'
        END)
    ELSE
        REPLACE((%s), 'bitlocker_', '')
    END as final_status,
    SUM(1) as count
FROM
    hosts h
    JOIN host_mdm hmdm ON h.id = hmdm.host_id
    JOIN mdm_windows_enrollments mwe ON h.uuid = mwe.host_uuid
    LEFT JOIN host_mdm_windows_profiles_status hmwps ON hmwps.host_uuid = h.uuid
    LEFT JOIN host_disk_encryption_keys hdek ON hdek.host_id = h.id
    LEFT JOIN host_disks hd ON hd.host_id = h.id
WHERE
    mwe.device_state = '%s' AND
    h.platform = 'windows' AND
    hmdm.is_server = 0 AND
    hmdm.enrolled = 1 AND `+hostIsWindowsMDMOwner+` AND
    %s
GROUP BY
    final_status`,
		bitlockerStatus,
		bitlockerStatus,
		bitlockerStatus,
		bitlockerStatus,
		microsoft_mdm.MDMDeviceStateEnrolled,
		teamFilter,
	)

	var counts []statusCounts
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &counts, stmt, args...); err != nil {
		return nil, err
	}
	return counts, nil
}

// GetMDMWindowsReconcileCursor returns the persisted host_uuid cursor
// used by the Windows MDM reconciliation cron to bound per-tick work.
// Returns "" if no cursor is set or if the underlying datastore does not
// support cursor persistence (the bare mysql.Datastore in unit tests
// returns "" here; the mysqlredis wrapper backs it with Redis).
//
// See ReconcileWindowsProfiles.
func (ds *Datastore) GetMDMWindowsReconcileCursor(_ context.Context) (string, error) {
	return "", nil
}

// SetMDMWindowsReconcileCursor persists the host_uuid cursor used by the
// Windows MDM reconciliation cron. The bare mysql.Datastore is a no-op
// here; the mysqlredis wrapper writes to Redis. See
// GetMDMWindowsReconcileCursor.
func (ds *Datastore) SetMDMWindowsReconcileCursor(_ context.Context, _ string) error {
	return nil
}

func (ds *Datastore) BulkUpsertMDMWindowsHostProfiles(ctx context.Context, payload []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
	if len(payload) == 0 {
		return nil
	}

	executeUpsertBatch := func(valuePart string, args []any) error {
		stmt := fmt.Sprintf(
			`
	    INSERT INTO host_mdm_windows_profiles (
	      profile_uuid,
	      host_uuid,
	      status,
	      operation_type,
	      detail,
	      command_uuid,
	      profile_name,
	      checksum
            )
            VALUES %s
	    ON DUPLICATE KEY UPDATE
              status = VALUES(status),
              operation_type = VALUES(operation_type),
              detail = VALUES(detail),
              profile_name = VALUES(profile_name),
              checksum = VALUES(checksum),
              command_uuid = VALUES(command_uuid)`,
			strings.TrimSuffix(valuePart, ","),
		)

		_, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
		return err
	}

	var (
		args       []any
		sb         strings.Builder
		batchCount int
	)

	const defaultBatchSize = 1000 // results in this times 9 placeholders
	batchSize := defaultBatchSize
	if ds.testUpsertMDMDesiredProfilesBatchSize > 0 {
		batchSize = ds.testUpsertMDMDesiredProfilesBatchSize
	}

	resetBatch := func() {
		batchCount = 0
		args = args[:0]
		sb.Reset()
	}

	for _, p := range payload {
		args = append(args, p.ProfileUUID, p.HostUUID, p.Status, p.OperationType, truncateMDMWindowsProfileDetail(p.Detail), p.CommandUUID, p.ProfileName, p.Checksum)
		sb.WriteString("(?, ?, ?, ?, ?, ?, ?, ?),")
		batchCount++

		if batchCount >= batchSize {
			if err := executeUpsertBatch(sb.String(), args); err != nil {
				return err
			}
			resetBatch()
		}
	}

	if batchCount > 0 {
		if err := executeUpsertBatch(sb.String(), args); err != nil {
			return err
		}
	}

	// Keep the per-host profile status rollup current for the affected hosts.
	hostUUIDs := make([]string, 0, len(payload))
	for _, p := range payload {
		hostUUIDs = append(hostUUIDs, p.HostUUID)
	}
	if err := updateWindowsProfilesStatusRollupDB(ctx, ds.writer(ctx), hostUUIDs, true); err != nil {
		return ctxerr.Wrap(ctx, err, "updating windows profiles status rollup after bulk upsert")
	}
	return nil
}

// GetExistingMDMWindowsProfileUUIDs returns a set of the given profile UUIDs
// that still exist in mdm_windows_configuration_profiles. The cron
// reconciler uses this just before upserting host_mdm_windows_profiles rows
// to skip profiles that an admin deleted between the initial list and the
// upsert; without this guard a <Delete> command could never be built later
// (SyncML is gone), leaving a zombie install row.
func (ds *Datastore) GetExistingMDMWindowsProfileUUIDs(ctx context.Context, profileUUIDs []string) (map[string]struct{}, error) {
	if len(profileUUIDs) == 0 {
		return map[string]struct{}{}, nil
	}
	stmt, args, err := sqlx.In(
		`SELECT profile_uuid FROM mdm_windows_configuration_profiles WHERE profile_uuid IN (?)`,
		profileUUIDs,
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building IN for existing Windows profile UUIDs")
	}
	var rows []string
	// Force a primary read: the guard exists to catch admin deletes that
	// happened seconds ago (between the cron's initial list and the upsert).
	// Replica lag could show a just-deleted profile as still present and
	// defeat the guard.
	ctx = ctxdb.RequirePrimary(ctx, true)
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting existing Windows profile UUIDs")
	}
	result := make(map[string]struct{}, len(rows))
	for _, u := range rows {
		result[u] = struct{}{}
	}
	return result, nil
}

// GetMDMWindowsProfilesContents returns the SyncML (and checksum) for the given profile UUIDs. Live profiles are looked up first; for
// any UUID not found live it falls back to the most recently retained version in mdm_windows_configuration_profiles_prior_content.
func (ds *Datastore) GetMDMWindowsProfilesContents(ctx context.Context, uuids []string) (map[string]fleet.MDMWindowsProfileContents, error) {
	if len(uuids) == 0 {
		return nil, nil
	}

	stmt := `
          SELECT profile_uuid, syncml, checksum
          FROM mdm_windows_configuration_profiles WHERE profile_uuid IN (?)
	`
	query, args, err := sqlx.In(stmt, uuids)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building in statement")
	}

	var profs []struct {
		ProfileUUID string `db:"profile_uuid"`
		SyncML      []byte `db:"syncml"`
		Checksum    []byte `db:"checksum"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &profs, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "running query")
	}

	results := make(map[string]fleet.MDMWindowsProfileContents, len(uuids))
	for _, p := range profs {
		results[p.ProfileUUID] = fleet.MDMWindowsProfileContents{
			SyncML:   p.SyncML,
			Checksum: p.Checksum,
		}
	}

	// Fall back to retained prior content for any UUID not found live (deleted profiles still being drained by the cron).
	var missing []string
	for _, u := range uuids {
		if _, ok := results[u]; !ok {
			missing = append(missing, u)
		}
	}
	if len(missing) > 0 {
		pcStmt, pcArgs, pcErr := sqlx.In(`
			SELECT profile_uuid, syncml, checksum
			FROM mdm_windows_configuration_profiles_prior_content
			WHERE profile_uuid IN (?)
			ORDER BY created_at ASC, checksum ASC`, missing)
		if pcErr != nil {
			return nil, ctxerr.Wrap(ctx, pcErr, "building in statement for prior-content contents")
		}
		var prior []struct {
			ProfileUUID string `db:"profile_uuid"`
			SyncML      []byte `db:"syncml"`
			Checksum    []byte `db:"checksum"`
		}
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &prior, pcStmt, pcArgs...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "running prior-content contents query")
		}
		for _, p := range prior {
			results[p.ProfileUUID] = fleet.MDMWindowsProfileContents{
				SyncML:   p.SyncML,
				Checksum: p.Checksum,
			}
		}
	}

	return results, nil
}

func (ds *Datastore) BulkDeleteMDMWindowsHostsConfigProfiles(ctx context.Context, profs []*fleet.MDMWindowsProfilePayload) error {
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		return ds.bulkDeleteMDMWindowsHostsConfigProfilesDB(ctx, tx, profs)
	})
}

func (ds *Datastore) bulkDeleteMDMWindowsHostsConfigProfilesDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	profs []*fleet.MDMWindowsProfilePayload,
) error {
	if len(profs) == 0 {
		return nil
	}

	executeDeleteBatch := func(valuePart string, args []any) error {
		stmt := fmt.Sprintf(`DELETE FROM host_mdm_windows_profiles WHERE (profile_uuid, host_uuid) IN (%s)`, strings.TrimSuffix(valuePart, ","))
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "error deleting host_mdm_windows_profiles")
		}
		return nil
	}

	var (
		args       []any
		sb         strings.Builder
		batchCount int
	)

	const defaultBatchSize = 1000 // results in this times 2 placeholders
	batchSize := defaultBatchSize
	if ds.testDeleteMDMProfilesBatchSize > 0 {
		batchSize = ds.testDeleteMDMProfilesBatchSize
	}

	resetBatch := func() {
		batchCount = 0
		args = args[:0]
		sb.Reset()
	}

	for _, p := range profs {
		args = append(args, p.ProfileUUID, p.HostUUID)
		sb.WriteString("(?, ?),")
		batchCount++

		if batchCount >= batchSize {
			if err := executeDeleteBatch(sb.String(), args); err != nil {
				return err
			}
			resetBatch()
		}
	}

	if batchCount > 0 {
		if err := executeDeleteBatch(sb.String(), args); err != nil {
			return err
		}
	}

	// Refresh the per-host profile status rollup for the hosts whose rows were deleted.
	hostUUIDs := make([]string, 0, len(profs))
	for _, p := range profs {
		hostUUIDs = append(hostUUIDs, p.HostUUID)
	}
	if err := updateWindowsProfilesStatusRollupDB(ctx, tx, hostUUIDs, false); err != nil {
		return ctxerr.Wrap(ctx, err, "updating windows profiles status rollup after bulk delete")
	}
	return nil
}

func (ds *Datastore) NewMDMWindowsConfigProfile(ctx context.Context, cp fleet.MDMWindowsConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMWindowsConfigProfile, error) {
	profileUUID := "w" + uuid.New().String()
	insertProfileStmt := `
INSERT INTO
    mdm_windows_configuration_profiles (profile_uuid, team_id, name, description, syncml, hidden, targets_bitlocker_csp, uploaded_at)
(SELECT ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP() FROM DUAL WHERE
	NOT EXISTS (
		SELECT 1 FROM mdm_apple_configuration_profiles WHERE name = ? AND team_id = ?
	) AND NOT EXISTS (
		SELECT 1 FROM mdm_apple_declarations WHERE name = ? AND team_id = ?
	) AND NOT EXISTS (
		SELECT 1 FROM mdm_android_configuration_profiles WHERE name = ? AND team_id = ?
	)
)`

	var teamID uint
	if cp.TeamID != nil {
		teamID = *cp.TeamID
	}

	err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		res, err := tx.ExecContext(ctx, insertProfileStmt, profileUUID, teamID, cp.Name, cp.Description, cp.SyncML, cp.Hidden, cp.TargetsBitLockerCSP, cp.Name, teamID, cp.Name, teamID, cp.Name, teamID)
		if err != nil {
			switch {
			case IsDuplicate(err):
				return &existsError{
					ResourceType: "MDMWindowsConfigProfile.Name",
					Identifier:   cp.Name,
					TeamID:       cp.TeamID,
				}
			default:
				return ctxerr.Wrap(ctx, err, "creating new windows mdm config profile")
			}
		}

		aff, _ := res.RowsAffected()
		if aff == 0 {
			return &existsError{
				ResourceType: "MDMWindowsConfigProfile.Name",
				Identifier:   cp.Name,
				TeamID:       cp.TeamID,
			}
		}

		labels := make([]fleet.ConfigurationProfileLabel, 0, len(cp.LabelsIncludeAll)+len(cp.LabelsIncludeAny)+len(cp.LabelsExcludeAny))
		for i := range cp.LabelsIncludeAll {
			cp.LabelsIncludeAll[i].ProfileUUID = profileUUID
			cp.LabelsIncludeAll[i].RequireAll = true
			cp.LabelsIncludeAll[i].Exclude = false
			labels = append(labels, cp.LabelsIncludeAll[i])
		}
		for i := range cp.LabelsIncludeAny {
			cp.LabelsIncludeAny[i].ProfileUUID = profileUUID
			cp.LabelsIncludeAny[i].RequireAll = false
			cp.LabelsIncludeAny[i].Exclude = false
			labels = append(labels, cp.LabelsIncludeAny[i])
		}
		for i := range cp.LabelsExcludeAny {
			cp.LabelsExcludeAny[i].ProfileUUID = profileUUID
			cp.LabelsExcludeAny[i].RequireAll = false
			cp.LabelsExcludeAny[i].Exclude = true
			labels = append(labels, cp.LabelsExcludeAny[i])
		}
		var profsWithoutLabel []string
		if len(labels) == 0 {
			profsWithoutLabel = append(profsWithoutLabel, profileUUID)
		}
		if _, err := batchSetProfileLabelAssociationsDB(ctx, tx, labels, profsWithoutLabel, "windows"); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting windows profile label associations")
		}

		// Save Fleet variables associated with this Windows profile
		if len(usesFleetVars) > 0 {
			profilesVarsToUpsert := []fleet.MDMProfileUUIDFleetVariables{
				{
					ProfileUUID:    profileUUID,
					FleetVariables: usesFleetVars,
				},
			}
			if _, err := batchSetProfileVariableAssociationsDB(ctx, tx, profilesVarsToUpsert, "windows", false); err != nil {
				return ctxerr.Wrap(ctx, err, "inserting windows profile variable associations")
			}
		}

		// An OS-update profile is tracked as the team's OS-update profile within
		// this transaction so it rolls back together on failure.
		if fleet.ProfileTargetsReservedLocURI(cp.SyncML, syncml.FleetOSUpdateTargetLocURI) {
			if err := trackWindowsUpdateConfigProfileDB(ctx, tx, teamID, profileUUID); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &fleet.MDMWindowsConfigProfile{
		ProfileUUID: profileUUID,
		Name:        cp.Name,
		Description: cp.Description,
		SyncML:      cp.SyncML,
		TeamID:      cp.TeamID,
		Hidden:      cp.Hidden,
	}, nil
}

// UpdateMDMWindowsConfigProfile updates an existing profile's contents (if
// cp.SyncML is non-empty), name and/or label targeting in place. The profile is
// keyed by cp.ProfileUUID, so a rename keeps the same row.
func (ds *Datastore) UpdateMDMWindowsConfigProfile(ctx context.Context, cp fleet.MDMWindowsConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMWindowsConfigProfile, error) {
	var teamID uint
	if cp.TeamID != nil {
		teamID = *cp.TeamID
	}

	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var existing struct {
			Name        string `db:"name"`
			Description string `db:"description"`
			SyncML      []byte `db:"syncml"`
			Hidden      bool   `db:"hidden"`
		}
		err := sqlx.GetContext(ctx, tx, &existing,
			`SELECT name, description, syncml, hidden FROM mdm_windows_configuration_profiles WHERE profile_uuid = ?`, cp.ProfileUUID)
		if err != nil {
			if err == sql.ErrNoRows {
				return ctxerr.Wrap(ctx, notFound("MDMWindowsProfile").WithName(cp.ProfileUUID))
			}
			return ctxerr.Wrap(ctx, err, "get existing windows config profile")
		}
		if cp.Name == "" {
			cp.Name = existing.Name
		}
		if len(cp.SyncML) > 0 {
			contentChanged := !bytes.Equal(existing.SyncML, cp.SyncML)
			nameChanged := existing.Name != cp.Name

			// Retain the outgoing version before overwriting it so the
			// profile-manager cron can build <Delete> commands for LocURIs the
			// new content drops (same guarantee as the upsert and batch edit
			// paths).
			if contentChanged {
				if err := ds.retainWindowsProfilePriorContentDB(ctx, tx, []string{cp.ProfileUUID}); err != nil {
					return ctxerr.Wrap(ctx, err, "retaining prior content for updated profile")
				}
			}

			// Only new contents count as a new upload, so a rename doesn't
			// re-send the profile.
			const setClause = `UPDATE mdm_windows_configuration_profiles
SET syncml = ?, name = ?, description = ?, hidden = ?, targets_bitlocker_csp = ?, uploaded_at = IF(?, CURRENT_TIMESTAMP(), uploaded_at)
WHERE profile_uuid = ?`

			stmt := setClause
			args := []any{cp.SyncML, cp.Name, cp.Description, cp.Hidden, cp.TargetsBitLockerCSP, contentChanged, cp.ProfileUUID}
			if nameChanged {
				guard, guardArgs := profileRenameGuard(windowsProfileNameTables.profileTable, cp.Name, teamID)
				stmt += guard
				args = append(args, guardArgs...)
			}

			res, err := tx.ExecContext(ctx, stmt, args...)
			if err != nil {
				switch {
				case IsDuplicate(err):
					// Another Windows profile in the team already holds the name.
					return ctxerr.Wrap(ctx, &existsError{
						ResourceType: "MDMWindowsConfigProfile.Name",
						Identifier:   cp.Name,
						TeamID:       cp.TeamID,
					})
				default:
					return ctxerr.Wrap(ctx, err, "updating windows mdm config profile contents")
				}
			}
			if aff, _ := res.RowsAffected(); aff == 0 {
				if nameChanged {
					// Nothing matched. Either the NOT EXISTS guard blocked the
					// rename, or another transaction deleted the profile after
					// this one read it: the SELECT at the top of this transaction
					// is a non-locking read, so it doesn't hold the row.
					var stillExists bool
					if err := sqlx.GetContext(ctx, tx, &stillExists,
						`SELECT EXISTS (SELECT 1 FROM mdm_windows_configuration_profiles WHERE profile_uuid = ?)`,
						cp.ProfileUUID); err != nil {
						return ctxerr.Wrap(ctx, err, "checking windows config profile after blocked update")
					}
					if stillExists {
						return ctxerr.Wrap(ctx, &existsError{
							ResourceType: "MDMWindowsConfigProfile.Name",
							Identifier:   cp.Name,
							TeamID:       cp.TeamID,
						})
					}
				}
				return ctxerr.Wrap(ctx, notFound("MDMWindowsProfile").WithName(cp.ProfileUUID))
			}

			// Track/untrack the team's OS-update profile in the same transaction
			// so it rolls back with the update. Untracking matters: a profile
			// edited away from OS-update content must stop blocking the team's
			// OS updates setting.
			if bytes.Contains(cp.SyncML, []byte(syncml.FleetOSUpdateTargetLocURI)) {
				if err := trackWindowsUpdateConfigProfileDB(ctx, tx, teamID, cp.ProfileUUID); err != nil {
					return err
				}
			} else if err := untrackWindowsUpdateConfigProfileDB(ctx, tx, cp.ProfileUUID); err != nil {
				return err
			}

			// Reset variable associations only on a content update, but then
			// unconditionally, so an edit that removes the profile's last Fleet
			// variable still clears the stale association. A labels-only update
			// must leave them alone or variable-driven resends would break.
			if _, err := batchSetProfileVariableAssociationsDB(ctx, tx, []fleet.MDMProfileUUIDFleetVariables{
				{ProfileUUID: cp.ProfileUUID, FleetVariables: usesFleetVars},
			}, "windows", false); err != nil {
				return ctxerr.Wrap(ctx, err, "updating windows profile variable associations")
			}
		} else if existing.Name != cp.Name || existing.Description != cp.Description || existing.Hidden != cp.Hidden {
			// Name, description and hidden are not part of the checksum, so they
			// are written without touching uploaded_at.
			stmt := `UPDATE mdm_windows_configuration_profiles SET name = ?, description = ?, hidden = ? WHERE profile_uuid = ?`
			args := []any{cp.Name, cp.Description, cp.Hidden, cp.ProfileUUID}
			nameChanged := existing.Name != cp.Name
			if nameChanged {
				guard, guardArgs := profileRenameGuard(windowsProfileNameTables.profileTable, cp.Name, teamID)
				stmt += guard
				args = append(args, guardArgs...)
			}
			res, err := tx.ExecContext(ctx, stmt, args...)
			if err != nil {
				if IsDuplicate(err) {
					return ctxerr.Wrap(ctx, &existsError{
						ResourceType: "MDMWindowsConfigProfile.Name",
						Identifier:   cp.Name,
						TeamID:       cp.TeamID,
					})
				}
				return ctxerr.Wrap(ctx, err, "updating windows mdm config profile metadata")
			}
			// A rename blocked by the NOT EXISTS guard matches no row; the
			// profile itself existed at the SELECT above.
			if aff, _ := res.RowsAffected(); aff == 0 {
				if nameChanged {
					return ctxerr.Wrap(ctx, &existsError{
						ResourceType: "MDMWindowsConfigProfile.Name",
						Identifier:   cp.Name,
						TeamID:       cp.TeamID,
					})
				}
				return ctxerr.Wrap(ctx, notFound("MDMWindowsProfile").WithName(cp.ProfileUUID))
			}
		}

		labels := make([]fleet.ConfigurationProfileLabel, 0, len(cp.LabelsIncludeAll)+len(cp.LabelsIncludeAny)+len(cp.LabelsExcludeAny))
		for i := range cp.LabelsIncludeAll {
			cp.LabelsIncludeAll[i].ProfileUUID = cp.ProfileUUID
			cp.LabelsIncludeAll[i].RequireAll = true
			cp.LabelsIncludeAll[i].Exclude = false
			labels = append(labels, cp.LabelsIncludeAll[i])
		}
		for i := range cp.LabelsIncludeAny {
			cp.LabelsIncludeAny[i].ProfileUUID = cp.ProfileUUID
			cp.LabelsIncludeAny[i].RequireAll = false
			cp.LabelsIncludeAny[i].Exclude = false
			labels = append(labels, cp.LabelsIncludeAny[i])
		}
		for i := range cp.LabelsExcludeAny {
			cp.LabelsExcludeAny[i].ProfileUUID = cp.ProfileUUID
			cp.LabelsExcludeAny[i].RequireAll = false
			cp.LabelsExcludeAny[i].Exclude = true
			labels = append(labels, cp.LabelsExcludeAny[i])
		}
		var profsWithoutLabel []string
		if len(labels) == 0 {
			profsWithoutLabel = append(profsWithoutLabel, cp.ProfileUUID)
		}
		if _, err := batchSetProfileLabelAssociationsDB(ctx, tx, labels, profsWithoutLabel, "windows"); err != nil {
			return ctxerr.Wrap(ctx, err, "updating windows profile label associations")
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	updated, err := ds.GetMDMWindowsConfigProfile(ctxdb.RequirePrimary(ctx, true), cp.ProfileUUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get updated windows config profile")
	}
	return updated, nil
}

func (ds *Datastore) SetOrUpdateMDMWindowsConfigProfile(ctx context.Context, cp fleet.MDMWindowsConfigProfile) error {
	profileUUID := fleet.MDMWindowsProfileUUIDPrefix + uuid.New().String()
	stmt := `
INSERT INTO
	mdm_windows_configuration_profiles (profile_uuid, team_id, name, syncml, uploaded_at)
(SELECT ?, ?, ?, ?, CURRENT_TIMESTAMP() FROM DUAL WHERE
	NOT EXISTS (
		SELECT 1 FROM mdm_apple_configuration_profiles WHERE name = ? AND team_id = ?
	) AND NOT EXISTS (
		SELECT 1 FROM mdm_apple_declarations WHERE name = ? AND team_id = ?
	) AND NOT EXISTS (
		SELECT 1 FROM mdm_android_configuration_profiles WHERE name = ? AND team_id = ?
	)
)
ON DUPLICATE KEY UPDATE
	uploaded_at = IF(syncml = VALUES(syncml), uploaded_at, CURRENT_TIMESTAMP()),
	syncml = VALUES(syncml)
`

	var teamID uint
	if cp.TeamID != nil {
		teamID = *cp.TeamID
	}

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// For an existing profile whose content is changing, retain the outgoing version before the upsert overwrites it, so the
		// profile-manager cron can build <Delete> commands for LocURIs the new content drops (the same guarantee as
		// batchSetMDMWindowsProfilesDB's edit path). Reserved profiles updated through this method (e.g. Windows OS updates) are
		// delivered and reconciled like any other profile, so they need the same retention.
		var existing struct {
			ProfileUUID string `db:"profile_uuid"`
			SyncML      []byte `db:"syncml"`
		}
		err := sqlx.GetContext(ctx, tx, &existing,
			`SELECT profile_uuid, syncml FROM mdm_windows_configuration_profiles WHERE team_id = ? AND name = ?`, teamID, cp.Name)
		switch {
		case err == nil:
			if !bytes.Equal(existing.SyncML, cp.SyncML) {
				if err := ds.retainWindowsProfilePriorContentDB(ctx, tx, []string{existing.ProfileUUID}); err != nil {
					return ctxerr.Wrap(ctx, err, "retaining prior content for updated profile")
				}
			}
		case errors.Is(err, sql.ErrNoRows):
			// new profile, nothing to retain
		default:
			return ctxerr.Wrap(ctx, err, "loading existing windows profile before upsert")
		}

		res, err := tx.ExecContext(ctx, stmt, profileUUID, teamID, cp.Name, cp.SyncML, cp.Name, teamID, cp.Name, teamID, cp.Name, teamID)
		if err != nil {
			switch {
			case IsDuplicate(err):
				return &existsError{
					ResourceType: "MDMWindowsConfigProfile.Name",
					Identifier:   cp.Name,
					TeamID:       cp.TeamID,
				}
			default:
				return ctxerr.Wrap(ctx, err, "creating new windows mdm config profile")
			}
		}

		aff, _ := res.RowsAffected()
		if aff == 0 {
			return &existsError{
				ResourceType: "MDMWindowsConfigProfile.Name",
				Identifier:   cp.Name,
				TeamID:       cp.TeamID,
			}
		}

		return nil
	})
}

// batchSetMDMWindowsProfilesDB must be called from inside a transaction.
func (ds *Datastore) batchSetMDMWindowsProfilesDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	tmID *uint,
	profiles []*fleet.MDMWindowsConfigProfile,
	profilesVariablesByIdentifier []fleet.MDMProfileIdentifierFleetVariables,
) (updatedDB bool, rollupHostUUIDs []string, err error) {
	const loadExistingProfiles = `
SELECT
  name,
  profile_uuid,
  syncml
FROM
  mdm_windows_configuration_profiles
WHERE
  team_id = ? AND
  name IN (?)
`

	const deleteProfilesNotInList = `
DELETE FROM
  mdm_windows_configuration_profiles
WHERE
  team_id = ? AND
  name NOT IN (?)
`

	const loadToBeDeletedProfilesNotInList = `
SELECT
	profile_uuid
FROM
	mdm_windows_configuration_profiles
WHERE
	team_id = ? AND
	name NOT IN (?)
`

	const deleteAllProfilesForTeam = `
DELETE FROM
  mdm_windows_configuration_profiles
WHERE
  team_id = ?
`

	const loadToBeDeletedProfiles = `
SELECT
	profile_uuid
FROM
	mdm_windows_configuration_profiles
WHERE
	team_id = ?
`

	// For Windows profiles, if team_id and name are the same, we do an update. Otherwise, we do an insert.
	const insertNewOrEditedProfile = `
INSERT INTO
  mdm_windows_configuration_profiles (
    profile_uuid, team_id, name, description, syncml, hidden, targets_bitlocker_csp, uploaded_at
  )
VALUES
  -- see https://stackoverflow.com/a/51393124/1094941
  ( CONCAT('` + fleet.MDMWindowsProfileUUIDPrefix + `', CONVERT(UUID() USING utf8mb4)), ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP() )
ON DUPLICATE KEY UPDATE
  uploaded_at = IF(syncml = VALUES(syncml) AND name = VALUES(name), uploaded_at, CURRENT_TIMESTAMP()),
  name = VALUES(name),
  description = VALUES(description),
  syncml = VALUES(syncml),
  hidden = VALUES(hidden),
  targets_bitlocker_csp = VALUES(targets_bitlocker_csp)
`

	// use a profile team id of 0 if no-team
	var profTeamID uint
	if tmID != nil {
		profTeamID = *tmID
	}

	// build a list of names for the incoming profiles, will keep the
	// existing ones if there's a match and no change
	incomingNames := make([]string, len(profiles))
	// at the same time, index the incoming profiles keyed by name for ease
	// or processing
	incomingProfs := make(map[string]*fleet.MDMWindowsConfigProfile, len(profiles))
	for i, p := range profiles {
		incomingNames[i] = p.Name
		incomingProfs[p.Name] = p
	}

	var existingProfiles []*fleet.MDMWindowsConfigProfile

	if len(incomingNames) > 0 {
		// load existing profiles that match the incoming profiles by name
		stmt, args, err := sqlx.In(loadExistingProfiles, profTeamID, incomingNames)
		if err != nil {
			return false, nil, ctxerr.Wrap(ctx, err, "build query to load existing profiles")
		}
		if err := sqlx.SelectContext(ctx, tx, &existingProfiles, stmt, args...); err != nil {
			return false, nil, ctxerr.Wrap(ctx, err, "load existing profiles")
		}
	}

	// figure out if we need to delete any profiles
	keepNames := make([]string, 0, len(incomingNames))
	for _, p := range existingProfiles {
		if newP := incomingProfs[p.Name]; newP != nil {
			keepNames = append(keepNames, p.Name)
		}
	}
	for n := range mdm.FleetReservedProfileNames() {
		if _, ok := incomingProfs[n]; !ok {
			// always keep reserved profiles even if they're not incoming
			keepNames = append(keepNames, n)
		}
	}

	// Identify, read SyncML for, delete, and handle host cleanup for obsolete
	// profiles in a single sequential flow.
	var (
		stmt                string
		args                []any
		result              sql.Result
		deletedProfileUUIDs []string
	)

	// Step 1: Load UUIDs of profiles to be deleted.
	if len(keepNames) > 0 {
		stmt, args, err = sqlx.In(loadToBeDeletedProfilesNotInList, profTeamID, keepNames)
		if err != nil {
			return false, nil, ctxerr.Wrap(ctx, err, "build statement to load obsolete profiles")
		}
	} else {
		stmt, args = loadToBeDeletedProfiles, []any{profTeamID}
	}
	if err = sqlx.SelectContext(ctx, tx, &deletedProfileUUIDs, stmt, args...); err != nil {
		return false, nil, ctxerr.Wrap(ctx, err, "load obsolete profiles")
	}

	// Step 2: Retain the content of profiles being deleted so the profile-manager cron can build <Delete> commands after the
	// definition rows are gone. Must run before Step 3 deletes the definitions.
	if len(deletedProfileUUIDs) > 0 {
		if err := ds.retainWindowsProfilePriorContentDB(ctx, tx, deletedProfileUUIDs); err != nil {
			return false, nil, ctxerr.Wrap(ctx, err, "retain deleted profiles for async removal")
		}
		if err := snapshotProfileNamesForDeletionDB(ctx, tx, windowsProfileNameTables, "p.profile_uuid IN (?)", deletedProfileUUIDs); err != nil {
			return false, nil, err
		}
	}

	// Step 3: Delete the config profile rows.
	if len(keepNames) > 0 {
		stmt, args, err = sqlx.In(deleteProfilesNotInList, profTeamID, keepNames)
		if err != nil {
			return false, nil, ctxerr.Wrap(ctx, err, "build statement to delete obsolete profiles")
		}
	} else {
		stmt, args = deleteAllProfilesForTeam, []any{profTeamID}
	}
	if result, err = tx.ExecContext(ctx, stmt, args...); err != nil {
		if isMySQLForeignKey(err) {
			if strings.Contains(err.Error(), "fk_policies_resend_windows_profile") {
				return false, nil, ctxerr.Wrap(ctx, &fleet.ConflictError{Message: "Couldn't delete. Policy automations use one or more of the profiles being deleted. Please disable policy automations for the profiles being deleted and try again."})
			}
		}
		return false, nil, ctxerr.Wrap(ctx, err, "delete obsolete profiles")
	}
	rows, _ := result.RowsAffected()
	updatedDB = rows > 0

	// Step 4: Clean up host-profile rows for deleted profiles (terminal removes + never-sent installs). The actual <Delete>
	// commands for already-delivered profiles are issued asynchronously by the profile-manager cron from the retained content.
	// The affected hosts' rollup refresh is returned to the transaction owner for post-commit async dispatch (its size scales
	// with the fleet).
	if len(deletedProfileUUIDs) > 0 {
		hosts, err := ds.cancelWindowsHostInstallsForDeletedMDMProfiles(ctx, tx, deletedProfileUUIDs)
		if err != nil {
			return false, nil, ctxerr.Wrap(ctx, err, "cancel installs of deleted profiles")
		}
		rollupHostUUIDs = hosts
	}

	// For profiles being updated (same name, different content), retain the OUTGOING version's content before the upsert below
	// overwrites it. A re-install only Replaces/Adds the new content; it never reverts a LocURI the edit dropped, so the device must
	// receive a <Delete> for each removed LocURI. The profile-manager cron, when it re-installs the modified profile, diffs this
	// retained prior version against the new content and enqueues the <Delete> commands asynchronously in its bounded batches, with
	// per-host LocURI protection. This reuses the same retention table and async path as profile deletion.
	//
	// This is an edge case (most edits change values, not remove LocURIs), and the reverts are best-effort, not surfaced in the UI/API.
	var editedProfileUUIDs []string
	for _, existing := range existingProfiles {
		if incoming := incomingProfs[existing.Name]; incoming != nil && !bytes.Equal(existing.SyncML, incoming.SyncML) {
			editedProfileUUIDs = append(editedProfileUUIDs, existing.ProfileUUID)
		}
	}
	if err := ds.retainWindowsProfilePriorContentDB(ctx, tx, editedProfileUUIDs); err != nil {
		return false, nil, ctxerr.Wrap(ctx, err, "retaining prior content for edited profiles")
	}

	// insert the new profiles and the ones that have changed
	for _, p := range incomingProfs {
		if result, err = tx.ExecContext(ctx, insertNewOrEditedProfile, profTeamID, p.Name, p.Description,
			p.SyncML, p.Hidden, p.TargetsBitLockerCSP); err != nil {
			return false, nil, ctxerr.Wrapf(ctx, err, "insert new/edited profile with name %q", p.Name)
		}
		updatedDB = updatedDB || insertOnDuplicateDidInsertOrUpdate(result)
	}

	var mappedIncomingProfiles []*BatchSetAssociationIncomingProfile
	for _, p := range profiles {
		mappedIncomingProfiles = append(mappedIncomingProfiles, &BatchSetAssociationIncomingProfile{
			Name:             p.Name,
			ProfileUUID:      p.ProfileUUID,
			LabelsIncludeAll: p.LabelsIncludeAll,
			LabelsIncludeAny: p.LabelsIncludeAny,
			LabelsExcludeAny: p.LabelsExcludeAny,
		})
	}

	updatedLabels, err := ds.batchSetLabelAndVariableAssociations(ctx, tx, "windows", tmID, mappedIncomingProfiles, profilesVariablesByIdentifier)
	if err != nil {
		return false, nil, ctxerr.Wrap(ctx, err, "setting labels and variable associations")
	}

	return updatedDB || updatedLabels, rollupHostUUIDs, nil
}

func (ds *Datastore) GetHostMDMWindowsProfiles(ctx context.Context, hostUUID string) ([]fleet.HostMDMWindowsProfile, error) {
	stmt := fmt.Sprintf(
		`
SELECT
	hmwp.profile_uuid,
	-- the live profile is the source of truth for the name; hmwp.profile_name is a
	-- denormalized copy that only answers once the profile row is gone (deleted
	-- profiles keep their host rows so the removal can still be tracked).
	COALESCE(mwcp.name, hmwp.profile_name) AS name,
	-- internally, a NULL status implies that the cron needs to pick up
	-- this profile, for the user that difference doesn't exist, the
	-- profile is effectively pending. This is consistent with all our
	-- aggregation functions.
	COALESCE(hmwp.status, '%s') AS status,
	COALESCE(hmwp.operation_type, '') AS operation_type,
	COALESCE(hmwp.detail, '') AS detail,
	hmwp.command_uuid,
	COALESCE(mwcp.hidden, FALSE) AS hidden
FROM
	host_mdm_windows_profiles hmwp
	LEFT JOIN mdm_windows_configuration_profiles mwcp ON mwcp.profile_uuid = hmwp.profile_uuid
WHERE
-- the Fleet-reserved filter reads the stored copy, not the resolved name: reserved
-- profiles are Fleet-managed and can't be renamed, so the two always agree, and the
-- stored copy keeps working once a reserved profile has been deleted.
hmwp.host_uuid = ? AND hmwp.profile_name NOT IN(?) AND NOT (hmwp.operation_type = '%s' AND COALESCE(hmwp.status, '%s') IN('%s', '%s'))`,
		fleet.MDMDeliveryPending,
		fleet.MDMOperationTypeRemove,
		fleet.MDMDeliveryPending,
		fleet.MDMDeliveryVerifying,
		fleet.MDMDeliveryVerified,
	)

	// The Fleetd enroll secret profile stays listed, because resending it from the host is how an admin recovers the host.
	stmt, args, err := sqlx.In(stmt, hostUUID, []string{mdm.FleetWindowsOSUpdatesProfileName})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building in statement")
	}

	var profiles []fleet.HostMDMWindowsProfile
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &profiles, stmt, args...); err != nil {
		return nil, err
	}
	return profiles, nil
}

// windowsRemoteWipeLocURIPattern matches any RemoteWipe CSP command, including one sent with POST /commands/run, which also
// accepts the LocURI without a leading "./" (see fleet.LocURITargetsReservedNode).
var windowsRemoteWipeLocURIPattern = "%" + strings.TrimPrefix(syncml.FleetRemoteWipeTargetLocURI, "/") + "/%"

// windowsHostsWithPendingRemoteWipeDB returns which of the hosts have a RemoteWipe command their device hasn't acknowledged.
func windowsHostsWithPendingRemoteWipeDB(ctx context.Context, q sqlx.QueryerContext, hostUUIDs []string) (map[string]struct{}, error) {
	pending := make(map[string]struct{})
	hostUUIDs = withoutEmptyWindowsMDMIdentifiers(hostUUIDs)
	if len(hostUUIDs) == 0 {
		return pending, nil
	}
	stmt, args, err := sqlx.In(`
		SELECT DISTINCT mwe.host_uuid
		FROM windows_mdm_command_queue wmcq
		JOIN mdm_windows_enrollments mwe ON mwe.id = wmcq.enrollment_id
		JOIN windows_mdm_commands wmc ON wmc.command_uuid = wmcq.command_uuid
		WHERE mwe.host_uuid IN (?) AND wmcq.acked_at IS NULL AND wmc.target_loc_uri LIKE ?`,
		hostUUIDs, windowsRemoteWipeLocURIPattern)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build pending RemoteWipe query")
	}
	var uuids []string
	if err := sqlx.SelectContext(ctx, q, &uuids, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select hosts with pending RemoteWipe")
	}
	for _, u := range uuids {
		pending[u] = struct{}{}
	}
	return pending, nil
}

// WipeHostViaWindowsMDM queues a RemoteWipe command (a wipe or a reset) and points host_mdm_actions.wipe_ref at it. Behind
// an acknowledged reset a wipe is only queued: wipe_ref stays on the reset, which the re-enrollment check relies on. Windows
// restarts in a loop when it gets two RemoteWipe commands together, so it refuses one while another is unacknowledged.
func (ds *Datastore) WipeHostViaWindowsMDM(ctx context.Context, host *fleet.Host, cmd *fleet.MDMWindowsCommand) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var currentRef struct {
			CommandUUID  string `db:"command_uuid"`
			TargetLocURI string `db:"target_loc_uri"`
		}
		err := sqlx.GetContext(ctx, tx, &currentRef, `
			SELECT wmc.command_uuid, wmc.target_loc_uri
			FROM host_mdm_actions hma
			JOIN windows_mdm_commands wmc ON wmc.command_uuid = hma.wipe_ref
			WHERE hma.host_id = ?
			FOR UPDATE`, host.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ctxerr.Wrap(ctx, err, "load current wipe command")
		}

		keepWipeRef := false
		isWipe := cmd.TargetLocURI == fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipeProtected)
		if isWipe && currentRef.TargetLocURI == fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipePersistProvisionedData) {
			res, err := tx.ExecContext(ctx,
				`DELETE FROM windows_mdm_command_queue WHERE command_uuid = ? AND acked_at IS NULL`, currentRef.CommandUUID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "drop pending reset command")
			}
			dropped, err := res.RowsAffected()
			if err != nil {
				return ctxerr.Wrap(ctx, err, "rows affected dropping pending reset command")
			}
			if dropped == 0 {
				// Nothing pending: either the host acknowledged the reset, or its enrollment (and queue) is gone.
				if err := sqlx.GetContext(ctx, tx, &keepWipeRef, `
					SELECT EXISTS (
						SELECT 1 FROM windows_mdm_command_results WHERE command_uuid = ? AND status_code LIKE '2%'
					)`,
					currentRef.CommandUUID); err != nil {
					return ctxerr.Wrap(ctx, err, "check for acknowledged reset")
				}
			}
		}

		remoteWipePending, err := windowsHostsWithPendingRemoteWipeDB(ctx, tx, []string{host.UUID})
		if err != nil {
			return err
		}
		if _, ok := remoteWipePending[host.UUID]; ok {
			return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id",
				"Host has pending wipe request. The host will be wiped when it comes online."))
		}

		if err := ds.mdmWindowsInsertCommandForHostUUIDsDB(ctx, tx, []string{host.UUID}, cmd); err != nil {
			return err
		}
		if keepWipeRef {
			return nil
		}

		stmt := `
			INSERT INTO host_mdm_actions (
				host_id,
				wipe_ref,
				fleet_platform
			)
			VALUES (?, ?, ?)
			ON DUPLICATE KEY UPDATE
				wipe_ref   = VALUES(wipe_ref)`

		if _, err := tx.ExecContext(ctx, stmt, host.ID, cmd.CommandUUID, host.FleetPlatform()); err != nil {
			return ctxerr.Wrap(ctx, err, "modifying host_mdm_actions for wipe_ref")
		}

		return nil
	})
}

// retrackReplacedWindowsResetDB handles a reset acknowledged for the first time after a wipe replaced it: the device had the
// reset, so it is tracked again and the wipe, if it has no result yet, waits behind it as when it is requested after the
// acknowledgment.
func retrackReplacedWindowsResetDB(ctx context.Context, tx sqlx.ExtContext, hostUUID, resetCmdUUID string) (int64, error) {
	res, err := tx.ExecContext(ctx, `
		UPDATE host_mdm_actions hma
		JOIN hosts h ON h.id = hma.host_id
		JOIN windows_mdm_commands wipe ON wipe.command_uuid = hma.wipe_ref
		JOIN windows_mdm_commands reset ON reset.command_uuid = ?
		SET hma.wipe_ref = reset.command_uuid
		WHERE h.uuid = ? AND wipe.target_loc_uri = ? AND wipe.id > reset.id
			AND NOT EXISTS (SELECT 1 FROM windows_mdm_command_results wmcr WHERE wmcr.command_uuid = wipe.command_uuid)`,
		resetCmdUUID, hostUUID, fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipeProtected))
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "track acknowledged reset again")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "rows affected tracking acknowledged reset again")
	}
	return n, nil
}

// MDMWindowsFailInterruptedReset runs at the start of an MDM session. A completed reset removes the enrollment from the
// device, so a session from the enrollment that acknowledged the reset means Windows rolled the reset back.
func (ds *Datastore) MDMWindowsFailInterruptedReset(ctx context.Context, enrollmentID, hostID uint) (bool, error) {
	// Every session runs this, so check on the replica first. The ack is at least the restart window old.
	var resetCmdUUID string
	err := sqlx.GetContext(ctx, ds.reader(ctx), &resetCmdUUID, `
		SELECT hma.wipe_ref
		FROM host_mdm_actions hma
		JOIN windows_mdm_commands wmc ON wmc.command_uuid = hma.wipe_ref
		JOIN windows_mdm_command_results wmcr ON wmcr.command_uuid = hma.wipe_ref AND wmcr.enrollment_id = ?
		WHERE hma.host_id = ? AND wmc.target_loc_uri = ? AND wmcr.status_code LIKE '2%'
			AND wmcr.created_at <= NOW() - INTERVAL ? SECOND`,
		enrollmentID, hostID, fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipePersistProvisionedData),
		int(fleet.WindowsResetRestartWindow.Seconds()))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, ctxerr.Wrap(ctx, err, "check for acknowledged reset")
	}

	var failed bool
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		failed = false
		// Locked first, as WipeHostViaWindowsMDM does, so a wipe queued at the same time is either seen below or queued after
		// the update.
		var wipeRef sql.NullString
		err := sqlx.GetContext(ctx, tx, &wipeRef, `SELECT wipe_ref FROM host_mdm_actions WHERE host_id = ? FOR UPDATE`, hostID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ctxerr.Wrap(ctx, err, "lock host_mdm_actions for interrupted reset")
		}
		if wipeRef.String != resetCmdUUID {
			return nil
		}
		// The replica decided the acknowledgment is older than the restart window; confirm it on the primary.
		var interrupted bool
		if err := sqlx.GetContext(ctx, tx, &interrupted, `
			SELECT EXISTS (
				SELECT 1 FROM windows_mdm_command_results
				WHERE command_uuid = ? AND enrollment_id = ? AND status_code LIKE '2%' AND created_at <= NOW() - INTERVAL ? SECOND
			)`, resetCmdUUID, enrollmentID, int(fleet.WindowsResetRestartWindow.Seconds())); err != nil {
			return ctxerr.Wrap(ctx, err, "recheck acknowledged reset age")
		}
		if !interrupted {
			return nil
		}

		// Delivered or not: the device may have picked the wipe up in a session inside the restart window.
		var queuedWipe sql.NullString
		err = sqlx.GetContext(ctx, tx, &queuedWipe, `
			SELECT wmc.command_uuid
			FROM windows_mdm_command_queue wmcq
			JOIN windows_mdm_commands wmc ON wmc.command_uuid = wmcq.command_uuid
			WHERE wmcq.enrollment_id = ? AND wmc.target_loc_uri LIKE ?
				AND wmc.id > (SELECT id FROM windows_mdm_commands WHERE command_uuid = ?)
			ORDER BY wmc.id DESC
			LIMIT 1`, enrollmentID, windowsRemoteWipeLocURIPattern, resetCmdUUID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ctxerr.Wrap(ctx, err, "load wipe queued behind reset")
		}
		res, err := tx.ExecContext(ctx, `UPDATE host_mdm_actions SET wipe_ref = ? WHERE host_id = ? AND wipe_ref = ?`,
			queuedWipe, hostID, resetCmdUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "clear interrupted reset")
		}
		n, err := res.RowsAffected()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "rows affected clearing interrupted reset")
		}
		failed = n > 0
		return nil
	})
	return failed, err
}

// MDMWindowsRemoteWipeInProgress reports whether the enrollment's device acknowledged a RemoteWipe it may still be acting on:
// within the restart window, or a reset that the session-start check hasn't found interrupted yet.
func (ds *Datastore) MDMWindowsRemoteWipeInProgress(ctx context.Context, enrollmentID, hostID uint) (bool, error) {
	// On the primary: the device can acknowledge the RemoteWipe earlier in the same request.
	var inProgress bool
	err := sqlx.GetContext(ctx, ds.writer(ctx), &inProgress, `
		SELECT EXISTS (
			SELECT 1
			FROM windows_mdm_command_results wmcr
			JOIN windows_mdm_commands wmc ON wmc.command_uuid = wmcr.command_uuid
			WHERE wmcr.enrollment_id = ? AND wmc.target_loc_uri LIKE ? AND wmcr.status_code LIKE '2%' AND (
				wmcr.created_at > NOW() - INTERVAL ? SECOND OR (
					wmc.target_loc_uri = ? AND
					EXISTS (SELECT 1 FROM host_mdm_actions hma WHERE hma.host_id = ? AND hma.wipe_ref = wmc.command_uuid)
				)
			)
		)`,
		enrollmentID, windowsRemoteWipeLocURIPattern, int(fleet.WindowsResetRestartWindow.Seconds()),
		fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipePersistProvisionedData), hostID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "check for RemoteWipe in progress")
	}
	return inProgress, nil
}

// GetWindowsHostMDMCertificateProfile returns the certificate profile backing a SCEP proxy identifier. Only profiles being
// installed are returned.
func (ds *Datastore) GetWindowsHostMDMCertificateProfile(ctx context.Context, hostUUID string,
	profileUUID string, caName string,
) (*fleet.HostMDMCertificateProfile, error) {
	stmt := `
	SELECT
		hmwp.host_uuid,
		hmwp.profile_uuid,
		hmwp.status,
		hmwp.command_uuid,
		hmmc.challenge_retrieved_at,
		hmmc.not_valid_before,
		hmmc.not_valid_after,
		hmmc.type,
		hmmc.ca_name,
		hmmc.serial
	FROM
		host_mdm_windows_profiles hmwp
	JOIN host_mdm_managed_certificates hmmc
		ON hmwp.host_uuid = hmmc.host_uuid AND hmwp.profile_uuid = hmmc.profile_uuid
	WHERE
		hmmc.host_uuid = ? AND hmmc.profile_uuid = ? AND hmmc.ca_name = ? AND hmwp.operation_type = ?`
	var profile fleet.HostMDMCertificateProfile
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &profile, stmt, hostUUID, profileUUID, caName,
		fleet.MDMOperationTypeInstall); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &profile, nil
}

func (ds *Datastore) GetWindowsMDMCommandsForResending(ctx context.Context, enrollmentID uint, failedCommandIds []string) ([]*fleet.MDMWindowsCommand, error) {
	if len(failedCommandIds) == 0 {
		return []*fleet.MDMWindowsCommand{}, nil
	}

	stmt := `SELECT wmc.command_uuid, wmc.raw_command, wmc.target_loc_uri, wmc.created_at, wmc.updated_at
		FROM windows_mdm_commands wmc INNER JOIN windows_mdm_command_queue wmcq ON wmcq.enrollment_id = ? AND wmcq.command_uuid = wmc.command_uuid WHERE`

	args := []any{enrollmentID}
	for idx, commandId := range failedCommandIds {
		if commandId == "" {
			continue
		}

		stmt += " wmc.raw_command LIKE ? OR "
		args = append(args, "%<CmdID>"+commandId+"</CmdID>%")
		if idx == len(failedCommandIds)-1 {
			stmt = strings.TrimSuffix(stmt, " OR ")
		}
	}

	if len(args) == 1 {
		// No valid command IDs were provided, return empty result to avoid returning all commands for the device.
		return []*fleet.MDMWindowsCommand{}, nil
	}

	stmt += fmt.Sprintf(" ORDER BY created_at DESC LIMIT %d", len(failedCommandIds))

	var commands []*fleet.MDMWindowsCommand
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &commands, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting windows mdm commands for resending")
	}

	return commands, nil
}

func (ds *Datastore) ResendWindowsMDMCommand(ctx context.Context, enrolledDevice *fleet.MDMWindowsEnrolledDevice, newCmd *fleet.MDMWindowsCommand,
	oldCmd *fleet.MDMWindowsCommand,
) error {
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		// First clear out any existing command queue references for the enrollment
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM windows_mdm_command_queue WHERE enrollment_id = ? AND command_uuid = ?`,
			enrolledDevice.ID, oldCmd.CommandUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting existing command queue entries for old command")
		}

		if err := ds.mdmWindowsInsertCommandForEnrollmentIDsDB(ctx, tx, []uint{enrolledDevice.ID}, newCmd); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting new windows mdm command for hosts")
		}

		if enrolledDevice.HostUUID == "" {
			// The enrollment is not linked to a host yet: the command is queued for the device, but there
			// are no profile rows to update or roll up.
			return nil
		}

		updateStmt := fmt.Sprintf(`
			UPDATE host_mdm_windows_profiles
			SET command_uuid = ?,
			status = '%s',
			retries = retries, -- Keep retries the same to avoid endlessly resending.
			detail = ''
			WHERE host_uuid = ? AND command_uuid = ?`, fleet.MDMDeliveryPending)
		// Keep the profile in pending while we resend with Replace.
		if _, err := tx.ExecContext(ctx, updateStmt, newCmd.CommandUUID, enrolledDevice.HostUUID, oldCmd.CommandUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "updating host_mdm_windows_profiles with new command uuid")
		}

		// Keep the per-host profile status rollup current for this host.
		// This path only updates profile rows (status to pending), so no rollup row can be orphaned.
		if err := updateWindowsProfilesStatusRollupDB(ctx, tx, []string{enrolledDevice.HostUUID}, true); err != nil {
			return ctxerr.Wrap(ctx, err, "updating windows profiles status rollup after resend")
		}

		return nil
	})
}

func (ds *Datastore) MDMWindowsUpdateEnrolledDeviceCredentials(ctx context.Context, deviceId string, credentialsHash []byte) error {
	if deviceId == "" {
		return nil
	}

	// The IS NULL guard makes the database decide who wins when two rekey requests read the unset hash before either writes.
	res, err := ds.writer(ctx).ExecContext(
		ctx, `
		UPDATE mdm_windows_enrollments
		SET credentials_hash = ?
		WHERE mdm_device_id = ? AND credentials_hash IS NULL`,
		credentialsHash, deviceId,
	)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "update windows enrollment credentials")
	}
	if n, _ := res.RowsAffected(); n == 0 {
		conflict := &fleet.ConflictError{Message: "windows enrollment credentials already set"}
		return ctxerr.Wrap(ctx, conflict, "update windows enrollment credentials")
	}
	return nil
}

func (ds *Datastore) MDMWindowsAcknowledgeEnrolledDeviceCredentials(ctx context.Context, deviceId string) error {
	if deviceId == "" {
		return nil
	}

	_, err := ds.writer(ctx).ExecContext(
		ctx, `
		UPDATE mdm_windows_enrollments
		SET credentials_acknowledged = TRUE
		WHERE mdm_device_id = ?`,
		deviceId,
	)
	return err
}

func (ds *Datastore) CleanupWindowsMDMCommandQueue(ctx context.Context) error {
	const batchSize = 1000
	// Acknowledged rows carry acked_at (stamped in the ack transaction), so GC is a single-table index range delete on
	// (enrollment_id, acked_at)'s acked_at part. The 1-hour age floor preserves the resend/debugging window the join-based predicate
	// had via r.created_at. ORDER BY makes the LIMIT deterministic (oldest acknowledged rows first) and keeps the optimizer on the
	// acked_at index for a bounded range delete.
	const stmt = `
DELETE FROM windows_mdm_command_queue
WHERE acked_at IS NOT NULL AND acked_at < NOW() - INTERVAL 1 HOUR
ORDER BY acked_at
LIMIT ?`
	const maxBatches = 500 // cap total work per cron tick (500k rows)
	var totalDeleted int64
	exhausted := true
	for range maxBatches {
		res, err := ds.writer(ctx).ExecContext(ctx, stmt, batchSize)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "cleanup windows mdm command queue")
		}
		n, _ := res.RowsAffected()
		totalDeleted += n
		if n < int64(batchSize) {
			exhausted = false
			break
		}
	}
	if exhausted {
		ds.logger.WarnContext(ctx, "cleanup windows mdm command queue did not finish, remaining rows will be cleaned on next run",
			"deleted", totalDeleted, "max_batches", maxBatches)
	}
	return nil
}

// CleanupStaleMDMWindowsEnrollments reaps the enrollment rows host deletion
// leaves behind (so a live device can relink when osquery re-enrolls) once
// they have gone unmodified for the retention window. A live device relinks
// long before that, since osquery reports its MDM device id on enroll.
func (ds *Datastore) CleanupStaleMDMWindowsEnrollments(ctx context.Context, olderThan time.Time) (int64, error) {
	const (
		batchSize  = 500
		maxBatches = 200 // 100k enrollments per tick
	)
	return cleanupStaleMDMWindowsEnrollmentsDB(ctx, ds, olderThan, batchSize, maxBatches)
}

// cleanupStaleMDMWindowsEnrollmentsDB selects ids first to bound each DELETE
// and its FK cascades to one batch. The id cursor means a tick scans the
// table once, not once per batch. No index on updated_at on purpose: it
// changes on hot-path check-in writes, and most live rows are old anyway.
func cleanupStaleMDMWindowsEnrollmentsDB(ctx context.Context, ds *Datastore, olderThan time.Time, batchSize, maxBatches int) (int64, error) {
	const selectStmt = `
SELECT e.id
FROM mdm_windows_enrollments e
WHERE e.id > ? AND ` + staleMDMWindowsEnrollmentPredicate + `
ORDER BY e.id
LIMIT ?`

	var (
		totalDeleted int64
		lastID       uint
	)
	exhausted := true
	for range maxBatches {
		var ids []uint
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids, selectStmt, lastID, olderThan, batchSize); err != nil {
			return totalDeleted, ctxerr.Wrap(ctx, err, "select stale windows mdm enrollments")
		}
		if len(ids) == 0 {
			exhausted = false
			break
		}
		lastID = ids[len(ids)-1]
		n, err := deleteStaleMDMWindowsEnrollmentsByIDs(ctx, ds.writer(ctx), ids, olderThan)
		if err != nil {
			return totalDeleted, err
		}
		totalDeleted += n
		if len(ids) < batchSize {
			exhausted = false
			break
		}
	}
	if exhausted {
		ds.logger.WarnContext(ctx, "cleanup stale windows mdm enrollments hit its batch cap, any remaining rows are cleaned on the next run",
			"deleted", totalDeleted, "max_batches", maxBatches)
	}
	return totalDeleted, nil
}

// staleMDMWindowsEnrollmentPredicate matches enrollments (aliased e) not
// updated since the bound cutoff that are orphaned or superseded. "Newer"
// mirrors the ORDER BY in MDMWindowsGetEnrolledDeviceWithHostUUID.
const staleMDMWindowsEnrollmentPredicate = `e.updated_at < ?
  AND (
    e.host_uuid = ''
    OR NOT EXISTS (SELECT 1 FROM hosts h WHERE h.uuid = e.host_uuid)
    OR EXISTS (
      SELECT 1 FROM mdm_windows_enrollments n
      WHERE n.host_uuid = e.host_uuid
        AND (n.created_at > e.created_at OR (n.created_at = e.created_at AND n.id > e.id))
    )
  )`

// deleteStaleMDMWindowsEnrollmentsByIDs re-evaluates eligibility in the DELETE
// itself, so a row that relinked, or whose host was recreated with the same
// UUID, since the id selection survives. MySQL only accepts the self-reference
// through a materialized derived table, hence NO_MERGE.
func deleteStaleMDMWindowsEnrollmentsByIDs(ctx context.Context, q sqlx.ExecerContext, ids []uint, olderThan time.Time) (int64, error) {
	const deleteStmt = `
DELETE /*+ NO_MERGE(stale) */ tgt FROM mdm_windows_enrollments tgt
JOIN (
  SELECT e.id FROM mdm_windows_enrollments e
  WHERE e.id IN (?) AND ` + staleMDMWindowsEnrollmentPredicate + `
) stale ON stale.id = tgt.id`
	stmt, args, err := sqlx.In(deleteStmt, ids, olderThan)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "build delete stale windows mdm enrollments")
	}
	res, err := q.ExecContext(ctx, stmt, args...)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "delete stale windows mdm enrollments")
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// CleanupMDMWindowsCommandHistory ages out windows_mdm_responses,
// windows_mdm_command_results and windows_mdm_commands. The queue is left to
// CleanupWindowsMDMCommandQueue: a queue row still present here means the
// command is pending, so its command row stays.
//
// Responses go first (a result never outlives the response that carried it),
// then commands nothing references, so a command and the result that pinned
// it go in the same run.
func (ds *Datastore) CleanupMDMWindowsCommandHistory(ctx context.Context, olderThan time.Time) (fleet.MDMWindowsCommandHistoryCleanupCounts, error) {
	const (
		batchSize  = 500
		maxBatches = 200 // 100k responses and 100k commands per tick
	)
	return cleanupMDMWindowsCommandHistoryDB(ctx, ds, olderThan, batchSize, maxBatches)
}

func cleanupMDMWindowsCommandHistoryDB(ctx context.Context, ds *Datastore, olderThan time.Time, batchSize, maxBatches int) (fleet.MDMWindowsCommandHistoryCleanupCounts, error) {
	var counts fleet.MDMWindowsCommandHistoryCleanupCounts

	// Both loops walk the created_at index behind a keyset cursor, so rows the
	// sweep keeps are passed once per run rather than once per batch. Kept
	// rows can be many: a command stays pinned while any offline host still
	// has it queued, and those are the oldest rows, at the front of the index.
	// The cursor is (created_at, primary key); created_at alone has ties, and
	// the secondary index carries the primary key, so the form
	// "created_at >= last AND (created_at > last OR pk > last_pk)" is a range
	// on that index.

	// A result is still in use if it was updated inside the retention window
	// (the device re-acked) or it is the wipe behind host_mdm_actions.wipe_ref,
	// which is what keeps a host reporting as wiped. Its response stays with
	// it. Kept rows are excluded here so the delete only sees candidates.
	const selectResponsesStmt = `
SELECT wmr.id, wmr.created_at
FROM windows_mdm_responses wmr
WHERE wmr.created_at < ?
	AND wmr.created_at >= ? AND (wmr.created_at > ? OR wmr.id > ?)
	AND NOT EXISTS (
		SELECT 1
		FROM windows_mdm_command_results r
		LEFT JOIN host_mdm_actions hma ON hma.wipe_ref = r.command_uuid
		WHERE r.response_id = wmr.id
			AND (r.updated_at >= ? OR hma.host_id IS NOT NULL)
	)
ORDER BY wmr.created_at, wmr.id
LIMIT ?`

	type responseKey struct {
		ID        uint      `db:"id"`
		CreatedAt time.Time `db:"created_at"`
	}
	var last responseKey
	hitCap := true
	for range maxBatches {
		var rows []responseKey
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, selectResponsesStmt,
			olderThan, last.CreatedAt, last.CreatedAt, last.ID, olderThan, batchSize); err != nil {
			return counts, ctxerr.Wrap(ctx, err, "select expired windows mdm responses")
		}
		if len(rows) == 0 {
			hitCap = false
			break
		}
		last = rows[len(rows)-1]
		ids := make([]uint, len(rows))
		for i, row := range rows {
			ids[i] = row.ID
		}
		// Counted before the error check: the results delete may have
		// succeeded when the responses delete fails.
		results, responses, err := deleteMDMWindowsResponsesByIDs(ctx, ds.writer(ctx), ids, olderThan)
		counts.Results += results
		counts.Responses += responses
		if err != nil {
			return counts, err
		}
		// No progress means the reader returned rows the delete refused or
		// that are already gone (replica lag); stop rather than spin.
		if responses == 0 || len(rows) < batchSize {
			hitCap = false
			break
		}
	}
	if hitCap {
		ds.logger.WarnContext(ctx, "cleanup windows mdm responses hit its batch cap, any remaining rows are cleaned on the next run",
			"deleted", counts.Responses, "max_batches", maxBatches)
	}

	// The wipe_ref check is implied by the two above (a kept result pins its
	// command, an unacked wipe keeps its queue row), but this delete cascades
	// to the queue, so it is checked directly.
	const selectCommandsStmt = `
SELECT wmc.command_uuid, wmc.created_at
FROM windows_mdm_commands wmc
WHERE wmc.created_at < ?
	AND wmc.created_at >= ? AND (wmc.created_at > ? OR wmc.command_uuid > ?)
	AND ` + unreferencedWindowsMDMCommandPredicate + `
ORDER BY wmc.created_at, wmc.command_uuid
LIMIT ?`

	type commandKey struct {
		CommandUUID string    `db:"command_uuid"`
		CreatedAt   time.Time `db:"created_at"`
	}
	var lastCmd commandKey
	hitCap = true
	for range maxBatches {
		var rows []commandKey
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, selectCommandsStmt,
			olderThan, lastCmd.CreatedAt, lastCmd.CreatedAt, lastCmd.CommandUUID, batchSize); err != nil {
			return counts, ctxerr.Wrap(ctx, err, "select expired windows mdm commands")
		}
		if len(rows) == 0 {
			hitCap = false
			break
		}
		lastCmd = rows[len(rows)-1]
		uuids := make([]string, len(rows))
		for i, row := range rows {
			uuids[i] = row.CommandUUID
		}
		n, err := deleteMDMWindowsCommandsByUUIDs(ctx, ds.writer(ctx), uuids)
		if err != nil {
			return counts, err
		}
		counts.Commands += n
		if n == 0 || len(rows) < batchSize {
			hitCap = false
			break
		}
	}
	if hitCap {
		ds.logger.WarnContext(ctx, "cleanup windows mdm commands hit its batch cap, any remaining rows are cleaned on the next run",
			"deleted", counts.Commands, "max_batches", maxBatches)
	}

	return counts, nil
}

// deleteMDMWindowsResponsesByIDs re-checks on the primary what the select saw
// on the reader: a result re-acked or pinned by a wipe since then survives,
// and so does the response carrying it.
func deleteMDMWindowsResponsesByIDs(ctx context.Context, q sqlx.ExecerContext, ids []uint, olderThan time.Time) (results, responses int64, err error) {
	// Explicit rather than via the response's ON DELETE CASCADE, so the count
	// is real and the re-check has somewhere to live.
	const deleteResultsStmt = `
DELETE r FROM windows_mdm_command_results r
LEFT JOIN host_mdm_actions hma ON hma.wipe_ref = r.command_uuid
WHERE r.response_id IN (?) AND r.updated_at < ? AND hma.host_id IS NULL`
	stmt, args, err := sqlx.In(deleteResultsStmt, ids, olderThan)
	if err != nil {
		return 0, 0, ctxerr.Wrap(ctx, err, "build delete expired windows mdm command results")
	}
	res, err := q.ExecContext(ctx, stmt, args...)
	if err != nil {
		return 0, 0, ctxerr.Wrap(ctx, err, "delete expired windows mdm command results")
	}
	results, _ = res.RowsAffected()

	// Any result that survived pins its response.
	const deleteResponsesStmt = `
DELETE wmr FROM windows_mdm_responses wmr
LEFT JOIN windows_mdm_command_results r ON r.response_id = wmr.id
WHERE wmr.id IN (?) AND r.response_id IS NULL`
	stmt, args, err = sqlx.In(deleteResponsesStmt, ids)
	if err != nil {
		return results, 0, ctxerr.Wrap(ctx, err, "build delete expired windows mdm responses")
	}
	res, err = q.ExecContext(ctx, stmt, args...)
	if err != nil {
		return results, 0, ctxerr.Wrap(ctx, err, "delete expired windows mdm responses")
	}
	responses, _ = res.RowsAffected()
	return results, responses, nil
}

// unreferencedWindowsMDMCommandPredicate matches a command (aliased wmc) that
// nothing points at any more. Shared by the select and the delete so the
// re-check on the primary can never drift from what the reader selected.
const unreferencedWindowsMDMCommandPredicate = `NOT EXISTS (SELECT 1 FROM windows_mdm_command_queue q WHERE q.command_uuid = wmc.command_uuid)
	AND NOT EXISTS (SELECT 1 FROM windows_mdm_command_results r WHERE r.command_uuid = wmc.command_uuid)
	AND NOT EXISTS (SELECT 1 FROM host_mdm_actions hma WHERE hma.wipe_ref = wmc.command_uuid)`

// deleteMDMWindowsCommandsByUUIDs re-checks that nothing references the
// command, since the delete cascades to the queue.
func deleteMDMWindowsCommandsByUUIDs(ctx context.Context, q sqlx.ExecerContext, uuids []string) (int64, error) {
	const deleteStmt = `
DELETE wmc FROM windows_mdm_commands wmc
WHERE wmc.command_uuid IN (?) AND ` + unreferencedWindowsMDMCommandPredicate
	stmt, args, err := sqlx.In(deleteStmt, uuids)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "build delete expired windows mdm commands")
	}
	res, err := q.ExecContext(ctx, stmt, args...)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "delete expired windows mdm commands")
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// CleanupWindowsMDMProfilePriorContent garbage-collects retained prior profile content once no host_mdm_windows_profiles row
// still has that version installed. Reference-counted on (profile_uuid, checksum) rather than age-based, so a version's content
// survives exactly as long as some host still has it installed and could still need its <Delete> (e.g. a host that was offline
// when the profile was edited or deleted). Once every host has moved past that version (re-installed to a newer one, drained its
// removal, or unenrolled), the row is dropped.
func (ds *Datastore) CleanupWindowsMDMProfilePriorContent(ctx context.Context) error {
	const stmt = `
DELETE pc FROM mdm_windows_configuration_profiles_prior_content pc
WHERE NOT EXISTS (
	SELECT 1 FROM host_mdm_windows_profiles hmwp
	WHERE hmwp.profile_uuid = pc.profile_uuid AND hmwp.checksum = pc.checksum
)`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt); err != nil {
		return ctxerr.Wrap(ctx, err, "cleanup windows mdm profile prior content")
	}
	return nil
}

func (ds *Datastore) HasWindowsUpdateConfigProfileConfigured(ctx context.Context, teamID uint) (bool, error) {
	const stmt = `
	SELECT COUNT(*) > 0 FROM mdm_configuration_profile_update_settings mcpus
    	INNER JOIN mdm_windows_configuration_profiles mwcp ON mwcp.profile_uuid = mcpus.windows_profile_uuid
	WHERE mwcp.team_id = ?`

	var configured bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &configured, stmt, teamID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "check if windows update config profile is configured")
	}

	return configured, nil
}

// trackWindowsUpdateConfigProfileDB records profileUUID as the team's OS-update
// profile within the caller's transaction
func trackWindowsUpdateConfigProfileDB(ctx context.Context, tx sqlx.ExtContext, teamID uint, profileUUID string) error {
	const insertStmt = `INSERT INTO mdm_configuration_profile_update_settings (windows_profile_uuid) VALUES (?)
		ON DUPLICATE KEY UPDATE windows_profile_uuid = windows_profile_uuid`
	if _, err := tx.ExecContext(ctx, insertStmt, profileUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "inserting software update profile")
	}
	return nil
}

// untrackWindowsUpdateConfigProfileDB removes profileUUID's OS-update tracking
// row, if any, within the caller's transaction.
func untrackWindowsUpdateConfigProfileDB(ctx context.Context, tx sqlx.ExtContext, profileUUID string) error {
	const stmt = `DELETE FROM mdm_configuration_profile_update_settings WHERE windows_profile_uuid = ?`
	if _, err := tx.ExecContext(ctx, stmt, profileUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "removing software update profile tracking")
	}
	return nil
}
