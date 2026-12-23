package mysql

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetmdm "github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/jmoiron/sqlx"
)

const hostOneTimeEnrollSecretColumns = `id, secret, host_id, mdm_windows_enrollment_id, team_id, platform, hardware_uuid, hardware_serial, created_at, consumed_at, orbit_used_at, osquery_used_at` // nolint:gosec // Not hardcoded credentials

func (ds *Datastore) GetHostOneTimeEnrollSecret(ctx context.Context, secret string) (*fleet.HostOneTimeEnrollSecret, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, ctxerr.Wrap(ctx, notFound("HostOneTimeEnrollSecret"), "empty secret")
	}
	var s fleet.HostOneTimeEnrollSecret
	// Secrets are minted on the primary moments before an agent presents them,
	// so a replica read could miss a freshly minted row.
	err := sqlx.GetContext(ctx, ds.writer(ctx), &s,
		`SELECT `+hostOneTimeEnrollSecretColumns+` FROM host_one_time_enroll_secrets WHERE secret = ?`, secret)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ctxerr.Wrap(ctx, notFound("HostOneTimeEnrollSecret"), "no matching one-time enroll secret")
	case err != nil:
		return nil, ctxerr.Wrap(ctx, err, "get one-time enroll secret")
	}
	return &s, nil
}

func deleteHostOneTimeEnrollSecrets(ctx context.Context, tx sqlx.ExtContext, hostID uint) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM host_one_time_enroll_secrets WHERE host_id = ?`, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "delete host one-time enroll secrets")
	}
	return nil
}

// CleanupHostOneTimeEnrollSecrets deletes, in batches, spent secrets that a
// newer secret for the same host has superseded (once past the second-plane
// window, so a late osquery enrollment is not orphaned) and secrets whose host
// no longer exists. A spent Android secret is kept until a newer one is used:
// until then the device may still hold it, and presenting it is what gets the
// device's agent configuration resent. Unconsumed secrets whose host records still exist are never
// removed here: a host holds at most one and it stays valid until used.
func (ds *Datastore) CleanupHostOneTimeEnrollSecrets(ctx context.Context) (int64, error) {
	const batchSize = 1000
	windowSeconds := int64(fleet.HostOneTimeEnrollSecretSecondPlaneWindow / time.Second)
	deletes := []struct {
		stmt string
		args []any
	}{
		{
			stmt: `DELETE FROM host_one_time_enroll_secrets WHERE id IN (
				SELECT id FROM (
					SELECT DISTINCT s.id
					FROM host_one_time_enroll_secrets s
					JOIN host_one_time_enroll_secrets newer ON newer.host_id = s.host_id AND newer.id > s.id
					WHERE s.consumed_at IS NOT NULL AND s.consumed_at < NOW(6) - INTERVAL ? SECOND
						AND (s.platform <> 'android' OR newer.consumed_at IS NOT NULL)
					LIMIT ?
				) AS superseded
			)`,
			args: []any{windowSeconds, batchSize},
		},
		{
			stmt: `DELETE FROM host_one_time_enroll_secrets WHERE id IN (
				SELECT id FROM (
					SELECT s.id
					FROM host_one_time_enroll_secrets s
					LEFT JOIN hosts h ON h.id = s.host_id
					WHERE s.host_id IS NOT NULL AND h.id IS NULL
					LIMIT ?
				) AS orphaned
			)`,
			args: []any{batchSize},
		},
	}

	var total int64
	for _, d := range deletes {
		for {
			res, err := ds.writer(ctx).ExecContext(ctx, d.stmt, d.args...)
			if err != nil {
				return total, ctxerr.Wrap(ctx, err, "cleanup host one-time enroll secrets")
			}
			n, _ := res.RowsAffected()
			total += n
			if n < batchSize {
				break
			}
		}
	}
	return total, nil
}

// mintHostOneTimeEnrollSecret returns the one-time enroll secret to embed in
// the fleetd configuration profile being delivered to the given MDM
// enrollment. A host has at most one unconsumed secret: if one exists it is
// returned again (the device may fetch the same command more than once, and
// re-deliveries, including an admin resend, must not churn a valid secret),
// otherwise a new one is minted and bound to the host's identifiers and team.
func (ds *Datastore) mintHostOneTimeEnrollSecret(ctx context.Context, enrollmentID string) (string, error) {
	// User-channel enrollment IDs are "<udid>:<userid>"; the fleetd profile is
	// device-scoped so this should never happen.
	if strings.Contains(enrollmentID, ":") {
		return "", ctxerr.Errorf(ctx, "one-time enroll secrets are only minted for device enrollments, got %q", enrollmentID)
	}

	var secret string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var hosts []struct {
			ID             uint    `db:"id"`
			TeamID         *uint   `db:"team_id"`
			Platform       string  `db:"platform"`
			HardwareSerial string  `db:"hardware_serial"`
			OsqueryHostID  *string `db:"osquery_host_id"`
		}
		// FOR UPDATE on the hosts row serializes concurrent mints for the same
		// device (a NotNow re-serve or a refetch can race the first delivery).
		// Locking the secrets table alone does not work: two transactions that
		// both find no unconsumed row hold compatible gap locks and can both
		// insert.
		if err := sqlx.SelectContext(ctx, tx, &hosts,
			`SELECT id, team_id, platform, hardware_serial, osquery_host_id FROM hosts WHERE uuid = ? ORDER BY id FOR UPDATE`,
			enrollmentID); err != nil {
			return ctxerr.Wrap(ctx, err, "load host for one-time enroll secret")
		}
		if len(hosts) == 0 {
			return ctxerr.Wrap(ctx, notFound("Host").WithName(enrollmentID), "minting one-time enroll secret")
		}

		// Several rows can share a UUID (VM clones, or an orbit enrolled with
		// --host-identifier=instance next to the MDM-created row). Bind the secret
		// to the row the orbit enrollment will land on: matchHostDuringEnrollment
		// first tries osquery_host_id = <uuid> (unique, so at most one row), then
		// falls back to the lowest id for the serial match.
		host := hosts[0]
		for _, h := range hosts {
			if h.OsqueryHostID != nil && strings.EqualFold(*h.OsqueryHostID, enrollmentID) {
				host = h
				break
			}
		}
		if len(hosts) > 1 {
			ids := make([]uint, 0, len(hosts))
			for _, h := range hosts {
				ids = append(ids, h.ID)
			}
			ds.logger.WarnContext(ctx, "multiple hosts share a uuid, binding one-time enroll secret to the host orbit will match",
				"uuid", enrollmentID, "host_ids", ids, "chosen_host_id", host.ID)
		}

		var existing []string
		if err := sqlx.SelectContext(ctx, tx, &existing,
			`SELECT secret FROM host_one_time_enroll_secrets WHERE host_id = ? AND consumed_at IS NULL ORDER BY id DESC LIMIT 1`,
			host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "load unconsumed one-time enroll secret")
		}
		if len(existing) == 1 {
			secret = existing[0]
			return nil
		}

		tok, err := fleet.GenerateRandom32ByteEntropyURLSafeToken()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "generate one-time enroll secret")
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO host_one_time_enroll_secrets
				(secret, host_id, team_id, platform, hardware_uuid, hardware_serial)
			VALUES (?, ?, ?, ?, ?, ?)`,
			string(tok), host.ID, host.TeamID, host.Platform, enrollmentID, host.HardwareSerial); err != nil {
			return ctxerr.Wrap(ctx, err, "insert one-time enroll secret")
		}
		secret = string(tok)
		return nil
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

