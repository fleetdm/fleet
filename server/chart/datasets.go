package chart

import (
	"context"
	"time"

	"github.com/RoaringBitmap/roaring"
	"github.com/fleetdm/fleet/v4/server/chart/api"
)

// UptimeDataset implements api.Dataset for host uptime tracking.
type UptimeDataset struct{}

func (u *UptimeDataset) Name() string                       { return "uptime" }
func (u *UptimeDataset) DefaultResolutionHours() int        { return 3 }
func (u *UptimeDataset) SampleStrategy() api.SampleStrategy { return api.SampleStrategyAccumulate }
func (u *UptimeDataset) DefaultVisualization() string       { return "checkerboard" }
func (u *UptimeDataset) WriteBucketSize() time.Duration     { return time.Hour }

func (u *UptimeDataset) Collect(ctx context.Context, store api.DatasetStore, now time.Time, disabledFleetIDs []uint) error {
	hostIDs, err := store.FindOnlineHostIDs(ctx, now, disabledFleetIDs)
	if err != nil {
		return err
	}
	if len(hostIDs) == 0 {
		return nil
	}
	bucketStart := now.UTC().Truncate(u.WriteBucketSize())
	return store.RecordBucketData(ctx, u.Name(), bucketStart, u.WriteBucketSize(), u.SampleStrategy(),
		// The empty string key means "all entities" since uptime isn't tracked per host.
		// The value is a bitmap of host IDs that were active in this bucket.
		map[string]*roaring.Bitmap{"": NewBitmap(hostIDs)})
}

// CVEDataset implements api.Dataset for host CVE tracking.
type CVEDataset struct{}

func (c *CVEDataset) Name() string                       { return api.MetricCVE }
func (c *CVEDataset) DefaultResolutionHours() int        { return 3 }
func (c *CVEDataset) SampleStrategy() api.SampleStrategy { return api.SampleStrategySnapshot }
func (c *CVEDataset) DefaultVisualization() string       { return "line" }

// WriteBucketSize is a UTC day: the chart draws one point per day, so a CVE
// keeps the last host set collected each day.
func (c *CVEDataset) WriteBucketSize() time.Duration { return 24 * time.Hour }

func (c *CVEDataset) Collect(ctx context.Context, store api.DatasetStore, now time.Time, disabledFleetIDs []uint) error {
	// Collect CVEs at all severities on the curated set of tracked software and
	// OS vulnerabilities. Display-time narrowing (critical-only this round,
	// plus user filters) happens at read time via ResolveCVEChartEntities.
	tracked, err := store.CollectibleCVEs(ctx)
	if err != nil {
		return err
	}

	// The store sets bits while streaming the vulnerability joins, so peak
	// memory here is one bitmap per CVE — never the raw (CVE, host) pairs.
	bitmaps, err := store.AffectedHostIDsByCVE(ctx, disabledFleetIDs, tracked)
	if err != nil {
		return err
	}
	bucketStart := now.UTC().Truncate(c.WriteBucketSize())
	// Always call RecordBucketData, even when bitmaps is empty: snapshot
	// semantics use an empty input to close any open rows for entities no
	// longer in the tracked set (recordSnapshot's "absent entities" branch).
	return store.RecordBucketData(ctx, c.Name(), bucketStart, c.WriteBucketSize(), c.SampleStrategy(), bitmaps)
}
