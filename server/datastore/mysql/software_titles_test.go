package mysql

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSoftwareTitles(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"SyncHostsSoftwareTitles", testSoftwareSyncHostsSoftwareTitles},
		{"OrderSoftwareTitles", testOrderSoftwareTitles},
		{"TeamFilterSoftwareTitles", testTeamFilterSoftwareTitles},
		{"ListSoftwareTitlesInstallersOnly", testListSoftwareTitlesInstallersOnly},
		{"ListSoftwareTitlesAvailableForInstallFilter", testListSoftwareTitlesAvailableForInstallFilter},
		{"ListSoftwareTitlesOverflow", testListSoftwareTitlesOverflow},
		{"ListSoftwareTitlesAllTeams", testListSoftwareTitlesAllTeams},
		{"ListSoftwareTitlesVulnerabilityFilters", testListSoftwareTitlesVulnerabilityFilters},
		{"ListSoftwareTitlesVulnerableFilterFleetScope", testListSoftwareTitlesVulnerableFilterFleetScope},
		{"ListSoftwareTitlesTypeFilter", testListSoftwareTitlesTypeFilter},
		{"ListSoftwareTitlesAIToolFilter", testListSoftwareTitlesAIToolFilter},
		{"UpdateSoftwareTitleName", testUpdateSoftwareTitleName},
		{"ListSoftwareTitlesAllTeamsWithAutomaticInstallersInNoTeam", testListSoftwareTitlesAllTeamsWithAutomaticInstallersInNoTeam},
		{"ListSoftwareTitlesPackagesOnly", testSoftwareTitlesPackagesOnly},
		{"SoftwareTitleByIDHostCount", testSoftwareTitleHostCount},
		{"ListSoftwareTitlesInHouseApps", testListSoftwareTitlesInHouseApps},
		{"ListSoftwareTitlesByPlatform", testListSoftwareTitlesByPlatform},
		{"UpdateAutoUpdateConfig", testUpdateAutoUpdateConfig},
		{"ListSoftwareTitlesSortByDisplayName", testListSoftwareTitlesSortByDisplayName},
		{"ListSoftwareTitlesSearchByBundleAndDisplayName", testListSoftwareTitlesSearchByBundleAndDisplayName},
		{"ListSoftwareTitlesMultiplePackages", testListSoftwareTitlesMultiplePackages},
		{"ListSoftwareTitlesPolicyDispatchPerInstaller", testListSoftwareTitlesPolicyDispatchPerInstaller},
		{"ListSoftwareTitlesAppStoreApps", testListSoftwareTitlesAppStoreApps},
		{"ListSoftwareTitlesPackages", testListSoftwareTitlesPackages},
		{"SoftwareTitleNameForHostFilter", testSoftwareTitleNameForHostFilter},
		{"SoftwareTitleByIDNoFleetScopedToVisibleFleets", testSoftwareTitleByIDNoFleetScopedToVisibleFleets},
		{"GetFleetMaintainedVersionsOrder", testGetFleetMaintainedVersionsOrder},
		{"MarkFleetMaintainedAppVersionCurrent", testMarkFleetMaintainedAppVersionCurrent},
		{"SoftwareTitleVendor", testSoftwareTitleVendor},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func testSoftwareSyncHostsSoftwareTitles(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	cmpNameVersionCount := func(want, got []fleet.SoftwareTitleListResult) {
		cmp := make([]fleet.SoftwareTitleListResult, len(got))
		for i, sw := range got {
			cmp[i] = fleet.SoftwareTitleListResult{Name: sw.Name, HostsCount: sw.HostsCount}
		}
		require.ElementsMatch(t, want, cmp)
	}

	// this check ensures that the total number of rows in
	// software_title_host_counts matches the expected value.
	checkTableTotalCount := func(want int) {
		t.Helper()
		var tableCount int
		err := ds.writer(context.Background()).Get(&tableCount, "SELECT COUNT(*) FROM software_titles_host_counts")
		require.NoError(t, err)
		require.Equal(t, want, tableCount)
	}

	host1 := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now())
	host2 := test.NewHost(t, ds, "host2", "", "host2key", "host2uuid", time.Now())

	software1 := []fleet.Software{
		{Name: "foo", Version: "0.0.1", Source: "chrome_extensions"},
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
	}
	software2 := []fleet.Software{
		{Name: "foo", Version: "v0.0.2", Source: "chrome_extensions"},
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
		{Name: "bar", Version: "0.0.3", Source: "deb_packages"},
	}

	_, err := ds.UpdateHostSoftware(ctx, host1.ID, software1)
	require.NoError(t, err)
	_, err = ds.UpdateHostSoftware(ctx, host2.ID, software2)
	require.NoError(t, err)
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	globalOpts := fleet.SoftwareTitleListOptions{ListOptions: fleet.ListOptions{OrderKey: "hosts_count", OrderDirection: fleet.OrderDescending}}
	globalCounts := listSoftwareTitlesCheckCount(t, ds, 2, 2, globalOpts)

	want := []fleet.SoftwareTitleListResult{
		{Name: "foo", HostsCount: 2},
		{Name: "bar", HostsCount: 1},
	}
	cmpNameVersionCount(want, globalCounts)
	checkTableTotalCount(4)

	// update host2, remove "bar" software
	software2 = []fleet.Software{
		{Name: "foo", Version: "v0.0.2", Source: "chrome_extensions"},
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
	}
	_, err = ds.UpdateHostSoftware(ctx, host2.ID, software2)
	require.NoError(t, err)
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	globalCounts = listSoftwareTitlesCheckCount(t, ds, 1, 1, globalOpts)
	want = []fleet.SoftwareTitleListResult{
		{Name: "foo", HostsCount: 2},
	}
	cmpNameVersionCount(want, globalCounts)
	checkTableTotalCount(2)

	// create a software title entry without any host and any counts
	_, err = ds.writer(ctx).ExecContext(ctx, `INSERT INTO software_titles (name, source) VALUES ('baz', 'testing')`)
	require.NoError(t, err)

	// listing does not return the new software title entry
	allSw := listSoftwareTitlesCheckCount(t, ds, 1, 1, fleet.SoftwareTitleListOptions{})
	want = []fleet.SoftwareTitleListResult{
		{Name: "foo", HostsCount: 2},
	}
	cmpNameVersionCount(want, allSw)

	// create 2 teams and assign a new host to each
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	host3 := test.NewHost(t, ds, "host3", "", "host3key", "host3uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host3.ID})))
	host4 := test.NewHost(t, ds, "host4", "", "host4key", "host4uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team2.ID, []uint{host4.ID})))

	// assign existing host1 to team1 too, so we have a team with multiple hosts
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host1.ID})))
	// use some software for host3 and host4
	software3 := []fleet.Software{
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
	}
	software4 := []fleet.Software{
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
		{Name: "bar", Version: "0.0.3", Source: "deb_packages"},
	}

	_, err = ds.UpdateHostSoftware(ctx, host3.ID, software3)
	require.NoError(t, err)
	_, err = ds.UpdateHostSoftware(ctx, host4.ID, software4)
	require.NoError(t, err)

	// at this point, there's no counts per team, only global counts
	globalCounts = listSoftwareTitlesCheckCount(t, ds, 1, 1, globalOpts)
	want = []fleet.SoftwareTitleListResult{
		{Name: "foo", HostsCount: 2},
	}
	cmpNameVersionCount(want, globalCounts)
	checkTableTotalCount(2)

	team1Opts := fleet.SoftwareTitleListOptions{
		TeamID:      ptr.Uint(team1.ID),
		ListOptions: fleet.ListOptions{OrderKey: "hosts_count", OrderDirection: fleet.OrderDescending},
	}
	team1Counts := listSoftwareTitlesCheckCount(t, ds, 0, 0, team1Opts)
	want = []fleet.SoftwareTitleListResult{}
	cmpNameVersionCount(want, team1Counts)
	checkTableTotalCount(2)

	// after a call to Calculate, the global counts are updated and the team counts appear
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	globalCounts = listSoftwareTitlesCheckCount(t, ds, 2, 2, globalOpts)
	want = []fleet.SoftwareTitleListResult{
		{Name: "foo", HostsCount: 4},
		{Name: "bar", HostsCount: 1},
	}
	cmpNameVersionCount(want, globalCounts)

	team1Counts = listSoftwareTitlesCheckCount(t, ds, 1, 1, team1Opts)
	want = []fleet.SoftwareTitleListResult{
		{Name: "foo", HostsCount: 2},
	}
	cmpNameVersionCount(want, team1Counts)

	// composite pk (software_title_id, team_id), so we expect more rows
	checkTableTotalCount(6)

	team2Opts := fleet.SoftwareTitleListOptions{
		TeamID:      ptr.Uint(team2.ID),
		ListOptions: fleet.ListOptions{OrderKey: "hosts_count", OrderDirection: fleet.OrderDescending},
	}
	team2Counts := listSoftwareTitlesCheckCount(t, ds, 2, 2, team2Opts)
	want = []fleet.SoftwareTitleListResult{
		{Name: "foo", HostsCount: 1},
		{Name: "bar", HostsCount: 1},
	}
	cmpNameVersionCount(want, team2Counts)

	// update host4 (team2), remove "bar" software
	software4 = []fleet.Software{
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
	}

	_, err = ds.UpdateHostSoftware(ctx, host4.ID, software4)
	require.NoError(t, err)
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	globalCounts = listSoftwareTitlesCheckCount(t, ds, 1, 1, globalOpts)
	want = []fleet.SoftwareTitleListResult{
		{Name: "foo", HostsCount: 4},
	}
	cmpNameVersionCount(want, globalCounts)

	team1Counts = listSoftwareTitlesCheckCount(t, ds, 1, 1, team1Opts)
	want = []fleet.SoftwareTitleListResult{
		{Name: "foo", HostsCount: 2},
	}
	cmpNameVersionCount(want, team1Counts)

	team2Counts = listSoftwareTitlesCheckCount(t, ds, 1, 1, team2Opts)
	want = []fleet.SoftwareTitleListResult{
		{Name: "foo", HostsCount: 1},
	}
	cmpNameVersionCount(want, team2Counts)

	checkTableTotalCount(4)

	// update host4 (team2), remove all software
	software4 = []fleet.Software{}
	_, err = ds.UpdateHostSoftware(ctx, host4.ID, software4)
	require.NoError(t, err)
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))
	listSoftwareTitlesCheckCount(t, ds, 0, 0, team2Opts)

	// delete team
	require.NoError(t, ds.DeleteTeam(ctx, team2.ID))

	// this call will remove team2 from the software host counts table
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	globalCounts = listSoftwareTitlesCheckCount(t, ds, 1, 1, globalOpts)
	want = []fleet.SoftwareTitleListResult{
		{Name: "foo", HostsCount: 3},
	}
	cmpNameVersionCount(want, globalCounts)

	team1Counts = listSoftwareTitlesCheckCount(t, ds, 1, 1, team1Opts)
	want = []fleet.SoftwareTitleListResult{
		{Name: "foo", HostsCount: 2},
	}
	cmpNameVersionCount(want, team1Counts)

	listSoftwareTitlesCheckCount(t, ds, 0, 0, team2Opts)
	checkTableTotalCount(3)
}

