package mysql

// Apple MDM enrollment and unenrollment in the datastore.
//
// Belongs here: enrollment profiles and their tokens, matching a check-in or OTA enrollment to a
// host and creating or updating that host, rejected check-ins, turning MDM off, resets on
// (re-)enrollment, nanoMDM device and user enrollments, enrollment references, and enrolled devices
// whose host was deleted.
//
// Does not belong here: hosts and assignments that come from Apple Business (apple_mdm_dep.go),
// enrollment and SCEP challenges (apple_mdm_challenges.go), certificate renewal
// (apple_mdm_cert_renewal.go), and IdP accounts (mdm_idp_accounts.go).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	nanomdm_mysql "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/storage/mysql"

	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

func isAppleHostConnectedToFleetMDM(ctx context.Context, q sqlx.QueryerContext, h *fleet.Host) (bool, error) {
	var uuid string

	// safe to use with interpolation rather than prepared statements because we're using a numeric
	// ID here
	err := sqlx.GetContext(ctx, q, &uuid, fmt.Sprintf(`
	  SELECT ne.id
	  FROM nano_enrollments ne
	    JOIN hosts h ON h.uuid = ne.id
	    JOIN host_mdm hm ON hm.host_id = h.id
	  WHERE h.id = %d
	    AND ne.enabled = 1
	    AND ne.type IN ('Device', 'User Enrollment (Device)')
	    AND hm.enrolled = 1 LIMIT 1
	`, h.ID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}

		return false, err
	}

	return true, nil
}

func (ds *Datastore) NewMDMAppleEnrollmentProfile(
	ctx context.Context,
	payload fleet.MDMAppleEnrollmentProfilePayload,
) (*fleet.MDMAppleEnrollmentProfile, error) {
	res, err := ds.writer(ctx).ExecContext(
		ctx,
		`
INSERT INTO
    mdm_apple_enrollment_profiles (token, type, dep_profile)
VALUES (?, ?, ?)
ON DUPLICATE KEY UPDATE
    token = VALUES(token),
    type = VALUES(type),
    dep_profile = VALUES(dep_profile)
`,
		payload.Token, payload.Type, payload.DEPProfile,
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err)
	}
	id, _ := res.LastInsertId()
	return &fleet.MDMAppleEnrollmentProfile{
		ID:         uint(id), //nolint:gosec // dismiss G115
		Token:      payload.Token,
		Type:       payload.Type,
		DEPProfile: payload.DEPProfile,
	}, nil
}

func (ds *Datastore) GetMDMAppleEnrollmentProfileByToken(ctx context.Context, token string) (*fleet.MDMAppleEnrollmentProfile, error) {
	var enrollment fleet.MDMAppleEnrollmentProfile
	if err := sqlx.GetContext(
		ctx, ds.reader(ctx),
		&enrollment,
		`
SELECT
    id,
    token,
    type,
    dep_profile,
    created_at,
    updated_at
FROM
    mdm_apple_enrollment_profiles
WHERE
    token = ? OR (previous_token = ? AND previous_token_expires_at > NOW(6))
`,
		token, token,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMAppleEnrollmentProfile"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get enrollment profile by token")
	}
	return &enrollment, nil
}

func (ds *Datastore) RotateMDMAppleAutomaticEnrollmentToken(ctx context.Context, newToken string, gracePeriod time.Duration, profileUpdateJob *fleet.Job) (*time.Time, error) {
	if newToken == "" {
		return nil, ctxerr.New(ctx, "new automatic enrollment token is required")
	}
	if gracePeriod < 0 {
		return nil, ctxerr.New(ctx, "grace period can't be negative")
	}
	if profileUpdateJob == nil {
		return nil, ctxerr.New(ctx, "profile update job is required")
	}

	var previousTokenExpiresAt *time.Time
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// MySQL evaluates single-table UPDATE assignments left to right, so
		// previous_token gets the token being replaced.
		const rotateStmt = `
UPDATE mdm_apple_enrollment_profiles
SET
    previous_token = IF(? > 0, token, NULL),
    previous_token_expires_at = IF(? > 0, NOW(6) + INTERVAL ? MICROSECOND, NULL),
    token = ?
WHERE
    type = ? AND token IS NOT NULL AND token != ''`
		micros := gracePeriod.Microseconds()
		res, err := tx.ExecContext(ctx, rotateStmt, micros, micros, micros, newToken, fleet.MDMAppleEnrollmentTypeAutomatic)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "rotate automatic enrollment token")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ctxerr.Wrap(ctx, notFound("MDMAppleEnrollmentProfile"), "rotate automatic enrollment token")
		}

		const expiresStmt = `SELECT previous_token_expires_at FROM mdm_apple_enrollment_profiles WHERE type = ?`
		if err := sqlx.GetContext(ctx, tx, &previousTokenExpiresAt, expiresStmt, fleet.MDMAppleEnrollmentTypeAutomatic); err != nil {
			return ctxerr.Wrap(ctx, err, "get previous automatic enrollment token expiration")
		}

		// Queued in the same transaction so the new token is never stored without
		// the job that publishes it to Apple. Otherwise a retry after a failed
		// enqueue would rotate again and drop the token Apple still advertises.
		if _, err := insertJobDB(ctx, tx, profileUpdateJob); err != nil {
			return ctxerr.Wrap(ctx, err, "queue automatic enrollment profile update job")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return previousTokenExpiresAt, nil
}

func (ds *Datastore) GetMDMAppleEnrollmentProfileByType(ctx context.Context, typ fleet.MDMAppleEnrollmentType) (*fleet.MDMAppleEnrollmentProfile, error) {
	var enrollment fleet.MDMAppleEnrollmentProfile
	if err := sqlx.GetContext(
		ctx, ds.writer(ctx), // use writer as it is used just after creation in some cases
		&enrollment,
		`
SELECT
    id,
    token,
    type,
    dep_profile,
    created_at,
    updated_at
FROM
    mdm_apple_enrollment_profiles
WHERE
    type = ?
`,
		typ,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMAppleEnrollmentProfile"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get enrollment profile by type")
	}
	return &enrollment, nil
}

func (ds *Datastore) MDMAppleUpsertHost(ctx context.Context, mdmHost *fleet.Host, personalType fleet.PersonalEnrollmentType,
	opts ...fleet.MDMAppleIngestOption,
) error {
	var cfg fleet.MDMAppleIngestConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	appCfg, err := ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "mdm apple upsert host get app config")
	}
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return ingestMDMAppleDeviceFromCheckinDB(ctx, tx, mdmHost, ds.logger, appCfg, personalType, cfg.SerialAttested)
	})
}

func ingestMDMAppleDeviceFromCheckinDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	mdmHost *fleet.Host,
	logger *slog.Logger,
	appCfg *fleet.AppConfig,
	personalType fleet.PersonalEnrollmentType,
	serialAttested bool,
) error {
	if mdmHost.HardwareSerial == "" {
		return ctxerr.New(ctx, "ingest mdm apple host from checkin expected device serial number but got empty string")
	}
	if mdmHost.UUID == "" {
		return ctxerr.New(ctx, "ingest mdm apple host from checkin expected unique device id but got empty string")
	}

	accountDriven := personalType == fleet.PersonalEnrollmentTypeAccountDriven
	enrolledHostInfo, err := matchAppleMDMCheckinHost(ctx, tx, mdmHost.UUID, mdmHost.HardwareSerial, accountDriven)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return insertMDMAppleHostDB(ctx, tx, mdmHost, logger, appCfg, personalType)

	case err != nil:
		return ctxerr.Wrap(ctx, err, "get mdm apple host by serial number or udid")

	default:
		if err := rejectAppleMDMCheckinDB(ctx, tx, logger, mdmHost.UUID, mdmHost.HardwareSerial, accountDriven, serialAttested,
			enrolledHostInfo); err != nil {
			return err
		}
		takenFromAgent := agentClaimedAppleHost(enrolledHostInfo, mdmHost.UUID)
		if takenFromAgent {
			if err := takeAppleHostFromAgentDB(ctx, tx, logger, enrolledHostInfo, mdmHost.UUID, mdmHost.HardwareSerial); err != nil {
				return err
			}
			// The host's fleet is the agent's choice. Apple Business's is the one its device would otherwise be in.
			if enrolledHostInfo.AppleBusinessAssigned {
				if err := moveHostToAppleBusinessDefaultFleetDB(ctx, tx, enrolledHostInfo.ID, mdmHost.Platform); err != nil {
					return err
				}
			}
		}
		if err := updateMDMAppleHostDB(ctx, tx, enrolledHostInfo.ID, mdmHost, appCfg, personalType); err != nil {
			return err
		}
		// An Apple TV synced before tvOS was a platform was created as a macOS host, with its label.
		if takenFromAgent || (enrolledHostInfo.Platform != mdmHost.Platform && fleet.IsAppleTVPlatform(mdmHost.Platform)) {
			return upsertMDMAppleHostLabelMembershipDB(ctx, tx, logger, fleet.Host{ID: enrolledHostInfo.ID, Platform: mdmHost.Platform})
		}
		return nil
	}
}

// matchAppleMDMCheckinHost returns the host an Apple MDM check-in with the device's UUID (its enrollment ID when
// accountDriven) and serial lands on.
func matchAppleMDMCheckinHost(ctx context.Context, q sqlx.QueryerContext, uuid, serial string, accountDriven bool) (*enrolledHostInfo, error) {
	// An account-driven user enrollment's serial is its enrollment ID, chosen by the device, so it's never matched
	// against other hosts' serials.
	if accountDriven {
		serial = ""
	}
	// MDM is necessarily enabled if this gets called, always pass true for that parameter.
	return matchHostDuringEnrollment(ctx, q, mdmEnroll, true, "", uuid, serial, "", "")
}