// MintWindowsMDMOneTimeEnrollSecret makes sure the given Windows MDM enrollment has a live one-time enroll secret, for the
// fleetd install Fleet is about to send it.
func (ds *Datastore) MintWindowsMDMOneTimeEnrollSecret(ctx context.Context, enrollmentID uint) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		minted, err := mintWindowsMDMOneTimeEnrollSecretsDB(ctx, tx, []uint{enrollmentID})
		if err != nil {
			return err
		}
		if minted.found == 0 {
			return ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice"), "minting one-time enroll secret")
		}
		return nil
	})
}

func (ds *Datastore) QueueWindowsMDMEnrollSecretPush(
	ctx context.Context, enrollmentID uint, pushCmd, installCmd *fleet.MDMWindowsCommand,
) (bool, error) {
	var queued bool
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		queued = false
		minted, err := mintWindowsMDMOneTimeEnrollSecretsDB(ctx, tx, []uint{enrollmentID})
		if err != nil {
			return err
		}
		if minted.found == 0 {
			return ctxerr.Wrap(ctx, notFound("MDMWindowsEnrolledDevice"), "minting one-time enroll secret for push")
		}
		// A reused secret may have been minted for a fleetd install that could not deliver it, so only a push already queued for
		// it means the device was sent it.
		pushed, err := windowsMDMEnrollSecretPushedDB(ctx, tx, enrollmentID, pushCmd.TargetLocURI)
		if err != nil || pushed {
			return err
		}
		for _, cmd := range []*fleet.MDMWindowsCommand{pushCmd, installCmd} {
			if cmd == nil {
				continue
			}
			if err := ds.mdmWindowsInsertCommandForEnrollmentIDsDB(ctx, tx, []uint{enrollmentID}, cmd); err != nil {
				return err
			}
		}
		queued = true
		return nil
	})
	return queued, err
}

func (ds *Datastore) DeleteUnusedWindowsMDMOneTimeEnrollSecrets(ctx context.Context, enrollmentID uint) error {
	if _, err := ds.writer(ctx).ExecContext(ctx, `
		DELETE FROM host_one_time_enroll_secrets
		WHERE mdm_windows_enrollment_id = ? AND consumed_at IS NULL AND host_id IS NULL`, enrollmentID); err != nil {
		return ctxerr.Wrap(ctx, err, "delete unused windows one-time enroll secrets")
	}
	return nil
}

func (ds *Datastore) WindowsMDMEnrollSecretPushed(ctx context.Context, enrollmentID uint, pushLocURI string) (bool, error) {
	return windowsMDMEnrollSecretPushedDB(ctx, ds.reader(ctx), enrollmentID, pushLocURI)
}

// windowsMDMEnrollSecretPushedDB reports whether a push of the enrollment's live secret is in flight or delivered: a command
// targeting pushLocURI, queued since the secret was minted, is still waiting for the device or returned a 2xx. The push is one
// <Atomic>, so its status covers the value write. A failed push can then be sent again, which is harmless because the mint reuses
// the live secret. windows_mdm_commands.created_at has only second precision, so the secret's creation time is truncated to the
// second before comparing.
func windowsMDMEnrollSecretPushedDB(ctx context.Context, q sqlx.QueryerContext, enrollmentID uint, pushLocURI string) (bool, error) {
	var pushed bool
	if err := sqlx.GetContext(ctx, q, &pushed, `
		SELECT EXISTS (
			SELECT 1 FROM host_one_time_enroll_secrets s
			JOIN (
				SELECT command_uuid FROM windows_mdm_command_queue WHERE enrollment_id = ? AND acked_at IS NULL
				UNION
				SELECT command_uuid FROM windows_mdm_command_results WHERE enrollment_id = ? AND status_code LIKE '2%'
			) ec
			JOIN windows_mdm_commands c ON c.command_uuid = ec.command_uuid
			WHERE s.mdm_windows_enrollment_id = ? AND s.consumed_at IS NULL
				AND c.target_loc_uri = ?
				AND c.created_at >= s.created_at - INTERVAL MICROSECOND(s.created_at) MICROSECOND
		)`, enrollmentID, enrollmentID, enrollmentID, pushLocURI); err != nil {
		return false, ctxerr.Wrap(ctx, err, "check windows one-time enroll secret push")
	}
	return pushed, nil
}

type windowsOneTimeEnrollSecretMintResult struct {
	// found is how many of the requested enrollments exist.
	found int
	// inserted is how many of those needed a new secret, because they had no live one.
	inserted int
}

