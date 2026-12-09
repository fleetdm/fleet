// Package service provides the service implementation for the chart bounded context.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/RoaringBitmap/roaring"
	"github.com/fleetdm/fleet/v4/server/chart"
	"github.com/fleetdm/fleet/v4/server/chart/api"
	"github.com/fleetdm/fleet/v4/server/chart/internal/types"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	platform_authz "github.com/fleetdm/fleet/v4/server/platform/authz"
	platform_http "github.com/fleetdm/fleet/v4/server/platform/http"
	"golang.org/x/sync/errgroup"
)

const (
	cvssMinScore = 0.0
	cvssMaxScore = 10.0
	epssMinScore = 0.0
	epssMaxScore = 1.0

	// chartRequestTimeout bounds the storage work of one chart request so it
	// fails before the server's write timeout instead of running unbounded.
	chartRequestTimeout = 30 * time.Second

	// chartDailyPointsBudget is how long a request keeps adding days to a
	// chart read one day at a time. Past it the request returns the days it
	// has, so large instances get a chart with fewer points instead of a
	// timeout. It starts at the first day read: the time resolving the filters
	// took says nothing about what a day costs.
	chartDailyPointsBudget = 10 * time.Second

	// chartDailyPointsConcurrency is how many days of a chart read one day at a
	// time are read at once. The time goes to MySQL reading rows, so it shortens
	// the chart about as well with one CPU as with many; each day in flight holds
	// a connection.
	chartDailyPointsConcurrency = 4
)

// Service is the chart bounded context service implementation.
type Service struct {
	authz     platform_authz.Authorizer
	store     types.Datastore
	viewer    api.ViewerProvider
	expand    api.PlatformExpanderFn
	datasets  map[string]api.Dataset
	hostCache *hostFilterCache
	logger    *slog.Logger

	requestTimeout    time.Duration
	dailyPointsBudget time.Duration
}

// NewService creates a new chart service.
func NewService(authz platform_authz.Authorizer, store types.Datastore, viewerProvider api.ViewerProvider, expandPlatform api.PlatformExpanderFn, logger *slog.Logger) *Service {
	return &Service{
		authz:     authz,
		store:     store,
		viewer:    viewerProvider,
		expand:    expandPlatform,
		datasets:  make(map[string]api.Dataset),
		hostCache: newHostFilterCache(hostFilterCacheTTL),
		logger:    logger,

		requestTimeout:    chartRequestTimeout,
		dailyPointsBudget: chartDailyPointsBudget,
	}
}

// Ensure Service implements api.Service at compile time.
var _ api.Service = (*Service)(nil)

func (s *Service) RegisterDataset(ds api.Dataset) {
	s.datasets[ds.Name()] = ds
}

func (s *Service) CollectDatasets(ctx context.Context, now time.Time, scope api.CollectScopeFn) error {
	for name, dataset := range s.datasets {
		var disabledFleetIDs []uint
		if scope != nil {
			skip, disabled := scope(name)
			if skip {
				continue
			}
			disabledFleetIDs = disabled
		}
		if err := dataset.Collect(ctx, s.store, now, disabledFleetIDs); err != nil {
			// Log and continue — don't let one dataset failure block others.
			if s.logger != nil {
				s.logger.ErrorContext(ctx, "collect chart dataset", "dataset", name, "err", ctxerr.Wrap(ctx, err, "collect chart dataset"))
			}
		}
	}
	return nil
}

