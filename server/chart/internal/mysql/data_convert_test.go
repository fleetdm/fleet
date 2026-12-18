package mysql

import (
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/chart/api"
	"github.com/fleetdm/fleet/v4/server/chart/internal/testutils"
	"github.com/stretchr/testify/require"
)

func TestConvertOldSCDRows(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	const day = 24 * time.Hour
	d0 := time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)
	m := func(i int) time.Time { return d0.Add(time.Duration(i) * day) }
	// The first collection after the upgrade files under m(4).
	upgrade := m(4)
	// Not a midnight: the conversion starts at the midnight before it.
	oldest := m(-2).Add(5 * time.Hour)

	// Old rows as main's hourly collector left them, ending at the upgrade.
	seed := func(t *testing.T) {
		t.Helper()
		tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-A", []uint{1}, m(-1).Add(3*time.Hour), m(1).Add(5*time.Hour))
		tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-A", []uint{1, 2}, m(1).Add(5*time.Hour), scdOpenSentinel)
		tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-B", []uint{1}, m(0).Add(2*time.Hour), m(2).Add(time.Hour))
		// Live at no midnight.
		tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-C", []uint{3}, m(1).Add(time.Hour), m(1).Add(2*time.Hour))
		tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-D", []uint{1, 2}, m(2), scdOpenSentinel)
		tdb.InsertSCDRowWithBlob(t, "cve", "CVE-E", testutils.DenseBlob([]uint{4}), m(-2), scdOpenSentinel)
		tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-F", []uint{5}, m(0), m(1).Add(2*time.Hour))
		tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-F", []uint{6}, m(1).Add(2*time.Hour), m(2).Add(3*time.Hour))
		tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-F", []uint{5}, m(2).Add(3*time.Hour), scdOpenSentinel)
		// Gone at m(1), back with the same set at m(2).
		tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-I", []uint{9}, m(-1).Add(time.Hour), m(0).Add(time.Hour))
		tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-I", []uint{9}, m(1).Add(time.Hour), m(2).Add(time.Hour))
		// Live only at a midnight before the oldest one converted.
		tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-G", []uint{7}, m(-4).Add(time.Hour), m(-3).Add(time.Hour))
		tdb.InsertSCDRowWithHostIDs(t, "other", "CVE-A", []uint{1}, m(0), scdOpenSentinel)

		recordSnapshot(t, ds, "cve", upgrade, map[string][]uint{
			"CVE-A": {1, 2}, "CVE-D": {1, 2}, "CVE-E": {4}, "CVE-F": {5}, "CVE-H": {8},
		})
	}

	// The day reads of every converted midnight and the day after the upgrade,
	// for every entity selection, and the daily range read.
	type reads struct {
		snapshots []int
		daily     []api.DataPoint
	}
	read := func(t *testing.T) reads {
		t.Helper()
		var r reads
		for _, entityIDs := range [][]string{
			nil,
			{"CVE-A", "CVE-E", "CVE-F"},
			padEntityIDs(scdEntityInListMax+1, "CVE-A", "CVE-E", "CVE-F"),
		} {
			for i := -2; i <= 5; i++ {
				r.snapshots = append(r.snapshots, snapshotAt(t, ds, "cve", m(i), nil, entityIDs))
			}
		}
		var err error
		r.daily, err = ds.GetSCDData(t.Context(), "cve", m(-3), m(5), day, api.SampleStrategySnapshot, nil, nil)
		require.NoError(t, err)
		return r
	}

	wantHistory := []testutils.SCDHistoryRow{
		{EntityID: "CVE-A", ValidFrom: m(-1), ValidTo: m(1), HostIDs: []uint{1}},
		{EntityID: "CVE-A", ValidFrom: m(1), ValidTo: m(4), HostIDs: []uint{1, 2}},
		{EntityID: "CVE-A", ValidFrom: m(4), ValidTo: scdOpenSentinel, HostIDs: []uint{1, 2}},
		{EntityID: "CVE-B", ValidFrom: m(0), ValidTo: m(2), HostIDs: []uint{1}},
		{EntityID: "CVE-D", ValidFrom: m(2), ValidTo: m(4), HostIDs: []uint{1, 2}},
		{EntityID: "CVE-D", ValidFrom: m(4), ValidTo: scdOpenSentinel, HostIDs: []uint{1, 2}},
		{EntityID: "CVE-E", ValidFrom: m(-2), ValidTo: m(4), HostIDs: []uint{4}},
		{EntityID: "CVE-E", ValidFrom: m(4), ValidTo: scdOpenSentinel, HostIDs: []uint{4}},
		{EntityID: "CVE-F", ValidFrom: m(0), ValidTo: m(1), HostIDs: []uint{5}},
		{EntityID: "CVE-F", ValidFrom: m(1), ValidTo: m(2), HostIDs: []uint{6}},
		{EntityID: "CVE-F", ValidFrom: m(2), ValidTo: m(4), HostIDs: []uint{5}},
		{EntityID: "CVE-F", ValidFrom: m(4), ValidTo: scdOpenSentinel, HostIDs: []uint{5}},
		{EntityID: "CVE-H", ValidFrom: m(4), ValidTo: scdOpenSentinel, HostIDs: []uint{8}},
		{EntityID: "CVE-I", ValidFrom: m(-1), ValidTo: m(0), HostIDs: []uint{9}},
		{EntityID: "CVE-I", ValidFrom: m(1), ValidTo: m(2), HostIDs: []uint{9}},
	}
	// {1}, {1,2}, {4}, {5}, {6}, {8}, {9}: the dense {4} and the converted
	// {1,2} and {5} reuse the sets the collection stored.
	const wantSets = 7

	oldRowsOf := func(t *testing.T, dataset string) int {
		t.Helper()
		var n int
		require.NoError(t, tdb.DB.GetContext(t.Context(), &n, `SELECT COUNT(*) FROM host_scd_data WHERE dataset = ?`, dataset))
		return n
	}

	cases := []struct {
		name string
		fn   func(t *testing.T)
	}{
		{"old rows become reference rows and leave, with the same day reads", func(t *testing.T) {
			seed(t)
			before := read(t)
			require.Equal(t, 1, snapshotAt(t, ds, "cve", m(-3), nil, nil))

			converted, err := ds.convertOldSCDRows(t.Context(), "cve", oldest)
			require.NoError(t, err)
			require.True(t, converted)
			require.Equal(t, wantHistory, tdb.SCDHistory(t, "cve"))
			require.Equal(t, wantSets, tdb.CountSCDSets(t, "cve"))
			require.Equal(t, before, read(t), "converted rows and the old rows they copy are read together")

			require.NoError(t, ds.ConvertOldSCDRows(t.Context(), "cve", oldest))
			require.Zero(t, oldRowsOf(t, "cve"))
			require.Equal(t, 1, oldRowsOf(t, "other"))
			require.Equal(t, wantHistory, tdb.SCDHistory(t, "cve"))
			require.Equal(t, before, read(t))
			require.Zero(t, snapshotAt(t, ds, "cve", m(-3), nil, nil), "a midnight before the oldest is not converted")
			reads, err := ds.PlanSCDSnapshots(t.Context(), "cve", []time.Time{m(0), m(5)}, nil)
			require.NoError(t, err)
			require.False(t, reads[0].OldRows)
			require.False(t, reads[1].OldRows)

			// A second run finds nothing to convert.
			require.NoError(t, ds.ConvertOldSCDRows(t.Context(), "cve", oldest))
			require.Equal(t, wantHistory, tdb.SCDHistory(t, "cve"))
			require.Equal(t, wantSets, tdb.CountSCDSets(t, "cve"))
		}},
		{"a run after one interrupted while deleting deletes the rest and adds no row", func(t *testing.T) {
			seed(t)
			before := read(t)
			converted, err := ds.convertOldSCDRows(t.Context(), "cve", oldest)
			require.NoError(t, err)
			require.True(t, converted)
			_, err = tdb.DB.ExecContext(t.Context(), `DELETE FROM host_scd_data WHERE dataset = 'cve' ORDER BY id LIMIT 3`)
			require.NoError(t, err)

			require.NoError(t, ds.ConvertOldSCDRows(t.Context(), "cve", oldest))
			require.Zero(t, oldRowsOf(t, "cve"))
			require.Equal(t, wantHistory, tdb.SCDHistory(t, "cve"))
			require.Equal(t, wantSets, tdb.CountSCDSets(t, "cve"))
			require.Equal(t, before, read(t))
		}},
		{"old rows stay until a collection has written reference rows", func(t *testing.T) {
			tdb.InsertSCDRowWithHostIDs(t, "cve", "CVE-A", []uint{1}, m(0), scdOpenSentinel)

			require.NoError(t, ds.ConvertOldSCDRows(t.Context(), "cve", oldest))
			require.Equal(t, 1, oldRowsOf(t, "cve"))
			require.Empty(t, tdb.SCDHistory(t, "cve"))
			require.Zero(t, tdb.CountSCDSets(t, "cve"))
			require.Equal(t, 1, snapshotAt(t, ds, "cve", m(2), nil, nil))
		}},
		{"a dataset without old rows is left alone", func(t *testing.T) {
			recordSnapshot(t, ds, "cve", upgrade, map[string][]uint{"CVE-A": {1}})

			require.NoError(t, ds.ConvertOldSCDRows(t.Context(), "cve", oldest))
			require.Equal(t, []testutils.SCDHistoryRow{
				{EntityID: "CVE-A", ValidFrom: upgrade, ValidTo: scdOpenSentinel, HostIDs: []uint{1}},
			}, tdb.SCDHistory(t, "cve"))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer tdb.TruncateTables(t)
			c.fn(t)
		})
	}
}
