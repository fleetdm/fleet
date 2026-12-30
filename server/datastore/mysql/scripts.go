package mysql

import (
	"context"
	"crypto/md5" //nolint:gosec
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	constants "github.com/fleetdm/fleet/v4/pkg/scripts"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/micromdm/plist"
)

var scriptsAllowedOrderKeys = common_mysql.OrderKeyAllowlist{
	"id":         "s.id",
	"name":       "s.name",
	"created_at": "s.created_at",
	"updated_at": "s.updated_at",
}

// hostScriptDetailsAllowedOrderKeys is intentionally minimal: the service layer
// pins OrderKey to "name" before reaching this datastore method.
var hostScriptDetailsAllowedOrderKeys = common_mysql.OrderKeyAllowlist{
	"name": "s.name",
}

func (ds *Datastore) NewHostScriptExecutionRequest(ctx context.Context, request *fleet.HostScriptRequestPayload) (*fleet.HostScriptResult, error) {
	return ds.newHostScriptExecutionRequestPublic(ctx, request, false)
}

// NewInternalHostScriptExecutionRequest enqueues a host script run flagged
// as internal (fleet-initiated). Internal scripts do not appear in the
// user-facing host activity feed. Use for server-driven follow-up actions
// (e.g. cleanup scripts after MDM events) rather than user-requested runs.
func (ds *Datastore) NewInternalHostScriptExecutionRequest(ctx context.Context, request *fleet.HostScriptRequestPayload) (*fleet.HostScriptResult, error) {
	return ds.newHostScriptExecutionRequestPublic(ctx, request, true)
}

func (ds *Datastore) newHostScriptExecutionRequestPublic(ctx context.Context, request *fleet.HostScriptRequestPayload, isInternal bool) (*fleet.HostScriptResult, error) {
	var res *fleet.HostScriptResult
	return res, ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error
		if request.ScriptContentID == 0 {
			// then we are doing a sync execution, so create the contents first
			scRes, err := insertScriptContents(ctx, tx, request.ScriptContents)
			if err != nil {
				return err
			}

			id, _ := scRes.LastInsertId()
			request.ScriptContentID = uint(id) //nolint:gosec // dismiss G115
		}
		res, err = ds.newHostScriptExecutionRequest(ctx, tx, request, isInternal)
		return err
	})
}

func (ds *Datastore) newHostScriptExecutionRequest(ctx context.Context, tx sqlx.ExtContext, request *fleet.HostScriptRequestPayload, isInternal bool) (*fleet.HostScriptResult, error) {
	const (
		getStmt = `
SELECT
	ua.id, ua.host_id, ua.execution_id, ua.created_at, sua.script_id, sua.policy_id, ua.user_id,
	payload->'$.sync_request' AS sync_request,
	sc.contents as script_contents, sua.setup_experience_script_id
FROM
	upcoming_activities ua
	INNER JOIN script_upcoming_activities sua
		ON ua.id = sua.upcoming_activity_id
	INNER JOIN script_contents sc
		ON sua.script_content_id = sc.id
WHERE
	ua.id = ?
`
	)

	_, activityID, err := ds.insertNewHostScriptExecution(ctx, tx, request, isInternal)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "inserting new script execution request")
	}

	var script fleet.HostScriptResult
	err = sqlx.GetContext(ctx, tx, &script, getStmt, activityID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting the created host script activity to return")
	}

	return &script, nil
}

func (ds *Datastore) insertNewHostScriptExecution(ctx context.Context, tx sqlx.ExtContext, request *fleet.HostScriptRequestPayload, isInternal bool) (string, int64, error) {
	const (
		insUAStmt = `
INSERT INTO upcoming_activities
	(host_id, priority, user_id, fleet_initiated, activity_type, execution_id, payload)
VALUES
	(?, ?, ?, ?, 'script', ?,
		JSON_OBJECT(
			'sync_request', ?,
			'is_internal', ?,
			'user', (SELECT JSON_OBJECT('name', name, 'email', email, 'gravatar_url', gravatar_url) FROM users WHERE id = ?)
		)
	)`

		insSUAStmt = `
INSERT INTO script_upcoming_activities
	(upcoming_activity_id, script_id, script_content_id, policy_id, setup_experience_script_id)
VALUES
	(?, ?, ?, ?, ?)
`
	)

	execID := uuid.New().String()
	result, err := tx.ExecContext(ctx, insUAStmt,
		request.HostID,
		request.Priority(),
		request.UserID,
		request.PolicyID != nil, // fleet-initiated if request is via a policy failure
		execID,
		request.SyncRequest,
		isInternal,
		request.UserID,
	)
	if err != nil {
		return "", 0, ctxerr.Wrap(ctx, err, "new script upcoming activity")
	}

	activityID, _ := result.LastInsertId()
	_, err = tx.ExecContext(ctx, insSUAStmt,
		activityID,
		request.ScriptID,
		request.ScriptContentID,
		request.PolicyID,
		request.SetupExperienceScriptID,
	)
	if err != nil {
		return "", 0, ctxerr.Wrap(ctx, err, "new join script upcoming activity")
	}

	// deferred activations are picked up by the fleet-initiated release cron
	// within its per-minute budget
	if !request.DeferActivation {
		if _, err := ds.activateNextUpcomingActivity(ctx, tx, request.HostID, ""); err != nil {
			return "", 0, ctxerr.Wrap(ctx, err, "activate next activity")
		}
	}

	return execID, activityID, nil
}

func truncateScriptResult(output string) string {
	const maxOutputRuneLen = 10000
	if len(output) > utf8.UTFMax*maxOutputRuneLen {
		// truncate the bytes as we know the output is too long, no point
		// converting more bytes than needed to runes.
		output = output[len(output)-(utf8.UTFMax*maxOutputRuneLen):]
	}
	if utf8.RuneCountInString(output) > maxOutputRuneLen {
		outputRunes := []rune(output)
		output = string(outputRunes[len(outputRunes)-maxOutputRuneLen:])
	}
	return output
}

func (ds *Datastore) SetHostScriptExecutionResult(ctx context.Context, result *fleet.HostScriptResultPayload, attemptNumber *int) (*fleet.HostScriptResult,
	string, error,
) {
	const resultExistsStmt = `
	SELECT
		1
	FROM
		host_script_results
	WHERE
	 	host_id = ? AND
		execution_id = ? AND
		exit_code IS NOT NULL
`

	const updStmt = `
  UPDATE host_script_results SET
    output = ?,
    runtime = ?,
    exit_code = ?,
    timeout = ?,
    attempt_number = ?
  WHERE
    host_id = ? AND
    execution_id = ?`

	const hostMDMActionsStmt = `
  SELECT 'uninstall' AS action
  FROM
	host_software_installs
  WHERE
	execution_id = :execution_id AND host_id = :host_id
  UNION -- host_mdm_actions query (and thus row in union) must be last to avoid #25144
  SELECT
    CASE
      WHEN lock_ref = :execution_id THEN 'lock_ref'
      WHEN unlock_ref = :execution_id THEN 'unlock_ref'
      WHEN wipe_ref = :execution_id THEN 'wipe_ref'
      ELSE ''
    END AS action
  FROM
    host_mdm_actions
  WHERE
    host_id = :host_id
`

	output := truncateScriptResult(result.Output)

	var hsr *fleet.HostScriptResult
	var action string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var resultExists bool
		err := sqlx.GetContext(ctx, tx, &resultExists, resultExistsStmt, result.HostID, result.ExecutionID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ctxerr.Wrap(ctx, err, "check if host script result exists")
		}
		if resultExists {
			ds.logger.DebugContext(ctx, "duplicate script execution result sent, will be ignored (original result is preserved)",
				"host_id", result.HostID,
				"execution_id", result.ExecutionID,
			)

			// still do the activate next activity to ensure progress as there was
			// an unexpected flow if we get here.
			if _, err := ds.activateNextUpcomingActivity(ctx, tx, result.HostID, result.ExecutionID); err != nil {
				return ctxerr.Wrap(ctx, err, "activate next activity")
			}

			// succeed but leave hsr nil
			return nil
		}

		res, err := tx.ExecContext(ctx, updStmt,
			output,
			result.Runtime,
			// Windows error codes are signed 32-bit integers, but are
			// returned as unsigned integers by the windows API. The
			// software that receives them is responsible for casting
			// it to a 32-bit signed integer.
			// See /orbit/pkg/scripts/exec_windows.go
			int32(result.ExitCode), //nolint:gosec // dismiss G115
			result.Timeout,
			attemptNumber,
			result.HostID,
			result.ExecutionID,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "update host script result")
		}

		if n, _ := res.RowsAffected(); n > 0 {
			// it did update, so return the updated result
			hsr, err = ds.getHostScriptExecutionResultDB(ctx, tx, result.ExecutionID, scriptExecutionSearchOpts{IncludeCanceled: true})
			if err != nil {
				return ctxerr.Wrap(ctx, err, "load updated host script result")
			}

			// look up if that script was a lock/unlock/wipe/uninstall script for that host,
			// and if so update the host_mdm_actions table accordingly.
			namedArgs := map[string]any{
				"host_id":      result.HostID,
				"execution_id": result.ExecutionID,
			}
			stmt, args, err := sqlx.Named(hostMDMActionsStmt, namedArgs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build named query for host mdm actions")
			}
			err = sqlx.GetContext(ctx, tx, &action, stmt, args...)
			if err != nil && !errors.Is(err, sql.ErrNoRows) { // ignore ErrNoRows, refCol will be empty
				return ctxerr.Wrap(ctx, err, "lookup host script corresponding mdm action")
			}

			switch action {
			case "":
				// do nothing
			case "uninstall":
				err = ds.updateUninstallStatusFromResult(ctx, tx, result.HostID, result.ExecutionID, result.ExitCode)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "update host uninstall action based on script result")
				}
			default: // lock/unlock/wipe
				err = updateHostLockWipeStatusFromResult(ctx, tx, result.HostID, action, result.ExitCode == 0)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "update host mdm action based on script result")
				}
			}
		}

		if _, err := ds.activateNextUpcomingActivity(ctx, tx, result.HostID, result.ExecutionID); err != nil {
			return ctxerr.Wrap(ctx, err, "activate next activity")
		}

		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return hsr, action, nil
}

func (ds *Datastore) ListPendingHostScriptExecutions(ctx context.Context, hostID uint) ([]*fleet.HostScriptResult, error) {
	return ds.listUpcomingHostScriptExecutions(ctx, hostID, false)
}

func (ds *Datastore) ListReadyToExecuteScriptsForHost(ctx context.Context, hostID uint) ([]*fleet.HostScriptResult, error) {
	return ds.listUpcomingHostScriptExecutions(ctx, hostID, true)
}

func (ds *Datastore) listUpcomingHostScriptExecutions(ctx context.Context, hostID uint, onlyReadyToExecute bool) ([]*fleet.HostScriptResult, error) {
	extraWhere := ""
	if onlyReadyToExecute {
		extraWhere = " AND ua.activated_at IS NOT NULL"
	}
	// this selects software uninstalls too as they run as scripts
	listStmt := fmt.Sprintf(`
  SELECT
    id,
    host_id,
    execution_id,
    script_id,
		created_at
	FROM (
		SELECT
			ua.id,
			ua.host_id,
			ua.execution_id,
			sua.script_id,
			ua.priority,
			ua.created_at,
			IF(ua.activated_at IS NULL, 0, 1) AS topmost
		FROM
			upcoming_activities ua
			-- left join because software_uninstall has no script join
			LEFT JOIN script_upcoming_activities sua
				ON ua.id = sua.upcoming_activity_id
		WHERE
			ua.host_id = ? AND
			ua.activity_type IN ('script', 'software_uninstall')
			%s
		ORDER BY topmost DESC, priority DESC, created_at ASC) t`, extraWhere)

	var results []*fleet.HostScriptResult
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, listStmt, hostID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list pending host script executions")
	}
	return results, nil
}

func (ds *Datastore) IsExecutionPendingForHost(ctx context.Context, hostID uint, scriptID uint) (bool, error) {
	const getStmt = `
		SELECT
			1
		FROM
			upcoming_activities ua
			INNER JOIN script_upcoming_activities sua
				ON ua.id = sua.upcoming_activity_id
		WHERE
			ua.host_id = ? AND
			ua.activity_type = 'script' AND
			sua.script_id = ?
	`

	var results []*uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, getStmt, hostID, scriptID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "is execution pending for host")
	}
	return len(results) > 0, nil
}

type scriptExecutionSearchOpts struct {
	IncludeCanceled bool
	UninstallHostID uint
}

func (ds *Datastore) GetHostScriptExecutionResult(ctx context.Context, execID string) (*fleet.HostScriptResult, error) {
	return ds.getHostScriptExecutionResultDB(ctx, ds.reader(ctx), execID, scriptExecutionSearchOpts{})
}

func (ds *Datastore) GetSelfServiceUninstallScriptExecutionResult(ctx context.Context, execID string, hostID uint) (*fleet.HostScriptResult, error) {
	return ds.getHostScriptExecutionResultDB(ctx, ds.reader(ctx), execID, scriptExecutionSearchOpts{UninstallHostID: hostID})
}

func (ds *Datastore) getHostScriptExecutionResultDB(ctx context.Context, q sqlx.QueryerContext, execID string, opts scriptExecutionSearchOpts) (*fleet.HostScriptResult, error) {
	var activeParams []any

	canceledCondition := ""
	if !opts.IncludeCanceled {
		canceledCondition = " AND hsr.canceled = 0"
	}

	uninstallCondition := ""
	if opts.UninstallHostID > 0 {
		uninstallCondition = `JOIN host_software_installs hsi ON hsi.execution_id = hsr.execution_id
			AND hsi.uninstall = TRUE AND hsr.host_id = ?`
		activeParams = append(activeParams, opts.UninstallHostID)
	}

	activeParams = append(activeParams, execID)

	getActiveStmt := fmt.Sprintf(`
	SELECT
		hsr.id,
		hsr.host_id,
		hsr.execution_id,
		hsr.script_content_id,
		sc.contents as script_contents,
		hsr.script_id,
		hsr.policy_id,
		hsr.output,
		hsr.runtime,
		hsr.exit_code,
		hsr.timeout,
		hsr.created_at,
		hsr.user_id,
		hsr.sync_request,
		hsr.host_deleted_at,
		hsr.setup_experience_script_id,
		hsr.canceled,
		bahr.batch_execution_id,
		hsr.attempt_number,
		COALESCE(hsr.is_internal, 0) as is_internal
	FROM
		host_script_results hsr
	LEFT JOIN
		batch_activity_host_results bahr ON hsr.execution_id = bahr.host_execution_id
	JOIN
		script_contents sc
	%s
	WHERE
		hsr.execution_id = ? AND
		hsr.script_content_id = sc.id
		%s
`, uninstallCondition, canceledCondition)

	// We don't include upcoming uninstall script executions in results (different activity type, and they're blank anyway)
	const getUpcomingStmt = `
	SELECT
		0 as id,
		ua.host_id,
		ua.execution_id,
		sua.script_content_id,
		sc.contents as script_contents,
		sua.script_id,
		sua.policy_id,
		'' as output,
		0 as runtime,
		NULL as exit_code,
		NULL as timeout,
		ua.created_at,
		ua.user_id,
		COALESCE(ua.payload->'$.sync_request', 0) as sync_request,
		NULL as host_deleted_at,
		sua.setup_experience_script_id,
		0 as canceled,
		NULL as batch_execution_id,
		NULL as attempt_number,
		COALESCE(ua.payload->'$.is_internal', 0) as is_internal
  FROM
		upcoming_activities ua
		INNER JOIN script_upcoming_activities sua
			ON ua.id = sua.upcoming_activity_id
		INNER JOIN
			script_contents sc
			ON sua.script_content_id = sc.id
	WHERE
		ua.execution_id = ? AND
		ua.activity_type = 'script'
`

	var result fleet.HostScriptResult
	if err := sqlx.GetContext(ctx, q, &result, getActiveStmt, activeParams...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// try with upcoming activities
			err = sqlx.GetContext(ctx, q, &result, getUpcomingStmt, execID)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ctxerr.Wrap(ctx, notFound("HostScriptResult").WithName(execID))
			}
		}
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get host script result")
		}
	}
	return &result, nil
}