func testOrderSoftwareTitles(t *testing.T, ds *Datastore) {
	//
	// All tests below are in hosts in "No team".
	//

	ctx := context.Background()

	host1 := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now())
	host2 := test.NewHost(t, ds, "host2", "", "host2key", "host2uuid", time.Now())
	host3 := test.NewHost(t, ds, "host3", "", "host3key", "host3uuid", time.Now())

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	software1 := []fleet.Software{
		{Name: "foo", Version: "0.0.1", Source: "chrome_extensions", ExtensionFor: "chrome"},
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions", ExtensionFor: "chrome"},
		{Name: "foo", Version: "0.0.3", Source: "deb_packages"},
		{Name: "bar", Version: "0.0.3", Source: "deb_packages"},
	}
	software2 := []fleet.Software{
		{Name: "foo", Version: "v0.0.2", Source: "chrome_extensions", ExtensionFor: "chrome"},
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions", ExtensionFor: "chrome"},
		{Name: "foo", Version: "0.0.3", Source: "deb_packages"},
		{Name: "bar", Version: "0.0.3", Source: "deb_packages"},
	}
	software3 := []fleet.Software{
		{Name: "foo", Version: "v0.0.2", Source: "rpm_packages"},
		{Name: "bar", Version: "0.0.3", Source: "apps"},
		{Name: "baz", Version: "0.0.3", Source: "chrome_extensions", ExtensionFor: "edge"},
		{Name: "baz", Version: "0.0.3", Source: "chrome_extensions", ExtensionFor: "chrome"},
	}

	_, err := ds.UpdateHostSoftware(ctx, host1.ID, software1)
	require.NoError(t, err)
	_, err = ds.UpdateHostSoftware(ctx, host2.ID, software2)
	require.NoError(t, err)
	_, err = ds.UpdateHostSoftware(ctx, host3.ID, software3)
	require.NoError(t, err)

	// create a software installer not installed on any host
	installer1, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "installer1",
		Source:          "apps",
		InstallScript:   "echo",
		Filename:        "installer1.pkg",
		UserID:          user1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	require.NotZero(t, installer1)
	// make installer1 "self-service" available
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE software_installers SET self_service = 1 WHERE id = ?`, installer1)
		return err
	})
	// create a software installer with an install request on host1
	installer2, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "installer2",
		Source:          "apps",
		InstallScript:   "echo",
		Filename:        "installer2.pkg",
		UserID:          user1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	_, err = ds.InsertSoftwareInstallRequest(ctx, host1.ID, installer2, fleet.HostSoftwareInstallOptions{})
	require.NoError(t, err)

	test.CreateInsertGlobalVPPToken(t, ds)

	// create a VPP app not installed anywhere
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.IPadOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)

	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	// The optimized path sorts by hosts_count DESC, software_title_id DESC.
	titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey:       "hosts_count",
			OrderDirection: fleet.OrderDescending,
		},
		TeamID: ptr.Uint(0),
	}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.Len(t, titles, 10)
	assertSortedByHostsCountThenID(t, titles, true)

	// Verify hosts_count group boundaries: 3 titles at count=2, 4 at count=1, 3 at count=0.
	for i := range 3 {
		assert.Equal(t, uint(2), titles[i].HostsCount, "titles[%d]", i)
		assert.Nil(t, titles[i].SoftwarePackage, "titles[%d]", i)
		assert.Nil(t, titles[i].AppStoreApps, "titles[%d]", i)
	}
	for j := range 4 {
		i := j + 3
		assert.Equal(t, uint(1), titles[i].HostsCount, "titles[%d]", i)
		assert.Nil(t, titles[i].SoftwarePackage, "titles[%d]", i)
		assert.Nil(t, titles[i].AppStoreApps, "titles[%d]", i)
	}
	for j := range 3 {
		i := j + 7
		assert.Equal(t, uint(0), titles[i].HostsCount, "titles[%d]", i)
	}

	// Verify installer/VPP attributes by name.
	inst1 := titleByName(titles, "installer1")
	require.NotNil(t, inst1.SoftwarePackage)
	require.Nil(t, inst1.AppStoreApps)
	inst2 := titleByName(titles, "installer2")
	require.NotNil(t, inst2.SoftwarePackage)
	require.Nil(t, inst2.AppStoreApps)
	vpp := titleByName(titles, "vpp1")
	require.Nil(t, vpp.SoftwarePackage)
	require.Len(t, vpp.AppStoreApps, 1)

	// The optimized path sorts by hosts_count ASC, software_title_id ASC.
	titles, _, _, err = ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey:       "hosts_count",
			OrderDirection: fleet.OrderAscending,
		},
		TeamID: ptr.Uint(0),
	}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.Len(t, titles, 10)
	assertSortedByHostsCountThenID(t, titles, false)

	// Verify hosts_count group boundaries: 3 at count=0, 4 at count=1, 3 at count=2.
	for i := range 3 {
		assert.Equal(t, uint(0), titles[i].HostsCount, "titles[%d]", i)
	}
	for j := range 4 {
		i := j + 3
		assert.Equal(t, uint(1), titles[i].HostsCount, "titles[%d]", i)
	}
	for j := range 3 {
		i := j + 7
		assert.Equal(t, uint(2), titles[i].HostsCount, "titles[%d]", i)
	}

	// primary sort is "name ASC", followed by "host_count DESC, source ASC, extension_for ASC"
	// This uses the fallback path (order_key=name), so secondary sort is still by name.
	titles, _, _, err = ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey:       "name",
			OrderDirection: fleet.OrderAscending,
		},
		TeamID: ptr.Uint(0),
	}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.Len(t, titles, 10)
	i := 0
	require.Equal(t, "bar", titles[i].Name)
	require.Equal(t, "deb_packages", titles[i].Source)
	i++
	require.Equal(t, "bar", titles[i].Name)
	require.Equal(t, "apps", titles[i].Source)
	i++
	require.Equal(t, "baz", titles[i].Name)
	require.Equal(t, "chrome_extensions", titles[i].Source)
	require.Equal(t, "chrome", titles[i].ExtensionFor)
	i++
	require.Equal(t, "baz", titles[i].Name)
	require.Equal(t, "chrome_extensions", titles[i].Source)
	require.Equal(t, "edge", titles[i].ExtensionFor)
	i++
	require.Equal(t, "foo", titles[i].Name)
	require.Equal(t, "chrome_extensions", titles[i].Source)
	i++
	require.Equal(t, "foo", titles[i].Name)
	require.Equal(t, "deb_packages", titles[i].Source)
	i++
	require.Equal(t, "foo", titles[i].Name)
	require.Equal(t, "rpm_packages", titles[i].Source)
	i++
	require.Equal(t, "installer1", titles[i].Name)
	require.Equal(t, "apps", titles[i].Source)
	i++
	require.Equal(t, "installer2", titles[i].Name)
	require.Equal(t, "apps", titles[i].Source)
	i++
	require.Equal(t, "vpp1", titles[i].Name)
	assert.Equal(t, "ipados_apps", titles[i].Source)

	// primary sort is "name DESC", followed by "host_count DESC, source ASC, extension_for ASC"
	titles, _, _, err = ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey:       "name",
			OrderDirection: fleet.OrderDescending,
		},
		TeamID: ptr.Uint(0),
	}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.Len(t, titles, 10)
	i = 0
	require.Equal(t, "vpp1", titles[i].Name)
	assert.Equal(t, "ipados_apps", titles[i].Source)
	i++
	require.Equal(t, "installer2", titles[i].Name)
	require.Equal(t, "apps", titles[i].Source)
	i++
	require.Equal(t, "installer1", titles[i].Name)
	require.Equal(t, "apps", titles[i].Source)
	i++
	require.Equal(t, "foo", titles[i].Name)
	require.Equal(t, "chrome_extensions", titles[i].Source)
	i++
	require.Equal(t, "foo", titles[i].Name)
	require.Equal(t, "deb_packages", titles[i].Source)
	i++
	require.Equal(t, "foo", titles[i].Name)
	require.Equal(t, "rpm_packages", titles[i].Source)
	i++
	require.Equal(t, "baz", titles[i].Name)
	require.Equal(t, "chrome_extensions", titles[i].Source)
	require.Equal(t, "chrome", titles[i].ExtensionFor)
	i++
	require.Equal(t, "baz", titles[i].Name)
	require.Equal(t, "chrome_extensions", titles[i].Source)
	require.Equal(t, "edge", titles[i].ExtensionFor)
	i++
	require.Equal(t, "bar", titles[i].Name)
	require.Equal(t, "deb_packages", titles[i].Source)
	i++
	require.Equal(t, "bar", titles[i].Name)
	require.Equal(t, "apps", titles[i].Source)

	// using a match query
	titles, _, _, err = ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey:       "name",
			OrderDirection: fleet.OrderDescending,
			MatchQuery:     "ba",
		},
		TeamID: ptr.Uint(0),
	}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.Len(t, titles, 4)
	require.Equal(t, "baz", titles[0].Name)
	require.Equal(t, "chrome_extensions", titles[0].Source)
	require.Equal(t, "chrome", titles[0].ExtensionFor)
	require.Equal(t, "baz", titles[1].Name)
	require.Equal(t, "chrome_extensions", titles[1].Source)
	require.Equal(t, "edge", titles[1].ExtensionFor)
	require.Equal(t, "bar", titles[2].Name)
	require.Equal(t, "deb_packages", titles[2].Source)
	require.Equal(t, "bar", titles[3].Name)
	require.Equal(t, "apps", titles[3].Source)

	// using another (installer-only) match query
	titles, _, _, err = ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey:       "name",
			OrderDirection: fleet.OrderDescending,
			MatchQuery:     "insta",
		},
		TeamID: ptr.Uint(0),
	}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.Len(t, titles, 2)
	require.Equal(t, "installer2", titles[0].Name)
	require.Equal(t, "apps", titles[0].Source)
	require.Equal(t, "installer1", titles[1].Name)
	require.Equal(t, "apps", titles[1].Source)

	// filter on self-service only
	titles, _, _, err = ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey:       "name",
			OrderDirection: fleet.OrderDescending,
		},
		TeamID:          ptr.Uint(0),
		SelfServiceOnly: true,
	}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Equal(t, "installer1", titles[0].Name)
	require.Equal(t, "apps", titles[0].Source)

	t.Run("rejects_unknown_order_key", func(t *testing.T) {
		_, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{OrderKey: "h.node_key"},
			TeamID:      ptr.Uint(0),
		}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
		require.Error(t, err)
	})
}

func listSoftwareTitlesCheckCount(t *testing.T, ds *Datastore, expectedListCount int, expectedFullCount int, opts fleet.SoftwareTitleListOptions) []fleet.SoftwareTitleListResult {
	titles, count, _, err := ds.ListSoftwareTitles(context.Background(), opts, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.Len(t, titles, expectedListCount)
	require.NoError(t, err)
	require.Equal(t, expectedFullCount, count)
	return titles
}

func testTeamFilterSoftwareTitles(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	test.CreateInsertGlobalVPPToken(t, ds)

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	host1 := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host1.ID})))
	host2 := test.NewHost(t, ds, "host2", "", "host2key", "host2uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team2.ID, []uint{host2.ID})))

	userGlobalAdmin, err := ds.NewUser(ctx, &fleet.User{Name: "user1", Password: []byte("test"), Email: "test1@email.com", GlobalRole: ptr.String(fleet.RoleAdmin)})
	require.NoError(t, err)
	userTeam1Admin, err := ds.NewUser(ctx, &fleet.User{Name: "user2", Password: []byte("test"), Email: "test2@email.com", Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleAdmin}}})
	require.NoError(t, err)
	userTeam2Admin, err := ds.NewUser(ctx, &fleet.User{Name: "user3", Password: []byte("test"), Email: "test3@email.com", Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team2.ID}, Role: fleet.RoleAdmin}}})
	require.NoError(t, err)

	software1 := []fleet.Software{
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
	}
	software2 := []fleet.Software{
		{Name: "foo", Version: "0.0.4", Source: "chrome_extensions"},
		{Name: "bar", Version: "0.0.3", Source: "deb_packages"},
	}

	_, err = ds.UpdateHostSoftware(ctx, host1.ID, software1)
	require.NoError(t, err)
	_, err = ds.UpdateHostSoftware(ctx, host2.ID, software2)
	require.NoError(t, err)

	// create a software installer for team1
	installer1, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:            "installer1",
		Source:           "apps",
		InstallScript:    "echo",
		Filename:         "installer1.pkg",
		BundleIdentifier: "foo.bar",
		TeamID:           &team1.ID,
		UserID:           user1.ID,
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	require.NotZero(t, installer1)
	// make installer1 "self-service" available
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE software_installers SET self_service = 1 WHERE id = ?`, installer1)
		return err
	})
	// create a software installer for team2
	installer2, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "installer2",
		Source:          "apps",
		InstallScript:   "echo",
		Filename:        "installer2.pkg",
		TeamID:          &team2.ID,
		UserID:          user1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	require.NotZero(t, installer2)

	// create a VPP app for team2
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.app.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_2", Platform: fleet.IOSPlatform}},
	}, &team2.ID, nil)
	require.NoError(t, err)

	// create a VPP app for "No team", allowing self-service
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp3", BundleIdentifier: "com.app.vpp3",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_3", Platform: fleet.MacOSPlatform}, SelfService: true},
	}, new(uint(0)), nil)
	require.NoError(t, err)

	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	// Testing the global user (for "All teams")
	// Should not return VPP apps or software installers (because they are not installed yet).
	globalTeamFilter := fleet.TeamFilter{User: userGlobalAdmin, IncludeObserver: true}
	titles, count, _, err := ds.ListSoftwareTitles(
		context.Background(), fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{},
			TeamID:      nil,
		}, globalTeamFilter,
	)
	sortTitlesByName(titles)
	require.NoError(t, err)
	require.Len(t, titles, 2)
	require.Equal(t, 2, count)

	require.Equal(t, "bar", titles[0].Name)
	require.Equal(t, "deb_packages", titles[0].Source)
	require.Equal(t, "foo", titles[1].Name)
	require.Equal(t, "chrome_extensions", titles[1].Source)
	require.Equal(t, uint(1), titles[0].VersionsCount)
	assert.Equal(t, uint(1), titles[0].HostsCount)
	require.Nil(t, titles[0].SoftwarePackage)
	require.Nil(t, titles[0].AppStoreApps)
	require.Equal(t, uint(2), titles[1].VersionsCount)
	assert.Equal(t, uint(2), titles[1].HostsCount)
	require.Nil(t, titles[1].SoftwarePackage)
	require.Nil(t, titles[1].AppStoreApps)
	barTitle := titles[0]
	fooTitle := titles[1]

	// Testing the global user (for "No team")
	// should only return vpp3 because it's the only app in the "No team".
	titles, count, _, err = ds.ListSoftwareTitles(
		context.Background(), fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{},
			TeamID:      ptr.Uint(0),
		}, globalTeamFilter,
	)
	sortTitlesByName(titles)
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Equal(t, 1, count)
	require.Equal(t, uint(0), titles[0].VersionsCount)
	require.Nil(t, titles[0].SoftwarePackage)
	require.Equal(t, "vpp3", titles[0].Name)
	require.Len(t, titles[0].AppStoreApps, 1)
	require.True(t, titles[0].AppStoreApps[0].SelfService)

	// Get title of bar software.
	title, err := ds.SoftwareTitleByID(context.Background(), barTitle.ID, nil, globalTeamFilter)
	require.NoError(t, err)
	require.Zero(t, title.SoftwareInstallersCount)
	require.Zero(t, title.VPPAppsCount)
	require.NotNil(t, title.CountsUpdatedAt)

	// ListSoftwareTitles does not populate version host counts, so we do that manually
	barTitle.Versions[0].HostsCount = ptr.Uint(1)
	assert.Equal(
		t,
		barTitle,
		fleet.SoftwareTitleListResult{
			ID:              title.ID,
			Name:            title.Name,
			Source:          title.Source,
			ExtensionFor:    title.ExtensionFor,
			HostsCount:      title.HostsCount,
			VersionsCount:   title.VersionsCount,
			Versions:        title.Versions,
			CountsUpdatedAt: title.CountsUpdatedAt,
			AITool:          title.AITool,
		},
	)

	// Testing with team filter -- this team does not contain this software title
	_, err = ds.SoftwareTitleByID(context.Background(), barTitle.ID, &team1.ID, globalTeamFilter)
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// Testing with team filter -- this team does contain this software title
	title, err = ds.SoftwareTitleByID(context.Background(), fooTitle.ID, &team1.ID, globalTeamFilter)
	require.NoError(t, err)
	require.Zero(t, title.SoftwareInstallersCount)
	require.Zero(t, title.VPPAppsCount)
	assert.Equal(t, uint(1), title.HostsCount)
	assert.Equal(t, uint(1), title.VersionsCount)
	require.Len(t, title.Versions, 1)
	assert.Equal(t, ptr.Uint(1), title.Versions[0].HostsCount)
	assert.Equal(t, "0.0.3", title.Versions[0].Version)

	// Testing the team 1 user
	team1TeamFilter := fleet.TeamFilter{User: userTeam1Admin, IncludeObserver: true}
	titles, count, _, err = ds.ListSoftwareTitles(
		context.Background(), fleet.SoftwareTitleListOptions{ListOptions: fleet.ListOptions{}, TeamID: &team1.ID}, team1TeamFilter,
	)
	// installer1 is associated with team 1
	require.NoError(t, err)
	require.Len(t, titles, 2)
	require.Equal(t, 2, count)
	require.Equal(t, "foo", titles[0].Name)
	require.Equal(t, "chrome_extensions", titles[0].Source)
	require.Equal(t, "installer1", titles[1].Name)
	require.Equal(t, "apps", titles[1].Source)
	require.NotNil(t, titles[1].BundleIdentifier)
	require.Equal(t, "foo.bar", *titles[1].BundleIdentifier)
	require.Equal(t, uint(1), titles[0].VersionsCount)
	require.Nil(t, titles[0].SoftwarePackage)
	require.Nil(t, titles[0].AppStoreApps)
	require.Equal(t, uint(0), titles[1].VersionsCount)
	require.NotNil(t, titles[1].SoftwarePackage)
	require.Nil(t, titles[1].AppStoreApps)

	title, err = ds.SoftwareTitleByID(context.Background(), titles[1].ID, &team1.ID, team1TeamFilter)
	require.NoError(t, err)
	require.Equal(t, "installer1", title.Name)
	require.Equal(t, "apps", title.Source)
	require.NotNil(t, title.BundleIdentifier)
	require.Equal(t, "foo.bar", *title.BundleIdentifier)

	// Testing with team filter -- this team does contain this software title
	title, err = ds.SoftwareTitleByID(context.Background(), titles[0].ID, &team1.ID, team1TeamFilter)
	require.NoError(t, err)
	// ListSoftwareTitles does not populate version host counts, so we do that manually
	titles[0].Versions[0].HostsCount = ptr.Uint(1)
	assert.Equal(t, fleet.SoftwareTitleListResult{ID: title.ID, Name: title.Name, Source: title.Source, ExtensionFor: title.ExtensionFor, HostsCount: title.HostsCount, VersionsCount: title.VersionsCount, Versions: title.Versions, CountsUpdatedAt: title.CountsUpdatedAt, AITool: title.AITool}, titles[0])

	// Testing the team 2 user
	titles, count, _, err = ds.ListSoftwareTitles(context.Background(), fleet.SoftwareTitleListOptions{ListOptions: fleet.ListOptions{}, TeamID: &team2.ID}, fleet.TeamFilter{
		User:            userTeam2Admin,
		IncludeObserver: true,
	})
	// installer2 and vpp2 is associated with team 2
	require.NoError(t, err)
	require.Len(t, titles, 4)
	require.Equal(t, 4, count)
	assertSortedByHostsCountThenID(t, titles, true)

	// count=1 group (bar, foo) then count=0 group (installer2, vpp2)
	for i := range 2 {
		assert.Equal(t, uint(1), titles[i].HostsCount, "titles[%d]", i)
		assert.Equal(t, uint(1), titles[i].VersionsCount, "titles[%d]", i)
		assert.Nil(t, titles[i].SoftwarePackage, "titles[%d]", i)
		assert.Nil(t, titles[i].AppStoreApps, "titles[%d]", i)
	}
	for j := range 2 {
		i := j + 2
		assert.Equal(t, uint(0), titles[i].HostsCount, "titles[%d]", i)
		assert.Equal(t, uint(0), titles[i].VersionsCount, "titles[%d]", i)
	}
	inst2 := titleByName(titles, "installer2")
	require.NotNil(t, inst2.SoftwarePackage)
	require.Nil(t, inst2.AppStoreApps)
	vpp2Title := titleByName(titles, "vpp2")
	require.Nil(t, vpp2Title.SoftwarePackage)
	require.Len(t, vpp2Title.AppStoreApps, 1)

	// Testing the team 1 user with self-service only
	titles, _, _, err = ds.ListSoftwareTitles(
		context.Background(), fleet.SoftwareTitleListOptions{ListOptions: fleet.ListOptions{}, SelfServiceOnly: true, TeamID: &team1.ID}, team1TeamFilter,
	)
	// installer1 is associated with team 1
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Equal(t, "installer1", titles[0].Name)
	require.Equal(t, "apps", titles[0].Source)

	title, err = ds.SoftwareTitleByID(context.Background(), titles[0].ID, &team1.ID, team1TeamFilter)
	require.NoError(t, err)
	require.Equal(t, 1, title.SoftwareInstallersCount)
	require.Zero(t, title.VPPAppsCount)

	// Testing the team 2 user with self-service only
	titles, _, _, err = ds.ListSoftwareTitles(context.Background(), fleet.SoftwareTitleListOptions{ListOptions: fleet.ListOptions{}, SelfServiceOnly: true, TeamID: &team2.ID}, fleet.TeamFilter{
		User:            userTeam2Admin,
		IncludeObserver: true,
	})
	require.NoError(t, err)
	require.Len(t, titles, 0)

	// Testing the no-team filter with self-service only
	titles, _, _, err = ds.ListSoftwareTitles(context.Background(), fleet.SoftwareTitleListOptions{ListOptions: fleet.ListOptions{}, SelfServiceOnly: true, TeamID: ptr.Uint(0)}, fleet.TeamFilter{
		User:            userGlobalAdmin,
		IncludeObserver: true,
	})
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Equal(t, "vpp3", titles[0].Name)
}

func sortTitlesByName(titles []fleet.SoftwareTitleListResult) {
	sort.Slice(titles, func(i, j int) bool { return titles[i].Name < titles[j].Name })
}

// assertSortedByHostsCountThenID verifies that titles are sorted by hosts_count with ties broken by
// software_title_id, both in the given direction. This matches the optimized query path's ORDER BY.
func assertSortedByHostsCountThenID(t *testing.T, titles []fleet.SoftwareTitleListResult, desc bool) {
	t.Helper()
	for i := range len(titles) - 1 {
		prev, cur := titles[i], titles[i+1]
		if desc {
			require.GreaterOrEqual(t, prev.HostsCount, cur.HostsCount,
				"hosts_count should be DESC at [%d]→[%d]: %s(%d) vs %s(%d)",
				i, i+1, prev.Name, prev.HostsCount, cur.Name, cur.HostsCount)
			if prev.HostsCount == cur.HostsCount {
				require.Greater(t, prev.ID, cur.ID,
					"within hosts_count=%d, ID should be DESC at [%d]→[%d]: %s(id=%d) vs %s(id=%d)",
					cur.HostsCount, i, i+1, prev.Name, prev.ID, cur.Name, cur.ID)
			}
		} else {
			require.LessOrEqual(t, prev.HostsCount, cur.HostsCount,
				"hosts_count should be ASC at [%d]→[%d]: %s(%d) vs %s(%d)",
				i, i+1, prev.Name, prev.HostsCount, cur.Name, cur.HostsCount)
			if prev.HostsCount == cur.HostsCount {
				require.Less(t, prev.ID, cur.ID,
					"within hosts_count=%d, ID should be ASC at [%d]→[%d]: %s(id=%d) vs %s(id=%d)",
					cur.HostsCount, i, i+1, prev.Name, prev.ID, cur.Name, cur.ID)
			}
		}
	}
}

// titleByName returns the first title with the given name from the list.
func titleByName(titles []fleet.SoftwareTitleListResult, name string) fleet.SoftwareTitleListResult {
	for _, t := range titles {
		if t.Name == name {
			return t
		}
	}
	return fleet.SoftwareTitleListResult{}
}

func testListSoftwareTitlesMultiplePackages(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user := test.NewUser(t, ds, "Multi", "multi@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "multi-pkg-team"})
	require.NoError(t, err)

	mk := func(storage string, filename string) *fleet.UploadSoftwareInstallerPayload {
		return &fleet.UploadSoftwareInstallerPayload{
			Title:            "Multi App",
			Source:           "apps",
			BundleIdentifier: "com.example.multi",
			Platform:         "darwin",
			Extension:        "pkg",
			Version:          "1.0",
			InstallScript:    "echo",
			Filename:         filename,
			StorageID:        storage,
			UserID:           user.ID,
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			TeamID:           &team.ID,
		}
	}

	// two active packages on one title (same version, different content)
	_, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, mk("multi-a", "a.pkg"))
	require.NoError(t, err)
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, mk("multi-b", "b.pkg"))
	require.NoError(t, err)

	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}

	// the team has only this title, so it must appear exactly once (not duplicated by the two
	// active packages) on both the optimized path (no filters) and the filtered path
	titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &team.ID}, adminFilter)
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Equal(t, "Multi App", titles[0].Name)

	titles, _, _, err = ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &team.ID, ListOptions: fleet.ListOptions{MatchQuery: "Multi App"}}, adminFilter)
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Equal(t, "Multi App", titles[0].Name)

	// the installer count reflects both packages
	title, err := ds.SoftwareTitleByID(ctx, titleID, &team.ID, adminFilter)
	require.NoError(t, err)
	require.Equal(t, 2, title.SoftwareInstallersCount)

	// list available for install, the title with two active packages should appear once
	titles, count, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &team.ID, AvailableForInstall: true}, adminFilter)
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Equal(t, 1, count)
	require.Equal(t, "Multi App", titles[0].Name)
	require.Len(t, titles[0].Packages, 2)

	// each package carries its own hash
	require.Equal(t, "multi-a", titles[0].Packages[0].HashSHA256)
	require.Equal(t, "multi-b", titles[0].Packages[1].HashSHA256)
}

