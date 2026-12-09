package mysql

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/RoaringBitmap/roaring"
	"github.com/fleetdm/fleet/v4/server/chart"
	"github.com/fleetdm/fleet/v4/server/chart/api"
	"github.com/fleetdm/fleet/v4/server/chart/internal/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type scdSeedRow struct {
	entityID  string
	hostIDs   []uint
	validFrom time.Time
	validTo   time.Time
}

func TestGetSCDData(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	day := 24 * time.Hour
	// With startDate = b - 24h, bucket 0 is [b, b+24h) and bucket 1 is [b+24h, b+48h).
	b := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	before := b.Add(-time.Hour)
	open := scdOpenSentinel
	fourEntities := []scdSeedRow{
		{"CVE-A", []uint{1}, before, open},
		{"CVE-B", []uint{2}, before, open},
		{"CVE-C", []uint{3}, before, open},
		{"CVE-D", []uint{4}, before, open},
	}
	manyMissingEntities := make([]string, 40)
	for i := range manyMissingEntities {
		manyMissingEntities[i] = fmt.Sprintf("CVE-missing-%d", i)
	}
	// A bucket per day starting at 18:30 UTC, as a UTC+5:30 client's midnight.
	tzStart := time.Date(2026, 4, 20, 18, 30, 0, 0, time.UTC)

	cases := []struct {
		name       string
		rows       []scdSeedRow
		strategy   api.SampleStrategy
		start, end time.Time
		bucketSize time.Duration
		mask       *roaring.Bitmap
		entityIDs  []string
		inListMax  int
		want       []int
	}{
		{
			name: "accumulate unions rows inside the bucket",
			rows: []scdSeedRow{
				{"", []uint{1, 2}, b.Add(2 * time.Hour), b.Add(3 * time.Hour)},
				{"", []uint{3}, b.Add(10 * time.Hour), b.Add(11 * time.Hour)},
				{"", []uint{2, 4}, b.Add(15 * time.Hour), b.Add(16 * time.Hour)},
			},
			strategy: api.SampleStrategyAccumulate, start: b.Add(-day), end: b, bucketSize: day,
			want: []int{4},
		},
		{
			name: "snapshot takes the state at the bucket end, not the union",
			rows: []scdSeedRow{
				{"cve-A", []uint{1, 2, 3}, b, b.Add(14 * time.Hour)},
				{"cve-A", []uint{1, 2}, b.Add(14 * time.Hour), open},
			},
			strategy: api.SampleStrategySnapshot, start: b.Add(-day), end: b, bucketSize: day,
			want: []int{2},
		},
		{
			name: "snapshot ignores a row that opens and closes inside one bucket",
			rows: []scdSeedRow{
				{"x", []uint{1, 2}, b.Add(2 * time.Hour), b.Add(5 * time.Hour)},
				{"y", []uint{3}, b.Add(20 * time.Hour), b.Add(30 * time.Hour)},
			},
			strategy: api.SampleStrategySnapshot, start: b.Add(-day), end: b.Add(day), bucketSize: day,
			want: []int{1, 0},
		},
		{
			name: "accumulate counts a row inside one bucket, and a straddling row only where its midpoint falls",
			rows: []scdSeedRow{
				{"x", []uint{1, 2}, b.Add(2 * time.Hour), b.Add(5 * time.Hour)},
				{"y", []uint{3}, b.Add(20 * time.Hour), b.Add(30 * time.Hour)},
			},
			strategy: api.SampleStrategyAccumulate, start: b.Add(-day), end: b.Add(day), bucketSize: day,
			want: []int{2, 1},
		},
		{
			name: "snapshot row boundaries on bucket ends",
			rows: []scdSeedRow{
				{"z", []uint{5, 6}, b, b.Add(day)},
				{"w", []uint{7}, b.Add(day), b.Add(2 * day)},
			},
			strategy: api.SampleStrategySnapshot, start: b.Add(-day), end: b.Add(day), bucketSize: day,
			want: []int{2, 1},
		},
		{
			name: "accumulate row boundaries on bucket ends",
			rows: []scdSeedRow{
				{"z", []uint{5, 6}, b, b.Add(day)},
				{"w", []uint{7}, b.Add(day), b.Add(2 * day)},
			},
			strategy: api.SampleStrategyAccumulate, start: b.Add(-day), end: b.Add(day), bucketSize: day,
			want: []int{2, 1},
		},
		{
			// Hourly buckets at :30, as for a UTC+5:30 viewer, over hour-long rows.
			name: "accumulate counts each row once, in the bucket holding its midpoint",
			rows: []scdSeedRow{
				{"", []uint{9}, b.Add(-time.Hour), b},
				{"", []uint{1}, b, b.Add(time.Hour)},
				{"", []uint{2}, b.Add(time.Hour), b.Add(2 * time.Hour)},
				{"", []uint{3}, b.Add(3 * time.Hour), b.Add(4 * time.Hour)},
			},
			strategy: api.SampleStrategyAccumulate, start: b.Add(-30 * time.Minute), end: b.Add(150 * time.Minute), bucketSize: time.Hour,
			want: []int{1, 1, 0},
		},
		{
			name: "half-hour time zone",
			rows: []scdSeedRow{
				{"cve-A", []uint{1, 2}, time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC), time.Date(2026, 4, 22, 18, 0, 0, 0, time.UTC)},
				{"cve-A", []uint{1, 2, 3}, time.Date(2026, 4, 22, 18, 0, 0, 0, time.UTC), time.Date(2026, 4, 23, 19, 0, 0, 0, time.UTC)},
				{"cve-A", []uint{1}, time.Date(2026, 4, 23, 19, 0, 0, 0, time.UTC), open},
				{"cve-B", []uint{4}, time.Date(2026, 4, 23, 19, 0, 0, 0, time.UTC), open},
			},
			strategy: api.SampleStrategySnapshot, start: tzStart, end: tzStart.Add(3 * day), bucketSize: day,
			want: []int{3, 3, 2},
		},
		{
			name:     "nil entityIDs matches every entity",
			rows:     fourEntities,
			strategy: api.SampleStrategySnapshot, start: b.Add(-day), end: b, bucketSize: day,
			want: []int{4},
		},
		{
			name:     "empty entityIDs matches nothing but still returns every bucket",
			rows:     fourEntities,
			strategy: api.SampleStrategySnapshot, start: b.Add(-day), end: b.Add(day), bucketSize: day,
			entityIDs: []string{},
			want:      []int{0, 0},
		},
		{
			name:     "entityIDs exactly at the IN list limit",
			rows:     fourEntities,
			strategy: api.SampleStrategySnapshot, start: b.Add(-day), end: b, bucketSize: day,
			entityIDs: []string{"CVE-A", "CVE-B", "CVE-C", "CVE-missing"},
			inListMax: 4,
			want:      []int{3},
		},
		{
			name:     "entityIDs above the IN list limit",
			rows:     fourEntities,
			strategy: api.SampleStrategySnapshot, start: b.Add(-day), end: b, bucketSize: day,
			entityIDs: []string{"CVE-A", "CVE-B", "CVE-C", "CVE-missing"},
			inListMax: 2,
			want:      []int{3},
		},
		{
			name:     "filter mask",
			rows:     fourEntities,
			strategy: api.SampleStrategySnapshot, start: b.Add(-day), end: b, bucketSize: day,
			mask: chart.NewBitmap([]uint{1, 3, 99}),
			want: []int{2},
		},
		{
			name:     "long entity list over a short window",
			rows:     fourEntities,
			strategy: api.SampleStrategySnapshot, start: b.Add(-day), end: b.Add(day), bucketSize: day,
			entityIDs: append([]string{"CVE-A", "CVE-C"}, manyMissingEntities...),
			want:      []int{2, 2},
		},
		{
			name:     "long entity list over a long window",
			rows:     fourEntities,
			strategy: api.SampleStrategySnapshot, start: b.Add(-20 * day), end: b, bucketSize: 10 * day,
			entityIDs: append([]string{"CVE-A", "CVE-C"}, manyMissingEntities...),
			want:      []int{2, 2},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer tdb.TruncateTables(t)
			if c.inListMax > 0 {
				ds.entityInListMax = c.inListMax
				t.Cleanup(func() { ds.entityInListMax = 0 })
			}
			for _, r := range c.rows {
				tdb.InsertSCDRowWithHostIDs(t, "cve", r.entityID, r.hostIDs, r.validFrom, r.validTo)
			}

			pts, err := ds.GetSCDData(t.Context(), "cve", c.start, c.end, c.bucketSize, c.strategy, c.mask, c.entityIDs)
			require.NoError(t, err)
			require.Len(t, pts, len(c.want))
			got := make([]int, len(pts))
			for i, p := range pts {
				got[i] = p.Value
				require.Equal(t, c.start.Add(time.Duration(i+1)*c.bucketSize), p.Timestamp, "bucket %d label", i)
			}
			require.Equal(t, c.want, got)
		})
	}
}