func (ds *Datastore) CountHostScriptAttempts(ctx context.Context, hostID, scriptID, policyID uint) (int, error) {
	var count int
	// Only count attempts from the current retry sequence.
	// When a policy passes, all attempt_number values are reset to 0 to mark them as "old sequence".
	// We count attempts where attempt_number > 0 (current sequence) OR attempt_number IS NULL (currently being processed).
	err := sqlx.GetContext(ctx, ds.reader(ctx), &count, `
		SELECT COUNT(*)
		FROM host_script_results
		WHERE host_id = ?
		  AND script_id = ?
		  AND policy_id = ?
		  AND canceled = 0
		  AND (attempt_number > 0 OR attempt_number IS NULL)
	`, hostID, scriptID, policyID)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "count host script attempts")
	}

	return count, nil
}

func (ds *Datastore) NewScript(ctx context.Context, script *fleet.Script) (*fleet.Script, error) {
	var res sql.Result
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error

		// first insert script contents
		scRes, err := insertScriptContents(ctx, tx, script.ScriptContents)
		if err != nil {
			return err
		}
		id, _ := scRes.LastInsertId()

		// then create the script entity
		res, err = insertScript(ctx, tx, script, uint(id)) //nolint:gosec // dismiss G115
		return err
	})
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return ds.getScriptDB(ctx, ds.writer(ctx), uint(id)) //nolint:gosec // dismiss G115
}

func (ds *Datastore) UpdateScriptContents(ctx context.Context, scriptID uint, scriptContents string) (*fleet.Script, error) {
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Get the current script_content_id
		var oldContentID int64
		getCurrentStmt := `SELECT script_content_id FROM scripts WHERE id = ?`
		err := sqlx.GetContext(ctx, tx, &oldContentID, getCurrentStmt, scriptID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "getting current script content id")
		}

		// Insert or get existing content (insertScriptContents handles deduplication)
		scRes, err := insertScriptContents(ctx, tx, scriptContents)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "inserting/getting script contents")
		}
		newContentID, _ := scRes.LastInsertId()

		// Update the script to point to the new content
		if newContentID != oldContentID {
			updateStmt := `
				UPDATE scripts
				SET script_content_id = ?
				WHERE id = ?
			`
			_, err = tx.ExecContext(ctx, updateStmt, newContentID, scriptID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "updating script content reference")
			}

			// Try to clean up the old content if no longer used
			// Don't fail the transaction if cleanup fails; just log it
			if err := ds.cleanupScriptContent(ctx, tx, uint(oldContentID)); err != nil { //nolint:gosec
				ds.logger.ErrorContext(ctx, "failed to cleanup orphaned script content",
					"script_id", scriptID, "old_content_id", oldContentID, "err", err)
				ctxerr.Handle(ctx, err)
			}
		} else {
			// Just update the timestamp
			_, err = tx.ExecContext(ctx, "UPDATE scripts SET updated_at = NOW() WHERE id = ?", scriptID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "updating script updated_at time")
			}
		}

		// Cancel pending executions
		if err := ds.cancelUpcomingScriptActivities(ctx, tx, scriptID); err != nil {
			return ctxerr.Wrap(ctx, err, "canceling upcoming script executions")
		}

		// When a script is modified reset attempt numbers for policy automations
		if err := ds.resetScriptPolicyAutomationAttempts(ctx, tx, scriptID); err != nil {
			return ctxerr.Wrap(ctx, err, "resetting policy automation attempts for script")
		}

		return nil
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "updating script contents")
	}
	return ds.Script(ctx, scriptID)
}

func (ds *Datastore) cancelUpcomingScriptActivities(ctx context.Context, db sqlx.ExtContext, scriptID uint) error {
	const stmt = `
SELECT
	ua.execution_id,
	ua.host_id
FROM
	script_upcoming_activities sua
INNER JOIN
	upcoming_activities ua ON ua.id = sua.upcoming_activity_id
WHERE
	sua.script_id = ?
`

	var upcomingExecutions []struct {
		ExecutionID string `db:"execution_id"`
		HostID      uint   `db:"host_id"`
	}

	if err := sqlx.SelectContext(ctx, db, &upcomingExecutions, stmt, scriptID); err != nil {
		return ctxerr.Wrap(ctx, err, "selecting upcoming script executions")
	}

	for _, upcomingExecution := range upcomingExecutions {
		if _, err := ds.cancelHostUpcomingActivity(ctx, db, upcomingExecution.HostID, upcomingExecution.ExecutionID, true); err != nil {
			return ctxerr.Wrap(ctx, err, "canceling upcoming activity")
		}
	}

	// Cancel scripts that were already activated and are in host_script_results but not yet executed
	const activatedStmt = `UPDATE host_script_results SET canceled = 1 WHERE script_id = ? AND exit_code IS NULL AND canceled = 0`
	if _, err := db.ExecContext(ctx, activatedStmt, scriptID); err != nil {
		return ctxerr.Wrap(ctx, err, "canceling activated pending script executions")
	}

	return nil
}

// resetScriptPolicyAutomationAttempts resets all attempt numbers for script executions for policy automations
func (ds *Datastore) resetScriptPolicyAutomationAttempts(ctx context.Context, db sqlx.ExecerContext, scriptID uint) error {
	_, err := db.ExecContext(ctx, `
		UPDATE host_script_results
		SET attempt_number = 0
		WHERE script_id = ? AND policy_id IS NOT NULL AND (attempt_number > 0 OR attempt_number IS NULL)
	`, scriptID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "reset policy automation script attempts")
	}

	return nil
}

func insertScript(ctx context.Context, tx sqlx.ExtContext, script *fleet.Script, scriptContentsID uint) (sql.Result, error) {
	const insertStmt = `
INSERT INTO
  scripts (
    team_id, global_or_team_id, name, script_content_id
  )
VALUES
  (?, ?, ?, ?)
`
	var globalOrTeamID uint
	if script.TeamID != nil {
		globalOrTeamID = *script.TeamID
	}
	res, err := tx.ExecContext(ctx, insertStmt,
		script.TeamID, globalOrTeamID, script.Name, scriptContentsID)
	if err != nil {
		if IsDuplicate(err) {
			// name already exists for this team/global
			err = alreadyExists("Script", script.Name)
		} else if isChildForeignKeyError(err) {
			// team does not exist
			err = foreignKey("scripts", fmt.Sprintf("team_id=%v", script.TeamID))
		}
		return nil, ctxerr.Wrap(ctx, err, "insert script")
	}
	return res, nil
}

func insertScriptContents(ctx context.Context, tx sqlx.ExtContext, contents string) (sql.Result, error) {
	const insertStmt = `
INSERT INTO
  script_contents (
	  md5_checksum, contents
  )
VALUES (UNHEX(?),?)
ON DUPLICATE KEY UPDATE
  id=LAST_INSERT_ID(id)
	`

	md5Checksum := md5ChecksumScriptContent(contents)
	res, err := tx.ExecContext(ctx, insertStmt, md5Checksum, contents)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "insert script contents")
	}

	return res, nil
}

func md5ChecksumScriptContent(s string) string {
	return md5ChecksumBytes([]byte(s))
}

func md5ChecksumBytes(b []byte) string {
	rawChecksum := md5.Sum(b) //nolint:gosec
	return strings.ToUpper(hex.EncodeToString(rawChecksum[:]))
}

func (ds *Datastore) cleanupScriptContent(ctx context.Context, tx sqlx.ExtContext, contentID uint) error {
	// Check if this content is still being used anywhere
	var usageCount int
	stmt := `
		SELECT COUNT(*) FROM (
			SELECT 1 FROM scripts WHERE script_content_id = ?
			UNION ALL
			SELECT 1 FROM setup_experience_scripts WHERE script_content_id = ?
			UNION ALL
			SELECT 1 FROM software_installers WHERE
				install_script_content_id = ?
				OR uninstall_script_content_id = ?
				OR post_install_script_content_id = ?
			UNION ALL
			SELECT 1 FROM script_upcoming_activities WHERE script_content_id = ?
			UNION ALL
			SELECT 1 FROM host_script_results WHERE script_content_id = ?
			UNION ALL
			SELECT 1 FROM vpp_apps_teams WHERE
				install_script_content_id = ?
				OR uninstall_script_content_id = ?
				OR post_install_script_content_id = ?
		) t
	`
	err := sqlx.GetContext(ctx, tx, &usageCount, stmt,
		contentID, contentID, contentID, contentID, contentID, contentID, contentID, contentID, contentID, contentID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "checking script content usage for cleanup")
	}

	if usageCount == 0 {
		// Not being used, safe to delete
		deleteStmt := `DELETE FROM script_contents WHERE id = ?`
		_, err = tx.ExecContext(ctx, deleteStmt, contentID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "deleting unused script content")
		}
	}

	return nil
}

func (ds *Datastore) Script(ctx context.Context, id uint) (*fleet.Script, error) {
	return ds.getScriptDB(ctx, ds.reader(ctx), id)
}

func (ds *Datastore) getScriptDB(ctx context.Context, q sqlx.QueryerContext, id uint) (*fleet.Script, error) {
	const getStmt = `
SELECT
  id,
  team_id,
  name,
  created_at,
  updated_at,
  script_content_id
FROM
  scripts
WHERE
  id = ?
`
	var script fleet.Script
	if err := sqlx.GetContext(ctx, q, &script, getStmt, id); err != nil {
		if err == sql.ErrNoRows {
			return nil, notFound("Script").WithID(id)
		}
		return nil, ctxerr.Wrap(ctx, err, "get script")
	}
	return &script, nil
}

func (ds *Datastore) GetScriptContents(ctx context.Context, id uint) ([]byte, error) {
	const getStmt = `
SELECT
  sc.contents
FROM
  script_contents sc
  JOIN scripts s ON s.script_content_id = sc.id
WHERE
  s.id = ?
`
	var contents []byte
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &contents, getStmt, id); err != nil {
		if err == sql.ErrNoRows {
			return nil, notFound("Script").WithID(id)
		}
		return nil, ctxerr.Wrap(ctx, err, "get script contents")
	}
	return contents, nil
}

func (ds *Datastore) GetAnyScriptContents(ctx context.Context, id uint) ([]byte, error) {
	const getStmt = `
SELECT
  sc.contents
FROM
  script_contents sc
WHERE
  sc.id = ?
`
	var contents []byte
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &contents, getStmt, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notFound("Script").WithID(id)
		}
		return nil, ctxerr.Wrap(ctx, err, "get any script contents")
	}
	return contents, nil
}

var errDeleteScriptWithAssociatedPolicy = &fleet.ConflictError{Message: "Couldn't delete. Policy automation uses this script. Please remove this script from associated policy automations and try again."}

