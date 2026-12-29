package mysql

// Aggregated status of Apple OS settings in the datastore.
//
// Belongs here: the per-host status rollups for profiles and declarations and their reconciliation,
// the SQL that turns profile, declaration, FileVault, recovery lock, and device name state into one
// status, and the profile and FileVault summaries.
//
// Does not belong here: changes to a single host's profile rows (apple_mdm_profiles.go) or
// declaration rows (apple_mdm_declarations.go), and disk encryption keys (disk_encryption.go).

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetmdm "github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"

	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

// fileVaultVerificationPredicates returns the SQL for whether encryption is
// confirmed once the FileVault profile is delivered: from the escrowed key
// (hdek) or, when enforcing without escrow, from the reported disk state (hd).
// Mirrors MDMHostData.keyVerification / diskVerification. None hold when the
// fleet delivers no FileVault profile: a delivered one is awaiting removal.
func fileVaultVerificationPredicates(cfg fleet.DiskEncryptionConfig) (confirmed, notConfirmed, unknown string) {
	if cfg.MacOSFileVaultOff() {
		return `FALSE`, `FALSE`, `FALSE`
	}
	if cfg.MacOSEnforceOnly() {
		return `hd.encrypted = 1`, `hd.encrypted = 0`, `hd.encrypted IS NULL`
	}
	return `hdek.decryptable = 1`,
		`(hdek.host_id IS NULL OR hdek.decryptable = 0)`,
		// key present, not yet checked by the cron
		`(hdek.host_id IS NOT NULL AND hdek.decryptable IS NULL)`
}

// sqlCaseMDMAppleStatus returns a SQL snippet that can be used to determine the status of a host
// based on the status of its profiles, declarations, filevault status, recovery lock status, and host-name
// template status. It should be used in conjunction with sqlJoinMDMAppleProfilesStatus,
// sqlJoinMDMAppleDeclarationsStatus, sqlJoinRecoveryLockStatus, and sqlJoinDeviceNameStatus (all four joins are
// required — omitting any one leaves a referenced column, e.g. dn_failed, undefined). It assumes the
// hosts, host_disk_encryption_keys and host_disks tables to be aliased as 'h', 'hdek' and 'hd'.
// cfg selects the fileVaultVerificationPredicates.
func sqlCaseMDMAppleStatus(cfg fleet.DiskEncryptionConfig) string {
	// NOTE: To make this snippet reusable, we're not using sqlx.Named here because it would
	// complicate usage in other queries (e.g., list hosts).
	var (
		failed    = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryFailed))
		pending   = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryPending))
		verifying = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerifying))
		verified  = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerified))
	)
	fvConfirmed, fvNotConfirmed, fvUnknown := fileVaultVerificationPredicates(cfg)
	// a delivered profile awaiting removal is pending, like removing enforcement
	fvDeliveredPending := fvNotConfirmed
	if cfg.MacOSFileVaultOff() {
		fvDeliveredPending = `TRUE`
	}
	return `
	CASE WHEN (prof_failed
		OR decl_failed
		OR fv_failed
		OR rl_failed
		OR dn_failed) THEN
		` + failed + `
	WHEN (prof_pending
		OR decl_pending
		OR rl_pending
		OR dn_pending
		-- special case for filevault, it's pending if the profile is
		-- pending OR the profile is delivered but encryption is not confirmed
		OR(fv_pending
			OR((fv_verifying
				OR fv_verified)
			AND ` + fvDeliveredPending + `))) THEN
		` + pending + `
	WHEN (prof_verifying
		OR decl_verifying
		OR rl_verifying
		OR dn_verifying
		-- fv profile verifying and encryption confirmed or unknown
		OR(fv_verifying
			AND (` + fvUnknown + ` OR ` + fvConfirmed + `))
		-- fv profile verified but encryption unknown
		OR(fv_verified
			AND ` + fvUnknown + `)) THEN
		` + verifying + `
	WHEN (prof_verified
		OR decl_verified
		OR rl_verified
		OR dn_verified
		OR(fv_verified
			AND ` + fvConfirmed + `)) THEN
		` + verified + `
	END
`
}