// rejectAppleMDMCheckinDB returns a ConflictError when an Apple MDM check-in may not land on matched, the host it
// matched. The check-in wrapper runs it to answer the device, since errors from Fleet's check-in service never reach the
// device, and the check-in upsert runs it again in its transaction.
func rejectAppleMDMCheckinDB(ctx context.Context, q sqlx.QueryerContext, logger *slog.Logger, uuid, serial string,
	accountDriven, serialAttested bool, matched *enrolledHostInfo,
) error {
	if accountDriven {
		taken, err := accountDrivenEnrollmentIDTaken(ctx, q, uuid)
		if err != nil {
			return err
		}
		if taken {
			logger.InfoContext(ctx, "refusing MDM check-in: enrollment ID matches another host", "enrollment_id", uuid)
			return ctxerr.Wrap(ctx, errAccountDrivenEnrollmentIDTaken())
		}
	}

	if agentClaimedAppleHost(matched, uuid) {
		if err := refuseAppleHostTakeover(ctx, logger, matched, uuid, serial, serialAttested); err != nil {
			return err
		}
	}

	// A host matched by the self-reported serial gets its UUID rewritten by updateMDMAppleHostDB, so the serial
	// mustn't be enrolled under another UUID. Hosts can share a serial, and the match picks the lowest ID, so
	// every host with the serial is checked, not just the matched one.
	// hosts.uuid compares case-insensitively, like the match that found this host.
	if strings.EqualFold(matched.UUID, uuid) || serial == "" {
		return nil
	}
	enrolledUUID, err := enrolledUUIDForSerial(ctx, q, serial, uuid)
	if err != nil {
		return err
	}
	if enrolledUUID != "" {
		logger.InfoContext(ctx, "refusing MDM check-in: serial is enrolled under another UUID",
			"serial", serial, "claimed_uuid", uuid, "enrolled_uuid", enrolledUUID)
		return ctxerr.Wrap(ctx, errSerialEnrolledUnderAnotherUUID())
	}
	return nil
}

// agentClaimedAppleHost reports whether an Apple MDM device with uuid matched a host only an agent has enrolled as, under
// a UUID that isn't the device's. The host's identifiers are then the agent's own report, and not this device's. That
// covers a match by the device's serial, and by the device's UUID used as the agent's osquery identifier. A host matched
// by the identifier without a UUID of its own can't be told apart from the device's own osquery, so it isn't covered.
func agentClaimedAppleHost(matched *enrolledHostInfo, uuid string) bool {
	if matched.State() != hostEnrollmentStateAgentOnly || strings.EqualFold(matched.UUID, uuid) {
		return false
	}
	return matched.MatchedBy == hostMatchedByAppleSerial || matched.HasUUID
}

// refuseAppleHostTakeover returns a ConflictError when an Apple MDM device may not take matched, a host an agent enrolled
// as (agentClaimedAppleHost). Taking it rests on Apple vouching for the device's serial; without that, the device's claim
// is as unproven as the agent's. Matched by the agent's osquery identifier, the host must also have no serial or the
// device's: Apple doesn't vouch for every device's UDID (ACME binds the serial only), so a device could present another
// machine's identifier.
func refuseAppleHostTakeover(ctx context.Context, logger *slog.Logger, matched *enrolledHostInfo, uuid, serial string,
	serialAttested bool,
) error {
	if !serialAttested {
		logger.InfoContext(ctx, "refusing Apple MDM enrollment: host an agent enrolled as, and the device's serial isn't attested",
			"host_id", matched.ID, "serial", serial, "claimed_uuid", uuid, "agent_uuid", matched.UUID)
		return ctxerr.Wrap(ctx, errAppleHostClaimedByAgent())
	}
	if matched.MatchedBy == hostMatchedByOsqueryIdentifier && matched.HardwareSerial != "" &&
		!strings.EqualFold(matched.HardwareSerial, serial) {
		logger.InfoContext(ctx, "refusing Apple MDM enrollment: identifier of a host an agent enrolled as with another serial",
			"host_id", matched.ID, "serial", serial, "host_serial", matched.HardwareSerial, "claimed_uuid", uuid)
		return ctxerr.Wrap(ctx, errAppleIdentifierOfAnotherHost())
	}
	return nil
}

// takeAppleHostFromAgentDB gives an Apple MDM device the host an agent claimed with the device's serial
// (agentClaimedAppleHost). The agent loses its identifier and credentials, so it enrolls again as a host of its own
// instead of matching this one. The caller decides the host's fleet.
func takeAppleHostFromAgentDB(ctx context.Context, tx sqlx.ExtContext, logger *slog.Logger, matched *enrolledHostInfo, uuid, serial string) error {
	if _, err := tx.ExecContext(ctx,
		// The device's UUID and serial too, so that an OTA enrollment's host creation, which finds hosts by serial, finds
		// this one instead of adding another.
		`UPDATE hosts SET osquery_host_id = ?, uuid = ?, hardware_serial = ?, orbit_node_key = NULL, node_key = NULL WHERE id = ?`,
		uuid, uuid, serial, matched.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear agent identity of apple host")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM host_device_auth WHERE host_id = ?`, matched.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear agent device token of apple host")
	}
	// The agent reported these, for its fleet's policies.
	if err := deleteAllPolicyMemberships(ctx, tx, matched.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear agent policy results of apple host")
	}
	// What the agent reported about its own machine, which isn't this device. The built-in labels come back with the
	// device's platform once the host is updated.
	for _, table := range appleHostRefsTakenFromAgent {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("DELETE FROM %s WHERE host_id = ?", table), matched.ID); err != nil {
			return ctxerr.Wrapf(ctx, err, "clear agent %s of apple host", table)
		}
	}
	// Through queries, since query_results is only indexed by query first: a delete by host_id alone scans every
	// host's results.
	if _, err := tx.ExecContext(ctx,
		`DELETE qr FROM queries q JOIN query_results qr ON qr.query_id = q.id AND qr.host_id = ?`, matched.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear agent query_results of apple host")
	}
	// The agent's host identity certificate would otherwise make every enrollment over the host prove it holds that
	// certificate, which the device's own fleetd can't.
	if _, err := tx.ExecContext(ctx, `UPDATE host_identity_scep_certificates SET revoked = 1 WHERE host_id = ? AND revoked = 0`,
		matched.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "revoke agent host identity certificates of apple host")
	}
	never := common_mysql.GetDefaultNonZeroTime()
	if _, err := tx.ExecContext(ctx, `UPDATE hosts SET label_updated_at = ?, policy_updated_at = ?, detail_updated_at = ? WHERE id = ?`,
		never, never, never, matched.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "reset agent report times of apple host")
	}
	logger.WarnContext(ctx, "Apple MDM enrollment took a host an agent had enrolled as with the device's serial",
		"host_id", matched.ID, "serial", serial, "agent_uuid", matched.UUID, "device_uuid", uuid,
		"apple_business_assigned", matched.AppleBusinessAssigned)
	return nil
}

// appleHostRefsTakenFromAgent are the tables cleared when an Apple MDM device takes a host from an agent: what an MDM
// re-enrollment clears, and what it keeps because the re-enrolling device is the same machine.
var appleHostRefsTakenFromAgent = append(slices.Clone(appleHostRefsForMDMReset),
	"host_software",
	"host_software_installed_paths",
	"host_users",
	"host_orbit_info",
	"host_additional",
	"scheduled_query_stats",
	"host_disk_encryption_keys",
)