func (s *Service) GetChartData(ctx context.Context, metric string, opts api.RequestOpts) (*api.Response, error) {
	// Resolve scope first: for authz we need the right action + subject, and
	// for data we need the effective team set. Fail closed if there's no
	// viewer — the authenticated middleware should have placed one in ctx.
	isGlobal, viewerTeamIDs, err := s.viewer.ViewerScope(ctx)
	if err != nil {
		return nil, err
	}

	// Build the authz subject + action. Two distinct cases:
	//   - Explicit team_id: Host{TeamID: opts.TeamID} + ActionRead. Rego's
	//     read rule for hosts requires team_role(subject, object.team_id) to
	//     match, so a team user asking for a team they don't have a role on
	//     is rejected by policy (not by us). Global users pass via the
	//     global-role rules, which don't care about team_id.
	//   - No team_id: Host{} + ActionList. Rego's list rules pass global
	//     users unconditionally and pass team users who have a list-capable
	//     role on any of their teams. The service then scopes data below.
	authzSubject := &api.Host{TeamID: opts.TeamID}
	authzAction := platform_authz.ActionRead
	if opts.TeamID == nil {
		authzAction = platform_authz.ActionList
	}
	if err := s.authz.Authorize(ctx, authzSubject, authzAction); err != nil {
		return nil, err
	}

	dataset, ok := s.datasets[metric]
	if !ok {
		return nil, &platform_http.BadRequestError{Message: fmt.Sprintf("unknown chart metric: %s", metric)}
	}

	if metric == api.MetricCVE && !license.IsPremium(ctx) {
		return nil, platform_http.NewUserMessageError(
			errors.New("the vulnerability exposure chart requires a Fleet Premium license"),
			http.StatusPaymentRequired,
		)
	}

	// Don't allow requesting more days than the charts are designed to handle.
	// This mostly prevents expensive queries for large day ranges.
	if opts.Days < 1 || opts.Days > 31 {
		return nil, &platform_http.BadRequestError{Message: fmt.Sprintf("invalid days value: %d (must be between 1 and 31)", opts.Days)}
	}

	// Resolution must be 0 or a positive divisor of 24.
	if opts.Resolution < 0 || (opts.Resolution != 0 && 24%opts.Resolution != 0) {
		return nil, &platform_http.BadRequestError{Message: fmt.Sprintf("invalid resolution value: %d (must be 0 or a positive divisor of 24)", opts.Resolution)}
	}

	if metric == api.MetricCVE {
		if err := validateScoreBounds("severity", opts.SeverityMin, opts.SeverityMax, cvssMinScore, cvssMaxScore); err != nil {
			return nil, err
		}
		if err := validateScoreBounds("epss", opts.EPSSMin, opts.EPSSMax, epssMinScore, epssMaxScore); err != nil {
			return nil, err
		}
	}

	hours := opts.Resolution
	if hours <= 0 {
		hours = dataset.DefaultResolutionHours()
	}
	bucketSize := time.Duration(hours) * time.Hour

	now := time.Now()
	startDate, endDate := computeBucketRange(now, bucketSize, opts.Days, opts.TZOffsetMinutes)

	storageCtx, cancel := context.WithTimeout(ctx, s.requestTimeout)
	defer cancel()

	// Build the host filter. The bitmap mask always encodes "currently visible
	// hosts" — team scoping, label/platform/include/exclude, and incidentally
	// dropping hosts deleted since the SCD rows were written.
	hostFilter := &types.HostFilter{
		TeamIDs:        effectiveTeamIDs(opts.TeamID, isGlobal, viewerTeamIDs),
		LabelIDs:       opts.LabelIDs,
		Platforms:      s.expandPlatforms(opts.Platforms),
		IncludeHostIDs: opts.IncludeHostIDs,
		ExcludeHostIDs: opts.ExcludeHostIDs,
	}

	filterMask, err := s.hostCache.Get(storageCtx, hostFilter, func(ctx context.Context) (*roaring.Bitmap, error) {
		hostIDs, err := s.store.GetHostIDsForFilter(ctx, hostFilter)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "fetch host IDs for chart filter")
		}
		return chart.NewBitmap(hostIDs), nil
	})
	if err != nil {
		return nil, chartStorageError(ctx, storageCtx, err)
	}

	// entityIDs semantics at the storage layer: nil = no filter (all entities);
	// non-nil empty = match nothing (zero-valued buckets). For the CVE metric we
	// always resolve a concrete allow-set — never nil — so the chart is always
	// scoped to the curated tracked-software universe rather than to everything
	// the collector happens to have recorded.
	var entityIDs []string
	if metric == api.MetricCVE {
		// Severity bounds pass through untouched, including nil. A nil bound
		// drops the CVSS predicate rather than substituting the full 0.0–10.0
		// range, which matters because cve_meta.cvss_score is nullable: the full
		// range still excludes unscored CVEs, while no predicate includes them.
		cveFilter := types.CVEChartFilter{
			Categories:   opts.SoftwareFilters,
			CVSSMin:      opts.SeverityMin,
			CVSSMax:      opts.SeverityMax,
			EPSSMin:      opts.EPSSMin,
			EPSSMax:      opts.EPSSMax,
			KnownExploit: opts.KnownExploit,
			ExcludeCVEs:  opts.ExcludeCVEs,
		}
		entityIDs, err = s.store.ResolveCVEChartEntities(storageCtx, cveFilter)
		if err != nil {
			return nil, chartStorageError(ctx, storageCtx, ctxerr.Wrap(ctx, err, "resolve CVE chart entities"))
		}
	}

	var data []api.DataPoint
	if dataset.SampleStrategy() == api.SampleStrategySnapshot && bucketSize == 24*time.Hour {
		data, err = s.dailySnapshotPoints(ctx, storageCtx, metric, startDate, opts.Days, filterMask, entityIDs)
	} else {
		data, err = s.store.GetSCDData(storageCtx, metric, startDate, endDate, bucketSize, dataset.SampleStrategy(), filterMask, entityIDs)
	}
	if err != nil {
		return nil, chartStorageError(ctx, storageCtx, err)
	}

	return &api.Response{
		Metric:        metric,
		Visualization: dataset.DefaultVisualization(),
		TotalHosts:    int(chart.BlobPopcount(filterMask)), //nolint:gosec // host counts fit comfortably in int
		Resolution:    formatResolution(bucketSize),
		Days:          opts.Days,
		Filters: api.Filters{
			TeamID:         opts.TeamID,
			LabelIDs:       opts.LabelIDs,
			Platforms:      opts.Platforms,
			IncludeHostIDs: opts.IncludeHostIDs,
			ExcludeHostIDs: opts.ExcludeHostIDs,

			SoftwareFilters: opts.SoftwareFilters,
			KnownExploit:    opts.KnownExploit,
			EPSSMin:         opts.EPSSMin,
			EPSSMax:         opts.EPSSMax,
			SeverityMin:     opts.SeverityMin,
			SeverityMax:     opts.SeverityMax,
			ExcludeCVEs:     opts.ExcludeCVEs,
		},
		Data: data,
	}, nil
}

