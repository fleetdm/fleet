package mysql

import (
	"crypto/sha256"
	"slices"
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

// seedSoftware inserts a `software` row and a linking `software_cve` row, so a
// CVE is attributed to software of the given name+source. Returns nothing — the
// resolver/collector queries match on name/source, not id.
func seedSoftware(t *testing.T, tdb *testutils.TestDB, name, source, cve string) {
	t.Helper()
	ctx := t.Context()

	// checksum is binary(16) UNIQUE NOT NULL; derive it from the row's own
	// identifying inputs so each seeded row is unique.
	sum := sha256.Sum256([]byte(name + "\x00" + source + "\x00" + cve))
	checksum := sum[:16]

	res, err := tdb.DB.ExecContext(ctx,
		`INSERT INTO software (name, version, source, checksum) VALUES (?, '1.0', ?, ?)`,
		name, source, checksum)
	require.NoError(t, err)
	swID, err := res.LastInsertId()
	require.NoError(t, err)

	_, err = tdb.DB.ExecContext(ctx,
		`INSERT INTO software_cve (software_id, cve) VALUES (?, ?)`, swID, cve)
	require.NoError(t, err)
}

// seedOSVuln attributes a CVE to an operating system via
// operating_system_vulnerabilities.
func seedOSVuln(t *testing.T, tdb *testutils.TestDB, osID uint, cve string) {
	t.Helper()
	_, err := tdb.DB.ExecContext(t.Context(),
		`INSERT INTO operating_system_vulnerabilities (operating_system_id, cve) VALUES (?, ?)`,
		osID, cve)
	require.NoError(t, err)
}

// seedCVEMeta inserts cve_meta for a CVE. Pass knownExploit to set the CISA flag.
func seedCVEMeta(t *testing.T, tdb *testutils.TestDB, cve string, cvss, epss float64, knownExploit bool) {
	t.Helper()
	_, err := tdb.DB.ExecContext(t.Context(),
		`INSERT INTO cve_meta (cve, cvss_score, epss_probability, cisa_known_exploit) VALUES (?, ?, ?, ?)`,
		cve, cvss, epss, knownExploit)
	require.NoError(t, err)
}

// seedCVEMetaNoScore inserts cve_meta with a NULL cvss_score, which is what
// Fleet stores for a CVE that NVD has no CVSS v3 base score for. Such a CVE is
// invisible to any cvss_score comparison, so it only resolves when no severity
// bound is set at all.
func seedCVEMetaNoScore(t *testing.T, tdb *testutils.TestDB, cve string, epss float64, knownExploit bool) {
	t.Helper()
	_, err := tdb.DB.ExecContext(t.Context(),
		`INSERT INTO cve_meta (cve, cvss_score, epss_probability, cisa_known_exploit) VALUES (?, NULL, ?, ?)`,
		cve, epss, knownExploit)
	require.NoError(t, err)
}

// collectCVEs records a collection of the CVE dataset for the given UTC day in
// which each CVE affects one host. CVEs with an open row that are left out get
// their row closed, as when the collector no longer finds a host for them.
func collectCVEs(t *testing.T, ds *Datastore, day time.Time, cves ...string) {
	t.Helper()
	bitmaps := make(map[string]*roaring.Bitmap, len(cves))
	for _, cve := range cves {
		bitmaps[cve] = chart.NewBitmap([]uint{1})
	}
	require.NoError(t, ds.RecordBucketData(t.Context(), api.MetricCVE, day, 24*time.Hour, api.SampleStrategySnapshot, bitmaps))
}

// TestCollectibleCVEs verifies the wide collection set: all severities on
// tracked software and OS vulnerabilities are collected (even without cve_meta),
// while CVEs on untracked software are excluded.
func TestCollectibleCVEs(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	defer tdb.TruncateTables(t)
	ds := NewDatastore(tdb.Conns(), tdb.Logger)
	ctx := t.Context()

	// Tracked software, low-severity CVE — collected despite low/absent severity.
	seedSoftware(t, tdb, "Google Chrome", "apps", "CVE-2026-1000")
	seedCVEMeta(t, tdb, "CVE-2026-1000", 3.0, 0.1, false)
	// Tracked software, no cve_meta at all — still collected (severity unknown).
	seedSoftware(t, tdb, "Adobe Acrobat", "programs", "CVE-2026-1001")
	// OS vulnerability — collected.
	seedOSVuln(t, tdb, 1, "CVE-2026-1002")
	// Untracked software — NOT collected.
	seedSoftware(t, tdb, "Slack", "apps", "CVE-2026-9000")

	got, err := ds.CollectibleCVEs(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"CVE-2026-1000", "CVE-2026-1001", "CVE-2026-1002"}, got)
	assert.NotContains(t, got, "CVE-2026-9000", "CVE on untracked software must not be collected")
}