// moveHostToAppleBusinessDefaultFleetDB moves a host to the default fleet for its platform of the Apple Business token
// it's assigned through, or to no fleet when the token has none.
func moveHostToAppleBusinessDefaultFleetDB(ctx context.Context, tx sqlx.ExtContext, hostID uint, platform string) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE hosts h SET h.team_id = (
			SELECT CASE ?
				WHEN 'ios' THEN abt.ios_default_team_id
				WHEN 'ipados' THEN abt.ipados_default_team_id
				WHEN 'tvos' THEN abt.tvos_default_team_id
				ELSE abt.macos_default_team_id
			END
			FROM host_dep_assignments hda JOIN abm_tokens abt ON abt.id = hda.abm_token_id
			WHERE hda.host_id = h.id AND hda.deleted_at IS NULL
		) WHERE h.id = ?`, platform, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "move host to apple business default fleet")
	}
	return nil
}

func (ds *Datastore) RejectAppleMDMCheckin(ctx context.Context, uuid, serial string, accountDriven, serialAttested bool) error {
	if uuid == "" {
		return nil
	}
	// The primary, like the check-in upsert this runs ahead of.
	q := ds.writer(ctx)
	matched, err := matchAppleMDMCheckinHost(ctx, q, uuid, serial, accountDriven)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return ctxerr.Wrap(ctx, err, "match host for apple mdm check-in")
	}
	return rejectAppleMDMCheckinDB(ctx, q, ds.logger, uuid, serial, accountDriven, serialAttested, matched)
}

func errAppleHostClaimedByAgent() error {
	return &fleet.ConflictError{
		Message: "This device's serial number belongs to another host. Delete that host, then try again.",
	}
}

func errAppleIdentifierOfAnotherHost() error {
	return &fleet.ConflictError{
		Message: "This device's identifier belongs to another host. Delete that host, then try again.",
	}
}

func errSerialEnrolledUnderAnotherUUID() error {
	return &fleet.ConflictError{
		Message: "This device's serial number belongs to a host that's already enrolled. Delete the host or turn off MDM, then try again.",
	}
}

func errAccountDrivenEnrollmentIDTaken() error {
	return &fleet.ConflictError{Message: "This enrollment ID belongs to another host."}
}

// accountDrivenEnrollmentIDTaken reports whether the device-chosen enrollment ID matches (by osquery_host_id, like
// matchHostDuringEnrollment) a host that isn't the enrollment's own earlier one, e.g. another device's hardware UUID.
// An account-driven enrollment's host always has its enrollment ID as both UUID and serial (see
// lifecycle.resetApple), which a real device's host never does.
func accountDrivenEnrollmentIDTaken(ctx context.Context, q sqlx.QueryerContext, enrollmentID string) (bool, error) {
	var taken bool
	if err := sqlx.GetContext(ctx, q, &taken, `
		SELECT EXISTS(SELECT 1 FROM hosts h WHERE h.osquery_host_id = ?
 			AND NOT (h.uuid = ? AND h.hardware_serial = ? AND EXISTS (
 				SELECT 1 FROM host_mdm hm WHERE hm.host_id = h.id AND hm.personal_enrollment_type = 'account_driven')))`,
		enrollmentID, enrollmentID, enrollmentID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "checking for another host with the enrollment ID")
	}
	return taken, nil
}

// enrolledUUIDForSerial returns the UUID of a host with the serial that's enrolled under a UUID other than uuid, or ""
// if there's none.
func enrolledUUIDForSerial(ctx context.Context, q sqlx.QueryerContext, serial, uuid string) (string, error) {
	var enrolledUUID string
	err := sqlx.GetContext(ctx, q, &enrolledUUID, `
		SELECT h.uuid FROM hosts h
		JOIN nano_enrollments ne ON ne.device_id = h.uuid AND ne.enabled = 1
		WHERE h.hardware_serial = ? AND h.uuid != ?
		LIMIT 1`, serial, uuid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "checking for an enrolled host with the same serial")
	}
	return enrolledUUID, nil
}

func mdmHostEnrollFields(mdmHost *fleet.Host) (refetchRequested bool, lastEnrolledAt time.Time) {
	supportsOsquery := mdmHost.SupportsOsquery()
	lastEnrolledAt, err := time.Parse("2006-01-02 15:04:05", server.NeverTimestamp)
	if err != nil {
		panic(err)
	}
	if !supportsOsquery {
		// Given the device does not have osquery, we set the last_enrolled_at as the MDM enroll time.
		lastEnrolledAt = time.Now()
	}
	// iOS/iPadOS/tvOS have no osquery, so their inventory only comes from MDM
	// refetch commands. Flag freshly-enrolled iPhones/iPads/Apple TVs so the
	// iphone_ipad_refetcher cron picks them up on its next tick instead of
	// waiting for the 1-hour staleness window — without this the host page
	// shows no installable software until the user manually clicks Refetch.
	refetchRequested = supportsOsquery || fleet.IsAppleMDMOnlyPlatform(mdmHost.Platform)
	return refetchRequested, lastEnrolledAt
}

func updateMDMAppleHostDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	hostID uint,
	mdmHost *fleet.Host,
	appCfg *fleet.AppConfig,
	personalType fleet.PersonalEnrollmentType,
) error {
	refetchRequested, lastEnrolledAt := mdmHostEnrollFields(mdmHost)

	// A host transitioning from company-owned to personal (BYOD) must not
	// keep vitals collected under the prior, non-personal enrollment. Both
	// reads below must happen before the UPDATE further down, which can
	// change hosts.uuid (matchHostDuringEnrollment may match an existing
	// host by hardware serial even when the incoming UUID differs) -- the
	// stale vitals are keyed by the host's *previous* UUID, not the new one.
	transitioningToPersonal := false
	var previousUUID string
	if personalType.IsPersonal() {
		var previouslyPersonal bool
		err := sqlx.GetContext(ctx, tx, &previouslyPersonal, `SELECT is_personal_enrollment FROM host_mdm WHERE host_id = ?`, hostID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ctxerr.Wrap(ctx, err, "get host mdm enrollment type")
		}
		transitioningToPersonal = err == nil && !previouslyPersonal
		if transitioningToPersonal {
			if err := sqlx.GetContext(ctx, tx, &previousUUID, `SELECT uuid FROM hosts WHERE id = ?`, hostID); err != nil {
				return ctxerr.Wrap(ctx, err, "load host uuid before update")
			}
		}
	}

	args := []any{
		mdmHost.HardwareSerial,
		mdmHost.UUID,
		mdmHost.HardwareModel,
		mdmHost.Platform,
		refetchRequested,
		// Set osquery_host_id to the device UUID only if it is not already set.
		mdmHost.UUID,
		hostID,
	}

	// Only update last_enrolled_at if this is an iOS/iPadOS/tvOS device.
	// macOS should not update last_enrolled_at as it is set when osquery enrolls.
	lastEnrolledAtColumn := ""
	if fleet.IsAppleMDMOnlyPlatform(mdmHost.Platform) {
		lastEnrolledAtColumn = "last_enrolled_at = ?,"
		args = append([]any{lastEnrolledAt}, args...)
	}

	updateStmt := fmt.Sprintf(`
		UPDATE hosts SET
			%s
			hardware_serial = ?,
			uuid = ?,
			hardware_model = ?,
			platform =  ?,
			refetch_requested = ?,
			osquery_host_id = COALESCE(NULLIF(osquery_host_id, ''), ?)
		WHERE id = ?`, lastEnrolledAtColumn)

	if _, err := tx.ExecContext(ctx, updateStmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "update mdm apple host")
	}

	mdmHost.ID = hostID

	// load the enrolled team id for that host, will be needed later in the
	// HostActionReset lifecycle
	if err := sqlx.GetContext(ctx, tx, &mdmHost.TeamID, `SELECT team_id FROM hosts WHERE id = ?`, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "load host team id")
	}

	// clear any host_mdm_actions following re-enrollment here
	if _, err := tx.ExecContext(ctx, `DELETE FROM host_mdm_actions WHERE host_id = ?`, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "error clearing mdm apple host_mdm_actions")
	}

	if transitioningToPersonal {
		if err := deleteHostMDMAppleDeviceVitalsDB(ctx, tx, previousUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "clear stale device vitals on enrollment type change")
		}
	}

	if err := upsertMDMAppleHostMDMInfoDB(ctx, tx, appCfg, appleMDMInfoFromCheckin, personalType, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert MDM info")
	}

	return nil
}

func insertMDMAppleHostDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	mdmHost *fleet.Host,
	logger *slog.Logger,
	appCfg *fleet.AppConfig,
	personalType fleet.PersonalEnrollmentType,
) error {
	refetchRequested, lastEnrolledAt := mdmHostEnrollFields(mdmHost)

	var args []any
	extraColumns := ""
	if mdmHost.TeamID != nil {
		extraColumns += "team_id,"
		args = append(args, *mdmHost.TeamID)
	}

	args = append(args, mdmHost.HardwareSerial,
		mdmHost.UUID,
		mdmHost.HardwareModel,
		mdmHost.Platform,
		lastEnrolledAt,
		server.NeverTimestamp,
		mdmHost.UUID,
		refetchRequested)

	var placeholders []string
	for range args {
		placeholders = append(placeholders, "?")
	}

	insertStmt := fmt.Sprintf(`
		INSERT INTO hosts (
			%s
			hardware_serial,
			uuid,
			hardware_model,
			platform,
			last_enrolled_at,
			detail_updated_at,
			osquery_host_id,
			refetch_requested
		) VALUES (%s)`, extraColumns, strings.Join(placeholders, ","))

	res, err := tx.ExecContext(
		ctx,
		insertStmt,
		args...,
	)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "insert mdm apple host")
	}

	id, err := res.LastInsertId()
	if err != nil {
		return ctxerr.Wrap(ctx, err, "last insert id mdm apple host")
	}
	if id < 1 {
		return ctxerr.Wrap(ctx, err, "ingest mdm apple host unexpected last insert id")
	}

	mdmHost.ID = uint(id)

	// Preserve any pre-existing display name (e.g. set by a prior fleetd
	// enrollment) so that the mdm_enrolled activity uses the most accurate
	// name and matches the fleet_enrolled activity for the same host.
	if err := insertHostDisplayNamesIfAbsent(ctx, tx, *mdmHost); err != nil {
		return ctxerr.Wrap(ctx, err, "ingest mdm apple host insert display names")
	}

	if err := upsertMDMAppleHostLabelMembershipDB(ctx, tx, logger, *mdmHost); err != nil {
		return ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert label membership")
	}

	if err := upsertMDMAppleHostMDMInfoDB(ctx, tx, appCfg, appleMDMInfoFromCheckin, personalType, mdmHost.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert MDM info")
	}
	return nil
}

// hostToCreateFromMDM defines a common set of parameters required to create
// host records without a pre-existing osquery enrollment from MDM flows like
// ADE ingestion or OTA enrollments
type hostToCreateFromMDM struct {
	// HardwareSerial should match the value for hosts.hardware_serial
	HardwareSerial string
	// HardwareModel should match the value for hosts.hardware_model
	HardwareModel string
	// PlatformHint is used to determine hosts.platform, if it:
	//
	// - contains "iphone" the platform is "ios"
	// - contains "ipod" the platform is "ios"
	// - contains "ipad" the platform is "ipados"
	// - contains "appletv" the platform is "tvos"
	// - otherwise the platform is "darwin"
	PlatformHint string
	// Optional UUID to be set before authenticate mdm
	UUID *string
}

// appleMDMDefaultTeamIDs are the resolved per-platform default team ids from an
// Apple Business token, used to pick each new host's team as it is created.
type appleMDMDefaultTeamIDs struct {
	macOS  *uint
	iOS    *uint
	iPadOS *uint
	tvOS   *uint
}

func createHostFromMDMDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	logger *slog.Logger,
	devices []hostToCreateFromMDM,
	source appleMDMInfoSource,
	personalType fleet.PersonalEnrollmentType,
	teamIDs appleMDMDefaultTeamIDs,
) (int64, []fleet.Host, error) {
	// NOTE: order of arguments for teams is important, see the CASE in the statement.
	args := []any{teamIDs.iOS, teamIDs.iPadOS, teamIDs.tvOS, teamIDs.macOS}
	us, unionArgs := unionSelectDevices(devices)
	args = append(args, unionArgs...)

	stmt := fmt.Sprintf(
		`
		INSERT INTO hosts (
			hardware_serial,
			hardware_model,
			platform,
			last_enrolled_at,
			detail_updated_at,
			osquery_host_id,
			refetch_requested,
			team_id
		) (
			SELECT
				us.hardware_serial,
				COALESCE(GROUP_CONCAT(DISTINCT us.hardware_model), ''),
				us.platform,
				'`+server.NeverTimestamp+`' AS last_enrolled_at,
				'`+server.NeverTimestamp+`' AS detail_updated_at,
				NULL AS osquery_host_id,
				IF(us.platform IN ('ios', 'ipados', 'tvos'), 0, 1) AS refetch_requested,
				CASE
					WHEN us.platform = 'ios' THEN ?
					WHEN us.platform = 'ipados' THEN ?
					WHEN us.platform = 'tvos' THEN ?
					ELSE ?
				END AS team_id
			FROM (%s) us
			LEFT JOIN hosts h ON us.hardware_serial = h.hardware_serial
		WHERE
			h.id IS NULL
		GROUP BY
			us.hardware_serial, us.platform)`,
		us,
	)

	res, err := tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "inserting new host in MDM ingestion")
	}

	n, _ := res.RowsAffected()
	// get new host ids
	args = []any{}
	parts := []string{}
	for _, d := range devices {
		args = append(args, d.HardwareSerial)
		parts = append(parts, "?")
	}

	var whenCases []string
	var whenArgs []any
	updateUUIDHosts := map[string]string{}
	for _, d := range devices {
		if d.UUID != nil {
			whenCases = append(whenCases, "WHEN hardware_serial = ? THEN ?")
			whenArgs = append(whenArgs, d.HardwareSerial, d.UUID)
			updateUUIDHosts[d.HardwareSerial] = *d.UUID
		}
	}

	for serial := range updateUUIDHosts {
		whenArgs = append(whenArgs, serial)
	}

	if len(updateUUIDHosts) > 0 {
		stmt = fmt.Sprintf(`
	UPDATE hosts
	SET uuid = CASE %s ELSE uuid END
	WHERE hardware_serial IN (%s)
		`, strings.Join(whenCases, " "), strings.TrimSuffix(strings.Repeat("?,", len(updateUUIDHosts)), ","))
		_, err = tx.ExecContext(ctx, stmt, whenArgs...)
		if err != nil {
			return 0, nil, ctxerr.Wrap(ctx, err, "setting uuid for hosts")
		}
	}

	var hostsWithEnrolled []struct {
		fleet.Host
		Enrolled *bool `db:"enrolled"`
	}
	err = sqlx.SelectContext(ctx, tx, &hostsWithEnrolled, fmt.Sprintf(`
			SELECT
				h.id,
				h.platform,
				h.hardware_model,
				h.hardware_serial,
				h.hostname,
				COALESCE(hmdm.enrolled, 0) as enrolled,
				h.uuid
			FROM hosts h
			LEFT JOIN host_mdm hmdm ON hmdm.host_id = h.id
			WHERE h.hardware_serial IN(%s)`,
		strings.Join(parts, ",")),
		args...)
	if err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "ingest mdm apple host get host ids")
	}

	var hosts []fleet.Host
	var unmanagedHostIDs []uint
	for _, h := range hostsWithEnrolled {
		hosts = append(hosts, h.Host)
		if h.Enrolled == nil || !*h.Enrolled {
			unmanagedHostIDs = append(unmanagedHostIDs, h.ID)
		}
	}

	// Preserve any pre-existing display name (e.g. set by a prior fleetd
	// enrollment) so that the mdm_enrolled activity uses the most accurate
	// name and matches the fleet_enrolled activity for the same host.
	if err := insertHostDisplayNamesIfAbsent(ctx, tx, hosts...); err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "ingest mdm apple host insert display names")
	}

	if err := upsertMDMAppleHostLabelMembershipDB(ctx, tx, logger, hosts...); err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert label membership")
	}

	appCfg, err := appConfigDB(ctx, tx)
	if err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "ingest mdm apple host get app config")
	}

	// only upsert MDM info for hosts that are unmanaged. This
	// prevents us from overriding valuable info with potentially
	// incorrect data. For example: if a host is enrolled in a
	// third-party MDM, but gets assigned in ABM to Fleet (during
	// migration) we'll get an 'added' event. In that case, we
	// expect that MDM info will be updated in due time as we ingest
	// future osquery data from the host
	if err := upsertMDMAppleHostMDMInfoDB(
		ctx,
		tx,
		appCfg,
		source,
		personalType,
		unmanagedHostIDs...,
	); err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert MDM info")
	}

	return n, hosts, nil
}

func (ds *Datastore) IngestMDMAppleDeviceFromOTAEnrollment(
	ctx context.Context,
	teamID *uint,
	idpUUID string,
	deviceInfo fleet.MDMAppleMachineInfo,
	personalType fleet.PersonalEnrollmentType,
	opts ...fleet.MDMAppleIngestOption,
) (string, error) {
	var cfg fleet.MDMAppleIngestConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	var previousAcctUUID string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		previousAcctUUID = ""

		// createHostFromMDMDB rewrites the UUID of the host matching the serial, so don't let a device take over
		// a host that's still enrolled under another UUID.
		enrolledUUID, err := enrolledUUIDForSerial(ctx, tx, deviceInfo.Serial, deviceInfo.UDID)
		if err != nil {
			return err
		}
		if enrolledUUID != "" {
			ds.logger.InfoContext(ctx, "refusing OTA enrollment: serial is enrolled under another UUID",
				"serial", deviceInfo.Serial, "claimed_uuid", deviceInfo.UDID, "enrolled_uuid", enrolledUUID)
			return ctxerr.Wrap(ctx, errSerialEnrolledUnderAnotherUUID())
		}

		// createHostFromMDMDB rewrites the UUID of a host an agent claimed with the device's serial, so take it from the
		// agent first, as a check-in does. The device's fleet is the one the enroll secret names.
		matched, err := matchAppleMDMCheckinHost(ctx, tx, deviceInfo.UDID, deviceInfo.Serial,
			personalType == fleet.PersonalEnrollmentTypeAccountDriven)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return ctxerr.Wrap(ctx, err, "match host for OTA enrollment")
		case agentClaimedAppleHost(matched, deviceInfo.UDID):
			if err := refuseAppleHostTakeover(ctx, ds.logger, matched, deviceInfo.UDID, deviceInfo.Serial, cfg.SerialAttested); err != nil {
				return err
			}
			if err := takeAppleHostFromAgentDB(ctx, tx, ds.logger, matched, deviceInfo.UDID, deviceInfo.Serial); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE hosts SET team_id = ? WHERE id = ?`, teamID, matched.ID); err != nil {
				return ctxerr.Wrap(ctx, err, "move host to the OTA enroll secret's fleet")
			}
		}

		toInsert := []hostToCreateFromMDM{
			{
				HardwareSerial: deviceInfo.Serial,
				PlatformHint:   deviceInfo.Product,
				HardwareModel:  deviceInfo.Product,
				UUID:           &deviceInfo.UDID,
			},
		}
		_, hosts, err := createHostFromMDMDB(ctx, tx, ds.logger, toInsert, appleMDMInfoFromOTAEnrollment, personalType,
			// OTA enrollment gets its fleet from the enroll secret, so every platform resolves to the same one.
			appleMDMDefaultTeamIDs{macOS: teamID, iOS: teamID, iPadOS: teamID, tvOS: teamID})
		if idpUUID != "" && len(hosts) > 0 {
			host := hosts[0]
			ds.logger.InfoContext(ctx, fmt.Sprintf("associating host %s with idp account %s", host.UUID, idpUUID))
			previousAcctUUID, err = associateHostMDMIdPAccountDB(ctx, tx, host.UUID, idpUUID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "associating host with idp account")
			}

			// Associate the host with the matching SCIM user so IdP attributes populate.
			// Skip if a mapping already exists.
			var existingScimUserID uint
			existsErr := sqlx.GetContext(ctx, tx, &existingScimUserID,
				`SELECT scim_user_id FROM host_scim_user WHERE host_id = ?`, host.ID)
			switch {
			case existsErr == nil:
				// already mapped — nothing to do
			case !errors.Is(existsErr, sql.ErrNoRows):
				ds.logger.ErrorContext(ctx, "failed to check existing host_scim_user mapping",
					"host_uuid", host.UUID, "host_id", host.ID, "error", existsErr)
			default:
				var idpAccount fleet.MDMIdPAccount
				if getErr := sqlx.GetContext(ctx, tx, &idpAccount,
					`SELECT uuid, username, fullname, email FROM mdm_idp_accounts WHERE uuid = ?`, idpUUID); getErr != nil {
					ds.logger.ErrorContext(ctx, "failed to load mdm idp account for scim association",
						"host_uuid", host.UUID, "idp_uuid", idpUUID, "error", getErr)
				} else if scimErr := maybeAssociateHostMDMIdPWithScimUser(ctx, tx, ds.logger, host.ID, &idpAccount); scimErr != nil {
					ds.logger.ErrorContext(ctx, "failed to associate scim user with migrated host",
						"host_uuid", host.UUID, "host_id", host.ID, "idp_uuid", idpUUID, "error", scimErr)
				}
			}
		} else if idpUUID == "" && len(hosts) > 0 {
			ds.logger.InfoContext(ctx, "clearing previous mdm idp account association", "host_uuid", hosts[0].UUID)
			linkedAcctUUID, clearErr := getHostMDMIdPAccountUUIDForUpdateDB(ctx, tx, hosts[0].UUID)
			if clearErr == nil {
				if _, clearErr = tx.ExecContext(ctx, "DELETE FROM host_mdm_idp_accounts WHERE host_uuid = ?", hosts[0].UUID); clearErr == nil {
					previousAcctUUID = linkedAcctUUID
				}
			}
			if clearErr != nil {
				// We intentionally do not error out here, to avoid breaking the other queries if we fail to remove this, as this is non-critical to remove.
				ds.logger.ErrorContext(ctx, "failed to clear mdm idp account association", "host_uuid", hosts[0].UUID, "error", clearErr)
			}
		}

		return ctxerr.Wrap(ctx, err, "creating host from OTA enrollment")
	})
	if err != nil {
		return "", err
	}
	return previousAcctUUID, nil
}

