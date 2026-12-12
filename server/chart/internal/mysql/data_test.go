package mysql

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/RoaringBitmap/roaring"
	"github.com/fleetdm/fleet/v4/server/chart"
	"github.com/fleetdm/fleet/v4/server/chart/api"
	"github.com/fleetdm/fleet/v4/server/chart/internal/testutils"
	"github.com/fleetdm/fleet/v4/server/chart/internal/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type scdSeedRow struct {
	entityID  string
	hostIDs   []uint
	validFrom time.Time
	validTo   time.Time
}

// snapshotAt reads one instant the way the service does: the plan, then the day.
func snapshotAt(t *testing.T, ds *Datastore, dataset string, at time.Time, mask *roaring.Bitmap, entityIDs []string) int {
	t.Helper()
	reads, err := ds.PlanSCDSnapshots(t.Context(), dataset, []time.Time{at}, entityIDs)
	require.NoError(t, err)
	require.Len(t, reads, 1)
	got, err := ds.GetSCDSnapshotAt(t.Context(), dataset, reads[0], mask, entityIDs)
	require.NoError(t, err)
	return got
}

func recordSnapshot(t *testing.T, ds *Datastore, dataset string, bucket time.Time, sets map[string][]uint) {
	t.Helper()
	bitmaps := make(map[string]*roaring.Bitmap, len(sets))
	for id, hosts := range sets {
		bitmaps[id] = chart.NewBitmap(hosts)
	}
	require.NoError(t, ds.RecordBucketData(t.Context(), dataset, bucket, 24*time.Hour, api.SampleStrategySnapshot, bitmaps))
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
			entityIDs: padEntityIDs(scdEntityInListMax, "CVE-A", "CVE-B", "CVE-C"),
			want:      []int{3},
		},
		{
			name:     "entityIDs above the IN list limit",
			rows:     fourEntities,
			strategy: api.SampleStrategySnapshot, start: b.Add(-day), end: b, bucketSize: day,
			entityIDs: padEntityIDs(scdEntityInListMax+1, "CVE-A", "CVE-B", "CVE-C"),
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

// padEntityIDs returns ids followed by entities that have no rows, n in all.
func padEntityIDs(n int, ids ...string) []string {
	out := append(make([]string, 0, n), ids...)
	for i := len(ids); i < n; i++ {
		out = append(out, fmt.Sprintf("CVE-pad-%d", i))
	}
	return out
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
			entityIDs: padEntityIDs(scdEntityInListMax+1, "CVE-A", "CVE-B", "CVE-C"),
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
			for _, r := range c.rows {
				tdb.InsertSCDRowWithHostIDs(t, "cve", r.entityID, r.hostIDs, r.validFrom, r.validTo)
			}
			// A row of another dataset live at every instant must never be counted.
			tdb.InsertSCDRowWithHostIDs(t, "uptime", "", []uint{1, 2, 3, 4, 5, 6, 7, 8}, d0.Add(-day), open)

			require.Equal(t, c.want, snapshotAt(t, ds, "cve", c.at, c.mask, c.entityIDs))
		})
	}
}

