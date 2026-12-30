package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

// listAppleMDMHostsForReconcileBatchTransaction returns up to batchSize
// Apple-MDM-enrolled hosts with host_uuid > afterHostUUID, ordered ascending
// by uuid, along with the fields the batched reconciler needs to compute
// desired state in memory.
//
// pageFull reports whether the underlying SQL page hit batchSize BEFORE the
// Go-side dedupe below. Callers paginating with a cursor must use pageFull —
// not len(hosts) — to decide whether more hosts may remain: duplicate-UUID
// rows are collapsed after the LIMIT, so a full page can come back shorter
// than batchSize, and treating that as the end of the host universe would
// wrap the cursor early and starve every host later in the UUID ordering.
//
// Selection criteria mirror the host-side filters in the legacy desired-
// state query (generateDesiredStateQuery): platform in (darwin, ios, ipados),
// an enabled nano_enrollment of type Device or "User Enrollment (Device)",
// and an existing nano_devices row supplying authenticate_at.
func (ds *Datastore) listAppleMDMHostsForReconcileBatchTransaction(
	ctx context.Context,
	tx common_mysql.DBReadTx,
	afterHostUUID string,
	batchSize int,
) (hosts []*fleet.AppleHostReconcileInfo, pageFull bool, err error) {
	const stmt = `
		SELECT
			h.id              AS id,
			h.uuid            AS uuid,
			h.team_id         AS team_id,
			h.platform        AS platform,
			h.label_updated_at AS label_updated_at,
			nd.authenticate_at AS device_enrolled_at
		FROM hosts h
		JOIN nano_enrollments ne
			ON ne.device_id = h.uuid
			AND ne.enabled = 1
			AND ne.type IN ('Device', 'User Enrollment (Device)')
		JOIN nano_devices nd
			ON nd.id = ne.device_id
		WHERE
			h.platform IN ('darwin', 'ios', 'ipados', 'tvos')
			AND h.uuid > ?
			AND EXISTS (
				SELECT 1 FROM host_mdm hmdm WHERE hmdm.enrolled = 1 AND hmdm.host_id = h.id
			)
		ORDER BY h.uuid, h.id DESC
		LIMIT ?
	`

	if err := sqlx.SelectContext(ctx, tx, &hosts, stmt, afterHostUUID, batchSize); err != nil {
		return nil, false, ctxerr.Wrap(ctx, err, "list apple mdm hosts for reconcile batch")
	}

	// In the rare case multiple hosts rows share the same UUID (e.g. from past bugs
	// or DEP re-enrollment), this query can return more than one row per UUID.
	// We dedupe in Go, keeping the highest host ID. The ORDER BY h.id DESC ensures
	// that if a duplicate UUID lands on a page boundary, the highest-ID row is the
	// one that makes it into the page.
	return dedupeHostsByUUID(hosts), len(hosts) >= batchSize, nil
}

// dedupeHostsByUUID collapses reconcile records that share a UUID down to one,
// keeping the highest host ID, and preserving input order (the batch query
// orders by UUID, which the cursor pagination relies on). If this tiebreaker
// changes, update the ORDER BY in listAppleMDMHostsForReconcileBatchTransaction
// to keep pagination deterministic across page boundaries.
func dedupeHostsByUUID(hosts []*fleet.AppleHostReconcileInfo) []*fleet.AppleHostReconcileInfo {
	seen := make(map[string]int, len(hosts))
	deduped := make([]*fleet.AppleHostReconcileInfo, 0, len(hosts))
	for _, h := range hosts {
		if i, ok := seen[h.UUID]; ok {
			if h.HostID > deduped[i].HostID {
				deduped[i] = h
			}
			continue
		}
		seen[h.UUID] = len(deduped)
		deduped = append(deduped, h)
	}
	return deduped
}

// GetAppleMDMHostForReconcile returns the Apple-MDM reconcile info for a
// single host UUID, or (nil, nil) if the host is not enrolled or not an
// Apple platform. Uses the same JOINs as
// listAppleMDMHostsForReconcileBatchTransaction so the per-host and per-batch
// reconcile paths share eligibility rules, and when a UUID maps to more than
// one hosts row it resolves the duplicate the same way the batch does: the
// highest h.id wins.
func (ds *Datastore) GetAppleMDMHostForReconcile(
	ctx context.Context,
	hostUUID string,
) (*fleet.AppleHostReconcileInfo, error) {
	const stmt = `
		SELECT
			h.id              AS id,
			h.uuid            AS uuid,
			h.team_id         AS team_id,
			h.platform        AS platform,
			h.label_updated_at AS label_updated_at,
			nd.authenticate_at AS device_enrolled_at
		FROM hosts h
		JOIN nano_enrollments ne
			ON ne.device_id = h.uuid
			AND ne.enabled = 1
			AND ne.type IN ('Device', 'User Enrollment (Device)')
		JOIN nano_devices nd
			ON nd.id = ne.device_id
		WHERE
			h.platform IN ('darwin', 'ios', 'ipados', 'tvos')
			AND h.uuid = ?
		ORDER BY h.id DESC
		LIMIT 1
	`

	var host fleet.AppleHostReconcileInfo
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &host, stmt, hostUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "get apple mdm host for reconcile")
	}
	return &host, nil
}

// ListAppleProfilesForReconcileByTeam is the per-host variant: it loads
// only profiles for the host's team. team_id=0 is its own team (the
// "no team" scope); a host with a real team does NOT inherit team_id=0
// profiles. Used by ReconcileProfilesForEnrollingHost so the worker
// doesn't scan every profile in the system on each enrollment — a real
// concern in suites that accumulate profile rows across many sub-tests
// without cleanup.
func (ds *Datastore) ListAppleProfilesForReconcileByTeam(ctx context.Context, teamID uint) ([]*fleet.AppleProfileForReconcile, error) {
	return ds.listAppleProfilesForReconcileTransaction(ctx, ds.reader(ctx), &teamID, nil)
}

