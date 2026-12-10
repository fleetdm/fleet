package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/jmoiron/sqlx"
)

var labelsAllowedOrderKeys = common_mysql.OrderKeyAllowlist{
	"id":                    "l.id",
	"created_at":            "l.created_at",
	"updated_at":            "l.updated_at",
	"name":                  "l.name",
	"description":           "l.description",
	"query":                 "l.query",
	"platform":              "l.platform",
	"label_type":            "l.label_type",
	"label_membership_type": "l.label_membership_type",
	"author_id":             "l.author_id",
	"criteria":              "l.criteria",
	"fleet_id":              "l.team_id",

	// dependent on include_host_counts being set on request
	// (checked on transport layer).
	"host_count": "host_count",
}

func (ds *Datastore) ApplyLabelSpecs(ctx context.Context, specs []*fleet.LabelSpec) (err error) {
	return ds.ApplyLabelSpecsWithAuthor(ctx, specs, nil)
}

func (ds *Datastore) SetAsideLabels(ctx context.Context, notOnTeamID *uint, labelsToMove []fleet.LabelToMove, user fleet.User) error {
	if len(labelsToMove) == 0 {
		return nil
	}
	names := make([]string, 0, len(labelsToMove))
	fromFleetIDs := make(map[string][]uint, len(labelsToMove))
	for _, l := range labelsToMove {
		if _, ok := fromFleetIDs[l.Name]; !ok {
			names = append(names, l.Name)
		}
		fromFleetIDs[l.Name] = append(fromFleetIDs[l.Name], ptr.ValOrZero(l.FromFleetID))
	}

	// Helper function to check if user has a write role on a specific team
	hasWriteRoleOnTeam := func(teamID uint) bool {
		for _, team := range user.Teams {
			if team.ID == teamID &&
				(team.Role == fleet.RoleAdmin ||
					team.Role == fleet.RoleMaintainer ||
					team.Role == fleet.RoleTechnician ||
					team.Role == fleet.RoleGitOps) {
				return true
			}
		}
		return false
	}

	// Helper function to check if user has a global write role (admin, maintainer, or gitops)
	hasGlobalWriteRole := func() bool {
		if user.GlobalRole == nil {
			return false
		}
		return *user.GlobalRole == fleet.RoleAdmin ||
			*user.GlobalRole == fleet.RoleMaintainer ||
			*user.GlobalRole == fleet.RoleTechnician ||
			*user.GlobalRole == fleet.RoleGitOps
	}

	if !hasGlobalWriteRole() && (notOnTeamID == nil || !hasWriteRoleOnTeam(*notOnTeamID)) {
		return ctxerr.New(ctx, "you cannot edit labels on the specified fleet")
	}

	type existingLabel struct {
		ID       uint   `db:"id"`
		Name     string `db:"name"`
		AuthorID *uint  `db:"author_id"`
		TeamID   *uint  `db:"team_id"`
	}

	// Fleets can share names, so only labels on the other side of the global/fleet boundary block the apply. A
	// fleet's own labels and other fleets' labels are left alone.
	stmt := `SELECT id, name, author_id, team_id FROM labels WHERE name IN (?) AND label_type != ? AND team_id IS NOT NULL`
	if notOnTeamID != nil {
		stmt = `SELECT id, name, author_id, team_id FROM labels WHERE name IN (?) AND label_type != ? AND team_id IS NULL`
	}
	stmt, args, err := sqlx.In(stmt, names, uint(fleet.LabelTypeBuiltIn))
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build labels query")
	}

	var labels []existingLabel
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &labels, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "query existing labels")
	}

	// Names with nothing to set aside are skipped rather than rejected, since an earlier apply may already have set
	// the label aside.

	if notOnTeamID == nil {
		for _, label := range labels {
			// A fleet that isn't moving the name keeps its label, and a global label can't share its name.
			if !slices.Contains(fromFleetIDs[label.Name], ptr.ValOrZero(label.TeamID)) {
				return ctxerr.Wrap(ctx, &fleet.ConflictError{Message: fleet.LabelNameInUseByFleetsErrMsg})
			}
		}
	}

	errCannotSetAside := ctxerr.New(ctx, "one or more specified labels to set aside do not exist or cannot be set aside")

	// Helper function to check if user has a write role on any team
	hasWriteRoleAnywhere := func() bool {
		for _, team := range user.Teams {
			if team.Role == fleet.RoleAdmin ||
				team.Role == fleet.RoleMaintainer ||
				team.Role == fleet.RoleTechnician ||
				team.Role == fleet.RoleGitOps {
				return true
			}
		}
		return false
	}

	for _, label := range labels {
		if label.TeamID == nil { // Global label
			if hasGlobalWriteRole() {
				continue
			}

			if hasWriteRoleAnywhere() && label.AuthorID != nil && *label.AuthorID == user.ID {
				continue
			}

			// User doesn't have permission to set aside this global label
			return errCannotSetAside
		}

		if hasGlobalWriteRole() || hasWriteRoleOnTeam(*label.TeamID) {
			continue
		}

		// User doesn't have permission to set aside this team label
		return errCannotSetAside
	}

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		for _, label := range labels {
			setAsideName := fleet.SetAsideLabelName(label.Name, label.TeamID)
			// The unique index only covers the label's own scope.
			if err := checkLabelNameAcrossScopesTx(ctx, tx, setAsideName, label.TeamID); err != nil {
				return ctxerr.Wrap(ctx, err, "set aside label")
			}
			if _, err := tx.ExecContext(ctx, `UPDATE labels SET name = ? WHERE id = ?`, setAsideName, label.ID); err != nil {
				return ctxerr.Wrap(ctx, err, "rename labels to set aside")
			}
		}
		return nil
	})
}