func upsertHostDisplayNames(ctx context.Context, tx sqlx.ExtContext, hosts ...fleet.Host) error {
	var args []any
	var parts []string
	for _, h := range hosts {
		args = append(args, h.ID, h.DisplayName())
		parts = append(parts, "(?, ?)")
	}

	_, err := tx.ExecContext(ctx, fmt.Sprintf(`
			INSERT INTO host_display_names (host_id, display_name) VALUES %s
			ON DUPLICATE KEY UPDATE display_name = VALUES(display_name)`, strings.Join(parts, ",")),
		args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert host display names")
	}

	return nil
}

// insertHostDisplayNamesIfAbsent inserts host_display_names rows for the given
// hosts but does NOT overwrite an existing row. This is used by MDM enrollment
// paths so that a display name previously set by a fleetd enrollment (which is
// considered the most accurate source) is preserved when the host later
// enrolls into MDM.
func insertHostDisplayNamesIfAbsent(ctx context.Context, tx sqlx.ExtContext, hosts ...fleet.Host) error {
	if len(hosts) == 0 {
		return nil
	}
	// Insert a row even when DisplayName() is empty so that downstream
	// callers (e.g. GetHostMDMCheckinInfo) can scan display_name as a
	// non-nullable string from a LEFT JOIN on host_display_names.
	var args []any
	var parts []string
	for _, h := range hosts {
		args = append(args, h.ID, h.DisplayName())
		parts = append(parts, "(?, ?)")
	}

	_, err := tx.ExecContext(ctx, fmt.Sprintf(
		`INSERT IGNORE INTO host_display_names (host_id, display_name) VALUES %s`,
		strings.Join(parts, ","),
	),
		args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "insert host display names if absent")
	}

	return nil
}

