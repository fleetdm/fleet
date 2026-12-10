package mysql

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"testing"
	"time"

	"github.com/RoaringBitmap/roaring"
	"github.com/fleetdm/fleet/v4/server/chart"
	"github.com/fleetdm/fleet/v4/server/chart/api"
	"github.com/fleetdm/fleet/v4/server/chart/internal/testutils"
	"github.com/stretchr/testify/require"
)

func testRecordSnapshotStoresEachSetOnce(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	day := 24 * time.Hour
	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	// A set stored long ago and named by nothing is reused, and marked referenced so the cleanup keeps it.
	reused := tdb.InsertSCDSet(t, "cve", []uint{3}, d0)
	before := time.Now().UTC().Add(-time.Second)
	recordSnapshot(t, ds, "cve", d0, map[string][]uint{"CVE-A": {1, 2}, "CVE-B": {1, 2}, "CVE-C": {3}})

	require.Equal(t, 2, tdb.CountSCDSets(t, "cve"))
	var referencedAt time.Time
	require.NoError(t, tdb.DB.GetContext(t.Context(), &referencedAt,
		`SELECT referenced_at FROM host_scd_sets WHERE dataset = 'cve' AND set_key = ?`, reused[:]))
	require.True(t, referencedAt.After(before), "referenced_at %s", referencedAt)
	require.Equal(t, []testutils.SCDHistoryRow{
		{EntityID: "CVE-A", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: []uint{1, 2}},
		{EntityID: "CVE-B", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: []uint{1, 2}},
		{EntityID: "CVE-C", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: []uint{3}},
	}, tdb.SCDHistory(t, "cve"))
	require.Zero(t, tdb.CountSCDRows(t), "a snapshot dataset no longer writes host_scd_data")

	reads, err := ds.PlanSCDSnapshots(t.Context(), "cve", []time.Time{d0, d0.Add(day)}, nil)
	require.NoError(t, err)
	require.Len(t, reads, 2)
	require.Empty(t, reads[0].SetKeys, "nothing is live at the bucket's start")
	require.Len(t, reads[1].SetKeys, 2, "the instant needs each distinct set once")
	require.False(t, reads[1].OldRows)

	require.Equal(t, 3, snapshotAt(t, ds, "cve", d0.Add(day), nil, nil))
	require.Equal(t, 2, snapshotAt(t, ds, "cve", d0.Add(day), nil, []string{"CVE-A", "CVE-B"}))
	require.Equal(t, 1, snapshotAt(t, ds, "cve", d0.Add(day), chart.NewBitmap([]uint{3}), nil))
	pts, err := ds.GetSCDData(t.Context(), "cve", d0.Add(-day), d0.Add(day), day, api.SampleStrategySnapshot, nil, nil)
	require.NoError(t, err)
	require.Equal(t, []api.DataPoint{{Timestamp: d0, Value: 3}, {Timestamp: d0.Add(day), Value: 3}}, pts)

	// The next day keeps the unchanged rows and stores only the new set.
	recordSnapshot(t, ds, "cve", d0.Add(day), map[string][]uint{"CVE-A": {1, 2}, "CVE-B": {1, 2, 4}})
	require.Equal(t, 3, tdb.CountSCDSets(t, "cve"))
	require.Equal(t, []testutils.SCDHistoryRow{
		{EntityID: "CVE-A", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: []uint{1, 2}},
		{EntityID: "CVE-B", ValidFrom: d0, ValidTo: d0.Add(day), HostIDs: []uint{1, 2}},
		{EntityID: "CVE-B", ValidFrom: d0.Add(day), ValidTo: scdOpenSentinel, HostIDs: []uint{1, 2, 4}},
		{EntityID: "CVE-C", ValidFrom: d0, ValidTo: d0.Add(day), HostIDs: []uint{3}},
	}, tdb.SCDHistory(t, "cve"))
	require.Equal(t, 3, snapshotAt(t, ds, "cve", d0.Add(day), nil, nil))
	require.Equal(t, 3, snapshotAt(t, ds, "cve", d0.Add(2*day), nil, nil))
	require.Equal(t, 0, snapshotAt(t, ds, "cve", d0.Add(2*day), nil, []string{"CVE-C"}))
}