// dailySnapshotPoints returns the daily buckets GetSCDData would for a
// snapshot dataset, read one day per query and up to
// chartDailyPointsConcurrency days at once. A day's point needs only the rows
// live at the end of that day, where the range read loads every row of the
// window. Once it has used its budget it starts no further day; reads in
// flight finish and are kept. The result holds between one and `days` points,
// oldest first and always ending today, which the dashboard lays the other
// days out from: if today's read fails, the request fails. The days are
// started in spreadDays order, so the points of a request that ran out of
// time still span the whole range.
func (s *Service) dailySnapshotPoints(
	ctx, storageCtx context.Context,
	dataset string,
	startDate time.Time,
	days int,
	filterMask *roaring.Bitmap,
	entityIDs []string,
) ([]api.DataPoint, error) {
	const day = 24 * time.Hour
	begin := time.Now()
	order := spreadDays(days)

	g, readCtx := errgroup.WithContext(storageCtx)
	g.SetLimit(chartDailyPointsConcurrency)

	var (
		mu     sync.Mutex
		next   int
		stop   bool
		points = make([]api.DataPoint, 0, days)
	)
	for range order {
		mu.Lock()
		stopped := stop
		mu.Unlock()
		if stopped {
			break
		}
		// g.Go waits while the limit is reached, so a read takes its day when it
		// starts: by then the budget may be spent or a read may have failed. Taking
		// days in that order, not in the order g.Go was called, also means the
		// first read to start is today's, which no earlier read can stop.
		g.Go(func() error {
			mu.Lock()
			if stop {
				mu.Unlock()
				return nil
			}
			today := next == 0
			dayStart := startDate.Add(time.Duration(order[next]) * day)
			next++
			mu.Unlock()

			value, err := s.snapshotAt(readCtx, dataset, dayStart.Add(day), filterMask, entityIDs)

			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				points = append(points, api.DataPoint{Timestamp: dayStart, Value: value})
				stop = stop || time.Since(begin) >= s.dailyPointsBudget
				return nil
			case !today && ctx.Err() == nil && storageCtx.Err() != nil:
				// The request deadline cut off a day other than today: the days read are still a chart.
				stop = true
				return nil
			default:
				stop = true
				return err
			}
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	slices.SortFunc(points, func(a, b api.DataPoint) int { return a.Timestamp.Compare(b.Timestamp) })
	return points, nil
}

// snapshotAt reads one day for dailySnapshotPoints. It runs outside the
// request's goroutine, where a panic would end the process instead of the
// request, so it returns one as an error.
func (s *Service) snapshotAt(ctx context.Context, dataset string, at time.Time, filterMask *roaring.Bitmap, entityIDs []string) (value int, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = ctxerr.Errorf(ctx, "panic reading chart day: %v", p)
		}
	}()
	return s.store.GetSCDSnapshotAt(ctx, dataset, at, filterMask, entityIDs)
}