func (ds *Datastore) DeleteScript(ctx context.Context, id uint) error {
	var activateAffectedHosts []uint

	err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM host_script_results WHERE script_id = ?
       		  AND exit_code IS NULL AND (sync_request = 0 OR created_at >= NOW() - INTERVAL ? SECOND)`,
			id, int(constants.MaxServerWaitTime.Seconds()),
		)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "cancel pending script executions")
		}

		// load hosts that will have their upcoming_activities deleted, if that
		// activity is "activated", as that means we will have to call
		// activateNextUpcomingActivity for those hosts.
		loadAffectedHostsStmt := `
			SELECT
				DISTINCT host_id
			FROM
				upcoming_activities ua
				INNER JOIN script_upcoming_activities sua
					ON ua.id = sua.upcoming_activity_id
			WHERE sua.script_id = ? AND
				ua.activity_type = 'script' AND
				ua.activated_at IS NOT NULL AND
				(ua.payload->'$.sync_request' = 0 OR
					ua.created_at >= NOW() - INTERVAL ? SECOND)`
		var affectedHosts []uint
		if err := sqlx.SelectContext(ctx, tx, &affectedHosts, loadAffectedHostsStmt,
			id, int(constants.MaxServerWaitTime.Seconds())); err != nil {
			return ctxerr.Wrapf(ctx, err, "load affected hosts")
		}
		activateAffectedHosts = affectedHosts

		_, err = tx.ExecContext(ctx, `DELETE FROM upcoming_activities
			USING upcoming_activities
				INNER JOIN script_upcoming_activities sua
					ON upcoming_activities.id = sua.upcoming_activity_id
			WHERE sua.script_id = ? AND
				upcoming_activities.activity_type = 'script' AND
				(upcoming_activities.payload->'$.sync_request' = 0 OR
					upcoming_activities.created_at >= NOW() - INTERVAL ? SECOND)
			`,
			id, int(constants.MaxServerWaitTime.Seconds()),
		)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "cancel upcoming pending script executions")
		}

		_, err = tx.ExecContext(ctx, `DELETE FROM scripts WHERE id = ?`, id)
		if err != nil {
			if isMySQLForeignKey(err) {
				// Check if the script is referenced by a policy automation.
				var count int
				if err := sqlx.GetContext(ctx, tx, &count, `SELECT COUNT(*) FROM policies WHERE script_id = ?`, id); err != nil {
					return ctxerr.Wrapf(ctx, err, "getting reference from policies")
				}
				if count > 0 {
					return ctxerr.Wrap(ctx, errDeleteScriptWithAssociatedPolicy, "delete script")
				}
			}
			return ctxerr.Wrap(ctx, err, "delete script")
		}

		return nil
	})
	if err != nil {
		return err
	}

	// we call this outside of the transaction to avoid a
	// long-running/deadlock-prone transaction, as many hosts could be affected.
	_, err = ds.activateNextUpcomingActivityForBatchOfHosts(ctx, activateAffectedHosts)
	return err
}

// deletePendingHostScriptExecutionsForPolicy should be called before a policy is deleted to remove any pending script executions
func (ds *Datastore) deletePendingHostScriptExecutionsForPolicy(ctx context.Context, teamID *uint, policyID uint) error {
	var globalOrTeamID uint
	if teamID != nil {
		globalOrTeamID = *teamID
	}

	deletePendingFunc := func(stmt string, args ...any) error {
		_, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
		return ctxerr.Wrap(ctx, err, "delete pending host script executions for policy")
	}

	deleteHSRStmt := `
		DELETE FROM
			host_script_results
		WHERE
			policy_id = ? AND
			script_id IN (
				SELECT id FROM scripts WHERE scripts.global_or_team_id = ?
			) AND
			exit_code IS NULL
	`

	if err := deletePendingFunc(deleteHSRStmt, policyID, globalOrTeamID); err != nil {
		return err
	}

	loadAffectedHostsStmt := `
		SELECT
			DISTINCT host_id
		FROM
			upcoming_activities ua
			INNER JOIN script_upcoming_activities sua
				ON ua.id = sua.upcoming_activity_id
		WHERE
			ua.activity_type = 'script' AND
			ua.activated_at IS NOT NULL AND
			sua.policy_id = ? AND
			sua.script_id IN (
				SELECT id FROM scripts WHERE scripts.global_or_team_id = ?
			)`
	var affectedHosts []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &affectedHosts,
		loadAffectedHostsStmt, policyID, globalOrTeamID); err != nil {
		return err
	}

	deleteUAStmt := `
		DELETE FROM
			upcoming_activities
		USING
			upcoming_activities
			INNER JOIN script_upcoming_activities sua
				ON upcoming_activities.id = sua.upcoming_activity_id
		WHERE
			upcoming_activities.activity_type = 'script' AND
			sua.policy_id = ? AND
			sua.script_id IN (
				SELECT id FROM scripts WHERE scripts.global_or_team_id = ?
			)
`
	if err := deletePendingFunc(deleteUAStmt, policyID, globalOrTeamID); err != nil {
		return err
	}

	_, err := ds.activateNextUpcomingActivityForBatchOfHosts(ctx, affectedHosts)
	return err
}

func (ds *Datastore) ListScripts(ctx context.Context, teamID *uint, opt fleet.ListOptions) ([]*fleet.Script, *fleet.PaginationMetadata, error) {
	var scripts []*fleet.Script

	const selectStmt = `
SELECT
  s.id,
  s.team_id,
  s.name,
  s.created_at,
  s.updated_at
FROM
  scripts s
WHERE
  s.global_or_team_id = ?
`
	var globalOrTeamID uint
	if teamID != nil {
		globalOrTeamID = *teamID
	}

	args := []any{globalOrTeamID}
	stmt, args, err := appendListOptionsWithCursorToSQLSecure(selectStmt, args, &opt, scriptsAllowedOrderKeys)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "list scripts")
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &scripts, stmt, args...); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "select scripts")
	}

	var metaData *fleet.PaginationMetadata
	if opt.IncludeMetadata {
		metaData = &fleet.PaginationMetadata{HasPreviousResults: opt.Page > 0}
		if len(scripts) > int(opt.PerPage) { //nolint:gosec // dismiss G115
			metaData.HasNextResults = true
			scripts = scripts[:len(scripts)-1]
		}
	}
	return scripts, metaData, nil
}

func (ds *Datastore) GetScriptIDByName(ctx context.Context, name string, teamID *uint) (uint, error) {
	const selectStmt = `
SELECT
  id
FROM
  scripts
WHERE
  global_or_team_id = ?
  AND name = ?
`
	var globalOrTeamID uint
	if teamID != nil {
		globalOrTeamID = *teamID
	}

	var id uint
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &id, selectStmt, globalOrTeamID, name); err != nil {
		if err == sql.ErrNoRows {
			return 0, notFound("Script").WithName(name)
		}
		return 0, ctxerr.Wrap(ctx, err, "get script by name")
	}
	return id, nil
}

func (ds *Datastore) GetHostScriptDetails(ctx context.Context, hostID uint, teamID *uint, opt fleet.ListOptions, hostPlatform string) ([]*fleet.HostScriptDetail, *fleet.PaginationMetadata, error) {
	var globalOrTeamID uint
	if teamID != nil {
		globalOrTeamID = *teamID
	}

	var extensionPatterns []string
	switch {
	case hostPlatform == "windows":
		// filter by .ps1 extension
		extensionPatterns = []string{`%.ps1`}
	case fleet.IsUnixLike(hostPlatform):
		// filter by .sh and .py extensions
		extensionPatterns = []string{`%.sh`, `%.py`}
	default:
		// no extension filter
	}

	type row struct {
		ScriptID    uint       `db:"script_id"`
		Name        string     `db:"name"`
		HSRID       *uint      `db:"hsr_id"`
		ExecutionID *string    `db:"execution_id"`
		ExecutedAt  *time.Time `db:"executed_at"`
		ExitCode    *int64     `db:"exit_code"`
	}

	sql := `
WITH all_latest_activities AS (
	-- Use window function to efficiently find the latest execution per script
	-- This is O(n) (a self-join approach would be O(n²))
	SELECT * FROM (
		SELECT
			id,
			host_id,
			script_id,
			execution_id,
			created_at,
			exit_code,
			'completed' as source,
			ROW_NUMBER() OVER (
				PARTITION BY script_id
				ORDER BY created_at DESC, id DESC
			) AS row_num
		FROM
			host_script_results
		WHERE
			host_id = ? AND
			canceled = 0 AND
			removed = 0
	) completed_ranked
	WHERE row_num = 1

	UNION ALL

	-- latest from upcoming_activities
	SELECT * FROM (
		SELECT
			NULL as id,
			ua.host_id,
			sua.script_id,
			ua.execution_id,
			ua.created_at,
			NULL as exit_code,
			'upcoming' as source,
			ROW_NUMBER() OVER (
				PARTITION BY sua.script_id
				ORDER BY ua.created_at DESC, ua.id DESC
			) AS row_num
		FROM
			upcoming_activities ua
			INNER JOIN script_upcoming_activities sua
				ON ua.id = sua.upcoming_activity_id
		WHERE
			ua.host_id = ? AND
			ua.activity_type = 'script'
	) upcoming_ranked
	WHERE row_num = 1
)
SELECT
	s.id AS script_id,
	s.name,
	latest.id AS hsr_id,
	latest.created_at AS executed_at,
	latest.execution_id,
	latest.exit_code
FROM
	scripts s
	LEFT JOIN (
		-- Pick the most recent between completed and upcoming for each script
		SELECT * FROM (
			SELECT
				*,
				ROW_NUMBER() OVER (
					PARTITION BY script_id
					ORDER BY
						CASE WHEN source = 'upcoming' THEN 1 ELSE 2 END,  -- Prefer upcoming over completed
						created_at DESC,
						id DESC
				) AS final_rn
			FROM all_latest_activities
		) final_ranked
		WHERE final_rn = 1
	) latest
	ON s.id = latest.script_id
WHERE
	(latest.host_id IS NULL OR latest.host_id = ?)
	AND s.global_or_team_id = ?
`

	args := []any{hostID, hostID, hostID, globalOrTeamID}
	if len(extensionPatterns) > 0 {
		likeClauses := make([]string, 0, len(extensionPatterns))
		for _, ext := range extensionPatterns {
			likeClauses = append(likeClauses, "s.name LIKE ?")
			args = append(args, ext)
		}
		sql += `
		AND (
			` + strings.Join(likeClauses, `
			OR
			`) + `
		)
		`
	}
	stmt, args, err := appendListOptionsWithCursorToSQLSecure(sql, args, &opt, hostScriptDetailsAllowedOrderKeys)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "get host script details")
	}

	var rows []*row
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "get host script details")
	}

	var metaData *fleet.PaginationMetadata
	if opt.IncludeMetadata {
		metaData = &fleet.PaginationMetadata{HasPreviousResults: opt.Page > 0}
		if len(rows) > int(opt.PerPage) { //nolint:gosec // dismiss G115
			metaData.HasNextResults = true
			rows = rows[:len(rows)-1]
		}
	}

	results := make([]*fleet.HostScriptDetail, 0, len(rows))
	for _, r := range rows {
		results = append(results, fleet.NewHostScriptDetail(hostID, r.ScriptID, r.Name, r.ExecutionID, r.ExecutedAt, r.ExitCode, r.HSRID))
	}

	return results, metaData, nil
}

func (ds *Datastore) BatchSetScripts(ctx context.Context, tmID *uint, scripts []*fleet.Script) ([]fleet.ScriptResponse, error) {
	// Shared lock so a concurrent edit can't change a script after it's skipped as unchanged, and a
	// script added concurrently is still found and removed. It doesn't block the foreign key checks
	// of script runs being queued. LEFT JOIN because script_contents is read from the snapshot, which
	// can miss a concurrently added script's contents.
	const loadExistingScripts = `
SELECT
  s.id, s.name, COALESCE(HEX(sc.md5_checksum), '') AS md5_checksum
FROM
  scripts s
  LEFT JOIN script_contents sc ON sc.id = s.script_content_id
WHERE
  s.global_or_team_id = ?
FOR SHARE OF s
`

	// Without the hint MySQL can pick a full scan, which locks every policy row until commit and
	// blocks all hosts' policy result writes.
	const unsetScriptsFromPolicies = `UPDATE policies FORCE INDEX (fk_policies_script_id) SET script_id = NULL WHERE script_id IN (?)`

	const deleteScripts = `DELETE FROM scripts WHERE id IN (?)`

	// Literal script IDs keep these on the script_id indexes. A subquery on scripts can scan and lock
	// every fleet's pending runs.
	const clearPendingExecutionsHSR = `DELETE FROM host_script_results WHERE
		exit_code IS NULL AND (sync_request = 0 OR created_at >= NOW() - INTERVAL ? SECOND)
		AND script_id IN (?)`

	const lockScripts = `SELECT id FROM scripts WHERE id IN (?) FOR UPDATE`

	// Current reads, run after the removed scripts are locked, so runs queued for them after this
	// transaction's snapshot are still cancelled. SKIP LOCKED passes over runs still being queued;
	// those fail their foreign key check once the script is deleted.
	const loadAffectedHostsPendingExecutionsUA = `
		SELECT
			DISTINCT ua.host_id
		FROM
			script_upcoming_activities sua FORCE INDEX (fk_script_upcoming_activities_script_id)
			STRAIGHT_JOIN upcoming_activities ua
				ON ua.id = sua.upcoming_activity_id
		WHERE
			ua.activity_type = 'script'
			AND ua.activated_at IS NOT NULL
			AND (ua.payload->'$.sync_request' = 0 OR ua.created_at >= NOW() - INTERVAL ? SECOND)
			AND sua.script_id IN (?)
		FOR SHARE SKIP LOCKED`

	const loadPendingExecutionsUA = `SELECT ua.id
		FROM
			script_upcoming_activities sua FORCE INDEX (fk_script_upcoming_activities_script_id)
			STRAIGHT_JOIN upcoming_activities ua
				ON ua.id = sua.upcoming_activity_id
		WHERE
			ua.activity_type = 'script'
			AND (ua.payload->'$.sync_request' = 0 OR ua.created_at >= NOW() - INTERVAL ? SECOND)
			AND sua.script_id IN (?)
		FOR UPDATE SKIP LOCKED`

	// Plain read, then delete by primary key. A locking DELETE joined on script_upcoming_activities
	// can lock other scripts' runs and keeps meeting runs being queued, deadlocking with them.
	const loadPendingExecutionsWithObsoleteScriptUA = `SELECT ua.id
		FROM
			upcoming_activities ua
			INNER JOIN script_upcoming_activities sua
				ON ua.id = sua.upcoming_activity_id
		WHERE
			ua.activity_type = 'script'
			AND (ua.payload->'$.sync_request' = 0 OR ua.created_at >= NOW() - INTERVAL ? SECOND)
			AND sua.script_id = ? AND sua.script_content_id != ?`

	const deleteUpcomingActivities = `DELETE FROM upcoming_activities WHERE id IN (?)`

	const insertNewOrEditedScript = `
INSERT INTO
  scripts (
    team_id, global_or_team_id, name, script_content_id
  )
VALUES
  (?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
  script_content_id = VALUES(script_content_id), id=LAST_INSERT_ID(id)
`

	const cancelPendingExecutionsWithObsoleteScriptHSR = `UPDATE host_script_results SET canceled = 1 WHERE
		exit_code IS NULL AND canceled = 0 AND (sync_request = 0 OR created_at >= NOW() - INTERVAL ? SECOND)
		AND script_id = ? AND script_content_id != ?`

	const loadAffectedHostsPendingExecutionsWithObsoleteScriptUA = `
		SELECT
			DISTINCT host_id
		FROM
			upcoming_activities ua
			INNER JOIN script_upcoming_activities sua
				ON ua.id = sua.upcoming_activity_id
		WHERE
			ua.activity_type = 'script'
			AND ua.activated_at IS NOT NULL
			AND (ua.payload->'$.sync_request' = 0 OR ua.created_at >= NOW() - INTERVAL ? SECOND)
			AND sua.script_id = ? AND sua.script_content_id != ?`

	const loadInsertedScripts = `SELECT id, team_id, name FROM scripts WHERE global_or_team_id = ?`

	// use a team id of 0 if no-team
	var globalOrTeamID uint
	if tmID != nil {
		globalOrTeamID = *tmID
	}

	// index the incoming scripts keyed by name for ease of processing
	incomingScripts := make(map[string]*fleet.Script, len(scripts))
	for _, p := range scripts {
		incomingScripts[p.Name] = p
	}

	var insertedScripts []fleet.ScriptResponse
	var activateAffectedHosts []uint

	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var existingScripts []struct {
			ID          uint   `db:"id"`
			Name        string `db:"name"`
			MD5Checksum string `db:"md5_checksum"`
		}
		if err := sqlx.SelectContext(ctx, tx, &existingScripts, loadExistingScripts, globalOrTeamID); err != nil {
			return ctxerr.Wrap(ctx, err, "load existing scripts")
		}
		existingChecksums := make(map[string]string, len(existingScripts))
		var obsoleteIDs []uint
		for _, s := range existingScripts {
			existingChecksums[s.Name] = s.MD5Checksum
			if incomingScripts[s.Name] == nil {
				obsoleteIDs = append(obsoleteIDs, s.ID)
			}
		}
		activateAffectedHosts, insertedScripts = nil, nil

		cancelPendingUA := func(stmt string, args ...any) error {
			stmt, args, err := sqlx.In(stmt, args...)
			if err != nil {
				return err
			}
			var ids []uint
			if err := sqlx.SelectContext(ctx, tx, &ids, stmt, args...); err != nil {
				return err
			}
			const batchSize = 5000
			for i := 0; i < len(ids); i += batchSize {
				stmt, args, err := sqlx.In(deleteUpcomingActivities, ids[i:min(i+batchSize, len(ids))])
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
					return err
				}
			}
			return nil
		}

		// insert the new scripts and the ones that have changed
		for _, s := range incomingScripts {
			if sum, ok := existingChecksums[s.Name]; ok && sum == md5ChecksumScriptContent(s.ScriptContents) {
				continue
			}
			scRes, err := insertScriptContents(ctx, tx, s.ScriptContents)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "inserting script contents for script with name %q", s.Name)
			}
			contentID, _ := scRes.LastInsertId()
			insertRes, err := tx.ExecContext(ctx, insertNewOrEditedScript, tmID, globalOrTeamID, s.Name, uint(contentID)) //nolint:gosec // dismiss G115
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "insert new/edited script with name %q", s.Name)
			}
			scriptID, _ := insertRes.LastInsertId()

			// Cancel instead of delete so batch runs list the host as canceled.
			if _, err := tx.ExecContext(ctx, cancelPendingExecutionsWithObsoleteScriptHSR, int(constants.MaxServerWaitTime.Seconds()), scriptID, contentID); err != nil {
				return ctxerr.Wrapf(ctx, err, "cancel obsolete pending script executions with name %q", s.Name)
			}

			var affectedHosts []uint
			if err := sqlx.SelectContext(ctx, tx, &affectedHosts, loadAffectedHostsPendingExecutionsWithObsoleteScriptUA,
				int(constants.MaxServerWaitTime.Seconds()), scriptID, contentID); err != nil {
				return ctxerr.Wrapf(ctx, err, "load affected hosts for upcoming script executions with name %q", s.Name)
			}
			activateAffectedHosts = append(activateAffectedHosts, affectedHosts...)

			if err := cancelPendingUA(loadPendingExecutionsWithObsoleteScriptUA, int(constants.MaxServerWaitTime.Seconds()), scriptID, contentID); err != nil {
				return ctxerr.Wrapf(ctx, err, "clear obsolete upcoming pending script executions with name %q", s.Name)
			}
		}

		// Delete obsolete scripts last, so the policies that reference them are locked only until
		// the commit right after.
		if len(obsoleteIDs) > 0 {
			waitSecs := int(constants.MaxServerWaitTime.Seconds())
			stmt, args, err := sqlx.In(lockScripts, obsoleteIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build query to lock obsolete scripts")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "lock obsolete scripts")
			}
			stmt, args, err = sqlx.In(clearPendingExecutionsHSR, waitSecs, obsoleteIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build statement to clear pending script executions from obsolete scripts")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "clear obsolete script pending executions")
			}
			stmt, args, err = sqlx.In(loadAffectedHostsPendingExecutionsUA, waitSecs, obsoleteIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build query to load affected hosts for upcoming script executions")
			}
			var affectedHosts []uint
			if err := sqlx.SelectContext(ctx, tx, &affectedHosts, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "load affected hosts for upcoming script executions")
			}
			activateAffectedHosts = append(activateAffectedHosts, affectedHosts...)
			if err := cancelPendingUA(loadPendingExecutionsUA, waitSecs, obsoleteIDs); err != nil {
				return ctxerr.Wrap(ctx, err, "clear obsolete upcoming script pending executions")
			}

			stmt, args, err = sqlx.In(unsetScriptsFromPolicies, obsoleteIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build statement to unset obsolete scripts from policies")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "unset obsolete scripts from policies")
			}
			stmt, args, err = sqlx.In(deleteScripts, obsoleteIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build statement to delete obsolete scripts")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "delete obsolete scripts")
			}
		}

		if err := sqlx.SelectContext(ctx, tx, &insertedScripts, loadInsertedScripts, globalOrTeamID); err != nil {
			return ctxerr.Wrap(ctx, err, "load inserted scripts")
		}

		return nil
	}); err != nil {
		return nil, err
	}

	if _, err := ds.activateNextUpcomingActivityForBatchOfHosts(ctx, activateAffectedHosts); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "activate next upcoming activity for batch of hosts")
	}

	return insertedScripts, nil
}

type hostMDMActions struct {
	LockRef          *string `db:"lock_ref"`
	WipeRef          *string `db:"wipe_ref"`
	UnlockRef        *string `db:"unlock_ref"`
	UnlockPIN        *string `db:"unlock_pin"`
	ClearPasscodeRef *string `db:"clear_passcode_ref"`
	FleetPlatform    string  `db:"fleet_platform"`
}

func (ds *Datastore) GetHostLockWipeStatus(ctx context.Context, host *fleet.Host) (*fleet.HostLockWipeStatus, error) {
	const stmt = `
		SELECT
			lock_ref,
			wipe_ref,
			unlock_ref,
			unlock_pin,
			clear_passcode_ref,
			fleet_platform
		FROM
			host_mdm_actions
		WHERE
			host_id = ?
`
	var mdmActions hostMDMActions
	hostPlatform := host.FleetPlatform()
	status := &fleet.HostLockWipeStatus{
		HostFleetPlatform: hostPlatform,
	}

	if err := sqlx.GetContext(ctx, ds.reader(ctx), &mdmActions, stmt, host.ID); err != nil {
		if err == sql.ErrNoRows {
			// do not return a Not Found error, return the zero-value status, which
			// will report the correct states.
			return status, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "get host lock/wipe status")
	}

	// if we have a fleet platform stored in host_mdm_actions, use it instead of
	// the host.FleetPlatform() because the platform can be overwritten with an
	// unknown OS name when a Wipe gets executed.
	if mdmActions.FleetPlatform != "" {
		hostPlatform = mdmActions.FleetPlatform
		status.HostFleetPlatform = hostPlatform
	}

	switch hostPlatform {
	case "darwin", "ios", "ipados", "tvos":
		if mdmActions.UnlockPIN != nil && hostPlatform == "darwin" {
			// Unlock PIN is only available for macOS hosts
			status.UnlockPIN = *mdmActions.UnlockPIN
		}
		if mdmActions.UnlockRef != nil && hostPlatform == "darwin" {
			// the unlock reference is a timestamp
			// (we only store the timestamp for macOS unlocks)
			var err error
			status.UnlockRequestedAt, err = time.Parse(time.DateTime, *mdmActions.UnlockRef)
			if err != nil {
				// if the format is unexpected but there's something in UnlockRef, just
				// replace it with the current timestamp, it should still indicate that
				// an unlock was requested (e.g. in case someone plays with the data
				// directly in the DB and messes up the format).
				status.UnlockRequestedAt = time.Now().UTC()
			}
		} else if mdmActions.UnlockRef != nil && hostPlatform != "darwin" {
			// the unlock reference is an MDM command uuid
			cmd, cmdRes, err := ds.getHostMDMAppleCommand(ctx, *mdmActions.UnlockRef, host.UUID)
			if err != nil && !fleet.IsNotFound(err) {
				return nil, ctxerr.Wrap(ctx, err, "get unlock reference")
			}
			if fleet.IsNotFound(err) {
				ds.logger.ErrorContext(ctx, "orphan unlock MDM command reference", "host_id", host.ID, "command_uuid", *mdmActions.UnlockRef)
			}
			status.UnlockMDMCommand = cmd
			status.UnlockMDMCommandResult = cmdRes
		}

		if mdmActions.LockRef != nil {
			// the lock reference is an MDM command
			cmd, cmdRes, err := ds.getHostMDMAppleCommand(ctx, *mdmActions.LockRef, host.UUID)
			if err != nil && !fleet.IsNotFound(err) {
				return nil, ctxerr.Wrap(ctx, err, "get lock reference")
			}
			if fleet.IsNotFound(err) {
				ds.logger.ErrorContext(ctx, "orphan lock MDM command reference", "host_id", host.ID, "command_uuid", *mdmActions.LockRef)
			}

			status.LockMDMCommand = cmd
			status.LockMDMCommandResult = cmdRes

			// for ADE enrolled iDevices, we don't advance to "locked" until we have location data
			if status.LockMDMCommand != nil && (hostPlatform == "ios" || hostPlatform == "ipados") {
				_, err = ds.GetHostLocationData(ctx, host.ID)
				switch {
				case fleet.IsNotFound(err):
					status.LocationPending = true
				case err != nil:
					return nil, err
				}
			}
		}

		if mdmActions.WipeRef != nil {
			// the wipe reference is an MDM command
			cmd, cmdRes, err := ds.getHostMDMAppleCommand(ctx, *mdmActions.WipeRef, host.UUID)
			if err != nil && !fleet.IsNotFound(err) {
				return nil, ctxerr.Wrap(ctx, err, "get wipe reference")
			}
			if fleet.IsNotFound(err) {
				ds.logger.ErrorContext(ctx, "orphan wipe MDM command reference", "host_id", host.ID, "command_uuid", *mdmActions.WipeRef)
			}
			status.WipeMDMCommand = cmd
			status.WipeMDMCommandResult = cmdRes
		}

	case "android":
		if mdmActions.UnlockPIN != nil {
			status.UnlockPIN = *mdmActions.UnlockPIN
		}
		// Android lock/wipe/clear-passcode are AMAPI commands tracked in mdm_android_commands;
		// lock_ref / wipe_ref / clear_passcode_ref store the Fleet-generated command_uuid (no
		// unlock_ref on Android). All three fetch the same shape, so loop them.
		for _, ref := range []struct {
			label  string
			refPtr *string
			cmdOut **fleet.MDMCommand
			resOut **fleet.MDMCommandResult
		}{
			{"lock", mdmActions.LockRef, &status.LockMDMCommand, &status.LockMDMCommandResult},
			{"wipe", mdmActions.WipeRef, &status.WipeMDMCommand, &status.WipeMDMCommandResult},
			{"clear-passcode", mdmActions.ClearPasscodeRef, &status.ClearPasscodeMDMCommand, &status.ClearPasscodeMDMCommandResult},
		} {
			if ref.refPtr == nil {
				continue
			}
			cmd, cmdRes, err := ds.getHostMDMAndroidCommand(ctx, *ref.refPtr)
			if err != nil && !fleet.IsNotFound(err) {
				return nil, ctxerr.Wrapf(ctx, err, "get android %s reference", ref.label)
			}
			if fleet.IsNotFound(err) {
				ds.logger.ErrorContext(ctx, "orphan android command reference", "ref", ref.label, "host_id", host.ID, "command_uuid", *ref.refPtr)
			}
			*ref.cmdOut = cmd
			*ref.resOut = cmdRes
		}

	case "windows", "linux":
		// lock and unlock references are scripts
		if mdmActions.LockRef != nil {
			hsr, err := ds.getHostScriptExecutionResultDB(ctx, ds.reader(ctx), *mdmActions.LockRef, scriptExecutionSearchOpts{IncludeCanceled: true})
			if err != nil && !fleet.IsNotFound(err) {
				return nil, ctxerr.Wrap(ctx, err, "get lock reference script result")
			}
			if fleet.IsNotFound(err) {
				ds.logger.ErrorContext(ctx, "orphan lock script execution reference", "host_id", host.ID, "execution_id", *mdmActions.LockRef)
			}
			status.LockScript = hsr
		}

		if mdmActions.UnlockRef != nil {
			hsr, err := ds.getHostScriptExecutionResultDB(ctx, ds.reader(ctx), *mdmActions.UnlockRef, scriptExecutionSearchOpts{IncludeCanceled: true})
			if err != nil && !fleet.IsNotFound(err) {
				return nil, ctxerr.Wrap(ctx, err, "get unlock reference script result")
			}
			if fleet.IsNotFound(err) {
				ds.logger.ErrorContext(ctx, "orphan unlock script execution reference", "host_id", host.ID, "execution_id", *mdmActions.UnlockRef)
			}
			status.UnlockScript = hsr
		}

		// wipe is an MDM command on Windows, a script on Linux
		if mdmActions.WipeRef != nil {
			if hostPlatform == "windows" {
				cmd, cmdRes, err := ds.getHostMDMWindowsCommand(ctx, *mdmActions.WipeRef, host.UUID)
				if err != nil && !fleet.IsNotFound(err) {
					return nil, ctxerr.Wrap(ctx, err, "get wipe reference")
				}
				if fleet.IsNotFound(err) {
					ds.logger.ErrorContext(ctx, "orphan wipe MDM command reference", "host_id", host.ID, "command_uuid", *mdmActions.WipeRef)
				}
				status.WipeMDMCommand = cmd
				status.WipeMDMCommandResult = cmdRes
				if status.IsWiped() && status.IsReset() {
					queued, err := windowsHostsWithPendingRemoteWipeDB(ctx, ds.reader(ctx), []string{host.UUID})
					if err != nil {
						return nil, ctxerr.Wrap(ctx, err, "get wipe queued after reset")
					}
					_, status.WipeQueuedAfterReset = queued[host.UUID]
				}
			} else {
				hsr, err := ds.getHostScriptExecutionResultDB(ctx, ds.reader(ctx), *mdmActions.WipeRef, scriptExecutionSearchOpts{IncludeCanceled: true})
				if err != nil && !fleet.IsNotFound(err) {
					return nil, ctxerr.Wrap(ctx, err, "get wipe reference script result")
				}
				if fleet.IsNotFound(err) {
					ds.logger.ErrorContext(ctx, "orphan wipe script execution reference", "host_id", host.ID, "execution_id", *mdmActions.WipeRef)
				}
				status.WipeScript = hsr
			}
		}
	}
	return status, nil
}

// GetHostsLockWipeStatusBatch gets the lock/unlock and wipe status for multiple hosts efficiently.
func (ds *Datastore) GetHostsLockWipeStatusBatch(ctx context.Context, hosts []*fleet.Host) (map[uint]*fleet.HostLockWipeStatus, error) {
	if len(hosts) == 0 {
		return make(map[uint]*fleet.HostLockWipeStatus), nil
	}

	// Build list of host IDs for queries
	hostIDs := make([]uint, 0, len(hosts))
	for _, host := range hosts {
		hostIDs = append(hostIDs, host.ID)
	}

	// Query all host_mdm_actions for these hosts
	stmt := `
		SELECT
			host_id,
			lock_ref,
			wipe_ref,
			unlock_ref,
			unlock_pin,
			clear_passcode_ref,
			fleet_platform
		FROM
			host_mdm_actions
		WHERE
			host_id IN (?)
	`
	query, args, err := sqlx.In(stmt, hostIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build IN query for host_mdm_actions")
	}

	var mdmActionsRows []struct {
		HostID uint `db:"host_id"`
		hostMDMActions
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &mdmActionsRows, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select host_mdm_actions batch")
	}

	// Collect all command/script UUIDs that need to be queried, organized by type and platform
	type refKey struct {
		uuid     string
		hostUUID string
		hostID   uint
		refType  string // "lock", "unlock", "wipe"
	}

	appleCommandRefs := make([]refKey, 0)
	windowsCommandRefs := make([]refKey, 0)
	androidCommandRefs := make([]refKey, 0)
	scriptRefs := make([]refKey, 0)

	// Build initial status map with platform info
	statusMap := make(map[uint]*fleet.HostLockWipeStatus, len(hosts))
	mdmActionsMap := make(map[uint]*hostMDMActions)

	for _, row := range mdmActionsRows {
		mdmActionsMap[row.HostID] = &hostMDMActions{
			LockRef:          row.LockRef,
			WipeRef:          row.WipeRef,
			UnlockRef:        row.UnlockRef,
			UnlockPIN:        row.UnlockPIN,
			ClearPasscodeRef: row.ClearPasscodeRef,
			FleetPlatform:    row.FleetPlatform,
		}
	}

	// Initialize status for all hosts and collect refs to query
	for _, host := range hosts {
		fleetPlatform := host.FleetPlatform()
		status := &fleet.HostLockWipeStatus{
			HostFleetPlatform: fleetPlatform,
		}

		mdmActions, hasMDMActions := mdmActionsMap[host.ID]
		statusMap[host.ID] = status
		if !hasMDMActions {
			continue
		}

		// Use stored platform if available
		if mdmActions.FleetPlatform != "" {
			fleetPlatform = mdmActions.FleetPlatform
			status.HostFleetPlatform = fleetPlatform
		}

		// Handle macOS unlock PIN (darwin only)
		if mdmActions.UnlockPIN != nil && fleetPlatform == "darwin" {
			status.UnlockPIN = *mdmActions.UnlockPIN
		}

		// Collect command/script references based on platform
		switch fleetPlatform {
		case "darwin", "ios", "ipados", "tvos":
			// Apple platforms use MDM commands for lock, unlock (ios/ipados only), and wipe.
			// Apple TVs support neither lock nor unlock, so only the wipe ref applies.
			if mdmActions.LockRef != nil {
				appleCommandRefs = append(appleCommandRefs, refKey{
					uuid:     *mdmActions.LockRef,
					hostUUID: host.UUID,
					hostID:   host.ID,
					refType:  "lock",
				})
			}
			if mdmActions.UnlockRef != nil && fleetPlatform != "darwin" {
				// iOS/iPadOS use MDM command for unlock, darwin uses timestamp
				appleCommandRefs = append(appleCommandRefs, refKey{
					uuid:     *mdmActions.UnlockRef,
					hostUUID: host.UUID,
					hostID:   host.ID,
					refType:  "unlock",
				})
			} else if mdmActions.UnlockRef != nil && fleetPlatform == "darwin" {
				// For macOS, unlock_ref is a timestamp, parse it here
				unlockTime, err := time.Parse(time.DateTime, *mdmActions.UnlockRef)
				if err != nil {
					// Use current time if format is unexpected
					unlockTime = time.Now().UTC()
				}
				status.UnlockRequestedAt = unlockTime
			}
			if mdmActions.WipeRef != nil {
				appleCommandRefs = append(appleCommandRefs, refKey{
					uuid:     *mdmActions.WipeRef,
					hostUUID: host.UUID,
					hostID:   host.ID,
					refType:  "wipe",
				})
			}

		case "windows":
			// Windows uses scripts for lock/unlock, MDM command for wipe
			if mdmActions.LockRef != nil {
				scriptRefs = append(scriptRefs, refKey{
					uuid:    *mdmActions.LockRef,
					hostID:  host.ID,
					refType: "lock",
				})
			}
			if mdmActions.UnlockRef != nil {
				scriptRefs = append(scriptRefs, refKey{
					uuid:    *mdmActions.UnlockRef,
					hostID:  host.ID,
					refType: "unlock",
				})
			}
			if mdmActions.WipeRef != nil {
				windowsCommandRefs = append(windowsCommandRefs, refKey{
					uuid:     *mdmActions.WipeRef,
					hostUUID: host.UUID,
					hostID:   host.ID,
					refType:  "wipe",
				})
			}

		case "android":
			// Android lock/wipe/clear-passcode are AMAPI commands in mdm_android_commands (no unlock_ref).
			if mdmActions.LockRef != nil {
				androidCommandRefs = append(androidCommandRefs, refKey{
					uuid:     *mdmActions.LockRef,
					hostUUID: host.UUID,
					hostID:   host.ID,
					refType:  "lock",
				})
			}
			if mdmActions.WipeRef != nil {
				androidCommandRefs = append(androidCommandRefs, refKey{
					uuid:     *mdmActions.WipeRef,
					hostUUID: host.UUID,
					hostID:   host.ID,
					refType:  "wipe",
				})
			}
			if mdmActions.ClearPasscodeRef != nil {
				androidCommandRefs = append(androidCommandRefs, refKey{
					uuid:     *mdmActions.ClearPasscodeRef,
					hostUUID: host.UUID,
					hostID:   host.ID,
					refType:  "clear_passcode",
				})
			}

		case "linux":
			// Linux uses scripts for lock, unlock, and wipe
			if mdmActions.LockRef != nil {
				scriptRefs = append(scriptRefs, refKey{
					uuid:    *mdmActions.LockRef,
					hostID:  host.ID,
					refType: "lock",
				})
			}
			if mdmActions.UnlockRef != nil {
				scriptRefs = append(scriptRefs, refKey{
					uuid:    *mdmActions.UnlockRef,
					hostID:  host.ID,
					refType: "unlock",
				})
			}
			if mdmActions.WipeRef != nil {
				scriptRefs = append(scriptRefs, refKey{
					uuid:    *mdmActions.WipeRef,
					hostID:  host.ID,
					refType: "wipe",
				})
			}
		}

	}

	// Batch query Apple MDM commands
	if len(appleCommandRefs) > 0 {
		cmdUUIDs := make([]string, 0, len(appleCommandRefs))
		cmdUUIDMap := make(map[string][]refKey)
		for _, ref := range appleCommandRefs {
			if _, exists := cmdUUIDMap[ref.uuid]; !exists {
				cmdUUIDs = append(cmdUUIDs, ref.uuid)
			}
			cmdUUIDMap[ref.uuid] = append(cmdUUIDMap[ref.uuid], ref)
		}

		// Query commands
		cmdStmt := `SELECT command_uuid, request_type FROM nano_commands WHERE command_uuid IN (?)`
		cmdQuery, cmdArgs, err := sqlx.In(cmdStmt, cmdUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build IN query for apple commands")
		}

		var commands []struct {
			CommandUUID string `db:"command_uuid"`
			RequestType string `db:"request_type"`
		}

		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &commands, cmdQuery, cmdArgs...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select apple mdm commands batch")
		}

		commandMap := make(map[string]*fleet.MDMCommand)
		for _, cmd := range commands {
			commandMap[cmd.CommandUUID] = &fleet.MDMCommand{
				CommandUUID: cmd.CommandUUID,
				RequestType: cmd.RequestType,
			}
		}

		// Query command results
		resultStmt := `SELECT command_uuid, id, status FROM nano_command_results WHERE command_uuid IN (?)`
		resultQuery, resultArgs, err := sqlx.In(resultStmt, cmdUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build IN query for apple command results")
		}

		var results []struct {
			CommandUUID string `db:"command_uuid"`
			ID          string `db:"id"`
			Status      string `db:"status"`
		}

		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, resultQuery, resultArgs...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select apple mdm command results batch")
		}

		// Build map of command_uuid -> host_uuid -> result
		resultMap := make(map[string]map[string]*fleet.MDMCommandResult)
		for _, res := range results {
			if resultMap[res.CommandUUID] == nil {
				resultMap[res.CommandUUID] = make(map[string]*fleet.MDMCommandResult)
			}
			// Only keep terminal statuses
			if res.Status == fleet.MDMAppleStatusAcknowledged || res.Status == fleet.MDMAppleStatusError || res.Status == fleet.MDMAppleStatusCommandFormatError {
				resultMap[res.CommandUUID][res.ID] = &fleet.MDMCommandResult{
					CommandUUID: res.CommandUUID,
					Status:      res.Status,
					HostUUID:    res.ID,
				}
			}
		}

		// Assign commands and results to status objects
		for cmdUUID, refs := range cmdUUIDMap {
			cmd := commandMap[cmdUUID]
			for _, ref := range refs {
				status := statusMap[ref.hostID]
				var cmdRes *fleet.MDMCommandResult
				if resultMap[cmdUUID] != nil {
					cmdRes = resultMap[cmdUUID][ref.hostUUID]
				}

				switch ref.refType {
				case "lock":
					status.LockMDMCommand = cmd
					status.LockMDMCommandResult = cmdRes
				case "unlock":
					status.UnlockMDMCommand = cmd
					status.UnlockMDMCommandResult = cmdRes
				case "wipe":
					status.WipeMDMCommand = cmd
					status.WipeMDMCommandResult = cmdRes
				}
			}
		}
	}

	// Batch query Windows MDM commands
	if len(windowsCommandRefs) > 0 {
		cmdUUIDs := make([]string, 0, len(windowsCommandRefs))
		cmdUUIDMap := make(map[string][]refKey)
		for _, ref := range windowsCommandRefs {
			if _, exists := cmdUUIDMap[ref.uuid]; !exists {
				cmdUUIDs = append(cmdUUIDs, ref.uuid)
			}
			cmdUUIDMap[ref.uuid] = append(cmdUUIDMap[ref.uuid], ref)
		}

		// Query commands
		cmdStmt := `SELECT command_uuid, target_loc_uri FROM windows_mdm_commands WHERE command_uuid IN (?)`
		cmdQuery, cmdArgs, err := sqlx.In(cmdStmt, cmdUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build IN query for windows commands")
		}

		var commands []struct {
			CommandUUID  string `db:"command_uuid"`
			TargetLocURI string `db:"target_loc_uri"`
		}

		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &commands, cmdQuery, cmdArgs...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select windows mdm commands batch")
		}

		commandMap := make(map[string]*fleet.MDMCommand)
		for _, cmd := range commands {
			commandMap[cmd.CommandUUID] = &fleet.MDMCommand{
				CommandUUID: cmd.CommandUUID,
				RequestType: cmd.TargetLocURI,
			}
		}

		// Query command results - JOIN with enrollments to get host_uuid
		resultStmt := `
			SELECT
				wcr.command_uuid,
				we.host_uuid,
				wcr.status_code
			FROM
				windows_mdm_command_results wcr
				INNER JOIN mdm_windows_enrollments we ON wcr.enrollment_id = we.id
			WHERE
				wcr.command_uuid IN (?)`
		resultQuery, resultArgs, err := sqlx.In(resultStmt, cmdUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build IN query for windows command results")
		}

		var results []struct {
			CommandUUID string `db:"command_uuid"`
			HostUUID    string `db:"host_uuid"`
			StatusCode  string `db:"status_code"`
		}

		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, resultQuery, resultArgs...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select windows mdm command results batch")
		}

		// Build map of command_uuid -> host_uuid -> result
		resultMap := make(map[string]map[string]*fleet.MDMCommandResult)
		for _, res := range results {
			if resultMap[res.CommandUUID] == nil {
				resultMap[res.CommandUUID] = make(map[string]*fleet.MDMCommandResult)
			}
			resultMap[res.CommandUUID][res.HostUUID] = &fleet.MDMCommandResult{
				CommandUUID: res.CommandUUID,
				Status:      res.StatusCode,
				HostUUID:    res.HostUUID,
			}
		}

		// Assign commands and results to status objects
		for cmdUUID, refs := range cmdUUIDMap {
			cmd := commandMap[cmdUUID]
			for _, ref := range refs {
				status := statusMap[ref.hostID]
				var cmdRes *fleet.MDMCommandResult
				if resultMap[cmdUUID] != nil {
					cmdRes = resultMap[cmdUUID][ref.hostUUID]
				}

				status.WipeMDMCommand = cmd
				status.WipeMDMCommandResult = cmdRes
			}
		}

		resetHosts := make(map[string][]*fleet.HostLockWipeStatus)
		for _, refs := range cmdUUIDMap {
			for _, ref := range refs {
				if status := statusMap[ref.hostID]; status != nil && status.IsWiped() && status.IsReset() {
					resetHosts[ref.hostUUID] = append(resetHosts[ref.hostUUID], status)
				}
			}
		}
		if len(resetHosts) > 0 {
			queued, err := windowsHostsWithPendingRemoteWipeDB(ctx, ds.reader(ctx), slices.Collect(maps.Keys(resetHosts)))
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "get wipes queued after reset")
			}
			for hostUUID, statuses := range resetHosts {
				_, isQueued := queued[hostUUID]
				for _, status := range statuses {
					status.WipeQueuedAfterReset = isQueued
				}
			}
		}
	}

	// Batch query Android MDM commands (lock/wipe via AMAPI). Pending rows leave the result nil
	// so HostLockWipeStatus.IsPendingLock/IsPendingWipe report "pending"; acknowledged/error
	// rows populate the result with the Android status string ("acknowledged" or "error").
	if len(androidCommandRefs) > 0 {
		cmdUUIDs := make([]string, 0, len(androidCommandRefs))
		cmdUUIDMap := make(map[string][]refKey)
		for _, ref := range androidCommandRefs {
			if _, exists := cmdUUIDMap[ref.uuid]; !exists {
				cmdUUIDs = append(cmdUUIDs, ref.uuid)
			}
			cmdUUIDMap[ref.uuid] = append(cmdUUIDMap[ref.uuid], ref)
		}

		cmdStmt := `SELECT command_uuid, host_uuid, command_type, status FROM mdm_android_commands WHERE command_uuid IN (?)`
		cmdQuery, cmdArgs, err := sqlx.In(cmdStmt, cmdUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build IN query for android commands")
		}

		var rows []struct {
			CommandUUID string `db:"command_uuid"`
			HostUUID    string `db:"host_uuid"`
			CommandType string `db:"command_type"`
			Status      string `db:"status"`
		}
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, cmdQuery, cmdArgs...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select android mdm commands batch")
		}

		commandMap := make(map[string]*fleet.MDMCommand, len(rows))
		resultMap := make(map[string]*fleet.MDMCommandResult, len(rows))
		for _, r := range rows {
			commandMap[r.CommandUUID] = &fleet.MDMCommand{
				CommandUUID: r.CommandUUID,
				RequestType: r.CommandType,
			}
			if r.Status != string(android.MDMAndroidCommandStatusPending) {
				resultMap[r.CommandUUID] = &fleet.MDMCommandResult{
					CommandUUID: r.CommandUUID,
					HostUUID:    r.HostUUID,
					Status:      r.Status,
				}
			}
		}

		for cmdUUID, refs := range cmdUUIDMap {
			cmd := commandMap[cmdUUID]
			cmdRes := resultMap[cmdUUID]
			for _, ref := range refs {
				status := statusMap[ref.hostID]
				switch ref.refType {
				case "lock":
					status.LockMDMCommand = cmd
					status.LockMDMCommandResult = cmdRes
				case "wipe":
					status.WipeMDMCommand = cmd
					status.WipeMDMCommandResult = cmdRes
				case "clear_passcode":
					status.ClearPasscodeMDMCommand = cmd
					status.ClearPasscodeMDMCommandResult = cmdRes
				}
			}
		}
	}

	// Batch query script results
	if len(scriptRefs) > 0 {
		execIDs := make([]string, 0, len(scriptRefs))
		execIDMap := make(map[string]refKey)
		for _, ref := range scriptRefs {
			execIDs = append(execIDs, ref.uuid)
			execIDMap[ref.uuid] = ref
		}

		scriptStmt := `
			SELECT
				execution_id,
				exit_code,
				canceled
			FROM
				host_script_results
			WHERE
				execution_id IN (?)
		`
		scriptQuery, scriptArgs, err := sqlx.In(scriptStmt, execIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build IN query for script results")
		}

		var scriptResults []struct {
			ExecutionID string `db:"execution_id"`
			ExitCode    *int64 `db:"exit_code"`
			Canceled    bool   `db:"canceled"`
		}

		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &scriptResults, scriptQuery, scriptArgs...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select script results batch")
		}

		scriptResultMap := make(map[string]*fleet.HostScriptResult)
		for _, sr := range scriptResults {
			scriptResultMap[sr.ExecutionID] = &fleet.HostScriptResult{
				ExecutionID: sr.ExecutionID,
				ExitCode:    sr.ExitCode,
				Canceled:    sr.Canceled,
			}
		}

		// Assign script results to status objects
		for execID, ref := range execIDMap {
			status := statusMap[ref.hostID]
			scriptResult := scriptResultMap[execID]

			switch ref.refType {
			case "lock":
				status.LockScript = scriptResult
			case "unlock":
				status.UnlockScript = scriptResult
			case "wipe":
				status.WipeScript = scriptResult
			}
		}
	}

	return statusMap, nil
}

// getHostMDMAndroidCommand returns the Fleet-shaped MDMCommand + MDMCommandResult for a host_mdm_actions ref pointing
// at mdm_android_commands.command_uuid. Mirrors getHostMDMAppleCommand / getHostMDMWindowsCommand so the
// GetHostLockWipeStatus consumer can stay platform-agnostic. While the command is still pending (no Pub/Sub ack yet),
// result is nil, matching how a pending Apple command leaves LockMDMCommandResult nil.
func (ds *Datastore) getHostMDMAndroidCommand(ctx context.Context, cmdUUID string) (*fleet.MDMCommand, *fleet.MDMCommandResult, error) {
	cmd, err := ds.GetMDMAndroidCommandByUUID(ctx, cmdUUID)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "get android mdm command")
	}

	mdmCmd := &fleet.MDMCommand{
		CommandUUID: cmd.CommandUUID,
		RequestType: cmd.CommandType,
	}

	// Pending status means no Pub/Sub COMMAND notification has arrived yet; leave result nil so
	// IsPendingLock/IsPendingWipe report "pending" and IsLocked/IsWiped report false.
	if cmd.Status == string(android.MDMAndroidCommandStatusPending) {
		return mdmCmd, nil, nil
	}

	return mdmCmd, &fleet.MDMCommandResult{
		CommandUUID: cmd.CommandUUID,
		HostUUID:    cmd.HostUUID,
		Status:      cmd.Status,
		UpdatedAt:   cmd.UpdatedAt,
	}, nil
}

func (ds *Datastore) getHostMDMWindowsCommand(ctx context.Context, cmdUUID, hostUUID string) (*fleet.MDMCommand, *fleet.MDMCommandResult, error) {
	cmd, err := ds.getMDMCommand(ctx, ds.reader(ctx), cmdUUID)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "get Windows MDM command")
	}

	// get the MDM command result, which may be not found (indicating the command doesn't exist).
	// If it is pending, then it returns 101, and result will be empty.
	cmdResults, err := ds.GetMDMWindowsCommandResults(ctx, cmdUUID, hostUUID)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "get Windows MDM command result")
	}

	// defensive check: the results are already scoped to the host
	var cmdRes *fleet.MDMCommandResult
	for _, r := range cmdResults {
		if r.HostUUID != hostUUID {
			continue
		}

		if r.Status == "101" || string(r.Result) == "" {
			// command is still pending
			continue
		}

		// all statuses for Windows indicate end of processing of the command
		// (there is no equivalent of "NotNow" or "Idle" as for Apple).
		cmdRes = r
		break
	}
	return cmd, cmdRes, nil
}

func (ds *Datastore) getHostMDMAppleCommand(ctx context.Context, cmdUUID, hostUUID string) (*fleet.MDMCommand, *fleet.MDMCommandResult, error) {
	cmd, err := ds.getMDMCommand(ctx, ds.reader(ctx), cmdUUID)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "get Apple MDM command")
	}

	// get the MDM command result, which may be not found (indicating the command
	// is pending). Note that it doesn't return ErrNoRows if not found, it
	// returns success and an empty cmdRes slice.
	cmdResults, err := ds.GetMDMAppleCommandResults(ctx, cmdUUID, hostUUID)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "get Apple MDM command result")
	}

	// filter by result status to preserve old behavior of this method where it doesn't return pending results.
	var cmdRes *fleet.MDMCommandResult
	for _, r := range cmdResults {
		if r.HostUUID != hostUUID {
			// this should never happen because we already filter by hostUUID, but just in case
			continue
		}
		if r.Status == fleet.MDMAppleStatusAcknowledged || r.Status == fleet.MDMAppleStatusError || r.Status == fleet.MDMAppleStatusCommandFormatError {
			cmdRes = r
			break
		}
	}
	return cmd, cmdRes, nil
}

// LockHostViaScript will create the script execution request and update
// host_mdm_actions in a single transaction.
func (ds *Datastore) LockHostViaScript(ctx context.Context, request *fleet.HostScriptRequestPayload, hostFleetPlatform string) error {
	var res *fleet.HostScriptResult
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error

		scRes, err := insertScriptContents(ctx, tx, request.ScriptContents)
		if err != nil {
			return err
		}

		id, _ := scRes.LastInsertId()
		request.ScriptContentID = uint(id) //nolint:gosec // dismiss G115

		res, err = ds.newHostScriptExecutionRequest(ctx, tx, request, true)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "lock host via script create execution")
		}

		// on duplicate we don't clear any other existing state because at this
		// point in time, this is just a request to lock the host that is recorded,
		// it is pending execution. The host's state should be updated to "locked"
		// only when the script execution is successfully completed, and then any
		// unlock or wipe references should be cleared.
		const stmt = `
	INSERT INTO host_mdm_actions
	(
		host_id,
		lock_ref,
		fleet_platform
	)
	VALUES (?,?,?)
	ON DUPLICATE KEY UPDATE
		lock_ref = VALUES(lock_ref)
	`

		_, err = tx.ExecContext(ctx, stmt,
			request.HostID,
			res.ExecutionID,
			hostFleetPlatform,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "lock host via script update mdm actions")
		}
		// A host held for Windows zero-touch setup runs only its lock or unlock, which activation can tell apart only now.
		if _, err := ds.activateNextUpcomingActivity(ctx, tx, request.HostID, ""); err != nil {
			return ctxerr.Wrap(ctx, err, "activate lock script")
		}

		return nil
	})
}

// UnlockHostViaScript will create the script execution request and update
// host_mdm_actions in a single transaction.
func (ds *Datastore) UnlockHostViaScript(ctx context.Context, request *fleet.HostScriptRequestPayload, hostFleetPlatform string) error {
	var res *fleet.HostScriptResult
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error

		scRes, err := insertScriptContents(ctx, tx, request.ScriptContents)
		if err != nil {
			return err
		}

		id, _ := scRes.LastInsertId()
		request.ScriptContentID = uint(id) //nolint:gosec // dismiss G115

		res, err = ds.newHostScriptExecutionRequest(ctx, tx, request, true)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "unlock host via script create execution")
		}

		// on duplicate we don't clear any other existing state because at this
		// point in time, this is just a request to unlock the host that is
		// recorded, it is pending execution. The host's state should be updated to
		// "unlocked" only when the script execution is successfully completed, and
		// then any lock or wipe references should be cleared.
		const stmt = `
	INSERT INTO host_mdm_actions
	(
		host_id,
		unlock_ref,
		fleet_platform
	)
	VALUES (?,?,?)
	ON DUPLICATE KEY UPDATE
		unlock_ref = VALUES(unlock_ref),
		unlock_pin = NULL
	`

		_, err = tx.ExecContext(ctx, stmt,
			request.HostID,
			res.ExecutionID,
			hostFleetPlatform,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "unlock host via script update mdm actions")
		}
		// A host held for Windows zero-touch setup runs only its lock or unlock, which activation can tell apart only now.
		if _, err := ds.activateNextUpcomingActivity(ctx, tx, request.HostID, ""); err != nil {
			return ctxerr.Wrap(ctx, err, "activate unlock script")
		}

		return nil
	})
}

// WipeHostViaScript creates the script execution request and updates the
// host_mdm_actions table in a single transaction.
func (ds *Datastore) WipeHostViaScript(ctx context.Context, request *fleet.HostScriptRequestPayload, hostFleetPlatform string) error {
	var res *fleet.HostScriptResult
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error

		scRes, err := insertScriptContents(ctx, tx, request.ScriptContents)
		if err != nil {
			return err
		}

		id, _ := scRes.LastInsertId()
		request.ScriptContentID = uint(id) //nolint:gosec // dismiss G115

		res, err = ds.newHostScriptExecutionRequest(ctx, tx, request, true)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "wipe host via script create execution")
		}

		// on duplicate we don't clear any other existing state because at this
		// point in time, this is just a request to wipe the host that is recorded,
		// it is pending execution, so if it was locked, it is still locked (so the
		// lock_ref info must still be there).
		const stmt = `
	INSERT INTO host_mdm_actions
	(
		host_id,
		wipe_ref,
		fleet_platform
	)
	VALUES (?,?,?)
	ON DUPLICATE KEY UPDATE
		wipe_ref = VALUES(wipe_ref)
	`

		_, err = tx.ExecContext(ctx, stmt,
			request.HostID,
			res.ExecutionID,
			hostFleetPlatform,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "wipe host via script update mdm actions")
		}

		return err
	})
}

// UnlockHostManually records a manual unlock request for the given host.
// ts must be in UTC to ensure consistency with the STR_TO_DATE comparison in CleanAppleMDMLock.
func (ds *Datastore) UnlockHostManually(ctx context.Context, hostID uint, hostFleetPlatform string, ts time.Time) error {
	const stmt = `
	INSERT INTO host_mdm_actions
	(
		host_id,
		unlock_ref,
		fleet_platform
	)
	VALUES (?, ?, ?)
	ON DUPLICATE KEY UPDATE
		-- do not overwrite if a value is already set
		unlock_ref = IF(unlock_ref IS NULL, VALUES(unlock_ref), unlock_ref)
	`
	// for macOS, the unlock_ref is just the timestamp at which the user first
	// requested to unlock the host. This then indicates in the host's status
	// that it's pending an unlock (which requires manual intervention by
	// entering a PIN on the device). The /unlock endpoint can be called multiple
	// times, so we record the timestamp of the first time it was requested and
	// from then on, the host is marked as "pending unlock" until the device is
	// actually unlocked with the PIN. The actual unlocking happens when the
	// device sends an Idle MDM request.
	unlockRef := ts.UTC().Format(time.DateTime)
	_, err := ds.writer(ctx).ExecContext(ctx, stmt, hostID, unlockRef, hostFleetPlatform)
	return ctxerr.Wrap(ctx, err, "record manual unlock host request")
}

func buildHostLockWipeStatusUpdateStmt(refCol string, succeeded bool, joinPart string, setUnlockRef bool) string {
	var alias string

	stmt := `UPDATE host_mdm_actions `
	if joinPart != "" {
		stmt += `hma ` + joinPart
		alias = "hma."
	}
	stmt += ` SET `

	if succeeded {
		switch refCol {
		case "lock_ref":
			// Note that this must not clear the unlock_pin, because recording the
			// lock request does generate the PIN and store it there to be used by an
			// eventual unlock.
			if !setUnlockRef {
				stmt += fmt.Sprintf("%sunlock_ref = NULL, %[1]swipe_ref = NULL", alias)
			} else {
				// Currently only used for Apple MDM devices.
				// We set the unlock_ref to current time since the device can be unlocked any time after the lock.
				// Apple MDM does not have a concept of unlock pending.
				// UTC_TIMESTAMP() is used to ensure timezone consistency with the comparison in CleanAppleMDMLock.
				stmt += fmt.Sprintf("%sunlock_ref = UTC_TIMESTAMP(), %[1]swipe_ref = NULL", alias)
			}
		case "unlock_ref":
			// a successful unlock clears itself as well as the lock ref, because
			// unlock is the default state so we don't need to keep its unlock_ref
			// around once it's confirmed.
			stmt += fmt.Sprintf("%slock_ref = NULL, %[1]sunlock_ref = NULL, %[1]sunlock_pin = NULL, %[1]swipe_ref = NULL", alias)
		case "wipe_ref":
			stmt += fmt.Sprintf("%slock_ref = NULL, %[1]sunlock_ref = NULL, %[1]sunlock_pin = NULL", alias)
		}
	} else {
		// if the action failed, then we clear the reference to that action itself so
		// the host stays in the previous state (it doesn't transition to the new
		// state).
		stmt += fmt.Sprintf("%s"+refCol+" = NULL", alias)
	}
	return stmt
}

func (ds *Datastore) UpdateHostLockWipeStatusFromAppleMDMResult(ctx context.Context, hostUUID, cmdUUID, requestType string, succeeded bool) error {
	// a bit of MDM protocol leaking in the mysql layer, but it's either that or
	// the other way around (MDM protocol would translate to database column)
	var refCol string
	var setUnlockRef bool
	switch requestType {
	case "EraseDevice":
		refCol = "wipe_ref"
	case "DeviceLock":
		refCol = "lock_ref"
		setUnlockRef = true
	case "EnableLostMode":
		refCol = "lock_ref"
	case "DisableLostMode":
		refCol = "unlock_ref"
	default:
		return nil
	}
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// A device can acknowledge a lock/wipe that was canceled after it
		// already fetched the command (Apple's protocol has no retract). The
		// device really is locked/wiped then, so restore the canceled state
		// first and let the normal update below run as if the cancel never
		// happened. An Error result means the command didn't run — no restore.
		if succeeded && refCol != "unlock_ref" {
			if err := ds.restoreCanceledLockWipeRef(ctx, tx, hostUUID, cmdUUID, requestType); err != nil {
				return err
			}
		}
		if succeeded && (requestType == fleet.EnableLostModeCmdName || requestType == fleet.DisableLostModeCmdName) {
			// Conditional access relies on this value, which is otherwise only as recent as the last refetch.
			if _, err := tx.ExecContext(ctx,
				`UPDATE host_mdm_apple_device_vitals SET is_mdm_lost_mode_enabled = ? WHERE host_uuid = ?`,
				requestType == fleet.EnableLostModeCmdName, hostUUID); err != nil {
				return ctxerr.Wrap(ctx, err, "update Lost Mode in device vitals")
			}
		}
		_, err := updateHostLockWipeStatusFromResultAndHostUUID(ctx, tx, hostUUID, refCol, cmdUUID, succeeded, setUnlockRef)
		return err
	})
}

// restoreCanceledLockWipeRef makes an acknowledged-but-canceled lock/wipe
// command whole again: canceling deactivated its queue row and cleared its
// host_mdm_actions ref, so without a restore the ack would update nothing and
// the host would report unlocked while it is really locked/wiped, with the
// unlock PIN unretrievable. Re-activating the row and restoring the ref (PIN
// recovered from the stored command plist) reproduces the exact state a
// never-canceled acknowledgment leaves. The command cannot be re-delivered to
// the device: commands are only served while they have no result row.
//
// Queue rows deactivated by other paths (re-enrollment queue clearing, SCEP
// renewal sweeps) take this same path when the device acknowledged the
// command anyway, which is deliberate — those today strand the host in a
// state Fleet misreports.
func (ds *Datastore) restoreCanceledLockWipeRef(ctx context.Context, tx sqlx.ExtContext, hostUUID, cmdUUID, requestType string) error {
	var active bool
	err := sqlx.GetContext(ctx, tx, &active,
		`SELECT active FROM nano_enrollment_queue WHERE id = ? AND command_uuid = ?`, hostUUID, cmdUUID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return ctxerr.Wrap(ctx, err, "check queue row for canceled lock/wipe restore")
	case active:
		// storing a result never deactivates the queue row, so an active row
		// means the command was never canceled — nothing to restore
		return nil
	}

	var host struct {
		ID       uint   `db:"id"`
		Platform string `db:"platform"`
	}
	// hosts.uuid is not unique (cloned VMs, re-enrollment); the highest id is
	// the live enrollment
	err = sqlx.GetContext(ctx, tx, &host,
		`SELECT id, platform FROM hosts WHERE uuid = ? ORDER BY id DESC LIMIT 1`, hostUUID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return ctxerr.Wrap(ctx, err, "load host for canceled lock/wipe restore")
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE nano_enrollment_queue SET active = 1 WHERE id = ? AND command_uuid = ?`, hostUUID, cmdUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "reactivate canceled lock/wipe command")
	}

	// The IF(... IS NULL ...) guards ensure a non-NULL ref is never clobbered:
	// if a newer lock/wipe was issued after the cancel, that command's
	// lifecycle resolves the host's true state and this late ack must not
	// overwrite its pending ref (or PIN).
	if requestType == "EraseDevice" {
		_, err = tx.ExecContext(ctx, `
INSERT INTO host_mdm_actions (host_id, wipe_ref, fleet_platform)
VALUES (?, ?, ?)
ON DUPLICATE KEY UPDATE
	wipe_ref = IF(wipe_ref IS NULL, VALUES(wipe_ref), wipe_ref)`,
			host.ID, cmdUUID, fleet.PlatformFromHost(host.Platform))
		return ctxerr.Wrap(ctx, err, "restore wipe_ref for canceled wipe")
	}

	// EnableLostMode commands carry no PIN and store "" at enqueue time
	var pin string
	if requestType == "DeviceLock" {
		var raw []byte
		if err := sqlx.GetContext(ctx, tx, &raw,
			`SELECT command FROM nano_commands WHERE command_uuid = ?`, cmdUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "load command plist for canceled lock restore")
		}
		var payload struct {
			Command struct {
				PIN string
			}
		}
		if err := plist.Unmarshal(raw, &payload); err != nil {
			// erroring would abort the ack processing and poison every
			// re-delivery of the device's report, so skip the restore instead
			ds.logger.WarnContext(ctx, "canceled lock restore: cannot parse stored command plist, skipping restore",
				"command_uuid", cmdUUID, "err", err)
			return nil
		}
		if payload.Command.PIN == "" {
			// a raw DeviceLock sent via POST /commands/run may carry no PIN;
			// restoring lock_ref without one would leave a lock the admin
			// cannot unlock and CleanAppleMDMLock cannot clear, and erroring
			// here would poison every re-delivery of the device's report —
			// skip the restore, matching the no-bookkeeping behavior raw
			// commands have always had (Fleet-issued locks always embed a PIN)
			return nil
		}
		pin = payload.Command.PIN
	}

	// unlock_pin must be assigned before lock_ref: MySQL evaluates the
	// assignments left to right using already-updated values, so once lock_ref
	// is set its guard turns false.
	_, err = tx.ExecContext(ctx, `
INSERT INTO host_mdm_actions (host_id, lock_ref, unlock_pin, fleet_platform)
VALUES (?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
	unlock_pin = IF(lock_ref IS NULL AND wipe_ref IS NULL, VALUES(unlock_pin), unlock_pin),
	lock_ref   = IF(lock_ref IS NULL AND wipe_ref IS NULL, VALUES(lock_ref), lock_ref)`,
		host.ID, cmdUUID, pin, fleet.PlatformFromHost(host.Platform))
	return ctxerr.Wrap(ctx, err, "restore lock_ref for canceled lock")
}