// sqlJoinMDMAppleProfilesStatus returns a SQL snippet that joins the maintained host_mdm_apple_profiles_status rollup to
// the hosts table. For each host it exposes a boolean for each status category of its profiles (prof_*) and, separately,
// of its filevault profile (fv_*). The rollup holds only the highest-priority bucket per host, which is all
// sqlCaseMDMAppleStatus needs since it checks the categories in the same priority order. The snippet assumes the hosts
// table to be aliased as 'h'.
func sqlJoinMDMAppleProfilesStatus() string {
	var (
		failed    = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryFailed))
		pending   = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryPending))
		verifying = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerifying))
		verified  = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerified))
	)
	return `
	LEFT JOIN (
		SELECT
			host_uuid,
			status = ` + pending + ` AS prof_pending,
			status = ` + failed + ` AS prof_failed,
			status = ` + verifying + ` AS prof_verifying,
			status = ` + verified + ` AS prof_verified,
			filevault_status = ` + pending + ` AS fv_pending,
			filevault_status = ` + failed + ` AS fv_failed,
			filevault_status = ` + verifying + ` AS fv_verifying,
			filevault_status = ` + verified + ` AS fv_verified
		FROM
			host_mdm_apple_profiles_status) hmap ON h.uuid = hmap.host_uuid
`
}

// sqlJoinRecoveryLockStatus returns a SQL snippet that can be used to join the host_recovery_key_passwords
// table to the hosts table. For each host, it derives a boolean value for each status category.
// The value will be 1 if the host has recovery lock in the given status. The snippet assumes the hosts
// table to be aliased as 'h'. Recovery lock is only applicable to macOS hosts.
func sqlJoinRecoveryLockStatus() string {
	var (
		failed    = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryFailed))
		pending   = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryPending))
		verifying = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerifying))
		verified  = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerified))
	)
	return `
	LEFT JOIN (
		-- recovery lock statuses grouped by host uuid
		-- NULL status is treated as pending (retry state after failed enqueue)
		SELECT
			host_uuid,
			MAX(IF(status IS NULL OR status = ` + pending + `, 1, 0)) AS rl_pending,
			MAX(IF(status = ` + failed + `, 1, 0)) AS rl_failed,
			MAX(IF(status = ` + verifying + `, 1, 0)) AS rl_verifying,
			MAX(IF(status = ` + verified + `, 1, 0)) AS rl_verified
		FROM
			host_recovery_key_passwords
		WHERE
			deleted = 0
		GROUP BY
			host_uuid) hrlp ON h.uuid = hrlp.host_uuid
`
}

// sqlJoinDeviceNameStatus returns a SQL snippet that can be used to join the
// host_mdm_apple_device_names table (host-name template enforcement) to the
// hosts table. For each host it derives a boolean value for each status
// category; the value will be 1 if the host has a device-name row in the given
// status. Ineligible hosts have no row, so they contribute to no bucket. A NULL
// status is treated as pending (queued for the cron), same as recovery lock. The
// snippet assumes the hosts table to be aliased as 'h'.
func sqlJoinDeviceNameStatus() string {
	var (
		failed    = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryFailed))
		pending   = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryPending))
		verifying = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerifying))
		verified  = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerified))
	)
	return `
	LEFT JOIN (
		-- host-name template status per host (host_uuid is the primary key)
		-- NULL status is treated as pending (queued for the cron)
		SELECT
			host_uuid,
			IF(status IS NULL OR status = ` + pending + `, 1, 0) AS dn_pending,
			IF(status = ` + failed + `, 1, 0) AS dn_failed,
			IF(status = ` + verifying + `, 1, 0) AS dn_verifying,
			IF(status = ` + verified + `, 1, 0) AS dn_verified
		FROM
			host_mdm_apple_device_names) hmadn ON h.uuid = hmadn.host_uuid
`
}

// quotedSQLStringList renders values as a comma-separated list of single-quoted
// SQL literals, for the snippets that can't use placeholders because they are
// composed into larger queries. Only ever called with Fleet's own compile-time
// constants, never with user input.
func quotedSQLStringList(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = fmt.Sprintf("'%s'", v)
	}
	return strings.Join(quoted, ", ")
}