// spreadDays orders the days 1..n so that however many of them are read, they
// cover the range about evenly: the last day (today), the first, then the
// middle of every remaining gap, newer gaps first.
func spreadDays(n int) []int {
	order := make([]int, 0, n)
	order = append(order, n)
	if n == 1 {
		return order
	}
	order = append(order, 1)
	type gap struct{ lo, hi int }
	gaps := []gap{{1, n}}
	for len(gaps) > 0 {
		g := gaps[0]
		gaps = gaps[1:]
		if g.hi-g.lo < 2 {
			continue
		}
		mid := (g.lo + g.hi) / 2
		order = append(order, mid)
		gaps = append(gaps, gap{mid, g.hi}, gap{g.lo, mid})
	}
	return order
}

// chartStorageError turns an error caused by the request deadline into a 422,
// which the dashboard does not retry, and returns any other error unchanged,
// including a client disconnect. A request sharing another's host filter fetch
// can get that request's deadline error first, hence the errors.Is check.
func chartStorageError(ctx, storageCtx context.Context, err error) error {
	if ctx.Err() == nil && (storageCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded)) {
		return platform_http.NewUserMessageError(
			errors.New("this chart took too long to load; narrow the filters and try again"),
			http.StatusUnprocessableEntity,
		)
	}
	return err
}

// expandPlatforms resolves platform families (e.g. "linux") into the
// hosts.platform values the SQL filter must match. Runs before the host filter
// cache so the cache key and the query both see the expanded list; the
// response still echoes the platforms the caller asked for.
func (s *Service) expandPlatforms(platforms []string) []string {
	if s.expand == nil || len(platforms) == 0 {
		return platforms
	}
	expanded := make([]string, 0, len(platforms))
	for _, p := range platforms {
		expanded = append(expanded, s.expand(p)...)
	}
	return expanded
}

func validateScoreBounds(label string, minScore, maxScore *float64, lo, hi float64) error {
	if minScore != nil && (math.IsNaN(*minScore) || *minScore < lo || *minScore > hi) {
		return &platform_http.BadRequestError{
			Message: fmt.Sprintf("invalid %s_min value: %v (must be between %v and %v)", label, *minScore, lo, hi),
		}
	}
	if maxScore != nil && (math.IsNaN(*maxScore) || *maxScore < lo || *maxScore > hi) {
		return &platform_http.BadRequestError{
			Message: fmt.Sprintf("invalid %s_max value: %v (must be between %v and %v)", label, *maxScore, lo, hi),
		}
	}
	if minScore != nil && maxScore != nil && *minScore > *maxScore {
		return &platform_http.BadRequestError{
			Message: fmt.Sprintf("invalid %s range: %s_min (%v) must not be greater than %s_max (%v)",
				label, label, *minScore, label, *maxScore),
		}
	}
	return nil
}