type appleMDMInfoSource int

const (
	appleMDMInfoFromDEPSync       appleMDMInfoSource = iota // enrolled=0, from_dep=1, narrow ON DUPLICATE
	appleMDMInfoFromOTAEnrollment                           // enrolled=1, from_dep=0, narrow ON DUPLICATE
	appleMDMInfoFromCheckin                                 // enrolled=1, from_dep=derived, wide ON DUPLICATE
)

func upsertMDMAppleHostMDMInfoDB(ctx context.Context, tx sqlx.ExtContext, appCfg *fleet.AppConfig, source appleMDMInfoSource, personalType fleet.PersonalEnrollmentType, hostIDs ...uint) error {
	if len(hostIDs) == 0 {
		return nil
	}

	serverURL, err := apple_mdm.ResolveAppleMDMURL(appCfg.MDMUrl())
	if err != nil {
		return ctxerr.Wrap(ctx, err, "resolve Fleet MDM URL")
	}

	// if the device is coming from the DEP sync, we don't consider it
	// enrolled yet.
	enrolled := source != appleMDMInfoFromDEPSync

	mdmID, err := getOrInsertMDMSolutionDB(ctx, tx, serverURL, fleet.WellKnownMDMFleet)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get or insert mdm solution")
	}

	depAssignedSet := map[uint]struct{}{}
	if source == appleMDMInfoFromCheckin && !personalType.IsPersonal() {
		stmt, args, err := sqlx.In(`
		SELECT host_id FROM host_dep_assignments
		WHERE host_id IN (?) AND deleted_at IS NULL`, hostIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "query dep assigned hosts")
		}
		var depAssigned []uint
		if err := sqlx.SelectContext(ctx, tx, &depAssigned, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "query dep assigned hosts")
		}

		for _, id := range depAssigned {
			depAssignedSet[id] = struct{}{}
		}
	}

	args := []any{}
	parts := []string{}
	for _, id := range hostIDs {
		var isDepAssigned bool
		switch source {
		case appleMDMInfoFromCheckin:
			_, isDepAssigned = depAssignedSet[id]
		case appleMDMInfoFromDEPSync:
			isDepAssigned = true
		default:
			isDepAssigned = false
		}
		args = append(args, enrolled, serverURL, isDepAssigned, mdmID, false, id, personalType.IsPersonal(), personalType)
		parts = append(parts, "(?, ?, ?, ?, ?, ?, ?, ?)")
	}

	stmt := fmt.Sprintf(`
		INSERT INTO host_mdm (enrolled, server_url, installed_from_dep, mdm_id, is_server, host_id, is_personal_enrollment, personal_enrollment_type) VALUES %s
		ON DUPLICATE KEY UPDATE enrolled = VALUES(enrolled), is_personal_enrollment = VALUES(is_personal_enrollment),
			personal_enrollment_type = VALUES(personal_enrollment_type)`, strings.Join(parts, ","))

	if source == appleMDMInfoFromCheckin {
		stmt += `, installed_from_dep = VALUES(installed_from_dep)`
	}

	_, err = tx.ExecContext(ctx, stmt, args...)

	return ctxerr.Wrap(ctx, err, "upsert host mdm info")
}

func upsertMDMAppleHostLabelMembershipDB(ctx context.Context, tx sqlx.ExtContext, logger *slog.Logger, hosts ...fleet.Host) error {
	// Builtin label memberships are usually inserted when the first distributed
	// query results are received; however, we want to insert pending MDM hosts
	// now because it may still be some time before osquery is running on these
	// devices. Because these are Apple devices, we're adding them to the "All
	// Hosts" and one of "macOS", "iOS", "iPadOS", "tvOS" labels.
	platformLabelNames := map[string]string{
		"ios":    fleet.BuiltinLabelIOS,
		"ipados": fleet.BuiltinLabelIPadOS,
		"tvos":   fleet.BuiltinLabelTvOS,
		// at this point, any other platform is assumed to be "darwin"
		"darwin": fleet.BuiltinLabelNameMacOS,
	}
	wantedLabelNames := append(slices.Collect(maps.Values(platformLabelNames)), fleet.BuiltinLabelNameAllHosts)
	slices.Sort(wantedLabelNames) // keep the generated statement stable across calls

	labels := []struct {
		ID   uint   `db:"id"`
		Name string `db:"name"`
	}{}
	stmt, selectArgs, err := sqlx.In(`SELECT id, name FROM labels WHERE label_type = 1 AND name IN (?)`, wantedLabelNames)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build builtin labels query")
	}
	err = sqlx.SelectContext(ctx, tx, &labels, stmt, selectArgs...)
	switch {
	case err != nil:
		return ctxerr.Wrap(ctx, err, "get builtin labels")
	case len(labels) != len(wantedLabelNames):
		// Builtin labels can get deleted so it is important that we check that
		// they still exist before we continue.
		logger.ErrorContext(ctx, fmt.Sprintf("expected %d builtin labels but got %d", len(wantedLabelNames), len(labels)))
		return nil
	default:
		// continue
	}

	// We cannot assume IDs on labels, thus we look by name.
	labelIDsByName := make(map[string]uint, len(labels))
	for _, label := range labels {
		labelIDsByName[label.Name] = label.ID
	}
	allHostsLabelID := labelIDsByName[fleet.BuiltinLabelNameAllHosts]

	parts := []string{}
	args := []any{}
	for _, h := range hosts {
		labelName, ok := platformLabelNames[h.Platform]
		if !ok {
			labelName = fleet.BuiltinLabelNameMacOS
		}
		parts = append(parts, "(?,?),(?,?)")
		args = append(args, h.ID, allHostsLabelID, h.ID, labelIDsByName[labelName])
	}
	_, err = tx.ExecContext(ctx, fmt.Sprintf(`
			INSERT INTO label_membership (host_id, label_id) VALUES %s
			ON DUPLICATE KEY UPDATE host_id = host_id`, strings.Join(parts, ",")), args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert label membership")
	}

	var tvOSHostIDs []uint
	for _, h := range hosts {
		if h.Platform == "tvos" {
			tvOSHostIDs = append(tvOSHostIDs, h.ID)
		}
	}
	if len(tvOSHostIDs) > 0 {
		stmt, args, err := sqlx.In(`DELETE FROM label_membership WHERE label_id = ? AND host_id IN (?)`,
			labelIDsByName[fleet.BuiltinLabelNameMacOS], tvOSHostIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build stale macOS label membership query")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "delete stale macOS label membership")
		}
	}

	return nil
}

// deleteMDMOSCustomSettingsForHost deletes configuration profiles and
// declarations for a host based on its platform.
func (ds *Datastore) deleteMDMOSCustomSettingsForHost(ctx context.Context, tx sqlx.ExtContext, uuid, platform string) error {
	appleTables := []string{
		"host_mdm_apple_profiles", "host_mdm_apple_declarations",
		"host_mdm_apple_profiles_status", "host_mdm_apple_declarations_status",
	}
	tableMap := map[string][]string{
		"darwin":  appleTables,
		"ios":     appleTables,
		"ipados":  appleTables,
		"tvos":    appleTables,
		"windows": {"host_mdm_windows_profiles"},
		"android": {"host_mdm_android_profiles"},
	}

	tables, ok := tableMap[platform]
	if !ok {
		return ctxerr.Errorf(ctx, "unsupported platform %s", platform)
	}

	for _, table := range tables {
		_, err := tx.ExecContext(ctx, fmt.Sprintf(`
                    DELETE FROM %s
                    WHERE host_uuid = ?`, table), uuid)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "removing all %s from host %s", table, uuid)
		}
	}

	// The host's Windows profile rows are gone, so drop its now-orphaned per-host profile status rollup.
	if platform == "windows" {
		if err := updateWindowsProfilesStatusRollupDB(ctx, tx, []string{uuid}, false); err != nil {
			return ctxerr.Wrap(ctx, err, "clearing windows profiles status rollup for host")
		}
	}

	return nil
}

func (ds *Datastore) MDMTurnOff(ctx context.Context, uuid string) (users []*fleet.User, activities []fleet.ActivityDetails, err error) {
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var host fleet.Host
		err := sqlx.GetContext(
			ctx, tx, &host,
			`SELECT id, platform FROM hosts WHERE uuid = ? LIMIT 1`, uuid,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "getting host info from UUID")
		}

		if !fleet.ClassicMDMSupported(host.Platform) {
			return ctxerr.Errorf(ctx, "unsupported host platform: %q", host.Platform)
		}

		// NOTE: set installed_from_dep = 0 so DEP host will not be
		// counted as pending after it unenrolls.
		_, err = tx.ExecContext(ctx, `
			UPDATE host_mdm
			SET
			  enrolled = 0,
			  installed_from_dep = 0,
			  server_url = '',
			  mdm_id = NULL
			WHERE
			  host_id = ?`, host.ID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "clearing host_mdm for host")
		}

		// Since the host is unenrolled, delete all profiles assigned to the
		// host manually, the device won't Acknowledge any more requests (eg:
		// to delete profiles) and profiles are automatically removed on
		// unenrollment.
		if err := ds.deleteMDMOSCustomSettingsForHost(ctx, tx, uuid, host.Platform); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting profiles for host")
		}

		if err := deleteHostOneTimeEnrollSecrets(ctx, tx, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting one-time enroll secrets for host")
		}

		// Only mobile hosts can register with Google conditional access.
		if fleet.IsMobilePlatform(host.Platform) {
			if err := queueGoogleConditionalAccessUnmarkDB(ctx, tx, []string{uuid}); err != nil {
				return err
			}
		}

		// clear up the MDM-dependent upcoming activities as it won't be able
		// to process them anymore
		if err := ds.ClearMDMUpcomingActivitiesDB(ctx, tx, uuid); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting mdm-related upcoming activities for host")
		}

		// Apple wipes the device-side recovery lock when the MDM profile is removed.
		// Soft-delete the stored password so the recovery-lock cron re-enqueues a fresh
		// SetRecoveryLock if/when this host re-enrolls. Unlike disk encryption keys
		// (intentionally kept across unenroll), a stored recovery lock has no
		// post-unenroll utility. No-op for non-darwin hosts since the table only
		// contains darwin/Apple-silicon rows.
		if err := softDeleteHostRecoveryLockPassword(ctx, tx, uuid); err != nil {
			return err
		}

		// Clear MDM-delivered certs dropped on unenroll. All platforms:
		// iOS/iPadOS lose their refetch channel too.
		if err := softDeleteMDMHostCertsDB(ctx, tx, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "clearing mdm host certificates for host")
		}

		// we may need to create corresponding "past" activities for "canceled" VPP
		// app installs, so we return those to the MDM lifecycle to handle.
		usersVPP, activitiesVPP, err := ds.markAllPendingVPPInstallsAsFailedForHost(ctx, tx, host.ID, host.Platform, softwareTypeVPP)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "marking pending vpp installs as failed for host")
		}
		usersInHouse, activitiesInHouse, err := ds.markAllPendingVPPInstallsAsFailedForHost(ctx, tx, host.ID, host.Platform, softwareTypeInHouseApp)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "marking pending in house app installs as failed for host")
		}
		users = slices.Concat(users, usersVPP, usersInHouse)
		activities = slices.Concat(activities, activitiesVPP, activitiesInHouse)

		// NOTE: intentionally keeping disk encryption keys and bootstrap
		// package information.

		// iPhones, iPads and Apple TVs have no osquery thus we don't need to refetch.
		if fleet.IsAppleMDMOnlyPlatform(host.Platform) {
			return nil
		}

		// request a refetch to update any eventually consistent stale information.
		err = updateHostRefetchRequestedDB(ctx, tx, host.ID, true)
		return ctxerr.Wrap(ctx, err, "setting host refetch requested")
	})
	return users, activities, err
}