func (ds *Datastore) GetAppleProfileForReconcile(ctx context.Context, teamID uint, profileUUID string) (*fleet.AppleProfileForReconcile, error) {
	profiles, err := ds.listAppleProfilesForReconcileTransaction(ctx, ds.reader(ctx), &teamID, []string{profileUUID})
	if err != nil {
		return nil, err
	}
	if len(profiles) == 0 {
		return nil, nil
	}
	return profiles[0], nil
}

// listAppleProfilesForReconcileTransaction loads Apple configuration profiles
// in the system, paired with their label assignments. When teamID is nil
// every profile is returned (used by the batched reconciler snapshot); when
// teamID is set only profiles for that team are returned (used by the
// per-host enrollment path).
//
// Label assignments include broken labels (label_id IS NULL) so the
// in-memory handlers can apply the same "broken-label" semantics as the
// legacy SQL: broken include-* profiles do not apply, and broken profiles
// are exempted from removal.
func (ds *Datastore) listAppleProfilesForReconcileTransaction(ctx context.Context, tx common_mysql.DBReadTx, teamID *uint, filterProfileUUIDs []string) ([]*fleet.AppleProfileForReconcile, error) {
	type profileRow struct {
		ProfileUUID       string             `db:"profile_uuid"`
		ProfileIdentifier string             `db:"identifier"`
		ProfileName       string             `db:"name"`
		TeamID            uint               `db:"team_id"`
		Checksum          []byte             `db:"checksum"`
		SecretsUpdatedAt  sql.NullTime       `db:"secrets_updated_at"`
		Scope             fleet.PayloadScope `db:"scope"`
		SelfService       bool               `db:"self_service"`
		Hidden            bool               `db:"hidden"`
	}

	profStmt := `
		SELECT profile_uuid, identifier, name, team_id, checksum, secrets_updated_at, scope, self_service, hidden
		FROM mdm_apple_configuration_profiles WHERE %s
	`
	var whereFilters string
	var profArgs []any
	if teamID != nil {
		// team_id=0 is the "no team" / global team — its own scope.
		// A host with a real team only matches profiles for that team;
		// it does NOT also inherit team_id=0 profiles. EffectiveTeamID()
		// on the host already maps nil → 0, so equality is correct.
		whereFilters = `team_id = ? AND `
		profArgs = append(profArgs, *teamID)
	}

	if len(filterProfileUUIDs) > 0 {
		inQuery, inArgs, err := sqlx.In("profile_uuid IN (?) AND ", filterProfileUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "building profile UUID filter")
		}
		whereFilters += inQuery
		profArgs = append(profArgs, inArgs...)
	}

	// To satisfy the last WHERE AND clause.
	whereFilters += "TRUE"

	var rows []profileRow
	if err := sqlx.SelectContext(ctx, tx, &rows, fmt.Sprintf(profStmt, whereFilters), profArgs...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list apple profiles for reconcile")
	}
	if len(rows) == 0 {
		return nil, nil
	}

	byUUID := make(map[string]*fleet.AppleProfileForReconcile, len(rows))
	out := make([]*fleet.AppleProfileForReconcile, 0, len(rows))
	profileUUIDs := make([]string, 0, len(rows))
	for _, r := range rows {
		p := &fleet.AppleProfileForReconcile{
			ProfileUUID:       r.ProfileUUID,
			ProfileIdentifier: r.ProfileIdentifier,
			ProfileName:       r.ProfileName,
			TeamID:            r.TeamID,
			Checksum:          r.Checksum,
			Scope:             r.Scope,
			SelfService:       r.SelfService,
			Hidden:            r.Hidden,
		}
		if r.SecretsUpdatedAt.Valid {
			t := r.SecretsUpdatedAt.Time
			p.SecretsUpdatedAt = &t
		}
		byUUID[r.ProfileUUID] = p
		out = append(out, p)
		profileUUIDs = append(profileUUIDs, r.ProfileUUID)
	}

	// Load label assignments, joining labels to get membership type and
	// label creation time (needed by the include-all and exclude-any
	// handlers' unknown-membership rule).
	//
	// Do not COALESCE label_created_at to a string literal — MySQL would
	// coerce the result column to VARCHAR and the driver returns []uint8,
	// which sql.NullTime cannot scan. The handlers already treat a zero
	// CreatedAt as "no timing check", which is the natural outcome of a
	// NULL → invalid NullTime → zero time.Time.
	//
	// When teamID is set we restrict the label rows to the profile UUIDs
	// we just loaded — the WHERE IN clause is on the same set so the
	// query never returns labels for profiles outside our team window.
	labelStmt := `
		SELECT
			mcpl.apple_profile_uuid AS profile_uuid,
			mcpl.label_id           AS label_id,
			mcpl.exclude            AS exclude,
			mcpl.require_all        AS require_all,
			lbl.created_at          AS label_created_at,
			COALESCE(lbl.label_membership_type, 0) AS label_membership_type
		FROM mdm_configuration_profile_labels mcpl
		LEFT JOIN labels lbl ON lbl.id = mcpl.label_id
		WHERE mcpl.apple_profile_uuid IS NOT NULL
	`
	var labelStmtArgs []any
	if teamID != nil {
		labelStmt += ` AND mcpl.apple_profile_uuid IN (?)`
		q, args, err := sqlx.In(labelStmt, profileUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build apple profile labels query")
		}
		labelStmt = q
		labelStmtArgs = args
	}

	type labelRow struct {
		ProfileUUID         string        `db:"profile_uuid"`
		LabelID             sql.NullInt64 `db:"label_id"`
		Exclude             bool          `db:"exclude"`
		RequireAll          bool          `db:"require_all"`
		LabelCreatedAt      sql.NullTime  `db:"label_created_at"`
		LabelMembershipType int           `db:"label_membership_type"`
	}

	var labelRows []labelRow
	if err := sqlx.SelectContext(ctx, tx, &labelRows, labelStmt, labelStmtArgs...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list apple profile labels for reconcile")
	}

	// Per-profile include-mode discovery. Include labels for a single
	// profile must share a single require_all value; the first include
	// row sets the mode and later disagreements mark it mixed. Exclude
	// rows always go to ExcludeLabels and have a single "exclude any"
	// semantic (their require_all column is ignored). A profile may
	// carry both an include set and an exclude set.
	type includeAccum struct {
		set   bool
		mode  fleet.AppleProfileIncludeMode
		mixed bool
	}
	includeModes := make(map[string]*includeAccum, len(byUUID))

	for _, lr := range labelRows {
		p, ok := byUUID[lr.ProfileUUID]
		if !ok {
			continue
		}

		ref := fleet.AppleProfileLabelRef{
			LabelMembershipType: lr.LabelMembershipType,
		}
		if lr.LabelID.Valid {
			id := uint(lr.LabelID.Int64) //nolint:gosec // dismiss G115: labels.id is int unsigned in MySQL
			ref.LabelID = &id
		}
		if lr.LabelCreatedAt.Valid {
			ref.CreatedAt = lr.LabelCreatedAt.Time
		}

		if lr.Exclude {
			p.ExcludeLabels = append(p.ExcludeLabels, ref)
			continue
		}

		// Include row.
		p.IncludeLabels = append(p.IncludeLabels, ref)

		var rowMode fleet.AppleProfileIncludeMode
		if lr.RequireAll {
			rowMode = fleet.AppleProfileIncludeAll
		} else {
			rowMode = fleet.AppleProfileIncludeAny
		}

		ia := includeModes[lr.ProfileUUID]
		if ia == nil {
			ia = &includeAccum{}
			includeModes[lr.ProfileUUID] = ia
		}
		if !ia.set {
			ia.mode = rowMode
			ia.set = true
		} else if ia.mode != rowMode {
			ia.mixed = true
		}
	}

	for uuid, ia := range includeModes {
		p := byUUID[uuid]
		if p == nil {
			// Should not happen, so not worth logging anything here.
			continue
		}
		if ia.mixed {
			// Defensive: include rows disagreed on require_all (should
			// be impossible in production — the upsert path enforces a
			// single mode). Drop the include set so we don't guess at
			// intent; exclude labels (if any) are preserved.
			p.IncludeLabels = nil
			p.IncludeMode = fleet.AppleProfileIncludeNone
			errMsg := "apple profile has mixed include label modes; ignoring include labels"
			ds.logger.ErrorContext(ctx, errMsg, "profile_uuid", uuid, "fleet_id", p.TeamID)
			ctxerr.Handle(ctx, ctxerr.New(ctx, errMsg))
			continue
		}
		p.IncludeMode = ia.mode
	}

	return out, nil
}