// TestResolveCVEChartEntities exercises the read-time narrowing across every
// filter dimension. The fixture (all critical unless noted):
//
//	CVE-A  Chrome (browsers)   cvss 9.5  epss 0.80  kev=true
//	CVE-B  Firefox (browsers)  cvss 3.0  epss 0.10  kev=false  (low severity)
//	CVE-C  MS Word (office)    cvss 9.9  epss 0.20  kev=false
//	CVE-D  kernel-x (rpm, OS)  cvss 9.1  epss 0.50  kev=false
//	CVE-E  OS vuln (OS)        cvss 9.7  epss 0.90  kev=true
//	CVE-F  Slack (untracked)   cvss 10.0 epss 0.99  kev=true   (never tracked)
//	CVE-G  Chrome (browsers)   cvss NULL epss 0.40  kev=false  (no CVSS score)
//	CVE-H  Chrome (browsers)   no cve_meta row at all         (no NVD metadata)
//	CVE-I  OS vuln (OS)        no cve_meta row at all         (no NVD metadata)
//
// The resolver starts from the CVEs the last collection found on a host, so
// without a category a link in the software tables is neither needed nor
// enough. The rest of the fixture pins that under every filter:
//
//	CVE-J  Chrome (browsers)   cvss 9.6  epss 0.95  kev=true   (on no host, never collected)
//	CVE-K  Chrome (browsers)   cvss 9.6  epss 0.95  kev=true   (lost its last host as the window starts)
//	CVE-L  no software link    cvss 5.0  epss 0.35  kev=false  (collected, unlinked since)
//	CVE-M  Chrome (browsers)   cvss 9.6  epss 0.95  kev=true   (a row of another dataset only)
//
// Categories are read from the software tables, so CVE-L resolves only without
// one, and a category never lists more than no category does.
func TestResolveCVEChartEntities(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	defer tdb.TruncateTables(t)
	ds := NewDatastore(tdb.Conns(), tdb.Logger)
	ctx := t.Context()

	seedSoftware(t, tdb, "Google Chrome", "apps", "CVE-A")
	seedCVEMeta(t, tdb, "CVE-A", 9.5, 0.80, true)
	seedSoftware(t, tdb, "Firefox", "apps", "CVE-B")
	seedCVEMeta(t, tdb, "CVE-B", 3.0, 0.10, false)
	seedSoftware(t, tdb, "Microsoft Word", "programs", "CVE-C")
	seedCVEMeta(t, tdb, "CVE-C", 9.9, 0.20, false)
	seedSoftware(t, tdb, "kernel-default", "rpm_packages", "CVE-D")
	seedCVEMeta(t, tdb, "CVE-D", 9.1, 0.50, false)
	seedOSVuln(t, tdb, 1, "CVE-E")
	seedCVEMeta(t, tdb, "CVE-E", 9.7, 0.90, true)
	seedSoftware(t, tdb, "Slack", "apps", "CVE-F")
	seedCVEMeta(t, tdb, "CVE-F", 10.0, 0.99, true)
	seedSoftware(t, tdb, "Google Chrome", "apps", "CVE-G")
	seedCVEMetaNoScore(t, tdb, "CVE-G", 0.40, false)
	seedSoftware(t, tdb, "Google Chrome", "apps", "CVE-H")
	seedOSVuln(t, tdb, 1, "CVE-I")
	for _, cve := range []string{"CVE-J", "CVE-K", "CVE-M"} {
		seedSoftware(t, tdb, "Google Chrome", "apps", cve)
		seedCVEMeta(t, tdb, cve, 9.6, 0.95, true)
	}
	seedCVEMeta(t, tdb, "CVE-L", 5.0, 0.35, false)

	// CVE-F is on untracked software, which the collector never records.
	today := time.Date(2026, 4, 8, 0, 0, 0, 0, time.UTC)
	onHosts := []string{"CVE-A", "CVE-B", "CVE-C", "CVE-D", "CVE-E", "CVE-G", "CVE-H", "CVE-I", "CVE-L"}
	collectCVEs(t, ds, today.Add(-24*time.Hour), slices.Concat(onHosts, []string{"CVE-K"})...)
	collectCVEs(t, ds, today, onHosts...)
	require.NoError(t, ds.RecordBucketData(ctx, "other", today, 24*time.Hour, api.SampleStrategySnapshot,
		map[string]*roaring.Bitmap{"CVE-M": chart.NewBitmap([]uint{1})}))

	critMin, critMax := new(9.0), new(10.0)
	allCats := types.CVEChartFilter{CVSSMin: critMin, CVSSMax: critMax}

	cases := []struct {
		name   string
		filter types.CVEChartFilter
		want   []string
	}{
		{
			name:   "default critical, all categories",
			filter: allCats,
			want:   []string{"CVE-A", "CVE-C", "CVE-D", "CVE-E"}, // B low-severity, F untracked
		},
		{
			name:   "browsers only",
			filter: types.CVEChartFilter{CVSSMin: critMin, CVSSMax: critMax, Categories: []string{api.CVECategoryBrowsers}},
			want:   []string{"CVE-A"},
		},
		{
			name:   "OS category includes kernel software and OS vulns",
			filter: types.CVEChartFilter{CVSSMin: critMin, CVSSMax: critMax, Categories: []string{api.CVECategoryOS}},
			want:   []string{"CVE-D", "CVE-E"},
		},
		{
			name:   "known-exploit only",
			filter: types.CVEChartFilter{CVSSMin: critMin, CVSSMax: critMax, KnownExploit: true},
			want:   []string{"CVE-A", "CVE-E"},
		},
		{
			name:   "EPSS band 0.85-1.0",
			filter: types.CVEChartFilter{CVSSMin: critMin, CVSSMax: critMax, EPSSMin: new(0.85), EPSSMax: new(1.0)},
			want:   []string{"CVE-E"},
		},
		{
			name:   "exclude a collected CVE",
			filter: types.CVEChartFilter{CVSSMin: critMin, CVSSMax: critMax, ExcludeCVEs: []string{"CVE-A"}},
			want:   []string{"CVE-C", "CVE-D", "CVE-E"},
		},
		{
			name:   "exclude an uncollected CVE is a no-op",
			filter: types.CVEChartFilter{CVSSMin: critMin, CVSSMax: critMax, ExcludeCVEs: []string{"CVE-NOT-COLLECTED"}},
			want:   []string{"CVE-A", "CVE-C", "CVE-D", "CVE-E"},
		},
		{
			name:   "combined: browsers AND known-exploit",
			filter: types.CVEChartFilter{CVSSMin: critMin, CVSSMax: critMax, Categories: []string{api.CVECategoryBrowsers}, KnownExploit: true},
			want:   []string{"CVE-A"},
		},
		{
			// No cve_meta predicate at all: the cvss_score comparison is gone, and
			// so is the cve_meta join, so CVEs with a NULL score (G) and CVEs with
			// no metadata row whatsoever (H on software, I on an OS) all resolve.
			name:   "no severity bound includes every severity, unscored, and unknown-metadata CVEs",
			filter: types.CVEChartFilter{},
			want:   []string{"CVE-A", "CVE-B", "CVE-C", "CVE-D", "CVE-E", "CVE-G", "CVE-H", "CVE-I", "CVE-L"},
		},
		{
			// A category alone reads no cve_meta column: CVE-I has no metadata
			// row and is in the OS category only through its OS vulnerability.
			name:   "OS category with no bounds keeps unknown-metadata OS vulns",
			filter: types.CVEChartFilter{Categories: []string{api.CVECategoryOS}},
			want:   []string{"CVE-D", "CVE-E", "CVE-I"},
		},
		{
			// Filtering on any cve_meta column requires the row to exist, so an
			// unknown-metadata CVE drops out even though the predicate is
			// unrelated to severity.
			name:   "a known-exploit filter still requires cve_meta",
			filter: types.CVEChartFilter{KnownExploit: true},
			want:   []string{"CVE-A", "CVE-E"},
		},
		{
			name:   "an EPSS bound alone still requires cve_meta",
			filter: types.CVEChartFilter{EPSSMin: new(0.30)},
			want:   []string{"CVE-A", "CVE-D", "CVE-E", "CVE-G", "CVE-L"},
		},
		{
			// Category narrowing does not read cve_meta, so it does not
			// reintroduce the cve_meta requirement.
			name:   "category narrowing alone keeps unknown-metadata CVEs",
			filter: types.CVEChartFilter{Categories: []string{api.CVECategoryBrowsers}},
			want:   []string{"CVE-A", "CVE-B", "CVE-G", "CVE-H"},
		},
		{
			// The counterpart: an explicit full range is still a comparison, and
			// NULL fails every comparison, so the unscored CVE drops out.
			name:   "explicit full range excludes unscored CVEs",
			filter: types.CVEChartFilter{CVSSMin: new(0.0), CVSSMax: new(10.0)},
			want:   []string{"CVE-A", "CVE-B", "CVE-C", "CVE-D", "CVE-E", "CVE-L"},
		},
		{
			name:   "lower bound only",
			filter: types.CVEChartFilter{CVSSMin: new(9.0)},
			want:   []string{"CVE-A", "CVE-C", "CVE-D", "CVE-E"},
		},
		{
			name:   "upper bound only",
			filter: types.CVEChartFilter{CVSSMax: new(3.9)},
			want:   []string{"CVE-B"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.filter.Since = today
			got, err := ds.ResolveCVEChartEntities(ctx, tc.filter)
			require.NoError(t, err)
			require.NotNil(t, got, "resolver must return a non-nil slice")
			assert.ElementsMatch(t, tc.want, got)
			require.NotContains(t, got, "CVE-F", "a CVE the collector never records must never resolve")
		})
	}
}

