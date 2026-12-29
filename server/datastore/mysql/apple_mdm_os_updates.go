package mysql

// Apple OS updates in the datastore.
//
// Belongs here: the OS versions Apple offers, the update target of each host and its
// reconciliation, OS update settings by serial, and tracking of custom profiles or declarations
// that configure software updates.
//
// Does not belong here: storing the declarations themselves (apple_mdm_declarations.go).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	common_mdm "github.com/fleetdm/fleet/v4/server/mdm"

	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) GetMDMAppleOSUpdatesSettingsByHostSerial(ctx context.Context, serial string) (string, *fleet.AppleOSUpdateSettings, error) {
	stmt := `
SELECT
	team_id, platform
FROM
	hosts h
JOIN
	host_dep_assignments hdep ON h.id = host_id
WHERE
	h.hardware_serial = ? AND deleted_at IS NULL AND h.platform IN ('darwin', 'ios', 'ipados', 'tvos')
LIMIT 1`

	var dest struct {
		TeamID   *uint  `db:"team_id"`
		Platform string `db:"platform"`
	}
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &dest, stmt, serial); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// The host may not be an Apple host, or may not have a DEP assignment
			// yet (e.g. the enrollment request arrived before the host/DEP
			// assignment row was created or replicated). Return a not-found error
			// so callers can skip the OS updates check and allow enrollment to
			// proceed.
			return "", nil, ctxerr.Wrap(ctx, notFound("Host").WithName(serial), "getting team id for host")
		}
		return "", nil, ctxerr.Wrap(ctx, err, "getting team id for host")
	}

	var settings fleet.AppleOSUpdateSettings
	if dest.TeamID == nil {
		// use the global settings
		ac, err := ds.AppConfig(ctx)
		if err != nil {
			return "", nil, ctxerr.Wrap(ctx, err, "getting app config for os update settings")
		}
		switch dest.Platform {
		case "ios":
			settings = ac.MDM.IOSUpdates
		case "ipados":
			settings = ac.MDM.IPadOSUpdates
		case "darwin":
			settings = ac.MDM.MacOSUpdates
		case "tvos":
			settings = ac.MDM.TvOSUpdates
		default:
			return "", nil, ctxerr.New(ctx, fmt.Sprintf("unsupported platform %s", dest.Platform))
		}
	} else {
		// use the team settings
		tm, err := ds.TeamLite(ctx, *dest.TeamID)
		if err != nil {
			return "", nil, ctxerr.Wrap(ctx, err, "getting team os update settings")
		}
		switch dest.Platform {
		case "ios":
			settings = tm.Config.MDM.IOSUpdates
		case "ipados":
			settings = tm.Config.MDM.IPadOSUpdates
		case "darwin":
			settings = tm.Config.MDM.MacOSUpdates
		case "tvos":
			settings = tm.Config.MDM.TvOSUpdates
		default:
			return "", nil, ctxerr.New(ctx, fmt.Sprintf("unsupported platform %s", dest.Platform))
		}
	}

	return dest.Platform, &settings, nil
}

func (ds *Datastore) HasAppleUpdateConfigProfileConfigured(ctx context.Context, teamID uint) (bool, error) {
	const stmt = `
	SELECT COUNT(*) > 0 FROM mdm_configuration_profile_update_settings mcpus
    	INNER JOIN mdm_apple_declarations mad ON mad.declaration_uuid = mcpus.apple_declaration_uuid
	WHERE mad.team_id = ?`

	var configured bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &configured, stmt, teamID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "check if apple update config profile is configured")
	}

	return configured, nil
}

// trackAppleUpdateConfigProfileDB records declUUID as the team's OS-update
// declaration within the caller's transaction
func trackAppleUpdateConfigProfileDB(ctx context.Context, tx sqlx.ExtContext, teamID uint, declUUID string) error {
	const insertStmt = `INSERT INTO mdm_configuration_profile_update_settings (apple_declaration_uuid) VALUES (?)
		ON DUPLICATE KEY UPDATE apple_declaration_uuid = apple_declaration_uuid`
	if _, err := tx.ExecContext(ctx, insertStmt, declUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "inserting software update profile")
	}
	return nil
}

// untrackAppleUpdateConfigProfileDB removes declUUID's OS-update tracking row
// within the caller's transaction
func untrackAppleUpdateConfigProfileDB(ctx context.Context, tx sqlx.ExtContext, declUUID string) error {
	const stmt = `DELETE FROM mdm_configuration_profile_update_settings WHERE apple_declaration_uuid = ?`
	if _, err := tx.ExecContext(ctx, stmt, declUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "deleting software update profile tracking")
	}
	return nil
}