// sqlJoinMDMAppleDeclarationsStatus returns a SQL snippet that joins the maintained host_mdm_apple_declarations_status
// rollup to the hosts table. For each host it exposes a boolean for each status category of its declarations (decl_*),
// see sqlJoinMDMAppleProfilesStatus. The snippet assumes the hosts table to be aliased as 'h'.
func sqlJoinMDMAppleDeclarationsStatus() string {
	var (
		failed    = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryFailed))
		pending   = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryPending))
		verifying = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerifying))
		verified  = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerified))
	)
	return `
	LEFT JOIN (
		SELECT
			host_uuid,
			status = ` + pending + ` AS decl_pending,
			status = ` + failed + ` AS decl_failed,
			status = ` + verifying + ` AS decl_verifying,
			status = ` + verified + ` AS decl_verified
		FROM
			host_mdm_apple_declarations_status) hmad ON h.uuid = hmad.host_uuid
`
}

// appleStatusRollupBatchSize bounds how many host UUIDs are recomputed per statement in appleStatusRollup.refreshDB and per
// page in ReconcileAppleMDMStatusRollups.
const appleStatusRollupBatchSize = 1000

// appleStatusRollupAsyncRefreshTimeout bounds a single async rollup refresh.
const appleStatusRollupAsyncRefreshTimeout = 15 * time.Minute

// appleStatusRollup is a per-host rollup of the aggregate delivery status of an Apple source table
// (host_mdm_apple_profiles or host_mdm_apple_declarations), read by sqlJoinMDMAppleProfilesStatus and
// sqlJoinMDMAppleDeclarationsStatus. Every path that inserts, updates the status/operation_type of, or deletes rows in the
// source table MUST refresh it for the affected hosts, on the same transaction/connection that made the change. If a path
// misses it, the hourly apple_mdm_status_rollups_reconcile cron heals the drift.
type appleStatusRollup struct {
	table       string
	sourceTable string
	// upsertStmt recomputes the rollup rows for the hosts in its IN (?) from their current source rows.
	upsertStmt string
}

// appleHostStatusBucketExpr reduces a group of Apple profile or declaration rows (aliased as 's') matching filter to a single
// status bucket. Its priority order (failed > pending > verifying > verified, install-only for verifying/verified, NULL
// treated as pending) is the one sqlCaseMDMAppleStatus evaluates.
func appleHostStatusBucketExpr(filter string) string {
	var (
		failed    = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryFailed))
		pending   = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryPending))
		verifying = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerifying))
		verified  = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerified))
		install   = fmt.Sprintf("'%s'", string(fleet.MDMOperationTypeInstall))
	)
	return `CASE
		WHEN SUM(CASE WHEN s.status = ` + failed + ` AND ` + filter + ` THEN 1 ELSE 0 END) > 0 THEN ` + failed + `
		WHEN SUM(CASE WHEN (s.status IS NULL OR s.status = ` + pending + `) AND ` + filter + ` THEN 1 ELSE 0 END) > 0 THEN ` + pending + `
		WHEN SUM(CASE WHEN s.operation_type = ` + install + ` AND s.status = ` + verifying + ` AND ` + filter + ` THEN 1 ELSE 0 END) > 0 THEN ` + verifying + `
		WHEN SUM(CASE WHEN s.operation_type = ` + install + ` AND s.status = ` + verified + ` AND ` + filter + ` THEN 1 ELSE 0 END) > 0 THEN ` + verified + `
		ELSE ''
	END`
}

var (
	appleProfilesStatusRollup = func() appleStatusRollup {
		filevault := fmt.Sprintf("'%s'", mobileconfig.FleetFileVaultPayloadIdentifier)
		return appleStatusRollup{
			table:       "host_mdm_apple_profiles_status",
			sourceTable: "host_mdm_apple_profiles",
			upsertStmt: `
INSERT INTO host_mdm_apple_profiles_status (host_uuid, status, filevault_status)
SELECT s.host_uuid,
	` + appleHostStatusBucketExpr(`s.profile_identifier != `+filevault) + `,
	` + appleHostStatusBucketExpr(`s.profile_identifier = `+filevault) + `
FROM host_mdm_apple_profiles s
WHERE s.host_uuid IN (?)
GROUP BY s.host_uuid
ON DUPLICATE KEY UPDATE status = VALUES(status), filevault_status = VALUES(filevault_status)`,
		}
	}()

	appleDeclarationsStatusRollup = func() appleStatusRollup {
		reservedDeclNames := quotedSQLStringList(fleetmdm.ListFleetReservedMacOSDeclarationNames())
		return appleStatusRollup{
			table:       "host_mdm_apple_declarations_status",
			sourceTable: "host_mdm_apple_declarations",
			upsertStmt: `
INSERT INTO host_mdm_apple_declarations_status (host_uuid, status)
SELECT s.host_uuid,
	` + appleHostStatusBucketExpr(`s.declaration_name NOT IN (`+reservedDeclNames+`)`) + `
FROM host_mdm_apple_declarations s
WHERE s.host_uuid IN (?)
GROUP BY s.host_uuid
ON DUPLICATE KEY UPDATE status = VALUES(status)`,
		}
	}()
)

