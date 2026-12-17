package mysql

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/fleetdm/fleet/v4/pkg/patch_policy"
	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetmdm "github.com/fleetdm/fleet/v4/server/mdm"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/jmoiron/sqlx"
)

// policyAllowedOrderKeys defines the allowed order keys for ListTeamPolicies.
// SECURITY: This prevents information disclosure via arbitrary column sorting.
var policyAllowedOrderKeys = common_mysql.OrderKeyAllowlist{
	"id":                 "p.id",
	"name":               "p.name",
	"fleet_id":           "p.team_id",
	"created_at":         "p.created_at",
	"updated_at":         "p.updated_at",
	"failing_host_count": "COALESCE(ps.failing_host_count, 0)",
	"passing_host_count": "COALESCE(ps.passing_host_count, 0)",
}

const policyCols = `
	p.id, p.team_id, p.resolution, p.name, p.query, p.description,
	p.author_id, p.platforms, p.created_at, p.updated_at, p.critical,
	p.calendar_events_enabled, p.software_installer_id, p.script_id,
	p.vpp_apps_teams_id, p.conditional_access_enabled, p.type,
	p.patch_software_title_id, p.continuous_automations_enabled, p.patch_when_closed,
	p.notify_before_patching, p.patch_deadline,
	p.resend_apple_profile_uuid, p.resend_windows_profile_uuid, p.hidden,
	p.webhooks_and_tickets_enabled
`

const (
	resetScriptAttemptsStmt = `
		UPDATE host_script_results
		SET attempt_number = 0
		WHERE host_id = ? AND policy_id IN (?) AND (attempt_number > 0 OR attempt_number IS NULL)
	`
	// The (host_id, policy_id) index, so this never locks entries of the (host_id, software_installer_id) index,
	// which deleting an installer rewrites through its SET NULL cascade after locking the rows.
	// Microsoft Store rows keep updated_at so an old success doesn't look recent to the policy cooldown.
	resetInstallAttemptsStmt = `
		UPDATE host_software_installs FORCE INDEX (idx_host_software_installs_host_policy)
		SET attempt_number = 0, updated_at = IF(vpp_app_team_id IS NULL, CURRENT_TIMESTAMP(6), updated_at)
		WHERE host_id = ? AND policy_id IN (?) AND (attempt_number > 0 OR attempt_number IS NULL)
	`
)

var (
	errSoftwareTitleIDOnGlobalPolicy = errors.New("install software title id can be only be set on fleet policies")
	errScriptIDOnGlobalPolicy        = errors.New("run script id can only be set on fleet or \"Unassigned\" policies")
	errProfileUUIDOnGlobalPolicy     = errors.New("resend configuration profile can only be set on fleet-level policies")
)

var policySearchColumns = []string{"p.name"}

// policyMembershipDeleteBatchSize is the number of host IDs to delete per batch
// when cleaning up policy_membership rows, and the number of rows per batch when
// clearing a deleted policy's other per-host rows. Exposed as a var (not a const) so that
// integration tests can use a smaller value to exercise multi-batch code paths.
// Do not mutate concurrently (no synchronization); tests that override this must
// not use t.Parallel().
var policyMembershipDeleteBatchSize = 500

// policyLabelScope is one label a policy is scoped to, used to detect label scope changes in ApplyPolicySpecs.
type policyLabelScope struct {
	LabelName  string
	Exclude    bool
	RequireAll bool
}

func policySpecLabelScopes(spec *fleet.PolicySpec) map[policyLabelScope]struct{} {
	scopes := make(map[policyLabelScope]struct{})
	add := func(names []string, exclude, requireAll bool) {
		for _, name := range names {
			scopes[policyLabelScope{LabelName: name, Exclude: exclude, RequireAll: requireAll}] = struct{}{}
		}
	}
	add(spec.LabelsIncludeAny, false, false)
	add(spec.LabelsIncludeAll, false, true)
	add(spec.LabelsExcludeAny, true, false)
	add(spec.LabelsExcludeAll, true, true)
	return scopes
}

func (ds *Datastore) NewGlobalPolicy(ctx context.Context, authorID *uint, args fleet.PolicyPayload) (*fleet.Policy, error) {
	var newPolicy *fleet.Policy

	if err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		p, err := newGlobalPolicy(ctx, tx, authorID, args)
		if err != nil {
			return err
		}
		newPolicy = p
		return nil
	}); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating new global policy")
	}

	return newPolicy, nil
}

func newGlobalPolicy(ctx context.Context, db sqlx.ExtContext, authorID *uint, args fleet.PolicyPayload) (*fleet.Policy, error) {
	if args.SoftwareInstallerID != nil {
		return nil, ctxerr.Wrap(ctx, errSoftwareTitleIDOnGlobalPolicy, "create policy")
	}
	if args.ScriptID != nil {
		return nil, ctxerr.Wrap(ctx, errScriptIDOnGlobalPolicy, "create policy")
	}
	if args.ProfileUUID != nil {
		return nil, ctxerr.Wrap(ctx, errProfileUUIDOnGlobalPolicy, "create policy")
	}
	// We must normalize the name for full Unicode support (Unicode equivalence).
	nameUnicode := norm.NFC.String(args.Name)
	res, err := db.ExecContext(ctx,
		fmt.Sprintf(
			`INSERT INTO policies (name, query, description, resolution, author_id, platforms, critical, hidden, webhooks_and_tickets_enabled, checksum)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, %s)`,
			policiesChecksumComputedColumn(),
		),
		nameUnicode, args.Query, args.Description, args.Resolution, authorID, args.Platform, args.Critical, args.Hidden,
		args.WebhooksAndTicketsEnabled,
	)
	switch {
	case err == nil:
		// OK
	case IsDuplicate(err):
		return nil, ctxerr.Wrap(ctx, alreadyExists("Policy", nameUnicode))
	default:
		return nil, ctxerr.Wrap(ctx, err, "inserting new policy")
	}
	lastIdInt64, err := res.LastInsertId()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting last id after inserting policy")
	}
	policyID := uint(lastIdInt64) //nolint:gosec // dismiss G115

	dummyPolicy := &fleet.Policy{
		PolicyData: fleet.PolicyData{
			ID:               policyID,
			LabelsIncludeAny: fleet.LabelNamesToIdents(args.LabelsIncludeAny),
			LabelsIncludeAll: fleet.LabelNamesToIdents(args.LabelsIncludeAll),
			LabelsExcludeAny: fleet.LabelNamesToIdents(args.LabelsExcludeAny),
			LabelsExcludeAll: fleet.LabelNamesToIdents(args.LabelsExcludeAll),
		},
	}

	if err := updatePolicyLabelsTx(ctx, db, dummyPolicy); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "setting policy labels")
	}

	return policyDB(ctx, db, policyID, nil)
}

func updatePolicyLabelsTx(ctx context.Context, tx sqlx.ExtContext, policy *fleet.Policy) error {
	const deleteLabelsStmt = `DELETE FROM policy_labels WHERE policy_id = ?`

	if err := policy.VerifyLabelScopes(); err != nil {
		return ctxerr.Wrap(ctx, err, "validating policy label scopes")
	}

	if _, err := tx.ExecContext(ctx, deleteLabelsStmt, policy.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "deleting old policy labels")
	}

	// Each scope maps to a (exclude, require_all) pair in policy_labels:
	// include_any -> exclude=0, require_all=0
	// include_all -> exclude=0, require_all=1
	// exclude_any -> exclude=1, require_all=0
	// exclude_all -> exclude=1, require_all=1
	insertScope := func(labels []fleet.LabelIdent, exclude, requireAll bool) error {
		names := make([]string, 0, len(labels))
		for _, label := range labels {
			names = append(names, label.LabelName)
		}
		ids, err := resolveLabelNamesTx(ctx, tx, names, policy.TeamID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "resolving policy labels")
		}

		values := make([]string, 0, len(ids))
		args := make([]any, 0, len(ids)*4)
		inserted := make(map[uint]struct{}, len(ids))
		for _, name := range names {
			id := ids[name]
			if _, ok := inserted[id]; ok {
				continue
			}
			inserted[id] = struct{}{}
			values = append(values, "(?, ?, ?, ?)")
			args = append(args, policy.ID, id, exclude, requireAll)
		}
		stmt := `INSERT INTO policy_labels (policy_id, label_id, exclude, require_all) VALUES ` + strings.Join(values, ", ")
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "creating policy labels")
		}
		return nil
	}

	// Only insert the scopes that actually have labels. PolicyPayload.Verify in the service layer
	// enforces at most one include scope (any/all) and one exclude scope (any/all), so in practice
	// at most two of these inserts run.
	if len(policy.LabelsIncludeAny) > 0 {
		if err := insertScope(policy.LabelsIncludeAny, false, false); err != nil {
			return err
		}
	}
	if len(policy.LabelsIncludeAll) > 0 {
		if err := insertScope(policy.LabelsIncludeAll, false, true); err != nil {
			return err
		}
	}
	if len(policy.LabelsExcludeAny) > 0 {
		if err := insertScope(policy.LabelsExcludeAny, true, false); err != nil {
			return err
		}
	}
	if len(policy.LabelsExcludeAll) > 0 {
		if err := insertScope(policy.LabelsExcludeAll, true, true); err != nil {
			return err
		}
	}

	return nil
}

func loadLabelsForPolicies(ctx context.Context, db sqlx.QueryerContext, policies []*fleet.Policy) error {
	const sql = `
		SELECT
			pl.policy_id,
			l.name AS label_name,
			l.id AS label_id,
			pl.exclude,
			pl.require_all
		FROM policy_labels pl
		INNER JOIN labels l ON l.id = pl.label_id
		WHERE pl.policy_id IN (?)
	`

	if len(policies) == 0 {
		return nil
	}

	policyIDs := make([]uint, 0, len(policies))
	policyMap := make(map[uint]*fleet.Policy, len(policies))

	for _, policy := range policies {
		policy.LabelsIncludeAny = nil
		policy.LabelsIncludeAll = nil
		policy.LabelsExcludeAny = nil
		policy.LabelsExcludeAll = nil
		policyIDs = append(policyIDs, policy.ID)
		policyMap[policy.ID] = policy
	}

	stmt, args, err := sqlx.In(sql, policyIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building query to load policy labels")
	}

	rows := []struct {
		PolicyID   uint   `db:"policy_id"`
		LabelName  string `db:"label_name"`
		LabelID    uint   `db:"label_id"`
		Exclude    bool   `db:"exclude"`
		RequireAll bool   `db:"require_all"`
	}{}

	if err := sqlx.SelectContext(ctx, db, &rows, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "selecting policy labels")
	}

	for _, row := range rows {
		ident := fleet.LabelIdent{LabelName: row.LabelName, LabelID: row.LabelID}
		policy := policyMap[row.PolicyID]
		if policy == nil {
			continue
		}
		switch {
		case row.Exclude && row.RequireAll:
			policy.LabelsExcludeAll = append(policy.LabelsExcludeAll, ident)
		case row.Exclude:
			policy.LabelsExcludeAny = append(policy.LabelsExcludeAny, ident)
		case row.RequireAll:
			policy.LabelsIncludeAll = append(policy.LabelsIncludeAll, ident)
		default:
			policy.LabelsIncludeAny = append(policy.LabelsIncludeAny, ident)
		}
	}

	return nil
}

func policiesChecksumComputedColumn() string {
	// concatenate with separator \x00
	return ` UNHEX(
		MD5(
			CONCAT_WS(CHAR(0),
				COALESCE(team_id, ''),
				name
			)
		)
	) `
}

func (ds *Datastore) Policy(ctx context.Context, id uint) (*fleet.Policy, error) {
	return policyDB(ctx, ds.reader(ctx), id, nil)
}

func policyDB(ctx context.Context, q sqlx.QueryerContext, id uint, teamID *uint) (*fleet.Policy, error) {
	teamWhere := "TRUE"
	args := []any{id}
	if teamID != nil {
		teamWhere = "team_id = ?"
		args = append(args, *teamID)
	}

	var policy fleet.Policy
	err := sqlx.GetContext(ctx, q, &policy,
		fmt.Sprintf(`
		SELECT %s,
		    COALESCE(u.name, '<deleted>') AS author_name,
			COALESCE(u.email, '') AS author_email,
			ps.updated_at as host_count_updated_at,
			COALESCE(ps.passing_host_count, 0) as passing_host_count,
			COALESCE(ps.failing_host_count, 0) as failing_host_count
		FROM policies p
		LEFT JOIN users u ON p.author_id = u.id
		LEFT JOIN policy_stats ps ON p.id = ps.policy_id
		AND ((p.team_id IS NULL AND ps.inherited_team_id IS NULL) OR (p.team_id IS NOT NULL))
		WHERE p.id=? AND p.pending_deletion = 0 AND %s`, policyCols, teamWhere),
		args...)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("Policy").WithID(id))
		}
		return nil, ctxerr.Wrap(ctx, err, "getting policy")
	}

	if err := loadLabelsForPolicies(ctx, q, []*fleet.Policy{&policy}); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "loading policy labels")
	}

	return &policy, nil
}

func (ds *Datastore) PolicyLite(ctx context.Context, id uint) (*fleet.PolicyLite, error) {
	var policy fleet.PolicyLite
	err := sqlx.GetContext(
		ctx, ds.reader(ctx), &policy,
		`SELECT id, name, description, resolution FROM policies WHERE id=? AND pending_deletion = 0`, id,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("Policy").WithID(id))
		}
		return nil, ctxerr.Wrap(ctx, err, "getting policy")
	}
	return &policy, nil
}

// ResetPolicy clears a policy's pass/fail results: it resets automation retry attempts and
// policy_stats, and requests the removal of all of the policy's policy_membership rows. This is
// the same cleanup performed when a policy's query is modified.
func (ds *Datastore) ResetPolicy(ctx context.Context, policyID uint) error {
	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if err := resetPolicyAutomationAttempts(ctx, tx, policyID); err != nil {
			return ctxerr.Wrap(ctx, err, "reset policy automation attempts")
		}
		return requestPolicyMembershipCleanup(ctx, tx, policyID, true, true)
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "resetting policy")
	}
	return nil
}

// requestPolicyMembershipCleanup marks the policy for the policy_membership_cleanup schedule, which removes all of its
// results (removeAll) or only those of hosts it no longer targets. It must run in the transaction that changes the
// policy, so the request can't be lost.
//
// The cleanup runs after the request returns, because at scale it takes about a minute per policy. Until then, removing
// policy_stats makes the policy's counts read as not yet run.
func requestPolicyMembershipCleanup(ctx context.Context, tx sqlx.ExecerContext, policyID uint, removeAll, removeStats bool) error {
	// Always bumping updated_at lets the hourly policy_membership reconcile see a label-only
	// change, which doesn't otherwise update the policies row. Only a partial request bumps the partial generation, so
	// one made during a full cleanup doesn't restart it.
	stmt := `UPDATE policies SET needs_partial_membership_cleanup = 1, membership_cleanup_generation = membership_cleanup_generation + 1,
		partial_membership_cleanup_generation = partial_membership_cleanup_generation + 1, updated_at = CURRENT_TIMESTAMP WHERE id = ?`
	if removeAll {
		stmt = `UPDATE policies SET needs_full_membership_cleanup = 1, membership_cleanup_generation = membership_cleanup_generation + 1,
			updated_at = CURRENT_TIMESTAMP WHERE id = ?`
	}
	if _, err := tx.ExecContext(ctx, stmt, policyID); err != nil {
		return ctxerr.Wrap(ctx, err, "request policy membership cleanup")
	}
	if removeStats {
		if _, err := tx.ExecContext(ctx, `DELETE FROM policy_stats WHERE policy_id = ?`, policyID); err != nil {
			return ctxerr.Wrap(ctx, err, "delete policy stats")
		}
	}
	return nil
}

// SavePolicy updates some fields of the given policy on the datastore.
//
// Currently, SavePolicy does not allow updating the team of an existing policy.
func (ds *Datastore) SavePolicy(ctx context.Context, p *fleet.Policy, shouldRemoveAllPolicyMemberships bool, removePolicyStats bool) error {
	if p == nil {
		return ctxerr.New(ctx, "save policy: policy is nil")
	}

	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if err := savePolicy(ctx, tx, p); err != nil {
			return err
		}
		return requestPolicyMembershipCleanup(ctx, tx, p.ID, shouldRemoveAllPolicyMemberships, removePolicyStats)
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "updating policy")
	}
	return nil
}

func savePolicy(ctx context.Context, db sqlx.ExtContext, p *fleet.Policy) error {
	if p.TeamID == nil && p.SoftwareInstallerID != nil {
		return ctxerr.Wrap(ctx, errSoftwareTitleIDOnGlobalPolicy, "save policy")
	}
	if p.TeamID == nil && p.ScriptID != nil {
		return ctxerr.Wrap(ctx, errScriptIDOnGlobalPolicy, "save policy")
	}
	if p.TeamID == nil && (p.ResendAppleProfileUUID != nil || p.ResendWindowsProfileUUID != nil) {
		return ctxerr.Wrap(ctx, errProfileUUIDOnGlobalPolicy, "save policy")
	}

	if p.TeamID != nil {
		if p.ResendAppleProfileUUID != nil && p.ResendWindowsProfileUUID != nil {
			return ctxerr.Wrap(ctx, &fleet.BadRequestError{Message: "Can only set one of resend_apple_profile_uuid or resend_windows_profile_uuid"}, "save policy")
		}
		profileUUID := p.ResendAppleProfileUUID
		if profileUUID == nil {
			profileUUID = p.ResendWindowsProfileUUID
		}
		if err := assertTeamMatches(ctx, db, *p.TeamID, p.SoftwareInstallerID, p.ScriptID, p.VPPAppsTeamsID, profileUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "save policy")
		}
	}

	// We must normalize the name for full Unicode support (Unicode equivalence).
	p.Name = norm.NFC.String(p.Name)
	updateStmt := `
		UPDATE policies
			SET name = ?, query = ?, description = ?, resolution = ?,
			platforms = ?, critical = ?, calendar_events_enabled = ?,
			software_installer_id = ?, script_id = ?, vpp_apps_teams_id = ?,
			conditional_access_enabled = ?, continuous_automations_enabled = ?, patch_when_closed = ?,
			notify_before_patching = ?, patch_deadline = ?,
			resend_apple_profile_uuid = ?, resend_windows_profile_uuid = ?, hidden = ?, webhooks_and_tickets_enabled = ?,
			checksum = ` + policiesChecksumComputedColumn() + `
			WHERE id = ? AND pending_deletion = 0
	`
	result, err := db.ExecContext(
		ctx, updateStmt, p.Name, p.Query, p.Description, p.Resolution, p.Platform,
		p.Critical, p.CalendarEventsEnabled, p.SoftwareInstallerID, p.ScriptID,
		p.VPPAppsTeamsID, p.ConditionalAccessEnabled, p.ContinuousAutomationsEnabled,
		p.PatchWhenClosed, p.NotifyBeforePatching, p.PatchDeadline,
		p.ResendAppleProfileUUID, p.ResendWindowsProfileUUID, p.Hidden, p.WebhooksAndTicketsEnabled,
		p.ID,
	)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "updating policy")
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return ctxerr.Wrap(ctx, err, "rows affected updating policy")
	}
	if rows == 0 {
		return ctxerr.Wrap(ctx, notFound("Policy").WithID(p.ID))
	}

	if err := updatePolicyLabelsTx(ctx, db, p); err != nil {
		return ctxerr.Wrap(ctx, err, "updating policy labels")
	}

	// Reset attempt numbers for script/software policy automations
	if err := resetPolicyAutomationAttempts(ctx, db, p.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "resetting policy automation attempts")
	}
	return nil
}

// ResetPolicyAutomationRetryAttemptsForHost marks all prior script and software
// install attempts on this host (across the given policies) as "old sequence" by
// setting attempt_number=0. The retry gate counts attempt_number > 0 OR NULL, so
// after this reset the next attempt restarts the sequence at 1.
func (ds *Datastore) ResetPolicyAutomationRetryAttemptsForHost(ctx context.Context, hostID uint, policyIDs []uint) error {
	if len(policyIDs) == 0 {
		return nil
	}
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return resetHostPolicyAutomationAttempts(ctx, tx, hostID, policyIDs)
	})
}

func resetHostPolicyAutomationAttempts(ctx context.Context, tx sqlx.ExtContext, hostID uint, policyIDs []uint) error {
	q, args, err := sqlx.In(resetScriptAttemptsStmt, hostID, policyIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building reset host script attempts query")
	}
	if _, err := tx.ExecContext(ctx, q, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "reset host script attempts")
	}
	q, args, err = sqlx.In(resetInstallAttemptsStmt, hostID, policyIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building reset host install attempts query")
	}
	if _, err := tx.ExecContext(ctx, q, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "reset host install attempts")
	}
	return nil
}