func (ds *Datastore) InsertAppleSoftwareUpdateDeviceID(ctx context.Context, hostUUID string, updateDeviceID string) error {
	if hostUUID == "" {
		return ctxerr.New(ctx, "host UUID is required")
	}

	if updateDeviceID == "" {
		return ctxerr.New(ctx, "update device ID is required")
	}

	const stmt = `
		INSERT INTO host_mdm_apple_os_updates (host_uuid, software_update_device_id) VALUES (?, ?)
			ON DUPLICATE KEY UPDATE software_update_device_id = VALUES(software_update_device_id)
	`

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID, updateDeviceID); err != nil {
		return ctxerr.Wrap(ctx, err, "inserting Apple software update device ID")
	}

	return nil
}

func (ds *Datastore) GetLastAppleOSUpdatesUpdate(ctx context.Context) (*time.Time, error) {
	const stmt = `SELECT MAX(updated_at) FROM apple_software_update_assets`

	var lastUpdate *time.Time
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &lastUpdate, stmt); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting last apple os updates update")
	}

	return lastUpdate, nil
}

func (ds *Datastore) UpsertAppleOSUpdates(ctx context.Context, updates map[string][]fleet.OSUpdateAsset) error {
	if len(updates) == 0 {
		return nil
	}

	stmt := `
		INSERT INTO apple_software_update_assets (class, product_version, build, posting_date, expiration_date, supported_devices)
			VALUES %s
			ON DUPLICATE KEY UPDATE
				posting_date = VALUES(posting_date),
				expiration_date = VALUES(expiration_date),
				supported_devices = VALUES(supported_devices),
				updated_at = NOW(6)
	`

	args := []any{}
	for class, assets := range updates {
		for _, asset := range assets {
			supportedDevices, err := json.Marshal(asset.SupportedDevices)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "marshaling supported devices")
			}
			args = append(
				args,
				class,
				asset.ProductVersion,
				asset.Build,
				asset.PostingDate,
				asset.ExpirationDate,
				supportedDevices,
			)

		}
	}

	valueStrings := []string{}
	for i := 0; i < len(args); i += 6 {
		valueStrings = append(valueStrings, "(?, ?, ?, ?, ?, ?)")
	}
	stmt = fmt.Sprintf(stmt, strings.Join(valueStrings, ","))
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "upserting apple os updates")
	}

	return nil
}

func (ds *Datastore) DeleteStaleAppleOSUpdates(ctx context.Context, updates map[string][]fleet.OSUpdateAsset) (int64, error) {
	var deleted int64
	for class, assets := range updates {
		if len(assets) == 0 {
			// Apple didn't report any asset for this class; assume the response was incomplete
			// rather than deleting every cached asset for the class.
			continue
		}

		// delete the cached assets for this class that are not in the set Apple currently reports
		args := []any{class}
		placeholders := make([]string, 0, len(assets))
		for _, asset := range assets {
			args = append(args, asset.ProductVersion, asset.Build)
			placeholders = append(placeholders, "(?, ?)")
		}
		stmt := fmt.Sprintf(`
			DELETE FROM apple_software_update_assets
			WHERE class = ? AND (product_version, build) NOT IN (%s)
		`, strings.Join(placeholders, ","))

		res, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
		if err != nil {
			return deleted, ctxerr.Wrapf(ctx, err, "deleting stale apple os updates for class %s", class)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return deleted, ctxerr.Wrapf(ctx, err, "counting deleted apple os updates for class %s", class)
		}
		deleted += n
	}

	return deleted, nil
}

func (ds *Datastore) ListAppleOSUpdateAssets(ctx context.Context) (map[string][]fleet.AppleSoftwareUpdateAsset, error) {
	// we do N selects, one for each class of OS updates
	classes := []string{"macos", "ios"}

	results := make(map[string][]fleet.AppleSoftwareUpdateAsset, len(classes))
	for _, class := range classes {
		var assets []fleet.AppleSoftwareUpdateAsset
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &assets, `
			SELECT product_version, build, posting_date, expiration_date, supported_devices, first_seen_at, updated_at
			FROM apple_software_update_assets
			WHERE class = ?
			ORDER BY posting_date DESC
		`, class); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "listing apple os update assets")
		}
		results[class] = assets
	}

	return results, nil
}