func updateHostLockWipeStatusFromResultAndHostUUID(
	ctx context.Context, tx sqlx.ExtContext, hostUUID, refCol, cmdUUID string, succeeded bool, setUnlockRef bool,
) (int64, error) {
	stmt := buildHostLockWipeStatusUpdateStmt(refCol, succeeded, `JOIN hosts h ON hma.host_id = h.id`, setUnlockRef)
	stmt += ` WHERE h.uuid = ? AND hma.` + refCol + ` = ?`
	res, err := tx.ExecContext(ctx, stmt, hostUUID, cmdUUID)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "update host lock/wipe status from result via host uuid")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "get rows affected for host lock/wipe status update")
	}
	return n, nil
}

func updateHostLockWipeStatusFromResult(ctx context.Context, tx sqlx.ExtContext, hostID uint, refCol string, succeeded bool) error {
	stmt := buildHostLockWipeStatusUpdateStmt(refCol, succeeded, "", false)
	stmt += ` WHERE host_id = ?`
	_, err := tx.ExecContext(ctx, stmt, hostID)
	return ctxerr.Wrap(ctx, err, "update host lock/wipe status from result")
}

func (ds *Datastore) updateUninstallStatusFromResult(ctx context.Context, tx sqlx.ExtContext, hostID uint, executionID string, exitCode int) error {
	stmt := `
	UPDATE host_software_installs SET uninstall_script_exit_code = ? WHERE execution_id = ? AND host_id = ?
	`
	if _, err := tx.ExecContext(ctx, stmt, exitCode, executionID, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "update uninstall status from result")
	}
	// NOTE: no need to call activateNextUpcomingActivity here as this function
	// is called from SetHostScriptExecutionResult which will call it before
	// completing.
	return nil
}