// The first collection after the upgrade closes the rows written before it, so
// each instant is read from one table only.
func testRecordSnapshotAfterUpgrade(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	day := 24 * time.Hour
	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	bucket := d0.Add(2 * day)
	openedInBucket := bucket.Add(3 * time.Hour)
	tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-A", []uint{1}, d0.Add(-day), d0)
	tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-A", []uint{1, 2}, d0, scdOpenSentinel)
	tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-B", []uint{5}, openedInBucket, scdOpenSentinel)
	tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-C", []uint{7}, d0, scdOpenSentinel)
	// Another dataset's old rows stay open.
	tdb.InsertSCDRowWithHostIDs(t, "other", "CVE-A", []uint{1}, d0, scdOpenSentinel)

	recordSnapshot(t, ds, "cve", bucket, map[string][]uint{"CVE-A": {1, 2, 3}, "CVE-B": {5, 6}, "CVE-D": {9}})

	var oldRows []struct {
		Dataset   string    `db:"dataset"`
		EntityID  string    `db:"entity_id"`
		ValidFrom time.Time `db:"valid_from"`
		ValidTo   time.Time `db:"valid_to"`
	}
	require.NoError(t, tdb.DB.SelectContext(t.Context(), &oldRows,
		`SELECT dataset, entity_id, valid_from, valid_to FROM host_scd_data ORDER BY dataset, entity_id, valid_from`))
	require.Len(t, oldRows, 5)
	for _, r := range oldRows {
		want := r.ValidTo
		switch {
		case r.Dataset == "other":
			want = scdOpenSentinel
		case r.ValidFrom.Equal(openedInBucket):
			want = openedInBucket
		case r.ValidFrom.Equal(d0):
			want = bucket
		}
		require.Equal(t, want, r.ValidTo, "%s %s from %s", r.Dataset, r.EntityID, r.ValidFrom)
	}
	require.Equal(t, []testutils.SCDHistoryRow{
		{EntityID: "CVE-A", ValidFrom: bucket, ValidTo: scdOpenSentinel, HostIDs: []uint{1, 2, 3}},
		{EntityID: "CVE-B", ValidFrom: bucket, ValidTo: scdOpenSentinel, HostIDs: []uint{5, 6}},
		{EntityID: "CVE-D", ValidFrom: bucket, ValidTo: scdOpenSentinel, HostIDs: []uint{9}},
	}, tdb.SCDHistory(t, "cve"))

	// No old row lives past the bucket, so later instants do not read them.
	reads, err := ds.PlanSCDSnapshots(t.Context(), "cve", []time.Time{d0, bucket, bucket.Add(day)}, nil)
	require.NoError(t, err)
	require.Len(t, reads, 3)
	require.True(t, reads[0].OldRows)
	require.True(t, reads[1].OldRows)
	require.False(t, reads[2].OldRows)

	// A past instant reads the old state, a later one the new state, never both.
	require.Equal(t, 1, snapshotAt(t, ds, "cve", d0, nil, nil))
	require.Equal(t, 3, snapshotAt(t, ds, "cve", bucket, nil, nil))
	require.Equal(t, 6, snapshotAt(t, ds, "cve", bucket.Add(day), nil, nil))
	require.Equal(t, 3, snapshotAt(t, ds, "cve", bucket.Add(day), nil, []string{"CVE-A"}))
	require.Equal(t, 2, snapshotAt(t, ds, "cve", bucket.Add(day), chart.NewBitmap([]uint{1, 7, 9}), nil))
	pts, err := ds.GetSCDData(t.Context(), "cve", d0.Add(-day), bucket.Add(day), day, api.SampleStrategySnapshot, nil, nil)
	require.NoError(t, err)
	got := make([]int, len(pts))
	for i, p := range pts {
		got[i] = p.Value
	}
	require.Equal(t, []int{3, 3, 6, 6}, got)

	recordSnapshot(t, ds, "cve", bucket.Add(day), map[string][]uint{"CVE-A": {1, 2, 3}})
	require.Equal(t, 3, snapshotAt(t, ds, "cve", bucket.Add(2*day), nil, nil))
	require.Equal(t, 6, snapshotAt(t, ds, "cve", bucket.Add(day), nil, nil))
	requireSoundHistory(t, tdb, "cve")
}

func TestGetSCDSnapshotAtMissingSet(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	defer tdb.TruncateTables(t)
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	tdb.InsertSCDRef(t, "cve", "CVE-A", []uint{1, 2}, d0, scdOpenSentinel, time.Now())
	gone := tdb.InsertSCDRef(t, "cve", "CVE-B", []uint{3}, d0, scdOpenSentinel, time.Now())
	_, err := tdb.DB.ExecContext(t.Context(), `DELETE FROM host_scd_sets WHERE set_key = ?`, gone[:])
	require.NoError(t, err)

	require.Equal(t, 2, snapshotAt(t, ds, "cve", d0.Add(time.Hour), nil, nil))
}