// appleStatusRollupForTable returns the status rollup of an Apple host source table, false for other tables.
func appleStatusRollupForTable(sourceTable string) (appleStatusRollup, bool) {
	switch sourceTable {
	case appleProfilesStatusRollup.sourceTable:
		return appleProfilesStatusRollup, true
	case appleDeclarationsStatusRollup.sourceTable:
		return appleDeclarationsStatusRollup, true
	}
	return appleStatusRollup{}, false
}

// orphanDeleteStmt drops rollup rows for hosts in the IN (?) batch that no longer have any source rows. The NOT EXISTS checks
// the orphan condition at execution time.
func (r appleStatusRollup) orphanDeleteStmt() string {
	return `
DELETE FROM ` + r.table + `
WHERE host_uuid IN (?)
	AND NOT EXISTS (SELECT 1 FROM ` + r.sourceTable + ` s WHERE s.host_uuid = ` + r.table + `.host_uuid)`
}

// refreshDB recomputes the rollup rows for the given hosts from their current source rows. skipOrphanDelete can be set when
// the caller knows every host still has source rows (e.g. it only updated or inserted rows).
func (r appleStatusRollup) refreshDB(ctx context.Context, ext sqlx.ExtContext, hostUUIDs []string, skipOrphanDelete bool) error {
	seen := make(map[string]struct{}, len(hostUUIDs))
	uniqueHostUUIDs := make([]string, 0, len(hostUUIDs))
	for _, u := range hostUUIDs {
		if _, ok := seen[u]; ok || u == "" {
			continue
		}
		seen[u] = struct{}{}
		uniqueHostUUIDs = append(uniqueHostUUIDs, u)
	}

	return common_mysql.BatchProcessSimple(uniqueHostUUIDs, appleStatusRollupBatchSize, func(batch []string) error {
		stmt, args, err := sqlx.In(r.upsertStmt, batch)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "building upsert for %s", r.table)
		}
		if _, err := ext.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrapf(ctx, err, "upserting %s rows", r.table)
		}
		if skipOrphanDelete {
			return nil
		}
		stmt, args, err = sqlx.In(r.orphanDeleteStmt(), batch)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "building orphan-delete for %s", r.table)
		}
		if _, err := ext.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrapf(ctx, err, "deleting orphan %s rows", r.table)
		}
		return nil
	})
}

// dispatchAppleStatusRollupRefresh refreshes the rollup for the given hosts asynchronously. Bulk admin operations use it so
// their request latency does not scale with fleet size. If the process dies before or during the refresh, the hourly
// apple_mdm_status_rollups_reconcile cron heals the drift.
func (ds *Datastore) dispatchAppleStatusRollupRefresh(ctx context.Context, r appleStatusRollup, hostUUIDs []string) {
	if len(hostUUIDs) == 0 {
		return
	}
	if ds.testSynchronousAppleRollupDispatch {
		if err := r.refreshDB(ctx, ds.writer(ctx), hostUUIDs, false); err != nil {
			ds.logger.ErrorContext(ctx, "synchronous apple status rollup refresh failed", "table", r.table, "hosts", len(hostUUIDs), "err", err)
		}
		return
	}
	go func() {
		// Detach from the request context so the refresh outlives the HTTP request that triggered it.
		bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), appleStatusRollupAsyncRefreshTimeout)
		defer cancel()
		if err := r.refreshDB(bgCtx, ds.writer(bgCtx), hostUUIDs, false); err != nil {
			ds.logger.ErrorContext(bgCtx, "async apple status rollup refresh failed; hourly reconcile will heal",
				"table", r.table, "hosts", len(hostUUIDs), "err", err)
		}
	}()
}