func (ds *Datastore) ResetPolicyForHost(ctx context.Context, hostID, policyID uint) error {
	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM policy_membership WHERE host_id = ? AND policy_id = ?`, hostID, policyID,
		); err != nil {
			return ctxerr.Wrap(ctx, err, "clear host policy membership")
		}
		return resetHostPolicyAutomationAttempts(ctx, tx, hostID, []uint{policyID})
	}); err != nil {
		return err
	}
	// Outside the transaction so the aggregate reads don't extend the membership row locks.
	// The reset is already committed, so a failed refresh only leaves the counts stale
	// until the next cron run; don't report the reset itself as failed.
	if err := ds.refreshPolicyCounts(ctx, policyID); err != nil {
		ds.logger.ErrorContext(ctx, "refresh policy counts after host reset", "policy_id", policyID, "host_id", hostID, "err", err)
	}
	return nil
}

// resetPolicyAutomationAttempts resets all attempt numbers for script and software install executions
// associated with the given policy.
func resetPolicyAutomationAttempts(ctx context.Context, db sqlx.ExecerContext, policyID uint) error {
	_, err := db.ExecContext(ctx, `
		UPDATE host_script_results
		SET attempt_number = 0
		WHERE policy_id = ? AND (attempt_number > 0 OR attempt_number IS NULL)
	`, policyID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "reset script execution attempts for policy")
	}

	_, err = db.ExecContext(ctx, `
		UPDATE host_software_installs
		SET attempt_number = 0
		WHERE policy_id = ? AND (attempt_number > 0 OR attempt_number IS NULL)
	`, policyID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "reset software install attempts for policy")
	}

	return nil
}

func assertTeamMatches(ctx context.Context, db sqlx.QueryerContext, teamID uint,
	softwareInstallerID *uint, scriptID *uint, vppAppsTeamsID *uint,
	profileUUID *string,
) error {
	if softwareInstallerID != nil {
		var softwareInstallerTeamID uint
		// Use FOR UPDATE to acquire an exclusive lock on the software_installer row early in the transaction.
		// This prevents deadlocks by ensuring consistent lock ordering - all transactions that need
		// to validate and update policies with the same software installer will wait in line
		// rather than creating circular dependencies.
		err := sqlx.GetContext(ctx, db, &softwareInstallerTeamID, "SELECT global_or_team_id FROM software_installers WHERE id = ? FOR UPDATE", softwareInstallerID)

		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrap(ctx, &fleet.BadRequestError{
					Message: fmt.Sprintf("Software installer with ID %d does not exist", *softwareInstallerID),
				})
			}
			return ctxerr.Wrap(ctx, err, "querying software installer")
		} else if softwareInstallerTeamID != teamID {
			return ctxerr.Wrap(ctx, &fleet.BadRequestError{
				Message: fmt.Sprintf("Software installer with ID %d does not belong to fleet ID %d", *softwareInstallerID, teamID),
			})
		}
	}

	if vppAppsTeamsID != nil {
		var vppAppTeamID uint
		// Similarly, lock VPP apps to prevent deadlocks
		err := sqlx.GetContext(ctx, db, &vppAppTeamID, "SELECT global_or_team_id FROM vpp_apps_teams WHERE id = ? FOR UPDATE", vppAppsTeamsID)

		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrap(ctx, &fleet.BadRequestError{
					Message: fmt.Sprintf("VPP app with ID %d does not exist", *vppAppsTeamsID),
				})
			}
			return ctxerr.Wrap(ctx, err, "querying VPP app")
		} else if vppAppTeamID != teamID {
			return ctxerr.Wrap(ctx, &fleet.BadRequestError{
				Message: fmt.Sprintf("VPP app with ID %d does not belong to fleet ID %d", *vppAppsTeamsID, teamID),
			})
		}
	}

	if scriptID != nil {
		var scriptTeamID uint
		// No FOR UPDATE: activating a queued policy script locks the policy row before the script row, so
		// locking the script here, before the caller writes the policy, deadlocks with it.
		err := sqlx.GetContext(ctx, db, &scriptTeamID, "SELECT global_or_team_id FROM scripts WHERE id = ?", scriptID)

		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrap(ctx, &fleet.BadRequestError{
					Message: fmt.Sprintf("Script with ID %d does not exist", *scriptID),
				})
			}
			return ctxerr.Wrap(ctx, err, "querying script")
		} else if scriptTeamID != teamID {
			return ctxerr.Wrap(ctx, &fleet.BadRequestError{
				Message: fmt.Sprintf("Script with ID %d does not belong to fleet ID %d", *scriptID, teamID),
			})
		}
	}

	if profileUUID != nil && *profileUUID != "" {
		if err := assertProfileTeamMatches(ctx, db, teamID, *profileUUID); err != nil {
			return err
		}
	}

	return nil
}

// assertProfileTeamMatches verifies that the configuration profile exists, belongs to the given
// team (0 for "No team"), and is not one Fleet manages itself.
func assertProfileTeamMatches(ctx context.Context, db sqlx.QueryerContext, teamID uint, profileUUID string) error {
	prof, err := fleet.ResolvePolicyResendProfile(&profileUUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "resolving resend configuration profile")
	}

	var profile struct {
		TeamID uint   `db:"team_id"`
		Name   string `db:"name"`
	}
	// Lock the configuration profile row as well, to maintain the consistent lock
	// ordering described above.
	stmt := fmt.Sprintf("SELECT team_id, name FROM %s WHERE profile_uuid = ? FOR UPDATE", prof.Table)
	if err := sqlx.GetContext(ctx, db, &profile, stmt, profileUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ctxerr.Wrap(ctx, &fleet.BadRequestError{
				Message: fmt.Sprintf("Configuration profile with UUID %s does not exist", profileUUID),
			})
		}
		return ctxerr.Wrap(ctx, err, "querying configuration profile for policy team matching")
	}
	if profile.TeamID != teamID {
		return ctxerr.Wrap(ctx, &fleet.BadRequestError{
			Message: fmt.Sprintf("Configuration profile with UUID %s does not belong to fleet ID %d", profileUUID, teamID),
		})
	}
	// Fleet owns the contents and the lifecycle of its own profiles (disk encryption, Windows OS
	// updates, the fleetd config and CA profiles): they are rewritten and removed as the settings
	// that produce them change, so a policy must not pin one for resend.
	if _, reserved := fleetmdm.FleetReservedProfileNames()[profile.Name]; reserved {
		return ctxerr.Wrap(ctx, &fleet.BadRequestError{
			Message: fmt.Sprintf("Configuration profile %q is managed by Fleet and can't be resent by a policy", profile.Name),
		})
	}

	return nil
}

// FlippingPoliciesForHost fetches previous policy membership results and returns:
//   - a list of "new" failing policies; "new" here means those that fail on their first
//     run, and those that were passing on the previous run and are failing on the incoming execution.
//   - a list of "new" passing policies; "new" here means those that failed on a previous
//     run and are passing now.
//
// "Failure" here means the policy query executed successfully but didn't return any rows,
// so policies that did not execute (incomingResults with nil bool) are ignored.
//
// NOTES(lucas):
//   - If a policy has been deleted (also deleted on `policy_membership` via cascade)
//     and osquery agents bring in new failing results from them then those will be returned here
//     (in newFailing or newPassing).
//   - Similar in case a host was deleted.
//
// Trying to filter those out here would make this operation more expensive (fetch policies from the
// `policies` table and querying the `hosts` table).
func (ds *Datastore) FlippingPoliciesForHost(
	ctx context.Context,
	hostID uint,
	incomingResults map[uint]*bool,
) (newFailing []uint, newPassing []uint, err error) {
	orderedIDs := make([]uint, 0, len(incomingResults))
	filteredIncomingResults := filterNotExecuted(incomingResults)
	for policyID := range filteredIncomingResults {
		orderedIDs = append(orderedIDs, policyID)
	}
	if len(orderedIDs) == 0 {
		return nil, nil, nil
	}
	// Sort the results to have generated SQL queries ordered to minimize deadlocks (see #1146).
	sort.Slice(orderedIDs, func(i, j int) bool {
		return orderedIDs[i] < orderedIDs[j]
	})
	// By using `passes IS NOT NULL` we filter out those policies that never executed properly.
	selectQuery := `SELECT policy_id, passes FROM policy_membership
		WHERE host_id = ? AND policy_id IN (?) AND passes IS NOT NULL`
	var fetchedPolicyResults []struct {
		ID     uint `db:"policy_id"`
		Passes bool `db:"passes"`
	}
	selectQuery, args, err := sqlx.In(selectQuery, hostID, orderedIDs)
	if err != nil {
		return nil, nil, ctxerr.Wrapf(ctx, err, "build select policy_membership query")
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &fetchedPolicyResults, selectQuery, args...); err != nil {
		return nil, nil, ctxerr.Wrapf(ctx, err, "select policy_membership")
	}
	prevPolicyResults := make(map[uint]bool)
	for _, result := range fetchedPolicyResults {
		prevPolicyResults[result.ID] = result.Passes
	}
	newFailing, newPassing = flipping(prevPolicyResults, filteredIncomingResults)
	return newFailing, newPassing, nil
}

func flipping(prevResults map[uint]bool, incomingResults map[uint]bool) (newFailing, newPassing []uint) {
	for policyID, incomingPasses := range incomingResults {
		prevPasses, ok := prevResults[policyID]
		if !ok { // first run
			if !incomingPasses {
				newFailing = append(newFailing, policyID)
			}
		} else { // it run previously
			if !prevPasses && incomingPasses {
				newPassing = append(newPassing, policyID)
			} else if prevPasses && !incomingPasses {
				newFailing = append(newFailing, policyID)
			}
		}
	}
	return newFailing, newPassing
}

func filterNotExecuted(results map[uint]*bool) map[uint]bool {
	filtered := make(map[uint]bool)
	for id, result := range results {
		if result != nil {
			filtered[id] = *result
		}
	}
	return filtered
}

// RecordPolicyQueryExecutions upserts the incoming policy results into
// policy_membership and returns the host's stale policy IDs: policies with a
// stored policy_membership row but no incoming result. It does NOT delete
// those rows; whether they can be deleted is the caller's decision, since only
// the caller knows whether the incoming results are the host's complete set of
// in-scope policies (e.g. hosts in setup experience are sent a filtered
// subset).
func (ds *Datastore) RecordPolicyQueryExecutions(ctx context.Context, host *fleet.Host, results map[uint]*bool, updated time.Time, deferredSaveHost bool, newlyPassingPolicyIDs []uint) ([]uint, error) {
	// Identify policies that flipped failing -> passing for this host using current incoming results.
	// We compute this before updating policy_membership so we compare against the previous state.
	// When newlyPassingPolicyIDs is non-nil, the caller has already computed flipping policies
	// (e.g. SubmitDistributedQueryResults computes it once for all consumers) so we reuse that result.
	var newPassing []uint
	if newlyPassingPolicyIDs != nil {
		newPassing = newlyPassingPolicyIDs
	} else {
		var err error
		_, newPassing, err = ds.FlippingPoliciesForHost(ctx, host.ID, results)
		if err != nil {
			return nil, err
		}
	}
	if len(newPassing) > 0 {
		slices.Sort(newPassing)
	}

	// To avoid redundant UPSERTs (#44191), fetch the existing policy_membership
	// rows for the host and narrow the UPSERT batch to only the rows whose
	// stored value differs from incoming. The read is a small indexed lookup on
	// host_id; the savings are on the writer side, which is the loadtest
	// bottleneck. policy_membership.updated_at therefore tracks "last state
	// change" rather than "last reported"; hosts.policy_updated_at remains the
	// per-host "last reported" signal and is updated below regardless. The same
	// read yields the stale policy IDs returned to the caller.
	needsWrite, stalePolicyIDs, failingChanged, err := ds.policiesNeedingMembershipWrite(ctx, host.ID, results)
	if err != nil {
		return nil, err
	}

	vals := []interface{}{}
	bindvars := []string{}
	if len(needsWrite) > 0 {
		// Sort to keep generated SQL ordered and minimize deadlocks (see #1146).
		orderedIDs := make([]uint, 0, len(needsWrite))
		for policyID := range needsWrite {
			orderedIDs = append(orderedIDs, policyID)
		}
		sort.Slice(orderedIDs, func(i, j int) bool { return orderedIDs[i] < orderedIDs[j] })

		for _, policyID := range orderedIDs {
			matches := results[policyID]
			bindvars = append(bindvars, "(?,?,?,?)")
			vals = append(vals, updated, policyID, host.ID, matches)
		}
	}

	err = ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		if len(vals) > 0 {
			query := fmt.Sprintf(
				// INSERT IGNORE skips rows whose policy_id no longer exists (policy deleted
				// after query was distributed but before results arrived).
				`INSERT IGNORE INTO policy_membership (updated_at, policy_id, host_id, passes)
			VALUES %s ON DUPLICATE KEY UPDATE updated_at=VALUES(updated_at), passes=VALUES(passes)`,
				strings.Join(bindvars, ","),
			)
			if _, err := tx.ExecContext(ctx, query, vals...); err != nil {
				return ctxerr.Wrapf(ctx, err, "insert policy_membership (%v)", vals)
			}
		}

		// Reset attempt_number to 0 for policies that flipped failing -> passing.
		// Independent of the UPSERT above; if a caller pre-computed this signal,
		// retry resets fire even when no rows ended up needing writes (e.g. a
		// stale flip that already matches stored state).
		if len(newPassing) > 0 {
			query, args, err := sqlx.In(resetScriptAttemptsStmt, host.ID, newPassing)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "building reset script attempts query")
			}
			if _, err := tx.ExecContext(ctx, query, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "reset script attempt numbers")
			}

			query, args, err = sqlx.In(resetInstallAttemptsStmt, host.ID, newPassing)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "building reset install attempts query")
			}
			if _, err := tx.ExecContext(ctx, query, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "reset install attempt numbers")
			}
		}

		// if we are deferring host updates, we return at this point and do the change outside of the tx
		if !deferredSaveHost {
			if _, err := tx.ExecContext(ctx, `UPDATE hosts SET policy_updated_at = ? WHERE id=?`, updated, host.ID); err != nil {
				return ctxerr.Wrap(ctx, err, "updating hosts policy updated at")
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// ds.UpdateHostIssuesFailingPoliciesForSingleHost should be executed even if len(results) == 0
	// because this means the host is configured to run no policies and we would like
	// to cleanup the counts (if any).
	if err := ds.UpdateHostIssuesFailingPoliciesForSingleHost(ctx, host.ID); err != nil {
		return nil, err
	}

	if failingChanged {
		ds.notifyDesktop(ctx, fleet.AgentWSReasonPolicy, host.ID)
	}

	if deferredSaveHost {
		errCh := make(chan error, 1)
		defer close(errCh)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case ds.writeCh <- itemToWrite{
			ctx:   ctx,
			errCh: errCh,
			item: hostXUpdatedAt{
				hostID:    host.ID,
				updatedAt: updated,
				what:      "policy_updated_at",
			},
		}:
			return stalePolicyIDs, <-errCh
		}
	}
	return stalePolicyIDs, nil
}

// policiesNeedingMembershipWrite returns the set of policy IDs whose stored
// passes value in policy_membership differs from the incoming value. Rules:
//   - No existing row + incoming non-nil: write (first-run anything).
//   - No existing row + incoming nil: skip (nothing to record).
//   - Existing row matches incoming (both NULL or same bool): skip (no-op).
//   - Existing row differs from incoming (incl. transitions to/from NULL): write.
//
// failingChanged reports whether the host's failing policies count changes:
// a policy goes from failing to not failing (passing, or NULL for "didn't
// run") or back. Stale rows don't count: the caller may keep them, and
// ClearHostPolicyMembershipForPolicies notifies when it deletes a failing one.
//
// It also returns the host's stale policy IDs: policies with a stored
// policy_membership row but no incoming result. When incoming is the complete
// set of policy results for the host's reporting cycle, those policies are no
// longer in scope for the host (e.g. it changed teams, or the policy's
// platform or label scope changed) and their rows are candidates for deletion.
//
// The read is an indexed lookup on host_id and is cheap relative to the
// writes it lets us avoid; this is the optimization #44191 is about.
func (ds *Datastore) policiesNeedingMembershipWrite(ctx context.Context, hostID uint, incoming map[uint]*bool) (needsWrite map[uint]struct{}, stalePolicyIDs []uint, failingChanged bool, err error) {
	needsWrite = make(map[uint]struct{}, len(incoming))

	type membershipRow struct {
		PolicyID uint         `db:"policy_id"`
		Passes   sql.NullBool `db:"passes"`
	}
	var stored []membershipRow
	selectQuery := `SELECT policy_id, passes FROM policy_membership WHERE host_id = ?`
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &stored, selectQuery, hostID); err != nil {
		return nil, nil, false, ctxerr.Wrap(ctx, err, "select policy_membership for delta")
	}
	storedByID := make(map[uint]sql.NullBool, len(stored))
	for _, r := range stored {
		storedByID[r.PolicyID] = r.Passes
		if _, ok := incoming[r.PolicyID]; !ok {
			stalePolicyIDs = append(stalePolicyIDs, r.PolicyID)
		}
	}

	for policyID, incomingValue := range incoming {
		storedValue, hasRow := storedByID[policyID]
		wasFailing := hasRow && storedValue.Valid && !storedValue.Bool
		if isFailing := incomingValue != nil && !*incomingValue; isFailing != wasFailing {
			failingChanged = true
		}
		switch {
		case !hasRow && incomingValue != nil:
			// First-run anything → write.
			needsWrite[policyID] = struct{}{}
		case !hasRow && incomingValue == nil:
			// No existing row and no value to record → skip.
		case incomingValue == nil && storedValue.Valid:
			// Incoming "didn't execute" over an existing known value → write to clear.
			needsWrite[policyID] = struct{}{}
		case incomingValue == nil && !storedValue.Valid:
			// Both are NULL → no-op.
		case !storedValue.Valid || storedValue.Bool != *incomingValue:
			// Real state flip or transition from NULL to a known value → write.
			needsWrite[policyID] = struct{}{}
		}
	}
	return needsWrite, stalePolicyIDs, failingChanged, nil
}

func (ds *Datastore) ClearSoftwareInstallerAutoInstallPolicyStatusForHosts(ctx context.Context, installerID uint, hostIDs []uint) error {
	return ds.clearAutoInstallPolicyStatusForHosts(ctx, ds.writer(ctx), installerID, hostIDs, softwareTypeInstaller)
}

func (ds *Datastore) ClearVPPAppAutoInstallPolicyStatusForHosts(ctx context.Context, vppAppTeamID uint, hostIDs []uint) error {
	return ds.clearAutoInstallPolicyStatusForHosts(ctx, ds.writer(ctx), vppAppTeamID, hostIDs, softwareTypeVPP)
}

func (ds *Datastore) ClearVPPAppAutoInstallPolicyStatusForHostsTx(ctx context.Context, tx sqlx.ExtContext, vppAppTeamID uint, hostIDs []uint) error {
	return ds.clearAutoInstallPolicyStatusForHosts(ctx, tx, vppAppTeamID, hostIDs, softwareTypeVPP)
}

func (ds *Datastore) clearAutoInstallPolicyStatusForHosts(ctx context.Context, tx sqlx.ExtContext, softwareID uint, hostIDs []uint, swType softwareType) error {
	if len(hostIDs) == 0 {
		return nil
	}

	stmt := `
UPDATE
	policies p
	JOIN policy_membership pm ON pm.policy_id = p.id
SET
	passes = NULL
WHERE
	p.%s_id = ?
	AND pm.host_id IN (?)
		`
	typ := swType
	if swType == softwareTypeVPP {
		typ = "vpp_apps_teams" // naming difference between columns in `policies` and in `vpp_app_team_labels`
	}

	stmt = fmt.Sprintf(stmt, typ)

	stmt, args, err := sqlx.In(stmt, softwareID, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building in statement for clearing auto install policy status")
	}

	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "clearing auto install policy status")
	}

	return nil
}

func (ds *Datastore) ListGlobalPolicies(ctx context.Context, opts fleet.ListOptions, platform string) ([]*fleet.Policy, error) {
	filterClause, filterArgs := platformFilterClause(platform)
	return listPoliciesDB(ctx, ds.reader(ctx), nil, opts, filterClause, filterArgs)
}

func platformFilterClause(platform string) (string, []any) {
	platform = strings.ReplaceAll(platform, " ", "")
	if platform == "" {
		return "", nil
	}
	return " AND (p.platforms = '' OR FIND_IN_SET(?, REPLACE(p.platforms, ' ', '')))", []any{platform}
}

// returns the list of policies associated with the provided teamID, or the
// global policies if teamID is nil. The pass/fail host counts are the totals
// regardless of hosts' team if countsForTeamID is nil, or the totals just for
// hosts that belong to the provided countsForTeamID if it is not nil.
func listPoliciesDB(ctx context.Context, q sqlx.QueryerContext, teamID *uint, opts fleet.ListOptions, filterClause string, filterArgs []any) ([]*fleet.Policy, error) {
	var args []interface{}

	query := `
		SELECT ` + policyCols + `,
			COALESCE(u.name, '<deleted>') AS author_name,
			COALESCE(u.email, '') AS author_email,
			ps.updated_at as host_count_updated_at,
			COALESCE(ps.passing_host_count, 0) AS passing_host_count,
			COALESCE(ps.failing_host_count, 0) AS failing_host_count
		FROM policies p
		LEFT JOIN users u ON p.author_id = u.id
		LEFT JOIN policy_stats ps ON p.id = ps.policy_id AND ps.inherited_team_id IS NULL
	`

	if teamID != nil {
		query += " WHERE team_id = ?"
		args = append(args, *teamID)
	} else {
		query += " WHERE team_id IS NULL"
	}
	query += " AND p.pending_deletion = 0"

	query += filterClause
	if len(filterArgs) > 0 {
		args = append(args, filterArgs...)
	}

	// We must normalize the name for full Unicode support (Unicode equivalence).
	match := norm.NFC.String(opts.MatchQuery)
	query, args = searchLike(query, args, match, policySearchColumns...)
	query, args, err := appendListOptionsWithCursorToSQLSecure(query, args, &opts, policyAllowedOrderKeys)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "apply list options")
	}

	var policies []*fleet.Policy
	err = sqlx.SelectContext(ctx, q, &policies, query, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing policies")
	}

	if err := loadLabelsForPolicies(ctx, q, policies); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "loading policy labels")
	}

	return policies, nil
}

// getInheritedPoliciesForTeam returns the list of global policies with the
// passing and failing host counts for the provided teamID
func getInheritedPoliciesForTeam(ctx context.Context, q sqlx.QueryerContext, teamID uint, opts fleet.ListOptions, platform string) ([]*fleet.Policy, error) {
	var args []interface{}

	query := `
        SELECT
            ` + policyCols + `,
			COALESCE(u.name, '<deleted>') AS author_name,
			COALESCE(u.email, '') AS author_email,
			ps.updated_at as host_count_updated_at,
            COALESCE(ps.passing_host_count, 0) as passing_host_count,
            COALESCE(ps.failing_host_count, 0) as failing_host_count
        FROM policies p
        LEFT JOIN users u ON p.author_id = u.id
        LEFT JOIN policy_stats ps ON p.id = ps.policy_id AND ps.inherited_team_id = ?
        WHERE p.team_id IS NULL AND p.pending_deletion = 0`

	args = append(args, teamID)

	if platformClause, platformArgs := platformFilterClause(platform); platformClause != "" {
		query += platformClause
		args = append(args, platformArgs...)
	}

	// We must normalize the name for full Unicode support (Unicode equivalence).
	match := norm.NFC.String(opts.MatchQuery)
	query, args = searchLike(query, args, match, policySearchColumns...)
	query, args, err := appendListOptionsWithCursorToSQLSecure(query, args, &opts, policyAllowedOrderKeys)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "apply list options")
	}

	var policies []*fleet.Policy
	err = sqlx.SelectContext(ctx, q, &policies, query, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing inherited policies")
	}

	if err := loadLabelsForPolicies(ctx, q, policies); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "loading policy labels")
	}

	return policies, nil
}

// CountPolicies returns the total number of team policies.
// If teamID is nil, it returns the total number of global policies.
func (ds *Datastore) CountPolicies(ctx context.Context, teamID *uint, matchQuery string, automationType fleet.PolicyAutomationType, platform string) (int, error) {
	var (
		query string
		args  []interface{}
		count int
	)

	if teamID == nil {
		query = `SELECT count(*) FROM policies p WHERE team_id IS NULL AND p.pending_deletion = 0`
	} else {
		query = `SELECT count(*) FROM policies p WHERE team_id = ? AND p.pending_deletion = 0`
		args = append(args, *teamID)
	}

	if teamID != nil {
		automationFilter, filterArgs, err := ds.createAutomationClause(ctx, automationType, *teamID)
		if err != nil {
			return 0, ctxerr.Wrap(ctx, err, "build automation filter clause")
		}

		query += automationFilter
		if len(filterArgs) > 0 {
			args = append(args, filterArgs...)
		}
	}

	if platformClause, platformArgs := platformFilterClause(platform); platformClause != "" {
		query += platformClause
		args = append(args, platformArgs...)
	}

	// We must normalize the name for full Unicode support (Unicode equivalence).
	match := norm.NFC.String(matchQuery)
	query, args = searchLike(query, args, match, policySearchColumns...)

	err := sqlx.GetContext(ctx, ds.reader(ctx), &count, query, args...)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "counting policies")
	}

	return count, nil
}

func (ds *Datastore) CountMergedTeamPolicies(ctx context.Context, teamID uint, matchQuery string, automationType fleet.PolicyAutomationType, platform string) (int, error) {
	var args []interface{}

	query := `SELECT count(*) FROM policies p WHERE (p.team_id = ? OR p.team_id IS NULL) AND p.pending_deletion = 0`
	args = append(args, teamID)

	automationFilter, filterArgs, err := ds.createAutomationClause(ctx, automationType, teamID)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "build automation filter clause")
	}

	query += automationFilter
	if len(filterArgs) > 0 {
		args = append(args, filterArgs...)
	}

	if platformClause, platformArgs := platformFilterClause(platform); platformClause != "" {
		query += platformClause
		args = append(args, platformArgs...)
	}

	// We must normalize the name for full Unicode support (Unicode equivalence).
	match := norm.NFC.String(matchQuery)
	query, args = searchLike(query, args, match, policySearchColumns...)

	var count int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, query, args...)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "counting merged team policies")
	}

	return count, nil
}

func (ds *Datastore) PoliciesByID(ctx context.Context, ids []uint) (map[uint]*fleet.Policy, error) {
	sql := `SELECT ` + policyCols + `,
	  COALESCE(u.name, '<deleted>') AS author_name,
	  COALESCE(u.email, '') AS author_email,
	  ps.updated_at as host_count_updated_at,
	  COALESCE(ps.passing_host_count, 0) as passing_host_count,
	  COALESCE(ps.failing_host_count, 0) as failing_host_count
	  FROM policies p
	  LEFT JOIN users u ON p.author_id = u.id
	  LEFT JOIN policy_stats ps ON p.id = ps.policy_id
	  	AND ((p.team_id IS NULL AND ps.inherited_team_id IS NULL) OR (p.team_id IS NOT NULL))
	  WHERE p.id IN (?) AND p.pending_deletion = 0`
	query, args, err := sqlx.In(sql, ids)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query to get policies by ID")
	}

	var policies []*fleet.Policy
	err = sqlx.SelectContext(
		ctx,
		ds.reader(ctx),
		&policies,
		query, args...,
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting policies by ID")
	}

	policiesByID := make(map[uint]*fleet.Policy, len(ids))
	for _, p := range policies {
		policiesByID[p.ID] = p
	}
	for _, id := range ids {
		if policiesByID[id] == nil {
			return nil, ctxerr.Wrap(ctx, notFound("Policy").WithID(id))
		}
	}

	return policiesByID, nil
}

func (ds *Datastore) DeleteGlobalPolicies(ctx context.Context, ids []uint) ([]uint, error) {
	return ds.markPoliciesForDeletion(ctx, ids, nil)
}

// markPoliciesForDeletion deletes the policies as far as every read is concerned, and leaves removing their rows to
// the policy_membership_cleanup schedule (see deletePolicy). The policy row has to outlive the request: deleting it
// cascades through all of its per-host rows in one statement, and batching them takes minutes at scale. Only policies
// of the fleet are marked when teamID is set.
//
// Reads that find policies by ID, name or scope skip marked rows with pending_deletion = 0. The row is also detached
// from everything it referenced, so its unique name and patch title are free, the script, installer, app or profile it
// used can be deleted, and the reads keyed by those or by an automation flag skip it without that filter. The policies'
// queued script runs and installs are canceled once the mark commits.
func (ds *Datastore) markPoliciesForDeletion(ctx context.Context, ids []uint, teamID *uint) ([]uint, error) {
	if len(ids) == 0 {
		return ids, nil
	}
	var marked []struct {
		ID     uint  `db:"id"`
		TeamID *uint `db:"team_id"`
	}
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		stmt, args, err := sqlx.In(`SELECT id, team_id FROM policies WHERE id IN (?) AND pending_deletion = 0`, ids)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build select policies to delete")
		}
		if teamID != nil {
			stmt += ` AND team_id = ?`
			args = append(args, *teamID)
		}
		marked = marked[:0]
		if err := sqlx.SelectContext(ctx, tx, &marked, stmt+` FOR UPDATE`, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "select policies to delete")
		}
		if len(marked) == 0 {
			return nil
		}
		policyIDs := make([]uint, 0, len(marked))
		for _, p := range marked {
			policyIDs = append(policyIDs, p.ID)
		}

		// A live policy's checksum input starts with its fleet ID, or with the separator for a global policy, so this
		// can't collide with one.
		stmt, args, err = sqlx.In(`
			UPDATE policies SET
				pending_deletion = 1,
				checksum = UNHEX(MD5(CONCAT('pending_deletion', CHAR(0), id))),
				patch_software_title_id = NULL,
				software_installer_id = NULL,
				script_id = NULL,
				vpp_apps_teams_id = NULL,
				resend_apple_profile_uuid = NULL,
				resend_windows_profile_uuid = NULL,
				calendar_events_enabled = 0,
				conditional_access_enabled = 0,
				webhooks_and_tickets_enabled = 0,
				continuous_automations_enabled = 0,
				patch_when_closed = 0,
				notify_before_patching = 0,
				patch_deadline = 0
			WHERE id IN (?)`, policyIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build mark policies for deletion")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "mark policies for deletion")
		}
		stmt, args, err = sqlx.In(`DELETE FROM policy_labels WHERE policy_id IN (?)`, policyIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build delete policy_labels of deleted policies")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "delete policy_labels of deleted policies")
		}
		return nil
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "mark policies for deletion")
	}
	// The policies are already deleted, so a failure here doesn't fail the request: the cleanup cancels them again.
	for _, p := range marked {
		if err := ds.cancelPendingAutomationsForPolicy(ctx, p.ID, p.TeamID); err != nil {
			ds.logger.ErrorContext(ctx, "cancel pending automations of deleted policy", "policy_id", p.ID, "err", err)
		}
	}
	return ids, nil
}

// deletePolicy removes a policy marked for deletion: its per-host rows in batches, then the policy.
func (ds *Datastore) deletePolicy(ctx context.Context, id uint, teamID *uint) error {
	// Hosts stop reporting results for a marked policy, but a check-in that read it just before it was marked can still
	// queue an automation.
	if err := ds.cancelPendingAutomationsForPolicy(ctx, id, teamID); err != nil {
		return err
	}
	if err := ds.cleanupPolicyBeforeDelete(ctx, id); err != nil {
		return err
	}
	// Again, for the automations hosts queued while the cleanup ran.
	if err := ds.cancelPendingAutomationsForPolicy(ctx, id, teamID); err != nil {
		return err
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, `DELETE FROM policies WHERE id = ? AND pending_deletion = 1`, id); err != nil {
		return ctxerr.Wrap(ctx, err, "delete policy")
	}
	return nil
}

func (ds *Datastore) cancelPendingAutomationsForPolicy(ctx context.Context, id uint, teamID *uint) error {
	if err := ds.deletePendingSoftwareInstallsForPolicy(ctx, teamID, id); err != nil {
		return ctxerr.Wrap(ctx, err, "delete pending software installs for policy")
	}
	if err := ds.deletePendingHostScriptExecutionsForPolicy(ctx, teamID, id); err != nil {
		return ctxerr.Wrap(ctx, err, "delete pending host script executions for policy")
	}
	return nil
}

// cleanupPolicyBeforeDelete removes the per-host rows that reference the policy in small batches, each in its own
// transaction. Left to the foreign keys, they would all go in the policy DELETE itself, whose row locks on
// policy_membership stall policy result ingestion fleet-wide for as long as the cascade runs.
func (ds *Datastore) cleanupPolicyBeforeDelete(ctx context.Context, policyID uint) error {
	db := ds.writer(ctx)
	// Pending script runs and installs keep their policy_id so the caller can still find and cancel them.
	for _, cleanup := range []struct{ table, stmt string }{
		{"host_policy_automation_run_counts", `DELETE FROM host_policy_automation_run_counts WHERE policy_id = ? LIMIT ?`},
		{"host_script_results", `UPDATE host_script_results SET policy_id = NULL WHERE policy_id = ? AND exit_code IS NOT NULL LIMIT ?`},
		{"host_software_installs", `UPDATE host_software_installs SET policy_id = NULL
			WHERE policy_id = ? AND (status IS NULL OR status NOT IN ('pending_install', 'pending_uninstall')) LIMIT ?`},
		// Queued installs go before the activated ones, which they turn into.
		{"vpp_app_upcoming_activities", `UPDATE vpp_app_upcoming_activities SET policy_id = NULL WHERE policy_id = ? LIMIT ?`},
		{"host_vpp_software_installs", `UPDATE host_vpp_software_installs SET policy_id = NULL WHERE policy_id = ? LIMIT ?`},
		{"patch_notification_apps", `UPDATE patch_notification_apps SET policy_id = NULL WHERE policy_id = ? LIMIT ?`},
	} {
		if err := execPolicyCleanupInBatches(ctx, db, cleanup.stmt, policyID, ds.logger); err != nil {
			return ctxerr.Wrapf(ctx, err, "clean up %s of policy %d before delete", cleanup.table, policyID)
		}
	}
	if err := cleanupPolicyMembershipForPolicy(ctx, db, db, policyID, ds.logger); err != nil {
		return ctxerr.Wrapf(ctx, err, "clean up policy membership of policy %d before delete", policyID)
	}
	return nil
}

// execPolicyCleanupInBatches runs stmt, which takes the policy id and a batch size, until a batch affects fewer rows
// than the batch size.
func execPolicyCleanupInBatches(ctx context.Context, db *sqlx.DB, stmt string, policyID uint, logger *slog.Logger) error {
	for {
		var affected int64
		if err := common_mysql.WithRetryTxx(ctx, db, func(tx sqlx.ExtContext) error {
			res, err := tx.ExecContext(ctx, stmt, policyID, policyMembershipDeleteBatchSize)
			if err != nil {
				return err
			}
			affected, err = res.RowsAffected()
			return err
		}, logger); err != nil {
			return err
		}
		if affected < int64(policyMembershipDeleteBatchSize) {
			return nil
		}
	}
}

// policyLabelScopeSubquery aggregates a host's label scoping for every label-scoped policy in one pass, instead of correlated
// EXISTS/NOT EXISTS subqueries re-evaluated per policy row. Join it as `LEFT JOIN (<subquery>) pl_agg ON pl_agg.policy_id = p.id`
// and filter with policyLabelScopeWhere.
//
// Every placeholder is the host id: the host's label_updated_at is read from the row rather than taken from the caller's struct,
// since callers reach here with a minimal &fleet.Host{ID, Platform} (GetHostHealth, conditional access) whose zero timestamp
// would make every dynamic label look unevaluated.
//
// Scope encoding in policy_labels:
//
//	exclude=0, require_all=0 -> include_any
//	exclude=0, require_all=1 -> include_all
//	exclude=1, require_all=0 -> exclude_any
//	exclude=1, require_all=1 -> exclude_all
//
// The exclude branches also count a label whose membership the host cannot have computed yet: a dynamic label created at or after
// the host's last label report has never run on it, so the absence of a label_membership row carries no signal. The comparison is
// inclusive because both columns are second-granular, so a tie cannot tell us which came first. Without this,
// exclusion fails open on a freshly enrolled host — enrollment sets label_updated_at to the "never" sentinel and makes labels and
// policies come due on the same check-in — and the host runs, and reports failures that trigger automations for, a policy the
// exclude label was meant to keep it out of. Inclusion already fails closed, since a non-member is simply not included; manual
// and host-vitals labels are server-populated, so their membership is always known. Mirrors server/mdm/reconcile's
// membershipUnknown rule for MDM profiles.
const policyLabelScopeSubquery = `
			SELECT pl.policy_id,
				-- 1 if this policy has any include_any labels
				MAX(CASE WHEN pl.exclude = 0 AND pl.require_all = 0 THEN 1 ELSE 0 END) AS has_include_any,
				-- 1 if this host is a member of at least one include_any label
				MAX(CASE WHEN pl.exclude = 0 AND pl.require_all = 0 AND lm.host_id IS NOT NULL THEN 1 ELSE 0 END) AS host_in_include_any,
				-- count of include_all labels on this policy
				SUM(CASE WHEN pl.exclude = 0 AND pl.require_all = 1 THEN 1 ELSE 0 END) AS include_all_count,
				-- count of include_all labels this host is a member of
				SUM(CASE WHEN pl.exclude = 0 AND pl.require_all = 1 AND lm.host_id IS NOT NULL THEN 1 ELSE 0 END) AS host_include_all_count,
				-- 1 if this host is a member of at least one exclude_any label, or cannot be known not to be
				MAX(CASE WHEN pl.exclude = 1 AND pl.require_all = 0 AND (lm.host_id IS NOT NULL OR (l.label_membership_type = 0 AND (SELECT label_updated_at FROM hosts WHERE id = ?) <= l.created_at)) THEN 1 ELSE 0 END) AS host_in_exclude_any,
				-- count of exclude_all labels on this policy
				SUM(CASE WHEN pl.exclude = 1 AND pl.require_all = 1 THEN 1 ELSE 0 END) AS exclude_all_count,
				-- count of exclude_all labels this host is a member of, or cannot be known not to be
				SUM(CASE WHEN pl.exclude = 1 AND pl.require_all = 1 AND (lm.host_id IS NOT NULL OR (l.label_membership_type = 0 AND (SELECT label_updated_at FROM hosts WHERE id = ?) <= l.created_at)) THEN 1 ELSE 0 END) AS host_exclude_all_count
			FROM policy_labels pl
			LEFT JOIN labels l ON l.id = pl.label_id
			LEFT JOIN label_membership lm ON lm.label_id = pl.label_id AND lm.host_id = ?
			GROUP BY pl.policy_id`

// policyLabelScopeWhere is the label-scope filter over policyLabelScopeSubquery's aggregate.
const policyLabelScopeWhere = `
			-- Policy has no include_any labels, or host is in at least one
			(COALESCE(pl_agg.has_include_any, 0) = 0 OR pl_agg.host_in_include_any = 1) AND
			-- Policy has no include_all labels, or host is in all of them
			(COALESCE(pl_agg.include_all_count, 0) = 0 OR pl_agg.host_include_all_count = pl_agg.include_all_count) AND
			-- Host is not in any exclude_any label
			COALESCE(pl_agg.host_in_exclude_any, 0) = 0 AND
			-- Policy has no exclude_all labels, or host is not in all of them
			(COALESCE(pl_agg.exclude_all_count, 0) = 0 OR pl_agg.host_exclude_all_count < pl_agg.exclude_all_count)`

// policyLabelScopeArgs supplies policyLabelScopeSubquery's placeholders: the host id, once per occurrence.
func policyLabelScopeArgs(host *fleet.Host) []any {
	return []any{host.ID, host.ID, host.ID}
}

// policyQueriesForHostStmt selects the in-scope policies (id, query) for a host: those matching the host's team and platform and
// satisfying the policy's label scoping.
//
// Placeholder order: policyLabelScopeArgs, team_id, platform. policyQueriesForHostInScope appends "AND p.id IN (?)" (and its arg)
// to restrict to specific policies.
const policyQueriesForHostStmt = `
		SELECT p.id, p.query
		FROM policies p
		LEFT JOIN (` + policyLabelScopeSubquery + `
		) pl_agg ON pl_agg.policy_id = p.id
		WHERE
			(p.team_id IS NULL OR p.team_id = COALESCE(?, 0)) AND
			(p.platforms = '' OR FIND_IN_SET(?, p.platforms)) AND
			p.pending_deletion = 0 AND` + policyLabelScopeWhere

// PolicyQueriesForHost returns the policy queries that are to be executed on the given host.
func (ds *Datastore) PolicyQueriesForHost(ctx context.Context, host *fleet.Host) (map[string]string, error) {
	return ds.policyQueriesForHostInScope(ctx, host, nil)
}

// policyQueriesForHostInScope returns the in-scope policies (id -> query) for the host based on team, platform, and label
// inclusion/exclusion. When restrictToPolicyIDs is non-nil (and, per its callers, non-empty) the result is additionally restricted
// to those policy IDs; pass nil for the host's full in-scope set.
func (ds *Datastore) policyQueriesForHostInScope(ctx context.Context, host *fleet.Host, restrictToPolicyIDs []uint) (map[string]string, error) {
	if host.FleetPlatform() == "" {
		// We log to help troubleshooting in case this happens, as the host
		// won't be receiving any policies targeted for specific platforms.
		ds.logger.ErrorContext(ctx, "unrecognized platform", "hostID", host.ID, "platform", host.Platform)
	}

	stmt := policyQueriesForHostStmt
	args := append(policyLabelScopeArgs(host), host.TeamID, host.FleetPlatform())
	if restrictToPolicyIDs != nil {
		stmt = policyQueriesForHostStmt + " AND p.id IN (?)"
		args = append(args, restrictToPolicyIDs)
		var err error
		if stmt, args, err = sqlx.In(stmt, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build filtered policy queries for host statement")
		}
	}

	var rows []struct {
		ID    string `db:"id"`
		Query string `db:"query"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting policies for host")
	}
	results := make(map[string]string, len(rows))
	for _, row := range rows {
		results[row.ID] = row.Query
	}
	return results, nil
}

