package etag_invalidate

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/fleet"
)

// Datastore decorates a fleet.Datastore so that every successful
// config-affecting write fires the appropriate ETag invalidation (see the
// package docs for the deployment-wide vs per-host split).
//
// ADDING A DATASTORE METHOD: decide whether it can change what
// Service.GetClientConfig returns — agent options (global or team), scheduled
// reports, or label membership that reports are scoped to. Indirect
// changes count: a method that edits a label a report targets changes the
// config for every host whose membership shifts.
//
// If it can, declare it here and invalidate after the inner call succeeds, then
// add a case to deploymentHookCases or perHostHookCases in the tests —
// TestEveryWrappedMethodHasAHookCase requires one, so a wrapper cannot be
// declared without proving it fires.
//
// If it cannot, do nothing: this type embeds fleet.Datastore, so the method is
// promoted and passes straight through. That convenience is also the trap —
// forgetting to wrap a config-affecting write produces no compile error and no
// test failure, just hosts told {"etag":"ok"} against a config that changed,
// until the backstop TTL expires up to an hour later. Nothing detects that
// automatically; reflection cannot distinguish a promoted method from a
// declared one, and snapshotting fleet.Datastore was tried and rejected as too
// noisy to be trustworthy (see coverage_test.go). It is a review concern.
type Datastore struct {
	fleet.Datastore
	store  fleet.ConfigETagStore
	logger *slog.Logger
	// errLogLast rate-limits invalidation-failure error logging (unix
	// seconds of the last emitted line). Per-host invalidations run at
	// fleet scale on every label cycle; during a Redis outage, unlimited
	// error logging would emit at that same volume.
	errLogLast atomic.Int64
}

// New wraps ds. The decorator is wired only when the config ETag feature is
// effectively enabled (osquery.config_etags AND osquery.redis_config_etags):
// with the feature off, no config ETag Redis I/O may happen at all, hooks
// included. Flipping the feature on later is still safe because every
// enabling boot bumps the ETag generation before serving (see initRedis), so
// records from a window without these hooks can never validate.
func New(ds fleet.Datastore, store fleet.ConfigETagStore, logger *slog.Logger) *Datastore {
	return &Datastore{
		Datastore: ds,
		store:     store,
		logger:    logger,
	}
}

// logErrRateLimited logs invalidation failures at most once per 30 seconds
// per Fleet instance.
func (d *Datastore) logErrRateLimited(ctx context.Context, msg string, args ...any) {
	const minInterval = 30 // seconds
	now := time.Now().Unix()
	last := d.errLogLast.Load()
	if now-last >= minInterval && d.errLogLast.CompareAndSwap(last, now) {
		d.logger.ErrorContext(ctx, msg, args...)
	}
}

// invalidate bumps the deployment ETag generation and arms the write fence.
// Errors are logged, never returned: config delivery must not depend on
// Redis health, and the ETag store fails open (see package docs).
//
// Every arming logs its source at Info — deployment-wide invalidations are
// infrequent administrative operations by design, so this logging is
// bounded, and it is the production tripwire for the package's HARD RULE
// (routine label traffic must never appear here).
func (d *Datastore) invalidate(ctx context.Context, reason string) {
	if err := d.store.Invalidate(ctx); err != nil {
		d.logger.ErrorContext(ctx, "config etag invalidation failed; stored etags will expire via backstop TTL",
			"reason", reason, "err", err)
		return
	}
	d.logger.InfoContext(ctx, "config etag deployment invalidation (write fence armed)",
		"source", reason)
}

// invalidateAndResetLabelScopes additionally drops the cached label-scope
// mode state — query CRUD can add/remove label-scoped reports (query_labels
// rows) and label deletion can cascade them away, either of which changes
// the shared-vs-per-host mode selection. Prompt reset matters: a stale
// "shared" answer combined with a newly host-specific config could let
// team-shared keys be trusted once the fence expires.
func (d *Datastore) invalidateAndResetLabelScopes(ctx context.Context, reason string) {
	d.invalidate(ctx, reason)
	if err := d.store.ResetLabelScopes(ctx); err != nil {
		d.logger.ErrorContext(ctx, "config etag label scopes reset failed; state will expire via its TTL",
			"reason", reason, "err", err)
	}
}