func (ds *Datastore) ApplyLabelSpecsWithAuthor(ctx context.Context, specs []*fleet.LabelSpec, authorID *uint) (err error) {
	// First, get existing labels to detect platform changes
	labelNames := make([]string, 0, len(specs))
	for _, s := range specs {
		if s.Name != "" {
			labelNames = append(labelNames, s.Name)
		}
	}

	type existingLabel struct {
		ID        uint            `db:"id"`
		Name      string          `db:"name"`
		Platform  string          `db:"platform"`
		TeamID    *uint           `db:"team_id"`
		LabelType fleet.LabelType `db:"label_type"`
	}
	// NOTE: Thie assumes the caller has verified that label specs are all writable by the user, either for authorship
	// or team affiliation. We'll catch cases where a user is attempting to move a label's name between the global level
	// and a fleet (which should've been cleaned up by SetAsideLabels).

	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Built per attempt, so a retry doesn't reuse rows read by the failed one.
		existingLabels := make(map[labelScopeKey]existingLabel, len(specs))

		// TODO: do we want to allow on duplicate updating label_membership_type
		// or should that always be immutable?
		// are we ok depending solely on the caller to ensure that field
		// is not changed?

		if len(labelNames) > 0 {
			stmt := `SELECT id, name, platform, team_id, label_type FROM labels WHERE name IN (?)`
			stmt, args, err := sqlx.In(stmt, labelNames)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build existing labels query")
			}

			var labels []existingLabel
			if err := sqlx.SelectContext(ctx, tx, &labels, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "query existing labels")
			}

			for _, label := range labels {
				existingLabels[newLabelScopeKey(label.Name, label.TeamID)] = label
			}

			for _, spec := range specs {
				if spec.LabelType == fleet.LabelTypeBuiltIn {
					return ctxerr.Errorf(ctx, "cannot modify or add built-in label '%s'", spec.Name)
				}
				globalLabel, hasGlobal := existingLabels[newLabelScopeKey(spec.Name, nil)]
				// The lookup above and the unique index the upsert keys on both inherit
				// the case-insensitive collation of labels.name, so even a spec merely
				// named as a case variant of a built-in resolves to that built-in row.
				if hasGlobal && globalLabel.LabelType == fleet.LabelTypeBuiltIn {
					return ctxerr.Errorf(ctx, "cannot modify built-in label '%s'", globalLabel.Name)
				}
				// Checked in SQL rather than against the rows above: the column's collation also ignores trailing
				// spaces and accents, which Go map keys can't reproduce.
				if err := checkLabelNameAcrossScopesTx(ctx, tx, spec.Name, spec.TeamID); err != nil {
					return err
				}
			}
		}

		sql := `
		INSERT INTO labels (
			name,
			description,
			query,
			platform,
			label_type,
			label_membership_type,
			criteria,
			author_id,
			team_id
		) VALUES ( ?, ?, ?, ?, ?, ?, ?, ?, ? )
		ON DUPLICATE KEY UPDATE
			name = VALUES(name),
			description = VALUES(description),
			query = VALUES(query),
			platform = VALUES(platform),
			label_type = VALUES(label_type),
			label_membership_type = VALUES(label_membership_type),
			criteria = VALUES(criteria)
		`

		prepTx, ok := tx.(sqlx.PreparerContext)
		if !ok {
			return ctxerr.New(ctx, "tx in ApplyLabelSpecs is not a sqlx.PreparerContext")
		}
		stmt, err := prepTx.PrepareContext(ctx, sql)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "prepare ApplyLabelSpecs insert")
		}
		defer stmt.Close()

		for _, s := range specs {
			if s.Name == "" {
				return ctxerr.New(ctx, "label name must not be empty")
			}
			insertLabelResult, err := stmt.ExecContext(ctx, s.Name, s.Description, s.Query, s.Platform, s.LabelType, s.LabelMembershipType, s.HostVitalsCriteria, authorID, s.TeamID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "exec ApplyLabelSpecs insert")
			}

			// Check if this is an existing label and platform changed -> clean up memberships if needed
			if existing, ok := existingLabels[newLabelScopeKey(s.Name, s.TeamID)]; ok && existing.Platform != s.Platform {
				// When a label's platform changes, we delete all existing memberships.
				// This ensures a clean slate - the label's query will be re-evaluated
				// by Fleet's label execution system, and only hosts matching the new
				// platform will be added back. This is simpler than trying to selectively
				// remove hosts and handles all edge cases consistently.
				cleanupSQL := `DELETE FROM label_membership WHERE label_id = ?`
				_, err = tx.ExecContext(ctx, cleanupSQL, existing.ID)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "cleanup label membership for platform change")
				}
			}

			if s.LabelType == fleet.LabelTypeBuiltIn ||
				s.LabelMembershipType != fleet.LabelMembershipTypeManual {
				// No need to update membership
				continue
			}

			if s.Hosts == nil {
				// hosts key was omitted — preserve existing membership
				continue
			}

			// For manual labels, we need the label ID to update membership
			var labelID uint
			if existing, ok := existingLabels[newLabelScopeKey(s.Name, s.TeamID)]; ok {
				// Use the existing label ID
				labelID = existing.ID
			} else {
				// New label - fetch the ID we just created
				id, err := insertLabelResult.LastInsertId()
				if err != nil {
					return ctxerr.Wrap(ctx, err, "get new label ID for manual membership")
				}
				labelID = uint(id) //nolint:gosec
			}

			sql = `
DELETE FROM label_membership WHERE label_id = ?
`
			_, err = tx.ExecContext(ctx, sql, labelID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "clear membership for ID")
			}

			// A blank identifier would match every host with an empty serial or UUID (whitespace-only
			// ones too, since these columns use PAD SPACE collations).
			hostIdentifiers := slices.DeleteFunc(slices.Clone(s.Hosts), func(ident string) bool {
				return strings.TrimSpace(ident) == ""
			})
			if len(hostIdentifiers) == 0 {
				continue
			}

			intRegex := regexp.MustCompile(`^[0-9]+$`)
			// Split hostnames into batches to avoid parameter limit in MySQL.
			for _, hostIdentifiersBatch := range batchHostnames(hostIdentifiers) {
				var stringIdents []string
				// Start with 0 so id IN (?) always has at least one element.
				// id = 0 never matches any real host.
				intIdents := []uint64{0}

				for _, s := range hostIdentifiersBatch {
					stringIdents = append(stringIdents, s)
					// Use strconv to check if it's a valid integer
					if intRegex.MatchString(s) {
						n, _ := strconv.ParseUint(s, 10, 64)
						intIdents = append(intIdents, n)
					}
				}

				hostsFilterClause := `(hardware_serial IN (?) OR uuid IN (?) OR id IN (?))`

				if s.TeamID != nil {
					// Team labels can only be applied to hosts on that team.
					serialNumbers := stringIdents
					uuids := stringIdents
					hostIDs := intIdents
					if err := checkHostIdentifiersInTeam(ctx, tx,
						*s.TeamID,
						hostsFilterClause,
						[]any{
							serialNumbers,
							uuids,
							hostIDs,
						},
					); err != nil {
						return ctxerr.Wrap(ctx, err, "check host identifiers in team")
					}
				}

				// Use ignore because duplicate hostnames could appear in
				// different batches and would result in duplicate key errors.
				sql = fmt.Sprintf(
					`INSERT IGNORE INTO label_membership (label_id, host_id) (SELECT DISTINCT ?, id FROM hosts WHERE %s)`,
					hostsFilterClause,
				)
				sql, args, err := sqlx.In(sql, labelID, stringIdents, stringIdents, intIdents)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "build membership IN statement")
				}
				_, err = tx.ExecContext(ctx, sql, args...)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "execute membership INSERT")
				}
			}
		}

		return nil
	})

	return ctxerr.Wrap(ctx, err, "ApplyLabelSpecs transaction")
}

var errLabelMismatchHostTeam = errors.New("supplied hosts are on a different fleet than the label")

func checkHostIdentifiersInTeam(
	ctx context.Context,
	tx sqlx.QueryerContext,
	teamID uint,
	andFilter string,
	args []any,
) error {
	hostTeamCheckSql, args, err := sqlx.In(
		`SELECT COUNT(id) FROM hosts WHERE (team_id != ? OR team_id IS NULL) AND `+andFilter,
		append([]any{teamID}, args...)...,
	)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build host identifiers team membership check IN statement")
	}
	var hostCountOnWrongTeam int
	if err := tx.QueryRowxContext(ctx, hostTeamCheckSql, args...).Scan(&hostCountOnWrongTeam); err != nil {
		return ctxerr.Wrap(ctx, err, "execute host identifiers team membership check query")
	}
	if hostCountOnWrongTeam > 0 {
		return ctxerr.Wrap(ctx, errLabelMismatchHostTeam)
	}
	return nil
}

func batchHostnames(hostnames []string) [][]string {
	// Split hostnames into batches so that they can all be inserted without
	// overflowing the MySQL max number of parameters (somewhere around 65,000
	// but not well documented). Algorithm from
	// https://github.com/golang/go/wiki/SliceTricks#batching-with-minimal-allocation
	//
	// WARNING: This is used in ApplyLabelSpecsWithAuthor and the batch sizes have to be small
	// enough to allow for three copies each hostname list in the query. The batch size is 15_000
	// because 60_001 binding arguments is less than the maximum of 65,535.

	const batchSize = 15_000 // Large, but well under the undocumented limit
	batches := make([][]string, 0, (len(hostnames)+batchSize-1)/batchSize)

	for batchSize < len(hostnames) {
		hostnames, batches = hostnames[batchSize:], append(batches, hostnames[0:batchSize:batchSize])
	}
	batches = append(batches, hostnames)
	return batches
}

// replaceLabelMembershipTx replaces the manual membership of the given label
// with exactly hostIDs.
func replaceLabelMembershipTx(ctx context.Context, tx sqlx.ExtContext, label fleet.Label, hostIDs []uint) error {
	// delete all label membership
	if _, err := tx.ExecContext(ctx, `DELETE FROM label_membership WHERE label_id = ?`, label.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear membership for ID")
	}

	return insertLabelMembershipTx(ctx, tx, label, hostIDs)
}

func insertLabelMembershipTx(ctx context.Context, tx sqlx.ExtContext, label fleet.Label, hostIDs []uint) error {
	return common_mysql.BatchProcessSimple(hostIDs, hostIDsFanoutBatchSize, func(batch []uint) error {
		if label.TeamID != nil {
			// Team labels can only be applied to hosts on that team.
			if err := checkHostIdentifiersInTeam(ctx, tx, *label.TeamID, `id IN (?)`, []any{batch}); err != nil {
				return ctxerr.Wrap(ctx, err, "check host IDs in team")
			}
		}

		args := make([]any, 0, len(batch)*2)
		for _, hostID := range batch {
			args = append(args, label.ID, hostID)
		}
		// Use ignore because the caller's host IDs may contain duplicates.
		stmt := `INSERT IGNORE INTO label_membership (label_id, host_id) VALUES ` +
			strings.TrimSuffix(strings.Repeat("(?, ?),", len(batch)), ",")
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "execute membership INSERT")
		}
		return nil
	})
}

// Update label membership for a host vitals label.
func (ds *Datastore) UpdateLabelMembershipByHostCriteria(ctx context.Context, hvl fleet.HostVitalsLabel) (*fleet.Label, []uint, error) {
	// Get the label data.
	label := hvl.GetLabel()

	// If the label isn't a host vitals label, bail out.
	if label.LabelMembershipType != fleet.LabelMembershipTypeHostVitals {
		return nil, nil, ctxerr.New(ctx, "label is not a host vitals label")
	}

	// Get the query and value params for the host vitals label.
	query, queryVals, err := hvl.CalculateHostVitalsQuery()
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "calculating host vitals query")
	}
	if query == "" {
		return nil, nil, ctxerr.New(ctx, "label query is empty after calculating host vitals query")
	}

	labelSelect := fmt.Sprintf("%d as label_id, hosts.id as host_id", label.ID)
	labelQuery := fmt.Sprintf(query, labelSelect, "hosts")
	if label.TeamID != nil {
		labelQuery = fmt.Sprintf(query, labelSelect, fmt.Sprintf("hosts JOIN (SELECT %d team_id) label_team ON label_team.team_id = hosts.team_id", *label.TeamID))
	}

	// changedHostIDs collects the hosts whose membership VALUE actually
	// changes in this run (added or removed), computed from the same
	// candidate query the INSERT/DELETE below use, inside the same
	// transaction. The config ETag invalidation decorator uses these to
	// invalidate exactly the affected hosts: this method runs from a
	// 5-minute cron for every host-vitals label, so invalidating all
	// members (or the whole deployment) every run would churn the ETag
	// optimization into permanent cold.
	var changedHostIDs []uint
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		changedHostIDs = changedHostIDs[:0]

		// Hosts that will be ADDED: candidates not currently members.
		var added []uint
		sql := fmt.Sprintf(`SELECT candidate.host_id FROM (%s) as candidate WHERE NOT EXISTS (SELECT 1 FROM label_membership lm WHERE lm.label_id = %d AND lm.host_id = candidate.host_id)`, labelQuery, label.ID)
		if err := sqlx.SelectContext(ctx, tx, &added, sql, queryVals...); err != nil {
			return ctxerr.Wrap(ctx, err, "select hosts to add to membership")
		}

		// Hosts that will be REMOVED: current members no longer matching.
		var removed []uint
		sql = fmt.Sprintf(`SELECT host_id FROM label_membership WHERE label_id = %d AND NOT EXISTS (SELECT 1 FROM (%s) as candidate WHERE candidate.host_id = label_membership.host_id)`, label.ID, labelQuery)
		if err := sqlx.SelectContext(ctx, tx, &removed, sql, queryVals...); err != nil {
			return ctxerr.Wrap(ctx, err, "select hosts to remove from membership")
		}
		changedHostIDs = append(append(changedHostIDs, added...), removed...)

		// Insert new label membership based on the label query.
		sql = fmt.Sprintf(`INSERT INTO label_membership (label_id, host_id) SELECT candidate.label_id, candidate.host_id FROM (%s) as candidate ON DUPLICATE KEY UPDATE host_id = label_membership.host_id`, labelQuery)
		_, err := tx.ExecContext(ctx, sql, queryVals...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "execute membership INSERT")
		}

		// Remove any existing label membership for the label that is not in the new query.
		sql = fmt.Sprintf(`DELETE FROM label_membership WHERE label_id = %d AND NOT EXISTS (SELECT 1 FROM (%s) as candidate WHERE candidate.host_id = label_membership.host_id)`, label.ID, labelQuery)
		_, err = tx.ExecContext(ctx, sql, queryVals...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "execute membership DELETE")
		}

		// Get the new number of members.
		sql = `SELECT COUNT(*) FROM label_membership WHERE label_id = ?`
		var count int
		if err := sqlx.GetContext(ctx, tx, &count, sql, label.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "get label membership count")
		}
		label.HostCount = count
		return nil
	})
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "UpdateLabelMembershipByHostCriteria transaction")
	}

	return label, changedHostIDs, err
}