// PolicyQueriesForHostFiltered is PolicyQueriesForHost restricted to the given policy IDs.
func (ds *Datastore) PolicyQueriesForHostFiltered(ctx context.Context, host *fleet.Host, policyIDs []uint) (map[string]string, error) {
	if len(policyIDs) == 0 {
		return map[string]string{}, nil
	}
	return ds.policyQueriesForHostInScope(ctx, host, policyIDs)
}

func (ds *Datastore) StalePolicyIDsForHost(ctx context.Context, hostID uint, reported map[uint]*bool) ([]uint, error) {
	var storedPolicyIDs []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &storedPolicyIDs,
		`SELECT policy_id FROM policy_membership WHERE host_id = ?`, hostID,
	); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select host policy membership")
	}
	var stalePolicyIDs []uint
	for _, policyID := range storedPolicyIDs {
		if _, ok := reported[policyID]; !ok {
			stalePolicyIDs = append(stalePolicyIDs, policyID)
		}
	}
	return stalePolicyIDs, nil
}

// ClearHostPolicyMembershipForPolicies deletes the host's policy_membership rows for the given policies.
func (ds *Datastore) ClearHostPolicyMembershipForPolicies(ctx context.Context, hostID uint, policyIDs []uint) error {
	if len(policyIDs) == 0 {
		return nil
	}
	// Failing rows first, to tell Fleet Desktop when its count drops: they're
	// gone even if the second delete fails.
	for _, failingOnly := range []bool{true, false} {
		query := `DELETE FROM policy_membership WHERE host_id = ? AND policy_id IN (?)`
		if failingOnly {
			query += ` AND passes = 0`
		}
		stmt, args, err := sqlx.In(query, hostID, policyIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build clear host policy membership statement")
		}
		res, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "clear host policy membership for policies")
		}
		if n, _ := res.RowsAffected(); failingOnly && n > 0 {
			ds.notifyDesktop(ctx, fleet.AgentWSReasonPolicy, hostID)
		}
	}
	return nil
}