// effectiveTeamIDs decides the team scope applied at SQL time.
//
//	explicit team_id? → just that team (authz rule above already ensured
//	                    the caller has access to it, or is global)
//	global user, no team_id → nil, meaning "no team filter"
//	team user, no team_id   → the viewer's accessible teams. Empty-but-non-nil
//	                          here means the user has no teams at all; SQL
//	                          emits 1=0 so they see nothing.
func effectiveTeamIDs(requestedTeamID *uint, isGlobal bool, viewerTeamIDs []uint) []uint {
	if requestedTeamID != nil {
		return []uint{*requestedTeamID}
	}
	if isGlobal {
		return nil
	}
	// Return a non-nil slice even when empty — the SQL builder treats non-nil
	// as "scoped" and emits a no-match clause, which is what we want for a
	// team user with zero team memberships.
	if viewerTeamIDs == nil {
		return []uint{}
	}
	return viewerTeamIDs
}

func (s *Service) CleanupData(ctx context.Context, days int) error {
	return s.store.CleanupSCDData(ctx, days)
}

// scrubBatchSize is the upper bound on rows touched per statement during
// scrub jobs. Tunable; chosen to bound lock duration without producing
// excessive round trips on large tables.
const scrubBatchSize = 5000

func (s *Service) ScrubDatasetGlobal(ctx context.Context, dataset string) error {
	return s.store.DeleteAllForDataset(ctx, dataset, scrubBatchSize)
}

func (s *Service) ScrubDatasetFleet(ctx context.Context, dataset string, fleetIDs []uint) error {
	if len(fleetIDs) == 0 {
		// Defensive: an enqueue with an empty fleet list shouldn't happen, but
		// if it does treat as a no-op rather than scanning the entire table.
		if s.logger != nil {
			s.logger.WarnContext(ctx, "chart fleet scrub invoked with empty fleet list", "dataset", dataset)
		}
		return nil
	}
	hostIDs, err := s.store.HostIDsInFleets(ctx, fleetIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "load hosts for chart fleet scrub")
	}
	if len(hostIDs) == 0 {
		// No hosts currently in any of those fleets — fleets may have been
		// deleted or every host moved out before the scrub ran. Best-effort
		// per design decision; no work to do.
		if s.logger != nil {
			s.logger.InfoContext(ctx, "chart fleet scrub: no hosts resolved", "dataset", dataset, "fleet_ids", fleetIDs)
		}
		return nil
	}
	mask := chart.NewBitmap(hostIDs)
	return s.store.ApplyScrubMaskToDataset(ctx, dataset, mask, scrubBatchSize)
}

// computeBucketRange returns a (startDate, endDate) UTC pair such that
// GetSCDData will emit (days*24h)/bucketSize data points labeled at
// bucket boundaries aligned to the client's local time. The last label is
// endDate — i.e., the current (possibly ongoing) bucket in the client's tz.
func computeBucketRange(now time.Time, bucketSize time.Duration, days, tzOffsetMinutes int) (time.Time, time.Time) {
	loc := time.FixedZone("client", -tzOffsetMinutes*60)
	localNow := now.In(loc)

	var alignedEnd time.Time
	if bucketSize < 24*time.Hour {
		// Align to the current local bucket within the day.
		step := max(int(bucketSize/time.Hour), 1)
		alignedHour := (localNow.Hour() / step) * step
		alignedEnd = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), alignedHour, 0, 0, 0, loc)
	} else {
		// Daily (or coarser) — align to the start of today's local day.
		alignedEnd = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	}

	endDate := alignedEnd.UTC()
	startDate := endDate.Add(-time.Duration(days) * 24 * time.Hour)
	return startDate, endDate
}

func formatResolution(bucketSize time.Duration) string {
	switch {
	case bucketSize == time.Hour:
		return "hourly"
	case bucketSize == 24*time.Hour:
		return "daily"
	case bucketSize < 24*time.Hour:
		return fmt.Sprintf("%d-hour", int(bucketSize/time.Hour))
	default:
		return fmt.Sprintf("%d-day", int(bucketSize/(24*time.Hour)))
	}
}
