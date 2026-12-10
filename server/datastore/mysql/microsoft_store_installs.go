package mysql

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// Microsoft Store app installs run through the software install queue: a software_install or software_uninstall row
// with vpp_app_team_id set and software_installer_id NULL.

type storeAppVersionForEnqueue struct {
	TitleID   *uint   `db:"title_id"`
	TitleName string  `db:"title_name"`
	Source    *string `db:"source"`
}

// lockStoreAppVersionForEnqueue loads a Microsoft Store app version and locks it, so a version delete that cancels
// queued rows can't commit between this check and the queue insert.
func lockStoreAppVersionForEnqueue(ctx context.Context, tx sqlx.ExtContext, vppAppTeamID uint) (*storeAppVersionForEnqueue, error) {
	var v storeAppVersionForEnqueue
	err := sqlx.GetContext(ctx, tx, &v, `
SELECT
	va.title_id, COALESCE(st.name, va.name) AS title_name, st.source
FROM
	vpp_apps_teams vat
	JOIN vpp_apps va ON va.adam_id = vat.adam_id AND va.platform = vat.platform
	LEFT JOIN software_titles st ON st.id = va.title_id
WHERE vat.id = ? AND vat.platform = 'windows'
FOR SHARE OF vat`, vppAppTeamID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notFound("VPPApp").WithID(vppAppTeamID)
		}
		return nil, ctxerr.Wrap(ctx, err, "lock Microsoft Store app version")
	}
	return &v, nil
}

func (ds *Datastore) checkHostExistsForEnqueue(ctx context.Context, hostID uint) error {
	var hostExists bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &hostExists, `SELECT 1 FROM hosts WHERE id = ?`, hostID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return notFound("Host").WithID(hostID)
		}
		return ctxerr.Wrap(ctx, err, "checking if host exists")
	}
	return nil
}

func (ds *Datastore) InsertMicrosoftStoreAppInstallRequest(ctx context.Context, hostID, vppAppTeamID uint, opts fleet.HostSoftwareInstallOptions) (string, error) {
	const (
		insertUAStmt = `
INSERT INTO upcoming_activities
	(host_id, priority, user_id, fleet_initiated, activity_type, execution_id, payload)
VALUES
	(?, ?, ?, ?, 'software_install', ?,
		JSON_OBJECT(
			'self_service', ?,
			'installer_filename', '',
			'version', 'Latest',
			'software_title_name', ?,
			'source', ?,
			'with_retries', ?,
			'override_pre_install_query', ?,
			'user', (SELECT JSON_OBJECT('name', name, 'email', email, 'gravatar_url', gravatar_url) FROM users WHERE id = ?)
		)
	)`

		insertSIUAStmt = `
INSERT INTO software_install_upcoming_activities
	(upcoming_activity_id, vpp_app_team_id, policy_id, software_title_id)
VALUES
	(?, ?, ?, ?)`
	)

	if err := ds.checkHostExistsForEnqueue(ctx, hostID); err != nil {
		return "", err
	}

	var userID *uint
	if opts.UserID != nil {
		userID = opts.UserID
	} else if ctxUser := authz.UserFromContext(ctx); ctxUser != nil && opts.PolicyID == nil {
		userID = &ctxUser.ID
	}
	execID := uuid.NewString()

	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		version, err := lockStoreAppVersionForEnqueue(ctx, tx, vppAppTeamID)
		if err != nil {
			return err
		}

		res, err := tx.ExecContext(ctx, insertUAStmt,
			hostID,
			opts.Priority(),
			userID,
			opts.IsFleetInitiated(),
			execID,
			opts.SelfService,
			version.TitleName,
			version.Source,
			opts.WithRetries,
			opts.OverridePreInstallQuery,
			userID,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "insert Microsoft Store app install request")
		}

		activityID, _ := res.LastInsertId()
		if _, err := tx.ExecContext(ctx, insertSIUAStmt, activityID, vppAppTeamID, opts.PolicyID, version.TitleID); err != nil {
			return ctxerr.Wrap(ctx, err, "insert Microsoft Store app install request join table")
		}

		// deferred activations are picked up by the fleet-initiated release cron within its per-minute budget
		if !opts.DeferActivation {
			if _, err := ds.activateNextUpcomingActivity(ctx, tx, hostID, ""); err != nil {
				return ctxerr.Wrap(ctx, err, "activate next activity")
			}
		}
		return nil
	})
	return execID, ctxerr.Wrap(ctx, err, "inserting new Microsoft Store app install request")
}

