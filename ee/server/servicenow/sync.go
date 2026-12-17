// Package servicenow sends host vitals to a ServiceNow instance through its
// Identification and Reconciliation Engine (IRE).
package servicenow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/WatchBeam/clock"
	"github.com/fleetdm/fleet/v4/pkg/str"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service/externalsvc"
	"golang.org/x/sync/errgroup"
)

const (
	hostPageSize = 100
	// batchSize is how many computers go in a write. Its result is up to 1 KB
	// per record, well under the client's response limit.
	batchSize = 100
	// ServiceNow's pool for API requests is small (typically four at once per
	// node, then a queue of 50, then 429s) and shared with the customer's other
	// integrations.
	// https://www.servicenow.com/docs/r/impact/io-semaphores-performance-metrics.html
	parallelRequests = 2
	// maxFailedBatches failed requests in a row means ServiceNow is down,
	// limiting Fleet or refusing its key, so the run stops instead of failing
	// for every host.
	maxFailedBatches = 3
	maxErrorBytes    = 4096
	// refreshAfter is the longest a host that keeps checking in goes without
	// a write. ServiceNow only moves a CI's "Most recent discovery" on a write.
	refreshAfter = 25 * time.Hour

	classComputer = "cmdb_ci_computer"
	timeFormat    = "2006-01-02 15:04:05"
)

var errConnectionChanged = errors.New("servicenow connection changed during the sync")

type Syncer struct {
	ds          fleet.Datastore
	newActivity fleet.NewActivityFunc
	logger      *slog.Logger
	clock       clock.Clock
}

func NewSyncer(ds fleet.Datastore, newActivity fleet.NewActivityFunc, logger *slog.Logger) *Syncer {
	return &Syncer{ds: ds, newActivity: newActivity, logger: logger, clock: clock.C}
}

// Sync returns an error only for Fleet's own failures. A failure on the
// ServiceNow side is stored and recorded as an activity instead, once per
// streak of failed runs.
//
// A run has no time limit: it ends when every host was looked at. Each batch
// saves what it sent, so a run that stops early is continued by the next one.
func (s *Syncer) Sync(ctx context.Context) error {
	cfg, err := s.ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get app config")
	}
	conn := cfg.Integrations.ServiceNow
	if conn == nil {
		return ctxerr.Wrap(ctx, s.ds.DeleteServiceNowHosts(ctx), "delete servicenow hosts")
	}

	status, err := s.ds.ServiceNowSyncStatus(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get servicenow sync status")
	}
	apiKey, err := s.ds.ServiceNowAPIKey(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get servicenow api key")
	}
	// Also true for the first run after a connection is saved, when the
	// stored URL is still empty.
	if status.URL != conn.URL {
		// What was sent belongs to another instance. An empty stored URL can
		// still have rows (a connection removed and saved again before a run),
		// so the delete always runs. The URL is saved last: if the delete
		// stops halfway, the next run still sees the old URL and deletes again.
		if err := s.ds.DeleteServiceNowHosts(ctx); err != nil {
			return ctxerr.Wrap(ctx, err, "delete servicenow hosts")
		}
		if err := s.ds.SetServiceNowSyncURL(ctx, conn.URL); err != nil {
			return ctxerr.Wrap(ctx, err, "set servicenow sync url")
		}
		status.State, status.HasSyncedHosts = fleet.ServiceNowStateSyncing, false
		// A replica that hasn't caught up would still show what was sent to the
		// other instance, and those hosts would be skipped.
		ctx = ctxdb.RequirePrimary(ctx, true)
	}

	syncErr := s.run(ctx, conn.URL, apiKey, status.HasSyncedHosts)
	if ctx.Err() != nil {
		// A request cut short by a shutdown looks like a ServiceNow failure.
		return ctx.Err()
	}
	_, fromServiceNow := errors.AsType[*externalsvc.ServiceNowError](syncErr)
	if syncErr == nil || fromServiceNow {
		// The connection can change after the last batch checked it, and this
		// run's result isn't the new connection's.
		if err := connectionChanged(ctx, s.ds, conn.URL); err != nil {
			syncErr, fromServiceNow = err, false
		}
	}
	switch {
	case errors.Is(syncErr, errConnectionChanged):
		// The next run starts over with the new connection.
		s.logger.InfoContext(ctx, "servicenow sync stopped: the connection changed")
		return nil
	case syncErr != nil && !fromServiceNow:
		return syncErr
	}

	state, message := fleet.ServiceNowStateSyncing, ""
	if syncErr != nil {
		s.logger.WarnContext(ctx, "servicenow sync failed", "err", syncErr)
		// ServiceNow's error has no size limit, and one too long to store would
		// keep the failure from being recorded.
		state, message = fleet.ServiceNowStateFailing, str.TruncateBytes(syncErr.Error(), maxErrorBytes, " [truncated]")
		if status.State != fleet.ServiceNowStateFailing {
			// Before the state is saved: if this fails, the next run still sees the start of a streak.
			if err := s.newActivity(ctx, nil, fleet.ActivityTypeFailedServiceNowSync{Error: message}); err != nil {
				return ctxerr.Wrap(ctx, err, "create failed servicenow sync activity")
			}
		}
	}
	return ctxerr.Wrap(ctx, s.ds.SetServiceNowSyncResult(ctx, state, message, s.clock.Now()), "save servicenow sync result")
}