// ClearHostPolicyUpdatedAt resets the host's per-host "last reported policies" timestamp to the same stale sentinel new hosts
// get, so the host's full policy set is re-distributed promptly on its next checkin.
func (ds *Datastore) ClearHostPolicyUpdatedAt(ctx context.Context, hostID uint) error {
	const stmt = `UPDATE hosts SET policy_updated_at = ? WHERE id = ?`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, server.NeverTimestamp, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear host policy_updated_at")
	}
	return nil
}

// GetSetupExperiencePolicyResult returns the host's fresh pass/fail result for the given gating policy. "Fresh" means
// recorded at or after `since` (i.e., the host's last enrollment time). Returns nil when there is no fresh, definitive
// (passes IS NOT NULL) result yet.
func (ds *Datastore) GetSetupExperiencePolicyResult(ctx context.Context, hostID, policyID uint, since time.Time) (*bool, error) {
	const stmt = `
SELECT passes
FROM policy_membership
WHERE host_id = ? AND policy_id = ? AND passes IS NOT NULL AND updated_at >= ?`
	var passes bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &passes, stmt, hostID, policyID, since); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "get setup experience policy result")
	}
	return &passes, nil
}

func (ds *Datastore) NewTeamPolicy(ctx context.Context, teamID uint, authorID *uint, args fleet.PolicyPayload) (policy *fleet.Policy, err error) {
	var newPolicy *fleet.Policy
	if args.Type != fleet.PolicyTypePatch {
		// type should already be set to dynamic when called from the service layer
		args.Type = fleet.PolicyTypeDynamic
	}
	if args.Type == fleet.PolicyTypePatch {
		installer, err := ds.getPatchPolicyInstaller(ctx, teamID, *args.PatchSoftwareTitleID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "getting patch policy installer")
		}
		generated, err := patch_policy.GenerateFromInstaller(patch_policy.PolicyData{
			Name:        args.Name,
			Description: args.Description,
			Resolution:  args.Resolution,
		}, installer)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "generating patch policy fields")
		}

		args.Name = generated.Name
		args.Description = generated.Description
		args.Resolution = generated.Resolution
		args.Platform = generated.Platform
		args.Query = generated.Query
	}

	if err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		p, err := newTeamPolicy(ctx, tx, teamID, authorID, args)
		if err != nil {
			return err
		}
		newPolicy = p
		return nil
	}); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating new team policy")
	}

	return newPolicy, nil
}