func (ds *Datastore) InsertMicrosoftStoreAppUninstallRequest(ctx context.Context, executionID string, hostID, vppAppTeamID uint, selfService bool) error {
	const (
		insertUAStmt = `
INSERT INTO upcoming_activities
	(host_id, priority, user_id, fleet_initiated, activity_type, execution_id, payload)
VALUES
	(?, ?, ?, ?, 'software_uninstall', ?,
		JSON_OBJECT(
			'installer_filename', '',
			'version', 'unknown',
			'software_title_name', ?,
			'source', ?,
			'user', (SELECT JSON_OBJECT('name', name, 'email', email, 'gravatar_url', gravatar_url) FROM users WHERE id = ?),
			'self_service', ?
		)
	)`

		insertSIUAStmt = `
INSERT INTO software_install_upcoming_activities
	(upcoming_activity_id, vpp_app_team_id, software_title_id)
VALUES
	(?, ?, ?)`
	)

	if err := ds.checkHostExistsForEnqueue(ctx, hostID); err != nil {
		return err
	}

	var userID *uint
	if ctxUser := authz.UserFromContext(ctx); ctxUser != nil {
		userID = &ctxUser.ID
	}

	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		version, err := lockStoreAppVersionForEnqueue(ctx, tx, vppAppTeamID)
		if err != nil {
			return err
		}

		res, err := tx.ExecContext(ctx, insertUAStmt,
			hostID,
			// uninstalls are always user-initiated, so they rank with other user-initiated activities
			fleet.UserInitiatedActivityPriority,
			userID,
			false,
			executionID,
			version.TitleName,
			version.Source,
			userID,
			selfService,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "insert Microsoft Store app uninstall request")
		}

		activityID, _ := res.LastInsertId()
		if _, err := tx.ExecContext(ctx, insertSIUAStmt, activityID, vppAppTeamID, version.TitleID); err != nil {
			return ctxerr.Wrap(ctx, err, "insert Microsoft Store app uninstall request join table")
		}

		if _, err := ds.activateNextUpcomingActivity(ctx, tx, hostID, ""); err != nil {
			return ctxerr.Wrap(ctx, err, "activate next activity")
		}
		return nil
	})
	return ctxerr.Wrap(ctx, err, "inserting new Microsoft Store app uninstall request")
}

func (ds *Datastore) HostHasActiveStoreAppInstall(ctx context.Context, hostID uint) (bool, error) {
	// pending_install holds from activation until a result, and excludes canceled, removed, failed pre-install query,
	// finished, and uninstall rows. Queued installs have no row here yet, and fleetd only downloads after activation.
	var ok bool
	err := sqlx.GetContext(ctx, ds.reader(ctx), &ok, `
SELECT 1 FROM host_software_installs
WHERE host_id = ? AND software_installer_id IS NULL
	AND vpp_app_team_id IS NOT NULL
	AND uninstall = 0
	AND status = 'pending_install'
LIMIT 1`, hostID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, ctxerr.Wrap(ctx, err, "check active Microsoft Store app install")
	}
	return true, nil
}