// Regression guard for the per-installer policy dispatch loop in
// ListSoftwareTitles: a policy pinned to one specific package on a
// multi-package title must only surface on that package's
// AutomaticInstallPolicies, not on every package (title-level aggregate).
func testListSoftwareTitlesPolicyDispatchPerInstaller(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user := test.NewUser(t, ds, "Dispatch", "dispatch@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "policy-dispatch-team"})
	require.NoError(t, err)

	mk := func(storage, filename string) *fleet.UploadSoftwareInstallerPayload {
		return &fleet.UploadSoftwareInstallerPayload{
			Title:            "Dispatch App",
			Source:           "apps",
			BundleIdentifier: "com.example.dispatch",
			Platform:         "darwin",
			Extension:        "pkg",
			Version:          "1.0",
			InstallScript:    "echo",
			Filename:         filename,
			StorageID:        storage,
			UserID:           user.ID,
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			TeamID:           &team.ID,
		}
	}

	installer1ID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, mk("dispatch-a", "a.pkg"))
	require.NoError(t, err)
	installer2ID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, mk("dispatch-b", "b.pkg"))
	require.NoError(t, err)

	// Pin a policy to installer 1 only. Installer 2 must NOT see it.
	pol, err := ds.NewTeamPolicy(ctx, team.ID, &user.ID, fleet.PolicyPayload{
		Name:  "dispatch-policy",
		Query: "SELECT 1;",
	})
	require.NoError(t, err)
	pol.SoftwareInstallerID = new(installer1ID)
	require.NoError(t, ds.SavePolicy(ctx, pol, false, false))

	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}
	titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &team.ID}, adminFilter)
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Len(t, titles[0].Packages, 2)

	// packages[] is ordered by installer_id ASC — package[0] is installer 1
	// (pinned), package[1] is installer 2 (not pinned).
	require.Equal(t, installer1ID, titles[0].Packages[0].InstallerID)
	require.Len(t, titles[0].Packages[0].AutomaticInstallPolicies, 1, "installer 1 should carry the pinned policy")
	assert.Equal(t, pol.ID, titles[0].Packages[0].AutomaticInstallPolicies[0].ID)

	require.Equal(t, installer2ID, titles[0].Packages[1].InstallerID)
	assert.Empty(t, titles[0].Packages[1].AutomaticInstallPolicies, "installer 2 should NOT carry any policies (regression: aggregate title-level list)")
}

func testListSoftwareTitlesAppStoreApps(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "AppStoreApps", "app-store-apps@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "app-store-apps-team"})
	require.NoError(t, err)
	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}
	test.CreateInsertGlobalVPPToken(t, ds)

	const iosAdamID = "77770001"
	const macAdamID = "77770002"

	cases := []struct {
		name    string
		fleetID uint
	}{
		{name: "no team", fleetID: 0},
		{name: "team", fleetID: team.ID},
	}
	for _, c := range cases {
		t.Log(c.name)
		fleetID := c.fleetID

		// add an iOS app with a default version and a "Beta" version, and a macOS app with one version
		iosFirstVersion, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			AdamID:           iosAdamID,
			Platform:         fleet.IOSPlatform,
			SelfService:      true,
			Name:             "iOS Versions App",
			BundleIdentifier: "com.example." + iosAdamID,
			LatestVersion:    "2.6.0",
		}, &fleetID, nil)
		require.NoError(t, err)
		iosSecondVersion, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			AdamID:           iosAdamID,
			Platform:         fleet.IOSPlatform,
			VersionName:      "Beta",
			Name:             "iOS Versions App",
			BundleIdentifier: "com.example." + iosAdamID,
			LatestVersion:    "2.6.0",
		}, &fleetID, nil)
		require.NoError(t, err)
		macVersion, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			AdamID:           macAdamID,
			Platform:         fleet.MacOSPlatform,
			Name:             "macOS App",
			BundleIdentifier: "com.example." + macAdamID,
			LatestVersion:    "1.0",
		}, &fleetID, nil)
		require.NoError(t, err)

		// add an automatic install policy for the macOS app
		policy, err := ds.NewTeamPolicy(ctx, fleetID, &user.ID, fleet.PolicyPayload{Name: "app-store-apps-policy-" + c.name, Query: "SELECT 1;"})
		require.NoError(t, err)
		policy.VPPAppsTeamsID = new(macVersion.AppTeamID)
		err = ds.SavePolicy(ctx, policy, false, false)
		require.NoError(t, err)

		// list titles for the fleet, the iOS title should list both versions first-added first
		titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &fleetID}, adminFilter)
		require.NoError(t, err)
		require.Len(t, titles, 2)
		titlesByID := map[uint]fleet.SoftwareTitleListResult{titles[0].ID: titles[0], titles[1].ID: titles[1]}

		iosTitle := titlesByID[iosFirstVersion.TitleID]
		require.Equal(t, []fleet.AppStoreAppListItem{
			{ID: iosFirstVersion.AppTeamID, Name: fleet.DefaultAppStoreAppVersionName, AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, Version: "2.6.0", SelfService: true},
			{ID: iosSecondVersion.AppTeamID, Name: "Beta", AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, Version: "2.6.0"},
		}, iosTitle.AppStoreApps)
		// read app_store_app from the titles list, it should only be set for setup experience
		require.Nil(t, iosTitle.AppStoreApp)

		// read the macOS title, the policy should be on its only version
		macTitle := titlesByID[macVersion.TitleID]
		require.Len(t, macTitle.AppStoreApps, 1)
		require.Equal(t, macVersion.AppTeamID, macTitle.AppStoreApps[0].ID)
		require.Len(t, macTitle.AppStoreApps[0].AutomaticInstallPolicies, 1)
		require.Equal(t, policy.ID, macTitle.AppStoreApps[0].AutomaticInstallPolicies[0].ID)

		// add an automatic install policy for the iOS "Beta" version and list titles, only the "Beta" version should have it
		iosPolicy, err := ds.NewTeamPolicy(ctx, fleetID, &user.ID, fleet.PolicyPayload{Name: "app-store-apps-ios-policy-" + c.name, Query: "SELECT 1;"})
		require.NoError(t, err)
		iosPolicy.VPPAppsTeamsID = new(iosSecondVersion.AppTeamID)
		err = ds.SavePolicy(ctx, iosPolicy, false, false)
		require.NoError(t, err)
		titles, _, _, err = ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &fleetID}, adminFilter)
		require.NoError(t, err)
		require.Len(t, titles, 2)
		titlesByID = map[uint]fleet.SoftwareTitleListResult{titles[0].ID: titles[0], titles[1].ID: titles[1]}
		iosTitle = titlesByID[iosFirstVersion.TitleID]
		require.Empty(t, iosTitle.AppStoreApps[0].AutomaticInstallPolicies)
		require.Len(t, iosTitle.AppStoreApps[1].AutomaticInstallPolicies, 1)
		require.Equal(t, iosPolicy.ID, iosTitle.AppStoreApps[1].AutomaticInstallPolicies[0].ID)

		// read the iOS title's versions, only the "Beta" version should have the policy
		iosVersions, err := ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, iosFirstVersion.TitleID)
		require.NoError(t, err)
		require.Len(t, iosVersions, 2)
		require.Empty(t, iosVersions[0].AutomaticInstallPolicies)
		require.Len(t, iosVersions[1].AutomaticInstallPolicies, 1)
		require.Equal(t, iosPolicy.ID, iosVersions[1].AutomaticInstallPolicies[0].ID)

		// select the iOS title for setup experience and list setup experience software, every version should have install_during_setup
		err = ds.SetSetupExperienceSoftwareTitles(ctx, string(fleet.IOSPlatform), fleetID, []uint{iosFirstVersion.TitleID})
		require.NoError(t, err)
		setupTitles, _, _, err := ds.ListSetupExperienceSoftwareTitles(ctx, string(fleet.IOSPlatform), fleetID, fleet.ListOptions{})
		require.NoError(t, err)
		require.Len(t, setupTitles, 1)
		require.Len(t, setupTitles[0].AppStoreApps, 2)
		require.Equal(t, new(true), setupTitles[0].AppStoreApps[0].InstallDuringSetup)
		require.Equal(t, new(true), setupTitles[0].AppStoreApps[1].InstallDuringSetup)
		// read app_store_app from the setup experience list, it should be the first-added self-service version
		require.NotNil(t, setupTitles[0].AppStoreApp)
		require.Equal(t, iosAdamID, setupTitles[0].AppStoreApp.AppStoreID)
		require.Equal(t, string(fleet.IOSPlatform), setupTitles[0].AppStoreApp.Platform)
		require.Equal(t, new(true), setupTitles[0].AppStoreApp.SelfService)
		require.Equal(t, new(true), setupTitles[0].AppStoreApp.InstallDuringSetup)
		// read the automatic install policies on app_store_app, the "Beta" version's policy should be listed for the whole title
		require.Len(t, setupTitles[0].AppStoreApp.AutomaticInstallPolicies, 1)
		require.Equal(t, iosPolicy.ID, setupTitles[0].AppStoreApp.AutomaticInstallPolicies[0].ID)
	}
}

func testListSoftwareTitlesPackages(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Packages", "packages@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "packages-team"})
	require.NoError(t, err)
	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}

	maintainedApp, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
		Name:             "Packages FMA",
		Slug:             "packages-fma/darwin",
		Platform:         "darwin",
		UniqueIdentifier: "com.example.packages-fma",
	})
	require.NoError(t, err)

	cases := []struct {
		name    string
		fleetID uint
	}{
		{name: "no team", fleetID: 0},
		{name: "team", fleetID: team.ID},
	}
	for _, c := range cases {
		t.Log(c.name)
		fleetID := c.fleetID

		// add a custom package, a Fleet-maintained app package, and a Linux script package
		customInstallerID, customTitleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			Title:            "Custom App",
			Source:           "apps",
			BundleIdentifier: "com.example.custom",
			Platform:         "darwin",
			Extension:        "pkg",
			Version:          "1.0",
			InstallScript:    "echo",
			Filename:         "custom.pkg",
			StorageID:        "custom-storage-" + c.name,
			UserID:           user.ID,
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			TeamID:           &fleetID,
		})
		require.NoError(t, err)
		_, maintainedAppTitleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			Title:                "Packages FMA",
			Source:               "apps",
			BundleIdentifier:     "com.example.packages-fma",
			Platform:             "darwin",
			Extension:            "pkg",
			Version:              "2.0",
			InstallScript:        "echo",
			Filename:             "fma.pkg",
			StorageID:            "fma-storage-" + c.name,
			UserID:               user.ID,
			ValidatedLabels:      &fleet.LabelIdentsWithScope{},
			TeamID:               &fleetID,
			FleetMaintainedAppID: new(maintainedApp.ID),
		})
		require.NoError(t, err)
		_, scriptTitleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			Title:           "Script Package",
			Source:          "sh_packages",
			Platform:        "linux",
			Extension:       "sh",
			Version:         "1.0",
			InstallScript:   "echo",
			Filename:        "script.sh",
			StorageID:       "script-storage-" + c.name,
			UserID:          user.ID,
			ValidatedLabels: &fleet.LabelIdentsWithScope{},
			TeamID:          &fleetID,
		})
		require.NoError(t, err)

		// add an automatic install policy for the custom package
		policy, err := ds.NewTeamPolicy(ctx, fleetID, &user.ID, fleet.PolicyPayload{Name: "packages-policy-" + c.name, Query: "SELECT 1;"})
		require.NoError(t, err)
		policy.SoftwareInstallerID = new(customInstallerID)
		err = ds.SavePolicy(ctx, policy, false, false)
		require.NoError(t, err)

		// add an in-house app whose iPadOS id matches the custom package's installer id
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, fmt.Sprintf("ALTER TABLE in_house_apps AUTO_INCREMENT = %d", customInstallerID))
			return err
		})
		_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			Title:            "In-House App",
			Filename:         "in-house.ipa",
			BundleIdentifier: "com.example.in-house",
			Extension:        "ipa",
			Version:          "3.0",
			SelfService:      true,
			UserID:           user.ID,
			TeamID:           &fleetID,
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)

		// list titles for the fleet, every title should have its package in packages
		titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &fleetID}, adminFilter)
		require.NoError(t, err)
		require.Len(t, titles, 5)
		titlesByID := make(map[uint]fleet.SoftwareTitleListResult, len(titles))
		inHouseTitlesByPlatform := make(map[string]fleet.SoftwareTitleListResult)
		for _, title := range titles {
			titlesByID[title.ID] = title
			if title.Name == "In-House App" {
				inHouseTitlesByPlatform[title.Packages[0].Platform] = title
			}
		}

		// read the custom package, it should have the policy and no Fleet-maintained app id
		customTitle := titlesByID[customTitleID]
		require.Len(t, customTitle.Packages, 1)
		require.Equal(t, customInstallerID, customTitle.Packages[0].InstallerID)
		require.Equal(t, "custom.pkg", customTitle.Packages[0].Name)
		require.Len(t, customTitle.Packages[0].AutomaticInstallPolicies, 1)
		require.Equal(t, policy.ID, customTitle.Packages[0].AutomaticInstallPolicies[0].ID)
		require.Nil(t, customTitle.Packages[0].FleetMaintainedAppID)
		require.Nil(t, customTitle.Packages[0].FleetMaintainedVersions)
		require.Nil(t, customTitle.Packages[0].InstallDuringSetup)

		// read the Fleet-maintained app package, it should have the Fleet-maintained app id
		maintainedAppTitle := titlesByID[maintainedAppTitleID]
		require.Len(t, maintainedAppTitle.Packages, 1)
		require.Equal(t, new(maintainedApp.ID), maintainedAppTitle.Packages[0].FleetMaintainedAppID)
		require.Equal(t, maintainedAppTitle.SoftwarePackage.FleetMaintainedAppID, maintainedAppTitle.Packages[0].FleetMaintainedAppID)
		require.Len(t, maintainedAppTitle.Packages[0].FleetMaintainedVersions, 1)
		require.Equal(t, maintainedAppTitle.SoftwarePackage.FleetMaintainedVersions, maintainedAppTitle.Packages[0].FleetMaintainedVersions)

		// read the in-house app titles, each should list the .ipa once without the custom package's policy
		require.Len(t, inHouseTitlesByPlatform, 2)
		iosInHouseTitle := inHouseTitlesByPlatform["ios"]
		ipadosInHouseTitle := inHouseTitlesByPlatform["ipados"]
		require.Len(t, iosInHouseTitle.Packages, 1)
		require.Len(t, ipadosInHouseTitle.Packages, 1)
		require.Equal(t, "in-house.ipa", iosInHouseTitle.Packages[0].Name)
		require.Equal(t, "in-house.ipa", ipadosInHouseTitle.Packages[0].Name)
		require.Equal(t, customInstallerID, ipadosInHouseTitle.Packages[0].InstallerID)
		require.Empty(t, iosInHouseTitle.Packages[0].AutomaticInstallPolicies)
		require.Empty(t, ipadosInHouseTitle.Packages[0].AutomaticInstallPolicies)
		require.Equal(t, "3.0", iosInHouseTitle.Packages[0].Version)
		require.Equal(t, new(true), iosInHouseTitle.Packages[0].SelfService)
		require.Nil(t, iosInHouseTitle.Packages[0].FleetMaintainedAppID)
		require.Nil(t, iosInHouseTitle.Packages[0].InstallDuringSetup)
		require.Equal(t, "in-house.ipa", iosInHouseTitle.SoftwarePackage.Name)

		// select the custom package and the Linux script for macOS setup, both should have install_during_setup on macOS
		err = ds.SetSetupExperienceSoftwareTitles(ctx, "darwin", fleetID, []uint{customTitleID, scriptTitleID})
		require.NoError(t, err)
		macOSSetupTitles, _, _, err := ds.ListSetupExperienceSoftwareTitles(ctx, "darwin", fleetID, fleet.ListOptions{})
		require.NoError(t, err)
		require.Len(t, macOSSetupTitles, 3)
		macOSSetupTitlesByID := make(map[uint]fleet.SoftwareTitleListResult, len(macOSSetupTitles))
		for _, title := range macOSSetupTitles {
			macOSSetupTitlesByID[title.ID] = title
		}
		require.Equal(t, new(true), macOSSetupTitlesByID[customTitleID].Packages[0].InstallDuringSetup)
		require.Equal(t, new(true), macOSSetupTitlesByID[scriptTitleID].Packages[0].InstallDuringSetup)
		require.Equal(t, new(false), macOSSetupTitlesByID[maintainedAppTitleID].Packages[0].InstallDuringSetup)
		require.Equal(t, macOSSetupTitlesByID[scriptTitleID].SoftwarePackage.InstallDuringSetup, macOSSetupTitlesByID[scriptTitleID].Packages[0].InstallDuringSetup)

		// list Linux setup software, the script should not have install_during_setup on Linux
		linuxSetupTitles, _, _, err := ds.ListSetupExperienceSoftwareTitles(ctx, "linux", fleetID, fleet.ListOptions{})
		require.NoError(t, err)
		require.Len(t, linuxSetupTitles, 1)
		require.Equal(t, new(false), linuxSetupTitles[0].Packages[0].InstallDuringSetup)

		// select the iOS in-house app for setup, it should have install_during_setup on iOS
		err = ds.SetSetupExperienceSoftwareTitles(ctx, "ios", fleetID, []uint{iosInHouseTitle.ID})
		require.NoError(t, err)
		iosSetupTitles, _, _, err := ds.ListSetupExperienceSoftwareTitles(ctx, "ios", fleetID, fleet.ListOptions{})
		require.NoError(t, err)
		require.Len(t, iosSetupTitles, 1)
		require.Len(t, iosSetupTitles[0].Packages, 1)
		require.Equal(t, new(true), iosSetupTitles[0].Packages[0].InstallDuringSetup)
	}
}

func testListSoftwareTitlesInstallersOnly(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	test.CreateInsertGlobalVPPToken(t, ds)

	// create a couple software installers not installed on any host
	installer1, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "installer1",
		Source:          "apps",
		InstallScript:   "echo",
		Filename:        "installer1.pkg",
		UserID:          user1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	require.NotZero(t, installer1)
	installer2, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "installer2",
		Source:          "apps",
		InstallScript:   "echo",
		Filename:        "installer2.pkg",
		UserID:          user1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	require.NotZero(t, installer2)
	// create a VPP app not installed on a host
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app,vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)

	titles, counts, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey:       "name",
			OrderDirection: fleet.OrderAscending,
		},
		TeamID: ptr.Uint(0),
	}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.EqualValues(t, 3, counts)
	require.Len(t, titles, 3)
	require.Equal(t, "installer1", titles[0].Name)
	require.Equal(t, "apps", titles[0].Source)
	require.Equal(t, "installer2", titles[1].Name)
	require.Equal(t, "apps", titles[1].Source)
	require.Equal(t, "vpp1", titles[2].Name)
	require.Equal(t, "apps", titles[2].Source)
	require.True(t, titles[0].CountsUpdatedAt.IsZero())
	require.True(t, titles[1].CountsUpdatedAt.IsZero())
	require.True(t, titles[2].CountsUpdatedAt.IsZero())

	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	// match installer1 name
	titles, counts, _, err = ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey:       "name",
			OrderDirection: fleet.OrderAscending,
			MatchQuery:     "installer1",
		},
		TeamID: ptr.Uint(0),
	}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.EqualValues(t, 1, counts)
	require.Len(t, titles, 1)
	require.Equal(t, "installer1", titles[0].Name)
	require.Equal(t, "apps", titles[0].Source)
	require.True(t, titles[0].CountsUpdatedAt.IsZero())

	// vulnerable only returns nothing
	titles, counts, _, err = ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey:       "name",
			OrderDirection: fleet.OrderAscending,
			MatchQuery:     "installer1",
		},
		TeamID:         ptr.Uint(0),
		VulnerableOnly: true,
	}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.EqualValues(t, 0, counts)
	require.Len(t, titles, 0)

	// using the available_for_install filter
	titles, counts, _, err = ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{
				OrderKey:       "name",
				OrderDirection: fleet.OrderAscending,
			},
			AvailableForInstall: true,
			TeamID:              ptr.Uint(0),
		},
		fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
	)
	require.NoError(t, err)
	require.EqualValues(t, 3, counts)
	require.Len(t, titles, 3)
	require.True(t, titles[0].CountsUpdatedAt.IsZero())
}