// Every batch a collection and a read split their statements into is exceeded:
// sets per upsert, reference rows per upsert, closes per update, keys per fetch.
func testRecordSnapshotManyEntities(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	const entities = 1100
	day := 24 * time.Hour
	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	first := make(map[string][]uint, entities)
	second := make(map[string][]uint, entities)
	for host := uint(1); host <= entities; host++ {
		id := fmt.Sprintf("CVE-%04d", host)
		first[id] = []uint{host}
		second[id] = []uint{host, entities + host}
	}

	recordSnapshot(t, ds, "cve", d0, first)
	require.Equal(t, entities, tdb.CountSCDSets(t, "cve"))
	require.Len(t, tdb.SCDHistory(t, "cve"), entities)
	require.Equal(t, entities, snapshotAt(t, ds, "cve", d0.Add(day), nil, nil))

	// Every entity changes: each row closes and another opens.
	recordSnapshot(t, ds, "cve", d0.Add(day), second)
	require.Equal(t, 2*entities, tdb.CountSCDSets(t, "cve"))
	require.Len(t, tdb.SCDHistory(t, "cve"), 2*entities)
	require.Equal(t, entities, snapshotAt(t, ds, "cve", d0.Add(day), nil, nil))
	require.Equal(t, 2*entities, snapshotAt(t, ds, "cve", d0.Add(2*day), nil, nil))
	pts, err := ds.GetSCDData(t.Context(), "cve", d0.Add(-day), d0.Add(2*day), day, api.SampleStrategySnapshot, nil, nil)
	require.NoError(t, err)
	require.Equal(t, []api.DataPoint{
		{Timestamp: d0, Value: entities},
		{Timestamp: d0.Add(day), Value: 2 * entities},
		{Timestamp: d0.Add(2 * day), Value: 2 * entities},
	}, pts)
	requireSoundHistory(t, tdb, "cve")
}

// Four sets of about 0.8 MB each: any two fit one statement's byte budget, three do not.
func testRecordSnapshotLargeSets(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	const hostsPerSet = 3_300_000
	day := 24 * time.Hour
	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	sets := make(map[string]*roaring.Bitmap, 4)
	for i := range uint32(4) {
		// Every other host ID, which a roaring bitmap cannot compress.
		set := roaring.New()
		for h := range uint32(hostsPerSet) {
			set.Add(2*h + i%2 + (i/2)*2*hostsPerSet)
		}
		require.Greater(t, len(chart.BitmapToBlob(set).Bytes), scdWriteByteBudget/3)
		require.Less(t, len(chart.BitmapToBlob(set).Bytes), scdWriteByteBudget/2)
		sets[fmt.Sprintf("CVE-%d", i)] = set
	}

	require.NoError(t, ds.RecordBucketData(t.Context(), "cve", d0, day, api.SampleStrategySnapshot, sets))

	require.Equal(t, 4, tdb.CountSCDSets(t, "cve"))
	require.Equal(t, 4*hostsPerSet, snapshotAt(t, ds, "cve", d0.Add(day), nil, nil))
	for id := range sets {
		require.Equal(t, hostsPerSet, snapshotAt(t, ds, "cve", d0.Add(day), nil, []string{id}), id)
	}
}

func testCleanupStoredSets(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	now := time.Now().UTC()

	tdb.InsertSCDRef(t, "cve", "aged-out", []uint{1}, now.AddDate(0, 0, -45), now.AddDate(0, 0, -40), now.AddDate(0, 0, -40))
	tdb.InsertSCDRef(t, "cve", "recent", []uint{2}, now.AddDate(0, 0, -10), now.AddDate(0, 0, -5), now.AddDate(0, 0, -5))
	// In use for months: its set was last named long ago.
	tdb.InsertSCDRef(t, "cve", "open", []uint{3}, now.AddDate(0, 0, -45), scdOpenSentinel, now.AddDate(0, 0, -45))
	// Named by nothing, but recently enough that a collection may be about to name it.
	tdb.InsertSCDSet(t, "cve", []uint{4}, now.Add(-time.Hour))
	tdb.InsertSCDSet(t, "cve", []uint{5}, now.Add(-48*time.Hour))

	require.NoError(t, ds.CleanupSCDData(t.Context(), 30))

	var entities []string
	for _, r := range tdb.SCDHistory(t, "cve") {
		entities = append(entities, r.EntityID)
	}
	require.Equal(t, []string{"open", "recent"}, entities)
	var hosts []uint
	require.NoError(t, tdb.DB.SelectContext(t.Context(), &hosts, `SELECT
		CASE host_bitmap WHEN ? THEN 2 WHEN ? THEN 3 WHEN ? THEN 4 ELSE 0 END h
		FROM host_scd_sets ORDER BY h`,
		chart.HostIDsToBlob([]uint{2}).Bytes, chart.HostIDsToBlob([]uint{3}).Bytes, chart.HostIDsToBlob([]uint{4}).Bytes))
	require.Equal(t, []uint{2, 3, 4}, hosts)
}