// invalidateHost deletes the host's per-host ETag record and arms its 30s
// publish quarantine. Errors are rate-limited-logged and swallowed: label
// persistence must never fail because Redis is unreachable — the record's
// jittered backstop TTL bounds the resulting staleness. Rate limiting
// matters here specifically because this path runs at fleet scale on every
// label cycle; a Redis outage must not log at that volume (failure counts
// are in the store's invalidations_total{result="error"} metric).
func (d *Datastore) invalidateHost(ctx context.Context, hostID uint, reason string) {
	if err := d.store.InvalidateHost(ctx, hostID); err != nil {
		d.logErrRateLimited(ctx, "config etag host invalidation failed; record will expire via backstop TTL",
			"reason", reason, "host_id", hostID, "err", err)
	}
}

// ///////////////////////////////////////////////////////////////////////////
// App config: global agent options, features, server settings
// (queryReportsDisabled, which changes report eligibility), all of which
// alter the rendered osquery config.
// ///////////////////////////////////////////////////////////////////////////

// SaveAppConfig skips the invalidation when the saved config equals the stored
// one: runServeCmd saves it on every boot to persist the recomputed MDM flags,
// which rarely change, and each deployment-wide invalidation forces a full
// config rebuild on every host.
func (d *Datastore) SaveAppConfig(ctx context.Context, info *fleet.AppConfig) error {
	unchanged := d.appConfigUnchanged(ctx, info)
	if err := d.Datastore.SaveAppConfig(ctx, info); err != nil {
		return err
	}
	if !unchanged {
		d.invalidate(ctx, "SaveAppConfig")
	}
	return nil
}

// appConfigUnchanged reports false whenever it cannot prove equality, so a
// failure here only costs an extra invalidation.
func (d *Datastore) appConfigUnchanged(ctx context.Context, info *fleet.AppConfig) bool {
	readCtx := ctxdb.BypassCachedMysql(ctxdb.RequirePrimary(ctx, true), true)
	stored, err := d.Datastore.AppConfig(readCtx)
	if err != nil {
		return false
	}
	storedJSON, err := json.Marshal(stored)
	if err != nil {
		return false
	}
	newJSON, err := json.Marshal(info)
	if err != nil {
		return false
	}
	return bytes.Equal(storedJSON, newJSON)
}

// ///////////////////////////////////////////////////////////////////////////
// Teams: team agent options and team features live on the team record.
// ///////////////////////////////////////////////////////////////////////////

func (d *Datastore) NewTeam(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
	t, err := d.Datastore.NewTeam(ctx, team)
	if err != nil {
		return nil, err
	}
	d.invalidate(ctx, "NewTeam")
	return t, nil
}

func (d *Datastore) SaveTeam(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
	t, err := d.Datastore.SaveTeam(ctx, team)
	if err != nil {
		return nil, err
	}
	d.invalidate(ctx, "SaveTeam")
	return t, nil
}

func (d *Datastore) DeleteTeam(ctx context.Context, tid uint) error {
	if err := d.Datastore.DeleteTeam(ctx, tid); err != nil {
		return err
	}
	d.invalidate(ctx, "DeleteTeam")
	return nil
}

// ///////////////////////////////////////////////////////////////////////////
// Queries (reports): their schedules feed ListScheduledQueriesForAgents,
// which produces the "Global" and "team-<id>" packs in the config. Query
// CRUD also resets the cached label-scope mode state because it can add or
// remove LABEL-SCOPED reports (query_labels rows), which flips scopes
// between shared and per-host mode.
// ///////////////////////////////////////////////////////////////////////////

func (d *Datastore) ApplyQueries(ctx context.Context, authorID uint, queries []*fleet.Query, queriesToDiscardResults map[uint]struct{}) error {
	err := d.Datastore.ApplyQueries(ctx, authorID, queries, queriesToDiscardResults)
	// Invalidate even on error: batches commit independently, so earlier ones
	// may have changed reports.
	d.invalidateAndResetLabelScopes(ctx, "ApplyQueries")
	return err
}

func (d *Datastore) NewQuery(ctx context.Context, query *fleet.Query, opts ...fleet.OptionalArg) (*fleet.Query, error) {
	q, err := d.Datastore.NewQuery(ctx, query, opts...)
	if err != nil {
		return nil, err
	}
	// Config builds only read saved queries with an interval, so a live query
	// (unsaved) or an unscheduled report would force a fleet-wide rebuild for
	// no config change. Scheduling it later is an update (SaveQuery or
	// ApplyQueries), and both invalidate.
	if query.Saved && query.Interval > 0 {
		d.invalidateAndResetLabelScopes(ctx, "NewQuery")
	}
	return q, nil
}