// BulkGetHostMDMAppleProfilesByUUIDs returns the current host_mdm_apple_profiles
// rows for the given host UUIDs, grouped by host UUID.
// HostPlatform and DeviceEnrolledAt are left zero because they come from joined tables the
// in-memory reconciler already has from listAppleMDMHostsForReconcileBatchTransaction.
func (ds *Datastore) BulkGetHostMDMAppleProfilesByUUIDs(
	ctx context.Context,
	hostUUIDs []string,
) (map[string][]*fleet.MDMAppleProfilePayload, error) {
	return ds.bulkGetHostMDMAppleProfilesByUUIDsTransaction(ctx, ds.reader(ctx), hostUUIDs)
}

// resetOrphanedPendingAppleProfileInstalls clears the status of pending
// installs whose command never reached nano_commands (e.g. a crash between the
// row write and the enqueue), so the reconciler queues them again. The check
// runs on the primary and requires the row to still track the same command, so
// a lagging replica cannot make a queued install look unsent. The grace period
// skips in-flight enqueues, and each reset row is claimed first so that only
// one reconciler queues the replacement. Only the reconcile snapshot calls this,
// read-only callers such as the setup status check must not claim rows.
func (ds *Datastore) resetOrphanedPendingAppleProfileInstalls(
	ctx context.Context,
	currentByHost map[string][]*fleet.MDMAppleProfilePayload,
) error {
	type rowKey = orphanedAppleProfileKey
	var candidates []rowKey
	for _, rows := range currentByHost {
		for _, r := range rows {
			if r.Status != nil && *r.Status == fleet.MDMDeliveryPending &&
				r.OperationType == fleet.MDMOperationTypeInstall && r.CommandUUID != "" {
				candidates = append(candidates, rowKey{r.HostUUID, r.ProfileUUID, r.CommandUUID})
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}

	const stmt = `
		SELECT hmap.host_uuid, hmap.profile_uuid, hmap.command_uuid
		FROM host_mdm_apple_profiles hmap
		WHERE (hmap.host_uuid, hmap.profile_uuid, hmap.command_uuid) IN (%s)
			AND hmap.status = 'pending'
			AND hmap.operation_type = 'install'
			AND hmap.updated_at < NOW(6) - INTERVAL 5 MINUTE
			AND NOT EXISTS (SELECT 1 FROM nano_commands nc WHERE nc.command_uuid = hmap.command_uuid)
	`

	orphaned := make(map[rowKey]struct{})
	const chunk = 1000
	for i := 0; i < len(candidates); i += chunk {
		batch := candidates[i:min(i+chunk, len(candidates))]
		args := make([]any, 0, 3*len(batch))
		for _, c := range batch {
			args = append(args, c.hostUUID, c.profileUUID, c.commandUUID)
		}
		q := fmt.Sprintf(stmt, strings.TrimSuffix(strings.Repeat("(?,?,?),", len(batch)), ","))
		var rows []struct {
			HostUUID    string `db:"host_uuid"`
			ProfileUUID string `db:"profile_uuid"`
			CommandUUID string `db:"command_uuid"`
		}
		if err := sqlx.SelectContext(ctx, ds.writer(ctx), &rows, q, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "select orphaned pending apple profiles")
		}
		for _, r := range rows {
			orphaned[rowKey{r.HostUUID, r.ProfileUUID, r.CommandUUID}] = struct{}{}
		}
	}

	if len(orphaned) == 0 {
		return nil
	}

	claimed, err := ds.claimOrphanedPendingAppleProfileInstalls(ctx, orphaned)
	if err != nil {
		return err
	}

	for _, rows := range currentByHost {
		for _, r := range rows {
			if _, ok := claimed[rowKey{r.HostUUID, r.ProfileUUID, r.CommandUUID}]; ok {
				r.Status = nil
			}
		}
	}
	return nil
}

type orphanedAppleProfileKey struct{ hostUUID, profileUUID, commandUUID string }

// claimOrphanedPendingAppleProfileInstalls claims each orphaned row by
// refreshing updated_at under the same conditions used to find it. Of the
// reconcilers that find the row within the same five minute grace period, only
// one wins the claim, the others see a fresh row and leave it pending. Once the
// grace period passes without the command being queued, the row can be claimed
// again. It returns the rows this call claimed.
func (ds *Datastore) claimOrphanedPendingAppleProfileInstalls(
	ctx context.Context,
	orphaned map[orphanedAppleProfileKey]struct{},
) (map[orphanedAppleProfileKey]struct{}, error) {
	const claimStmt = `
		UPDATE host_mdm_apple_profiles hmap
		SET hmap.updated_at = NOW(6)
		WHERE hmap.host_uuid = ? AND hmap.profile_uuid = ? AND hmap.command_uuid = ?
			AND hmap.status = 'pending'
			AND hmap.operation_type = 'install'
			AND hmap.updated_at < NOW(6) - INTERVAL 5 MINUTE
			AND NOT EXISTS (SELECT 1 FROM nano_commands nc WHERE nc.command_uuid = hmap.command_uuid)
	`
	claimed := make(map[orphanedAppleProfileKey]struct{}, len(orphaned))
	for k := range orphaned {
		res, err := ds.writer(ctx).ExecContext(ctx, claimStmt, k.hostUUID, k.profileUUID, k.commandUUID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "claim orphaned pending apple profile")
		}
		if n, _ := res.RowsAffected(); n > 0 {
			claimed[k] = struct{}{}
		}
	}
	return claimed, nil
}