func unionSelectDevices(devices []hostToCreateFromMDM) (stmt string, args []any) {
	for i, d := range devices {
		if i == 0 {
			stmt = "SELECT ? hardware_serial, ? hardware_model, ? platform"
		} else {
			stmt += " UNION SELECT ?, ?, ?"
		}

		// map the platform hint to Fleet's hosts.platform field.
		normalizedHint := strings.ToLower(d.PlatformHint)
		platform := string(fleet.MacOSPlatform)
		switch {
		case strings.Contains(normalizedHint, "iphone"), strings.Contains(normalizedHint, "ipod"):
			platform = string(fleet.IOSPlatform)
		case strings.Contains(normalizedHint, "ipad"):
			platform = string(fleet.IPadOSPlatform)
		// Matches both the DEP sync device_family ("AppleTV") and OTA-style product
		// strings ("AppleTV14,1").
		case strings.Contains(normalizedHint, "appletv"):
			platform = string(fleet.TVOSPlatform)
		}
		args = append(args, d.HardwareSerial, d.HardwareModel, platform)
	}

	return stmt, args
}

func (ds *Datastore) GetNanoMDMEnrollment(ctx context.Context, id string) (*fleet.NanoEnrollment, error) {
	var nanoEnroll fleet.NanoEnrollment
	// use writer as it is used just after creation in some cases
	err := sqlx.GetContext(ctx, ds.writer(ctx), &nanoEnroll, `SELECT id, device_id, type, enabled, token_update_tally
		FROM nano_enrollments WHERE id = ?`, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, ctxerr.Wrapf(ctx, err, "getting data from nano_enrollments for id %s", id)
	}

	return &nanoEnroll, nil
}

func (ds *Datastore) GetAppleStoredAuthenticate(ctx context.Context, id string) (mdm.EnrollType, string, error) {
	var raw string
	// the authenticate is read on the primary as it may have been stored moments ago
	err := sqlx.GetContext(ctx, ds.writer(ctx), &raw, `SELECT authenticate FROM nano_devices WHERE id = ?`, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, "", nil
		}
		return 0, "", ctxerr.Wrap(ctx, err, "getting nano device authenticate")
	}
	// Rows written outside nanomdm, such as by migration tools or tests, may not hold an Authenticate it can decode.
	msg, err := mdm.DecodeCheckin([]byte(raw))
	auth, ok := msg.(*mdm.Authenticate)
	if err != nil || !ok {
		return 0, "", nil
	}
	resolved := auth.Enrollment.Resolved()
	if resolved == nil {
		return 0, "", nil
	}
	return resolved.Type, auth.SerialNumber, nil
}

func (ds *Datastore) GetNanoMDMUserEnrollment(ctx context.Context, deviceId string) (*fleet.NanoEnrollment, error) {
	var nanoEnroll fleet.NanoEnrollment
	// use writer as it is used just after creation in some cases
	// Note that we only ever return the first active user enrollment from the device.
	// created_at has second granularity, so id breaks ties: every query that
	// resolves a host's user channel must agree on which enrollment that is, or
	// the channel a user-scoped profile installs on can differ from the channel
	// later commands for it are sent to.
	err := sqlx.GetContext(ctx, ds.writer(ctx), &nanoEnroll, `SELECT id, device_id, type, enabled, token_update_tally
		FROM nano_enrollments WHERE type = 'User' AND enabled = 1 AND device_id = ? ORDER BY created_at ASC, id ASC LIMIT 1`, deviceId)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, ctxerr.Wrapf(ctx, err, "getting data from nano_enrollments for device id %s", deviceId)
	}

	return &nanoEnroll, nil
}

func (ds *Datastore) UpdateNanoMDMUserEnrollmentUsername(ctx context.Context, deviceId string, userUUID string, username string) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `
		UPDATE nano_users SET user_short_name = ? WHERE id = ? AND device_id = ?
	`, username, deviceId+":"+userUUID, deviceId)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "updating nano user enrollment username for device id %s", deviceId)
	}
	return nil
}

func (ds *Datastore) GetNanoMDMUserEnrollmentUsernameAndUUID(ctx context.Context, deviceID string) (string, string, error) {
	var nanoUser fleet.NanoUser
	// Note that we only ever return the first active user enrollment from the device
	err := sqlx.GetContext(ctx, ds.reader(ctx), &nanoUser, `
		SELECT
			COALESCE(nu.user_short_name, '') as user_short_name,
			nu.id AS id
		FROM
			nano_enrollments ne
			INNER JOIN nano_users nu ON ne.user_id = nu.id
		WHERE
			ne.type = 'User' AND
			ne.enabled = 1 AND
			ne.device_id = ?
		ORDER BY ne.created_at ASC, ne.id ASC
		LIMIT 1`, deviceID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", nil
		}
		return "", "", ctxerr.Wrapf(ctx, err, "getting username from nano_users for device id %s", deviceID)
	}

	username := nanoUser.UserShortName
	userID := nanoUser.ID
	// The userID from nano should be of the form
	// deviceid + ":" + userID
	if strings.HasPrefix(nanoUser.ID, deviceID) {
		// If it does, we can extract the userID
		userID = strings.TrimPrefix(nanoUser.ID, deviceID+":")
	} else {
		ds.logger.DebugContext(ctx, "userID from nano does not match expected deviceID prefixed format", "deviceID", deviceID, "userID", nanoUser.ID)
	}
	return username, userID, nil
}