// mintWindowsMDMOneTimeEnrollSecretsDB gives each existing enrollment in enrollmentIDs a live secret, reusing an unconsumed one
// where there is one. Reuse is what keeps the installer command line and the profile carrying the same secret, and what keeps
// repeat calls harmless: Fleet retries the fleetd install while fleetd looks absent.
//
// When the enrollment is already linked to a host, which it always is on an administrator resend, the secret is bound to that
// host. That is what enforces that only that host can use it.
//
// Otherwise, as on a first fleetd install, there is no host to bind to: the automatic enrollment flows carry no Fleet host UUID.
// The secret binds only to the enrollment, host_id stays NULL, and the host is recorded on first use. The serial is copied when a
// DevDetail response already landed, as provenance.
func mintWindowsMDMOneTimeEnrollSecretsDB(
	ctx context.Context, tx sqlx.ExtContext, enrollmentIDs []uint,
) (windowsOneTimeEnrollSecretMintResult, error) {
	var result windowsOneTimeEnrollSecretMintResult
	if len(enrollmentIDs) == 0 {
		return result, nil
	}

	stmt, args, err := sqlx.In(
		`SELECT id, hardware_serial, host_uuid, deleted_host_team_id FROM mdm_windows_enrollments WHERE id IN (?) ORDER BY id FOR UPDATE`,
		enrollmentIDs)
	if err != nil {
		return result, ctxerr.Wrap(ctx, err, "build windows mdm enrollment lock for one-time enroll secrets")
	}
	var enrollments []windowsEnrollmentMintRow
	if err := sqlx.SelectContext(ctx, tx, &enrollments, stmt, args...); err != nil {
		return result, ctxerr.Wrap(ctx, err, "lock windows mdm enrollments for one-time enroll secrets")
	}
	result.found = len(enrollments)
	if len(enrollments) == 0 {
		return result, nil
	}

	lockedIDs := make([]uint, 0, len(enrollments))
	for _, e := range enrollments {
		lockedIDs = append(lockedIDs, e.ID)
	}
	stmt, args, err = sqlx.In(`
		SELECT DISTINCT mdm_windows_enrollment_id FROM host_one_time_enroll_secrets
		WHERE mdm_windows_enrollment_id IN (?) AND consumed_at IS NULL`, lockedIDs)
	if err != nil {
		return result, ctxerr.Wrap(ctx, err, "build live windows one-time enroll secret lookup")
	}
	var live []uint
	if err := sqlx.SelectContext(ctx, tx, &live, stmt, args...); err != nil {
		return result, ctxerr.Wrap(ctx, err, "load live windows one-time enroll secrets")
	}
	hasLive := make(map[uint]struct{}, len(live))
	for _, id := range live {
		hasLive[id] = struct{}{}
	}

	boundHosts, err := windowsEnrollmentBoundHostsDB(ctx, tx, enrollments)
	if err != nil {
		return result, err
	}
	orphanTeams, err := windowsOrphanedEnrollmentTeamsDB(ctx, tx, enrollments, boundHosts)
	if err != nil {
		return result, err
	}
	for _, e := range enrollments {
		host, known := boundHosts[e.ID]
		if _, ok := hasLive[e.ID]; !ok || !known {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE host_one_time_enroll_secrets SET host_id = ?, hardware_uuid = ?
			WHERE mdm_windows_enrollment_id = ? AND consumed_at IS NULL AND host_id IS NULL`,
			host.ID, host.UUID, e.ID); err != nil {
			return result, ctxerr.Wrap(ctx, err, "bind live windows one-time enroll secret to its host")
		}
	}

	var (
		placeholders []string
		insertArgs   []any
	)
	for _, e := range enrollments {
		if _, ok := hasLive[e.ID]; ok {
			continue
		}
		tok, err := fleet.GenerateRandom32ByteEntropyURLSafeToken()
		if err != nil {
			return result, ctxerr.Wrap(ctx, err, "generate windows one-time enroll secret")
		}
		var serial string
		if e.HardwareSerial != nil {
			serial = *e.HardwareSerial
		}
		var (
			hostID       *uint
			hardwareUUID string
		)
		if host, known := boundHosts[e.ID]; known {
			hostID, hardwareUUID = &host.ID, host.UUID
		}
		placeholders = append(placeholders, `(?, ?, ?, ?, 'windows', ?, ?)`)
		insertArgs = append(insertArgs, string(tok), hostID, e.ID, orphanTeams[e.ID], hardwareUUID, serial)
	}
	if len(placeholders) == 0 {
		return result, nil
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO host_one_time_enroll_secrets
			(secret, host_id, mdm_windows_enrollment_id, team_id, platform, hardware_uuid, hardware_serial)
		VALUES `+strings.Join(placeholders, ", "), insertArgs...); err != nil {
		return result, ctxerr.Wrap(ctx, err, "insert windows one-time enroll secrets")
	}
	result.inserted = len(placeholders)
	return result, nil
}

type windowsEnrollmentMintRow struct {
	ID                uint    `db:"id"`
	HardwareSerial    *string `db:"hardware_serial"`
	HostUUID          string  `db:"host_uuid"`
	DeletedHostTeamID *uint   `db:"deleted_host_team_id"`
}

type windowsEnrollmentBoundHost struct {
	ID   uint
	UUID string
}

// windowsOrphanedEnrollmentTeamsDB returns the fleet each orphaned enrollment's host comes back to. That is the fleet
// the host was in when it was deleted if the fleet still exists, or no fleet if the host had none (recorded as 0). Otherwise
// it is the Windows enrollment default fleet, or no fleet when none is configured.
func windowsOrphanedEnrollmentTeamsDB(
	ctx context.Context, tx sqlx.ExtContext, enrollments []windowsEnrollmentMintRow, boundHosts map[uint]windowsEnrollmentBoundHost,
) (map[uint]*uint, error) {
	var orphans []windowsEnrollmentMintRow
	var recordedTeamIDs []uint
	for _, e := range enrollments {
		if _, known := boundHosts[e.ID]; known || e.HostUUID == "" {
			continue
		}
		orphans = append(orphans, e)
		if e.DeletedHostTeamID != nil && *e.DeletedHostTeamID != 0 {
			recordedTeamIDs = append(recordedTeamIDs, *e.DeletedHostTeamID)
		}
	}
	if len(orphans) == 0 {
		return nil, nil
	}

	existing := make(map[uint]struct{}, len(recordedTeamIDs))
	if len(recordedTeamIDs) > 0 {
		stmt, args, err := sqlx.In(`SELECT id FROM teams WHERE id IN (?)`, recordedTeamIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build lookup of deleted hosts' fleets")
		}
		var ids []uint
		if err := sqlx.SelectContext(ctx, tx, &ids, stmt, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "load deleted hosts' fleets")
		}
		for _, id := range ids {
			existing[id] = struct{}{}
		}
	}

	teams := make(map[uint]*uint, len(orphans))
	var needDefault []uint
	for _, e := range orphans {
		if e.DeletedHostTeamID != nil {
			if *e.DeletedHostTeamID == 0 {
				teams[e.ID] = nil
				continue
			}
			if _, ok := existing[*e.DeletedHostTeamID]; ok {
				teams[e.ID] = e.DeletedHostTeamID
				continue
			}
		}
		needDefault = append(needDefault, e.ID)
	}
	if len(needDefault) == 0 {
		return teams, nil
	}
	defaultTeamID, _, err := getWindowsEnrollmentDefaultFleetDB(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, id := range needDefault {
		teams[id] = defaultTeamID
	}
	return teams, nil
}

// windowsEnrollmentBoundHostsDB returns, for each enrollment already linked to a host, the host row a one-time enroll secret for
// it should bind to. Enrollments with no host_uuid, or whose host no longer exists, are absent from the result.
//
// Several rows can share a UUID (VM clones, or an orbit enrolled with --host-identifier=instance). Like the Apple mint, this binds
// to the row the orbit enrollment will land on: the one whose osquery_host_id is the UUID, else the lowest id. Binding to any
// other row would make consumeHostOneTimeEnrollSecret refuse the legitimate host.
func windowsEnrollmentBoundHostsDB(
	ctx context.Context, tx sqlx.ExtContext, enrollments []windowsEnrollmentMintRow,
) (map[uint]windowsEnrollmentBoundHost, error) {
	var uuids []string
	for _, e := range enrollments {
		if e.HostUUID != "" {
			uuids = append(uuids, e.HostUUID)
		}
	}
	if len(uuids) == 0 {
		return nil, nil
	}

	stmt, args, err := sqlx.In(`SELECT id, uuid, osquery_host_id FROM hosts WHERE uuid IN (?) AND platform = 'windows' ORDER BY id`, uuids)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build hosts lookup for windows one-time enroll secrets")
	}
	var hosts []struct {
		ID            uint    `db:"id"`
		UUID          string  `db:"uuid"`
		OsqueryHostID *string `db:"osquery_host_id"`
	}
	if err := sqlx.SelectContext(ctx, tx, &hosts, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "load hosts for windows one-time enroll secrets")
	}

	// Keyed case-insensitively, because the enrollment's host_uuid and the hosts row need not agree on case.
	chosen := make(map[string]windowsEnrollmentBoundHost, len(hosts))
	for _, h := range hosts {
		key := strings.ToLower(h.UUID)
		_, seen := chosen[key]
		matchesIdentifier := h.OsqueryHostID != nil && strings.EqualFold(*h.OsqueryHostID, h.UUID)
		// Rows arrive in id order, so the first seen is the lowest id; an osquery_host_id match overrides it.
		if !seen || matchesIdentifier {
			chosen[key] = windowsEnrollmentBoundHost{ID: h.ID, UUID: h.UUID}
		}
	}

	bound := make(map[uint]windowsEnrollmentBoundHost, len(enrollments))
	for _, e := range enrollments {
		if h, ok := chosen[strings.ToLower(e.HostUUID)]; ok {
			bound[e.ID] = h
		}
	}
	return bound, nil
}