func testListSoftwareTitlesAvailableForInstallFilter(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	test.CreateInsertGlobalVPPToken(t, ds)

	// create 2 software installers
	installer1, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:            "installer1",
		Source:           "apps",
		InstallScript:    "echo",
		Filename:         "installer1.pkg",
		UserID:           user1.ID,
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		BundleIdentifier: "com.example.installer1",
	})
	require.NoError(t, err)
	require.NotZero(t, installer1)
	installer2, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:            "installer2",
		Source:           "apps",
		InstallScript:    "echo",
		Filename:         "installer2.pkg",
		UserID:           user1.ID,
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		BundleIdentifier: "com.example.installer2",
	})
	require.NoError(t, err)
	require.NotZero(t, installer2)

	// create a 4 VPP apps
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.example.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.example.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_2", Platform: fleet.IPadOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.example.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_2", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	vpp2, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.example.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_2", Platform: fleet.IOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)

	// insert a policy referring to one of the VPP apps
	vpp2Meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, ptr.Uint(0), vpp2.TitleID)
	require.NoError(t, err)
	vppPolicy, err := ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, nil, fleet.PolicyPayload{
		Name:           "VPP Policy",
		Query:          "SELECT 1;",
		VPPAppsTeamsID: &vpp2Meta.VPPAppsTeamsID,
	})
	require.NoError(t, err)

	host := test.NewHost(t, ds, "host", "", "hostkey", "hostuuid", time.Now())
	software := []fleet.Software{
		{Name: "foo", Version: "0.0.1", Source: "chrome_extensions"},
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
		{Name: "bar", Version: "0.0.3", Source: "deb_packages"},
		{Name: "vpp1", Version: "0.0.1", Source: "apps", BundleIdentifier: "com.example.vpp1"},
		{Name: "installer1", Version: "0.0.1", Source: "apps", BundleIdentifier: "com.example.installer1"},
	}
	_, err = ds.UpdateHostSoftware(ctx, host.ID, software)
	require.NoError(t, err)
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	// without filter returns all software
	titles, counts, _, err := ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{
				OrderKey:       "name",
				OrderDirection: fleet.OrderAscending,
			},
			TeamID: ptr.Uint(0),
		},
		fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
	)
	require.NoError(t, err)
	assert.EqualValues(t, 8, counts)
	assert.Len(t, titles, 8)
	type nameSource struct {
		name   string
		source string
	}
	names := make([]nameSource, 0, len(titles))
	for _, title := range titles {
		names = append(names, nameSource{name: title.Name, source: title.Source})
		if title.ID == vpp2.TitleID {
			require.Len(t, title.AppStoreApps, 1)
			assert.Len(t, title.AppStoreApps[0].AutomaticInstallPolicies, 1)
			assert.Equal(t, "VPP Policy", title.AppStoreApps[0].AutomaticInstallPolicies[0].Name)
			assert.Equal(t, vppPolicy.ID, title.AppStoreApps[0].AutomaticInstallPolicies[0].ID)
		}
	}
	assert.ElementsMatch(t, []nameSource{
		{name: "bar", source: "deb_packages"},
		{name: "foo", source: "chrome_extensions"},
		{name: "installer1", source: "apps"},
		{name: "installer2", source: "apps"},
		{name: "vpp1", source: "apps"},
		{name: "vpp2", source: "ios_apps"},
		{name: "vpp2", source: "ipados_apps"},
		{name: "vpp2", source: "apps"},
	}, names)

	var vppVersionID uint
	var installer1ID uint
	var fooID uint
	for _, title := range titles {
		switch title.Name {
		case "vpp1":
			vppVersionID = title.Versions[0].ID
		case "installer1":
			installer1ID = title.Versions[0].ID
		case "foo":
			fooID = title.Versions[0].ID
		}
	}

	_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{
		SoftwareID: vppVersionID,
		CVE:        "CVE-2021-1234",
	}, fleet.NVDSource)
	require.NoError(t, err)

	_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{
		SoftwareID: installer1ID,
		CVE:        "CVE-2021-1234",
	}, fleet.NVDSource)
	require.NoError(t, err)

	_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{
		SoftwareID: fooID,
		CVE:        "CVE-2021-1234",
	}, fleet.NVDSource)
	require.NoError(t, err)

	titles, counts, _, err = ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{
				OrderKey:       "name",
				OrderDirection: fleet.OrderAscending,
			},
			TeamID:              ptr.Uint(0),
			AvailableForInstall: true,
			VulnerableOnly:      true,
		},
		fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
	)
	require.NoError(t, err)
	require.EqualValues(t, 2, counts)
	require.Len(t, titles, 2)
	names = make([]nameSource, 0, len(titles))
	for _, title := range titles {
		names = append(names, nameSource{name: title.Name, source: title.Source})
	}
	assert.ElementsMatch(t, []nameSource{
		{name: "installer1", source: "apps"},
		{name: "vpp1", source: "apps"},
	}, names)

	// with filter returns only available for install
	titles, counts, _, err = ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{
				OrderKey:       "name",
				OrderDirection: fleet.OrderAscending,
			},
			AvailableForInstall: true,
			TeamID:              ptr.Uint(0),
		},
		fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
	)
	require.NoError(t, err)
	require.EqualValues(t, 6, counts)
	require.Len(t, titles, 6)

	names = make([]nameSource, 0, len(titles))
	for _, title := range titles {
		names = append(names, nameSource{name: title.Name, source: title.Source})
	}
	assert.ElementsMatch(t, []nameSource{
		{name: "installer1", source: "apps"},
		{name: "installer2", source: "apps"},
		{name: "vpp1", source: "apps"},
		{name: "vpp2", source: "ios_apps"},
		{name: "vpp2", source: "ipados_apps"},
		{name: "vpp2", source: "apps"},
	}, names)
}

func testListSoftwareTitlesOverflow(t *testing.T, ds *Datastore) {
	t.Skip("This test is too slow to run in CI")
	ctx := context.Background()

	host := test.NewHost(t, ds, "host", "", "hostkey1", "hostuuid1", time.Now())
	host2 := test.NewHost(t, ds, "host2", "", "hostkey2", "hostuuid2", time.Now())

	var software []fleet.Software
	for i := uint(0); i < 40_000; i++ {
		software = append(software,
			fleet.Software{Name: fmt.Sprintf("%dname", i), Version: fmt.Sprintf("0.0.%d", i), Source: "deb_packages"},
		)
		// UpdateHostSoftware blows up on a similar placeholder limit if we don't break it up
		if i == 20_000 {
			_, err := ds.UpdateHostSoftware(ctx, host.ID, software)
			require.NoError(t, err)
			software = []fleet.Software{}
		}
		if i == 39_999 {
			_, err := ds.UpdateHostSoftware(ctx, host2.ID, software)
			require.NoError(t, err)
		}
	}

	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	_, counts, _, err := ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{
				OrderKey:       "name",
				OrderDirection: fleet.OrderAscending,
			},
			TeamID: nil,
		},
		fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
	)
	require.NoError(t, err)
	assert.EqualValues(t, 40000, counts)
}

func testListSoftwareTitlesAllTeams(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	test.CreateInsertGlobalVPPToken(t, ds)

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// Create a macOS software foobar installer on "No team".
	macOSInstallerNoTeam, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:            "foobar",
		BundleIdentifier: "com.foo.bar",
		Source:           "apps",
		InstallScript:    "echo",
		Filename:         "foobar.pkg",
		TeamID:           nil,
		UserID:           user1.ID,
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		StorageID:        "abc123",
	})
	require.NoError(t, err)

	// Create an iOS Canva installer on "team1".
	require.NotZero(t, macOSInstallerNoTeam)
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "Canva", BundleIdentifier: "com.example.canva",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_canva", Platform: fleet.IOSPlatform}},
	}, &team1.ID, nil)
	require.NoError(t, err)

	// Create a macOS Canva installer on "team1".
	require.NotZero(t, macOSInstallerNoTeam)
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "Canva", BundleIdentifier: "com.example.canva",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_canva", Platform: fleet.MacOSPlatform}},
	}, &team1.ID, nil)
	require.NoError(t, err)

	// Create an iPadOS Canva installer on "team2".
	require.NotZero(t, macOSInstallerNoTeam)
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "Canva", BundleIdentifier: "com.example.canva",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_canva", Platform: fleet.IPadOSPlatform}},
	}, &team2.ID, nil)
	require.NoError(t, err)

	// Add a macOS host on "No team" with some software.
	host := test.NewHost(t, ds, "host", "", "hostkey", "hostuuid", time.Now())
	software := []fleet.Software{
		{Name: "foo", Version: "0.0.1", Source: "chrome_extensions"},
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
		{Name: "bar", Version: "0.0.3", Source: "deb_packages"},
	}
	_, err = ds.UpdateHostSoftware(ctx, host.ID, software)
	require.NoError(t, err)

	// Simulate vulnerabilities cron
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	// List software titles for "All teams", should only return the host software titles
	// and no installers/VPP-apps because none is installed yet.
	titles, counts, _, err := ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{
				OrderKey:       "name",
				OrderDirection: fleet.OrderAscending,
			},
			TeamID: nil,
		},
		fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
	)
	require.NoError(t, err)
	assert.EqualValues(t, 2, counts)
	assert.Len(t, titles, 2)
	type nameSource struct {
		name   string
		source string
		hash   *string
	}
	names := make([]nameSource, 0, len(titles))
	for _, title := range titles {
		names = append(names, nameSource{name: title.Name, source: title.Source})
	}
	assert.ElementsMatch(t, []nameSource{
		{name: "bar", source: "deb_packages"},
		{name: "foo", source: "chrome_extensions"},
	}, names)

	// List software for "No team". Should list the host's software + the macOS installer.
	titles, counts, _, err = ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{
				OrderKey:       "name",
				OrderDirection: fleet.OrderAscending,
			},
			TeamID: ptr.Uint(0),
		},
		fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
	)
	require.NoError(t, err)
	assert.EqualValues(t, 3, counts)
	assert.Len(t, titles, 3)
	names = make([]nameSource, 0, len(titles))
	for _, title := range titles {
		names = append(names, nameSource{name: title.Name, source: title.Source, hash: title.HashSHA256})
	}
	expectedHash := "abc123"
	assert.ElementsMatch(t, []nameSource{
		{name: "bar", source: "deb_packages"},
		{name: "foo", source: "chrome_extensions"},
		{name: "foobar", source: "apps", hash: &expectedHash},
	}, names)

	// List software for "team1". Should list Canva for iOS and macOS.
	titles, counts, _, err = ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{
				OrderKey:       "name",
				OrderDirection: fleet.OrderAscending,
			},
			TeamID: &team1.ID,
		},
		fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
	)
	require.NoError(t, err)
	assert.EqualValues(t, 2, counts)
	assert.Len(t, titles, 2)
	names = make([]nameSource, 0, len(titles))
	for _, title := range titles {
		names = append(names, nameSource{name: title.Name, source: title.Source})
	}
	assert.ElementsMatch(t, []nameSource{
		{name: "Canva", source: "ios_apps"},
		{name: "Canva", source: "apps"},
	}, names)

	// List software for "team2". Should list Canva for iPadOS.
	titles, counts, _, err = ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{
				OrderKey:       "name",
				OrderDirection: fleet.OrderAscending,
			},
			TeamID: &team2.ID,
		},
		fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
	)
	require.NoError(t, err)
	assert.EqualValues(t, 1, counts)
	assert.Len(t, titles, 1)
	names = make([]nameSource, 0, len(titles))
	for _, title := range titles {
		names = append(names, nameSource{name: title.Name, source: title.Source})
	}
	assert.ElementsMatch(t, []nameSource{
		{name: "Canva", source: "ipados_apps"},
	}, names)

	// List software available for install on "No team". Should list "foobar" package only.
	titles, counts, _, err = ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{
				OrderKey:       "name",
				OrderDirection: fleet.OrderAscending,
			},
			AvailableForInstall: true,
			TeamID:              ptr.Uint(0),
		},
		fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
	)
	require.NoError(t, err)
	require.EqualValues(t, 1, counts)
	require.Len(t, titles, 1)

	names = make([]nameSource, 0, len(titles))
	for _, title := range titles {
		names = append(names, nameSource{name: title.Name, source: title.Source})
	}
	assert.ElementsMatch(t, []nameSource{
		{name: "foobar", source: "apps"},
	}, names)
}

func testListSoftwareTitlesVulnerabilityFilters(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	host := test.NewHost(t, ds, "host", "", "hostkey", "hostuuid", time.Now())

	software := []fleet.Software{
		{Name: "chrome", Version: "0.0.1", Source: "apps", BundleIdentifier: "com.example.chrome"},
		{Name: "chrome", Version: "0.0.3", Source: "apps", BundleIdentifier: "com.example.chrome"},
		{Name: "safari", Version: "0.0.3", Source: "apps", BundleIdentifier: "com.example.safari"},
		{Name: "safari", Version: "0.0.1", Source: "apps", BundleIdentifier: "com.example.safari"},
		{Name: "firefox", Version: "0.0.3", Source: "apps", BundleIdentifier: "com.example.firefox"},
		{Name: "edge", Version: "0.0.3", Source: "apps", BundleIdentifier: "com.example.edge"},
		{Name: "brave", Version: "0.0.3", Source: "apps", BundleIdentifier: "com.example.brave"},
		{Name: "opera", Version: "0.0.3", Source: "apps", BundleIdentifier: "com.example.opera"},
		{Name: "internet explorer", Version: "0.0.3", Source: "apps", BundleIdentifier: "com.example.ie"},
		{Name: "netscape", Version: "0.0.3", Source: "apps", BundleIdentifier: "com.example.netscape"},
	}

	sw, err := ds.UpdateHostSoftware(ctx, host.ID, software)
	require.NoError(t, err)

	var chrome001 uint
	var safari001 uint
	var firefox003 uint
	var edge003 uint
	var brave003 uint
	var opera003 uint
	var ie003 uint
	for s := range sw.Inserted {
		switch {
		case sw.Inserted[s].Name == "chrome" && sw.Inserted[s].Version == "0.0.1":
			chrome001 = sw.Inserted[s].ID
		case sw.Inserted[s].Name == "safari" && sw.Inserted[s].Version == "0.0.1":
			safari001 = sw.Inserted[s].ID
		case sw.Inserted[s].Name == "firefox" && sw.Inserted[s].Version == "0.0.3":
			firefox003 = sw.Inserted[s].ID
		case sw.Inserted[s].Name == "edge" && sw.Inserted[s].Version == "0.0.3":
			edge003 = sw.Inserted[s].ID
		case sw.Inserted[s].Name == "brave" && sw.Inserted[s].Version == "0.0.3":
			brave003 = sw.Inserted[s].ID
		case sw.Inserted[s].Name == "opera" && sw.Inserted[s].Version == "0.0.3":
			opera003 = sw.Inserted[s].ID
		case sw.Inserted[s].Name == "internet explorer" && sw.Inserted[s].Version == "0.0.3":
			ie003 = sw.Inserted[s].ID
		}
	}

	_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{
		SoftwareID: chrome001,
		CVE:        "CVE-2024-1234",
	}, fleet.NVDSource)
	require.NoError(t, err)
	_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{
		SoftwareID: safari001,
		CVE:        "CVE-2024-1235",
	}, fleet.NVDSource)
	require.NoError(t, err)
	_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{
		SoftwareID: firefox003,
		CVE:        "CVE-2024-1236",
	}, fleet.NVDSource)
	require.NoError(t, err)
	_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{
		SoftwareID: edge003,
		CVE:        "CVE-2024-1237",
	}, fleet.NVDSource)
	require.NoError(t, err)
	_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{
		SoftwareID: brave003,
		CVE:        "CVE-2024-1238",
	}, fleet.NVDSource)
	require.NoError(t, err)
	_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{
		SoftwareID: opera003,
		CVE:        "CVE-2024-1239",
	}, fleet.NVDSource)
	require.NoError(t, err)
	_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{
		SoftwareID: ie003,
		CVE:        "CVE-2024-1240",
	}, fleet.NVDSource)
	require.NoError(t, err)

	err = ds.InsertCVEMeta(ctx, []fleet.CVEMeta{
		{
			// chrome
			CVE:              "CVE-2024-1234",
			CVSSScore:        ptr.Float64(7.5),
			CISAKnownExploit: ptr.Bool(true),
		},
		{
			// safari
			CVE:              "CVE-2024-1235",
			CVSSScore:        ptr.Float64(7.5),
			CISAKnownExploit: ptr.Bool(false),
		},
		{
			// firefox
			CVE:              "CVE-2024-1236",
			CVSSScore:        ptr.Float64(8.0),
			CISAKnownExploit: ptr.Bool(true),
		},
		{
			// edge
			CVE:              "CVE-2024-1237",
			CVSSScore:        ptr.Float64(8.0),
			CISAKnownExploit: ptr.Bool(false),
		},
		{
			// brave
			CVE:              "CVE-2024-1238",
			CVSSScore:        ptr.Float64(9.0),
			CISAKnownExploit: ptr.Bool(true),
		},
		// CVE-2024-1239 for opera has no CVE Meta
		{
			// internet explorer
			CVE:              "CVE-2024-1240",
			CVSSScore:        nil,
			CISAKnownExploit: nil,
		},
	})
	require.NoError(t, err)

	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	globalUser := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}

	tc := []struct {
		name           string
		opts           fleet.SoftwareTitleListOptions
		expectedTitles []string
		err            error
	}{
		{
			name: "vulnerable only",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions:    fleet.ListOptions{},
				VulnerableOnly: true,
			},
			expectedTitles: []string{"chrome", "safari", "firefox", "edge", "brave", "opera", "internet explorer"},
		},
		{
			name: "known exploit true",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions:    fleet.ListOptions{},
				VulnerableOnly: true,
				KnownExploit:   true,
			},
			expectedTitles: []string{"chrome", "firefox", "brave"},
		},
		{
			name: "minimum cvss 8.0",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions:    fleet.ListOptions{},
				VulnerableOnly: true,
				MinimumCVSS:    8.0,
			},
			expectedTitles: []string{"edge", "firefox", "brave"},
		},
		{
			name: "minimum cvss 7.9",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions:    fleet.ListOptions{},
				VulnerableOnly: true,
				MinimumCVSS:    7.9,
			},
			expectedTitles: []string{"edge", "firefox", "brave"},
		},
		{
			name: "minimum cvss 8.0 and known exploit",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions:    fleet.ListOptions{},
				VulnerableOnly: true,
				MinimumCVSS:    8.0,
				KnownExploit:   true,
			},
			expectedTitles: []string{"firefox", "brave"},
		},
		{
			name: "minimum cvss 7.5 and known exploit",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions:    fleet.ListOptions{},
				VulnerableOnly: true,
				MinimumCVSS:    7.5,
				KnownExploit:   true,
			},
			expectedTitles: []string{"chrome", "firefox", "brave"},
		},
		{
			name: "maximum cvss 7.5",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions:    fleet.ListOptions{},
				VulnerableOnly: true,
				MaximumCVSS:    7.5,
			},
			expectedTitles: []string{"chrome", "safari"},
		},
		{
			name: "maximum cvss 7.6",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions:    fleet.ListOptions{},
				VulnerableOnly: true,
				MaximumCVSS:    7.6,
			},
			expectedTitles: []string{"chrome", "safari"},
		},
		{
			name: "maximum cvss 7.5 and known exploit",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions:    fleet.ListOptions{},
				VulnerableOnly: true,
				MaximumCVSS:    7.5,
				KnownExploit:   true,
			},
			expectedTitles: []string{"chrome"},
		},
		{
			name: "minimum cvss 7.5 and maximum cvss 8.0",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions:    fleet.ListOptions{},
				VulnerableOnly: true,
				MinimumCVSS:    7.5,
				MaximumCVSS:    8.0,
			},
			expectedTitles: []string{"chrome", "safari", "firefox", "edge"},
		},
		{
			name: "minimum cvss 7.5 and maximum cvss 8.0 and known exploit",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions:    fleet.ListOptions{},
				VulnerableOnly: true,
				MinimumCVSS:    7.5,
				MaximumCVSS:    8.0,
				KnownExploit:   true,
			},
			expectedTitles: []string{"chrome", "firefox"},
		},
		{
			name: "err if vulnerableOnly is not set with MinimumCVSS",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions: fleet.ListOptions{},
				MinimumCVSS: 7.5,
			},
			err: fleet.NewInvalidArgumentError("query", "min_cvss_score, max_cvss_score, and exploit can only be provided with vulnerable=true"),
		},
		{
			name: "err if vulnerableOnly is not set with MaximumCVSS",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions: fleet.ListOptions{},
				MaximumCVSS: 7.5,
			},
			err: fleet.NewInvalidArgumentError("query", "min_cvss_score, max_cvss_score, and exploit can only be provided with vulnerable=true"),
		},
		{
			name: "err if vulnerableOnly is not set with KnownExploit",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions:  fleet.ListOptions{},
				KnownExploit: true,
			},
			err: fleet.NewInvalidArgumentError("query", "min_cvss_score, max_cvss_score, and exploit can only be provided with vulnerable=true"),
		},
	}

	assertTitles := func(t *testing.T, titles []fleet.SoftwareTitleListResult, expectedTitles []string) {
		t.Helper()
		require.Len(t, titles, len(expectedTitles))
		for _, title := range titles {
			require.Contains(t, expectedTitles, title.Name)
		}
	}

	for _, tt := range tc {
		t.Run(tt.name, func(t *testing.T) {
			titles, _, _, err := ds.ListSoftwareTitles(ctx, tt.opts, fleet.TeamFilter{User: globalUser})
			if tt.err != nil {
				require.Error(t, err)
				require.Equal(t, tt.err, err)
				return
			}
			assertTitles(t, titles, tt.expectedTitles)
		})
	}
}