func (ds *Datastore) MDMResetEnrollment(ctx context.Context, hostUUID string, scepRenewalInProgress bool, platform string) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var hosts []fleet.Host
		err := sqlx.SelectContext(
			ctx, tx, &hosts,
			`SELECT id, platform, team_id FROM hosts WHERE uuid = ? ORDER BY id`, hostUUID,
		)
		switch {
		case err != nil:
			return ctxerr.Wrap(ctx, err, "resetting mdm enrollment: getting host info from UUID")
		case len(hosts) == 0:
			return ctxerr.Wrap(ctx, notFound("Host").WithName(hostUUID), "resetting mdm enrollment: getting host info from UUID")
		case len(hosts) > 1:
			// This shouldn't happen, but if it does, we log the IDs of the hosts
			// with the same UUID for debugging purposes.
			ids := make([]uint, 0, len(hosts))
			for _, host := range hosts {
				ids = append(ids, host.ID)
			}
			ds.logger.InfoContext(ctx, "multiple hosts found with the same uuid", "host_ids", fmt.Sprintf("%v", ids))
		}
		host, err := selectHostForMDMReset(ctx, tx, hosts, hostUUID, platform)
		if err != nil {
			return err
		}

		if !fleet.ClassicMDMSupported(host.Platform) {
			return ctxerr.Errorf(ctx, "unsupported host platform: %q", host.Platform)
		}

		// ! Heavily consider putting methods above this check, so they always run on MDM renewals and not only fresh/re-enrollments
		// ! It's a place easy for bugs to occur due to resets etc.
		if scepRenewalInProgress {
			// FIXME: We need to revisit this flow. Short-circuiting in random places means it is
			// much more difficult to reason about the state of the host. We should try instead
			// to centralize the flow control in the lifecycle methods.
			ds.logger.InfoContext(ctx, "host lifecycle action received for a SCEP renewal in process, skipping additional reset actions", "host_uuid", hostUUID)
			return nil
		}

		// Reconcile host_emails and host_scim_users sourced from mdm_idp_accounts.
		//
		// Note that we aren't deleting the mdm_idp_accounts themselves, just prior associations
		// for the host. This ensures that hosts that reenroll their emails up-to-date.
		switch host.Platform {
		case "darwin", "ios", "ipados", "tvos":
			idp, err := reconcileHostEmailsFromMdmIdpAccountsDB(ctx, tx, ds.logger, host.ID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "resetting host_emails sourced from mdm_idp_accounts")
			}
			// An IdP username set by an admin is kept by the reconcile above, so keep the
			// SCIM link derived from it too: there is no IdP account to rebuild it from.
			// Without either, drop the link so a host re-enrolled without SSO doesn't keep
			// showing its previous user.
			keepManualLink := false
			if idp == nil {
				if err := sqlx.GetContext(ctx, tx, &keepManualLink,
					`SELECT EXISTS (SELECT 1 FROM host_emails WHERE host_id = ? AND source = ?)`,
					host.ID, fleet.DeviceMappingIDP); err != nil {
					return ctxerr.Wrap(ctx, err, "checking for manually set idp mapping")
				}
			}
			if !keepManualLink {
				if _, err := tx.ExecContext(ctx, `DELETE FROM host_scim_user WHERE host_id = ?`, host.ID); err != nil {
					return ctxerr.Wrap(ctx, err, "resetting host_scim_users")
				}
				if err := maybeAssociateHostMDMIdPWithScimUser(ctx, tx, ds.logger, host.ID, idp); err != nil {
					return ctxerr.Wrap(ctx, err, "re-associating host with scim user from mdm idp account")
				}
			}
		}

		// Deleting profiles from this table will cause all profiles to
		// be re-delivered on the next cron run.
		if err := ds.deleteMDMOSCustomSettingsForHost(ctx, tx, hostUUID, host.Platform); err != nil {
			return ctxerr.Wrap(ctx, err, "resetting profiles status")
		}

		// A (re-)enrolling device gets the fleetd profile re-delivered, which mints
		// a fresh one-time enroll secret; any secret minted for the previous
		// enrollment must not remain usable.
		if err := deleteHostOneTimeEnrollSecrets(ctx, tx, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "resetting one-time enroll secrets")
		}

		// Delete any stored disk encryption keys. This covers cases
		// where hosts re-enroll without sending a CheckOut message
		// first, for example:
		//
		// - IT admin wiping the host locally
		// - Host restoring from a back-up
		//
		// This also means that somebody running `sudo profiles renew
		// --type enrollment` will report disk encryption as "pending"
		// for a short period of time.
		_, err = tx.ExecContext(ctx, `
                    DELETE FROM host_disk_encryption_keys
                    WHERE host_id = ?`, host.ID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "resetting disk encryption key information for host")
		}

		// Clear MDM-delivered certs for the same re-enroll-without-CheckOut
		// cases (local wipe, restore from backup, manual MDM profile removal).
		if err := softDeleteMDMHostCertsDB(ctx, tx, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "resetting mdm host certificates for host")
		}

		// Opt-ins are self-service choices on the Apple side, keyed by UUID only. A Windows reset on a
		// dual-boot Mac that shares the UUID must leave them alone.
		if fleet.ClassicMDMPlatform(host.Platform) == "darwin" {
			if err := deleteHostMDMProfileOptIns(ctx, tx, hostUUID); err != nil {
				return ctxerr.Wrap(ctx, err, "resetting host_mdm_profile_opt_ins for host")
			}
		}

		// Do platform-specific cleanup.
		switch host.Platform {
		case "ios", "ipados", "tvos":
			// Clear refetch commands for iOS, iPadOS and tvOS hosts.
			// FIXME: Do we care about wipe/lock commands? How can we consolidate this with host deletion? See https://github.com/fleetdm/fleet/pull/29283/files#r2098735905
			_, err = tx.ExecContext(ctx, `
					DELETE FROM host_mdm_commands
					WHERE host_id = ? AND instr(command_type, ?)`, host.ID, fleet.RefetchBaseCommandUUIDPrefix)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "resetting host_mdm_commands for host")
			}

		case "darwin":
			// Deleting the matching entry on this table will cause
			// the aggregate report to show this host as 'pending' to
			// install the bootstrap package.
			_, err = tx.ExecContext(ctx, `DELETE FROM host_mdm_apple_bootstrap_packages WHERE host_uuid = ?`, hostUUID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "resetting host_mdm_apple_bootstrap_packages")
			}

			_, err = tx.ExecContext(
				ctx,
				"UPDATE nano_enrollments SET hardware_attested = false WHERE id = ?",
				hostUUID,
			)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "resetting hardware_attested")
			}

			// Soft-delete the recovery lock password: Apple wipes the device-side recovery lock
			// whenever the MDM profile is removed, and any subsequent Authenticate means the
			// device went through an unenroll/re-enroll (or wipe/restore). Also unsticks rows
			// whose SetRecoveryLock command was abandoned by nanomdm's ClearQueue (same
			// Authenticate fires both cleanups). Table is keyed by host_uuid.
			if err := softDeleteHostRecoveryLockPassword(ctx, tx, hostUUID); err != nil {
				return err
			}

			// Same reasoning for the managed local account password, as recovery lock password, which shares the escrow model
			if err := softDeleteManagedLocalAccountPasswordDB(ctx, tx, hostUUID); err != nil {
				return err
			}
		}

		// nano_enrollments and nano_devices only hold Apple enrollments, keyed by UUID. Skip them when a
		// Windows host is being reset, otherwise a dual-boot Mac sharing the UUID loses its migration flag
		// and gets its platform and enroll team overwritten.
		if fleet.ClassicMDMPlatform(host.Platform) == "darwin" {
			// reset the enrolled_from_migration value. We only get to this
			// stage if the host is enrolling with Fleet, SCEP renewals are
			// short-circuited before this. Not filtered on enabled: nanomdm
			// disables the enrollment on Authenticate until its TokenUpdate.
			_, err = tx.ExecContext(
				ctx,
				"UPDATE nano_enrollments SET enrolled_from_migration = 0 WHERE id = ?",
				hostUUID,
			)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "setting enrolled_from_migration")
			}
			_, err = tx.ExecContext(
				ctx,
				`UPDATE nano_devices SET platform = ?, enroll_team_id = ? WHERE id = ?`,
				host.Platform, host.TeamID, hostUUID,
			)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "setting platform and enroll_team_id")
			}
		}

		return nil
	})
}

// selectHostForMDMReset picks the host that MDMResetEnrollment resets. Hosts can share a hardware
// UUID, for example the Linux and Windows sides of a dual-boot machine, so when several hosts have
// the UUID it returns the one whose platform belongs to the MDM platform being reset. Among several
// Windows hosts it prefers the owner of the UUID's Windows MDM state, then the newest host, like
// WindowsHostLiteByUUID. If no host matches, it keeps the lowest ID, as before.
func selectHostForMDMReset(ctx context.Context, tx sqlx.ExtContext, hosts []fleet.Host, hostUUID, platform string) (fleet.Host, error) {
	if len(hosts) == 1 {
		return hosts[0], nil
	}

	mdmPlatform := fleet.ClassicMDMPlatform(platform)
	var matches []fleet.Host
	for _, h := range hosts {
		if mdmPlatform != "" && fleet.ClassicMDMPlatform(h.Platform) == mdmPlatform {
			matches = append(matches, h)
		}
	}
	switch {
	case len(matches) == 0:
		return hosts[0], nil
	case len(matches) == 1 || mdmPlatform != "windows":
		return matches[0], nil
	}

	var ownerID uint
	err := sqlx.GetContext(ctx, tx, &ownerID, windowsHostIDOfUUIDOwnerFirst, hostUUID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fleet.Host{}, ctxerr.Wrap(ctx, err, "resetting mdm enrollment: getting windows mdm owner of uuid")
	}
	for _, h := range matches {
		if h.ID == ownerID {
			return h, nil
		}
	}
	return matches[len(matches)-1], nil
}

func (ds *Datastore) ClearHostEnrolledFromMigration(ctx context.Context, hostUUID string) error {
	const stmt = `
UPDATE nano_enrollments
SET enrolled_from_migration = 0
WHERE id = ? AND enabled = 1 AND enrolled_from_migration = 1`

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "resetting enrolled_from_migration value")
	}
	return nil
}

// ClearMDMUpcomingActivitiesDB clears the upcoming activities of the host that
// require MDM to be processed, for when MDM is turned off for the host (or
// when it turns on again, e.g. after removing the enrollment profile - it may
// not necessarily report as "turned off" in that scenario).
func (ds *Datastore) ClearMDMUpcomingActivitiesDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string) error {
	// NOTE: must be updated if new activity types that require MDM are added to
	// the upcoming activities.
	const deleteUpcomingMDMActivities = `
DELETE FROM upcoming_activities
	USING upcoming_activities
		JOIN hosts h ON upcoming_activities.host_id = h.id
WHERE
	h.uuid = ? AND
	upcoming_activities.activity_type IN ('vpp_app_install', 'in_house_app_install')
`
	_, err := tx.ExecContext(ctx, deleteUpcomingMDMActivities, hostUUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "clearing upcoming activities")
	}

	// get the host ID for that uuid
	var hostID uint
	if err := sqlx.GetContext(ctx, tx, &hostID, "SELECT id FROM hosts WHERE uuid = ?", hostUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return ctxerr.Wrap(ctx, err, "load host ID by UUID")
	}

	// ensure that if there's an activity waiting to be activated, it does get
	// activated
	if _, err := ds.activateNextUpcomingActivity(ctx, tx, hostID, ""); err != nil {
		return ctxerr.Wrap(ctx, err, "activate next upcoming activity")
	}
	return nil
}

func (ds *Datastore) GetMDMAppleEnrolledDeviceDeletedFromFleet(ctx context.Context, hostUUID string) (*fleet.MDMAppleEnrolledDeviceInfo, error) {
	const stmt = `
SELECT
	d.id,
	COALESCE(d.serial_number, '') as serial_number,
	d.authenticate,
	d.platform,
	d.enroll_team_id
FROM
	nano_devices d
	JOIN nano_enrollments e ON d.id = e.device_id
	LEFT OUTER JOIN hosts h ON h.uuid = d.id
WHERE
	e.type IN ('Device', 'User Enrollment (Device)') AND
	e.enabled = 1 AND
	d.id = ? AND
	h.id IS NULL
`

	var res fleet.MDMAppleEnrolledDeviceInfo
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &res, stmt, hostUUID); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("NanoDevice").WithName(hostUUID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get mdm apple enrolled device info")
	}
	return &res, nil
}

func (ds *Datastore) GetMDMAppleHostMDMEnrollRef(ctx context.Context, hostID uint) (string, error) {
	const stmt = `SELECT fleet_enroll_ref FROM host_mdm WHERE host_id = ?`
	var dest string
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &dest, stmt, hostID); err != nil {
		if err == sql.ErrNoRows {
			return "", ctxerr.Wrap(ctx, notFound("HostMDMEnrollRef").WithID(hostID))
		}
		return "", ctxerr.Wrap(ctx, err, "get mdm apple host mdm enroll ref by host id")
	}
	return dest, nil
}

func (ds *Datastore) UpdateMDMAppleHostMDMEnrollRef(ctx context.Context, hostID uint, enrollRef string) (bool, error) {
	const stmt = `UPDATE host_mdm SET fleet_enroll_ref = ? WHERE host_id = ?`
	r, err := ds.writer(ctx).ExecContext(ctx, stmt, enrollRef, hostID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "update mdm apple host mdm enroll ref by host id")
	}
	n, _ := r.RowsAffected()

	return n > 0, nil
}