func (ds *Datastore) GetLiveWindowsMDMOneTimeEnrollSecret(ctx context.Context, enrollmentID uint) (string, error) {
	var secrets []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &secrets, `
		SELECT secret FROM host_one_time_enroll_secrets
		WHERE mdm_windows_enrollment_id = ? AND consumed_at IS NULL
		ORDER BY id DESC LIMIT 1`, enrollmentID); err != nil {
		return "", ctxerr.Wrap(ctx, err, "load live windows one-time enroll secret")
	}
	if len(secrets) == 0 {
		return "", nil
	}
	return secrets[0], nil
}

func (ds *Datastore) WindowsMDMEnrollSecretUsedByOrbit(ctx context.Context, enrollmentID uint) (bool, error) {
	var used bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &used, `
		SELECT EXISTS (
			SELECT 1 FROM host_one_time_enroll_secrets WHERE mdm_windows_enrollment_id = ? AND orbit_used_at IS NOT NULL
		)`, enrollmentID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "check windows one-time enroll secret used by orbit")
	}
	return used, nil
}

// isWindowsEnrollSecretProfileDB reports whether the profile is the Fleet-managed Fleetd enroll secret profile. The name is
// reserved, so a user cannot author one that passes this check.
func isWindowsEnrollSecretProfileDB(ctx context.Context, tx sqlx.ExtContext, profileUUID string) (bool, error) {
	var names []string
	if err := sqlx.SelectContext(ctx, tx, &names,
		`SELECT name FROM mdm_windows_configuration_profiles WHERE profile_uuid = ?`, profileUUID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "load windows profile name")
	}
	return len(names) == 1 && names[0] == fleetmdm.FleetWindowsEnrollSecretProfileName, nil
}