func (ds *Datastore) MapStoreAppTitlesPending(ctx context.Context, hostID uint) (map[uint]struct{}, error) {
	// Activated installs and uninstalls keep their upcoming_activities row until a result, so the queue covers both;
	// the history branch catches a pending row whose queue row is already gone.
	var titleIDs []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &titleIDs, `
SELECT siua.software_title_id
FROM upcoming_activities ua
	JOIN software_install_upcoming_activities siua ON siua.upcoming_activity_id = ua.id
WHERE ua.host_id = ?
	AND ua.activity_type IN ('software_install', 'software_uninstall')
	AND siua.vpp_app_team_id IS NOT NULL
	AND siua.software_title_id IS NOT NULL

UNION

SELECT software_title_id
FROM host_software_installs
WHERE host_id = ? AND software_installer_id IS NULL
	AND vpp_app_team_id IS NOT NULL
	AND status IN ('pending_install', 'pending_uninstall')
	AND software_title_id IS NOT NULL`, hostID, hostID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list host pending Microsoft Store app titles")
	}
	m := make(map[uint]struct{}, len(titleIDs))
	for _, id := range titleIDs {
		m[id] = struct{}{}
	}
	return m, nil
}

func (ds *Datastore) MapStoreAppTitlesRecentlyInstalled(ctx context.Context, hostID uint, seconds int) (map[uint]struct{}, error) {
	// status is NULL for removed rows, which should be reinstalled rather than throttled.
	var titleIDs []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &titleIDs, `
SELECT DISTINCT software_title_id
FROM host_software_installs
WHERE host_id = ? AND software_installer_id IS NULL
	AND vpp_app_team_id IS NOT NULL
	AND status = 'installed'
	AND software_title_id IS NOT NULL
	AND updated_at >= NOW(6) - INTERVAL ? SECOND`, hostID, seconds); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list host recently installed Microsoft Store app titles")
	}
	m := make(map[uint]struct{}, len(titleIDs))
	for _, id := range titleIDs {
		m[id] = struct{}{}
	}
	return m, nil
}

func (ds *Datastore) CountHostStoreAppInstallAttempts(ctx context.Context, hostID, vppAppTeamID, policyID uint) (int, error) {
	// Only count attempts from the current retry sequence, as CountHostSoftwareInstallAttempts does.
	var count int
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &count, `
SELECT COUNT(*)
FROM host_software_installs
WHERE vpp_app_team_id = ?
	AND host_id = ?
	AND policy_id = ?
	AND removed = 0
	AND canceled = 0
	AND host_deleted_at IS NULL
	AND (attempt_number > 0 OR attempt_number IS NULL)`, vppAppTeamID, hostID, policyID); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "count host Microsoft Store app install attempts")
	}
	return count, nil
}

func (ds *Datastore) CountRecentPolicyStoreAppInstallAttempts(ctx context.Context, hostID, vppAppTeamID uint, window time.Duration) (int, error) {
	var count int
	// Read from primary: replica lag could let one install past the attempt budget.
	if err := sqlx.GetContext(ctx, ds.writer(ctx), &count, `
SELECT COUNT(*)
FROM host_software_installs
WHERE vpp_app_team_id = ?
	AND host_id = ?
	AND policy_id IS NOT NULL
	AND status IN ('installed', 'failed_install')
	AND created_at >= NOW(6) - INTERVAL ? SECOND`, vppAppTeamID, hostID, int(window.Seconds())); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "count recent policy Microsoft Store app install attempts")
	}
	return count, nil
}

func (ds *Datastore) ResetNonPolicyStoreAppInstallAttempts(ctx context.Context, hostID, vppAppTeamID uint) error {
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		// attempt_number 0 marks the old sequence as superseded by a new install request. updated_at is kept so an old
		// success doesn't look recent to the policy cooldown.
		if _, err := tx.ExecContext(ctx, `
UPDATE host_software_installs
SET attempt_number = 0, updated_at = updated_at
WHERE vpp_app_team_id = ?
	AND host_id = ?
	AND policy_id IS NULL
	AND (attempt_number > 0 OR attempt_number IS NULL)`, vppAppTeamID, hostID); err != nil {
			return ctxerr.Wrap(ctx, err, "reset non-policy Microsoft Store app install attempts")
		}

		// Cancel activated pending retries so the new install isn't blocked behind them.
		var executionIDs []string
		if err := sqlx.SelectContext(ctx, tx, &executionIDs, `
SELECT ua.execution_id
FROM upcoming_activities ua
	JOIN software_install_upcoming_activities siua ON ua.id = siua.upcoming_activity_id
WHERE ua.host_id = ?
	AND siua.vpp_app_team_id = ?
	AND siua.policy_id IS NULL
	AND ua.activity_type = 'software_install'
	AND ua.activated_at IS NOT NULL`, hostID, vppAppTeamID); err != nil {
			return ctxerr.Wrap(ctx, err, "query pending non-policy Microsoft Store app install retries")
		}
		for i, execID := range executionIDs {
			// only the last cancellation activates the next activity, the others would activate one about to be canceled
			activateNext := i == len(executionIDs)-1
			if _, err := ds.cancelHostUpcomingActivity(ctx, tx, hostID, execID, activateNext); err != nil {
				return ctxerr.Wrap(ctx, err, "cancel pending non-policy Microsoft Store app install retry")
			}
		}
		return nil
	})
}