func (ds *Datastore) bulkGetHostMDMAppleProfilesByUUIDsTransaction(
	ctx context.Context,
	tx common_mysql.DBReadTx,
	hostUUIDs []string,
) (map[string][]*fleet.MDMAppleProfilePayload, error) {
	out := make(map[string][]*fleet.MDMAppleProfilePayload, len(hostUUIDs))
	if len(hostUUIDs) == 0 {
		return out, nil
	}

	const stmt = `
		SELECT
			profile_uuid,
			profile_identifier,
			profile_name,
			host_uuid,
			checksum,
			secrets_updated_at,
			status,
			operation_type,
			COALESCE(detail, '') AS detail,
			command_uuid,
			ignore_error,
			scope,
			variables_updated_at
		FROM host_mdm_apple_profiles
		WHERE host_uuid IN (?)
	`

	const chunk = 5000

	for i := 0; i < len(hostUUIDs); i += chunk {
		end := min(i+chunk, len(hostUUIDs))
		batch := hostUUIDs[i:end]

		q, args, err := sqlx.In(stmt, batch)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build host mdm apple profiles query")
		}

		var rows []*fleet.MDMAppleProfilePayload
		if err := sqlx.SelectContext(ctx, tx, &rows, q, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select host mdm apple profiles")
		}

		for _, r := range rows {
			out[r.HostUUID] = append(out[r.HostUUID], r)
		}
	}

	return out, nil
}

// GetAppleProfileReconcileSnapshot loads the four pieces of state the batched
// Apple profile reconciler needs — the bounded host window, every profile
// (with label assignments), host↔label memberships restricted to labels
// referenced by those profiles, and current host_mdm_apple_profiles rows for
// the hosts in the window. All reads run inside a single read-only
// transaction so they observe one MySQL snapshot.
//
// When the host window is empty the remaining queries are skipped — the
// caller short-circuits in that case anyway, and there's no point loading
// profiles or memberships we won't use.
func (ds *Datastore) GetAppleProfileReconcileSnapshot(
	ctx context.Context,
	afterHostUUID string,
	batchSize int,
) (
	hosts []*fleet.AppleHostReconcileInfo,
	allProfiles []*fleet.AppleProfileForReconcile,
	hostLabels map[uint]map[uint]struct{},
	currentByHost map[string][]*fleet.MDMAppleProfilePayload,
	optInsByHost map[string]map[string]struct{},
	pageFull bool,
	err error,
) {
	err = ds.withReadTx(ctx, func(tx common_mysql.DBReadTx) error {
		var inner error
		hosts, pageFull, inner = ds.listAppleMDMHostsForReconcileBatchTransaction(ctx, tx, afterHostUUID, batchSize)
		if inner != nil {
			return inner
		}
		if len(hosts) == 0 {
			return nil
		}

		allProfiles, inner = ds.listAppleProfilesForReconcileTransaction(ctx, tx, nil, nil)
		if inner != nil {
			return inner
		}

		hostIDs := make([]uint, 0, len(hosts))
		hostUUIDs := make([]string, 0, len(hosts))
		for _, h := range hosts {
			hostIDs = append(hostIDs, h.HostID)
			hostUUIDs = append(hostUUIDs, h.UUID)
		}

		labelIDSet := make(map[uint]struct{})
		for _, p := range allProfiles {
			for _, lr := range p.IncludeLabels {
				if lr.LabelID != nil {
					labelIDSet[*lr.LabelID] = struct{}{}
				}
			}
			for _, lr := range p.ExcludeLabels {
				if lr.LabelID != nil {
					labelIDSet[*lr.LabelID] = struct{}{}
				}
			}
		}
		labelIDs := make([]uint, 0, len(labelIDSet))
		for id := range labelIDSet {
			labelIDs = append(labelIDs, id)
		}

		hostLabels, inner = ds.bulkGetHostLabelMembershipsTransaction(ctx, tx, hostIDs, labelIDs)
		if inner != nil {
			return inner
		}

		currentByHost, inner = ds.bulkGetHostMDMAppleProfilesByUUIDsTransaction(ctx, tx, hostUUIDs)
		if inner != nil {
			return inner
		}

		optInsByHost, inner = ds.bulkGetHostMDMProfileOptInsTransaction(ctx, tx, hostUUIDs)
		return inner
	})
	if err != nil {
		return nil, nil, nil, nil, nil, false, ctxerr.Wrap(ctx, err, "apple profile reconcile snapshot")
	}
	if err := ds.resetOrphanedPendingAppleProfileInstalls(ctx, currentByHost); err != nil {
		return nil, nil, nil, nil, nil, false, ctxerr.Wrap(ctx, err, "apple profile reconcile snapshot")
	}
	return hosts, allProfiles, hostLabels, currentByHost, optInsByHost, pageFull, nil
}