// TestResolveCVEChartEntitiesWindow pins that a CVE no host has anymore still
// resolves while one of its rows is live inside the window, under each shape of
// the resolve query: no cve_meta predicate, CVSS alone, and any other predicate.
func TestResolveCVEChartEntitiesWindow(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	defer tdb.TruncateTables(t)
	ds := NewDatastore(tdb.Conns(), tdb.Logger)
	ctx := t.Context()

	for _, cve := range []string{"CVE-OPEN", "CVE-PATCHED", "CVE-OLD"} {
		seedSoftware(t, tdb, "Google Chrome", "apps", cve)
		seedCVEMeta(t, tdb, cve, 9.5, 0.50, true)
	}

	day0 := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	day := func(n int) time.Time { return day0.Add(time.Duration(n) * 24 * time.Hour) }
	collectCVEs(t, ds, day(0), "CVE-OPEN", "CVE-PATCHED", "CVE-OLD")
	collectCVEs(t, ds, day(1), "CVE-OPEN", "CVE-PATCHED") // CVE-OLD's row ends at day 1
	collectCVEs(t, ds, day(3), "CVE-OPEN")                // CVE-PATCHED's row ends at day 3

	filters := map[string]types.CVEChartFilter{
		"no cve_meta predicate": {},
		"CVSS alone":            {CVSSMin: new(9.0), CVSSMax: new(10.0)},
		"EPSS":                  {EPSSMin: new(0.30)},
		"known exploit":         {KnownExploit: true},
	}
	for name, filter := range filters {
		t.Run(name, func(t *testing.T) {
			filter.Since = day(2)
			got, err := ds.ResolveCVEChartEntities(ctx, filter)
			require.NoError(t, err)
			require.ElementsMatch(t, []string{"CVE-OPEN", "CVE-PATCHED"}, got,
				"a row that ends inside the window keeps its CVE; one that ended before it does not")

			// A row is live up to, not at, its valid_to.
			filter.Since = day(3)
			got, err = ds.ResolveCVEChartEntities(ctx, filter)
			require.NoError(t, err)
			require.ElementsMatch(t, []string{"CVE-OPEN"}, got)
		})
	}

	t.Run("no window start", func(t *testing.T) {
		_, err := ds.ResolveCVEChartEntities(ctx, types.CVEChartFilter{})
		require.Error(t, err, "a zero Since would read every row in retention")
	})
}