// mintWindowsEnrollSecretOnResendDB mints for a host whose Fleetd enroll secret profile an administrator just resent. It runs in
// the transaction that resets the profile's status, so the reconciler cannot deliver the profile before the secret exists.
func (ds *Datastore) mintWindowsEnrollSecretOnResendDB(ctx context.Context, tx sqlx.ExtContext, hostUUID, profileUUID string) error {
	isSecretProfile, err := isWindowsEnrollSecretProfileDB(ctx, tx, profileUUID)
	if err != nil || !isSecretProfile {
		return err
	}
	// Get the latest enrollment ID
	enrollmentIDs, err := ds.getEnrollmentIDsByHostUUIDDB(ctx, tx, []string{hostUUID})
	if err != nil {
		return ctxerr.Wrap(ctx, err, "load windows mdm enrollment for resent enroll secret profile")
	}
	_, err = mintWindowsMDMOneTimeEnrollSecretsDB(ctx, tx, enrollmentIDs)
	return err
}

// windowsEnrollSecretBatchResendTargetsDB returns the enrollments of the hosts a batch resend of the Fleetd enroll secret profile
// is about to reset, or nil for any other profile.
func (ds *Datastore) windowsEnrollSecretBatchResendTargetsDB(
	ctx context.Context, tx sqlx.ExtContext, profileUUID string, status fleet.MDMDeliveryStatus,
) ([]uint, error) {
	isSecretProfile, err := isWindowsEnrollSecretProfileDB(ctx, tx, profileUUID)
	if err != nil || !isSecretProfile {
		return nil, err
	}
	var hostUUIDs []string
	if err := sqlx.SelectContext(ctx, tx, &hostUUIDs, `
		SELECT host_uuid FROM host_mdm_windows_profiles
		WHERE profile_uuid = ? AND status = ?
		FOR UPDATE`, profileUUID, status); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "load hosts for batch-resent enroll secret profile")
	}
	enrollmentIDs, err := ds.getEnrollmentIDsByHostUUIDDB(ctx, tx, hostUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "load windows mdm enrollments for batch-resent enroll secret profile")
	}
	return enrollmentIDs, nil
}

// rejectSharedSecretForMDMLinkedWindowsUUID refuses a shared enroll secret that would insert a host with the UUID of a Windows MDM
// enrollment Fleet has linked. Enrollment matches hosts by osquery identifier, not by UUID, so a host with this UUID can still exist
// (for example, osquery's instance identifier changed). For orbit, an enrollment whose host IT deleted doesn't count: the device may
// have lost it, as when reset outside Fleet, and then only fleetd can enroll it in MDM again. osquery waits for orbit to recreate the
// host, even when it re-enrolls first because fleetd was running, so its first enrollment after orbit is the one let in.
func rejectSharedSecretForMDMLinkedWindowsUUID(
	ctx context.Context, tx sqlx.ExtContext, hardwareUUID string, plane fleet.EnrollmentPlane,
) error {
	// MySQL ignores trailing spaces, so a blank UUID would match the empty UUID of every unlinked enrollment.
	if strings.TrimSpace(hardwareUUID) == "" {
		return nil
	}
	liveHost := ""
	if plane == fleet.EnrollmentPlaneOrbit {
		liveHost = ` AND EXISTS (SELECT 1 FROM hosts h WHERE h.uuid = mwe.host_uuid)`
	}
	var linked bool
	if err := sqlx.GetContext(ctx, tx, &linked,
		`SELECT EXISTS (SELECT 1 FROM mdm_windows_enrollments mwe WHERE mwe.host_uuid = ?`+liveHost+`)`, hardwareUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "check windows mdm enrollment linked to enrolling uuid")
	}
	if linked {
		return ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedSharedSecretForMDMManagedHost},
			"shared enroll secret presented for the uuid of a windows mdm enrollment")
	}
	return nil
}

// consumeHostOneTimeEnrollSecret records the use of a one-time enroll secret
// by one enrollment plane, inside the enrollment transaction so the node key
// rotation and the consumption commit or roll back together. matchedHostID is
// the host row the enrollment landed on (a freshly inserted row is fine as
// long as the bound host no longer exists). matchedAgentEnrolled is whether an
// agent had enrolled as that row before this enrollment updated it.
func consumeHostOneTimeEnrollSecret(ctx context.Context, tx sqlx.ExtContext, id uint, plane fleet.EnrollmentPlane, matchedHostID uint,
	matchedAgentEnrolled bool,
) error {
	if err := checkHostOneTimeEnrollSecretDB(ctx, tx, id, plane, matchedHostID, matchedAgentEnrolled, true); err != nil {
		return err
	}

	var column string
	switch plane {
	case fleet.EnrollmentPlaneOrbit:
		column = "orbit_used_at"
	case fleet.EnrollmentPlaneOsquery:
		column = "osquery_used_at"
	default:
		return ctxerr.Errorf(ctx, "unknown enrollment plane %q", plane)
	}
	// host_id is recorded on first use, which matters only for an enrollment-bound (Windows) secret.
	if _, err := tx.ExecContext(ctx,
		`UPDATE host_one_time_enroll_secrets
		 SET `+column+` = NOW(6), consumed_at = COALESCE(consumed_at, NOW(6)), host_id = COALESCE(host_id, ?)
		 WHERE id = ?`, matchedHostID, id); err != nil {
		return ctxerr.Wrap(ctx, err, "consume one-time enroll secret")
	}
	return nil
}