// GetMDMAppleReconcileCursor returns the persisted host_uuid cursor used by
// the batched Apple MDM reconciliation cron. The bare mysql.Datastore has no
// place to persist it, so this returns "" (fresh start). The mysqlredis
// wrapper overrides this to back it with Redis.
func (ds *Datastore) GetMDMAppleReconcileCursor(_ context.Context) (string, error) {
	return "", nil
}

// SetMDMAppleReconcileCursor persists the host_uuid cursor used by the
// batched Apple MDM reconciliation cron. The bare mysql.Datastore is a
// no-op; the mysqlredis wrapper backs it with Redis.
func (ds *Datastore) SetMDMAppleReconcileCursor(_ context.Context, _ string) error {
	return nil
}

// listAppleDeclarationsForReconcileTransaction loads every Apple declaration
// in the system, paired with its label assignments. Mirrors
// listAppleProfilesForReconcileTransaction so the batched DDM reconciler
// runs the same label-row processing logic.
func (ds *Datastore) listAppleDeclarationsForReconcileTransaction(ctx context.Context, tx common_mysql.DBReadTx) ([]*fleet.AppleDeclarationForReconcile, error) {
	type declRow struct {
		DeclarationUUID       string             `db:"declaration_uuid"`
		DeclarationIdentifier string             `db:"identifier"`
		DeclarationName       string             `db:"name"`
		TeamID                uint               `db:"team_id"`
		Token                 []byte             `db:"token"`
		SecretsUpdatedAt      sql.NullTime       `db:"secrets_updated_at"`
		Scope                 fleet.PayloadScope `db:"scope"`
	}

	const declStmt = `
		SELECT declaration_uuid, identifier, name, team_id, token, secrets_updated_at, scope
		FROM mdm_apple_declarations
	`

	var rows []declRow
	if err := sqlx.SelectContext(ctx, tx, &rows, declStmt); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list apple declarations for reconcile")
	}
	if len(rows) == 0 {
		return nil, nil
	}

	byUUID := make(map[string]*fleet.AppleDeclarationForReconcile, len(rows))
	out := make([]*fleet.AppleDeclarationForReconcile, 0, len(rows))
	for _, r := range rows {
		d := &fleet.AppleDeclarationForReconcile{
			DeclarationUUID:       r.DeclarationUUID,
			DeclarationIdentifier: r.DeclarationIdentifier,
			DeclarationName:       r.DeclarationName,
			TeamID:                r.TeamID,
			Token:                 r.Token,
			Scope:                 r.Scope,
		}
		if r.SecretsUpdatedAt.Valid {
			t := r.SecretsUpdatedAt.Time
			d.SecretsUpdatedAt = &t
		}
		byUUID[r.DeclarationUUID] = d
		out = append(out, d)
	}

	// Declaration label assignments live in their own table —
	// mdm_declaration_labels — NOT mdm_configuration_profile_labels.
	// The two tables have separate schemas and FK relationships:
	// declaration labels FK to mdm_apple_declarations.declaration_uuid,
	// profile labels FK to mdm_apple_configuration_profiles.profile_uuid.
	// Querying the wrong table returns zero rows for declarations.
	const labelStmt = `
		SELECT
			mdl.apple_declaration_uuid AS entity_uuid,
			mdl.label_id               AS label_id,
			mdl.exclude                AS exclude,
			mdl.require_all            AS require_all,
			lbl.created_at             AS label_created_at,
			COALESCE(lbl.label_membership_type, 0) AS label_membership_type
		FROM mdm_declaration_labels mdl
		LEFT JOIN labels lbl ON lbl.id = mdl.label_id
	`

	type labelRow struct {
		EntityUUID          string        `db:"entity_uuid"`
		LabelID             sql.NullInt64 `db:"label_id"`
		Exclude             bool          `db:"exclude"`
		RequireAll          bool          `db:"require_all"`
		LabelCreatedAt      sql.NullTime  `db:"label_created_at"`
		LabelMembershipType int           `db:"label_membership_type"`
	}

	var labelRows []labelRow
	if err := sqlx.SelectContext(ctx, tx, &labelRows, labelStmt); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list apple declaration labels for reconcile")
	}

	type includeAccum struct {
		set   bool
		mode  fleet.AppleProfileIncludeMode
		mixed bool
	}
	includeModes := make(map[string]*includeAccum, len(byUUID))

	for _, lr := range labelRows {
		d, ok := byUUID[lr.EntityUUID]
		if !ok {
			continue
		}

		ref := fleet.AppleProfileLabelRef{
			LabelMembershipType: lr.LabelMembershipType,
		}
		if lr.LabelID.Valid {
			id := uint(lr.LabelID.Int64) //nolint:gosec // dismiss G115: labels.id is int unsigned in MySQL
			ref.LabelID = &id
		}
		if lr.LabelCreatedAt.Valid {
			ref.CreatedAt = lr.LabelCreatedAt.Time
		}

		if lr.Exclude {
			d.ExcludeLabels = append(d.ExcludeLabels, ref)
			continue
		}

		d.IncludeLabels = append(d.IncludeLabels, ref)

		var rowMode fleet.AppleProfileIncludeMode
		if lr.RequireAll {
			rowMode = fleet.AppleProfileIncludeAll
		} else {
			rowMode = fleet.AppleProfileIncludeAny
		}

		ia := includeModes[lr.EntityUUID]
		if ia == nil {
			ia = &includeAccum{}
			includeModes[lr.EntityUUID] = ia
		}
		if !ia.set {
			ia.mode = rowMode
			ia.set = true
		} else if ia.mode != rowMode {
			ia.mixed = true
		}
	}

	for uuid, ia := range includeModes {
		d := byUUID[uuid]
		if d == nil {
			// Should never happen, so not worth logging anything here.
			continue
		}
		if ia.mixed {
			d.IncludeLabels = nil
			d.IncludeMode = fleet.AppleProfileIncludeNone

			errMsg := "apple declaration has mixed include label modes; ignoring include labels"
			ds.logger.ErrorContext(ctx, errMsg, "declaration_uuid", uuid, "fleet_id", d.TeamID)
			ctxerr.Handle(ctx, ctxerr.New(ctx, errMsg))
			continue
		}
		d.IncludeMode = ia.mode
	}

	// Mark declarations that reference Fleet variables. The batched DDM
	// reconciler uses this to set host_mdm_apple_declarations.variables_updated_at
	// on install rows, mirroring the legacy setVariablesUpdatedAtForDeclarations.
	declUUIDs := make([]string, 0, len(byUUID))
	for u := range byUUID {
		declUUIDs = append(declUUIDs, u)
	}
	if len(declUUIDs) > 0 {
		// A variable may live only in the custom activation, which is recorded
		// against apple_ddm_activation_uuid. Missing those leaves the owning
		// declaration unstamped, so the host never re-fetches when the value
		// changes.
		const varsStmt = `
SELECT DISTINCT apple_declaration_uuid AS declaration_uuid
FROM mdm_configuration_profile_variables
WHERE apple_declaration_uuid IN (?)
UNION
SELECT DISTINCT act.declaration_uuid
FROM mdm_configuration_profile_variables v
	JOIN mdm_apple_ddm_activations act ON act.activation_uuid = v.apple_ddm_activation_uuid
WHERE act.declaration_uuid IN (?)`
		q, args, err := sqlx.In(varsStmt, declUUIDs, declUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build apple declaration variables query")
		}
		var withVars []string
		if err := sqlx.SelectContext(ctx, tx, &withVars, q, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select apple declarations with fleet variables")
		}
		for _, u := range withVars {
			if d, ok := byUUID[u]; ok {
				d.HasFleetVariables = true
			}
		}

		// Custom host vitals ($FLEET_HOST_VITAL_<id>) are a separate variable
		// namespace that isn't recorded in mdm_configuration_profile_variables, so
		// detect them by scanning the declaration body. Marking them
		// HasFleetVariables makes the reconciler stamp variables_updated_at, which
		// (a) lets handleDeclarationItems load raw_json and drop declarations it
		// can't resolve for a host from the manifest, and (b) cache-busts the DDM
		// token so a per-host value change is re-delivered. INSTR matches the
		// prefix without the leading '$' so it catches both $FOO and ${FOO} forms.
		const vitalsStmt = `SELECT declaration_uuid FROM mdm_apple_declarations WHERE declaration_uuid IN (?) AND INSTR(raw_json, ?) > 0`
		q, args, err = sqlx.In(vitalsStmt, declUUIDs, fleet.CustomHostVitalPrefix)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build apple declaration custom host vitals query")
		}
		var withVitals []string
		if err := sqlx.SelectContext(ctx, tx, &withVitals, q, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select apple declarations with custom host vitals")
		}
		for _, u := range withVitals {
			if d, ok := byUUID[u]; ok {
				d.HasFleetVariables = true
			}
		}

		// Same scan against custom activations: they're expanded at delivery like
		// the declaration body, so a vital referenced only from the activation
		// still has to stamp variables_updated_at on the owning declaration.
		const actVitalsStmt = `SELECT declaration_uuid FROM mdm_apple_ddm_activations WHERE declaration_uuid IN (?) AND INSTR(raw_json, ?) > 0`
		q, args, err = sqlx.In(actVitalsStmt, declUUIDs, fleet.CustomHostVitalPrefix)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build activation custom host vitals query")
		}
		var actWithVitals []string
		if err := sqlx.SelectContext(ctx, tx, &actWithVitals, q, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select activations with custom host vitals")
		}
		for _, u := range actWithVitals {
			if d, ok := byUUID[u]; ok {
				d.HasFleetVariables = true
			}
		}

		// For declarations that reference DDM assets, load the most recent
		// uploaded_at across their referenced assets. The reconciler stamps this
		// onto host_mdm_apple_declarations.assets_updated_at so that editing an
		// asset (which bumps its uploaded_at) re-syncs the referencing declaration
		// even when the declaration itself is unchanged. Mirrors the
		// variables_updated_at handling above.
		const assetsStmt = `
			SELECT r.declaration_uuid, MAX(a.uploaded_at) AS assets_updated_at
			FROM mdm_apple_declaration_asset_references r
			JOIN mdm_apple_declaration_assets a ON a.asset_uuid = r.asset_uuid
			WHERE r.declaration_uuid IN (?)
			GROUP BY r.declaration_uuid`
		aq, aargs, err := sqlx.In(assetsStmt, declUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build apple declaration assets query")
		}
		type assetRow struct {
			DeclarationUUID string       `db:"declaration_uuid"`
			AssetsUpdatedAt sql.NullTime `db:"assets_updated_at"`
		}
		var assetRows []assetRow
		if err := sqlx.SelectContext(ctx, tx, &assetRows, aq, aargs...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select apple declarations with ddm assets")
		}
		for _, ar := range assetRows {
			if d, ok := byUUID[ar.DeclarationUUID]; ok && ar.AssetsUpdatedAt.Valid {
				t := ar.AssetsUpdatedAt.Time
				d.AssetsUpdatedAt = &t
			}
		}

		// Same idea for a custom activation: editing it bumps its uploaded_at,
		// which re-syncs the declaration it activates.
		// GREATEST so a secret re-stamp counts as a change even when the
		// activation itself wasn't re-uploaded. COALESCE because GREATEST
		// returns NULL if any argument is NULL.
		const activationsStmt = `
			SELECT declaration_uuid,
				GREATEST(uploaded_at, COALESCE(secrets_updated_at, uploaded_at)) AS activation_updated_at
			FROM mdm_apple_ddm_activations
			WHERE declaration_uuid IN (?)`
		cq, cargs, err := sqlx.In(activationsStmt, declUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build apple declaration activations query")
		}
		type activationRow struct {
			DeclarationUUID     string       `db:"declaration_uuid"`
			ActivationUpdatedAt sql.NullTime `db:"activation_updated_at"`
		}
		var activationRows []activationRow
		if err := sqlx.SelectContext(ctx, tx, &activationRows, cq, cargs...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select apple declarations with custom activations")
		}
		for _, cr := range activationRows {
			if d, ok := byUUID[cr.DeclarationUUID]; ok && cr.ActivationUpdatedAt.Valid {
				t := cr.ActivationUpdatedAt.Time
				d.ActivationUpdatedAt = &t
			}
		}

		// A declaration whose activation uses Fleet variables needs the same
		// per-host token busting as one that uses them itself.
		const actVarsStmt = `
			SELECT DISTINCT a.declaration_uuid
			FROM mdm_apple_ddm_activations a
			JOIN mdm_configuration_profile_variables v ON v.apple_ddm_activation_uuid = a.activation_uuid
			WHERE a.declaration_uuid IN (?)`
		avq, avargs, err := sqlx.In(actVarsStmt, declUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build apple activation variables query")
		}
		var withActVars []string
		if err := sqlx.SelectContext(ctx, tx, &withActVars, avq, avargs...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select apple activations with fleet variables")
		}
		for _, u := range withActVars {
			if d, ok := byUUID[u]; ok {
				d.HasFleetVariables = true
			}
		}
	}

	return out, nil
}