// cancelPendingStoreAppInstallsDB cancels the queued and activated Microsoft Store installs and uninstalls of the given
// versions, limited to hostIDs when set, as runInstallerUpdateSideEffectsInTransaction does for a package. It fails
// their setup experience items so setup doesn't wait on them. It returns the hosts whose activated activity it
// removed; the caller activates their next activity after commit.
func cancelPendingStoreAppInstallsDB(ctx context.Context, tx sqlx.ExtContext, vppAppTeamIDs, hostIDs []uint) ([]uint, error) {
	if len(vppAppTeamIDs) == 0 {
		return nil, nil
	}
	hsiFilter, uaFilter := "hsi.vpp_app_team_id IN (?)", "siua.vpp_app_team_id IN (?)"
	filterArgs := []any{vppAppTeamIDs}
	if len(hostIDs) > 0 {
		hsiFilter += " AND hsi.host_id IN (?)"
		uaFilter += " AND ua.host_id IN (?)"
		filterArgs = append(filterArgs, hostIDs)
	}
	exec := func(stmt, desc string, args ...any) error {
		stmt, args, err := sqlx.In(stmt, append(args, filterArgs...)...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build "+desc)
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, desc)
		}
		return nil
	}

	if err := exec(`DELETE FROM host_script_results WHERE execution_id IN (
	SELECT hsi.execution_id FROM host_software_installs hsi WHERE hsi.status = 'pending_uninstall' AND `+hsiFilter+`)`,
		"delete pending Microsoft Store app uninstall scripts"); err != nil {
		return nil, err
	}

	if err := exec(`UPDATE setup_experience_status_results sesr
	JOIN upcoming_activities ua ON ua.execution_id = sesr.host_software_installs_execution_id
	JOIN software_install_upcoming_activities siua ON siua.upcoming_activity_id = ua.id
SET sesr.status = ?
WHERE ua.activity_type = 'software_install' AND sesr.status NOT IN (?, ?, ?) AND `+uaFilter,
		"fail setup experience Microsoft Store app installs", fleet.SetupExperienceStatusFailure,
		fleet.SetupExperienceStatusSuccess, fleet.SetupExperienceStatusFailure, fleet.SetupExperienceStatusCancelled); err != nil {
		return nil, err
	}

	if err := exec(`UPDATE host_software_installs hsi SET hsi.canceled = 1
WHERE hsi.status IN ('pending_install', 'pending_uninstall') AND `+hsiFilter,
		"cancel pending Microsoft Store app installs and uninstalls"); err != nil {
		return nil, err
	}

	// A locking read sees rows committed after the transaction's snapshot, the same rows the delete below removes.
	stmt, args, err := sqlx.In(`SELECT DISTINCT ua.host_id
FROM upcoming_activities ua
	JOIN software_install_upcoming_activities siua ON siua.upcoming_activity_id = ua.id
WHERE ua.activated_at IS NOT NULL
	AND ua.activity_type IN ('software_install', 'software_uninstall')
	AND `+uaFilter+`
FOR UPDATE`, filterArgs...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build select hosts with activated Microsoft Store app installs")
	}
	var affectedHostIDs []uint
	if err := sqlx.SelectContext(ctx, tx, &affectedHostIDs, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select hosts with activated Microsoft Store app installs")
	}

	if err := exec(`DELETE ua FROM upcoming_activities ua
	JOIN software_install_upcoming_activities siua ON siua.upcoming_activity_id = ua.id
WHERE ua.activity_type IN ('software_install', 'software_uninstall') AND `+uaFilter,
		"delete upcoming Microsoft Store app installs and uninstalls"); err != nil {
		return nil, err
	}
	return affectedHostIDs, nil
}