// ReconcileAppleMDMStatusRollups recomputes host_mdm_apple_profiles_status and host_mdm_apple_declarations_status from their
// source tables for every host, and removes rollup rows for hosts that no longer have any source rows. Each pass pages by
// host_uuid in bounded batches, one statement per page.
func (ds *Datastore) ReconcileAppleMDMStatusRollups(ctx context.Context) error {
	batchSize := appleStatusRollupBatchSize
	if ds.testAppleStatusRollupReconcileBatchSize > 0 {
		batchSize = ds.testAppleStatusRollupReconcileBatchSize
	}

	for _, r := range []appleStatusRollup{appleProfilesStatusRollup, appleDeclarationsStatusRollup} {
		var rowsChanged, orphansRemoved int64
		// exec runs stmt with the IN (?) bound to hostUUIDs and returns the number of affected rows.
		exec := func(stmt string, hostUUIDs []string) (int64, error) {
			stmt, args, err := sqlx.In(stmt, hostUUIDs)
			if err != nil {
				return 0, err
			}
			res, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
			if err != nil {
				return 0, err
			}
			n, _ := res.RowsAffected()
			return n, nil
		}

		// Pass 1: recompute the rollup for every host that currently has source rows.
		cursor := ""
		for {
			var hostUUIDs []string
			if err := sqlx.SelectContext(ctx, ds.writer(ctx), &hostUUIDs, `
SELECT DISTINCT host_uuid FROM `+r.sourceTable+` WHERE host_uuid > ? ORDER BY host_uuid LIMIT ?`,
				cursor, batchSize); err != nil {
				return ctxerr.Wrapf(ctx, err, "paging hosts of %s for status reconcile", r.sourceTable)
			}
			if len(hostUUIDs) == 0 {
				break
			}
			n, err := exec(r.upsertStmt, hostUUIDs)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "reconciling %s", r.table)
			}
			rowsChanged += n
			if len(hostUUIDs) < batchSize {
				break
			}
			cursor = hostUUIDs[len(hostUUIDs)-1]
		}

		// Pass 2: remove rollup rows for hosts that no longer have any source rows. Candidates come from a non-locking read; the
		// DELETE re-checks NOT EXISTS at execution time.
		cursor = ""
		for {
			var candidateUUIDs []string
			if err := sqlx.SelectContext(ctx, ds.writer(ctx), &candidateUUIDs, `
SELECT r.host_uuid
FROM `+r.table+` r
LEFT JOIN `+r.sourceTable+` s ON s.host_uuid = r.host_uuid
WHERE r.host_uuid > ? AND s.host_uuid IS NULL
ORDER BY r.host_uuid LIMIT ?`,
				cursor, batchSize); err != nil {
				return ctxerr.Wrapf(ctx, err, "paging orphan %s rows", r.table)
			}
			if len(candidateUUIDs) == 0 {
				break
			}
			n, err := exec(r.orphanDeleteStmt(), candidateUUIDs)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "removing orphan %s rows", r.table)
			}
			orphansRemoved += n
			if len(candidateUUIDs) < batchSize {
				break
			}
			cursor = candidateUUIDs[len(candidateUUIDs)-1]
		}

		if rowsChanged > 0 || orphansRemoved > 0 {
			ds.logger.InfoContext(ctx, "reconciled apple status rollup",
				"table", r.table, "rows_changed", rowsChanged, "orphans_removed", orphansRemoved)
		}
	}
	return nil
}

func (ds *Datastore) GetMDMAppleProfilesSummary(ctx context.Context, teamID *uint) (*fleet.MDMProfilesSummary, error) {
	diskEncryptionConfig, err := ds.GetConfigEnableDiskEncryption(ctx, teamID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get disk encryption settings for profiles summary")
	}

	stmt := `
SELECT
	COUNT(id) AS count,
	%s AS status
FROM
	hosts h
	%s
	%s
	%s
	%s
	LEFT JOIN host_disk_encryption_keys hdek ON h.id = hdek.host_id
	LEFT JOIN host_disks hd ON h.id = hd.host_id
WHERE
	platform IN('darwin', 'ios', 'ipados', 'tvos') AND %s
GROUP BY
	status HAVING status IS NOT NULL`

	teamFilter := "team_id IS NULL"
	if teamID != nil && *teamID > 0 {
		teamFilter = fmt.Sprintf("team_id = %d", *teamID)
	}

	stmt = fmt.Sprintf(stmt, sqlCaseMDMAppleStatus(diskEncryptionConfig), sqlJoinMDMAppleProfilesStatus(), sqlJoinMDMAppleDeclarationsStatus(), sqlJoinRecoveryLockStatus(), sqlJoinDeviceNameStatus(), teamFilter)

	var dest []struct {
		Count  uint   `db:"count"`
		Status string `db:"status"`
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &dest, stmt); err != nil {
		return nil, err
	}

	byStatus := make(map[string]uint)
	for _, s := range dest {
		if _, ok := byStatus[s.Status]; ok {
			return nil, fmt.Errorf("duplicate status %s", s.Status)
		}
		byStatus[s.Status] = s.Count
	}

	var res fleet.MDMProfilesSummary
	for s, c := range byStatus {
		switch fleet.MDMDeliveryStatus(s) {
		case fleet.MDMDeliveryFailed:
			res.Failed = c
		case fleet.MDMDeliveryPending:
			res.Pending = c
		case fleet.MDMDeliveryVerifying:
			res.Verifying = c
		case fleet.MDMDeliveryVerified:
			res.Verified = c
		default:
			return nil, fmt.Errorf("unknown status %s", s)
		}
	}

	return &res, nil
}