// bulkGetHostMDMAppleDeclarationsByUUIDsTransaction returns the current
// host_mdm_apple_declarations rows for the given host UUIDs, grouped by
// host UUID. Mirrors bulkGetHostMDMAppleProfilesByUUIDsTransaction.
func (ds *Datastore) bulkGetHostMDMAppleDeclarationsByUUIDsTransaction(
	ctx context.Context,
	tx common_mysql.DBReadTx,
	hostUUIDs []string,
) (map[string][]*fleet.MDMAppleHostDeclaration, error) {
	out := make(map[string][]*fleet.MDMAppleHostDeclaration, len(hostUUIDs))
	if len(hostUUIDs) == 0 {
		return out, nil
	}

	// host_mdm_apple_declarations.token is binary(16). Selecting it
	// directly lets the MySQL driver return raw bytes that sqlx scans
	// into MDMAppleHostDeclaration.Token (string holding raw bytes) —
	// matching how the legacy DDM code reads the same column. The diff
	// in computeAppleDeclarationDeltas compares this against
	// AppleDeclarationForReconcile.Token ([]byte, also raw bytes), so
	// both sides are the same 16-byte binary content.
	const stmt = `
		SELECT
			host_uuid,
			declaration_uuid,
			declaration_identifier,
			declaration_name,
			status,
			operation_type,
			COALESCE(detail, '') AS detail,
			token,
			secrets_updated_at,
			variables_updated_at,
			assets_updated_at,
			activation_updated_at,
			scope
		FROM host_mdm_apple_declarations
		WHERE host_uuid IN (?)
	`

	const chunk = 5000

	for i := 0; i < len(hostUUIDs); i += chunk {
		end := min(i+chunk, len(hostUUIDs))
		batch := hostUUIDs[i:end]

		q, args, err := sqlx.In(stmt, batch)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "build host mdm apple declarations query")
		}

		var rows []*fleet.MDMAppleHostDeclaration
		if err := sqlx.SelectContext(ctx, tx, &rows, q, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "select host mdm apple declarations")
		}

		for _, r := range rows {
			out[r.HostUUID] = append(out[r.HostUUID], r)
		}
	}

	return out, nil
}