func (ds *Datastore) CleanupUnusedScriptContents(ctx context.Context) error {
	deleteStmt := `
DELETE FROM
  script_contents
WHERE
  NOT EXISTS (
    SELECT 1 FROM host_script_results WHERE script_content_id = script_contents.id)
  AND NOT EXISTS (
    SELECT 1 FROM scripts WHERE script_content_id = script_contents.id)
  AND NOT EXISTS (
    SELECT 1 FROM software_installers si
    WHERE script_contents.id IN (si.install_script_content_id, si.post_install_script_content_id, si.uninstall_script_content_id)
  )
  AND NOT EXISTS (
    SELECT 1 FROM setup_experience_scripts WHERE script_content_id = script_contents.id
	)
  AND NOT EXISTS (
    SELECT 1 FROM script_upcoming_activities WHERE script_content_id = script_contents.id
	)
  AND NOT EXISTS (
    SELECT 1 FROM vpp_apps_teams vat
    WHERE script_contents.id IN (vat.install_script_content_id, vat.post_install_script_content_id, vat.uninstall_script_content_id)
  )
`
	_, err := ds.writer(ctx).ExecContext(ctx, deleteStmt)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "cleaning up unused script contents")
	}
	return nil
}

// Without these, MySQL may evaluate a guard by materializing the whole
// referenced table once per statement. host_mdm_actions is left out: one row
// per host, and its ref columns are not indexed everywhere this runs.
const deletableHostScriptResultHints = `/*+ NO_SEMIJOIN(@sesr) NO_SEMIJOIN(@hsi) NO_SEMIJOIN(@bahr) */`