func (ds *Datastore) GetLabelSpecs(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
	var specs []*fleet.LabelSpec
	// Get basic specs
	query, params, err := applyLabelTeamFilter(`SELECT id, name, description, query, platform,
       label_type, label_membership_type, criteria, team_id
		FROM labels l`, filter)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query for getting label specs")
	}
	// Normally, we want to show all available labels for e.g. applying to a resource, but for specs it's
	// better to show only the labels on a given team when a filter is applied. Doing this query hack rather
	// than editing the applyLabelTeamFilter implementation to avoid adding a flag that's only set here.
	if filter.TeamID != nil && *filter.TeamID > 0 {
		query += " AND l.team_id IS NOT NULL"
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &specs, query, params...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get labels")
	}

	for _, spec := range specs {
		if spec.LabelType != fleet.LabelTypeBuiltIn &&
			spec.LabelMembershipType == fleet.LabelMembershipTypeManual {
			if err := ds.getLabelHostIDs(ctx, spec, filter); err != nil {
				return nil, err
			}
		}
	}

	return specs, nil
}

func (ds *Datastore) GetLabelSpec(ctx context.Context, filter fleet.TeamFilter, name string) (*fleet.LabelSpec, error) {
	var specs []*fleet.LabelSpec
	query, params, err := applyLabelTeamFilter(`
SELECT l.id, l.name, l.description, l.query, l.platform, l.label_type, l.label_membership_type, l.criteria, l.team_id
FROM labels l
WHERE l.name = ?`, filter, name)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query for getting label spec")
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &specs, query, params...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get label")
	}
	if len(specs) == 0 {
		return nil, ctxerr.Wrap(ctx, notFound("Label").WithName(name))
	}
	if len(specs) > 1 {
		return nil, ctxerr.Wrap(ctx, fleet.NewAmbiguousLabelNameError(name))
	}

	spec := specs[0]
	if spec.LabelType != fleet.LabelTypeBuiltIn &&
		spec.LabelMembershipType == fleet.LabelMembershipTypeManual {
		err := ds.getLabelHostIDs(ctx, spec, filter)
		if err != nil {
			return nil, err
		}
	}

	return spec, nil
}

func (ds *Datastore) getLabelHostIDs(ctx context.Context, label *fleet.LabelSpec, filter fleet.TeamFilter) error {
	// Global roles (including gitops, which needs the full list to round-trip
	// specs) see every member; team-scoped users must not learn about host IDs
	// outside their teams. filter.TeamID scopes which labels are returned, not
	// which hosts are visible, so it is left out of the host filter.
	hostFilter := "TRUE"
	if filter.User == nil || !filter.User.HasAnyGlobalRole() {
		hostFilter = ds.whereFilterHostsByTeams(
			fleet.TeamFilter{User: filter.User, IncludeObserver: filter.IncludeObserver}, "h",
		)
	}
	sql := fmt.Sprintf(`
		SELECT h.id
		FROM hosts h
		JOIN label_membership lm ON lm.host_id = h.id
		WHERE lm.label_id = ? AND %s
	`, hostFilter)
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &label.Hosts, sql, label.ID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get hostnames for label")
	}
	return nil
}

// NewLabel creates a new fleet.Label
func (ds *Datastore) NewLabel(ctx context.Context, label *fleet.Label, opts ...fleet.OptionalArg) (*fleet.Label, error) {
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return insertLabelTx(ctx, tx, label)
	})
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC().Truncate(time.Second)
	label.CreatedAt = now
	label.UpdatedAt = now
	return label, nil
}

func (ds *Datastore) NewManualLabel(
	ctx context.Context, label *fleet.Label, hostIDs []uint, teamFilter fleet.TeamFilter,
) (*fleet.Label, []uint, error) {
	var (
		created        *fleet.LabelWithTeamName
		createdHostIDs []uint
	)
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if err := insertLabelTx(ctx, tx, label); err != nil {
			return err
		}
		if err := insertLabelMembershipTx(ctx, tx, *label, hostIDs); err != nil {
			return err
		}

		var err error
		created, createdHostIDs, err = ds.labelDB(ctx, label.ID, teamFilter, tx)
		return ctxerr.Wrap(ctx, err, "get label after create")
	})
	if err != nil {
		return nil, nil, err
	}

	return created.GetLabel(), createdHostIDs, nil
}

// insertLabelTx inserts the label and sets its ID.
func insertLabelTx(ctx context.Context, tx sqlx.ExtContext, label *fleet.Label) error {
	if err := checkLabelNameAcrossScopesTx(ctx, tx, label.Name, label.TeamID); err != nil {
		return err
	}
	result, err := tx.ExecContext(
		ctx,
		`
	INSERT INTO labels (
		name,
		description,
		query,
		criteria,
		platform,
		label_type,
		label_membership_type,
		author_id,
		team_id
	) VALUES ( ?, ?, ?, ?, ?, ?, ?, ?, ? )
	`,
		label.Name,
		label.Description,
		label.Query,
		label.HostVitalsCriteria,
		label.Platform,
		label.LabelType,
		label.LabelMembershipType,
		label.AuthorID,
		label.TeamID,
	)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "inserting label")
	}
	id, _ := result.LastInsertId()
	label.ID = uint(id) //nolint:gosec // dismiss G115
	return nil
}

func (ds *Datastore) SaveLabel(ctx context.Context, label *fleet.Label, hostIDs []uint, teamFilter fleet.TeamFilter) (*fleet.LabelWithTeamName, []uint, error) {
	var (
		saved        *fleet.LabelWithTeamName
		savedHostIDs []uint
	)
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// The fleet is read from the row, not the argument, so a partial label can't make the check match itself.
		var teamID *uint
		if err := sqlx.GetContext(ctx, tx, &teamID, `SELECT team_id FROM labels WHERE id = ?`, label.ID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrap(ctx, notFound("Label").WithID(label.ID))
			}
			return ctxerr.Wrap(ctx, err, "get label fleet")
		}
		if err := checkLabelNameAcrossScopesTx(ctx, tx, label.Name, teamID); err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, `UPDATE labels SET name = ?, description = ? WHERE id = ?`, label.Name, label.Description, label.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "saving label")
		}

		// Update the label name in mdm_configuration_profile_labels
		if _, err := tx.ExecContext(ctx, `UPDATE mdm_configuration_profile_labels SET label_name = ? WHERE label_id = ?`, label.Name, label.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "updating mdm configuration profile label")
		}

		// A nil hostIDs means the caller did not request a membership change.
		if hostIDs != nil {
			if err := replaceLabelMembershipTx(ctx, tx, *label, hostIDs); err != nil {
				return err
			}
		}

		var err error
		saved, savedHostIDs, err = ds.labelDB(ctx, label.ID, teamFilter, tx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get label after save")
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	return saved, savedHostIDs, nil
}

// DeleteLabel deletes a fleet.Label
func (ds *Datastore) DeleteLabel(ctx context.Context, labelID uint) error {
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var name string
		// Locked so that of two concurrent deletes of a label, only one succeeds.
		if err := sqlx.GetContext(ctx, tx, &name, `SELECT name FROM labels WHERE id = ? FOR UPDATE`, labelID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrap(ctx, notFound("Label").WithID(labelID))
			}
			return ctxerr.Wrap(ctx, err, "getting label to delete")
		}
		var usedByProfile bool
		if err := sqlx.GetContext(ctx, tx, &usedByProfile, `
			SELECT EXISTS(
				SELECT 1 FROM mdm_configuration_profile_labels WHERE label_id = ?
				UNION ALL
				SELECT 1 FROM mdm_declaration_labels WHERE label_id = ?
			)`, labelID, labelID); err != nil {
			return ctxerr.Wrap(ctx, err, "checking if label is used by configuration profiles")
		}
		if usedByProfile {
			return ctxerr.Wrap(ctx, foreignKey("configuration profile labels", name), "delete label")
		}

		if err := deleteLabelsInTx(ctx, tx, []uint{labelID}); err != nil {
			if isMySQLForeignKey(err) {
				return ctxerr.Wrap(ctx, foreignKey("labels", name), "delete label")
			}
			return ctxerr.Wrap(ctx, err, "delete labels in tx")
		}
		return nil
	})
	if err != nil {
		return err
	}
	ds.deleteLabelMembership(ctx, []uint{labelID})
	return nil
}