func TestGetSCDSnapshotAt(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	day := 24 * time.Hour
	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	open := scdOpenSentinel
	fourEntities := []scdSeedRow{
		{"CVE-A", []uint{1}, d0, open},
		{"CVE-B", []uint{2}, d0, open},
		{"CVE-C", []uint{3}, d0, open},
		{"CVE-D", []uint{4}, d0, open},
	}

	cases := []struct {
		name      string
		rows      []scdSeedRow
		at        time.Time
		mask      *roaring.Bitmap
		entityIDs []string
		inListMax int
		want      int
	}{
		{
			name: "only the row live at the instant counts",
			rows: []scdSeedRow{
				{"CVE-A", []uint{1}, d0, d0.Add(day)},
				{"CVE-A", []uint{2, 3}, d0.Add(day), d0.Add(2 * day)},
				{"CVE-A", []uint{4, 5, 6}, d0.Add(2 * day), open},
			},
			at:   d0.Add(day + 12*time.Hour),
			want: 2,
		},
		{
			name: "a row ending at the instant counts and one starting at it does not",
			rows: []scdSeedRow{
				{"CVE-A", []uint{1}, d0, d0.Add(day)},
				{"CVE-A", []uint{2, 3}, d0.Add(day), open},
			},
			at:   d0.Add(day),
			want: 1,
		},
		{
			name: "an entity closed before the instant does not count",
			rows: []scdSeedRow{
				{"CVE-A", []uint{1}, d0, d0.Add(day)},
				{"CVE-B", []uint{2}, d0, open},
			},
			at:   d0.Add(2 * day),
			want: 1,
		},
		{
			name: "hosts shared by entities count once",
			rows: []scdSeedRow{
				{"CVE-A", []uint{1, 2}, d0, open},
				{"CVE-B", []uint{2, 3}, d0, open},
			},
			at:   d0.Add(day),
			want: 3,
		},
		{
			name: "nothing recorded before the instant",
			rows: fourEntities,
			at:   d0,
			want: 0,
		},
		{
			name: "nil entityIDs matches every entity",
			rows: fourEntities,
			at:   d0.Add(day),
			want: 4,
		},
		{
			name:      "empty entityIDs matches nothing",
			rows:      fourEntities,
			at:        d0.Add(day),
			entityIDs: []string{},
			want:      0,
		},
		{
			name:      "entityIDs as an IN list",
			rows:      fourEntities,
			at:        d0.Add(day),
			entityIDs: []string{"CVE-A", "CVE-C", "CVE-missing"},
			want:      2,
		},
		{
			name:      "entityIDs above the IN list limit",
			rows:      fourEntities,
			at:        d0.Add(day),
			entityIDs: []string{"CVE-A", "CVE-B", "CVE-C", "CVE-missing"},
			inListMax: 2,
			want:      3,
		},
		{
			name: "filter mask",
			rows: fourEntities,
			at:   d0.Add(day),
			mask: chart.NewBitmap([]uint{1, 3, 99}),
			want: 2,
		},
		{
			name: "entityIDs match literally whatever they contain",
			rows: []scdSeedRow{
				{"it's", []uint{1}, d0, open},
				{"", []uint{2}, d0, open},
				{"CVE-A", []uint{3, 4, 5}, d0, open},
			},
			at:        d0.Add(day),
			entityIDs: []string{"it's", "", `x') OR ('1' = '1`, `\`},
			want:      2,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer tdb.TruncateTables(t)
			if c.inListMax > 0 {
				ds.entityInListMax = c.inListMax
				t.Cleanup(func() { ds.entityInListMax = 0 })
			}
			for _, r := range c.rows {
				tdb.InsertSCDRowWithHostIDs(t, "cve", r.entityID, r.hostIDs, r.validFrom, r.validTo)
			}
			// A row of another dataset live at every instant must never be counted.
			tdb.InsertSCDRowWithHostIDs(t, "uptime", "", []uint{1, 2, 3, 4, 5, 6, 7, 8}, d0.Add(-day), open)

			got, err := ds.GetSCDSnapshotAt(t.Context(), "cve", c.at, c.mask, c.entityIDs)
			require.NoError(t, err)
			require.Equal(t, c.want, got)
		})
	}
}

// A daily chart built one day at a time must match the range read.
func TestGetSCDSnapshotAtMatchesGetSCDData(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	day := 24 * time.Hour
	// Buckets start at 18:30 UTC, as a UTC+5:30 client's midnight; rows change on UTC hours.
	start := time.Date(2026, 4, 20, 18, 30, 0, 0, time.UTC)
	hour := func(h int) time.Time { return time.Date(2026, 4, 21, h, 0, 0, 0, time.UTC) }
	for _, r := range []scdSeedRow{
		{"CVE-A", []uint{1, 2}, hour(-30), hour(5)},
		{"CVE-A", []uint{1}, hour(5), hour(40)},
		{"CVE-A", []uint{1, 9}, hour(40), scdOpenSentinel},
		{"CVE-B", []uint{3}, hour(20), hour(21)},
		{"CVE-B", []uint{3, 4}, hour(60), scdOpenSentinel},
		{"CVE-C", []uint{5, 6, 7}, hour(-100), hour(70)},
		{"CVE-D", []uint{8}, hour(90), scdOpenSentinel},
	} {
		tdb.InsertSCDRowWithHostIDs(t, "cve", r.entityID, r.hostIDs, r.validFrom, r.validTo)
	}
	mask := chart.NewBitmap([]uint{1, 2, 3, 4, 5, 6, 8, 9})

	for _, entityIDs := range [][]string{nil, {"CVE-A", "CVE-B", "CVE-D"}} {
		pts, err := ds.GetSCDData(t.Context(), "cve", start.Add(-day), start.Add(5*day), day, api.SampleStrategySnapshot, mask, entityIDs)
		require.NoError(t, err)
		require.Len(t, pts, 6)
		distinct := map[int]struct{}{}
		for _, p := range pts {
			got, err := ds.GetSCDSnapshotAt(t.Context(), "cve", p.Timestamp.Add(day), mask, entityIDs)
			require.NoError(t, err)
			require.Equal(t, p.Value, got, "day starting %s, entities %v", p.Timestamp, entityIDs)
			distinct[got] = struct{}{}
		}
		require.Greater(t, len(distinct), 2, "the seeded history must change from day to day")
	}
}

func TestGetSCDDataAccumulateSubHourOffsets(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	// A single sample for the 02:00-03:00 UTC hour.
	sampleStart := time.Date(2026, 9, 27, 2, 0, 0, 0, time.UTC)
	tdb.InsertSCDRowWithHostIDs(t, "uptime", "", []uint{1}, sampleStart, sampleStart.Add(time.Hour))

	cases := []struct {
		name       string
		utcOffset  time.Duration
		bucketSize time.Duration
		wantStart  time.Time
	}{
		{"UTC hourly", 0, time.Hour, time.Date(2026, 9, 27, 2, 0, 0, 0, time.UTC)},
		{"UTC 3-hour", 0, 3 * time.Hour, time.Date(2026, 9, 27, 0, 0, 0, 0, time.UTC)},
		{"New York hourly", -5 * time.Hour, time.Hour, time.Date(2026, 9, 27, 2, 0, 0, 0, time.UTC)},
		{"Tehran 3-hour", 3*time.Hour + 30*time.Minute, 3 * time.Hour, time.Date(2026, 9, 27, 2, 30, 0, 0, time.UTC)},
		{"India hourly", 5*time.Hour + 30*time.Minute, time.Hour, time.Date(2026, 9, 27, 2, 30, 0, 0, time.UTC)},
		{"India daily", 5*time.Hour + 30*time.Minute, 24 * time.Hour, time.Date(2026, 9, 26, 18, 30, 0, 0, time.UTC)},
		{"Nepal hourly", 5*time.Hour + 45*time.Minute, time.Hour, time.Date(2026, 9, 27, 2, 15, 0, 0, time.UTC)},
		{"Newfoundland hourly", -(3*time.Hour + 30*time.Minute), time.Hour, time.Date(2026, 9, 27, 2, 30, 0, 0, time.UTC)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The first bucket starts at the viewer's local midnight, as computeBucketRange aligns them.
			loc := time.FixedZone("viewer", int(tc.utcOffset.Seconds()))
			dayStart := time.Date(2026, 9, 26, 0, 0, 0, 0, loc).UTC()
			startDate := dayStart.Add(-tc.bucketSize)

			pts, err := ds.GetSCDData(t.Context(), "uptime", startDate, startDate.Add(72*time.Hour), tc.bucketSize,
				api.SampleStrategyAccumulate, nil, nil)
			require.NoError(t, err)

			var hits []time.Time
			for _, p := range pts {
				if p.Value > 0 {
					hits = append(hits, p.Timestamp)
				}
			}
			require.Len(t, hits, 1, "the sample must be counted in exactly one bucket")
			require.Equal(t, tc.wantStart, hits[0])
		})
	}
}

func TestCleanupSCDData(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	cases := []struct {
		name string
		fn   func(t *testing.T, tdb *testutils.TestDB, ds *Datastore)
	}{
		{"PreservesOpenAndRecent", testCleanupPreservesOpenAndRecent},
		{"MultipleBatches", testCleanupMultipleBatches},
		{"HonorsCtxCancellation", testCleanupHonorsCtxCancellation},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer tdb.TruncateTables(t)
			c.fn(t, tdb, ds)
		})
	}
}

func testCleanupPreservesOpenAndRecent(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	ctx := t.Context()
	now := time.Now().UTC()

	// Old closed row — should be deleted (valid_to is 40 days ago, retention 30).
	tdb.InsertSCDRow(t, "cve", "old", now.AddDate(0, 0, -45), now.AddDate(0, 0, -40))
	// Recent closed row — within retention window, should be preserved.
	tdb.InsertSCDRow(t, "cve", "recent", now.AddDate(0, 0, -10), now.AddDate(0, 0, -5))
	// Open row (sentinel valid_to) — must always be preserved.
	tdb.InsertSCDRow(t, "cve", "open", now.AddDate(0, 0, -45), scdOpenSentinel)

	require.NoError(t, ds.CleanupSCDData(ctx, 30))

	assert.Equal(t, 2, tdb.CountSCDRows(t), "only the old closed row should be deleted")

	var entities []string
	require.NoError(t, tdb.DB.SelectContext(ctx, &entities, `SELECT entity_id FROM host_scd_data ORDER BY entity_id`))
	assert.Equal(t, []string{"open", "recent"}, entities)
}

func testCleanupMultipleBatches(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	ctx := t.Context()
	now := time.Now().UTC()

	// Shrink batch size so we can prove the loop iterates without inserting
	// thousands of rows.
	prev := scdCleanupBatch
	scdCleanupBatch = 3
	t.Cleanup(func() { scdCleanupBatch = prev })

	// Insert 10 expired closed rows — that's 4 iterations at batch size 3
	// (3 + 3 + 3 + 1, where the final partial batch terminates the loop).
	for i := range 10 {
		validFrom := now.AddDate(0, 0, -45).Add(time.Duration(i) * time.Minute)
		validTo := now.AddDate(0, 0, -40).Add(time.Duration(i) * time.Minute)
		tdb.InsertSCDRow(t, "cve", fmt.Sprintf("e%d", i), validFrom, validTo)
	}

	require.NoError(t, ds.CleanupSCDData(ctx, 30))

	assert.Equal(t, 0, tdb.CountSCDRows(t), "all expired rows should be drained across batches")
}

func testCleanupHonorsCtxCancellation(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	now := time.Now().UTC()

	// Insert a single expired row so a non-canceled call would have something
	// to delete — confirms that nothing was removed because of cancellation.
	tdb.InsertSCDRow(t, "cve", "old", now.AddDate(0, 0, -45), now.AddDate(0, 0, -40))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := ds.CleanupSCDData(ctx, 30)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, tdb.CountSCDRows(t), "no rows should be deleted when ctx was canceled before the first batch")
}

// Most cases record day buckets: the CVE collector runs every hour and files
// what it writes under the UTC day, so one bucket receives many collections.
func TestRecordSnapshot(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	const day = 24 * time.Hour
	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	open := scdOpenSentinel

	collect := func(t *testing.T, bucket time.Time, sets map[string][]uint) {
		t.Helper()
		bitmaps := make(map[string]*roaring.Bitmap, len(sets))
		for id, hosts := range sets {
			bitmaps[id] = chart.NewBitmap(hosts)
		}
		require.NoError(t, ds.RecordBucketData(t.Context(), "cve", bucket, day, api.SampleStrategySnapshot, bitmaps))
	}
	hostsAt := func(t *testing.T, at time.Time, entityIDs ...string) int {
		t.Helper()
		got, err := ds.GetSCDSnapshotAt(t.Context(), "cve", at, nil, entityIDs)
		require.NoError(t, err)
		return got
	}
	rowsOf := func(t *testing.T, entityID string) int {
		t.Helper()
		var n int
		require.NoError(t, tdb.DB.GetContext(t.Context(), &n,
			`SELECT COUNT(*) FROM host_scd_data WHERE dataset = 'cve' AND entity_id = ?`, entityID))
		return n
	}
	// The reads rely on an entity's rows never overlapping.
	requireSoundRows := func(t *testing.T) {
		t.Helper()
		var overlapping, backwards int
		require.NoError(t, tdb.DB.GetContext(t.Context(), &overlapping, `
			SELECT COUNT(*) FROM host_scd_data a
			JOIN host_scd_data b ON b.dataset = a.dataset AND b.entity_id = a.entity_id AND b.id <> a.id
			WHERE a.dataset = 'cve' AND a.valid_from < b.valid_to AND b.valid_from < a.valid_to`))
		require.Zero(t, overlapping, "overlapping rows of one entity")
		require.NoError(t, tdb.DB.GetContext(t.Context(), &backwards,
			`SELECT COUNT(*) FROM host_scd_data WHERE valid_to < valid_from`))
		require.Zero(t, backwards, "rows ending before they start")
	}

	cases := []struct {
		name string
		fn   func(t *testing.T)
	}{
		{"collections of one day leave one row holding the last set", func(t *testing.T) {
			collect(t, d0, map[string][]uint{"CVE-A": {1}})
			collect(t, d0, map[string][]uint{"CVE-A": {1, 2}})
			collect(t, d0, map[string][]uint{"CVE-A": {3, 4, 5}})

			require.Equal(t, 1, rowsOf(t, "CVE-A"))
			require.Equal(t, 3, hostsAt(t, d0.Add(day)))
		}},
		{"a change on a later day keeps the earlier day's last set", func(t *testing.T) {
			collect(t, d0, map[string][]uint{"CVE-A": {1}})
			collect(t, d0, map[string][]uint{"CVE-A": {1, 2}})
			collect(t, d0.Add(day), map[string][]uint{"CVE-A": {1, 2, 3}})
			collect(t, d0.Add(day), map[string][]uint{"CVE-A": {7}})

			require.Equal(t, 2, rowsOf(t, "CVE-A"))
			require.Equal(t, 2, hostsAt(t, d0.Add(day)))
			require.Equal(t, 1, hostsAt(t, d0.Add(2*day)))
			requireSoundRows(t)
		}},
		{"a set that does not change for days stays one row", func(t *testing.T) {
			for i := range 3 {
				collect(t, d0.Add(time.Duration(i)*day), map[string][]uint{"CVE-A": {1, 2}})
			}

			require.Equal(t, 1, rowsOf(t, "CVE-A"))
			for i := 1; i <= 3; i++ {
				require.Equal(t, 2, hostsAt(t, d0.Add(time.Duration(i)*day)))
			}
		}},
		{"an entity that loses its hosts and gets some back the same day is counted", func(t *testing.T) {
			collect(t, d0, map[string][]uint{"CVE-A": {1}})
			collect(t, d0, nil)
			collect(t, d0, map[string][]uint{"CVE-A": {2, 3}})

			require.Equal(t, 2, hostsAt(t, d0.Add(day)))
			requireSoundRows(t)
		}},
		{"an entity that appears and loses its hosts the same day is not counted for it", func(t *testing.T) {
			collect(t, d0, map[string][]uint{"CVE-A": {1}, "CVE-B": {9}})
			collect(t, d0, map[string][]uint{"CVE-B": {9}})

			require.Zero(t, hostsAt(t, d0.Add(day), "CVE-A"))
			require.Equal(t, 1, hostsAt(t, d0.Add(day)))
			requireSoundRows(t)
		}},
		{"an entity open since an earlier day that loses its hosts and gets some back the same day", func(t *testing.T) {
			collect(t, d0, map[string][]uint{"CVE-A": {1, 2}})
			collect(t, d0.Add(day), nil)
			collect(t, d0.Add(day), map[string][]uint{"CVE-A": {3}})

			require.Equal(t, 2, rowsOf(t, "CVE-A"))
			require.Equal(t, 2, hostsAt(t, d0.Add(day)))
			require.Equal(t, 1, hostsAt(t, d0.Add(2*day)))
			requireSoundRows(t)
		}},
		{"an entity that loses its hosts is counted through the day before", func(t *testing.T) {
			collect(t, d0, map[string][]uint{"CVE-A": {1, 2}})
			collect(t, d0.Add(day), nil)

			require.Equal(t, 2, hostsAt(t, d0.Add(day)))
			require.Zero(t, hostsAt(t, d0.Add(2*day)))
			requireSoundRows(t)
		}},
		{"the first day buckets after history written by the hour", func(t *testing.T) {
			hour := func(h int) time.Time { return d0.Add(time.Duration(h) * time.Hour) }
			for _, r := range []scdSeedRow{
				// Changed during the day: its open row starts after the day's start.
				{"CVE-A", []uint{1}, hour(-43), hour(3)},
				{"CVE-A", []uint{1, 2}, hour(3), open},
				// Open since an earlier day.
				{"CVE-B", []uint{5}, hour(-17), open},
				// Opened during the day, about to lose its hosts.
				{"CVE-C", []uint{8}, hour(6), open},
				// Lost its hosts during the day, about to get some back.
				{"CVE-D", []uint{20}, hour(-30), hour(1)},
				{"CVE-D", []uint{20, 21}, hour(1), hour(4)},
				// Opened during the day and unchanged.
				{"CVE-E", []uint{30}, hour(2), open},
				// Its only row, from an earlier day, ended during the day; about to get hosts back.
				{"CVE-F", []uint{50, 51}, hour(-40), hour(3)},
			} {
				tdb.InsertSCDRowWithHostIDs(t, "cve", r.entityID, r.hostIDs, r.validFrom, r.validTo)
			}

			collect(t, d0, map[string][]uint{"CVE-A": {1, 2, 3}, "CVE-B": {5, 6}, "CVE-D": {22, 23, 24}, "CVE-E": {30}, "CVE-F": {52}})
			requireSoundRows(t)
			for id, want := range map[string]int{"CVE-A": 3, "CVE-B": 2, "CVE-C": 0, "CVE-D": 3, "CVE-E": 1, "CVE-F": 1} {
				require.Equal(t, want, hostsAt(t, d0.Add(day), id), id)
			}
			// The days before keep what the hourly rows said.
			for id, want := range map[string]int{"CVE-A": 1, "CVE-B": 1, "CVE-C": 0, "CVE-D": 1, "CVE-E": 0, "CVE-F": 2} {
				require.Equal(t, want, hostsAt(t, d0, id), id)
			}
			// So do the hours of the day the hourly rows already cover for entities that come back.
			for id, want := range map[string]int{"CVE-D": 2, "CVE-F": 2} {
				require.Equal(t, want, hostsAt(t, hour(2), id), id)
			}

			collect(t, d0, map[string][]uint{"CVE-A": {4}, "CVE-B": {5, 6}, "CVE-C": {8, 9}, "CVE-E": {30}, "CVE-F": {52}})
			requireSoundRows(t)
			for id, want := range map[string]int{"CVE-A": 1, "CVE-B": 2, "CVE-C": 2, "CVE-D": 0, "CVE-E": 1, "CVE-F": 1} {
				require.Equal(t, want, hostsAt(t, d0.Add(day), id), id)
			}

			collect(t, d0.Add(day), map[string][]uint{"CVE-A": {4, 5}, "CVE-B": {5, 6}, "CVE-C": {8, 9}, "CVE-D": {40}, "CVE-E": {31, 32, 33}, "CVE-F": {52}})
			requireSoundRows(t)
			for id, want := range map[string]int{"CVE-A": 1, "CVE-B": 2, "CVE-C": 2, "CVE-D": 0, "CVE-E": 1, "CVE-F": 1} {
				require.Equal(t, want, hostsAt(t, d0.Add(day), id), id)
			}
			for id, want := range map[string]int{"CVE-A": 2, "CVE-B": 2, "CVE-C": 2, "CVE-D": 1, "CVE-E": 3, "CVE-F": 1} {
				require.Equal(t, want, hostsAt(t, d0.Add(2*day), id), id)
			}
		}},
		// Lives here, not in its own top-level test, because those run in
		// parallel and it shrinks the package's close batch.
		{"open rows close across batches", func(t *testing.T) {
			testRecordSnapshotClosesAcrossBatches(t, tdb, ds)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer tdb.TruncateTables(t)
			c.fn(t)
		})
	}
}

func testRecordSnapshotClosesAcrossBatches(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	ctx := t.Context()

	prev := scdCloseBatch
	scdCloseBatch = 2
	t.Cleanup(func() { scdCloseBatch = prev })

	bucket := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	open := map[string]*roaring.Bitmap{"e0": chart.NewBitmap([]uint{1}), "e1": chart.NewBitmap([]uint{1}), "e2": chart.NewBitmap([]uint{1})}
	require.NoError(t, ds.RecordBucketData(ctx, "cve", bucket, time.Hour, api.SampleStrategySnapshot, open))
	// An empty snapshot closes every open row: three closes span two batches.
	require.NoError(t, ds.RecordBucketData(ctx, "cve", bucket.Add(time.Hour), time.Hour, api.SampleStrategySnapshot, nil))

	var stillOpen int
	require.NoError(t, tdb.DB.GetContext(ctx, &stillOpen, `SELECT COUNT(*) FROM host_scd_data WHERE valid_to = ?`, scdOpenSentinel))
	assert.Zero(t, stillOpen)
}

func TestApplyScrubMaskToDataset(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	cases := []struct {
		name string
		fn   func(t *testing.T, tdb *testutils.TestDB, ds *Datastore)
	}{
		{"EmptyMaskNoOp", testScrubEmptyMaskNoOp},
		{"ClearsAffectedBits", testScrubClearsAffectedBits},
		{"SkipsRowsMaskDoesNotTouch", testScrubSkipsRowsMaskDoesNotTouch},
		{"ChunkedAcrossWriteBatches", testScrubChunkedAcrossWriteBatches},
		{"HonorsCtxCancellation", testScrubHonorsCtxCancellation},
		{"OtherDatasetUnaffected", testScrubOtherDatasetUnaffected},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer tdb.TruncateTables(t)
			c.fn(t, tdb, ds)
		})
	}
}

func testScrubEmptyMaskNoOp(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	now := time.Now().UTC()
	id := tdb.InsertSCDRowWithHostIDs(t, "uptime", "", []uint{1, 2, 3}, now.Add(-time.Hour), now)
	before := tdb.SCDBlob(t, id)

	require.NoError(t, ds.ApplyScrubMaskToDataset(t.Context(), "uptime", nil, 0))
	assert.Equal(t, before, tdb.SCDBlob(t, id), "nil mask must not modify the row")

	require.NoError(t, ds.ApplyScrubMaskToDataset(t.Context(), "uptime", roaring.New(), 0))
	assert.Equal(t, before, tdb.SCDBlob(t, id), "empty mask must not modify the row")
}

func testScrubClearsAffectedBits(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	now := time.Now().UTC()
	id := tdb.InsertSCDRowWithHostIDs(t, "uptime", "", []uint{1, 2, 3, 4, 5}, now.Add(-time.Hour), now)

	mask := chart.NewBitmap([]uint{2, 4})
	require.NoError(t, ds.ApplyScrubMaskToDataset(t.Context(), "uptime", mask, 0))

	assert.Equal(t, []uint{1, 3, 5}, tdb.SCDHostIDs(t, id))
}

func testScrubSkipsRowsMaskDoesNotTouch(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	// Two rows: one with hosts the mask hits, one with hosts it doesn't. The
	// untouched row's bitmap MUST be byte-for-byte identical post-scrub —
	// this is the contract the skip-noop optimization promises.
	now := time.Now().UTC()
	hitID := tdb.InsertSCDRowWithHostIDs(t, "uptime", "a", []uint{1, 2, 3}, now.Add(-time.Hour), now)
	missID := tdb.InsertSCDRowWithHostIDs(t, "uptime", "b", []uint{10, 11, 12}, now.Add(-time.Hour), now)
	missBefore := tdb.SCDBlob(t, missID)

	mask := chart.NewBitmap([]uint{2})
	require.NoError(t, ds.ApplyScrubMaskToDataset(t.Context(), "uptime", mask, 0))

	assert.Equal(t, []uint{1, 3}, tdb.SCDHostIDs(t, hitID))
	assert.Equal(t, missBefore, tdb.SCDBlob(t, missID), "mask doesn't intersect — row must remain unchanged")
}

func testScrubChunkedAcrossWriteBatches(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	// Shrink the write-batch cap so a small number of rows still exercises
	// the multi-chunk path.
	prev := scdScrubWriteBatchCap
	scdScrubWriteBatchCap = 3
	t.Cleanup(func() { scdScrubWriteBatchCap = prev })

	now := time.Now().UTC()
	mask := chart.NewBitmap([]uint{1})

	// 7 rows, all containing host 1 → 7 affected rows → 3+3+1 across chunks.
	// Read batch of 4 forces two read pages, each splitting into multiple
	// CASE/WHEN UPDATEs.
	ids := make([]uint, 7)
	for i := range ids {
		ids[i] = tdb.InsertSCDRowWithHostIDs(t, "uptime", fmt.Sprintf("e%d", i),
			[]uint{1, 2}, now.Add(-time.Hour), now)
	}

	require.NoError(t, ds.ApplyScrubMaskToDataset(t.Context(), "uptime", mask, 4))

	for _, id := range ids {
		assert.Equal(t, []uint{2}, tdb.SCDHostIDs(t, id), "row %d", id)
	}
}

func testScrubHonorsCtxCancellation(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	now := time.Now().UTC()
	id := tdb.InsertSCDRowWithHostIDs(t, "uptime", "", []uint{1, 2}, now.Add(-time.Hour), now)
	before := tdb.SCDBlob(t, id)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := ds.ApplyScrubMaskToDataset(ctx, "uptime", chart.NewBitmap([]uint{1}), 0)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, before, tdb.SCDBlob(t, id), "row must be untouched when ctx was canceled before the first read")
}

// TestGetSCDDataMixedEncoding proves the lazy-migration premise: a dense legacy
// row and a roaring row for the same dataset are both decoded by the chart
// query path and contribute to the bucket's union. Without this, the day-1
// post-deploy story (mixed encodings coexisting until closed rows age out) is
// only covered by unit tests of DecodeBitmap, not by the wired-up read path.
func TestGetSCDDataMixedEncoding(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	startDate := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	endDate := startDate.Add(24 * time.Hour)
	// Rows must be open at bucketEnd (startDate + 2*bucketSize) for snapshot to
	// pick them, so seed them as open with valid_from comfortably before the
	// query window.
	validFrom := startDate.Add(-time.Hour)

	tdb.InsertSCDRowWithBlob(t, "cve", "CVE-A", testutils.DenseBlob([]uint{1, 2, 3}), validFrom, scdOpenSentinel)
	tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-B", []uint{3, 4, 5}, validFrom, scdOpenSentinel)

	pts, err := ds.GetSCDData(t.Context(), "cve",
		startDate, endDate, 24*time.Hour,
		api.SampleStrategySnapshot, nil, nil)
	require.NoError(t, err)
	require.Len(t, pts, 1)
	assert.Equal(t, 5, pts[0].Value, "union of dense {1,2,3} and roaring {3,4,5} = {1,2,3,4,5}")
}

func testScrubOtherDatasetUnaffected(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	now := time.Now().UTC()

	uptimeID := tdb.InsertSCDRowWithHostIDs(t, "uptime", "", []uint{1, 2, 3}, now.Add(-time.Hour), now)
	cveID := tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-1", []uint{1, 2, 3}, now.Add(-time.Hour), now)
	cveBefore := tdb.SCDBlob(t, cveID)

	mask := chart.NewBitmap([]uint{2})
	require.NoError(t, ds.ApplyScrubMaskToDataset(t.Context(), "uptime", mask, 0))

	assert.Equal(t, []uint{1, 3}, tdb.SCDHostIDs(t, uptimeID))
	assert.Equal(t, cveBefore, tdb.SCDBlob(t, cveID), "cve dataset must not be touched by an uptime scrub")
}