func testCleanupStoredSetsMultipleBatches(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	now := time.Now().UTC()
	prev := scdCleanupBatch
	scdCleanupBatch = 3
	t.Cleanup(func() { scdCleanupBatch = prev })

	for i := range 10 {
		from := now.AddDate(0, 0, -45).Add(time.Duration(i) * time.Minute)
		to := now.AddDate(0, 0, -40).Add(time.Duration(i) * time.Minute)
		tdb.InsertSCDRef(t, "cve", fmt.Sprintf("e%d", i), []uint{uint(i)}, from, to, to) //nolint:gosec // small test loop index
	}

	require.NoError(t, ds.CleanupSCDData(t.Context(), 30))
	require.Empty(t, tdb.SCDHistory(t, "cve"))
	require.Zero(t, tdb.CountSCDSets(t, "cve"))
}

// The cleanup locks the sets it deletes in referenced_at order and a collection
// locks the sets it writes in key order, so one can hold what the other waits for.
func testCleanupStoredSetsDeadlock(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	ctx := t.Context()
	now := time.Now().UTC()
	set := func(hosts ...uint) scdSet {
		blob := scdSetBlob(chart.NewBitmap(hosts))
		return scdSet{key: sha256.Sum256(blob.Bytes), blob: blob}
	}
	// Named by nothing and old enough to delete; the cleanup takes the older one first.
	older, newer := set(1), set(2)
	tdb.InsertSCDSet(t, "cve", []uint{1}, now.Add(-49*time.Hour))
	tdb.InsertSCDSet(t, "cve", []uint{2}, now.Add(-48*time.Hour))

	// A collection reuses the newer set. It writes more than the cleanup has
	// deleted by the time they deadlock, so MySQL rolls the cleanup back.
	collection, err := tdb.DB.BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer collection.Rollback() //nolint:errcheck // a no-op once committed
	sets := []scdSet{newer}
	for host := uint(100); host < 150; host++ {
		sets = append(sets, set(host))
	}
	require.NoError(t, upsertSCDSets(ctx, collection, "cve", sets, now))

	cleanup := make(chan error, 1)
	go func() { cleanup <- ds.CleanupSCDData(ctx, 30) }()
	deadline := time.Now().Add(10 * time.Second)
	for waiting := 0; waiting == 0; {
		require.True(t, time.Now().Before(deadline), "the cleanup never waited for the collection's lock")
		time.Sleep(10 * time.Millisecond)
		require.NoError(t, tdb.DB.GetContext(ctx, &waiting, `SELECT COUNT(*) FROM performance_schema.data_locks
			WHERE OBJECT_SCHEMA = DATABASE() AND OBJECT_NAME = 'host_scd_sets' AND LOCK_STATUS = 'WAITING'`))
	}

	// The cleanup holds the older set and waits for the newer one.
	require.NoError(t, upsertSCDSets(ctx, collection, "cve", []scdSet{older}, now))
	require.NoError(t, collection.Commit())

	require.NoError(t, <-cleanup)
	require.Equal(t, len(sets)+1, tdb.CountSCDSets(t, "cve"), "the collection marked both sets referenced")
}