// labelMembershipDeleteBatchSize is a var so tests can exercise multiple batches. Tests that change it must not run
// in parallel.
var labelMembershipDeleteBatchSize = 5000

// deleteLabelsInTx leaves the labels' label_membership rows in place: deleting them in tx would lock every member row
// until commit and stall hosts' label result writes fleet-wide. Callers call deleteLabelMembership once tx
// commits, not before, so a rolled-back deletion keeps its members.
func deleteLabelsInTx(ctx context.Context, tx sqlx.ExtContext, labelIDs []uint) error {
	query, args, err := sqlx.In(`DELETE FROM labels WHERE id IN (?)`, labelIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build sqlx.In statement for labels")
	}
	if _, err = tx.ExecContext(ctx, query, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "delete label")
	}
	return nil
}

// deleteLabelMembership runs in the background so the delete request doesn't wait on a large label's cleanup.
// If the process exits first, CleanupOrphanedLabelMembership removes what's left.
func (ds *Datastore) deleteLabelMembership(ctx context.Context, labelIDs []uint) {
	ctx = context.WithoutCancel(ctx)
	go func() {
		if err := ds.deleteLabelMembershipInBatches(ctx, labelIDs); err != nil {
			ds.logger.ErrorContext(ctx, "deleting membership of deleted labels", "label_ids", labelIDs, "err", err)
			ctxerr.Handle(ctx, err)
		}
	}()
}

func (ds *Datastore) deleteLabelMembershipInBatches(ctx context.Context, labelIDs []uint) error {
	db := ds.writer(ctx)
	for _, labelID := range labelIDs {
		var afterHostID uint
		for {
			var hostIDs []uint
			// Pages are read from the primary: rows a lagging replica hasn't caught up on would be skipped and left
			// for the next orphan cleanup. The host_id cursor seeks past deleted rows instead of rescanning them while purge
			// catches up. The index is forced because for ORDER BY host_id the optimizer may walk the primary key
			// (host_id, label_id) instead, scanning every host's labels to find this label's rows.
			if err := sqlx.SelectContext(ctx, db, &hostIDs, `
				SELECT host_id FROM label_membership FORCE INDEX (idx_lm_label_id)
				WHERE label_id = ? AND host_id > ?
				ORDER BY host_id
				LIMIT ?`, labelID, afterHostID, labelMembershipDeleteBatchSize); err != nil {
				return ctxerr.Wrapf(ctx, err, "select label_membership batch for label %d", labelID)
			}
			if len(hostIDs) == 0 {
				break
			}

			stmt, args, err := sqlx.In(`DELETE FROM label_membership WHERE label_id = ? AND host_id IN (?)`, labelID, hostIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build label_membership batch delete")
			}
			// Retry to get past deadlocks with hosts' label result writes.
			if err := common_mysql.WithRetryTxx(ctx, db, func(tx sqlx.ExtContext) error {
				_, err := tx.ExecContext(ctx, stmt, args...)
				return err
			}, ds.logger); err != nil {
				return ctxerr.Wrapf(ctx, err, "delete label_membership batch for label %d", labelID)
			}
			afterHostID = hostIDs[len(hostIDs)-1]
		}
	}
	return nil
}

func (ds *Datastore) CleanupOrphanedLabelMembership(ctx context.Context) error {
	var labelIDs []uint
	// NOT EXISTS rather than LEFT JOIN ... IS NULL: MySQL then skips through idx_lm_label_id one label at a time,
	// where the join reads every membership row before deduplicating.
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &labelIDs, `
		SELECT DISTINCT lm.label_id
		FROM label_membership lm
		WHERE NOT EXISTS (SELECT 1 FROM labels l WHERE l.id = lm.label_id)`); err != nil {
		return ctxerr.Wrap(ctx, err, "select label ids of orphaned label_membership")
	}
	if len(labelIDs) == 0 {
		return nil
	}
	return ds.deleteLabelMembershipInBatches(ctx, labelIDs)
}

// Label returns a fleet.LabelWithTeamName identified by lid if one exists and is accessible to the specified user.
func (ds *Datastore) Label(ctx context.Context, lid uint, teamFilter fleet.TeamFilter) (*fleet.LabelWithTeamName, []uint, error) {
	return ds.labelDB(ctx, lid, teamFilter, ds.reader(ctx))
}

// LabelMembershipHostIDs returns every host_id row in label_membership for the
// given label ID. Unlike Label, it applies no team filter on the host side, so
// it returns the true membership including hosts on teams the caller can't see.
func (ds *Datastore) LabelMembershipHostIDs(ctx context.Context, labelID uint) ([]uint, error) {
	var hostIDs []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hostIDs,
		`SELECT host_id FROM label_membership WHERE label_id = ?`, labelID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting label membership host IDs")
	}
	return hostIDs, nil
}

func (ds *Datastore) labelDB(ctx context.Context, lid uint, teamFilter fleet.TeamFilter, q sqlx.QueryerContext) (*fleet.LabelWithTeamName, []uint, error) {
	stmt := fmt.Sprintf(`
		SELECT
		       l.*, teams.name team_name,
		       (SELECT COUNT(1) FROM label_membership lm JOIN hosts h ON (lm.host_id = h.id) WHERE lm.label_id = l.id AND %s) AS host_count
		FROM labels l LEFT JOIN teams ON teams.id = l.team_id
		WHERE l.id = ?
	`, ds.whereFilterHostsByTeams(teamFilter, "h"))

	stmt, params, err := applyLabelTeamFilter(stmt, teamFilter, lid)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "building label select query")
	}

	var label fleet.LabelWithTeamName
	if err := sqlx.GetContext(ctx, q, &label, stmt, params...); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil, ctxerr.Wrap(ctx, notFound("Label").WithID(lid))
		}
		return nil, nil, ctxerr.Wrap(ctx, err, "selecting label")
	}

	var hostIDs []uint
	if label.LabelMembershipType == fleet.LabelMembershipTypeManual && label.HostCount > 0 {
		if err := sqlx.SelectContext(ctx, q, &hostIDs, `SELECT host_id FROM label_membership WHERE label_id = ?`, lid); err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "selecting label host IDs")
		}
	}

	return &label, hostIDs, nil
}

// ListLabels returns all labels limited or sorted by fleet.ListOptions.
// MatchQuery not supported
func (ds *Datastore) ListLabels(ctx context.Context, filter fleet.TeamFilter, opt fleet.ListOptions, includeHostCounts bool) ([]*fleet.Label, error) {
	if opt.After != "" {
		return nil, &fleet.BadRequestError{Message: "parameter 'after' is not supported"}
	}
	if opt.MatchQuery != "" {
		return nil, &fleet.BadRequestError{Message: "parameter 'query' is not supported"}
	}

	query := "SELECT l.* FROM labels l "
	// When applicable, filter host membership by team and return counts with the labels.
	if filter.User != nil && includeHostCounts {
		// Read label_membership by primary key, not idx_lm_label_id: hosts keep changing their label rows, and on recently
		// changed secondary index pages MySQL checks each row against the primary key for visibility, which
		// made the count several times slower while hosts check in.
		countFrom := "label_membership lm FORCE INDEX (PRIMARY) JOIN hosts h ON (lm.host_id = h.id)"
		// When the team filter allows all hosts ("TRUE"),
		// skip the join to the hosts table and count straight off label_membership.
		teamFilter := ds.whereFilterHostsByTeams(filter, "h")
		if teamFilter == "TRUE" {
			countFrom = "label_membership lm FORCE INDEX (PRIMARY)"
		}
		query = fmt.Sprintf(`
				WITH label_host_counts AS (
					SELECT lm.label_id, COUNT(1) AS host_count
					FROM %s
					WHERE %s
					GROUP BY lm.label_id
				)
				SELECT l.*, COALESCE(lhc.host_count, 0) AS host_count
				FROM labels l
				LEFT JOIN label_host_counts lhc ON lhc.label_id = l.id
			`, countFrom, teamFilter,
		)
	}

	query, params, err := applyLabelTeamFilter(query, filter)
	if err != nil {
		return nil, err
	}

	query, params, err = appendListOptionsWithCursorToSQLSecure(query, params, &opt, labelsAllowedOrderKeys)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list labels")
	}
	var labels []*fleet.Label

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &labels, query, params...); err != nil {
		// it's ok if no labels exist
		if err == sql.ErrNoRows {
			return labels, nil
		}

		return nil, ctxerr.Wrap(ctx, err, "selecting labels")
	}

	return labels, nil
}

var errInaccessibleTeam = errors.New("The fleet ID you provided refers to a fleet that either does not exist or you do not have permission to access.")

// labelScopeKey mirrors the labels unique index: names compare case-insensitively within one fleet, or among
// global labels (fleet 0).
type labelScopeKey struct {
	name   string
	teamID uint
}