type run struct {
	ds     fleet.Datastore
	client *externalsvc.ServiceNow
	logger *slog.Logger
	clock  clock.Clock
	// start is fixed for the run: a long run judges every host's daily refresh against the same moment.
	start time.Time
	url   string

	mu sync.Mutex
	// claimed holds which host is writing each CI in this run, and which one
	// holds each key ServiceNow would match a new record on. Batches run in
	// parallel, and two hosts that match the same CI can be in different ones.
	claimed map[string]uint
	// namesWithSerial holds the names of the hosts with a serial number that
	// passed through this run.
	namesWithSerial map[string]struct{}
	sent            int
	rejected        int
	rejection       error
	// acceptedBefore means ServiceNow accepted a host in an earlier run, and
	// rejectedKnown counts the rejected hosts among those it accepted.
	acceptedBefore bool
	rejectedKnown  int
	failedInARow   int
	// failure is the first batch failure. The run goes on past it, but it
	// wasn't a full pass, so it isn't a successful sync.
	failure error
}

func (s *Syncer) run(ctx context.Context, url, apiKey string, acceptedBefore bool) error {
	client, err := externalsvc.NewServiceNowClient(url, apiKey)
	if err != nil {
		return &externalsvc.ServiceNowError{Err: err}
	}
	r := &run{
		ds: s.ds, client: client, logger: s.logger, clock: s.clock, start: s.clock.Now(), url: url,
		claimed: map[string]uint{}, namesWithSerial: map[string]struct{}{}, acceptedBefore: acceptedBefore,
	}

	err = r.eachBatch(ctx)
	s.logger.InfoContext(ctx, "servicenow sync finished",
		"sent", r.sent, "rejected", r.rejected, "took", s.clock.Now().Sub(r.start), "err", err)
	switch {
	case err != nil:
		return err
	case r.failure != nil:
		return r.failure
	// Hosts ServiceNow never accepted, on a connection that accepted others,
	// are bad records and not a failed sync. They're sent on every run, so the
	// same failure would be recorded again and again.
	case r.sent > 0 && r.rejected == r.sent && (r.rejectedKnown > 0 || !r.acceptedBefore):
		return &externalsvc.ServiceNowError{Err: fmt.Errorf("ServiceNow rejected every record: %w", r.rejection)}
	}
	return nil
}