// A daily chart built one day at a time must match the range read, whichever
// table holds the history: rows written before stored sets existed, reference
// rows, or both, split where the first collection after an upgrade splits them.
func TestGetSCDSnapshotAtMatchesGetSCDData(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	day := 24 * time.Hour
	// Buckets start at 18:30 UTC, as a UTC+5:30 client's midnight; rows change on UTC hours.
	start := time.Date(2026, 4, 20, 18, 30, 0, 0, time.UTC)
	hour := func(h int) time.Time { return time.Date(2026, 4, 21, h, 0, 0, 0, time.UTC) }
	history := []scdSeedRow{
		{"CVE-A", []uint{1, 2}, hour(-30), hour(5)},
		{"CVE-A", []uint{1}, hour(5), hour(40)},
		{"CVE-A", []uint{1, 9}, hour(40), scdOpenSentinel},
		{"CVE-B", []uint{3}, hour(20), hour(21)},
		{"CVE-B", []uint{3, 4}, hour(60), scdOpenSentinel},
		{"CVE-C", []uint{5, 6, 7}, hour(-100), hour(70)},
		{"CVE-D", []uint{8}, hour(90), scdOpenSentinel},
		// Shares its sets with CVE-A.
		{"CVE-E", []uint{1}, hour(10), hour(50)},
		{"CVE-E", []uint{1, 9}, hour(50), hour(100)},
	}
	mask := chart.NewBitmap([]uint{1, 2, 3, 4, 5, 6, 8, 9})
	longList := padEntityIDs(scdEntityInListMax+1, "CVE-A", "CVE-B", "CVE-D")

	// The values read from the history held as old rows only, by entity list.
	var want map[string][]int
	for _, layout := range []struct {
		name string
		cut  time.Time
	}{
		{"old rows only", hour(1000)},
		{"reference rows only", hour(-1000)},
		{"old rows, then reference rows", hour(48)},
	} {
		t.Run(layout.name, func(t *testing.T) {
			defer tdb.TruncateTables(t)
			for _, r := range history {
				if r.validFrom.Before(layout.cut) {
					tdb.InsertSCDRowWithHostIDs(t, "cve", r.entityID, r.hostIDs, r.validFrom, minTime(r.validTo, layout.cut))
				}
				if r.validTo.After(layout.cut) {
					tdb.InsertSCDRef(t, "cve", r.entityID, r.hostIDs, maxTime(r.validFrom, layout.cut), r.validTo, time.Now())
				}
			}
			// Another dataset live at every instant must never be counted.
			tdb.InsertSCDRowWithHostIDs(t, "other", "CVE-A", []uint{1, 2, 3, 4, 5, 6, 7, 8}, hour(-1000), scdOpenSentinel)
			tdb.InsertSCDRef(t, "other", "CVE-A", []uint{1, 2, 3, 4, 5, 6, 7, 8}, hour(-1000), scdOpenSentinel, time.Now())

			got := map[string][]int{}
			for _, lists := range []struct {
				name      string
				entityIDs []string
			}{
				{"nil", nil},
				{"empty", []string{}},
				{"IN list", []string{"CVE-A", "CVE-B", "CVE-D"}},
				{"above the IN list limit", longList},
			} {
				pts, err := ds.GetSCDData(t.Context(), "cve", start.Add(-day), start.Add(5*day), day, api.SampleStrategySnapshot, mask, lists.entityIDs)
				require.NoError(t, err)
				require.Len(t, pts, 6)

				instants := make([]time.Time, len(pts))
				for i, p := range pts {
					instants[i] = p.Timestamp.Add(day)
				}
				reads, err := ds.PlanSCDSnapshots(t.Context(), "cve", instants, lists.entityIDs)
				require.NoError(t, err)
				require.Len(t, reads, len(instants))
				for i, p := range pts {
					if lists.entityIDs != nil && len(lists.entityIDs) == 0 {
						require.Equal(t, types.SCDSnapshotRead{At: instants[i]}, reads[i], "an empty list plans nothing to read")
					}
					n, err := ds.GetSCDSnapshotAt(t.Context(), "cve", reads[i], mask, lists.entityIDs)
					require.NoError(t, err)
					require.Equal(t, p.Value, n, "day starting %s, entities %s", p.Timestamp, lists.name)
					got[lists.name] = append(got[lists.name], n)
				}
			}

			if want == nil {
				want = got
				distinct := map[int]struct{}{}
				for _, v := range want["nil"] {
					distinct[v] = struct{}{}
				}
				require.Greater(t, len(distinct), 2, "the seeded history must change from day to day")
				require.Equal(t, []int{0, 0, 0, 0, 0, 0}, want["empty"])
				return
			}
			require.Equal(t, want, got)
		})
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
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
		{"StoredSetsDeadlock", testCleanupStoredSetsDeadlock},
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

	// In each table, a row that ended before retention (30 days), one that ended
	// within it, and an open one: only the first is deleted.
	tdb.InsertSCDRow(t, "cve", "old", now.AddDate(0, 0, -45), now.AddDate(0, 0, -40))
	tdb.InsertSCDRow(t, "cve", "recent", now.AddDate(0, 0, -10), now.AddDate(0, 0, -5))
	tdb.InsertSCDRow(t, "cve", "open", now.AddDate(0, 0, -45), scdOpenSentinel)
	tdb.InsertSCDRef(t, "cve", "old", []uint{1}, now.AddDate(0, 0, -45), now.AddDate(0, 0, -40), now.AddDate(0, 0, -40))
	tdb.InsertSCDRef(t, "cve", "recent", []uint{2}, now.AddDate(0, 0, -10), now.AddDate(0, 0, -5), now.AddDate(0, 0, -5))
	// In use for months: its set was last named long ago.
	tdb.InsertSCDRef(t, "cve", "open", []uint{3}, now.AddDate(0, 0, -45), scdOpenSentinel, now.AddDate(0, 0, -45))
	// Named by nothing, but recently enough that a collection may be about to name it.
	tdb.InsertSCDSet(t, "cve", []uint{4}, now.Add(-time.Hour))
	tdb.InsertSCDSet(t, "cve", []uint{5}, now.Add(-48*time.Hour))

	require.NoError(t, ds.CleanupSCDData(ctx, 30))

	var entities []string
	require.NoError(t, tdb.DB.SelectContext(ctx, &entities, `SELECT entity_id FROM host_scd_data ORDER BY entity_id`))
	require.Equal(t, []string{"open", "recent"}, entities)
	entities = nil
	for _, r := range tdb.SCDHistory(t, "cve") {
		entities = append(entities, r.EntityID)
	}
	require.Equal(t, []string{"open", "recent"}, entities)
	var hosts []uint
	require.NoError(t, tdb.DB.SelectContext(ctx, &hosts, `SELECT
		CASE host_bitmap WHEN ? THEN 2 WHEN ? THEN 3 WHEN ? THEN 4 ELSE 0 END h
		FROM host_scd_sets ORDER BY h`,
		chart.HostIDsToBlob([]uint{2}).Bytes, chart.HostIDsToBlob([]uint{3}).Bytes, chart.HostIDsToBlob([]uint{4}).Bytes))
	require.Equal(t, []uint{2, 3, 4}, hosts)
}

func testCleanupMultipleBatches(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	ctx := t.Context()
	now := time.Now().UTC()

	// Shrink batch size so we can prove the loop iterates without inserting
	// thousands of rows.
	prev := scdCleanupBatch
	scdCleanupBatch = 3
	t.Cleanup(func() { scdCleanupBatch = prev })

	// 10 expired rows in each table, and the 10 sets the reference rows name:
	// 4 iterations each at batch size 3 (3 + 3 + 3 + 1, where the final partial
	// batch terminates the loop).
	for i := range 10 {
		validFrom := now.AddDate(0, 0, -45).Add(time.Duration(i) * time.Minute)
		validTo := now.AddDate(0, 0, -40).Add(time.Duration(i) * time.Minute)
		tdb.InsertSCDRow(t, "cve", fmt.Sprintf("e%d", i), validFrom, validTo)
		tdb.InsertSCDRef(t, "cve", fmt.Sprintf("e%d", i), []uint{uint(i)}, validFrom, validTo, validTo) //nolint:gosec // small test loop index
	}

	require.NoError(t, ds.CleanupSCDData(ctx, 30))

	require.Zero(t, tdb.CountSCDRows(t))
	require.Empty(t, tdb.SCDHistory(t, "cve"))
	require.Zero(t, tdb.CountSCDSets(t, "cve"))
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

	collect := func(t *testing.T, bucket time.Time, sets map[string][]uint) {
		t.Helper()
		recordSnapshot(t, ds, "cve", bucket, sets)
	}
	hostsAt := func(t *testing.T, at time.Time, entityIDs ...string) int {
		t.Helper()
		return snapshotAt(t, ds, "cve", at, nil, entityIDs)
	}
	rowsOf := func(t *testing.T, entityID string) int {
		t.Helper()
		n := 0
		for _, r := range tdb.SCDHistory(t, "cve") {
			if r.EntityID == entityID {
				n++
			}
		}
		return n
	}

	cases := []struct {
		name string
		fn   func(t *testing.T)
	}{
		{"a change on a later day keeps the earlier day's last set", func(t *testing.T) {
			collect(t, d0, map[string][]uint{"CVE-A": {1}})
			collect(t, d0, map[string][]uint{"CVE-A": {1, 2}})
			collect(t, d0.Add(day), map[string][]uint{"CVE-A": {1, 2, 3}})
			collect(t, d0.Add(day), map[string][]uint{"CVE-A": {7}})

			require.Equal(t, 2, rowsOf(t, "CVE-A"))
			require.Equal(t, 2, hostsAt(t, d0.Add(day)))
			require.Equal(t, 1, hostsAt(t, d0.Add(2*day)))
			requireSoundHistory(t, tdb, "cve")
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
			requireSoundHistory(t, tdb, "cve")
		}},
		{"an entity that appears and loses its hosts the same day is not counted for it", func(t *testing.T) {
			collect(t, d0, map[string][]uint{"CVE-A": {1}, "CVE-B": {9}})
			collect(t, d0, map[string][]uint{"CVE-B": {9}})

			require.Zero(t, hostsAt(t, d0.Add(day), "CVE-A"))
			require.Equal(t, 1, hostsAt(t, d0.Add(day)))
			requireSoundHistory(t, tdb, "cve")
		}},
		{"an entity open since an earlier day that loses its hosts and gets some back the same day", func(t *testing.T) {
			collect(t, d0, map[string][]uint{"CVE-A": {1, 2}})
			collect(t, d0.Add(day), nil)
			require.Equal(t, 2, hostsAt(t, d0.Add(day)), "counted through the day before")
			require.Zero(t, hostsAt(t, d0.Add(2*day)))

			collect(t, d0.Add(day), map[string][]uint{"CVE-A": {3}})

			require.Equal(t, 2, rowsOf(t, "CVE-A"))
			require.Equal(t, 2, hostsAt(t, d0.Add(day)))
			require.Equal(t, 1, hostsAt(t, d0.Add(2*day)))
			requireSoundHistory(t, tdb, "cve")
		}},
		{"a failed write leaves a changed entity's open row in place", func(t *testing.T) {
			collect(t, d0, map[string][]uint{"CVE-A": {1}})

			// An entity ID longer than the column fails the insert of the batch
			// that also replaces CVE-A's row.
			tooLong := "CVE-" + strings.Repeat("9", 100)
			err := ds.RecordBucketData(t.Context(), "cve", d0.Add(day), day, api.SampleStrategySnapshot, map[string]*roaring.Bitmap{
				"CVE-A": chart.NewBitmap([]uint{1, 2}),
				tooLong: chart.NewBitmap([]uint{3}),
			})
			require.Error(t, err)

			require.Equal(t, 1, rowsOf(t, "CVE-A"))
			require.Equal(t, 1, hostsAt(t, d0.Add(2*day), "CVE-A"))
		}},
		{"each distinct set is stored once", func(t *testing.T) {
			testRecordSnapshotStoresEachSetOnce(t, tdb, ds)
		}},
		{"the first collection after the upgrade closes the rows written before it", func(t *testing.T) {
			testRecordSnapshotAfterUpgrade(t, tdb, ds)
		}},
		{"more entities and sets than one statement carries", func(t *testing.T) {
			testRecordSnapshotManyEntities(t, tdb, ds)
		}},
		{"sets too large to share a statement", func(t *testing.T) {
			testRecordSnapshotLargeSets(t, tdb, ds)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer tdb.TruncateTables(t)
			c.fn(t)
		})
	}
}

// requireSoundHistory fails the test if two reference rows of one entity overlap or a row ends before it starts.
func requireSoundHistory(t *testing.T, tdb *testutils.TestDB, dataset string) {
	t.Helper()
	history := tdb.SCDHistory(t, dataset)
	for i, r := range history {
		require.False(t, r.ValidTo.Before(r.ValidFrom), "row of %s from %s ends before it starts", r.EntityID, r.ValidFrom)
		if i > 0 && history[i-1].EntityID == r.EntityID {
			require.False(t, r.ValidFrom.Before(history[i-1].ValidTo), "rows of %s overlap at %s", r.EntityID, r.ValidFrom)
		}
	}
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
		{"StoredSets", testScrubStoredSets},
		{"StoredSetKeyedAsCollected", testScrubStoredSetKeyedAsCollected},
		{"OldRowsAndStoredSets", testScrubOldRowsAndStoredSets},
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