// BulkDeleteMDMAppleHostDeclarations removes the given host declaration rows by
// (host_uuid, declaration_uuid). It is used to clean up user-scoped
// declarations that can't be delivered because the host has no user channel
// (mirroring how the profile reconciler cleans up undeliverable user-scoped
// profiles), so they don't linger as permanent "pending" rows.
func (ds *Datastore) BulkDeleteMDMAppleHostDeclarations(ctx context.Context, rows []*fleet.MDMAppleHostDeclaration) error {
	if len(rows) == 0 {
		return nil
	}
	const batchSize = 1000
	for i := 0; i < len(rows); i += batchSize {
		end := min(i+batchSize, len(rows))
		batch := rows[i:end]

		var sb strings.Builder
		args := make([]any, 0, len(batch)*2)
		hostUUIDs := make([]string, 0, len(batch))
		for _, r := range batch {
			sb.WriteString("(?,?),")
			args = append(args, r.HostUUID, r.DeclarationUUID)
			hostUUIDs = append(hostUUIDs, r.HostUUID)
		}
		stmt := fmt.Sprintf(
			`DELETE FROM host_mdm_apple_declarations WHERE (host_uuid, declaration_uuid) IN (%s)`,
			strings.TrimSuffix(sb.String(), ","),
		)
		if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "bulk delete host mdm apple declarations")
		}
		if err := appleDeclarationsStatusRollup.refreshDB(ctx, ds.writer(ctx), hostUUIDs, false); err != nil {
			return ctxerr.Wrap(ctx, err, "updating apple declarations status rollup after bulk delete")
		}
	}
	return nil
}