func newTeamPolicy(ctx context.Context, db sqlx.ExtContext, teamID uint, authorID *uint, args fleet.PolicyPayload) (*fleet.Policy, error) {
	// Check team exists.
	if teamID > 0 {
		var ok bool
		err := sqlx.GetContext(ctx, db, &ok, `SELECT COUNT(*) = 1 FROM teams WHERE id = ?`, teamID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get fleet id")
		}
		if !ok {
			return nil, ctxerr.Wrap(ctx, notFound("Fleet").WithID(teamID), "get fleet id")
		}

	}
	// We must normalize the name for full Unicode support (Unicode equivalence).
	nameUnicode := norm.NFC.String(args.Name)

	if err := assertTeamMatches(ctx, db, teamID, args.SoftwareInstallerID, args.ScriptID, args.VPPAppsTeamsID, args.ProfileUUID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "create team policy")
	}

	resendProf, err := fleet.ResolvePolicyResendProfile(args.ProfileUUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "create team policy")
	}

	res, err := db.ExecContext(ctx,
		fmt.Sprintf(
			`INSERT INTO policies (
				name, query, description, team_id, resolution, author_id,
				platforms, critical, calendar_events_enabled, software_installer_id,
				script_id, vpp_apps_teams_id, conditional_access_enabled, checksum,
				type, patch_software_title_id, continuous_automations_enabled, patch_when_closed,
				notify_before_patching, patch_deadline,
				resend_apple_profile_uuid, resend_windows_profile_uuid, hidden, webhooks_and_tickets_enabled
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, %s, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			policiesChecksumComputedColumn(),
		),
		nameUnicode, args.Query, args.Description, teamID, args.Resolution, authorID, args.Platform, args.Critical,
		args.CalendarEventsEnabled, args.SoftwareInstallerID, args.ScriptID, args.VPPAppsTeamsID,
		args.ConditionalAccessEnabled, args.Type, args.PatchSoftwareTitleID, args.ContinuousAutomationsEnabled, args.PatchWhenClosed,
		args.NotifyBeforePatching, args.PatchDeadline,
		resendProf.AppleUUID, resendProf.WindowsUUID, args.Hidden, args.WebhooksAndTicketsEnabled,
	)
	switch {
	case err == nil:
		// OK
	case IsDuplicate(err) && args.Type == fleet.PolicyTypePatch:
		return nil, &fleet.ConflictError{
			Message: "Couldn't add. Specified \"patch_software_title_id\" already has a policy with \"type\" set to \"patch\".",
		}
	case IsDuplicate(err):
		return nil, ctxerr.Wrap(ctx, alreadyExists("Policy", nameUnicode))
	default:
		return nil, ctxerr.Wrap(ctx, err, "inserting new policy")
	}
	lastIdInt64, err := res.LastInsertId()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting last id after inserting policy")
	}

	policyID := uint(lastIdInt64) //nolint:gosec // dismiss G115

	dummyPolicy := &fleet.Policy{
		PolicyData: fleet.PolicyData{
			ID:               policyID,
			TeamID:           &teamID,
			LabelsIncludeAny: fleet.LabelNamesToIdents(args.LabelsIncludeAny),
			LabelsIncludeAll: fleet.LabelNamesToIdents(args.LabelsIncludeAll),
			LabelsExcludeAny: fleet.LabelNamesToIdents(args.LabelsExcludeAny),
			LabelsExcludeAll: fleet.LabelNamesToIdents(args.LabelsExcludeAll),
		},
	}

	if err := updatePolicyLabelsTx(ctx, db, dummyPolicy); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "setting policy labels")
	}

	return policyDB(ctx, db, policyID, &teamID)
}

func (ds *Datastore) ListTeamPolicies(ctx context.Context, teamID uint, opts fleet.ListOptions, iopts fleet.ListOptions, automationType fleet.PolicyAutomationType, platform string) (teamPolicies, inheritedPolicies []*fleet.Policy, err error) {
	filterClause, filterArgs, err := ds.createAutomationClause(ctx, automationType, teamID)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "build automation filter clause")
	}

	if platformClause, platformArgs := platformFilterClause(platform); platformClause != "" {
		filterClause += platformClause
		filterArgs = append(filterArgs, platformArgs...)
	}

	teamPolicies, err = listPoliciesDB(ctx, ds.reader(ctx), &teamID, opts, filterClause, filterArgs)
	if err != nil {
		return nil, nil, err
	}
	// get inherited (global) policies with counts of hosts for that team
	inheritedPolicies, err = getInheritedPoliciesForTeam(ctx, ds.reader(ctx), teamID, iopts, platform)
	if err != nil {
		return nil, nil, err
	}
	return teamPolicies, inheritedPolicies, err
}

func (ds *Datastore) ListMergedTeamPolicies(ctx context.Context, teamID uint, opts fleet.ListOptions, automationType fleet.PolicyAutomationType, platform string) ([]*fleet.Policy, error) {
	automationFilter, filterArgs, err := ds.createAutomationClause(ctx, automationType, teamID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build automation filter clause")
	}
	platformClause, platformArgs := platformFilterClause(platform)
	return listMergedTeamPoliciesDB(ctx, ds.reader(ctx), teamID, opts, automationFilter+platformClause, append(filterArgs, platformArgs...))
}

// listMergedTeamPoliciesDB lists the fleet's policies and the "All fleets" policies, with the host counts of the fleet's
// hosts.
func listMergedTeamPoliciesDB(ctx context.Context, q sqlx.QueryerContext, teamID uint, opts fleet.ListOptions, filterClause string, filterArgs []any) ([]*fleet.Policy, error) {
	query := `
		SELECT
			` + policyCols + `,
			COALESCE(u.name, '<deleted>') AS author_name,
			COALESCE(u.email, '') AS author_email,
			ps.updated_at as host_count_updated_at,
			COALESCE(ps.passing_host_count, 0) as passing_host_count,
			COALESCE(ps.failing_host_count, 0) as failing_host_count
		FROM policies p
		LEFT JOIN users u ON p.author_id = u.id
		LEFT JOIN policy_stats ps ON p.id = ps.policy_id
		AND (p.team_id IS NOT NULL OR ps.inherited_team_id = ?)
		WHERE (p.team_id = ? OR p.team_id IS NULL) AND p.pending_deletion = 0
		` + filterClause
	args := append([]any{teamID, teamID}, filterArgs...)

	// We must normalize the name for full Unicode support (Unicode equivalence).
	match := norm.NFC.String(opts.MatchQuery)
	query, args = searchLike(query, args, match, policySearchColumns...)
	query, args, err := appendListOptionsWithCursorToSQLSecure(query, args, &opts, policyAllowedOrderKeys)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "apply list options")
	}

	var policies []*fleet.Policy
	err = sqlx.SelectContext(ctx, q, &policies, query, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing merged team policies")
	}

	if err := loadLabelsForPolicies(ctx, q, policies); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "loading policy labels")
	}

	return policies, nil
}

// policyListFilterClause builds the conditions of a policy list filter. Requires the policies table to be aliased as p.
func policyListFilterClause(filter fleet.PolicyListFilter) (string, []any) {
	var clause string
	var args []any
	switch filter.AutomationType {
	case fleet.PolicyAutomationConditionalAccess:
		clause += " AND p.conditional_access_enabled = 1"
	case fleet.PolicyAutomationSoftware:
		clause += " AND " + policiesSoftwareAutomationClause
	case fleet.PolicyAutomationScript:
		clause += " AND p.script_id IS NOT NULL"
	case fleet.PolicyAutomationConfigurationProfile:
		clause += " AND (p.resend_apple_profile_uuid IS NOT NULL OR p.resend_windows_profile_uuid IS NOT NULL)"
	case fleet.PolicyAutomationCalendar:
		clause += " AND p.calendar_events_enabled = 1"
	case fleet.PolicyAutomationWebhookOrTicket:
		clause += " AND p.webhooks_and_tickets_enabled = 1"
	}
	if filter.Type != "" {
		clause += " AND p.type = ?"
		args = append(args, filter.Type)
	}
	platformClause, platformArgs := platformFilterClause(filter.Platform)
	return clause + platformClause, append(args, platformArgs...)
}

func (ds *Datastore) ListPoliciesInScope(ctx context.Context, teamID *uint, mergeInherited bool, opts fleet.ListOptions, filter fleet.PolicyListFilter) ([]*fleet.Policy, error) {
	filterClause, filterArgs := policyListFilterClause(filter)
	if teamID != nil && mergeInherited {
		return listMergedTeamPoliciesDB(ctx, ds.reader(ctx), *teamID, opts, filterClause, filterArgs)
	}
	return listPoliciesDB(ctx, ds.reader(ctx), teamID, opts, filterClause, filterArgs)
}

func (ds *Datastore) CountPoliciesInScope(ctx context.Context, teamID *uint, mergeInherited bool, matchQuery string, filter fleet.PolicyListFilter) (int, error) {
	query, args := `SELECT COUNT(*) FROM policies p WHERE p.team_id IS NULL`, []any{}
	switch {
	case teamID != nil && mergeInherited:
		query, args = `SELECT COUNT(*) FROM policies p WHERE (p.team_id = ? OR p.team_id IS NULL)`, []any{*teamID}
	case teamID != nil:
		query, args = `SELECT COUNT(*) FROM policies p WHERE p.team_id = ?`, []any{*teamID}
	}
	query += " AND p.pending_deletion = 0"
	filterClause, filterArgs := policyListFilterClause(filter)
	query += filterClause
	args = append(args, filterArgs...)

	// We must normalize the name for full Unicode support (Unicode equivalence).
	query, args = searchLike(query, args, norm.NFC.String(matchQuery), policySearchColumns...)

	var count int
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &count, query, args...); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "counting policies in scope")
	}
	return count, nil
}

func (ds *Datastore) DeleteTeamPolicies(ctx context.Context, teamID uint, ids []uint) ([]uint, error) {
	return ds.markPoliciesForDeletion(ctx, ids, &teamID)
}

func (ds *Datastore) TeamPolicy(ctx context.Context, teamID uint, policyID uint) (*fleet.Policy, error) {
	return policyDB(ctx, ds.reader(ctx), policyID, &teamID)
}

// ApplyPolicySpecs applies the given policy specs, creating new policies and updating the ones that
// already exist (a policy is identified by its name).
//
// NOTE: Similar to ApplyQueries, ApplyPolicySpecs will update the author_id of the policies
// that are updated.
//
// Currently, ApplyPolicySpecs does not allow updating the team of an existing policy.
func (ds *Datastore) ApplyPolicySpecs(ctx context.Context, authorID uint, specs []*fleet.PolicySpec) error {
	// Use the same DB for all operations in this method for performance
	queryerContext := ds.writer(ctx)

	// Preprocess specs and group them by team
	teamNameToID := make(map[string]*uint, 1)
	teamIDToPolicies := make(map[*uint][]*fleet.PolicySpec, 1)
	softwareInstallerIDs := make(map[*uint]map[uint]*uint) // teamID -> titleID -> softwareInstallerID
	vppAppsTeamsIDs := make(map[*uint]map[uint]*uint)      // teamID -> titleID -> vppAppsTeamsID
	fmaTitleIDs := make(map[*uint]map[string]*uint)        // teamID -> FMA slug -> titleID
	vppTitleIDs := make(map[uint]struct{})                 // set when a title is a VPP app rather than a software installer

	// Get the team IDs
	for _, spec := range specs {
		// We must normalize the name for full Unicode support (Unicode equivalence).
		spec.Name = norm.NFC.String(spec.Name)
		spec.Team = norm.NFC.String(spec.Team)
		teamID, ok := teamNameToID[spec.Team]
		if !ok {
			if spec.Team != "" {
				if fleet.IsUnassignedFleetName(spec.Team) {
					teamID = ptr.Uint(0)
				} else {
					var tmID uint
					err := sqlx.GetContext(ctx, queryerContext, &tmID, `SELECT id FROM teams WHERE name = ?`, spec.Team)
					if err != nil {
						if errors.Is(err, sql.ErrNoRows) {
							return ctxerr.Wrap(ctx, notFound("Fleet").WithName(spec.Team), "get fleet id")
						}
						return ctxerr.Wrap(ctx, err, "get fleet id")
					}
					teamID = &tmID
				}
			}
			teamNameToID[spec.Team] = teamID
		}
		teamIDToPolicies[teamID] = append(teamIDToPolicies[teamID], spec)
	}

	// Get software installer ids + VPP apps teams IDs from software title IDs.
	// Validate profile not being set on global policies
	for _, spec := range specs {

		// Checked here rather than in assertTeamMatches, which this path never reaches.
		if spec.ProfileUUID != nil && *spec.ProfileUUID != "" && spec.Team == "" {
			return ctxerr.Wrap(ctx, errProfileUUIDOnGlobalPolicy, "create policy from spec")
		}
		if spec.ScriptID != nil && *spec.ScriptID != 0 && spec.Team == "" {
			return ctxerr.Wrap(ctx, errScriptIDOnGlobalPolicy, "create policy from spec")
		}

		if spec.FleetMaintainedAppSlug != "" {
			var fmaTitleID *uint
			err := sqlx.GetContext(ctx, queryerContext, &fmaTitleID, `
			SELECT si.title_id FROM software_installers si
						JOIN fleet_maintained_apps fma ON si.fleet_maintained_app_id = fma.id
						WHERE fma.slug = ?
						AND si.global_or_team_id = ?
			`, spec.FleetMaintainedAppSlug, teamNameToID[spec.Team])
			if err != nil {
				return ctxerr.Wrap(ctx, err, "get fma title id")
			}
			if len(fmaTitleIDs[teamNameToID[spec.Team]]) == 0 {
				fmaTitleIDs[teamNameToID[spec.Team]] = make(map[string]*uint)
			}
			fmaTitleIDs[teamNameToID[spec.Team]][spec.FleetMaintainedAppSlug] = fmaTitleID

		}

		// A pinned package with no title has nothing to associate against — reject
		// early. Also catches global policies since global specs (empty Team) never
		// carry a title, so any non-zero SoftwarePackageID there is invalid.
		if spec.SoftwarePackageID != nil && *spec.SoftwarePackageID != 0 &&
			(spec.SoftwareTitleID == nil || *spec.SoftwareTitleID == 0) {
			return ctxerr.Wrap(ctx, &fleet.BadRequestError{
				Message: fmt.Sprintf(
					"software_package_id %d requires software_title_id to be set on policy %q",
					*spec.SoftwarePackageID, spec.Name,
				),
			}, "validate policy spec")
		}

		if spec.SoftwareTitleID == nil || *spec.SoftwareTitleID == 0 {
			continue
		}
		if spec.Team == "" {
			return ctxerr.Wrap(ctx, errSoftwareTitleIDOnGlobalPolicy, "create policy from spec")
		}

		// When the caller pinned a specific package, skip the first-added default
		// lookup for this spec. Validation + direct use happens inline in the
		// INSERT loop below (the map is keyed by team+title, so a per-policy pin
		// can't live in it — two policies on the same team+title with different
		// pins would collide).
		if spec.SoftwarePackageID != nil && *spec.SoftwarePackageID != 0 {
			continue
		}

		var ids struct {
			SoftwareInstallerID *uint `db:"si_id"`
			VPPAppsTeamsID      *uint `db:"vat_id"`
		}
		// A title can hold several active packages; pin the policy to the first-added one
		// (smallest installer_id) so GitOps re-links deterministically to the first-added-wins
		// package. si_id IS NULL orders the VPP branch last (a title is single-regime, so only
		// one branch returns rows).
		err := sqlx.GetContext(ctx, queryerContext, &ids,
			`SELECT id si_id, NULL vat_id FROM software_installers
				WHERE global_or_team_id = ? AND title_id = ? AND is_active = 1
				UNION
				SELECT NULL si_id, vat.id vat_id FROM vpp_apps_teams vat
				JOIN vpp_apps va ON va.adam_id = vat.adam_id AND va.platform = vat.platform
				WHERE global_or_team_id = ? AND title_id = ?
				ORDER BY si_id IS NULL, si_id ASC, vat_id ASC
				LIMIT 1`,
			teamNameToID[spec.Team], spec.SoftwareTitleID, teamNameToID[spec.Team], spec.SoftwareTitleID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrap(ctx, notFound("SoftwareInstaller").WithID(*spec.SoftwareTitleID), "get software installer id")
			}
			return ctxerr.Wrap(ctx, err, "get software installer id")
		}
		if ids.SoftwareInstallerID != nil {
			if len(softwareInstallerIDs[teamNameToID[spec.Team]]) == 0 {
				softwareInstallerIDs[teamNameToID[spec.Team]] = make(map[uint]*uint)
			}
			softwareInstallerIDs[teamNameToID[spec.Team]][*spec.SoftwareTitleID] = ids.SoftwareInstallerID
		}
		if ids.VPPAppsTeamsID != nil {
			if len(vppAppsTeamsIDs[teamNameToID[spec.Team]]) == 0 {
				vppAppsTeamsIDs[teamNameToID[spec.Team]] = make(map[uint]*uint)
			}
			vppAppsTeamsIDs[teamNameToID[spec.Team]][*spec.SoftwareTitleID] = ids.VPPAppsTeamsID
			vppTitleIDs[*spec.SoftwareTitleID] = struct{}{}
		}
	}

	// Get every column the upsert below writes, so that we can skip unchanged specs and tell what changed in the rest.
	type policyLite struct {
		Name                         string  `db:"name"`
		Query                        string  `db:"query"`
		Description                  string  `db:"description"`
		AuthorID                     *uint   `db:"author_id"`
		Resolution                   *string `db:"resolution"`
		Platforms                    string  `db:"platforms"`
		Critical                     bool    `db:"critical"`
		CalendarEventsEnabled        bool    `db:"calendar_events_enabled"`
		SoftwareInstallerID          *uint   `db:"software_installer_id"`
		VPPAppsTeamsID               *uint   `db:"vpp_apps_teams_id"`
		ScriptID                     *uint   `db:"script_id"`
		ConditionalAccessEnabled     bool    `db:"conditional_access_enabled"`
		Type                         string  `db:"type"`
		PatchSoftwareTitleID         *uint   `db:"patch_software_title_id"`
		ContinuousAutomationsEnabled bool    `db:"continuous_automations_enabled"`
		PatchWhenClosed              bool    `db:"patch_when_closed"`
		NotifyBeforePatching         bool    `db:"notify_before_patching"`
		PatchDeadline                bool    `db:"patch_deadline"`
		ResendAppleProfileUUID       *string `db:"resend_apple_profile_uuid"`
		ResendWindowsProfileUUID     *string `db:"resend_windows_profile_uuid"`
		Hidden                       bool    `db:"hidden"`
		WebhooksAndTicketsEnabled    bool    `db:"webhooks_and_tickets_enabled"`
	}
	const policyLiteColumns = `name, query, description, author_id, resolution, platforms, critical, calendar_events_enabled,
		software_installer_id, vpp_apps_teams_id, script_id, conditional_access_enabled, type, patch_software_title_id,
		continuous_automations_enabled, patch_when_closed, notify_before_patching, patch_deadline, resend_apple_profile_uuid,
		resend_windows_profile_uuid, hidden, webhooks_and_tickets_enabled`
	teamIDToPoliciesByName := make(map[*uint]map[string]policyLite, len(teamIDToPolicies))
	teamIDToPolicyLabelsByName := make(map[*uint]map[string]map[policyLabelScope]struct{}, len(teamIDToPolicies))
	for teamID, teamPolicySpecs := range teamIDToPolicies {
		teamIDToPoliciesByName[teamID] = make(map[string]policyLite, len(teamPolicySpecs))
		policyNames := make([]string, 0, len(teamPolicySpecs))
		for _, spec := range teamPolicySpecs {
			policyNames = append(policyNames, spec.Name)
		}

		var query string
		var args []any
		var err error
		if teamID == nil {
			query, args, err = sqlx.In("SELECT "+policyLiteColumns+" FROM policies WHERE team_id IS NULL AND name IN (?) AND pending_deletion = 0", policyNames)
		} else {
			query, args, err = sqlx.In(
				"SELECT "+policyLiteColumns+" FROM policies WHERE team_id = ? AND name IN (?) AND pending_deletion = 0", *teamID, policyNames,
			)
		}
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building query to get policies by name")
		}
		policies := make([]policyLite, 0, len(teamPolicySpecs))
		err = sqlx.SelectContext(ctx, queryerContext, &policies, query, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "getting policies by name")
		}
		for _, p := range policies {
			teamIDToPoliciesByName[teamID][p.Name] = p
		}

		// Load each policy's current label scoping, so we can later tell whether the spec changed it.
		if teamID == nil {
			query, args, err = sqlx.In(`SELECT p.name AS policy_name, l.name AS label_name, pl.exclude, pl.require_all
				FROM policy_labels pl JOIN policies p ON p.id = pl.policy_id JOIN labels l ON l.id = pl.label_id
				WHERE p.team_id IS NULL AND p.name IN (?)`, policyNames)
		} else {
			query, args, err = sqlx.In(`SELECT p.name AS policy_name, l.name AS label_name, pl.exclude, pl.require_all
				FROM policy_labels pl JOIN policies p ON p.id = pl.policy_id JOIN labels l ON l.id = pl.label_id
				WHERE p.team_id = ? AND p.name IN (?)`, *teamID, policyNames)
		}
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building query to get policy labels by policy name")
		}
		var policyLabels []struct {
			PolicyName string `db:"policy_name"`
			LabelName  string `db:"label_name"`
			Exclude    bool   `db:"exclude"`
			RequireAll bool   `db:"require_all"`
		}
		if err := sqlx.SelectContext(ctx, queryerContext, &policyLabels, query, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "getting policy labels by policy name")
		}
		teamIDToPolicyLabelsByName[teamID] = make(map[string]map[policyLabelScope]struct{}, len(policies))
		for _, pl := range policyLabels {
			if teamIDToPolicyLabelsByName[teamID][pl.PolicyName] == nil {
				teamIDToPolicyLabelsByName[teamID][pl.PolicyName] = make(map[policyLabelScope]struct{})
			}
			scope := policyLabelScope{LabelName: pl.LabelName, Exclude: pl.Exclude, RequireAll: pl.RequireAll}
			teamIDToPolicyLabelsByName[teamID][pl.PolicyName][scope] = struct{}{}
		}
	}

	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		query := fmt.Sprintf(
			`
		INSERT INTO policies (
			name,
			query,
			description,
			author_id,
			resolution,
			team_id,
			platforms,
			critical,
			calendar_events_enabled,
			software_installer_id,
		    vpp_apps_teams_id,
		    script_id,
			conditional_access_enabled,
			checksum,
			type,
			patch_software_title_id,
			continuous_automations_enabled,
			patch_when_closed,
			notify_before_patching,
			patch_deadline,
			resend_apple_profile_uuid,
			resend_windows_profile_uuid,
			hidden,
			webhooks_and_tickets_enabled
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, %s, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			query = VALUES(query),
			description = VALUES(description),
			author_id = VALUES(author_id),
			resolution = VALUES(resolution),
			platforms = VALUES(platforms),
			critical = VALUES(critical),
			calendar_events_enabled = VALUES(calendar_events_enabled),
			software_installer_id = VALUES(software_installer_id),
			vpp_apps_teams_id = VALUES(vpp_apps_teams_id),
			script_id = VALUES(script_id),
			conditional_access_enabled = VALUES(conditional_access_enabled),
			type = VALUES(type),
			patch_software_title_id = VALUES(patch_software_title_id),
			continuous_automations_enabled = VALUES(continuous_automations_enabled),
			patch_when_closed = VALUES(patch_when_closed),
			notify_before_patching = VALUES(notify_before_patching),
			patch_deadline = VALUES(patch_deadline),
			resend_apple_profile_uuid = VALUES(resend_apple_profile_uuid),
			resend_windows_profile_uuid = VALUES(resend_windows_profile_uuid),
			hidden = VALUES(hidden),
			webhooks_and_tickets_enabled = VALUES(webhooks_and_tickets_enabled)
		`, policiesChecksumComputedColumn(),
		)
		for teamID, teamPolicySpecs := range teamIDToPolicies {
			for _, spec := range teamPolicySpecs {
				var softwareInstallerID *uint
				var vppAppsTeamsID *uint
				if spec.SoftwareTitleID != nil {
					if _, ok := vppTitleIDs[*spec.SoftwareTitleID]; !ok {
						// Pinned specs: validate the installer id belongs to the
						// title on this team, then use it directly. Bypasses the
						// team+title map, which can only hold one value per key.
						if spec.SoftwarePackageID != nil && *spec.SoftwarePackageID != 0 {
							var pinnedInstallerID uint
							err := sqlx.GetContext(ctx, tx, &pinnedInstallerID,
								`SELECT id FROM software_installers
									WHERE id = ? AND global_or_team_id = ? AND title_id = ? AND is_active = 1`,
								*spec.SoftwarePackageID, teamNameToID[spec.Team], *spec.SoftwareTitleID)
							if err != nil {
								if errors.Is(err, sql.ErrNoRows) {
									return ctxerr.Wrap(ctx, &fleet.BadRequestError{
										Message: fmt.Sprintf(
											"software_package_id %d does not belong to software_title_id %d on fleet %q",
											*spec.SoftwarePackageID, *spec.SoftwareTitleID, spec.Team,
										),
									}, "validate pinned software package id")
								}
								return ctxerr.Wrap(ctx, err, "validate pinned software package id")
							}
							softwareInstallerID = &pinnedInstallerID
						} else {
							softwareInstallerID = softwareInstallerIDs[teamNameToID[spec.Team]][*spec.SoftwareTitleID]
						}
					} else {
						vppAppsTeamsID = vppAppsTeamsIDs[teamNameToID[spec.Team]][*spec.SoftwareTitleID]
					}
				}

				scriptID := spec.ScriptID
				if spec.ScriptID != nil && *spec.ScriptID == 0 {
					scriptID = nil
				}

				resendProf, err := fleet.ResolvePolicyResendProfile(spec.ProfileUUID)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "apply policy specs")
				}

				fmaTitleID := fmaTitleIDs[teamNameToID[spec.Team]][spec.FleetMaintainedAppSlug]

				if spec.Type == "" {
					spec.Type = fleet.PolicyTypeDynamic
				}

				// generate new up-to-date patch policy
				if spec.Type == fleet.PolicyTypePatch {
					if fmaTitleID == nil {
						return ctxerr.Wrap(ctx, &fleet.BadRequestError{
							Message: fmt.Sprintf("fleet_maintained_app_slug must be set for patch policy: %s", spec.Name),
						})
					}
					installer, err := ds.getPatchPolicyInstaller(ctx, ptr.ValOrZero(teamID), *fmaTitleID)
					if err != nil {
						return ctxerr.Wrap(ctx, err, "getting patch policy installer")
					}

					if spec.NotifyBeforePatching && installer.Platform != "darwin" {
						return ctxerr.Wrap(ctx, &fleet.BadRequestError{
							Message: fleet.ErrPolicyNotifyBeforePatchingRequiresMacOS.Error(),
						})
					}
					if spec.PatchDeadline && installer.Platform != "darwin" {
						return ctxerr.Wrap(ctx, &fleet.BadRequestError{
							Message: fleet.ErrPolicyPatchDeadlineRequiresMacOS.Error(),
						})
					}

					// Defensive: this can only happen if this endpoint is being called not via gitops
					// and batch software didn't get called before.
					if (spec.PatchWhenClosed || spec.NotifyBeforePatching || spec.PatchDeadline) && installer.PreInstallQuery != "" {
						patchOption := "patch_when_closed"
						switch {
						case spec.NotifyBeforePatching:
							patchOption = "notify_before_patching"
						case spec.PatchDeadline:
							patchOption = "patch_deadline"
						}
						return ctxerr.Errorf(ctx, "policy %q: pre_install_query can't be set on Fleet-maintained app %q when %s is true", spec.Name, spec.FleetMaintainedAppSlug, patchOption)
					}

					generated, err := patch_policy.GenerateFromInstaller(patch_policy.PolicyData{
						Name:        spec.Name,
						Description: spec.Description,
						Resolution:  spec.Resolution,
					}, installer)
					if err != nil {
						return ctxerr.Wrap(ctx, err, "generating patch policy fields")
					}

					spec.Name = generated.Name
					spec.Description = generated.Description
					spec.Resolution = generated.Resolution
					spec.Platform = generated.Platform
					spec.Query = generated.Query
				}

				// patch_software_title_id is only for type=patch. Dynamic policies may still
				// carry fleet_maintained_app_slug (e.g. install_software); they must not
				// reuse the same title id or they collide on idx_team_id_patch_software_title_id.
				var patchSoftwareTitleIDArg *uint
				if spec.Type == fleet.PolicyTypePatch {
					patchSoftwareTitleIDArg = fmaTitleID
				}

				// Continuous automations must be enabled so the patch policy keeps retrying the
				// install until the app is closed.
				if spec.PatchWhenClosed || spec.NotifyBeforePatching || spec.PatchDeadline {
					spec.ContinuousAutomationsEnabled = true
				}

				// Upserting identical values still X-locks the row until commit, which stalls every host write that
				// references the policy, so an unchanged spec issues no locking statement.
				labelsChanged := !maps.Equal(teamIDToPolicyLabelsByName[teamID][spec.Name], policySpecLabelScopes(spec))
				if prev, ok := teamIDToPoliciesByName[teamID][spec.Name]; ok && !labelsChanged &&
					prev.Query == spec.Query &&
					prev.Description == spec.Description &&
					ptr.Equal(prev.AuthorID, &authorID) &&
					ptr.Equal(prev.Resolution, &spec.Resolution) &&
					prev.Platforms == spec.Platform &&
					prev.Critical == spec.Critical &&
					prev.CalendarEventsEnabled == spec.CalendarEventsEnabled &&
					ptr.Equal(prev.SoftwareInstallerID, softwareInstallerID) &&
					ptr.Equal(prev.VPPAppsTeamsID, vppAppsTeamsID) &&
					ptr.Equal(prev.ScriptID, scriptID) &&
					prev.ConditionalAccessEnabled == spec.ConditionalAccessEnabled &&
					prev.Type == spec.Type &&
					ptr.Equal(prev.PatchSoftwareTitleID, patchSoftwareTitleIDArg) &&
					prev.ContinuousAutomationsEnabled == spec.ContinuousAutomationsEnabled &&
					prev.PatchWhenClosed == spec.PatchWhenClosed &&
					prev.NotifyBeforePatching == spec.NotifyBeforePatching &&
					prev.PatchDeadline == spec.PatchDeadline &&
					ptr.Equal(prev.ResendAppleProfileUUID, resendProf.AppleUUID) &&
					ptr.Equal(prev.ResendWindowsProfileUUID, resendProf.WindowsUUID) &&
					prev.Hidden == spec.Hidden &&
					prev.WebhooksAndTicketsEnabled == spec.WebhooksAndTicketsEnabled {
					continue
				}

				if scriptID != nil {
					// Same reasoning as the profile check below: this path never
					// reaches assertTeamMatches, and global specs were rejected above.
					if err := assertTeamMatches(ctx, tx, *teamID, nil, scriptID, nil, nil); err != nil {
						return ctxerr.Wrap(ctx, err, "apply policy specs")
					}
				}
				if resendProf.AppleUUID != nil || resendProf.WindowsUUID != nil {
					// This path never reaches assertTeamMatches, so check the profile's
					// team here. teamID is non-nil: global specs carrying a profile UUID
					// were rejected above.
					if err := assertProfileTeamMatches(ctx, tx, *teamID, *spec.ProfileUUID); err != nil {
						return ctxerr.Wrap(ctx, err, "apply policy specs")
					}
				}

				res, err := tx.ExecContext(
					ctx,
					query,
					spec.Name, spec.Query, spec.Description, authorID, spec.Resolution, teamID, spec.Platform, spec.Critical,
					spec.CalendarEventsEnabled, softwareInstallerID, vppAppsTeamsID, scriptID, spec.ConditionalAccessEnabled,
					spec.Type, patchSoftwareTitleIDArg, spec.ContinuousAutomationsEnabled, spec.PatchWhenClosed,
					spec.NotifyBeforePatching, spec.PatchDeadline,
					resendProf.AppleUUID, resendProf.WindowsUUID, spec.Hidden, spec.WebhooksAndTicketsEnabled,
				)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "exec ApplyPolicySpecs insert")
				}

				// Get the last inserted ID -- this will be 0 if it was an update.
				var lastID int64
				lastID, _ = res.LastInsertId()
				// With CLIENT_FOUND_ROWS, an update affects 2 rows, or 1 with a last insert ID of 0 when nothing changed.
				affected, _ := res.RowsAffected()
				inserted := lastID != 0 && affected == 1

				// Track what kind of cleanup is needed.
				var (
					shouldRemoveAllPolicyMemberships bool
					removePolicyStats                bool
					shouldUpdatePatchPolicyName      bool
				)
				policyRowChanged := insertOnDuplicateDidInsertOrUpdate(res)
				if policyRowChanged {
					// Figure out if the query, platform, software installer, VPP app, script or config profile changed.
					if prev, ok := teamIDToPoliciesByName[teamID][spec.Name]; ok {
						switch {
						case prev.Query != spec.Query:
							shouldRemoveAllPolicyMemberships = true
							removePolicyStats = true
						case teamID != nil && softwareInstallerID != nil && !ptr.Equal(prev.SoftwareInstallerID, softwareInstallerID):
							shouldRemoveAllPolicyMemberships = true
							removePolicyStats = true
						case teamID != nil && resendProf.AppleUUID != nil && !ptr.Equal(prev.ResendAppleProfileUUID, resendProf.AppleUUID):
							shouldRemoveAllPolicyMemberships = true
							removePolicyStats = true
						case teamID != nil && resendProf.WindowsUUID != nil && !ptr.Equal(prev.ResendWindowsProfileUUID, resendProf.WindowsUUID):
							shouldRemoveAllPolicyMemberships = true
							removePolicyStats = true
						case teamID != nil && vppAppsTeamsID != nil && !ptr.Equal(prev.VPPAppsTeamsID, vppAppsTeamsID):
							shouldRemoveAllPolicyMemberships = true
							removePolicyStats = true
						case teamID != nil && scriptID != nil && !ptr.Equal(prev.ScriptID, scriptID):
							shouldRemoveAllPolicyMemberships = true
							removePolicyStats = true
						case prev.Platforms != spec.Platform:
							removePolicyStats = true
						}
					}
				}

				// Even if the policy record itself wasn't updated, we still may need to update labels.
				// So we'll get the ID of the policy that was just updated.
				if lastID == 0 {
					var err error
					// Get the policy that was updated.
					if teamID == nil {
						err = sqlx.GetContext(ctx, tx, &lastID, "SELECT id FROM policies WHERE name = ? AND team_id is NULL AND pending_deletion = 0", spec.Name)
					} else {
						// Patch policies are unique by patch_software_title_id so we need to get them by that, and update their name
						// so that it doesn't get deleted later.
						if spec.Type == fleet.PolicyTypePatch {
							err = sqlx.GetContext(ctx, tx, &lastID, "SELECT id FROM policies WHERE patch_software_title_id = ? AND team_id = ?", fmaTitleID, teamID)
							if _, ok := teamIDToPoliciesByName[teamID][spec.Name]; !ok {
								shouldUpdatePatchPolicyName = true
							}
						} else {
							err = sqlx.GetContext(ctx, tx, &lastID, "SELECT id FROM policies WHERE name = ? AND team_id = ? AND pending_deletion = 0", spec.Name, teamID)
						}
					}
					if err != nil {
						return ctxerr.Wrap(ctx, err, "select policies id")
					}
				}
				policyID := uint(lastID) //nolint:gosec // dismiss G115

				err = updatePolicyLabelsTx(ctx, tx, &fleet.Policy{
					PolicyData: fleet.PolicyData{
						ID:               policyID,
						TeamID:           teamID,
						LabelsIncludeAny: fleet.LabelNamesToIdents(spec.LabelsIncludeAny),
						LabelsIncludeAll: fleet.LabelNamesToIdents(spec.LabelsIncludeAll),
						LabelsExcludeAny: fleet.LabelNamesToIdents(spec.LabelsExcludeAny),
						LabelsExcludeAll: fleet.LabelNamesToIdents(spec.LabelsExcludeAll),
					},
				})
				if err != nil {
					return ctxerr.Wrap(ctx, err, "exec policies update labels")
				}

				if shouldUpdatePatchPolicyName {
					if _, err := tx.ExecContext(ctx, `UPDATE policies SET name = ?, checksum = `+policiesChecksumComputedColumn()+` WHERE id = ?`, spec.Name, policyID); err != nil {
						return ctxerr.Wrap(ctx, err, "setting name for patch policy")
					}
				}

				// Only clean up membership when an existing policy or its labels changed. One not found by name
				// may still exist, as a patch policy found by its software title.
				_, prevFound := teamIDToPoliciesByName[teamID][spec.Name]
				if !inserted && (!prevFound || policyRowChanged || shouldRemoveAllPolicyMemberships || labelsChanged) {
					// A label change leaves stale counts too, like a platform change.
					if err := requestPolicyMembershipCleanup(ctx, tx, policyID, shouldRemoveAllPolicyMemberships,
						removePolicyStats || labelsChanged); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	return err
}

func amountPoliciesDB(ctx context.Context, db sqlx.QueryerContext) (int, error) {
	var amount int
	err := sqlx.GetContext(ctx, db, &amount, `SELECT count(*) FROM policies WHERE pending_deletion = 0`)
	if err != nil {
		return 0, err
	}
	return amount, nil
}

// amountPoliciesAutomationEnabledSoftwareDB counts the policies with a software automation,
// reusing the predicate behind the automation_type=software filter so the two can't drift.
//
// CountPolicies isn't reusable here: it counts a single team, and skips the automation filter
// entirely when no team is given.
func amountPoliciesAutomationEnabledSoftwareDB(ctx context.Context, db sqlx.QueryerContext) (int, error) {
	var amount int
	err := sqlx.GetContext(ctx, db, &amount, `SELECT count(*) FROM policies p WHERE `+policiesSoftwareAutomationClause)
	if err != nil {
		return 0, err
	}
	return amount, nil
}

func deleteAllPolicyMemberships(ctx context.Context, tx sqlx.ExtContext, hostID uint) error {
	query := `DELETE FROM policy_membership WHERE host_id = ?`
	if _, err := tx.ExecContext(ctx, query, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "exec delete policies")
	}
	// Use the single host method for better performance and no unnecessary locking
	if err := updateHostIssuesFailingPoliciesForSingleHost(ctx, tx, hostID); err != nil {
		return err
	}
	return nil
}

func cleanupPolicyMembershipOnTeamChange(ctx context.Context, tx sqlx.ExtContext, hostIDs []uint) error {
	// hosts can only be in one team, so if there's a policy that has a team id and a result from one of our hosts
	// it can only be from the previous team they are being transferred from
	query, args, err := sqlx.In(`DELETE FROM policy_membership
					WHERE policy_id IN (SELECT id FROM policies WHERE team_id IS NOT NULL) AND host_id IN (?)`, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "clean old policy memberships sqlx in")
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "exec clean old policy memberships")
	}
	// This method is currently called for a batch of hosts. Performance should be monitored. If performance becomes a concern,
	// we can reduce batch size or move this method outside the transaction.
	if err = updateHostIssuesFailingPolicies(ctx, tx, hostIDs); err != nil {
		return err
	}
	return nil
}

func cleanupLabelMembershipOnTeamChange(ctx context.Context, tx sqlx.ExtContext, hostIDs []uint) error {
	// Similar to cleanupPolicyMembershipOnTeamChange, hosts can only be in one team, so if there's a label
	// that has a team id and a result from one of our hosts it can only be from the previous team they are
	// being transferred from.
	query, args, err := sqlx.In(`DELETE FROM label_membership
					WHERE label_id IN (SELECT id FROM labels WHERE team_id IS NOT NULL) AND host_id IN (?)`, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "clean old label memberships sqlx in")
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "exec clean old label memberships")
	}
	return nil
}

// Bound the (report, host) pairs per lookup so MySQL's range optimizer keeps them as index ranges.
var (
	teamChangeQueryResultsHostBatchSize = 1000
	teamChangeQueryResultsPairsPerRead  = 5000
)

func cleanupQueryResultsOnTeamChange(ctx context.Context, tx sqlx.ExtContext, hostIDs []uint) error {
	// Similar to cleanupPolicyMembershipOnTeamChange, hosts can belong to one team only, so we just delete all
	// the query results of the hosts that belong to queries that are not global.
	// The report IDs are read first: with a subquery, MySQL looks up query_results by report only and
	// reads (and the DELETE locks) every stored row of every fleet report until the transfer commits,
	// blocking other hosts' result writes. Results only exist for saved reports.
	var queryIDs []uint
	if err := sqlx.SelectContext(ctx, tx, &queryIDs, `SELECT id FROM queries WHERE team_id IS NOT NULL AND saved = 1`); err != nil {
		return ctxerr.Wrap(ctx, err, "select fleet reports for query results cleanup")
	}
	if len(queryIDs) == 0 {
		return nil
	}
	for hostBatch := range slices.Chunk(hostIDs, teamChangeQueryResultsHostBatchSize) {
		queryBatchSize := max(1, teamChangeQueryResultsPairsPerRead/len(hostBatch))
		for queryBatch := range slices.Chunk(queryIDs, queryBatchSize) {
			stmt, args, err := sqlx.In(`
				SELECT id FROM query_results FORCE INDEX (idx_query_id_host_id_last_fetched)
				WHERE query_id IN (?) AND host_id IN (?)`, queryBatch, hostBatch)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build select query results of moved hosts")
			}
			var ids []uint
			if err := sqlx.SelectContext(ctx, tx, &ids, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "select query results of moved hosts")
			}
			// Deleted by primary key: a DELETE by (query_id, host_id) takes next-key locks on the
			// secondary index, which block other hosts inserting results for the same reports.
			for idBatch := range slices.Chunk(ids, deleteQueryResultsBatchSize) {
				if err := deleteQueryResultsByID(ctx, tx, idBatch); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func cleanupConditionalAccessOnTeamChange(ctx context.Context, tx sqlx.ExtContext, hostIDs []uint, teamID *uint) error {
	// Desktop agents resubmit their registration. Keep a verified iPhone or iPad
	// registration only for an active enrollment moving between enabled teams.
	// The "No team" setting lives in app configuration on either side of the move.
	const cleanupQuery = `
		DELETE s FROM microsoft_compliance_partner_host_statuses s
		LEFT JOIN hosts h ON h.id = s.host_id
		LEFT JOIN teams src ON src.id = h.team_id
		LEFT JOIN teams dst ON dst.id = ?
		LEFT JOIN app_config_json ac ON ac.id = 1
		` + appleMobileEnrollmentJoins + `
		WHERE s.host_id IN (?) AND NOT COALESCE(
			` + appleMobileRegistration + ` AND ` + appleMobileEnrolled + `
			AND JSON_EXTRACT(IF(h.team_id IS NULL, ac.json_value, src.config), '$.integrations.apple_mobile_compliance.enabled') = true
			AND JSON_EXTRACT(IF(? IS NULL, ac.json_value, dst.config), '$.integrations.apple_mobile_compliance.enabled') = true,
			FALSE)`
	query, args, err := sqlx.In(cleanupQuery, teamID, fleet.MDMAppleStatusAcknowledged, hostIDs, teamID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build cleanup conditional access")
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "exec cleanup query conditional access")
	}
	return nil
}

func cleanupPolicyMembershipOnPolicyUpdate(
	ctx context.Context, queryerContext sqlx.QueryerContext, dbWriter *sqlx.DB, policyID uint, platforms string,
	logger *slog.Logger,
) error {
	// Clean up hosts that don't match the platform criteria.
	// Page through rows using the (policy_id, host_id) PK as a cursor so each SELECT+DELETE
	// batch holds locks for as little as possible.
	if platforms != "" {
		var expandedPlatforms []string
		for platform := range strings.SplitSeq(platforms, ",") {
			expandedPlatforms = append(expandedPlatforms, fleet.ExpandPlatform(strings.TrimSpace(platform))...)
		}
		expandedPlatformsStr := strings.Join(expandedPlatforms, ",")

		var afterHostID uint
		for {
			var batchHostIDs []uint
			err := sqlx.SelectContext(ctx, queryerContext, &batchHostIDs, `
				SELECT pm.host_id
				FROM policy_membership pm
				INNER JOIN hosts h ON pm.host_id = h.id
				WHERE pm.policy_id = ? AND FIND_IN_SET(h.platform, ?) = 0
				  AND pm.host_id > ?
				ORDER BY pm.host_id ASC
				LIMIT ?`, policyID, expandedPlatformsStr, afterHostID, policyMembershipDeleteBatchSize)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "select batch of hosts to cleanup policy membership for platform")
			}
			if len(batchHostIDs) == 0 {
				break
			}

			if err := deletePolicyMembershipBatch(ctx, dbWriter, policyID, batchHostIDs, true, logger); err != nil {
				return ctxerr.Wrap(ctx, err, "batch cleanup policy membership for platform")
			}
			afterHostID = batchHostIDs[len(batchHostIDs)-1]
		}
		// Clean up orphaned memberships (host_id refs to deleted hosts, not covered by INNER JOIN above)
		if err := cleanupOrphanedPolicyMembership(ctx, dbWriter, policyID, logger); err != nil {
			return ctxerr.Wrap(ctx, err, "cleanup orphaned policy membership for platform")
		}
	}

	// Clean up hosts that don't match the label criteria.
	var afterLabelHostID uint
	for {
		var batchHostIDs []uint
		err := sqlx.SelectContext(ctx, queryerContext, &batchHostIDs, `
			SELECT pm.host_id
			FROM policy_membership pm
			WHERE pm.policy_id = ?
			  AND pm.host_id > ?
			  AND NOT (
			    (
			      -- If the policy has no include_any labels, all hosts match this part.
			      NOT EXISTS (
			        SELECT 1 FROM policy_labels pl
			        WHERE pl.policy_id = pm.policy_id AND pl.exclude = 0 AND pl.require_all = 0
			      )
			      -- If the policy has include_any labels, the host must be in at least one of them.
			      OR EXISTS (
			        SELECT 1 FROM policy_labels pl
			        JOIN label_membership lm ON lm.label_id = pl.label_id AND lm.host_id = pm.host_id
			        WHERE pl.policy_id = pm.policy_id AND pl.exclude = 0 AND pl.require_all = 0
			      )
			    )
			    -- If the policy has include_all labels, the host must be in all of them.
			    AND (
			      NOT EXISTS (
			        SELECT 1 FROM policy_labels pl
			        WHERE pl.policy_id = pm.policy_id AND pl.exclude = 0 AND pl.require_all = 1
			      )
			      OR (
			        SELECT COUNT(*) FROM policy_labels pl
			        WHERE pl.policy_id = pm.policy_id AND pl.exclude = 0 AND pl.require_all = 1
			      ) = (
			        SELECT COUNT(*) FROM policy_labels pl
			        JOIN label_membership lm ON lm.label_id = pl.label_id AND lm.host_id = pm.host_id
			        WHERE pl.policy_id = pm.policy_id AND pl.exclude = 0 AND pl.require_all = 1
			      )
			    )
			    -- If the policy has exclude_any labels, the host must not be in any of them.
			    AND NOT EXISTS (
			      SELECT 1 FROM policy_labels pl
			      JOIN label_membership lm ON lm.label_id = pl.label_id AND lm.host_id = pm.host_id
			      WHERE pl.policy_id = pm.policy_id AND pl.exclude = 1 AND pl.require_all = 0
			    )
			    -- If the policy has exclude_all labels, the host must not be in all of them.
			    AND (
			      NOT EXISTS (
			        SELECT 1 FROM policy_labels pl
			        WHERE pl.policy_id = pm.policy_id AND pl.exclude = 1 AND pl.require_all = 1
			      )
			      OR (
			        SELECT COUNT(*) FROM policy_labels pl
			        WHERE pl.policy_id = pm.policy_id AND pl.exclude = 1 AND pl.require_all = 1
			      ) > (
			        SELECT COUNT(*) FROM policy_labels pl
			        JOIN label_membership lm ON lm.label_id = pl.label_id AND lm.host_id = pm.host_id
			        WHERE pl.policy_id = pm.policy_id AND pl.exclude = 1 AND pl.require_all = 1
			      )
			    )
			  )
			ORDER BY pm.host_id ASC
			LIMIT ?`, policyID, afterLabelHostID, policyMembershipDeleteBatchSize)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "select batch of hosts to cleanup policy membership for labels")
		}
		if len(batchHostIDs) == 0 {
			break
		}

		if err := deletePolicyMembershipBatch(ctx, dbWriter, policyID, batchHostIDs, true, logger); err != nil {
			return ctxerr.Wrap(ctx, err, "batch cleanup policy membership for labels")
		}
		afterLabelHostID = batchHostIDs[len(batchHostIDs)-1]
	}

	return nil
}

// cleanupPolicyMembership is similar to cleanupPolicyMembershipOnPolicyUpdate but without the platform constraints.
// Used when we want to remove all policy membership.
func cleanupPolicyMembershipForPolicy(
	ctx context.Context,
	queryerContext sqlx.QueryerContext,
	dbWriter *sqlx.DB,
	policyID uint,
	logger *slog.Logger,
) error {
	// Page through policy_membership using (policy_id, host_id) as a cursor. Selecting and deleting one
	// batch at a time means we never load all host IDs into memory at once, and each DELETE holds
	// its row-locks for an extremely short period of time.
	var afterHostID uint
	for {
		var batchHostIDs []uint
		// Join order is pinned: the optimizer otherwise leads with hosts (range scan +
		// filesort), making each batch O(#hosts) rather than O(batch size).
		err := sqlx.SelectContext(ctx, queryerContext, &batchHostIDs, `
			SELECT pm.host_id
			FROM policy_membership pm
			STRAIGHT_JOIN hosts h ON pm.host_id = h.id
			WHERE pm.policy_id = ? AND pm.host_id > ?
			ORDER BY pm.host_id ASC
			LIMIT ?`, policyID, afterHostID, policyMembershipDeleteBatchSize)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "select batch of hosts for policy membership cleanup")
		}
		if len(batchHostIDs) == 0 {
			break
		}

		if err := deletePolicyMembershipBatch(ctx, dbWriter, policyID, batchHostIDs, true, logger); err != nil {
			return ctxerr.Wrap(ctx, err, "batch cleanup policy membership")
		}
		afterHostID = batchHostIDs[len(batchHostIDs)-1]
	}
	// Clean up orphaned memberships (host_id refs to deleted hosts, not covered by INNER JOIN above)
	if err := cleanupOrphanedPolicyMembership(ctx, dbWriter, policyID, logger); err != nil {
		return ctxerr.Wrap(ctx, err, "cleanup orphaned policy membership")
	}

	return nil
}

// cleanupOrphanedPolicyMembership deletes the policy's membership rows whose host no longer exists. Deleting a host
// already deletes its rows, so there is usually nothing to do. The non-locking read uses the same db as the
// delete, because a lagging replica could report a newly created host as missing.
func cleanupOrphanedPolicyMembership(ctx context.Context, dbWriter *sqlx.DB, policyID uint, logger *slog.Logger) error {
	var afterHostID uint
	for {
		var batchHostIDs []uint
		err := sqlx.SelectContext(ctx, dbWriter, &batchHostIDs, `
			SELECT pm.host_id
			FROM policy_membership pm
			LEFT JOIN hosts h ON pm.host_id = h.id
			WHERE pm.policy_id = ? AND pm.host_id > ? AND h.id IS NULL
			ORDER BY pm.host_id ASC
			LIMIT ?`, policyID, afterHostID, policyMembershipDeleteBatchSize)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "select batch of orphaned policy membership")
		}
		if len(batchHostIDs) == 0 {
			return nil
		}

		// The hosts no longer exist, so there are no host_issues to recompute.
		if err := deletePolicyMembershipBatch(ctx, dbWriter, policyID, batchHostIDs, false, logger); err != nil {
			return ctxerr.Wrap(ctx, err, "batch delete orphaned policy membership")
		}
		afterHostID = batchHostIDs[len(batchHostIDs)-1]
	}
}

// deletePolicyMembershipBatch deletes the policy's membership rows of the given hosts and, if requested, recomputes the
// hosts' failing policy counts. Each step retries on its own, so that a deadlock in the recompute can't skip hosts
// whose membership was already deleted.
func deletePolicyMembershipBatch(
	ctx context.Context, dbWriter *sqlx.DB, policyID uint, hostIDs []uint, recomputeHostIssues bool, logger *slog.Logger,
) error {
	stmt, args, err := sqlx.In(`DELETE FROM policy_membership WHERE policy_id = ? AND host_id IN (?)`, policyID, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building batch delete for policy membership")
	}
	// Retry each step to avoid deadlocks with policy result ingestion.
	if err := common_mysql.WithRetryTxx(ctx, dbWriter, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, stmt, args...)
		return err
	}, logger); err != nil {
		return ctxerr.Wrap(ctx, err, "batch delete policy membership")
	}
	if recomputeHostIssues {
		if err := common_mysql.WithRetryTxx(ctx, dbWriter, func(tx sqlx.ExtContext) error {
			return updateHostIssuesFailingPolicies(ctx, tx, hostIDs)
		}, logger); err != nil {
			return ctxerr.Wrap(ctx, err, "recompute host issues after policy membership delete")
		}
	}
	return nil
}

// CleanupPolicyMembership deletes the host's membership from policies that
// have been updated recently if those hosts don't meet the policy's criteria
// anymore (e.g. if the policy's platforms have been updated from "any" - the
// empty string - to "windows", this would delete that policy's membership rows
// for any non-windows host).
func (ds *Datastore) CleanupPolicyMembership(ctx context.Context, now time.Time) error {
	const (
		recentlyUpdatedPoliciesInterval = 24 * time.Hour

		// Using `p.created_at < p.updated.at` to ignore newly created. Policies with a pending
		// cleanup are left to CleanupPendingPolicyMembership.
		updatedPoliciesStmt = `
			SELECT
				p.id,
				p.platforms
			FROM
				policies p
			WHERE
				p.updated_at >= DATE_SUB(?, INTERVAL ? SECOND) AND
				p.created_at < p.updated_at AND
				` + policyHasNoPendingMembershipCleanup
	)

	var pols []*fleet.Policy
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &pols, updatedPoliciesStmt, now, int(recentlyUpdatedPoliciesInterval.Seconds())); err != nil {
		return ctxerr.Wrap(ctx, err, "select recently updated policies")
	}

	for _, pol := range pols {
		if err := cleanupPolicyMembershipOnPolicyUpdate(ctx, ds.reader(ctx), ds.writer(ctx), pol.ID, pol.Platform, ds.logger); err != nil {
			return ctxerr.Wrapf(ctx, err, "delete outdated hosts membership for policy: %d; platforms: %v", pol.ID, pol.Platform)
		}
	}
	return nil
}

// CleanupPendingPolicyMembership deletes the policies marked for deletion (see markPoliciesForDeletion) and runs the
// membership cleanups requested by policy changes (see requestPolicyMembershipCleanup), until none are left. A policy
// whose cleanup or deletion fails is retried on the next run, and doesn't stop the others.
func (ds *Datastore) CleanupPendingPolicyMembership(ctx context.Context) error {
	// The primary, because the schedule is triggered right after a request commits, which a lagging replica may not show yet.
	db := ds.writer(ctx)
	failed := make(map[uint]struct{})
	failedDeletions := make(map[uint]struct{})
	fullyCleaned := make(map[uint]struct{})
	var errs []error
	for {
		if err := ctx.Err(); err != nil {
			errs = append(errs, ctxerr.Wrap(ctx, err, "cleanup pending policy membership"))
			return errors.Join(errs...)
		}

		deleted, err := ds.deletePoliciesPendingDeletion(ctx, failedDeletions)
		if err != nil {
			errs = append(errs, err)
		}

		var pendingIDs []uint
		if err := sqlx.SelectContext(ctx, db, &pendingIDs, `
			SELECT id FROM policies
			WHERE (needs_full_membership_cleanup = 1 OR needs_partial_membership_cleanup = 1) AND pending_deletion = 0
			ORDER BY id`,
		); err != nil {
			errs = append(errs, ctxerr.Wrap(ctx, err, "select policies with pending membership cleanup"))
			return errors.Join(errs...)
		}

		// Passes repeat so requests made during one don't wait for the next run.
		cleaned := deleted
		for _, id := range pendingIDs {
			if _, ok := failed[id]; ok {
				continue
			}
			cleaned++

			// Read right before the cleanup, so it uses the policy's current scope even if it changed earlier in this pass.
			var p struct {
				ID                uint   `db:"id"`
				Platforms         string `db:"platforms"`
				RemoveAll         bool   `db:"needs_full_membership_cleanup"`
				Generation        uint   `db:"membership_cleanup_generation"`
				PartialGeneration uint   `db:"partial_membership_cleanup_generation"`
			}
			err := sqlx.GetContext(ctx, db, &p, `
				SELECT id, platforms, needs_full_membership_cleanup, membership_cleanup_generation, partial_membership_cleanup_generation
				FROM policies
				WHERE id = ? AND (needs_full_membership_cleanup = 1 OR needs_partial_membership_cleanup = 1) AND pending_deletion = 0`, id)
			if errors.Is(err, sql.ErrNoRows) {
				continue // deleted, or a run on another server already cleaned it
			}
			switch {
			case err != nil:
				err = ctxerr.Wrap(ctx, err, "select policy with pending membership cleanup")
			case p.RemoveAll:
				err = cleanupPolicyMembershipForPolicy(ctx, db, db, p.ID, ds.logger)
			default:
				err = cleanupPolicyMembershipOnPolicyUpdate(ctx, db, db, p.ID, p.Platforms, ds.logger)
			}
			if err == nil {
				// A full cleanup also covers a pending partial one. A request made during this cleanup changed the
				// generation, so its flags stay set and the next pass runs it, since this cleanup may have already
				// passed hosts that reported results afterwards. The full flag clears if every request since the read
				// was partial. Requests from older servers count as full.
				_, err = db.ExecContext(ctx, `
					UPDATE policies
					SET needs_full_membership_cleanup = IF(
							membership_cleanup_generation - ? = partial_membership_cleanup_generation - ?, 0, needs_full_membership_cleanup),
						needs_partial_membership_cleanup = IF(membership_cleanup_generation = ?, 0, needs_partial_membership_cleanup),
						updated_at = updated_at
					WHERE id = ?`, p.Generation, p.PartialGeneration, p.Generation, p.ID)
			}
			if err != nil {
				// Skip a failed policy for the rest of this run, so it doesn't stop the others or repeat every pass, but
				// remember its error for the run's result. Its flags stay set, so the next run retries it.
				failed[id] = struct{}{}
				errs = append(errs, ctxerr.Wrapf(ctx, err, "cleanup pending membership for policy %d", id))
				continue
			}
			// The results left by a partial cleanup are still valid, so their counts come back now instead of at the next
			// hourly aggregation. A full cleanup leaves none, and counts of zero would read as "0 hosts" instead of not yet
			// run. It writes nothing while a newer request keeps the flags set, and a failure only leaves the counts to the
			// aggregation. A partial cleanup that follows a full one in this run skips the refresh too.
			if p.RemoveAll {
				fullyCleaned[p.ID] = struct{}{}
			} else if _, ok := fullyCleaned[p.ID]; !ok {
				if err := ds.refreshPolicyCounts(ctx, p.ID); err != nil {
					ds.logger.ErrorContext(ctx, "refresh policy counts after membership cleanup", "policy_id", p.ID, "err", err)
				}
			}
		}
		if cleaned == 0 {
			return errors.Join(errs...)
		}
	}
}

// deletePoliciesPendingDeletion deletes the policies marked for deletion and returns how many it tried to delete. A
// policy whose deletion fails is added to failed and skipped by later calls; it stays marked, so the next run retries it.
func (ds *Datastore) deletePoliciesPendingDeletion(ctx context.Context, failed map[uint]struct{}) (int, error) {
	var pending []struct {
		ID     uint  `db:"id"`
		TeamID *uint `db:"team_id"`
	}
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &pending,
		`SELECT id, team_id FROM policies WHERE pending_deletion = 1 ORDER BY id`); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "select policies pending deletion")
	}

	var tried int
	var errs []error
	for _, p := range pending {
		if _, ok := failed[p.ID]; ok {
			continue
		}
		tried++
		if err := ds.deletePolicy(ctx, p.ID, p.TeamID); err != nil {
			failed[p.ID] = struct{}{}
			errs = append(errs, ctxerr.Wrapf(ctx, err, "delete policy %d pending deletion", p.ID))
		}
	}
	return tried, errors.Join(errs...)
}

// PolicyViolationDays is a structure used for aggregate counts of policy violation days.
type PolicyViolationDays struct {
	// FailingHostCount is an aggregate count of actual policy violations days. One actual policy
	// violation day is added for each policy that a host is failing at the time of the count.
	FailingHostCount uint `json:"failing_host_count" db:"failing_host_count"`
	// TotalHostCount is an aggregate count of possible policy violations days. One possible policy
	// violation day is added for each policy that a host is a member of at the time of the count.
	TotalHostCount uint `json:"total_host_count" db:"total_host_count"`
}

func (ds *Datastore) IncrementPolicyViolationDays(ctx context.Context) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return incrementViolationDaysDB(ctx, tx)
	})
}

func (ds *Datastore) IsPolicyFailing(ctx context.Context, policyID, hostID uint) (bool, error) {
	var passes *bool
	err := sqlx.GetContext(ctx, ds.reader(ctx), &passes, `
		SELECT passes
		FROM policy_membership
		WHERE policy_id = ? AND host_id = ?
	`, policyID, hostID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		return false, ctxerr.Wrap(ctx, err, "get policy membership")
	}

	if passes == nil || !*passes {
		return true, nil
	}

	// Policy is passing
	return false, nil
}

func (ds *Datastore) IncreasePolicyAutomationIteration(ctx context.Context, policyID uint) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO policy_automation_iterations (policy_id, iteration) VALUES (?,1)
			ON DUPLICATE KEY UPDATE iteration = iteration + 1;
		`, policyID)
		return err
	})
}