func newLabelScopeKey(name string, teamID *uint) labelScopeKey {
	return labelScopeKey{name: strings.ToLower(name), teamID: ptr.ValOrZero(teamID)}
}

// The unique index can't stop a name from being used by both a global label and a fleet label, so this is checked
// here, locking the name so that a concurrent create on the other side of the boundary waits for this one.
func checkLabelNameAcrossScopesTx(ctx context.Context, tx sqlx.ExtContext, name string, teamID *uint) error {
	stmt := `SELECT 1 FROM labels WHERE name = ? AND team_id IS NOT NULL LIMIT 1 FOR UPDATE`
	msg := fleet.LabelNameInUseByFleetsErrMsg
	if teamID != nil {
		stmt = `SELECT 1 FROM labels WHERE name = ? AND team_id IS NULL LIMIT 1 FOR UPDATE`
		msg = fleet.LabelNameInUseGloballyErrMsg
	}
	var found []int
	if err := sqlx.SelectContext(ctx, tx, &found, stmt, name); err != nil {
		return ctxerr.Wrap(ctx, err, "check label name across global and fleet labels")
	}
	if len(found) > 0 {
		return ctxerr.Wrap(ctx, &fleet.ConflictError{Message: msg})
	}
	return nil
}

// resolveLabelNamesTx resolves each name to the one label an entity can see under it: global labels plus the fleet's
// labels, or every label for a global entity (nil fleetID). Names are matched in MySQL, so they compare with the
// column's collation, which also ignores case, accents, and trailing spaces.
func resolveLabelNamesTx(ctx context.Context, q sqlx.QueryerContext, names []string, fleetID *uint) (map[string]uint, error) {
	ids := make(map[string]uint, len(names))
	for _, name := range names {
		if _, ok := ids[name]; ok {
			continue
		}
		stmt, args := `SELECT id FROM labels WHERE name = ?`, []any{name}
		if fleetID != nil {
			stmt += ` AND (team_id IS NULL OR team_id = ?)`
			args = append(args, *fleetID)
		}
		var matches []uint
		if err := sqlx.SelectContext(ctx, q, &matches, stmt, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "resolve label names")
		}
		switch len(matches) {
		case 0:
			return nil, ctxerr.Wrap(ctx, notFound("Label").WithName(name))
		case 1:
			ids[name] = matches[0]
		default:
			return nil, ctxerr.Wrap(ctx, fleet.NewAmbiguousLabelNameError(name))
		}
	}
	return ids, nil
}

// applyLabelTeamFilter requires the labels table to be aliased as "l" to work
func applyLabelTeamFilter(query string, filter fleet.TeamFilter, initialParams ...any) (string, []any, error) {
	// using this rather than a "contains a WHERE" check because some queries have subqueries
	// but don't have any parameters for those subqueries
	whereOrAnd := " WHERE "
	if len(initialParams) > 0 {
		whereOrAnd = " AND "
	}

	// apply sqlx.In if we had initial params, as they may include slices for where-ins other than the team one
	maybeIn := func(query string) (string, []any, error) {
		if len(initialParams) > 0 {
			return sqlx.In(query, initialParams...)
		}
		return query, nil, nil
	}

	if filter.User == nil { // fall back to safe (global-only) filter if this happens (it shouldn't)
		return maybeIn(query + whereOrAnd + " l.team_id IS NULL")
	}

	if filter.TeamID != nil {
		if *filter.TeamID == 0 { // global labels only; any user can see them
			return maybeIn(query + whereOrAnd + "l.team_id IS NULL")
		} else if !filter.UserCanAccessSelectedTeam() {
			return "", nil, fleet.NewUserMessageError(errInaccessibleTeam, 403)
		} // else user can see the team labels they're asking for; return global labels plus that team's labels

		return sqlx.In(query+whereOrAnd+"(l.team_id IS NULL OR l.team_id = ?)", append(initialParams, *filter.TeamID)...)
	}

	if !filter.User.HasAnyGlobalRole() && filter.User.HasAnyTeamRole() { // filter to teams user can see
		return sqlx.In(query+whereOrAnd+"(l.team_id IS NULL OR l.team_id IN (?))", append(initialParams, filter.User.TeamIDsWithAnyRole())...)
	} // else user exists and has a global role, so we don't need to filter out any team labels

	return maybeIn(query)
}

// labelPlatformForHost returns the label platform value that matches a host platform. Linux
// hosts match the generic "linux" platform regardless of distribution.
func labelPlatformForHost(hostPlatform string) string {
	if fleet.IsLinux(hostPlatform) {
		return "linux"
	}
	return hostPlatform
}

func (ds *Datastore) LabelQueriesForHost(ctx context.Context, host *fleet.Host) (map[string]string, error) {
	query := `SELECT id, query FROM labels WHERE
		(platform = ? OR platform = '') AND
		label_membership_type = ? AND
		(team_id IS NULL OR team_id = ?)`
	rows, err := ds.reader(ctx).QueryContext(ctx, query, labelPlatformForHost(host.Platform), fleet.LabelMembershipTypeDynamic, host.TeamID)
	if err != nil && err != sql.ErrNoRows {
		return nil, ctxerr.Wrap(ctx, err, "selecting label queries for host")
	}
	defer rows.Close()

	results := map[string]string{}
	for rows.Next() {
		var id, query string
		if err = rows.Scan(&id, &query); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "scanning label queries for host")
		}
		results[id] = query
	}
	if err := rows.Err(); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "iterating over returned rows")
	}

	return results, nil
}

func (ds *Datastore) RecordLabelQueryExecutions(ctx context.Context, host *fleet.Host, results map[uint]*bool, updated time.Time, deferredSaveHost bool) error {
	_, err := ds.RecordLabelQueryExecutionsWithChanges(ctx, host, results, updated, deferredSaveHost)
	return err
}

func (ds *Datastore) RecordLabelQueryExecutionsWithChanges(ctx context.Context, host *fleet.Host, results map[uint]*bool, updated time.Time, deferredSaveHost bool) (bool, error) {
	// Sort the results to have generated SQL queries ordered to minimize
	// deadlocks. See https://github.com/fleetdm/fleet/issues/1146.
	orderedIDs := make([]uint, 0, len(results))
	for labelID := range results {
		orderedIDs = append(orderedIDs, labelID)
	}
	sort.Slice(orderedIDs, func(i, j int) bool { return orderedIDs[i] < orderedIDs[j] })

	// Loop through results, collecting which labels we need to insert/update,
	// and which we need to delete
	vals := []interface{}{}
	bindvars := []string{}
	removes := []uint{}
	for _, labelID := range orderedIDs {
		matches := results[labelID]
		switch {
		case matches == nil:
			// The query errored (e.g. extension socket unavailable), rather than
			// returning a definitive 0 rows. Leave existing membership untouched.
			continue
		case *matches:
			// Add/update row
			bindvars = append(bindvars, "(?,?,?)")
			vals = append(vals, updated, labelID, host.ID)
		default:
			// Delete row
			removes = append(removes, labelID)
		}
	}

	var membershipChanged bool
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		membershipChanged = false

		// Complete inserts if necessary
		if len(vals) > 0 {
			sql := `INSERT INTO label_membership (updated_at, label_id, host_id) VALUES `
			sql += strings.Join(bindvars, ",") + ` ON DUPLICATE KEY UPDATE updated_at = VALUES(updated_at)`

			res, err := tx.ExecContext(ctx, sql, vals...)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "insert label query executions (%v)", vals)
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return ctxerr.Wrap(ctx, err, "rows affected by label membership upsert")
			}
			// MySQL counts an upsert row as 2 when it updates an existing row and
			// 1 when it inserts one, so fewer than 2 per row means a row was
			// added. A row rewritten with the same updated_at also counts 1
			// (clientFoundRows), which only costs an extra invalidation.
			if affected < 2*int64(len(bindvars)) {
				membershipChanged = true
			}
		}

		// Complete deletions if necessary
		if len(removes) > 0 {
			sql := `DELETE FROM label_membership WHERE host_id = ? AND label_id IN (?)`
			query, args, err := sqlx.In(sql, host.ID, removes)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "IN for DELETE FROM label_membership")
			}
			query = tx.Rebind(query)
			res, err := tx.ExecContext(ctx, query, args...)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "delete label query executions")
			}
			deleted, err := res.RowsAffected()
			if err != nil {
				return ctxerr.Wrap(ctx, err, "rows affected by label membership delete")
			}
			if deleted > 0 {
				membershipChanged = true
			}
		}

		// if we are deferring host updates, we return at this point and do the change outside of the tx
		if deferredSaveHost {
			return nil
		}

		_, err := tx.ExecContext(ctx, `UPDATE hosts SET label_updated_at = ? WHERE id=?`, host.LabelUpdatedAt, host.ID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "updating hosts label updated at")
		}

		return nil
	})
	if err != nil {
		return false, err
	}

	if deferredSaveHost {
		errCh := make(chan error, 1)
		defer close(errCh)
		select {
		case <-ctx.Done():
			return membershipChanged, ctx.Err()
		case ds.writeCh <- itemToWrite{
			ctx:   ctx,
			errCh: errCh,
			item: hostXUpdatedAt{
				hostID:    host.ID,
				updatedAt: updated,
				what:      "label_updated_at",
			},
		}:
			return membershipChanged, <-errCh
		}
	}
	return membershipChanged, nil
}