// Rows written before the upgrade that added host_scd_refs stay in
// host_scd_data, so a window that spans the upgrade resolves from both tables.
func TestResolveCVEChartEntitiesAcrossUpgrade(t *testing.T) {
	tdb := testutils.SetupTestDB(t, "chart_mysql")
	defer tdb.TruncateTables(t)
	ds := NewDatastore(tdb.Conns(), tdb.Logger)

	for _, cve := range []string{"CVE-OLD", "CVE-ANCIENT", "CVE-NEW", "CVE-BOTH", "CVE-OTHER"} {
		seedCVEMeta(t, tdb, cve, 9.5, 0.80, true)
	}
	upgrade := time.Date(2026, 4, 8, 0, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	tdb.InsertSCDRowWithHostIDs(t, api.MetricCVE, "CVE-OLD", []uint{1}, upgrade.Add(-2*day), upgrade)
	tdb.InsertSCDRowWithHostIDs(t, api.MetricCVE, "CVE-ANCIENT", []uint{1}, upgrade.Add(-10*day), upgrade.Add(-5*day))
	tdb.InsertSCDRowWithHostIDs(t, api.MetricCVE, "CVE-BOTH", []uint{1}, upgrade.Add(-2*day), upgrade)
	tdb.InsertSCDRef(t, api.MetricCVE, "CVE-BOTH", []uint{1}, upgrade, scdOpenSentinel, time.Now())
	tdb.InsertSCDRef(t, api.MetricCVE, "CVE-NEW", []uint{1}, upgrade, scdOpenSentinel, time.Now())
	tdb.InsertSCDRef(t, "other", "CVE-OTHER", []uint{1}, upgrade, scdOpenSentinel, time.Now())

	filters := map[string]types.CVEChartFilter{
		"no filter":      {},
		"CVSS range":     {CVSSMin: new(9.0), CVSSMax: new(10.0)},
		"known exploits": {KnownExploit: true},
	}
	for name, filter := range filters {
		t.Run(name, func(t *testing.T) {
			filter.Since = upgrade.Add(-3 * day)
			got, err := ds.ResolveCVEChartEntities(t.Context(), filter)
			require.NoError(t, err)
			require.ElementsMatch(t, []string{"CVE-OLD", "CVE-NEW", "CVE-BOTH"}, got)

			filter.Since = upgrade
			got, err = ds.ResolveCVEChartEntities(t.Context(), filter)
			require.NoError(t, err)
			require.ElementsMatch(t, []string{"CVE-NEW", "CVE-BOTH"}, got)
		})
	}
}