func testListSoftwareTitlesVulnerableFilterFleetScope(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	fleet1, err := ds.NewTeam(ctx, &fleet.Team{Name: "fleet1"})
	require.NoError(t, err)
	fleet2, err := ds.NewTeam(ctx, &fleet.Team{Name: "fleet2"})
	require.NoError(t, err)

	host1 := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&fleet1.ID, []uint{host1.ID})))
	host2 := test.NewHost(t, ds, "host2", "", "host2key", "host2uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&fleet2.ID, []uint{host2.ID})))
	host3 := test.NewHost(t, ds, "host3", "", "host3key", "host3uuid", time.Now())

	// Same title everywhere, but only the version installed in fleet2 is vulnerable.
	foo := func(version string) []fleet.Software {
		return []fleet.Software{{Name: "foo", Version: version, Source: "apps", BundleIdentifier: "com.example.foo"}}
	}
	_, err = ds.UpdateHostSoftware(ctx, host1.ID, foo("1.0"))
	require.NoError(t, err)
	sw, err := ds.UpdateHostSoftware(ctx, host2.ID, foo("2.0"))
	require.NoError(t, err)
	require.Len(t, sw.Inserted, 1)
	_, err = ds.UpdateHostSoftware(ctx, host3.ID, foo("1.0"))
	require.NoError(t, err)

	const cve = "CVE-2024-9999"
	_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{
		SoftwareID: sw.Inserted[0].ID,
		CVE:        cve,
	}, fleet.NVDSource)
	require.NoError(t, err)
	require.NoError(t, ds.InsertCVEMeta(ctx, []fleet.CVEMeta{
		{CVE: cve, CVSSScore: new(9.0), CISAKnownExploit: new(true)},
	}))

	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	globalUser := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	cases := []struct {
		name    string
		fleetID *uint
		want    []string
	}{
		{"all fleets", nil, []string{"foo"}},
		{"unassigned", new(uint(0)), nil},
		{"fleet without the vulnerable version", &fleet1.ID, nil},
		{"fleet with the vulnerable version", &fleet2.ID, []string{"foo"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			checks := []struct {
				name string
				opts fleet.SoftwareTitleListOptions
				want []string
			}{
				{"vulnerable", fleet.SoftwareTitleListOptions{VulnerableOnly: true}, c.want},
				{"known exploit", fleet.SoftwareTitleListOptions{VulnerableOnly: true, KnownExploit: true}, c.want},
				{"CVSS range", fleet.SoftwareTitleListOptions{VulnerableOnly: true, MinimumCVSS: 8, MaximumCVSS: 10}, c.want},
				{"CVE search", fleet.SoftwareTitleListOptions{ListOptions: fleet.ListOptions{MatchQuery: cve}}, c.want},
				// A search by name still finds the title where its vulnerable version isn't installed.
				{"name search", fleet.SoftwareTitleListOptions{ListOptions: fleet.ListOptions{MatchQuery: "foo"}}, []string{"foo"}},
			}
			for _, check := range checks {
				check.opts.TeamID = c.fleetID
				titles, count, _, err := ds.ListSoftwareTitles(ctx, check.opts, fleet.TeamFilter{User: globalUser})
				require.NoError(t, err)
				names := make([]string, 0, len(titles))
				for _, title := range titles {
					names = append(names, title.Name)
				}
				require.ElementsMatch(t, check.want, names, check.name)
				require.Equal(t, len(check.want), count, check.name)
			}
		})
	}
}

func testUpdateSoftwareTitleName(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "Team Foo"})
	require.NoError(t, err)
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	installer1, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:            "installer1",
		Source:           "apps",
		InstallScript:    "echo",
		Filename:         "installer1.pkg",
		BundleIdentifier: "com.foo.installer1",
		UserID:           user1.ID,
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	require.NotZero(t, installer1)
	installer2, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "installer2",
		Source:          "programs",
		InstallScript:   "echo",
		Filename:        "installer2.msi",
		TeamID:          &tm.ID,
		UserID:          user1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	require.NotZero(t, installer2)

	// Changes name with bundle ID
	require.NoError(t, ds.UpdateSoftwareTitleName(ctx, installer1, "A new name"))
	title1, err := ds.SoftwareTitleByID(ctx, installer1, nil, fleet.TeamFilter{User: user1})
	require.NoError(t, err)
	require.Equal(t, "A new name", title1.Name)

	// Doesn't change name with no bundle ID
	require.NoError(t, ds.UpdateSoftwareTitleName(ctx, installer2, "A newer name"))
	title2, err := ds.SoftwareTitleByID(ctx, installer2, &tm.ID, fleet.TeamFilter{User: user1})
	require.NoError(t, err)
	require.Equal(t, "installer2", title2.Name)
}

func testListSoftwareTitlesSortByDisplayName(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}}

	// Create a team for team-scoped display names.
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Sort Test Team"})
	require.NoError(t, err)

	user, err := ds.NewUser(ctx, &fleet.User{Name: "sort-test", Email: "sort@test.com", Password: []byte("p"), GlobalRole: ptr.String(fleet.RoleAdmin)})
	require.NoError(t, err)

	// Create a host on the team.
	host := test.NewHost(t, ds, "sorthost1", "", "sorthost1key", "sorthost1uuid", time.Now())
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID}))
	require.NoError(t, err)

	// Install software on the host so software titles are created.
	sw := []fleet.Software{
		{Name: "alpha", Version: "1.0", Source: "apps"},
		{Name: "bravo", Version: "1.0", Source: "apps"},
	}
	_, err = ds.UpdateHostSoftware(ctx, host.ID, sw)
	require.NoError(t, err)

	// Create a script-only package (no matching software on any host).
	// Its st.name will be the installer filename "zzz-script-only.pkg".
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "zzz-script-only.pkg",
		Source:          "apps",
		InstallScript:   "echo install",
		Filename:        "zzz-script-only.pkg",
		UserID:          user.ID,
		TeamID:          &team.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	// Look up the title IDs.
	titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{OrderKey: "name", OrderDirection: fleet.OrderAscending},
		TeamID:      &team.ID,
	}, adminFilter)
	require.NoError(t, err)
	require.Len(t, titles, 3)

	titleByName := func(name string) uint {
		for _, tt := range titles {
			if tt.Name == name {
				return tt.ID
			}
		}
		t.Fatalf("title %q not found", name)
		return 0
	}

	alphaID := titleByName("alpha")
	scriptID := titleByName("zzz-script-only.pkg")

	// Set display names that reorder the titles:
	//   alpha              -> display "Zulu"          (should sort last)
	//   bravo              -> no display name         (falls back to "bravo")
	//   zzz-script-only.pkg -> display "AAA Script"   (should sort first despite filename)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if err := updateSoftwareTitleDisplayName(ctx, q, &team.ID, alphaID, "Zulu"); err != nil {
			return err
		}
		return updateSoftwareTitleDisplayName(ctx, q, &team.ID, scriptID, "AAA Script")
	})

	// Sort by name ASC — expected: AAA Script (zzz-script-only.pkg), bravo, Zulu (alpha).
	sorted, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{OrderKey: "name", OrderDirection: fleet.OrderAscending},
		TeamID:      &team.ID,
	}, adminFilter)
	require.NoError(t, err)
	require.Len(t, sorted, 3)
	assert.Equal(t, "zzz-script-only.pkg", sorted[0].Name, "AAA Script (zzz-script-only.pkg) should sort first")
	assert.Equal(t, "bravo", sorted[1].Name, "bravo (no display name) should sort second")
	assert.Equal(t, "alpha", sorted[2].Name, "Zulu (alpha) should sort last")

	// Sort by name DESC — reversed.
	sortedDesc, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{OrderKey: "name", OrderDirection: fleet.OrderDescending},
		TeamID:      &team.ID,
	}, adminFilter)
	require.NoError(t, err)
	require.Len(t, sortedDesc, 3)
	assert.Equal(t, "alpha", sortedDesc[0].Name, "Zulu (alpha) should sort first in DESC")
	assert.Equal(t, "bravo", sortedDesc[1].Name, "bravo should sort second in DESC")
	assert.Equal(t, "zzz-script-only.pkg", sortedDesc[2].Name, "AAA Script (zzz-script-only.pkg) should sort last in DESC")
}

func testListSoftwareTitlesSearchByBundleAndDisplayName(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Search Test Team"})
	require.NoError(t, err)

	host := test.NewHost(t, ds, "searchhost1", "", "searchhost1key", "searchhost1uuid", time.Now())
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID}))
	require.NoError(t, err)

	// display_name and bundle_identifier deliberately share no substring with name.
	sw := []fleet.Software{
		{Name: "acme-secure-client", Version: "1.0", Source: "apps", BundleIdentifier: "com.zeta.vpn.service"},
		{Name: "other-app", Version: "1.0", Source: "apps", BundleIdentifier: "com.other.app"},
	}
	_, err = ds.UpdateHostSoftware(ctx, host.ID, sw)
	require.NoError(t, err)
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		ListOptions: fleet.ListOptions{OrderKey: "name", OrderDirection: fleet.OrderAscending},
		TeamID:      &team.ID,
	}, adminFilter)
	require.NoError(t, err)
	require.Len(t, titles, 2)

	var targetID uint
	for _, tt := range titles {
		if tt.Name == "acme-secure-client" {
			targetID = tt.ID
			break
		}
	}
	require.NotZero(t, targetID)

	// Set a custom team-scoped display name that shares no substring with name or bundle_identifier.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return updateSoftwareTitleDisplayName(ctx, q, &team.ID, targetID, "Cisco Secure Client")
	})

	search := func(q string) []fleet.SoftwareTitleListResult {
		out, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
			ListOptions: fleet.ListOptions{OrderKey: "name", MatchQuery: q},
			TeamID:      &team.ID,
		}, adminFilter)
		require.NoError(t, err)
		return out
	}

	// Match by name.
	got := search("acme")
	require.Len(t, got, 1)
	assert.Equal(t, "acme-secure-client", got[0].Name)

	// Match by bundle_identifier (substring not in name or display_name).
	got = search("zeta")
	require.Len(t, got, 1)
	assert.Equal(t, "acme-secure-client", got[0].Name)

	// Match by custom display_name (substring not in name or bundle_identifier).
	got = search("Cisco")
	require.Len(t, got, 1)
	assert.Equal(t, "acme-secure-client", got[0].Name)

	// No false positives.
	got = search("nomatch-xyz")
	require.Empty(t, got)
}

func TestSelectSoftwareTitlesSQLGeneration(t *testing.T) {
	// Uncomment the next line to regenerate the fixture
	// generateSelectSoftwareTitlesSQLFixture(t)
	// return

	fixturePath := filepath.Join("testdata", "select_software_titles_sql_fixture.gz")

	testData := []struct {
		Args        []any
		Opts        fleet.SoftwareTitleListOptions
		Fingerprint string
	}{}

	file, err := os.Open(fixturePath)
	require.NoError(t, err)
	defer file.Close()

	gzipReader, err := gzip.NewReader(file)
	require.NoError(t, err)
	defer gzipReader.Close()

	decoder := json.NewDecoder(gzipReader)
	err = decoder.Decode(&testData)
	require.NoError(t, err)

	for _, tt := range testData {
		stm, args, err := selectSoftwareTitlesSQL(tt.Opts)
		require.NoError(t, err)
		require.Equal(t, tt.Fingerprint, NormalizeSQL(stm), tt.Opts)
		require.Equal(t, tt.Args, args)
	}
}

// Use this to generate the select_software_titles_sql_fixture.gz testdata fixture.
// It generates a bunch of SoftwareTitleListOptions combinations, all SQL statements
// generated are normalized and written to the fixture file.
func generateSelectSoftwareTitlesSQLFixture(t *testing.T) { //nolint: unused
	queryParams := struct {
		Match               []string
		Platforms           []string
		VulnerableOnly      []bool
		AvailableForInstall []bool
		SelfService         []bool
		KnownExploit        []bool
		MinVCSScores        []float64
		MaxVCSScores        []float64
		PackagesOnly        []bool
		TeamIDs             []*uint
	}{
		Match:               []string{"", "chrome"},
		Platforms:           []string{"", "darwin,linux"},
		VulnerableOnly:      []bool{true, false},
		AvailableForInstall: []bool{true, false},
		SelfService:         []bool{true, false},
		KnownExploit:        []bool{true, false},
		MinVCSScores:        []float64{0, 5.0},
		MaxVCSScores:        []float64{0, 5.0},
		PackagesOnly:        []bool{true, false},
		TeamIDs:             []*uint{nil, ptr.Uint(0), ptr.Uint(1)},
	}
	combinations := make([]fleet.SoftwareTitleListOptions, 0)
	currentValues := make(map[string]interface{})

	generateSoftwareTitleListOptionsCombinations(
		reflect.ValueOf(queryParams),
		currentValues,
		&combinations,
	)

	testData := []struct {
		Args        []any
		Opts        fleet.SoftwareTitleListOptions
		Fingerprint string
	}{}

	for _, c := range combinations {
		sqlStm, args, err := selectSoftwareTitlesSQL(c)
		testData = append(testData, struct {
			Args        []any
			Opts        fleet.SoftwareTitleListOptions
			Fingerprint string
		}{Args: args, Opts: c, Fingerprint: NormalizeSQL(sqlStm)})
		require.NoError(t, err)
	}

	asJSON, err := json.Marshal(testData)
	require.NoError(t, err)

	fPath := filepath.Join("testdata", "select_software_titles_sql_fixture.gz")

	file, err := os.Create(fPath)
	require.NoError(t, err)
	defer file.Close()

	gzipWriter := gzip.NewWriter(file)
	defer gzipWriter.Close()

	_, err = gzipWriter.Write(asJSON)
	require.NoError(t, err)
}

// nolint: unused
func generateSoftwareTitleListOptionsCombinations(
	v reflect.Value,
	currentValues map[string]interface{},
	combinations *[]fleet.SoftwareTitleListOptions,
) {
	t := v.Type()
	if len(currentValues) == t.NumField() {
		opt := &fleet.SoftwareTitleListOptions{
			TeamID:              currentValues["TeamIDs"].(*uint),
			Platform:            currentValues["Platforms"].(string),
			VulnerableOnly:      currentValues["VulnerableOnly"].(bool),
			PackagesOnly:        currentValues["PackagesOnly"].(bool),
			SelfServiceOnly:     currentValues["SelfService"].(bool),
			AvailableForInstall: currentValues["AvailableForInstall"].(bool),
			MinimumCVSS:         currentValues["MinVCSScores"].(float64),
			MaximumCVSS:         currentValues["MaxVCSScores"].(float64),
			KnownExploit:        currentValues["KnownExploit"].(bool),
			ListOptions: fleet.ListOptions{
				MatchQuery: currentValues["Match"].(string),
			},
		}
		*combinations = append(*combinations, *opt)
		return
	}

	fieldIndex := len(currentValues)
	field := t.Field(fieldIndex)
	slice := v.Field(fieldIndex)

	for i := 0; i < slice.Len(); i++ {
		currentValues[field.Name] = slice.Index(i).Interface()
		generateSoftwareTitleListOptionsCombinations(v, currentValues, combinations)
	}
	delete(currentValues, field.Name)
}