func testScrubStoredSets(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	day := 24 * time.Hour
	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	original := map[string][]uint{"CVE-A": {1, 2, 3}, "CVE-B": {1, 2}, "CVE-C": {4}, "CVE-D": {1, 3}, "CVE-E": {3}}
	recordSnapshot(t, ds, "cve", d0, original)
	recordSnapshot(t, ds, "other", d0, map[string][]uint{"CVE-A": {1, 2, 3}})
	otherBefore := tdb.SCDHistory(t, "other")
	require.Equal(t, 5, tdb.CountSCDSets(t, "cve"))

	// A page of one set walks every page.
	require.NoError(t, ds.ApplyScrubMaskToDataset(t.Context(), "cve", chart.NewBitmap([]uint{3}), 1))

	scrubbed := []testutils.SCDHistoryRow{
		{EntityID: "CVE-A", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: []uint{1, 2}},
		{EntityID: "CVE-B", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: []uint{1, 2}},
		{EntityID: "CVE-C", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: []uint{4}},
		{EntityID: "CVE-D", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: []uint{1}},
		{EntityID: "CVE-E", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: []uint{}},
	}
	require.Equal(t, scrubbed, tdb.SCDHistory(t, "cve"))
	require.Equal(t, 4, tdb.CountSCDSets(t, "cve"), "the sets of CVE-A and CVE-B became one; CVE-E's is empty")
	require.Equal(t, 3, snapshotAt(t, ds, "cve", d0.Add(day), nil, nil))
	require.Zero(t, snapshotAt(t, ds, "cve", d0.Add(day), nil, []string{"CVE-E"}))
	require.Equal(t, otherBefore, tdb.SCDHistory(t, "other"))
	require.Equal(t, 3, snapshotAt(t, ds, "other", d0.Add(day), nil, nil))

	// Running it again changes nothing.
	require.NoError(t, ds.ApplyScrubMaskToDataset(t.Context(), "cve", chart.NewBitmap([]uint{3}), 0))
	require.Equal(t, scrubbed, tdb.SCDHistory(t, "cve"))
	require.Equal(t, 4, tdb.CountSCDSets(t, "cve"))

	// Collecting the scrubbed content keeps the rows as they are.
	recordSnapshot(t, ds, "cve", d0.Add(day), map[string][]uint{"CVE-A": {1, 2}, "CVE-B": {1, 2}, "CVE-C": {4}, "CVE-D": {1}, "CVE-E": {}})
	require.Equal(t, scrubbed, tdb.SCDHistory(t, "cve"))

	// Collecting the original content again stores it again, and the past stays scrubbed.
	recordSnapshot(t, ds, "cve", d0.Add(2*day), original)
	require.Equal(t, 7, tdb.CountSCDSets(t, "cve"))
	require.Equal(t, 2, snapshotAt(t, ds, "cve", d0.Add(2*day), nil, []string{"CVE-A"}))
	require.Equal(t, 3, snapshotAt(t, ds, "cve", d0.Add(3*day), nil, []string{"CVE-A"}))
	requireSoundHistory(t, tdb, "cve")
}

// A scrub leaves the parts of a set it does not touch as they were stored. The
// scrubbed set must still get the key a collection of the same hosts gives it,
// or that collection starts a new period for a set that did not change.
func testScrubStoredSetKeyedAsCollected(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	day := 24 * time.Hour
	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	// Three consecutive hosts serialize as a run when built from host IDs, and
	// as an array when a stored run is serialized again.
	recordSnapshot(t, ds, "cve", d0, map[string][]uint{"CVE-A": {1, 2, 3, 65537}})

	require.NoError(t, ds.ApplyScrubMaskToDataset(t.Context(), "cve", chart.NewBitmap([]uint{65537}), 0))
	recordSnapshot(t, ds, "cve", d0.Add(day), map[string][]uint{"CVE-A": {1, 2, 3}})

	require.Equal(t, []testutils.SCDHistoryRow{
		{EntityID: "CVE-A", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: []uint{1, 2, 3}},
	}, tdb.SCDHistory(t, "cve"))
	require.Equal(t, 1, tdb.CountSCDSets(t, "cve"))
}

// A dataset that was upgraded holds rows written before stored sets and stored
// sets; a scrub clears both, also where it leaves a row or a set with no hosts.
func testScrubOldRowsAndStoredSets(t *testing.T, tdb *testutils.TestDB, ds *Datastore) {
	day := 24 * time.Hour
	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	emptied := tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-A", []uint{3}, d0.Add(-2*day), d0.Add(-day))
	kept := tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-A", []uint{1, 3}, d0.Add(-day), scdOpenSentinel)
	recordSnapshot(t, ds, "cve", d0, map[string][]uint{"CVE-A": {1, 2, 3}, "CVE-B": {3}})

	require.NoError(t, ds.ApplyScrubMaskToDataset(t.Context(), "cve", chart.NewBitmap([]uint{3}), 0))

	require.Empty(t, tdb.SCDHostIDs(t, emptied))
	require.Equal(t, []uint{1}, tdb.SCDHostIDs(t, kept))
	require.Equal(t, []testutils.SCDHistoryRow{
		{EntityID: "CVE-A", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: []uint{1, 2}},
		{EntityID: "CVE-B", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: []uint{}},
	}, tdb.SCDHistory(t, "cve"))
	require.Zero(t, snapshotAt(t, ds, "cve", d0.Add(-day), nil, nil))
	require.Equal(t, 1, snapshotAt(t, ds, "cve", d0, nil, nil))
	require.Equal(t, 2, snapshotAt(t, ds, "cve", d0.Add(day), nil, nil))
}