// cancelStoreAppInstallsOnTeamChangeDB cancels the hosts' pending Microsoft Store installs and uninstalls of versions
// outside the destination fleet, including deleted versions. It returns the hosts that need their next activity
// activated after commit.
func cancelStoreAppInstallsOnTeamChangeDB(ctx context.Context, tx sqlx.ExtContext, hostIDs []uint, teamID *uint) ([]uint, error) {
	if len(hostIDs) == 0 {
		return nil, nil
	}
	var globalOrTeamID uint
	if teamID != nil {
		globalOrTeamID = *teamID
	}
	stmt, args, err := sqlx.In(`
SELECT DISTINCT siua.vpp_app_team_id
FROM upcoming_activities ua
	JOIN software_install_upcoming_activities siua ON siua.upcoming_activity_id = ua.id
	LEFT JOIN vpp_apps_teams vat ON vat.id = siua.vpp_app_team_id
WHERE ua.host_id IN (?)
	AND ua.activity_type IN ('software_install', 'software_uninstall')
	AND siua.vpp_app_team_id IS NOT NULL
	AND (vat.id IS NULL OR vat.global_or_team_id <> ?)`, hostIDs, globalOrTeamID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build select Microsoft Store app versions to cancel on fleet change")
	}
	var versionIDs []uint
	if err := sqlx.SelectContext(ctx, tx, &versionIDs, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select Microsoft Store app versions to cancel on fleet change")
	}
	return cancelPendingStoreAppInstallsDB(ctx, tx, versionIDs, hostIDs)
}

// storeAppVersionHostStatusesQuery selects the status of each host's latest Microsoft Store install or uninstall among
// :version_ids, counting only versions in the host's current fleet. A queued or activated activity wins over history.
// Uninstall statuses keep their own values. Title counts and host list filters share it so they match.
const storeAppVersionHostStatusesQuery = `
WITH
upcoming AS (
	SELECT ua.host_id, MAX(ua.id) AS id
	FROM upcoming_activities ua
		JOIN software_install_upcoming_activities siua ON siua.upcoming_activity_id = ua.id
		JOIN vpp_apps_teams vat ON vat.id = siua.vpp_app_team_id
		JOIN hosts h ON h.id = ua.host_id
	WHERE siua.vpp_app_team_id IN (:version_ids)
		AND ua.activity_type IN ('software_install', 'software_uninstall')
		AND COALESCE(h.team_id, 0) = vat.global_or_team_id
	GROUP BY ua.host_id
),
past AS (
	SELECT hsi.host_id, MAX(hsi.id) AS id
	FROM host_software_installs hsi
		JOIN vpp_apps_teams vat ON vat.id = hsi.vpp_app_team_id
		JOIN hosts h ON h.id = hsi.host_id
	WHERE hsi.vpp_app_team_id IN (:version_ids)
		AND hsi.canceled = 0 AND hsi.removed = 0 AND hsi.host_deleted_at IS NULL
		AND COALESCE(h.team_id, 0) = vat.global_or_team_id
	GROUP BY hsi.host_id
)
SELECT
	u.host_id,
	siua.vpp_app_team_id,
	IF(ua.activity_type = 'software_install', 'pending_install', 'pending_uninstall') AS status
FROM upcoming u
	JOIN upcoming_activities ua ON ua.id = u.id
	JOIN software_install_upcoming_activities siua ON siua.upcoming_activity_id = ua.id

UNION ALL

-- a successful uninstall has a NULL status, so the host drops out
SELECT p.host_id, hsi.vpp_app_team_id, hsi.status
FROM past p
	JOIN host_software_installs hsi ON hsi.id = p.id
WHERE hsi.status IS NOT NULL
	AND p.host_id NOT IN (SELECT host_id FROM upcoming)`