func (d *Datastore) SaveQuery(ctx context.Context, query *fleet.Query, shouldDiscardResults bool, shouldDeleteStats bool) error {
	if err := d.Datastore.SaveQuery(ctx, query, shouldDiscardResults, shouldDeleteStats); err != nil {
		return err
	}
	d.invalidateAndResetLabelScopes(ctx, "SaveQuery")
	return nil
}

func (d *Datastore) DeleteQuery(ctx context.Context, teamID *uint, name string) error {
	if err := d.Datastore.DeleteQuery(ctx, teamID, name); err != nil {
		return err
	}
	d.invalidateAndResetLabelScopes(ctx, "DeleteQuery")
	return nil
}

func (d *Datastore) DeleteQueries(ctx context.Context, ids []uint) (uint, error) {
	n, err := d.Datastore.DeleteQueries(ctx, ids)
	if err != nil {
		return n, err
	}
	d.invalidateAndResetLabelScopes(ctx, "DeleteQueries")
	return n, nil
}

// ///////////////////////////////////////////////////////////////////////////
// Labels: deletion and manual membership edits.
// ///////////////////////////////////////////////////////////////////////////

// DeleteLabel is a REQUIRED hook, not an optional one: deleting a label
// cascades away its query_labels rows, which can instantly UNSCOPE a report
// (it then applies to every host) with no query CRUD and no membership
// persistence — a systematic invalidation gap otherwise. Label deletion is a
// rare admin action, so the deployment-wide invalidation costs nothing; the
// label-scope mode state is reset too, since the last label-scoped report of
// a scope may just have become unscoped.
func (d *Datastore) DeleteLabel(ctx context.Context, id uint) error {
	if err := d.Datastore.DeleteLabel(ctx, id); err != nil {
		return err
	}
	d.invalidateAndResetLabelScopes(ctx, "DeleteLabel")
	return nil
}

// ApplyLabelSpecs / ApplyLabelSpecsWithAuthor (the GitOps label path) can
// change membership IMMEDIATELY, not just label definitions: a label
// platform change deletes the label's entire membership, and a manual-label
// spec with a `hosts` field clears and replaces it. Removed hosts are not
// derivable from the specs (same removal-blindness as SaveLabel), and a host
// left evaluating no labels at all gets no routine per-host invalidation —
// so this is a systematic gap unless hooked. Spec application is an
// infrequent administrative/GitOps mutation, squarely inside the hard-rule
// carve-out: deployment-wide invalidation, plus a label-scope state reset
// since specs can alter which labels exist.
//
// NOTE: the MySQL ApplyLabelSpecs delegates to ApplyLabelSpecsWithAuthor on
// its own concrete receiver, so these two overrides can never both fire for
// one logical apply (and even if a future implementation changed that,
// doubled deployment invalidation is harmless).
func (d *Datastore) ApplyLabelSpecs(ctx context.Context, specs []*fleet.LabelSpec) error {
	if err := d.Datastore.ApplyLabelSpecs(ctx, specs); err != nil {
		return err
	}
	d.invalidateAndResetLabelScopes(ctx, "ApplyLabelSpecs")
	return nil
}

func (d *Datastore) ApplyLabelSpecsWithAuthor(ctx context.Context, specs []*fleet.LabelSpec, authorID *uint) error {
	if err := d.Datastore.ApplyLabelSpecsWithAuthor(ctx, specs, authorID); err != nil {
		return err
	}
	d.invalidateAndResetLabelScopes(ctx, "ApplyLabelSpecsWithAuthor")
	return nil
}

// SaveLabel uses the deployment-wide invalidation: for manual labels the
// supplied host list contains only the NEW membership — hosts REMOVED from
// the label (including clearing the list entirely) are absent from it, so
// per-host invalidation of the supplied IDs would miss exactly the hosts
// whose config shrank. Label edits are infrequent administrative operations
// (inside the hard-rule carve-out), and this avoids building an old-vs-new
// membership diff for a rare path. Label-QUERY edits alone would not need a
// hook (membership changes flow through subsequent evaluation cycles), but
// over-invalidating here is free.
func (d *Datastore) SaveLabel(ctx context.Context, label *fleet.Label, hostIDs []uint, teamFilter fleet.TeamFilter) (*fleet.LabelWithTeamName, []uint, error) {
	l, ids, err := d.Datastore.SaveLabel(ctx, label, hostIDs, teamFilter)
	if err != nil {
		return nil, nil, err
	}
	d.invalidate(ctx, "SaveLabel")
	return l, ids, nil
}

