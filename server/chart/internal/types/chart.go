// Package types provides internal types and interfaces for the chart bounded context.
package types

import (
	"context"
	"crypto/sha256"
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
	// Since is the start of the chart's window, and is required. A CVE counts
	// if one of its rows is live after it, so a CVE no host has anymore still
	// counts on the days it had hosts.
	Since time.Time
}

// SetKey names a stored host set of a snapshot dataset: the SHA-256 of its
// serialized bitmap.
type SetKey [sha256.Size]byte

// SCDSnapshotRead says what GetSCDSnapshotAt reads for one instant of a chart,
// as PlanSCDSnapshots returns it.
type SCDSnapshotRead struct {
	At time.Time
	// SetKeys holds the distinct stored sets live at At.
	SetKeys []SetKey
	// OldRows is set when a host_scd_data row of the dataset, written before
	// its history moved to stored sets, can be live at At.
	OldRows bool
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
	// records; display-time narrowing happens at read time
	// via ResolveCVEChartEntities. Returns a non-nil empty slice when nothing
	// matches.
	CollectibleCVEs(ctx context.Context) ([]string, error)

	// ResolveCVEChartEntities resolves the read-time CVE allow-set for the chart:
	// the CVEs with a row live after filter.Since, narrowed by the filter's
	// predicates (category, CVSS range, EPSS range, known-exploit), minus any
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

	// PlanSCDSnapshots reads once what GetSCDSnapshotAt needs for each of the
	// instants of a snapshot dataset, for the entities entityIDs selects (as in
	// GetSCDData). It returns one read per instant, in the order given.
	PlanSCDSnapshots(ctx context.Context, dataset string, instants []time.Time, entityIDs []string) ([]SCDSnapshotRead, error)

	// GetSCDSnapshotAt returns the distinct-host count of a snapshot dataset
	// at the instant of read, which PlanSCDSnapshots gave: the hosts of its
	// sets and, when it says so, of the host_scd_data rows live at the
	// instant. filterMask and entityIDs apply as in GetSCDData.
	GetSCDSnapshotAt(
		ctx context.Context,
		dataset string,
		read SCDSnapshotRead,
		filterMask *roaring.Bitmap,
		entityIDs []string,
	) (int, error)

	// ConvertOldSCDRows turns the host_scd_data rows of a snapshot dataset,
	// written before its history moved to stored sets, into reference rows and
	// stored sets holding their state at each UTC midnight from oldest on, then
	// deletes them. It does nothing until a collection has written reference
	// rows, and must not run beside a collection of the dataset.
	ConvertOldSCDRows(ctx context.Context, dataset string, oldest time.Time) error

	// GetHostIDsForFilter returns the host IDs that match the given host filter.
	GetHostIDsForFilter(ctx context.Context, hostFilter *HostFilter) ([]uint, error)

	// CleanupSCDData deletes closed SCD rows (host_scd_data and reference
	// rows) whose valid_to is older than the retention cutoff, then the stored
	// sets no row names any more. Open rows (valid_to = sentinel) are never
	// deleted.
	CleanupSCDData(ctx context.Context, days int) error

	// DeleteAllForDataset removes every host_scd_data row, reference row and
	// stored set of `dataset`, in batches of up to `batchSize` rows per
	// statement, looping until no rows remain. Used by the global scrub worker when an
	// admin disables a dataset entirely. Each batch is its own transaction so
	// long-running deletes don't hold locks for unbounded durations.
	DeleteAllForDataset(ctx context.Context, dataset string, batchSize int) error

	// HostIDsInFleets returns host IDs whose team_id is in fleetIDs. Used by
	// the per-fleet scrub worker to build the bit mask of hosts to clear from
	// the dataset's stored host sets. Returns nil/empty for empty input.
	HostIDsInFleets(ctx context.Context, fleetIDs []uint) ([]uint, error)

	// ApplyScrubMaskToDataset clears the hosts of mask from every host set
	// stored for the dataset: it walks the host_scd_data rows in id-order with
	// `batchSize`-row pages, then moves each stored set that holds a host of
	// the mask to the key of its scrubbed content. Used by the per-fleet scrub
	// worker.
	ApplyScrubMaskToDataset(ctx context.Context, dataset string, mask *roaring.Bitmap, batchSize int) error
}