// eachBatch writes the hosts that need an update, batchSize at a time. Batches
// hold only those hosts so an hourly run with few changes makes few requests.
func (r *run) eachBatch(ctx context.Context) error {
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(parallelRequests)
	var (
		afterID   uint
		computers []*computer
		listErr   error
	)
	for gctx.Err() == nil {
		hosts, err := r.ds.ListServiceNowHostVitals(gctx, afterID, hostPageSize)
		if err != nil {
			listErr = ctxerr.Wrap(ctx, err, "list host vitals for servicenow")
			break
		}
		for _, h := range hosts {
			if c := newComputer(h); r.needsUpdate(c) {
				computers = append(computers, c)
			}
		}
		for len(computers) >= batchSize || (len(hosts) == 0 && len(computers) > 0) {
			n := min(len(computers), batchSize)
			batch := computers[:n:n]
			computers = computers[n:]
			g.Go(func() error { return r.batch(gctx, batch) })
		}
		if len(hosts) == 0 {
			break
		}
		afterID = hosts[len(hosts)-1].ID
	}
	// A batch's error cancels gctx, which also fails the listing, so the batch's error is the cause.
	if err := g.Wait(); err != nil {
		return err
	}
	return listErr
}

// Checked during the run so nothing else is written to an instance the admin
// disconnected or replaced.
func connectionChanged(ctx context.Context, ds fleet.Datastore, url string) error {
	cfg, err := ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get app config")
	}
	if conn := cfg.Integrations.ServiceNow; conn == nil || conn.URL != url {
		return errConnectionChanged
	}
	return nil
}

// batch returns an error only when the run has to stop. A batch whose request
// fails is skipped: nothing was saved for its hosts, so the next run sends
// them. Records ServiceNow rejects don't count as a failed batch: it answered,
// and stopping at bad hosts would keep every run from reaching the hosts
// after them.
func (r *run) batch(ctx context.Context, computers []*computer) error {
	if err := connectionChanged(ctx, r.ds, r.url); err != nil {
		return err
	}
	err := r.write(ctx, computers)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, fromServiceNow := errors.AsType[*externalsvc.ServiceNowError](err); err != nil && !fromServiceNow {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.failedInARow = 0
		return nil
	}
	r.logger.WarnContext(ctx, "servicenow sync skipped a batch of hosts", "hosts", len(computers), "err", err)
	if r.failure == nil {
		r.failure = err
	}
	if r.failedInARow++; r.failedInARow >= maxFailedBatches {
		return err
	}
	return nil
}

// reject logs a record ServiceNow refused. It's retried on the next sync and
// doesn't fail this one, so a single bad host can't hide a real outage behind
// a constant failure.
func (r *run) reject(ctx context.Context, h *fleet.ServiceNowHostVitals, err error) {
	r.logger.WarnContext(ctx, "servicenow rejected a host's record", "host_id", h.ID, "err", err)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent++
	r.rejected++
	if h.ExternalID != nil {
		r.rejectedKnown++
	}
	if r.rejection == nil {
		r.rejection = err
	}
}

func (r *run) accept() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent++
}

// reserve claims what a host is about to write for the rest of the run, or
// reports that another host got there first. That host waits for the next
// run, which sees the other one's link and decides between them.
func (r *run) reserve(c *computer) bool {
	id, linked, name := c.host.ID, c.claim().linked, c.nameKey()
	keys := []string{c.claimKey()}
	if !linked {
		// ServiceNow can match a host with no link to a CI that another
		// batch is creating right now, which the dry run didn't see.
		keys = append(keys, c.matchKeys()...)
	}
	withSerial, named := c.serial() != "", c.values["name"] != ""

	r.mu.Lock()
	defer r.mu.Unlock()
	for _, key := range keys {
		if holder, ok := r.claimed[key]; ok && holder != id {
			return false
		}
	}
	if !linked && named {
		// ServiceNow matches two records by name unless both have a serial number.
		holder, held := r.claimed[name]
		_, shared := r.namesWithSerial[name]
		if (held && holder != id) || (!withSerial && shared) {
			return false
		}
	}
	for _, key := range keys {
		r.claimed[key] = id
	}
	if withSerial && named {
		r.namesWithSerial[name] = struct{}{}
	}
	return true
}

// keep claims the CI ServiceNow returned for a host's write.
func (r *run) keep(hostID uint, sysID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if holder, ok := r.claimed[sysID]; ok && holder != hostID {
		return false
	}
	r.claimed[sysID] = hostID
	return true
}