func TestDeleteAllForDataset(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	defer tdb.TruncateTables(t)
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	for _, dataset := range []string{"cve", "other"} {
		tdb.InsertSCDRowWithHostIDs(t, dataset, "CVE-A", []uint{1}, d0.Add(-48*time.Hour), d0.Add(-24*time.Hour))
		tdb.InsertSCDRowWithHostIDs(t, dataset, "CVE-A", []uint{1, 2}, d0.Add(-24*time.Hour), scdOpenSentinel)
		recordSnapshot(t, ds, dataset, d0, map[string][]uint{"CVE-A": {1, 2, 3}, "CVE-B": {4}})
		recordSnapshot(t, ds, dataset, d0.Add(24*time.Hour), map[string][]uint{"CVE-A": {1}})
	}
	otherHistory := tdb.SCDHistory(t, "other")

	require.NoError(t, ds.DeleteAllForDataset(t.Context(), "cve", 1))

	require.Empty(t, tdb.SCDHistory(t, "cve"))
	require.Zero(t, tdb.CountSCDSets(t, "cve"))
	var cveRows int
	require.NoError(t, tdb.DB.GetContext(t.Context(), &cveRows, `SELECT COUNT(*) FROM host_scd_data WHERE dataset = 'cve'`))
	require.Zero(t, cveRows)

	require.Equal(t, otherHistory, tdb.SCDHistory(t, "other"))
	require.Equal(t, 3, tdb.CountSCDSets(t, "other"))
	require.Equal(t, 2, tdb.CountSCDRows(t))
}

// A collection that passed its enabled check before the dataset was disabled
// can commit while the global scrub runs. What it leaves must stay readable: a
// reference row naming a deleted set keeps its hosts off the chart once the
// dataset is collected again, because an unchanged set is not written twice.
func TestDeleteAllForDatasetDuringCollection(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	defer tdb.TruncateTables(t)
	ds := NewDatastore(tdb.Conns(), tdb.Logger)
	ctx := t.Context()

	set := func(hosts []uint) scdSet {
		blob := scdSetBlob(chart.NewBitmap(hosts))
		return scdSet{key: sha256.Sum256(blob.Bytes), blob: blob}
	}
	// The scrub waits for the stored set with a lock that also covers the keys
	// before it, so the set the collection adds has to sort after it.
	stored, collected := []uint{1}, []uint{2}
	if storedKey, collectedKey := set(stored).key, set(collected).key; bytes.Compare(storedKey[:], collectedKey[:]) > 0 {
		stored, collected = collected, stored
	}
	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	recordSnapshot(t, ds, "cve", d0, map[string][]uint{"CVE-A": stored})

	// Holding the stored set stops the scrub once it has deleted the reference rows.
	hold, err := tdb.DB.BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer hold.Rollback() //nolint:errcheck // a no-op once committed
	require.NoError(t, upsertSCDSets(ctx, hold, "cve", []scdSet{set(stored)}, time.Now().UTC()))

	scrub := make(chan error, 1)
	go func() { scrub <- ds.DeleteAllForDataset(ctx, "cve", 1) }()
	deadline := time.Now().Add(10 * time.Second)
	for waiting := 0; waiting == 0; {
		require.True(t, time.Now().Before(deadline), "the scrub never waited for the held set")
		time.Sleep(10 * time.Millisecond)
		require.NoError(t, tdb.DB.GetContext(ctx, &waiting, `SELECT COUNT(*) FROM performance_schema.data_locks
			WHERE OBJECT_SCHEMA = DATABASE() AND OBJECT_NAME = 'host_scd_sets' AND LOCK_STATUS = 'WAITING'`))
	}

	recordSnapshot(t, ds, "cve", d0, map[string][]uint{"CVE-B": collected})
	require.NoError(t, hold.Commit())
	require.NoError(t, <-scrub)

	require.Equal(t, []testutils.SCDHistoryRow{
		{EntityID: "CVE-B", ValidFrom: d0, ValidTo: scdOpenSentinel, HostIDs: collected},
	}, tdb.SCDHistory(t, "cve"))
}