func testListSoftwareTitlesAllTeamsWithAutomaticInstallersInNoTeam(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// Create a macOS software foobar installer on "No team".
	_, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:            "foobar",
		BundleIdentifier: "com.foo.bar",
		Source:           "apps",
		InstallScript:    "echo",
		Filename:         "foobar.pkg",
		TeamID:           ptr.Uint(0), // "No team"
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		UserID:           user1.ID,
		StorageID:        "abc123",
		Extension:        "pkg",
		AutomaticInstall: true,
	})
	require.NoError(t, err)

	// List titles for "No team" should return the software title.
	noTeamTitles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		TeamID: ptr.Uint(0),
	}, fleet.TeamFilter{
		User: &fleet.User{
			GlobalRole: ptr.String(fleet.RoleAdmin),
		},
	})
	require.NoError(t, err)
	require.Len(t, noTeamTitles, 1)

	// Simulate the host installing the software.
	host1 := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now())
	_, err = ds.UpdateHostSoftware(ctx, host1.ID, []fleet.Software{
		{
			Name:             "foobar",
			BundleIdentifier: "com.foo.bar",
			Version:          "v1.0.0",
			Source:           "apps",
		},
	})
	require.NoError(t, err)

	// Update hosts software title counts so that it shows up at the "All teams" view.
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	// List titles for "All teams" should return the one title without any installer associated to it.
	allTeamsTitles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		TeamID: nil,
	}, fleet.TeamFilter{
		User: &fleet.User{
			GlobalRole: ptr.String(fleet.RoleAdmin),
		},
	},
	)
	require.NoError(t, err)
	require.Len(t, allTeamsTitles, 1)
	require.Nil(t, allTeamsTitles[0].SoftwarePackage)
}

func testSoftwareTitlesPackagesOnly(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	host := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host.ID})))

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	software := []fleet.Software{
		{Name: "foo", Version: "1.0.0", Source: "deb_packages"},
		{Name: "bar", Version: "2.0.0", Source: "apps"},
		{Name: "baz", Version: "3.0.0", Source: "rpm_packages"},
	}
	_, err = ds.UpdateHostSoftware(ctx, host.ID, software)
	require.NoError(t, err)

	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "foo",
		Source:          "deb_packages",
		InstallScript:   "echo foo",
		Filename:        "foo.pkg",
		UserID:          user.ID,
		TeamID:          &team1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "bar",
		Source:          "apps",
		InstallScript:   "echo bar",
		Filename:        "bar.pkg",
		UserID:          user.ID,
		TeamID:          &team1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "fourth",
		Source:          "apps",
		InstallScript:   "echo fourth",
		Filename:        "fourth.pkg",
		UserID:          user.ID,
		TeamID:          ptr.Uint(0),
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	// Sync and reconcile
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	t.Run("packages_only=false no team_id", func(t *testing.T) {
		titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
			PackagesOnly: false,
		}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
		require.NoError(t, err)
		require.Len(t, titles, 3)
	})

	t.Run("packages_only=true no team_id", func(t *testing.T) {
		_, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
			PackagesOnly: true,
		}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
		require.Error(t, err)
		require.Contains(t, err.Error(), "packages_only can only be provided with fleet_id")
	})

	t.Run("packages_only=false with team_id", func(t *testing.T) {
		titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
			PackagesOnly: false,
			TeamID:       &team1.ID,
		}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
		require.NoError(t, err)
		require.Len(t, titles, 3)
	})

	t.Run("packages_only=true with team_id", func(t *testing.T) {
		titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
			PackagesOnly: true,
			TeamID:       &team1.ID,
		}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
		require.NoError(t, err)
		require.Len(t, titles, 2)
		for _, title := range titles {
			require.NotNil(t, title.SoftwarePackage)
		}
	})

	t.Run("packages_only=true with team_id=0", func(t *testing.T) {
		titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
			PackagesOnly: true,
			TeamID:       ptr.Uint(0),
		}, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
		require.NoError(t, err)
		require.Len(t, titles, 1)
		for _, title := range titles {
			require.NotNil(t, title.SoftwarePackage)
		}
	})
}

func testSoftwareTitleHostCount(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	host1 := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now())

	// Make software installers
	var installers [5]uint
	for i := range 5 {
		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "Team " + strconv.Itoa(i)})
		require.NoError(t, err)

		installers[i], _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{ //nolint:gosec // dismiss G602
			Title:            "foo",
			Source:           "apps",
			Version:          "1.0",
			InstallScript:    "echo",
			StorageID:        "storage",
			Filename:         "installer.pkg",
			BundleIdentifier: "com.foo.installer",
			UserID:           user1.ID,
			TeamID:           &tm.ID,
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)
		require.NotZero(t, installers[i]) //nolint:gosec // dismiss G602
	}

	// install software on host
	updateSw, err := fleet.SoftwareFromOsqueryRow("foo", "1.0", "apps", "", "", "", "", "com.foo.installer", "", "", "", "", "")
	require.NoError(t, err)

	hostInstall1, err := ds.InsertSoftwareInstallRequest(ctx, host1.ID, installers[0], fleet.HostSoftwareInstallOptions{}) //nolint:gosec // dismiss G602
	require.NoError(t, err)

	_, err = ds.SetHostSoftwareInstallResult(ctx, &fleet.HostSoftwareInstallResultPayload{
		HostID:                host1.ID,
		InstallUUID:           hostInstall1,
		InstallScriptExitCode: ptr.Int(0),
	}, nil)
	require.NoError(t, err)

	_, err = ds.applyChangesForNewSoftwareDB(ctx, host1.ID, []fleet.Software{*updateSw}, fleet.UpdateHostSoftwareOptions{})
	require.NoError(t, err)

	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	// test GetSoftwareTitleID
	globalTeamFilter := fleet.TeamFilter{User: user1, IncludeObserver: true}
	titles, count, _, err := ds.ListSoftwareTitles(
		context.Background(),
		fleet.SoftwareTitleListOptions{ListOptions: fleet.ListOptions{}, TeamID: nil},
		globalTeamFilter,
	)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	title, err := ds.SoftwareTitleByID(context.Background(), titles[0].ID, nil, globalTeamFilter)
	require.NoError(t, err)
	require.Len(t, title.Versions, 1)
	require.Equal(t, 5, title.SoftwareInstallersCount)
	require.Equal(t, uint(1), title.HostsCount)
	require.Equal(t, uint(1), title.VersionsCount)
	require.Equal(t, ptr.Uint(1), title.Versions[0].HostsCount)
}

// testSoftwareTitleNameForHostFilter verifies SoftwareTitleNameForHostFilter's
// live-join lookup and its team/tmFilter scoping.
func testSoftwareTitleNameForHostFilter(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	host1 := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now(), test.WithTeamID(team1.ID))

	testSw := fleet.Software{Name: "UniqueDSTitleApp", Version: "1.0", Source: "apps", BundleIdentifier: "com.unique.dstitleapp"}
	_, err = ds.UpdateHostSoftware(ctx, host1.ID, []fleet.Software{testSw})
	require.NoError(t, err)
	require.NoError(t, ds.LoadHostSoftware(ctx, host1, false))
	require.Len(t, host1.Software, 1)
	require.NotNil(t, host1.Software[0].TitleID)
	titleID := *host1.Software[0].TitleID

	// Scoped to team1 only: can't see team2 or "no team" hosts.
	team1ScopedUser := &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleObserver}}}
	team1Filter := fleet.TeamFilter{User: team1ScopedUser, IncludeObserver: true}

	globalAdminUser := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}
	globalAdminFilter := fleet.TeamFilter{User: globalAdminUser, IncludeObserver: true}

	// No SyncHostsSoftwareTitles call: this must find titles via a live
	// join, not the aggregate table sync populates.

	// In-scope team: found immediately, pre-sync.
	name, displayName, err := ds.SoftwareTitleNameForHostFilter(ctx, titleID, &team1.ID, team1Filter)
	require.NoError(t, err)
	assert.Equal(t, testSw.Name, name)
	assert.Empty(t, displayName)

	// A team's display_name override takes precedence over the title name.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return updateSoftwareTitleDisplayName(ctx, q, &team1.ID, titleID, "Team1 Custom Name")
	})
	name, displayName, err = ds.SoftwareTitleNameForHostFilter(ctx, titleID, &team1.ID, team1Filter)
	require.NoError(t, err)
	assert.Empty(t, name)
	assert.Equal(t, "Team1 Custom Name", displayName)

	// Out-of-scope team: NotFound, no data disclosed.
	_, _, err = ds.SoftwareTitleNameForHostFilter(ctx, titleID, &team2.ID, team1Filter)
	require.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))

	// Nonexistent title ID: NotFound.
	_, _, err = ds.SoftwareTitleNameForHostFilter(ctx, titleID+999999, &team1.ID, team1Filter)
	require.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))

	// "No team" (team_id=0).
	noTeamHost := test.NewHost(t, ds, "no-team-host", "", "no-team-hostkey", "no-team-hostuuid", time.Now())
	noTeamSw := fleet.Software{Name: "UniqueNoTeamTitleApp", Version: "1.0", Source: "apps", BundleIdentifier: "com.unique.noteamtitleapp"}
	_, err = ds.UpdateHostSoftware(ctx, noTeamHost.ID, []fleet.Software{noTeamSw})
	require.NoError(t, err)
	require.NoError(t, ds.LoadHostSoftware(ctx, noTeamHost, false))
	require.Len(t, noTeamHost.Software, 1)
	require.NotNil(t, noTeamHost.Software[0].TitleID)
	noTeamTitleID := *noTeamHost.Software[0].TitleID

	zero := uint(0)
	name, displayName, err = ds.SoftwareTitleNameForHostFilter(ctx, noTeamTitleID, &zero, team1Filter)
	require.NoError(t, err)
	assert.Equal(t, noTeamSw.Name, name)
	assert.Empty(t, displayName)

	// nil teamID: scoped to every team the caller can access, and ignores
	// team1's display_name override (set above) since no single team is in scope.
	name, displayName, err = ds.SoftwareTitleNameForHostFilter(ctx, titleID, nil, team1Filter)
	require.NoError(t, err)
	assert.Equal(t, testSw.Name, name)
	assert.Empty(t, displayName)

	// ...but not "no team", which this caller can't see.
	_, _, err = ds.SoftwareTitleNameForHostFilter(ctx, noTeamTitleID, nil, team1Filter)
	require.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))

	// A global admin can see "no team" too.
	name, displayName, err = ds.SoftwareTitleNameForHostFilter(ctx, noTeamTitleID, nil, globalAdminFilter)
	require.NoError(t, err)
	assert.Equal(t, noTeamSw.Name, name)
	assert.Empty(t, displayName)
}

// A nil fleet means "every fleet the caller can see". A title reachable only
// through an installer in another fleet has to stay NotFound, or the response
// tells the caller that software they can't reach exists.
func testSoftwareTitleByIDNoFleetScopedToVisibleFleets(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	visible, err := ds.NewTeam(ctx, &fleet.Team{Name: "visible fleet"})
	require.NoError(t, err)
	hidden, err := ds.NewTeam(ctx, &fleet.Team{Name: "hidden fleet"})
	require.NoError(t, err)

	author := test.NewUser(t, ds, "Author", "author@example.com", true)

	newInstallerTitle := func(name, filename, bundleID string, teamID *uint) uint {
		_, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			Title:            name,
			Source:           "apps",
			InstallScript:    "echo",
			Filename:         filename,
			BundleIdentifier: bundleID,
			TeamID:           teamID,
			UserID:           author.ID,
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)
		return titleID
	}

	// Neither title has hosts, so the installer join is the only thing that can
	// make the row exist.
	hiddenTitleID := newInstallerTitle("hidden app", "hidden.pkg", "com.example.hidden", &hidden.ID)
	visibleTitleID := newInstallerTitle("visible app", "visible.pkg", "com.example.visible", &visible.ID)

	scopedFilter := fleet.TeamFilter{
		User:            &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: visible.ID}, Role: fleet.RoleObserver}}},
		IncludeObserver: true,
	}
	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}

	_, err = ds.SoftwareTitleByID(ctx, hiddenTitleID, nil, scopedFilter)
	require.True(t, fleet.IsNotFound(err), "expected NotFound, got: %v", err)

	// Same answer when they name their own fleet, so the two can't be compared.
	_, err = ds.SoftwareTitleByID(ctx, hiddenTitleID, &visible.ID, scopedFilter)
	require.True(t, fleet.IsNotFound(err), "expected NotFound, got: %v", err)

	// Their own fleet's installer still resolves without naming a fleet.
	title, err := ds.SoftwareTitleByID(ctx, visibleTitleID, nil, scopedFilter)
	require.NoError(t, err)
	require.Equal(t, visibleTitleID, title.ID)

	// Global roles still match every fleet.
	title, err = ds.SoftwareTitleByID(ctx, hiddenTitleID, nil, adminFilter)
	require.NoError(t, err)
	require.Equal(t, hiddenTitleID, title.ID)
}

func testListSoftwareTitlesInHouseApps(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	host := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host.ID})))
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	test.CreateInsertGlobalVPPToken(t, ds)

	software := []fleet.Software{
		{Name: "foo", Version: "1.0.0", Source: "deb_packages"},
		{Name: "bar", Version: "2.0.0", Source: "apps"},
		{Name: "baz", Version: "3.0.0", Source: "rpm_packages"},
	}
	_, err = ds.UpdateHostSoftware(ctx, host.ID, software)
	require.NoError(t, err)

	// create a software package that matches foo
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "foo",
		Source:          "deb_packages",
		InstallScript:   "echo foo",
		Filename:        "foo.pkg",
		UserID:          user.ID,
		TeamID:          &team1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
		Platform:        string(fleet.MacOSPlatform),
	})
	require.NoError(t, err)

	// create a VPP app
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.IPadOSPlatform}},
	}, &team1.ID, nil)
	require.NoError(t, err)

	// create a couple in-house apps (they always create both ios and ipados entries)
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:            "in-house1",
		Filename:         "in-house1.ipa",
		StorageID:        "in-house1-storage-id",
		BundleIdentifier: "in-house1",
		Extension:        "ipa",
		UserID:           user.ID,
		TeamID:           &team1.ID,
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:            "in-house2",
		Filename:         "in-house2.ipa",
		StorageID:        "in-house2-storage-id",
		BundleIdentifier: "in-house2",
		Extension:        "ipa",
		UserID:           user.ID,
		TeamID:           &team1.ID,
		SelfService:      true,
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	// Sync and reconcile
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	pluckNames := func(titles []fleet.SoftwareTitleListResult) []string {
		var out []string
		for _, t := range titles {
			out = append(out, t.Name)
		}
		return out
	}

	assertInstallers := func(t *testing.T, got []fleet.SoftwareTitleListResult, want []*fleet.SoftwarePackageOrApp) {
		require.Len(t, got, len(want))
		for i, sw := range got {
			switch {
			case want[i] == nil:
				require.Nil(t, sw.SoftwarePackage)
				require.Nil(t, sw.AppStoreApps)
			case want[i].AppStoreID != "":
				require.Nil(t, sw.SoftwarePackage)
				require.Len(t, sw.AppStoreApps, 1)
				require.Equal(t, want[i].AppStoreID, sw.AppStoreApps[0].AppStoreID)
				require.Equal(t, want[i].Platform, string(sw.AppStoreApps[0].Platform))
				require.Equal(t, *want[i].SelfService, sw.AppStoreApps[0].SelfService)
			default:
				require.Nil(t, sw.AppStoreApps)
				require.NotNil(t, sw.SoftwarePackage)
				require.Equal(t, want[i], sw.SoftwarePackage)
				// the package carries the same hash as the title, including for in-house apps
				require.Len(t, sw.Packages, 1)
				require.Equal(t, ptr.ValOrZero(sw.HashSHA256), sw.Packages[0].HashSHA256)
			}
		}
	}

	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}}

	cases := []struct {
		desc           string
		opts           fleet.SoftwareTitleListOptions
		wantCount      int
		wantNames      []string
		wantInstallers []*fleet.SoftwarePackageOrApp
	}{
		{
			desc: "all",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:              "name",
					OrderDirection:        fleet.OrderAscending,
					TestSecondaryOrderKey: "in_house_app_platform",
				},
				TeamID: &team1.ID,
			},
			wantCount: 8,
			wantNames: []string{"bar", "baz", "foo", "in-house1", "in-house1", "in-house2", "in-house2", "vpp1"},
			wantInstallers: []*fleet.SoftwarePackageOrApp{
				nil,
				nil,
				{Name: "foo.pkg", SelfService: new(false), PackageURL: new(""), InstallDuringSetup: new(false), Platform: string(fleet.MacOSPlatform)},
				{Name: "in-house1.ipa", SelfService: new(false), InstallDuringSetup: new(false), Platform: string(fleet.IOSPlatform)},
				{Name: "in-house1.ipa", SelfService: new(false), InstallDuringSetup: new(false), Platform: string(fleet.IPadOSPlatform)},
				{Name: "in-house2.ipa", SelfService: new(true), InstallDuringSetup: new(false), Platform: string(fleet.IOSPlatform)},
				{Name: "in-house2.ipa", SelfService: new(true), InstallDuringSetup: new(false), Platform: string(fleet.IPadOSPlatform)},
				{AppStoreID: "adam_vpp_app_1", Platform: string(fleet.IPadOSPlatform), SelfService: ptr.Bool(false), InstallDuringSetup: ptr.Bool(false)},
			},
		},
		{
			desc: "packages only",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:              "name",
					OrderDirection:        fleet.OrderAscending,
					TestSecondaryOrderKey: "in_house_app_platform",
				},
				TeamID:       &team1.ID,
				PackagesOnly: true, // should include in-house, not VPP
			},
			wantCount: 5,
			wantNames: []string{"foo", "in-house1", "in-house1", "in-house2", "in-house2"},
			wantInstallers: []*fleet.SoftwarePackageOrApp{
				{Name: "foo.pkg", SelfService: new(false), PackageURL: new(""), InstallDuringSetup: new(false), Platform: string(fleet.MacOSPlatform)},
				{Name: "in-house1.ipa", SelfService: new(false), InstallDuringSetup: new(false), Platform: string(fleet.IOSPlatform)},
				{Name: "in-house1.ipa", SelfService: new(false), InstallDuringSetup: new(false), Platform: string(fleet.IPadOSPlatform)},
				{Name: "in-house2.ipa", SelfService: new(true), InstallDuringSetup: new(false), Platform: string(fleet.IOSPlatform)},
				{Name: "in-house2.ipa", SelfService: new(true), InstallDuringSetup: new(false), Platform: string(fleet.IPadOSPlatform)},
			},
		},
		{
			desc: "available for install",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:              "name",
					OrderDirection:        fleet.OrderAscending,
					TestSecondaryOrderKey: "in_house_app_platform",
				},
				TeamID:              &team1.ID,
				AvailableForInstall: true,
			},
			wantCount: 6,
			wantNames: []string{"foo", "in-house1", "in-house1", "in-house2", "in-house2", "vpp1"},
			wantInstallers: []*fleet.SoftwarePackageOrApp{
				{Name: "foo.pkg", SelfService: new(false), PackageURL: new(""), InstallDuringSetup: new(false), Platform: string(fleet.MacOSPlatform)},
				{Name: "in-house1.ipa", SelfService: new(false), InstallDuringSetup: new(false), Platform: string(fleet.IOSPlatform)},
				{Name: "in-house1.ipa", SelfService: new(false), InstallDuringSetup: new(false), Platform: string(fleet.IPadOSPlatform)},
				{Name: "in-house2.ipa", SelfService: new(true), InstallDuringSetup: new(false), Platform: string(fleet.IOSPlatform)},
				{Name: "in-house2.ipa", SelfService: new(true), InstallDuringSetup: new(false), Platform: string(fleet.IPadOSPlatform)},
				{AppStoreID: "adam_vpp_app_1", Platform: string(fleet.IPadOSPlatform), SelfService: ptr.Bool(false), InstallDuringSetup: ptr.Bool(false)},
			},
		},
		{
			desc: "self-service only",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:              "name",
					OrderDirection:        fleet.OrderAscending,
					TestSecondaryOrderKey: "in_house_app_platform",
				},
				TeamID:          &team1.ID,
				SelfServiceOnly: true,
			},
			wantCount: 2,
			wantNames: []string{"in-house2", "in-house2"},
			wantInstallers: []*fleet.SoftwarePackageOrApp{
				{Name: "in-house2.ipa", SelfService: new(true), InstallDuringSetup: new(false), Platform: string(fleet.IOSPlatform)},
				{Name: "in-house2.ipa", SelfService: new(true), InstallDuringSetup: new(false), Platform: string(fleet.IPadOSPlatform)},
			},
		},
		{
			desc: "macos only",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:              "name",
					OrderDirection:        fleet.OrderAscending,
					TestSecondaryOrderKey: "in_house_app_platform",
				},
				TeamID:   &team1.ID,
				Platform: "macos",
			},
			wantCount: 1,
			wantNames: []string{"foo"},
			wantInstallers: []*fleet.SoftwarePackageOrApp{
				{Name: "foo.pkg", SelfService: new(false), PackageURL: new(""), InstallDuringSetup: new(false), Platform: string(fleet.MacOSPlatform)},
			},
		},
		{
			desc: "iOS only",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:              "name",
					OrderDirection:        fleet.OrderAscending,
					TestSecondaryOrderKey: "in_house_app_platform",
				},
				TeamID:   &team1.ID,
				Platform: "ios",
			},
			wantCount: 2,
			wantNames: []string{"in-house1", "in-house2"},
			wantInstallers: []*fleet.SoftwarePackageOrApp{
				{Name: "in-house1.ipa", SelfService: new(false), InstallDuringSetup: new(false), Platform: string(fleet.IOSPlatform)},
				{Name: "in-house2.ipa", SelfService: new(true), InstallDuringSetup: new(false), Platform: string(fleet.IOSPlatform)},
			},
		},
		{
			desc: "iOS and IPadOS",
			opts: fleet.SoftwareTitleListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:              "name",
					OrderDirection:        fleet.OrderAscending,
					TestSecondaryOrderKey: "in_house_app_platform",
				},
				TeamID:   &team1.ID,
				Platform: "ios,ipados",
			},
			wantCount: 5,
			wantNames: []string{"in-house1", "in-house1", "in-house2", "in-house2", "vpp1"},
			wantInstallers: []*fleet.SoftwarePackageOrApp{
				{Name: "in-house1.ipa", SelfService: new(false), InstallDuringSetup: new(false), Platform: string(fleet.IOSPlatform)},
				{Name: "in-house1.ipa", SelfService: new(false), InstallDuringSetup: new(false), Platform: string(fleet.IPadOSPlatform)},
				{Name: "in-house2.ipa", SelfService: new(true), InstallDuringSetup: new(false), Platform: string(fleet.IOSPlatform)},
				{Name: "in-house2.ipa", SelfService: new(true), InstallDuringSetup: new(false), Platform: string(fleet.IPadOSPlatform)},
				{AppStoreID: "adam_vpp_app_1", Platform: string(fleet.IPadOSPlatform), SelfService: ptr.Bool(false), InstallDuringSetup: ptr.Bool(false)},
			},
		},
	}
	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			titles, counts, _, err := ds.ListSoftwareTitles(ctx, c.opts, adminFilter)
			require.NoError(t, err)
			require.Equal(t, c.wantCount, counts)

			require.Equal(t, c.wantNames, pluckNames(titles))
			assertInstallers(t, titles, c.wantInstallers)
		})
	}
}