func (ds *Datastore) ListAppleOSUpdateHostsForReconcile(ctx context.Context, cursor string, batchSize int, teamsWithLatest map[string]map[uint]int) ([]*fleet.AppleSoftwareUpdateHost, error) {
	var stmt strings.Builder
	stmt.WriteString(`
		SELECT 
			hmaou.host_uuid,
			hmaou.software_update_device_id,
			hmaou.target_os_version,
			hmaou.target_deadline,
			hmaou.resolved_at,
			IFNULL(h.team_id, 0) AS team_id,
			h.platform
		FROM host_mdm_apple_os_updates hmaou
			INNER JOIN hosts h ON h.uuid = hmaou.host_uuid
		WHERE 
			hmaou.host_uuid > ? AND (
				(hmaou.target_os_version != '' OR hmaou.resolved_at IS NOT NULL) -- include hosts not part of a team that already has a target update configured`)
	var args []any
	args = append(args, cursor)
	// Iterated in a fixed order so the generated statement is stable.
	for _, platform := range []string{"darwin", "ios", "ipados", "tvos"} {
		if len(teamsWithLatest[platform]) == 0 {
			continue
		}
		teamIDs := slices.Collect(maps.Keys(teamsWithLatest[platform]))
		query, inArgs, err := sqlx.In(`
			OR (h.platform = ? AND IFNULL(h.team_id, 0) IN (?))`, platform, teamIDs)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "building team filter for %s updates", platform)
		}

		stmt.WriteString(query)
		args = append(args, inArgs...)
	}

	stmt.WriteString(`
	)
		ORDER BY hmaou.host_uuid
		LIMIT ?
	`)
	args = append(args, batchSize)
	var hosts []*fleet.AppleSoftwareUpdateHost
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, stmt.String(), args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing apple os update hosts for reconcile")
	}
	return hosts, nil
}

func (ds *Datastore) SetAppleOSUpdateTargetsAndResend(ctx context.Context, targets []*fleet.ComputedAppleSoftwareUpdateHost) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		targetsToResend := make([]*fleet.ComputedAppleSoftwareUpdateHost, 0, len(targets))

		executeBatch := func(valuePart string, args []any) error {
			valuePart = strings.TrimPrefix(valuePart, ",")
			stmt := fmt.Sprintf(`
		INSERT INTO host_mdm_apple_os_updates (host_uuid, target_os_version, target_deadline, resolved_at)
		VALUES %s
			ON DUPLICATE KEY UPDATE
				target_os_version = VALUES(target_os_version),
				target_deadline = VALUES(target_deadline),
				resolved_at = VALUES(resolved_at)
		`, valuePart)

			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "upserting apple os update targets")
			}

			return nil
		}

		updateGenerateValueArgs := func(target *fleet.ComputedAppleSoftwareUpdateHost) (string, []any) {
			if target.Resend {
				targetsToResend = append(targetsToResend, target)
			}
			resolvedAt := sql.NullTime{Valid: target.ResolvedAt != nil}
			if resolvedAt.Valid {
				resolvedAt.Time = *target.ResolvedAt
			}
			return ",(?, ?, ?, ?)", []any{
				target.HostUUID,
				target.TargetOSVersion,
				target.TargetDeadline,
				resolvedAt,
			}
		}

		if err := batchProcessDB(targets, 1000, updateGenerateValueArgs, executeBatch); err != nil {
			return ctxerr.Wrap(ctx, err, "batch processing apple os update targets")
		}

		if len(targetsToResend) == 0 {
			return nil
		}

		var sb strings.Builder
		sb.WriteString("UPDATE host_mdm_apple_declarations SET status=NULL, detail='', variables_updated_at = CASE host_uuid ")
		args := make([]any, 0, len(targetsToResend)*2+len(targetsToResend))
		for _, hu := range targetsToResend {
			sb.WriteString("WHEN ? THEN ? ")
			args = append(args, hu.HostUUID, hu.ResolvedAt)
		}
		sb.WriteString("END WHERE host_uuid IN (?)")
		uuids := make([]string, len(targetsToResend))
		for i, hu := range targetsToResend {
			uuids[i] = hu.HostUUID
		}
		args = append(args, uuids)
		stmt, args, err := sqlx.In(sb.String(), args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building sql for updating apple os update hosts to resend")
		}
		declNames := common_mdm.ListFleetReservedMacOSDeclarationNames()
		declStmt, declArgs, err := sqlx.In(` AND declaration_name IN (?)`, declNames)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building declaration name filter")
		}
		stmt += declStmt
		args = append(args, declArgs...)
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "updating apple os update hosts to resend")
		}
		return nil
	})
}

func (ds *Datastore) GetAppleOSUpdateHostByUUID(ctx context.Context, hostUUID string) (*fleet.AppleSoftwareUpdateHost, error) {
	const stmt = `
		SELECT
			hmaou.host_uuid,
			hmaou.software_update_device_id,
			hmaou.target_os_version,
			hmaou.target_deadline,
			hmaou.resolved_at,
			IFNULL(h.team_id, 0) AS team_id,
			h.platform
		FROM host_mdm_apple_os_updates hmaou
			INNER JOIN hosts h ON h.uuid = hmaou.host_uuid
		WHERE hmaou.host_uuid = ?`

	var host fleet.AppleSoftwareUpdateHost
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &host, stmt, hostUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// No tracking row for this host yet; let the caller decide how to handle
			// a missing host (the DDM service treats nil as "not found").
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "getting apple os update host by uuid")
	}
	return &host, nil
}