func subqueryFileVaultVerifying(cfg fleet.DiskEncryptionConfig) (string, []any) {
	// profile delivered and encryption unknown, or profile verifying and
	// encryption confirmed — mirrors PopulateOSSettingsAndMacOSSettings, see
	// https://github.com/fleetdm/fleet/issues/45369
	confirmed, _, unknown := fileVaultVerificationPredicates(cfg)
	sql := `
            SELECT
                1 FROM host_mdm_apple_profiles hmap
            WHERE
                h.uuid = hmap.host_uuid
                AND hmap.profile_identifier = ?
                AND hmap.operation_type = ?
                AND (
		  (hmap.status IN (?, ?) AND ` + unknown + `)
		  OR
		  (hmap.status = ? AND ` + confirmed + `)
		)`
	args := []any{
		mobileconfig.FleetFileVaultPayloadIdentifier, // profile_identifier
		fleet.MDMOperationTypeInstall,                // operation_type
		fleet.MDMDeliveryVerifying,                   // branch 1: status IN
		fleet.MDMDeliveryVerified,                    // branch 1: status IN
		fleet.MDMDeliveryVerifying,                   // branch 2: status =
	}
	return sql, args
}

func subqueryFileVaultVerified(cfg fleet.DiskEncryptionConfig) (string, []any) {
	confirmed, _, _ := fileVaultVerificationPredicates(cfg)
	sql := `
            SELECT
                1 FROM host_mdm_apple_profiles hmap
            WHERE
                h.uuid = hmap.host_uuid
                AND ` + confirmed + `
                AND hmap.profile_identifier = ?
                AND hmap.status = ?
                AND hmap.operation_type = ?`
	args := []any{
		mobileconfig.FleetFileVaultPayloadIdentifier,
		fleet.MDMDeliveryVerified,
		fleet.MDMOperationTypeInstall,
	}
	return sql, args
}

func subqueryFileVaultActionRequired(cfg fleet.DiskEncryptionConfig) (string, []any) {
	_, notConfirmed, _ := fileVaultVerificationPredicates(cfg)
	sql := `
            SELECT
                1 FROM host_mdm_apple_profiles hmap
            WHERE
                h.uuid = hmap.host_uuid
                AND ` + notConfirmed + `
                AND hmap.profile_identifier = ?
                AND (hmap.status = ? OR hmap.status = ?)
                AND hmap.operation_type = ?`
	args := []any{
		mobileconfig.FleetFileVaultPayloadIdentifier,
		fleet.MDMDeliveryVerifying,
		fleet.MDMDeliveryVerified,
		fleet.MDMOperationTypeInstall,
	}
	return sql, args
}

func subqueryFileVaultEnforcing() (string, []any) {
	sql := `
            SELECT
                1 FROM host_mdm_apple_profiles hmap
            WHERE
                h.uuid = hmap.host_uuid
                AND hmap.profile_identifier = ?
                AND (hmap.status IS NULL OR hmap.status = ?)
                AND hmap.operation_type = ?
		`
	args := []any{
		mobileconfig.FleetFileVaultPayloadIdentifier,
		fleet.MDMDeliveryPending,
		fleet.MDMOperationTypeInstall,
	}
	return sql, args
}

func subqueryFileVaultFailed() (string, []any) {
	sql := `
            SELECT
                1 FROM host_mdm_apple_profiles hmap
            WHERE
			    h.uuid = hmap.host_uuid
                AND hmap.profile_identifier = ?
                AND hmap.status = ?`
	args := []any{mobileconfig.FleetFileVaultPayloadIdentifier, fleet.MDMDeliveryFailed}
	return sql, args
}