// GetAppleDeclarationReconcileSnapshot is the DDM counterpart of
// GetAppleProfileReconcileSnapshot. It loads the bounded host window, every
// Apple declaration (with label assignments), host↔label memberships
// restricted to labels referenced by those declarations, and current
// host_mdm_apple_declarations rows for the hosts in the window. All reads
// run inside a single read-only transaction so they observe one MySQL
// snapshot.
//
// When the host window is empty the remaining queries are skipped.
func (ds *Datastore) GetAppleDeclarationReconcileSnapshot(
	ctx context.Context,
	afterHostUUID string,
	batchSize int,
) (
	hosts []*fleet.AppleHostReconcileInfo,
	allDecls []*fleet.AppleDeclarationForReconcile,
	hostLabels map[uint]map[uint]struct{},
	currentByHost map[string][]*fleet.MDMAppleHostDeclaration,
	pageFull bool,
	err error,
) {
	err = ds.withReadTx(ctx, func(tx common_mysql.DBReadTx) error {
		var inner error
		hosts, pageFull, inner = ds.listAppleMDMHostsForReconcileBatchTransaction(ctx, tx, afterHostUUID, batchSize)
		if inner != nil {
			return inner
		}
		if len(hosts) == 0 {
			return nil
		}

		allDecls, inner = ds.listAppleDeclarationsForReconcileTransaction(ctx, tx)
		if inner != nil {
			return inner
		}

		hostIDs := make([]uint, 0, len(hosts))
		hostUUIDs := make([]string, 0, len(hosts))
		for _, h := range hosts {
			hostIDs = append(hostIDs, h.HostID)
			hostUUIDs = append(hostUUIDs, h.UUID)
		}

		labelIDSet := make(map[uint]struct{})
		for _, d := range allDecls {
			for _, lr := range d.IncludeLabels {
				if lr.LabelID != nil {
					labelIDSet[*lr.LabelID] = struct{}{}
				}
			}
			for _, lr := range d.ExcludeLabels {
				if lr.LabelID != nil {
					labelIDSet[*lr.LabelID] = struct{}{}
				}
			}
		}
		labelIDs := make([]uint, 0, len(labelIDSet))
		for id := range labelIDSet {
			labelIDs = append(labelIDs, id)
		}

		hostLabels, inner = ds.bulkGetHostLabelMembershipsTransaction(ctx, tx, hostIDs, labelIDs)
		if inner != nil {
			return inner
		}

		currentByHost, inner = ds.bulkGetHostMDMAppleDeclarationsByUUIDsTransaction(ctx, tx, hostUUIDs)
		return inner
	})
	if err != nil {
		return nil, nil, nil, nil, false, ctxerr.Wrap(ctx, err, "apple declaration reconcile snapshot")
	}
	return hosts, allDecls, hostLabels, currentByHost, pageFull, nil
}

// GetMDMAppleDeclarationReconcileCursor / SetMDMAppleDeclarationReconcileCursor
// mirror the profile cursor helpers — bare mysql.Datastore is a no-op, the
// mysqlredis wrapper backs both with Redis under a separate key so the
// profile and declaration cursors advance independently.
func (ds *Datastore) GetMDMAppleDeclarationReconcileCursor(_ context.Context) (string, error) {
	return "", nil
}

func (ds *Datastore) SetMDMAppleDeclarationReconcileCursor(_ context.Context, _ string) error {
	return nil
}

// BulkUpsertMDMAppleHostDeclarations writes the given host declaration
// rows, setting status / operation_type / token / secrets_updated_at.
// The Status, OperationType and Token fields on each row are used
// directly (per-row), unlike the legacy
// mdmAppleBatchSetPendingHostDeclarationsDB which forces a single
// status across all rows. Used by the batched DDM reconciler.
func (ds *Datastore) BulkUpsertMDMAppleHostDeclarations(
	ctx context.Context,
	rows []*fleet.MDMAppleHostDeclaration,
) error {
	if len(rows) == 0 {
		return nil
	}

	const baseStmt = `
		INSERT INTO host_mdm_apple_declarations
		  (host_uuid, declaration_uuid, declaration_identifier, declaration_name,
		   status, operation_type, token, secrets_updated_at, variables_updated_at, assets_updated_at,
		   activation_updated_at, scope)
		VALUES %s
		ON DUPLICATE KEY UPDATE
		  status = VALUES(status),
		  operation_type = VALUES(operation_type),
		  token = VALUES(token),
		  declaration_identifier = VALUES(declaration_identifier),
		  declaration_name = VALUES(declaration_name),
		  secrets_updated_at = VALUES(secrets_updated_at),
		  variables_updated_at = VALUES(variables_updated_at),
		  assets_updated_at = VALUES(assets_updated_at),
		  activation_updated_at = VALUES(activation_updated_at),
		  scope = VALUES(scope)
	`

	const batchSize = 1000
	for i := 0; i < len(rows); i += batchSize {
		end := min(i+batchSize, len(rows))
		batch := rows[i:end]

		valueParts := make([]string, 0, len(batch))
		// Keep the per-row placeholder count under 60: MySQL caps a prepared
		// statement at 65535 placeholders, and each batch binds batchSize rows.
		args := make([]any, 0, len(batch)*12)
		batchByKey := make(map[string]*fleet.MDMAppleHostDeclaration, len(batch))
		hostUUIDs := make([]string, 0, len(batch))
		for _, r := range batch {
			hostUUIDs = append(hostUUIDs, r.HostUUID)
			// Scope defaults to System
			scope := r.Scope
			if scope == "" {
				scope = fleet.PayloadScopeSystem
			}
			valueParts = append(valueParts, "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
			args = append(
				args,
				r.HostUUID, r.DeclarationUUID, r.Identifier, r.Name,
				r.Status, r.OperationType, r.Token, r.SecretsUpdatedAt, r.VariablesUpdatedAt, r.AssetsUpdatedAt,
				r.ActivationUpdatedAt, scope,
			)
			batchByKey[fmt.Sprintf("%s\n%s", r.HostUUID, r.DeclarationUUID)] = r
		}

		stmt := fmt.Sprintf(baseStmt, strings.Join(valueParts, ","))
		err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
			if _, ierr := tx.ExecContext(ctx, stmt, args...); ierr != nil {
				return ierr
			}
			if ierr := cleanUpDuplicateRemoveInstall(ctx, tx, batchByKey); ierr != nil {
				return ierr
			}
			return appleDeclarationsStatusRollup.refreshDB(ctx, tx, hostUUIDs, true)
		})
		if err != nil {
			return ctxerr.Wrap(ctx, err, "bulk upsert mdm apple host declarations")
		}
	}
	return nil
}