// ListLabelsForHost returns a list of fleet.Label for a given host id.
func (ds *Datastore) ListLabelsForHost(ctx context.Context, hid uint) ([]*fleet.Label, error) {
	sqlStatement := `
		SELECT labels.* from labels JOIN label_membership lm
		WHERE lm.host_id = ?
		AND lm.label_id = labels.id
	`

	labels := []*fleet.Label{}
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &labels, sqlStatement, hid)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting host labels")
	}

	return labels, nil
}

// hostsInLabelAllowedOrderKeys defines the allowed order keys for the hosts in label endpoint.
// SECURITY: This prevents information disclosure via arbitrary column sorting.
// Sensitive columns like 'node_key' and 'orbit_node_key'.
// are intentionally excluded to prevent binary search extraction attacks.
var hostsInLabelAllowedOrderKeys = common_mysql.OrderKeyAllowlist{
	"id":                             "h.id",
	"osquery_host_id":                "h.osquery_host_id",
	"created_at":                     "h.created_at",
	"updated_at":                     "h.updated_at",
	"detail_updated_at":              "h.detail_updated_at",
	"hostname":                       "h.hostname",
	"uuid":                           "h.uuid",
	"platform":                       "h.platform",
	"osquery_version":                "h.osquery_version",
	"os_version":                     "h.os_version",
	"build":                          "h.build",
	"platform_like":                  "h.platform_like",
	"code_name":                      "h.code_name",
	"uptime":                         "h.uptime",
	"memory":                         "h.memory",
	"cpu_type":                       "h.cpu_type",
	"cpu_subtype":                    "h.cpu_subtype",
	"cpu_brand":                      "h.cpu_brand",
	"cpu_physical_cores":             "h.cpu_physical_cores",
	"cpu_logical_cores":              "h.cpu_logical_cores",
	"hardware_vendor":                "h.hardware_vendor",
	"hardware_model":                 "h.hardware_model",
	"hardware_version":               "h.hardware_version",
	"hardware_serial":                "h.hardware_serial",
	"computer_name":                  "h.computer_name",
	"primary_ip_id":                  "h.primary_ip_id",
	"distributed_interval":           "h.distributed_interval",
	"logger_tls_period":              "h.logger_tls_period",
	"config_tls_refresh":             "h.config_tls_refresh",
	"primary_ip":                     "h.primary_ip",
	"primary_mac":                    "h.primary_mac",
	"label_updated_at":               "h.label_updated_at",
	"last_enrolled_at":               "h.last_enrolled_at",
	"refetch_requested":              "h.refetch_requested",
	"refetch_critical_queries_until": "h.refetch_critical_queries_until",
	"fleet_id":                       "h.team_id",
	"policy_updated_at":              "h.policy_updated_at",
	"public_ip":                      "h.public_ip",

	"display_name": "hdn.display_name",
	"agent":        "COALESCE(NULLIF(hoi.version, ''), h.osquery_version)",

	// COALESCE required on the following:
	// must match SELECT clause so cursor pagination (WHERE) and ORDER BY are consistent
	"gigs_disk_space_available":    "COALESCE(hd.gigs_disk_space_available, 0)",
	"percent_disk_space_available": "COALESCE(hd.percent_disk_space_available, 0)",
	"gigs_total_disk_space":        "COALESCE(hd.gigs_total_disk_space, 0)",
	"seen_time":                    "COALESCE(hst.seen_time, h.created_at)",
	"software_updated_at":          "COALESCE(hu.software_updated_at, h.created_at)",

	"last_restarted_at": "h.last_restarted_at",
	"timezone":          "h.timezone",
	// must match SELECT clause subquery so cursor pagination (WHERE) and
	// ORDER BY are consistent — MySQL disallows SELECT aliases in WHERE.
	"fleet_name": "(SELECT name FROM teams t WHERE t.id = h.team_id)",

	// COALESCE required on the following:
	// must match SELECT clause so cursor pagination (WHERE) and ORDER BY are consistent
	"failing_policies_count":         "COALESCE(host_issues.failing_policies_count, 0)",
	"critical_vulnerabilities_count": "COALESCE(host_issues.critical_vulnerabilities_count, 0)",
	"total_issues_count":             "COALESCE(host_issues.total_issues_count, 0)",
	"device_mapping":                 "COALESCE(dm.device_mapping, 'null')",

	"issues": "COALESCE(host_issues.total_issues_count, 0)",

	//
	// SECURITY:
	// Note: 'h.node_key', 'h.orbit_node_key' intentionally EXCLUDED
}

// hostsInLabelDeviceMappingJoin is the join that exposes each host's device
// mapping under the `dm` alias. Both ListHostsInLabel (when device mapping is
// requested) and CountHostsInLabel (when ordering by device_mapping) need it so
// the shared `ORDER BY COALESCE(dm.device_mapping, 'null')` resolves.
func hostsInLabelDeviceMappingJoin() string {
	return fmt.Sprintf(`LEFT JOIN (
	SELECT
		host_id,
		CONCAT('[', GROUP_CONCAT(JSON_OBJECT('email', email, 'source', %s)), ']') AS device_mapping
	FROM
		host_emails
	GROUP BY
		host_id) dm ON dm.host_id = h.id`, deviceMappingTranslateSourceColumn(""))
}

// ListHostsInLabel returns a list of fleet.Host that are associated
// with fleet.Label referenced by Label ID
func (ds *Datastore) ListHostsInLabel(ctx context.Context, filter fleet.TeamFilter, lid uint, opt fleet.HostListOptions) ([]*fleet.Host, error) {
	labelCheckSql, labelCheckParams, err := applyLabelTeamFilter(`SELECT l.id FROM labels l WHERE id = ?`, filter, lid)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query to confirm label existence")
	}

	var foundID uint
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &foundID, labelCheckSql, labelCheckParams...); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil // matches previous behavior (invalid labels return no hosts)
		}
		return nil, ctxerr.Wrap(ctx, err, "confirming label existence")
	}

	queryFmt := `
    %s
    FROM label_membership lm
    JOIN hosts h ON (lm.host_id = h.id)
    LEFT JOIN host_seen_times hst ON (h.id=hst.host_id)` + hostMobileMDMSeenTimeJoin + `
    LEFT JOIN host_updates hu ON (h.id = hu.host_id)
    LEFT JOIN host_disks hd ON (h.id=hd.host_id)
    LEFT JOIN host_orbit_info hoi ON (h.id = hoi.host_id)` + hostOSJoin + `
    %s
    %s
		%s
`
	failingIssuesJoin := `LEFT JOIN host_issues ON h.id = host_issues.host_id`
	if opt.DisableIssues {
		failingIssuesJoin = ""
	}

	deviceMappingJoin := hostsInLabelDeviceMappingJoin()
	if !opt.DeviceMapping {
		deviceMappingJoin = ""
	}

	fields := newHostFields(opt.SelectFields)
	selectSQL := hostsInLabelSelectSQL(fields, !opt.DisableIssues)
	if opt.DeviceMapping && fields.want("device_mapping") {
		selectSQL += `,
	COALESCE(dm.device_mapping, 'null') as device_mapping`
	}

	query := fmt.Sprintf(queryFmt, selectSQL, hostMDMJoin, failingIssuesJoin, deviceMappingJoin)

	query, params, err := ds.applyHostLabelFilters(ctx, filter, lid, query, opt)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "applying label query filters")
	}

	hosts := []*fleet.Host{}
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, query, params...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting label query executions")
	}
	for _, host := range hosts {
		setHostAPIOS(host)
	}
	return hosts, nil
}