func subqueryFileVaultRemovingEnforcement(cfg fleet.DiskEncryptionConfig) (string, []any) {
	// a delivered profile in a fleet that delivers none is awaiting removal
	deliveredAwaitingRemoval := `FALSE`
	if cfg.MacOSFileVaultOff() {
		deliveredAwaitingRemoval = `TRUE`
	}
	sql := `
            SELECT
                1 FROM host_mdm_apple_profiles hmap
            WHERE
                h.uuid = hmap.host_uuid
                AND hmap.profile_identifier = ?
                AND (
		  (hmap.operation_type = ? AND (hmap.status IS NULL OR hmap.status = ?))
		  OR
		  (hmap.operation_type = ? AND hmap.status IN (?, ?) AND ` + deliveredAwaitingRemoval + `)
		)`
	args := []any{
		mobileconfig.FleetFileVaultPayloadIdentifier,
		fleet.MDMOperationTypeRemove, fleet.MDMDeliveryPending,
		fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying, fleet.MDMDeliveryVerified,
	}
	return sql, args
}

func (ds *Datastore) GetMDMAppleFileVaultSummary(ctx context.Context, teamID *uint) (*fleet.MDMAppleFileVaultSummary, error) {
	diskEncryptionConfig, err := ds.GetConfigEnableDiskEncryption(ctx, teamID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get disk encryption settings for filevault summary")
	}
	sqlFmt := `
SELECT
    COUNT(
        CASE WHEN EXISTS (%s)
            THEN 1
        END) AS verified,
    COUNT(
        CASE WHEN EXISTS (%s)
            THEN 1
        END) AS verifying,
    COUNT(
        CASE WHEN EXISTS (%s)
            THEN 1
        END) AS action_required,
    COUNT(
        CASE WHEN EXISTS (%s)
            THEN 1
        END) AS enforcing,
    COUNT(
		CASE WHEN EXISTS (%s)
            THEN 1
        END) AS failed,
    COUNT(
        CASE WHEN EXISTS (%s)
            THEN 1
        END) AS removing_enforcement
FROM
    hosts h
    LEFT JOIN host_disk_encryption_keys hdek ON h.id = hdek.host_id
    LEFT JOIN host_disks hd ON h.id = hd.host_id
	LEFT JOIN host_mdm hm ON h.id = hm.host_id
	LEFT JOIN nano_enrollments ne ON ne.id = h.uuid AND ne.enabled = 1 AND ne.type IN ('Device', 'User Enrollment (Device)')
WHERE
    h.platform = 'darwin' AND ne.id IS NOT NULL AND hm.enrolled = 1 AND %s`

	var args []any
	subqueryVerified, subqueryVerifiedArgs := subqueryFileVaultVerified(diskEncryptionConfig)
	args = append(args, subqueryVerifiedArgs...)
	subqueryVerifying, subqueryVerifyingArgs := subqueryFileVaultVerifying(diskEncryptionConfig)
	args = append(args, subqueryVerifyingArgs...)
	subqueryActionRequired, subqueryActionRequiredArgs := subqueryFileVaultActionRequired(diskEncryptionConfig)
	args = append(args, subqueryActionRequiredArgs...)
	subqueryEnforcing, subqueryEnforcingArgs := subqueryFileVaultEnforcing()
	args = append(args, subqueryEnforcingArgs...)
	subqueryFailed, subqueryFailedArgs := subqueryFileVaultFailed()
	args = append(args, subqueryFailedArgs...)
	subqueryRemovingEnforcement, subqueryRemovingEnforcementArgs := subqueryFileVaultRemovingEnforcement(diskEncryptionConfig)
	args = append(args, subqueryRemovingEnforcementArgs...)

	teamFilter := "h.team_id IS NULL"
	if teamID != nil && *teamID > 0 {
		teamFilter = "h.team_id = ?"
		args = append(args, *teamID)
	}

	stmt := fmt.Sprintf(sqlFmt, subqueryVerified, subqueryVerifying, subqueryActionRequired, subqueryEnforcing, subqueryFailed, subqueryRemovingEnforcement, teamFilter)

	var res fleet.MDMAppleFileVaultSummary
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &res, stmt, args...); err != nil {
		return nil, err
	}

	return &res, nil
}
