package mysql

import (
	"context"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/fleetdm/fleet/v4/server/fleet"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestAtomicTableSwapVulnerabilityCountsDropsStaleOldTable(t *testing.T) {
	mock, ds := mockDatastore(t)
	defer ds.Close()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DROP TABLE IF EXISTS vulnerability_host_counts_swap")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(vulnerabilityHostCountsSwapTableSchema)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DROP TABLE IF EXISTS vulnerability_host_counts_old")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)RENAME TABLE\s+vulnerability_host_counts TO vulnerability_host_counts_old,\s+vulnerability_host_counts_swap TO vulnerability_host_counts`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("DROP TABLE vulnerability_host_counts_old")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	require.NoError(t, ds.atomicTableSwapVulnerabilityCounts(t.Context(), vulnerabilityCounts{}))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestVulnerabilities(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"TestListVulnerabilities", testListVulnerabilities},
		{"TestVulnerabilityWithOS", testVulnerabilityWithOS},
		{"TestVulnerabilityWithSoftware", testVulnerabilityWithSoftware},
		{"TestIsCVEKnownToFleet", testIsCVEKnownToFleet},
		{"TestListCVEs", testListCVEs},
		{"TestListPublishedCVEs", testListPublishedCVEs},
		{"TestOSVersionsByCVEFailsGracefullyWithNoOSVersionRows", testOSVersionsByCVEFailsGracefullyWithNoOSVersionRows},
		{"TestOSVersionsByCVE", testOSVersionsByCVE},
		{"TestSoftwareByCVE", testSoftwareByCVE},
		{"TestVulnerabilitiesPagination", testVulnerabilitiesPagination},
		{"TestVulnerabilitiesTeamFilter", testVulnerabilitiesTeamFilter},
		{"TestListVulnerabilitiesSort", testListVulnerabilitiesSort},
		{"TestListVulnerabilitiesSortByCreatedAt", testListVulnerabilitiesSortByCreatedAt},
		{"TestVulnerabilitiesFilters", testVulnerabilitiesFilters},
		{"TestCountVulnerabilities", testCountVulnerabilities},
		{"TestInsertVulnerabilityCounts", testInsertVulnerabilityCounts},
		{"TestVulnerabilityHostCountBatchInserts", testVulnerabilityHostCountBatchInserts},
		{"TestVulnerabilityHostCountSwapRecovery", testVulnerabilityHostCountSwapRecovery},
		{"TestListVulnerabilitiesCursorPagination", testListVulnerabilitiesCursorPagination},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Helper()
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func testListVulnerabilities(t *testing.T, ds *Datastore) {
	mockTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	opts := fleet.VulnListOptions{}
	list, _, err := ds.ListVulnerabilities(context.Background(), opts)
	require.NoError(t, err)
	require.Empty(t, list)

	// Insert Host Count
	insertStmt := `
		INSERT INTO vulnerability_host_counts (cve, team_id, host_count, global_stats)
		VALUES (?, ?, ?, ?)
	`
	_, err = ds.writer(context.Background()).Exec(insertStmt, "CVE-2020-1234", 0, 10, 1)
	require.NoError(t, err)
	_, err = ds.writer(context.Background()).Exec(insertStmt, "CVE-2020-1235", 0, 15, 1)
	require.NoError(t, err)
	_, err = ds.writer(context.Background()).Exec(insertStmt, "CVE-2020-1236", 0, 20, 1)
	require.NoError(t, err)

	// No Vulns unless OS or Software Vulns are inserted
	list, _, err = ds.ListVulnerabilities(context.Background(), opts)
	require.NoError(t, err)
	require.Len(t, list, 0)

	// insert OS Vuln
	_, err = ds.InsertOSVulnerabilities(context.Background(), []fleet.OSVulnerability{
		{
			OSID:              1,
			CVE:               "CVE-2020-1234",
			ResolvedInVersion: ptr.String("1.0.0"),
		},
		{
			OSID: 1,
			CVE:  "CVE-2020-1235",
		},
	}, fleet.MSRCSource)
	require.NoError(t, err)

	// insert Software Vuln
	_, err = ds.InsertSoftwareVulnerability(context.Background(), fleet.SoftwareVulnerability{
		SoftwareID: 1,
		CVE:        "CVE-2020-1236",
	}, fleet.NVDSource)
	require.NoError(t, err)

	// insert CVEMeta
	err = ds.InsertCVEMeta(context.Background(), []fleet.CVEMeta{
		{
			CVE:              "CVE-2020-1234",
			CVSSScore:        ptr.Float64(7.5),
			EPSSProbability:  ptr.Float64(0.5),
			CISAKnownExploit: ptr.Bool(true),
			Published:        ptr.Time(mockTime),
			Description:      "Test CVE 2020-1234",
		},
	})
	require.NoError(t, err)

	expected := map[string]fleet.VulnerabilityWithMetadata{
		"CVE-2020-1234": {
			CVE: fleet.CVE{
				CVE:              "CVE-2020-1234",
				DetailsLink:      "https://nvd.nist.gov/vuln/detail/CVE-2020-1234",
				CVSSScore:        ptr.Float64Ptr(7.5),
				EPSSProbability:  ptr.Float64Ptr(0.5),
				CISAKnownExploit: ptr.BoolPtr(true),
				CVEPublished:     ptr.TimePtr(mockTime),
				Description:      ptr.StringPtr("Test CVE 2020-1234"),
			},
			HostsCount: 10,
			Source:     fleet.MSRCSource,
		},
		"CVE-2020-1235": {
			CVE:        fleet.CVE{CVE: "CVE-2020-1235"},
			HostsCount: 15,
			Source:     fleet.MSRCSource,
		},
		"CVE-2020-1236": {
			CVE:        fleet.CVE{CVE: "CVE-2020-1236"},
			HostsCount: 20,
			Source:     fleet.NVDSource,
		},
	}
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{IsEE: true})
	require.NoError(t, err)
	require.Len(t, list, 3)
	for _, vuln := range list {
		expectedVuln, ok := expected[vuln.CVE.CVE]
		require.True(t, ok)
		require.Equal(t, expectedVuln.CVE, vuln.CVE)
		require.Equal(t, expectedVuln.HostsCount, vuln.HostsCount)
	}

	// Test Fleet Free: the NVD link still depends on the published date.
	expected = map[string]fleet.VulnerabilityWithMetadata{
		"CVE-2020-1234": {
			CVE:        fleet.CVE{CVE: "CVE-2020-1234", DetailsLink: "https://nvd.nist.gov/vuln/detail/CVE-2020-1234"},
			HostsCount: 10,
			Source:     fleet.MSRCSource,
		},
		"CVE-2020-1235": {
			CVE:        fleet.CVE{CVE: "CVE-2020-1235"},
			HostsCount: 15,
			Source:     fleet.MSRCSource,
		},
		"CVE-2020-1236": {
			CVE:        fleet.CVE{CVE: "CVE-2020-1236"},
			HostsCount: 20,
			Source:     fleet.NVDSource,
		},
	}
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	require.Len(t, list, 3)
	for _, vuln := range list {
		expectedVuln, ok := expected[vuln.CVE.CVE]
		require.True(t, ok)
		require.Equal(t, expectedVuln.CVE, vuln.CVE)
		require.Equal(t, expectedVuln.HostsCount, vuln.HostsCount)
	}
}

func testVulnerabilityWithOS(t *testing.T, ds *Datastore) {
	mockTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	ctx := context.Background()

	v, err := ds.Vulnerability(ctx, "CVE-2020-1234", nil, false)
	require.Nil(t, v)
	require.Error(t, err)
	var nfe *common_mysql.NotFoundError
	require.ErrorAs(t, err, &nfe)

	known, err := ds.IsCVEKnownToFleet(ctx, "CVE-2020-1234")
	require.NoError(t, err)
	require.False(t, known)

	// Insert Host Count
	insertStmt := `
		INSERT INTO vulnerability_host_counts (cve, team_id, host_count, global_stats)
		VALUES (?, ?, ?, ?), (?, ?, ?, ?), (?, ?, ?, ?)
	`
	_, err = ds.writer(context.Background()).Exec(insertStmt,
		"CVE-2020-1234", 0, 10, 1, // global
		"CVE-2020-1234", 1, 4, 0, // team 1
		"CVE-2020-1234", 0, 6, 0, // no team
	)
	require.NoError(t, err)

	// // insert OS Vuln
	_, err = ds.InsertOSVulnerabilities(context.Background(), []fleet.OSVulnerability{
		{
			OSID:              1,
			CVE:               "CVE-2020-1234",
			ResolvedInVersion: ptr.String("1.0.0"),
		},
	}, fleet.MSRCSource)
	require.NoError(t, err)

	// Matched CVEs can lack cve_meta, e.g. when MSRC publishes a CVE before NVD does.
	known, err = ds.IsCVEKnownToFleet(ctx, "CVE-2020-1234")
	require.NoError(t, err)
	require.True(t, known)
	for teamID, hostsCount := range map[*uint]uint{nil: 10, new(uint(1)): 4, new(uint(0)): 6} {
		for _, includeCVEScores := range []bool{false, true} {
			v, err = ds.Vulnerability(ctx, "CVE-2020-1234", teamID, includeCVEScores)
			require.NoError(t, err)
			require.Equal(t, fleet.CVE{CVE: "CVE-2020-1234"}, v.CVE)
			require.Equal(t, hostsCount, v.HostsCount)
			require.Equal(t, fleet.MSRCSource, v.Source)
		}
	}

	// // insert CVEMeta
	err = ds.InsertCVEMeta(context.Background(), []fleet.CVEMeta{
		{
			CVE:              "CVE-2020-1234",
			CVSSScore:        ptr.Float64(7.5),
			EPSSProbability:  ptr.Float64(0.5),
			CISAKnownExploit: ptr.Bool(true),
			Published:        ptr.Time(mockTime),
			Description:      "Test CVE 2020-1234",
		},
	})
	require.NoError(t, err)

	expected := fleet.VulnerabilityWithMetadata{
		CVE: fleet.CVE{
			CVE:         "CVE-2020-1234",
			DetailsLink: "https://nvd.nist.gov/vuln/detail/CVE-2020-1234",
		},
		HostsCount: 10,
		Source:     fleet.MSRCSource,
		CreatedAt:  mockTime,
	}

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		// Mock the time to make it easier to check
		_, err := q.ExecContext(ctx, "UPDATE operating_system_vulnerabilities SET created_at = ? WHERE cve = ?", mockTime, expected.CVE.CVE)
		return err
	})

	// No CVSSScores
	v, err = ds.Vulnerability(ctx, "CVE-2020-1234", nil, false)
	require.NoError(t, err)
	require.Equal(t, expected.CVE, v.CVE)
	require.Equal(t, expected.HostsCount, v.HostsCount)
	require.Equal(t, expected.Source, v.Source)
	require.Equal(t, expected.CreatedAt, v.CreatedAt)

	// Team 1
	expected.HostsCount = 4
	v, err = ds.Vulnerability(ctx, "CVE-2020-1234", ptr.Uint(1), false)
	require.NoError(t, err)
	require.Equal(t, expected.CVE, v.CVE)
	require.Equal(t, expected.HostsCount, v.HostsCount)
	require.Equal(t, expected.Source, v.Source)
	require.Equal(t, expected.CreatedAt, v.CreatedAt)

	// No Team
	expected.HostsCount = 6
	v, err = ds.Vulnerability(ctx, "CVE-2020-1234", ptr.Uint(0), false)
	require.NoError(t, err)
	require.Equal(t, expected.CVE, v.CVE)
	require.Equal(t, expected.HostsCount, v.HostsCount)
	require.Equal(t, expected.Source, v.Source)
	require.Equal(t, expected.CreatedAt, v.CreatedAt)

	expected = fleet.VulnerabilityWithMetadata{
		CVE: fleet.CVE{
			CVE:              "CVE-2020-1234",
			DetailsLink:      "https://nvd.nist.gov/vuln/detail/CVE-2020-1234",
			CVSSScore:        ptr.Float64Ptr(7.5),
			EPSSProbability:  ptr.Float64Ptr(0.5),
			CISAKnownExploit: ptr.BoolPtr(true),
			CVEPublished:     ptr.TimePtr(mockTime),
			Description:      ptr.StringPtr("Test CVE 2020-1234"),
		},
		HostsCount: 10,
		Source:     fleet.MSRCSource,
		CreatedAt:  mockTime,
	}

	// With CVSSScores
	v, err = ds.Vulnerability(ctx, "CVE-2020-1234", nil, true)
	require.NoError(t, err)
	require.Equal(t, expected.CVE, v.CVE)
	require.Equal(t, expected.HostsCount, v.HostsCount)
	require.Equal(t, expected.Source, v.Source)
	require.Equal(t, expected.CreatedAt, v.CreatedAt)
}

func testIsCVEKnownToFleet(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	require.NoError(t, ds.InsertCVEMeta(ctx, []fleet.CVEMeta{{CVE: "CVE-2020-0001", CVSSScore: new(5.0)}}))
	_, err := ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{SoftwareID: 1, CVE: "CVE-2020-0002"}, fleet.NVDSource)
	require.NoError(t, err)
	_, err = ds.InsertOSVulnerability(ctx, fleet.OSVulnerability{OSID: 1, CVE: "CVE-2020-0003"}, fleet.MSRCSource)
	require.NoError(t, err)

	for cve, want := range map[string]bool{
		"CVE-2020-0001": true, // cve_meta only: NVD knows it, nothing matched
		"CVE-2020-0002": true, // software match only
		"CVE-2020-0003": true, // OS match only
		"CVE-2020-0004": false,
	} {
		known, err := ds.IsCVEKnownToFleet(ctx, cve)
		require.NoError(t, err)
		require.Equal(t, want, known, cve)
	}
}

func testVulnerabilityWithSoftware(t *testing.T, ds *Datastore) {
	mockTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	ctx := context.Background()

	v, err := ds.Vulnerability(ctx, "CVE-2020-1234", nil, false)
	require.Nil(t, v)
	require.Error(t, err)
	var nfe *common_mysql.NotFoundError
	require.ErrorAs(t, err, &nfe)

	// Insert Host Count
	insertStmt := `
		INSERT INTO vulnerability_host_counts (cve, team_id, host_count, global_stats)
		VALUES (?, ?, ?, ?)
	`

	_, err = ds.writer(context.Background()).Exec(insertStmt, "CVE-2020-1234", 0, 10, 1)
	require.NoError(t, err)
	_, err = ds.writer(context.Background()).Exec(insertStmt, "CVE-2020-1234", 1, 4, 0)
	require.NoError(t, err)
	_, err = ds.writer(context.Background()).Exec(insertStmt, "CVE-2020-1234", 0, 6, 0)
	require.NoError(t, err)

	// insert Software Vuln
	_, err = ds.InsertSoftwareVulnerability(context.Background(), fleet.SoftwareVulnerability{
		SoftwareID: 1,
		CVE:        "CVE-2020-1234",
	}, fleet.NVDSource)
	require.NoError(t, err)

	known, err := ds.IsCVEKnownToFleet(ctx, "CVE-2020-1234")
	require.NoError(t, err)
	require.True(t, known)
	v, err = ds.Vulnerability(ctx, "CVE-2020-1234", nil, true)
	require.NoError(t, err)
	require.Equal(t, fleet.CVE{CVE: "CVE-2020-1234"}, v.CVE)
	require.Equal(t, uint(10), v.HostsCount)
	require.Equal(t, fleet.NVDSource, v.Source)

	// insert CVEMeta
	err = ds.InsertCVEMeta(context.Background(), []fleet.CVEMeta{
		{
			CVE:              "CVE-2020-1234",
			CVSSScore:        ptr.Float64(7.5),
			EPSSProbability:  ptr.Float64(0.5),
			CISAKnownExploit: ptr.Bool(true),
			Published:        ptr.Time(mockTime),
			Description:      "Test CVE 2020-1234",
		},
	})
	require.NoError(t, err)

	// No CVSSScores
	expected := fleet.VulnerabilityWithMetadata{
		CVE: fleet.CVE{
			CVE:         "CVE-2020-1234",
			DetailsLink: "https://nvd.nist.gov/vuln/detail/CVE-2020-1234",
		},
		HostsCount: 10,
		Source:     fleet.NVDSource,
		CreatedAt:  mockTime,
	}

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		// Mock the time to make it easier to check
		_, err := q.ExecContext(ctx, "UPDATE software_cve SET created_at = ? WHERE cve = ?", mockTime, expected.CVE.CVE)
		return err
	})

	// Global (all teams)
	v, err = ds.Vulnerability(ctx, "CVE-2020-1234", nil, false)
	require.NoError(t, err)
	require.Equal(t, expected.CVE, v.CVE)
	require.Equal(t, expected.HostsCount, v.HostsCount)
	require.Equal(t, expected.Source, v.Source)
	require.Equal(t, expected.CreatedAt, v.CreatedAt)

	// Team 1
	expected.HostsCount = 4
	v, err = ds.Vulnerability(ctx, "CVE-2020-1234", ptr.Uint(1), false)
	require.NoError(t, err)
	require.Equal(t, expected.CVE, v.CVE)
	require.Equal(t, expected.HostsCount, v.HostsCount)
	require.Equal(t, expected.Source, v.Source)
	require.Equal(t, expected.CreatedAt, v.CreatedAt)

	// No Team
	expected.HostsCount = 6
	v, err = ds.Vulnerability(ctx, "CVE-2020-1234", ptr.Uint(0), false)
	require.NoError(t, err)
	require.Equal(t, expected.CVE, v.CVE)
	require.Equal(t, expected.HostsCount, v.HostsCount)
	require.Equal(t, expected.Source, v.Source)
	require.Equal(t, expected.CreatedAt, v.CreatedAt)

	// With CVSSScores
	expected = fleet.VulnerabilityWithMetadata{
		CVE: fleet.CVE{
			CVE:              "CVE-2020-1234",
			DetailsLink:      "https://nvd.nist.gov/vuln/detail/CVE-2020-1234",
			CVSSScore:        ptr.Float64Ptr(7.5),
			EPSSProbability:  ptr.Float64Ptr(0.5),
			CISAKnownExploit: ptr.BoolPtr(true),
			CVEPublished:     ptr.TimePtr(mockTime),
			Description:      ptr.StringPtr("Test CVE 2020-1234"),
		},
		HostsCount: 10,
		Source:     fleet.NVDSource,
		CreatedAt:  mockTime,
	}

	v, err = ds.Vulnerability(ctx, "CVE-2020-1234", nil, true)
	require.NoError(t, err)
	require.Equal(t, expected.CVE, v.CVE)
	require.Equal(t, expected.HostsCount, v.HostsCount)
	require.Equal(t, expected.Source, v.Source)
	require.Equal(t, expected.CreatedAt, v.CreatedAt)
}

func testVulnerabilitiesPagination(t *testing.T, ds *Datastore) {
	seedVulnerabilities(t, ds)

	opts := fleet.VulnListOptions{
		ListOptions: fleet.ListOptions{
			Page:    0,
			PerPage: 5,
		},
	}

	list, meta, err := ds.ListVulnerabilities(context.Background(), opts)
	require.NoError(t, err)
	require.Len(t, list, 5)
	require.NotNil(t, meta)
	require.False(t, meta.HasPreviousResults)
	require.True(t, meta.HasNextResults)

	opts.ListOptions.Page = 1
	list, meta, err = ds.ListVulnerabilities(context.Background(), opts)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.NotNil(t, meta)
	require.True(t, meta.HasPreviousResults)
	require.False(t, meta.HasNextResults)
}

func testVulnerabilitiesTeamFilter(t *testing.T, ds *Datastore) {
	seedVulnerabilities(t, ds)

	//
	// Team 1
	//
	opts := fleet.VulnListOptions{
		TeamID: ptr.Uint(1),
	}

	list, _, err := ds.ListVulnerabilities(context.Background(), opts)
	require.NoError(t, err)
	require.Len(t, list, 6)

	checkCounts := map[string]int{
		"CVE-2020-1234": 20,
		"CVE-2020-1235": 19,
		"CVE-2020-1236": 18,
		"CVE-2020-1238": 16,
		"CVE-2020-1239": 15,
		// No team host counts for CVE-2020-1240
		"CVE-2020-1241": 14,
	}

	for _, vuln := range list {
		require.EqualValues(t, checkCounts[vuln.CVE.CVE], vuln.HostsCount, vuln.CVE)
	}

	//
	// Team 0 (no team)
	//
	opts = fleet.VulnListOptions{
		TeamID: ptr.Uint(0),
	}

	list, _, err = ds.ListVulnerabilities(context.Background(), opts)
	require.NoError(t, err)
	require.Len(t, list, 6)

	checkCounts = map[string]int{
		"CVE-2020-1234": 80,
		"CVE-2020-1235": 71,
		"CVE-2020-1236": 62,
		"CVE-2020-1238": 44,
		"CVE-2020-1239": 35,
		// No team host counts for CVE-2020-1240
		"CVE-2020-1241": 26,
	}

	for _, vuln := range list {
		require.EqualValues(t, checkCounts[vuln.CVE.CVE], vuln.HostsCount, vuln.CVE)
	}

	//
	// Global (all teams)
	//
	opts = fleet.VulnListOptions{}

	list, _, err = ds.ListVulnerabilities(context.Background(), opts)
	require.NoError(t, err)
	require.Len(t, list, 7)

	checkCounts = map[string]int{
		"CVE-2020-1234": 100,
		"CVE-2020-1235": 90,
		"CVE-2020-1236": 80,
		"CVE-2020-1237": 70,
		"CVE-2020-1238": 60,
		"CVE-2020-1239": 50,
		// No team host counts for CVE-2020-1240
		"CVE-2020-1241": 40,
	}

	for _, vuln := range list {
		require.EqualValues(t, checkCounts[vuln.CVE.CVE], vuln.HostsCount, vuln.CVE)
	}
}

func testListVulnerabilitiesSort(t *testing.T, ds *Datastore) {
	seedVulnerabilities(t, ds)

	opts := fleet.VulnListOptions{
		IsEE: true,
		ListOptions: fleet.ListOptions{
			Page:           0,
			PerPage:        5,
			OrderKey:       "cve",
			OrderDirection: fleet.OrderDescending,
		},
	}

	list, _, err := ds.ListVulnerabilities(context.Background(), opts)
	require.NoError(t, err)
	require.Len(t, list, 5)
	require.Equal(t, "CVE-2020-1241", list[0].CVE.CVE)
	require.Equal(t, "CVE-2020-1239", list[1].CVE.CVE)
	require.Equal(t, "CVE-2020-1238", list[2].CVE.CVE)
	require.Equal(t, "CVE-2020-1237", list[3].CVE.CVE)
	require.Equal(t, "CVE-2020-1236", list[4].CVE.CVE)

	opts.ListOptions.OrderKey = "cve_published"
	opts.ListOptions.OrderDirection = fleet.OrderAscending
	list, _, err = ds.ListVulnerabilities(context.Background(), opts)
	require.NoError(t, err)
	require.Len(t, list, 5)
	require.Equal(t, "CVE-2020-1241", list[0].CVE.CVE) // NULL dates are sorted first
	require.Equal(t, "CVE-2020-1234", list[1].CVE.CVE)
	require.Equal(t, "CVE-2020-1236", list[2].CVE.CVE)
	require.Equal(t, "CVE-2020-1235", list[3].CVE.CVE)
	require.Equal(t, "CVE-2020-1237", list[4].CVE.CVE)

	t.Run("rejects_unknown_key", func(t *testing.T) {
		_, _, err := ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{
			ListOptions: fleet.ListOptions{OrderKey: "h.node_key"},
		})
		require.Error(t, err)
	})
}

func testListVulnerabilitiesSortByCreatedAt(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// osOnly exists only in operating_system_vulnerabilities, swOnly and newest
	// only in software_cve, and crossTable is in both with its older row on the
	// OS side so the minimum has to span the two tables.
	const (
		osOnly     = "CVE-2020-0001"
		swOnly     = "CVE-2020-0002"
		crossTable = "CVE-2020-0003"
		newest     = "CVE-2020-0004"
	)

	host := test.NewHost(t, ds, "host1", "192.168.0.1", "1111", "1111", time.Now())
	require.NoError(t, ds.UpdateHostOperatingSystem(ctx, host.ID, fleet.OperatingSystem{
		Name:     "Windows 11 Pro",
		Version:  "10.0.22000.3007",
		Arch:     "x86_64",
		Platform: "windows",
	}))
	_, err := ds.UpdateHostSoftware(ctx, host.ID, []fleet.Software{
		{Name: "Chrome", Version: "1.0.0", Source: "programs"},
	})
	require.NoError(t, err)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))

	_, err = ds.InsertOSVulnerabilities(ctx, []fleet.OSVulnerability{
		{OSID: 1, CVE: osOnly},
		{OSID: 1, CVE: crossTable},
	}, fleet.MSRCSource)
	require.NoError(t, err)

	for _, cve := range []string{swOnly, crossTable, newest} {
		_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{SoftwareID: 1, CVE: cve}, fleet.NVDSource)
		require.NoError(t, err)
	}

	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	setCreatedAt := []struct {
		table string
		cve   string
		at    time.Time
	}{
		{"operating_system_vulnerabilities", crossTable, base},
		{"software_cve", swOnly, base.Add(1 * time.Hour)},
		{"operating_system_vulnerabilities", osOnly, base.Add(2 * time.Hour)},
		{"software_cve", newest, base.Add(3 * time.Hour)},
		{"software_cve", crossTable, base.Add(4 * time.Hour)},
	}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		for _, s := range setCreatedAt {
			if _, err := q.ExecContext(ctx, fmt.Sprintf("UPDATE %s SET created_at = ? WHERE cve = ?", s.table), s.at, s.cve); err != nil {
				return err
			}
		}
		return nil
	})

	expectedCreatedAt := map[string]time.Time{
		crossTable: base,
		swOnly:     base.Add(1 * time.Hour),
		osOnly:     base.Add(2 * time.Hour),
		newest:     base.Add(3 * time.Hour),
	}
	ascending := []string{crossTable, swOnly, osOnly, newest}
	descending := []string{newest, osOnly, swOnly, crossTable}

	require.NoError(t, ds.UpdateVulnerabilityHostCounts(ctx, 5))

	assertOrder := func(t *testing.T, opts fleet.VulnListOptions, want []string) {
		t.Helper()
		opts.ListOptions.OrderKey = "created_at"
		list, _, err := ds.ListVulnerabilities(ctx, opts)
		require.NoError(t, err)
		got := make([]string, 0, len(list))
		for _, vuln := range list {
			got = append(got, vuln.CVE.CVE)
			require.Equal(t, expectedCreatedAt[vuln.CVE.CVE], vuln.CreatedAt, "created_at for %s", vuln.CVE.CVE)
		}
		require.Equal(t, want, got)
	}

	for _, isEE := range []bool{true, false} {
		t.Run(fmt.Sprintf("is_ee=%t", isEE), func(t *testing.T) {
			assertOrder(t, fleet.VulnListOptions{
				IsEE:        isEE,
				ListOptions: fleet.ListOptions{OrderDirection: fleet.OrderAscending},
			}, ascending)

			assertOrder(t, fleet.VulnListOptions{
				IsEE:        isEE,
				ListOptions: fleet.ListOptions{OrderDirection: fleet.OrderDescending},
			}, descending)
		})
	}

	t.Run("team_scoped", func(t *testing.T) {
		assertOrder(t, fleet.VulnListOptions{
			IsEE:        true,
			TeamID:      new(team.ID),
			ListOptions: fleet.ListOptions{OrderDirection: fleet.OrderAscending},
		}, ascending)
	})

	t.Run("cursor_pagination", func(t *testing.T) {
		var got []string
		var after string
		for range len(ascending) {
			list, _, err := ds.ListVulnerabilities(ctx, fleet.VulnListOptions{
				IsEE: true,
				ListOptions: fleet.ListOptions{
					PerPage:        1,
					OrderKey:       "created_at",
					OrderDirection: fleet.OrderAscending,
					After:          after,
				},
			})
			require.NoError(t, err)
			if len(list) == 0 {
				break
			}
			require.Len(t, list, 1)
			got = append(got, list[0].CVE.CVE)
			after = list[0].CreatedAt.Format("2006-01-02 15:04:05")
		}
		require.Equal(t, ascending, got)
	})

	// Added last because the cursor subtest above compares only the primary
	// sort column, so it would skip a CVE that ties with the previous page.
	t.Run("ties_break_on_cve", func(t *testing.T) {
		const tiedWithSwOnly = "CVE-2020-0000"
		_, err := ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{SoftwareID: 1, CVE: tiedWithSwOnly}, fleet.NVDSource)
		require.NoError(t, err)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, "UPDATE software_cve SET created_at = ? WHERE cve = ?", base.Add(1*time.Hour), tiedWithSwOnly)
			return err
		})
		expectedCreatedAt[tiedWithSwOnly] = base.Add(1 * time.Hour)
		require.NoError(t, ds.UpdateVulnerabilityHostCounts(ctx, 5))

		assertOrder(t, fleet.VulnListOptions{
			IsEE:        true,
			ListOptions: fleet.ListOptions{OrderDirection: fleet.OrderAscending},
		}, []string{crossTable, tiedWithSwOnly, swOnly, osOnly, newest})
		// The cve tie-break stays ascending when the primary sort is descending.
		assertOrder(t, fleet.VulnListOptions{
			IsEE:        true,
			ListOptions: fleet.ListOptions{OrderDirection: fleet.OrderDescending},
		}, []string{newest, osOnly, tiedWithSwOnly, swOnly, crossTable})
	})

	// software_cve.created_at is nullable; a NULL there must not hide the dated
	// OS row for the same CVE.
	t.Run("null_software_created_at", func(t *testing.T) {
		const mixedNull = "CVE-2020-0005"
		_, err := ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{SoftwareID: 1, CVE: mixedNull}, fleet.NVDSource)
		require.NoError(t, err)
		_, err = ds.InsertOSVulnerabilities(ctx, []fleet.OSVulnerability{{OSID: 1, CVE: mixedNull}}, fleet.MSRCSource)
		require.NoError(t, err)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx, "UPDATE software_cve SET created_at = NULL WHERE cve = ?", mixedNull); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, "UPDATE operating_system_vulnerabilities SET created_at = ? WHERE cve = ?", base.Add(30*time.Minute), mixedNull)
			return err
		})
		expectedCreatedAt[mixedNull] = base.Add(30 * time.Minute)
		require.NoError(t, ds.UpdateVulnerabilityHostCounts(ctx, 5))

		assertOrder(t, fleet.VulnListOptions{
			IsEE:        true,
			ListOptions: fleet.ListOptions{OrderDirection: fleet.OrderAscending},
		}, []string{crossTable, mixedNull, "CVE-2020-0000", swOnly, osOnly, newest})
	})
}

func testListVulnerabilitiesCursorPagination(t *testing.T, ds *Datastore) {
	seedVulnerabilities(t, ds)

	// Test cursor pagination with order keys that previously caused SQL errors
	// due to ambiguous or unresolvable column names in the WHERE clause.
	// See https://github.com/fleetdm/fleet/issues/45843
	cursorTests := []struct {
		name     string
		orderKey string
		after    string
	}{
		{"cve", "cve", "CVE-2020-1236"},
		{"hosts_count", "hosts_count", "70"},
		{"cve_published", "cve_published", "2020-01-01"},
		{"created_at", "created_at", "2020-01-01"},
	}

	for _, tc := range cursorTests {
		t.Run(tc.name, func(t *testing.T) {
			opts := fleet.VulnListOptions{
				IsEE: true,
				ListOptions: fleet.ListOptions{
					PerPage:        3,
					OrderKey:       tc.orderKey,
					OrderDirection: fleet.OrderAscending,
					After:          tc.after,
				},
			}
			list, _, err := ds.ListVulnerabilities(context.Background(), opts)
			require.NoError(t, err)
			require.NotEmpty(t, list)
		})
	}
}

func testVulnerabilitiesFilters(t *testing.T, ds *Datastore) {
	seedVulnerabilities(t, ds)

	// Test KnownExploit filter
	opts := fleet.VulnListOptions{
		IsEE:         true,
		KnownExploit: true,
	}
	list, _, err := ds.ListVulnerabilities(context.Background(), opts)
	require.NoError(t, err)

	require.Len(t, list, 3)
	expected := []string{"CVE-2020-1234", "CVE-2020-1236", "CVE-2020-1238"}
	for _, vuln := range list {
		require.Contains(t, expected, vuln.CVE.CVE)
	}

	// Test CVE LIKE filter
	opts = fleet.VulnListOptions{
		ListOptions: fleet.ListOptions{
			MatchQuery: "2020-1234",
		},
	}
	list, _, err = ds.ListVulnerabilities(context.Background(), opts)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "CVE-2020-1234", list[0].CVE.CVE)
}

func testCountVulnerabilities(t *testing.T, ds *Datastore) {
	seedVulnerabilities(t, ds)

	// global count
	count, err := ds.CountVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	require.Equal(t, uint(7), count)

	// global count with exploit filter
	count, err = ds.CountVulnerabilities(context.Background(), fleet.VulnListOptions{KnownExploit: true})
	require.NoError(t, err)
	require.Equal(t, uint(3), count)

	// global count with match query
	count, err = ds.CountVulnerabilities(context.Background(), fleet.VulnListOptions{ListOptions: fleet.ListOptions{MatchQuery: "2020-1234"}})
	require.NoError(t, err)
	require.Equal(t, uint(1), count)

	// team count
	count, err = ds.CountVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(1)})
	require.NoError(t, err)
	require.Equal(t, uint(6), count)

	// team count with exploit filter
	count, err = ds.CountVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(1), KnownExploit: true})
	require.NoError(t, err)
	require.Equal(t, uint(3), count)

	// team count with match query
	count, err = ds.CountVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(1), ListOptions: fleet.ListOptions{MatchQuery: "2020-1234"}})
	require.NoError(t, err)
	require.Equal(t, uint(1), count)

	// team count with exploit filter and match query
	count, err = ds.CountVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(1), KnownExploit: true, ListOptions: fleet.ListOptions{MatchQuery: "2020-1234"}})
	require.NoError(t, err)
	require.Equal(t, uint(1), count)
}

func testInsertVulnerabilityCounts(t *testing.T, ds *Datastore) {
	windowsOS := fleet.OperatingSystem{
		Name:     "Windows 11 Pro",
		Version:  "10.0.22000.3007",
		Arch:     "x86_64",
		Platform: "windows",
	}

	macOS := fleet.OperatingSystem{
		Name:     "macOS",
		Version:  "14.1.2",
		Arch:     "arm64",
		Platform: "darwin",
	}

	// create Windows host1
	host1 := test.NewHost(t, ds, "host1", "192.168.0.1", "1111", "1111", time.Now())

	err := ds.UpdateHostOperatingSystem(context.Background(), host1.ID, windowsOS)
	require.NoError(t, err)

	// assert no vulns
	list, _, err := ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	require.Empty(t, list)

	// insert Windows OS vulnerability
	_, err = ds.InsertOSVulnerability(context.Background(), fleet.OSVulnerability{
		OSID: 1,
		CVE:  "CVE-2020-1234",
	}, fleet.MSRCSource)
	require.NoError(t, err)

	err = ds.UpdateVulnerabilityHostCounts(context.Background(), 5)
	require.NoError(t, err)

	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	globalExpected := []hostCount{
		{CVE: "CVE-2020-1234", HostCount: 1},
	}
	assertHostCounts(t, globalExpected, list)

	// add host 2 with same OS
	host2 := test.NewHost(t, ds, "host2", "192.168.0.2", "2222", "2222", time.Now())
	err = ds.UpdateHostOperatingSystem(context.Background(), host2.ID, windowsOS)
	require.NoError(t, err)

	err = ds.UpdateVulnerabilityHostCounts(context.Background(), 5)
	require.NoError(t, err)

	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	globalExpected = []hostCount{
		{CVE: "CVE-2020-1234", HostCount: 2},
	}
	assertHostCounts(t, globalExpected, list)

	// add 1 macOS host
	host3 := test.NewHost(t, ds, "host3", "192.168.0.3", "3333", "3333", time.Now())
	err = ds.UpdateHostOperatingSystem(context.Background(), host3.ID, macOS)
	require.NoError(t, err)

	err = ds.UpdateVulnerabilityHostCounts(context.Background(), 5)
	require.NoError(t, err)

	// assert no new vulns
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	assertHostCounts(t, globalExpected, list)

	// add macos vulnerability
	_, err = ds.InsertOSVulnerability(context.Background(), fleet.OSVulnerability{
		OSID: 2,
		CVE:  "CVE-2020-1235",
	}, fleet.NVDSource)
	require.NoError(t, err)

	err = ds.UpdateVulnerabilityHostCounts(context.Background(), 5)
	require.NoError(t, err)

	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	globalExpected = []hostCount{
		{CVE: "CVE-2020-1234", HostCount: 2}, // windows vuln
		{CVE: "CVE-2020-1235", HostCount: 1}, // macos vuln
	}
	assertHostCounts(t, globalExpected, list)

	// add software vuln to host 1
	_, err = ds.UpdateHostSoftware(context.Background(), host1.ID, []fleet.Software{
		{
			Name:    "Chrome",
			Version: "1.0.0",
		},
	})
	require.NoError(t, err)
	_, err = ds.InsertSoftwareVulnerability(context.Background(), fleet.SoftwareVulnerability{
		SoftwareID: 1,
		CVE:        "CVE-2020-1236",
	}, fleet.NVDSource)
	require.NoError(t, err)

	err = ds.UpdateVulnerabilityHostCounts(context.Background(), 5)
	require.NoError(t, err)

	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	globalExpected = []hostCount{
		{CVE: "CVE-2020-1234", HostCount: 2}, // windows vuln
		{CVE: "CVE-2020-1235", HostCount: 1}, // macos vuln
		{CVE: "CVE-2020-1236", HostCount: 1}, // software vuln
	}
	assertHostCounts(t, globalExpected, list)

	// move host 1 to team 1
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	err = ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host1.ID}))
	require.NoError(t, err)

	err = ds.UpdateVulnerabilityHostCounts(context.Background(), 5)
	require.NoError(t, err)

	// global counts should not change
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	assertHostCounts(t, globalExpected, list)

	// assert team 1 counts
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(team1.ID)})
	require.NoError(t, err)
	team1expected := []hostCount{
		{CVE: "CVE-2020-1234", HostCount: 1}, // windows vuln
		{CVE: "CVE-2020-1236", HostCount: 1}, // software vuln
	}
	assertHostCounts(t, team1expected, list)

	// assert no team (team 0) counts
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(0)})
	require.NoError(t, err)
	team0expected := []hostCount{
		{CVE: "CVE-2020-1234", HostCount: 1}, // windows vuln
		{CVE: "CVE-2020-1235", HostCount: 1}, // macos vuln
	}
	assertHostCounts(t, team0expected, list)

	// add 5 macos hosts (4-9) to team2
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	for i := 4; i < 9; i++ {
		host := test.NewHost(t, ds, fmt.Sprintf("host%d", i+4), fmt.Sprintf("192.168.0.%d", i+4), fmt.Sprintf("%d", i+4444), fmt.Sprintf("%d", i+4444), time.Now())
		err = ds.UpdateHostOperatingSystem(context.Background(), host.ID, macOS)
		require.NoError(t, err)
		err = ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team2.ID, []uint{host.ID}))
		require.NoError(t, err)
	}

	err = ds.UpdateVulnerabilityHostCounts(context.Background(), 5)
	require.NoError(t, err)

	// global counts should not change
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	globalExpected = []hostCount{
		{CVE: "CVE-2020-1234", HostCount: 2},
		{CVE: "CVE-2020-1235", HostCount: 6}, // + 5 macos hosts
		{CVE: "CVE-2020-1236", HostCount: 1},
	}
	assertHostCounts(t, globalExpected, list)

	// team1 counts should not change
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(team1.ID)})
	require.NoError(t, err)
	assertHostCounts(t, team1expected, list)

	// team0 counts should not change
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(0)})
	require.NoError(t, err)
	assertHostCounts(t, team0expected, list)

	// team2 counts
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(team2.ID)})
	require.NoError(t, err)
	team2expected := []hostCount{
		{CVE: "CVE-2020-1235", HostCount: 5}, // macos vuln
	}
	assertHostCounts(t, team2expected, list)

	// patch team2 hosts
	macOSPatched := fleet.OperatingSystem{
		Name:     "macOS",
		Version:  "14.2",
		Arch:     "arm64",
		Platform: "darwin",
	}
	for i := 4; i < 9; i++ {
		err = ds.UpdateHostOperatingSystem(context.Background(), uint(i), macOSPatched) //nolint:gosec // dismiss G115
		require.NoError(t, err)
	}

	err = ds.UpdateVulnerabilityHostCounts(context.Background(), 5)
	require.NoError(t, err)

	// no change to team1 counts
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(team1.ID)})
	require.NoError(t, err)
	assertHostCounts(t, team1expected, list)

	// no change to team0 counts
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(0)})
	require.NoError(t, err)
	assertHostCounts(t, team0expected, list)

	// no vulns in team2
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(team2.ID)})
	require.NoError(t, err)
	require.Len(t, list, 0)

	// global counts reduced
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	globalExpected = []hostCount{
		{CVE: "CVE-2020-1234", HostCount: 2},
		{CVE: "CVE-2020-1235", HostCount: 1}, // -5 macos hosts
		{CVE: "CVE-2020-1236", HostCount: 1},
	}
	assertHostCounts(t, globalExpected, list)

	// patch software vuln
	_, err = ds.UpdateHostSoftware(context.Background(), host1.ID, []fleet.Software{})
	require.NoError(t, err)

	err = ds.UpdateVulnerabilityHostCounts(context.Background(), 5)
	require.NoError(t, err)

	// global counts reduced
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	globalExpected = []hostCount{
		{CVE: "CVE-2020-1234", HostCount: 2},
		{CVE: "CVE-2020-1235", HostCount: 1},
		// CVE-2020-1236 removed
	}
	assertHostCounts(t, globalExpected, list)
}

// testVulnerabilityHostCountBatchInserts tests the ability to insert a large
// number of vulnerabilities in a single batch insert
// to keep this test fast, we only insert 5 hosts
func testVulnerabilityHostCountBatchInserts(t *testing.T, ds *Datastore) {
	// create 5 hosts
	hosts := make([]*fleet.Host, 5)
	for i := 0; i < 5; i++ {
		hosts[i] = test.NewHost(t, ds, fmt.Sprintf("host%d", i), fmt.Sprintf("192.168.0.%d", i), fmt.Sprintf("%d", i+1000), fmt.Sprintf("%d", i+1000), time.Now())
	}

	// add 2 hosts to team 1
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	for i := 0; i < 2; i++ {
		err = ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{hosts[i].ID}))
		require.NoError(t, err)
	}

	// create 200 OS vulns
	osVulns := make([]fleet.OSVulnerability, 200)
	for i := 0; i < 200; i++ {
		osVulns[i] = fleet.OSVulnerability{
			OSID: 1,
			CVE:  fmt.Sprintf("CVE-2020-%d", i),
		}
	}

	// create 200 software vulns
	softwareVulns := make([]fleet.SoftwareVulnerability, 200)
	for i := 0; i < 200; i++ {
		softwareVulns[i] = fleet.SoftwareVulnerability{
			SoftwareID: 1,
			CVE:        fmt.Sprintf("CVE-2021-%d", i),
		}
	}

	// insert OS vulns
	_, err = ds.InsertOSVulnerabilities(context.Background(), osVulns, fleet.NVDSource)
	require.NoError(t, err)

	// insert software vulns
	for _, vuln := range softwareVulns {
		_, err = ds.InsertSoftwareVulnerability(context.Background(), vuln, fleet.NVDSource)
		require.NoError(t, err)
	}

	// update host OS
	for i := 0; i < 5; i++ {
		err = ds.UpdateHostOperatingSystem(context.Background(), hosts[i].ID, fleet.OperatingSystem{
			Name:     "Windows 11 Pro",
			Version:  "10.0.22000.3007",
			Arch:     "x86_64",
			Platform: "windows",
		})
		require.NoError(t, err)
	}

	// update host software
	for i := 0; i < 5; i++ {
		_, err = ds.UpdateHostSoftware(context.Background(), hosts[i].ID, []fleet.Software{
			{
				Name:    "Chrome",
				Version: "1.0.0",
			},
		})
		require.NoError(t, err)
	}

	// update host counts
	err = ds.UpdateVulnerabilityHostCounts(context.Background(), 5)
	require.NoError(t, err)

	// assert host counts
	list, _, err := ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{})
	require.NoError(t, err)
	require.Len(t, list, 400)
	for _, vuln := range list {
		require.Equal(t, uint(5), vuln.HostsCount)
	}

	// assert team counts
	list, _, err = ds.ListVulnerabilities(context.Background(), fleet.VulnListOptions{TeamID: ptr.Uint(team1.ID)})
	require.NoError(t, err)
	require.Len(t, list, 400)
	for _, vuln := range list {
		require.Equal(t, uint(2), vuln.HostsCount)
	}
}

func testVulnerabilityHostCountSwapRecovery(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	writer := ds.writer(ctx)
	defer func() {
		_, err := writer.ExecContext(ctx, "DROP TABLE IF EXISTS vulnerability_host_counts_old")
		require.NoError(t, err)
	}()

	_, err := writer.ExecContext(ctx, "DROP TABLE IF EXISTS vulnerability_host_counts_old")
	require.NoError(t, err)
	_, err = writer.ExecContext(ctx, "CREATE TABLE vulnerability_host_counts_old LIKE vulnerability_host_counts")
	require.NoError(t, err)

	counts := vulnerabilityCounts{
		Global: []hostCount{{
			CVE:         "CVE-2026-45100",
			HostCount:   2,
			GlobalStats: true,
		}},
	}
	require.NoError(t, ds.atomicTableSwapVulnerabilityCounts(ctx, counts))

	var got []hostCount
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &got, `
		SELECT team_id, cve, host_count, global_stats
		FROM vulnerability_host_counts
	`)
	require.NoError(t, err)
	require.Equal(t, counts.Global, got)

	var oldTableCount int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &oldTableCount, `
		SELECT COUNT(*)
		FROM information_schema.tables
		WHERE table_schema = DATABASE() AND table_name = 'vulnerability_host_counts_old'
	`)
	require.NoError(t, err)
	require.Zero(t, oldTableCount)
}

func testOSVersionsByCVEFailsGracefullyWithNoOSVersionRows(t *testing.T, ds *Datastore) {
	osv, _, err := ds.OSVersionsByCVE(context.Background(), "CVE-2020-1238", nil)
	require.NoError(t, err)
	require.Nil(t, osv)
}

func testOSVersionsByCVE(t *testing.T, ds *Datastore) {
	seedVulnerabilities(t, ds)

	// global
	osv, _, err := ds.OSVersionsByCVE(context.Background(), "CVE-2020-1238", nil)
	require.NoError(t, err)

	expected := []fleet.VulnerableOS{
		{
			OSVersion: fleet.OSVersion{
				Name:        "Microsoft Windows 11 Enterprise 22H2 10.0.22621.2715",
				NameOnly:    "Microsoft Windows 11 Enterprise 22H2",
				OSVersionID: 1,
				Version:     "10.0.22621.2715",
				Platform:    "windows",
				HostsCount:  10,
			},
			ResolvedInVersion: ptr.String("1.0.0"),
		},
	}

	require.Len(t, osv, 1)
	require.Equal(t, osv[0].OSVersion, expected[0].OSVersion)

	// team 1
	expected[0].OSVersion.HostsCount = 4
	osv, _, err = ds.OSVersionsByCVE(context.Background(), "CVE-2020-1238", ptr.Uint(1))
	require.NoError(t, err)
	require.Len(t, osv, 1)
	require.Equal(t, osv[0].OSVersion, expected[0].OSVersion)

	// team 2
	expected[0].OSVersion.HostsCount = 3
	osv, _, err = ds.OSVersionsByCVE(context.Background(), "CVE-2020-1238", ptr.Uint(2))
	require.NoError(t, err)
	require.Len(t, osv, 1)
	require.Equal(t, osv[0].OSVersion, expected[0].OSVersion)
}

func testSoftwareByCVE(t *testing.T, ds *Datastore) {
	seedVulnerabilities(t, ds)

	// global
	software, _, err := ds.SoftwareByCVE(context.Background(), "CVE-2020-1234", nil)
	require.NoError(t, err)

	expected := &fleet.VulnerableSoftware{
		ID:                1,
		TitleID:           new(uint(1)),
		Name:              "Chrome",
		Version:           "1.0.0",
		Source:            "programs",
		HostsCount:        6,
		GenerateCPE:       "cpe:2.3:a:google:chrome:1.0.0:*:*:*:*:*:*:*:*",
		ResolvedInVersion: ptr.String("1.0.0"),
	}

	require.Len(t, software, 1)
	require.Equal(t, expected, software[0])

	// team 1
	expected.HostsCount = 4
	software, _, err = ds.SoftwareByCVE(context.Background(), "CVE-2020-1234", ptr.Uint(1))
	require.NoError(t, err)
	require.Len(t, software, 1)
	require.Equal(t, expected, software[0])

	// team 2
	expected.HostsCount = 1
	software, _, err = ds.SoftwareByCVE(context.Background(), "CVE-2020-1234", ptr.Uint(2))
	require.NoError(t, err)
	require.Len(t, software, 1)
	require.Equal(t, expected, software[0])

	// team 0
	expected.HostsCount = 1
	software, _, err = ds.SoftwareByCVE(context.Background(), "CVE-2020-1234", ptr.Uint(0))
	require.NoError(t, err)
	require.Len(t, software, 1)
	require.Equal(t, expected, software[0])

	// release carries the Go toolchain version for go_binaries and the OS release for an
	// RPM package.
	ctx := t.Context()
	goHost := test.NewHost(t, ds, "gohost", "192.168.1.1", "gohostkey", "gohostuuid", time.Now())
	_, err = ds.UpdateHostSoftware(ctx, goHost.ID, []fleet.Software{
		{Name: "air", Version: "v1.48.0", Source: "go_binaries", ExtensionID: "github.com/air-verse/air", Release: "go1.26.1"},
		{Name: "openssl", Version: "1.1.1k", Source: "rpm_packages", Release: "30.el7"},
	})
	require.NoError(t, err)
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))

	stored, err := ds.ListSoftwareByHostIDShort(ctx, goHost.ID)
	require.NoError(t, err)
	require.Len(t, stored, 2)

	var vulns []fleet.SoftwareVulnerability
	for _, sw := range stored {
		vulns = append(vulns, fleet.SoftwareVulnerability{SoftwareID: sw.ID, CVE: "CVE-2026-9999"})
	}
	_, err = ds.InsertSoftwareVulnerabilities(ctx, vulns, fleet.NVDSource)
	require.NoError(t, err)

	software, _, err = ds.SoftwareByCVE(ctx, "CVE-2026-9999", nil)
	require.NoError(t, err)
	require.Len(t, software, 2)
	releaseByName := map[string]string{}
	for _, sw := range software {
		require.NotNil(t, sw.TitleID)
		require.NotZero(t, *sw.TitleID)
		releaseByName[sw.Name] = sw.Release
	}
	require.Equal(t, "go1.26.1", releaseByName["air"])
	require.Equal(t, "30.el7", releaseByName["openssl"])
}

func assertHostCounts(t *testing.T, expected []hostCount, actual []fleet.VulnerabilityWithMetadata) {
	t.Helper()
	require.Len(t, actual, len(expected))
	for _, vuln := range actual {
		require.Contains(t, expected, hostCount{
			CVE:       vuln.CVE.CVE,
			HostCount: vuln.HostsCount,
		})
	}
}

func seedVulnerabilities(t *testing.T, ds *Datastore) {
	// insert 20 hosts
	var hostids []uint
	for i := 0; i < 20; i++ {
		host := test.NewHost(t, ds, fmt.Sprintf("host%d", i), fmt.Sprintf("192.168.0.%d", i), fmt.Sprintf("%d", i+1000), fmt.Sprintf("%d", i+1000), time.Now())
		hostids = append(hostids, host.ID)
	}

	// update 10 hosts to windows
	for i := 0; i < 10; i++ {
		arch := "arm64"
		if i%2 == 0 {
			arch = "x86_64"
		}
		err := ds.UpdateHostOperatingSystem(context.Background(), hostids[i], fleet.OperatingSystem{
			Name:     "Microsoft Windows 11 Enterprise 22H2",
			Version:  "10.0.22621.2715",
			Arch:     arch,
			Platform: "windows",
		})
		require.NoError(t, err)
	}

	// update 5 hosts to macOS
	for i := 10; i < 15; i++ {
		arch := "arm64"
		if i%2 == 0 {
			arch = "x86_64"
		}
		err := ds.UpdateHostOperatingSystem(context.Background(), hostids[i], fleet.OperatingSystem{
			Name:     "macOS",
			Version:  "14.1.2",
			Arch:     arch,
			Platform: "darwin",
		})
		require.NoError(t, err)
	}

	// move 4 windows hosts to team 1
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	err = ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, hostids[:4]))
	require.NoError(t, err)

	// move 3 windows hosts to team 2
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	err = ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team2.ID, hostids[4:7]))
	require.NoError(t, err)

	// move 1 macOS host to team 2
	err = ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team2.ID, []uint{hostids[10]}))
	require.NoError(t, err)

	err = ds.UpdateOSVersions(context.Background())
	require.NoError(t, err)

	// State:
	// 10 global windows hosts
	// 5 global macOS hosts
	// 3 windows hosts in no team
	// 4 windows hosts in team 1
	// 3 windows hosts in team 2
	// 4 macOS hosts in no team
	// 1 macOS host in team 2

	// add software to 6 windows hosts
	// affects:
	// 5 global windows hosts
	// 4 windows hosts in team 1
	// 1 windows host in team 2
	// 1 host in no team

	for i := 0; i < 5; i++ {
		_, err = ds.UpdateHostSoftware(context.Background(), hostids[i], []fleet.Software{
			{
				Name:    "Chrome",
				Version: "1.0.0",
				Source:  "programs",
			},
		})
		require.NoError(t, err)
	}

	// add software to 1 windows host in no team
	_, err = ds.UpdateHostSoftware(context.Background(), hostids[7], []fleet.Software{
		{
			Name:    "Chrome",
			Version: "1.0.0",
			Source:  "programs",
		},
	})
	require.NoError(t, err)

	_, err = ds.UpsertSoftwareCPEs(context.Background(), []fleet.SoftwareCPE{
		{
			SoftwareID: 1,
			CPE:        "cpe:2.3:a:google:chrome:1.0.0:*:*:*:*:*:*:*:*",
		},
	})
	require.NoError(t, err)

	err = ds.SyncHostsSoftware(context.Background(), time.Now())
	require.NoError(t, err)

	softwareVulns := []fleet.SoftwareVulnerability{
		{
			SoftwareID:        1,
			CVE:               "CVE-2020-1234",
			ResolvedInVersion: ptr.String("1.0.0"),
		},
		{
			SoftwareID:        1,
			CVE:               "CVE-2020-1235",
			ResolvedInVersion: ptr.String("1.0.1"),
		},
		{
			SoftwareID: 2,
			CVE:        "CVE-2020-1235", // overlaps software ID 1
		},
		{
			SoftwareID: 2,
			CVE:        "CVE-2020-1236",
		},
		{
			SoftwareID: 2,
			CVE:        "CVE-2020-1237",
		},
		{
			SoftwareID: 2,
			CVE:        "CVE-2020-1238", // overlaps between software and OS
		},
	}

	osVulns := []fleet.OSVulnerability{
		{
			OSID:              1, // windows x86_64
			CVE:               "CVE-2020-1238",
			ResolvedInVersion: ptr.String("1.0.0"),
		},
		{
			OSID:              1,
			CVE:               "CVE-2020-1239",
			ResolvedInVersion: ptr.String("1.0.1"),
		},
		{
			OSID:              2, // windows arm64
			CVE:               "CVE-2020-1238",
			ResolvedInVersion: ptr.String("1.0.0"),
		},
		{
			OSID:              2,
			CVE:               "CVE-2020-1239",
			ResolvedInVersion: ptr.String("1.0.1"),
		},
		{
			OSID: 2, // macos x86_64
			CVE:  "CVE-2020-1240",
		},
		{
			OSID: 2,
			CVE:  "CVE-2020-1241",
		},
		{
			OSID: 3, // macos arm64
			CVE:  "CVE-2020-1240",
		},
		{
			OSID: 3,
			CVE:  "CVE-2020-1241",
		},
	}

	mockTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	cveMeta := []fleet.CVEMeta{
		{
			CVE:              "CVE-2020-1234",
			CVSSScore:        ptr.Float64(7.5),
			EPSSProbability:  ptr.Float64(0.5),
			CISAKnownExploit: ptr.Bool(true),
			Published:        ptr.Time(mockTime),
			Description:      "Test CVE 2020-1234",
		},
		{
			CVE:              "CVE-2020-1235",
			CVSSScore:        ptr.Float64(7.6),
			EPSSProbability:  ptr.Float64(0.51),
			CISAKnownExploit: ptr.Bool(false),
			Published:        ptr.Time(mockTime.Add(time.Hour * 2)),
			Description:      "Test CVE 2020-1235",
		},
		{
			CVE:              "CVE-2020-1236",
			CVSSScore:        ptr.Float64(7.7),
			EPSSProbability:  ptr.Float64(0.52),
			CISAKnownExploit: ptr.Bool(true),
			Published:        ptr.Time(mockTime.Add(time.Hour * 1)),
			Description:      "Test CVE 2020-1236",
		},
		{
			CVE:              "CVE-2020-1237",
			CVSSScore:        ptr.Float64(7.8),
			EPSSProbability:  ptr.Float64(0.53),
			CISAKnownExploit: ptr.Bool(false),
			Published:        ptr.Time(mockTime.Add(time.Hour * 3)),
			Description:      "Test CVE 2020-1237",
		},
		{
			CVE:              "CVE-2020-1238",
			CVSSScore:        ptr.Float64(7.9),
			EPSSProbability:  ptr.Float64(0.54),
			CISAKnownExploit: ptr.Bool(true),
			Published:        ptr.Time(mockTime.Add(time.Hour * 4)),
			Description:      "Test CVE 2020-1238",
		},
		{
			CVE:              "CVE-2020-1239",
			CVSSScore:        ptr.Float64(8.0),
			EPSSProbability:  ptr.Float64(0.55),
			CISAKnownExploit: ptr.Bool(false),
			Published:        ptr.Time(mockTime.Add(time.Hour * 5)),
			Description:      "Test CVE 2020-1239",
		},
		{
			CVE:              "CVE-2020-1240",
			CVSSScore:        ptr.Float64(8.1),
			EPSSProbability:  ptr.Float64(0.56),
			CISAKnownExploit: ptr.Bool(true),
			Published:        ptr.Time(mockTime.Add(time.Hour * 6)),
			Description:      "Test CVE 2020-1240",
		},
		// CVE-2020-1241 ommited to test null values
	}

	vulnHostCount := []struct {
		cve         string
		teamID      uint
		globalstats bool
		hostCount   int
	}{
		{
			cve:         "CVE-2020-1234",
			teamID:      0,
			globalstats: true,
			hostCount:   100,
		},
		{
			cve:       "CVE-2020-1234",
			teamID:    1,
			hostCount: 20,
		},
		{
			// no team
			cve:       "CVE-2020-1234",
			teamID:    0,
			hostCount: 80,
		},
		{
			cve:         "CVE-2020-1235",
			teamID:      0,
			globalstats: true,
			hostCount:   90,
		},
		{
			cve:       "CVE-2020-1235",
			teamID:    1,
			hostCount: 19,
		},
		{
			// no team
			cve:       "CVE-2020-1235",
			teamID:    0,
			hostCount: 71,
		},
		{
			cve:         "CVE-2020-1236",
			teamID:      0,
			globalstats: true,
			hostCount:   80,
		},
		{
			cve:       "CVE-2020-1236",
			teamID:    1,
			hostCount: 18,
		},
		{
			// no team
			cve:       "CVE-2020-1236",
			teamID:    0,
			hostCount: 62,
		},
		{
			cve:         "CVE-2020-1237",
			teamID:      0,
			globalstats: true,
			hostCount:   70,
		},
		// no team 1 host count for CVE-2020-1237
		{
			cve:         "CVE-2020-1238",
			teamID:      0,
			globalstats: true,
			hostCount:   60,
		},
		{
			cve:       "CVE-2020-1238",
			teamID:    1,
			hostCount: 16,
		},
		{
			// no team
			cve:       "CVE-2020-1238",
			teamID:    0,
			hostCount: 44,
		},
		{
			cve:         "CVE-2020-1239",
			teamID:      0,
			globalstats: true,
			hostCount:   50,
		},
		{
			cve:       "CVE-2020-1239",
			teamID:    1,
			hostCount: 15,
		},
		{
			// no team
			cve:       "CVE-2020-1239",
			teamID:    0,
			hostCount: 35,
		},
		// no host counts for CVE-2020-1240
		{
			cve:         "CVE-2020-1241",
			teamID:      0,
			globalstats: true,
			hostCount:   40,
		},
		{
			cve:       "CVE-2020-1241",
			teamID:    1,
			hostCount: 14,
		},
		{
			// no team
			cve:       "CVE-2020-1241",
			teamID:    0,
			hostCount: 26,
		},
	}

	// Insert OS Vuln
	_, err = ds.InsertOSVulnerabilities(context.Background(), osVulns, fleet.NVDSource)
	require.NoError(t, err)

	// Insert Software Vuln
	for _, vuln := range softwareVulns {
		_, err = ds.InsertSoftwareVulnerability(context.Background(), vuln, fleet.CustomSource)
		require.NoError(t, err)
	}

	// Insert CVEMeta
	err = ds.InsertCVEMeta(context.Background(), cveMeta)
	require.NoError(t, err)

	// Insert Host Count
	insertStmt := `
		INSERT INTO vulnerability_host_counts (cve, team_id, host_count, global_stats)
		VALUES (?, ?, ?, ?)
	`
	for _, vuln := range vulnHostCount {
		_, err = ds.writer(context.Background()).Exec(insertStmt, vuln.cve, vuln.teamID, vuln.hostCount, vuln.globalstats)
		require.NoError(t, err)
	}
}

func testListCVEs(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	now := time.Now().UTC()
	threeDaysAgo := now.Add(-3 * 24 * time.Hour)
	twoWeeksAgo := now.Add(-14 * 24 * time.Hour)
	twoMonthsAgo := now.Add(-60 * 24 * time.Hour)

	testCases := []fleet.CVEMeta{
		{CVE: "cve-1", Published: &threeDaysAgo, Description: "cve-1 description"},
		{CVE: "cve-2", Published: &twoWeeksAgo, Description: "cve-2 description"},
		{CVE: "cve-3", Published: &twoMonthsAgo}, // past maxAge
		{CVE: "cve-4"},                           // no published date
	}

	err := ds.InsertCVEMeta(ctx, testCases)
	require.NoError(t, err)

	result, err := ds.ListCVEs(ctx, 30*24*time.Hour)
	require.NoError(t, err)

	expected := []string{"cve-1", "cve-1 description", "cve-2", "cve-2 description"}
	var actual []string
	for _, r := range result {
		actual = append(actual, r.CVE)
		actual = append(actual, r.Description)
	}
	require.ElementsMatch(t, expected, actual)
}

func testListPublishedCVEs(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	twoMonthsAgo := time.Now().UTC().Add(-60 * 24 * time.Hour).Truncate(time.Second)
	require.NoError(t, ds.InsertCVEMeta(ctx, []fleet.CVEMeta{
		{CVE: "cve-published", Published: &twoMonthsAgo, CVSSScore: new(7.5)},
		{CVE: "cve-unrequested", Published: &twoMonthsAgo},
		{CVE: "cve-no-date"},
	}))

	result, err := ds.ListPublishedCVEs(ctx, []string{"cve-published", "cve-no-date", "cve-no-meta"})
	require.NoError(t, err)
	require.Len(t, result, 1)
	require.Equal(t, "cve-published", result[0].CVE)
	require.NotNil(t, result[0].Published)
	require.True(t, twoMonthsAgo.Equal(*result[0].Published))
	require.Nil(t, result[0].CVSSScore)

	result, err = ds.ListPublishedCVEs(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, result)
}
