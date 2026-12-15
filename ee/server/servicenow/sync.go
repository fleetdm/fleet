// Package servicenow sends host and software vitals to a ServiceNow instance
// through its Identification and Reconciliation Engine (IRE).
package servicenow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service/externalsvc"
	"golang.org/x/sync/errgroup"
)

const (
	hostPageSize = 100
	// parallelRequests is how many host pages are sent at once. Four ran as
	// fast as one on a small instance, and eight started to slow down.
	parallelRequests = 4
	// maxRunTime leaves the next hourly run room to start. It skips what this
	// run already sent, so it continues where this one stopped.
	maxRunTime = 55 * time.Minute
	// refreshAfter is the longest a host that keeps checking in goes without
	// a write. ServiceNow only moves a CI's "Most recent discovery" on a write.
	refreshAfter = 25 * time.Hour

	classComputer = "cmdb_ci_computer"
	classHandheld = "cmdb_ci_handheld_computing"

	timeFormat = "2006-01-02 15:04:05"
	dateFormat = "2006-01-02"
)

type Syncer struct {
	ds          fleet.Datastore
	newActivity fleet.NewActivityFunc
	logger      *slog.Logger
	now         func() time.Time
}

func NewSyncer(ds fleet.Datastore, newActivity fleet.NewActivityFunc, logger *slog.Logger) *Syncer {
	return &Syncer{ds: ds, newActivity: newActivity, logger: logger, now: time.Now}
}

// Sync returns an error only for Fleet's own failures. A failure on the
// ServiceNow side is stored and reported as an activity instead, once per
// streak of failed runs.
func (s *Syncer) Sync(ctx context.Context) error {
	cfg, err := s.ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get app config")
	}
	conn := cfg.Integrations.ServiceNow

	status, err := s.ds.ServiceNowSyncStatus(ctx)
	if err != nil && !fleet.IsNotFound(err) {
		return ctxerr.Wrap(ctx, err, "get servicenow sync status")
	}

	if conn == nil {
		if status == nil {
			return nil
		}
		return ctxerr.Wrap(ctx, s.ds.ResetServiceNowSync(ctx, ""), "forget servicenow sync")
	}
	if status == nil || status.URL != conn.URL {
		if err := s.ds.ResetServiceNowSync(ctx, conn.URL); err != nil {
			return ctxerr.Wrap(ctx, err, "reset servicenow sync")
		}
		status = &fleet.ServiceNowSyncStatus{URL: conn.URL, State: fleet.ServiceNowStateSyncing}
	}

	syncErr := s.run(ctx, conn)
	if ctx.Err() != nil {
		// A request cut short by a shutdown looks like a ServiceNow failure.
		return ctx.Err()
	}
	if _, fromServiceNow := errors.AsType[*externalsvc.ServiceNowError](syncErr); syncErr != nil && !fromServiceNow {
		return syncErr
	}

	if syncErr != nil {
		s.logger.WarnContext(ctx, "servicenow sync failed", "err", syncErr)
		if status.State != fleet.ServiceNowStateFailing {
			// Before the state is saved: if this fails, the next run still sees the start of a streak.
			if err := s.newActivity(ctx, nil, fleet.ActivityTypeFailedServiceNowSync{Error: syncErr.Error()}); err != nil {
				return ctxerr.Wrap(ctx, err, "create failed servicenow sync activity")
			}
		}
	}
	return ctxerr.Wrap(ctx, s.ds.SetServiceNowSyncResult(ctx, syncErr, s.now()), "save servicenow sync result")
}

type run struct {
	ds       fleet.Datastore
	client   *externalsvc.ServiceNow
	logger   *slog.Logger
	now      func() time.Time
	start    time.Time
	handheld bool
	refs     *references

	mu sync.Mutex
	// sysIDs holds the CIs written in this run, because the software pass may
	// list hosts from a replica that hasn't caught up with the computers pass.
	sysIDs map[uint]string
	// claimed holds which host is writing each CI in this run. Pages run in
	// parallel, and two hosts that match the same CI can be in different pages.
	claimed   map[string]uint
	sent      int
	rejected  int
	rejection error
}