// UpdateLabelMembershipByHostIDs replaces a manual label's membership with
// the given host list — same removal blindness as SaveLabel, same
// deployment-wide answer.
func (d *Datastore) UpdateLabelMembershipByHostIDs(ctx context.Context, label fleet.Label, hostIds []uint, teamFilter fleet.TeamFilter) (*fleet.Label, []uint, error) {
	l, ids, err := d.Datastore.UpdateLabelMembershipByHostIDs(ctx, label, hostIds, teamFilter)
	if err != nil {
		return nil, nil, err
	}
	d.invalidate(ctx, "UpdateLabelMembershipByHostIDs")
	return l, ids, nil
}

// UpdateLabelMembershipByHostCriteria recomputes a host-vitals label's
// membership. It runs from a 5-MINUTE CRON for every host-vitals label, so
// it must follow the HARD RULE like the routine osquery paths: never the
// deployment-wide invalidation (the fence would be re-armed nearly
// continuously), and not all-members invalidation either (that would cold
// every member every 5 minutes). The datastore method computes and returns
// exactly the hosts whose membership VALUE changed, inside its own
// transaction — invalidate precisely those.
func (d *Datastore) UpdateLabelMembershipByHostCriteria(ctx context.Context, hvl fleet.HostVitalsLabel) (*fleet.Label, []uint, error) {
	label, changedHostIDs, err := d.Datastore.UpdateLabelMembershipByHostCriteria(ctx, hvl)
	if err != nil {
		return nil, nil, err
	}
	for _, hostID := range changedHostIDs {
		d.invalidateHost(ctx, hostID, "UpdateLabelMembershipByHostCriteria")
	}
	return label, changedHostIDs, nil
}

// AddLabelsToHost and RemoveLabelsFromHost carry the affected host directly:
// per-host invalidation, no deployment-wide cost.
func (d *Datastore) AddLabelsToHost(ctx context.Context, hostID uint, labelIDs []uint) error {
	if err := d.Datastore.AddLabelsToHost(ctx, hostID, labelIDs); err != nil {
		return err
	}
	d.invalidateHost(ctx, hostID, "AddLabelsToHost")
	return nil
}

func (d *Datastore) RemoveLabelsFromHost(ctx context.Context, hostID uint, labelIDs []uint) error {
	if err := d.Datastore.RemoveLabelsFromHost(ctx, hostID, labelIDs); err != nil {
		return err
	}
	d.invalidateHost(ctx, hostID, "RemoveLabelsFromHost")
	return nil
}

// ///////////////////////////////////////////////////////////////////////////
// Routine label result persistence — PER-HOST invalidation only (see the
// HARD RULE in the package docs), and only when membership actually changed.
// ///////////////////////////////////////////////////////////////////////////

// RecordLabelQueryExecutions is the synchronous label persistence path. The
// invalidation runs only after the underlying write commits — invalidating
// before commit would let an intervening build republish pre-change
// membership before the write completes.
func (d *Datastore) RecordLabelQueryExecutions(ctx context.Context, host *fleet.Host, results map[uint]*bool, t time.Time, deferredSaveHost bool) error {
	_, err := d.RecordLabelQueryExecutionsWithChanges(ctx, host, results, t, deferredSaveHost)
	return err
}

// RecordLabelQueryExecutionsWithChanges invalidates only when membership
// changed: every host re-reports its labels each label interval, and hosts
// enrolled together do so together, so invalidating on unchanged results
// rebuilds the whole fleet's configs on that schedule.
func (d *Datastore) RecordLabelQueryExecutionsWithChanges(ctx context.Context, host *fleet.Host, results map[uint]*bool, t time.Time, deferredSaveHost bool) (bool, error) {
	changed, err := d.Datastore.RecordLabelQueryExecutionsWithChanges(ctx, host, results, t, deferredSaveHost)
	// changed with an error means the membership commit succeeded and only
	// the deferred label_updated_at write failed.
	if changed {
		d.invalidateHost(ctx, host.ID, "RecordLabelQueryExecutions")
	}
	return changed, err
}