// NOTE: the hosts table must be aliased to `h` in the query passed to this function.
func (ds *Datastore) applyHostLabelFilters(ctx context.Context, filter fleet.TeamFilter, lid uint, query string, opt fleet.HostListOptions) (string, []interface{}, error) {
	// prior to returning, params will be appended in the following order: joinParams, whereParams
	var whereParams, joinParams []interface{}

	// Needed by filterHostsByStatus' missing computation so that ios/ipados hosts fall back to the
	// MDM protocol's seen time instead of being flagged missing (see hostEffectiveLastSeenExpr).
	if opt.StatusFilter.IsValid() {
		query += hostMDMSeenTimeJoin
	}

	if opt.ListOptions.OrderKey == "display_name" {
		query += ` JOIN host_display_names hdn ON h.id = hdn.host_id `
	}

	// Matches the gate in applyHostFilters: the installer probe below reads
	// the target fleet's inventory and exposes the result as 200 vs 404, so a
	// viewer who can't read that inventory must not run it. An absent
	// TeamFilter probes the Unassigned (global_or_team_id = 0) inventory,
	// which only a global role can read.
	canAccessTeamFilter := filter.User != nil && (filter.User.HasAnyGlobalRole() ||
		(opt.TeamFilter != nil && filter.User.HasAnyRoleInTeam(*opt.TeamFilter)))
	skipSoftwareStatus := false

	softwareStatusJoin := ""
	// if opt.SoftwareVersionIDFilter != nil {
	// 	// TODO: Do we currently support filtering by software version ID and label?
	// }
	if opt.SoftwareTitleIDFilter != nil && opt.SoftwareStatusFilter != nil && !canAccessTeamFilter {
		// Skip the probe to avoid the 404 leak. The softwareStatusJoin isn't
		// added, so force an empty result instead of silently dropping the
		// status filter (which would otherwise return label+team hits that
		// don't match the requested install state).
		skipSoftwareStatus = true
	}
	if opt.SoftwareTitleIDFilter != nil && opt.SoftwareStatusFilter != nil && canAccessTeamFilter {
		installerID, vppID, inHouseID, err := ds.installerAvailableForInstallForTeamAndTitleID(ctx, opt.TeamFilter, *opt.SoftwareTitleIDFilter)
		switch {
		case err != nil:
			// it does not return an error for not found, only for actual db error
			return "", nil, ctxerr.Wrap(ctx, err, "get available installer by team and title id")

		case installerID > 0:
			// found a software installer package
			installerJoin, installerParams, err := ds.softwareInstallerJoin(*opt.SoftwareTitleIDFilter, nil, ptr.ValOrZero(opt.TeamFilter), *opt.SoftwareStatusFilter)
			if err != nil {
				return "", nil, ctxerr.Wrap(ctx, err, "software installer join")
			}
			softwareStatusJoin = installerJoin
			joinParams = append(joinParams, installerParams...)

		case vppID != nil:
			// found a VPP app
			vppAppJoin, vppAppParams, err := ds.vppAppJoin(ctx, *vppID, nil, ptr.ValOrZero(opt.TeamFilter), *opt.SoftwareStatusFilter)
			if err != nil {
				return "", nil, ctxerr.Wrap(ctx, err, "vpp app join")
			}
			softwareStatusJoin = vppAppJoin
			joinParams = append(joinParams, vppAppParams...)

		case inHouseID > 0:
			inHouseJoin, inHouseParams, err := ds.inHouseAppJoin(inHouseID, *opt.SoftwareStatusFilter)
			if err != nil {
				return "", nil, ctxerr.Wrap(ctx, err, "in-house app join")
			}
			softwareStatusJoin = inHouseJoin
			joinParams = append(joinParams, inHouseParams...)

		default:
			// no installer found, return as was done before (which was a not-found error, here, unlike in applyHostsFilter)
			return "", nil, ctxerr.Wrap(ctx, notFound("installerAvailableForInstall"), "get available software installer by team and title id")
		}
	}
	if softwareStatusJoin != "" {
		query += softwareStatusJoin
	}

	if opt.ConnectedToFleetFilter != nil && *opt.ConnectedToFleetFilter ||
		opt.OSSettingsFilter.IsValid() ||
		opt.MacOSSettingsFilter.IsValid() ||
		opt.MacOSSettingsDiskEncryptionFilter.IsValid() ||
		opt.OSSettingsDiskEncryptionFilter.IsValid() {
		query += `
		  LEFT JOIN nano_enrollments ne ON ne.id = h.uuid AND ne.enabled = 1 AND ne.type IN ('Device', 'User Enrollment (Device)')
		  LEFT JOIN mdm_windows_enrollments mwe ON mwe.host_uuid = h.uuid AND mwe.device_state = ? AND ` + hostIsWindowsMDMOwner + `
		  LEFT JOIN android_devices ad ON ad.host_id = h.id`
		joinParams = append(joinParams, microsoft_mdm.MDMDeviceStateEnrolled)
	}

	if opt.OSSettingsFilter.IsValid() ||
		opt.MacOSSettingsFilter.IsValid() {
		query += sqlJoinMDMAppleProfilesStatus()
		query += sqlJoinMDMAppleDeclarationsStatus()
		query += sqlJoinRecoveryLockStatus()
		query += sqlJoinDeviceNameStatus()
	}

	if opt.OSSettingsFilter.IsValid() {
		query += sqlJoinMDMAndroidProfilesStatus()
		query += sqlJoinMDMWindowsProfilesStatus()
	}

	query += fmt.Sprintf(` WHERE lm.label_id = ? AND %s `, ds.whereFilterHostsByTeams(filter, "h"))
	whereParams = append(whereParams, lid)

	if skipSoftwareStatus {
		query += ` AND FALSE `
	}

	if opt.LowDiskSpaceFilter != nil {
		query += ` AND hd.gigs_disk_space_available < ? `
		whereParams = append(whereParams, *opt.LowDiskSpaceFilter)
	}

	diskEncryptionConfig, err := ds.GetConfigEnableDiskEncryption(ctx, opt.TeamFilter)
	if err != nil {
		return "", nil, err
	}
	query, whereParams = filterHostsByStatus(ds.clock.Now(), query, opt, whereParams)
	query, whereParams = filterHostsByTeam(query, opt, whereParams)
	query, whereParams = filterHostsByMDM(query, opt, whereParams)
	query, whereParams = filterHostsByDEPAssignProfile(query, opt, whereParams)
	query, whereParams, err = filterHostsByMacOSSettingsStatus(query, opt, whereParams, diskEncryptionConfig)
	if err != nil {
		return "", nil, ctxerr.Wrap(ctx, err, "building macOS settings status filter")
	}
	query, whereParams = filterHostsByMacOSDiskEncryptionStatus(query, opt, whereParams, diskEncryptionConfig)
	query, whereParams, err = ds.filterHostsByMDMBootstrapPackageStatus(ctx, query, opt, whereParams)
	if err != nil {
		return "", nil, ctxerr.Wrap(ctx, err, "building bootstrap package status filter")
	}
	if opt.OSSettingsFilter.IsValid() {
		query, whereParams = ds.filterHostsByOSSettingsStatus(ctx, query, opt, whereParams, diskEncryptionConfig)
	} else if opt.OSSettingsDiskEncryptionFilter.IsValid() {
		query, whereParams = ds.filterHostsByOSSettingsDiskEncryptionStatus(ctx, query, opt, whereParams, diskEncryptionConfig)
	}
	// TODO: should search columns include display_name (requires join to host_display_names)?
	query, whereParams = hostSearchLike(query, whereParams, opt.MatchQuery, hostSearchColumns...)

	orderKeys := hostListOrderKeys(&opt.ListOptions, hostsInLabelAllowedOrderKeys, true)
	query, whereParams, err = appendListOptionsWithCursorToSQLSecure(query, whereParams, &opt.ListOptions, orderKeys)
	if err != nil {
		return "", nil, ctxerr.Wrap(ctx, err, "apply host list options")
	}
	return query, append(joinParams, whereParams...), nil
}

func (ds *Datastore) CountHostsInLabel(ctx context.Context, filter fleet.TeamFilter, lid uint, opt fleet.HostListOptions) (int, error) {
	query := `SELECT count(*) FROM label_membership lm
    JOIN hosts h ON (lm.host_id = h.id)
	LEFT JOIN host_seen_times hst ON (h.id=hst.host_id)` + hostMobileMDMSeenTimeJoin + `
	LEFT JOIN host_disks hd ON (h.id=hd.host_id)
	LEFT JOIN host_orbit_info hoi ON (h.id = hoi.host_id)
 	`

	query += hostMDMJoin

	// Ignore pagination in count.
	opt.Page = 0
	opt.PerPage = 0

	// The count skips the list's other joins. It adds back the one the sort key and its cursor read, when that
	// join is one row per host.
	switch sortColumn := hostsInLabelAllowedOrderKeys[opt.ListOptions.OrderKey]; {
	case strings.Contains(sortColumn, "host_issues."):
		query += ` LEFT JOIN host_issues ON h.id = host_issues.host_id `
	case strings.Contains(sortColumn, "hu."):
		query += ` LEFT JOIN host_updates hu ON (h.id = hu.host_id) `
	case strings.Contains(sortColumn, "dm."):
		query += " " + hostsInLabelDeviceMappingJoin() + " "
	}

	query, params, err := ds.applyHostLabelFilters(ctx, filter, lid, query, opt)
	if err != nil {
		return 0, err
	}

	var count int
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &count, query, params...); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "count hosts")
	}

	return count, nil
}

func (ds *Datastore) searchLabelsWithOmits(ctx context.Context, filter fleet.TeamFilter, query string, omit ...uint) ([]*fleet.Label, error) {
	sqlStatement := fmt.Sprintf(`
			SELECT l.*,
				(SELECT COUNT(1)
					FROM label_membership lm JOIN hosts h ON (lm.host_id = h.id)
					WHERE label_id = l.id AND %s
				) AS host_count
			FROM labels l
			WHERE (
				MATCH(l.name) AGAINST(? IN BOOLEAN MODE)
			)
			AND l.id NOT IN (?)
		`, ds.whereFilterHostsByTeams(filter, "h"),
	)

	sql, args, err := applyLabelTeamFilter(sqlStatement, filter, transformQuery(query), omit)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query for labels with omits")
	}

	sql += ` ORDER BY label_type DESC, id ASC`

	sql = ds.reader(ctx).Rebind(sql)

	matches := []*fleet.Label{}
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &matches, sql, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting labels with omits")
	}

	matches, err = ds.addAllHostsLabelToList(ctx, filter, matches, omit...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "adding all hosts label to matches")
	}

	return matches, nil
}

// When we search labels, we always want to make sure that the All Hosts label
// is included in the results set. Sometimes it already is and we don't need to
// add it, sometimes it's not so we explicitly add it.
func (ds *Datastore) addAllHostsLabelToList(ctx context.Context, filter fleet.TeamFilter, labels []*fleet.Label, omit ...uint) ([]*fleet.Label, error) {
	sql := fmt.Sprintf(`
			SELECT *,
				(SELECT COUNT(1)
					FROM label_membership lm JOIN hosts h ON (lm.host_id = h.id)
					WHERE label_id = l.id AND %s
				) AS host_count
			FROM labels l
			WHERE
			  label_type=?
				AND name = 'All Hosts'
			LIMIT 1
		`, ds.whereFilterHostsByTeams(filter, "h"),
	)

	var allHosts fleet.Label
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &allHosts, sql, fleet.LabelTypeBuiltIn); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get all hosts label")
	}

	for _, omission := range omit {
		if omission == allHosts.ID {
			return labels, nil
		}
	}

	for _, label := range labels {
		if label.ID == allHosts.ID {
			return labels, nil
		}
	}

	return append(labels, &allHosts), nil
}

