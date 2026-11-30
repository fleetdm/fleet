// Package types provides internal types and interfaces for the chart bounded context.
package types

import (
	"context"
	"time"

	"github.com/RoaringBitmap/roaring"
	"github.com/fleetdm/fleet/v4/server/chart/api"
)

// HostFilter is the internal filter used by the service and datastore to narrow
// SCD queries to a specific set of hosts.
//
// TeamIDs semantics — the distinction between nil and empty matters:
//   - nil: no team filter applied (all hosts across all teams, including no-team).
//     This is the global-user-no-explicit-team-id case.
//   - empty non-nil ([]uint{}): caller is team-scoped but has zero accessible
//     teams. SQL falls through to a no-match clause so the user sees nothing.
//   - single 0 ([]uint{0}): hosts with no team assignment (team_id IS NULL).
//   - other values: team_id IN (list). Mixed with a 0 entry yields
//     "(team_id IS NULL OR team_id IN (non-zero list))".
type HostFilter struct {
	TeamIDs        []uint
	LabelIDs       []uint
	Platforms      []string
	IncludeHostIDs []uint
	ExcludeHostIDs []uint
}

// CVEChartFilter narrows the CVE chart entity set to a resolved allow-set of
// CVE IDs. All predicates AND together (intersect); ExcludeCVEs are subtracted
// afterward. Excluding a CVE that isn't in the set is a harmless no-op.
//
// Categories empty means "all categories" (no narrowing). CVSSMin/CVSSMax and
// EPSSMin/EPSSMax are nil when no bound was requested, which drops the
// corresponding predicate entirely rather than substituting the full range.
// That distinction is load-bearing for CVSS: cve_meta.cvss_score is nullable,
// so a 0.0–10.0 bound still excludes CVEs with no score, while a nil bound
// includes them. CVSS values are 0.0–10.0; EPSS values are 0.0–1.0 to match
// cve_meta.epss_probability.
type CVEChartFilter struct {
	Categories   []string
	CVSSMin      *float64
	CVSSMax      *float64
	EPSSMin      *float64
	EPSSMax      *float64
	KnownExploit bool
	ExcludeCVEs  []string
}

// SCDChangeCoverage is how much history a dataset's change storage holds.
type SCDChangeCoverage struct {
	// Started is false when the change storage has not started for the dataset.
	Started bool
	// CoveredFrom is the instant from which ReplaySCDChanges holds the history: it holds every bucket that
	// ends at or after it.
	CoveredFrom time.Time
	// Converted reports whether the history collected before the change storage started is converted, after
	// which the dataset's host_scd_data rows are deleted.
	Converted bool
}