func testListSoftwareTitlesByPlatform(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	host := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host.ID})))
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	test.CreateInsertGlobalVPPToken(t, ds)

	software := []fleet.Software{
		{Name: "foo", Version: "1.0.0", Source: "apps"},
		{Name: "bar", Version: "2.0.0", Source: "deb_packages"},
		{Name: "baz", Version: "3.0.0", Source: "rpm_packages"},
	}
	_, err = ds.UpdateHostSoftware(ctx, host.ID, software)
	require.NoError(t, err)

	// create a software package that matches foo
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "foo",
		Source:          "apps",
		InstallScript:   "echo foo",
		Filename:        "foo.pkg",
		UserID:          user.ID,
		TeamID:          &team1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
		Platform:        string(fleet.MacOSPlatform),
	})
	require.NoError(t, err)

	// Sync and reconcile
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}}

	opts := fleet.SoftwareTitleListOptions{}

	// no filter, all titles
	titles, counts, _, err := ds.ListSoftwareTitles(ctx, opts, adminFilter)
	require.NoError(t, err)
	require.Equal(t, len(software), counts)
	require.Len(t, titles, len(software))

	// errs with platform without team_id
	opts.Platform = "darwin"
	_, _, _, err = ds.ListSoftwareTitles(ctx, opts, adminFilter)
	require.Error(t, err)
	require.Contains(t, err.Error(), fleet.FilterTitlesByPlatformNeedsTeamIdErrMsg)

	// okay with team 1, just 1 res
	opts.TeamID = &team1.ID
	titles, counts, _, err = ds.ListSoftwareTitles(ctx, opts, adminFilter)
	require.NoError(t, err)
	// should only contain installable software
	require.Equal(t, counts, 1)
	require.Len(t, titles, 1)
	require.Equal(t, titles[0].Name, "foo")

	// okay with team 2, no results
	opts.TeamID = &team2.ID
	titles, counts, _, err = ds.ListSoftwareTitles(ctx, opts, adminFilter)
	require.NoError(t, err)
	require.Equal(t, counts, 0)
	require.Len(t, titles, 0)

	// okay with team 1, no windows sw
	opts.TeamID = &team1.ID
	opts.Platform = "windows"
	titles, counts, _, err = ds.ListSoftwareTitles(ctx, opts, adminFilter)
	require.NoError(t, err)
	require.Zero(t, counts)
	require.Empty(t, titles)
}

func testUpdateAutoUpdateConfig(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	teamID := ptr.Uint(team1.ID)

	test.CreateInsertGlobalVPPToken(t, ds)

	// Create two VPP apps for iPadOS on the team.
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.IPadOSPlatform}},
	}, teamID, nil)
	require.NoError(t, err)
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.app.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_2", Platform: fleet.IPadOSPlatform}},
	}, teamID, nil)
	require.NoError(t, err)
	// Create one VPP app for iOS on the team.
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp3", BundleIdentifier: "com.app.vpp3",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_3", Platform: fleet.IOSPlatform}},
	}, teamID, nil)
	require.NoError(t, err)

	titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		TeamID: teamID,
	}, fleet.TeamFilter{
		User: &fleet.User{
			GlobalRole: ptr.String(fleet.RoleAdmin),
		},
	})
	require.NoError(t, err)
	require.Len(t, titles, 3)
	assertSortedByHostsCountThenID(t, titles, true)

	// Look up title IDs by name (the optimized path sorts by ID, not name).
	titleID := titleByName(titles, "vpp1").ID
	title2ID := titleByName(titles, "vpp2").ID
	title3ID := titleByName(titles, "vpp3").ID
	require.NotZero(t, titleID)
	require.NotZero(t, title2ID)
	require.NotZero(t, title3ID)

	// Get the software title.
	titleResult, err := ds.SoftwareTitleByID(ctx, titleID, teamID, fleet.TeamFilter{
		User: &fleet.User{
			GlobalRole: ptr.String(fleet.RoleAdmin),
		},
	})
	require.NoError(t, err)

	// Verify that it's the VPP app and that auto-update fields are not set.
	require.Nil(t, titleResult.AutoUpdateEnabled)
	require.Nil(t, titleResult.AutoUpdateStartTime)
	require.Nil(t, titleResult.AutoUpdateEndTime)

	// Enable auto-update.
	startTime := "02:00"
	endTime := "04:00"
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		AdamID:              "adam_vpp_app_1",
		Platform:            fleet.IPadOSPlatform,
		AutoUpdateEnabled:   new(true),
		AutoUpdateStartTime: new(startTime),
		AutoUpdateEndTime:   new(endTime),
	}, teamID, nil)
	require.NoError(t, err)

	titleResult, err = ds.SoftwareTitleByID(ctx, titleID, teamID, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.True(t, *titleResult.AutoUpdateEnabled)
	require.NotNil(t, titleResult.AutoUpdateStartTime)
	require.Equal(t, startTime, *titleResult.AutoUpdateStartTime)
	require.NotNil(t, titleResult.AutoUpdateEndTime)
	require.Equal(t, endTime, *titleResult.AutoUpdateEndTime)

	// ListSoftwareTitles must populate the same fields via its JOIN.
	listTitles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		TeamID: teamID,
	}, fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})
	require.NoError(t, err)
	listed := titleByName(listTitles, "vpp1")
	require.NotNil(t, listed.AutoUpdateEnabled)
	require.True(t, *listed.AutoUpdateEnabled)
	require.NotNil(t, listed.AutoUpdateStartTime)
	require.Equal(t, startTime, *listed.AutoUpdateStartTime)
	require.NotNil(t, listed.AutoUpdateEndTime)
	require.Equal(t, endTime, *listed.AutoUpdateEndTime)
	// A title with no schedule should marshal all three as nil. NotZero
	// guards against titleByName returning a zero-value struct on rename.
	unscheduled := titleByName(listTitles, "vpp3")
	require.NotZero(t, unscheduled.ID, "vpp3 fixture must be present in list results")
	require.Nil(t, unscheduled.AutoUpdateEnabled)
	require.Nil(t, unscheduled.AutoUpdateStartTime)
	require.Nil(t, unscheduled.AutoUpdateEndTime)

	// Non-hosts_count order forces the templated fallback query, which has
	// its own copy of the JOIN.
	listTitlesByName, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		TeamID:      teamID,
		ListOptions: fleet.ListOptions{OrderKey: "name"},
	}, fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})
	require.NoError(t, err)
	listedByName := titleByName(listTitlesByName, "vpp1")
	require.NotZero(t, listedByName.ID, "vpp1 fixture must be present in name-ordered results")
	require.NotNil(t, listedByName.AutoUpdateEnabled)
	require.True(t, *listedByName.AutoUpdateEnabled)
	require.NotNil(t, listedByName.AutoUpdateStartTime)
	require.Equal(t, startTime, *listedByName.AutoUpdateStartTime)
	require.NotNil(t, listedByName.AutoUpdateEndTime)
	require.Equal(t, endTime, *listedByName.AutoUpdateEndTime)

	// Save a disabled auto-update schedule for the other VPP app, the window is not stored for a disabled schedule so the app should not be listed.
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.app.vpp2",
		AdamID:              "adam_vpp_app_2",
		Platform:            fleet.IPadOSPlatform,
		AutoUpdateEnabled:   new(false),
		AutoUpdateStartTime: new(startTime),
		AutoUpdateEndTime:   new(endTime),
	}, teamID, nil)
	require.NoError(t, err)

	// List the iPadOS schedules, only the enabled app should be returned.
	schedules, err := ds.ListSoftwareAutoUpdateSchedules(ctx, *teamID, "ipados_apps")
	require.NoError(t, err)
	require.Len(t, schedules, 1)
	require.Equal(t, titleID, schedules[0].TitleID)
	require.Equal(t, team1.ID, schedules[0].TeamID)
	require.True(t, *schedules[0].AutoUpdateEnabled)
	require.Equal(t, startTime, *schedules[0].AutoUpdateStartTime)
	require.Equal(t, endTime, *schedules[0].AutoUpdateEndTime)

	// Filter by enabled only.
	schedules, err = ds.ListSoftwareAutoUpdateSchedules(ctx, *teamID, "ipados_apps", fleet.SoftwareAutoUpdateScheduleFilter{
		Enabled: ptr.Bool(true),
	})
	require.NoError(t, err)
	require.Len(t, schedules, 1)
	require.Equal(t, titleID, schedules[0].TitleID)

	// Filter by disabled only, the disabled app with no window should not be returned.
	schedules, err = ds.ListSoftwareAutoUpdateSchedules(ctx, *teamID, "ipados_apps", fleet.SoftwareAutoUpdateScheduleFilter{
		Enabled: ptr.Bool(false),
	})
	require.NoError(t, err)
	require.Empty(t, schedules)

	// Disable auto-update.
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		AdamID:            "adam_vpp_app_1",
		Platform:          fleet.IPadOSPlatform,
		AutoUpdateEnabled: new(false),
	}, teamID, nil)
	require.NoError(t, err)

	titleResult, err = ds.SoftwareTitleByID(ctx, titleID, teamID, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})
	require.NoError(t, err)
	require.False(t, *titleResult.AutoUpdateEnabled)
	// Note that the times should not have changed.
	require.NotNil(t, titleResult.AutoUpdateStartTime)
	require.Equal(t, startTime, *titleResult.AutoUpdateStartTime)
	require.NotNil(t, titleResult.AutoUpdateEndTime)
	require.Equal(t, endTime, *titleResult.AutoUpdateEndTime)

	// Filter by enabled only.
	schedules, err = ds.ListSoftwareAutoUpdateSchedules(ctx, *teamID, "ipados_apps", fleet.SoftwareAutoUpdateScheduleFilter{
		Enabled: ptr.Bool(true),
	})
	require.NoError(t, err)
	require.Len(t, schedules, 0)

	// Enable auto-update back for the iPadOS app.
	startTime = "02:00"
	endTime = "04:00"
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		AdamID:              "adam_vpp_app_1",
		Platform:            fleet.IPadOSPlatform,
		AutoUpdateEnabled:   new(true),
		AutoUpdateStartTime: new(startTime),
		AutoUpdateEndTime:   new(endTime),
	}, teamID, nil)
	require.NoError(t, err)

	// Get scheduled updates for iOS, should return none.
	schedules, err = ds.ListSoftwareAutoUpdateSchedules(ctx, *teamID, "ios_apps", fleet.SoftwareAutoUpdateScheduleFilter{})
	require.NoError(t, err)
	require.Len(t, schedules, 0)

	// Enable auto-update for the iOS app.
	startTime = "00:00"
	endTime = "05:00"
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp3", BundleIdentifier: "com.app.vpp3",
		AdamID:              "adam_vpp_app_3",
		Platform:            fleet.IOSPlatform,
		AutoUpdateEnabled:   new(true),
		AutoUpdateStartTime: new(startTime),
		AutoUpdateEndTime:   new(endTime),
	}, teamID, nil)
	require.NoError(t, err)

	// Should still get 1 for iPadOS.
	schedules, err = ds.ListSoftwareAutoUpdateSchedules(ctx, *teamID, "ipados_apps", fleet.SoftwareAutoUpdateScheduleFilter{
		Enabled: ptr.Bool(true),
	})
	require.NoError(t, err)
	require.Len(t, schedules, 1)
	require.Equal(t, titleID, schedules[0].TitleID)

	// Should get 1 for iOS.
	schedules, err = ds.ListSoftwareAutoUpdateSchedules(ctx, *teamID, "ios_apps", fleet.SoftwareAutoUpdateScheduleFilter{
		Enabled: ptr.Bool(true),
	})
	require.NoError(t, err)
	require.Len(t, schedules, 1)
	require.Equal(t, title3ID, schedules[0].TitleID)
}

func testGetFleetMaintainedVersionsOrder(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// maxCachedFMAVersions caps the cache at two per team and title.
	cases := []struct {
		name string
		// real versions from ee/maintained-apps/outputs, in the order they were published
		published []string
		// what the datastore must return, most recently downloaded first
		wantNewestFirst []string
	}{
		{
			// A version-string sort used to put 76 above 109 here.
			name:            "chrome four part build numbers",
			published:       []string{"151.0.7922.76", "151.0.7922.109"},
			wantNewestFirst: []string{"151.0.7922.109", "151.0.7922.76"},
		},
		{
			// iMazing really did publish 3.3.1.0 after 3.5.5.0. Fails if a version sort comes back.
			name:            "app published a lower version than before",
			published:       []string{"3.5.5.0", "3.3.1.0"},
			wantNewestFirst: []string{"3.3.1.0", "3.5.5.0"},
		},
	}

	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			app, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
				Name:             fmt.Sprintf("Maintained%d", i),
				Slug:             fmt.Sprintf("maintained%d", i),
				Platform:         "darwin",
				UniqueIdentifier: fmt.Sprintf("fleet.maintained%d", i),
			})
			require.NoError(t, err)

			tfr, err := fleet.NewTempFileReader(strings.NewReader("file contents"), t.TempDir)
			require.NoError(t, err)
			activeInstallerID, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
				Title:                fmt.Sprintf("testpkg%d", i),
				Source:               "apps",
				Platform:             "darwin",
				InstallScript:        "echo install",
				UninstallScript:      "echo uninstall",
				InstallerFile:        tfr,
				StorageID:            fmt.Sprintf("storage-%d-0", i),
				Filename:             fmt.Sprintf("test-%d-0.pkg", i),
				Version:              c.published[0],
				UserID:               user.ID,
				ValidatedLabels:      &fleet.LabelIdentsWithScope{},
				FleetMaintainedAppID: &app.ID,
			})
			require.NoError(t, err)

			// Cache the rest of the versions the way the auto-update cron does.
			for j, version := range c.published[1:] {
				_, err := ds.InsertFleetMaintainedAppVersion(ctx, activeInstallerID, &fleet.UploadSoftwareInstallerPayload{
					Version:         version,
					StorageID:       fmt.Sprintf("storage-%d-%d", i, j+1),
					Filename:        fmt.Sprintf("test-%d-%d.pkg", i, j+1),
					Extension:       "pkg",
					InstallScript:   "echo install",
					UninstallScript: "echo uninstall",
				})
				require.NoError(t, err)
			}

			fmaVersions, err := ds.GetFleetMaintainedVersionsByTitleID(ctx, nil, titleID)
			require.NoError(t, err)
			require.Equal(t, c.wantNewestFirst, versionStrings(fmaVersions))
		})
	}
}