func (ds *Datastore) FilterWebhooksAndTicketsPolicies(ctx context.Context, policyIDs []uint) ([]fleet.PolicyIDAndTeam, error) {
	if len(policyIDs) == 0 {
		return nil, nil
	}
	query, args, err := sqlx.In(`SELECT id, team_id FROM policies WHERE id IN (?) AND webhooks_and_tickets_enabled = 1`, policyIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build webhooks and tickets policies query")
	}
	var policies []fleet.PolicyIDAndTeam
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &policies, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "filter webhooks and tickets policies")
	}
	return policies, nil
}

func (ds *Datastore) WebhooksAndTicketsByPolicyName(ctx context.Context, teamID *uint, names []string) (map[string]bool, error) {
	if len(names) == 0 {
		return nil, nil
	}
	stmt, args := `SELECT name, webhooks_and_tickets_enabled FROM policies WHERE team_id IS NULL AND name IN (?) AND pending_deletion = 0`, []any{names}
	if teamID != nil {
		stmt, args = `SELECT name, webhooks_and_tickets_enabled FROM policies WHERE team_id = ? AND name IN (?) AND pending_deletion = 0`,
			[]any{*teamID, names}
	}
	query, args, err := sqlx.In(stmt, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build webhooks and tickets by policy name query")
	}
	var rows []struct {
		Name    string `db:"name"`
		Enabled bool   `db:"webhooks_and_tickets_enabled"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get webhooks and tickets by policy name")
	}
	byName := make(map[string]bool, len(rows))
	for _, r := range rows {
		byName[r.Name] = r.Enabled
	}
	return byName, nil
}

func (ds *Datastore) WebhooksAndTicketsByPatchPolicySlug(ctx context.Context, teamID uint, slugs []string) (map[string]bool, error) {
	if len(slugs) == 0 {
		return nil, nil
	}
	// The same app-to-title lookup spec apply uses to match a patch policy.
	query, args, err := sqlx.In(`SELECT fma.slug, p.webhooks_and_tickets_enabled
		FROM policies p
		JOIN software_installers si ON si.title_id = p.patch_software_title_id AND si.global_or_team_id = p.team_id
		JOIN fleet_maintained_apps fma ON fma.id = si.fleet_maintained_app_id
		WHERE p.team_id = ? AND p.type = ? AND fma.slug IN (?)`, teamID, fleet.PolicyTypePatch, slugs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build webhooks and tickets by patch policy slug query")
	}
	var rows []struct {
		Slug    string `db:"slug"`
		Enabled bool   `db:"webhooks_and_tickets_enabled"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get webhooks and tickets by patch policy slug")
	}
	bySlug := make(map[string]bool, len(rows))
	for _, r := range rows {
		bySlug[r.Slug] = r.Enabled
	}
	return bySlug, nil
}