func (ds *Datastore) ListMDMAppleEnrolledIPhoneIpadDeletedFromFleet(ctx context.Context, limit int) ([]string, error) {
	const stmt = `
SELECT
	d.id
FROM
	nano_devices d
	JOIN nano_enrollments e ON d.id = e.device_id
	LEFT OUTER JOIN hosts h ON h.uuid = d.id
WHERE
	e.type IN ('Device', 'User Enrollment (Device)') AND
	e.enabled = 1 AND
	d.platform IN ('ios', 'ipados', 'tvos') AND
	h.id IS NULL
LIMIT ?
`

	var res []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &res, stmt, limit); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list mdm apple enrolled but deleted iDevices")
	}
	return res, nil
}

func (ds *Datastore) GetNanoMDMEnrollmentDetails(ctx context.Context, hostUUID string) (*fleet.NanoMDMEnrollmentDetails, error) {
	// We are specifically only looking at the singular device enrollment row and not the
	// potentially many user enrollment rows that will exist for a given device. The device
	// enrollment row is the only one that gets regularly updated with the last seen time. Along
	// those same lines authenticate_at gets updated only at the authenticate step during the
	// enroll process and as such is a good indicator of the last enrollment or reenrollment.
	query := `
	SELECT nd.authenticate_at, nst.seen_time AS last_seen_at, ne.hardware_attested, nd.unlock_token,
	  nd.bootstrap_token_b64 IS NOT NULL AS bootstrap_token_escrowed,
	  ne.type AS enrollment_type,
	  ne.enabled
	FROM nano_devices nd
	  INNER JOIN nano_enrollments ne ON ne.id = nd.id
	  LEFT JOIN nano_seen_times nst ON nst.id = ne.id
	WHERE ne.type IN ('Device', 'User Enrollment (Device)') AND nd.id = ?`
	var row struct {
		AuthenticateAt         *time.Time `db:"authenticate_at"`
		LastSeenAt             *time.Time `db:"last_seen_at"`
		HardwareAttested       bool       `db:"hardware_attested"`
		UnlockToken            []byte     `db:"unlock_token"`
		BootstrapTokenEscrowed bool       `db:"bootstrap_token_escrowed"`
		EnrollmentType         string     `db:"enrollment_type"`
		Enabled                bool       `db:"enabled"`
	}
	err := sqlx.GetContext(ctx, ds.reader(ctx), &row, query, hostUUID)
	if err == sql.ErrNoRows {
		return &fleet.NanoMDMEnrollmentDetails{}, nil
	}
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get mdm enrollment times")
	}
	res := &fleet.NanoMDMEnrollmentDetails{
		LastMDMEnrollmentTime:  row.AuthenticateAt,
		LastMDMSeenTime:        row.LastSeenAt,
		HardwareAttested:       row.HardwareAttested,
		BootstrapTokenEscrowed: row.BootstrapTokenEscrowed,
		EnrollmentType:         row.EnrollmentType,
		Enabled:                row.Enabled,
	}
	if len(row.UnlockToken) > 0 {
		decrypted := nanomdm_mysql.DecryptOrPassthrough(row.UnlockToken, ds.serverPrivateKey)
		s := string(decrypted)
		res.UnlockToken = &s
	}
	return res, nil
}

func (ds *Datastore) ReconcileMDMAppleEnrollRef(ctx context.Context, enrollRef string, machineInfo *fleet.MDMAppleMachineInfo) (string, string, error) {
	if machineInfo == nil {
		ds.logger.InfoContext(ctx, "reconcile mdm apple enroll ref: machine info is nil")
		return "", "", ctxerr.New(ctx, "machine info is nil")
	}

	var previousAcctUUID string
	if enrollRef == "" {
		// delete from host_mdm_idp_accounts if enrollRef is empty, which indicates a new enrollment without IDP.
		// we do this outside the transaction to avoid breaking the getMDMAppleLegacyEnrollRefDB logic, if we fail here.
		if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
			var err error
			previousAcctUUID, err = getHostMDMIdPAccountUUIDForUpdateDB(ctx, tx, machineInfo.UDID)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `DELETE FROM host_mdm_idp_accounts WHERE host_uuid = ?`, machineInfo.UDID)
			return err
		}); err != nil {
			// log the error, but let the flow continue
			ds.logger.ErrorContext(ctx, "failed to delete host mdm idp account association for empty enroll ref", "err", err, "host_uuid", machineInfo.UDID)
			previousAcctUUID = ""
		}
	}

	var result, replacedAcctUUID string
	// TODO: maybe we don't need a transaction here?
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if enrollRef != "" {
			// only associate if we have a non-empty enroll ref, to avoid empty account_uuid in table.
			var err error
			replacedAcctUUID, err = associateHostMDMIdPAccountDB(ctx, tx, machineInfo.UDID, enrollRef)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "associate host mdm idp account")
			}
		}

		legacyRef, err := getMDMAppleLegacyEnrollRefDB(ctx, tx, ds.logger, machineInfo.UDID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get mdm apple legacy enroll ref")
		}
		result = legacyRef
		return nil
	})
	if err != nil {
		// The removal above is already committed, so it is still reported; a new
		// link rolls back with this transaction.
		return "", previousAcctUUID, err
	}
	if enrollRef != "" {
		previousAcctUUID = replacedAcctUUID
	}
	return result, previousAcctUUID, nil
}

func getMDMAppleLegacyEnrollRefDB(ctx context.Context, tx sqlx.ExtContext, logger *slog.Logger, hostUUID string) (string, error) {
	const stmt = `SELECT enroll_ref FROM legacy_host_mdm_enroll_refs WHERE host_uuid = ?`

	var enrollRefs []string
	if err := sqlx.SelectContext(ctx, tx, &enrollRefs, stmt, hostUUID); err != nil {
		return "", ctxerr.Wrap(ctx, err, "get mdm apple legacy enroll ref")
	}

	var result string
	if len(enrollRefs) > 0 {
		// if we have more than one ref, we'll just use the first one
		result = enrollRefs[0]
	}
	if len(enrollRefs) > 1 {
		// this should not happen, but if it does we want to know about it
		logger.InfoContext(ctx, "host uuid has multiple legacy enroll refs", "host_uuid", hostUUID, "enroll_refs", fmt.Sprintf("%+v", enrollRefs))
	}

	return result, nil
}

// appleHostRefsForMDMReset are the tables referenced by host ids.
// These tables are cleared when the host is re-enrolled.
var appleHostRefsForMDMReset = []string{
	"label_membership",
	"host_disks",
	"host_mdm_commands",
	"host_batteries",
	"host_operating_system",
	"host_certificates",
	"host_issues",
	"host_last_known_locations",
	"host_munki_info",
	"host_munki_issues",
}

func (ds *Datastore) MDMAppleResetOnReenrollment(ctx context.Context, hostUUID string, preserveHostActivities bool) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var hosts []fleet.Host
		err := sqlx.SelectContext(
			ctx, tx, &hosts,
			`SELECT id, platform FROM hosts WHERE uuid = ?`, hostUUID,
		)
		switch {
		case err != nil:
			return ctxerr.Wrap(ctx, err, "resetting mdm enrollment: getting host info from UUID")
		case len(hosts) == 0:
			return ctxerr.Wrap(ctx, notFound("Host").WithName(hostUUID), "resetting mdm enrollment: getting host info from UUID")
		case len(hosts) > 1:
			// This shouldn't happen, but if it does, we log the IDs of the hosts
			// with the same UUID for debugging purposes.
			hostIDs := make([]uint, len(hosts))
			for i, host := range hosts {
				hostIDs[i] = host.ID
			}
			ds.logger.InfoContext(ctx, "multiple hosts found with the same uuid", "host_ids", fmt.Sprintf("%v", hostIDs), "processed_host_id", hosts[0].ID)
		}
		host := hosts[0]

		if _, err := ds.batchCancelAllHostUpcomingActivities(ctx, tx, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "cancel upcoming activities for mdm reset", "host_uuid", hostUUID)
		}

		for _, table := range appleHostRefsForMDMReset {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("DELETE FROM %s WHERE host_id = ?", table), host.ID); err != nil {
				return ctxerr.Wrap(ctx, err, fmt.Sprintf("clear %s for mdm reset", table), "host_uuid", hostUUID)
			}
		}
		if err := upsertMDMAppleHostLabelMembershipDB(ctx, tx, ds.logger, host); err != nil {
			return ctxerr.Wrap(ctx, err, "restore builtin label memberships for mdm reset", "host_uuid", hostUUID)
		}

		// Reset label_updated_at to the "never" sentinel (2000-01-01 UTC) so the
		// exclude-any dynamic-label guard treats the cleared memberships as
		// not-yet-reported instead of trusting them until the next label report.
		if _, err := tx.ExecContext(ctx, `UPDATE hosts SET label_updated_at = ? WHERE id = ?`,
			common_mysql.GetDefaultNonZeroTime(), host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "reset label_updated_at for mdm reset", "host_uuid", hostUUID)
		}

		// Hide results from before the wipe from the host's current install and script statuses; the rows
		// stay so past activities can still show their details.
		for _, table := range []string{
			"host_software_installs",
			"host_vpp_software_installs",
			"host_in_house_software_installs",
			"host_script_results",
		} {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("UPDATE %s SET removed = 1 WHERE host_id = ? AND removed = 0", table), host.ID); err != nil {
				return ctxerr.Wrap(ctx, err, fmt.Sprintf("hide %s for mdm reset", table), "host_uuid", hostUUID)
			}
		}

		// Clear the PSSO registration (keys cascade) so an ADE re-enrollment
		// starts from fresh device keys.
		if _, err := tx.ExecContext(ctx, "DELETE FROM mdm_apple_psso_devices WHERE host_uuid = ?", hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "clear psso registration for mdm reset", "host_uuid", hostUUID)
		}

		if !preserveHostActivities {
			if err := ds.clearHostActivitiesForAppleMDMReset(ctx, tx, hostUUID, host.ID); err != nil {
				return ctxerr.Wrap(ctx, err, "clear host activities for mdm reset")
			}
		}

		return nil
	})
}

func (ds *Datastore) clearHostActivitiesForAppleMDMReset(ctx context.Context, tx sqlx.ExtContext, hostUUID string, hostID uint) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM activity_host_past WHERE host_id = ?", hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear past host activities for mdm reset", "host_id", fmt.Sprintf("%d", hostID), "host_uuid", hostUUID)
	}

	if _, err := tx.ExecContext(ctx, "UPDATE nano_enrollment_queue SET active = 0 WHERE active = 1 AND id IN (SELECT id FROM nano_enrollments WHERE device_id = ?)", hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "deactivate nano enrollment queue for mdm reset", "host_uuid", hostUUID)
	}

	return nil
}