func versionStrings(versions []fleet.FleetMaintainedVersion) []string {
	got := make([]string, 0, len(versions))
	for _, version := range versions {
		got = append(got, version.Version)
	}
	return got
}

func testMarkFleetMaintainedAppVersionCurrent(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	app, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
		Name: "Marked", Slug: "marked", Platform: "darwin", UniqueIdentifier: "fleet.marked",
	})
	require.NoError(t, err)

	tfr, err := fleet.NewTempFileReader(strings.NewReader("file contents"), t.TempDir)
	require.NoError(t, err)
	olderID, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title: "Marked", Source: "apps", Platform: "darwin",
		InstallScript: "echo install", UninstallScript: "echo uninstall",
		InstallerFile: tfr, StorageID: "marked-storage-1", Filename: "marked-1.pkg", Version: "1.0",
		UserID: user.ID, ValidatedLabels: &fleet.LabelIdentsWithScope{}, FleetMaintainedAppID: &app.ID,
	})
	require.NoError(t, err)
	newerID, err := ds.InsertFleetMaintainedAppVersion(ctx, olderID, &fleet.UploadSoftwareInstallerPayload{
		Version: "1.1", StorageID: "marked-storage-2", Filename: "marked-2.pkg", Extension: "pkg",
		InstallScript: "echo install", UninstallScript: "echo uninstall",
	})
	require.NoError(t, err)

	uploadedAt := func(installerID uint) time.Time {
		var at time.Time
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &at, `SELECT uploaded_at FROM software_installers WHERE id = ?`, installerID)
		})
		return at
	}

	require.NoError(t, ds.MarkFleetMaintainedAppVersionCurrent(ctx, olderID))
	require.True(t, uploadedAt(olderID).After(uploadedAt(newerID)))

	versions, err := ds.GetFleetMaintainedVersionsByTitleID(ctx, nil, titleID)
	require.NoError(t, err)
	require.Equal(t, []string{"1.0", "1.1"}, versionStrings(versions))

	// Rows tied on the microsecond are ordered by id, so the lower-id row still has to be
	// markable or it could never become current.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE software_installers SET uploaded_at = '2026-01-01 00:00:00.123456' WHERE id IN (?, ?)`,
			olderID, newerID)
		return err
	})
	versions, err = ds.GetFleetMaintainedVersionsByTitleID(ctx, nil, titleID)
	require.NoError(t, err)
	require.Equal(t, []string{"1.1", "1.0"}, versionStrings(versions), "the higher id wins a tie")

	require.NoError(t, ds.MarkFleetMaintainedAppVersionCurrent(ctx, olderID))
	versions, err = ds.GetFleetMaintainedVersionsByTitleID(ctx, nil, titleID)
	require.NoError(t, err)
	require.Equal(t, []string{"1.0", "1.1"}, versionStrings(versions))
}

func testListSoftwareTitlesTypeFilter(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	host1 := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now())
	host2 := test.NewHost(t, ds, "host2", "", "host2key", "host2uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm.ID, []uint{host1.ID, host2.ID})))

	sw1 := []fleet.Software{
		{Name: "Slack", Version: "1.0", Source: "apps", BundleIdentifier: "com.slack"},
		{Name: "Zoom", Version: "1.0", Source: "apps", BundleIdentifier: "com.zoom"},
		{Name: "brave ext", Version: "1.0", Source: "chrome_extensions", ExtensionFor: "brave"},
		{Name: "edge ext", Version: "1.0", Source: "chrome_extensions", ExtensionFor: "edge"},
		{Name: "chrome ext", Version: "1.0", Source: "chrome_extensions", ExtensionFor: "chrome"},
		{Name: "cursor ext", Version: "1.0", Source: "vscode_extensions", ExtensionFor: "cursor"},
		{Name: "vscode ext", Version: "1.0", Source: "vscode_extensions", ExtensionFor: "vscode"},
		{Name: "curl", Version: "1.0", Source: "deb_packages"},
	}
	sw2 := []fleet.Software{
		{Name: "Slack", Version: "1.0", Source: "apps", BundleIdentifier: "com.slack"},
		{Name: "brave ext", Version: "1.0", Source: "chrome_extensions", ExtensionFor: "brave"},
	}
	res, err := ds.UpdateHostSoftware(ctx, host1.ID, sw1)
	require.NoError(t, err)
	_, err = ds.UpdateHostSoftware(ctx, host2.ID, sw2)
	require.NoError(t, err)
	softwareIDs := make(map[string]uint, len(res.Inserted))
	for _, s := range res.Inserted {
		softwareIDs[s.Name] = s.ID
	}
	for _, name := range []string{"Slack", "brave ext"} {
		_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{
			SoftwareID: softwareIDs[name], CVE: "CVE-2024-0001",
		}, fleet.NVDSource)
		require.NoError(t, err)
	}

	user := test.NewUser(t, ds, "user1", "user1@example.com", true)
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "setup script",
		Source:          "sh_packages",
		InstallScript:   "echo",
		Filename:        "setup.sh",
		Extension:       "sh",
		Platform:        "linux",
		TeamID:          &tm.ID,
		UserID:          user.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	tmFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}

	// listAll lists every page with a small page size and asserts the reported count and
	// has_next_results match the filtered list.
	listAll := func(t *testing.T, opts fleet.SoftwareTitleListOptions) []string {
		t.Helper()
		opts.ListOptions.IncludeMetadata = true
		opts.ListOptions.PerPage = 2

		var names []string
		var totalCount int
		for page := uint(0); ; page++ {
			opts.ListOptions.Page = page
			titles, count, meta, err := ds.ListSoftwareTitles(ctx, opts, tmFilter)
			require.NoError(t, err)
			if page == 0 {
				totalCount = count
			}
			require.Equal(t, totalCount, count)
			for _, title := range titles {
				names = append(names, title.Name)
			}
			require.NotNil(t, meta)
			if !meta.HasNextResults {
				break
			}
			require.Len(t, titles, 2)
		}
		require.Len(t, names, totalCount)
		return names
	}

	allTitles := []string{"Slack", "Zoom", "brave ext", "edge ext", "chrome ext", "cursor ext", "vscode ext", "curl"}
	cases := []struct {
		name         string
		source       string
		extensionFor string
		vulnerable   bool
		query        string
		noTeam       []string
		team         []string
	}{
		{
			name:   "no filter",
			noTeam: allTitles,
			team:   append(slices.Clone(allTitles), "setup script"),
		},
		{
			name:   "single source",
			source: "vscode_extensions",
			noTeam: []string{"cursor ext", "vscode ext"},
			team:   []string{"cursor ext", "vscode ext"},
		},
		{
			name:         "extension_for narrows only its own source",
			source:       "chrome_extensions,vscode_extensions,deb_packages",
			extensionFor: "chrome,cursor",
			noTeam:       []string{"chrome ext", "cursor ext", "curl"},
			team:         []string{"chrome ext", "cursor ext", "curl"},
		},
		{
			name:   "installer-only source",
			source: "sh_packages",
			noTeam: nil,
			team:   []string{"setup script"},
		},
		{
			// Slack is vulnerable too, but outside the filter.
			name:       "with vulnerable",
			source:     "chrome_extensions",
			vulnerable: true,
			noTeam:     []string{"brave ext"},
			team:       []string{"brave ext"},
		},
		{
			name:         "with search",
			source:       "chrome_extensions,vscode_extensions",
			extensionFor: "brave,edge,cursor",
			query:        "e ext",
			noTeam:       []string{"brave ext", "edge ext"},
			team:         []string{"brave ext", "edge ext"},
		},
	}
	for _, c := range cases {
		filter, err := fleet.ParseSoftwareTypeFilter(c.source, c.extensionFor)
		require.NoError(t, err)
		for _, teamID := range []*uint{nil, &tm.ID} {
			want := c.noTeam
			if teamID != nil {
				want = c.team
			}
			for _, orderKey := range []string{"hosts_count", "name"} {
				t.Run(fmt.Sprintf("%s team=%v order=%s", c.name, teamID != nil, orderKey), func(t *testing.T) {
					opts := fleet.SoftwareTitleListOptions{
						ListOptions:    fleet.ListOptions{OrderKey: orderKey, MatchQuery: c.query},
						TeamID:         teamID,
						VulnerableOnly: c.vulnerable,
						TypeFilter:     filter,
					}
					if orderKey == "hosts_count" && !c.vulnerable && c.query == "" {
						require.True(t, canUseOptimizedListTitlesQuery(opts))
					}
					got := listAll(t, opts)
					require.ElementsMatch(t, want, got)
				})
			}
		}
	}

	// Filters that only apply with a fleet selected.
	for _, c := range []struct {
		name   string
		source string
		opts   fleet.SoftwareTitleListOptions
		want   []string
	}{
		{name: "available for install", source: "sh_packages", opts: fleet.SoftwareTitleListOptions{AvailableForInstall: true}, want: []string{"setup script"}},
		{name: "available for install excludes other sources", source: "apps", opts: fleet.SoftwareTitleListOptions{AvailableForInstall: true}},
		{name: "packages only", source: "vscode_extensions", opts: fleet.SoftwareTitleListOptions{PackagesOnly: true}},
		{name: "platform", source: "sh_packages", opts: fleet.SoftwareTitleListOptions{Platform: "linux"}, want: []string{"setup script"}},
		{name: "platform excludes other sources", source: "apps", opts: fleet.SoftwareTitleListOptions{Platform: "linux"}},
	} {
		t.Run("team "+c.name, func(t *testing.T) {
			filter, err := fleet.ParseSoftwareTypeFilter(c.source, "")
			require.NoError(t, err)
			opts := c.opts
			opts.TeamID = &tm.ID
			opts.TypeFilter = filter
			require.ElementsMatch(t, c.want, listAll(t, opts))
		})
	}
}

func testListSoftwareTitlesAIToolFilter(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	teamHost := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now())
	noTeamHost := test.NewHost(t, ds, "host2", "", "host2key", "host2uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm.ID, []uint{teamHost.ID})))

	res, err := ds.UpdateHostSoftware(ctx, teamHost.ID, []fleet.Software{
		{Name: "Claude", Version: "1.0", Source: "apps", BundleIdentifier: "com.anthropic.claude", AITool: new(true)},
		{Name: "Slack", Version: "1.0", Source: "apps", BundleIdentifier: "com.slack"},
		{Name: "codex", Version: "1.0", Source: "ai_clis", AITool: new(true)},
	})
	require.NoError(t, err)
	// The second codex version isn't flagged; the title still is.
	_, err = ds.UpdateHostSoftware(ctx, noTeamHost.ID, []fleet.Software{
		{Name: "Slack", Version: "1.0", Source: "apps", BundleIdentifier: "com.slack"},
		{Name: "github", Version: "", Source: "mcp_servers", AITool: new(true)},
		{Name: "codex", Version: "2.0", Source: "ai_clis"},
	})
	require.NoError(t, err)
	for _, s := range res.Inserted {
		if s.Name == "Claude" || s.Name == "Slack" {
			_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{SoftwareID: s.ID, CVE: "CVE-2024-0001"}, fleet.NVDSource)
			require.NoError(t, err)
		}
	}

	user := test.NewUser(t, ds, "user1", "user1@example.com", true)
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "setup script",
		Source:          "sh_packages",
		InstallScript:   "echo",
		Filename:        "setup.sh",
		Extension:       "sh",
		Platform:        "linux",
		TeamID:          &tm.ID,
		UserID:          user.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	tmFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}

	// listAll lists every page with a small page size, asserts the reported count matches the list
	// and returns each title's ai_tool by name.
	listAll := func(t *testing.T, opts fleet.SoftwareTitleListOptions) map[string]bool {
		t.Helper()
		opts.ListOptions.IncludeMetadata = true
		opts.ListOptions.PerPage = 2

		got := make(map[string]bool)
		var totalCount int
		for page := uint(0); ; page++ {
			opts.ListOptions.Page = page
			titles, count, meta, err := ds.ListSoftwareTitles(ctx, opts, tmFilter)
			require.NoError(t, err)
			if page == 0 {
				totalCount = count
			}
			require.Equal(t, totalCount, count)
			for _, title := range titles {
				require.NotContains(t, got, title.Name)
				require.NotNil(t, title.AITool, title.Name)
				got[title.Name] = *title.AITool
			}
			require.NotNil(t, meta)
			if !meta.HasNextResults {
				break
			}
			require.Len(t, titles, 2)
		}
		require.Len(t, got, totalCount)
		return got
	}

	for _, teamID := range []*uint{nil, &tm.ID} {
		t.Run(fmt.Sprintf("ai_tool field team=%v", teamID != nil), func(t *testing.T) {
			want := map[string]bool{"Claude": true, "Slack": false, "codex": true}
			if teamID == nil {
				want["github"] = true
			} else {
				want["setup script"] = false
			}
			require.Equal(t, want, listAll(t, fleet.SoftwareTitleListOptions{TeamID: teamID}))
		})
	}

	cases := []struct {
		name       string
		source     string
		vulnerable bool
		query      string
		noTeam     []string
		team       []string
	}{
		{name: "ai_tool", noTeam: []string{"Claude", "codex", "github"}, team: []string{"Claude", "codex"}},
		{name: "with source", source: "apps", noTeam: []string{"Claude"}, team: []string{"Claude"}},
		{name: "with AI source", source: "mcp_servers", noTeam: []string{"github"}, team: nil},
		{name: "with vulnerable", vulnerable: true, noTeam: []string{"Claude"}, team: []string{"Claude"}},
		{name: "with search", query: "c", noTeam: []string{"Claude", "codex"}, team: []string{"Claude", "codex"}},
	}
	for _, c := range cases {
		filter, err := fleet.ParseSoftwareTypeFilter(c.source, "")
		require.NoError(t, err)
		for _, teamID := range []*uint{nil, &tm.ID} {
			want := c.noTeam
			if teamID != nil {
				want = c.team
			}
			for _, orderKey := range []string{"hosts_count", "name"} {
				t.Run(fmt.Sprintf("%s team=%v order=%s", c.name, teamID != nil, orderKey), func(t *testing.T) {
					opts := fleet.SoftwareTitleListOptions{
						ListOptions:    fleet.ListOptions{OrderKey: orderKey, MatchQuery: c.query},
						TeamID:         teamID,
						VulnerableOnly: c.vulnerable,
						TypeFilter:     filter,
						AITool:         true,
					}
					if orderKey == "hosts_count" && !c.vulnerable && c.query == "" {
						require.True(t, canUseOptimizedListTitlesQuery(opts))
					}
					got := listAll(t, opts)
					require.ElementsMatch(t, want, slices.Collect(maps.Keys(got)))
					for name, aiTool := range got {
						require.True(t, aiTool, name)
					}
				})
			}
		}
	}

	t.Run("by id", func(t *testing.T) {
		titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &tm.ID}, tmFilter)
		require.NoError(t, err)
		require.NotEmpty(t, titles)
		for _, listed := range titles {
			title, err := ds.SoftwareTitleByID(ctx, listed.ID, &tm.ID, tmFilter)
			require.NoError(t, err)
			require.NotNil(t, title.AITool, listed.Name)
			require.Equal(t, *listed.AITool, *title.AITool, listed.Name)
		}
	})
}

func testSoftwareTitleVendor(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	globalFilter := fleet.TeamFilter{User: test.UserAdmin, IncludeObserver: true}

	oldVersion := fleet.Software{Name: "Acme App", Version: "1.0", Source: "programs", Vendor: "Acme Old"}
	newVersion := fleet.Software{Name: "Acme App", Version: "2.0", Source: "programs", Vendor: "Acme New"}
	noVendor := fleet.Software{Name: "No Vendor", Version: "1.0", Source: "programs"}

	newHost := func(name string, teamID uint, sw ...fleet.Software) *fleet.Host {
		h := test.NewHost(t, ds, name, "", name+"key", name+"uuid", time.Now(), test.WithPlatform("windows"))
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&teamID, []uint{h.ID})))
		_, err := ds.UpdateHostSoftware(ctx, h.ID, sw)
		require.NoError(t, err)
		return h
	}
	// team1: two hosts on 1.0. team2: three hosts on 2.0. Globally 2.0 has the most hosts.
	h1 := newHost("h1", team1.ID, oldVersion, noVendor)
	newHost("h2", team1.ID, oldVersion)
	h3 := newHost("h3", team2.ID, newVersion)
	newHost("h4", team2.ID, newVersion)
	newHost("h5", team2.ID, newVersion)

	// A title that's only available to install has no installed version, so no vendor.
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title:           "Installer Only",
		Source:          "programs",
		InstallScript:   "echo",
		Filename:        "installer.msi",
		Platform:        "windows",
		TeamID:          &team1.ID,
		UserID:          user.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	vendorsByTitle := func(teamID *uint, opts fleet.SoftwareTitleListOptions) map[string]string {
		opts.TeamID = teamID
		titles, _, _, err := ds.ListSoftwareTitles(ctx, opts, globalFilter)
		require.NoError(t, err)
		got := make(map[string]string, len(titles))
		for _, title := range titles {
			got[title.Name] = title.Vendor
			for _, v := range title.Versions {
				byID, err := ds.SoftwareTitleByID(ctx, title.ID, teamID, globalFilter)
				require.NoError(t, err)
				require.Equal(t, title.Vendor, byID.Vendor, "title %s, version %s", title.Name, v.Version)
			}
		}
		return got
	}

	// Both the optimized (hosts_count order) and the regular (name order) list queries.
	for _, opts := range []fleet.SoftwareTitleListOptions{
		{},
		{ListOptions: fleet.ListOptions{OrderKey: "name"}},
	} {
		require.Equal(t, map[string]string{"Acme App": "Acme New", "No Vendor": ""}, vendorsByTitle(nil, opts))
		require.Equal(t, map[string]string{"Acme App": "Acme Old", "No Vendor": "", "Installer Only": ""}, vendorsByTitle(&team1.ID, opts))
		require.Equal(t, map[string]string{"Acme App": "Acme New"}, vendorsByTitle(&team2.ID, opts))
	}

	// A host's software title gets the vendor of the version installed on that host.
	hostVendors := func(h *fleet.Host) map[string]string {
		h, err := ds.Host(ctx, h.ID)
		require.NoError(t, err)
		sw, _, err := ds.ListHostSoftware(ctx, h, fleet.HostSoftwareTitleListOptions{
			ListOptions:                fleet.ListOptions{PerPage: 20},
			IncludeAvailableForInstall: true,
		})
		require.NoError(t, err)
		got := make(map[string]string, len(sw))
		for _, s := range sw {
			got[s.Name] = s.Vendor
		}
		return got
	}
	require.Equal(t, map[string]string{"Acme App": "Acme Old", "No Vendor": "", "Installer Only": ""}, hostVendors(h1))
	require.Equal(t, map[string]string{"Acme App": "Acme New"}, hostVendors(h3))
}