// OutdatedAutomationBatch returns a batch of hosts that had a failing policy.
func (ds *Datastore) OutdatedAutomationBatch(ctx context.Context) ([]fleet.PolicyFailure, error) {
	var failures []fleet.PolicyFailure
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		failures = failures[:0] // In case of retry (from withRetryTxx) empty the list of failures.
		var hostIDs []uint

		rows, err := tx.QueryContext(ctx, `
			SELECT ai.policy_id, pm.host_id, h.hostname, h.computer_name
				FROM policy_automation_iterations ai
				JOIN policy_membership pm ON pm.policy_id = ai.policy_id
					AND (pm.automation_iteration < ai.iteration
						   OR pm.automation_iteration IS NULL)
				JOIN hosts h ON pm.host_id = h.id
				WHERE NOT pm.passes
				LIMIT 1000
				FOR UPDATE;
		`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f fleet.PolicyFailure
			if err := rows.Scan(&f.PolicyID, &f.Host.ID, &f.Host.Hostname, &f.Host.DisplayName); err != nil {
				return err
			}
			failures = append(failures, f)
			hostIDs = append(hostIDs, f.Host.ID)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(hostIDs) == 0 {
			return nil
		}
		query := `
			UPDATE policy_membership pm SET pm.automation_iteration = (
				SELECT ai.iteration
				FROM policy_automation_iterations ai
				WHERE pm.policy_id = ai.policy_id
		   ) WHERE pm.host_id IN (?);`
		query, args, err := sqlx.In(query, hostIDs)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, query, args...)
		return err
	})
	if err != nil {
		return nil, err
	}
	return failures, nil
}

func incrementViolationDaysDB(ctx context.Context, tx sqlx.ExtContext) error {
	const (
		statsID        = 0
		globalStats    = true
		statsType      = aggregatedStatsTypePolicyViolationsDays
		updateInterval = 24 * time.Hour
	)

	var prevFailing uint
	var prevTotal uint
	var shouldIncrement bool

	// get current count of policy violation days from `aggregated_stats``
	selectStmt := `
		SELECT
			json_value,
			created_at,
			updated_at
		FROM
			aggregated_stats
		WHERE
			id = ? AND global_stats = ? AND type = ?`
	dest := struct {
		CreatedAt time.Time       `json:"created_at" db:"created_at"`
		UpdatedAt time.Time       `json:"updated_at" db:"updated_at"`
		StatsJSON json.RawMessage `json:"json_value" db:"json_value"`
	}{}

	err := sqlx.GetContext(ctx, tx, &dest, selectStmt, statsID, globalStats, statsType)
	switch {
	case err == sql.ErrNoRows:
		// no previous counts exists so initialize counts as zero and proceed to increment
		prevFailing = 0
		prevTotal = 0
		shouldIncrement = true
	case err != nil:
		return ctxerr.Wrap(ctx, err, "selecting policy violation days aggregated stats")
	default:
		// increment previous counts if interval has elapsed
		var prevStats PolicyViolationDays
		if err := json.Unmarshal(dest.StatsJSON, &prevStats); err != nil {
			return ctxerr.Wrap(ctx, err, "unmarshal policy violation counts")
		}
		prevFailing = prevStats.FailingHostCount
		prevTotal = prevStats.TotalHostCount
		shouldIncrement = time.Now().After(dest.UpdatedAt.Add(updateInterval))
	}

	if !shouldIncrement {
		return nil
	}

	// increment count of policy violation days by total number of failing records from
	// `policy_membership`
	var newCounts PolicyViolationDays
	if err := sqlx.GetContext(ctx, tx, &newCounts, `
		 SELECT	(select count(*) from policy_membership where passes=0) as failing_host_count,
	   		(select count(*) from policy_membership) as total_host_count`,
	); err != nil {
		return ctxerr.Wrap(ctx, err, "count policy violation days")
	}
	newCounts.FailingHostCount = prevFailing + newCounts.FailingHostCount
	newCounts.TotalHostCount = prevTotal + newCounts.TotalHostCount
	statsJSON, err := json.Marshal(newCounts)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "marshal policy violation counts")
	}

	// upsert `aggregated_stats` with new count
	upsertStmt := `
		INSERT INTO
			aggregated_stats (id, global_stats, type, json_value)
		VALUES (?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			json_value = VALUES(json_value)`
	if _, err := tx.ExecContext(ctx, upsertStmt, statsID, globalStats, statsType, statsJSON); err != nil {
		return ctxerr.Wrap(ctx, err, "update policy violation days aggregated stats")
	}

	return nil
}

func (ds *Datastore) InitializePolicyViolationDays(ctx context.Context) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return initializePolicyViolationDaysDB(ctx, tx)
	})
}

func initializePolicyViolationDaysDB(ctx context.Context, tx sqlx.ExtContext) error {
	const (
		statsID     = 0
		globalStats = true
		statsType   = aggregatedStatsTypePolicyViolationsDays
	)

	statsJSON, err := json.Marshal(PolicyViolationDays{})
	if err != nil {
		return ctxerr.Wrap(ctx, err, "marshal policy violation counts")
	}

	stmt := `
		INSERT INTO
			aggregated_stats (id, global_stats, type, json_value)
		VALUES (?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			json_value = VALUES(json_value),
			created_at = CURRENT_TIMESTAMP`
	if _, err := tx.ExecContext(ctx, stmt, statsID, globalStats, statsType, statsJSON); err != nil {
		return ctxerr.Wrap(ctx, err, "initialize policy violation days aggregated stats")
	}

	return nil
}

func amountPolicyViolationDaysDB(ctx context.Context, tx sqlx.QueryerContext) (int, int, error) {
	const (
		statsID     = 0
		globalStats = true
		statsType   = aggregatedStatsTypePolicyViolationsDays
	)
	var statsJSON json.RawMessage
	if err := sqlx.GetContext(ctx, tx, &statsJSON, `
		SELECT
			json_value
		FROM
			aggregated_stats
		WHERE
			id = ? AND global_stats = ? AND type = ?
	`, statsID, globalStats, statsType); err != nil {
		return 0, 0, err
	}

	var counts PolicyViolationDays
	if err := json.Unmarshal(statsJSON, &counts); err != nil {
		return 0, 0, ctxerr.Wrap(ctx, err, "unmarshal policy violation counts")
	}

	return int(counts.FailingHostCount), int(counts.TotalHostCount), nil //nolint:gosec // dismiss G115
}

func (ds *Datastore) UpdateHostPolicyCounts(ctx context.Context) error {
	// NOTE these queries are duplicated in the below migration.  Updates
	// to these queries should be reflected there as well.
	// https://github.com/fleetdm/fleet/blob/main/server/datastore/mysql/migrations/tables/20231215122713_InsertPolicyStatsData.go#L12
	// This implementation should be functionally equivalent to the migration.

	// Update Counts for Inherited Global Policies for each Team
	// The original implementation that used INSERT ... SELECT (SELECT COUNT(*)) ... caused performance issues.
	// Given 50 global policies, 10 teams, and 10,000 hosts per team, the INSERT query took 30-60 seconds to complete.
	// Since it was an INSERT query, it blocked other hosts from updating their policy results in policy_membership.

	// Now, we separate the INSERT from the SELECT, since SELECT by itself does not block other hosts from updating their policy results.
	// In addition, we process one global policy at a time, which reduces the time to complete the SELECT query to <2 seconds, and limits the memory usage.
	// We are not using a transaction to reduce locks. This means that INSERT may fail if the policy was deleted by a parallel process.
	// Also, the INSERT may overwrite a clearing of the stats. This is acceptable, since these are very rare cases. We log and proceed in that case.

	db := ds.writer(ctx)

	// Inherited policies are only relevant for teams, so we check whether we have teams
	var hasTeams bool
	err := sqlx.GetContext(ctx, db, &hasTeams, `SELECT 1 FROM teams`)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// No teams, so no inherited policies
			hasTeams = false
		} else {
			return ctxerr.Wrap(ctx, err, "count teams")
		}
	}

	if hasTeams {
		globalPolicies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "list global policies")
		}
		for _, policy := range globalPolicies {
			if err := ds.updateInheritedGlobalPolicyCounts(ctx, db, policy.ID); err != nil {
				return err
			}
		}
	}

	return updatePolicyCounts(ctx, db, nil)
}

// policyHasNoPendingMembershipCleanup leaves a policy's counts alone until its requested membership
// cleanup is done, or the policy is deleted, so they aren't rebuilt from results that are about to be deleted.
const policyHasNoPendingMembershipCleanup = `p.needs_full_membership_cleanup = 0 AND p.needs_partial_membership_cleanup = 0 AND
	p.pending_deletion = 0`

// updateInheritedGlobalPolicyCounts refreshes the per-team ("inherited") and "No team"
// policy_stats rows of one global policy.
func (ds *Datastore) updateInheritedGlobalPolicyCounts(ctx context.Context, db sqlx.ExtContext, policyID uint) error {
	type policyStat struct {
		PolicyID         uint `db:"policy_id"`
		Generation       uint `db:"generation"`
		InheritedTeamID  uint `db:"inherited_team_id"`
		PassingHostCount uint `db:"passing_host_count"`
		FailingHostCount uint `db:"failing_host_count"`
	}
	var policyStats []policyStat
	selectStmt := `SELECT
		p.id as policy_id,
		p.membership_cleanup_generation AS generation,
		t.id AS inherited_team_id,
		(
			SELECT COUNT(*)
			FROM policy_membership pm
			INNER JOIN hosts h ON pm.host_id = h.id
			WHERE pm.policy_id = p.id AND pm.passes = true AND h.team_id = t.id
		) AS passing_host_count,
		(
			SELECT COUNT(*)
			FROM policy_membership pm
			INNER JOIN hosts h ON pm.host_id = h.id
			WHERE pm.policy_id = p.id AND pm.passes = false AND h.team_id = t.id
		) AS failing_host_count
	FROM policies p
	CROSS JOIN teams t
	WHERE p.team_id IS NULL AND p.id = ? AND ` + policyHasNoPendingMembershipCleanup + `
	GROUP BY t.id, p.id`
	err := sqlx.SelectContext(ctx, db, &policyStats, selectStmt, policyID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// Policy or team was deleted by a parallel process. We proceed.
			ds.logger.ErrorContext(ctx,
				"policy not found for inherited global policies. Was policy or fleet(s) deleted?", "policy_id", policyID,
			)
			return nil
		}
		return ctxerr.Wrap(ctx, err, "select policy counts for inherited global policies")
	}

	noTeamStmt := `SELECT
		p.id as policy_id,
		p.membership_cleanup_generation AS generation,
		0 AS inherited_team_id, -- 0 means "No team"
		(
			SELECT COUNT(*)
			FROM policy_membership pm
			INNER JOIN hosts h ON pm.host_id = h.id
			WHERE pm.policy_id = p.id AND pm.passes = true AND h.team_id IS NULL
		) AS passing_host_count,
		(
			SELECT COUNT(*)
			FROM policy_membership pm
			INNER JOIN hosts h ON pm.host_id = h.id
			WHERE pm.policy_id = p.id AND pm.passes = false AND h.team_id IS NULL
		) AS failing_host_count
	FROM policies p
	WHERE p.team_id IS NULL AND p.id = ? AND ` + policyHasNoPendingMembershipCleanup
	var noTeamPolicyStats []policyStat
	err = sqlx.SelectContext(ctx, db, &noTeamPolicyStats, noTeamStmt, policyID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// Policy was deleted by a parallel process. We proceed.
			ds.logger.ErrorContext(ctx,
				"'Unassigned' policy not found for inherited global policies. Was policy deleted?", "policy_id", policyID,
			)
			return nil
		}
		return ctxerr.Wrap(ctx, err, "select policy counts for inherited global policies for 'no team' policies")
	}
	policyStats = append(policyStats, noTeamPolicyStats...)
	if len(policyStats) == 0 {
		return nil
	}

	// Joining policies skips writing counts when a cleanup was requested after the SELECTs above, since every request
	// changes the generation, even one whose cleanup already finished.
	insertStmt := `INSERT INTO policy_stats (policy_id, inherited_team_id, passing_host_count, failing_host_count)
	SELECT p.id, v.inherited_team_id, v.passing_host_count, v.failing_host_count
	FROM (VALUES %s) AS v (policy_id, generation, inherited_team_id, passing_host_count, failing_host_count)
	JOIN policies p ON p.id = v.policy_id AND p.membership_cleanup_generation = v.generation
	ON DUPLICATE KEY UPDATE
		updated_at = NOW(),
		passing_host_count = VALUES(passing_host_count),
		failing_host_count = VALUES(failing_host_count)`
	rows := make([]string, 0, len(policyStats))
	args := make([]any, 0, len(policyStats)*5)
	for _, ps := range policyStats {
		rows = append(rows, "ROW(?, ?, ?, ?, ?)")
		args = append(args, ps.PolicyID, ps.Generation, ps.InheritedTeamID, ps.PassingHostCount, ps.FailingHostCount)
	}
	_, err = db.ExecContext(ctx, fmt.Sprintf(insertStmt, strings.Join(rows, ",")), args...)
	if err != nil {
		// INSERT may fail due to rare race conditions. We log and proceed.
		ds.logger.ErrorContext(ctx,
			"insert policy stats for inherited global policies. Was policy deleted?", "policy_id", policyID, "err", err,
		)
	}
	return nil
}