// checkHostOneTimeEnrollSecretDB returns an EnrollmentRejectedError when the one-time enroll secret may not enroll the plane
// over matchedHostID. matchedAgentEnrolled is whether an agent had enrolled as that host before this enrollment. lock takes the
// row lock that consuming the secret needs.
func checkHostOneTimeEnrollSecretDB(ctx context.Context, q sqlx.QueryerContext, id uint, plane fleet.EnrollmentPlane,
	matchedHostID uint, matchedAgentEnrolled, lock bool,
) error {
	// consumed_at is written with the database clock, so the window is judged
	// there too rather than against this server's clock.
	var s struct {
		fleet.HostOneTimeEnrollSecret
		OutsideWindow bool `db:"outside_window"`
	}
	stmt := `SELECT ` + hostOneTimeEnrollSecretColumns + `,
			(consumed_at IS NOT NULL AND consumed_at < NOW(6) - INTERVAL ? SECOND) AS outside_window
		FROM host_one_time_enroll_secrets WHERE id = ?`
	if lock {
		stmt += ` FOR UPDATE`
	}
	err := sqlx.GetContext(ctx, q, &s, stmt, int64(fleet.HostOneTimeEnrollSecretSecondPlaneWindow/time.Second), id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// Deleted between lookup and consumption (admin rotation or MDM reset).
		return ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedOneTimeSecretSpent}, "one-time enroll secret no longer exists")
	case err != nil:
		return ctxerr.Wrap(ctx, err, "load one-time enroll secret")
	}

	if s.HostID != nil && *s.HostID != matchedHostID {
		var boundExists bool
		if err := sqlx.GetContext(ctx, q, &boundExists, `SELECT EXISTS (SELECT 1 FROM hosts WHERE id = ?)`, *s.HostID); err != nil {
			return ctxerr.Wrap(ctx, err, "check bound host for one-time enroll secret")
		}
		if boundExists {
			return ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedOneTimeSecretIdentifierMismatch, HostID: s.HostID},
				"one-time enroll secret bound to another host")
		}
	}

	// A secret minted before its host was known is bound only to its MDM enrollment, so the identifiers its agent presents are only a
	// claim, and landing on the wrong host rotates that host's node key. So it may land on a new host, on one no agent has enrolled as
	// (a pending Autopilot host), or on one already linked to this enrollment. Never on a host another Windows MDM enrollment claims,
	// or that isn't Windows by its stored platform, since the agent's is self-reported.
	if s.HostID == nil && s.MDMWindowsEnrollmentID != nil {
		var claimed bool
		if err := sqlx.GetContext(ctx, q, &claimed, `
			SELECT EXISTS (
				SELECT 1 FROM hosts h JOIN mdm_windows_enrollments mwe ON mwe.host_uuid = h.uuid
				WHERE h.id = ? AND h.uuid != '' AND mwe.id != ?
			) OR EXISTS (
				SELECT 1 FROM hosts WHERE id = ? AND platform NOT IN ('', 'windows')
			) OR (? AND NOT EXISTS (
				SELECT 1 FROM hosts h JOIN mdm_windows_enrollments mwe ON mwe.host_uuid = h.uuid
				WHERE h.id = ? AND h.uuid != '' AND mwe.id = ?
			))`, matchedHostID, *s.MDMWindowsEnrollmentID, matchedHostID,
			matchedAgentEnrolled, matchedHostID, *s.MDMWindowsEnrollmentID); err != nil {
			return ctxerr.Wrap(ctx, err, "check windows mdm enrollment claims on matched host")
		}
		if claimed {
			return ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedOneTimeSecretIdentifierMismatch, HostID: &matchedHostID},
				"one-time enroll secret landing on an enrolled host, a host claimed by another windows mdm enrollment, or not windows")
		}
	}

	if s.UsedAt(plane) != nil || s.OutsideWindow {
		return ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedOneTimeSecretSpent, HostID: s.HostID}, "one-time enroll secret already used")
	}
	return nil
}

// rejectSharedSecretForMDMManagedAppleHost refuses a shared enroll secret for a
// matched Apple host that is enrolled in Fleet MDM or assigned to Fleet in Apple
// Business Manager: such hosts get a one-time secret through the fleetd
// configuration profile and must enroll with it. Only a matched row is checked.
// A deleted, manually enrolled Mac is recreated only by fleetd enrolling again
// (MDM check-in recreates iOS/iPadOS hosts only), so the insert branch stays
// open to shared secrets for that host.
func rejectSharedSecretForMDMManagedAppleHost(ctx context.Context, hostID uint, facts hostEnrollmentFacts) error {
	if !fleet.IsApplePlatform(facts.Platform) {
		return nil
	}
	if facts.AppleMDMEnrolled || facts.AppleBusinessAssigned {
		return ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedSharedSecretForMDMManagedHost, HostID: &hostID},
			"shared enroll secret presented for MDM-managed Apple host")
	}
	return nil
}

// rejectSharedSecretForMDMManagedAppleSerial refuses a shared enroll secret that would insert a host with the serial of an
// Apple host that is enrolled in Fleet MDM, or assigned to Fleet in Apple Business Manager, under another UUID. Enrollment
// doesn't match such a host by serial, so rejectSharedSecretForMDMManagedAppleHost never sees it.
func rejectSharedSecretForMDMManagedAppleSerial(ctx context.Context, tx sqlx.ExtContext, serial, hardwareUUID string) error {
	if serial == "" {
		return nil
	}
	var hostID uint
	err := sqlx.GetContext(ctx, tx, &hostID, `
		SELECT h.id FROM hosts h
		WHERE h.hardware_serial = ? AND h.platform IN ('darwin', 'ios', 'ipados') AND h.uuid <> '' AND h.uuid <> ? AND (
			EXISTS (SELECT 1 FROM nano_enrollments ne WHERE ne.id = h.uuid AND ne.enabled = 1) OR
			EXISTS (SELECT 1 FROM host_dep_assignments hda WHERE hda.host_id = h.id AND hda.deleted_at IS NULL)
		)
		ORDER BY h.id LIMIT 1`, serial, hardwareUUID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return ctxerr.Wrap(ctx, err, "check MDM management of host with enrolling serial")
	}
	return ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedSharedSecretForMDMManagedHost, HostID: &hostID},
		"shared enroll secret presented for the serial of an MDM-managed Apple host")
}