// deletableHostScriptResultPredicate is shared whole by the select and the
// delete, so the re-check on the primary cannot drift from the reader's. One
// subquery per host_mdm_actions column. created_at is when the run was handed
// out, so updated_at is what bounds the result. A deleted host's pending run can
// never report, so it doesn't need to finish first.
const deletableHostScriptResultPredicate = `(hsr.exit_code IS NOT NULL OR hsr.canceled = 1 OR hsr.host_deleted_at IS NOT NULL)
	AND hsr.created_at < ? AND hsr.updated_at < ?
	AND NOT EXISTS (SELECT 1 FROM host_mdm_actions hma WHERE hma.lock_ref = hsr.execution_id)
	AND NOT EXISTS (SELECT 1 FROM host_mdm_actions hma WHERE hma.unlock_ref = hsr.execution_id)
	AND NOT EXISTS (SELECT 1 FROM host_mdm_actions hma WHERE hma.wipe_ref = hsr.execution_id)
	AND NOT EXISTS (SELECT /*+ QB_NAME(sesr) */ 1 FROM setup_experience_status_results sesr WHERE sesr.script_execution_id = hsr.execution_id)
	AND NOT EXISTS (SELECT /*+ QB_NAME(hsi) */ 1 FROM host_software_installs hsi WHERE hsi.execution_id = hsr.execution_id)
	AND NOT EXISTS (SELECT /*+ QB_NAME(bahr) */ 1 FROM batch_activity_host_results bahr WHERE bahr.host_execution_id = hsr.execution_id)`