func (ds *Datastore) searchLabelsDefault(ctx context.Context, filter fleet.TeamFilter, omit ...uint) ([]*fleet.Label, error) {
	sql := fmt.Sprintf(`
			SELECT l.*,
				(SELECT COUNT(1)
					FROM label_membership lm JOIN hosts h ON (lm.host_id = h.id)
					WHERE label_id = l.id AND %s
				) AS host_count
			FROM labels l
			WHERE l.id NOT IN (?)
		`, ds.whereFilterHostsByTeams(filter, "h"),
	)

	var in interface{}
	{
		// use -1 if there are no values to omit.
		// Avoids empty args error for `sqlx.In`
		in = omit
		if len(omit) == 0 {
			in = -1
		}
	}

	var labels []*fleet.Label
	sql, args, err := applyLabelTeamFilter(sql, filter, in)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "searching default labels")
	}
	sql += ` GROUP BY id ORDER BY label_type DESC, id ASC`

	sql = ds.reader(ctx).Rebind(sql)
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &labels, sql, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "searching default labels rebound")
	}

	labels, err = ds.addAllHostsLabelToList(ctx, filter, labels, omit...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting all host label")
	}

	return labels, nil
}

// SearchLabels performs wildcard searches on fleet.Label name
func (ds *Datastore) SearchLabels(ctx context.Context, filter fleet.TeamFilter, query string, omit ...uint) ([]*fleet.Label, error) {
	transformedQuery := transformQuery(query)
	if !queryMinLength(transformedQuery) {
		return ds.searchLabelsDefault(ctx, filter, omit...)
	}
	if len(omit) > 0 {
		return ds.searchLabelsWithOmits(ctx, filter, query, omit...)
	}

	// Ordering first by label_type ensures that built-in labels come
	// first. We will probably need to make a custom ordering function here
	// if additional label types are added. Ordering next by ID ensures
	// that the order is always consistent.
	sql := fmt.Sprintf(`
			SELECT l.*,
				(SELECT COUNT(1)
						FROM label_membership lm JOIN hosts h ON (lm.host_id = h.id)
						WHERE label_id = l.id AND %s
					) AS host_count
				FROM labels l
			WHERE (
				MATCH(name) AGAINST(? IN BOOLEAN MODE)
			)
		`, ds.whereFilterHostsByTeams(filter, "h"),
	)

	sql, args, err := applyLabelTeamFilter(sql, filter, transformQuery(query))
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query for searching labels")
	}

	sql += ` ORDER BY label_type DESC, id ASC`

	matches := []*fleet.Label{}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &matches, sql, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting labels for search")
	}

	matches, err = ds.addAllHostsLabelToList(ctx, filter, matches, omit...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "adding all hosts label to matches")
	}

	return matches, nil
}

func (ds *Datastore) LabelIDsByName(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
	labels, err := ds.labelIDsAndNames(ctx, names, filter)
	if err != nil {
		return nil, err
	}

	result := make(map[string]uint, len(labels))
	for _, label := range labels {
		if _, ok := result[label.Name]; ok {
			return nil, ctxerr.Wrap(ctx, fleet.NewAmbiguousLabelNameError(label.Name))
		}
		result[label.Name] = label.ID
	}

	return result, nil
}

func (ds *Datastore) AllLabelIDsByName(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string][]uint, error) {
	labels, err := ds.labelIDsAndNames(ctx, names, filter)
	if err != nil {
		return nil, err
	}

	result := make(map[string][]uint, len(labels))
	for _, label := range labels {
		result[label.Name] = append(result[label.Name], label.ID)
	}
	return result, nil
}

type labelIDAndName struct {
	ID   uint   `db:"id"`
	Name string `db:"name"`
}

func (ds *Datastore) labelIDsAndNames(ctx context.Context, names []string, filter fleet.TeamFilter) ([]labelIDAndName, error) {
	if len(names) == 0 {
		return nil, nil
	}

	stmt, args, err := applyLabelTeamFilter(`SELECT l.id, l.name FROM labels l WHERE l.name IN (?)`, filter, names)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query to get label ids by name")
	}

	var labels []labelIDAndName
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &labels, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get label ids by name")
	}
	return labels, nil
}

func (ds *Datastore) LabelsByName(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]*fleet.Label, error) {
	if len(names) == 0 {
		return map[string]*fleet.Label{}, nil
	}

	sqlStatement, args, err := applyLabelTeamFilter(`SELECT l.* FROM labels l WHERE l.name IN (?)`, filter, names)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query to get label ids by name")
	}

	var labels []*fleet.Label
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &labels, sqlStatement, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get labels by name")
	}

	result := make(map[string]*fleet.Label, len(labels))
	for _, label := range labels {
		result[label.Name] = label
	}

	return result, nil
}

func amountLabelsDB(ctx context.Context, db sqlx.QueryerContext) (int, error) {
	var amount int
	err := sqlx.GetContext(ctx, db, &amount, `SELECT count(*) FROM labels`)
	if err != nil {
		return 0, err
	}
	return amount, nil
}

func (ds *Datastore) LabelsSummary(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSummary, error) {
	var labelsSummary []*fleet.LabelSummary

	query := "SELECT id, name, description, label_type, team_id FROM labels l"
	query, params, err := applyLabelTeamFilter(query, filter)
	if err != nil {
		return nil, err
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &labelsSummary, query, params...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "labels summary")
	}
	return labelsSummary, nil
}

// HostMembershipForLabels returns the set of label names (from the provided list) that the host is a member of.
// Labels that do not exist are not included in the result. The returned map is keyed by the
// requested label names (preserving the caller's casing), not the DB-stored names.
func (ds *Datastore) HostMembershipForLabels(ctx context.Context, hostID uint, labelNames []string) (map[string]struct{}, error) {
	sqlStatement := `
		SELECT l.name FROM labels l
		JOIN label_membership lm ON l.id = lm.label_id
		WHERE lm.host_id = ? AND l.name IN (?)
	`
	sql, args, err := sqlx.In(sqlStatement, hostID, labelNames)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query for host label membership")
	}

	var dbNames []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &dbNames, sql, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host label membership")
	}

	// The DB may return names with different casing than requested (utf8mb4_unicode_ci),
	// so map DB names back to the caller's requested names for case-sensitive Go map lookups.
	dbNameSet := make(map[string]struct{}, len(dbNames))
	for _, n := range dbNames {
		dbNameSet[strings.ToLower(n)] = struct{}{}
	}
	result := make(map[string]struct{}, len(dbNames))
	for _, req := range labelNames {
		if _, ok := dbNameSet[strings.ToLower(req)]; ok {
			result[req] = struct{}{}
		}
	}
	return result, nil
}

// AddLabelsToHost skips auth as it's only used in tests, and where label teams have already been validated.
func (ds *Datastore) AddLabelsToHost(ctx context.Context, hostID uint, labelIDs []uint) error {
	if len(labelIDs) == 0 {
		return nil
	}
	sql := `INSERT INTO label_membership (host_id, label_id) VALUES `
	sql += strings.Repeat(`(?, ?),`, len(labelIDs))
	sql = strings.TrimSuffix(sql, ",")
	sql += ` ON DUPLICATE KEY UPDATE updated_at = NOW()`
	args := make([]interface{}, 0, len(labelIDs)*2)
	for _, labelID := range labelIDs {
		args = append(args, hostID, labelID)
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, sql, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "insert into label_membership")
	}
	return nil
}

func (ds *Datastore) RemoveLabelsFromHost(ctx context.Context, hostID uint, labelIDs []uint) error {
	// We *don't* check label team here because a wrong-team label won't be on the host in the first place
	if len(labelIDs) == 0 {
		return nil
	}
	sql := `DELETE FROM label_membership WHERE host_id = ? AND label_id IN (?)`
	sql, args, err := sqlx.In(sql, hostID, labelIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build label_membership IN query")
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, sql, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "delete from label_membership")
	}
	return nil
}

func hostsInLabelSelectSQL(fields hostFields, withIssues bool) string {
	return selectHostListSQL(hostsInLabelSelect, fields, withIssues)
}

var hostsInLabelSelect = []hostFieldExpr{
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
	{"gigs_disk_space_available", "COALESCE(hd.gigs_disk_space_available, 0) as gigs_disk_space_available"},
	{"percent_disk_space_available", "COALESCE(hd.percent_disk_space_available, 0) as percent_disk_space_available"},
	{"gigs_total_disk_space", "COALESCE(hd.gigs_total_disk_space, 0) as gigs_total_disk_space"},
	{"seen_time", "COALESCE(hst.seen_time, h.created_at) as seen_time"},
	{"last_mdm_checked_in_at", "nstm.seen_time AS last_mdm_checked_in_at"},
	{"software_updated_at", "COALESCE(hu.software_updated_at, h.created_at) AS software_updated_at"},
	{"last_restarted_at", "h.last_restarted_at"},
	{"timezone", "h.timezone"},
	{"orbit_version", "hoi.version AS orbit_version"},
	{"fleet_desktop_version", "hoi.desktop_version AS fleet_desktop_version"},
	{"team_name", "(SELECT name FROM teams t WHERE t.id = h.team_id) AS team_name"},
	{"os_name", hostOSNameSelect},
	{"os_version_only", hostOSVersionSelect},
	{"mdm_host_data", strings.TrimPrefix(hostMDMSelect, ",")},
}