// rejectSharedSecretForMDMManagedWindowsHost refuses a shared enroll secret for a matched Windows host that is enrolled in Fleet MDM,
// so that another machine cannot take the host over by presenting its identifiers. Such a host gets a one-time secret through the
// Fleetd enroll secret profile, which an admin resends when fleetd has to enroll again. An enrollment row linked to the host is the
// signal: an unenroll alert or a re-enrollment of the device deletes it. A wipe or reset that the host acknowledged lets orbit in,
// since the device comes back without fleetd or its MDM enrollment, as from a provisioning package with a shared secret. osquery
// waits for orbit, whose enrollment clears that status. The fleetd install that enrolled a host held for zero-touch sign-in proves
// itself with its install key. A host that would be inserted instead is checked by rejectSharedSecretForMDMLinkedWindowsUUID.
func rejectSharedSecretForMDMManagedWindowsHost(
	ctx context.Context, tx sqlx.ExtContext, hostID uint, platform string, plane fleet.EnrollmentPlane, zeroTouchInstallKey string,
) error {
	if platform != "windows" {
		return nil
	}
	// A host registered in Windows Autopilot is an MDM host from the start, so it is only matched with a one-time
	// secret. An exception is the osquery first enrollment of a host whose orbit enrolled with a shared secret. orbit
	// enrolls the device in MDM within seconds, so there is a race between MDM and osquery.
	var s struct {
		Autopilot              bool `db:"autopilot"`
		Linked                 bool `db:"linked"`
		Wiped                  bool `db:"wiped"`
		FirstOsqueryAfterOrbit bool `db:"first_osquery_after_shared_orbit"`
	}
	err := sqlx.GetContext(ctx, tx, &s, `
		SELECT
			EXISTS (SELECT 1 FROM host_autopilot_devices had WHERE had.host_id = h.id AND had.deleted_at IS NULL) AS autopilot,
			EXISTS (SELECT 1 FROM mdm_windows_enrollments mwe WHERE mwe.host_uuid = h.uuid AND h.uuid != '') AS linked,
			`+windowsWipeAcknowledged+` AS wiped,
			(h.orbit_node_key IS NOT NULL AND (h.node_key IS NULL OR h.node_key = h.orbit_node_key) AND NOT EXISTS (
				SELECT 1 FROM host_one_time_enroll_secrets s WHERE s.host_id = h.id AND s.orbit_used_at IS NOT NULL
			)) AS first_osquery_after_shared_orbit
		FROM hosts h WHERE h.id = ?`, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "check Windows MDM management of matched host")
	}
	firstOsqueryEnrollment := plane == fleet.EnrollmentPlaneOsquery && s.FirstOsqueryAfterOrbit
	orbitBackFromWipe := plane == fleet.EnrollmentPlaneOrbit && s.Wiped
	if !s.Autopilot && (!s.Linked || orbitBackFromWipe || firstOsqueryEnrollment) {
		return nil
	}
	// The fleetd install that enrolled a host held for its end user's zero-touch sign-in enrolls again when it never got Fleet's
	// response, which can be after a reset, while the host is still linked to the device's earlier MDM enrollment.
	if !s.Autopilot && plane == fleet.EnrollmentPlaneOrbit && zeroTouchInstallKey != "" {
		_, sameInstall, err := windowsZeroTouchHeldInstallDB(ctx, tx, hostID, zeroTouchInstallKey)
		if err != nil || sameInstall {
			return err
		}
	}
	return ctxerr.Wrap(ctx,
		&fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedSharedSecretForMDMManagedHost, HostID: &hostID},
		"shared enroll secret presented for MDM-managed Windows host")
}