func (ds *Datastore) CleanupHostScriptResults(ctx context.Context, olderThan time.Time) (int64, error) {
	const (
		batchSize  = 500
		maxBatches = 200 // 100k rows per tick
	)
	return cleanupHostScriptResultsDB(ctx, ds, olderThan, batchSize, maxBatches)
}

// Keyset cursor on the created_at index. Rows the sweep keeps are passed once
// per run rather than once per batch, and there can be many: a run a host never
// answered stays pinned forever, at the front of the index. created_at has ties,
// so the cursor carries the primary key too.
const expiredHostScriptResultsStmt = `
SELECT ` + deletableHostScriptResultHints + ` hsr.id, hsr.created_at
FROM host_script_results hsr
WHERE hsr.created_at >= ? AND (hsr.created_at > ? OR hsr.id > ?)
	AND ` + deletableHostScriptResultPredicate + `
ORDER BY hsr.created_at, hsr.id
LIMIT ?`

func cleanupHostScriptResultsDB(ctx context.Context, ds *Datastore, olderThan time.Time, batchSize, maxBatches int) (int64, error) {
	type resultKey struct {
		ID        uint      `db:"id"`
		CreatedAt time.Time `db:"created_at"`
	}
	var deleted int64
	// TIMESTAMP epoch, not a zero time.Time: the driver serializes that as
	// "0000-00-00", which MySQL rejects under NO_ZERO_DATE.
	last := resultKey{CreatedAt: time.Unix(0, 0).UTC()}
	hitCap := true
	for range maxBatches {
		var rows []resultKey
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, expiredHostScriptResultsStmt,
			last.CreatedAt, last.CreatedAt, last.ID, olderThan, olderThan, batchSize); err != nil {
			return deleted, ctxerr.Wrap(ctx, err, "select expired host script results")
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

		var n int64
		err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
			// Decrement from the automation runs so it lines up with the number of rows in the table
			err := decrementHostPolicyAutomationRunCountsDB(ctx, tx, fleet.ActivityTypeRanScript{}, ids, olderThan)
			if err != nil {
				return err
			}

			n, err = deleteHostScriptResultsByIDs(ctx, tx, ids, olderThan)
			return err
		})
		if err != nil {
			return deleted, err
		}
		deleted += n
		// The cursor moved past this batch whether or not the delete took it, so
		// only a short page ends the run.
		if len(rows) < batchSize {
			hitCap = false
			break
		}
	}
	if hitCap {
		ds.logger.WarnContext(ctx, "cleanup host script results hit its batch cap, any remaining rows are cleaned on the next run",
			"deleted", deleted, "max_batches", maxBatches)
	}
	return deleted, nil
}

const deleteExpiredHostScriptResultsStmt = `
DELETE ` + deletableHostScriptResultHints + ` hsr FROM host_script_results hsr
WHERE hsr.id IN (?) AND ` + deletableHostScriptResultPredicate

// deleteHostScriptResultsByIDs re-checks the predicate on the primary, since a
// row the reader selected can have been answered or referenced since.
func deleteHostScriptResultsByIDs(ctx context.Context, q sqlx.ExecerContext, ids []uint, olderThan time.Time) (int64, error) {
	stmt, args, err := sqlx.In(deleteExpiredHostScriptResultsStmt, ids, olderThan, olderThan)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "build delete expired host script results")
	}
	res, err := q.ExecContext(ctx, stmt, args...)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "delete expired host script results")
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (ds *Datastore) getOrGenerateScriptContentsID(ctx context.Context, contents string) (uint, error) {
	csum := md5ChecksumScriptContent(contents)
	scriptContentsID, err := ds.optimisticGetOrInsert(ctx,
		&parameterizedStmt{
			Statement: `SELECT id FROM script_contents WHERE md5_checksum = UNHEX(?)`,
			Args:      []interface{}{csum},
		},
		&parameterizedStmt{
			Statement: `INSERT INTO script_contents (md5_checksum, contents) VALUES (UNHEX(?), ?)`,
			Args:      []interface{}{csum, contents},
		},
	)
	if err != nil {
		return 0, err
	}
	return scriptContentsID, nil
}

func teamIDEq(teamID1, teamID2 *uint) bool {
	sameTeamNoTeam := teamID1 == nil && teamID2 == nil
	sameTeamNumber := teamID1 != nil && teamID2 != nil && *teamID1 == *teamID2
	return sameTeamNoTeam || sameTeamNumber
}

var errBatchScriptCanceled = errors.New("batch script canceled")

func (ds *Datastore) batchExecuteScript(ctx context.Context, userID *uint, scriptID uint, hostIDs []uint, batchExecID string) error {
	script, err := ds.Script(ctx, scriptID)
	if err != nil {
		return fleet.NewInvalidArgumentError("script_id", err.Error())
	}

	invalidHostIDPlatform := "batch-invalid-hostid"

	// We need full host info to check if hosts are able to run scripts, see svc.RunHostScript
	fullHosts := make([]*fleet.Host, 0, len(hostIDs))

	// The execution results to be stored in the database
	executions := make([]fleet.BatchExecutionHost, 0, len(fullHosts))

	// Check that all hosts exist before attempting to process them
	for _, hostID := range hostIDs {
		host, err := ds.Host(ctx, hostID)
		if err != nil {
			fullHosts = append(fullHosts, &fleet.Host{
				ID:       hostID,
				Platform: invalidHostIDPlatform,
			})
			continue
		}

		fullHosts = append(fullHosts, host)
	}

	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		for _, host := range fullHosts {
			// Host doesn't exist anymore
			if host.Platform == invalidHostIDPlatform {
				executions = append(executions, fleet.BatchExecutionHost{
					HostID: host.ID,
					Error:  &fleet.BatchExecuteInvalidHost,
				})
				continue
			}

			// The host may have moved to a different team since the batch was
			// scheduled, so re-check it still matches the script's team before running.
			if !teamIDEq(host.TeamID, script.TeamID) {
				executions = append(executions, fleet.BatchExecutionHost{
					HostID: host.ID,
					Error:  &fleet.BatchExecuteIncompatibleTeam,
				})
				continue
			}

			// Non-orbit-enrolled host (iOS, android)
			noNodeKey := host.OrbitNodeKey == nil || *host.OrbitNodeKey == ""
			// Scripts disabled on host
			scriptsDisabled := host.ScriptsEnabled != nil && !*host.ScriptsEnabled

			if noNodeKey || scriptsDisabled {
				executions = append(executions, fleet.BatchExecutionHost{
					HostID: host.ID,
					Error:  &fleet.BatchExecuteIncompatibleFleetd,
				})
				continue
			}

			if !fleet.ValidateScriptPlatform(script.Name, host.Platform) {
				executions = append(executions, fleet.BatchExecutionHost{
					HostID: host.ID,
					Error:  &fleet.BatchExecuteIncompatiblePlatform,
				})
				continue
			}

			executionID, _, err := ds.insertNewHostScriptExecution(ctx, tx, &fleet.HostScriptRequestPayload{
				HostID:          host.ID,
				UserID:          userID,
				ScriptID:        &script.ID,
				ScriptContentID: script.ScriptContentID,
			}, false)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "queueing script for bulk execution")
			}

			executions = append(executions, fleet.BatchExecutionHost{
				HostID:      host.ID,
				ExecutionID: &executionID,
			})
		}

		// Lock the batch so a later cancel waits for this transaction to commit,
		// and roll back if it was canceled during the run.
		var canceled bool
		err = sqlx.GetContext(ctx, tx, &canceled, `SELECT canceled FROM batch_activities WHERE execution_id = ? FOR UPDATE`, batchExecID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "locking batch activity")
		}
		if canceled {
			return errBatchScriptCanceled
		}

		_, err := tx.ExecContext(
			ctx,
			`INSERT INTO batch_activities (execution_id, script_id, status, activity_type, num_targeted, started_at) VALUES (?, ?, ?, ?, ?, NOW())
				ON DUPLICATE KEY UPDATE status = VALUES(status), started_at = VALUES(started_at)`,
			batchExecID,
			script.ID,
			fleet.ScheduledBatchExecutionStarted,
			fleet.BatchExecutionActivityScript,
			len(hostIDs),
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "failed to insert new batch execution")
		}

		args := make([]map[string]any, 0, len(executions))
		for _, execHost := range executions {
			args = append(args, map[string]any{
				"batch_id":          batchExecID,
				"host_id":           execHost.HostID,
				"host_execution_id": execHost.ExecutionID,
				"error":             execHost.Error,
			})
		}

		insertStmt := `
			INSERT INTO batch_activity_host_results (
				batch_execution_id,
				host_id,
				host_execution_id,
				error
			) VALUES (
				:batch_id,
				:host_id,
				:host_execution_id,
				:error
			) ON DUPLICATE KEY UPDATE host_execution_id = VALUES(host_execution_id), error = VALUES(error)`

		if _, err := sqlx.NamedExecContext(ctx, tx, insertStmt, args); err != nil {
			return ctxerr.Wrap(ctx, err, "associating script executions with batch job")
		}

		return nil
	}); err != nil {
		if errors.Is(err, errBatchScriptCanceled) {
			return nil
		}
		return fmt.Errorf("creating bulk execution order: %w", err)
	}

	return nil
}

func (ds *Datastore) BatchScheduleScript(ctx context.Context, userID *uint, scriptID uint, hostIDs []uint, notBefore time.Time) (string, error) {
	batchExecID := uuid.New().String()

	const batchActivitiesStmt = `INSERT INTO batch_activities (execution_id, job_id, script_id, user_id, status, activity_type, num_targeted) VALUES (?, ?, ?, ?, ?, ?, ?)`
	const batchHostsStmt = `INSERT INTO batch_activity_host_results (batch_execution_id, host_id) VALUES (:exec_id, :host_id)`

	argBytes, err := json.Marshal(fleet.BatchActivityScriptJobArgs{
		ExecutionID: batchExecID,
	})
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "encooding job args")
	}

	if err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		job, err := ds.NewJob(ctx, &fleet.Job{
			Name:      fleet.BatchActivityScriptsJobName,
			Args:      (*json.RawMessage)(&argBytes),
			State:     fleet.JobStateQueued,
			NotBefore: notBefore.UTC(),
		})
		if err != nil {
			return ctxerr.Wrap(ctx, err, "creating new job")
		}

		_, err = tx.ExecContext(
			ctx,
			batchActivitiesStmt,
			batchExecID,
			job.ID,
			scriptID,
			userID,
			fleet.ScheduledBatchExecutionScheduled,
			fleet.BatchExecutionActivityScript,
			len(hostIDs),
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "inserting new batch activity")
		}

		args := make([]map[string]any, 0, len(hostIDs))

		for _, hostID := range hostIDs {
			args = append(args, map[string]any{
				"exec_id": batchExecID,
				"host_id": hostID,
			})
		}

		if _, err := sqlx.NamedExecContext(ctx, tx, batchHostsStmt, args); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting batch host results")
		}

		return nil
	}); err != nil {
		return "", ctxerr.Wrap(ctx, err, "creating scheduled script execution")
	}

	return batchExecID, nil
}

func (ds *Datastore) NewBatchScriptExecution(ctx context.Context, userID *uint, scriptID uint, hostIDs []uint) (string, error) {
	batchExecID := uuid.New().String()

	const batchActivitiesStmt = `INSERT INTO batch_activities (execution_id, script_id, user_id, status, activity_type, num_targeted) VALUES (?, ?, ?, ?, ?, ?)`
	const batchHostsStmt = `INSERT INTO batch_activity_host_results (batch_execution_id, host_id) VALUES (:exec_id, :host_id)`

	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(
			ctx,
			batchActivitiesStmt,
			batchExecID,
			scriptID,
			userID,
			fleet.ScheduledBatchExecutionScheduled,
			fleet.BatchExecutionActivityScript,
			len(hostIDs),
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "inserting new batch activity")
		}

		args := make([]map[string]any, 0, len(hostIDs))
		for _, hostID := range hostIDs {
			args = append(args, map[string]any{
				"exec_id": batchExecID,
				"host_id": hostID,
			})
		}

		_, err = sqlx.NamedExecContext(ctx, tx, batchHostsStmt, args)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "inserting batch host results")
		}

		return nil
	})
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "creating batch script execution")
	}

	return batchExecID, nil
}