// Datastore is the internal datastore interface for the chart bounded context.
type Datastore interface {
	// FindOnlineHostIDs returns host IDs that are "online right now" using a
	// platform-specific predicate. Non-mobile (osquery) hosts use the product's
	// standard online predicate: host_seen_times.seen_time within the host's own
	// check-in interval (LEAST of distributed_interval and config_tls_refresh,
	// plus a 60-second grace period that mirrors fleet.OnlineIntervalBuffer).
	// Mobile hosts (iOS, iPadOS, Android), which only check in via MDM, use
	// their MDM activity signal (nano_seen_times.seen_time, falling back to
	// detail_updated_at) within a fixed mobile online window. Used by datasets
	// like uptime.
	FindOnlineHostIDs(ctx context.Context, now time.Time, disabledFleetIDs []uint) ([]uint, error)

	// AffectedHostIDsByCVE returns a bitmap of affected host IDs per CVE,
	// scoped to the given cves set. nil or empty cves returns an empty map.
	// Unresolved-only is implicit in the underlying joins: a host's software/OS
	// row transitions when it upgrades past the vulnerable version, so the join
	// naturally stops matching.
	AffectedHostIDsByCVE(ctx context.Context, disabledFleetIDs []uint, cves []string) (map[string]*roaring.Bitmap, error)

	// CollectibleCVEs returns every CVE ID, at all severities, on the curated
	// set of tracked software (trackedCVESoftwareMatchers) unioned with all
	// operating-system vulnerabilities. This is the wide set the CVE collector
	// records into host_scd_data; display-time narrowing happens at read time
	// via ResolveCVEChartEntities. Returns a non-nil empty slice when nothing
	// matches.
	CollectibleCVEs(ctx context.Context) ([]string, error)

	// ResolveCVEChartEntities resolves the read-time CVE allow-set for the chart
	// by intersecting the curated universe with the filter's predicates
	// (category, CVSS range, EPSS range, known-exploit) and subtracting any
	// excluded CVEs. Returns a non-nil empty slice when the filter resolves to
	// nothing — callers pass this to GetSCDData's entityIDs parameter, never
	// nil, so lower-severity CVEs never leak into the chart.
	ResolveCVEChartEntities(ctx context.Context, filter CVEChartFilter) ([]string, error)

	// RecordBucketData writes one or more entity bitmaps for the given bucket using
	// the specified sample strategy. See api.SampleStrategy for the semantics of
	// each strategy. Bitmaps are passed in op form (*roaring.Bitmap); the
	// datastore serializes via chart.BitmapToBlob at the storage boundary.
	RecordBucketData(
		ctx context.Context,
		dataset string,
		bucketStart time.Time,
		bucketSize time.Duration,
		strategy api.SampleStrategy,
		entityBitmaps map[string]*roaring.Bitmap,
	) error

	// RecordSCDChanges records each entity's host set for the hour in the
	// change storage: the current set, and the hosts added and removed since
	// the previous call. An entity missing from entityBitmaps, or with an
	// empty set, has no hosts. Snapshot datasets call it after
	// RecordBucketData, with the same bitmaps.
	RecordSCDChanges(ctx context.Context, dataset string, hour time.Time, entityBitmaps map[string]*roaring.Bitmap) error

	// ConvertSCDHistory converts one bounded step of the host_scd_data
	// history from before the change storage started into changes, and
	// reports whether more remains. When the last step completes, the
	// changes cover the 32 days before the change storage started.
	ConvertSCDHistory(ctx context.Context, dataset string) (more bool, err error)

	// SCDHistoryConverted reports whether ConvertSCDHistory has converted all of
	// the dataset's history collected before the change storage started. It is
	// false while the change storage has not started for the dataset.
	SCDHistoryConverted(ctx context.Context, dataset string) (bool, error)

	// RetireSCDData deletes one batch of the dataset's host_scd_data rows once
	// SCDHistoryConverted is true, and reports whether more remain. Before
	// that it deletes nothing.
	RetireSCDData(ctx context.Context, dataset string) (more bool, err error)

	// GetSCDData returns per-bucket distinct-host counts for a dataset over the
	// given range at the given bucket size. Aggregation within a bucket depends
	// on the sample strategy:
	//   - Accumulate: OR every row whose midpoint falls in the bucket ("hosts
	//     observed at any point during the bucket").
	//   - Snapshot: OR every row active at bucketEnd ("state as of the end of
	//     the bucket").
	// filterMask is always applied via bitmap AND — callers build it via
	// GetHostIDsForFilter + chart.NewBitmap, usually through a cache.
	// The entity filter is applied via entity_id IN, or in Go for long lists.
	GetSCDData(
		ctx context.Context,
		dataset string,
		startDate, endDate time.Time,
		bucketSize time.Duration,
		strategy api.SampleStrategy,
		filterMask *roaring.Bitmap,
		entityIDs []string,
	) ([]api.DataPoint, error)

	// ReplaySCDChanges returns what GetSCDData returns with the snapshot
	// strategy, computed from the change storage instead of host_scd_data:
	// it starts from the current sets and undoes changes newest first.
	// Only buckets that end at or after the state's covered_from hold the
	// history.
	ReplaySCDChanges(
		ctx context.Context,
		dataset string,
		startDate, endDate time.Time,
		bucketSize time.Duration,
		filterMask *roaring.Bitmap,
		entityIDs []string,
	) ([]api.DataPoint, error)

	// SCDChangesCoverage returns how much history the dataset's change storage holds. Its zero value means
	// the change storage has not started for the dataset.
	SCDChangesCoverage(ctx context.Context, dataset string) (SCDChangeCoverage, error)

	// GetHostIDsForFilter returns the host IDs that match the given host filter.
	GetHostIDsForFilter(ctx context.Context, hostFilter *HostFilter) ([]uint, error)

	// CleanupSCDData deletes closed SCD rows whose valid_to is older than the
	// retention cutoff. Open rows (valid_to = sentinel) are never deleted.
	CleanupSCDData(ctx context.Context, days int) error

	// DeleteAllForDataset removes every host_scd_data row whose dataset column
	// matches `dataset`, in batches of up to `batchSize` rows per statement,
	// looping until no rows remain. Used by the global scrub worker when an
	// admin disables a dataset entirely. Each batch is its own transaction so
	// long-running deletes don't hold locks for unbounded durations.
	DeleteAllForDataset(ctx context.Context, dataset string, batchSize int) error

	// HostIDsInFleets returns host IDs whose team_id is in fleetIDs. Used by
	// the per-fleet scrub worker to build the bit mask of hosts to clear from
	// existing host_scd_data rows. Returns nil/empty for empty input.
	HostIDsInFleets(ctx context.Context, fleetIDs []uint) ([]uint, error)

	// ApplyScrubMaskToDataset walks every host_scd_data row for the given
	// dataset in id-order with `batchSize`-row pages, computing
	// chart.BlobANDNOT(host_bitmap, mask) and writing the result back via
	// UPDATE. Used by the per-fleet scrub worker.
	ApplyScrubMaskToDataset(ctx context.Context, dataset string, mask *roaring.Bitmap, batchSize int) error
}