func (s *Syncer) run(ctx context.Context, conn *fleet.ServiceNowIntegration) error {
	client, err := externalsvc.NewServiceNowClient(conn.URL, conn.APIKey)
	if err != nil {
		return &externalsvc.ServiceNowError{Err: err}
	}
	r := &run{ds: s.ds, client: client, logger: s.logger, now: s.now, start: s.now(), sysIDs: map[uint]string{}, claimed: map[string]uint{}}

	if r.handheld, err = client.TableExists(ctx, classHandheld); err != nil {
		return err
	}
	// An instance without Software Asset Management has no software table.
	// That isn't a failure: computers still sync.
	software, err := client.TableExists(ctx, tableSoftware)
	if snErr, ok := errors.AsType[*externalsvc.ServiceNowError](err); ok && snErr.StatusCode == http.StatusForbidden {
		return fmt.Errorf("couldn't read the software installation table (%s). The integration user needs a Software Asset Management role: %w", tableSoftware, err)
	}
	if err != nil {
		return err
	}
	if r.refs, err = newReferences(ctx, client); err != nil {
		return err
	}

	// Computers go first so a long first sync lands all hardware before any software.
	if err := r.eachPage(ctx, r.writeComputers); err != nil {
		return err
	}
	if software && !r.outOfTime() {
		if err := r.eachPage(ctx, r.writeSoftware); err != nil {
			return err
		}
	}

	if r.sent > 0 && r.rejected == r.sent {
		return &externalsvc.ServiceNowError{Err: fmt.Errorf("ServiceNow rejected every record: %w", r.rejection)}
	}
	return nil
}

func (r *run) outOfTime() bool {
	return r.now().Sub(r.start) >= maxRunTime
}

func (r *run) eachPage(ctx context.Context, work func(context.Context, []*fleet.ServiceNowHost) error) error {
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(parallelRequests)
	var (
		afterID uint
		listErr error
	)
	for !r.outOfTime() && gctx.Err() == nil {
		hosts, err := r.ds.ListServiceNowHosts(gctx, afterID, hostPageSize)
		if err != nil {
			listErr = ctxerr.Wrap(ctx, err, "list hosts for servicenow")
			break
		}
		if len(hosts) == 0 {
			break
		}
		afterID = hosts[len(hosts)-1].ID
		g.Go(func() error { return work(gctx, hosts) })
	}
	// A worker's error cancels gctx, which also fails the listing, so the worker's error is the cause.
	if err := g.Wait(); err != nil {
		return err
	}
	return listErr
}

func (r *run) accepted() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent++
}

// rejected records are retried on the next sync. One of them doesn't fail the
// sync, so a single bad host can't hide a real outage behind a constant failure.
func (r *run) reject(ctx context.Context, hostID uint, err error) {
	r.logger.WarnContext(ctx, "servicenow rejected a host's record", "host_id", hostID, "err", err)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent++
	r.rejected++
	if r.rejection == nil {
		r.rejection = err
	}
}

// reserve reports whether the host is the first in this run to claim the CI.
// A host that isn't waits for the next run, which sees the other host's link
// and decides between them.
func (r *run) reserve(hostID uint, claimKey string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if holder, ok := r.claimed[claimKey]; ok && holder != hostID {
		return false
	}
	r.claimed[claimKey] = hostID
	return true
}

func (r *run) linked(hostID uint, sysID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sysIDs[hostID] = sysID
}

func (r *run) sysID(h *fleet.ServiceNowHost) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id, ok := r.sysIDs[h.ID]; ok {
		return id
	}
	if h.ExternalID != nil {
		return *h.ExternalID
	}
	return ""
}

// classes returns the current class of each CI that still exists.
func (r *run) classes(ctx context.Context, sysIDs []string) (map[string]string, error) {
	classes := make(map[string]string, len(sysIDs))
	if len(sysIDs) == 0 {
		return classes, nil
	}
	rows, err := r.client.Query(ctx, "cmdb_ci", in("sys_id", sysIDs), "sys_id", "sys_class_name")
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if class := row["sys_class_name"]; class != "" {
			classes[row["sys_id"]] = class
		}
	}
	return classes, nil
}