func (ds *Datastore) CancelBatchScript(ctx context.Context, executionID string) error {
	stmt := `
SELECT
	bahr.host_execution_id,
	bahr.host_id
FROM
	batch_activity_host_results bahr
INNER JOIN
	upcoming_activities ua ON bahr.host_execution_id = ua.execution_id
WHERE
	bahr.batch_execution_id = ?
AND
	bahr.error IS NULL`

	stmtSetCanceled := `
UPDATE
	batch_activities ba
SET
	finished_at = NOW(),
	status = 'finished',
	canceled = 1,
	num_canceled = (SELECT COUNT(*) FROM batch_activity_host_results WHERE batch_execution_id = ba.execution_id)
WHERE
	ba.execution_id = ?`

	stmtCancelStartedRuns := `
UPDATE
	host_script_results hsr
INNER JOIN
	batch_activity_host_results bahr ON bahr.host_execution_id = hsr.execution_id
SET
	hsr.canceled = 1
WHERE
	bahr.batch_execution_id = ?
AND
	hsr.canceled = 0
AND
	hsr.exit_code IS NULL`

	stmtCanceled := `
UPDATE
	batch_activities
SET
	canceled = 1
WHERE
	execution_id = ?`

	activity, err := ds.GetBatchActivity(ctx, executionID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting batch activity")
	}

	if activity.Status == fleet.ScheduledBatchExecutionFinished {
		return nil
	}

	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Wait for a running batch to commit, so the scripts it queued get canceled below.
		var status fleet.ScheduledBatchExecutionStatus
		err = sqlx.GetContext(ctx, tx, &status, `SELECT status FROM batch_activities WHERE execution_id = ? FOR UPDATE`, executionID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "locking batch activity")
		}
		if status == fleet.ScheduledBatchExecutionFinished {
			return nil
		}

		// If job worker exists, mark it as complete to stop it from running
		if jobID := activity.JobID; jobID != nil {
			job, err := ds.GetJob(ctx, *jobID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "failed to find job associated with batch activity")
			}

			job.State = fleet.JobStateSuccess

			if _, err := ds.updateJob(ctx, tx, *jobID, job); err != nil {
				return ctxerr.Wrap(ctx, err, "updating batch activity job")
			}
		}

		if status == fleet.ScheduledBatchExecutionStarted {
			// If the batch activity has started, we need to cancel anything in progress or queued
			toCancel := []struct {
				HostExecutionID string `db:"host_execution_id"`
				HostID          uint   `db:"host_id"`
			}{}

			if err := sqlx.SelectContext(ctx, tx, &toCancel, stmt, executionID); err != nil {
				return ctxerr.Wrap(ctx, err, "selecting hosts to cancel")
			}

			for _, host := range toCancel {
				if _, err := ds.cancelHostUpcomingActivity(ctx, tx, host.HostID, host.HostExecutionID, true); err != nil {
					return ctxerr.Wrap(ctx, err, "canceling upcoming activity")
				}
			}

			// A host can start its batch script run while this loop runs, so set canceled on those too.
			_, err = tx.ExecContext(ctx, stmtCancelStartedRuns, executionID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "canceling started batch script runs")
			}

			if _, err := tx.ExecContext(ctx, stmtCanceled, executionID); err != nil {
				return ctxerr.Wrap(ctx, err, "setting canceled column")
			}

			if err := ds.markActivitiesAsCompleted(ctx, tx); err != nil {
				return ctxerr.Wrap(ctx, err, "marking job as complete and summarizing counts")
			}
		} else {
			// The batch activity is scheduled, but not started
			if _, err := tx.ExecContext(ctx, stmtSetCanceled, executionID); err != nil {
				return ctxerr.Wrap(ctx, err, "setting canceled host count")
			}
		}

		return nil
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "cancel batch script db transaction")
	}

	return nil
}

func (ds *Datastore) GetBatchActivity(ctx context.Context, executionID string) (*fleet.BatchActivity, error) {
	const stmt = `
		SELECT
			ba.id,
			ba.script_id,
			s.name as script_name,
			ba.execution_id,
			ba.user_id,
			ba.job_id,
			ba.status,
			ba.activity_type,
			ba.num_targeted,
			ba.num_pending,
			ba.num_ran,
			ba.num_errored,
			ba.num_incompatible,
			ba.num_canceled,
			ba.created_at,
			ba.updated_at,
			ba.started_at,
			ba.finished_at,
			ba.canceled
		FROM
			batch_activities ba
		LEFT JOIN
			scripts s ON s.id = ba.script_id
		WHERE
			execution_id = ?`

	batchActivity := &fleet.BatchActivity{}
	if err := sqlx.GetContext(ctx, ds.reader(ctx), batchActivity, stmt, executionID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("batch execution").WithName(executionID))
		}
		return nil, ctxerr.Wrap(ctx, err, "selecting batch activity")
	}

	return batchActivity, nil
}

func (ds *Datastore) GetBatchActivityHostResults(ctx context.Context, executionID string) ([]*fleet.BatchActivityHostResult, error) {
	const stmt = `
		SELECT
			id,
			batch_execution_id,
			host_id,
			host_execution_id,
			error
		FROM
			batch_activity_host_results
		WHERE
			batch_execution_id = ?`

	results := []*fleet.BatchActivityHostResult{}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, stmt, executionID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting batch activity host results")
	}

	return results, nil
}

func (ds *Datastore) RunScheduledBatchActivity(ctx context.Context, executionID string) error {
	batchActivity, err := ds.GetBatchActivity(ctx, executionID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting batch activity")
	}

	if batchActivity.Status != fleet.ScheduledBatchExecutionScheduled {
		return ctxerr.New(ctx, "batch job has already been started")
	}

	if batchActivity.Canceled {
		return ctxerr.New(ctx, "batch job was canceled")
	}

	if batchActivity.ScriptID == nil {
		return ctxerr.New(ctx, "no script ID present in batch activity")
	}

	script, err := ds.Script(ctx, *batchActivity.ScriptID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "could not get script")
	}

	results, err := ds.GetBatchActivityHostResults(ctx, executionID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting batch activity host results")
	}

	hostIDs := []uint{}
	for _, result := range results {
		hostIDs = append(hostIDs, result.HostID)
	}

	if err := ds.batchExecuteScript(ctx, batchActivity.UserID, script.ID, hostIDs, batchActivity.BatchExecutionID); err != nil {
		return ctxerr.Wrap(ctx, err, "scheduled batch script execution")
	}

	return nil
}

func (ds *Datastore) ListBatchScriptExecutions(ctx context.Context, filter fleet.BatchExecutionStatusFilter) ([]fleet.BatchActivity, error) {
	stmtExecutions := `
SELECT *
FROM (
  -- If batch is finished, get the cached host result counts
  SELECT
    COALESCE(ba.num_targeted, 0)          AS num_targeted,
    COALESCE(ba.num_incompatible, 0)      AS num_incompatible,
    COALESCE(ba.num_ran, 0)               AS num_ran,
    COALESCE(ba.num_errored, 0)           AS num_errored,
    COALESCE(ba.num_canceled, 0)          AS num_canceled,
    COALESCE(ba.num_pending, 0)           AS num_pending,
    ba.execution_id,
    ba.script_id,
    ba.status,
    ba.canceled,
    ba.finished_at,
	ba.started_at,
    s.name                                 AS script_name,
    s.global_or_team_id                    AS team_id,
    ba.created_at                          AS created_at,
    j.not_before                           AS not_before,
    ba.id                                  AS id
  FROM batch_activities ba
  JOIN scripts s ON ba.script_id = s.id
  LEFT JOIN jobs j ON j.id = ba.job_id
  WHERE ( %s ) AND ba.status = 'finished'

  UNION ALL

  -- If batch is not finished, calculate the host result counts live.
  SELECT
    COUNT(bahr.host_id)                     AS num_targeted,
    COUNT(bahr.error)                       AS num_incompatible,
    COUNT(IF(hsr.exit_code = 0 AND hsr.canceled = 0, 1, NULL))   AS num_ran,
    COUNT(IF(hsr.exit_code <> 0 AND hsr.canceled = 0, 1, NULL))   AS num_errored,
    COUNT(CASE
      WHEN hsr.canceled = 1 THEN 1
      WHEN hsr.host_id IS NULL AND bahr.error IS NULL AND ba.canceled = 1 THEN 1
      WHEN hsr.host_id IS NULL AND bahr.error IS NULL AND bahr.host_execution_id IS NOT NULL AND ua.id IS NULL THEN 1
    END) AS num_cancelled,
    (
      COUNT(bahr.host_id)
      - COUNT(bahr.error)
      - COUNT(IF(hsr.exit_code = 0 AND hsr.canceled = 0, 1, NULL))
      - COUNT(IF(hsr.exit_code <> 0 AND hsr.canceled = 0, 1, NULL))
      - COUNT(CASE
          WHEN hsr.canceled = 1 THEN 1
          WHEN hsr.host_id IS NULL AND bahr.error IS NULL AND ba.canceled = 1 THEN 1
          WHEN hsr.host_id IS NULL AND bahr.error IS NULL AND bahr.host_execution_id IS NOT NULL AND ua.id IS NULL THEN 1
        END)
    ) AS num_pending,
    ba.execution_id,
    ba.script_id,
    ba.status,
    ba.canceled,
    ba.finished_at,
	ba.started_at,
    s.name                                  AS script_name,
    s.global_or_team_id                     AS team_id,
    ba.created_at                           AS created_at,
    j.not_before                            AS not_before,
    ba.id                                   AS id
  FROM batch_activities ba
  LEFT JOIN batch_activity_host_results bahr
         ON ba.execution_id = bahr.batch_execution_id
  LEFT JOIN host_script_results hsr
         ON bahr.host_execution_id = hsr.execution_id
  -- If a script run was canceled while queued, such as by a script edit, it has no
  -- host_script_results row and no upcoming_activities row. The missing upcoming_activities
  -- row only matters if the host_script_results row doesn't exist.
  LEFT JOIN upcoming_activities ua
         ON ua.execution_id = bahr.host_execution_id
  JOIN scripts s
         ON ba.script_id = s.id
  LEFT JOIN jobs j
         ON j.id = ba.job_id
  WHERE ( %s ) AND ba.status <> 'finished'
  GROUP BY ba.id
) AS u
ORDER BY
  %s
LIMIT %d OFFSET %d
	`
	limit := 10
	offset := 0
	args := []any{}
	orderBy := []string{"u.created_at DESC", "u.id DESC"}
	whereClauses := make([]string, 0, 2)
	// If an execution ID is provided, use it to filter the results.
	if filter.ExecutionID != nil && *filter.ExecutionID != "" {
		whereClauses = append(whereClauses, "ba.execution_id = ?")
		args = append(args, *filter.ExecutionID)
	} else {
		// Otherwise filter by status and/or team ID.
		if filter.Status != nil && *filter.Status != "" {
			whereClauses = append(whereClauses, "ba.status = ?")
			args = append(args, *filter.Status)
			switch *filter.Status {
			case string(fleet.ScheduledBatchExecutionScheduled):
				orderBy = append([]string{"u.not_before ASC"}, orderBy...)
			case string(fleet.ScheduledBatchExecutionStarted):
				orderBy = append([]string{"u.started_at DESC"}, orderBy...)
			case string(fleet.ScheduledBatchExecutionFinished):
				orderBy = append([]string{"u.finished_at DESC"}, orderBy...)
			default:
				// no additional ordering
			}
		}
		if filter.TeamID != nil {
			whereClauses = append(whereClauses, "s.global_or_team_id = ?")
			args = append(args, *filter.TeamID)
		}
	}

	// Double up the args to use them in both WHERE clauses.
	args = append(args, args...)

	// Use pagination parameters if provided.
	if filter.Limit != nil {
		limit = int(*filter.Limit) //nolint:gosec // dismiss G115
	}
	if filter.Offset != nil {
		offset = int(*filter.Offset) //nolint:gosec // dismiss G115
	}
	where := strings.Join(whereClauses, " AND ")
	stmtExecutions = fmt.Sprintf(stmtExecutions, where, where, strings.Join(orderBy, ", "), limit, offset)
	var summary []fleet.BatchActivity
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &summary, stmtExecutions, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting execution information for bulk execution summary")
	}

	if filter.ExecutionID != nil && len(summary) == 0 {
		nfErr := notFound("batch execution")
		if filter.ExecutionID != nil {
			nfErr = nfErr.WithName(*filter.ExecutionID)
		}
		return nil, nfErr
	}

	return summary, nil
}

func (ds *Datastore) CountBatchScriptExecutions(ctx context.Context, filter fleet.BatchExecutionStatusFilter) (int64, error) {
	stmtExecutions := `
SELECT
	COUNT(*)
FROM
	batch_activities ba
JOIN
	scripts s
	ON ba.script_id = s.id
WHERE
	%s
	`
	args := []any{}
	whereClauses := make([]string, 0, 2)
	if filter.Status != nil && *filter.Status != "" {
		whereClauses = append(whereClauses, "ba.status = ?")
		args = append(args, *filter.Status)
	}
	if filter.TeamID != nil {
		whereClauses = append(whereClauses, "s.global_or_team_id = ?")
		args = append(args, *filter.TeamID)
	}
	where := strings.Join(whereClauses, " AND ")
	stmtExecutions = fmt.Sprintf(stmtExecutions, where)

	var count int64
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &count, stmtExecutions, args...); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "selecting execution information for bulk execution summary")
	}

	return count, nil
}

func (ds *Datastore) markActivitiesAsCompleted(ctx context.Context, tx sqlx.ExtContext) error {
	const stmt = `
UPDATE batch_activities AS ba
JOIN (
  SELECT
    ba2.id AS batch_id,
    COUNT(bahr.host_id)                                        AS num_targeted,
    COUNT(bahr.error)                                          AS num_incompatible,
    COUNT(IF(hsr.exit_code = 0 AND hsr.canceled = 0, 1, NULL))  AS num_ran,
    COUNT(IF(hsr.exit_code <> 0 AND hsr.canceled = 0, 1, NULL)) AS num_errored,
    COUNT(CASE
      WHEN hsr.canceled = 1 THEN 1
      WHEN hsr.host_id IS NULL AND bahr.error IS NULL AND ba2.canceled = 1 THEN 1
      WHEN hsr.host_id IS NULL AND bahr.error IS NULL AND bahr.host_execution_id IS NOT NULL AND ua.id IS NULL THEN 1
    END) AS num_canceled
  FROM batch_activities AS ba2
  LEFT JOIN batch_activity_host_results AS bahr
	  ON ba2.execution_id = bahr.batch_execution_id
  LEFT JOIN host_script_results AS hsr
	  ON bahr.host_execution_id = hsr.execution_id
  -- If a script run was canceled while queued, such as by a script edit, it has no
  -- host_script_results row and no upcoming_activities row. The missing upcoming_activities
  -- row only matters if the host_script_results row doesn't exist.
  LEFT JOIN upcoming_activities AS ua
	  ON ua.execution_id = bahr.host_execution_id
  WHERE ba2.status = 'started'
  GROUP BY ba2.id
  HAVING (num_incompatible + num_ran + num_errored + num_canceled) >= num_targeted
) AS agg
  ON agg.batch_id = ba.id
SET
  ba.status         = 'finished',
  ba.finished_at    = NOW(),
  ba.num_targeted   = agg.num_targeted,
  ba.num_incompatible = agg.num_incompatible,
  ba.num_ran        = agg.num_ran,
  ba.num_errored    = agg.num_errored,
  ba.num_canceled   = agg.num_canceled,
  ba.num_pending    = 0
WHERE ba.status = 'started';
`
	// TODO -- use `RETURNING` to return the IDs of the updated activities?
	_, err := tx.ExecContext(ctx, stmt)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "marking activities as completed")
	}
	return nil
}

func (ds *Datastore) MarkActivitiesAsCompleted(ctx context.Context) error {
	return ds.markActivitiesAsCompleted(ctx, ds.writer(ctx))
}