// MintAndroidOneTimeEnrollSecret returns the one-time enroll secret to put in the Fleet Android agent's managed configuration.
// The configuration is rebuilt whenever the host's apps or certificate templates change, so an unconsumed secret is returned
// again rather than churned. Once the agent has used it, the next build mints a fresh one, which is what lets the agent enroll
// again later.
func (ds *Datastore) MintAndroidOneTimeEnrollSecret(ctx context.Context, hostID uint) (string, error) {
	// Most builds find a live secret, so check without locking the host row first. The primary, because a replica could still
	// show a secret the agent just used. A secret bound to an earlier UUID of the host could never match the agent, so it isn't
	// reused.
	var live string
	err := sqlx.GetContext(ctx, ds.writer(ctx), &live, `
		SELECT s.secret FROM host_one_time_enroll_secrets s
		JOIN hosts h ON h.id = s.host_id AND h.platform = 'android' AND h.team_id <=> s.team_id AND h.uuid = s.hardware_uuid
		WHERE s.host_id = ? AND s.consumed_at IS NULL
		ORDER BY s.id DESC LIMIT 1`, hostID)
	switch {
	case err == nil:
		return live, nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", ctxerr.Wrap(ctx, err, "load live android one-time enroll secret")
	}

	var secret string
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var host struct {
			UUID           string `db:"uuid"`
			TeamID         *uint  `db:"team_id"`
			HardwareSerial string `db:"hardware_serial"`
		}
		// FOR UPDATE on the hosts row serializes concurrent mints for the same host, as in mintHostOneTimeEnrollSecret.
		err := sqlx.GetContext(ctx, tx, &host,
			`SELECT uuid, team_id, hardware_serial FROM hosts WHERE id = ? AND platform = 'android' FOR UPDATE`, hostID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ctxerr.Wrap(ctx, notFound("Host").WithID(hostID), "minting android one-time enroll secret")
		case err != nil:
			return ctxerr.Wrap(ctx, err, "load android host for one-time enroll secret")
		}
		if host.UUID == "" {
			return ctxerr.Errorf(ctx, "android host %d has no uuid to bind a one-time enroll secret to", hostID)
		}

		var existing struct {
			ID     uint   `db:"id"`
			Secret string `db:"secret"`
		}
		err = sqlx.GetContext(ctx, tx, &existing, `
			SELECT id, secret FROM host_one_time_enroll_secrets
			WHERE host_id = ? AND hardware_uuid = ? AND consumed_at IS NULL ORDER BY id DESC LIMIT 1`,
			hostID, host.UUID)
		switch {
		case err == nil:
			// The host may have moved fleets since the secret was minted, and the secret's fleet is the one enrollment uses.
			if _, err := tx.ExecContext(ctx, `UPDATE host_one_time_enroll_secrets SET team_id = ? WHERE id = ?`,
				host.TeamID, existing.ID); err != nil {
				return ctxerr.Wrap(ctx, err, "update fleet of android one-time enroll secret")
			}
			secret = existing.Secret
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return ctxerr.Wrap(ctx, err, "load unconsumed android one-time enroll secret")
		}

		tok, err := fleet.GenerateRandom32ByteEntropyURLSafeToken()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "generate android one-time enroll secret")
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO host_one_time_enroll_secrets
				(secret, host_id, team_id, platform, hardware_uuid, hardware_serial)
			VALUES (?, ?, ?, 'android', ?, ?)`,
			string(tok), hostID, host.TeamID, host.UUID, host.HardwareSerial); err != nil {
			return ctxerr.Wrap(ctx, err, "insert android one-time enroll secret")
		}
		secret = string(tok)
		return nil
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

// rejectSharedSecretForMDMManagedAndroidHost refuses a shared enroll secret for a matched Android host. Android hosts are only
// created by Android MDM enrollment, and the Fleet Android agent gets a one-time secret through its managed configuration, so a
// shared secret landing on one can only be another device presenting the host's identifiers. platform is the matched row's.
func rejectSharedSecretForMDMManagedAndroidHost(ctx context.Context, hostID uint, platform string) error {
	if platform != "android" {
		return nil
	}
	return ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedSharedSecretForMDMManagedHost, HostID: &hostID},
		"shared enroll secret presented for android host")
}

// isAndroidOneTimeEnrollSecret reports whether the one-time enroll secret was minted for an Android host.
func isAndroidOneTimeEnrollSecret(ctx context.Context, tx sqlx.QueryerContext, secretID uint) (bool, error) {
	var platform string
	err := sqlx.GetContext(ctx, tx, &platform, `SELECT platform FROM host_one_time_enroll_secrets WHERE id = ?`, secretID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, ctxerr.Wrap(ctx, err, "load one-time enroll secret platform")
	}
	return platform == "android", nil
}

// androidOneTimeSecretHost returns the Android host an Android one-time enroll secret is bound to, which the orbit enrollment
// lands on whatever other row shares the device's identifiers, and whether the secret is an Android one at all. The host is
// nil when the secret isn't an Android one or its host no longer exists. Matching by identifier would otherwise land on any
// row already holding the device's ID as its osquery identifier (a legacy duplicate of the device, or a row another machine
// enrolled with that ID), and the secret's host binding would refuse the real agent there for good. That row's osquery
// identifier is cleared, since the identifier is unique and the bound host takes it. The identifier must be the device's ID,
// the one the secret is bound to, so the secret can't take another host's identifier.
func (ds *Datastore) androidOneTimeSecretHost(
	ctx context.Context, tx sqlx.ExtContext, secretID uint, osqueryIdentifier string,
) (*enrolledHostInfo, bool, error) {
	var row struct {
		SecretPlatform string     `db:"secret_platform"`
		SecretUUID     string     `db:"secret_uuid"`
		ID             *uint      `db:"id"`
		LastEnrolledAt *time.Time `db:"last_enrolled_at"`
		OrbitEnrolled  bool       `db:"orbit_enrolled"`
		HasUUID        bool       `db:"has_uuid"`
	}
	err := sqlx.GetContext(ctx, tx, &row, `
		SELECT s.platform AS secret_platform, s.hardware_uuid AS secret_uuid, h.id, h.last_enrolled_at,
			COALESCE(h.orbit_node_key IS NOT NULL, FALSE) AS orbit_enrolled, COALESCE(h.uuid <> '', FALSE) AS has_uuid
		FROM host_one_time_enroll_secrets s
		LEFT JOIN hosts h ON h.id = s.host_id AND h.platform = 'android'
		WHERE s.id = ?`, secretID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, false, nil
	case err != nil:
		return nil, false, ctxerr.Wrap(ctx, err, "load host of android one-time enroll secret")
	}
	if row.SecretPlatform != "android" {
		return nil, false, nil
	}
	if row.ID == nil {
		return nil, true, nil
	}
	if !strings.EqualFold(osqueryIdentifier, row.SecretUUID) {
		return nil, true, ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedOneTimeSecretIdentifierMismatch, HostID: row.ID},
			"android one-time enroll secret presented another osquery identifier")
	}

	res, err := tx.ExecContext(ctx, `UPDATE hosts SET osquery_host_id = NULL WHERE osquery_host_id = ? AND id <> ?`, osqueryIdentifier, *row.ID)
	if err != nil {
		return nil, true, ctxerr.Wrap(ctx, err, "detach osquery identifier from another host for android one-time enroll secret")
	}
	if n, _ := res.RowsAffected(); n > 0 {
		ds.logger.WarnContext(ctx, "android one-time enroll secret: cleared the osquery identifier of another host holding the device's ID",
			"host_id", *row.ID, "identifier", osqueryIdentifier)
	}

	info := &enrolledHostInfo{
		ID: *row.ID, Platform: "android", HasUUID: row.HasUUID, OrbitEnrolled: row.OrbitEnrolled,
	}
	if row.LastEnrolledAt != nil {
		info.LastEnrolledAt = *row.LastEnrolledAt
	}
	return info, true, nil
}

// rejectAndroidDeviceIdentifiers refuses an enrollment whose hardware UUID or osquery identifier is the enterprise-specific ID
// of an Android device Fleet manages, unless it presented that device's own one-time secret. The device record outlives a
// deleted host, and a row holding the ID would be matched by the Fleet Android agent's own enrollment (by osquery identifier)
// or adopted by Android enrollment (by UUID), keeping the node key of whoever enrolled it.
func rejectAndroidDeviceIdentifiers(ctx context.Context, tx sqlx.QueryerContext, reason string, identifiers ...string) error {
	var ids []string
	for _, id := range identifiers {
		if id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	// The device's host, when it still exists, is named in the rejection so the attempt is attributed to it.
	stmt, args, err := sqlx.In(`
		SELECT h.id FROM android_devices ad LEFT JOIN hosts h ON h.id = ad.host_id
		WHERE ad.enterprise_specific_id IN (?) LIMIT 1`, ids)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build android device lookup for enrolling identifiers")
	}
	var devices []struct {
		HostID *uint `db:"id"`
	}
	if err := sqlx.SelectContext(ctx, tx, &devices, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "check android device with enrolling identifiers")
	}
	if len(devices) == 1 {
		return ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: reason, HostID: devices[0].HostID},
			"enrollment presented the identifier of an android device")
	}
	return nil
}
