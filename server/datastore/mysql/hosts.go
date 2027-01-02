package mysql

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cenkalti/backoff/v4"
	"github.com/doug-martin/goqu/v9"
	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/jmoiron/sqlx"
)

const hostHasIdentityCertSQL = `EXISTS(SELECT 1 FROM host_identity_scep_certificates hisc WHERE hisc.host_id = h.id AND hisc.revoked = 0)`

// Since many hosts may have issues, we need to batch the inserts of host issues.
// This is a variable, so it can be adjusted during unit testing.
var (
	hostIssuesInsertBatchSize                = 10000
	hostIssuesUpdateFailingPoliciesBatchSize = 10000
	hostsDeleteBatchSize                     = 5000
)

var (
	hostSearchColumns             = []string{"hostname", "computer_name", "uuid", "h.hardware_serial", "primary_ip", "public_ip"}
	wildCardableHostSearchColumns = []string{"hostname", "computer_name"}
)

// TODO: should host search columns include display_name (requires join to host_display_names)?

// hostAllowedOrderKeys defines the allowed order keys for host listing endpoints.
// SECURITY: This prevents information disclosure via arbitrary column sorting.
// Sensitive columns like 'node_key', 'orbit_node_key', and JOINed encryption keys
// are intentionally excluded to prevent binary search extraction attacks.
var hostAllowedOrderKeys = common_mysql.OrderKeyAllowlist{
	"id":                    "h.id",
	"hostname":              "h.hostname",
	"uuid":                  "h.uuid",
	"computer_name":         "h.computer_name",
	"created_at":            "h.created_at",
	"updated_at":            "h.updated_at",
	"detail_updated_at":     "h.detail_updated_at",
	"label_updated_at":      "h.label_updated_at",
	"policy_updated_at":     "h.policy_updated_at",
	"platform":              "h.platform",
	"os_version":            "h.os_version",
	"osquery_version":       "h.osquery_version",
	"memory":                "h.memory",
	"cpu_type":              "h.cpu_type",
	"hardware_vendor":       "h.hardware_vendor",
	"hardware_model":        "h.hardware_model",
	"hardware_serial":       "h.hardware_serial",
	"fleet_id":              "h.team_id",
	"fleet_name":            "t.name",
	"primary_ip":            "h.primary_ip",
	"primary_mac":           "h.primary_mac",
	"public_ip":             "h.public_ip",
	"last_enrolled_at":      "h.last_enrolled_at",
	"last_restarted_at":     "h.last_restarted_at",
	"agent":                 "COALESCE(NULLIF(hoi.version, ''), h.osquery_version)",
	"orbit_version":         "hoi.version",
	"fleet_desktop_version": "hoi.desktop_version",
	"issues":                "host_issues.total_issues_count",
	"display_name":          "hdn.display_name",
	// COALESCE required: must match SELECT clause so cursor pagination (WHERE) and ORDER BY are consistent
	"seen_time":                    "COALESCE(hst.seen_time, h.created_at)",
	"software_updated_at":          "COALESCE(hu.software_updated_at, h.created_at)",
	"gigs_disk_space_available":    "COALESCE(hd.gigs_disk_space_available, 0)",
	"percent_disk_space_available": "COALESCE(hd.percent_disk_space_available, 0)",
	"gigs_total_disk_space":        "COALESCE(hd.gigs_total_disk_space, 0)",
	// Note: 'h.node_key', 'h.orbit_node_key', 'hdek.base64_encrypted' intentionally EXCLUDED
}

// batchScriptHostAllowedOrderKeys for ListBatchScriptHosts endpoint.
var batchScriptHostAllowedOrderKeys = common_mysql.OrderKeyAllowlist{
	"display_name": "hdn.display_name",
	"hostname":     "h.hostname",
	"updated_at":   "updated_at",
}

// NewHost creates a new host on the datastore.
//
// Currently only used for testing.
func (ds *Datastore) NewHost(ctx context.Context, host *fleet.Host) (*fleet.Host, error) {
	// Set default values for zero timestamps to avoid MySQL strict mode errors
	now := time.Now()
	if host.DetailUpdatedAt.IsZero() {
		host.DetailUpdatedAt = now
	}
	if host.LabelUpdatedAt.IsZero() {
		host.LabelUpdatedAt = now
	}
	if host.PolicyUpdatedAt.IsZero() {
		host.PolicyUpdatedAt = now
	}
	if host.SeenTime.IsZero() {
		host.SeenTime = now
	}

	err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		sqlStatement := `
		INSERT INTO hosts (
			osquery_host_id,
			detail_updated_at,
			label_updated_at,
			policy_updated_at,
			node_key,
			hostname,
			computer_name,
			uuid,
			platform,
			platform_like,
			osquery_version,
			os_version,
			uptime,
			memory,
			team_id,
			distributed_interval,
			logger_tls_period,
			config_tls_refresh,
			refetch_requested,
			hardware_serial,
			refetch_critical_queries_until
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`
		result, err := tx.ExecContext(
			ctx,
			sqlStatement,
			host.OsqueryHostID,
			host.DetailUpdatedAt,
			host.LabelUpdatedAt,
			host.PolicyUpdatedAt,
			host.NodeKey,
			host.Hostname,
			host.ComputerName,
			host.UUID,
			host.Platform,
			host.PlatformLike,
			host.OsqueryVersion,
			host.OSVersion,
			host.Uptime,
			host.Memory,
			host.TeamID,
			host.DistributedInterval,
			host.LoggerTLSPeriod,
			host.ConfigTLSRefresh,
			host.RefetchRequested,
			host.HardwareSerial,
			host.RefetchCriticalQueriesUntil,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "new host")
		}
		id, _ := result.LastInsertId()
		host.ID = uint(id)

		_, err = tx.ExecContext(
			ctx,
			`INSERT INTO host_seen_times (host_id, seen_time) VALUES (?,?)`,
			host.ID, host.SeenTime,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "new host seen time")
		}
		_, err = tx.ExecContext(
			ctx,
			`INSERT INTO host_display_names (host_id, display_name) VALUES (?,?)`,
			host.ID, host.DisplayName(),
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "host_display_names")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return host, nil
}

func (ds *Datastore) SerialUpdateHost(ctx context.Context, host *fleet.Host) error {
	errCh := make(chan error, 1)
	defer close(errCh)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case ds.writeCh <- itemToWrite{
		ctx:   ctx,
		errCh: errCh,
		item:  host,
	}:
		return <-errCh
	}
}

func (ds *Datastore) SaveHostPackStats(ctx context.Context, teamID *uint, hostID uint, stats []fleet.PackStats) error {
	// Stats for any pack other than the report packs ("Global" and the host's
	// "team-<id>") can't be attributed to a report and are skipped.
	type pendingStat struct {
		name fleet.TeamScopedQueryName
		stat fleet.ScheduledQueryStats
	}
	var pending []pendingStat
	for _, pack := range stats {
		var packTeamID *uint
		switch {
		case pack.PackName == "Global":
		case teamID != nil && pack.PackName == fmt.Sprintf("team-%d", *teamID):
			packTeamID = teamID
		default:
			continue
		}
		for _, qs := range pack.QueryStats {
			pending = append(pending, pendingStat{
				name: fleet.TeamScopedQueryName{TeamID: packTeamID, Name: qs.ScheduledQueryName},
				stat: qs,
			})
		}
	}
	if len(pending) == 0 {
		return nil
	}

	names := make([]fleet.TeamScopedQueryName, 0, len(pending))
	for _, p := range pending {
		names = append(names, p.name)
	}
	// Read the primary so stats for a report created moments ago aren't
	// dropped because it hasn't reached the replica yet.
	reports, err := ds.QueriesByName(ctxdb.RequirePrimary(ctx, true), names)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "resolve report ids for host stats")
	}
	resolved := make([]fleet.ScheduledQueryStats, 0, len(pending))
	for _, p := range pending {
		report, ok := reports[p.name.Key()]
		if !ok || report == nil {
			continue
		}
		p.stat.ScheduledQueryID = report.ID
		resolved = append(resolved, p.stat)
	}
	if len(resolved) == 0 {
		return nil
	}

	_, err = saveHostsScheduledQueryStatsDB(ctx, ds.writer(ctx), map[uint][]fleet.ScheduledQueryStats{hostID: resolved}, len(resolved))
	return err
}

// loadHostScheduledQueryStatsDB will load all the scheduled query stats for the given host.
// The filter is split into two statements joined by a UNION ALL to take advantage of indexes.
// Using an OR in the WHERE clause causes a full table scan which causes issues with a large
// queries table due to the high volume of live queries (created by zero trust workflows)
func loadHostScheduledQueryStatsDB(ctx context.Context, db sqlx.QueryerContext, hid uint, hostPlatform string, teamID *uint) ([]fleet.QueryStats, error) {
	var teamID_ uint
	if teamID != nil {
		teamID_ = *teamID
	}

	baseQuery := `
		SELECT
			q.id,
			q.name,
			q.description,
			q.team_id,
			q.schedule_interval AS schedule_interval,
			q.discard_data,
			q.automations_enabled,
			MAX(qr.last_fetched) as last_fetched,
			COALESCE(sqs.average_memory, 0) AS average_memory,
			COALESCE(sqs.denylisted, false) AS denylisted,
			COALESCE(sqs.executions, 0) AS executions,
			COALESCE(sqs.last_executed, TIMESTAMP(?)) AS last_executed,
			COALESCE(sqs.output_size, 0) AS output_size,
			COALESCE(sqs.system_time, 0) AS system_time,
			COALESCE(sqs.user_time, 0) AS user_time,
			COALESCE(sqs.wall_time, 0) AS wall_time
		FROM
			queries q
		LEFT JOIN
		(SELECT
			stats.scheduled_query_id,
			CAST(AVG(stats.average_memory) AS UNSIGNED) AS average_memory,
			MAX(stats.denylisted) AS denylisted,
			SUM(stats.executions) AS executions,
			MAX(stats.last_executed) AS last_executed,
			SUM(stats.output_size) AS output_size,
			SUM(stats.system_time) AS system_time,
			SUM(stats.user_time) AS user_time,
			SUM(stats.wall_time) AS wall_time
		FROM scheduled_query_stats stats WHERE stats.host_id = ? GROUP BY stats.scheduled_query_id) as sqs ON (q.id = sqs.scheduled_query_id)
		LEFT JOIN query_results qr ON (q.id = qr.query_id AND qr.host_id = ? AND qr.id >= q.results_valid_from_id)
	`

	filter1 := `
		WHERE
			(q.platform = '' OR q.platform IS NULL OR FIND_IN_SET(?, q.platform) != 0)
			AND q.is_scheduled = 1
			AND (q.automations_enabled IS TRUE OR (q.discard_data IS FALSE AND q.logging_type = ?))
			AND (q.team_id IS NULL OR q.team_id = ?)
		GROUP BY q.id
	`

	// Results only exist for saved global/host-team queries (see QueriesPerHost); without saying so,
	// MySQL probes query_results for every row in queries, which also includes live queries.
	filter2 := `
		WHERE q.saved = 1
			AND (q.team_id IS NULL OR q.team_id = ?)
			AND EXISTS (
				SELECT 1 FROM query_results
				WHERE query_results.query_id = q.id
				AND query_results.host_id = ?
				AND query_results.id >= q.results_valid_from_id
			)
		GROUP BY q.id
	`

	finalColumns := `id, name, description, team_id, schedule_interval, discard_data, automations_enabled,
		last_fetched, average_memory, denylisted, executions, last_executed, output_size, system_time,
		user_time, wall_time`

	sqlQuery := `SELECT ` + finalColumns + ` FROM (` +
		baseQuery + filter1 + " UNION ALL " + baseQuery + filter2 + `) qs GROUP BY ` + finalColumns

	args := []interface{}{
		common_mysql.DefaultNonZeroTime,
		hid,
		hid,
		fleet.PlatformFromHost(hostPlatform),
		fleet.LoggingSnapshot,
		teamID_,
		common_mysql.DefaultNonZeroTime,
		hid,
		hid,
		teamID_,
		hid,
	}

	var stats []fleet.QueryStats
	if err := sqlx.SelectContext(ctx, db, &stats, sqlQuery, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "load query stats")
	}
	return stats, nil
}

func loadHostUsersDB(ctx context.Context, db sqlx.QueryerContext, hostID uint) ([]fleet.HostUser, error) {
	sql := `SELECT username, groupname, uid, user_type, shell FROM host_users WHERE host_id = ? and removed_at IS NULL`
	var users []fleet.HostUser
	if err := sqlx.SelectContext(ctx, db, &users, sql, hostID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "load host users")
	}
	return users, nil
}

func (ds *Datastore) ListHostUsers(ctx context.Context, hostID uint) ([]fleet.HostUser, error) {
	users, err := loadHostUsersDB(ctx, ds.reader(ctx), hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "loading host users")
	}

	return users, nil
}

// hostRefs are the tables referenced by hosts.
// These tables are cleared when the host is deleted.
var hostRefs = []string{
	"host_seen_times",
	"host_software",
	"host_users",
	"host_emails",
	"host_additional",
	"scheduled_query_stats",
	"label_membership",
	"policy_membership",
	"host_mdm",
	"host_munki_info",
	"host_device_auth",
	"host_batteries",
	"host_operating_system",
	"host_orbit_info",
	"host_munki_issues",
	"host_display_names",
	"host_disks",
	"host_updates",
	"host_disk_encryption_keys",
	"host_bitlocker_pin_requests",
	"host_software_installed_paths",
	"query_results",
	"host_mdm_actions",
	"host_calendar_events",
	"upcoming_activities",
	"host_certificates",
	"host_scim_user",
	"batch_activity_host_results",
	"host_mdm_commands",
	"host_identity_scep_certificates",
	"conditional_access_scep_certificates",
	"host_conditional_access",
	// unlike for host_software_installs, where we use soft-delete so that
	// existing activities can still access the installation details, this is not
	// needed for in-house apps or vpp apps as the activity contains the MDM
	// command UUID and can access the request/response without this table's entry.
	"host_in_house_software_installs",
	"host_vpp_software_installs",
	"host_android_software_installs",
	"host_last_known_locations",
	"host_issues",
	"host_custom_host_vitals",
	// Unlike host_dep_assignments below, this is deleted with the host: everything in it is re-derivable from
	// Microsoft Graph on the next sync, and the row is keyed by host_id, so keeping it would only strand a row
	// pointing at an id that no longer exists.
	"host_autopilot_devices",
	"host_one_time_enroll_secrets",
	"notifications_end_user",
	"host_policy_automation_run_counts",
	"host_mdm_uuid_owners",
	"windows_zero_touch_hosts",
}

// NOTE: The following tables are explicity excluded from hostRefs list and accordingly are not
// deleted from when a host is deleted in Fleet:
// - host_dep_assignments
// - mdm tables (nano and windows) containing enrollment information, as we
// want to keep the enrollment relationship even if the host is temporarily
// deleted from the UI. Re-enrollment sometimes is not straightforward like it
// is for osquery/fleetd
// - android_devices: preserved so the device's last-known team_id survives host
//   deletion and is available during re-enrollment. CreateDeviceTx finds the
//   existing row by enterprise_specific_id and reuses it. Orphaned rows, device
//   never re-enrolls, do not get deleted.
// - host_recovery_key_passwords: keyed by host_uuid, intentionally preserved across
// host deletion. The device may still be enrolled in MDM with the password intact;
// Orbit re-enrollment recreates the host row and the existing password row remains
// reachable for view/rotate. Apple-MDM unenroll/re-enroll is handled separately by
// MDMResetEnrollment, which soft-deletes the row.
// - mdm_apple_psso_devices / mdm_apple_psso_keys: keyed by host_uuid, intentionally
// preserved across host deletion for the same reason — the Mac may still be
// MDM-enrolled with Platform SSO active, and its registered keys must keep
// authenticating token requests. ADE re-enrollment clears them via
// MDMAppleResetOnReenrollment.

// - microsoft_compliance_partner_host_statuses: cleanupConditionalAccessOnHostDeletion keeps the
// rows of iPhones and iPads that Entra may consider compliant until the sync has told it that they are gone.

// - host_ai_sessions (and host_ai_session_events, by its foreign key): a host can have too many events
// to delete with it, so the cleanups cron deletes the sessions of deleted hosts in batches
// (CleanupHostAISessions).

// additionalHostRefsByUUID are host refs cannot be deleted using the host.id like the hostRefs
// above. They use the host.uuid instead. Additionally, the column name that refers to
// the host.uuid is not always named the same, so the map key is the table name
// and the map value is the column name to match to the host.uuid.
//
// Note on host_mdm_apple_enrollment_permissions: this row is hard-deleted here along
// with the host_mdm row. This is safe even for a still-MDM-enrolled device that is
// deleted in Fleet and later "comes back", because of how SCEP/ACME renewal is gated:
//   - GetHostCertAssociationsToExpire JOINs the live hosts row, so a host with no hosts
//     row is never selected for renewal. A deleted device therefore receives no renewal
//     profile while it is gone.
//   - The only checkin handler that recreates a deleted host is Authenticate, and the
//     device hits it using its installed profile's ServerURL, which still carries byod=1
//     for BYOD enrollments. That Authenticate (not a Fleet-issued SCEP renewal) re-runs
//     SetHostMDMAppleEnrollmentPermissions with the correct narrowed bitmask before the
//     host is ever eligible for renewal again.
//
// So by the time a returned device can be renewed, its permissions row is already
// correct. The only residual gap is the narrow race where a renewal command is enqueued
// while the device is offline and the host is then deleted/recreated; the enqueued
// command already has the profile baked in, so it does not widen on its own.
var additionalHostRefsByUUID = map[string]string{
	"host_mdm_apple_profiles":               "host_uuid",
	"host_mdm_apple_bootstrap_packages":     "host_uuid",
	"host_mdm_windows_profiles":             "host_uuid",
	"host_mdm_windows_profiles_status":      "host_uuid",
	"host_mdm_apple_declarations":           "host_uuid",
	"host_mdm_apple_profiles_status":        "host_uuid",
	"host_mdm_apple_declarations_status":    "host_uuid",
	"host_mdm_apple_awaiting_configuration": "host_uuid",
	"setup_experience_status_results":       "host_uuid",
	"host_mdm_android_profiles":             "host_uuid",
	"host_certificate_templates":            "host_uuid",
	"host_mdm_apple_enrollment_permissions": "host_uuid",
	"host_mdm_apple_device_names":           "host_uuid",
	"host_mdm_apple_device_vitals":          "host_uuid",
	"host_mdm_apple_service_subscriptions":  "host_uuid",
	"host_mdm_apple_os_updates":             "host_uuid",
	"host_mdm_android_device_vitals":        "host_uuid",
	"host_android_agent_vitals":             "host_uuid",
	"host_mdm_profile_opt_ins":              "host_uuid",
}

// additionalHostRefsSoftDelete are tables that reference a host but for which
// the rows are not deleted when the host is deleted, only a soft delete is
// performed by setting a timestamp column to the current time.
var additionalHostRefsSoftDelete = map[string]string{
	"host_script_results":    "host_deleted_at",
	"host_software_installs": "host_deleted_at",
}

func (ds *Datastore) DeleteHost(ctx context.Context, hid uint) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return deleteHosts(ctx, tx, []uint{hid})
	})
}

// hostUUIDsWithoutHostsDB returns the UUIDs that no host row has. Blank UUIDs are dropped.
func hostUUIDsWithoutHostsDB(ctx context.Context, tx sqlx.ExtContext, uuids []string) ([]string, error) {
	return hostUUIDsNotSelectedDB(ctx, tx, uuids, `SELECT DISTINCT uuid FROM hosts WHERE uuid IN (?)`)
}

// hostUUIDsWithoutFleetMDMHostDB returns the UUIDs that no Apple or Android host connected to Fleet's MDM has, as
// connected_to_fleet in GetHostMDM defines it. The MDM solution name isn't checked: Apple check-in doesn't update it.
// Blank UUIDs are dropped.
func hostUUIDsWithoutFleetMDMHostDB(ctx context.Context, tx sqlx.ExtContext, uuids []string) ([]string, error) {
	return hostUUIDsNotSelectedDB(ctx, tx, uuids, `
		SELECT DISTINCT h.uuid FROM hosts h
		JOIN host_mdm hm ON hm.host_id = h.id AND hm.enrolled = 1
		WHERE h.uuid IN (?) AND (
			h.platform = 'android' OR
			(h.platform IN ('ios', 'ipados', 'tvos', 'darwin') AND EXISTS (
				SELECT 1 FROM nano_enrollments ne
				WHERE ne.id = h.uuid AND ne.enabled = 1 AND ne.type IN ('Device', 'User Enrollment (Device)')
			))
		)`)
}

// hostUUIDsNotSelectedDB returns the non-blank uuids that query, given them for its one placeholder, doesn't select.
func hostUUIDsNotSelectedDB(ctx context.Context, tx sqlx.ExtContext, uuids []string, query string) ([]string, error) {
	uuids = slices.DeleteFunc(slices.Clone(uuids), isBlankHostUUID)
	if len(uuids) == 0 {
		return nil, nil
	}
	stmt, args, err := sqlx.In(query, uuids)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building select of remaining host uuids")
	}
	var remaining []string
	if err := sqlx.SelectContext(ctx, tx, &remaining, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting remaining host uuids")
	}
	// Match as the UUID columns' case-insensitive PAD SPACE collation does, or a UUID the query matched would still be returned.
	key := func(u string) string { return strings.ToLower(strings.TrimRight(u, " ")) }
	kept := make(map[string]struct{}, len(remaining))
	for _, u := range remaining {
		kept[key(u)] = struct{}{}
	}
	return slices.DeleteFunc(uuids, func(u string) bool {
		_, ok := kept[key(u)]
		return ok
	}), nil
}

func deleteHosts(ctx context.Context, tx sqlx.ExtContext, hostIDs []uint) error {
	if len(hostIDs) == 0 {
		return nil
	}
	delHostRef := func(tx sqlx.ExtContext, table string) error {
		stmt, args, err := sqlx.In(fmt.Sprintf("DELETE FROM %s WHERE host_id IN (?)", table), hostIDs)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "building delete statement for %s", table)
		}
		_, err = tx.ExecContext(ctx, stmt, args...)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "deleting %s for hosts %v", table, hostIDs)
		}
		return nil
	}

	// load host uuid and platform for the MDM tables that rely on this to be cleared.
	type hostInfo struct {
		ID                 uint    `db:"id"`
		UUID               string  `db:"uuid"`
		Platform           string  `db:"platform"`
		TeamID             *uint   `db:"team_id"`
		OsqueryHostID      *string `db:"osquery_host_id"`
		WindowsOwnerHostID *uint   `db:"windows_owner_host_id"`
	}
	var hostInfos []hostInfo
	stmt, args, err := sqlx.In(`
		SELECT h.id, h.uuid, h.platform, h.team_id, h.osquery_host_id, (
			SELECT hmuo.host_id FROM host_mdm_uuid_owners hmuo
			WHERE hmuo.host_uuid = h.uuid AND hmuo.mdm_platform = 'windows' AND h.uuid <> '' AND `+windowsMDMOwnerIsLive+`
		) AS windows_owner_host_id
		FROM hosts h WHERE h.id IN (?) ORDER BY h.id`, hostIDs)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "building select statement for host uuids")
	}
	if err := sqlx.SelectContext(ctx, tx, &hostInfos, stmt, args...); err != nil {
		return ctxerr.Wrapf(ctx, err, "get uuid and platform for hosts %v", hostIDs)
	}

	// A UUID's MDM state stays with its Windows MDM owner when that host isn't being deleted, so deleting a stale Windows host that
	// shares the UUID doesn't break the device. Deleting a host of another platform still clears the UUID's other MDM state,
	// unless a host in Fleet's MDM remains.
	deleting := make(map[uint]struct{}, len(hostIDs))
	for _, id := range hostIDs {
		deleting[id] = struct{}{}
	}
	ownerSurvives, skipUUIDCleanup := make(map[string]struct{}), make(map[string]struct{})
	for _, info := range hostInfos {
		if info.WindowsOwnerHostID == nil {
			continue
		}
		if _, ok := deleting[*info.WindowsOwnerHostID]; !ok {
			ownerSurvives[strings.ToLower(info.UUID)] = struct{}{}
			skipUUIDCleanup[strings.ToLower(info.UUID)] = struct{}{}
		}
	}
	for _, info := range hostInfos {
		if info.Platform != "windows" {
			delete(skipUUIDCleanup, strings.ToLower(info.UUID))
		}
	}

	hostUUIDs, windowsHostUUIDs := make([]string, 0, len(hostInfos)), make([]string, 0, len(hostInfos))
	for _, info := range hostInfos {
		if _, skip := skipUUIDCleanup[strings.ToLower(info.UUID)]; !skip {
			hostUUIDs = append(hostUUIDs, info.UUID)
		}
		if _, survives := ownerSurvives[strings.ToLower(info.UUID)]; !survives {
			windowsHostUUIDs = append(windowsHostUUIDs, info.UUID)
		}
	}

	if err := cleanupConditionalAccessOnHostDeletion(ctx, tx, hostIDs); err != nil {
		return err
	}
	if err := recordDeletedWindowsZeroTouchHostsDB(ctx, tx, hostIDs); err != nil {
		return err
	}

	stmt, args, err = sqlx.In(`DELETE FROM hosts WHERE id IN (?)`, hostIDs)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "building delete statement for hosts %v", hostIDs)
	}
	_, err = tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "delete hosts")
	}

	for _, table := range hostRefs {
		err := delHostRef(tx, table)
		if err != nil {
			return err
		}
	}

	// Only mobile hosts can register with Google conditional access. A UUID another host
	// row still has is skipped, since the device is still in Fleet; if that row isn't
	// enrolled, the sweep of unenrolled hosts unmarks it.
	var mobileUUIDs []string
	for _, info := range hostInfos {
		if fleet.IsMobilePlatform(info.Platform) {
			mobileUUIDs = append(mobileUUIDs, info.UUID)
		}
	}
	gone, err := hostUUIDsWithoutHostsDB(ctx, tx, mobileUUIDs)
	if err != nil {
		return err
	}
	if err := queueGoogleConditionalAccessUnmarkDB(ctx, tx, gone); err != nil {
		return err
	}

	// Apple and Android record no MDM owner of a UUID as Windows does in host_mdm_uuid_owners, and picking one (say, the first
	// host to enroll) would hand a squatted UUID to the squatter. So their state stays while an Apple or Android host with the
	// UUID is still connected to Fleet's MDM.
	hostUUIDs, err = hostUUIDsWithoutFleetMDMHostDB(ctx, tx, hostUUIDs)
	if err != nil {
		return err
	}

	for table, col := range additionalHostRefsByUUID {
		uuids := hostUUIDs
		if strings.HasPrefix(table, "host_mdm_windows_") {
			uuids = windowsHostUUIDs
		}
		if len(uuids) == 0 {
			continue
		}
		stmt, args, err := sqlx.In(fmt.Sprintf("DELETE FROM `%s` WHERE `%s` IN (?)", table, col), uuids)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "building delete statement for %s for hosts %v", table, uuids)
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrapf(ctx, err, "deleting %s for host uuids %v", table, uuids)
		}
	}

	// Delete IdP accounts for Windows/Linux hosts only. macOS hosts are excluded
	// because they have different re-enrollment behavior.
	// Additionally, for dual-boot scenarios where a machine has the same UUID across
	// multiple OS installations, we only delete the IdP account if there's no other
	// host with the same UUID (e.g., a macOS installation on the same hardware).
	var windowsLinuxUUIDs []string
	for _, info := range hostInfos {
		if info.Platform == "windows" || fleet.IsLinux(info.Platform) {
			windowsLinuxUUIDs = append(windowsLinuxUUIDs, info.UUID)
		}
	}
	if len(windowsLinuxUUIDs) > 0 {
		// Check if any of these UUIDs have other hosts (e.g., dual-boot macOS)
		// that should retain the IdP account association.
		var uuidsWithOtherHosts []string
		stmt, args, err = sqlx.In(`SELECT DISTINCT uuid FROM hosts WHERE uuid IN (?)`, windowsLinuxUUIDs)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "building select statement for remaining hosts with same uuid")
		}
		if err := sqlx.SelectContext(ctx, tx, &uuidsWithOtherHosts, stmt, args...); err != nil {
			return ctxerr.Wrapf(ctx, err, "selecting remaining hosts with same uuid")
		}

		// Filter out UUIDs that still have other hosts
		uuidsToDelete := make([]string, 0, len(windowsLinuxUUIDs))
		uuidsWithOtherHostsSet := make(map[string]struct{}, len(uuidsWithOtherHosts))
		for _, uuid := range uuidsWithOtherHosts {
			uuidsWithOtherHostsSet[uuid] = struct{}{}
		}
		for _, uuid := range windowsLinuxUUIDs {
			if _, exists := uuidsWithOtherHostsSet[uuid]; !exists {
				uuidsToDelete = append(uuidsToDelete, uuid)
			}
		}

		if len(uuidsToDelete) > 0 {
			stmt, args, err = sqlx.In(`DELETE FROM host_mdm_idp_accounts WHERE host_uuid IN (?)`, uuidsToDelete)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "building delete statement for host_mdm_idp_accounts")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrapf(ctx, err, "deleting host_mdm_idp_accounts for host uuids %v", uuidsToDelete)
			}
		}
	}

	// Windows enrollments outlive the host so the device can relink. Touching
	// updated_at starts the stale-enrollment retention window at deletion;
	// otherwise an idle enrollment would be reaped within the hour. Empty
	// UUIDs are skipped so never-linked enrollments keep their own clock.
	// The fleet the device comes back to is the Windows host's.
	var (
		touchOnly    []string
		windowsHosts []windowsEnrollmentFleetHost
	)
	for _, info := range hostInfos {
		if info.UUID == "" {
			continue
		}
		if info.Platform != "windows" {
			touchOnly = append(touchOnly, info.UUID)
			continue
		}
		if _, survives := ownerSurvives[strings.ToLower(info.UUID)]; survives {
			continue
		}
		windowsHosts = append(windowsHosts, windowsEnrollmentFleetHost{
			UUID: info.UUID, TeamID: info.TeamID, OsqueryHostID: info.OsqueryHostID,
			IsOwner: info.WindowsOwnerHostID != nil && *info.WindowsOwnerHostID == info.ID,
		})
	}
	if len(touchOnly) > 0 {
		stmt, args, err := sqlx.In(`UPDATE mdm_windows_enrollments SET updated_at = CURRENT_TIMESTAMP WHERE host_uuid IN (?)`, touchOnly)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building touch statement for windows mdm enrollments")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrapf(ctx, err, "touching windows mdm enrollments for host uuids %v", touchOnly)
		}
	}
	if err := recordDeletedWindowsHostFleetsDB(ctx, tx, windowsHosts); err != nil {
		return err
	}

	// perform the soft-deletion of host-referencing tables
	for table, col := range additionalHostRefsSoftDelete {
		stmt, args, err := sqlx.In(fmt.Sprintf("UPDATE `%s` SET `%s` = NOW() WHERE host_id IN (?)", table, col), hostIDs)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "building update statement for %s for hosts %v", table, hostIDs)
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrapf(ctx, err, "soft-deleting %s for host ids %v", table, hostIDs)
		}
	}

	return nil
}

func omitUnknownLinuxDiskEncryption(host *fleet.Host) {
	// an unencrypted Linux host may still be encrypted in a way we cannot detect,
	// so report unknown rather than false (See https://github.com/fleetdm/fleet/issues/3906).
	if host.DiskEncryptionEnabled != nil && !(*host.DiskEncryptionEnabled) && fleet.IsLinux(host.Platform) {
		host.DiskEncryptionEnabled = nil
	}
}

// hostOSSelect and hostOSJoin load the host's operating_systems row into Host.OSName and Host.OSVersionOnly, the
// values the os_name and os_version host filters match. Only loaders whose host reaches the API need them.
const (
	hostOSNameSelect    = "\n  COALESCE(os.name, '') AS os_name"
	hostOSVersionSelect = "\n  COALESCE(os.version, '') AS os_version_only"
	hostOSSelect        = hostOSNameSelect + "," + hostOSVersionSelect
	hostOSJoin          = `
  LEFT JOIN host_operating_system hos ON hos.host_id = h.id
  LEFT JOIN operating_systems os ON os.id = hos.os_id`
)

// hostAPIOSFields are the fields setHostAPIOS reads, so a list loads all of them or none.
var hostAPIOSFields = []string{"os_name", "os_version_only", "os_version"}

// setHostAPIOS turns the OS inventory row loaded by hostOSSelect into the os_name and os_version the API returns.
func setHostAPIOS(h *fleet.Host) {
	h.OSName, h.OSVersionOnly = fleet.HostAPIOS(h.OSName, h.OSVersionOnly, h.OSVersion)
}

type hostFields map[string]struct{}

func (f hostFields) want(field string) bool {
	if f == nil {
		return true
	}
	_, ok := f[field]
	return ok
}

func newHostFields(selectFields []string) hostFields {
	if len(selectFields) == 0 {
		return nil
	}
	// The service loads more host data by id, and omitUnknownLinuxDiskEncryption reads platform.
	fields := hostFields{"id": {}, "platform": {}}
	for _, f := range selectFields {
		fields[f] = struct{}{}
	}
	if slices.ContainsFunc(hostAPIOSFields, fields.want) {
		for _, f := range hostAPIOSFields {
			fields[f] = struct{}{}
		}
	}
	return fields
}

func (ds *Datastore) Host(ctx context.Context, id uint) (*fleet.Host, error) {
	sqlStatement := `
SELECT
  h.id,
  h.osquery_host_id,
  h.created_at,
  h.updated_at,
  h.detail_updated_at,
  h.node_key,
  h.orbit_node_key,
  h.hostname,
  h.uuid,
  h.platform,
  h.osquery_version,
  h.os_version,
  h.build,
  h.platform_like,
  h.code_name,
  h.uptime,
  h.memory,
  h.cpu_type,
  h.cpu_subtype,
  h.cpu_brand,
  h.cpu_physical_cores,
  h.cpu_logical_cores,
  h.hardware_vendor,
  h.hardware_model,
  h.hardware_version,
  h.hardware_serial,
  h.computer_name,
  h.primary_ip_id,
  h.distributed_interval,
  h.logger_tls_period,
  h.config_tls_refresh,
  h.primary_ip,
  h.primary_mac,
  h.label_updated_at,
  h.last_enrolled_at,
  h.refetch_requested,
  h.refetch_critical_queries_until,
  h.orbit_debug_until,
  h.team_id,
  h.policy_updated_at,
  h.public_ip,
  COALESCE(hd.gigs_disk_space_available, 0) as gigs_disk_space_available,
  COALESCE(hd.percent_disk_space_available, 0) as percent_disk_space_available,
  COALESCE(hd.gigs_total_disk_space, 0) as gigs_total_disk_space,
  hd.gigs_all_disk_space,
  hd.encrypted as disk_encryption_enabled,
  COALESCE(hst.seen_time, h.created_at) AS seen_time,
  t.name AS team_name,
  COALESCE(hu.software_updated_at, h.created_at) AS software_updated_at,
  h.last_restarted_at,
  h.timezone,
  (
    SELECT
      additional
    FROM
      host_additional
    WHERE
      host_id = h.id
  ) AS additional,
  COALESCE(host_issues.failing_policies_count, 0) AS failing_policies_count,
  COALESCE(host_issues.critical_vulnerabilities_count, 0) AS critical_vulnerabilities_count,
  COALESCE(host_issues.total_issues_count, 0) AS total_issues_count,
  hoi.version AS orbit_version,
  hoi.desktop_version AS fleet_desktop_version,
  hoi.scripts_enabled AS scripts_enabled,
  IF(hdep.host_id AND ISNULL(hdep.deleted_at), true, false) AS dep_assigned_to_fleet,
  had.group_tag AS group_tag,` + hostOSSelect + `
  ` + hostMDMSelect + `
FROM
  hosts h
  LEFT JOIN teams t ON (h.team_id = t.id)
  LEFT JOIN host_seen_times hst ON (h.id = hst.host_id)` + hostOSJoin + `
  LEFT JOIN host_updates hu ON (h.id = hu.host_id)
  LEFT JOIN host_disks hd ON hd.host_id = h.id
  LEFT JOIN host_orbit_info hoi ON hoi.host_id = h.id
  LEFT JOIN host_autopilot_devices had ON had.host_id = h.id AND had.deleted_at IS NULL
  LEFT JOIN host_issues ON h.id = host_issues.host_id
  ` + hostMDMJoin + `
WHERE
  h.id = ?
LIMIT
  1
`
	args := []interface{}{id}

	var host fleet.Host
	err := sqlx.GetContext(ctx, ds.reader(ctx), &host, sqlStatement, args...)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("Host").WithID(id))
		}
		return nil, ctxerr.Wrap(ctx, err, "get host by id")
	}
	omitUnknownLinuxDiskEncryption(&host)
	setHostAPIOS(&host)

	queriesStats, err := loadHostScheduledQueryStatsDB(ctx, ds.reader(ctx), host.ID, host.Platform, host.TeamID)
	if err != nil {
		return nil, err
	}
	var (
		globalQueriesStats   []fleet.QueryStats
		hostTeamQueriesStats []fleet.QueryStats
	)
	for _, queryStats := range queriesStats {
		if queryStats.TeamID == nil {
			globalQueriesStats = append(globalQueriesStats, queryStats)
		} else {
			hostTeamQueriesStats = append(hostTeamQueriesStats, queryStats)
		}
	}
	if len(globalQueriesStats) > 0 {
		host.PackStats = append(host.PackStats, fleet.PackStats{
			PackName:   "Global",
			Type:       "global",
			QueryStats: queryStatsToScheduledQueryStats(globalQueriesStats, "Global"),
		})
	}
	if host.TeamID != nil && len(hostTeamQueriesStats) > 0 {
		team, err := ds.TeamLite(ctx, *host.TeamID)
		if err != nil {
			return nil, err
		}
		host.PackStats = append(host.PackStats, fleet.PackStats{
			PackName:   "Team: " + team.Name,
			Type:       fmt.Sprintf("team-%d", team.ID),
			QueryStats: queryStatsToScheduledQueryStats(hostTeamQueriesStats, "Team: "+team.Name),
		})
	}

	users, err := loadHostUsersDB(ctx, ds.reader(ctx), host.ID)
	if err != nil {
		return nil, err
	}
	host.Users = users

	return &host, nil
}

func queryStatsToScheduledQueryStats(queriesStats []fleet.QueryStats, packName string) []fleet.ScheduledQueryStats {
	scheduledQueriesStats := make([]fleet.ScheduledQueryStats, 0, len(queriesStats))
	for _, queryStats := range queriesStats {
		scheduledQueriesStats = append(scheduledQueriesStats, fleet.ScheduledQueryStats{
			ScheduledQueryName: queryStats.Name,
			ScheduledQueryID:   queryStats.ID,
			QueryName:          queryStats.Name,
			Description:        queryStats.Description,
			PackName:           packName,
			AverageMemory:      queryStats.AverageMemory,
			Denylisted:         queryStats.Denylisted,
			Executions:         queryStats.Executions,
			Interval:           queryStats.Interval,
			DiscardData:        queryStats.DiscardData,
			AutomationsEnabled: queryStats.AutomationsEnabled,
			LastFetched:        queryStats.LastFetched,
			LastExecuted:       queryStats.LastExecuted,
			OutputSize:         queryStats.OutputSize,
			SystemTime:         queryStats.SystemTime,
			UserTime:           queryStats.UserTime,
			WallTime:           queryStats.WallTime,
		})
	}
	return scheduledQueriesStats
}

// hostMDMSelect is the SQL fragment used to construct the JSON object
// of MDM host data. It assumes that hostMDMJoin is included in the query.
const hostMDMSelect = `,
	JSON_OBJECT(
		'enrollment_status', hmdm.enrollment_status,
		'is_personal_enrollment',
		CASE
			WHEN hmdm.is_personal_enrollment = 1 THEN CAST(TRUE AS JSON)
			ELSE CAST(FALSE AS JSON)
		END,
		'dep_profile_error',
		CASE
			WHEN hdep.assign_profile_response IN ('` + string(fleet.DEPAssignProfileResponseFailed) + `', '` + string(fleet.DEPAssignProfileResponseThrottled) + `') THEN CAST(TRUE AS JSON)
			ELSE CAST(FALSE AS JSON)
		END,
		'server_url',
		CASE
			WHEN hmdm.is_server = 1 THEN NULL
			ELSE hmdm.server_url
		END,
		'encryption_key_available',
		CASE
			/* roberto: this is the only way I have found for MySQL to
			* return true and false instead of 0 and 1 in the JSON, the
			* unmarshaller was having problems converting int values to
			* booleans.
			*/
			WHEN hdek.decryptable IS NULL OR hdek.decryptable = 0 THEN CAST(FALSE AS JSON)
			ELSE CAST(TRUE AS JSON)
		END,
		'raw_decryptable',
		CASE
			WHEN hdek.host_id IS NULL THEN -1
			ELSE hdek.decryptable
		END,
		'connected_to_fleet',
		CASE
			WHEN h.platform = 'windows' THEN (` +
	// NOTE: if you change any of the conditions in this
	// query, please update the AreHostsConnectedToFleetMDM
	// datastore method and any relevant filters.
	`SELECT CASE WHEN EXISTS (
				    SELECT mwe.host_uuid
				    FROM mdm_windows_enrollments mwe
				    WHERE mwe.host_uuid = h.uuid
				    AND mwe.device_state = '` + microsoft_mdm.MDMDeviceStateEnrolled + `'
				    AND hmdm.enrolled = 1
				) AND ` + hostIsWindowsMDMOwner + `
				THEN CAST(TRUE AS JSON)
				ELSE CAST(FALSE AS JSON)
				END
			)
			WHEN h.platform = 'android' THEN
				CASE WHEN hmdm.enrolled = 1 THEN CAST(TRUE AS JSON) ELSE CAST(FALSE AS JSON) END
			WHEN h.platform IN ('ios', 'ipados', 'tvos', 'darwin') THEN (` +
	// NOTE: if you change any of the conditions in this
	// query, please update the AreHostsConnectedToFleetMDM
	// datastore method and any relevant filters.
	`SELECT CASE WHEN EXISTS (
				    SELECT ne.id FROM nano_enrollments ne
				    WHERE ne.id = h.uuid
				    AND ne.enabled = 1
				    AND ne.type IN ('Device', 'User Enrollment (Device)')
				    AND hmdm.enrolled = 1
				)
				THEN CAST(TRUE AS JSON)
				ELSE CAST(FALSE AS JSON)
				END
			)
			ELSE CAST(FALSE AS JSON)
		END,
		'name', hmdm.name
	) mdm_host_data
	`

// hostMDMJoin is the SQL fragment used to join MDM-related tables to the hosts table. It is a
// dependency of the hostMDMSelect fragment.
const hostMDMJoin = hostMDMSolutionJoin + hostDiskEncryptionKeyJoin + hostDEPJoin + `
  `

const hostMDMSolutionJoin = `
  LEFT JOIN (
	SELECT
	  hm.is_server,
	  hm.enrolled,
	  hm.installed_from_dep,
	  hm.enrollment_status,
	  hm.is_personal_enrollment,
	  hm.personal_enrollment_type,
	  hm.server_url,
	  hm.mdm_id,
	  hm.host_id,
	  mdms.name
	FROM
	  host_mdm hm
	  LEFT JOIN mobile_device_management_solutions mdms ON hm.mdm_id = mdms.id
  ) hmdm ON hmdm.host_id = h.id`

const hostDiskEncryptionKeyJoin = `
  LEFT JOIN host_disk_encryption_keys hdek ON hdek.host_id = h.id`

const hostDEPJoin = `
  LEFT JOIN host_dep_assignments hdep ON hdep.host_id = h.id`

func amountEnrolledHostsByOSDB(ctx context.Context, db sqlx.QueryerContext) (byOS map[string][]fleet.HostsCountByOSVersion, totalCount int, err error) {
	var hostsByOS []struct {
		Platform  string `db:"platform"`
		OSVersion string `db:"os_version"`
		NumHosts  int    `db:"num_hosts"`
	}

	const stmt = `
    SELECT platform, os_version, count(*) as num_hosts
    FROM hosts
    GROUP BY platform, os_version
  `
	if err := sqlx.SelectContext(ctx, db, &hostsByOS, stmt); err != nil {
		return nil, 0, err
	}

	byOS = make(map[string][]fleet.HostsCountByOSVersion)
	for _, h := range hostsByOS {
		totalCount += h.NumHosts
		byVersion := byOS[h.Platform]
		byVersion = append(byVersion, fleet.HostsCountByOSVersion{
			Version:     h.OSVersion,
			NumEnrolled: h.NumHosts,
		})
		byOS[h.Platform] = byVersion
	}
	return byOS, totalCount, nil
}

// hostListOrderKeys sets opt to sort hosts that tie on the order key by ID, and returns the allowlist to sort with. MySQL may
// return tied rows in a different order for each LIMIT and OFFSET, so pages would repeat some hosts and skip others. The ID
// sorts in the order's direction so that an index on the order key still serves the sort. displayNamesInnerJoined says whether
// the query inner joins host_display_names hdn when it sorts by display_name.
func hostListOrderKeys(opt *fleet.ListOptions, allowlist common_mysql.OrderKeyAllowlist, displayNamesInnerJoined bool) common_mysql.OrderKeyAllowlist {
	if opt.OrderKey == "" || opt.OrderKey == "id" || opt.TestSecondaryOrderKey != "" {
		return allowlist
	}
	opt.TestSecondaryOrderKey, opt.TestSecondaryOrderDirection = "id", opt.OrderDirection
	if opt.OrderKey == "display_name" && displayNamesInnerJoined {
		// The display_name index of host_display_names ends with host_id. Breaking ties on h.id instead makes MySQL sort
		// every host rather than read the first page from that index.
		allowlist = maps.Clone(allowlist)
		allowlist["id"] = "hdn.host_id"
	}
	return allowlist
}

func (ds *Datastore) ListHosts(ctx context.Context, filter fleet.TeamFilter, opt fleet.HostListOptions) ([]*fleet.Host, error) {
	fields := newHostFields(opt.SelectFields)
	sql := hostListSelectSQL(fields, !opt.DisableIssues)

	if opt.DeviceMapping && fields.want("device_mapping") {
		// Use a correlated subquery in the SELECT list (rather than a derived-table
		// LEFT JOIN with GROUP BY) so the aggregation over host_emails is evaluated only
		// for the rows actually returned by the outer query, each as an indexed lookup on
		// idx_host_emails_host_id_email.
		// GROUP_CONCAT without ORDER BY has no guaranteed order; sort to match
		// listHostDeviceMappingDB so all endpoints return device_mapping in the
		// same order.
		sql += fmt.Sprintf(`,
    COALESCE((
        SELECT CONCAT('[', GROUP_CONCAT(JSON_OBJECT('email', he.email, 'source', %s) ORDER BY he.email, he.source), ']')
        FROM host_emails he
        WHERE he.host_id = h.id
    ), 'null') as device_mapping
		`, deviceMappingTranslateSourceColumn("he"))
	}

	sql += "\n"

	var params []interface{}

	// Only include "additional" if filter provided.
	if len(opt.AdditionalFilters) == 1 && opt.AdditionalFilters[0] == "*" {
		// All info requested.
		sql += `
		, (SELECT additional FROM host_additional WHERE host_id = h.id) AS additional
		`
	} else if len(opt.AdditionalFilters) > 0 {
		// Filter specific columns.
		sql += `, (SELECT JSON_OBJECT(
			`
		for _, field := range opt.AdditionalFilters {
			sql += `?, JSON_EXTRACT(additional, ?), `
			params = append(params, field, fmt.Sprintf(`$."%s"`, field))
		}
		sql = sql[:len(sql)-2]
		sql += `
		    ) FROM host_additional WHERE host_id = h.id) AS additional
		    `
	}

	sql, params, err := ds.applyHostFilters(ctx, opt, sql, filter, params, hostFilterList)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list hosts: apply host filters")
	}

	hosts := []*fleet.Host{}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, sql, params...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list hosts")
	}
	for _, host := range hosts {
		omitUnknownLinuxDiskEncryption(host)
		setHostAPIOS(host)
	}

	return hosts, nil
}

func (ds *Datastore) ListBatchScriptHosts(ctx context.Context, batchScriptExecutionID string, batchScriptExecutionStatus fleet.BatchScriptExecutionStatus, opt fleet.ListOptions) (hosts []fleet.BatchScriptHost, meta *fleet.PaginationMetadata, count uint, err error) {
	countStmt := `
SELECT COUNT(*)
FROM
    hosts h
	%s
WHERE
    %s
`

	sqlStmt := `
SELECT
    h.id,
    h.computer_name,
	h.hostname,
	h.hardware_model,
	h.hardware_serial,
	-- if the status filter is "pending", we want to return "pending" for all hosts
    ? as status,
	-- pending hosts will have "updated_at" set in the db, but since
	-- we're using it to mean "executed at" we'll return it as empty.
	CASE
		WHEN ? != 'pending' THEN hsr.updated_at
		ELSE NULL
	END as updated_at,
    COALESCE(LEFT(hsr.output, 100), '') as output,
	COALESCE(hsr.execution_id, '') as execution_id
FROM
    hosts h
	JOIN host_display_names hdn ON h.id = hdn.host_id
	%s
WHERE
    %s
	`

	// Validate the batch status.
	if !batchScriptExecutionStatus.IsValid() {
		return nil, nil, 0, errors.New("invalid batch execution status")
	}

	queryParams := []interface{}{}
	batchScriptExecutionJoin, batchScriptExecutionFilter, queryParams := ds.getBatchExecutionFilters(queryParams, fleet.HostListOptions{
		BatchScriptExecutionIDFilter:     &batchScriptExecutionID,
		BatchScriptExecutionStatusFilter: batchScriptExecutionStatus,
	})

	// Count the total number of hosts matching the filters.
	// Do this before we add more "where" params for the main query.
	countStmt = fmt.Sprintf(countStmt, batchScriptExecutionJoin, batchScriptExecutionFilter)
	dbReader := ds.reader(ctx)
	if err = sqlx.GetContext(ctx, dbReader, &count, countStmt, queryParams...); err != nil {
		return nil, nil, 0, ctxerr.Wrap(ctx, err, "list batch scripts count")
	}

	// Add in the params for the main query SELECT.
	queryParams = append([]interface{}{batchScriptExecutionStatus, batchScriptExecutionStatus}, queryParams...) // make a copy so we don't modify the original slice
	// Add in the paging params.
	var listOptsErr error
	sqlStmt, queryParams, listOptsErr = appendListOptionsWithCursorToSQLSecure(sqlStmt, queryParams, &opt, batchScriptHostAllowedOrderKeys)
	if listOptsErr != nil {
		return nil, nil, 0, ctxerr.Wrap(ctx, listOptsErr, "apply list options")
	}

	// Run the main query to get the list of hosts.
	sqlStmt = fmt.Sprintf(sqlStmt, batchScriptExecutionJoin, batchScriptExecutionFilter)
	if err = sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, sqlStmt, queryParams...); err != nil {
		return nil, nil, 0, ctxerr.Wrap(ctx, err, "list batch script hosts")
	}

	if opt.IncludeMetadata {
		meta = &fleet.PaginationMetadata{
			HasPreviousResults: opt.Page > 0,
			TotalResults:       count,
		}
		// `appendListOptionsWithCursorToSQL` used above to build the query statement will cause this discrepancy.
		// This is intentional so that we can check whether we have another page.
		if len(hosts) > int(opt.PerPage) { //nolint:gosec // dismiss G115
			meta.HasNextResults = true
			hosts = hosts[:len(hosts)-1]
		}
	}

	for i := range hosts {
		hosts[i].DisplayName = fleet.HostDisplayName(hosts[i].ComputerName, hosts[i].HostName, hosts[i].HardwareModel, hosts[i].HardwareSerial)
	}

	return hosts, meta, count, nil
}

// hostFilterMode signals how the caller uses the SELECT: hostFilterList
// SELECTs nstm.seen_time (and needs the mobile MDM join unconditionally, to
// populate Host.LastMDMCheckedInAt) and joins hostListJoins and hostMDMJoin;
// hostFilterCount joins only the hostCountJoins its statement reads. The zero
// value is deliberately invalid so an uninitialized caller panics instead of
// silently taking the count path.
type hostFilterMode int

const (
	hostFilterUnspecified hostFilterMode = iota
	hostFilterCount
	hostFilterList
)

const (
	hostSeenTimeJoin = `
    LEFT JOIN host_seen_times hst ON (h.id = hst.host_id)`
	hostUpdatesJoin = `
    LEFT JOIN host_updates hu ON (h.id = hu.host_id)`
	hostTeamJoin = `
    LEFT JOIN teams t ON (h.team_id = t.id)`
	hostDisksJoin = `
    LEFT JOIN host_disks hd ON hd.host_id = h.id`
	hostOrbitInfoJoin = `
    LEFT JOIN host_orbit_info hoi ON hoi.host_id = h.id`
	hostAutopilotDeviceJoin = `
    LEFT JOIN host_autopilot_devices had ON had.host_id = h.id AND had.deleted_at IS NULL`

	hostListJoins = hostSeenTimeJoin + hostUpdatesJoin + hostTeamJoin + hostDisksJoin + hostOrbitInfoJoin + hostAutopilotDeviceJoin
)

// hostCountJoins are the per-host joins of the host list by alias. Each matches at most one row per
// host, so it can't change a count, but MySQL still runs every LEFT JOIN for every host it counts,
// used or not. The nano_enrollments joins only feed their nano_seen_times join, so that alias keys
// the pair.
var hostCountJoins = []struct{ alias, join string }{
	{"hst", hostSeenTimeJoin},
	{"hu", hostUpdatesJoin},
	{"t", hostTeamJoin},
	{"hd", hostDisksJoin},
	{"hoi", hostOrbitInfoJoin},
	{"had", hostAutopilotDeviceJoin},
	{"hmdm", hostMDMSolutionJoin},
	{"hdek", hostDiskEncryptionKeyJoin},
	{"hdep", hostDEPJoin},
	{"nst", hostMDMSeenTimeJoin},
	{"nstm", hostMobileMDMSeenTimeJoin},
}

var sqlQualifierRegexp = regexp.MustCompile(`\b([a-z_]+)\.`)

// hostCountJoinsReferencedBy returns the hostCountJoins whose alias stmt qualifies a column with.
// Filters reference these aliases from many helpers, so reading the built SQL keeps a join for
// any reference; a subquery's own alias of the same name only keeps a join the count doesn't need.
func hostCountJoinsReferencedBy(stmt string) string {
	used := make(map[string]struct{})
	for _, m := range sqlQualifierRegexp.FindAllStringSubmatch(stmt, -1) {
		used[m[1]] = struct{}{}
	}
	var joins strings.Builder
	for _, j := range hostCountJoins {
		if _, ok := used[j.alias]; ok {
			joins.WriteString(j.join)
		}
	}
	return joins.String()
}

// TODO(Sarah): Do we need to reconcile mutually exclusive filters?
// applyHostFilters splices the WHERE clause and its associated joins onto sqlStmt.
func (ds *Datastore) applyHostFilters(
	ctx context.Context, opt fleet.HostListOptions, sqlStmt string, filter fleet.TeamFilter, selectParams []any, mode hostFilterMode,
) (string, []interface{}, error) {
	if mode == hostFilterUnspecified {
		panic("applyHostFilters: hostFilterMode must be set (hostFilterList or hostFilterCount)")
	}
	// prior to returning, params will be appended in the following order: selectParams, joinParams, whereParams
	var whereParams, joinParams []interface{}

	// A sorted query builds the SELECT for every matching host before LIMIT applies, so for a
	// sorted page, select the page's host IDs first and build the columns only for those rows.
	// PerPage 0 (e.g. CSV export) wants every host and keeps the single query.
	pageIDsFirst := mode == hostFilterList && opt.ListOptions.OrderKey != "" && opt.ListOptions.PerPage > 0
	selectStmt := sqlStmt
	if pageIDsFirst {
		sqlStmt = "SELECT h.id "
	}

	policyMembershipJoin := "JOIN policy_membership pm ON (h.id = pm.host_id)"
	if opt.PolicyIDFilter == nil {
		policyMembershipJoin = ""
	} else if opt.PolicyResponseFilter == nil {
		// A deleted policy's results outlive it until the policy_membership_cleanup schedule removes them. Skipping them
		// here, not in the WHERE clause, keeps the NULL row that a host whose only results they are matches on. NOT IN
		// is evaluated once, while a correlated EXISTS runs for every result row and made this query ~2.5x slower.
		policyMembershipJoin = `LEFT JOIN policy_membership pm ON (h.id = pm.host_id
			AND pm.policy_id NOT IN (SELECT pol.id FROM policies pol WHERE pol.pending_deletion = 1))`
	}

	// The title/installer/vpp/status cross-checks below probe the target fleet's
	// inventory and expose the result as 400 vs 200, so a viewer who can't read
	// that inventory must not run them. whereFilterHostsByTeams already clamps
	// their host result to 0, so we skip the probes and let the query return
	// the same empty result as policy_id or software_title_id would. An absent
	// TeamFilter probes the Unassigned (global_or_team_id = 0) inventory, which
	// only a global role can read.
	canAccessTeamFilter := filter.User != nil && (filter.User.HasAnyGlobalRole() ||
		(opt.TeamFilter != nil && filter.User.HasAnyRoleInTeam(*opt.TeamFilter)))

	softwareStatusJoin := ""
	softwareFilter := "TRUE"
	if opt.SoftwareVersionIDFilter != nil {
		softwareFilter = "EXISTS (SELECT 1 FROM host_software hs WHERE hs.host_id = h.id AND hs.software_id = ?)"
		whereParams = append(whereParams, *opt.SoftwareVersionIDFilter)
	} else if opt.SoftwareTitleIDFilter != nil {
		// Reject a version or package filter that isn't one of the title's in the fleet
		if opt.AppStoreAppVersionIDFilter != nil && canAccessTeamFilter {
			_, err := ds.GetVPPAppByTeamAndTitleID(ctx, opt.TeamFilter, *opt.SoftwareTitleIDFilter, *opt.AppStoreAppVersionIDFilter)
			if err != nil {
				if fleet.IsNotFound(err) {
					return "", nil, ctxerr.Wrap(ctx, &fleet.BadRequestError{
						Message: "app_store_app_version_id is not a version of this software title in this fleet",
					})
				}
				return "", nil, ctxerr.Wrap(ctx, err, "get app store app version for title")
			}
		}
		if opt.SoftwareInstallerIDFilter != nil && canAccessTeamFilter {
			_, err := ds.GetSoftwareInstallerMetadataByTeamTitleAndInstallerID(ctx, opt.TeamFilter, *opt.SoftwareTitleIDFilter, *opt.SoftwareInstallerIDFilter, false)
			if err != nil {
				if fleet.IsNotFound(err) {
					return "", nil, ctxerr.Wrap(ctx, &fleet.BadRequestError{
						Message: "software_installer_id is not a package of this software title in this fleet",
					})
				}
				return "", nil, ctxerr.Wrap(ctx, err, "get software installer for title")
			}
		}

		// software (version) ID filter is mutually exclusive with software title ID
		// so we're reusing the same filter to avoid adding unnecessary conditions.
		switch {
		case opt.SoftwareStatusFilter != nil && canAccessTeamFilter:
			installerID, vppID, inHouseID, err := ds.installerAvailableForInstallForTeamAndTitleID(ctx, opt.TeamFilter, *opt.SoftwareTitleIDFilter)
			switch {
			case err != nil:
				// it does not return an error for not found, only for actual db error
				return "", nil, ctxerr.Wrap(ctx, err, "get available installer by team and title id")

			case installerID > 0:
				// found a software installer package. Reject a VPP-shaped child
				// id (app_store_app_version_id) on a package title so a client
				// filter is never silently dropped.
				if opt.AppStoreAppVersionIDFilter != nil {
					return "", nil, ctxerr.Wrap(ctx, &fleet.BadRequestError{
						Message: "app_store_app_version_id does not apply to this software_title_id (title is a software installer package)",
					}, "mismatched child id for title")
				}
				installerJoin, installerParams, err := ds.softwareInstallerJoin(*opt.SoftwareTitleIDFilter, opt.SoftwareInstallerIDFilter, ptr.ValOrZero(opt.TeamFilter), *opt.SoftwareStatusFilter)
				if err != nil {
					return "", nil, ctxerr.Wrap(ctx, err, "software installer join")
				}
				softwareStatusJoin = installerJoin
				joinParams = append(joinParams, installerParams...)

			case vppID != nil:
				// found a VPP app. Reject a package-shaped child id
				// (software_installer_id) on a VPP title for the same reason.
				if opt.SoftwareInstallerIDFilter != nil {
					return "", nil, ctxerr.Wrap(ctx, &fleet.BadRequestError{
						Message: "software_installer_id does not apply to this software_title_id (title is a VPP app)",
					}, "mismatched child id for title")
				}
				vppAppJoin, vppAppParams, err := ds.vppAppJoin(ctx, *vppID, opt.AppStoreAppVersionIDFilter, ptr.ValOrZero(opt.TeamFilter), *opt.SoftwareStatusFilter)
				if err != nil {
					return "", nil, ctxerr.Wrap(ctx, err, "vpp app join")
				}
				softwareStatusJoin = vppAppJoin
				joinParams = append(joinParams, vppAppParams...)

			case inHouseID > 0:
				// in-house apps don't support either per-child filter.
				if opt.SoftwareInstallerIDFilter != nil || opt.AppStoreAppVersionIDFilter != nil {
					return "", nil, ctxerr.Wrap(ctx, &fleet.BadRequestError{
						Message: "software_installer_id and app_store_app_version_id do not apply to in-house app titles",
					}, "mismatched child id for title")
				}
				inHouseJoin, inHouseParams, err := ds.inHouseAppJoin(inHouseID, *opt.SoftwareStatusFilter)
				if err != nil {
					return "", nil, ctxerr.Wrap(ctx, err, "in-house app join")
				}
				softwareStatusJoin = inHouseJoin
				joinParams = append(joinParams, inHouseParams...)

			default:
				// no installer found, return as was done before
				softwareFilter = "FALSE"
			}

		case opt.SoftwareStatusFilter != nil:
			// status (or child id composed with status) can only be checked by
			// probing the target fleet's inventory, which this viewer can't
			// read. The post-block installer/vpp EXISTS checks skip when
			// status is set, so a title-only fallback would silently drop the
			// status filter and return hosts regardless of install state.
			softwareFilter = "FALSE"

		default:
			softwareFilter = "EXISTS (SELECT 1 FROM host_software hs INNER JOIN software sw ON hs.software_id = sw.id WHERE hs.host_id = h.id AND sw.title_id = ?)"
			whereParams = append(whereParams, *opt.SoftwareTitleIDFilter)
		}
	}

	// Per-package / per-version status counts in the Software Library click
	// through to a host list filtered to one specific installer id or App Store
	// app version id. When composed with software_status, the installer/version
	// is scoped inside softwareInstallerJoin / vppAppJoin above so the ranking
	// stays per-installer / per-version. The EXISTS clauses here only run when
	// the status filter isn't set (direct API usage against title inventory).
	if opt.SoftwareInstallerIDFilter != nil && opt.SoftwareStatusFilter == nil {
		installerExists := "EXISTS (SELECT 1 FROM host_software_installs hsi WHERE hsi.host_id = h.id AND hsi.software_installer_id = ?)"
		if softwareFilter == "TRUE" {
			softwareFilter = installerExists
		} else {
			softwareFilter = fmt.Sprintf("(%s) AND %s", softwareFilter, installerExists)
		}
		whereParams = append(whereParams, *opt.SoftwareInstallerIDFilter)
	}

	if opt.AppStoreAppVersionIDFilter != nil && opt.SoftwareStatusFilter == nil {
		// Microsoft Store installs are in host_software_installs.
		versionExists := `(EXISTS (SELECT 1 FROM host_vpp_software_installs hvsi WHERE hvsi.host_id = h.id AND hvsi.vpp_app_team_id = ?)
			OR EXISTS (SELECT 1 FROM host_software_installs hsi WHERE hsi.vpp_app_team_id = ? AND hsi.host_id = h.id))`
		if softwareFilter == "TRUE" {
			softwareFilter = versionExists
		} else {
			softwareFilter = fmt.Sprintf("(%s) AND %s", softwareFilter, versionExists)
		}
		whereParams = append(whereParams, *opt.AppStoreAppVersionIDFilter, *opt.AppStoreAppVersionIDFilter)
	}

	failingPoliciesJoin := ""
	if !opt.DisableIssues {
		failingPoliciesJoin = `LEFT JOIN host_issues ON h.id = host_issues.host_id`
	}

	operatingSystemJoin := ""
	switch {
	case mode == hostFilterList:
		// The list SELECT returns the OS row; the OS filters below reuse its hos alias.
		operatingSystemJoin = hostOSJoin
	case opt.OSIDFilter != nil || (opt.OSNameFilter != nil && opt.OSVersionFilter != nil) || opt.OSVersionIDFilter != nil:
		operatingSystemJoin = `JOIN host_operating_system hos ON h.id = hos.host_id`
	}

	munkiFilter := "TRUE"
	munkiJoin := ""
	if opt.MunkiIssueIDFilter != nil {
		munkiJoin = ` JOIN host_munki_issues hmi ON h.id = hmi.host_id `
		munkiFilter = "hmi.munki_issue_id = ?"
		whereParams = append(whereParams, opt.MunkiIssueIDFilter)
	}

	displayNameJoin := ""
	if opt.ListOptions.OrderKey == "display_name" || opt.MatchQuery != "" {
		displayNameJoin = ` JOIN host_display_names hdn ON h.id = hdn.host_id `
	}
	if opt.MatchQuery != "" {
		displayNameJoin = ` LEFT ` + displayNameJoin
	}

	lowDiskSpaceFilter := "TRUE"
	if opt.LowDiskSpaceFilter != nil {
		lowDiskSpaceFilter = `(hd.gigs_disk_space_available >= 0 AND hd.gigs_disk_space_available < ?)`
		whereParams = append(whereParams, *opt.LowDiskSpaceFilter)
	}

	connectedToFleetJoin := ""
	if opt.ConnectedToFleetFilter != nil && *opt.ConnectedToFleetFilter ||
		opt.OSSettingsFilter.IsValid() ||
		opt.MacOSSettingsFilter.IsValid() ||
		opt.MacOSSettingsDiskEncryptionFilter.IsValid() ||
		opt.OSSettingsDiskEncryptionFilter.IsValid() {
		connectedToFleetJoin = `
				LEFT JOIN nano_enrollments ne ON ne.id = h.uuid AND ne.enabled = 1 AND ne.type IN ('Device', 'User Enrollment (Device)')
				LEFT JOIN mdm_windows_enrollments mwe ON mwe.host_uuid = h.uuid AND mwe.device_state = ? AND ` + hostIsWindowsMDMOwner + `
				LEFT JOIN android_devices ad ON ad.host_id = h.id`
		joinParams = append(joinParams, microsoft_mdm.MDMDeviceStateEnrolled)
	}

	mdmAppleProfilesStatusJoin := ""
	mdmAppleDeclarationsStatusJoin := ""
	mdmRecoveryLockStatusJoin := ""
	mdmDeviceNameStatusJoin := ""
	mdmAndroidProfilesStatusJoin := ""
	mdmWindowsProfilesStatusJoin := ""
	if opt.OSSettingsFilter.IsValid() ||
		opt.MacOSSettingsFilter.IsValid() {
		mdmAppleProfilesStatusJoin = sqlJoinMDMAppleProfilesStatus()
		mdmAppleDeclarationsStatusJoin = sqlJoinMDMAppleDeclarationsStatus()
		mdmRecoveryLockStatusJoin = sqlJoinRecoveryLockStatus()
		mdmDeviceNameStatusJoin = sqlJoinDeviceNameStatus()
	}

	if opt.OSSettingsFilter.IsValid() {
		mdmAndroidProfilesStatusJoin = sqlJoinMDMAndroidProfilesStatus()
		mdmWindowsProfilesStatusJoin = sqlJoinMDMWindowsProfilesStatus()
	}

	// Join on the batch_activity_host_results and host_script_results tables if the
	// BatchScriptExecutionIDFilter is set. This allows us to filter hosts based on the status of
	// batch script executions.
	batchScriptExecutionJoin := ""
	batchScriptExecutionFilter := "TRUE"
	if opt.BatchScriptExecutionIDFilter != nil {
		batchScriptExecutionJoin, batchScriptExecutionFilter, whereParams = ds.getBatchExecutionFilters(whereParams, opt)
	}

	// The list SELECT reads nstm (Host.LastMDMCheckedInAt); a count joins these with hostCountJoins.
	hostMDMSeenJoin := ""
	if mode == hostFilterList {
		hostMDMSeenJoin = hostMobileMDMSeenTimeJoin
		if opt.StatusFilter.IsValid() {
			hostMDMSeenJoin += hostMDMSeenTimeJoin
		}
	}

	sqlStmt += `FROM hosts h`
	countJoinsAt := len(sqlStmt)
	if mode == hostFilterList {
		sqlStmt += hostListJoins + hostMDMJoin
	}
	sqlStmt += fmt.Sprintf(`
    %s
    %s
    %s
    %s
    %s
    %s
    %s
    %s
    %s
    %s
    %s
	%s
	%s
	%s
	%s
		WHERE TRUE AND %s AND %s AND %s AND %s AND %s
    `,

		// JOINs
		policyMembershipJoin,
		softwareStatusJoin,
		failingPoliciesJoin,
		operatingSystemJoin,
		munkiJoin,
		displayNameJoin,
		connectedToFleetJoin,
		mdmAppleProfilesStatusJoin,
		mdmAppleDeclarationsStatusJoin,
		mdmRecoveryLockStatusJoin,
		mdmDeviceNameStatusJoin,
		mdmAndroidProfilesStatusJoin,
		mdmWindowsProfilesStatusJoin,
		batchScriptExecutionJoin,
		hostMDMSeenJoin,

		// Conditions
		ds.whereFilterHostsByTeams(filter, "h"),
		softwareFilter,
		munkiFilter,
		lowDiskSpaceFilter,
		batchScriptExecutionFilter,
	)

	now := ds.clock.Now()
	sqlStmt, whereParams = filterHostsByStatus(now, sqlStmt, opt, whereParams)
	sqlStmt, whereParams = filterHostsByTeam(sqlStmt, opt, whereParams)
	sqlStmt, whereParams = filterHostsByPolicy(sqlStmt, opt, whereParams)
	sqlStmt, whereParams = filterHostsByMDM(sqlStmt, opt, whereParams)
	sqlStmt, whereParams = filterHostsByDEPAssignProfile(sqlStmt, opt, whereParams)
	sqlStmt, whereParams = filterHostsByConnectedToFleet(sqlStmt, opt, whereParams)
	diskEncryptionConfig, err := ds.GetConfigEnableDiskEncryption(ctx, opt.TeamFilter)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil, ctxerr.Wrap(
				ctx, &fleet.BadRequestError{
					Message:     "fleet is invalid",
					InternalErr: err,
				},
			)
		}
		return "", nil, err
	}
	sqlStmt, whereParams, err = filterHostsByMacOSSettingsStatus(sqlStmt, opt, whereParams, diskEncryptionConfig)
	if err != nil {
		return "", nil, ctxerr.Wrap(ctx, err, "building query to filter macOS settings status")
	}
	sqlStmt, whereParams = filterHostsByMacOSDiskEncryptionStatus(sqlStmt, opt, whereParams, diskEncryptionConfig)
	if opt.OSSettingsFilter.IsValid() {
		sqlStmt, whereParams = ds.filterHostsByOSSettingsStatus(ctx, sqlStmt, opt, whereParams, diskEncryptionConfig)
	} else if opt.OSSettingsDiskEncryptionFilter.IsValid() {
		sqlStmt, whereParams = ds.filterHostsByOSSettingsDiskEncryptionStatus(ctx, sqlStmt, opt, whereParams, diskEncryptionConfig)
	}

	sqlStmt, whereParams, err = ds.filterHostsByMDMBootstrapPackageStatus(ctx, sqlStmt, opt, whereParams)
	if err != nil {
		return "", nil, ctxerr.Wrap(ctx, err, "building bootstrap package status filter")
	}
	sqlStmt, whereParams = filterHostsByOS(sqlStmt, opt, whereParams)
	sqlStmt, whereParams = filterHostsByVulnerability(sqlStmt, opt, whereParams)
	sqlStmt, whereParams = filterHostsByProfileStatus(sqlStmt, opt, whereParams)
	sqlStmt, whereParams = hostSearchLike(sqlStmt, whereParams, opt.MatchQuery, append(hostSearchColumns, "display_name")...)

	// A search LEFT joins host_display_names (see displayNameJoin).
	orderKeys := hostListOrderKeys(&opt.ListOptions, hostAllowedOrderKeys, opt.MatchQuery == "")
	sqlStmt, whereParams, err = appendListOptionsWithCursorToSQLSecure(sqlStmt, whereParams, &opt.ListOptions, orderKeys)
	if err != nil {
		return "", nil, ctxerr.Wrap(ctx, err, "apply list options")
	}
	if mode == hostFilterCount {
		// The filters, sort key and cursor only append to the statement, so countJoinsAt is still
		// right after FROM hosts h.
		sqlStmt = sqlStmt[:countJoinsAt] + hostCountJoinsReferencedBy(sqlStmt) + sqlStmt[countJoinsAt:]
	}

	if pageIDsFirst {
		// Only the joins the SELECT and ORDER BY use; each has at most one row per host.
		sqlStmt = selectStmt + `FROM (` + sqlStmt + `) page_hosts JOIN hosts h ON h.id = page_hosts.id` +
			hostListJoins + hostMDMJoin + failingPoliciesJoin + hostOSJoin + displayNameJoin + hostMobileMDMSeenTimeJoin
		outerOpts := opt.ListOptions
		outerOpts.Page, outerOpts.After = 0, ""
		sqlStmt, _, err = appendListOptionsWithCursorToSQLSecure(sqlStmt, nil, &outerOpts, orderKeys)
		if err != nil {
			return "", nil, ctxerr.Wrap(ctx, err, "apply list options to page")
		}
	}

	params := selectParams
	params = append(params, joinParams...)
	params = append(params, whereParams...)
	return sqlStmt, params, nil
}

func (*Datastore) getBatchExecutionFilters(whereParams []interface{}, opt fleet.HostListOptions) (batchScriptExecutionJoin string, batchScriptExecutionFilter string, updatedWhereParams []interface{}) {
	batchScriptExecutionJoin = `LEFT JOIN batch_activity_host_results bsehr ON h.id = bsehr.host_id JOIN batch_activities ba ON bsehr.batch_execution_id = ba.execution_id`
	batchScriptExecutionFilter = `ba.execution_id = ?`
	whereParams = append(whereParams, *opt.BatchScriptExecutionIDFilter)
	if opt.BatchScriptExecutionStatusFilter.IsValid() {
		batchScriptExecutionJoin += ` LEFT JOIN host_script_results hsr ON bsehr.host_execution_id = hsr.execution_id LEFT JOIN upcoming_activities ua ON ua.execution_id = bsehr.host_execution_id`
		switch opt.BatchScriptExecutionStatusFilter {
		case fleet.BatchScriptExecutionRan:
			batchScriptExecutionFilter += ` AND hsr.exit_code = 0 AND hsr.canceled = 0`
		case fleet.BatchScriptExecutionPending:
			// Pending can mean "waiting for execution" or "waiting for results".
			// hsr.exit_code IS NULL <- this means the script has not reported back
			// hsr.canceled = 0 <- this means the script is running and we haven't canceled it.
			// bsehr.error IS NULL <- this means the batch script framework didn't mark this host as incompatible
			//                        with this script run.
			// bsehr.host_execution_id IS NULL <- this means the batch hasn't queued a run for this host yet.
			// ua.id IS NOT NULL <- this means the queued run still has an upcoming_activities row, so it was not removed.
			batchScriptExecutionFilter += ` AND (
				(hsr.host_id IS NOT NULL AND hsr.exit_code IS NULL AND hsr.canceled = 0 AND bsehr.error IS NULL)
				OR (hsr.host_id IS NULL AND bsehr.error IS NULL AND ba.canceled = 0 AND bsehr.host_execution_id IS NULL)
				OR (hsr.host_id IS NULL AND bsehr.error IS NULL AND ba.canceled = 0 AND ua.id IS NOT NULL)
			)`
		case fleet.BatchScriptExecutionErrored:
			batchScriptExecutionFilter += ` AND hsr.exit_code <> 0 AND hsr.canceled = 0`
		case fleet.BatchScriptExecutionIncompatible:
			batchScriptExecutionFilter += ` AND bsehr.error IS NOT NULL`
		case fleet.BatchScriptExecutionCanceled:
			// A host may have a host_script_results record if the batch started, in which case canceling will set that record's `canceled` field.
			// Or it may not have one, if it's a scheduled batch, in which case if the batch is marked as canceled then we'll count
			// the host as canceled as well.
			// If a script run is canceled while queued and not activated, Fleet deletes its upcoming_activities row
			// without writing a host_script_results row.
			batchScriptExecutionFilter += ` AND (
				hsr.canceled = 1
				OR (hsr.host_id IS NULL AND bsehr.error IS NULL AND ba.canceled = 1)
				OR (hsr.host_id IS NULL AND bsehr.error IS NULL AND bsehr.host_execution_id IS NOT NULL AND ua.id IS NULL)
			)`
		}
	}
	return batchScriptExecutionJoin, batchScriptExecutionFilter, whereParams
}

func filterHostsByTeam(sql string, opt fleet.HostListOptions, params []interface{}) (string, []interface{}) {
	if opt.TeamFilter == nil {
		// default "all teams" option
		return sql, params
	}

	if *opt.TeamFilter == uint(0) {
		// "no team" option (where TeamFilter is explicitly zero) excludes hosts that are assigned to any team
		sql += ` AND h.team_id IS NULL`
		return sql, params
	}

	sql += ` AND h.team_id = ?`
	params = append(params, *opt.TeamFilter)

	return sql, params
}

// Requires the hdep join from hostMDMJoin.
func filterHostsByDEPAssignProfile(sql string, opt fleet.HostListOptions, params []any) (string, []any) {
	switch {
	case ptr.ValOrZero(opt.DEPProfileErrorFilter):
		sql += ` AND hdep.deleted_at IS NULL AND hdep.assign_profile_response IN ('` + string(fleet.DEPAssignProfileResponseFailed) + `', '` + string(fleet.DEPAssignProfileResponseThrottled) + `')`
	case opt.DEPAssignProfileResponseFilter != nil && *opt.DEPAssignProfileResponseFilter != "":
		sql += ` AND hdep.deleted_at IS NULL AND hdep.assign_profile_response = ?`
		params = append(params, string(*opt.DEPAssignProfileResponseFilter))
	}
	return sql, params
}

func filterHostsByMDM(sql string, opt fleet.HostListOptions, params []interface{}) (string, []interface{}) {
	if opt.MDMIDFilter != nil {
		sql += ` AND hmdm.mdm_id = ?`
		params = append(params, *opt.MDMIDFilter)
	}
	if opt.MDMNameFilter != nil {
		sql += ` AND hmdm.name = ?`
		params = append(params, *opt.MDMNameFilter)
	}
	if opt.MDMEnrollmentStatusFilter != "" {
		// NOTE: ds.UpdateHostTablesOnMDMUnenroll sets installed_from_dep = 0 so DEP hosts are not counted as pending after unenrollment
		switch opt.MDMEnrollmentStatusFilter {
		case fleet.MDMEnrollStatusAutomatic:
			sql += ` AND hmdm.enrolled = 1 AND hmdm.installed_from_dep = 1`
		case fleet.MDMEnrollStatusManual:
			sql += ` AND hmdm.enrolled = 1 AND hmdm.installed_from_dep = 0 AND hmdm.is_personal_enrollment = 0`
		case fleet.MDMEnrollStatusPersonal:
			// IS NULL mirrors the enrollment_status column's fall-through for unclassified personal hosts.
			sql += ` AND hmdm.enrolled = 1 AND hmdm.installed_from_dep = 0 AND hmdm.is_personal_enrollment = 1` +
				` AND (hmdm.personal_enrollment_type IS NULL OR hmdm.personal_enrollment_type != 'manual_profile')`
		case fleet.MDMEnrollStatusManualPersonal:
			sql += ` AND hmdm.enrolled = 1 AND hmdm.installed_from_dep = 0 AND hmdm.is_personal_enrollment = 1` +
				` AND hmdm.personal_enrollment_type = 'manual_profile'`
		case fleet.MDMEnrollStatusEnrolled:
			sql += ` AND hmdm.enrolled = 1`
		case fleet.MDMEnrollStatusPending:
			sql += ` AND hmdm.enrolled = 0 AND hmdm.installed_from_dep = 1`
		case fleet.MDMEnrollStatusUnenrolled:
			sql += ` AND hmdm.enrolled = 0 AND hmdm.installed_from_dep = 0`
		}
	}
	if opt.MDMNameFilter != nil || opt.MDMIDFilter != nil || opt.MDMEnrollmentStatusFilter != "" {
		sql += ` AND NOT COALESCE(hmdm.is_server, false) AND h.platform IN ('darwin', 'windows', 'ios', 'ipados', 'tvos', 'android')`
	}
	return sql, params
}

func filterHostsByConnectedToFleet(sql string, opt fleet.HostListOptions, params []any) (string, []any) {
	if opt.ConnectedToFleetFilter != nil && *opt.ConnectedToFleetFilter {
		sql += " AND (ne.id IS NOT NULL OR mwe.host_uuid IS NOT NULL)"
	}
	return sql, params
}

func filterHostsByOS(sql string, opt fleet.HostListOptions, params []interface{}) (string, []interface{}) {
	if opt.OSIDFilter != nil { //nolint:gocritic // ignore ifElseChain
		sql += ` AND hos.os_id = ?`
		params = append(params, *opt.OSIDFilter)
	} else if opt.OSNameFilter != nil && opt.OSVersionFilter != nil {
		if fleet.IsArchGroupedOSName(*opt.OSNameFilter) {
			// The OS inventory records these hosts as "Arch Linux"; only their display string has their own name and version.
			// Requiring the inventory row matches what fleet.HostAPIOS returns and keeps list and count in step.
			inventoryName := fleet.InventoryOSName(*opt.OSNameFilter)
			sql += ` AND h.os_version = ? AND hos.os_id IN (SELECT id FROM operating_systems WHERE name = ?)`
			params = append(params, *opt.OSNameFilter+" "+*opt.OSVersionFilter, inventoryName)
		} else {
			names := fleet.InventoryOSNames(*opt.OSNameFilter)
			sql += ` AND hos.os_id IN (SELECT id FROM operating_systems WHERE name IN (?, ?) AND version = ?)`
			params = append(params, names[0], names[len(names)-1], *opt.OSVersionFilter)
		}
	} else if opt.OSVersionIDFilter != nil {
		sql += ` AND hos.os_id IN (SELECT id FROM operating_systems WHERE os_version_id = ?)`
		params = append(params, *opt.OSVersionIDFilter)
	}
	return sql, params
}

func filterHostsByPolicy(sql string, opt fleet.HostListOptions, params []interface{}) (string, []interface{}) {
	if opt.PolicyIDFilter != nil && opt.PolicyResponseFilter != nil {
		// A deleted policy's results outlive it until the policy_membership_cleanup schedule removes them.
		sql += ` AND pm.policy_id = ? AND pm.passes = ?
			AND EXISTS (SELECT 1 FROM policies pol WHERE pol.id = pm.policy_id AND pol.pending_deletion = 0)`
		params = append(params, *opt.PolicyIDFilter, *opt.PolicyResponseFilter)
	} else if opt.PolicyIDFilter != nil && opt.PolicyResponseFilter == nil {
		sql += ` AND (pm.policy_id = ? OR pm.policy_id IS NULL) AND pm.passes IS NULL`
		params = append(params, *opt.PolicyIDFilter)
	}
	return sql, params
}

// hostMDMEnrollmentJoin uses a dedicated alias (nes) to avoid colliding with
// the connected-to-Fleet join (ne).
const hostMDMEnrollmentJoin = `
	LEFT JOIN nano_enrollments nes ON nes.id = h.uuid AND nes.type IN ('Device', 'User Enrollment (Device)')`

// hostMDMSeenTimeJoin provides the Apple MDM last-seen time for hosts that
// never check in via osquery (iOS and iPadOS).
const hostMDMSeenTimeJoin = hostMDMEnrollmentJoin + `
	LEFT JOIN nano_seen_times nst ON nst.id = nes.id`

// hostMobileMDMSeenTimeJoin is the mobile online/offline join. Filters to
// active enrollments only (nano_seen_times.seen_time keeps updating after
// checkout, so the enabled = 1 gate on nesm keeps checked-out devices out
// of the mobile online window). Aliases nesm (nano_enrollments) and nstm
// (nano_seen_times) coexist with hostMDMSeenTimeJoin's nes/nst so
// MIA/Missing can still use the unfiltered join in the same query.
//
// detail_updated_at in hostMobileOnlineExpr is not gated on enrollment
// state, so a checked-out device with a fresh detail_updated_at still reads
// online for up to MobileOnlineWindow after checkout. See Host.mobileStatus
// for the Go mirror.
const hostMobileMDMSeenTimeJoin = `
	LEFT JOIN nano_enrollments nesm ON nesm.id = h.uuid AND nesm.enabled = 1 AND nesm.type IN ('Device', 'User Enrollment (Device)')
	LEFT JOIN nano_seen_times nstm ON nstm.id = nesm.id`

// hostEffectiveLastSeenExpr is the effective "last seen" time for a host: the greatest of the osquery
// seen_time and the MDM seen time, then detail_updated_at (treating the Never sentinel as null),
// then created_at.
// Requires hostMDMSeenTimeJoin (aliases nes/nst) and the host_seen_times join (alias hst) to be present.
const hostEffectiveLastSeenExpr = `COALESCE(GREATEST(COALESCE(hst.seen_time, nst.seen_time), COALESCE(nst.seen_time, hst.seen_time)), NULLIF(h.detail_updated_at, '` + server.NeverTimestamp + `'), h.created_at)`

// mobileOnlineWindowSeconds derives from fleet.MobileOnlineWindow so the SQL
// INTERVAL and Host.mobileStatus stay in sync.
const mobileOnlineWindowSeconds = int(fleet.MobileOnlineWindow / time.Second)

// hostMobileOnlineExpr is the freshest MDM activity signal for mobile hosts:
// the GREATEST of nstm.seen_time and non-sentinel label_updated_at, NULL when
// neither is available. The COALESCE-swap trick keeps GREATEST NULL-safe (a
// bare GREATEST returns NULL if any argument is NULL). No hst.seen_time
// (mobile enrollment paths don't write host_seen_times) and no created_at
// fallback (never-checked-in device stays offline). label_updated_at is
// preferred over detail_updated_at because Android's AMAPI ingestion stamps
// detail_updated_at with the device's report time (subject to Pub/Sub
// delivery lag) while label_updated_at is Fleet's process time. Mirrors
// Host.mobileStatus, which takes the max of LastMDMCheckedInAt and
// LabelUpdatedAt — using COALESCE here instead of GREATEST would let a stale
// nstm.seen_time shadow a fresher label_updated_at and split the two paths.
// Requires hostMobileMDMSeenTimeJoin.
const hostMobileOnlineExpr = `GREATEST(` +
	`COALESCE(nstm.seen_time, NULLIF(h.label_updated_at, '` + server.NeverTimestamp + `')), ` +
	`COALESCE(NULLIF(h.label_updated_at, '` + server.NeverTimestamp + `'), nstm.seen_time)` +
	`)`

func filterHostsByStatus(now time.Time, sql string, opt fleet.HostListOptions, params []interface{}) (string, []interface{}) {
	switch opt.StatusFilter {
	case fleet.StatusNew:
		sql += "AND DATE_ADD(h.last_enrolled_at, INTERVAL 1 DAY) >= ? AND (hmdm.enrollment_status IS NULL OR hmdm.enrollment_status != 'Pending')"
		params = append(params, now)
	case fleet.StatusOnline:
		sql += fmt.Sprintf(
			`AND (CASE WHEN h.platform IN ('ios','ipados','tvos','android')
				THEN DATE_ADD(%s, INTERVAL %d SECOND) > ?
				ELSE DATE_ADD(COALESCE(hst.seen_time, h.created_at), INTERVAL LEAST(h.distributed_interval, h.config_tls_refresh) + %d SECOND) > ?
			END)`,
			hostMobileOnlineExpr, mobileOnlineWindowSeconds, fleet.OnlineIntervalBuffer,
		)
		params = append(params, now, now)
	case fleet.StatusOffline:
		sql += fmt.Sprintf(
			`AND (CASE WHEN h.platform IN ('ios','ipados','tvos','android')
				THEN (DATE_ADD(%s, INTERVAL %d SECOND) <= ? OR %s IS NULL)
				ELSE DATE_ADD(COALESCE(hst.seen_time, h.created_at), INTERVAL LEAST(h.distributed_interval, h.config_tls_refresh) + %d SECOND) <= ?
			END)`,
			hostMobileOnlineExpr, mobileOnlineWindowSeconds, hostMobileOnlineExpr, fleet.OnlineIntervalBuffer,
		)
		params = append(params, now, now)
	case fleet.StatusMIA, fleet.StatusMissing:
		// This must stay in sync with the missing_30_days_count computation in GenerateHostStatusStatistics.
		sql += "AND DATE_ADD(" + hostEffectiveLastSeenExpr + ", INTERVAL 30 DAY) <= ? AND (hmdm.enrollment_status IS NULL OR hmdm.enrollment_status != 'Pending')"
		params = append(params, now)
	case fleet.StatusEnrolled:
		// Same pending exclusion as the per-platform counts in GenerateHostStatusStatistics.
		sql += "AND (hmdm.enrollment_status IS NULL OR hmdm.enrollment_status != 'Pending')"
	}
	return sql, params
}

func filterHostsByMacOSSettingsStatus(sql string, opt fleet.HostListOptions, params []any, diskEncryptionConfig fleet.DiskEncryptionConfig) (string, []any, error) {
	if !opt.MacOSSettingsFilter.IsValid() {
		return sql, params, nil
	}

	// ensure the host has MDM turned on
	whereStatus := " AND ne.id IS NOT NULL AND hmdm.enrolled = 1"
	// macOS settings filter is not compatible with the "all teams" option so append the "no
	// team" filter here (note that filterHostsByTeam applies the "no team" filter if TeamFilter == 0)
	if opt.TeamFilter == nil {
		whereStatus += ` AND h.team_id IS NULL`
	}

	whereStatus += fmt.Sprintf(` AND %s = ?`, sqlCaseMDMAppleStatus(diskEncryptionConfig))

	return sql + whereStatus, append(params, opt.MacOSSettingsFilter), nil
}

func filterHostsByMacOSDiskEncryptionStatus(sql string, opt fleet.HostListOptions, params []any, diskEncryptionConfig fleet.DiskEncryptionConfig) (string, []any) {
	if !opt.MacOSSettingsDiskEncryptionFilter.IsValid() {
		return sql, params
	}

	var subquery string
	var subqueryParams []interface{}
	switch opt.MacOSSettingsDiskEncryptionFilter {
	case fleet.DiskEncryptionVerified:
		subquery, subqueryParams = subqueryFileVaultVerified(diskEncryptionConfig)
	case fleet.DiskEncryptionVerifying:
		subquery, subqueryParams = subqueryFileVaultVerifying(diskEncryptionConfig)
	case fleet.DiskEncryptionActionRequired:
		subquery, subqueryParams = subqueryFileVaultActionRequired(diskEncryptionConfig)
	case fleet.DiskEncryptionEnforcing:
		subquery, subqueryParams = subqueryFileVaultEnforcing()
	case fleet.DiskEncryptionFailed:
		subquery, subqueryParams = subqueryFileVaultFailed()
	case fleet.DiskEncryptionRemovingEnforcement:
		subquery, subqueryParams = subqueryFileVaultRemovingEnforcement(diskEncryptionConfig)
	}

	whereStatus := fmt.Sprintf(` AND EXISTS (%s) AND ne.id IS NOT NULL AND hmdm.enrolled = 1`, subquery)
	// the derivation depends on the fleet's settings, so scope to "no team"
	// like the other OS settings filters
	if opt.TeamFilter == nil {
		whereStatus += ` AND h.team_id IS NULL`
	}
	return sql + whereStatus, append(params, subqueryParams...)
}

func (ds *Datastore) filterHostsByOSSettingsStatus(ctx context.Context, sql string, opt fleet.HostListOptions, params []any, diskEncryptionConfig fleet.DiskEncryptionConfig) (string, []any) {
	if !opt.OSSettingsFilter.IsValid() {
		return sql, params
	}

	// TODO: Look into ways we can convert some of the LEFT JOINs in the main list hosts query
	// to INNER JOINs if the OSSettingsFilter is set. This would allow us to use indices
	// from the `host_mdm` table, for example, to cut down on the number of rows that need
	// to be scanned. For now, this method assumes that LEFT JOINs are used in the main query
	// and adds extra where clauses to filter out Windows hosts that are not enrolled to Fleet MDM
	// or are servers. Similar logic could be applied to macOS hosts but is not included in this
	// current implementation.

	// Linux has only disk encryption to report as OS setting, so only include the
	// supported linux platforms if disk encryption is enabled.
	includeLinuxCond := "FALSE"
	if diskEncryptionConfig.LinuxEscrowEnabled {
		includeLinuxCond = sqlLUKSSupportedHostCond
	}

	sqlFmt := ` AND (
		(h.platform = 'windows' AND mwe.host_uuid IS NOT NULL AND hmdm.enrolled = 1) -- windows
		OR (h.platform IN ('darwin', 'ios', 'ipados', 'tvos') AND ne.id IS NOT NULL AND hmdm.enrolled = 1) -- apple
		OR (h.platform = 'android' AND hmdm.enrolled = 1 AND ad.host_id IS NOT NULL) -- android
		OR ` + includeLinuxCond + `
	)`

	if opt.TeamFilter == nil {
		// OS settings filter is not compatible with the "all teams" option so append the "no team"
		// filter here (note that filterHostsByTeam applies the "no team" filter if TeamFilter == 0)
		sqlFmt += ` AND h.team_id IS NULL`
	}
	var whereMacOS, whereWindows, whereLinux, whereAndroid string
	sqlFmt += `
AND (
	(h.platform = 'windows' AND (%s))
	OR (h.platform IN ('darwin', 'ios', 'ipados', 'tvos') AND (%s))
	OR (h.platform = 'android' AND (%s))
	OR (` + includeLinuxCond + ` AND (%s))
)`

	// construct the WHERE for macOS
	whereMacOS = fmt.Sprintf(`(%s) = ?`, sqlCaseMDMAppleStatus(diskEncryptionConfig))
	paramsMacOS := []any{opt.OSSettingsFilter}

	// construct the WHERE for linux
	whereLinux = fmt.Sprintf(`(%s) = ?`, sqlCaseLinuxOSSettingsStatus())
	paramsLinux := []any{opt.OSSettingsFilter}

	// Construct the where for Android
	whereAndroid = fmt.Sprintf(`(%s) = ?`, sqlCaseMDMAndroidStatus())
	paramsAndroid := []any{opt.OSSettingsFilter}

	// construct the WHERE for windows
	whereWindows = `hmdm.is_server = 0`
	paramsWindows := []any{}
	// The per-host profile status bucket is read from the maintained host_mdm_windows_profiles_status rollup, which is
	// much faster than recomputing it here for a large host list.
	profilesStatus := `COALESCE(hmwps.status, '')`

	bitlockerStatus := `''`
	if diskEncryptionConfig.WindowsEnabled {
		// Count "BitLocker action required" as pending for profile status.
		bitlockerStatus = fmt.Sprintf(
			`
            CASE WHEN (%s) THEN
                'bitlocker_pending'
            WHEN (%s) THEN
                'bitlocker_verified'
            WHEN (%s) THEN
                'bitlocker_verifying'
            WHEN (%s) THEN
                'bitlocker_pending'
            WHEN (%s) THEN
                'bitlocker_failed'
            ELSE
                ''
            END`,
			ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionActionRequired, diskEncryptionConfig.BitLockerPINRequired),
			ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionVerified, diskEncryptionConfig.BitLockerPINRequired),
			ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionVerifying, diskEncryptionConfig.BitLockerPINRequired),
			ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionEnforcing, diskEncryptionConfig.BitLockerPINRequired),
			ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionFailed, diskEncryptionConfig.BitLockerPINRequired),
		)
	}

	whereWindows += fmt.Sprintf(` AND (
    CASE (%s)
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
    END) = ?`, profilesStatus, bitlockerStatus, bitlockerStatus, bitlockerStatus, bitlockerStatus)

	paramsWindows = append(paramsWindows, opt.OSSettingsFilter)
	params = append(params, paramsWindows...)
	params = append(params, paramsMacOS...)
	params = append(params, paramsAndroid...)
	params = append(params, paramsLinux...)

	return sql + fmt.Sprintf(sqlFmt, whereWindows, whereMacOS, whereAndroid, whereLinux), params
}

func (ds *Datastore) filterHostsByOSSettingsDiskEncryptionStatus(ctx context.Context, sql string, opt fleet.HostListOptions, params []any, diskEncryptionConfig fleet.DiskEncryptionConfig) (string, []any) {
	if !opt.OSSettingsDiskEncryptionFilter.IsValid() {
		return sql, params
	}

	sqlFmt := " AND h.platform IN('windows', 'darwin', 'rhel', " + sqlLUKSSupportedPlatforms + ")"
	if opt.TeamFilter == nil {
		// OS settings filter is not compatible with the "all teams" option so append the "no
		// team" filter here (note that filterHostsByTeam applies the "no team" filter if TeamFilter == 0)
		sqlFmt += ` AND h.team_id IS NULL`
	}
	sqlFmt += ` AND (
		(h.platform = 'windows' AND mwe.host_uuid IS NOT NULL AND hmdm.enrolled = 1 AND hmdm.is_server = 0 AND %s) -- windows
		OR (h.platform = 'darwin' AND ne.id IS NOT NULL AND hmdm.enrolled = 1 AND %s) -- apple
		OR (` + sqlLUKSSupportedHostCond + ` AND %s) -- linux
	)`

	var subqueryMacOS string
	var subqueryParams []interface{}
	whereWindows := "FALSE"
	whereMacOS := "FALSE"
	whereLinux := "FALSE"

	switch opt.OSSettingsDiskEncryptionFilter {
	case fleet.DiskEncryptionVerified:
		if diskEncryptionConfig.WindowsEnabled {
			whereWindows = ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionVerified, diskEncryptionConfig.BitLockerPINRequired)
		}
		subqueryMacOS, subqueryParams = subqueryFileVaultVerified(diskEncryptionConfig)

	case fleet.DiskEncryptionVerifying:
		if diskEncryptionConfig.WindowsEnabled {
			whereWindows = ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionVerifying, diskEncryptionConfig.BitLockerPINRequired)
		}
		subqueryMacOS, subqueryParams = subqueryFileVaultVerifying(diskEncryptionConfig)

	case fleet.DiskEncryptionActionRequired:
		if diskEncryptionConfig.WindowsEnabled {
			whereWindows = ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionActionRequired, diskEncryptionConfig.BitLockerPINRequired)
		}
		subqueryMacOS, subqueryParams = subqueryFileVaultActionRequired(diskEncryptionConfig)

	case fleet.DiskEncryptionEnforcing:
		if diskEncryptionConfig.WindowsEnabled {
			whereWindows = ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionEnforcing, diskEncryptionConfig.BitLockerPINRequired)
		}
		subqueryMacOS, subqueryParams = subqueryFileVaultEnforcing()

	case fleet.DiskEncryptionFailed:
		if diskEncryptionConfig.WindowsEnabled {
			whereWindows = ds.whereBitLockerStatus(ctx, fleet.DiskEncryptionFailed, diskEncryptionConfig.BitLockerPINRequired)
		}
		subqueryMacOS, subqueryParams = subqueryFileVaultFailed()

	case fleet.DiskEncryptionRemovingEnforcement:
		// Windows hosts cannot be removing enforcement status in the current implementation.
		subqueryMacOS, subqueryParams = subqueryFileVaultRemovingEnforcement(diskEncryptionConfig)
	}

	if subqueryMacOS != "" {
		whereMacOS = "EXISTS (" + subqueryMacOS + ")"
	}

	// Linux hosts have disk encryption statuses only if it is enabled.
	if diskEncryptionConfig.LinuxEscrowEnabled {
		whereLinux = fmt.Sprintf(`(%s) = ?`, sqlCaseLinuxDiskEncryptionStatus())
		subqueryParams = append(subqueryParams, opt.OSSettingsDiskEncryptionFilter)
	}

	return sql + fmt.Sprintf(sqlFmt, whereWindows, whereMacOS, whereLinux), append(params, subqueryParams...)
}

func (ds *Datastore) filterHostsByMDMBootstrapPackageStatus(ctx context.Context, sql string, opt fleet.HostListOptions, params []any) (string, []any, error) {
	if opt.MDMBootstrapPackageFilter == nil || !opt.MDMBootstrapPackageFilter.IsValid() {
		return sql, params, nil
	}

	subquery := `SELECT 1
	-- we need to JOIN on hosts again to account for 'pending' hosts that
	-- haven't been enrolled yet, and thus don't have an uuid nor a matching
	-- entry in nano_command_results.
        FROM
            hosts hh
        LEFT JOIN
            host_mdm_apple_bootstrap_packages hmabp ON hmabp.host_uuid = hh.uuid
        LEFT JOIN
            nano_command_results ncr ON ncr.command_uuid = hmabp.command_uuid
        LEFT JOIN
            host_dep_assignments hda ON hda.host_id = hh.id
        WHERE
	      hh.id = h.id AND (hmdm.installed_from_dep = 1 OR hmabp.host_uuid IS NOT NULL)`

	// NOTE: The approach below assumes that there is only one bootstrap package per host. If this
	// is not the case, then the query will need to be updated to use a GROUP BY and HAVING
	// clause to ensure that the correct status is returned.
	switch *opt.MDMBootstrapPackageFilter {
	case fleet.MDMBootstrapPackageFailed:
		subquery += ` AND ncr.status = 'Error'`
	case fleet.MDMBootstrapPackagePending:
		// Pending hosts exclude those that were skipped due to migration or will be skipped due to migration
		allowedDuringMigration, err := ds.bootstrapPackageAllowedDuringMigration(ctx, opt.TeamFilter)
		if err != nil {
			return "", nil, err
		}
		subquery += ` AND (hmabp.skipped = 0 OR hmabp.skipped IS NULL) AND (? OR hda.mdm_migration_deadline IS NULL OR hda.mdm_migration_completed IS NOT NULL) AND (ncr.status IS NULL OR (ncr.status != 'Acknowledged' AND ncr.status != 'Error'))`
		params = append(params, allowedDuringMigration)
	case fleet.MDMBootstrapPackageInstalled:
		subquery += ` AND ncr.status = 'Acknowledged'`
	}

	subquery += ` AND hh.platform = 'darwin'`

	newSQL := ""
	if opt.TeamFilter == nil {
		// macOS setup filter is not compatible with the "all teams" option so append the "no
		// team" filter here (note that filterHostsByTeam applies the "no team" filter if TeamFilter == 0)
		newSQL += ` AND h.team_id IS NULL`
	}
	newSQL += fmt.Sprintf(` AND EXISTS (
        %s
    )
    `, subquery)

	return sql + newSQL, params, nil
}

func filterHostsByVulnerability(sqlstmt string, opt fleet.HostListOptions, params []interface{}) (string, []interface{}) {
	if opt.VulnerabilityFilter != nil {
		// The derived table lets MySQL materialize the UNION once; a bare UNION inside
		// IN runs as a dependent subquery, re-evaluated for every host row.
		sqlstmt += ` AND h.id IN (SELECT vh.host_id FROM (
			SELECT hs.host_id FROM host_software hs
			JOIN software_cve sc ON sc.software_id = hs.software_id
			WHERE sc.cve = ?

			UNION

			SELECT hos.host_id FROM host_operating_system hos
			JOIN operating_system_vulnerabilities osv ON osv.operating_system_id = hos.os_id
			WHERE osv.cve = ?) vh)`

		params = append(params, opt.VulnerabilityFilter, opt.VulnerabilityFilter)
	}

	return sqlstmt, params
}

func filterHostsByProfileStatus(sqlstmt string, opt fleet.HostListOptions, params []interface{}) (string, []interface{}) {
	if opt.ProfileUUIDFilter != nil && opt.ProfileStatusFilter != nil {

		switch {
		case strings.HasPrefix(*opt.ProfileUUIDFilter, fleet.MDMAppleProfileUUIDPrefix):
			sqlstmt += ` AND EXISTS (
		SELECT
			1
		FROM
			host_mdm_apple_profiles hmap
		WHERE
			hmap.host_uuid = h.uuid
				AND hmap.profile_uuid = ?
				AND hmap.status = ?)`
		case strings.HasPrefix(*opt.ProfileUUIDFilter, fleet.MDMAppleDeclarationUUIDPrefix):
			sqlstmt += ` AND EXISTS (
		SELECT
			1
		FROM
			host_mdm_apple_declarations had
		WHERE
			had.host_uuid = h.uuid
				AND had.declaration_uuid = ?
				AND had.status = ?)`
		case strings.HasPrefix(*opt.ProfileUUIDFilter, fleet.MDMWindowsProfileUUIDPrefix):
			sqlstmt += ` AND EXISTS (
		SELECT
			1
		FROM
			host_mdm_windows_profiles hwap
		WHERE
			hwap.host_uuid = h.uuid
			AND hwap.profile_uuid = ?
			AND hwap.status = ?) AND ` + hostIsWindowsMDMOwner
		case strings.HasPrefix(*opt.ProfileUUIDFilter, fleet.MDMAndroidProfileUUIDPrefix):
			sqlstmt += ` AND EXISTS (
		SELECT
			1
		FROM
			host_mdm_android_profiles hmap
		WHERE
			hmap.host_uuid = h.uuid
			AND hmap.profile_uuid = ?
			AND hmap.status = ?)`
		default:
			return sqlstmt, params
		}

		params = append(params, opt.ProfileUUIDFilter, opt.ProfileStatusFilter)
	}

	return sqlstmt, params
}

func (ds *Datastore) CountHosts(ctx context.Context, filter fleet.TeamFilter, opt fleet.HostListOptions) (int, error) {
	sql := `SELECT count(*) `

	// Ignore pagination in count.
	opt.Page = 0
	opt.PerPage = 0
	// Counting hosts needs their issue counts only when the sort key and its cursor read them.
	opt.DisableIssues = opt.ListOptions.OrderKey != "issues"
	// device_mapping is never selected when counting, so skip its (expensive) subquery.
	opt.DeviceMapping = false

	var params []interface{}

	sql, params, err := ds.applyHostFilters(ctx, opt, sql, filter, params, hostFilterCount)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "count hosts: apply host filters")
	}

	var count int
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &count, sql, params...); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "count hosts")
	}

	return count, nil
}

type windowsEnrollmentFleetHost struct {
	UUID          string  `db:"uuid"`
	TeamID        *uint   `db:"team_id"`
	OsqueryHostID *string `db:"osquery_host_id"`
	// IsOwner is whether the host owns its UUID's Windows MDM state.
	IsOwner bool `db:"is_owner"`
}

// recordDeletedWindowsHostFleetsDB saves on each deleted Windows host's enrollment the fleet its device comes back to. hosts must be
// in id order: when several share a UUID, the host is the UUID's Windows MDM owner, else chosen as windowsEnrollmentBoundHostsDB
// binds secrets, the osquery_host_id match, else the lowest id.
func recordDeletedWindowsHostFleetsDB(ctx context.Context, tx sqlx.ExtContext, hosts []windowsEnrollmentFleetHost) error {
	owners := make(map[string]windowsEnrollmentFleetHost, len(hosts))
	for _, h := range hosts {
		key := strings.ToLower(h.UUID)
		chosen, seen := owners[key]
		if chosen.IsOwner {
			continue
		}
		if !seen || h.IsOwner || (h.OsqueryHostID != nil && strings.EqualFold(*h.OsqueryHostID, h.UUID)) {
			owners[key] = h
		}
	}
	// One statement per fleet rather than per host. Fleet IDs start at 1, so 0 stands for no fleet. It is stored as 0, not NULL,
	// because NULL means no fleet was recorded and sends the host to the default fleet.
	type fleetKey struct {
		teamID  uint
		isOwner bool
	}
	uuidsByTeam := make(map[fleetKey][]string)
	for _, owner := range owners {
		key := fleetKey{teamID: ptr.ValOrZero(owner.TeamID), isOwner: owner.IsOwner}
		uuidsByTeam[key] = append(uuidsByTeam[key], owner.UUID)
	}
	keys := slices.SortedFunc(maps.Keys(uuidsByTeam), func(a, b fleetKey) int {
		if c := cmp.Compare(a.teamID, b.teamID); c != 0 || a.isOwner == b.isOwner {
			return c
		}
		if a.isOwner {
			return 1
		}
		return -1
	})
	for _, key := range keys {
		// A host that isn't the owner never replaces a recorded fleet, such as the one its owner's deletion recorded.
		fleetValue := "?"
		if !key.isOwner {
			fleetValue = "COALESCE(deleted_host_team_id, ?)"
		}
		for uuids := range slices.Chunk(uuidsByTeam[key], 5000) {
			stmt, args, err := sqlx.In(`
				UPDATE mdm_windows_enrollments SET updated_at = CURRENT_TIMESTAMP, deleted_host_team_id = `+fleetValue+`, fleetd_present_at = NULL
				WHERE host_uuid IN (?)`,
				key.teamID, uuids)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build record of deleted windows hosts' fleets")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "record deleted windows hosts' fleets on their enrollments")
			}
		}
	}
	return nil
}

func (ds *Datastore) CleanupIncomingHosts(ctx context.Context, now time.Time) ([]uint, error) {
	var ids []uint
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		selectIDs := `
		SELECT
		  id
		FROM
		  hosts
		WHERE
		  hostname = '' AND
		  osquery_version = '' AND
		  hardware_serial = '' AND
		  created_at < (? - INTERVAL 5 MINUTE)`
		if err := sqlx.SelectContext(ctx, tx, &ids, selectIDs, now); err != nil {
			return ctxerr.Wrap(ctx, err, "load incoming hosts to cleanup")
		}

		cleanupHostDisplayName := fmt.Sprintf(
			`DELETE FROM host_display_names WHERE host_id IN (%s)`,
			selectIDs,
		)
		if _, err := tx.ExecContext(ctx, cleanupHostDisplayName, now); err != nil {
			return ctxerr.Wrap(ctx, err, "cleanup host_display_names")
		}

		// This path bypasses deleteHosts, so it needs the same enrollment touch.
		// selectIDs is embedded rather than expanding ids into placeholders,
		// which a large backlog could push past MySQL's placeholder limit.
		touchEnrollments := fmt.Sprintf(
			`
			UPDATE mdm_windows_enrollments SET updated_at = CURRENT_TIMESTAMP
			WHERE host_uuid IN (SELECT uuid FROM hosts WHERE uuid <> '' AND id IN (%s))`,
			selectIDs,
		)
		if _, err := tx.ExecContext(ctx, touchEnrollments, now); err != nil {
			return ctxerr.Wrap(ctx, err, "touch windows mdm enrollments of incoming hosts")
		}
		// Like deleteHosts, an enrollment whose UUID another host owns stays with that host.
		var windowsHosts []windowsEnrollmentFleetHost
		if err := sqlx.SelectContext(ctx, tx, &windowsHosts, fmt.Sprintf(`
			SELECT h.uuid, h.team_id, h.osquery_host_id, `+hostIsWindowsMDMOwner+` AS is_owner FROM hosts h
			WHERE h.platform = 'windows' AND h.uuid <> '' AND h.id IN (SELECT id FROM (%s) incoming)
				AND NOT EXISTS (
					SELECT 1 FROM host_mdm_uuid_owners hmuo
					WHERE hmuo.host_uuid = h.uuid AND hmuo.mdm_platform = 'windows' AND hmuo.host_id <> h.id AND `+windowsMDMOwnerIsLive+`
				)
			ORDER BY h.id`, selectIDs), now); err != nil {
			return ctxerr.Wrap(ctx, err, "load incoming windows hosts")
		}
		if err := recordDeletedWindowsHostFleetsDB(ctx, tx, windowsHosts); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM host_mdm_uuid_owners WHERE host_id IN (%s)`, selectIDs), now); err != nil {
			return ctxerr.Wrap(ctx, err, "cleanup host_mdm_uuid_owners of incoming hosts")
		}

		cleanupHosts := `
		DELETE FROM hosts
		WHERE hostname = '' AND osquery_version = '' AND hardware_serial = ''
		AND created_at < (? - INTERVAL 5 MINUTE)
		`
		if _, err := tx.ExecContext(ctx, cleanupHosts, now); err != nil {
			return ctxerr.Wrap(ctx, err, "cleanup incoming hosts")
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

func (ds *Datastore) GenerateHostStatusStatistics(ctx context.Context, filter fleet.TeamFilter, now time.Time, platform *string, lowDiskSpace *int) (*fleet.HostSummary, error) {
	// The logic in this function should remain synchronized with
	// host.Status and CountHostsInTargets - that is, the intervals associated
	// with each status must be the same.

	// One `now` per `?`: Missing, offline (mobile + desktop), online
	// (mobile + desktop), new.
	args := []any{now, now, now, now, now, now}
	hostDisksJoin := ``
	lowDiskSelect := `0 low_disk_space`
	if lowDiskSpace != nil {
		hostDisksJoin = `LEFT JOIN host_disks hd ON (h.id = hd.host_id)`
		lowDiskSelect = `COALESCE(SUM(CASE WHEN hd.gigs_disk_space_available >= 0 AND hd.gigs_disk_space_available < ? THEN 1 ELSE 0 END), 0) low_disk_space`
		args = append(args, *lowDiskSpace)
	}

	// Always join with host_mdm to check enrollment status for ABM devices
	hostMdmJoin := `LEFT JOIN host_mdm hmdm ON (h.id = hmdm.host_id)`

	whereClause := ds.whereFilterHostsByTeams(filter, "h")
	if platform != nil {
		whereClause += " AND h.platform IN (?) "
		args = append(args, fleet.ExpandPlatform(*platform))
	}

	depFailed := fmt.Sprintf("'%s'", string(fleet.DEPAssignProfileResponseFailed))
	depThrottled := fmt.Sprintf("'%s'", string(fleet.DEPAssignProfileResponseThrottled))

	sqlStatement := fmt.Sprintf(`
			SELECT
				COUNT(*) total,
				COALESCE(SUM(CASE WHEN DATE_ADD(`+hostEffectiveLastSeenExpr+`, INTERVAL 30 DAY) <= ? AND (hmdm.enrollment_status IS NULL OR hmdm.enrollment_status != 'Pending') THEN 1 ELSE 0 END), 0) missing_30_days_count,
				COALESCE(SUM(CASE
					WHEN h.platform IN ('ios','ipados','tvos','android')
						THEN CASE WHEN DATE_ADD(`+hostMobileOnlineExpr+`, INTERVAL %d SECOND) <= ? OR `+hostMobileOnlineExpr+` IS NULL THEN 1 ELSE 0 END
					ELSE CASE WHEN DATE_ADD(COALESCE(hst.seen_time, h.created_at), INTERVAL LEAST(distributed_interval, config_tls_refresh) + %d SECOND) <= ? THEN 1 ELSE 0 END
				END), 0) offline,
				COALESCE(SUM(CASE
					WHEN h.platform IN ('ios','ipados','tvos','android')
						THEN CASE WHEN DATE_ADD(`+hostMobileOnlineExpr+`, INTERVAL %d SECOND) > ? THEN 1 ELSE 0 END
					ELSE CASE WHEN DATE_ADD(COALESCE(hst.seen_time, h.created_at), INTERVAL LEAST(distributed_interval, config_tls_refresh) + %d SECOND) > ? THEN 1 ELSE 0 END
				END), 0) online,
				COALESCE(SUM(CASE WHEN DATE_ADD(h.last_enrolled_at, INTERVAL 1 DAY) >= ? AND (hmdm.enrollment_status IS NULL OR hmdm.enrollment_status != 'Pending') THEN 1 ELSE 0 END), 0) new,
				COALESCE(SUM(CASE WHEN hdep.deleted_at IS NULL AND hdep.assign_profile_response IN (%s, %s) THEN 1 ELSE 0 END), 0) dep_assign_error_count,
				%s
			FROM hosts h
			LEFT JOIN host_seen_times hst ON (h.id = hst.host_id)`+hostMDMSeenTimeJoin+hostMobileMDMSeenTimeJoin+`
			LEFT JOIN host_dep_assignments hdep ON h.id = hdep.host_id
			%s
			%s
			WHERE %s
			LIMIT 1;
		`, mobileOnlineWindowSeconds, fleet.OnlineIntervalBuffer, mobileOnlineWindowSeconds, fleet.OnlineIntervalBuffer, depFailed, depThrottled, lowDiskSelect, hostMdmJoin, hostDisksJoin, whereClause)

	stmt, args, err := sqlx.In(sqlStatement, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "generating host statistics statement")
	}
	summary := fleet.HostSummary{TeamID: filter.TeamID}
	err = sqlx.GetContext(ctx, ds.reader(ctx), &summary, stmt, args...)
	if err != nil && err != sql.ErrNoRows {
		return nil, ctxerr.Wrap(ctx, err, "generating host statistics")
	}
	if lowDiskSpace == nil {
		// don't return the low disk space count if it wasn't requested
		summary.LowDiskSpaceCount = nil
	}

	// get the counts per platform, the `h` alias for hosts is required so that
	// reusing the whereClause is ok.
	args = []interface{}{}
	if platform != nil {
		args = append(args, fleet.ExpandPlatform(*platform))
	}
	sqlStatement = fmt.Sprintf(`
			SELECT
			  COUNT(*) total,
			  h.platform
			FROM hosts h
			%s
			WHERE %s AND (hmdm.enrollment_status IS NULL OR hmdm.enrollment_status != 'Pending')
			GROUP BY h.platform
		`, hostMdmJoin, whereClause)

	var platforms []*fleet.HostSummaryPlatform
	stmt, args, err = sqlx.In(sqlStatement, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "generating host platforms statement")
	}
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &platforms, stmt, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "generating host platforms statistics")
	}
	summary.Platforms = platforms

	return &summary, nil
}

type enroll uint

const (
	osqueryEnroll enroll = iota
	orbitEnroll
	mdmEnroll
)

// enrolledHostInfo contains information of an enrolled host to
// be used when enrolling orbit/osquery, MDM or just re-enrolling hosts
// (e.g. when a osquery.db is deleted from a host).
//
// NOTE: orbit and osquery running as part of fleetd on a device are identified
// with the same entry in the hosts table.
type enrolledHostInfo struct {
	// ID is the identifier of the host.
	ID uint
	// LastEnrolledAt is the time the host last enrolled to Fleet.
	LastEnrolledAt time.Time
	hostEnrollmentFacts
	// PendingAutopilot indicates the host is a pending Windows Autopilot host that no orbit has enrolled into yet.
	PendingAutopilot bool
	// MatchedBy is which of the enrollment's identifiers found the host.
	MatchedBy hostMatchedBy
}

// hostMatchedBy names the identifier an enrollment matched a host on. Only the osquery identifier is unique in the schema.
type hostMatchedBy string

const (
	hostMatchedByOsqueryIdentifier hostMatchedBy = "osquery_identifier"
	hostMatchedByAppleSerial       hostMatchedBy = "apple_serial"
	hostMatchedByAutopilotDeviceID hostMatchedBy = "autopilot_device_id"
	hostMatchedByAutopilotSerial   hostMatchedBy = "autopilot_serial"
	hostMatchedByAndroidUUID       hostMatchedBy = "android_uuid"
)

// Attempts to find the matching host ID by osqueryID, host UUID or serial
// number. Any of those fields can be left empty if not available, and it will
// use the best match in this order:
//   - if it matched on osquery_host_id (with osqueryID or uuid), use that host
//   - otherwise if it is Apple MDM host and matched on serial, use that host (orbit and osquery enrollments only match
//     a host that has no UUID yet or has the enrolling UUID)
//   - otherwise if it is a pending Windows Autopilot host matched on its Autopilot device ID, then on serial, use that host
//   - otherwise if the enrolling host's platform is "android" and an Android host can be found
//     with a matching uuid, use that host
//
// Note that in general, all options should result in a single match anyway.
// It's just that our DB schema doesn't enforce this (only osquery_host_id has
// a unique constraint). Also, due to things like VMs, the serial number is not
// guaranteed to match a single host. For that reason, we only attempt the
// serial number lookup if Apple MDM is enabled on the server (as we must be
// able to match by serial in this scenario, since this is the only information
// we get when enrolling hosts via Apple DEP) AND if the matched host is on a
// supported MDM platform (darwin, ios, or ipados).
func matchHostDuringEnrollment(
	ctx context.Context,
	q sqlx.QueryerContext,
	enrollType enroll,
	isAppleMDMEnabled bool,
	osqueryID, uuid, serial, autopilotDeviceID, platform string,
) (*enrolledHostInfo, error) {
	candidates, err := findHostsDuringEnrollment(ctx, q, enrollType, isAppleMDMEnabled, osqueryID, uuid, serial, autopilotDeviceID, platform)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, sql.ErrNoRows
	}
	return candidates[0], nil
}

// Rules for which host findHostsDuringEnrollment finds by a serial or an Autopilot device ID. They are conditions of the
// query, ahead of its LIMIT, because they also decide which of several hosts sharing the identifier is found.
const (
	// The serial stands in for a UUID the host doesn't have yet, so fleetd only matches a host that has a UUID when it
	// enrolls with that UUID. MDM check-ins handle a serial that's enrolled under another UUID themselves.
	appleSerialMatchForAgentWhere = `(uuid = '' OR uuid = ?)`
	// Only a host that has never checked in, so a device presenting another device's identifiers can claim a pending
	// host but never take over an enrolled one.
	autopilotHostNeverEnrolledWhere = `h.osquery_host_id IS NULL AND h.orbit_node_key IS NULL`
)

// findHostsDuringEnrollment returns every host the enrollment's identifiers match, best match first (see
// matchHostDuringEnrollment), with at most one host per identifier.
func findHostsDuringEnrollment(
	ctx context.Context,
	q sqlx.QueryerContext,
	enrollType enroll,
	isAppleMDMEnabled bool,
	osqueryID, uuid, serial, autopilotDeviceID, platform string,
) ([]*enrolledHostInfo, error) {
	type hostMatch struct {
		ID             uint
		LastEnrolledAt time.Time `db:"last_enrolled_at"`
		Priority       int
		MatchedBy      hostMatchedBy `db:"matched_by"`
		hostEnrollmentFacts
	}

	var (
		query strings.Builder // note that writes to this cannot fail
		args  []any
		rows  []hostMatch
	)

	if osqueryID != "" || uuid != "" {
		_, _ = query.WriteString(`(SELECT id, last_enrolled_at, '` + string(hostMatchedByOsqueryIdentifier) + `' AS matched_by, 1 priority, ` + hostEnrollmentFactsColumns + ` FROM hosts h WHERE osquery_host_id = ?)`)
		osqueryHostID := osqueryID
		if osqueryID == "" {
			// special-case, if there's no osquery identifier, use the uuid
			osqueryHostID = uuid
		}
		args = append(args, osqueryHostID)
	}

	// We want to prevent orbit enrolling with an osquery identifier to be matched with the serial number.
	orbitEnrollingWithOsqueryIdentifier := enrollType == orbitEnroll && osqueryID != ""

	// Serial-match path: Apple DEP pre-creates host records with hardware_serial set, so orbit-enroll can find them this way.
	// Excludes Windows as well as Android.
	if serial != "" && isAppleMDMEnabled && !orbitEnrollingWithOsqueryIdentifier && platform != "android" && platform != "windows" {
		if query.Len() > 0 {
			_, _ = query.WriteString(" UNION ")
		}
		uuidCond := ""
		args = append(args, serial)
		if enrollType != mdmEnroll {
			uuidCond = " AND " + appleSerialMatchForAgentWhere
			args = append(args, uuid)
		}
		_, _ = query.WriteString(fmt.Sprintf(`(SELECT id, last_enrolled_at, '`+string(hostMatchedByAppleSerial)+`' AS matched_by, 2 priority, `+hostEnrollmentFactsColumns+` FROM hosts h WHERE hardware_serial = ? AND platform IN ('darwin', 'ios', 'ipados', 'tvos')%s ORDER BY id LIMIT 1)`, uuidCond))
	}

	// Windows Autopilot pre-creates a pending host from the Autopilot registry, so orbit-enroll has to be able to find it.
	// Once claimed, the host is matched by UUID.
	// The Autopilot device ID (ZTDID), reported by fleetd, identifies the pending host exactly.
	if autopilotDeviceID != "" && platform == "windows" && !orbitEnrollingWithOsqueryIdentifier {
		if query.Len() > 0 {
			_, _ = query.WriteString(" UNION ")
		}
		_, _ = query.WriteString(`(SELECT h.id, h.last_enrolled_at, '` + string(hostMatchedByAutopilotDeviceID) + `' AS matched_by, 2 priority, ` + hostEnrollmentFactsColumns + `
			FROM hosts h
			JOIN host_autopilot_devices had ON had.host_id = h.id AND had.deleted_at IS NULL
			WHERE had.autopilot_device_id = ? AND h.platform = 'windows' AND ` + autopilotHostNeverEnrolledWhere + `
			ORDER BY h.id LIMIT 1)`)
		args = append(args, autopilotDeviceID)
	}
	// The serial is the fallback for fleetd that does not report the ZTDID. A device that does report one is never matched by
	// serial: its own pending host carries its ZTDID, so a serial match could only be another device's host. Two Autopilot
	// devices can share a serial, and each gets its own pending host; this branch cannot tell them apart and takes the oldest
	// one still unclaimed. A placeholder serial would match unrelated devices, so it is skipped.
	if serial != "" && autopilotDeviceID == "" && platform == "windows" && !orbitEnrollingWithOsqueryIdentifier &&
		!fleet.IsPlaceholderHardwareSerial(serial) {
		if query.Len() > 0 {
			_, _ = query.WriteString(" UNION ")
		}
		_, _ = query.WriteString(`(SELECT h.id, h.last_enrolled_at, '` + string(hostMatchedByAutopilotSerial) + `' AS matched_by, 3 priority, ` + hostEnrollmentFactsColumns + `
			FROM hosts h
			JOIN host_mdm hm ON hm.host_id = h.id
			JOIN host_autopilot_devices had ON had.host_id = h.id AND had.deleted_at IS NULL
			WHERE h.hardware_serial = ? AND h.platform = 'windows' AND hm.enrolled = 0 AND hm.installed_from_dep = 1
				AND ` + autopilotHostNeverEnrolledWhere + `
			ORDER BY h.id LIMIT 1)`)
		args = append(args, serial)
	}

	// Android-specific UUID match
	if uuid != "" && platform == "android" && !orbitEnrollingWithOsqueryIdentifier {
		if query.Len() > 0 {
			_, _ = query.WriteString(" UNION ")
		}
		_, _ = query.WriteString(`(SELECT id, last_enrolled_at, '` + string(hostMatchedByAndroidUUID) + `' AS matched_by, 3 priority, ` + hostEnrollmentFactsColumns + ` FROM hosts h WHERE uuid = ? AND (platform = 'android') ORDER BY id LIMIT 1)`)
		args = append(args, uuid)
	}

	if err := sqlx.SelectContext(ctx, q, &rows, query.String(), args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "match host during enrollment")
	}
	slices.SortStableFunc(rows, func(a, b hostMatch) int {
		return cmp.Compare(a.Priority, b.Priority)
	})
	candidates := make([]*enrolledHostInfo, 0, len(rows))
	for _, row := range rows {
		autopilot := row.MatchedBy == hostMatchedByAutopilotDeviceID || row.MatchedBy == hostMatchedByAutopilotSerial
		candidates = append(candidates, &enrolledHostInfo{
			ID:                  row.ID,
			LastEnrolledAt:      row.LastEnrolledAt,
			PendingAutopilot:    autopilot,
			MatchedBy:           row.MatchedBy,
			hostEnrollmentFacts: row.hostEnrollmentFacts,
		})
	}
	return candidates, nil
}

func (ds *Datastore) OtherMDMHostIDWithUUID(ctx context.Context, uuid string, excludeHostID uint) (uint, error) {
	return otherMDMHostIDWithUUID(ctx, ds.reader(ctx), uuid, excludeHostID)
}

func otherMDMHostIDWithUUID(ctx context.Context, q sqlx.QueryerContext, uuid string, excludeHostID uint) (uint, error) {
	if uuid == "" {
		return 0, nil
	}
	var hostID uint
	// A disabled Apple enrollment counts because the device enables it again when it re-enrolls. Any host sharing a UUID with a
	// Windows enrollment counts, not only its owner, so no host can enroll toward a UUID whose owner went missing.
	err := sqlx.GetContext(ctx, q, &hostID, `
		SELECT h.id FROM hosts h
		WHERE h.uuid = ? AND h.uuid <> '' AND h.id != ? AND (
			EXISTS (SELECT 1 FROM nano_enrollments ne WHERE ne.id = h.uuid) OR
			EXISTS (SELECT 1 FROM mdm_windows_enrollments mwe WHERE mwe.host_uuid = h.uuid)
		)
		ORDER BY `+hostIsWindowsMDMOwner+` DESC, h.id DESC LIMIT 1`, uuid, excludeHostID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, nil
	case err != nil:
		return 0, ctxerr.Wrap(ctx, err, "find mdm host with uuid")
	}
	return hostID, nil
}

func rejectUUIDOfAnotherMDMHost(ctx context.Context, tx sqlx.QueryerContext, uuid string, hostID uint) error {
	mdmHostID, err := otherMDMHostIDWithUUID(ctx, tx, uuid, hostID)
	if err != nil {
		return err
	}
	if mdmHostID != 0 {
		return ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedUUIDOfAnotherMDMHost, HostID: &mdmHostID},
			"enrolling uuid belongs to another mdm host")
	}
	return nil
}

func (ds *Datastore) EnrollOrbit(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host, error) {
	enrollConfig := &fleet.DatastoreEnrollOrbitConfig{}
	for _, opt := range opts {
		opt(enrollConfig)
	}

	isAppleMDMEnabled := enrollConfig.IsMDMEnabled
	hostInfo := enrollConfig.HostInfo
	orbitNodeKey := enrollConfig.OrbitNodeKey
	teamID := enrollConfig.TeamID

	if orbitNodeKey == "" {
		return nil, ctxerr.New(ctx, "orbit node key is empty")
	}
	if hostInfo.HardwareUUID == "" {
		return nil, ctxerr.New(ctx, "hardware uuid is empty")
	}
	// NOTE: allow an empty serial, currently it is empty for Windows.

	host := fleet.Host{
		ComputerName:   hostInfo.ComputerName,
		Hostname:       hostInfo.Hostname,
		HardwareModel:  hostInfo.HardwareModel,
		HardwareSerial: hostInfo.HardwareSerial,
		Platform:       hostInfo.Platform,
		PlatformLike:   hostInfo.PlatformLike,
	}
	// Logged only after commit because a rejected enrollment rolls back and overwrites nothing.
	var overwrittenHostID uint
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		overwrittenHostID = 0
		// The serial is passed through for Windows so a pending Autopilot host can be reused.
		serialToMatch := hostInfo.HardwareSerial

		// If the osquery identifier that osqueryd will use was not sent by Orbit, then use the hardware UUID as identifier
		// (using the hardware UUID is Orbit's default behavior).
		osqueryIdentifier := hostInfo.OsqueryIdentifier
		if osqueryIdentifier == "" {
			osqueryIdentifier = hostInfo.HardwareUUID
		}

		var (
			enrolledHostInfo *enrolledHostInfo
			androidSecret    bool
			err              error
		)
		if enrollConfig.OneTimeEnrollSecretID != nil {
			enrolledHostInfo, androidSecret, err = ds.androidOneTimeSecretHost(ctx, tx, *enrollConfig.OneTimeEnrollSecretID, osqueryIdentifier)
			if err != nil {
				return err
			}
		}
		if enrolledHostInfo == nil {
			enrolledHostInfo, err = matchHostDuringEnrollment(ctx, tx, orbitEnroll, isAppleMDMEnabled, hostInfo.OsqueryIdentifier,
				hostInfo.HardwareUUID, serialToMatch, hostInfo.AutopilotDeviceID, hostInfo.Platform)
		}
		switch {
		case err == nil:
			if enrolledHostInfo.OrbitEnrolled {
				// This means a orbit host already enrolled at this hosts entry.
				// This can happen if two devices have duplicate hardware identifiers or
				// if orbit's node key file was deleted from the device (e.g. uninstall+install).
				overwrittenHostID = enrolledHostInfo.ID
			}
			// We do not support duplicate host identifiers when using TPM-backed host identity certificates.
			if identityCertOfAnotherHost(enrollConfig.IdentityCert, enrolledHostInfo.ID) {
				return ctxerr.New(ctx, "orbit host identity cert host id does not match enrolled host id. "+
					fmt.Sprintf("This is likely due to a duplicate UUID/identity identifier used by multiple hosts: %s", hostInfo.OsqueryIdentifier))
			}
			if err := rejectAgentEnrollmentOverHostDB(ctx, tx, orbitAgentEnrollment(enrollConfig, androidSecret), enrolledHostInfo); err != nil {
				return err
			}

			refetchRequested := fleet.PlatformSupportsOsquery(enrolledHostInfo.Platform)

			// A Windows one-time secret carries a fleet only when it brings back a deleted host. A pending Autopilot host it claims
			// was re-created in the default fleet, so it moves to the secret's.
			if enrollConfig.OneTimeEnrollSecretID != nil && teamID != nil && enrolledHostInfo.PendingAutopilot {
				affected, err := cancelStoreAppInstallsOnTeamChangeDB(ctx, tx, []uint{enrolledHostInfo.ID}, teamID)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "orbit enroll error canceling Microsoft Store app installs of the previous fleet")
				}
				if len(affected) > 0 {
					if _, err := ds.activateNextUpcomingActivity(ctx, tx, enrolledHostInfo.ID, ""); err != nil {
						return ctxerr.Wrap(ctx, err, "orbit enroll error activating next activity")
					}
				}
				if _, err := tx.ExecContext(ctx, `UPDATE hosts SET team_id = ? WHERE id = ?`, teamID, enrolledHostInfo.ID); err != nil {
					return ctxerr.Wrap(ctx, err, "orbit enroll error moving pending autopilot host to the secret's fleet")
				}
			}

			// Until osquery enrolls, node_key is a copy of the orbit node key (see the insert below), so it follows a new one.
			// It's assigned first, so it's compared with the old orbit node key.
			sqlUpdate := `
      UPDATE
        hosts
      SET
        node_key = IF(node_key = orbit_node_key, ?, node_key),
        orbit_node_key = ?,
        uuid = COALESCE(NULLIF(uuid, ''), ?),
        osquery_host_id = COALESCE(NULLIF(osquery_host_id, ''), ?),
        hardware_serial = COALESCE(NULLIF(hardware_serial, ''), ?),
        computer_name = COALESCE(NULLIF(computer_name, ''), ?),
        hardware_model = COALESCE(NULLIF(hardware_model, ''), ?),
        refetch_requested = ?
      WHERE id = ?`
			args := []any{
				orbitNodeKey,
				orbitNodeKey,
				hostInfo.HardwareUUID,
				osqueryIdentifier,
				hostInfo.HardwareSerial,
				hostInfo.ComputerName,
				hostInfo.HardwareModel,
				refetchRequested,
			}

			// WHERE attributes
			args = append(args, enrolledHostInfo.ID)
			if _, err := tx.ExecContext(ctx, sqlUpdate, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "orbit enroll error updating host details")
			}
			host.ID = enrolledHostInfo.ID

			if enrolledHostInfo.Platform == "windows" && enrollConfig.OneTimeEnrollSecretID == nil {
				if err := forgetOsqueryAfterWindowsWipeDB(ctx, tx, enrolledHostInfo.ID); err != nil {
					return err
				}
			}

			// clear any host_mdm_actions following re-enrollment here. A held host's own fleetd install enrolling again
			// keeps a pending lock, and a reset or wipe the device hasn't answered: its answer lets the next install in.
			clearActions := `DELETE FROM host_mdm_actions WHERE host_id = ?`
			if installKey := windowsZeroTouchInstallKeyOf(hostInfo); installKey != "" {
				_, sameInstall, err := windowsZeroTouchHeldInstallDB(ctx, tx, enrolledHostInfo.ID, installKey)
				if err != nil {
					return err
				}
				if sameInstall {
					clearActions = clearAcknowledgedWindowsWipeStmt
				}
			}
			if _, err := tx.ExecContext(ctx, clearActions, enrolledHostInfo.ID); err != nil {
				return ctxerr.Wrap(ctx, err, "orbit enroll error clearing host_mdm_actions")
			}

			// Clear host_mdm table row for this host if switching from Windows to non-Windows(e.g. Ubuntu) platform
			// so that hosts that get re-imaged with other OS don't show erroneous MDM status
			if enrolledHostInfo.Platform == "windows" && hostInfo.Platform != "" && hostInfo.Platform != "windows" {
				if _, err := tx.ExecContext(ctx, `DELETE FROM host_mdm WHERE host_id = ?`, enrolledHostInfo.ID); err != nil {
					return ctxerr.Wrap(ctx, err, "orbit enroll error clearing host_mdm entry on platform change re-enrollment")
				}
				// The sign-in screen that would end the hold is gone with Windows.
				if _, err := tx.ExecContext(ctx, `DELETE FROM windows_zero_touch_hosts WHERE host_id = ?`, enrolledHostInfo.ID); err != nil {
					return ctxerr.Wrap(ctx, err, "orbit enroll error clearing windows zero-touch hold on platform change re-enrollment")
				}
			}

		case errors.Is(err, sql.ErrNoRows):
			// We do not support duplicate host identifiers when using TPM-backed host identity certificates.
			if enrollConfig.IdentityCert != nil && enrollConfig.IdentityCert.HostID != nil {
				return ctxerr.New(ctx, fmt.Sprintf("orbit host identity cert with identifier %s already belongs to another host with host id: %d",
					hostInfo.OsqueryIdentifier, *enrollConfig.IdentityCert.HostID))
			}
			if err := rejectAgentEnrollmentAsNewHostDB(ctx, tx, orbitAgentEnrollment(enrollConfig, androidSecret)); err != nil {
				return err
			}

			// Use the canonical "never" sentinel (2000-01-01 UTC) so CleanupExpiredHostsBatch does not immediately delete it.
			zeroTime := common_mysql.GetDefaultNonZeroTime()
			// Create new host record. We always create newly enrolled hosts with refetch_requested = true
			// so that the frontend automatically starts background checks to update the page whenever
			// the refetch is completed.
			// We are also initially setting node_key to be the same as orbit_node_key because node_key has a unique
			// constraint
			sqlInsert := `
				INSERT INTO hosts (
					last_enrolled_at,
					detail_updated_at,
					label_updated_at,
					policy_updated_at,
					osquery_host_id,
					uuid,
					node_key,
					team_id,
					refetch_requested,
					orbit_node_key,
					hardware_serial,
					hostname,
					computer_name,
					hardware_model,
					platform,
					platform_like
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?)
			`
			result, err := tx.ExecContext(
				ctx, sqlInsert,
				zeroTime,
				zeroTime,
				zeroTime,
				zeroTime,
				osqueryIdentifier,
				hostInfo.HardwareUUID,
				orbitNodeKey,
				teamID,
				orbitNodeKey,
				hostInfo.HardwareSerial,
				hostInfo.Hostname,
				hostInfo.ComputerName,
				hostInfo.HardwareModel,
				hostInfo.Platform,
				hostInfo.PlatformLike,
			)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "orbit enroll error inserting host details")
			}
			hostID, _ := result.LastInsertId()
			const sqlHostDisplayName = `
				INSERT INTO host_display_names (host_id, display_name) VALUES (?, ?)
			`
			_, err = tx.ExecContext(ctx, sqlHostDisplayName, hostID, host.DisplayName())
			if err != nil {
				return ctxerr.Wrap(ctx, err, "insert host_display_names")
			}
			host.ID = uint(hostID)
			if enrollConfig.Created != nil {
				*enrollConfig.Created = true
			}

		default:
			return ctxerr.Wrap(ctx, err, "orbit enroll error selecting host details")
		}

		// enrolledHostInfo is nil when the enrollment inserted a new row, and it holds the row's state from before the update.
		agentEnrolled := enrolledHostInfo != nil && enrolledHostInfo.AgentEnrolled()
		if enrollConfig.AgentEnrolledBefore != nil {
			*enrollConfig.AgentEnrolledBefore = agentEnrolled
		}
		if enrollConfig.OneTimeEnrollSecretID != nil {
			if err := consumeHostOneTimeEnrollSecret(ctx, tx, *enrollConfig.OneTimeEnrollSecretID, fleet.EnrollmentPlaneOrbit, host.ID,
				agentEnrolled); err != nil {
				return err
			}
		}

		askedForHold := enrollConfig.WindowsZeroTouchHold != fleet.WindowsZeroTouchEnrollHoldNone
		if askedForHold {
			if err := holdWindowsZeroTouchHostDB(ctx, tx, host.ID, enrollConfig.WindowsZeroTouchHold); err != nil {
				return err
			}
		}
		if askedForHold || enrolledHostInfo != nil {
			installKey := windowsZeroTouchInstallKeyOf(hostInfo)
			if err := saveWindowsZeroTouchInstallKeyDB(ctx, tx, host.ID, installKey, askedForHold); err != nil {
				return err
			}
		}

		// Update the host id for the identity certificate
		if enrollConfig.IdentityCert != nil {
			err = updateHostIdentityCertHostIDBySerial(ctx, tx, host.ID, enrollConfig.IdentityCert.SerialNumber)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "update host identity cert host id")
			}
		}

		// Read back the persisted uuid so the returned struct matches the
		// hosts row. Callers (e.g. orbit Windows MDM linking, host_emails
		// reconciliation in server/service/orbit.go) rely on host.UUID after
		// this returns; the value can diverge from hostInfo.HardwareUUID in
		// the UPDATE branch because matchHostDuringEnrollment can match by
		// osquery_host_id or hardware_serial and the UPDATE preserves the
		// existing uuid via COALESCE(NULLIF(uuid, ''), ?).
		if err := sqlx.GetContext(ctx, tx, &host.UUID, `SELECT uuid FROM hosts WHERE id = ?`, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "load persisted host uuid after orbit enroll")
		}
		if hostInfo.Platform == "windows" && host.UUID != "" {
			if err := forgetDeletedWindowsZeroTouchHostDB(ctx, tx, host.UUID); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	if overwrittenHostID != 0 {
		ds.logger.WarnContext(
			ctx, "orbit host with duplicate identifier has enrolled in Fleet and will overwrite existing host data",
			"identifier", hostInfo.HardwareUUID,
			"host_id", overwrittenHostID,
		)
	}

	return &host, nil
}

// HostPreviouslyOrbitEnrolled reports whether a host matching the given orbit enrollment identifiers already exists in Fleet and
// was previously orbit-enrolled (i.e. it has an orbit node key). It mirrors the host matching done by EnrollOrbit so that "a host
// already exists here" means the same row EnrollOrbit would take over.
func (ds *Datastore) HostPreviouslyOrbitEnrolled(ctx context.Context, hostInfo fleet.OrbitHostInfo, isMDMEnabled bool) (bool, error) {
	if hostInfo.HardwareUUID == "" {
		return false, ctxerr.New(ctx, "hardware uuid is empty")
	}

	serialToMatch := hostInfo.HardwareSerial

	matched, err := matchHostDuringEnrollment(ctx, ds.reader(ctx), orbitEnroll, isMDMEnabled, hostInfo.OsqueryIdentifier,
		hostInfo.HardwareUUID, serialToMatch, hostInfo.AutopilotDeviceID, hostInfo.Platform)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// No host matches these identifiers: this is a new device (or one moving to a different Fleet server), not a re-enroll.
		return false, nil
	case err != nil:
		return false, ctxerr.Wrap(ctx, err, "match host for orbit re-enrollment check")
	default:
		// Require a previously-set orbit node key so a never-orbit-enrolled row (e.g. a DEP-pre-created host) does not exempt
		// enrollment from end user authentication.
		return matched.OrbitEnrolled, nil
	}
}

func (ds *Datastore) HostAgentEnrolled(ctx context.Context, hostID uint) (bool, error) {
	var enrolled bool
	err := sqlx.GetContext(ctx, ds.reader(ctx), &enrolled,
		`SELECT orbit_node_key IS NOT NULL OR node_key IS NOT NULL FROM hosts WHERE id = ?`, hostID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, ctxerr.Wrap(ctx, notFound("Host").WithID(hostID))
	case err != nil:
		return false, ctxerr.Wrap(ctx, err, "check host agent enrollment")
	}
	return enrolled, nil
}

// EnrollOsquery enrolls the osquery agent to Fleet.
func (ds *Datastore) EnrollOsquery(ctx context.Context, opts ...fleet.DatastoreEnrollOsqueryOption) (*fleet.Host, error) {
	enrollConfig := &fleet.DatastoreEnrollOsqueryConfig{}
	for _, opt := range opts {
		opt(enrollConfig)
	}

	isAppleMDMEnabled := enrollConfig.IsMDMEnabled
	osqueryHostID := enrollConfig.OsqueryHostID
	hardwareUUID := enrollConfig.HardwareUUID
	hardwareSerial := enrollConfig.HardwareSerial
	nodeKey := enrollConfig.NodeKey
	teamID := enrollConfig.TeamID
	cooldown := enrollConfig.Cooldown

	if osqueryHostID == "" {
		return nil, ctxerr.New(ctx, "missing osquery host identifier")
	}

	var host fleet.Host
	// Logged only after commit because a rejected enrollment rolls back and overwrites nothing.
	var overwrittenHostID uint
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		overwrittenHostID = 0
		zeroTime := common_mysql.GetDefaultNonZeroTime()

		var hostID uint
		var androidSecret bool
		if enrollConfig.OneTimeEnrollSecretID != nil {
			var err error
			if androidSecret, err = isAndroidOneTimeEnrollSecret(ctx, tx, *enrollConfig.OneTimeEnrollSecretID); err != nil {
				return err
			}
		}
		enrollment := agentEnrollment{
			Plane:                                fleet.EnrollmentPlaneOsquery,
			HardwareUUID:                         hardwareUUID,
			HardwareSerial:                       hardwareSerial,
			OsqueryIdentifier:                    osqueryHostID,
			OneTimeEnrollSecretID:                enrollConfig.OneTimeEnrollSecretID,
			AndroidSecret:                        androidSecret,
			IdentityCert:                         enrollConfig.IdentityCert,
			RejectSharedSecretForAppleMDMHosts:   enrollConfig.RejectSharedSecretForAppleMDMHosts,
			RejectSharedSecretForWindowsMDMHosts: enrollConfig.RejectSharedSecretForWindowsMDMHosts,
			RejectSharedSecretForAndroidMDMHosts: enrollConfig.RejectSharedSecretForAndroidMDMHosts,
		}
		enrolledHostInfo, err := matchHostDuringEnrollment(ctx, tx, osqueryEnroll, isAppleMDMEnabled, osqueryHostID, hardwareUUID, hardwareSerial, "", "")
		switch {
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return ctxerr.Wrap(ctx, err, "check existing")
		case errors.Is(err, sql.ErrNoRows):
			if enrollConfig.RequireOrbitEnrolledHost {
				return ctxerr.Wrap(ctx, fleet.ErrOsqueryEnrollRequiresOrbitEnrolledHost, "no matching host")
			}
			deletedInSetup, err := windowsZeroTouchDeletedHostDB(ctx, tx, hardwareUUID)
			if err != nil {
				return err
			}
			if deletedInSetup {
				return ctxerr.Wrap(ctx, fleet.ErrOsqueryEnrollWaitsForWindowsZeroTouchHost, "no matching host")
			}
			// We do not support duplicate host identifiers when using TPM-backed host identity certificates.
			if enrollConfig.IdentityCert != nil && enrollConfig.IdentityCert.HostID != nil {
				return ctxerr.New(ctx, fmt.Sprintf("host identity cert with identifier %s already belongs to another host with host id: %d",
					osqueryHostID, *enrollConfig.IdentityCert.HostID))
			}
			if err := rejectAgentEnrollmentAsNewHostDB(ctx, tx, enrollment); err != nil {
				return err
			}

			// Create new host record. We always create newly enrolled hosts with refetch_requested = true
			// so that the frontend automatically starts background checks to update the page whenever
			// the refetch is completed.
			const sqlInsert = `
				INSERT INTO hosts (
					detail_updated_at,
					label_updated_at,
					policy_updated_at,
					osquery_host_id,
					node_key,
					team_id,
					refetch_requested,
					uuid,
					hardware_serial
				) VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)
			`
			result, err := tx.ExecContext(ctx, sqlInsert, zeroTime, zeroTime, zeroTime, osqueryHostID, nodeKey, teamID, hardwareUUID, hardwareSerial)
			if err != nil {
				ds.logger.InfoContext(ctx, "host insert error", "err", err)
				return ctxerr.Wrap(ctx, err, "insert host")
			}
			lastInsertID, _ := result.LastInsertId()
			const sqlHostDisplayName = `
				INSERT INTO host_display_names (host_id, display_name) VALUES (?, '')
			`
			_, err = tx.ExecContext(ctx, sqlHostDisplayName, lastInsertID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "insert host_display_names")
			}
			hostID = uint(lastInsertID)
			if enrollConfig.Created != nil {
				*enrollConfig.Created = true
			}
		default:
			hostID = enrolledHostInfo.ID

			if enrollConfig.RequireOrbitEnrolledHost && !enrolledHostInfo.OrbitEnrolled {
				return ctxerr.Wrap(ctx, fleet.ErrOsqueryEnrollRequiresOrbitEnrolledHost, "matched host not enrolled by orbit")
			}

			// Prevent hosts from enrolling too often with the same identifier.
			// Prior to adding this we saw many hosts (probably VMs) with the
			// same identifier competing for enrollment and causing perf issues.
			if cooldown > 0 && time.Since(enrolledHostInfo.LastEnrolledAt) < cooldown {
				return backoff.Permanent(ctxerr.Errorf(ctx, "host identified by %s enrolling too often", osqueryHostID))
			}

			if enrolledHostInfo.OsqueryEnrolled {
				// This means a osquery host already enrolled at this hosts entry.
				// This can happen if two devices have duplicate hardware identifiers or
				// if osquery.db was deleted from the device (e.g. uninstall+install).
				overwrittenHostID = enrolledHostInfo.ID
			}

			// We do not support duplicate host identifiers when using TPM-backed host identity certificates.
			if enrollConfig.IdentityCert != nil && enrollConfig.IdentityCert.HostID != nil &&
				*enrollConfig.IdentityCert.HostID != hostID {
				return ctxerr.New(ctx, "host identity cert host id does not match enrolled host id. "+
					fmt.Sprintf("This is likely due to a duplicate UUID/identity identifier used by multiple hosts: %s", osqueryHostID))
			}
			if err := rejectAgentEnrollmentOverHostDB(ctx, tx, enrollment, enrolledHostInfo); err != nil {
				return err
			}

			if err := deleteAllPolicyMemberships(ctx, tx, enrolledHostInfo.ID); err != nil {
				return ctxerr.Wrap(ctx, err, "cleanup policy membership on re-enroll")
			}

			// clear any host_mdm_actions following re-enrollment here. A held zero-touch host keeps a pending lock, and a
			// reset or wipe the device hasn't answered: its orbit enrollment already cleared older actions.
			clearActions := `DELETE FROM host_mdm_actions WHERE host_id = ?`
			if enrolledHostInfo.Platform == "windows" {
				held, _, err := windowsZeroTouchHeldInstallDB(ctx, tx, enrolledHostInfo.ID, "")
				if err != nil {
					return err
				}
				if held {
					clearActions = clearAcknowledgedWindowsWipeStmt
				}
			}
			if _, err := tx.ExecContext(ctx, clearActions, enrolledHostInfo.ID); err != nil {
				return ctxerr.Wrap(ctx, err, "error clearing host_mdm_actions")
			}

			refetchRequested := fleet.PlatformSupportsOsquery(enrolledHostInfo.Platform)

			// Update existing host record
			sqlUpdate := `
				UPDATE hosts
				SET node_key = ?,
				last_enrolled_at = NOW(),
				osquery_host_id = ?,
				uuid = COALESCE(NULLIF(uuid, ''), ?),
				hardware_serial = COALESCE(NULLIF(hardware_serial, ''), ?),
				refetch_requested = ?
				WHERE id = ?
			`
			args := []any{
				nodeKey,
				osqueryHostID,
				hardwareUUID,
				hardwareSerial,
				refetchRequested,
			}

			// WHERE attributes
			args = append(args, enrolledHostInfo.ID)
			_, err := tx.ExecContext(ctx, sqlUpdate, args...)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "update host")
			}
		}

		if enrollConfig.OneTimeEnrollSecretID != nil {
			// enrolledHostInfo is nil when the enrollment inserted a new row, and it holds the row's state from before the update.
			agentEnrolled := enrolledHostInfo != nil && enrolledHostInfo.AgentEnrolled()
			if err := consumeHostOneTimeEnrollSecret(ctx, tx, *enrollConfig.OneTimeEnrollSecretID, fleet.EnrollmentPlaneOsquery, hostID,
				agentEnrolled); err != nil {
				return err
			}
		}

		_, err = tx.ExecContext(ctx, `
			INSERT INTO host_seen_times (host_id, seen_time) VALUES (?, ?)
			ON DUPLICATE KEY UPDATE seen_time = VALUES(seen_time)`,
			hostID, time.Now().UTC())
		if err != nil {
			return ctxerr.Wrap(ctx, err, "new host seen time")
		}

		// Several orbit config flags are only sent once osquery has enrolled,
		// and orbit usually fetches its config before that.
		ds.notifyOrbitConfig(ctx, tx, fleet.AgentWSReasonEnroll, hostID)

		// Update the host id for the identity certificate
		if enrollConfig.IdentityCert != nil {
			err = updateHostIdentityCertHostIDBySerial(ctx, tx, hostID, enrollConfig.IdentityCert.SerialNumber)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "update host identity cert host id")
			}
		}

		sqlSelect := `
      SELECT
        h.id,
        h.osquery_host_id,
        h.created_at,
        h.updated_at,
        h.detail_updated_at,
        h.node_key,
        h.hostname,
        h.uuid,
        h.platform,
        h.osquery_version,
        h.os_version,
        h.build,
        h.platform_like,
        h.code_name,
        h.uptime,
        h.memory,
        h.cpu_type,
        h.cpu_subtype,
        h.cpu_brand,
        h.cpu_physical_cores,
        h.cpu_logical_cores,
        h.hardware_vendor,
        h.hardware_model,
        h.hardware_version,
        h.hardware_serial,
        h.computer_name,
        h.primary_ip_id,
        h.distributed_interval,
        h.logger_tls_period,
        h.config_tls_refresh,
        h.primary_ip,
        h.primary_mac,
        h.label_updated_at,
        h.last_enrolled_at,
        h.refetch_requested,
        h.refetch_critical_queries_until,
        h.team_id,
        h.policy_updated_at,
        h.public_ip,
        h.orbit_node_key,
        COALESCE(hd.gigs_disk_space_available, 0) as gigs_disk_space_available,
        COALESCE(hd.gigs_total_disk_space, 0) as gigs_total_disk_space,
        COALESCE(hd.percent_disk_space_available, 0) as percent_disk_space_available,
        ` + hostHasIdentityCertSQL + ` as has_host_identity_cert
      FROM
        hosts h
      LEFT OUTER JOIN
        host_disks hd ON hd.host_id = h.id
      WHERE h.id = ?
      LIMIT 1
		`
		err = sqlx.GetContext(ctx, tx, &host, sqlSelect, hostID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "getting the host to return")
		}
		_, err = tx.ExecContext(ctx, `INSERT IGNORE INTO label_membership (host_id, label_id) VALUES (?, (SELECT id FROM labels WHERE name = 'All Hosts' AND label_type = 1))`, hostID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "insert new host into all hosts label")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if overwrittenHostID != 0 {
		ds.logger.WarnContext(
			ctx, "osquery host with duplicate identifier has enrolled in Fleet and will overwrite existing host data",
			"identifier", hardwareUUID,
			"host_id", overwrittenHostID,
		)
	}
	return &host, nil
}

// getContextTryStmt will attempt to run sqlx.GetContext on a cached statement if available, resorting to ds.reader.
// IMPORTANT: Adding prepare statements consumes MySQL server resources and is limited by the MySQL max_prepared_stmt_count
// system variable. This method may create 1 prepare statement for EACH database connection. Customers must be notified
// to update their MySQL configurations when additional prepare statements are added.
// For more detail, see: https://github.com/fleetdm/fleet/issues/15476
func (ds *Datastore) getContextTryStmt(ctx context.Context, dest interface{}, query string, args ...interface{}) error {
	// nolint the statements are closed in Datastore.Close.
	if stmt := ds.loadOrPrepareStmt(ctx, query); stmt != nil {
		err := stmt.GetContext(ctx, dest, args...)
		if err == nil || !isBadConnection(err) {
			return err
		}

		// if the statement is unknown to the MySQL server, delete it
		// from the cache and fall back to the regular statement call
		// bellow. This function will get called again eventually, and
		// we will store a new prepared statement in the cache.
		//
		// - see https://github.com/fleetdm/fleet/issues/20781 for an
		// example of when this can happen.
		//
		// - see https://github.com/go-sql-driver/mysql/issues/1555 for
		// a related open bug in the driver
		ds.deleteCachedStmt(ctx, query)
	}

	return sqlx.GetContext(ctx, ds.reader(ctx), dest, query, args...)
}

// LoadHostByNodeKey loads the whole host identified by the node key.
// If the node key is invalid it returns a NotFoundError.
func (ds *Datastore) LoadHostByNodeKey(ctx context.Context, nodeKey string) (*fleet.Host, error) {
	query := `
    SELECT
      h.id,
      h.osquery_host_id,
      h.created_at,
      h.updated_at,
      h.detail_updated_at,
      h.node_key,
      h.hostname,
      h.uuid,
      h.platform,
      h.osquery_version,
      h.os_version,
      h.build,
      h.platform_like,
      h.code_name,
      h.uptime,
      h.memory,
      h.cpu_type,
      h.cpu_subtype,
      h.cpu_brand,
      h.cpu_physical_cores,
      h.cpu_logical_cores,
      h.hardware_vendor,
      h.hardware_model,
      h.hardware_version,
      h.hardware_serial,
      h.computer_name,
      h.primary_ip_id,
      h.distributed_interval,
      h.logger_tls_period,
      h.config_tls_refresh,
      h.primary_ip,
      h.primary_mac,
      h.label_updated_at,
      h.last_enrolled_at,
      h.refetch_requested,
      h.refetch_critical_queries_until,
      h.team_id,
      h.policy_updated_at,
      h.public_ip,
      h.orbit_node_key,
      h.last_restarted_at,
      h.timezone,
      COALESCE(hd.gigs_disk_space_available, 0) as gigs_disk_space_available,
      COALESCE(hd.gigs_total_disk_space, 0) as gigs_total_disk_space,
      COALESCE(hd.percent_disk_space_available, 0) as percent_disk_space_available,
      ` + hostHasIdentityCertSQL + ` as has_host_identity_cert
    FROM
      hosts h
    LEFT OUTER JOIN
      host_disks hd ON hd.host_id = h.id
    WHERE node_key = ?`

	var host fleet.Host
	switch err := ds.getContextTryStmt(ctx, &host, query, nodeKey); {
	case err == nil:
		return &host, nil
	case errors.Is(err, sql.ErrNoRows):
		return nil, ctxerr.Wrap(ctx, notFound("Host"))
	default:
		return nil, ctxerr.Wrap(ctx, err, "find host")
	}
}

type hostWithEncryptionKeys struct {
	fleet.Host
	EncryptionKeyAvailable *bool `db:"encryption_key_available"`
}

// LoadHostByOrbitNodeKey loads the whole host identified by the node key.
// If the node key is invalid it returns a NotFoundError.
func (ds *Datastore) LoadHostByOrbitNodeKey(ctx context.Context, nodeKey string) (*fleet.Host, error) {
	query := `
    SELECT
      h.id,
      h.osquery_host_id,
      h.created_at,
      h.updated_at,
      h.detail_updated_at,
      h.node_key,
      h.hostname,
      h.uuid,
      h.platform,
      h.osquery_version,
      h.os_version,
      h.build,
      h.platform_like,
      h.code_name,
      h.uptime,
      h.memory,
      h.cpu_type,
      h.cpu_subtype,
      h.cpu_brand,
      h.cpu_physical_cores,
      h.cpu_logical_cores,
      h.hardware_vendor,
      h.hardware_model,
      h.hardware_version,
      h.hardware_serial,
      h.computer_name,
      h.primary_ip_id,
      h.distributed_interval,
      h.logger_tls_period,
      h.config_tls_refresh,
      h.primary_ip,
      h.primary_mac,
      h.label_updated_at,
      h.last_enrolled_at,
      h.refetch_requested,
      h.refetch_critical_queries_until,
      h.orbit_debug_until,
      h.team_id,
      h.policy_updated_at,
      h.public_ip,
      h.orbit_node_key,
      h.timezone,
      IF(hdep.host_id AND ISNULL(hdep.deleted_at), true, false) AS dep_assigned_to_fleet,
      hd.encrypted as disk_encryption_enabled,
      hd.bitlocker_protection_status,
      hd.bitlocker_boot_protector_set,
      COALESCE(hd.tpm_pin_set, false) as tpm_pin_set,
      COALESCE(hdek.decryptable, false) as encryption_key_available,
      t.name as team_name,
      ` + hostHasIdentityCertSQL + ` as has_host_identity_cert
    FROM
      hosts h
    LEFT OUTER JOIN
      host_dep_assignments hdep
    ON
      hdep.host_id = h.id AND hdep.deleted_at IS NULL
    LEFT OUTER JOIN
      host_disk_encryption_keys hdek
    ON
      hdek.host_id = h.id
    LEFT OUTER JOIN
      host_disks hd
    ON
      hd.host_id = h.id
    LEFT OUTER JOIN
      teams t
    ON
      h.team_id = t.id
    WHERE
      h.orbit_node_key = ?`

	var hostWithEnc hostWithEncryptionKeys
	switch err := ds.getContextTryStmt(ctx, &hostWithEnc, query, nodeKey); {
	case err == nil:
		host := hostWithEnc.Host
		if hostWithEnc.EncryptionKeyAvailable != nil {
			host.MDM = fleet.MDMHostData{
				EncryptionKeyAvailable: *hostWithEnc.EncryptionKeyAvailable,
			}
		}
		return &host, nil
	case errors.Is(err, sql.ErrNoRows):
		return nil, ctxerr.Wrap(ctx, notFound("Host"))
	default:
		return nil, ctxerr.Wrap(ctx, err, "find host")
	}
}

// LoadHostByDeviceAuthToken loads the whole host identified by the device auth token.
// If the token is invalid or expired it returns a NotFoundError.
func (ds *Datastore) LoadHostByDeviceAuthToken(ctx context.Context, authToken string, tokenTTL time.Duration) (*fleet.Host, error) {
	// Resolve the token to a host_id with a cheap, single-table indexed lookup
	// before running the expensive multi-join SELECT. This keeps invalid/expired
	// token traffic from doing the joins on every failed request.
	const hostIDLookupQuery = `SELECT host_id FROM host_device_auth WHERE (token_hash = ? OR previous_token_hash = ?) AND updated_at >= DATE_SUB(NOW(), INTERVAL ? SECOND)`

	tokenHash := fleetcrypto.HashToken(authToken)
	var hostID uint
	switch err := ds.getContextTryStmt(ctx, &hostID, hostIDLookupQuery, tokenHash, tokenHash, tokenTTL.Seconds()); {
	case err == nil:
		// continue to the host lookup below
	case errors.Is(err, sql.ErrNoRows):
		return nil, ctxerr.Wrap(ctx, notFound("Host"))
	default:
		return nil, ctxerr.Wrap(ctx, err, "find host id by device auth token")
	}

	const query = `
    SELECT
      h.id,
      h.osquery_host_id,
      h.created_at,
      h.updated_at,
      h.detail_updated_at,
      h.node_key,
      h.hostname,
      h.uuid,
      h.platform,
      h.osquery_version,
      h.os_version,
      h.build,
      h.platform_like,
      h.code_name,
      h.uptime,
      h.memory,
      h.cpu_type,
      h.cpu_subtype,
      h.cpu_brand,
      h.cpu_physical_cores,
      h.cpu_logical_cores,
      h.hardware_vendor,
      h.hardware_model,
      h.hardware_version,
      h.hardware_serial,
      h.computer_name,
      h.primary_ip_id,
      h.distributed_interval,
      h.logger_tls_period,
      h.config_tls_refresh,
      h.primary_ip,
      h.primary_mac,
      h.label_updated_at,
      h.last_enrolled_at,
      h.refetch_requested,
      h.refetch_critical_queries_until,
      h.team_id,
      h.policy_updated_at,
      h.public_ip,
      COALESCE(hd.gigs_disk_space_available, 0) as gigs_disk_space_available,
      COALESCE(hd.percent_disk_space_available, 0) as percent_disk_space_available,
      COALESCE(hd.gigs_total_disk_space, 0) as gigs_total_disk_space,
      hd.encrypted as disk_encryption_enabled,
      COALESCE(hd.tpm_pin_set, false) as tpm_pin_set,
      IF(hdep.host_id AND ISNULL(hdep.deleted_at), true, false) AS dep_assigned_to_fleet,
      ` + hostHasIdentityCertSQL + ` as has_host_identity_cert
    FROM
      hosts h
    LEFT OUTER JOIN
      host_disks hd ON hd.host_id = h.id
    LEFT OUTER JOIN
      host_dep_assignments hdep ON hdep.host_id = h.id AND hdep.deleted_at IS NULL
    WHERE
      h.id = ?`
	var host fleet.Host
	switch err := ds.getContextTryStmt(ctx, &host, query, hostID); {
	case err == nil:
		return &host, nil
	case errors.Is(err, sql.ErrNoRows):
		return nil, ctxerr.Wrap(ctx, notFound("Host"))
	default:
		return nil, ctxerr.Wrap(ctx, err, "find host")
	}
}

// deviceAuthPreviousTokenSlack covers Orbit rotations that reach the server a
// little after the one-hour device token TTL. Orbit sets the identifier file
// mtime only after the server accepts the new token, so the next rotation is
// often a second or more late. Without this slack the previous token is dropped.
const deviceAuthPreviousTokenSlack = 5 * time.Minute

// SetOrUpdateDeviceAuthToken inserts or updates the auth token for a host.
func (ds *Datastore) SetOrUpdateDeviceAuthToken(ctx context.Context, hostID uint, authToken string) error {
	// Note that by not specifying "updated_at = VALUES(updated_at)" in the UPDATE part
	// of the statement, it inherits the default behaviour which is that the updated_at
	// timestamp will NOT be changed if the new token is the same as the old token
	// (which is exactly what we want). The updated_at timestamp WILL be updated if the
	// new token is different.
	//
	// When the token changes, the current token is saved to previous_token so that
	// both the old and new tokens can be used for authentication during the transition
	// period (see #38351). If the current token is already expired (older than 1 hour
	// plus deviceAuthPreviousTokenSlack), previous_token is set to NULL to avoid reviving it.
	//
	// Tokens are compared by hash. The encrypted copy gets a new nonce on every write, so it is
	// only replaced when the token changes; otherwise updated_at would move on every check-in.
	// MySQL applies the assignments in order, so token_hash must come last.
	const stmt = `
		INSERT INTO
			host_device_auth ( host_id, token_hash, token_encrypted )
		VALUES
			(?, ?, ?)
		ON DUPLICATE KEY UPDATE
			previous_token_hash = IF(token_hash = VALUES(token_hash), previous_token_hash,
				IF(updated_at >= DATE_SUB(NOW(), INTERVAL ? SECOND), token_hash, NULL)),
			token_encrypted = IF(token_hash = VALUES(token_hash), token_encrypted, VALUES(token_encrypted)),
			token_hash = VALUES(token_hash)
`
	encrypted, err := fleetcrypto.Encrypt([]byte(authToken), ds.serverPrivateKey)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "encrypt device auth token")
	}
	keepPreviousWithin := int((time.Hour + deviceAuthPreviousTokenSlack).Seconds())
	_, err = ds.writer(ctx).ExecContext(ctx, stmt, hostID, fleetcrypto.HashToken(authToken), encrypted, keepPreviousWithin)
	if err != nil {
		if IsDuplicate(err) {
			return fleet.ConflictError{Message: "auth token conflicts with another host"}
		}
		return ctxerr.Wrap(ctx, err, "upsert host's device auth token")
	}
	return nil
}

// HostIDByDeviceAuthToken returns the host_id of the row owning the given
// token, ignoring the TTL. Used by HostDeviceURL's collision pre-check —
// the LoadHostByDeviceAuthToken path drops expired rows but the upsert in
// SetOrUpdateDeviceAuthToken still trips the UNIQUE constraint on them.
// Reads from the primary for read-after-write consistency with concurrent
// orbit token writes.
func (ds *Datastore) HostIDByDeviceAuthToken(ctx context.Context, authToken string) (uint, error) {
	const stmt = `SELECT host_id FROM host_device_auth WHERE token_hash = ?`

	var hostID uint
	switch err := sqlx.GetContext(ctx, ds.writer(ctx), &hostID, stmt, fleetcrypto.HashToken(authToken)); {
	case err == nil:
		return hostID, nil
	case errors.Is(err, sql.ErrNoRows):
		return 0, ctxerr.Wrap(ctx, notFound("Host"))
	default:
		return 0, ctxerr.Wrap(ctx, err, "look up host id by device auth token")
	}
}

// GetDeviceAuthTokenIfFresh returns the host's current device auth token
// only if its updated_at is within the given TTL. Returns a NotFoundError
// when the row is missing or the token would be rejected by
// LoadHostByDeviceAuthToken. Reads from the primary so admin-issued links
// see SetOrUpdate/orbit writes immediately (no replica-lag rotations).
func (ds *Datastore) GetDeviceAuthTokenIfFresh(ctx context.Context, hostID uint, tokenTTL time.Duration) (string, error) {
	const stmt = `SELECT token_encrypted FROM host_device_auth WHERE host_id = ? AND updated_at >= DATE_SUB(NOW(), INTERVAL ? SECOND)`

	var encrypted []byte
	switch err := sqlx.GetContext(ctx, ds.writer(ctx), &encrypted, stmt, hostID, tokenTTL.Seconds()); {
	case err == nil:
		return ds.decryptDeviceAuthToken(ctx, encrypted)
	case errors.Is(err, sql.ErrNoRows):
		return "", ctxerr.Wrap(ctx, notFound("Host"))
	default:
		return "", ctxerr.Wrap(ctx, err, "get fresh device auth token")
	}
}

// GetDeviceAuthToken returns the current auth token for a given host.
// Returns a NotFoundError if the host has no device auth token.
func (ds *Datastore) GetDeviceAuthToken(ctx context.Context, hostID uint) (string, error) {
	const stmt = `SELECT token_encrypted FROM host_device_auth WHERE host_id = ?`

	var encrypted []byte
	switch err := sqlx.GetContext(ctx, ds.reader(ctx), &encrypted, stmt, hostID); {
	case err == nil:
		return ds.decryptDeviceAuthToken(ctx, encrypted)
	case errors.Is(err, sql.ErrNoRows):
		return "", ctxerr.Wrap(ctx, notFound("token").WithID(hostID))
	default:
		return "", ctxerr.Wrap(ctx, err, "getting device auth token")
	}
}

// decryptDeviceAuthToken returns the cleartext of a stored device auth token. A copy that won't
// decrypt means the server private key changed or the row is corrupt; it is an error, not a missing
// token, so callers don't silently mint a replacement.
func (ds *Datastore) decryptDeviceAuthToken(ctx context.Context, encrypted []byte) (string, error) {
	token, err := fleetcrypto.Decrypt(encrypted, ds.serverPrivateKey)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "decrypt device auth token")
	}
	return string(token), nil
}

func (ds *Datastore) MarkHostsSeen(ctx context.Context, hostIDs []uint, t time.Time) error {
	if len(hostIDs) == 0 {
		return nil
	}

	// Sort by host id to prevent deadlocks:
	// https://percona.community/blog/2018/09/24/minimize-mysql-deadlocks-3-steps/
	// https://dev.mysql.com/doc/refman/5.7/en/innodb-deadlocks-handling.html
	sort.Slice(hostIDs, func(i, j int) bool { return hostIDs[i] < hostIDs[j] })

	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var insertArgs []interface{}
		for _, hostID := range hostIDs {
			insertArgs = append(insertArgs, hostID, t)
		}
		insertValues := strings.TrimSuffix(strings.Repeat("(?, ?),", len(hostIDs)), ",")
		query := fmt.Sprintf(
			`
			INSERT INTO host_seen_times (host_id, seen_time) VALUES %s
			ON DUPLICATE KEY UPDATE seen_time = VALUES(seen_time)`,
			insertValues,
		)
		if _, err := tx.ExecContext(ctx, query, insertArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "exec update")
		}
		return nil
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "MarkHostsSeen transaction")
	}

	return nil
}

// SearchHosts returns hosts matching the query string. excludeMobile is set by
// the live-report target picker (mobile hosts don't run osquery); the
// manual-label host picker needs all platforms. The filter is applied in SQL
// so mobile hosts can't crowd desktop hosts out of the LIMIT.
// Deliberately does not populate LastMDMCheckedInAt: no caller reads it
// here, and skipping the mobile MDM join keeps this query lean.
func (ds *Datastore) SearchHosts(ctx context.Context, filter fleet.TeamFilter, matchQuery string, excludeMobile bool, omit ...uint) ([]*fleet.Host, error) {
	platformFilter := "TRUE"
	if excludeMobile {
		platformFilter = "h.platform NOT IN " + mobilePlatformsSQLList
	}

	query := `SELECT
    h.id,
    h.osquery_host_id,
    h.created_at,
    h.updated_at,
    h.detail_updated_at,
    h.node_key,
    h.hostname,
    h.uuid,
    h.platform,
    h.osquery_version,
    h.os_version,
    h.build,
    h.platform_like,
    h.code_name,
    h.uptime,
    h.memory,
    h.cpu_type,
    h.cpu_subtype,
    h.cpu_brand,
    h.cpu_physical_cores,
    h.cpu_logical_cores,
    h.hardware_vendor,
    h.hardware_model,
    h.hardware_version,
    h.hardware_serial,
    h.computer_name,
    h.primary_ip_id,
    h.distributed_interval,
    h.logger_tls_period,
    h.config_tls_refresh,
    h.primary_ip,
    h.primary_mac,
    h.label_updated_at,
    h.last_enrolled_at,
    h.refetch_requested,
    h.refetch_critical_queries_until,
    h.team_id,
    h.policy_updated_at,
    h.public_ip,
    h.orbit_node_key,
    COALESCE(hd.gigs_disk_space_available, 0) as gigs_disk_space_available,
    COALESCE(hd.percent_disk_space_available, 0) as percent_disk_space_available,
    COALESCE(hd.gigs_total_disk_space, 0) as gigs_total_disk_space,
    hd.gigs_all_disk_space as gigs_all_disk_space,
    COALESCE(hst.seen_time, h.created_at) AS seen_time,
	COALESCE(hu.software_updated_at, h.created_at) AS software_updated_at,` + hostOSSelect + `
	` + hostMDMSelect + `
  FROM hosts h
  LEFT JOIN host_seen_times hst ON (h.id = hst.host_id)
  LEFT JOIN host_updates hu ON (h.id = hu.host_id)
  LEFT JOIN host_disks hd ON hd.host_id = h.id` + hostOSJoin + `
  ` + hostMDMJoin + `
  WHERE ` + platformFilter + ` AND `

	matchingHostIDs := make([]int, 0)
	if len(matchQuery) > 0 {
		// First we'll find the hosts that match the search criteria, to keep thing simple, then we'll query again
		// to get all the additional data for hosts that match the search criteria by host_id.
		// Apply the team filter so that LIMIT 10 below only counts hosts the caller can access —
		// without it, 10 high-ID hosts on inaccessible teams could crowd out all accessible results.
		matchingHosts := "SELECT h.id FROM hosts h WHERE " + platformFilter + " AND " + ds.whereFilterHostsByTeams(filter, "h")
		// TODO: should search columns include display_name (requires join to host_display_names)?
		searchHostsQuery, args := hostSearchLike(matchingHosts, nil, matchQuery, hostSearchColumns...)
		if len(matchQuery) > 2 && hasNonASCIIRegex(matchQuery) {
			// ORed into hostSearchLike's condition rather than a UNION, which would bind the omitted ids twice.
			wildCard, wildCardArgs := hostSearchLikeAny("", args, matchQuery, wildCardableHostSearchColumns...)
			searchHostsQuery = strings.TrimSuffix(searchHostsQuery, ")") + " OR " + strings.TrimPrefix(wildCard, " AND ") + ")"
			args = wildCardArgs
		}
		// Omitted hosts, usually the ones the caller already selected, must not use up the 10 results either.
		// Bound once: MySQL takes at most 65,535 placeholders.
		if len(omit) > 0 {
			searchHostsQuery += " AND h.id NOT IN (?)"
			args = append(args, omit)
		}
		searchHostsQuery += " ORDER BY id DESC LIMIT 10"
		searchHostsQuery, args, err := sqlx.In(searchHostsQuery, args...)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "building host search query")
		}
		searchHostsQuery = ds.reader(ctx).Rebind(searchHostsQuery)
		err = sqlx.SelectContext(ctx, ds.reader(ctx), &matchingHostIDs, searchHostsQuery, args...)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "searching hosts")
		}
	}

	// we attempted to search for something that yielded no results, this should return empty set, no point in continuing
	if len(matchingHostIDs) == 0 && len(matchQuery) > 0 {
		return []*fleet.Host{}, nil
	}
	var args []interface{}
	if len(matchingHostIDs) > 0 {
		args = append(args, matchingHostIDs)
		query += " h.id IN (?) AND "
	}
	// A search already left the omitted hosts out of matchingHostIDs.
	if len(omit) > 0 && len(matchQuery) == 0 {
		args = append(args, omit)
		query += " h.id NOT IN (?) AND "
	}
	query += ds.whereFilterHostsByTeams(filter, "h")
	query += ` ORDER BY h.id DESC LIMIT 10`

	var err error
	if len(args) > 0 {
		query, args, err = sqlx.In(query, args...)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "searching default hosts")
		}
	}

	query = ds.reader(ctx).Rebind(query)
	var hosts []*fleet.Host
	if err = sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "searching hosts")
	}
	for _, host := range hosts {
		setHostAPIOS(host)
	}

	return hosts, nil
}

func (ds *Datastore) HostIDsByIdentifier(ctx context.Context, filter fleet.TeamFilter, hostIdentifiers []string) ([]uint, error) {
	return ds.hostIDsByIdentifier(ctx, filter, hostIdentifiers, "hostname", "uuid", "hardware_serial")
}

func (ds *Datastore) HostIDsByLabelIdentifier(ctx context.Context, filter fleet.TeamFilter, hostIdentifiers []string) ([]uint, error) {
	return ds.hostIDsByIdentifier(ctx, filter, hostIdentifiers, "uuid", "hardware_serial")
}

func (ds *Datastore) hostIDsByIdentifier(ctx context.Context, filter fleet.TeamFilter, hostIdentifiers []string, identColumns ...string) ([]uint, error) {
	// A blank identifier would match every host with an empty hostname, UUID or serial (whitespace-only
	// ones too, since these columns use PAD SPACE collations).
	hostIdentifiers = slices.DeleteFunc(slices.Clone(hostIdentifiers), func(ident string) bool {
		return strings.TrimSpace(ident) == ""
	})
	if len(hostIdentifiers) == 0 {
		return []uint{}, nil
	}

	conditions := make([]string, 0, len(identColumns))
	identArgs := make([]any, 0, len(identColumns))
	for _, col := range identColumns {
		conditions = append(conditions, col+" IN (?)")
		identArgs = append(identArgs, hostIdentifiers)
	}
	sqlStatement := fmt.Sprintf(
		`
			SELECT
				DISTINCT id FROM hosts
			WHERE
				(%s)
			AND %s
		`, strings.Join(conditions, " OR "), ds.whereFilterHostsByTeams(filter, "hosts"),
	)

	sql, args, err := sqlx.In(sqlStatement, identArgs...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query to get host IDs by identifier")
	}

	// Non-nil when nothing matches: SaveLabel treats nil host IDs as "leave membership unchanged".
	hostIDs := []uint{}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hostIDs, sql, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host IDs by identifier")
	}

	return hostIDs, nil
}

func (ds *Datastore) ListHostsLiteByUUIDs(ctx context.Context, filter fleet.TeamFilter, uuids []string) ([]*fleet.Host, error) {
	if len(uuids) == 0 {
		return nil, nil
	}

	stmt := fmt.Sprintf(
		`
SELECT
	h.id,
	h.created_at,
	h.updated_at,
	h.osquery_host_id,
	h.node_key,
	h.hostname,
	h.uuid,
	h.hardware_serial,
	h.hardware_model,
	h.computer_name,
	h.platform,
	h.team_id,
	h.distributed_interval,
	h.logger_tls_period,
	h.config_tls_refresh,
	h.detail_updated_at,
	h.label_updated_at,
	h.last_enrolled_at,
	h.policy_updated_at,
	h.refetch_requested,
	h.refetch_critical_queries_until,
	IF(hdep.host_id AND ISNULL(hdep.deleted_at), true, false) AS dep_assigned_to_fleet
FROM
	hosts h
LEFT OUTER JOIN
	host_dep_assignments hdep
ON
	hdep.host_id = h.id AND hdep.deleted_at IS NULL
WHERE h.uuid IN (?) AND %s
		`, ds.whereFilterHostsByTeams(filter, "h"),
	)

	stmt, args, err := sqlx.In(stmt, uuids)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query to select hosts by uuid")
	}

	var hosts []*fleet.Host
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select hosts by uuid")
	}

	return hosts, nil
}

func (ds *Datastore) ListHostsLiteByIDs(ctx context.Context, ids []uint) ([]*fleet.Host, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	stmt := `
SELECT
	id,
	created_at,
	updated_at,
	osquery_host_id,
	node_key,
	hostname,
	uuid,
	hardware_serial,
	hardware_model,
	computer_name,
	platform,
	team_id,
	distributed_interval,
	logger_tls_period,
	config_tls_refresh,
	detail_updated_at,
	label_updated_at,
	last_enrolled_at,
	policy_updated_at,
	refetch_requested,
	refetch_critical_queries_until
FROM hosts
WHERE id IN (?)`

	// Callers build per-host work from these rows, so batching must not return a
	// host twice for a repeated id.
	uniqueIDs := slices.Compact(slices.Sorted(slices.Values(ids)))

	var hosts []*fleet.Host
	if err := common_mysql.BatchProcessSimple(uniqueIDs, hostIDsFanoutBatchSize, func(batch []uint) error {
		inStmt, args, err := sqlx.In(stmt, batch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building query to select hosts by id")
		}
		var batchHosts []*fleet.Host
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &batchHosts, inStmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "select hosts by id")
		}
		hosts = append(hosts, batchHosts...)
		return nil
	}); err != nil {
		return nil, err
	}

	return hosts, nil
}

// hostByIdentifierWhere picks the host matching an identifier using one index per column. Each subselect excludes empty values because
// the collations ignore trailing spaces and characters like a zero width space, so an identifier made of those equals an empty value.
const hostByIdentifierWhere = `
    WHERE h.id = (
      SELECT candidates.id FROM (
        (SELECT id, 0 AS priority FROM hosts WHERE hardware_serial = ? AND hardware_serial <> '' ORDER BY id LIMIT 1)
        UNION ALL
        (SELECT id, 1 FROM hosts WHERE uuid = ? AND uuid <> '' ORDER BY id LIMIT 1)
        UNION ALL
        (SELECT id, 2 FROM hosts WHERE hostname = ? AND hostname <> '' ORDER BY id LIMIT 1)
      ) candidates
      ORDER BY candidates.priority
      LIMIT 1
    )`

func hostByIdentifierArgs(identifier string) []any {
	return []any{identifier, identifier, identifier}
}

func (ds *Datastore) HostByIdentifier(ctx context.Context, identifier string) (*fleet.Host, error) {
	stmt := `
    SELECT
      h.id,
      h.osquery_host_id,
      h.created_at,
      h.updated_at,
      h.detail_updated_at,
      h.node_key,
      h.hostname,
      h.uuid,
      h.platform,
      h.osquery_version,
      h.os_version,
      h.build,
      h.platform_like,
      h.code_name,
      h.uptime,
      h.memory,
      h.cpu_type,
      h.cpu_subtype,
      h.cpu_brand,
      h.cpu_physical_cores,
      h.cpu_logical_cores,
      h.hardware_vendor,
      h.hardware_model,
      h.hardware_version,
      h.hardware_serial,
      h.computer_name,
      h.primary_ip_id,
      h.distributed_interval,
      h.logger_tls_period,
      h.config_tls_refresh,
      h.primary_ip,
      h.primary_mac,
      h.label_updated_at,
      h.last_enrolled_at,
      h.refetch_requested,
      h.refetch_critical_queries_until,
      h.team_id,
      h.policy_updated_at,
      h.public_ip,
      h.orbit_node_key,
      h.timezone,
      t.name AS team_name,
      COALESCE(hd.gigs_disk_space_available, 0) as gigs_disk_space_available,
      COALESCE(hd.percent_disk_space_available, 0) as percent_disk_space_available,
      COALESCE(hd.gigs_total_disk_space, 0) as gigs_total_disk_space,
      COALESCE(hst.seen_time, h.created_at) AS seen_time,
      COALESCE(hu.software_updated_at, h.created_at) AS software_updated_at,` + hostOSSelect + `
    ` + hostMDMSelect + `
    FROM hosts h
    LEFT JOIN teams t ON t.id = h.team_id
    LEFT JOIN host_seen_times hst ON (h.id = hst.host_id)
    LEFT JOIN host_updates hu ON (h.id = hu.host_id)
    LEFT JOIN host_disks hd ON hd.host_id = h.id` + hostOSJoin + `
    ` + hostMDMJoin + `
    ` + hostByIdentifierWhere + `
	`
	host := &fleet.Host{}
	err := sqlx.GetContext(ctx, ds.reader(ctx), host, stmt, hostByIdentifierArgs(identifier)...)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("Host").WithName(identifier))
		}
		return nil, ctxerr.Wrap(ctx, err, "get host by identifier")
	}
	setHostAPIOS(host)

	return host, nil
}

// HostByUUID matches only against the uuid column. Hosts with an empty uuid
// (e.g. ABM-assigned devices that haven't enrolled) never match as they are
// placeholders
func (ds *Datastore) HostByUUID(ctx context.Context, uuid string) (*fleet.Host, error) {
	stmt := `
    SELECT
      h.id,
      h.osquery_host_id,
      h.created_at,
      h.updated_at,
      h.detail_updated_at,
      h.node_key,
      h.hostname,
      h.uuid,
      h.platform,
      h.osquery_version,
      h.os_version,
      h.build,
      h.platform_like,
      h.code_name,
      h.uptime,
      h.memory,
      h.cpu_type,
      h.cpu_subtype,
      h.cpu_brand,
      h.cpu_physical_cores,
      h.cpu_logical_cores,
      h.hardware_vendor,
      h.hardware_model,
      h.hardware_version,
      h.hardware_serial,
      h.computer_name,
      h.primary_ip_id,
      h.distributed_interval,
      h.logger_tls_period,
      h.config_tls_refresh,
      h.primary_ip,
      h.primary_mac,
      h.label_updated_at,
      h.last_enrolled_at,
      h.refetch_requested,
      h.refetch_critical_queries_until,
      h.team_id,
      h.policy_updated_at,
      h.public_ip,
      h.orbit_node_key,
      h.timezone,
      t.name AS team_name,
      COALESCE(hd.gigs_disk_space_available, 0) as gigs_disk_space_available,
      COALESCE(hd.percent_disk_space_available, 0) as percent_disk_space_available,
      COALESCE(hd.gigs_total_disk_space, 0) as gigs_total_disk_space,
      COALESCE(hst.seen_time, h.created_at) AS seen_time,
      COALESCE(hu.software_updated_at, h.created_at) AS software_updated_at
    ` + hostMDMSelect + `
    FROM hosts h
    LEFT JOIN teams t ON t.id = h.team_id
    LEFT JOIN host_seen_times hst ON (h.id = hst.host_id)
    LEFT JOIN host_updates hu ON (h.id = hu.host_id)
    LEFT JOIN host_disks hd ON hd.host_id = h.id
    ` + hostMDMJoin + `
    WHERE h.uuid = ? AND h.uuid != ''
    LIMIT 1
	`
	host := &fleet.Host{}
	err := sqlx.GetContext(ctx, ds.reader(ctx), host, stmt, uuid)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("Host").WithName(uuid))
		}
		return nil, ctxerr.Wrap(ctx, err, "get host by uuid")
	}

	return host, nil
}

func (ds *Datastore) AddHostsToTeam(ctx context.Context, params *fleet.AddHostsToTeamParams) error {
	teamID := params.TeamID
	// batches get sorted in place; don't reorder the caller's slice
	hostIDs := slices.Clone(params.HostIDs)
	batchSize := int(params.BatchSize)

	if len(hostIDs) == 0 {
		return nil
	}

	// read once for every batch: it decides, per platform, whether a moved host
	// keeps its escrowed disk encryption key
	destDiskEncryption, err := ds.GetConfigEnableDiskEncryption(ctx, teamID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "AddHostsToTeam get destination fleet disk encryption settings")
	}

	for i := 0; i < len(hostIDs); i += batchSize {
		start := i
		end := i + batchSize
		if end > len(hostIDs) {
			end = len(hostIDs)
		}
		hostIDsBatch := hostIDs[start:end]
		var batchAffectedHostIDs []uint
		err := ds.withRetryTxx(
			ctx, func(tx sqlx.ExtContext) error {
				var err error
				if batchAffectedHostIDs, err = cancelStoreAppInstallsOnTeamChangeDB(ctx, tx, hostIDsBatch, teamID); err != nil {
					return ctxerr.Wrap(ctx, err, "AddHostsToTeam cancel Microsoft Store app installs")
				}
				if err := cleanupPolicyMembershipOnTeamChange(ctx, tx, hostIDsBatch); err != nil {
					return ctxerr.Wrap(ctx, err, "AddHostsToTeam delete policy membership")
				}
				if err := cleanupQueryResultsOnTeamChange(ctx, tx, hostIDsBatch); err != nil {
					return ctxerr.Wrap(ctx, err, "AddHostsToTeam delete query results")
				}
				if err := cleanupLabelMembershipOnTeamChange(ctx, tx, hostIDsBatch); err != nil {
					return ctxerr.Wrap(ctx, err, "AddHostsToTeam delete label membership")
				}
				if err := cleanupUnreportedConditionalAccess(ctx, tx, hostIDsBatch); err != nil {
					return ctxerr.Wrap(ctx, err, "AddHostsToTeam delete conditional access")
				}
				if err := cleanupPatchNotificationsOnTeamChange(ctx, tx, hostIDsBatch, teamID); err != nil {
					return ctxerr.Wrap(ctx, err, "AddHostsToTeam cleanup patch notifications")
				}

				query, args, err := sqlx.In(`UPDATE hosts SET team_id = ? WHERE id IN (?)`, teamID, hostIDsBatch)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "sqlx.In AddHostsToTeam")
				}

				if _, err := tx.ExecContext(ctx, query, args...); err != nil {
					return ctxerr.Wrap(ctx, err, "exec AddHostsToTeam")
				}

				if err := cleanupDiskEncryptionKeysOnTeamChangeDB(ctx, tx, hostIDsBatch, destDiskEncryption); err != nil {
					return ctxerr.Wrap(ctx, err, "AddHostsToTeam cleanup disk encryption keys")
				}

				// Reconcile host-name template enforcement against the destination
				// team: eligible hosts moving into a template team get queued rows,
				// and hosts moving to a template-less team or "No team" have their rows deleted.
				// This runs after the team_id update above; teamID is the authoritative
				// destination for the whole batch, so the template is resolved once
				// rather than per row.
				if err := reconcileHostDeviceNamesForTeamDB(ctx, tx, teamID, hostIDsBatch); err != nil {
					return ctxerr.Wrap(ctx, err, "AddHostsToTeam reconcile host device names")
				}

				return nil
			},
		)
		if err != nil {
			return err
		}
		// Activate per committed batch so a later batch's failure can't strand hosts whose queue was already canceled.
		// The transfer is committed, so an activation failure is logged rather than returned; returning it would make
		// the caller skip post-transfer reconciliation.
		if _, err := ds.activateNextUpcomingActivityForBatchOfHosts(ctx, batchAffectedHostIDs); err != nil {
			ds.logger.ErrorContext(ctx, "AddHostsToTeam activate next activities", "err", err)
		}
	}
	return nil
}

func (ds *Datastore) SaveHostAdditional(ctx context.Context, hostID uint, additional *json.RawMessage) error {
	return saveHostAdditionalDB(ctx, ds.writer(ctx), hostID, additional)
}

func saveHostAdditionalDB(ctx context.Context, exec sqlx.ExecerContext, hostID uint, additional *json.RawMessage) error {
	sql := `
		INSERT INTO host_additional (host_id, additional)
		VALUES (?, ?)
		ON DUPLICATE KEY UPDATE additional = VALUES(additional)
	`
	if _, err := exec.ExecContext(ctx, sql, hostID, additional); err != nil {
		return ctxerr.Wrap(ctx, err, "insert additional")
	}
	return nil
}

func (ds *Datastore) SaveHostUsers(ctx context.Context, hostID uint, users []fleet.HostUser) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return saveHostUsersDB(ctx, tx, hostID, users)
	})
}

func saveHostUsersDB(ctx context.Context, tx sqlx.ExtContext, hostID uint, users []fleet.HostUser) error {
	currentHostUsers, err := loadHostUsersDB(ctx, tx, hostID)
	if err != nil {
		return err
	}

	keyForUser := func(u *fleet.HostUser) string { return fmt.Sprintf("%d\x00%s", u.Uid, u.Username) }
	incomingUsers := make(map[string]bool)
	var insertArgs []interface{}
	for _, u := range users {
		insertArgs = append(insertArgs, hostID, u.Uid, u.Username, u.Type, u.GroupName, u.Shell)
		incomingUsers[keyForUser(&u)] = true
	}

	var removedArgs []interface{}
	for _, u := range currentHostUsers {
		if _, ok := incomingUsers[keyForUser(&u)]; !ok {
			removedArgs = append(removedArgs, u.Username)
		}
	}

	insertValues := strings.TrimSuffix(strings.Repeat("(?, ?, ?, ?, ?, ?),", len(users)), ",")
	insertSql := fmt.Sprintf(
		`INSERT INTO host_users (host_id, uid, username, user_type, groupname, shell)
				VALUES %s
				ON DUPLICATE KEY UPDATE
				user_type = VALUES(user_type),
				groupname = VALUES(groupname),
				shell = VALUES(shell),
				removed_at = NULL`,
		insertValues,
	)
	if _, err := tx.ExecContext(ctx, insertSql, insertArgs...); err != nil {
		return ctxerr.Wrap(ctx, err, "insert users")
	}

	if len(removedArgs) == 0 {
		return nil
	}
	removedValues := strings.TrimSuffix(strings.Repeat("?,", len(removedArgs)), ",")
	removedSql := fmt.Sprintf(
		`UPDATE host_users SET removed_at = CURRENT_TIMESTAMP WHERE host_id = ? and username IN (%s)`,
		removedValues,
	)
	if _, err := tx.ExecContext(ctx, removedSql, append([]interface{}{hostID}, removedArgs...)...); err != nil {
		return ctxerr.Wrap(ctx, err, "mark users as removed")
	}

	return nil
}

func (ds *Datastore) TotalAndUnseenHostsSince(ctx context.Context, teamID *uint, daysCount int) (total int, unseen []uint, err error) {
	// convert daysCount to integer number of seconds for more precision in sql query
	var args []interface{}
	totalQuery := `SELECT COUNT(*) FROM hosts`
	if teamID != nil {
		totalQuery += " WHERE team_id = ?"
		args = append(args, *teamID)
	}

	err = sqlx.GetContext(ctx, ds.reader(ctx), &total, totalQuery, args...)
	if err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "getting total host counts")
	}

	unseenSeconds := daysCount * 24 * 60 * 60
	args = []interface{}{unseenSeconds}
	unseenQuery := `SELECT id
		FROM hosts h
		LEFT JOIN host_seen_times hst
		ON h.id = hst.host_id
		WHERE TIMESTAMPDIFF(SECOND, COALESCE(hst.seen_time, h.created_at), CURRENT_TIMESTAMP) >= ?`

	if teamID != nil {
		unseenQuery += " AND team_id = ?"
		args = append(args, *teamID)
	}

	err = sqlx.SelectContext(ctx, ds.reader(ctx), &unseen, unseenQuery, args...)
	if err != nil {
		return total, nil, ctxerr.Wrap(ctx, err, "getting unseen host counts")
	}

	return
}

func (ds *Datastore) DeleteHosts(ctx context.Context, ids []uint) error {
	for i := 0; i < len(ids); i += hostsDeleteBatchSize {
		start := i
		end := i + hostsDeleteBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		idsBatch := ids[start:end]
		err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
			return deleteHosts(ctx, tx, idsBatch)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (ds *Datastore) FailingPoliciesCount(ctx context.Context, host *fleet.Host) (total uint, unhidden uint, err error) {
	if host.FleetPlatform() == "" {
		// We log to help troubleshooting in case this happens.
		ds.logger.ErrorContext(ctx, "unrecognized platform", "hostID", host.ID, "platform", host.Platform)
	}

	query := `
		SELECT
			COALESCE(SUM(1 - pm.passes), 0) AS total,
			COALESCE(SUM((1 - pm.passes) * (1 - p.hidden)), 0) AS unhidden
		FROM policy_membership pm
		JOIN policies p ON p.id = pm.policy_id
		WHERE pm.host_id = ? AND pm.passes IS NOT NULL AND p.pending_deletion = 0`

	var r struct {
		Total    uint `db:"total"`
		Unhidden uint `db:"unhidden"`
	}
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &r, query, host.ID); err != nil {
		return 0, 0, ctxerr.Wrap(ctx, err, "get failing policies count")
	}
	return r.Total, r.Unhidden, nil
}

func (ds *Datastore) ListPoliciesForHost(ctx context.Context, host *fleet.Host) ([]*fleet.HostPolicy, error) {
	if host.FleetPlatform() == "" {
		// We log to help troubleshooting in case this happens.
		ds.logger.ErrorContext(ctx, "unrecognized platform", "hostID", host.ID, "platform", host.Platform)
	}
	query := `SELECT p.id, p.team_id, p.resolution, p.name, p.query, p.description, p.author_id, p.platforms, p.critical, p.created_at, p.updated_at, p.conditional_access_enabled, p.hidden, p.type,
		COALESCE(u.name, '<deleted>') AS author_name,
		COALESCE(u.email, '') AS author_email,
		CASE
			WHEN pm.passes = 1 THEN 'pass'
			WHEN pm.passes = 0 THEN 'fail'
			ELSE ''
		END AS response,
		coalesce(p.resolution, '') as resolution
	FROM policies p
	LEFT JOIN policy_membership pm ON (p.id=pm.policy_id AND host_id=?)
	LEFT JOIN users u ON p.author_id = u.id
	LEFT JOIN (` + policyLabelScopeSubquery + `
	) pl_agg ON pl_agg.policy_id = p.id
	WHERE (p.team_id IS NULL OR p.team_id = COALESCE((SELECT team_id FROM hosts WHERE id = ?), 0))
	AND (p.platforms IS NULL OR p.platforms = '' OR FIND_IN_SET(?, p.platforms) != 0)
	AND p.pending_deletion = 0
	AND` + policyLabelScopeWhere + `
	ORDER BY FIELD(response, 'fail', '', 'pass'), p.name`

	var policies []*fleet.HostPolicy
	args := append([]any{host.ID}, policyLabelScopeArgs(host)...)
	args = append(args, host.ID, host.FleetPlatform())
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &policies, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host policies")
	}
	return policies, nil
}

func (ds *Datastore) CleanupExpiredHostsBatch(ctx context.Context, batchSize int) ([]fleet.DeletedHostDetails, error) {
	if batchSize <= 0 {
		return nil, ctxerr.Errorf(ctx, "expired hosts batch size must be positive, got %d", batchSize)
	}

	ac, err := appConfigDB(ctx, ds.reader(ctx))
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting app config")
	}

	query := `SELECT id, config from teams`
	var teams []*fleet.Team
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &teams, query); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get teams")
	}

	teamHostExpiryEnabled := false
	for _, team := range teams {
		if team.Config.HostExpirySettings.HostExpiryEnabled {
			teamHostExpiryEnabled = true
			break
		}
	}
	if !ac.HostExpirySettings.HostExpiryEnabled && !teamHostExpiryEnabled {
		return nil, nil
	}

	var teamsUsingGlobalExpiry []uint
	teamsUsingCustomExpiry := map[uint]int{}
	for _, team := range teams {
		if !team.Config.HostExpirySettings.HostExpiryEnabled {
			teamsUsingGlobalExpiry = append(teamsUsingGlobalExpiry, team.ID)
		} else {
			teamsUsingCustomExpiry[team.ID] = team.Config.HostExpirySettings.HostExpiryWindow
		}
	}

	// Usual clean up queries used to be like this:
	// DELETE FROM hosts WHERE id in (SELECT host_id FROM host_seen_times WHERE seen_time < DATE_SUB(NOW(), INTERVAL ? DAY))
	// This means a full table scan for hosts, and for big deployments, that's not ideal
	// so instead, we get the ids one by one and delete things one by one
	// it might take longer, but it should lock only the row we need.
	//
	// host_seen_time entries are not available for ios/ipados/android devices, since they're updated on
	// osquery check-in. Instead we fall back to the MDM protocol seen time (nano_seen_times), then
	// detail_updated_at, which is updated every time a full detail refetch happens. For the detail_updated_at
	// value, we consider server.NeverTimestamp to be nullish because this value is set as the default in some
	// scenarios, in which case we will fall back to the created_at timestamp.
	// Additionally, COALESCE(GREATEST(COALESCE...)) with the osquery and MDM seen times ensures that we get the
	// greater value if both are set(GREATEST normally returning NULL if either operand is NULL) but still treat
	// as NULL if neither is set. This ensures that we cover hosts that for some reason stop checking in via
	// OSQuery but keep checking in via MDM
	//
	// To avoid prematurely deleting hosts that are ingested from Apple DEP, we cross-reference the
	// host_dep_assignments table. Windows Autopilot pending hosts need the same protection for the same reason.
	findHostsSql := `SELECT h.id FROM hosts h
		LEFT JOIN host_seen_times hst ON h.id = hst.host_id
		LEFT JOIN host_dep_assignments hda ON h.id = hda.host_id
		LEFT JOIN host_autopilot_devices had ON h.id = had.host_id
		LEFT JOIN nano_enrollments ne ON ne.id=h.uuid AND ne.type IN ('Device', 'User Enrollment (Device)')
		LEFT JOIN nano_seen_times nst ON nst.id = ne.id
		WHERE COALESCE(GREATEST(COALESCE(hst.seen_time, nst.seen_time), COALESCE(nst.seen_time, hst.seen_time)), NULLIF(h.detail_updated_at, '` + server.NeverTimestamp + `'), h.created_at) < DATE_SUB(NOW(), INTERVAL ? DAY)
			AND (hda.host_id IS NULL OR hda.deleted_at IS NOT NULL)
			AND (had.host_id IS NULL OR had.deleted_at IS NOT NULL)`

	type expiredHostScope struct {
		expiryWindow int
		querySuffix  string
		args         []any
	}

	var expiredHostScopes []expiredHostScope
	if ac.HostExpirySettings.HostExpiryEnabled {
		querySuffix := " AND (team_id IS NULL"
		args := []any{ac.HostExpirySettings.HostExpiryWindow}
		if len(teamsUsingGlobalExpiry) > 0 {
			querySuffix += " OR team_id IN (?)"
			args = append(args, teamsUsingGlobalExpiry)
		}
		querySuffix += ")"
		expiredHostScopes = append(expiredHostScopes, expiredHostScope{
			expiryWindow: ac.HostExpirySettings.HostExpiryWindow,
			querySuffix:  querySuffix,
			args:         args,
		})
	}

	customExpiryTeamIDs := make([]uint, 0, len(teamsUsingCustomExpiry))
	for teamID := range teamsUsingCustomExpiry {
		customExpiryTeamIDs = append(customExpiryTeamIDs, teamID)
	}
	slices.Sort(customExpiryTeamIDs)
	for _, teamID := range customExpiryTeamIDs {
		expiry := teamsUsingCustomExpiry[teamID]
		expiredHostScopes = append(expiredHostScopes, expiredHostScope{
			expiryWindow: expiry,
			querySuffix:  " AND team_id = ?",
			args:         []any{expiry, teamID},
		})
	}

	var allIdsToDelete []uint
	hostIDToExpiryWindow := make(map[uint]int)
	lastHostIDByScope := make([]uint, len(expiredHostScopes))
	// A scope that returned fewer rows than requested has no more expired
	// hosts, so later passes skip it rather than re-running the scan.
	exhaustedScopes := make([]bool, len(expiredHostScopes))
	queryExpiredHosts := func(scopeIndex, limit int) error {
		if limit <= 0 || exhaustedScopes[scopeIndex] {
			return nil
		}

		scope := expiredHostScopes[scopeIndex]
		sqlQuery := findHostsSql + scope.querySuffix
		args := append([]any(nil), scope.args...)
		if lastHostIDByScope[scopeIndex] > 0 {
			sqlQuery += " AND h.id > ?"
			args = append(args, lastHostIDByScope[scopeIndex])
		}
		sqlQuery += " ORDER BY h.id LIMIT ?"
		args = append(args, limit)
		sqlQuery, args, err := sqlx.In(sqlQuery, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building query to get expired host ids")
		}

		var ids []uint
		if err := ds.writer(ctx).SelectContext(ctx, &ids, sqlQuery, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "getting expired hosts")
		}
		for _, id := range ids {
			hostIDToExpiryWindow[id] = scope.expiryWindow
		}
		if len(ids) > 0 {
			lastHostIDByScope[scopeIndex] = ids[len(ids)-1]
		}
		if len(ids) < limit {
			exhaustedScopes[scopeIndex] = true
		}
		allIdsToDelete = append(allIdsToDelete, ids...)
		return nil
	}

	// Reserve part of the batch for each expiry scope so a large global backlog
	// does not consume the entire batch before custom-expiry teams are considered.
	remainingReservedBudget := batchSize
	for scopeIndex := range expiredHostScopes {
		scopesLeft := len(expiredHostScopes) - scopeIndex
		reservedLimit := remainingReservedBudget / scopesLeft
		if reservedLimit == 0 && remainingReservedBudget > 0 {
			reservedLimit = 1
		}
		if reservedLimit == 0 {
			break
		}

		if err := queryExpiredHosts(scopeIndex, reservedLimit); err != nil {
			return nil, err
		}
		remainingReservedBudget -= reservedLimit
	}

	// Fill unused capacity from scopes that still have more expired hosts.
	remainingBatchSize := batchSize - len(allIdsToDelete)
	for scopeIndex := range expiredHostScopes {
		if remainingBatchSize <= 0 {
			break
		}

		previousCount := len(allIdsToDelete)
		if err := queryExpiredHosts(scopeIndex, remainingBatchSize); err != nil {
			return nil, err
		}
		remainingBatchSize -= len(allIdsToDelete) - previousCount
	}

	// Get host details before deletion for activity creation
	var hostsToDelete []*fleet.Host
	if len(allIdsToDelete) > 0 {
		hostsToDelete, err = ds.ListHostsLiteByIDs(ctx, allIdsToDelete)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get host details for expired hosts")
		}
	}

	// Only delete hosts whose details were loaded so the returned slice is an
	// exact record of what this batch removed; a host that disappeared in
	// between was deleted (and its activity recorded) by someone else.
	for _, host := range hostsToDelete {
		if err := ds.DeleteHost(ctx, host.ID); err != nil {
			return nil, err
		}
	}

	// Return host details for activity creation
	hostDetails := make([]fleet.DeletedHostDetails, len(hostsToDelete))
	for i, host := range hostsToDelete {
		hostDetails[i] = fleet.DeletedHostDetails{
			ID:               host.ID,
			DisplayName:      host.DisplayName(),
			Serial:           host.HardwareSerial,
			HostExpiryWindow: hostIDToExpiryWindow[host.ID],
		}
	}

	return hostDetails, nil
}

func (ds *Datastore) ListHostDeviceMapping(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
	return ds.listHostDeviceMappingDB(ctx, ds.reader(ctx), id)
}

func deviceMappingTranslateSourceColumn(hostEmailsTableAlias string) string {
	if hostEmailsTableAlias != "" && !strings.HasSuffix(hostEmailsTableAlias, ".") {
		hostEmailsTableAlias += "."
	}
	// this means:
	// 	if source starts with "custom_" then return "custom"
	//  if source is "idp" or "entra_join" then return "mdm_idp_accounts"
	//  else return source as-is
	return fmt.Sprintf(`
		CASE
			WHEN %ssource LIKE '%s%%' THEN '%s'
			WHEN %ssource IN ('%s', '%s') THEN '%s'
			ELSE %[1]ssource
		END
	`, hostEmailsTableAlias, fleet.DeviceMappingCustomPrefix, fleet.DeviceMappingCustomReplacement,
		hostEmailsTableAlias, fleet.DeviceMappingIDP, fleet.DeviceMappingEntraJoin, fleet.DeviceMappingMDMIdpAccounts)
}

func (ds *Datastore) listHostDeviceMappingDB(ctx context.Context, q sqlx.QueryerContext, hostID uint) ([]*fleet.HostDeviceMapping, error) {
	stmt := fmt.Sprintf(`
    SELECT
      id,
      host_id,
      email,
      %s as source,
      host_emails.source = ? AS device_reported
    FROM
      host_emails
    WHERE
      host_id = ?
    ORDER BY
      email, source, device_reported`, deviceMappingTranslateSourceColumn(""))

	var mappings []*fleet.HostDeviceMapping
	err := sqlx.SelectContext(ctx, q, &mappings, stmt, fleet.DeviceMappingEntraJoin, hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select host emails by host id")
	}
	return mappings, nil
}

func (ds *Datastore) ReplaceHostDeviceMapping(ctx context.Context, hid uint, mappings []*fleet.HostDeviceMapping, source string) error {
	for _, m := range mappings {
		if hid != m.HostID {
			return ctxerr.Errorf(ctx, "host device mapping are not all for the provided host id %d, found %d", hid, m.HostID)
		}
		if m.Source != source {
			return ctxerr.Errorf(ctx, "host device mapping are not all for the provided source %s, found %s", source, m.Source)
		}
	}

	// the following SQL statements assume a small number of emails reported
	// per host.
	const (
		selStmt = `
      SELECT
        id,
        email,
        source
      FROM
        host_emails
      WHERE
        host_id = ? AND source = ?`

		delStmt = `
      DELETE FROM
        host_emails
      WHERE
        id IN (?)`

		insStmt = `
      INSERT INTO
        host_emails (host_id, email, source)
      VALUES`

		insPart = ` (?, ?, ?),`
	)

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// index the mappings by email and source, to quickly check which ones
		// need to be deleted and inserted
		toIns := make(map[string]*fleet.HostDeviceMapping)
		for _, m := range mappings {
			toIns[m.Email+"\n"+m.Source] = m
		}

		var prevMappings []*fleet.HostDeviceMapping
		if err := sqlx.SelectContext(ctx, tx, &prevMappings, selStmt, hid, source); err != nil {
			return ctxerr.Wrap(ctx, err, "select previous host emails")
		}

		// an authenticated mapping supersedes the device-reported one, which the API
		// would otherwise report twice. Its SCIM link goes too, in this transaction:
		// the caller re-links the authenticated user right after.
		if source == fleet.DeviceMappingMDMIdpAccounts && len(mappings) > 0 {
			res, err := tx.ExecContext(ctx, `DELETE FROM host_emails WHERE host_id = ? AND source = ?`, hid, fleet.DeviceMappingEntraJoin)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "delete entra join host emails")
			}
			if n, err := res.RowsAffected(); err != nil {
				return ctxerr.Wrap(ctx, err, "delete entra join host emails rows affected")
			} else if n > 0 {
				if _, err := deleteObservedHostSCIMUserMapping(ctx, tx, hid); err != nil {
					return ctxerr.Wrap(ctx, err, "delete scim link of superseded entra join mapping")
				}
			}
		}

		var delIDs []uint
		for _, pm := range prevMappings {
			key := pm.Email + "\n" + pm.Source
			if _, ok := toIns[key]; ok {
				// already exists, no need to insert
				delete(toIns, key)
			} else {
				// does not exist anymore, must be deleted
				delIDs = append(delIDs, pm.ID)
			}
		}

		if len(delIDs) > 0 {
			stmt, args, err := sqlx.In(delStmt, delIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "prepare delete statement")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "delete host emails")
			}
		}

		if len(toIns) > 0 {
			var args []interface{}
			for _, m := range toIns {
				args = append(args, hid, m.Email, m.Source)
			}
			stmt := insStmt + strings.TrimSuffix(strings.Repeat(insPart, len(toIns)), ",")
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "insert host emails")
			}
		}
		return nil
	})
}

func (ds *Datastore) SetOrUpdateCustomHostDeviceMapping(ctx context.Context, hostID uint, email, source string) ([]*fleet.HostDeviceMapping, error) {
	const (
		delStmt = `DELETE FROM host_emails WHERE host_id = ? AND source = ?`
		// Sets updated_at even when the email is unchanged: a Windows reset keeps only mappings written after its acknowledgment.
		updStmt = `UPDATE host_emails SET email = ?, updated_at = CURRENT_TIMESTAMP WHERE host_id = ? AND source = ?`
		insStmt = `INSERT INTO host_emails (email, host_id, source) VALUES (?, ?, ?)`
		// for the custom_installer source, we insert it only if there is no
		// existing custom_override source for that host.
		insInstallerStmt = `INSERT INTO host_emails (email, host_id, source)
			(
				SELECT ?, ?, ?
				FROM DUAL
				WHERE
					NOT EXISTS (
						SELECT 1 FROM host_emails WHERE host_id = ? AND source = ?
					)
			)`
	)

	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if source == fleet.DeviceMappingCustomOverride {
			// must delete any existing custom installer
			if _, err := tx.ExecContext(ctx, delStmt, hostID, fleet.DeviceMappingCustomInstaller); err != nil {
				return ctxerr.Wrap(ctx, err, "delete custom installer device mapping")
			}
		}

		// first attempt an update, and if it updates nothing proceed with an
		// insert (this is the same logic as our insertOrUpdate helper function,
		// but it is not used directly because we may need a more complex insert
		// statement). We cannot use ON DUPLICATE KEY UPDATE because there is no
		// unique constraint on that table.
		res, err := tx.ExecContext(ctx, updStmt, email, hostID, source)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "update custom device mapping")
		}

		rowsAffected, _ := res.RowsAffected() // cannot fail for mysql driver
		if rowsAffected == 0 {
			// use an insert, no existing email for that source
			stmt := insStmt
			params := []any{email, hostID, source}
			if source == fleet.DeviceMappingCustomInstaller {
				// custom installer can only insert if there's no custom override
				stmt = insInstallerStmt
				params = append(params, hostID, fleet.DeviceMappingCustomOverride)
			}
			if _, err := tx.ExecContext(ctx, stmt, params...); err != nil {
				return ctxerr.Wrap(ctx, err, "insert custom device mapping")
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return ds.listHostDeviceMappingDB(ctx, ds.writer(ctx), hostID)
}

func (ds *Datastore) SetOrUpdateIDPHostDeviceMapping(ctx context.Context, hostID uint, email string) ([]fleet.ActivityTypeResentCertificate, error) {
	const (
		delStmt = `DELETE FROM host_emails WHERE host_id = ? AND source IN (?, ?, ?)`
		insStmt = `INSERT INTO host_emails (email, host_id, source) VALUES (?, ?, ?)`
	)

	var resentCerts []fleet.ActivityTypeResentCertificate
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		resentCerts = nil

		// A linked SCIM user supplies the IdP username, and adding or removing
		// the link resends the profiles that use it.
		var hadSCIMUser bool
		if err := sqlx.GetContext(ctx, tx, &hadSCIMUser,
			`SELECT EXISTS (SELECT 1 FROM host_scim_user WHERE host_id = ?)`, hostID); err != nil {
			return ctxerr.Wrap(ctx, err, "check for host SCIM user mapping")
		}
		// the IdP username variables resolve from the mappings replaced below
		var prevUsernames []string
		if err := sqlx.SelectContext(ctx, tx, &prevUsernames,
			`SELECT email FROM host_emails WHERE host_id = ? AND source IN (?, ?, ?)`,
			hostID, fleet.DeviceMappingIDP, fleet.DeviceMappingMDMIdpAccounts, fleet.DeviceMappingEntraJoin); err != nil {
			return ctxerr.Wrap(ctx, err, "get existing IDP usernames")
		}
		if len(prevUsernames) == 0 {
			// no mapping resolves the same as an empty one
			prevUsernames = []string{""}
		}
		// profiles get the value as stored, so a change in case alone resends too
		usernameChanged := slices.ContainsFunc(prevUsernames, func(prev string) bool {
			return prev != email
		})
		// Only a device-reported mapping takes its SCIM link with it, or the device-asserted link would outlive the manual value. The
		// caller then links the user matching the new value. Decided from the delete, a current read, so a report committed after this
		// transaction's snapshot can't leave its link behind.
		entraDelRes, err := tx.ExecContext(ctx, `DELETE FROM host_emails WHERE host_id = ? AND source = ?`, hostID, fleet.DeviceMappingEntraJoin)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete Entra join device mapping")
		}
		entraRows, err := entraDelRes.RowsAffected()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete Entra join device mapping rows affected")
		}
		// the manual mapping replaces the authenticated and device-reported ones
		if _, err := tx.ExecContext(ctx, delStmt, hostID,
			fleet.DeviceMappingIDP, fleet.DeviceMappingMDMIdpAccounts, fleet.DeviceMappingEntraJoin); err != nil {
			return ctxerr.Wrap(ctx, err, "delete existing IDP device mappings")
		}
		if entraRows > 0 {
			certs, err := deleteObservedHostSCIMUserMapping(ctx, tx, hostID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "delete scim link of superseded entra join mapping")
			}
			resentCerts = append(resentCerts, certs...)
		}

		if _, err := tx.ExecContext(ctx, insStmt, email, hostID, fleet.DeviceMappingIDP); err != nil {
			return ctxerr.Wrap(ctx, err, "insert IDP device mapping")
		}

		// Replacing an Entra join row resends even for the same username: IdP variables never resolved from it, and now they do.
		if !hadSCIMUser && (usernameChanged || entraRows > 0) {
			// without a SCIM user, the IdP username variables resolve to this value
			vars := []fleet.FleetVarName{
				fleet.FleetVarHostEndUserIDPUsername,
				fleet.FleetVarHostEndUserIDPUsernameLocalPart,
			}
			certs, err := selectCertTemplatesToResend(ctx, tx, []uint{hostID}, fleetVarNamesToDBVars(vars))
			if err != nil {
				return err
			}
			if err := triggerResendProfilesUsingVariables(ctx, tx, []uint{hostID}, vars); err != nil {
				return err
			}
			resentCerts = append(resentCerts, certs...)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	return resentCerts, nil
}

func (ds *Datastore) ClearEndUserAfterWindowsReset(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (bool, error) {
	enrollConfig := &fleet.DatastoreEnrollOrbitConfig{}
	for _, opt := range opts {
		opt(enrollConfig)
	}
	hostInfo := enrollConfig.HostInfo
	if hostInfo.HardwareUUID == "" {
		return false, nil
	}

	// Every orbit enrollment runs this, so look for an acknowledged reset first and open the transaction only for
	// those hosts.
	if matched, err := windowsResetHostForOrbitEnrollment(ctx, ds.reader(ctx), enrollConfig); err != nil || matched == nil {
		return false, err
	}

	var cleared bool
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		cleared = false
		matched, err := windowsResetHostForOrbitEnrollment(ctx, tx, enrollConfig)
		if err != nil || matched == nil {
			return err
		}

		// Only an enrollment that EnrollOrbit accepts may clear the host's end user.
		if identityCertOfAnotherHost(enrollConfig.IdentityCert, matched.ID) {
			return nil
		}
		err = rejectAgentEnrollmentOverHostDB(ctx, tx, orbitAgentEnrollment(enrollConfig, false), matched)
		if err == nil && enrollConfig.OneTimeEnrollSecretID != nil {
			err = checkHostOneTimeEnrollSecretDB(ctx, tx, *enrollConfig.OneTimeEnrollSecretID, fleet.EnrollmentPlaneOrbit, matched.ID,
				matched.AgentEnrolled(), false)
		}
		if _, rejected := errors.AsType[*fleet.EnrollmentRejectedError](err); rejected {
			return nil
		}
		if err != nil {
			return err
		}

		cleared, err = clearEndUserAfterWindowsResetDB(ctx, tx, matched.ID)
		return err
	})
	return cleared, err
}

// windowsResetHostForOrbitEnrollment returns the Windows host the orbit enrollment lands on if that host acknowledged a reset,
// or nil. An Android one-time secret lands on the Android host it's bound to, never a Windows host. Windows and Apple one-time
// secrets match by identifiers like any enrollment; the caller checks them.
func windowsResetHostForOrbitEnrollment(ctx context.Context, q sqlx.QueryerContext, enrollConfig *fleet.DatastoreEnrollOrbitConfig,
) (*enrolledHostInfo, error) {
	if enrollConfig.OneTimeEnrollSecretID != nil {
		androidSecret, err := isAndroidOneTimeEnrollSecret(ctx, q, *enrollConfig.OneTimeEnrollSecretID)
		if err != nil || androidSecret {
			return nil, err
		}
	}
	hostInfo := enrollConfig.HostInfo
	matched, err := matchHostDuringEnrollment(ctx, q, orbitEnroll, enrollConfig.IsMDMEnabled, hostInfo.OsqueryIdentifier,
		hostInfo.HardwareUUID, hostInfo.HardwareSerial, hostInfo.AutopilotDeviceID, hostInfo.Platform)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, ctxerr.Wrap(ctx, err, "match host for end user clear")
	}
	if matched.Platform != "windows" {
		return nil, nil
	}
	if _, reset, err := windowsResetAckDB(ctx, q, matched.ID); err != nil || !reset {
		return nil, err
	}
	return matched, nil
}

type windowsResetAck struct {
	HostUUID string    `db:"host_uuid"`
	AckedAt  time.Time `db:"acked_at"`
}

// windowsResetAckDB returns when the host first acknowledged the reset in host_mdm_actions.wipe_ref, and whether there is one.
// Only results from the host's own enrollments count. A wipe counts too, since it also puts the device back in Windows setup.
func windowsResetAckDB(ctx context.Context, q sqlx.QueryerContext, hostID uint) (windowsResetAck, bool, error) {
	var ack windowsResetAck
	err := sqlx.GetContext(ctx, q, &ack, `
		SELECT h.uuid AS host_uuid, wmcr.created_at AS acked_at
		FROM hosts h
		JOIN host_mdm_actions hma ON hma.host_id = h.id
		JOIN windows_mdm_commands wmc ON wmc.command_uuid = hma.wipe_ref
		JOIN windows_mdm_command_results wmcr ON wmcr.command_uuid = hma.wipe_ref
		JOIN mdm_windows_enrollments mwe ON mwe.id = wmcr.enrollment_id AND mwe.host_uuid = h.uuid
		WHERE h.id = ? AND wmc.target_loc_uri IN (?, ?) AND wmcr.status_code LIKE '2%'
		ORDER BY wmcr.created_at ASC
		LIMIT 1`, hostID, fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipePersistProvisionedData),
		fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipeProtected))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ack, false, nil
	case err != nil:
		return ack, false, ctxerr.Wrap(ctx, err, "get acknowledged reset")
	}
	return ack, true, nil
}

// clearEndUserAfterWindowsResetDB removes the end user mappings, including an IdP username and custom emails set by an admin or
// fleetd, recorded before the host acknowledged its reset. Later ones belong to the next user. Chrome profiles are left for the
// device's next report to replace. It reports whether the host has an acknowledged reset.
func clearEndUserAfterWindowsResetDB(ctx context.Context, tx sqlx.ExtContext, hostID uint) (bool, error) {
	ack, reset, err := windowsResetAckDB(ctx, tx, hostID)
	if err != nil || !reset {
		return false, err
	}
	// The acknowledgment time has whole seconds, and the next user can't sign in within the second the device acknowledged.
	cutoff := ack.AckedAt.Add(time.Second)

	stmt, args, err := sqlx.In(`DELETE FROM host_emails WHERE host_id = ? AND source IN (?) AND COALESCE(updated_at, created_at) < ?`,
		hostID, []string{
			fleet.DeviceMappingIDP, fleet.DeviceMappingMDMIdpAccounts, fleet.DeviceMappingEntraJoin,
			fleet.DeviceMappingCustomOverride, fleet.DeviceMappingCustomInstaller,
		}, cutoff)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "build delete end user emails")
	}
	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return false, ctxerr.Wrap(ctx, err, "delete end user emails")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM host_mdm_idp_accounts WHERE host_uuid = ? AND updated_at < ?`,
		ack.HostUUID, cutoff); err != nil {
		return false, ctxerr.Wrap(ctx, err, "delete end user IdP account")
	}
	// The certificate resend that deleteHostSCIMUserMapping does is for Android certificate templates.
	if _, err := tx.ExecContext(ctx, `DELETE FROM host_scim_user WHERE host_id = ? AND created_at < ?`,
		hostID, cutoff); err != nil {
		return false, ctxerr.Wrap(ctx, err, "delete end user SCIM mapping")
	}
	return true, nil
}

func (ds *Datastore) DeleteHostIDP(ctx context.Context, id uint) error {
	delStmt := `DELETE FROM host_emails WHERE host_id = ? AND source = ?`

	// delete rows from host_emails
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var idpDelRes, mdmIdpDelRes sql.Result
		// delete where source == "idp"
		idpDelRes, err := tx.ExecContext(ctx, delStmt, id, fleet.DeviceMappingIDP)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete existing IdP device mappings")
		}
		idpRowsAffected, err := idpDelRes.RowsAffected()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete existing IdP device mappings - get IdP rows affected")
		}

		// delete where source == "mdm_idp_accounts"
		mdmIdpDelRes, err = tx.ExecContext(ctx, delStmt, id, fleet.DeviceMappingMDMIdpAccounts)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete existing MDM IdP device mappings")
		}
		mdmIdpRowsAffected, err := mdmIdpDelRes.RowsAffected()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete existing IdP device mappings - get mdm IdP rows affected")
		}

		// the next detail refresh recreates this row, so clearing a manual username
		// falls back to the device-reported user
		entraDelRes, err := tx.ExecContext(ctx, delStmt, id, fleet.DeviceMappingEntraJoin)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete existing Entra join device mappings")
		}
		entraRowsAffected, err := entraDelRes.RowsAffected()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete existing IdP device mappings - get Entra join rows affected")
		}

		if idpRowsAffected+mdmIdpRowsAffected+entraRowsAffected == 0 {
			return fleet.NewInvalidArgumentError("delete host IdP mapping", "no existing IdP mappings for this host")
		}

		// remove an scim associations, if present. Note that this will not delete the associated row in
		// scim_users, if it exists
		if _, err := deleteHostSCIMUserMapping(ctx, tx, id); err != nil {
			return ctxerr.Wrap(ctx, err, "delete existing host SCIM user mapping")
		}

		return nil
	})
	return err
}

func (ds *Datastore) SetOrUpdateEntraJoinHostDeviceMapping(ctx context.Context, hostID uint, upn string) (bool, error) {
	// Runs on every detail refresh and usually changes nothing, so decide on a
	// replica read and only open a transaction when needed. That transaction
	// re-reads under lock, so a stale read can only delay a write, never botch one.
	needsWrite, err := entraJoinHostDeviceMappingDB(ctx, ds.reader(ctx), nil, hostID, upn)
	if err != nil || !needsWrite {
		return false, err
	}
	var updated bool
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error
		updated, err = entraJoinHostDeviceMappingDB(ctx, tx, tx, hostID, upn)
		return err
	})
	return updated, err
}

// entraJoinHostDeviceMappingDB reconciles the host's Entra join mapping and SCIM
// link with upn (empty: no join user reported). A nil tx is a dry run reporting
// only whether a write is needed; with a tx it writes under a locking read.
func entraJoinHostDeviceMappingDB(ctx context.Context, q sqlx.QueryerContext, tx sqlx.ExtContext, hostID uint, upn string) (bool, error) {
	const (
		selStmt = `SELECT id, host_id, email, source FROM host_emails WHERE host_id = ? AND source IN (?, ?, ?)`
		delStmt = `DELETE FROM host_emails WHERE host_id = ? AND source = ?`
		insStmt = `INSERT INTO host_emails (email, host_id, source) VALUES (?, ?, ?)`
	)
	sel := selStmt
	if tx != nil {
		sel += " FOR UPDATE"
	}
	var existing []fleet.HostDeviceMapping
	if err := sqlx.SelectContext(ctx, q, &existing, sel, hostID,
		fleet.DeviceMappingIDP, fleet.DeviceMappingMDMIdpAccounts, fleet.DeviceMappingEntraJoin); err != nil {
		return false, ctxerr.Wrap(ctx, err, "select existing IdP device mappings")
	}
	for _, he := range existing {
		if he.Source != fleet.DeviceMappingEntraJoin {
			// a manual or authenticated mapping wins over the device-reported one
			return false, nil
		}
	}

	// One scalar query resolves the SCIM user, the current link and the Fleet MDM
	// enrollment, keeping the no-change case at two reads. It runs every time, so a
	// user provisioned later is mapped on the next refresh. userName only: Entra maps
	// it to the UPN, and the email fallback errors when two users share an email.
	var ids struct {
		ScimUserID       *uint `db:"scim_user_id"`
		LinkedID         *uint `db:"linked_scim_user_id"`
		FleetMDMEnrolled bool  `db:"fleet_mdm_enrolled"`
	}
	if err := sqlx.GetContext(ctx, q, &ids,
		`SELECT
			(SELECT id FROM scim_users WHERE user_name = ? LIMIT 1) AS scim_user_id,
			(SELECT scim_user_id FROM host_scim_user WHERE host_id = ?) AS linked_scim_user_id,
			EXISTS (
				SELECT 1 FROM mdm_windows_enrollments mwe
				JOIN hosts h ON h.uuid = mwe.host_uuid
				WHERE h.id = ? AND mwe.device_state = '`+microsoft_mdm.MDMDeviceStateEnrolled+`'
			) AS fleet_mdm_enrolled`,
		upn, hostID, hostID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "get scim user, link and MDM enrollment for Entra join device mapping")
	}
	// Fleet MDM hosts receive profiles and certificates, which must not follow a
	// device-asserted identity. Treated as unprovisioned, so an earlier mapping goes.
	if upn == "" || ids.FleetMDMEnrolled {
		ids.ScimUserID = nil
	}
	if ids.ScimUserID == nil {
		// Leftover rows and their link are ours to remove: no higher-priority
		// mapping exists, checked above.
		if len(existing) == 0 {
			return false, nil
		}
		if tx == nil {
			return true, nil
		}
		if _, err := tx.ExecContext(ctx, delStmt, hostID, fleet.DeviceMappingEntraJoin); err != nil {
			return false, ctxerr.Wrap(ctx, err, "delete Entra join device mappings without scim user")
		}
		// Only the link observed above, which was not locked: one written meanwhile
		// by SCIM provisioning must survive.
		if ids.LinkedID != nil {
			if _, err := deleteHostSCIMUserMappingFor(ctx, tx, hostID, ids.LinkedID); err != nil {
				return false, ctxerr.Wrap(ctx, err, "delete stale host SCIM user mapping for Entra join device mapping")
			}
		}
		return true, nil
	}

	mappingCurrent := len(existing) == 1 && existing[0].Email == upn
	linkCurrent := ids.LinkedID != nil && *ids.LinkedID == *ids.ScimUserID
	if mappingCurrent && linkCurrent {
		return false, nil
	}
	if tx == nil {
		return true, nil
	}
	if !mappingCurrent {
		if _, err := tx.ExecContext(ctx, delStmt, hostID, fleet.DeviceMappingEntraJoin); err != nil {
			return false, ctxerr.Wrap(ctx, err, "delete existing Entra join device mappings")
		}
		if _, err := tx.ExecContext(ctx, insStmt, upn, hostID, fleet.DeviceMappingEntraJoin); err != nil {
			return false, ctxerr.Wrap(ctx, err, "insert Entra join device mapping")
		}
	}
	if !linkCurrent {
		// Re-associate only on change: with clientFoundRows an unchanged upsert still
		// reports a match, which would resend IdP-variable profiles every refresh.
		if _, err := associateHostWithScimUser(ctx, tx, hostID, *ids.ScimUserID); err != nil {
			return false, ctxerr.Wrap(ctx, err, "associate host with scim user for Entra join device mapping")
		}
	}
	return true, nil
}

func (ds *Datastore) ReplaceHostBatteries(ctx context.Context, hid uint, mappings []*fleet.HostBattery) error {
	for _, m := range mappings {
		if hid != m.HostID {
			return ctxerr.Errorf(ctx, "host batteries mapping are not all for the provided host id %d, found %d", hid, m.HostID)
		}
	}

	// The following SQL statements assume a small number of batteries reported per host.
	// This is using the same pattern as ReplaceHostDeviceMapping.
	const (
		selStmt = `
      SELECT
        id,
        host_id,
        serial_number,
		cycle_count,
		health
      FROM
        host_batteries
      WHERE
        host_id = ?`

		delStmt = `
      DELETE FROM
        host_batteries
      WHERE
        id IN (?)`

		insStmt = `
      INSERT INTO
        host_batteries (host_id, serial_number, cycle_count, health)
      VALUES`
		insPart = ` (?, ?, ?, ?),`
	)

	keyFn := func(b *fleet.HostBattery) string {
		return b.SerialNumber + ":" + fmt.Sprint(b.CycleCount) + ":" + b.Health
	}

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Index the mappings by serial_number, to quickly check which ones
		// need to be deleted and inserted.
		toIns := make(map[string]*fleet.HostBattery)
		serials := make(map[string]struct{})
		for _, m := range mappings {
			if _, ok := serials[m.SerialNumber]; ok {
				// Ignore multiple rows with the same serial number
				// (e.g. in case of bugs in results reported by osquery).
				continue
			}
			toIns[keyFn(m)] = m
			serials[m.SerialNumber] = struct{}{}
		}

		var prevMappings []*fleet.HostBattery
		if err := sqlx.SelectContext(ctx, tx, &prevMappings, selStmt, hid); err != nil {
			return ctxerr.Wrap(ctx, err, "select previous host batteries")
		}

		var delIDs []uint
		for _, pm := range prevMappings {
			key := keyFn(pm)
			if _, ok := toIns[key]; ok {
				// already exists, no need to insert
				delete(toIns, key)
			} else {
				// does not exist anymore, must be deleted
				delIDs = append(delIDs, pm.ID)
			}
		}

		if len(delIDs) > 0 {
			stmt, args, err := sqlx.In(delStmt, delIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "prepare delete statement")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "delete host batteries")
			}
		}

		if len(toIns) > 0 {
			var args []interface{}
			for _, m := range toIns {
				args = append(args, hid, m.SerialNumber, m.CycleCount, m.Health)
			}
			stmt := insStmt + strings.TrimSuffix(strings.Repeat(insPart, len(toIns)), ",")
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "insert host batteries")
			}
		}
		return nil
	})
}

// decimal2Equal reports whether two float64 values are close enough to treat as equal
// for disk-space skip-if-unchanged checks. The tolerance is larger than the DECIMAL(10,2)
// rounding step on purpose: sub-10 MB (0.01 GB) fluctuations are noise we do not want to
// write to the primary on every host update interval.
func decimal2Equal(a, b float64) bool {
	const decimal2Tolerance = 0.01
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff < decimal2Tolerance
}

// float64PtrDecimal2Equal is the nil-aware counterpart to decimal2Equal.
func float64PtrDecimal2Equal(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return decimal2Equal(*a, *b)
}

func (ds *Datastore) updateOrInsert(ctx context.Context, updateQuery string, insertQuery string, args ...interface{}) error {
	res, err := ds.writer(ctx).ExecContext(ctx, updateQuery, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "update")
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return ctxerr.Wrap(ctx, err, "rows affected by update")
	}
	if affected == 0 {
		_, err = ds.writer(ctx).ExecContext(ctx, insertQuery, args...)
	}
	return ctxerr.Wrap(ctx, err, "insert")
}

func (ds *Datastore) SetOrUpdateMunkiInfo(ctx context.Context, hostID uint, version string, errors, warnings []string) error {
	// NOTE(mna): if we lose too many saves due to some errors, we could continue
	// processing even when part of the ingestion fails (e.g. process version if
	// issues fail or vice-versa, ignore issues that failed to be created, etc.).
	// Currently, taking a strict approach as a point that was mentioned in the
	// ticket was to care about data accuracy, so instead of allowing to save
	// only a subset of issues, we fail if we can't save the complete set.

	msgToID, err := ds.getOrInsertMunkiIssues(ctx, errors, warnings, fleet.DefaultMunkiIssuesBatchSize)
	if err != nil {
		return err
	}

	if err := ds.replaceHostMunkiIssues(ctx, hostID, msgToID); err != nil {
		return err
	}

	if version == "" {
		// Only update deleted_at if there wasn't any deleted at for this host
		updateQuery := `UPDATE host_munki_info SET deleted_at = NOW() WHERE host_id = ? AND deleted_at is NULL`
		_, err := ds.writer(ctx).ExecContext(ctx, updateQuery, hostID)
		if err != nil {
			return ctxerr.Wrap(ctx, err)
		}
		return nil
	}
	return ds.updateOrInsert(
		ctx,
		`UPDATE host_munki_info SET version = ?, deleted_at = NULL WHERE host_id = ?`,
		`INSERT INTO host_munki_info (version, host_id) VALUES (?, ?)`,
		version, hostID,
	)
}

func (ds *Datastore) replaceHostMunkiIssues(ctx context.Context, hostID uint, msgToID map[[2]string]uint) error {
	// This needs an efficient way to check if the batch of messages are the same
	// as existing ones, as this should be a common case (i.e. Munki does not run
	// *that* often, so it is likely that the host reports the same messages for
	// some time, or none at all). The approach is as follows:
	//
	// * Read a COUNT of new IDs (those to be saved) and a COUNT of old IDs
	//   (those to be removed) from the read replica.
	// * If COUNT(new) == len(newIDs) and COUNT(old) == 0, no write is required.
	// * If COUNT(old) > 0, delete those obsolete ids.
	// * If COUNT(new) < len(newIDs), insert those missing ids.
	//
	// In the best scenario, a single statement is executed on the read replica,
	// and in the worst case, 3 statements are executed, 2 on the primary.
	//
	// Of course this is racy, as the check is done in the replica and the write
	// is not transactional, but this is not an issue here as host-reported data
	// is eventually consistent in nature and that data is reported at regular
	// intervals.

	newIDs := make([]uint, 0, len(msgToID))
	for _, id := range msgToID {
		newIDs = append(newIDs, id)
	}

	const countStmt = `SELECT
    (SELECT COUNT(*) FROM host_munki_issues WHERE host_id = ? AND munki_issue_id IN (?)) as count_new,
    (SELECT COUNT(*) FROM host_munki_issues WHERE host_id = ? AND munki_issue_id NOT IN (?)) as count_old`

	var counts struct {
		CountNew int `db:"count_new"`
		CountOld int `db:"count_old"`
	}

	// required to get the old count if the new is empty
	idsForIN := newIDs
	if len(idsForIN) == 0 {
		// must have at least one for the IN/NOT IN to work, add an impossible one
		idsForIN = []uint{0}
	}
	stmt, args, err := sqlx.In(countStmt, hostID, idsForIN, hostID, idsForIN)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "prepare read host_munki_issues counts arguments")
	}
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &counts, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "read host_munki_issues counts")
	}
	if counts.CountNew == len(newIDs) && counts.CountOld == 0 {
		return nil
	}

	if counts.CountOld > 0 {
		// must delete those IDs
		const delStmt = `DELETE FROM host_munki_issues WHERE host_id = ? AND munki_issue_id NOT IN (?)`
		stmt, args, err := sqlx.In(delStmt, hostID, idsForIN)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "prepare delete host_munki_issues arguments")
		}
		if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "delete host_munki_issues")
		}
	}

	if counts.CountNew < len(newIDs) {
		// must insert missing IDs
		const (
			insStmt  = `INSERT INTO host_munki_issues (host_id, munki_issue_id) VALUES %s ON DUPLICATE KEY UPDATE host_id = host_id`
			stmtPart = `(?, ?),`
		)

		stmt := fmt.Sprintf(insStmt, strings.TrimSuffix(strings.Repeat(stmtPart, len(newIDs)), ","))
		args := make([]interface{}, 0, 2*len(newIDs))
		for _, id := range newIDs {
			args = append(args, hostID, id)
		}
		if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "insert host_munki_issues")
		}
	}

	return nil
}

const maxMunkiIssueNameLen = 255

func (ds *Datastore) getOrInsertMunkiIssues(ctx context.Context, errors, warnings []string, batchSize int) (msgToID map[[2]string]uint, err error) {
	for i, e := range errors {
		if n := utf8.RuneCountInString(e); n > maxMunkiIssueNameLen {
			runes := []rune(e)
			errors[i] = string(runes[:maxMunkiIssueNameLen])
		}
	}
	for i, w := range warnings {
		if n := utf8.RuneCountInString(w); n > maxMunkiIssueNameLen {
			runes := []rune(w)
			warnings[i] = string(runes[:maxMunkiIssueNameLen])
		}
	}

	// get list of unique messages+type to load ids and create if necessary
	msgToID = make(map[[2]string]uint, len(errors)+len(warnings))
	for _, e := range errors {
		msgToID[[2]string{e, "error"}] = 0
	}
	for _, w := range warnings {
		msgToID[[2]string{w, "warning"}] = 0
	}

	type munkiIssue struct {
		ID   uint   `db:"id"`
		Name string `db:"name"`
	}

	readIDs := func(q sqlx.QueryerContext, msgs [][2]string, typ string) error {
		const readStmt = `SELECT id, name FROM munki_issues WHERE issue_type = ? AND name IN (?)`

		names := make([]string, 0, len(msgs))
		for _, msg := range msgs {
			if msg[1] == typ {
				names = append(names, msg[0])
			}
		}

		for len(names) > 0 {
			batch := names
			if len(batch) > batchSize {
				batch = names[:batchSize]
			}
			names = names[len(batch):]

			var issues []*munkiIssue
			stmt, args, err := sqlx.In(readStmt, typ, batch)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "generate munki issues read batch statement")
			}
			if err := sqlx.SelectContext(ctx, q, &issues, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "read munki issues batch")
			}

			for _, issue := range issues {
				msgToID[[2]string{issue.Name, typ}] = issue.ID
			}
		}
		return nil
	}

	missingIDs := func() [][2]string {
		var missing [][2]string
		for msg, id := range msgToID {
			if id == 0 {
				missing = append(missing, msg)
			}
		}
		return missing
	}

	allMsgs := make([][2]string, 0, len(msgToID))
	for k := range msgToID {
		allMsgs = append(allMsgs, k)
	}

	// get the IDs for existing munki issues (from the read replica)
	if err := readIDs(ds.reader(ctx), allMsgs, "error"); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "load error message IDs from reader")
	}
	if err := readIDs(ds.reader(ctx), allMsgs, "warning"); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "load warning message IDs from reader")
	}

	// create any missing munki issues (using the primary)
	if missing := missingIDs(); len(missing) > 0 {
		const (
			// UPDATE issue_type = issue_type results in a no-op in mysql (https://stackoverflow.com/a/4596409/1094941)
			insStmt   = `INSERT INTO munki_issues (name, issue_type) VALUES %s ON DUPLICATE KEY UPDATE issue_type = issue_type`
			stmtParts = `(?, ?),`
		)

		msgsToReload := missing

		args := make([]interface{}, 0, batchSize*2)
		for len(missing) > 0 {
			batch := missing
			if len(batch) > batchSize {
				batch = missing[:batchSize]
			}
			missing = missing[len(batch):]

			args = args[:0]
			for _, msg := range batch {
				args = append(args, msg[0], msg[1])
			}
			stmt := fmt.Sprintf(insStmt, strings.TrimSuffix(strings.Repeat(stmtParts, len(batch)), ","))
			if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
				return nil, ctxerr.Wrap(ctx, err, "batch-insert munki issues")
			}
		}

		// load the IDs for the missing munki issues, from the primary as we just
		// inserted them
		if err := readIDs(ds.writer(ctx), msgsToReload, "error"); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "load error message IDs from writer")
		}
		if err := readIDs(ds.writer(ctx), msgsToReload, "warning"); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "load warning message IDs from writer")
		}
		if missing := missingIDs(); len(missing) > 0 {
			// some messages still have no IDs
			return nil, ctxerr.New(ctx, "found munki issues without id after batch-insert")
		}
	}

	return msgToID, nil
}

func (ds *Datastore) SetOrUpdateMDMData(
	ctx context.Context,
	hostID uint,
	isServer, enrolled bool,
	serverURL string,
	installedFromDep bool,
	name string,
	fleetEnrollmentRef string,
	personalType fleet.PersonalEnrollmentType,
) error {
	var mdmID *uint
	if serverURL != "" {
		id, err := ds.getOrInsertMDMSolution(ctx, serverURL, name)
		if err != nil {
			return err
		}
		mdmID = &id
	}

	return ds.updateOrInsert(
		ctx,
		`UPDATE host_mdm SET enrolled = ?, server_url = ?, installed_from_dep = ?, mdm_id = ?, is_server = ?, fleet_enroll_ref = ?, is_personal_enrollment = ?, personal_enrollment_type = ? WHERE host_id = ?`,
		`INSERT INTO host_mdm (enrolled, server_url, installed_from_dep, mdm_id, is_server, fleet_enroll_ref, is_personal_enrollment, personal_enrollment_type, host_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		enrolled, serverURL, installedFromDep, mdmID, isServer, fleetEnrollmentRef, personalType.IsPersonal(), personalType, hostID,
	)
}

func (ds *Datastore) GetHostMDMAppleEnrollmentPermissions(ctx context.Context, hostUUID string) (*fleet.HostMDMApplePermissions, error) {
	// Drive the lookup off host_mdm so we always learn the device's
	// is_personal_enrollment (the authoritative BYOD signal needed by SCEP/ACME
	// renewal to reconstruct the original ServerURL). The permissions row may
	// be missing if a transient write failure during the initial Authenticate
	// dropped it (the persist is non-fatal); in that case AccessRights falls
	// back to the narrowed bitmask for a personal enrollment and to the
	// unrestricted default (pre-feature behavior) otherwise.
	var p fleet.HostMDMApplePermissions
	err := sqlx.GetContext(ctx, ds.reader(ctx), &p,
		`SELECT
			h.uuid AS host_uuid,
			COALESCE(p.access_rights, IF(COALESCE(hm.is_personal_enrollment, 0) = 1, ?, ?)) AS access_rights,
			COALESCE(hm.is_personal_enrollment, 0) AS is_personal_enrollment
		 FROM hosts h
		 LEFT JOIN host_mdm hm ON hm.host_id = h.id
		 LEFT JOIN host_mdm_apple_enrollment_permissions p ON p.host_uuid = h.uuid
		 WHERE h.uuid = ?`, apple_mdm.AppleEnrollmentAccessRights(true), apple_mdm.MDMAccessRightAll, hostUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notFound("HostMDMAppleEnrollmentPermissions").WithName(hostUUID)
		}
		return nil, ctxerr.Wrap(ctx, err, "get host mdm apple enrollment permissions")
	}
	return &p, nil
}

func (ds *Datastore) SetHostMDMAppleEnrollmentPermissions(ctx context.Context, hostUUID string, accessRights int) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `
		INSERT INTO host_mdm_apple_enrollment_permissions (host_uuid, access_rights)
		VALUES (?, ?)
		ON DUPLICATE KEY UPDATE access_rights = VALUES(access_rights)
	`, hostUUID, accessRights)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "set host mdm apple enrollment permissions")
	}
	return nil
}

func (ds *Datastore) UpdateMDMData(
	ctx context.Context,
	hostID uint,
	enrolled bool,
) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `UPDATE host_mdm SET enrolled = ? WHERE host_id = ?`, enrolled, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "update host_mdm.enrolled")
	}
	return nil
}

func (ds *Datastore) UpdateMDMInstalledFromDEP(
	ctx context.Context,
	hostID uint,
	installedFromDEP bool,
) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `UPDATE host_mdm SET installed_from_dep = ? WHERE host_id = ?`, installedFromDEP, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "update host_mdm.installed_from_dep")
	}
	return nil
}

func maybeAssociateScimUserWithHostMDMIdP(
	ctx context.Context,
	tx sqlx.ExtContext,
	logger *slog.Logger,
	user *fleet.ScimUser,
) error {
	if user == nil {
		// Caller should ensure that user is not nil
		return ctxerr.New(ctx, "maybeAssociateScimUserWithHostMDMIdPAccount: user is nil")
	}

	// Try to find a host id with an MDM IdP account that matches the SCIM user.
	//
	// For matching, we'll use the following order of precedence (which should follow
	// the same the approach as scimUserByUserNameOrEmail):
	// - mia.username = scim_user.username
	// - mia.email = scim_user.username
	// - mia.email = scim_user.primary_email (this last one we don't actually productize -- we don't tell customers to sync the email fields of their users)

	var hostIDs []uint
	selectFmt := `
SELECT h.id
FROM hosts h
JOIN host_mdm_idp_accounts hmia ON h.uuid = hmia.host_uuid
JOIN mdm_idp_accounts mia ON hmia.account_uuid = mia.uuid
WHERE %s`

	// First, try to match by SCIM username.
	if user.UserName != "" {
		if err := sqlx.SelectContext(ctx, tx, &hostIDs, fmt.Sprintf(selectFmt, `mia.username = ?`), user.UserName); err != nil {
			return ctxerr.Wrap(ctx, err, "maybeAssociateScimUserWithHostMDMIdPAccount: match by username")
		}
		// If we didn't match MDM IpP username to SCIM username, try to match MDM IpP email to SCIM username
		if len(hostIDs) == 0 {
			if err := sqlx.SelectContext(ctx, tx, &hostIDs, fmt.Sprintf(selectFmt, `mia.email = ?`), user.UserName); err != nil {
				return ctxerr.Wrap(ctx, err, "maybeAssociateScimUserWithHostMDMIdPAccount: match email by username")
			}
		}
	}
	// Compute the SCIM user's primary email once for reuse across queries.
	var primaryEmail string
	for _, e := range user.Emails {
		if e.Primary != nil && *e.Primary {
			primaryEmail = e.Email
			break
		}
	}

	// If we don't have any matches yet, try to match by SCIM primary email.
	if len(hostIDs) == 0 && primaryEmail != "" {
		if err := sqlx.SelectContext(ctx, tx, &hostIDs, fmt.Sprintf(selectFmt, `mia.email = ?`), primaryEmail); err != nil {
			return ctxerr.Wrap(ctx, err, "maybeAssociateScimUserWithHostMDMIdPAccount: select host ids by primary email")
		}
	}

	// No match yet: fall back to rows written before the SCIM user existed. Entra join rows are left to the next detail refresh,
	// which writes the row and its link together: a link written here could outlive a row deleted concurrently, and that row is what
	// marks the link as device-reported. Use DISTINCT to avoid duplicates since host_emails has no uniqueness constraints.
	if len(hostIDs) == 0 {
		hostEmailSelectFmt := `SELECT DISTINCT he.host_id FROM host_emails he WHERE he.source IN (?) AND %s ORDER BY he.host_id`
		if user.UserName != "" {
			stmt, args, err := sqlx.In(fmt.Sprintf(hostEmailSelectFmt, `he.email = ?`), []string{fleet.DeviceMappingIDP}, user.UserName)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "maybeAssociateScimUserWithHostMDMIdPAccount: prepare match host_emails by username")
			}
			if err := sqlx.SelectContext(ctx, tx, &hostIDs, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "maybeAssociateScimUserWithHostMDMIdPAccount: match host_emails by username")
			}
		}
		if len(hostIDs) == 0 && primaryEmail != "" {
			stmt, args, err := sqlx.In(fmt.Sprintf(hostEmailSelectFmt, `he.email = ?`), []string{fleet.DeviceMappingIDP}, primaryEmail)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "maybeAssociateScimUserWithHostMDMIdPAccount: prepare match host_emails primary email")
			}
			if err := sqlx.SelectContext(ctx, tx, &hostIDs, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "maybeAssociateScimUserWithHostMDMIdPAccount: match host_emails primary email")
			}
		}
	}

	if len(hostIDs) == 0 {
		logger.DebugContext(ctx, "maybeAssociateScimUserWithHostMDMIdPAccount: no host ids found for scim user", "scim_user_id", user.ID)
		return nil
	}

	// A single IdP user can legitimately be associated with multiple hosts (e.g. a
	// laptop and a desktop belonging to the same person), so associate every matching
	// host rather than only the first one — otherwise only one host would receive the
	// user's IdP host vitals and profile updates. associateHostWithScimUser is keyed on
	// host_id (INSERT ... ON DUPLICATE KEY UPDATE) and handles its own profile resend,
	// so calling it once per host is safe.
	for _, hid := range hostIDs {
		if _, err := associateHostWithScimUser(ctx, tx, hid, user.ID); err != nil {
			return ctxerr.Wrapf(ctx, err, "maybeAssociateScimUserWithHostMDMIdPAccount: associate host %d with scim user", hid)
		}
	}

	return nil
}

// Given a host, attempt to associate with a SCIM user.
func (ds *Datastore) MaybeAssociateHostWithScimUser(ctx context.Context, hostID uint) error {
	// Check for an existing SCIM user association for the host.
	var existingSCIMUserID uint
	checkExistingSQL := `SELECT scim_user_id FROM host_scim_user WHERE host_id = ?`
	err := sqlx.GetContext(ctx, ds.reader(ctx), &existingSCIMUserID, checkExistingSQL, hostID)
	if err == nil {
		ds.logger.DebugContext(ctx, "MaybeAssociateHostWithScimUser: existing SCIM user association found for host", "host_id", hostID, "scim_user_id", existingSCIMUserID)
		// Existing SCIM user association found, nothing to do.
		// Bail early so that we don't trigger side-effects downstream like resending profiles.
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return ctxerr.Wrap(ctx, err, "MaybeAssociateHostWithScimUser: check existing SCIM user for host")
	}

	// Get any existing MDM IdP record for the host.
	getMDMIDPSQL := `
SELECT
    mdm_idp_accounts.uuid,
	mdm_idp_accounts.username,
	mdm_idp_accounts.email,
	mdm_idp_accounts.fullname
FROM
	mdm_idp_accounts
JOIN host_mdm_idp_accounts ON
	host_mdm_idp_accounts.account_uuid = mdm_idp_accounts.uuid
JOIN hosts ON
	hosts.uuid = host_mdm_idp_accounts.host_uuid
WHERE
	hosts.id = ?`

	var idpAccount fleet.MDMIdPAccount
	// Use writer since the host may have just been created.
	err = sqlx.GetContext(ctx, ds.writer(ctx), &idpAccount, getMDMIDPSQL, hostID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// No MDM IdP account for this host, nothing to do.
			ds.logger.DebugContext(ctx, "MaybeAssociateHostWithScimUser: no MDM IdP account found for host", "host_id", hostID)
			return nil
		}
		return ctxerr.Wrap(ctx, err, "MaybeAssociateHostWithScimUser: get MDM IdP account for host")
	}

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return maybeAssociateHostMDMIdPWithScimUser(ctx, tx, ds.logger, hostID, &idpAccount)
	})
}

// Given a host and a known MDM IdP account, attempt to find an existing SCIM user to associate it with.
func maybeAssociateHostMDMIdPWithScimUser(ctx context.Context, tx sqlx.ExtContext, logger *slog.Logger, hostID uint, idp *fleet.MDMIdPAccount) error {
	if idp == nil {
		// TODO: confirm desired behavior here
		logger.DebugContext(ctx, "maybeAssociateHostMDMIdPWithScimUser: MDM IdP account is nil, skipping association", "host_id", hostID)
		return nil
	}

	scimUser, err := scimUserByUserNameOrEmail(ctx, tx, logger, idp.Username, idp.Email)
	switch {
	case err != nil && !fleet.IsNotFound(err):
		return ctxerr.Wrap(ctx, err, "get scim user")
	case fleet.IsNotFound(err) || scimUser == nil:
		// There is no SCIM association possible at this time
		logger.DebugContext(ctx, "maybeAssociateHostMDMIdPWithScimUser: no SCIM user found for MDM IdP account", "host_id", hostID, "mdm_idp_username", idp.Username, "mdm_idp_email", idp.Email)
		return nil
	}

	_, err = associateHostWithScimUser(ctx, tx, hostID, scimUser.ID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "associate host with scim user")
	}
	logger.DebugContext(ctx, "maybeAssociateHostMDMIdPWithScimUser: associated host with SCIM user", "host_id", hostID, "scim_user_id", scimUser.ID)
	return nil
}

func (ds *Datastore) associateHostWithScimUser(ctx context.Context, hostID uint, scimUserID uint) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		_, err := associateHostWithScimUser(ctx, tx, hostID, scimUserID)
		return err
	})
}

func associateHostWithScimUser(ctx context.Context, tx sqlx.ExtContext, hostID uint, scimUserID uint) ([]fleet.ActivityTypeResentCertificate, error) {
	// On conflict with host_scim_user.PRIMARY (host_id), reassign the host to the current SCIM user.
	result, err := tx.ExecContext(
		ctx,
		`INSERT INTO host_scim_user (host_id, scim_user_id) VALUES (?, ?)
		 ON DUPLICATE KEY UPDATE scim_user_id = VALUES(scim_user_id)`,
		hostID, scimUserID,
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "insert into host_scim_user")
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "host_scim_user rows affected")
	}
	if rows == 0 {
		return nil, nil
	}
	// resend profiles that depend on the user now associated with that host
	//
	// TODO: discuss with victor, do we need to split up this resend operation in some cases (e.g.,
	// is it ok to trigger this during the initial DEP enrollment)?
	return triggerResendProfilesForIDPUserAddedToHost(ctx, tx, hostID, scimUserID)
}

// deleteHostSCIMUserMapping is a helper function to delete SCIM user mapping for a host
func deleteHostSCIMUserMapping(ctx context.Context, exec sqlx.ExtContext, hostID uint) ([]fleet.ActivityTypeResentCertificate, error) {
	return deleteHostSCIMUserMappingFor(ctx, exec, hostID, nil)
}

// deleteObservedHostSCIMUserMapping removes the host's current SCIM link, for callers that just deleted its Entra join row.
// The read locks the link: a plain read could return the transaction's older snapshot and miss a link the device re-pointed
// since, which would then survive without the row that marks it device-reported.
func deleteObservedHostSCIMUserMapping(ctx context.Context, exec sqlx.ExtContext, hostID uint) ([]fleet.ActivityTypeResentCertificate, error) {
	var scimUserID uint
	if err := sqlx.GetContext(ctx, exec, &scimUserID, `SELECT scim_user_id FROM host_scim_user WHERE host_id = ? FOR UPDATE`, hostID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "get host SCIM user mapping")
	}
	return deleteHostSCIMUserMappingFor(ctx, exec, hostID, &scimUserID)
}

// deleteHostSCIMUserMappingFor removes the host's SCIM link. With a non-nil scimUserID
// only a link to that user is removed, so one written concurrently by another path
// survives a stale-link cleanup.
func deleteHostSCIMUserMappingFor(ctx context.Context, exec sqlx.ExtContext, hostID uint, scimUserID *uint) ([]fleet.ActivityTypeResentCertificate, error) {
	stmt := `DELETE FROM host_scim_user WHERE host_id = ?`
	args := []any{hostID}
	if scimUserID != nil {
		stmt += ` AND scim_user_id = ?`
		args = append(args, *scimUserID)
	}
	result, err := exec.ExecContext(ctx, stmt, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "delete host SCIM user mapping")
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "delete host SCIM user mapping rows affected")
	}
	if rows == 0 {
		return nil, nil
	}

	vars := []fleet.FleetVarName{
		fleet.FleetVarHostEndUserIDPUsername,
		fleet.FleetVarHostEndUserIDPUsernameLocalPart,
		fleet.FleetVarHostEndUserIDPGroups,
		fleet.FleetVarHostEndUserIDPDepartment,
		fleet.FleetVarHostEndUserIDPFullname,
		fleet.FleetVarHostEndUserIDPExternalID,
	}
	resentCerts, err := selectCertTemplatesToResend(ctx, exec, []uint{hostID}, fleetVarNamesToDBVars(vars))
	if err != nil {
		return nil, err
	}
	if err := triggerResendProfilesUsingVariables(ctx, exec, []uint{hostID}, vars); err != nil {
		return nil, err
	}
	return resentCerts, nil
}

func (ds *Datastore) SetOrUpdateHostSCIMUserMapping(ctx context.Context, hostID uint, scimUserID uint) ([]fleet.ActivityTypeResentCertificate, error) {
	var resentCerts []fleet.ActivityTypeResentCertificate
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		resentCerts = nil
		if _, err := deleteHostSCIMUserMapping(ctx, tx, hostID); err != nil {
			return err
		}

		certs, err := associateHostWithScimUser(ctx, tx, hostID, scimUserID)
		if err != nil {
			return err
		}
		resentCerts = certs
		return nil
	})
	if err != nil {
		return nil, err
	}
	return resentCerts, nil
}

func (ds *Datastore) DeleteHostSCIMUserMapping(ctx context.Context, hostID uint) ([]fleet.ActivityTypeResentCertificate, error) {
	var resentCerts []fleet.ActivityTypeResentCertificate
	err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		var txErr error
		resentCerts, txErr = deleteHostSCIMUserMapping(ctx, tx, hostID)
		return txErr
	})
	if err != nil {
		return nil, err
	}
	return resentCerts, nil
}

func (ds *Datastore) GetHostEmails(ctx context.Context, hostUUID string, source string) ([]string, error) {
	stmt := `
	SELECT email
	FROM host_emails he
	JOIN hosts h ON h.id = he.host_id
	WHERE h.uuid = ? AND he.source = ?
	`
	var emails []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &emails, stmt, hostUUID, source); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select host emails")
	}
	return emails, nil
}

// SetOrUpdateHostDisksSpace sets the available gigs and percentage of the
// disks for the specified host.
func (ds *Datastore) SetOrUpdateHostDisksSpace(ctx context.Context, hostID uint, gigsAvailable, percentAvailable, gigsTotal float64, gigsAll *float64) error {
	// Skip the UPDATE entirely when stored values already match. At load-test scale these
	// calls fire on every host update interval, and most carry the same disk-space values
	// as the last ingest (used by Android, iPhones/iPads, and hosts where osquery runs).
	// Read from the replica on purpose. The goal is to avoid writer load, and in the worst
	// case (replica lag matching a stale value) the next ingest round will write through
	// once the replica catches up. We compare with a small tolerance to absorb sub-10 MB
	// fluctuations rather than using raw float64 equality.
	var current struct {
		GigsAvailable    float64  `db:"gigs_disk_space_available"`
		PercentAvailable float64  `db:"percent_disk_space_available"`
		GigsTotal        float64  `db:"gigs_total_disk_space"`
		GigsAll          *float64 `db:"gigs_all_disk_space"`
	}
	err := sqlx.GetContext(
		ctx, ds.reader(ctx), &current,
		`SELECT gigs_disk_space_available, percent_disk_space_available, gigs_total_disk_space, gigs_all_disk_space FROM host_disks WHERE host_id = ?`,
		hostID,
	)
	switch {
	case err == nil:
		if decimal2Equal(current.GigsAvailable, gigsAvailable) &&
			decimal2Equal(current.PercentAvailable, percentAvailable) &&
			decimal2Equal(current.GigsTotal, gigsTotal) &&
			float64PtrDecimal2Equal(current.GigsAll, gigsAll) {
			return nil
		}
	case !errors.Is(err, sql.ErrNoRows):
		return ctxerr.Wrap(ctx, err, "select host_disks")
	}
	return ds.updateOrInsert(
		ctx,
		`UPDATE host_disks SET gigs_disk_space_available = ?, percent_disk_space_available = ?, gigs_total_disk_space = ?, gigs_all_disk_space = ? WHERE host_id = ?`,
		`INSERT INTO host_disks (gigs_disk_space_available, percent_disk_space_available, gigs_total_disk_space, gigs_all_disk_space, host_id) VALUES (?, ?, ?, ?, ?)`,
		gigsAvailable, percentAvailable, gigsTotal, gigsAll, hostID,
	)
}

// SetOrUpdateHostDisksEncryption sets the host's flag indicating if the disk encryption is enabled. For Windows hosts,
// bitlockerProtectionStatus tracks whether BitLocker protection is active (0=off, 1=on) separately from whether the disk data is
// encrypted. Pass nil for non-Windows hosts (stored as NULL).
func (ds *Datastore) SetOrUpdateHostDisksEncryption(ctx context.Context, hostID uint, encrypted bool, bitlockerProtectionStatus *int) error {
	// updated_at is assigned explicitly because the column's ON UPDATE clause only fires when some value actually
	// changes, and the disk encryption status logic reads this timestamp to decide whether the host has reported since
	// the key was set.
	//
	// The recorded protection error is cleared in the same statement once it stops being true: either the host reports
	// protection back on, or it reports the volume is no longer encrypted, which makes "could not restore protection"
	// meaningless.
	_, err := ds.writer(ctx).ExecContext(
		ctx, `
		INSERT INTO host_disks (host_id, encrypted, bitlocker_protection_status)
		VALUES (?, ?, ?)
		ON DUPLICATE KEY UPDATE
			encrypted = VALUES(encrypted),
			bitlocker_protection_status = VALUES(bitlocker_protection_status),
			bitlocker_protection_error = IF((VALUES(bitlocker_protection_status) = ? AND NOT (bitlocker_boot_protector_set <=> 0)) OR NOT VALUES(encrypted), NULL, bitlocker_protection_error),
			bitlocker_protection_outcome = IF((VALUES(bitlocker_protection_status) = ? AND NOT (bitlocker_boot_protector_set <=> 0)) OR NOT VALUES(encrypted), NULL, bitlocker_protection_outcome),
			updated_at = CURRENT_TIMESTAMP(6)`,
		hostID, encrypted, bitlockerProtectionStatus, fleet.BitLockerProtectionStatusOn, fleet.BitLockerProtectionStatusOn,
	)
	return ctxerr.Wrap(ctx, err, "set or update host disks encryption")
}

// SetOrUpdateHostBitLockerProtectionOutcome records what the agent did about a volume that was encrypted but
// unprotected, and why, so the host's disk encryption detail can name what actually has to happen next.
func (ds *Datastore) SetOrUpdateHostBitLockerProtectionOutcome(
	ctx context.Context, hostID uint, outcome fleet.DiskEncryptionProtectionOutcome, protectionError string,
) error {
	var reason, recorded *string
	if outcome != fleet.DiskEncryptionProtectionRestored && strings.TrimSpace(protectionError) != "" {
		reason = &protectionError
		recorded = new(string(outcome))
	}
	return ds.updateOrInsert(
		ctx,
		`UPDATE host_disks SET bitlocker_protection_error = ?, bitlocker_protection_outcome = ? WHERE host_id = ?`,
		`INSERT INTO host_disks (bitlocker_protection_error, bitlocker_protection_outcome, host_id) VALUES (?, ?, ?)`,
		reason, recorded, hostID,
	)
}

// SetOrUpdateHostDiskBitLockerProtectors records whether the volume has a key protector that can release the volume master key
// at boot, and whether it has a TPM PIN protector.
func (ds *Datastore) SetOrUpdateHostDiskBitLockerProtectors(ctx context.Context, hostID uint, bootProtectorSet, tpmPINSet bool) error {
	return ds.updateOrInsert(
		ctx,
		`UPDATE host_disks SET bitlocker_boot_protector_set = ?, tpm_pin_set = ? WHERE host_id = ?`,
		`INSERT INTO host_disks (bitlocker_boot_protector_set, tpm_pin_set, host_id) VALUES (?, ?, ?)`,
		bootProtectorSet, tpmPINSet, hostID,
	)
}

func (ds *Datastore) SetOrUpdateHostOrbitInfo(
	ctx context.Context, hostID uint, version string, desktopVersion sql.NullString, scriptsEnabled sql.NullBool,
) error {
	// Skip the UPDATE when stored values already match. Orbit sends the same version/desktop_version/
	// scripts_enabled until the agent is upgraded, so at load-test scale most of these writes are
	// no-ops. Read from the replica on purpose — the goal is to avoid writer load, and if replica
	// lag briefly hides a real change the next osquery ingest will write through.
	var current struct {
		Version        string         `db:"version"`
		DesktopVersion sql.NullString `db:"desktop_version"`
		ScriptsEnabled sql.NullBool   `db:"scripts_enabled"`
	}
	err := sqlx.GetContext(
		ctx, ds.reader(ctx), &current,
		`SELECT version, desktop_version, scripts_enabled FROM host_orbit_info WHERE host_id = ?`,
		hostID,
	)
	switch {
	case err == nil:
		if current.Version == version &&
			current.DesktopVersion == desktopVersion &&
			current.ScriptsEnabled == scriptsEnabled {
			return nil
		}
	case !errors.Is(err, sql.ErrNoRows):
		return ctxerr.Wrap(ctx, err, "select host_orbit_info")
	}
	return ds.updateOrInsert(
		ctx,
		`UPDATE host_orbit_info SET version = ?, desktop_version = ?, scripts_enabled = ? WHERE host_id = ?`,
		`INSERT INTO host_orbit_info (version, desktop_version, scripts_enabled, host_id) VALUES (?, ?, ?, ?)`,
		version, desktopVersion, scriptsEnabled, hostID,
	)
}

func (ds *Datastore) GetHostOrbitInfo(ctx context.Context, hostID uint) (*fleet.HostOrbitInfo, error) {
	var orbit fleet.HostOrbitInfo
	err := sqlx.GetContext(
		ctx, ds.reader(ctx), &orbit, `
	SELECT
		version,
		desktop_version,
		scripts_enabled
	FROM
		host_orbit_info
	WHERE host_id = ?`, hostID,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("HostOrbitInfo").WithID(hostID))
		}
		return nil, ctxerr.Wrapf(ctx, err, "select host_orbit_info for host_id %d", hostID)
	}
	return &orbit, nil
}

func (ds *Datastore) getOrInsertMDMSolution(ctx context.Context, serverURL string, mdmName string) (mdmID uint, err error) {
	readStmt := &parameterizedStmt{
		Statement: `SELECT id FROM mobile_device_management_solutions WHERE name = ? AND server_url = ?`,
		Args:      []interface{}{mdmName, serverURL},
	}
	insStmt := &parameterizedStmt{
		Statement: `INSERT INTO mobile_device_management_solutions (name, server_url) VALUES (?, ?)`,
		Args:      []interface{}{mdmName, serverURL},
	}
	return ds.optimisticGetOrInsert(ctx, readStmt, insStmt)
}

// getOrInsertMDMSolutionDB is getOrInsertMDMSolution for use inside a transaction. An upsert would lock the solution
// row, shared by every host on that MDM, until the transaction commits. Reading via ds.reader would need a second
// primary connection while the transaction holds one when there's no replica, which can exhaust the pool.
func getOrInsertMDMSolutionDB(ctx context.Context, tx sqlx.ExtContext, serverURL string, mdmName string) (uint, error) {
	const selectStmt = `SELECT id FROM mobile_device_management_solutions WHERE name = ? AND server_url = ?`

	var id uint
	err := sqlx.GetContext(ctx, tx, &id, selectStmt, mdmName, serverURL)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, ctxerr.Wrap(ctx, err, "select mdm solution")
	}

	res, err := tx.ExecContext(ctx, `INSERT INTO mobile_device_management_solutions (name, server_url) VALUES (?, ?)`, mdmName, serverURL)
	if err == nil {
		insertedID, _ := res.LastInsertId()
		return uint(insertedID), nil //nolint:gosec // dismiss G115
	}
	if !IsDuplicate(err) {
		return 0, ctxerr.Wrap(ctx, err, "insert mdm solution")
	}

	// Another transaction committed the row after this one's snapshot was taken, so a plain SELECT can't see it; a
	// locking read returns the latest committed version.
	if err := sqlx.GetContext(ctx, tx, &id, selectStmt+` FOR SHARE`, mdmName, serverURL); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "select mdm solution after duplicate")
	}
	return id, nil
}

func (ds *Datastore) GetHostMunkiVersion(ctx context.Context, hostID uint) (string, error) {
	var version string
	err := sqlx.GetContext(ctx, ds.reader(ctx), &version, `SELECT version FROM host_munki_info WHERE deleted_at is NULL AND host_id = ?`, hostID)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", ctxerr.Wrap(ctx, notFound("MunkiInfo").WithID(hostID))
		}
		return "", ctxerr.Wrapf(ctx, err, "getting data from host_munki_info for host_id %d", hostID)
	}

	return version, nil
}

func (ds *Datastore) GetHostMDM(ctx context.Context, hostID uint) (*fleet.HostMDM, error) {
	var hmdm fleet.HostMDM
	// connected_to_fleet field mirrors IsHostConnectedToFleetMDM (and the connected_to_fleet condition in hostMDMSelect): the
	// host_mdm row must be enrolled and the platform-specific enrollment record must be active. NOTE: if you change any of these
	// conditions, also update IsHostConnectedToFleetMDM and the hostMDMSelect constant.
	err := sqlx.GetContext(ctx, ds.reader(ctx), &hmdm, `
		SELECT
			hm.host_id,
			hm.enrolled,
			hm.server_url,
			hm.installed_from_dep,
			hm.mdm_id,
			hm.is_personal_enrollment,
			hm.personal_enrollment_type,
			hm.managed_apple_id,
			COALESCE(hm.is_server, false) AS is_server,
			COALESCE(mdms.name, ?) AS name,
			hdep.assign_profile_response AS dep_profile_assign_status,
			CASE
				WHEN hm.enrolled = 1 AND h.platform = 'windows' THEN EXISTS (
					SELECT 1 FROM mdm_windows_enrollments mwe
					WHERE mwe.host_uuid = h.uuid
					AND mwe.device_state = '`+microsoft_mdm.MDMDeviceStateEnrolled+`'
				) AND `+hostIsWindowsMDMOwner+`
				WHEN hm.enrolled = 1 AND h.platform IN ('ios', 'ipados', 'tvos', 'darwin') THEN EXISTS (
					SELECT 1 FROM nano_enrollments ne
					WHERE ne.id = h.uuid
					AND ne.enabled = 1
					AND ne.type IN ('Device', 'User Enrollment (Device)')
				)
				WHEN hm.enrolled = 1 AND h.platform = 'android' THEN 1
				ELSE 0
			END AS connected_to_fleet
		FROM
			host_mdm hm
		LEFT OUTER JOIN
			hosts h
			ON h.id = hm.host_id
		LEFT OUTER JOIN
			mobile_device_management_solutions mdms
			ON hm.mdm_id = mdms.id
		LEFT OUTER JOIN
			host_dep_assignments hdep
			ON hdep.host_id = hm.host_id
		WHERE hm.host_id = ?`, fleet.UnknownMDMName, hostID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("HostMDMData").WithID(hostID))
		}
		return nil, ctxerr.Wrapf(ctx, err, "getting data from host_mdm for host_id %d", hostID)
	}
	return &hmdm, nil
}

func (ds *Datastore) GetHostManagedAppleID(ctx context.Context, hostID uint) (string, error) {
	var maid sql.NullString
	// Read from the primary: managed_apple_id is set during TokenUpdate and
	// consumed seconds later by the VPP user-provisioning flow, so replica lag
	// could otherwise yield a false "no Managed Apple ID" miss.
	err := sqlx.GetContext(ctx, ds.writer(ctx), &maid,
		`SELECT managed_apple_id FROM host_mdm WHERE host_id = ?`, hostID)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", ctxerr.Wrap(ctx, notFound("HostMDMData").WithID(hostID))
		}
		return "", ctxerr.Wrapf(ctx, err, "getting managed_apple_id from host_mdm for host_id %d", hostID)
	}
	return maid.String, nil
}

func (ds *Datastore) SetHostManagedAppleID(ctx context.Context, hostID uint, managedAppleID string) error {
	res, err := ds.writer(ctx).ExecContext(
		ctx,
		`UPDATE host_mdm SET managed_apple_id = ? WHERE host_id = ?`,
		managedAppleID, hostID,
	)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "setting managed_apple_id on host_mdm for host_id %d", hostID)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "checking managed_apple_id update result for host_id %d", hostID)
	}
	if rows == 0 {
		// A missing host_mdm row means the host hasn't checked in yet (or has
		// been unenrolled). Returning NotFound prevents silently dropping the
		// value — the caller should treat this as a retryable condition.
		return ctxerr.Wrap(ctx, notFound("HostMDMData").WithID(hostID))
	}
	return nil
}

func (ds *Datastore) GetHostMDMCheckinInfo(ctx context.Context, hostUUID string) (*fleet.HostMDMCheckinInfo, error) {
	var hmdm fleet.HostMDMCheckinInfo

	// use writer as it is used just after creation in some cases
	err := sqlx.GetContext(ctx, ds.writer(ctx), &hmdm, `
		SELECT
			h.id AS host_id,
			h.hardware_serial,
			COALESCE(hm.installed_from_dep, false) as installed_from_dep,
			hd.display_name,
			COALESCE(h.team_id, 0) as team_id,
			hda.host_id IS NOT NULL AND hda.deleted_at IS NULL as dep_assigned_to_fleet,
			h.node_key IS NOT NULL as osquery_enrolled,
			COALESCE(hm.enrolled = 1 AND hm.is_personal_enrollment = 0 AND mdms.name = ?, false) AS fleet_enrolled_corporate,
			EXISTS (SELECT 1 FROM nano_cert_auth_associations WHERE id = h.uuid AND renew_command_uuid IS NOT NULL) AS scep_renewal_in_progress,
			h.platform,
			hda.mdm_migration_deadline,
			hda.mdm_migration_completed,
			hda.mdm_migration_deadline IS NOT NULL AND hda.mdm_migration_completed IS NULL AS migration_in_progress
		FROM
			hosts h
		LEFT JOIN
			host_mdm hm
		ON h.id = hm.host_id
		LEFT JOIN
			mobile_device_management_solutions mdms
		ON hm.mdm_id = mdms.id
		LEFT JOIN
			host_display_names hd
		ON h.id = hd.host_id
		LEFT JOIN
			host_dep_assignments hda
		ON h.id = hda.host_id
		WHERE h.uuid = ? LIMIT 1`, fleet.WellKnownMDMFleet, hostUUID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("Host").WithMessage(fmt.Sprintf("with UUID: %s", hostUUID)))
		}
		return nil, ctxerr.Wrapf(ctx, err, "host mdm checkin info for host UUID %s", hostUUID)
	}
	return &hmdm, nil
}

func (ds *Datastore) GetMDMSolution(ctx context.Context, mdmID uint) (*fleet.MDMSolution, error) {
	var solution fleet.MDMSolution
	err := sqlx.GetContext(ctx, ds.reader(ctx), &solution, `
    SELECT
      id,
      name,
      server_url
    FROM
      mobile_device_management_solutions
    WHERE id = ?`, mdmID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMSolution").WithID(mdmID))
		}
		return nil, ctxerr.Wrapf(ctx, err, "select mobile_device_management_solutions for id %d", mdmID)
	}
	return &solution, nil
}

func (ds *Datastore) GetHostMunkiIssues(ctx context.Context, hostID uint) ([]*fleet.HostMunkiIssue, error) {
	var issues []*fleet.HostMunkiIssue
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &issues, `
    SELECT
      hmi.munki_issue_id,
      mi.name,
      mi.issue_type,
      hmi.created_at
	  FROM
      host_munki_issues hmi
    INNER JOIN
      munki_issues mi
    ON
      hmi.munki_issue_id = mi.id
    WHERE host_id = ?
`, hostID)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "select host_munki_issues for host_id %d", hostID)
	}
	return issues, nil
}

func (ds *Datastore) GetMunkiIssue(ctx context.Context, munkiIssueID uint) (*fleet.MunkiIssue, error) {
	var issue fleet.MunkiIssue
	err := sqlx.GetContext(ctx, ds.reader(ctx), &issue, `
    SELECT
      id,
      name,
      issue_type
    FROM
      munki_issues
    WHERE id = ?`, munkiIssueID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MunkiIssue").WithID(munkiIssueID))
		}
		return nil, ctxerr.Wrapf(ctx, err, "select munki_issues for id %d", munkiIssueID)
	}
	return &issue, nil
}

func (ds *Datastore) AggregatedMunkiVersion(ctx context.Context, teamID *uint) ([]fleet.AggregatedMunkiVersion, time.Time, error) {
	id := uint(0)
	globalStats := true

	if teamID != nil {
		globalStats = false
		id = *teamID
	}
	var versions []fleet.AggregatedMunkiVersion
	var versionsJson struct {
		JsonValue []byte    `db:"json_value"`
		UpdatedAt time.Time `db:"updated_at"`
	}
	err := sqlx.GetContext(
		ctx, ds.reader(ctx), &versionsJson,
		`SELECT json_value, updated_at FROM aggregated_stats WHERE id = ? AND global_stats = ? AND type = ?`,
		id, globalStats, aggregatedStatsTypeMunkiVersions,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			// not having stats is not an error
			return nil, time.Time{}, nil
		}
		return nil, time.Time{}, ctxerr.Wrap(ctx, err, "selecting munki versions")
	}
	if err := json.Unmarshal(versionsJson.JsonValue, &versions); err != nil {
		return nil, time.Time{}, ctxerr.Wrap(ctx, err, "unmarshaling munki versions")
	}
	return versions, versionsJson.UpdatedAt, nil
}

func (ds *Datastore) AggregatedMunkiIssues(ctx context.Context, teamID *uint) ([]fleet.AggregatedMunkiIssue, time.Time, error) {
	id := uint(0)
	globalStats := true

	if teamID != nil {
		globalStats = false
		id = *teamID
	}

	var result []fleet.AggregatedMunkiIssue
	var resultJSON struct {
		JsonValue []byte    `db:"json_value"`
		UpdatedAt time.Time `db:"updated_at"`
	}
	err := sqlx.GetContext(
		ctx, ds.reader(ctx), &resultJSON,
		`SELECT json_value, updated_at FROM aggregated_stats WHERE id = ? AND global_stats = ? AND type = ?`,
		id, globalStats, aggregatedStatsTypeMunkiIssues,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			// not having stats is not an error
			return nil, time.Time{}, nil
		}
		return nil, time.Time{}, ctxerr.Wrap(ctx, err, "selecting munki issues")
	}
	if err := json.Unmarshal(resultJSON.JsonValue, &result); err != nil {
		return nil, time.Time{}, ctxerr.Wrap(ctx, err, "unmarshaling munki issues")
	}
	return result, resultJSON.UpdatedAt, nil
}

func (ds *Datastore) AggregatedMDMStatus(ctx context.Context, teamID *uint, platform string) (fleet.AggregatedMDMStatus, time.Time, error) {
	id := uint(0)
	globalStats := true

	if teamID != nil {
		globalStats = false
		id = *teamID
	}

	var status fleet.AggregatedMDMStatus
	var statusJson struct {
		JsonValue []byte    `db:"json_value"`
		UpdatedAt time.Time `db:"updated_at"`
	}
	err := sqlx.GetContext(
		ctx, ds.reader(ctx), &statusJson,
		`select json_value, updated_at from aggregated_stats where id = ? and global_stats = ? and type = ?`,
		id, globalStats, platformKey(aggregatedStatsTypeMDMStatusPartial, platform),
	)
	if err != nil {
		if err == sql.ErrNoRows {
			// not having stats is not an error
			return fleet.AggregatedMDMStatus{}, time.Time{}, nil
		}
		return fleet.AggregatedMDMStatus{}, time.Time{}, ctxerr.Wrap(ctx, err, "selecting mdm status")
	}
	if err := json.Unmarshal(statusJson.JsonValue, &status); err != nil {
		return fleet.AggregatedMDMStatus{}, time.Time{}, ctxerr.Wrap(ctx, err, "unmarshaling mdm status")
	}
	return status, statusJson.UpdatedAt, nil
}

func platformKey(key fleet.AggregatedStatsType, platform string) fleet.AggregatedStatsType {
	if platform == "" {
		return key
	}
	return key + "_" + fleet.AggregatedStatsType(platform)
}

func (ds *Datastore) AggregatedMDMSolutions(ctx context.Context, teamID *uint, platform string) ([]fleet.AggregatedMDMSolutions, time.Time, error) {
	id := uint(0)
	globalStats := true

	if teamID != nil {
		globalStats = false
		id = *teamID
	}

	var result []fleet.AggregatedMDMSolutions
	var resultJSON struct {
		JsonValue []byte    `db:"json_value"`
		UpdatedAt time.Time `db:"updated_at"`
	}
	err := sqlx.GetContext(
		ctx, ds.reader(ctx), &resultJSON,
		`SELECT json_value, updated_at FROM aggregated_stats WHERE id = ? AND global_stats = ? AND type = ?`,
		id, globalStats, platformKey(aggregatedStatsTypeMDMSolutionsPartial, platform),
	)
	if err != nil {
		if err == sql.ErrNoRows {
			// not having stats is not an error
			return nil, time.Time{}, nil
		}
		return nil, time.Time{}, ctxerr.Wrap(ctx, err, "selecting mdm solutions")
	}
	if err := json.Unmarshal(resultJSON.JsonValue, &result); err != nil {
		return nil, time.Time{}, ctxerr.Wrap(ctx, err, "unmarshaling mdm solutions")
	}
	return result, resultJSON.UpdatedAt, nil
}

func (ds *Datastore) GenerateAggregatedMunkiAndMDM(ctx context.Context) error {
	var (
		platforms = []string{"", "darwin", "windows", "ios", "ipados", "tvos", "android"}
		teamIDs   []uint
	)

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &teamIDs, `SELECT id FROM teams`); err != nil {
		return ctxerr.Wrap(ctx, err, "list teams")
	}

	// generate stats per team, append team id "0" to generate for "no team"
	teamIDs = append(teamIDs, 0)
	for _, teamID := range teamIDs {
		if err := ds.generateAggregatedMunkiVersion(ctx, &teamID); err != nil {
			return ctxerr.Wrap(ctx, err, "generating aggregated munki version")
		}
		if err := ds.generateAggregatedMunkiIssues(ctx, &teamID); err != nil {
			return ctxerr.Wrap(ctx, err, "generating aggregated munki issues")
		}
		for _, platform := range platforms {
			if err := ds.generateAggregatedMDMStatus(ctx, &teamID, platform); err != nil {
				return ctxerr.Wrap(ctx, err, "generating aggregated mdm status")
			}
			if err := ds.generateAggregatedMDMSolutions(ctx, &teamID, platform); err != nil {
				return ctxerr.Wrap(ctx, err, "generating aggregated mdm solutions")
			}
		}
	}

	// generate global stats, for "all teams"
	if err := ds.generateAggregatedMunkiVersion(ctx, nil); err != nil {
		return ctxerr.Wrap(ctx, err, "generating aggregated munki version")
	}
	if err := ds.generateAggregatedMunkiIssues(ctx, nil); err != nil {
		return ctxerr.Wrap(ctx, err, "generating aggregated munki issues")
	}
	for _, platform := range platforms {
		if err := ds.generateAggregatedMDMStatus(ctx, nil, platform); err != nil {
			return ctxerr.Wrap(ctx, err, "generating aggregated mdm status")
		}
		if err := ds.generateAggregatedMDMSolutions(ctx, nil, platform); err != nil {
			return ctxerr.Wrap(ctx, err, "generating aggregated mdm solutions")
		}
	}
	return nil
}

func (ds *Datastore) generateAggregatedMunkiVersion(ctx context.Context, teamID *uint) error {
	id := uint(0)
	globalStats := true

	var versions []fleet.AggregatedMunkiVersion
	query := `SELECT count(*) as hosts_count, hm.version FROM host_munki_info hm`
	args := []interface{}{}
	if teamID != nil {
		globalStats = false
		id = *teamID

		if *teamID > 0 {
			args = append(args, *teamID)
			query += ` JOIN hosts h ON (h.id = hm.host_id) WHERE h.team_id = ? AND `
		} else {
			query += ` JOIN hosts h ON (h.id = hm.host_id) WHERE h.team_id IS NULL AND `
		}
	} else {
		query += `  WHERE `
	}
	query += ` hm.deleted_at IS NULL GROUP BY hm.version`
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &versions, query, args...)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "getting aggregated data from host_munki")
	}
	versionsJson, err := json.Marshal(versions)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "marshaling stats")
	}

	_, err = ds.writer(ctx).ExecContext(
		ctx,
		`
INSERT INTO aggregated_stats (id, global_stats, type, json_value)
VALUES (?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    json_value = VALUES(json_value),
    updated_at = CURRENT_TIMESTAMP
`,
		id, globalStats, aggregatedStatsTypeMunkiVersions, versionsJson,
	)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "inserting stats for munki_versions id %d", id)
	}
	return nil
}

func (ds *Datastore) generateAggregatedMunkiIssues(ctx context.Context, teamID *uint) error {
	id := uint(0)
	globalStats := true

	var issues []fleet.AggregatedMunkiIssue
	query := `
  SELECT
    COUNT(*) as hosts_count,
    hmi.munki_issue_id as id,
		mi.name,
		mi.issue_type
  FROM
    host_munki_issues hmi
  INNER JOIN
    munki_issues mi
  ON
    hmi.munki_issue_id = mi.id
`
	args := []interface{}{}
	if teamID != nil {
		globalStats = false
		id = *teamID

		if *teamID > 0 {
			args = append(args, *teamID)
			query += ` JOIN hosts h ON (h.id = hmi.host_id) WHERE h.team_id = ? `
		} else {
			query += ` JOIN hosts h ON (h.id = hmi.host_id) WHERE h.team_id IS NULL `
		}
	}
	query += `GROUP BY hmi.munki_issue_id, mi.name, mi.issue_type`

	err := sqlx.SelectContext(ctx, ds.reader(ctx), &issues, query, args...)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "getting aggregated data from host_munki_issues")
	}

	issuesJSON, err := json.Marshal(issues)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "marshaling stats")
	}

	_, err = ds.writer(ctx).ExecContext(ctx, `
INSERT INTO aggregated_stats (id, global_stats, type, json_value)
VALUES (?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    json_value = VALUES(json_value),
    updated_at = CURRENT_TIMESTAMP
`, id, globalStats, aggregatedStatsTypeMunkiIssues, issuesJSON)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "inserting stats for munki_issues id %d", id)
	}
	return nil
}

func (ds *Datastore) generateAggregatedMDMStatus(ctx context.Context, teamID *uint, platform string) error {
	var (
		id          = uint(0)
		globalStats = true
		status      fleet.AggregatedMDMStatus
	)
	// NOTE: ds.UpdateHostTablesOnMDMUnenroll sets installed_from_dep = 0 so DEP hosts are not counted as pending after unenrollment
	query := `SELECT
				COUNT(DISTINCT host_id) as hosts_count,
				COALESCE(SUM(CASE WHEN NOT enrolled AND NOT installed_from_dep THEN 1 ELSE 0 END), 0) as unenrolled_hosts_count,
				COALESCE(SUM(CASE WHEN NOT enrolled AND installed_from_dep THEN 1 ELSE 0 END), 0) as pending_hosts_count,
				COALESCE(SUM(CASE WHEN enrolled AND installed_from_dep THEN 1 ELSE 0 END), 0) as enrolled_automated_hosts_count,
				COALESCE(SUM(CASE WHEN enrolled AND NOT installed_from_dep AND NOT is_personal_enrollment THEN 1 ELSE 0 END), 0) as enrolled_manual_hosts_count,
				COALESCE(SUM(CASE WHEN enrolled AND NOT installed_from_dep AND is_personal_enrollment
					AND (personal_enrollment_type IS NULL OR personal_enrollment_type != 'manual_profile') THEN 1 ELSE 0 END), 0) as enrolled_personal_hosts_count,
				COALESCE(SUM(CASE WHEN enrolled AND NOT installed_from_dep AND is_personal_enrollment
					AND personal_enrollment_type = 'manual_profile' THEN 1 ELSE 0 END), 0) as enrolled_manual_personal_hosts_count
			 FROM host_mdm hm
       	`
	args := []interface{}{}
	if teamID != nil || platform != "" {
		query += ` JOIN hosts h ON (h.id = hm.host_id) `
	}
	query += ` WHERE NOT COALESCE(hm.is_server, false) `
	if teamID != nil {
		globalStats = false
		id = *teamID

		if *teamID > 0 {
			args = append(args, *teamID)
			query += ` AND h.team_id = ? `
		} else {
			query += ` AND h.team_id IS NULL `
		}
	}
	if platform != "" {
		args = append(args, platform)
		query += " AND h.platform = ? "
	}
	err := sqlx.GetContext(ctx, ds.reader(ctx), &status, query, args...)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "getting aggregated data from host_mdm")
	}

	statusJson, err := json.Marshal(status)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "marshaling stats")
	}

	_, err = ds.writer(ctx).ExecContext(
		ctx,
		`
INSERT INTO aggregated_stats (id, global_stats, type, json_value)
VALUES (?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    json_value = VALUES(json_value),
    updated_at = CURRENT_TIMESTAMP
`,
		id, globalStats, platformKey(aggregatedStatsTypeMDMStatusPartial, platform), statusJson,
	)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "inserting stats for mdm_status id %d", id)
	}
	return nil
}

func (ds *Datastore) generateAggregatedMDMSolutions(ctx context.Context, teamID *uint, platform string) error {
	var (
		id          = uint(0)
		globalStats = true
		results     []fleet.AggregatedMDMSolutions
		whereAnd    = "WHERE"
	)
	query := `SELECT
				mdms.id,
				mdms.server_url,
				mdms.name,
				COUNT(DISTINCT hm.host_id) as hosts_count
			 FROM mobile_device_management_solutions mdms
			 INNER JOIN host_mdm hm
			 ON hm.mdm_id = mdms.id
			 AND NOT COALESCE(hm.is_server, false)
`
	args := []interface{}{}
	if teamID != nil || platform != "" {
		query += ` JOIN hosts h ON (h.id = hm.host_id) `
	}
	if teamID != nil {
		globalStats = false
		id = *teamID

		if *teamID > 0 {
			args = append(args, *teamID)
			query += ` WHERE h.team_id = ? `
		} else {
			query += ` WHERE h.team_id IS NULL `
		}
		whereAnd = "AND"
	}
	if platform != "" {
		args = append(args, platform)
		query += whereAnd + ` h.platform = ? `
	}
	query += ` GROUP BY id, server_url, name`
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, query, args...)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "getting aggregated data from host_mdm")
	}

	resultsJSON, err := json.Marshal(results)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "marshaling stats")
	}

	_, err = ds.writer(ctx).ExecContext(
		ctx,
		`
INSERT INTO aggregated_stats (id, global_stats, type, json_value)
VALUES (?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    json_value = VALUES(json_value),
    updated_at = CURRENT_TIMESTAMP
`,
		id, globalStats, platformKey(aggregatedStatsTypeMDMSolutionsPartial, platform), resultsJSON,
	)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "inserting stats for mdm_solutions id %d", id)
	}
	return nil
}

// HostLite will load the primary data of the host with the given id.
// We define "primary data" as all host information except the
// details (like cpu, memory, gigs_disk_space_available, etc.).
//
// If the host doesn't exist, a NotFoundError is returned.
func (ds *Datastore) HostLite(ctx context.Context, id uint) (*fleet.Host, error) {
	query, args, err := dialect.From(goqu.I("hosts")).Select(
		"id",
		"created_at",
		"updated_at",
		"osquery_host_id",
		"node_key",
		"hostname",
		"uuid",
		"hardware_serial",
		"hardware_model",
		"computer_name",
		"platform",
		"os_version",
		"team_id",
		"distributed_interval",
		"logger_tls_period",
		"config_tls_refresh",
		"detail_updated_at",
		"label_updated_at",
		"last_enrolled_at",
		"policy_updated_at",
		"refetch_requested",
		"refetch_critical_queries_until",
	).Where(goqu.I("id").Eq(id)).ToSQL()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "sql build")
	}
	var host fleet.Host
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &host, query, args...); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("Host").WithID(id))
		}
		return nil, ctxerr.Wrapf(ctx, err, "load host %d", id)
	}
	return &host, nil
}

// UpdateHostOsqueryIntervals updates the osquery intervals of a host.
func (ds *Datastore) UpdateHostOsqueryIntervals(ctx context.Context, id uint, intervals fleet.HostOsqueryIntervals) error {
	sqlStatement := `
		UPDATE hosts SET
			distributed_interval = ?,
			config_tls_refresh = ?,
			logger_tls_period = ?
		WHERE id = ?
	`
	_, err := ds.writer(ctx).ExecContext(
		ctx, sqlStatement,
		intervals.DistributedInterval,
		intervals.ConfigTLSRefresh,
		intervals.LoggerTLSPeriod,
		id,
	)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "update host %d osquery intervals", id)
	}
	return nil
}

// UpdateHostRefetchRequested updates a host's refetch requested field.
func (ds *Datastore) UpdateHostRefetchRequested(ctx context.Context, id uint, value bool) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return updateHostRefetchRequestedDB(ctx, tx, id, value)
	})
}

func updateHostRefetchRequestedDB(ctx context.Context, tx sqlx.ExtContext, id uint, value bool) error {
	sqlStatement := `UPDATE hosts SET refetch_requested = ? WHERE id = ?`
	_, err := tx.ExecContext(ctx, sqlStatement, value, id)
	return ctxerr.Wrapf(ctx, err, "update host %d refetch_requested", id)
}

// ExtendHostOrbitDebugUntil writes `until` only when it is later than the
// current value (or NULL). The conditional WHERE makes the call idempotent
// and prevents lost-update races shortening a longer override.
func (ds *Datastore) ExtendHostOrbitDebugUntil(ctx context.Context, id uint, until time.Time) error {
	const stmt = `
		UPDATE hosts
		SET orbit_debug_until = ?
		WHERE id = ? AND (orbit_debug_until IS NULL OR orbit_debug_until < ?)`
	_, err := ds.writer(ctx).ExecContext(ctx, stmt, until, id, until)
	return ctxerr.Wrapf(ctx, err, "extend host %d orbit_debug_until", id)
}

// UpdateHostRefetchCriticalQueriesUntil updates a host's refetch critical queries until field.
func (ds *Datastore) UpdateHostRefetchCriticalQueriesUntil(ctx context.Context, id uint, until *time.Time) error {
	debugLogs := []any{"host_id", id}
	if until != nil {
		debugLogs = append(debugLogs, "until", until.Format(time.RFC3339))
	}
	ds.logger.DebugContext(ctx, "update refetch_critical_queries_until", debugLogs...)

	sqlStatement := `UPDATE hosts SET refetch_critical_queries_until = ? WHERE id = ?`
	_, err := ds.writer(ctx).ExecContext(ctx, sqlStatement, until, id)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "update host %d refetch_critical_queries_until", id)
	}
	return nil
}

// UpdateHost updates most columns of the `hosts` table.
// It also updates host display-name information in `host_display_names`;
// other additional host information is ignored.
//
// UpdateHost deliberately does NOT write `team_id`. Team membership is an administrative
// assignment managed by AddHostsToTeam / AddHostsToTeamByFilter / GitOps / the
// enroll-secret path (EnrollOsquery / EnrollOrbit). Writing team_id here would
// re-open a lost-update race where a stale in-memory host struct (loaded before a
// concurrent transfer) silently clobbers the admin's assignment. See #44071.
func (ds *Datastore) UpdateHost(ctx context.Context, host *fleet.Host) error {
	if host.OrbitNodeKey == nil || *host.OrbitNodeKey == "" {
		// iOS/iPadOS/tvOS hosts currently do not use/set orbit_node_key.
		if !fleet.IsAppleMDMOnlyPlatform(host.Platform) {
			ds.logger.DebugContext(ctx, "missing orbit_node_key to update host",
				"host_id", host.ID, "node_key", host.NodeKey, "orbit_node_key", host.OrbitNodeKey)
		}
	}

	sqlStatement := `
		UPDATE hosts SET
			detail_updated_at = ?,
			label_updated_at = ?,
			policy_updated_at = ?,
			node_key = ?,
			hostname = ?,
			uuid = ?,
			platform = ?,
			osquery_version = ?,
			os_version = ?,
			uptime = ?,
			memory = ?,
			cpu_type = ?,
			cpu_subtype = ?,
			cpu_brand = ?,
			cpu_physical_cores = ?,
			hardware_vendor = ?,
			hardware_model = ?,
			hardware_version = ?,
			hardware_serial = ?,
			computer_name = ?,
			build = ?,
			platform_like = ?,
			code_name = ?,
			cpu_logical_cores = ?,
			distributed_interval = ?,
			config_tls_refresh = ?,
			logger_tls_period = ?,
			primary_ip = ?,
			primary_mac = ?,
			public_ip = ?,
			refetch_requested = ?,
			orbit_node_key = ?,
			refetch_critical_queries_until = ?,
			last_restarted_at = COALESCE(?, last_restarted_at),
			timezone = ?
		WHERE id = ? AND (uuid = ? OR uuid = '')
	`

	lastRestartedAt := &host.LastRestartedAt
	if host.LastRestartedAt.IsZero() {
		lastRestartedAt = nil
	}

	return ds.withRetryTxx(
		ctx, func(tx sqlx.ExtContext) error {
			_, err := tx.ExecContext(
				ctx, sqlStatement,
				host.DetailUpdatedAt,
				host.LabelUpdatedAt,
				host.PolicyUpdatedAt,
				host.NodeKey,
				host.Hostname,
				host.UUID,
				host.Platform,
				host.OsqueryVersion,
				host.OSVersion,
				host.Uptime,
				host.Memory,
				host.CPUType,
				host.CPUSubtype,
				host.CPUBrand,
				host.CPUPhysicalCores,
				host.HardwareVendor,
				host.HardwareModel,
				host.HardwareVersion,
				host.HardwareSerial,
				host.ComputerName,
				host.Build,
				host.PlatformLike,
				host.CodeName,
				host.CPULogicalCores,
				host.DistributedInterval,
				host.ConfigTLSRefresh,
				host.LoggerTLSPeriod,
				host.PrimaryIP,
				host.PrimaryMac,
				host.PublicIP,
				host.RefetchRequested,
				host.OrbitNodeKey,
				host.RefetchCriticalQueriesUntil,
				lastRestartedAt,
				host.TimeZone,
				host.ID,
				// A host that got another UUID since it was loaded, as when an Apple MDM device takes it from an agent,
				// isn't saved, or a stale copy would bring back the agent's UUID and node keys.
				host.UUID,
			)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "save host with id %d", host.ID)
			}
			_, err = tx.ExecContext(
				ctx, `
			UPDATE host_display_names hdn JOIN hosts h ON h.id = hdn.host_id
			SET hdn.display_name = ?
			WHERE hdn.host_id = ? AND h.uuid = ?`,
				host.DisplayName(),
				host.ID,
				host.UUID,
			)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "update host_display_names for host id %d", host.ID)
			}
			return nil
		},
	)
}

func (ds *Datastore) OSVersion(ctx context.Context, osVersionID uint, teamFilter *fleet.TeamFilter) (
	*fleet.OSVersion, *time.Time, error,
) {
	counts, updatedAt, err := ds.executeOSVersionQuery(ctx, teamFilter)
	if err != nil {
		return nil, nil, err
	}

	// filter by os version id
	var filtered []fleet.OSVersion
	for _, os := range counts {
		if os.OSVersionID == osVersionID {
			filtered = append(filtered, os)
		}
	}

	if len(filtered) == 0 {
		return nil, nil, ctxerr.Wrap(ctx, notFound("OSVersion"))
	}

	// aggregate counts by name and version
	var count int
	for _, os := range filtered {
		count += os.HostsCount
	}

	return &fleet.OSVersion{
		HostsCount:  count,
		OSVersionID: osVersionID,
		Name:        filtered[0].Name,
		NameOnly:    filtered[0].NameOnly,
		Version:     filtered[0].Version,
		Platform:    filtered[0].Platform,
	}, &updatedAt, nil
}

// OSVersions gets the aggregated os version host counts. Records with the same name and version are combined into one count (e.g.,
// counts for the same macOS version on x86_64 and arm64 architectures are counted together.
// Results can be filtered using the following optional criteria: team id, platform, or name and
// version. Name cannot be used without version, and conversely, version cannot be used without name.
func (ds *Datastore) OSVersions(
	ctx context.Context, teamFilter *fleet.TeamFilter, platform *string, name *string, version *string,
) (*fleet.OSVersions, error) {
	if name != nil && version == nil {
		return nil, errors.New("invalid usage: cannot filter by name without version")
	}
	if name == nil && version != nil {
		return nil, errors.New("invalid usage: cannot filter by version without name")
	}

	counts, updatedAt, err := ds.executeOSVersionQuery(ctx, teamFilter)
	if err != nil {
		return nil, err
	}

	res := &fleet.OSVersions{
		CountsUpdatedAt: updatedAt,
		OSVersions:      []fleet.OSVersion{},
	}

	// filter by platform, name, and version
	var inventoryNames []string
	if name != nil {
		inventoryNames = fleet.InventoryOSNames(*name)
	}
	// Ignores case, like the os_name hosts filter (a SQL comparison on a case-insensitive column).
	matchesName := func(nameOnly string) bool {
		return slices.ContainsFunc(inventoryNames, func(n string) bool { return strings.EqualFold(n, nameOnly) })
	}
	var filtered []fleet.OSVersion
	for _, os := range counts {
		if (platform == nil || *platform == os.Platform || (*platform == "linux" && fleet.IsLinux(os.Platform))) && (name == nil || version == nil || (matchesName(os.NameOnly) && *version == os.Version)) {
			filtered = append(filtered, os)
		}
	}
	counts = filtered

	// aggregate counts by name and version
	byNameVers := make(map[string]fleet.OSVersion)
	for _, os := range counts {
		key := fmt.Sprintf("%s %s", os.NameOnly, os.Version)
		val, ok := byNameVers[key]
		if !ok {
			// omit os id
			byNameVers[key] = fleet.OSVersion{Name: os.Name, NameOnly: os.NameOnly, Version: os.Version, Platform: os.Platform, HostsCount: os.HostsCount, OSVersionID: os.OSVersionID}
		} else {
			newVal := val
			newVal.HostsCount += os.HostsCount
			byNameVers[key] = newVal
		}
	}

	for _, os := range byNameVers {
		res.OSVersions = append(res.OSVersions, os)
	}

	// Sort by os versions. We can't control the order when using json_arrayagg
	// See https://dev.mysql.com/doc/refman/5.7/en/aggregate-functions.html#function_json-arrayagg.
	sort.Slice(res.OSVersions, func(i, j int) bool { return res.OSVersions[i].Name < res.OSVersions[j].Name })

	return res, nil
}

// executeOSVersionQuery returns the stored OS version counts the filter allows, along with when the
// oldest of them was updated.
func (ds *Datastore) executeOSVersionQuery(ctx context.Context, teamFilter *fleet.TeamFilter) (
	[]fleet.OSVersion, time.Time, error,
) {
	query := `
    SELECT
        json_value,
        updated_at
    FROM aggregated_stats
    WHERE type = ?
    `
	args := []interface{}{aggregatedStatsTypeOSVersions}
	switch {
	case teamFilter != nil && teamFilter.TeamID != nil:
		// Aggregated stats for os versions are stored by team id with 0 representing
		// no team or the all teams if global_stats is true.
		query += " AND id = ? AND global_stats = ?"
		args = append(args, *teamFilter.TeamID, false)
	case teamFilter != nil:
		query += " AND " + ds.whereFilterGlobalOrTeamIDByTeamsWithSqlFilter(
			*teamFilter, "global_stats = 1 AND id = 0", "global_stats = 0 AND id",
		)
	default:
		query += " AND id = ? AND global_stats = ?"
		args = append(args, 0, true)
	}
	// A user with several teams and no global role matches one row per team.
	var rows []struct {
		JSONValue *json.RawMessage `db:"json_value"`
		UpdatedAt time.Time        `db:"updated_at"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, query, args...); err != nil {
		return nil, time.Time{}, err
	}
	if len(rows) == 0 {
		return nil, time.Time{}, ctxerr.Wrap(ctx, notFound("OSVersion"))
	}

	var counts []fleet.OSVersion
	updatedAt := rows[0].UpdatedAt
	for _, row := range rows {
		versions, err := ds.unmarshalOSVersions(row.JSONValue)
		if err != nil {
			return nil, time.Time{}, ctxerr.Wrap(ctx, err)
		}
		counts = append(counts, versions...)
		if row.UpdatedAt.Before(updatedAt) {
			updatedAt = row.UpdatedAt
		}
	}
	return counts, updatedAt, nil
}

// storedOSVersion is an OS version entry as aggregated_stats stores it. Its keys are not the API's, so rows written
// before the API renamed them still read correctly after an upgrade, until the next aggregation rewrites them.
type storedOSVersion struct {
	ID          uint   `json:"id,omitempty"`
	OSVersionID uint   `json:"os_version_id"`
	HostsCount  int    `json:"hosts_count"`
	Name        string `json:"name"`
	NameOnly    string `json:"name_only"`
	Version     string `json:"version"`
	Platform    string `json:"platform"`
}

func (ds *Datastore) unmarshalOSVersions(jsonValue *json.RawMessage) ([]fleet.OSVersion, error) {
	var stored []storedOSVersion
	if jsonValue != nil {
		if err := json.Unmarshal(*jsonValue, &stored); err != nil {
			return nil, err
		}
	}
	versions := make([]fleet.OSVersion, 0, len(stored))
	for _, s := range stored {
		platform := s.Platform
		// Arch Linux's rows include Arch Linux ARM's (archarm) and, until those hosts report again, the CachyOS
		// and Omarchy hosts an earlier Fleet recorded as Arch Linux, so the merged entry would otherwise take
		// whichever platform came first.
		if s.NameOnly == fleet.ArchLinuxOSName {
			platform = fleet.ArchLinuxPlatform
		}
		versions = append(versions, fleet.OSVersion{
			ID:          s.ID,
			OSVersionID: s.OSVersionID,
			HostsCount:  s.HostsCount,
			Name:        s.Name,
			NameOnly:    s.NameOnly,
			Version:     s.Version,
			Platform:    platform,
		})
	}
	return versions, nil
}

// Aggregated stats for os versions are stored by team id with 0 representing
// no team or the all teams if global_stats is true.
// If existing team has no hosts, we explicity set the json value as an empty array
func (ds *Datastore) UpdateOSVersions(ctx context.Context) error {
	selectStmt := `
	SELECT
		COUNT(*) hosts_count,
		h.team_id,
		os.id,
		os.name,
		os.version,
		os.platform,
		os.os_version_id
	FROM hosts h
	JOIN host_operating_system hos ON h.id = hos.host_id
	JOIN operating_systems os ON hos.os_id = os.id
	GROUP BY team_id, os.id
	`

	var rows []struct {
		HostsCount  int    `db:"hosts_count"`
		Name        string `db:"name"`
		Version     string `db:"version"`
		Platform    string `db:"platform"`
		ID          uint   `db:"id"`
		TeamID      *uint  `db:"team_id"`
		OSVersionID uint   `db:"os_version_id"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, selectStmt); err != nil {
		return ctxerr.Wrap(ctx, err, "update os versions")
	}

	// each team has a slice of stats with team host counts per os version, no
	// team are grouped under team id 0
	statsByTeamID := make(map[uint][]storedOSVersion)
	// stats are also aggregated globally per os version
	globalStats := make(map[uint]storedOSVersion)

	for _, r := range rows {
		os := storedOSVersion{
			HostsCount:  r.HostsCount,
			Name:        fmt.Sprintf("%s %s", r.Name, r.Version),
			NameOnly:    r.Name,
			Version:     r.Version,
			Platform:    r.Platform,
			ID:          r.ID,
			OSVersionID: r.OSVersionID,
		}
		// increment global stats
		if _, ok := globalStats[os.ID]; !ok {
			globalStats[os.ID] = os
		} else {
			newStats := globalStats[os.ID]
			newStats.HostsCount += r.HostsCount
			globalStats[os.ID] = newStats
		}
		// push to team stats / no team
		if r.TeamID != nil {
			statsByTeamID[*r.TeamID] = append(statsByTeamID[*r.TeamID], os)
		} else {
			statsByTeamID[0] = append(statsByTeamID[0], os)
		}
	}

	// if an existing team has no hosts assigned, we still want to store empty stats
	var teamIDs []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &teamIDs, "SELECT id FROM teams"); err != nil {
		return ctxerr.Wrap(ctx, err, "update os versions")
	}
	for _, id := range teamIDs {
		if _, ok := statsByTeamID[id]; !ok {
			statsByTeamID[id] = []storedOSVersion{}
		}
	}
	// same for "no team"
	if _, ok := statsByTeamID[0]; !ok {
		statsByTeamID[0] = []storedOSVersion{}
	}

	// assemble values as arguments for insert statement
	args := make([]interface{}, 0, len(statsByTeamID)*4)
	for id, stats := range statsByTeamID {
		jsonValue, err := json.Marshal(stats)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "marshal os version stats")
		}
		args = append(args, id, false, aggregatedStatsTypeOSVersions, jsonValue)
	}

	// add the global stats
	globalArray := make([]storedOSVersion, 0, len(globalStats))
	for _, os := range globalStats {
		globalArray = append(globalArray, os)
	}
	jsonValue, err := json.Marshal(globalArray)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "marshal global os version stats")
	}
	args = append(args, 0, true, aggregatedStatsTypeOSVersions, jsonValue)

	insertStmt := "INSERT INTO aggregated_stats (id, global_stats, type, json_value) VALUES "
	insertStmt += strings.TrimSuffix(strings.Repeat("(?,?,?,?),", len(statsByTeamID)+1), ",") // +1 due to global stats
	insertStmt += " ON DUPLICATE KEY UPDATE json_value = VALUES(json_value), updated_at = CURRENT_TIMESTAMP"

	if _, err := ds.writer(ctx).ExecContext(ctx, insertStmt, args...); err != nil {
		return ctxerr.Wrapf(ctx, err, "insert os versions into aggregated stats")
	}

	return nil
}

// EnrolledHostIDs returns the complete list of host IDs.
func (ds *Datastore) EnrolledHostIDs(ctx context.Context) ([]uint, error) {
	const stmt = `SELECT id FROM hosts`

	var ids []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids, stmt); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get enrolled host IDs")
	}
	return ids, nil
}

// CountAllHosts returns the total number of hosts.
func (ds *Datastore) CountAllHosts(ctx context.Context) (int, error) {
	const stmt = `SELECT count(*) FROM hosts`

	var count int
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &count, stmt); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "count all hosts")
	}
	return count, nil
}

// TODO Refactor this: We should be using the operating system type for this
func (ds *Datastore) HostIDsByOSVersion(
	ctx context.Context,
	osVersion fleet.OSVersion,
	offset int,
	limit int,
) ([]uint, error) {
	var ids []uint

	stmt := dialect.From("hosts").
		Select("id").
		Where(
			goqu.C("platform").Eq(osVersion.Platform),
			goqu.C("os_version").Eq(osVersion.Name),
		).
		Order(goqu.I("id").Desc()).
		Offset(uint(offset)).
		Limit(uint(limit))

	sql, args, err := stmt.ToSQL()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host IDs")
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids, sql, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host IDs")
	}

	return ids, nil
}

// ListHostBatteries returns battery information as reported by osquery for the identified host.
//
// Note: Because of a known osquery issue with M1 Macs, we are ignoring the stored `health` value
// in the db and replacing it at the service layer with custom a value determined by the cycle
// count. See https://github.com/fleetdm/fleet/pull/6782#discussion_r926103758.
// TODO: Update once the underlying osquery issue has been resolved.
func (ds *Datastore) ListHostBatteries(ctx context.Context, hid uint) ([]*fleet.HostBattery, error) {
	const stmt = `
    SELECT
      host_id,
      serial_number,
      cycle_count,
      health
    FROM
      host_batteries
    WHERE
      host_id = ?
`

	var batteries []*fleet.HostBattery
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &batteries, stmt, hid); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select host batteries")
	}
	return batteries, nil
}

func (ds *Datastore) ListUpcomingHostMaintenanceWindows(ctx context.Context, hid uint) ([]*fleet.HostMaintenanceWindow, error) {
	stmt := `
		SELECT
			ce.start_time,
			ce.timezone
		FROM
			host_calendar_events hce JOIN calendar_events ce
			ON
			hce.calendar_event_id = ce.id
		WHERE
			hce.host_id = ?
			AND
			ce.start_time > NOW()
		ORDER BY ce.start_time
	`

	var mws []*fleet.HostMaintenanceWindow
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &mws, stmt, hid); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list upcoming host maintenance windows from db")
	}
	return mws, nil
}

// countHostNotResponding counts the hosts that haven't been submitting results for sent queries.
//
// Notes:
//   - We use `2 * interval`, because of the artificial jitter added to the intervals in Fleet.
//   - Default values for:
//   - host.DistributedInterval is usually 10s.
//   - svc.config.Osquery.DetailUpdateInterval is usually 1h.
//   - Count only includes hosts seen during the last 7 days.
func countHostsNotRespondingDB(ctx context.Context, db sqlx.QueryerContext, logger *slog.Logger, config config.FleetConfig) (int, error,
) {
	interval := config.Osquery.DetailUpdateInterval.Seconds()

	// The primary `WHERE` clause is intended to capture where Fleet hasn't received a distributed write
	// from the host during the interval since the host was last seen. Thus we assume the host
	// is having some issue in executing distributed queries or sending the results.
	// The subquery `WHERE` clause excludes from the count any hosts that were inactive during the
	// current seven-day statistics reporting period.
	sql := `
SELECT h.host_id FROM (
  SELECT hst.host_id, hst.seen_time, hosts.detail_updated_at, hosts.distributed_interval FROM hosts JOIN host_seen_times hst ON hosts.id = hst.host_id
  WHERE hst.seen_time >= DATE_SUB(NOW(), INTERVAL 7 DAY)
) h
WHERE
  TIME_TO_SEC(TIMEDIFF(h.seen_time, h.detail_updated_at)) >= (GREATEST(h.distributed_interval, ?) * 2)
`

	var ids []int
	if err := sqlx.SelectContext(ctx, db, &ids, sql, interval); err != nil {
		return len(ids), ctxerr.Wrap(ctx, err, "count hosts not responding")
	}
	if len(ids) > 0 {
		// We log to help troubleshooting in case this happens.
		logger.InfoContext(ctx, fmt.Sprintf("hosts detected that are not responding distributed queries %v", ids))
	}
	return len(ids), nil
}

func amountHostsByOrbitVersionDB(ctx context.Context, db sqlx.QueryerContext) ([]fleet.HostsCountByOrbitVersion, error) {
	counts := make([]fleet.HostsCountByOrbitVersion, 0)

	const stmt = `
		SELECT version as orbit_version, count(*) as num_hosts
		FROM host_orbit_info
		GROUP BY version
  	`
	if err := sqlx.SelectContext(ctx, db, &counts, stmt); err != nil {
		return nil, err
	}

	return counts, nil
}

func amountHostsByOsqueryVersionDB(ctx context.Context, db sqlx.QueryerContext) ([]fleet.HostsCountByOsqueryVersion, error) {
	counts := make([]fleet.HostsCountByOsqueryVersion, 0)

	const stmt = `
		SELECT osquery_version, count(*) as num_hosts
		FROM hosts
		GROUP BY osquery_version
  	`
	if err := sqlx.SelectContext(ctx, db, &counts, stmt); err != nil {
		return nil, err
	}

	return counts, nil
}

func numHostsFleetDesktopEnabledDB(ctx context.Context, db sqlx.QueryerContext) (int, error) {
	var count int
	const stmt = `
		SELECT count(*) FROM host_orbit_info WHERE desktop_version IS NOT NULL
  	`
	if err := sqlx.GetContext(ctx, db, &count, stmt); err != nil {
		return 0, err
	}

	return count, nil
}

func numHostsABMPendingDB(ctx context.Context, db sqlx.QueryerContext) (int, error) {
	var count int
	const stmt = `
SELECT COUNT(*) FROM hosts h LEFT JOIN host_mdm hmdm ON h.id=hmdm.host_id WHERE h.platform IN ('darwin', 'ios', 'ipados', 'tvos') AND hmdm.enrollment_status = 'Pending';
  	`
	if err := sqlx.GetContext(ctx, db, &count, stmt); err != nil {
		return 0, err
	}

	return count, nil
}

// numHostsFleetMDMEnrolledDB returns the number of macOS, Windows, iOS, and iPadOS hosts that are currently enrolled in Fleet's own
// MDM. It excludes hosts enrolled in a third-party MDM, server hosts (host_mdm.is_server = 1), and hosts that are not
// currently enrolled (host_mdm.enrolled = 0, which includes ABM-pending and unenrolled hosts).
func numHostsFleetMDMEnrolledDB(ctx context.Context, db sqlx.QueryerContext) (macOS int, windows int, ios int, ipados int, err error) {
	var counts struct {
		MacOS   int `db:"macos"`
		Windows int `db:"windows"`
		IOS     int `db:"ios"`
		IpadOS  int `db:"ipados"`
	}
	const stmt = `
SELECT
	COALESCE(SUM(CASE WHEN h.platform = 'darwin' THEN 1 ELSE 0 END), 0) AS macos,
	COALESCE(SUM(CASE WHEN h.platform = 'windows' THEN 1 ELSE 0 END), 0) AS windows,
	COALESCE(SUM(CASE WHEN h.platform = 'ios' THEN 1 ELSE 0 END), 0) AS ios,
	COALESCE(SUM(CASE WHEN h.platform = 'ipados' THEN 1 ELSE 0 END), 0) AS ipados
FROM host_mdm hm
	JOIN hosts h ON h.id = hm.host_id
	JOIN mobile_device_management_solutions mdms ON hm.mdm_id = mdms.id
WHERE hm.enrolled = 1
	AND NOT COALESCE(hm.is_server, false)
	AND mdms.name = ?
	AND h.platform IN ('darwin', 'windows', 'ios', 'ipados')
	`
	if err := sqlx.GetContext(ctx, db, &counts, stmt, fleet.WellKnownMDMFleet); err != nil {
		return 0, 0, 0, 0, err
	}

	return counts.MacOS, counts.Windows, counts.IOS, counts.IpadOS, nil
}

func (ds *Datastore) GetMatchingHostSerials(ctx context.Context, serials []string) (map[string]*fleet.Host, error) {
	result := map[string]*fleet.Host{}
	if len(serials) == 0 {
		return result, nil
	}

	var args []interface{}
	for _, serial := range serials {
		args = append(args, serial)
	}
	stmt, args, err := sqlx.In("SELECT id, hardware_serial, team_id FROM hosts WHERE hardware_serial IN (?)", args)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building IN statement for matching hosts")
	}
	var matchingHosts []*fleet.Host
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &matchingHosts, stmt, args...); err != nil {
		return nil, err
	}

	for _, host := range matchingHosts {
		result[host.HardwareSerial] = host
	}

	return result, nil
}

func (ds *Datastore) GetMatchingHostSerialsMarkedDeleted(ctx context.Context, serials []string) (map[string]struct{}, error) {
	result := map[string]struct{}{}
	if len(serials) == 0 {
		return result, nil
	}

	stmt := `
SELECT
	h.hardware_serial
FROM
	hosts h
	JOIN host_dep_assignments hdep ON hdep.host_id = h.id
WHERE
	h.hardware_serial IN (?) AND hdep.deleted_at IS NOT NULL;
	`

	var args []interface{}
	for _, serial := range serials {
		args = append(args, serial)
	}
	stmt, args, err := sqlx.In(stmt, args)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building IN statement for matching hosts")
	}
	var matchingSerials []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &matchingSerials, stmt, args...); err != nil {
		return nil, err
	}

	ds.logger.InfoContext(ctx, "get hosts with previously deleted dep assignments", "serials", strings.Join(matchingSerials, ","))

	for _, serial := range matchingSerials {
		result[serial] = struct{}{}
	}

	return result, nil
}

func (ds *Datastore) GetHostHealth(ctx context.Context, id uint) (*fleet.HostHealth, error) {
	sqlStmt := `
		SELECT COALESCE(os.name, '') AS os_name, COALESCE(os.version, '') AS os_version, h.os_version AS os_display,
			h.updated_at, h.platform, h.team_id, hd.encrypted as disk_encryption_enabled
		FROM hosts h
		LEFT JOIN host_disks hd ON hd.host_id = h.id
		LEFT JOIN host_operating_system hos ON hos.host_id = h.id
		LEFT JOIN operating_systems os ON os.id = hos.os_id
		WHERE h.id = ?
	`

	var row struct {
		fleet.HostHealth
		OSDisplay string `db:"os_display"`
	}
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &row, sqlStmt, id); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("Host Health").WithID(id))
		}

		return nil, ctxerr.Wrap(ctx, err, "loading host health")
	}
	hh := row.HostHealth
	hh.OSName, hh.OsVersion = fleet.HostAPIOS(hh.OSName, hh.OsVersion, row.OSDisplay)

	// LoadHostSoftware joins full CVE metadata, which is costly on a frequently polled endpoint.
	// NO_SEMIJOIN keeps the plan host-driven; as a semijoin MySQL may full-scan software_cve.
	const vulnerableSoftwareStmt = `
		SELECT s.id, s.name, s.version
		FROM host_software hs
		JOIN software s ON s.id = hs.software_id
		WHERE hs.host_id = ? AND EXISTS (
			SELECT /*+ NO_SEMIJOIN() */ 1 FROM software_cve scv WHERE scv.software_id = hs.software_id
		)
		ORDER BY hs.software_id
	`
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hh.VulnerableSoftware, vulnerableSoftwareStmt, id); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "loading host health vulnerable software")
	}

	host := &fleet.Host{ID: id, Platform: hh.Platform}
	policies, err := ds.ListPoliciesForHost(ctx, host)
	if err != nil {
		return nil, err
	}

	isPremium := license.IsPremium(ctx)
	for _, p := range policies {
		if p.Response == "fail" {
			var critical *bool
			if isPremium {
				critical = &p.Critical
			}
			hh.FailingPolicies = append(hh.FailingPolicies, &fleet.HostHealthFailingPolicy{
				ID:         p.ID,
				Name:       p.Name,
				Resolution: p.Resolution,
				Critical:   critical,
			})
		}
	}

	hh.FailingPoliciesCount = len(hh.FailingPolicies)

	if license.IsPremium(ctx) {
		var count int
		for _, p := range hh.FailingPolicies {
			if p.Critical != nil && *p.Critical {
				count++
			}
		}
		hh.FailingCriticalPoliciesCount = ptr.Int(count)
	}

	return &hh, nil
}

// Each candidate excludes empty values for the reason given on hostByIdentifierWhere, and the identifier columns aren't unique, so each
// takes the newest host on its own index.
const (
	hostIDCandidateByID       = `(SELECT id, 0 AS priority FROM hosts WHERE id = ?)`
	hostIDCandidateBySerial   = `(SELECT id, 1 AS priority FROM hosts WHERE hardware_serial = ? AND hardware_serial <> '' ORDER BY id DESC LIMIT 1)`
	hostIDCandidateByUUID     = `(SELECT id, 2 AS priority FROM hosts WHERE uuid = ? AND uuid <> '' ORDER BY id DESC LIMIT 1)`
	hostIDCandidateByHostname = `(SELECT id, 3 AS priority FROM hosts WHERE hostname = ? AND hostname <> '' ORDER BY id DESC LIMIT 1)`
)

func (ds *Datastore) HostIDByIdentifier(ctx context.Context, identifier string, opts fleet.HostIDByIdentifierOptions) (uint, error) {
	var (
		candidates []string
		args       []any
	)
	if opts.MatchID {
		if id, err := strconv.ParseUint(identifier, 10, 0); err == nil {
			candidates = append(candidates, hostIDCandidateByID)
			args = append(args, id)
		}
	}
	candidates = append(candidates, hostIDCandidateBySerial, hostIDCandidateByUUID, hostIDCandidateByHostname)
	args = append(args, identifier, identifier, identifier)
	stmt := `SELECT candidates.id FROM (` + strings.Join(candidates, " UNION ALL ") + `) candidates ORDER BY candidates.priority LIMIT 1`

	var hostID uint
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &hostID, stmt, args...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ctxerr.Wrap(ctx, notFound("Host").WithName(identifier))
		}
		return 0, ctxerr.Wrap(ctx, err, "get host id by identifier")
	}
	return hostID, nil
}

func (ds *Datastore) HostLiteByIdentifier(ctx context.Context, identifier string) (*fleet.HostLite, error) {
	return ds.loadHostLite(ctx, nil, &identifier)
}

func (ds *Datastore) HostLiteByID(ctx context.Context, id uint) (*fleet.HostLite, error) {
	return ds.loadHostLite(ctx, &id, nil)
}

// hostLiteColumns is the shared SELECT column list
const hostLiteColumns = `
	h.id,
	h.team_id,
	h.osquery_host_id,
	COALESCE(h.node_key, '') AS node_key,
	h.computer_name,
	h.hostname,
	h.uuid,
	h.hardware_model,
	h.hardware_serial,
	h.distributed_interval,
	h.config_tls_refresh,
	h.created_at,
	COALESCE(hst.seen_time, h.created_at) AS seen_time`

func (ds *Datastore) loadHostLite(ctx context.Context, id *uint, identifier *string) (*fleet.HostLite, error) {
	if id == nil && identifier == nil {
		return nil, errors.New("must set one of id or identifier")
	}
	if id != nil && identifier != nil {
		return nil, errors.New("cannot set both id and identifier")
	}
	stmt := `
    SELECT ` + hostLiteColumns + `
    FROM hosts h
    LEFT JOIN host_seen_times hst ON (h.id = hst.host_id)
    %s
    LIMIT 1
	`
	var (
		args        []any
		whereClause string
	)
	if identifier != nil {
		whereClause = hostByIdentifierWhere
		args = hostByIdentifierArgs(*identifier)
	} else {
		whereClause = "WHERE id = ?"
		args = []any{id}
	}
	host := &fleet.HostLite{}
	err := sqlx.GetContext(ctx, ds.reader(ctx), host, fmt.Sprintf(stmt, whereClause), args...)
	if err != nil {
		if err == sql.ErrNoRows {
			if identifier != nil {
				return nil, ctxerr.Wrap(ctx, notFound("Host").WithName(*identifier))
			}
			return nil, ctxerr.Wrap(ctx, notFound("Host").WithID(*id))
		}
		return nil, ctxerr.Wrap(ctx, err, "get host lite")
	}

	return host, nil
}

func (ds *Datastore) GetHostIssuesLastUpdated(ctx context.Context, hostId uint) (time.Time, error) {
	// Selecting from hosts returns not found for a missing host, so its caller doesn't add a host_issues row for it.
	stmt := `SELECT hi.updated_at FROM hosts h LEFT JOIN host_issues hi ON hi.host_id = h.id WHERE h.id = ?`
	var updatedAt sql.NullTime
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &updatedAt, stmt, hostId); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return time.Time{}, ctxerr.Wrap(ctx, notFound("Host").WithID(hostId))
		}
		return time.Time{}, ctxerr.Wrap(ctx, err, "checking host_issues last updated")
	}
	return updatedAt.Time, nil
}

func (ds *Datastore) UpdateHostIssuesFailingPoliciesForSingleHost(ctx context.Context, hostID uint) error {
	var tx sqlx.ExecerContext = ds.writer(ctx)
	return updateHostIssuesFailingPoliciesForSingleHost(ctx, tx, hostID)
}

func updateHostIssuesFailingPoliciesForSingleHost(ctx context.Context, tx sqlx.ExecerContext, hostID uint) error {
	stmt := `
	INSERT INTO host_issues (host_id, failing_policies_count, total_issues_count)
	SELECT host_id.id, COALESCE(SUM(!pm.passes), 0), COALESCE(SUM(!pm.passes), 0)
		FROM policy_membership pm
		RIGHT JOIN (SELECT ? as id) as host_id
		ON pm.host_id = host_id.id
		GROUP BY host_id.id
	ON DUPLICATE KEY UPDATE
		failing_policies_count = VALUES(failing_policies_count),
		total_issues_count = VALUES(failing_policies_count) + critical_vulnerabilities_count`
	if _, err := tx.ExecContext(ctx, stmt, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "updating failing policies in host issues for one host")
	}
	return nil
}

func updateHostIssuesFailingPolicies(ctx context.Context, tx sqlx.ExecerContext, hostIDs []uint) error {
	if len(hostIDs) == 0 {
		return nil
	}

	if len(hostIDs) == 1 {
		return updateHostIssuesFailingPoliciesForSingleHost(ctx, tx, hostIDs[0])
	}

	// For multiple hosts, lock policy_membership rows first to prevent deadlocks
	// ORDER BY ensures locks are acquired in consistent order (host_id, then policy_id)
	lockPolicyStmt := `SELECT 1 FROM policy_membership WHERE host_id IN (?) ORDER BY host_id, policy_id FOR UPDATE`

	// Clear host_issues entries for hosts that are not in policy_membership
	clearStmt := `
	UPDATE host_issues
	SET failing_policies_count = 0, total_issues_count = critical_vulnerabilities_count
	WHERE host_id NOT IN (
		SELECT host_id
		FROM policy_membership
		WHERE host_id IN (?)
	) AND host_id IN (?)`

	// Insert/update host_issues entries for hosts that are in policy_membership.
	// Initially, these two statements were combined into one statement using `SELECT ? AS id UNION ALL` approach to include the host IDs that
	// were not in policy_membership (similar how the above query for 1 host works). However, in load testing we saw an error: Thread stack overrun: 242191 bytes used of a 262144 byte stack
	insertStmt := `
	INSERT INTO host_issues (host_id, failing_policies_count, total_issues_count)
	SELECT pm.host_id, COALESCE(SUM(!pm.passes), 0), COALESCE(SUM(!pm.passes), 0)
		FROM policy_membership pm
		WHERE pm.host_id IN (?)
		GROUP BY pm.host_id
	ON DUPLICATE KEY UPDATE
		failing_policies_count = VALUES(failing_policies_count),
		total_issues_count = VALUES(failing_policies_count) + critical_vulnerabilities_count`

	// Sort host IDs to ensure consistent lock ordering across all transactions.
	// This prevents deadlocks when multiple transactions process overlapping sets of hosts.
	slices.Sort(hostIDs)

	// First lock policy_membership rows to ensure consistent lock ordering
	for i := 0; i < len(hostIDs); i += hostIssuesUpdateFailingPoliciesBatchSize {
		start := i
		end := i + hostIssuesUpdateFailingPoliciesBatchSize
		if end > len(hostIDs) {
			end = len(hostIDs)
		}
		hostIDsBatch := hostIDs[start:end]

		stmt, args, err := sqlx.In(lockPolicyStmt, hostIDsBatch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building IN statement for locking policy_membership")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "locking policy_membership rows")
		}
	}

	for i := 0; i < len(hostIDs); i += hostIssuesUpdateFailingPoliciesBatchSize {
		start := i
		end := i + hostIssuesUpdateFailingPoliciesBatchSize
		if end > len(hostIDs) {
			end = len(hostIDs)
		}
		hostIDsBatch := hostIDs[start:end]

		// Zero out failing policies count for hosts that are not in policy_membership
		stmt, args, err := sqlx.In(clearStmt, hostIDsBatch, hostIDsBatch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building IN statement for clearing host failing policy issues")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "clearing failing policies in host issues")
		}
		// Update failing policies count for hosts that are in policy_membership
		stmt, args, err = sqlx.In(insertStmt, hostIDsBatch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building IN statement for updating host failing policy issues")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "updating failing policies in host issues")
		}
	}
	return nil
}

// Specified in story https://github.com/fleetdm/fleet/issues/18115
const criticalCVSSScoreCutoff = 8.9

func (ds *Datastore) UpdateHostIssuesVulnerabilities(ctx context.Context) error {
	clearAllFn := func() error {
		stmt := `UPDATE host_issues SET critical_vulnerabilities_count = 0, total_issues_count = failing_policies_count`
		if _, err := ds.writer(ctx).ExecContext(ctx, stmt); err != nil {
			return ctxerr.Wrap(ctx, err, "reset critical vulnerabilities count")
		}
		return nil
	}
	if !license.IsPremium(ctx) {
		// This will rarely be needed, but we need to reset the critical vulnerabilities count if the license went from premium to free
		// or if DB got messed up (like during dev testing).
		return clearAllFn()
	}

	var allHostIDs []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &allHostIDs, `SELECT id FROM hosts ORDER BY id`); err != nil {
		return ctxerr.Wrap(ctx, err, "get all host IDs")
	}

	type issuesCount struct {
		HostID uint64 `db:"host_id"`
		Count  uint64 `db:"count"`
	}
	var criticalCounts []issuesCount
	// We must batch the query extracting the critical vulnerabilities count because the query is too complex for MySQL to handle in one go.
	// We saw MySQL error 1114 (HY000), where the temporary table reached its max capacity.  Temporary table size is reduced further by
	// filtering cvss_score in the subqueries.
	for i := 0; i < len(allHostIDs); i += hostIssuesInsertBatchSize {
		start := i
		end := i + hostIssuesInsertBatchSize
		if end > len(allHostIDs) {
			end = len(allHostIDs)
		}
		criticalVulnerabilitiesCountStmt := `
		SELECT combined.host_id, COUNT(*) as count
		FROM (
			SELECT host_id, sc.cve
			FROM host_software hs
			INNER JOIN software_cve sc ON sc.software_id = hs.software_id
			INNER JOIN cve_meta cm ON cm.cve = sc.cve
			WHERE host_id IN (?)
			AND cm.cvss_score > ?

			UNION

			SELECT host_id, osv.cve
			FROM host_operating_system hos
			INNER JOIN operating_system_vulnerabilities osv ON osv.operating_system_id = hos.os_id
			INNER JOIN cve_meta cm ON cm.cve = osv.cve
			WHERE host_id IN (?)
			AND cm.cvss_score > ?
		) combined
		INNER JOIN cve_meta cm ON cm.cve = combined.cve
		GROUP BY combined.host_id
		ORDER BY combined.host_id`
		stmt, args, err := sqlx.In(criticalVulnerabilitiesCountStmt, allHostIDs[start:end], criticalCVSSScoreCutoff, allHostIDs[start:end], criticalCVSSScoreCutoff)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building IN statement for getting critical vulnerabilities count")
		}
		var batchCriticalCounts []issuesCount
		err = sqlx.SelectContext(ctx, ds.reader(ctx), &batchCriticalCounts, stmt, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get critical vulnerabilities count")
		}
		criticalCounts = append(criticalCounts, batchCriticalCounts...)
	}

	// Update the host_issues table, including deleting items with no issues
	clearAll := len(criticalCounts) == 0
	for i := 0; i < len(criticalCounts); i += hostIssuesInsertBatchSize {
		start := i
		end := i + hostIssuesInsertBatchSize
		if end > len(criticalCounts) {
			end = len(criticalCounts)
		}
		totalToProcess := end - start
		const numberOfArgsPerIssue = 3 // number of ? in each VALUES clause
		values := strings.TrimSuffix(
			strings.Repeat("(?,?,?),", totalToProcess), ",",
		)
		stmt := fmt.Sprintf(
			`INSERT INTO host_issues (host_id, critical_vulnerabilities_count, total_issues_count) VALUES %s
					ON DUPLICATE KEY UPDATE
					critical_vulnerabilities_count = VALUES(critical_vulnerabilities_count),
					total_issues_count = failing_policies_count + VALUES(critical_vulnerabilities_count)`,
			values,
		)
		args := make([]interface{}, 0, totalToProcess*numberOfArgsPerIssue)
		for j := start; j < end; j++ {
			criticalCount := criticalCounts[j]
			args = append(
				args, criticalCount.HostID, criticalCount.Count, criticalCount.Count,
			)
		}
		if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "insert critical vulnerabilities into host_issues")
		}

		// Clear critical vulnerabilities count for hosts that have no critical vulnerabilities
		hostIDs := make([]uint64, 0, totalToProcess)
		for j := start; j < end; j++ {
			hostIDs = append(hostIDs, criticalCounts[j].HostID)
		}
		stmt, args, err := sqlx.In(
			"UPDATE host_issues SET critical_vulnerabilities_count = 0, total_issues_count = failing_policies_count WHERE host_id NOT IN (?)",
			hostIDs,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building IN statement for clearing critical vulnerabilities in host_issues")
		}
		if start != 0 {
			stmt += " AND host_id >= ?"
			args = append(args, criticalCounts[start].HostID)
		}
		if end != len(criticalCounts) {
			stmt += " AND host_id < ?"
			args = append(args, criticalCounts[end].HostID)
		}
		if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "clear critical vulnerabilities in host_issues")
		}
	}
	if clearAll {
		return clearAllFn()
	}
	return nil
}

func (ds *Datastore) CleanupHostIssues(ctx context.Context) error {
	stmt := `
	DELETE hi
	FROM host_issues hi
	LEFT JOIN hosts h ON h.id = hi.host_id
	WHERE h.id IS NULL`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt); err != nil {
		return ctxerr.Wrap(ctx, err, "cleanup host issues")
	}
	return nil
}

type hostFieldExpr struct {
	field string
	expr  string
}

func hostListSelectSQL(fields hostFields, withIssues bool) string {
	return selectHostListSQL(hostListSelect, fields, withIssues)
}

func selectHostListSQL(exprs []hostFieldExpr, fields hostFields, withIssues bool) string {
	sql := "SELECT" + strings.TrimPrefix(selectHostFields(exprs, fields), ",")
	if withIssues {
		sql += selectHostFields(hostIssuesSelect, fields)
	}
	return sql
}

func selectHostFields(exprs []hostFieldExpr, fields hostFields) string {
	var sb strings.Builder
	for _, e := range exprs {
		if fields.want(e.field) {
			sb.WriteString(",\n    ")
			sb.WriteString(e.expr)
		}
	}
	return sb.String()
}

var hostListSelect = []hostFieldExpr{
	{"id", "h.id"},
	{"osquery_host_id", "h.osquery_host_id"},
	{"created_at", "h.created_at"},
	{"updated_at", "h.updated_at"},
	{"detail_updated_at", "h.detail_updated_at"},
	{"node_key", "h.node_key"},
	{"hostname", "h.hostname"},
	{"uuid", "h.uuid"},
	{"platform", "h.platform"},
	{"osquery_version", "h.osquery_version"},
	{"os_version", "h.os_version"},
	{"build", "h.build"},
	{"platform_like", "h.platform_like"},
	{"code_name", "h.code_name"},
	{"uptime", "h.uptime"},
	{"memory", "h.memory"},
	{"cpu_type", "h.cpu_type"},
	{"cpu_subtype", "h.cpu_subtype"},
	{"cpu_brand", "h.cpu_brand"},
	{"cpu_physical_cores", "h.cpu_physical_cores"},
	{"cpu_logical_cores", "h.cpu_logical_cores"},
	{"hardware_vendor", "h.hardware_vendor"},
	{"hardware_model", "h.hardware_model"},
	{"hardware_version", "h.hardware_version"},
	{"hardware_serial", "h.hardware_serial"},
	{"computer_name", "h.computer_name"},
	{"primary_ip_id", "h.primary_ip_id"},
	{"distributed_interval", "h.distributed_interval"},
	{"logger_tls_period", "h.logger_tls_period"},
	{"config_tls_refresh", "h.config_tls_refresh"},
	{"primary_ip", "h.primary_ip"},
	{"primary_mac", "h.primary_mac"},
	{"label_updated_at", "h.label_updated_at"},
	{"last_enrolled_at", "h.last_enrolled_at"},
	{"refetch_requested", "h.refetch_requested"},
	{"refetch_critical_queries_until", "h.refetch_critical_queries_until"},
	{"team_id", "h.team_id"},
	{"policy_updated_at", "h.policy_updated_at"},
	{"public_ip", "h.public_ip"},
	{"orbit_node_key", "h.orbit_node_key"},
	{"gigs_disk_space_available", "COALESCE(hd.gigs_disk_space_available, 0) as gigs_disk_space_available"},
	{"percent_disk_space_available", "COALESCE(hd.percent_disk_space_available, 0) as percent_disk_space_available"},
	{"gigs_total_disk_space", "COALESCE(hd.gigs_total_disk_space, 0) as gigs_total_disk_space"},
	{"gigs_all_disk_space", "hd.gigs_all_disk_space"},
	{"disk_encryption_enabled", "hd.encrypted as disk_encryption_enabled"},
	{"seen_time", "COALESCE(hst.seen_time, h.created_at) AS seen_time"},
	{"last_mdm_checked_in_at", "nstm.seen_time AS last_mdm_checked_in_at"},
	{"team_name", "t.name AS team_name"},
	{"software_updated_at", "COALESCE(hu.software_updated_at, h.created_at) AS software_updated_at"},
	{"last_restarted_at", "h.last_restarted_at"},
	{"timezone", "h.timezone"},
	{"orbit_version", "hoi.version AS orbit_version"},
	{"fleet_desktop_version", "hoi.desktop_version AS fleet_desktop_version"},
	{"group_tag", "had.group_tag AS group_tag"},
	{"os_name", hostOSNameSelect},
	{"os_version_only", hostOSVersionSelect},
	{"mdm_host_data", strings.TrimPrefix(hostMDMSelect, ",")},
}

var hostIssuesSelect = []hostFieldExpr{
	{"failing_policies_count", "COALESCE(host_issues.failing_policies_count, 0) AS failing_policies_count"},
	{"critical_vulnerabilities_count", "COALESCE(host_issues.critical_vulnerabilities_count, 0) AS critical_vulnerabilities_count"},
	{"total_issues_count", "COALESCE(host_issues.total_issues_count, 0) AS total_issues_count"},
}