// updatePolicyCounts refreshes the overall (inherited_team_id NULL) policy_stats row of
// every policy, or of just one when policyID is set. Cost is linear in the number of
// policies covered.
func updatePolicyCounts(ctx context.Context, db sqlx.ExtContext, policyID *uint) error {
	type policyStat struct {
		PolicyID         uint `db:"policy_id"`
		Generation       uint `db:"generation"`
		PassingHostCount uint `db:"passing_host_count"`
		FailingHostCount uint `db:"failing_host_count"`
	}

	// Counting via INSERT ... SELECT would take shared next-key locks on every scanned
	// policy_membership row (REPEATABLE READ), stalling all policy result writes for the
	// whole statement. A plain SELECT is a lock-free consistent read.
	selectStmt := `
		SELECT
			p.id AS policy_id,
			p.membership_cleanup_generation AS generation,
			COALESCE(SUM(IF(pm.passes IS NULL, 0, pm.passes = 1)), 0) AS passing_host_count,
			COALESCE(SUM(IF(pm.passes IS NULL, 0, pm.passes = 0)), 0) AS failing_host_count
		FROM policies p
		LEFT JOIN policy_membership pm ON p.id = pm.policy_id
		WHERE ` + policyHasNoPendingMembershipCleanup + ` %s
		GROUP BY p.id`
	var (
		where string
		args  []any
	)
	if policyID != nil {
		where = "AND p.id = ?"
		args = append(args, *policyID)
	}
	var stats []policyStat
	if err := sqlx.SelectContext(ctx, db, &stats, fmt.Sprintf(selectStmt, where), args...); err != nil {
		return ctxerr.Wrap(ctx, err, "select host policy counts for global and team policies")
	}

	// Joining policies skips any policy deleted since the SELECT, which would otherwise
	// fail the whole batch on the policy_stats foreign key, and any with a cleanup requested since,
	// which changed its generation even if that cleanup already finished.
	const upsertStmt = `
		INSERT INTO policy_stats (policy_id, inherited_team_id, passing_host_count, failing_host_count)
		SELECT p.id, NULL, -- using NULL to represent global scope
			v.passing_host_count, v.failing_host_count
		FROM (VALUES %s) AS v (policy_id, generation, passing_host_count, failing_host_count)
		JOIN policies p ON p.id = v.policy_id AND p.membership_cleanup_generation = v.generation
		ON DUPLICATE KEY UPDATE
			updated_at = NOW(),
			passing_host_count = VALUES(passing_host_count),
			failing_host_count = VALUES(failing_host_count)`
	for batch := range slices.Chunk(stats, 1000) {
		rows := make([]string, 0, len(batch))
		args := make([]any, 0, len(batch)*4)
		for _, s := range batch {
			rows = append(rows, "ROW(?, ?, ?, ?)")
			args = append(args, s.PolicyID, s.Generation, s.PassingHostCount, s.FailingHostCount)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(upsertStmt, strings.Join(rows, ",")), args...); err != nil {
			return ctxerr.Wrap(ctx, err, "update host policy counts for global and team policies")
		}
	}
	return nil
}

// refreshPolicyCounts recomputes policy_stats for a single policy so its counts reflect
// the current policy_membership rows without waiting for the hourly cron.
func (ds *Datastore) refreshPolicyCounts(ctx context.Context, policyID uint) error {
	db := ds.writer(ctx)
	var isGlobal bool
	if err := sqlx.GetContext(ctx, db, &isGlobal, `SELECT team_id IS NULL FROM policies WHERE id = ?`, policyID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return ctxerr.Wrap(ctx, err, "load policy scope for count refresh")
	}
	if isGlobal {
		if err := ds.updateInheritedGlobalPolicyCounts(ctx, db, policyID); err != nil {
			return err
		}
	}
	return updatePolicyCounts(ctx, db, &policyID)
}

func (ds *Datastore) GetCalendarPolicies(ctx context.Context, teamID uint) ([]fleet.PolicyCalendarData, error) {
	query := `SELECT id, name FROM policies WHERE team_id = ? AND calendar_events_enabled;`
	var policies []fleet.PolicyCalendarData
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &policies, query, teamID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get calendar policies")
	}
	return policies, nil
}

func (ds *Datastore) GetPoliciesForConditionalAccess(ctx context.Context, teamID uint, platform string) ([]uint, error) {
	query := `SELECT id FROM policies WHERE team_id = ? AND conditional_access_enabled AND (platforms LIKE CONCAT('%', ?, '%') OR platforms = '');`
	var policyIDs []uint
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &policyIDs, query, teamID, platform)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get policies for conditional access")
	}
	return policyIDs, nil
}

func (ds *Datastore) GetPoliciesWithAssociatedInstaller(ctx context.Context, teamID uint, policyIDs []uint) ([]fleet.PolicySoftwareInstallerData, error) {
	if len(policyIDs) == 0 {
		return nil, nil
	}
	query := `SELECT id, software_installer_id, continuous_automations_enabled,
		patch_when_closed OR notify_before_patching OR patch_deadline AS override_pre_install_query
		FROM policies WHERE team_id = ? AND software_installer_id IS NOT NULL AND id IN (?);`
	query, args, err := sqlx.In(query, teamID, policyIDs)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "build sqlx.In for get policies with associated installer")
	}
	var policies []fleet.PolicySoftwareInstallerData
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &policies, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get policies with associated installer")
	}
	return policies, nil
}

func (ds *Datastore) GetPoliciesWithAssociatedVPP(ctx context.Context, teamID uint, policyIDs []uint) ([]fleet.PolicyVPPData, error) {
	if len(policyIDs) == 0 {
		return nil, nil
	}
	query := `SELECT p.id, vat.adam_id, vat.platform, p.continuous_automations_enabled FROM policies p JOIN vpp_apps_teams vat ON vat.id = p.vpp_apps_teams_id WHERE p.team_id = ? AND p.id IN (?);`
	query, args, err := sqlx.In(query, teamID, policyIDs)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "build sqlx.In for get policies with associated installer")
	}
	var policies []fleet.PolicyVPPData
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &policies, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get policies with associated installer")
	}
	return policies, nil
}

func (ds *Datastore) GetPoliciesWithAssociatedProfile(ctx context.Context, teamID uint, policyIDs []uint) ([]fleet.PolicyProfileData, error) {
	if len(policyIDs) == 0 {
		return nil, nil
	}
	query := `SELECT p.id AS policy_id, p.name AS policy_name,
       COALESCE(p.resend_apple_profile_uuid, p.resend_windows_profile_uuid) AS profile_uuid,
       COALESCE(macp.name, mwcp.name) AS profile_name
FROM policies p
LEFT JOIN mdm_apple_configuration_profiles macp ON macp.profile_uuid = p.resend_apple_profile_uuid
LEFT JOIN mdm_windows_configuration_profiles mwcp ON mwcp.profile_uuid = p.resend_windows_profile_uuid
WHERE p.team_id = ? AND (p.resend_apple_profile_uuid IS NOT NULL OR p.resend_windows_profile_uuid IS NOT NULL) AND p.id IN (?)`
	query, args, err := sqlx.In(query, teamID, policyIDs)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "build sqlx.In for get policies with associated profile")
	}
	var policies []fleet.PolicyProfileData
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &policies, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get policies with associated profile")
	}
	return policies, nil
}

func (ds *Datastore) GetPoliciesWithAssociatedScript(ctx context.Context, teamID uint, policyIDs []uint) ([]fleet.PolicyScriptData, error) {
	if len(policyIDs) == 0 {
		return nil, nil
	}
	query := `SELECT id, script_id, continuous_automations_enabled FROM policies WHERE team_id = ? AND script_id IS NOT NULL AND id IN (?);`
	query, args, err := sqlx.In(query, teamID, policyIDs)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "build sqlx.In for get policies with associated script")
	}
	var policies []fleet.PolicyScriptData
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &policies, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get policies with associated script")
	}
	return policies, nil
}

func (ds *Datastore) GetTeamHostsPolicyMemberships(
	ctx context.Context,
	domain string,
	teamID uint,
	policyIDs []uint,
	hostID *uint,
) ([]fleet.HostPolicyMembershipData, error) {
	query := `
	SELECT
		COALESCE(sh.email, '') AS email,
		COALESCE(pm.passing, 1) AS passing,
		COALESCE(pm.failing_policy_ids, '') AS failing_policy_ids,
		h.id AS host_id,
		COALESCE(hdn.display_name, '') AS host_display_name,
		h.hardware_serial AS host_hardware_serial
	FROM hosts h
	LEFT JOIN (
		SELECT host_id, 0 AS passing, GROUP_CONCAT(policy_id) AS failing_policy_ids
		FROM policy_membership
		WHERE policy_id IN (?) AND passes = 0
		GROUP BY host_id
	) pm ON h.id = pm.host_id
	LEFT JOIN (
		SELECT host_id, email
		FROM (
			SELECT
				he.host_id,
				he.email,
				ROW_NUMBER() OVER (
					PARTITION BY he.host_id
					ORDER BY
						CASE
							WHEN he.source IN (?, ?, ?) THEN 1  -- IdP sources (mdm_idp_accounts, idp, entra_join) have priority 1
							WHEN he.source = ? THEN 2         -- Google Chrome profiles have priority 2
							ELSE 3                             -- Other sources have lower priority
						END,
						he.email  -- alphabetical tiebreaker within same priority
				) AS rn
			FROM host_emails he
			JOIN hosts h_email ON he.host_id = h_email.id
			WHERE he.email LIKE CONCAT('%@', ?) AND h_email.team_id = ?
		) ranked_emails
		WHERE rn = 1
	) sh ON h.id = sh.host_id
	LEFT JOIN host_display_names hdn ON h.id = hdn.host_id
	LEFT JOIN host_calendar_events hce ON h.id = hce.host_id
	WHERE h.team_id = ? AND ((pm.passing IS NOT NULL AND NOT pm.passing) OR (COALESCE(pm.passing, 1) AND hce.host_id IS NOT NULL))
`

	query, args, err := sqlx.In(query,
		policyIDs,
		fleet.DeviceMappingMDMIdpAccounts, fleet.DeviceMappingIDP, fleet.DeviceMappingEntraJoin, // IdP sources
		fleet.DeviceMappingGoogleChromeProfiles, // Chrome profiles
		domain, teamID,                          // domain and team_id for WHERE clause
		teamID) // h.team_id in main WHERE
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "build select get team hosts policy memberships query")
	}
	if hostID != nil {
		query += ` AND h.id = ?`
		args = append(args, *hostID)
	}
	var hosts []fleet.HostPolicyMembershipData
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing policies")
	}

	return hosts, nil
}

// getPoliciesBySoftwareTitleIDs returns the policies that are associated with a set of software titles.
//
// Takes a uint teamID (and not a *uint) because it should only be used when querying team and "No team"
// policies ("All teams" cannot be associated to packages/VPP-apps).
func (ds *Datastore) getPoliciesBySoftwareTitleIDs(
	ctx context.Context,
	softwareTitleIDs []uint,
	teamID uint,
) ([]fleet.AutomaticInstallPolicy, error) {
	if len(softwareTitleIDs) == 0 {
		return nil, nil
	}

	baseQuery := `
	SELECT
		p.id AS id,
		p.name AS name,
		COALESCE(si.title_id, va.title_id) AS software_title_id,
		p.software_installer_id AS software_installer_id,
		p.vpp_apps_teams_id AS vpp_apps_teams_id,
		p.type AS type
	FROM policies p
	LEFT JOIN software_installers si ON p.software_installer_id = si.id
	LEFT JOIN vpp_apps_teams vat ON p.vpp_apps_teams_id = vat.id
	LEFT JOIN vpp_apps va ON va.adam_id = vat.adam_id AND va.platform = vat.platform
	WHERE (va.title_id IN (?) OR si.title_id IN (?)) AND p.team_id = ?
`

	batchSize := 32000 // see https://github.com/fleetdm/fleet/issues/26753 on the math behind this number
	var policies []fleet.AutomaticInstallPolicy
	err := common_mysql.BatchProcessSimple(softwareTitleIDs, batchSize, func(softwareTitleIDsToProcess []uint) error {
		query, args, err := sqlx.In(baseQuery, softwareTitleIDsToProcess, softwareTitleIDsToProcess, teamID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build select get policies by software id query")
		}

		var policyBatch []fleet.AutomaticInstallPolicy
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &policyBatch, query, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "get policies by software installer id")
		}

		policies = append(policies, policyBatch...)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return policies, nil
}

func (ds *Datastore) getPatchPolicyInstaller(ctx context.Context, teamID uint, titleID uint) (*fleet.SoftwareInstaller, error) {
	installer, err := ds.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, &teamID, titleID, false)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting software installer")
	}
	if installer.FleetMaintainedAppID == nil {
		return nil, ctxerr.Wrap(ctx, &fleet.BadRequestError{
			Message: fmt.Sprintf("Software installer for Fleet maintained app with title ID %d does not exist for fleet ID %d", titleID, teamID),
		})
	}
	return installer, nil
}

func (ds *Datastore) GetPatchPolicy(ctx context.Context, teamID *uint, titleID uint) (*fleet.PatchPolicyData, error) {
	query := `SELECT id, name, patch_when_closed, notify_before_patching, patch_deadline, continuous_automations_enabled, software_installer_id FROM policies WHERE team_id = ? AND patch_software_title_id = ? AND type = ?`
	var policy fleet.PatchPolicyData

	err := sqlx.GetContext(ctx, ds.reader(ctx), &policy, query, ptr.ValOrZero(teamID), titleID, fleet.PolicyTypePatch)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("PatchPolicy"), "get patch policy")
		}
		return nil, ctxerr.Wrap(ctx, err, "get patch policy")
	}

	// Set force_patch to true if no other option is enabled
	if policy.SoftwareInstallerID != nil && !policy.PatchWhenClosed && !policy.NotifyBeforePatching && !policy.PatchDeadline {
		policy.ForcePatch = true
	}

	return &policy, nil
}

// patchPolicySourceStmt pairs each patch policy with the installer its query is
// generated from: the title's first-added active Fleet-maintained app installer,
// the one getPatchPolicyInstaller picks.
const patchPolicySourceStmt = `
SELECT
	p.id AS policy_id,
	p.query AS policy_query,
	si.platform,
	si.version,
	si.patch_query,
	COALESCE(st.name, '') AS software_title,
	COALESCE(st.bundle_identifier, '') AS bundle_identifier
FROM
	policies p
	JOIN software_installers si ON si.id = (
		SELECT MIN(si2.id) FROM software_installers si2
		WHERE si2.global_or_team_id = p.team_id AND si2.title_id = p.patch_software_title_id AND si2.is_active = 1
	) AND si.fleet_maintained_app_id IS NOT NULL
	JOIN software_titles st ON st.id = si.title_id
WHERE
	p.type = ?`

type patchPolicySource struct {
	PolicyID         uint   `db:"policy_id"`
	PolicyQuery      string `db:"policy_query"`
	Platform         string `db:"platform"`
	Version          string `db:"version"`
	PatchQuery       string `db:"patch_query"`
	SoftwareTitle    string `db:"software_title"`
	BundleIdentifier string `db:"bundle_identifier"`
}

// generateQuery passes only the fields GenerateFromInstaller reads. If it starts
// reading another one, add it here, or every sync rewrites the policy and clears
// its results.
func (s patchPolicySource) generateQuery() (string, error) {
	generated, err := patch_policy.GenerateFromInstaller(patch_policy.PolicyData{}, &fleet.SoftwareInstaller{
		Platform:         s.Platform,
		Version:          s.Version,
		PatchQuery:       s.PatchQuery,
		SoftwareTitle:    s.SoftwareTitle,
		BundleIdentifier: s.BundleIdentifier,
	})
	if err != nil {
		return "", err
	}
	return generated.Query, nil
}

func (ds *Datastore) SyncPatchPolicyQueries(ctx context.Context) error {
	var sources []patchPolicySource
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &sources, patchPolicySourceStmt, fleet.PolicyTypePatch); err != nil {
		return ctxerr.Wrap(ctx, err, "listing patch policies with their installers")
	}

	// The read above may be stale; syncPatchPolicyQuery checks again under a lock.
	var errs []error
	for _, src := range sources {
		if ctx.Err() != nil {
			errs = append(errs, ctxerr.Wrap(ctx, ctx.Err(), "syncing patch policy queries"))
			break
		}
		query, err := src.generateQuery()
		if err != nil {
			errs = append(errs, ctxerr.Wrapf(ctx, err, "generating patch policy %d query", src.PolicyID))
			continue
		}
		if query == src.PolicyQuery {
			continue
		}
		if err := ds.syncPatchPolicyQuery(ctx, src.PolicyID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// syncPatchPolicyQuery regenerates a patch policy's query from its title's active
// installer. A changed query clears the policy's results, as editing a policy's
// query does; an unchanged one keeps them.
func (ds *Datastore) syncPatchPolicyQuery(ctx context.Context, policyID uint) error {
	var (
		changed bool
		src     patchPolicySource
		query   string
	)
	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		changed = false

		err := sqlx.GetContext(ctx, tx, &src, patchPolicySourceStmt+` AND p.id = ? FOR UPDATE OF p`, fleet.PolicyTypePatch, policyID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return nil
		case err != nil:
			return ctxerr.Wrap(ctx, err, "getting patch policy with its installer")
		}

		query, err = src.generateQuery()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "generating patch policy query")
		}
		// Compared here, not in SQL: the column's case-insensitive collation would
		// call a case-only fix unchanged.
		if query == src.PolicyQuery {
			return nil
		}

		if _, err := tx.ExecContext(ctx, `UPDATE policies SET query = ? WHERE id = ?`, query, policyID); err != nil {
			return ctxerr.Wrap(ctx, err, "updating patch policy query")
		}
		if err := resetPolicyAutomationAttempts(ctx, tx, policyID); err != nil {
			return ctxerr.Wrap(ctx, err, "reset patch policy automation attempts")
		}
		changed = true
		return requestPolicyMembershipCleanup(ctx, tx, policyID, true, true)
	}); err != nil {
		return ctxerr.Wrapf(ctx, err, "syncing patch policy %d query", policyID)
	}
	if changed {
		ds.logger.InfoContext(ctx, "regenerated patch policy query, requested cleanup of its results",
			"policy_id", policyID, "software_title", src.SoftwareTitle, "old_query", src.PolicyQuery, "new_query", query)
	}
	return nil
}

// policiesSoftwareAutomationClause is the predicate behind the automation_type=software
// filter, shared so the usage statistic can't drift from it. Requires the policies table
// to be aliased as `p`.
const policiesSoftwareAutomationClause = `(p.software_installer_id IS NOT NULL OR p.vpp_apps_teams_id IS NOT NULL)`

func (ds *Datastore) createAutomationClause(ctx context.Context, automationType fleet.PolicyAutomationType, teamID uint) (string, []any, error) {
	switch automationType {
	case fleet.PolicyAutomationTypeOther:
		// Only the fleet's own policies, as when this filter read the fleet's policy_ids.
		return " AND p.team_id = ? AND p.webhooks_and_tickets_enabled = 1", []any{teamID}, nil
	case fleet.PolicyAutomationTypeSoftware:
		return " AND " + policiesSoftwareAutomationClause, nil, nil
	case fleet.PolicyAutomationTypePatch:
		return " AND p.type = 'patch'", nil, nil
	case fleet.PolicyAutomationTypeScripts:
		return " AND p.script_id IS NOT NULL", nil, nil
	case fleet.PolicyAutomationTypeCalendar:
		return " AND p.calendar_events_enabled = true", nil, nil
	case fleet.PolicyAutomationTypeConditionalAccess:
		return " AND p.conditional_access_enabled = true", nil, nil
	case fleet.PolicyAutomationTypeProfiles:
		return " AND (p.resend_apple_profile_uuid IS NOT NULL OR p.resend_windows_profile_uuid IS NOT NULL)", nil, nil
	}
	return "", nil, nil
}
