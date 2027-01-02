package mysql

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBatchHostnamesSmall(t *testing.T) {
	small := []string{"foo", "bar", "baz"}
	batched := batchHostnames(small)
	require.Equal(t, 1, len(batched))
	assert.Equal(t, small, batched[0])
}

func TestBatchHostnamesLarge(t *testing.T) {
	large := []string{}
	for i := range 110_000 {
		large = append(large, strconv.Itoa(i))
	}
	batched := batchHostnames(large)
	require.Equal(t, 8, len(batched))
	assert.Equal(t, large[:15_000], batched[0])
	assert.Equal(t, large[15_000:30_000], batched[1])
	assert.Equal(t, large[30_000:45_000], batched[2])
	assert.Equal(t, large[45_000:60_000], batched[3])
	assert.Equal(t, large[60_000:75_000], batched[4])
	assert.Equal(t, large[75_000:90_000], batched[5])
	assert.Equal(t, large[90_000:105_000], batched[6])
	assert.Equal(t, large[105_000:110_000], batched[7])
}

func TestLabels(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"AddAllHostsDeferred", func(t *testing.T, ds *Datastore) { testLabelsAddAllHosts(true, t, ds) }},
		{"AddAllHostsNotDeferred", func(t *testing.T, ds *Datastore) { testLabelsAddAllHosts(false, t, ds) }},
		{"Search", testLabelsSearch},
		{"ListHostsInLabel", testLabelsListHostsInLabel},
		{"ListHostsInLabelAndStatus", testLabelsListHostsInLabelAndStatus},
		{"ListHostsInLabelInaccessibleFleetSoftwareStatus", testLabelsListHostsInLabelInaccessibleFleetSoftwareStatus},
		{"ListHostsInLabelSoftwareStatusNoInstaller", testLabelsListHostsInLabelSoftwareStatusNoInstaller},
		{"ListHostsInLabelAndTeamFilterDeferred", func(t *testing.T, ds *Datastore) { testLabelsListHostsInLabelAndTeamFilter(true, t, ds) }},
		{"ListHostsInLabelAndTeamFilterNotDeferred", func(t *testing.T, ds *Datastore) { testLabelsListHostsInLabelAndTeamFilter(false, t, ds) }},
		{"BuiltIn", testLabelsBuiltIn},
		{"ChangeDetails", testLabelsChangeDetails},
		{"GetSpec", testLabelsGetSpec},
		{"ApplySpecsRoundtrip", testLabelsApplySpecsRoundtrip},
		{"SaveLabelMembership", testSaveLabelMembership},
		{"NewManualLabel", testNewManualLabel},
		{"IDsByName", testLabelsIDsByName},
		{"ByName", testLabelsByName},
		{"Save", testLabelsSave},
		{"QueriesForLinuxPlatformLabel", testLabelsQueriesForLinuxPlatformLabel},
		{"RecordNonExistentQueryLabelExecution", testLabelsRecordNonexistentQueryLabelExecution},
		{"RecordLabelQueryExecutionsReportsChanges", testRecordLabelQueryExecutionsReportsChanges},
		{"RecordLabelQueryExecutionsQueryErrorKeepsMembership", testRecordLabelQueryExecutionsQueryErrorKeepsMembership},
		{"DeleteLabel", testDeleteLabel},
		{"DeleteLabelMembership", testDeleteLabelMembership},
		{"CleanupOrphanedLabelMembership", testCleanupOrphanedLabelMembership},
		{"LabelsSummaryAndListTeamFiltering", testLabelsSummaryAndListTeamFiltering},
		{"ListHostsInLabelIssues", testListHostsInLabelIssues},
		{"ListHostsInLabelDiskEncryptionStatus", testListHostsInLabelDiskEncryptionStatus},
		{"HostMembershipForLabels", testHostMembershipForLabels},
		{"ListHostsInLabelOSSettings", testLabelsListHostsInLabelOSSettings},
		{"AddDeleteLabelsToFromHost", testAddDeleteLabelsToFromHost},
		{"ApplyLabelSpecSerialUUID", testApplyLabelSpecsForSerialUUID},
		{"ApplyLabelSpecsWithPlatformChange", testApplyLabelSpecsWithPlatformChange},
		{"UpdateLabelMembershipByHostCriteria", testUpdateLabelMembershipByHostCriteria},
		{"UpdateLabelMembershipByHostCriteriaIDP", testUpdateLabelMembershipByHostCriteriaIDP},
		{"UpdateLabelMembershipByHostCriteriaCustomHostVital", testUpdateLabelMembershipByHostCriteriaCustomHostVital},
		{"TeamLabels", testTeamLabels},
		{"UpdateLabelMembershipForTransferredHost", testUpdateLabelMembershipForTransferredHost},
		{"SetAsideLabels", testSetAsideLabels},
		{"ApplyLabelSpecsWithManualTeamLabels", testApplyLabelSpecsWithManualTeamLabels},
		{"ApplyLabelSpecsNamesAcrossFleets", testApplyLabelSpecsNamesAcrossFleets},
		{"LabelNamesSharedAcrossFleets", testLabelNamesSharedAcrossFleets},
		{"ApplyLabelSpecsCannotModifyBuiltInLabel", testApplyLabelSpecsCannotModifyBuiltInLabel},
		{"ApplyLabelSpecsManualNilHosts", testApplyLabelSpecsManualNilHosts},
		{"ApplyLabelSpecsIgnoresBlankHostIdentifiers", testApplyLabelSpecsIgnoresBlankHostIdentifiers},
		{"ListLabelsOrderKeys", testListLabelsOrderKeys},
		{"LabelMembershipHostIDs", testLabelMembershipHostIDs},
		{"GetSpecHostsTeamFiltered", testLabelsGetSpecHostsTeamFiltered},
		{"LabelHostIDsTeamFiltered", testLabelHostIDsTeamFiltered},
	}
	// call TruncateTables first to remove migration-created labels
	TruncateTables(t, ds)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func testLabelsAddAllHosts(deferred bool, t *testing.T, db *Datastore) {
	test.AddAllHostsLabel(t, db)
	hosts := []fleet.Host{}
	var host *fleet.Host
	var err error
	for i := 0; i < 10; i++ {
		host, err = db.EnrollOsquery(context.Background(),
			fleet.WithEnrollOsqueryHostID(fmt.Sprint(i)),
			fleet.WithEnrollOsqueryNodeKey(fmt.Sprint(i)),
		)
		require.Nil(t, err, "enrollment should succeed")
		hosts = append(hosts, *host)
	}
	require.NotNil(t, host)

	host.Platform = "darwin"
	err = db.UpdateHost(context.Background(), host)
	require.NoError(t, err)

	queries, err := db.LabelQueriesForHost(context.Background(), host)
	assert.Nil(t, err)
	assert.Len(t, queries, 0)

	labels, err := db.ListLabelsForHost(context.Background(), host.ID)
	assert.Nil(t, err)
	assert.Len(t, labels, 1) // all hosts only

	newLabels := []*fleet.LabelSpec{
		// Note these are intentionally out of order
		{
			Name:     "label3",
			Query:    "query3",
			Platform: "darwin",
		},
		{
			Name:  "label1",
			Query: "query1",
		},
		{
			Name:     "label2",
			Query:    "query2",
			Platform: "darwin",
		},
		{
			Name:     "label4",
			Query:    "query4",
			Platform: "darwin",
		},
	}
	err = db.ApplyLabelSpecs(context.Background(), newLabels)
	require.Nil(t, err)

	expectQueries := map[string]string{
		"2": "query3",
		"3": "query1",
		"4": "query2",
		"5": "query4",
	}

	host.Platform = "darwin"

	// Now queries should be returned
	queries, err = db.LabelQueriesForHost(context.Background(), host)
	assert.Nil(t, err)
	assert.Equal(t, expectQueries, queries)

	// No labels should match with no results yet
	labels, err = db.ListLabelsForHost(context.Background(), host.ID)
	assert.Nil(t, err)
	assert.Len(t, labels, 1)

	baseTime := time.Now()

	// Record a query execution
	err = db.RecordLabelQueryExecutions(context.Background(), host, map[uint]*bool{
		1: ptr.Bool(true), 2: ptr.Bool(false), 3: ptr.Bool(true), 4: ptr.Bool(false), 5: ptr.Bool(false),
	}, baseTime, deferred)
	assert.Nil(t, err)

	host, err = db.Host(context.Background(), host.ID)
	require.NoError(t, err)
	host.LabelUpdatedAt = baseTime

	// A new label targeting another platform should not affect the labels for
	// this host
	err = db.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{
		{
			Name:     "label5",
			Platform: "not-matching",
			Query:    "query5",
		},
	})
	require.NoError(t, err)
	queries, err = db.LabelQueriesForHost(context.Background(), host)
	assert.Nil(t, err)
	assert.Len(t, queries, 4)

	// If a new label is added, all labels should be returned
	err = db.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{
		{
			Name:     "label6",
			Platform: "",
			Query:    "query6",
		},
	})
	require.NoError(t, err)
	expectQueries["7"] = "query6"
	queries, err = db.LabelQueriesForHost(context.Background(), host)
	assert.Nil(t, err)
	assert.Len(t, queries, 5)

	// Only the 'All Hosts' label should apply for a host with no labels
	// executed.
	labels, err = db.ListLabelsForHost(context.Background(), hosts[0].ID)
	assert.Nil(t, err)
	assert.Len(t, labels, 1)
}

func testLabelsSearch(t *testing.T, db *Datastore) {
	specs := []*fleet.LabelSpec{
		{ID: 1, Name: "foo"},
		{ID: 2, Name: "bar"},
		{ID: 3, Name: "foo-bar"},
		{ID: 4, Name: "bar2"},
		{ID: 5, Name: "bar3"},
		{ID: 6, Name: "bar4"},
		{ID: 7, Name: "bar5"},
		{ID: 8, Name: "bar6"},
		{ID: 9, Name: "bar7"},
		{ID: 10, Name: "bar8"},
		{ID: 11, Name: "bar9"},
	}
	err := db.ApplyLabelSpecs(context.Background(), specs)
	require.Nil(t, err)

	// built-in labels are created by migrations; ApplyLabelSpecs refuses them, so create it here.
	allHosts, err := db.NewLabel(context.Background(), &fleet.Label{
		Name:      "All Hosts",
		LabelType: fleet.LabelTypeBuiltIn,
	})
	require.NoError(t, err)

	user := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}
	filter := fleet.TeamFilter{User: user}

	all, _, err := db.Label(context.Background(), allHosts.ID, filter)
	require.Nil(t, err)
	l3, _, err := db.Label(context.Background(), specs[2].ID, filter)
	require.Nil(t, err)

	// We once threw errors when the search query was empty. Verify that we
	// don't error.
	labels, err := db.SearchLabels(context.Background(), filter, "")
	require.Nil(t, err)
	assert.Len(t, labels, 12)
	assert.Contains(t, labels, &all.Label)

	labels, err = db.SearchLabels(context.Background(), filter, "foo")
	require.Nil(t, err)
	assert.Len(t, labels, 3)
	assert.Contains(t, labels, &all.Label)

	labels, err = db.SearchLabels(context.Background(), filter, "foo", all.ID, l3.ID)
	require.Nil(t, err)
	assert.Len(t, labels, 1)
	assert.Equal(t, "foo", labels[0].Name)

	labels, err = db.SearchLabels(context.Background(), filter, "xxx")
	require.Nil(t, err)
	assert.Len(t, labels, 1)
	assert.Contains(t, labels, &all.Label)

	// Test team filtering
	team1, err := db.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := db.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	// Create team labels
	team1Label, err := db.NewLabel(context.Background(), &fleet.Label{
		Name:                "team1-foo",
		Query:               "SELECT 1",
		TeamID:              &team1.ID,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
	})
	require.NoError(t, err)

	team2Label, err := db.NewLabel(context.Background(), &fleet.Label{
		Name:                "team2-foo",
		Query:               "SELECT 2",
		TeamID:              &team2.ID,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
	})
	require.NoError(t, err)

	// Global admin should see all labels (global + team labels), including the All Hosts label
	labels, err = db.SearchLabels(context.Background(), filter, "foo")
	require.NoError(t, err)
	assert.Len(t, labels, 5) // foo, foo-bar, All Hosts, team1-foo, team2-foo

	// Filter to team1 only - should see global labels + team1 labels
	team1Filter := fleet.TeamFilter{User: user, TeamID: &team1.ID}
	labels, err = db.SearchLabels(context.Background(), team1Filter, "foo")
	require.NoError(t, err)
	assert.Len(t, labels, 4) // foo, foo-bar, All Hosts, team1-foo
	foundTeam1Label := false
	foundTeam2Label := false
	for _, l := range labels {
		if l.ID == team1Label.ID {
			foundTeam1Label = true
		}
		if l.ID == team2Label.ID {
			foundTeam2Label = true
		}
	}
	assert.True(t, foundTeam1Label, "team1 label should be found")
	assert.False(t, foundTeam2Label, "team2 label should not be found")

	// Filter to global only (team_id = 0)
	globalOnlyFilter := fleet.TeamFilter{User: user, TeamID: ptr.Uint(0)}
	labels, err = db.SearchLabels(context.Background(), globalOnlyFilter, "foo")
	require.NoError(t, err)
	assert.Len(t, labels, 3) // foo, foo-bar, All Hosts
	for _, l := range labels {
		assert.Nil(t, l.TeamID, "should only have global labels")
	}

	// Team user can only see their team's labels + global labels
	team1User := &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleObserver}}}
	team1UserFilter := fleet.TeamFilter{User: team1User}
	labels, err = db.SearchLabels(context.Background(), team1UserFilter, "foo")
	require.NoError(t, err)
	assert.Len(t, labels, 4) // foo, foo-bar, All Hosts, team1-foo
	for _, l := range labels {
		if l.TeamID != nil {
			assert.Equal(t, team1.ID, *l.TeamID, "team user should only see their team's labels")
		}
	}

	// Team user trying to access another team's labels should fail
	team1UserTeam2Filter := fleet.TeamFilter{User: team1User, TeamID: &team2.ID}
	_, err = db.SearchLabels(context.Background(), team1UserTeam2Filter, "foo")
	require.ErrorContains(t, err, errInaccessibleTeam.Error()) // not ErrorIs due to UserError wrapping
}

func testLabelsListHostsInLabel(t *testing.T, db *Datastore) {
	h1, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("1"),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		Platform:        "darwin",
	})
	require.Nil(t, err)

	h2, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("2"),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		Hostname:        "bar.local",
		Platform:        "darwin",
	})
	require.Nil(t, err)

	h3, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("3"),
		NodeKey:         ptr.String("3"),
		UUID:            "3",
		Hostname:        "baz.local",
		Platform:        "darwin",
	})
	require.Nil(t, err)
	require.NoError(t, db.SetOrUpdateHostDisksSpace(context.Background(), h1.ID, 10, 5, 200.0, nil))
	require.NoError(t, db.SetOrUpdateHostDisksSpace(context.Background(), h2.ID, 20, 10, 200.1, nil))
	require.NoError(t, db.SetOrUpdateHostDisksSpace(context.Background(), h3.ID, 30, 15, 200.2, nil))

	ctx := context.Background()
	const simpleMDM, kandji = "https://simplemdm.com", "https://kandji.io"
	err = db.SetOrUpdateMDMData(ctx, h1.ID, false, true, simpleMDM, true, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone) // enrollment: automatic
	require.NoError(t, err)
	err = db.SetOrUpdateMDMData(ctx, h2.ID, false, true, kandji, true, fleet.WellKnownMDMIru, "", fleet.PersonalEnrollmentTypeNone) // enrollment: automatic
	require.NoError(t, err)
	err = db.SetOrUpdateMDMData(ctx, h3.ID, false, false, simpleMDM, false, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone) // enrollment: unenrolled
	require.NoError(t, err)

	var simpleMDMID uint
	ExecAdhocSQL(t, db, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &simpleMDMID, `SELECT id FROM mobile_device_management_solutions WHERE name = ? AND server_url = ?`, fleet.WellKnownMDMSimpleMDM, simpleMDM)
	})
	var kandjiID uint
	ExecAdhocSQL(t, db, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &kandjiID, `SELECT id FROM mobile_device_management_solutions WHERE name = ? AND server_url = ?`, fleet.WellKnownMDMIru, kandji)
	})

	l1 := &fleet.LabelSpec{
		ID:    1,
		Name:  "label foo",
		Query: "query1",
	}
	err = db.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{l1})
	require.Nil(t, err)

	filter := fleet.TeamFilter{User: test.UserAdmin}

	listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{}, 0)

	for _, h := range []*fleet.Host{h1, h2, h3} {
		err = db.RecordLabelQueryExecutions(context.Background(), h, map[uint]*bool{l1.ID: ptr.Bool(true)}, time.Now(), false)
		require.NoError(t, err)
	}

	listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{}, 3)

	hosts := listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{LowDiskSpaceFilter: ptr.Int(35), ListOptions: fleet.ListOptions{OrderKey: "id", After: "1"}}, 2)
	require.Equal(t, h2.ID, hosts[0].ID)
	require.Equal(t, h3.ID, hosts[1].ID)

	listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{LowDiskSpaceFilter: ptr.Int(35)}, 3)
	listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{LowDiskSpaceFilter: ptr.Int(25)}, 2)
	listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{LowDiskSpaceFilter: ptr.Int(15)}, 1)
	listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{LowDiskSpaceFilter: ptr.Int(5)}, 0)

	listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{MDMIDFilter: ptr.Uint(99)}, 0)
	listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{MDMIDFilter: ptr.Uint(simpleMDMID)}, 2)
	listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{MDMIDFilter: ptr.Uint(kandjiID)}, 1)
	listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{MDMNameFilter: ptr.String(fleet.WellKnownMDMSimpleMDM)}, 2)
	listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{MDMNameFilter: ptr.String(fleet.WellKnownMDMSimpleMDM), MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusEnrolled}, 1)

	// check that searching hosts in a label matches both the private and public IP address
	h2.PrimaryIP = "99.100.101.102"
	h2.PublicIP = "203.0.113.42"
	err = db.UpdateHost(ctx, h2)
	require.NoError(t, err)

	hosts = listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "99.100.101.102"}}, 1)
	require.Len(t, hosts, 1)
	require.Equal(t, h2.ID, hosts[0].ID)

	hosts = listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "203.0.113.42"}}, 1)
	require.Len(t, hosts, 1)
	require.Equal(t, h2.ID, hosts[0].ID)

	listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "203.0.113.99"}}, 0)

	// agent sorts by orbit version, falling back to osquery version (same as ListHosts):
	// h1 9.0.0 (no orbit row), h2 1.0.0 (orbit), h3 5.0.0 (empty orbit version)
	for id, v := range map[uint]string{h1.ID: "9.0.0", h2.ID: "9.9.9", h3.ID: "5.0.0"} {
		_, err = db.writer(ctx).Exec(`UPDATE hosts SET osquery_version = ? WHERE id = ?`, v, id)
		require.NoError(t, err)
	}
	_, err = db.writer(ctx).Exec(`INSERT INTO host_orbit_info (host_id, version, desktop_version) VALUES (?, '1.0.0', '1.0.1'), (?, '', NULL)`, h2.ID, h3.ID)
	require.NoError(t, err)

	hosts = listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{}, 3)
	versions := make(map[uint][2]*string, len(hosts))
	for _, h := range hosts {
		versions[h.ID] = [2]*string{h.OrbitVersion, h.DesktopVersion}
	}
	require.Equal(t, map[uint][2]*string{
		h1.ID: {nil, nil},
		h2.ID: {new("1.0.0"), new("1.0.1")},
		h3.ID: {new(""), nil},
	}, versions)

	hosts = listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{OrderKey: "agent"}, 3)
	require.Equal(t, []uint{h2.ID, h3.ID, h1.ID}, hostIDs(hosts))
	hosts = listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{OrderKey: "agent", OrderDirection: fleet.OrderDescending}, 3)
	require.Equal(t, []uint{h1.ID, h3.ID, h2.ID}, hostIDs(hosts))

	// Test team label filtering
	team1, err := db.NewTeam(context.Background(), &fleet.Team{Name: "team1_listhosts"})
	require.NoError(t, err)

	// Create a team label
	teamLabel, err := db.NewLabel(context.Background(), &fleet.Label{
		Name:                "team1-label",
		Query:               "SELECT 1",
		TeamID:              &team1.ID,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
	})
	require.NoError(t, err)

	// Create a host on team1
	h4, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("4"),
		NodeKey:         ptr.String("4"),
		UUID:            "4",
		Hostname:        "team1host.local",
		Platform:        "darwin",
		TeamID:          &team1.ID,
	})
	require.NoError(t, err)

	// Add host to team label
	err = db.RecordLabelQueryExecutions(context.Background(), h4, map[uint]*bool{teamLabel.ID: ptr.Bool(true)}, time.Now(), false)
	require.NoError(t, err)

	// Global admin can list hosts in team label
	listHostsInLabelCheckCount(t, db, filter, teamLabel.ID, fleet.HostListOptions{}, 1)

	// Team user can list hosts in their team's label
	team1User := &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleObserver}}}
	team1Filter := fleet.TeamFilter{User: team1User, IncludeObserver: true}
	listHostsInLabelCheckCount(t, db, team1Filter, teamLabel.ID, fleet.HostListOptions{}, 1)

	// Trying to list a team label that the user doesn't have access to returns empty
	team2, err := db.NewTeam(context.Background(), &fleet.Team{Name: "team2_listhosts"})
	require.NoError(t, err)
	team2User := &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team2.ID}, Role: fleet.RoleObserver}}}
	team2Filter := fleet.TeamFilter{User: team2User, IncludeObserver: true}
	// Team2 user cannot see team1's label, so they get no results
	team2Hosts, err := db.ListHostsInLabel(context.Background(), team2Filter, teamLabel.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Nil(t, team2Hosts) // Returns nil when label is not accessible
}

func listHostsInLabelCheckCount(
	t *testing.T, db *Datastore, filter fleet.TeamFilter, labelID uint, opt fleet.HostListOptions, expectedCount int,
) []*fleet.Host {
	hosts, err := db.ListHostsInLabel(context.Background(), filter, labelID, opt)
	require.NoError(t, err)
	count, err := db.CountHostsInLabel(context.Background(), filter, labelID, opt)
	require.NoError(t, err)
	require.Equal(t, expectedCount, count)
	require.Len(t, hosts, expectedCount)
	return hosts
}

func testLabelsListHostsInLabelAndStatus(t *testing.T, db *Datastore) {
	h1, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("1"),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		Platform:        "darwin",
	})
	require.NoError(t, err)

	lastSeenTime := time.Now().Add(-1000 * time.Hour)
	h2, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: lastSeenTime,
		LabelUpdatedAt:  lastSeenTime,
		PolicyUpdatedAt: lastSeenTime,
		SeenTime:        lastSeenTime,
		OsqueryHostID:   ptr.String("2"),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		Hostname:        "bar.local",
		Platform:        "darwin",
	})
	require.NoError(t, err)
	h3, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: lastSeenTime,
		LabelUpdatedAt:  lastSeenTime,
		PolicyUpdatedAt: lastSeenTime,
		SeenTime:        lastSeenTime,
		OsqueryHostID:   ptr.String("3"),
		NodeKey:         ptr.String("3"),
		UUID:            "3",
		Hostname:        "baz.local",
		Platform:        "darwin",
	})
	require.NoError(t, err)

	l1 := &fleet.LabelSpec{
		ID:    1,
		Name:  "label foo",
		Query: "query1",
	}
	err = db.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{l1})
	require.Nil(t, err)

	filter := fleet.TeamFilter{User: test.UserAdmin}
	for _, h := range []*fleet.Host{h1, h2, h3} {
		err = db.RecordLabelQueryExecutions(context.Background(), h, map[uint]*bool{l1.ID: ptr.Bool(true)}, time.Now(), false)
		assert.Nil(t, err)
	}

	{
		hosts := listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{StatusFilter: fleet.StatusOnline}, 1)
		assert.Equal(t, "foo.local", hosts[0].Hostname)
	}

	{
		hosts := listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{StatusFilter: fleet.StatusMIA}, 2)
		assert.Equal(t, "bar.local", hosts[0].Hostname)
		assert.Equal(t, "baz.local", hosts[1].Hostname)
	}
}

// Regression guard: pre-fix, a viewer without access to opt.TeamFilter could
// learn whether a given title had an installer in that fleet because the
// title + status cross-check in applyHostLabelFilters returned 404 when it
// didn't and 200 when it did. The team filter already clamps their result
// to 0 hosts, so post-fix the probe is skipped (no leak) and an AND FALSE
// guards the status filter from being silently dropped.
func testLabelsListHostsInLabelInaccessibleFleetSoftwareStatus(t *testing.T, db *Datastore) {
	ctx := t.Context()

	accessibleTeam, err := db.NewTeam(ctx, &fleet.Team{Name: "fs-56929-l-accessible"})
	require.NoError(t, err)
	inaccessibleTeam, err := db.NewTeam(ctx, &fleet.Team{Name: "fs-56929-l-inaccessible"})
	require.NoError(t, err)

	// Title + installer in the inaccessible fleet. Pre-fix, probing this
	// fleet from the outside returned 200; probing with an inaccessible-fleet
	// title that lacked an installer returned 404.
	var titleWithInstaller, titleWithoutInstaller uint
	ExecAdhocSQL(t, db, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx,
			`INSERT INTO software_titles (name, source, extension_for) VALUES (?, 'apps', '')`, "fs-56929-l-title-installed")
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		titleWithInstaller = uint(id) //nolint:gosec // bounded by test fixture

		res, err = q.ExecContext(ctx,
			`INSERT INTO software_titles (name, source, extension_for) VALUES (?, 'apps', '')`, "fs-56929-l-title-bare")
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		titleWithoutInstaller = uint(id) //nolint:gosec // bounded by test fixture

		res, err = q.ExecContext(ctx,
			`INSERT INTO script_contents (md5_checksum, contents) VALUES (UNHEX(MD5('fs-56929-l')), 'echo')`)
		if err != nil {
			return err
		}
		scriptID, _ := res.LastInsertId()

		_, err = q.ExecContext(ctx,
			`INSERT INTO software_installers
				(team_id, global_or_team_id, title_id, filename, version, platform, storage_id, install_script_content_id, uninstall_script_content_id, package_ids, patch_query, pre_install_query, is_active)
			VALUES (?, ?, ?, 'fs-56929-l.pkg', '1.0', 'darwin', 'fs-56929-l-storage', ?, ?, '', '', '', 1)`,
			inaccessibleTeam.ID, inaccessibleTeam.ID, titleWithInstaller, scriptID, scriptID)
		return err
	})

	// A label the observer can see, with a host in the observer's own fleet
	// as a member. Pre-fix without the AND FALSE guard, querying by title
	// alone would return this host even when a status filter was dropped.
	label := &fleet.LabelSpec{ID: 1, Name: "fs-56929-l-label", Query: "query1"}
	require.NoError(t, db.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{label}))

	host, err := db.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("fs-56929-l-host"),
		NodeKey:         new("fs-56929-l-host"),
		UUID:            "fs-56929-l-host",
		Hostname:        "fs-56929-l-host.local",
		Platform:        "darwin",
	})
	require.NoError(t, err)
	require.NoError(t, db.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&accessibleTeam.ID, []uint{host.ID})))
	require.NoError(t, db.RecordLabelQueryExecutions(ctx, host, map[uint]*bool{label.ID: new(true)}, time.Now(), false))

	observer := &fleet.User{Teams: []fleet.UserTeam{{Team: *accessibleTeam, Role: fleet.RoleObserver}}}
	filter := fleet.TeamFilter{User: observer, IncludeObserver: true}
	installed := fleet.SoftwareInstalled

	// Title that has a package in the inaccessible fleet: pre-fix this probe
	// returned 200 (and the team clamp made count 0). Post-fix the probe is
	// skipped entirely.
	listHostsInLabelCheckCount(t, db, filter, label.ID, fleet.HostListOptions{
		TeamFilter:            &inaccessibleTeam.ID,
		SoftwareTitleIDFilter: &titleWithInstaller,
		SoftwareStatusFilter:  &installed,
	}, 0)

	// Title with no package in the inaccessible fleet: pre-fix this returned
	// a 404 error, letting the viewer tell the two titles apart. Post-fix:
	// 200 with count 0.
	listHostsInLabelCheckCount(t, db, filter, label.ID, fleet.HostListOptions{
		TeamFilter:            &inaccessibleTeam.ID,
		SoftwareTitleIDFilter: &titleWithoutInstaller,
		SoftwareStatusFilter:  &installed,
	}, 0)

	// No fleet_id: probes the Unassigned inventory, which only a global role
	// can read. The host in the observer's own fleet is in the label and
	// matches the title source/name, but the status filter must still apply.
	// Without the AND FALSE guard, dropping the status join would return the
	// host; with it the result is 0.
	_, err = db.UpdateHostSoftware(ctx, host.ID, []fleet.Software{
		{Name: "fs-56929-l-title-bare", Version: "1.0", Source: "apps"},
	})
	require.NoError(t, err)
	ExecAdhocSQL(t, db, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE software SET title_id = ? WHERE name = 'fs-56929-l-title-bare' AND source = 'apps'`,
			titleWithoutInstaller)
		return err
	})
	listHostsInLabelCheckCount(t, db, filter, label.ID, fleet.HostListOptions{
		SoftwareTitleIDFilter: &titleWithoutInstaller,
		SoftwareStatusFilter:  &installed,
	}, 0)
}

// Regression guard for #61353: a viewer who CAN access opt.TeamFilter got a
// 404 ("installerAvailableForInstall was not found in the datastore") from
// the label path when the title had no installer/VPP/in-house app in that
// fleet, while the same request without label_id (applyHostFilters) returned
// 200 with 0 hosts. Post-fix the label path returns 200 with an empty result,
// matching the sibling path. This does not reopen the #56929 leak covered by
// the inaccessible-fleet test above: here the viewer can already read the
// fleet's inventory, so the probe result is not a disclosure.
func testLabelsListHostsInLabelSoftwareStatusNoInstaller(t *testing.T, db *Datastore) {
	ctx := t.Context()

	team, err := db.NewTeam(ctx, &fleet.Team{Name: "fs-61353-team"})
	require.NoError(t, err)

	var titleWithInstaller, titleWithoutInstaller uint
	ExecAdhocSQL(t, db, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx,
			`INSERT INTO software_titles (name, source, extension_for) VALUES (?, 'apps', '')`, "fs-61353-title-installed")
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		titleWithInstaller = uint(id) //nolint:gosec // bounded by test fixture

		res, err = q.ExecContext(ctx,
			`INSERT INTO software_titles (name, source, extension_for) VALUES (?, 'apps', '')`, "fs-61353-title-bare")
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		titleWithoutInstaller = uint(id) //nolint:gosec // bounded by test fixture

		res, err = q.ExecContext(ctx,
			`INSERT INTO script_contents (md5_checksum, contents) VALUES (UNHEX(MD5('fs-61353')), 'echo')`)
		if err != nil {
			return err
		}
		scriptID, _ := res.LastInsertId()

		_, err = q.ExecContext(ctx,
			`INSERT INTO software_installers
				(team_id, global_or_team_id, title_id, filename, version, platform, storage_id, install_script_content_id, uninstall_script_content_id, package_ids, patch_query, pre_install_query, is_active)
			VALUES (?, ?, ?, 'fs-61353.pkg', '1.0', 'darwin', 'fs-61353-storage', ?, ?, '', '', '', 1)`,
			team.ID, team.ID, titleWithInstaller, scriptID, scriptID)
		return err
	})

	label := &fleet.LabelSpec{ID: 1, Name: "fs-61353-label", Query: "query1"}
	require.NoError(t, db.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{label}))

	host, err := db.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("fs-61353-host"),
		NodeKey:         new("fs-61353-host"),
		UUID:            "fs-61353-host",
		Hostname:        "fs-61353-host.local",
		Platform:        "darwin",
	})
	require.NoError(t, err)
	require.NoError(t, db.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))
	require.NoError(t, db.RecordLabelQueryExecutions(ctx, host, map[uint]*bool{label.ID: new(true)}, time.Now(), false))

	installed := fleet.SoftwareInstalled

	// Global admin and a fleet-scoped maintainer both pass canAccessTeamFilter,
	// so both hit the probed (previously 404) branch.
	adminFilter := fleet.TeamFilter{User: test.UserAdmin}
	memberFilter := fleet.TeamFilter{
		User:            &fleet.User{Teams: []fleet.UserTeam{{Team: *team, Role: fleet.RoleMaintainer}}},
		IncludeObserver: true,
	}

	for _, filter := range []fleet.TeamFilter{adminFilter, memberFilter} {
		// The reported case: title with no installer in the fleet. Pre-fix this
		// returned a notFound error; post-fix it is 200 with 0 hosts.
		listHostsInLabelCheckCount(t, db, filter, label.ID, fleet.HostListOptions{
			TeamFilter:            &team.ID,
			SoftwareTitleIDFilter: &titleWithoutInstaller,
			SoftwareStatusFilter:  &installed,
		}, 0)

		// No fleet_id: probes the Unassigned inventory, where neither title has
		// an installer. Same 404 -> 200/0 change.
		listHostsInLabelCheckCount(t, db, filter, label.ID, fleet.HostListOptions{
			SoftwareTitleIDFilter: &titleWithoutInstaller,
			SoftwareStatusFilter:  &installed,
		}, 0)

		// Title that does have an installer in the fleet must keep working
		// (join applies, no error; nothing installed yet so count is 0).
		listHostsInLabelCheckCount(t, db, filter, label.ID, fleet.HostListOptions{
			TeamFilter:            &team.ID,
			SoftwareTitleIDFilter: &titleWithInstaller,
			SoftwareStatusFilter:  &installed,
		}, 0)
	}
}

func testLabelsListHostsInLabelAndTeamFilter(deferred bool, t *testing.T, db *Datastore) {
	h1, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("1"),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		Platform:        "darwin",
	})
	require.Nil(t, err)

	lastSeenTime := time.Now().Add(-1000 * time.Hour)
	h2, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: lastSeenTime,
		LabelUpdatedAt:  lastSeenTime,
		PolicyUpdatedAt: lastSeenTime,
		SeenTime:        lastSeenTime,
		OsqueryHostID:   ptr.String("2"),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		Hostname:        "bar.local",
		Platform:        "darwin",
	})
	require.Nil(t, err)

	l1 := &fleet.LabelSpec{
		ID:    1,
		Name:  "label foo",
		Query: "query1",
	}
	err = db.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{l1})
	require.Nil(t, err)

	team1, err := db.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	team2, err := db.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	require.NoError(t, db.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h1.ID})))

	userFilter := fleet.TeamFilter{User: test.UserAdmin}
	var teamIDFilterNil *uint                // "All teams" option should include all hosts regardless of team assignment
	var teamIDFilterZero *uint = ptr.Uint(0) // "No team" option should include only hosts that are not assigned to any team

	for _, h := range []*fleet.Host{h1, h2} {
		err = db.RecordLabelQueryExecutions(context.Background(), h, map[uint]*bool{l1.ID: ptr.Bool(true)}, time.Now(), deferred)
		assert.Nil(t, err)
	}

	{
		hosts := listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{StatusFilter: fleet.StatusOnline}, 1)
		assert.Equal(t, "foo.local", hosts[0].Hostname)
	}

	{
		hosts := listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{StatusFilter: fleet.StatusMIA}, 1)
		assert.Equal(t, "bar.local", hosts[0].Hostname)
	}

	{
		hosts := listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{TeamFilter: &team1.ID}, 1)
		assert.Equal(t, "foo.local", hosts[0].Hostname)
	}

	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{TeamFilter: &team2.ID}, 0)        // no hosts assigned to team 2
	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{TeamFilter: teamIDFilterZero}, 1) // h2 not assigned to any team
	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{TeamFilter: teamIDFilterNil}, 2)  // h1 and h2

	// test team filter in combination with macos settings filter
	nanoEnrollAndSetHostMDMData(t, db, h1, false)
	require.NoError(t, err)
	require.NoError(t, db.BulkUpsertMDMAppleHostProfiles(context.Background(), []*fleet.MDMAppleBulkUpsertHostProfilePayload{
		{
			ProfileUUID:       "a" + uuid.NewString(),
			ProfileIdentifier: "identifier",
			HostUUID:          h1.UUID, // hosts[0] is assgined to team 1
			CommandUUID:       "command-uuid-1",
			OperationType:     fleet.MDMOperationTypeInstall,
			Status:            &fleet.MDMDeliveryVerifying,
			Checksum:          []byte("csum"),
			Scope:             fleet.PayloadScopeSystem,
		},
	}))
	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{TeamFilter: &team1.ID, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 1) // h1
	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{TeamFilter: &team2.ID, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 0) // wrong team
	// macos settings filter does not support "all teams" so teamIDFilterNil acts the same as teamIDFilterZero
	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{TeamFilter: teamIDFilterZero, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 0) // no team
	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{TeamFilter: teamIDFilterNil, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 0)  // no team
	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{MacOSSettingsFilter: fleet.OSSettingsVerifying}, 0)                               // no team

	nanoEnrollAndSetHostMDMData(t, db, h2, false)
	require.NoError(t, db.BulkUpsertMDMAppleHostProfiles(context.Background(), []*fleet.MDMAppleBulkUpsertHostProfilePayload{
		{
			ProfileUUID:       "a" + uuid.NewString(),
			ProfileIdentifier: "identifier",
			HostUUID:          h2.UUID, // hosts[9] is assgined to no team
			CommandUUID:       "command-uuid-2",
			OperationType:     fleet.MDMOperationTypeInstall,
			Status:            &fleet.MDMDeliveryVerifying,
			Checksum:          []byte("csum"),
			Scope:             fleet.PayloadScopeSystem,
		},
	}))
	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{TeamFilter: &team1.ID, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 1) // h1
	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{TeamFilter: &team2.ID, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 0) // wrong team
	// macos settings filter does not support "all teams" so both teamIDFilterNil acts the same as teamIDFilterZero
	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{TeamFilter: teamIDFilterZero, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 1) // h2
	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{TeamFilter: teamIDFilterNil, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 1)  // h2
	listHostsInLabelCheckCount(t, db, userFilter, l1.ID, fleet.HostListOptions{MacOSSettingsFilter: fleet.OSSettingsVerifying}, 1)                               // h2
}

func testLabelsBuiltIn(t *testing.T, db *Datastore) {
	test.AddBuiltinLabels(t, db)

	user := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}
	filter := fleet.TeamFilter{User: user}

	hits, err := db.SearchLabels(context.Background(), filter, "macOS")
	require.Nil(t, err)
	// Should get macOS, macOS 14+ (Sonoma+) and All Hosts
	assert.Len(t, hits, 3)
	for _, hit := range hits {
		assert.Equal(t, fleet.LabelTypeBuiltIn, hit.LabelType)
	}
}

func testLabelsChangeDetails(t *testing.T, db *Datastore) {
	label := fleet.LabelSpec{
		ID:          1,
		Name:        "my label",
		Description: "a label",
		Query:       "select 1 from processes",
		Platform:    "darwin",
	}
	err := db.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{&label})
	require.Nil(t, err)

	label.Description = "changed description"
	err = db.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{&label})
	require.Nil(t, err)

	filter := fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}}
	saved, _, err := db.Label(context.Background(), label.ID, filter)
	require.Nil(t, err)
	assert.Equal(t, label.Name, saved.Name)
	assert.Equal(t, label.Description, saved.Description)

	// Create an Apple config profile, which should reflect a change in label's name
	profA, err := db.NewMDMAppleConfigProfile(context.Background(), *generateAppleCP("a", "a", 0), nil)
	require.NoError(t, err)
	ExecAdhocSQL(t, db, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(context.Background(),
			"INSERT INTO mdm_configuration_profile_labels (apple_profile_uuid, label_id) VALUES (?, ?)",
			profA.ProfileUUID, label.ID)
		return err
	})
	decl, err := db.NewMDMAppleDeclaration(context.Background(), &fleet.MDMAppleDeclaration{
		Identifier:       "com.example.label-rename",
		Name:             "label-rename-decl",
		RawJSON:          json.RawMessage(`{"Identifier": "com.example.label-rename"}`),
		LabelsIncludeAny: []fleet.ConfigurationProfileLabel{{LabelName: label.Name, LabelID: label.ID}},
	}, nil)
	require.NoError(t, err)
	declBefore, err := db.GetMDMAppleDeclaration(context.Background(), decl.DeclarationUUID)
	require.NoError(t, err)

	label.Name = "changed name"
	// ApplyLabelSpecs can't update the name -- it simply creates a new label, so we need to call SaveLabel.
	saved.Name = label.Name
	saved2, _, err := db.SaveLabel(context.Background(), &saved.Label, nil, filter)
	require.NoError(t, err)
	assert.Equal(t, label.Name, saved2.Name)
	assert.Equal(t, label.Description, saved2.Description)

	profLabels, err := db.listProfileLabelsForProfiles(context.Background(), nil, []string{profA.ProfileUUID}, nil, nil)
	require.NoError(t, err)
	require.Len(t, profLabels, 1)
	assert.Equal(t, label.Name, profLabels[0].LabelName)

	gotDecl, err := db.GetMDMAppleDeclaration(context.Background(), decl.DeclarationUUID)
	require.NoError(t, err)
	require.Len(t, gotDecl.LabelsIncludeAny, 1)
	assert.Equal(t, label.ID, gotDecl.LabelsIncludeAny[0].LabelID)
	assert.Equal(t, label.Name, gotDecl.LabelsIncludeAny[0].LabelName)
	assert.Equal(t, declBefore.Token, gotDecl.Token)

	// A spec named as a case variant upserts onto the existing label, renaming it in place.
	label.Name = "Changed Name"
	require.NoError(t, db.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{&label}))
	saved3, _, err := db.Label(context.Background(), label.ID, filter)
	require.NoError(t, err)
	require.Equal(t, label.Name, saved3.Name)

	profLabels, err = db.listProfileLabelsForProfiles(context.Background(), nil, []string{profA.ProfileUUID}, nil, nil)
	require.NoError(t, err)
	require.Len(t, profLabels, 1)
	assert.Equal(t, label.Name, profLabels[0].LabelName)
	gotDecl, err = db.GetMDMAppleDeclaration(context.Background(), decl.DeclarationUUID)
	require.NoError(t, err)
	require.Len(t, gotDecl.LabelsIncludeAny, 1)
	assert.Equal(t, label.Name, gotDecl.LabelsIncludeAny[0].LabelName)
}

func setupLabelSpecsTest(t *testing.T, ds fleet.Datastore) []*fleet.LabelSpec {
	for i := 0; i < 10; i++ {
		_, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(strconv.Itoa(i)),
			UUID:            fmt.Sprintf("uuid%s", strconv.Itoa(i)),
			Hostname:        fmt.Sprintf("host%s", strconv.Itoa(i)),
		})
		require.Nil(t, err)
	}

	expectedSpecs := []*fleet.LabelSpec{
		{
			Name:        "foo",
			Query:       "select * from foo",
			Description: "foo description",
			Platform:    "darwin",
		},
		{
			Name:  "bar",
			Query: "select * from bar",
		},
		{
			Name:  "bing",
			Query: "select * from bing",
		},
		{
			Name:                "All Hosts",
			Query:               "SELECT 1",
			LabelType:           fleet.LabelTypeBuiltIn,
			LabelMembershipType: fleet.LabelMembershipTypeManual,
		},
		{
			Name:                "Manual Label",
			LabelMembershipType: fleet.LabelMembershipTypeManual,
			Hosts: []string{
				"1", "2", "3", "4",
			},
		},
	}
	// built-in labels are created by migrations; ApplyLabelSpecs refuses them, so create it here.
	err := ds.ApplyLabelSpecs(context.Background(), regularLabelSpecs(expectedSpecs))
	require.Nil(t, err)
	for _, s := range expectedSpecs {
		if s.LabelType != fleet.LabelTypeBuiltIn {
			continue
		}
		_, err := ds.NewLabel(context.Background(), &fleet.Label{
			Name:                s.Name,
			Description:         s.Description,
			Query:               s.Query,
			Platform:            s.Platform,
			LabelType:           s.LabelType,
			LabelMembershipType: s.LabelMembershipType,
		})
		require.NoError(t, err)
	}

	expectedSpecs[4].Hosts = []string{"1", "2", "3", "4"} //nolint:gosec // dismiss G602
	return expectedSpecs
}

func regularLabelSpecs(specs []*fleet.LabelSpec) []*fleet.LabelSpec {
	regular := make([]*fleet.LabelSpec, 0, len(specs))
	for _, s := range specs {
		if s.LabelType != fleet.LabelTypeBuiltIn {
			regular = append(regular, s)
		}
	}
	return regular
}

func testLabelsGetSpec(t *testing.T, ds *Datastore) {
	expectedSpecs := setupLabelSpecsTest(t, ds)

	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}
	for _, s := range expectedSpecs {
		spec, err := ds.GetLabelSpec(context.Background(), adminFilter, s.Name)
		require.Nil(t, err)

		require.True(t, cmp.Equal(s, spec, cmp.FilterPath(func(p cmp.Path) bool {
			return p.String() == "ID"
		}, cmp.Ignore())))
	}
}

func testLabelsGetSpecHostsTeamFiltered(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "spec-hosts-team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "spec-hosts-team2"})
	require.NoError(t, err)

	newHost := func(i int, teamID *uint) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   new(fmt.Sprintf("spec-hosts-%d", i)),
			NodeKey:         new(fmt.Sprintf("spec-hosts-%d", i)),
			UUID:            fmt.Sprintf("spec-hosts-uuid-%d", i),
			Hostname:        fmt.Sprintf("spec-hosts-host-%d", i),
			TeamID:          teamID,
		})
		require.NoError(t, err)
		return h
	}

	team1Host := newHost(1, &team1.ID)
	team2Host := newHost(2, &team2.ID)
	noTeamHost := newHost(3, nil)

	globalLabel := &fleet.LabelSpec{
		Name:                "spec-hosts-global-manual",
		LabelMembershipType: fleet.LabelMembershipTypeManual,
		Hosts: []string{
			fmt.Sprint(team1Host.ID), fmt.Sprint(team2Host.ID), fmt.Sprint(noTeamHost.ID),
		},
	}
	require.NoError(t, ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{globalLabel}))

	globalAdmin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}
	globalGitOps := &fleet.User{GlobalRole: new(fleet.RoleGitOps)}
	team1Observer := &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleObserver}}}
	team2Maintainer := &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team2.ID}, Role: fleet.RoleMaintainer}}}

	testCases := []struct {
		name          string
		filter        fleet.TeamFilter
		expectedHosts []string
	}{
		{
			name:          "global admin sees every member",
			filter:        fleet.TeamFilter{User: globalAdmin, IncludeObserver: true},
			expectedHosts: []string{fmt.Sprint(team1Host.ID), fmt.Sprint(team2Host.ID), fmt.Sprint(noTeamHost.ID)},
		},
		{
			name:          "global gitops sees every member",
			filter:        fleet.TeamFilter{User: globalGitOps, IncludeObserver: true},
			expectedHosts: []string{fmt.Sprint(team1Host.ID), fmt.Sprint(team2Host.ID), fmt.Sprint(noTeamHost.ID)},
		},
		{
			name:          "team observer only sees their team's members",
			filter:        fleet.TeamFilter{User: team1Observer, IncludeObserver: true},
			expectedHosts: []string{fmt.Sprint(team1Host.ID)},
		},
		{
			name:          "team maintainer only sees their team's members",
			filter:        fleet.TeamFilter{User: team2Maintainer, IncludeObserver: true},
			expectedHosts: []string{fmt.Sprint(team2Host.ID)},
		},
		{
			name:          "team observer sees no members when observers are excluded",
			filter:        fleet.TeamFilter{User: team1Observer},
			expectedHosts: []string{},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := ds.GetLabelSpec(ctx, tc.filter, globalLabel.Name)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.expectedHosts, []string(spec.Hosts))

			specs, err := ds.GetLabelSpecs(ctx, tc.filter)
			require.NoError(t, err)
			var found bool
			for _, s := range specs {
				if s.Name == globalLabel.Name {
					found = true
					require.ElementsMatch(t, tc.expectedHosts, []string(s.Hosts))
				}
			}
			require.True(t, found, "global manual label should be listed")
		})
	}
}

func testLabelHostIDsTeamFiltered(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "label-host-ids-team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "label-host-ids-team2"})
	require.NoError(t, err)

	team1Host := test.NewHost(t, ds, "team1-host", "", "team1-host-key", "team1-host-uuid", time.Now(), test.WithTeamID(team1.ID))
	team2Host := test.NewHost(t, ds, "team2-host", "", "team2-host-key", "team2-host-uuid", time.Now(), test.WithTeamID(team2.ID))
	noTeamHost := test.NewHost(t, ds, "no-team-host", "", "no-team-host-key", "no-team-host-uuid", time.Now())
	allHostIDs := []uint{team1Host.ID, team2Host.ID, noTeamHost.ID}

	label, hostIDs, err := ds.NewManualLabel(ctx, &fleet.Label{
		Name:                "label-host-ids-global-manual",
		LabelMembershipType: fleet.LabelMembershipTypeManual,
	}, allHostIDs, fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.NotNil(t, label)
	require.ElementsMatch(t, allHostIDs, hostIDs)

	userWithRoles := func(roles map[uint]string) *fleet.User {
		user := &fleet.User{}
		for teamID, role := range roles {
			user.Teams = append(user.Teams, fleet.UserTeam{ID: teamID, Role: role})
		}
		return user
	}
	team1Observer := userWithRoles(map[uint]string{team1.ID: fleet.RoleObserver})

	testCases := []struct {
		name            string
		filter          fleet.TeamFilter
		expectedHostIDs []uint
	}{
		{
			name:            "global admin sees every member",
			filter:          fleet.TeamFilter{User: test.UserAdmin, IncludeObserver: true},
			expectedHostIDs: allHostIDs,
		},
		{
			name:            "global observer sees every member",
			filter:          fleet.TeamFilter{User: test.UserObserver, IncludeObserver: true},
			expectedHostIDs: allHostIDs,
		},
		{
			name:            "team observer only sees their team's members",
			filter:          fleet.TeamFilter{User: team1Observer, IncludeObserver: true},
			expectedHostIDs: []uint{team1Host.ID},
		},
		{
			name: "team maintainer only sees their team's members",
			filter: fleet.TeamFilter{
				User:            userWithRoles(map[uint]string{team2.ID: fleet.RoleMaintainer}),
				IncludeObserver: true,
			},
			expectedHostIDs: []uint{team2Host.ID},
		},
		{
			name: "user on both teams doesn't see hosts without a team",
			filter: fleet.TeamFilter{
				User:            userWithRoles(map[uint]string{team1.ID: fleet.RoleObserver, team2.ID: fleet.RoleMaintainer}),
				IncludeObserver: true,
			},
			expectedHostIDs: []uint{team1Host.ID, team2Host.ID},
		},
		{
			name:   "team observer sees no members when observers are excluded",
			filter: fleet.TeamFilter{User: team1Observer},
		},
		{
			name:   "global gitops sees no members",
			filter: fleet.TeamFilter{User: test.UserGitOps, IncludeObserver: true},
		},
		{
			name: "team gitops sees no members",
			filter: fleet.TeamFilter{
				User:            userWithRoles(map[uint]string{team1.ID: fleet.RoleGitOps}),
				IncludeObserver: true,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, gotHostIDs, err := ds.Label(ctx, label.ID, tc.filter)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.expectedHostIDs, gotHostIDs)
			require.Equal(t, len(tc.expectedHostIDs), got.HostCount)

			saved, savedHostIDs, err := ds.SaveLabel(ctx, label, nil, tc.filter)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.expectedHostIDs, savedHostIDs)
			require.Equal(t, len(tc.expectedHostIDs), saved.HostCount)
		})
	}

	// Saving as a user who can't see every member must not remove the hidden ones.
	memberIDs, err := ds.LabelMembershipHostIDs(ctx, label.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, allHostIDs, memberIDs)
}

func testLabelsApplySpecsRoundtrip(t *testing.T, ds *Datastore) {
	globalSpecs := setupLabelSpecsTest(t, ds)
	user := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}
	globalOnlyFilter := fleet.TeamFilter{User: user, TeamID: new(uint(0))}

	specs, err := ds.GetLabelSpecs(context.Background(), globalOnlyFilter)
	require.Nil(t, err)
	test.ElementsMatchSkipTimestampsID(t, globalSpecs, specs)

	// Should be idempotent for the regular specs; built-in ones are refused
	err = ds.ApplyLabelSpecs(context.Background(), regularLabelSpecs(globalSpecs))
	require.Nil(t, err)
	specs, err = ds.GetLabelSpecs(context.Background(), globalOnlyFilter)
	require.Nil(t, err)
	test.ElementsMatchSkipTimestampsID(t, globalSpecs, specs)

	// Test team labels
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1_roundtrip"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2_roundtrip"})
	require.NoError(t, err)

	// Create team label specs; these wouldn't normally coexist in the same call but that gets handled upstream;
	// it doesn't hurt anything to set labels cross-team at the data store level (which assumes auth has already
	// happened).
	teamSpecs := []*fleet.LabelSpec{
		{Name: "team1-label", Query: "SELECT 1", TeamID: &team1.ID},
		{Name: "team2-label", Query: "SELECT 2", TeamID: &team2.ID},
	}
	err = ds.ApplyLabelSpecs(context.Background(), teamSpecs)
	require.NoError(t, err)

	// Global filter should still only return global labels
	specs, err = ds.GetLabelSpecs(context.Background(), globalOnlyFilter)
	require.NoError(t, err)
	test.ElementsMatchSkipTimestampsID(t, globalSpecs, specs)

	// Admin user filter should return all labels (global + team)
	adminFilter := fleet.TeamFilter{User: user}
	specs, err = ds.GetLabelSpecs(context.Background(), adminFilter)
	require.NoError(t, err)
	require.Len(t, specs, len(globalSpecs)+2)

	// Team1 filter should return only the team1 label
	team1Filter := fleet.TeamFilter{User: user, TeamID: &team1.ID}
	specs, err = ds.GetLabelSpecs(context.Background(), team1Filter)
	require.NoError(t, err)
	require.Len(t, specs, 1)
	require.Equal(t, "team1-label", specs[0].Name)
	require.Equal(t, team1.ID, *specs[0].TeamID)

	// Team user can only see their team's labels + global labels with no filter applied
	team1User := &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleMaintainer}}}
	team1UserFilter := fleet.TeamFilter{User: team1User}
	specs, err = ds.GetLabelSpecs(context.Background(), team1UserFilter)
	require.NoError(t, err)
	require.Len(t, specs, len(globalSpecs)+1)
	foundTeam1Label := false
	for _, s := range specs {
		if s.Name == "team1-label" {
			foundTeam1Label = true
			require.Equal(t, team1.ID, *s.TeamID)
		}
		if s.Name == "team2-label" {
			t.Fatal("team2 label should not be in team1 filter results")
		}
	}
	require.True(t, foundTeam1Label, "team1 label should be found")
}

func testLabelsIDsByName(t *testing.T, ds *Datastore) {
	setupLabelSpecsTest(t, ds)

	labels, err := ds.LabelIDsByName(context.Background(), []string{"foo", "bar", "bing"}, fleet.TeamFilter{})
	require.Nil(t, err)
	assert.Equal(t, map[string]uint{"foo": 1, "bar": 2, "bing": 3}, labels)

	// Test team labels
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1_idsbyname"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2_idsbyname"})
	require.NoError(t, err)

	// Create team labels
	team1Label, err := ds.NewLabel(context.Background(), &fleet.Label{
		Name:                "team1-idsbyname",
		Query:               "SELECT 1",
		TeamID:              &team1.ID,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
	})
	require.NoError(t, err)
	team2Label, err := ds.NewLabel(context.Background(), &fleet.Label{
		Name:                "team2-idsbyname",
		Query:               "SELECT 2",
		TeamID:              &team2.ID,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
	})
	require.NoError(t, err)

	// Global admin can see all labels
	adminUser := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}
	adminFilter := fleet.TeamFilter{User: adminUser}
	labels, err = ds.LabelIDsByName(context.Background(), []string{"foo", "team1-idsbyname", "team2-idsbyname"}, adminFilter)
	require.NoError(t, err)
	require.Len(t, labels, 3)
	assert.Equal(t, team1Label.ID, labels["team1-idsbyname"])
	assert.Equal(t, team2Label.ID, labels["team2-idsbyname"])

	// Team1 filter should only return global + team1 labels
	team1Filter := fleet.TeamFilter{User: adminUser, TeamID: &team1.ID}
	labels, err = ds.LabelIDsByName(context.Background(), []string{"foo", "team1-idsbyname", "team2-idsbyname"}, team1Filter)
	require.NoError(t, err)
	require.Len(t, labels, 2) // foo and team1-idsbyname
	assert.Equal(t, team1Label.ID, labels["team1-idsbyname"])
	_, hasTeam2 := labels["team2-idsbyname"]
	assert.False(t, hasTeam2, "team2 label should not be visible with team1 filter")

	// Team user can only see their team's labels + global labels
	team1User := &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleMaintainer}}}
	team1UserFilter := fleet.TeamFilter{User: team1User}
	labels, err = ds.LabelIDsByName(context.Background(), []string{"foo", "team1-idsbyname", "team2-idsbyname"}, team1UserFilter)
	require.NoError(t, err)
	require.Len(t, labels, 2) // foo and team1-idsbyname
	assert.Equal(t, team1Label.ID, labels["team1-idsbyname"])
}

func testLabelsByName(t *testing.T, ds *Datastore) {
	setupLabelSpecsTest(t, ds)

	names := []string{"foo", "bar", "bing"}
	labels, err := ds.LabelsByName(context.Background(), names, fleet.TeamFilter{})
	require.NoError(t, err)
	require.Len(t, labels, 3)
	for _, name := range names {
		assert.Contains(t, labels, name)
		assert.Equal(t, name, labels[name].Name)
		switch name {
		case "foo":
			assert.Equal(t, uint(1), labels[name].ID)
			assert.Equal(t, "foo description", labels[name].Description)
		case "bar":
			assert.Equal(t, uint(2), labels[name].ID)
			assert.Empty(t, labels[name].Description)
		case "bing":
			assert.Equal(t, uint(3), labels[name].ID)
			assert.Empty(t, labels[name].Description)
		}
	}

	// Test team labels
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1_byname"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2_byname"})
	require.NoError(t, err)

	// Create team labels
	team1Label, err := ds.NewLabel(context.Background(), &fleet.Label{
		Name:                "team1-byname",
		Query:               "SELECT 1",
		TeamID:              &team1.ID,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
	})
	require.NoError(t, err)
	team2Label, err := ds.NewLabel(context.Background(), &fleet.Label{
		Name:                "team2-byname",
		Query:               "SELECT 2",
		TeamID:              &team2.ID,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
	})
	require.NoError(t, err)

	// Global admin can see all labels
	adminUser := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}
	adminFilter := fleet.TeamFilter{User: adminUser}
	labelNames := []string{"foo", "team1-byname", "team2-byname"}
	labels, err = ds.LabelsByName(context.Background(), labelNames, adminFilter)
	require.NoError(t, err)
	require.Len(t, labels, 3)
	assert.Equal(t, team1Label.ID, labels["team1-byname"].ID)
	assert.Equal(t, team2Label.ID, labels["team2-byname"].ID)

	// Team1 filter should only return global + team1 labels
	team1Filter := fleet.TeamFilter{User: adminUser, TeamID: &team1.ID}
	labels, err = ds.LabelsByName(context.Background(), labelNames, team1Filter)
	require.NoError(t, err)
	require.Len(t, labels, 2) // foo and team1-byname
	assert.Equal(t, team1Label.ID, labels["team1-byname"].ID)
	_, hasTeam2 := labels["team2-byname"]
	assert.False(t, hasTeam2, "team2 label should not be visible with team1 filter")

	// Team user can only see their team's labels + global labels
	team1User := &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleMaintainer}}}
	team1UserFilter := fleet.TeamFilter{User: team1User}
	labels, err = ds.LabelsByName(context.Background(), labelNames, team1UserFilter)
	require.NoError(t, err)
	require.Len(t, labels, 2) // foo and team1-byname
	assert.Equal(t, team1Label.ID, labels["team1-byname"].ID)
	_, hasTeam2 = labels["team2-byname"]
	assert.False(t, hasTeam2, "team2 label should not be visible to team1 user")
}

func labelByName(t *testing.T, ds *Datastore, name string, filter fleet.TeamFilter) *fleet.Label {
	t.Helper()
	labels, err := ds.LabelsByName(t.Context(), []string{name}, filter)
	require.NoError(t, err)
	// Keyed by the stored name, which can differ in case from the one looked up.
	require.LessOrEqual(t, len(labels), 1)
	for _, l := range labels {
		return l
	}
	return nil
}

func testLabelsSave(t *testing.T, db *Datastore) {
	h1, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("1"),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
	})
	require.NoError(t, err)

	user, err := db.NewUser(context.Background(), &fleet.User{
		Name:       "Adminboi",
		Password:   []byte("p4ssw0rd.123"),
		Email:      "admin@example.com",
		GlobalRole: ptr.String(fleet.RoleAdmin),
	})
	require.NoError(t, err)

	label := &fleet.Label{
		Name:        "my label",
		Description: "a label",
		Query:       "select 1 from processes;",
		Platform:    "darwin",
	}
	label, err = db.NewLabel(context.Background(), label)
	require.NoError(t, err)
	require.Nil(t, label.AuthorID)

	label2 := &fleet.Label{
		Name:        "another label",
		Description: "a label",
		Query:       "select 1 from processes;",
		Platform:    "darwin",
		AuthorID:    ptr.Uint(user.ID),
	}
	label2, err = db.NewLabel(context.Background(), label2)
	require.NoError(t, err)
	require.Equal(t, user.ID, *label2.AuthorID)

	// Create an Apple config profile and declaration scoped to the label
	profA, err := db.NewMDMAppleConfigProfile(context.Background(), *generateAppleCP("a", "a", 0), nil)
	require.NoError(t, err)
	declA, err := db.NewMDMAppleDeclaration(context.Background(), &fleet.MDMAppleDeclaration{
		Identifier: "com.example.decl-a",
		Name:       "decl-a",
		RawJSON:    json.RawMessage(`{"Identifier": "com.example.decl-a"}`),
	}, nil)
	require.NoError(t, err)
	ExecAdhocSQL(t, db, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(context.Background(),
			"INSERT INTO mdm_configuration_profile_labels (apple_profile_uuid, label_id) VALUES (?, ?)",
			profA.ProfileUUID, label.ID); err != nil {
			return err
		}
		_, err := q.ExecContext(context.Background(),
			"INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_id) VALUES (?, ?)",
			declA.DeclarationUUID, label.ID)
		return err
	})

	label.Name = "changed name"
	label.Description = "changed description"

	require.NoError(t, db.RecordLabelQueryExecutions(context.Background(), h1, map[uint]*bool{label.ID: ptr.Bool(true)}, time.Now(), false))

	filter := fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}}
	_, _, err = db.SaveLabel(context.Background(), label, nil, filter)
	require.NoError(t, err)
	saved, _, err := db.Label(context.Background(), label.ID, filter)
	require.NoError(t, err)
	assert.Equal(t, label.Name, saved.Name)
	assert.Equal(t, label.Description, saved.Description)
	assert.Equal(t, 1, saved.HostCount)

	profLabels, err := db.listProfileLabelsForProfiles(context.Background(), nil, []string{profA.ProfileUUID}, nil, []string{declA.DeclarationUUID})
	require.NoError(t, err)
	require.Len(t, profLabels, 2)
	for _, pl := range profLabels {
		assert.Equal(t, label.Name, pl.LabelName, pl.ProfileUUID)
	}
}

func testLabelsQueriesForLinuxPlatformLabel(t *testing.T, db *Datastore) {
	ctx := t.Context()

	newDynamicLabel := func(name, platform string) *fleet.Label {
		label, err := db.NewLabel(ctx, &fleet.Label{
			Name:                name,
			Query:               "select 1;",
			Platform:            platform,
			LabelType:           fleet.LabelTypeRegular,
			LabelMembershipType: fleet.LabelMembershipTypeDynamic,
		})
		require.NoError(t, err)
		return label
	}
	allLabel := newDynamicLabel("all platforms label", "")
	linuxLabel := newDynamicLabel("linux label", "linux")
	darwinLabel := newDynamicLabel("darwin label", "darwin")
	windowsLabel := newDynamicLabel("windows label", "windows")

	cases := []struct {
		name      string
		platform  string
		osVersion string
		want      *fleet.Label
	}{
		{"ubuntu host", "ubuntu", "Ubuntu 22.04", linuxLabel},
		{"debian host", "debian", "Debian GNU/Linux 12", linuxLabel},
		{"rhel host", "rhel", "Red Hat Enterprise Linux 9", linuxLabel},
		{"centos host", "rhel", "CentOS 7", linuxLabel},
		{"generic linux host", "linux", "Linux 6.1", linuxLabel},
		{"darwin host", "darwin", "macOS 14.0", darwinLabel},
		{"windows host", "windows", "Windows 11", windowsLabel},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host, err := db.EnrollOsquery(ctx,
				fleet.WithEnrollOsqueryHostID(fmt.Sprint(i)),
				fleet.WithEnrollOsqueryNodeKey(fmt.Sprint(i)),
			)
			require.NoError(t, err, "enrollment should succeed")

			host.Platform = tc.platform
			host.OSVersion = tc.osVersion
			err = db.UpdateHost(ctx, host)
			require.NoError(t, err)

			queries, err := db.LabelQueriesForHost(ctx, host)
			require.NoError(t, err)

			got := make([]string, 0, len(queries))
			for id := range queries {
				got = append(got, id)
			}
			assert.ElementsMatch(t, []string{fmt.Sprint(allLabel.ID), fmt.Sprint(tc.want.ID)}, got)
		})
	}
}

func TestBuiltinLinuxLabelQueries(t *testing.T) {
	// Uses a migrated database rather than schema.sql, which omits these labels.
	db := createMySQLDSForMigrationTests(t, t.Name())
	t.Cleanup(func() { db.Close() })
	ctx := t.Context()
	require.NoError(t, db.MigrateTables(ctx))

	type storedLabel struct {
		Name     string `db:"name"`
		Platform string `db:"platform"`
		Query    string `db:"query"`
	}
	var stored []storedLabel
	ExecAdhocSQL(t, db, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &stored,
			"SELECT name, platform, query FROM labels WHERE label_type = ?", fleet.LabelTypeBuiltIn)
	})
	require.NotEmpty(t, stored)

	byName := make(map[string]storedLabel, len(stored))
	for _, l := range stored {
		byName[l.Name] = l
		assert.Empty(t, l.Platform, "built-in label %q must not be scoped to a platform", l.Name)
	}

	sources := map[string]string{"database": byName[fleet.BuiltinLabelNameUbuntuLinux].Query}
	for _, l := range test.BuiltinLabels() {
		if l.Name == fleet.BuiltinLabelNameUbuntuLinux {
			sources["test.BuiltinLabels"] = l.Query
		}
	}
	require.Len(t, sources, 2)
	for name, query := range sources {
		require.NotEmpty(t, query, "%s has no %s query", name, fleet.BuiltinLabelNameUbuntuLinux)
		assert.Equal(t, sources["database"], query,
			"the %s query in %q disagrees with the migrated database; every copy of it must be updated together",
			fleet.BuiltinLabelNameUbuntuLinux, name)
	}

	for i, platform := range []string{
		"ubuntu", "pop", "linuxmint", "zorin", "debian", "kali",
		"rhel", "amzn", "opensuse-leap",
	} {
		t.Run(platform, func(t *testing.T) {
			host, err := db.EnrollOsquery(ctx,
				fleet.WithEnrollOsqueryHostID(fmt.Sprint(i)),
				fleet.WithEnrollOsqueryNodeKey(fmt.Sprint(i)),
			)
			require.NoError(t, err)

			host.Platform = platform
			require.NoError(t, db.UpdateHost(ctx, host))

			queries, err := db.LabelQueriesForHost(ctx, host)
			require.NoError(t, err)

			gotQueries := make(map[string]struct{}, len(queries))
			for _, q := range queries {
				gotQueries[q] = struct{}{}
			}
			for _, name := range []string{
				fleet.BuiltinLabelNameUbuntuLinux,
				fleet.BuiltinLabelNameCentOSLinux,
				fleet.BuiltinLabelNameRedHatLinux,
				fleet.BuiltinLabelFedoraLinux,
				fleet.BuiltinLabelNameAllLinux,
			} {
				require.Contains(t, byName, name)
				assert.Contains(t, gotQueries, byName[name].Query,
					"expected built-in label %q to be distributed to a %q host", name, platform)
			}
		})
	}
}

func testLabelsRecordNonexistentQueryLabelExecution(t *testing.T, db *Datastore) {
	h1, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("1"),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
	})
	require.Nil(t, err)

	l1 := &fleet.LabelSpec{
		ID:    1,
		Name:  "label foo",
		Query: "query1",
	}
	err = db.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{l1})
	require.Nil(t, err)

	require.NoError(t, db.RecordLabelQueryExecutions(context.Background(), h1, map[uint]*bool{99999: ptr.Bool(true)}, time.Now(), false))
}

func testRecordLabelQueryExecutionsReportsChanges(t *testing.T, db *Datastore) {
	ctx := t.Context()
	host, err := db.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("reports-changes"),
		NodeKey:         new("reports-changes"),
		UUID:            "reports-changes",
		Hostname:        "reports-changes.local",
	})
	require.NoError(t, err)
	l1, err := db.NewLabel(ctx, &fleet.Label{Name: "reports changes 1", Query: "SELECT 1"})
	require.NoError(t, err)
	l2, err := db.NewLabel(ctx, &fleet.Label{Name: "reports changes 2", Query: "SELECT 2"})
	require.NoError(t, err)

	steps := []struct {
		name        string
		results     map[uint]*bool
		deferred    bool
		wantChanged bool
	}{
		{"first match is added", map[uint]*bool{l1.ID: new(true), l2.ID: new(false)}, false, true},
		{"same results again", map[uint]*bool{l1.ID: new(true), l2.ID: new(false)}, false, false},
		{"existing match only", map[uint]*bool{l1.ID: new(true)}, false, false},
		{"non-match for a non-member", map[uint]*bool{l2.ID: new(false)}, false, false},
		{"query error leaves membership", map[uint]*bool{l1.ID: nil}, false, false},
		{"member stops matching", map[uint]*bool{l1.ID: new(false)}, false, true},
		{"deferred add", map[uint]*bool{l1.ID: new(true), l2.ID: new(true)}, true, true},
		{"deferred unchanged", map[uint]*bool{l1.ID: new(true), l2.ID: new(true)}, true, false},
		{"mixed add and remove", map[uint]*bool{l1.ID: new(false), l2.ID: new(true)}, false, true},
	}
	// Each label run happens at a later time; a same-second rewrite would
	// report a change.
	runAt := time.Now()
	for _, step := range steps {
		runAt = runAt.Add(time.Minute)
		changed, err := db.RecordLabelQueryExecutionsWithChanges(ctx, host, step.results, runAt, step.deferred)
		require.NoError(t, err, step.name)
		require.Equal(t, step.wantChanged, changed, step.name)
	}

	labels, err := db.ListLabelsForHost(ctx, host.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, l2.ID, labels[0].ID)
}

func testRecordLabelQueryExecutionsQueryErrorKeepsMembership(t *testing.T, db *Datastore) {
	ctx := t.Context()
	h1, err := db.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("1"),
		NodeKey:         new("1"),
		UUID:            "1",
		Hostname:        "foo.local",
	})
	require.NoError(t, err)

	l1 := &fleet.LabelSpec{
		ID:    1,
		Name:  "label foo",
		Query: "query1",
	}
	require.NoError(t, db.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{l1}))

	// Host matches the label.
	require.NoError(t, db.RecordLabelQueryExecutions(ctx, h1, map[uint]*bool{l1.ID: new(true)}, time.Now(), false))

	labels, err := db.ListLabelsForHost(ctx, h1.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)

	// The label query errors out on a later run (e.g. "extension socket not
	// available"), reported as a nil result rather than an explicit non-match.
	// This must not remove the host's existing label membership.
	require.NoError(t, db.RecordLabelQueryExecutions(ctx, h1, map[uint]*bool{l1.ID: nil}, time.Now(), false))

	labels, err = db.ListLabelsForHost(ctx, h1.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1, "label membership should be unchanged when the label query errors")
}

func testDeleteLabel(t *testing.T, db *Datastore) {
	ctx := context.Background()
	l, err := db.NewLabel(ctx, &fleet.Label{
		Name:  t.Name(),
		Query: "query1",
	})
	require.NoError(t, err)

	require.NoError(t, db.DeleteLabel(ctx, l.ID))

	// delete a label that no longer exists
	err = db.DeleteLabel(ctx, l.ID)
	require.Error(t, err)
	var nfe fleet.NotFoundError
	require.ErrorAs(t, err, &nfe)

	// create a software installer and scope it via a label
	u := test.NewUser(t, db, "user1", "user1@example.com", false)
	installer, err := fleet.NewTempFileReader(strings.NewReader("echo"), t.TempDir)
	require.NoError(t, err)
	installerID, _, err := db.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "install foo",
		InstallerFile:   installer,
		StorageID:       uuid.NewString(),
		Filename:        "foo.pkg",
		Title:           "foo",
		Source:          "apps",
		Version:         "0.0.1",
		UserID:          u.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	l2, err := db.NewLabel(ctx, &fleet.Label{
		Name:  t.Name() + "2",
		Query: "query2",
	})
	require.NoError(t, err)

	ExecAdhocSQL(t, db, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO software_installer_labels (software_installer_id, label_id) VALUES (?, ?)`, installerID, l2.ID)
		return err
	})

	// try to delete that label referenced by software installer
	err = db.DeleteLabel(ctx, l2.ID)
	require.Error(t, err)
	require.True(t, fleet.IsForeignKey(err))

	// A label is deleted by its ID, so another label with the same name is left alone, whether it's on another fleet or
	// was created in the same fleet after the label was renamed.
	team1, err := db.NewTeam(ctx, &fleet.Team{Name: "team1_delete"})
	require.NoError(t, err)
	team2, err := db.NewTeam(ctx, &fleet.Team{Name: "team2_delete"})
	require.NoError(t, err)
	newTeamLabel := func(name string, teamID uint) *fleet.Label {
		lbl, err := db.NewLabel(ctx, &fleet.Label{
			Name: name, Query: "SELECT 1", TeamID: &teamID, LabelMembershipType: fleet.LabelMembershipTypeDynamic,
		})
		require.NoError(t, err)
		return lbl
	}
	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}
	requireLabel := func(id uint, exists bool) {
		t.Helper()
		_, _, err := db.Label(ctx, id, adminFilter)
		if exists {
			require.NoError(t, err)
		} else {
			require.True(t, fleet.IsNotFound(err), err)
		}
	}

	team1Label := newTeamLabel("delete-label", team1.ID)
	team2Label := newTeamLabel("delete-label", team2.ID)
	require.NoError(t, db.DeleteLabel(ctx, team1Label.ID))
	requireLabel(team1Label.ID, false)
	requireLabel(team2Label.ID, true)

	ExecAdhocSQL(t, db, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE labels SET name = 'renamed-label' WHERE id = ?`, team2Label.ID)
		return err
	})
	replacement := newTeamLabel("delete-label", team2.ID)
	require.NoError(t, db.DeleteLabel(ctx, team2Label.ID))
	requireLabel(team2Label.ID, false)
	requireLabel(replacement.ID, true)

	// create a label referenced by a configuration profile — deletion must be blocked
	l3, err := db.NewLabel(ctx, &fleet.Label{
		Name:  t.Name() + "3",
		Query: "query3",
	})
	require.NoError(t, err)

	prof, err := db.NewMDMAppleConfigProfile(ctx, *generateAppleCP("test-prof", "com.example.test", 0), nil)
	require.NoError(t, err)

	ExecAdhocSQL(t, db, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO mdm_configuration_profile_labels (apple_profile_uuid, label_id) VALUES (?, ?)`,
			prof.ProfileUUID, l3.ID,
		)
		return err
	})

	err = db.DeleteLabel(ctx, l3.ID)
	require.Error(t, err)
	require.True(t, fleet.IsForeignKey(err))

	// create a label referenced only by a declaration — deletion must also be blocked
	l4, err := db.NewLabel(ctx, &fleet.Label{
		Name:  t.Name() + "4",
		Query: "query4",
	})
	require.NoError(t, err)

	decl, err := db.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.example.decl-test",
		Name:       "test-decl",
		RawJSON:    json.RawMessage(`{"Identifier": "com.example.decl-test"}`),
	}, nil)
	require.NoError(t, err)

	ExecAdhocSQL(t, db, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_id) VALUES (?, ?)`,
			decl.DeclarationUUID, l4.ID,
		)
		return err
	})

	err = db.DeleteLabel(ctx, l4.ID)
	require.Error(t, err)
	require.True(t, fleet.IsForeignKey(err))
}

func testDeleteLabelMembership(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	adminFilter := fleet.TeamFilter{User: test.UserAdmin}

	prevBatchSize := labelMembershipDeleteBatchSize
	labelMembershipDeleteBatchSize = 2
	t.Cleanup(func() { labelMembershipDeleteBatchSize = prevBatchSize })

	var hosts []*fleet.Host
	for i := range 5 {
		name := fmt.Sprintf("delete-membership-%d", i)
		hosts = append(hosts, test.NewHost(t, ds, name, "", name, name, time.Now()))
	}

	newLabelWithAllHosts := func(name string) *fleet.Label {
		label, err := ds.NewLabel(ctx, &fleet.Label{Name: name, Query: "SELECT 1", LabelMembershipType: fleet.LabelMembershipTypeDynamic})
		require.NoError(t, err)
		for _, h := range hosts {
			require.NoError(t, ds.RecordLabelQueryExecutions(ctx, h, map[uint]*bool{label.ID: new(true)}, time.Now(), false))
		}
		return label
	}
	membershipCount := func(labelID uint) int {
		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM label_membership WHERE label_id = ?`, labelID)
		})
		return count
	}

	deleted := newLabelWithAllHosts("delete-membership-deleted")
	kept := newLabelWithAllHosts("delete-membership-kept")
	require.Equal(t, len(hosts), membershipCount(deleted.ID))

	require.NoError(t, ds.DeleteLabel(ctx, deleted.ID))

	require.Eventually(t, func() bool { return membershipCount(deleted.ID) == 0 }, 10*time.Second, 50*time.Millisecond)
	assert.Equal(t, len(hosts), membershipCount(kept.ID))

	_, _, err := ds.Label(ctx, deleted.ID, adminFilter)
	require.True(t, fleet.IsNotFound(err))
	labels, err := ds.ListLabels(ctx, adminFilter, fleet.ListOptions{}, true)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	assert.Equal(t, kept.ID, labels[0].ID)
	assert.Equal(t, len(hosts), labels[0].HostCount)
	for _, h := range hosts {
		hostLabels, err := ds.ListLabelsForHost(ctx, h.ID)
		require.NoError(t, err)
		require.Len(t, hostLabels, 1)
		assert.Equal(t, kept.ID, hostLabels[0].ID)
	}

	// A delete that fails, here on the software installer's foreign key, keeps the label's membership.
	user := test.NewUser(t, ds, "delete-membership-user", "delete-membership@example.com", false)
	installerFile, err := fleet.NewTempFileReader(strings.NewReader("echo"), t.TempDir)
	require.NoError(t, err)
	installerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "install foo",
		InstallerFile:   installerFile,
		StorageID:       uuid.NewString(),
		Filename:        "foo.pkg",
		Title:           "foo",
		Source:          "apps",
		Version:         "0.0.1",
		UserID:          user.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO software_installer_labels (software_installer_id, label_id) VALUES (?, ?)`, installerID, kept.ID)
		return err
	})
	err = ds.DeleteLabel(ctx, kept.ID)
	require.True(t, fleet.IsForeignKey(err))
	assert.Equal(t, len(hosts), membershipCount(kept.ID))
}

func testCleanupOrphanedLabelMembership(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	prevBatchSize := labelMembershipDeleteBatchSize
	labelMembershipDeleteBatchSize = 2
	t.Cleanup(func() { labelMembershipDeleteBatchSize = prevBatchSize })

	var hosts []*fleet.Host
	for i := range 5 {
		name := fmt.Sprintf("orphaned-membership-%d", i)
		hosts = append(hosts, test.NewHost(t, ds, name, "", name, name, time.Now()))
	}
	newLabelWithAllHosts := func(name string) *fleet.Label {
		label, err := ds.NewLabel(ctx, &fleet.Label{Name: name, Query: "SELECT 1", LabelMembershipType: fleet.LabelMembershipTypeDynamic})
		require.NoError(t, err)
		for _, h := range hosts {
			require.NoError(t, ds.RecordLabelQueryExecutions(ctx, h, map[uint]*bool{label.ID: new(true)}, time.Now(), false))
		}
		return label
	}
	membershipCount := func(labelID uint) int {
		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM label_membership WHERE label_id = ?`, labelID)
		})
		return count
	}

	kept := newLabelWithAllHosts("orphaned-membership-kept")

	t.Run("nothing to clean up", func(t *testing.T) {
		require.NoError(t, ds.CleanupOrphanedLabelMembership(ctx))
		assert.Equal(t, len(hosts), membershipCount(kept.ID))
	})

	t.Run("label deletion interrupted after its first batch", func(t *testing.T) {
		interrupted := newLabelWithAllHosts("orphaned-membership-interrupted")
		neverStarted := newLabelWithAllHosts("orphaned-membership-never-started")
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx, `DELETE FROM labels WHERE id IN (?, ?)`, interrupted.ID, neverStarted.ID); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `DELETE FROM label_membership WHERE label_id = ? ORDER BY host_id LIMIT ?`,
				interrupted.ID, labelMembershipDeleteBatchSize)
			return err
		})
		// One batch was removed before the interruption, so the rest of the label's rows are orphaned.
		require.Equal(t, len(hosts)-labelMembershipDeleteBatchSize, membershipCount(interrupted.ID))
		// The interruption came before this label's cleanup began, so all of its rows are orphaned.
		require.Equal(t, len(hosts), membershipCount(neverStarted.ID))

		require.NoError(t, ds.CleanupOrphanedLabelMembership(ctx))

		assert.Zero(t, membershipCount(interrupted.ID))
		assert.Zero(t, membershipCount(neverStarted.ID))
		assert.Equal(t, len(hosts), membershipCount(kept.ID))
	})

	t.Run("host reports a label after its deletion", func(t *testing.T) {
		deleted := newLabelWithAllHosts("orphaned-membership-reported-late")
		require.NoError(t, ds.DeleteLabel(ctx, deleted.ID))
		require.Eventually(t, func() bool { return membershipCount(deleted.ID) == 0 }, 10*time.Second, 50*time.Millisecond)
		require.NoError(t, ds.RecordLabelQueryExecutions(ctx, hosts[0], map[uint]*bool{deleted.ID: new(true)}, time.Now(), false))
		require.Equal(t, 1, membershipCount(deleted.ID))

		require.NoError(t, ds.CleanupOrphanedLabelMembership(ctx))

		assert.Zero(t, membershipCount(deleted.ID))
		assert.Equal(t, len(hosts), membershipCount(kept.ID))
	})
}

func testLabelsSummaryAndListTeamFiltering(t *testing.T, db *Datastore) {
	test.AddAllHostsLabel(t, db)

	// Only 'All Hosts' label should be returned
	labels, err := db.ListLabels(context.Background(), fleet.TeamFilter{}, fleet.ListOptions{}, false)
	require.NoError(t, err)
	require.Len(t, labels, 1)

	newLabels := []*fleet.LabelSpec{
		{
			Name:     "foo",
			Query:    "query foo",
			Platform: "platform",
		},
		{
			Name:     "bar",
			Query:    "query bar",
			Platform: "platform",
		},
		{
			Name:        "baz",
			Query:       "query baz",
			Description: "description baz",
			Platform:    "darwin",
		},
	}
	err = db.ApplyLabelSpecs(context.Background(), newLabels)
	require.Nil(t, err)

	team1, err := db.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := db.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	team3, err := db.NewTeam(context.Background(), &fleet.Team{Name: "team3"})
	require.NoError(t, err)

	team1Label, err := db.NewLabel(context.Background(), &fleet.Label{
		Name:                "t1 label",
		LabelMembershipType: fleet.LabelMembershipTypeManual,
		TeamID:              &team1.ID,
	})
	require.NoError(t, err)
	team2Label, err := db.NewLabel(context.Background(), &fleet.Label{
		Name:                "t2 label",
		LabelMembershipType: fleet.LabelMembershipTypeManual,
		TeamID:              &team2.ID,
	})
	require.NoError(t, err)

	// should only show global labels
	labels, err = db.ListLabels(context.Background(), fleet.TeamFilter{}, fleet.ListOptions{}, false)
	require.NoError(t, err)
	require.Len(t, labels, 4)
	labelsByID := make(map[uint]*fleet.Label)
	for _, l := range labels {
		labelsByID[l.ID] = l
	}

	// should show only global labels
	ls, err := db.LabelsSummary(context.Background(), fleet.TeamFilter{})
	require.NoError(t, err)
	require.Len(t, ls, 4)
	for _, l := range ls {
		assert.NotNil(t, labelsByID[l.ID])
		assert.Equal(t, labelsByID[l.ID].Name, l.Name)
		assert.Equal(t, labelsByID[l.ID].Description, l.Description)
		assert.Equal(t, labelsByID[l.ID].LabelType, l.LabelType)
	}

	_, err = db.NewLabel(context.Background(), &fleet.Label{
		Name:  "bing",
		Query: "query bing",
	})
	require.NoError(t, err)

	ls, err = db.LabelsSummary(context.Background(), fleet.TeamFilter{})
	require.NoError(t, err)
	require.Len(t, ls, 5)

	for _, tc := range []struct {
		name               string
		filter             fleet.TeamFilter
		expectedErr        error
		expectedTeamLabels map[*fleet.Team]*fleet.Label
	}{
		{
			name: "explicit global filter",
			filter: fleet.TeamFilter{
				User:   &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleObserver}}},
				TeamID: ptr.Uint(0),
			},
		},
		{
			name: "global role filtered to team",
			filter: fleet.TeamFilter{
				User:   &fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)},
				TeamID: &team1.ID,
			},
			expectedTeamLabels: map[*fleet.Team]*fleet.Label{team1: team1Label},
		},
		{
			name: "team role filtered to user-accessible team",
			filter: fleet.TeamFilter{
				User:   &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleObserverPlus}}},
				TeamID: &team1.ID,
			},
			expectedTeamLabels: map[*fleet.Team]*fleet.Label{team1: team1Label},
		},
		{
			name: "team role filtered to inaccessible team",
			filter: fleet.TeamFilter{
				User:   &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleObserverPlus}}},
				TeamID: &team2.ID,
			},
			expectedErr: errInaccessibleTeam,
		},
		{
			name: "global role with no team filter",
			filter: fleet.TeamFilter{
				User: &fleet.User{GlobalRole: ptr.String(fleet.RoleMaintainer)},
			},
			expectedTeamLabels: map[*fleet.Team]*fleet.Label{team1: team1Label, team2: team2Label},
		},
		{
			name: "single-team user with no team filter",
			filter: fleet.TeamFilter{
				User: &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleObserverPlus}}},
			},
			expectedTeamLabels: map[*fleet.Team]*fleet.Label{team1: team1Label},
		},
		{
			name: "multi-team user with no team filter, partial overlap with labels",
			filter: fleet.TeamFilter{
				User: &fleet.User{Teams: []fleet.UserTeam{
					{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleObserverPlus},
					{Team: fleet.Team{ID: team3.ID}, Role: fleet.RoleMaintainer},
				}},
			},
			expectedTeamLabels: map[*fleet.Team]*fleet.Label{team1: team1Label},
		},
		{
			name: "multi-team user with no team filter, full overlap with labels",
			filter: fleet.TeamFilter{
				User: &fleet.User{Teams: []fleet.UserTeam{
					{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleObserverPlus},
					{Team: fleet.Team{ID: team2.ID}, Role: fleet.RoleMaintainer},
				}},
			},
			expectedTeamLabels: map[*fleet.Team]*fleet.Label{team1: team1Label, team2: team2Label},
		},
	} {
		t.Run(tc.name+" summary", func(t *testing.T) {
			ls, err := db.LabelsSummary(context.Background(), tc.filter)
			if tc.expectedErr != nil {
				require.ErrorContains(t, err, tc.expectedErr.Error())
				return
			}
			require.NoError(t, err)
			require.Len(t, ls, 5+len(tc.expectedTeamLabels))

			foundTeamLabels := make(map[uint]fleet.LabelSummary)
			for _, l := range ls {
				if l.TeamID != nil {
					foundTeamLabels[*l.TeamID] = *l
				}
			}
			for team, label := range tc.expectedTeamLabels {
				foundLabel, labelInMap := foundTeamLabels[team.ID]
				require.Truef(t, labelInMap, "%s label should have been found", team.Name)
				require.Equalf(t, label.ID, foundLabel.ID, "Found team label %s label did not match expected (%s)", foundLabel.Name, label.Name)
			}
		})
		t.Run(tc.name+" list", func(t *testing.T) {
			ls, err := db.ListLabels(context.Background(), tc.filter, fleet.ListOptions{}, false)
			if tc.expectedErr != nil {
				require.ErrorContains(t, err, tc.expectedErr.Error())
				return
			}
			require.NoError(t, err)
			require.Len(t, ls, 5+len(tc.expectedTeamLabels))

			foundTeamLabels := make(map[uint]fleet.Label)
			for _, l := range ls {
				if l.TeamID != nil {
					foundTeamLabels[*l.TeamID] = *l
				}
			}
			for team, label := range tc.expectedTeamLabels {
				foundLabel, labelInMap := foundTeamLabels[team.ID]
				require.Truef(t, labelInMap, "%s label should have been found", team.Name)
				require.Equalf(t, label.ID, foundLabel.ID, "Found team label %s label did not match expected (%s)", foundLabel.Name, label.Name)
			}
		})
	}
}

func testListHostsInLabelIssues(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	for i := 0; i < 10; i++ {
		_, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}

	q := test.NewQuery(t, ds, nil, "query1", "select 1", 0, true)
	q2 := test.NewQuery(t, ds, nil, "query2", "select 1", 0, true)
	p, err := ds.NewGlobalPolicy(context.Background(), &user1.ID, fleet.PolicyPayload{
		Name:        q.Name,
		Query:       q.Query,
		Description: q.Description,
	})
	require.NoError(t, err)
	p2, err := ds.NewGlobalPolicy(context.Background(), &user1.ID, fleet.PolicyPayload{
		Name:        q2.Name,
		Query:       q2.Query,
		Description: q2.Description,
	})
	require.NoError(t, err)

	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 10)
	require.Len(t, hosts, 10)

	l1 := &fleet.LabelSpec{
		ID:    1,
		Name:  "label foo",
		Query: "query1",
	}
	err = ds.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{l1})
	require.Nil(t, err)

	for _, h := range hosts {
		err = ds.RecordLabelQueryExecutions(context.Background(), h, map[uint]*bool{l1.ID: ptr.Bool(true)}, time.Now(), false)
		require.NoError(t, err)
	}

	hosts = listHostsInLabelCheckCount(t, ds, filter, l1.ID, fleet.HostListOptions{}, 10)

	h1 := hosts[0]
	h2 := hosts[1]

	assert.Zero(t, h1.HostIssues.FailingPoliciesCount)
	assert.Zero(t, *h1.HostIssues.CriticalVulnerabilitiesCount)
	assert.Zero(t, h1.HostIssues.TotalIssuesCount)
	assert.Zero(t, h2.HostIssues.FailingPoliciesCount)
	assert.Zero(t, *h2.HostIssues.CriticalVulnerabilitiesCount)
	assert.Zero(t, h2.HostIssues.TotalIssuesCount)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h1, map[uint]*bool{p.ID: new(true)}, time.Now(), false, nil)))

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h2, map[uint]*bool{p.ID: new(false), p2.ID: new(false)}, time.Now(), false, nil)))
	checkLabelHostIssues(t, ds, l1.ID, filter, h2.ID, fleet.HostListOptions{}, 2, 0)

	// Add a critical vulnerability
	// seed software
	software := []fleet.Software{
		{Name: "foo0", Version: "0", Source: "chrome_extensions"}, // vulnerable
		{Name: "foo1", Version: "1", Source: "chrome_extensions"},
		{Name: "foo2", Version: "2", Source: "chrome_extensions"},
		{Name: "foo3", Version: "3", Source: "chrome_extensions"},
		{Name: "foo4", Version: "4", Source: "chrome_extensions"}, // vulnerable
		{Name: "foo5", Version: "5", Source: "chrome_extensions"}, // vulnerable
		{Name: "foo6", Version: "6", Source: "chrome_extensions"}, // vulnerable
		{Name: "foo7", Version: "7", Source: "chrome_extensions"}, // vulnerable
	}

	for i := 0; i < len(software); i++ {
		_, err := ds.UpdateHostSoftware(context.Background(), hosts[i].ID, software[:i+1])
		require.NoError(t, err)
	}

	softwareItems := make([]fleet.Software, 0, len(software))
	ctx := context.Background()
	require.NoError(t, sqlx.SelectContext(ctx, ds.reader(ctx), &softwareItems, "SELECT id, version FROM software"))
	require.Len(t, softwareItems, len(software))

	for _, sw := range softwareItems {
		_, err := ds.InsertSoftwareVulnerability(
			context.Background(), fleet.SoftwareVulnerability{
				CVE:        fmt.Sprintf("CVE-%s", sw.Version),
				SoftwareID: sw.ID,
			}, fleet.NVDSource,
		)
		require.NoError(t, err)
	}
	require.NoError(
		t, ds.InsertCVEMeta(
			ctx, []fleet.CVEMeta{
				{
					CVE:       "CVE-0",
					CVSSScore: ptr.Float64(2 * criticalCVSSScoreCutoff),
				},
				{
					CVE:       "CVE-3",
					CVSSScore: ptr.Float64(criticalCVSSScoreCutoff), // not critical
				},
				{
					CVE:       "CVE-4",
					CVSSScore: ptr.Float64(criticalCVSSScoreCutoff + 0.001),
				},
				{
					CVE:       "CVE-5",
					CVSSScore: ptr.Float64(criticalCVSSScoreCutoff + 0.01),
				},
				{
					CVE:       "CVE-6",
					CVSSScore: ptr.Float64(criticalCVSSScoreCutoff + 0.1),
				},
				{
					CVE:       "CVE-7",
					CVSSScore: ptr.Float64(criticalCVSSScoreCutoff + 1),
				},
			},
		),
	)
	// Populate critical vulnerabilities, which can be done with premium license.
	ctx = license.NewContext(ctx, &fleet.LicenseInfo{Tier: fleet.TierPremium})
	assert.NoError(t, ds.UpdateHostIssuesVulnerabilities(ctx))
	checkLabelHostIssues(t, ds, l1.ID, filter, hosts[6].ID, fleet.HostListOptions{}, 0, 4)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h2, map[uint]*bool{p.ID: new(true), p2.ID: new(false)}, time.Now(), false, nil)))
	checkLabelHostIssues(t, ds, l1.ID, filter, h2.ID, fleet.HostListOptions{}, 1, 1)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h2, map[uint]*bool{p.ID: new(true), p2.ID: new(true)}, time.Now(), false, nil)))
	checkLabelHostIssues(t, ds, l1.ID, filter, h2.ID, fleet.HostListOptions{}, 0, 1)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h1, map[uint]*bool{p.ID: new(false)}, time.Now(), false, nil)))
	checkLabelHostIssues(t, ds, l1.ID, filter, h1.ID, fleet.HostListOptions{}, 1, 1)

	checkLabelHostIssues(t, ds, l1.ID, filter, h1.ID, fleet.HostListOptions{DisableIssues: true}, 0, 0)
	checkLabelHostIssues(t, ds, l1.ID, filter, hosts[6].ID, fleet.HostListOptions{DisableIssues: true}, 0, 0)
}

func checkLabelHostIssues(
	t *testing.T, ds *Datastore, lid uint, filter fleet.TeamFilter, hid uint, opts fleet.HostListOptions,
	failingPoliciesExpected uint64, criticalVulnerabilitiesExpected uint64,
) {
	hosts := listHostsInLabelCheckCount(t, ds, filter, lid, opts, 10)
	foundH2 := false
	var foundHost *fleet.Host
	for _, host := range hosts {
		if host.ID == hid {
			foundH2 = true
			foundHost = host
			break
		}
	}
	require.True(t, foundH2)
	assert.Equal(t, failingPoliciesExpected, foundHost.HostIssues.FailingPoliciesCount)

	if opts.DisableIssues {
		assert.Nil(t, foundHost.HostIssues.CriticalVulnerabilitiesCount)
		assert.Zero(t, foundHost.HostIssues.TotalIssuesCount)
		return
	}
	assert.Equal(t, criticalVulnerabilitiesExpected, *foundHost.HostIssues.CriticalVulnerabilitiesCount)
	assert.Equal(t, failingPoliciesExpected+criticalVulnerabilitiesExpected, foundHost.HostIssues.TotalIssuesCount)

	hostById, err := ds.Host(context.Background(), hid)
	require.NoError(t, err)
	assert.Equal(t, failingPoliciesExpected, hostById.HostIssues.FailingPoliciesCount)
	assert.Equal(t, failingPoliciesExpected+criticalVulnerabilitiesExpected, hostById.HostIssues.TotalIssuesCount)
	assert.Equal(t, foundHost.HostIssues.CriticalVulnerabilitiesCount, hostById.HostIssues.CriticalVulnerabilitiesCount)
}

func testListHostsInLabelDiskEncryptionStatus(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	enableMacOSDiskEncryptionForTest(t, ds, nil)

	// seed hosts
	var hosts []*fleet.Host
	for i := 0; i < 10; i++ {
		h, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
		hosts = append(hosts, h)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
	}

	// set up data
	noTeamFVProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("filevault-1", "com.fleetdm.fleet.mdm.filevault", 0), nil)
	require.NoError(t, err)

	// verifying status
	upsertHostCPs([]*fleet.Host{hosts[0], hosts[1]}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	oneMinuteAfterThreshold := time.Now().Add(+1 * time.Minute)
	createDiskEncryptionRecord(ctx, ds, t, hosts[0], "key-1", true, oneMinuteAfterThreshold)
	createDiskEncryptionRecord(ctx, ds, t, hosts[1], "key-1", true, oneMinuteAfterThreshold)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// action required status
	upsertHostCPs(
		[]*fleet.Host{hosts[2], hosts[3]},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryVerifying, ctx, ds, t,
	)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[2].ID}, false, oneMinuteAfterThreshold)
	require.NoError(t, err)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[3].ID}, false, oneMinuteAfterThreshold)
	require.NoError(t, err)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// enforcing status

	// host profile status is `pending`
	upsertHostCPs(
		[]*fleet.Host{hosts[4]},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryPending, ctx, ds, t,
	)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// host profile status does not exist
	upsertHostCPs(
		[]*fleet.Host{hosts[5]},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		nil, ctx, ds, t,
	)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// host profile status is verifying but decryptable key field does not exist
	upsertHostCPs(
		[]*fleet.Host{hosts[6]},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryPending, ctx, ds, t,
	)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[6].ID}, false, oneMinuteAfterThreshold)
	require.NoError(t, err)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 3)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// failed status
	upsertHostCPs([]*fleet.Host{hosts[7], hosts[8]}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 3)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// removing enforcement status
	upsertHostCPs([]*fleet.Host{hosts[9]}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeRemove, &fleet.MDMDeliveryPending, ctx, ds, t)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 3)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 1)

	// verified status
	upsertHostCPs([]*fleet.Host{hosts[0]}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 3)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 1)
}

func testHostMembershipForLabels(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	//
	// Setup test
	// - h1 member of 'All hosts', 'Foobar' and 'Zoobar'
	// - h2 member of 'All hosts' and 'Foobar'
	// - h3 member of no labels
	//

	allHostsLabel, err := ds.NewLabel(ctx,
		&fleet.Label{
			Name:                "All hosts",
			Query:               "SELECT 1",
			LabelType:           fleet.LabelTypeBuiltIn,
			LabelMembershipType: fleet.LabelMembershipTypeDynamic,
		},
	)
	require.NoError(t, err)
	foobarLabel, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "Foobar",
		Query:               "SELECT 1;",
		LabelType:           fleet.LabelTypeRegular,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
	})
	require.NoError(t, err)
	zoobarLabel, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "Zoobar",
		Query:               "SELECT 2;",
		LabelType:           fleet.LabelTypeRegular,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
	})
	require.NoError(t, err)

	newHostFunc := func(name string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   new(name),
			NodeKey:         new(name),
			UUID:            name,
			Hostname:        "foo.local" + name,
		})
		require.NoError(t, err)
		return h
	}

	h1 := newHostFunc("h1")
	h2 := newHostFunc("h2")
	h3 := newHostFunc("h3")

	err = ds.RecordLabelQueryExecutions(ctx, h1, map[uint]*bool{
		allHostsLabel.ID: new(true),
		foobarLabel.ID:   new(true),
		zoobarLabel.ID:   new(true),
	}, time.Now(), false)
	require.NoError(t, err)
	err = ds.RecordLabelQueryExecutions(ctx, h2, map[uint]*bool{
		allHostsLabel.ID: new(true),
		foobarLabel.ID:   new(true),
	}, time.Now(), false)
	require.NoError(t, err)

	for _, tc := range []struct {
		name           string
		hostID         uint
		labelNames     []string
		expectedResult map[string]struct{}
	}{
		{
			name:           "h1 is member of all three labels",
			hostID:         h1.ID,
			labelNames:     []string{allHostsLabel.Name, foobarLabel.Name, zoobarLabel.Name},
			expectedResult: map[string]struct{}{allHostsLabel.Name: {}, foobarLabel.Name: {}, zoobarLabel.Name: {}},
		},
		{
			name:           "h1 is member of a subset of labels",
			hostID:         h1.ID,
			labelNames:     []string{allHostsLabel.Name, foobarLabel.Name},
			expectedResult: map[string]struct{}{allHostsLabel.Name: {}, foobarLabel.Name: {}},
		},
		{
			name:           "h2 is member of some but not all labels",
			hostID:         h2.ID,
			labelNames:     []string{allHostsLabel.Name, foobarLabel.Name, zoobarLabel.Name},
			expectedResult: map[string]struct{}{allHostsLabel.Name: {}, foobarLabel.Name: {}},
		},
		{
			name:           "nonexistent labels are not included",
			hostID:         h1.ID,
			labelNames:     []string{allHostsLabel.Name, "nonexistent-label"},
			expectedResult: map[string]struct{}{allHostsLabel.Name: {}},
		},
		{
			name:           "case-insensitive match preserves requested casing",
			hostID:         h1.ID,
			labelNames:     []string{"foobar", "ZOOBAR"},
			expectedResult: map[string]struct{}{"foobar": {}, "ZOOBAR": {}},
		},
		{
			name:           "nonexistent host returns empty result",
			hostID:         999,
			labelNames:     []string{allHostsLabel.Name},
			expectedResult: map[string]struct{}{},
		},
		{
			name:           "h3 is member of no labels",
			hostID:         h3.ID,
			labelNames:     []string{allHostsLabel.Name, foobarLabel.Name},
			expectedResult: map[string]struct{}{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := ds.HostMembershipForLabels(ctx, tc.hostID, tc.labelNames)
			require.NoError(t, err)
			if tc.expectedResult == nil {
				require.Nil(t, result)
			} else {
				require.Equal(t, tc.expectedResult, result)
			}
		})
	}
}

func testLabelsListHostsInLabelOSSettings(t *testing.T, db *Datastore) {
	h1, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("1"),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		Platform:        "windows",
	})
	require.NoError(t, err)

	h2, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("2"),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		Hostname:        "bar.local",
		Platform:        "windows",
	})
	require.NoError(t, err)
	h3, err := db.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("3"),
		NodeKey:         ptr.String("3"),
		UUID:            "3",
		Hostname:        "baz.local",
		Platform:        "centos",
	})
	require.NoError(t, err)

	l1 := &fleet.LabelSpec{
		ID:    1,
		Name:  "label foo",
		Query: "query1",
	}
	err = db.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{l1})
	require.Nil(t, err)

	filter := fleet.TeamFilter{User: test.UserAdmin}
	// add all hosts to label
	for _, h := range []*fleet.Host{h1, h2, h3} {
		require.NoError(t, db.RecordLabelQueryExecutions(context.Background(), h, map[uint]*bool{l1.ID: ptr.Bool(true)}, time.Now(), false))
	}

	// turn on disk encryption
	ac, err := db.AppConfig(context.Background())
	require.NoError(t, err)
	setAppConfigDiskEncryptionForTest(ac, true)
	require.NoError(t, db.SaveAppConfig(context.Background(), ac))

	// add two hosts to MDM to enforce disk encryption, fleet doesn't enforce settings on centos so h3 is not included
	for _, h := range []*fleet.Host{h1, h2} {
		windowsEnroll(t, db, h)
		require.NoError(t, db.SetOrUpdateMDMData(context.Background(), h.ID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
	}
	// add disk encryption key for h1
	_, err = db.SetOrUpdateHostDiskEncryptionKey(context.Background(), h1, "test-key", "", ptr.Bool(true))
	require.NoError(t, err)
	// add disk encryption for h1
	require.NoError(t, db.SetOrUpdateHostDisksEncryption(context.Background(), h1.ID, true, nil))

	checkHosts := func(t *testing.T, gotHosts []*fleet.Host, expectedIDs []uint) {
		require.Len(t, gotHosts, len(expectedIDs))
		for _, h := range gotHosts {
			require.Contains(t, expectedIDs, h.ID)
		}
	}

	// baseline no filter
	hosts := listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{}, 3)
	checkHosts(t, hosts, []uint{h1.ID, h2.ID, h3.ID})

	t.Run("os_settings_disk_encryption", func(t *testing.T) {
		hosts = listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 1)
		checkHosts(t, hosts, []uint{h1.ID})
		hosts = listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 1)
		checkHosts(t, hosts, []uint{h2.ID})
	})

	t.Run("os_settings", func(t *testing.T) {
		hosts = listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsVerified}, 1)
		checkHosts(t, hosts, []uint{h1.ID})
		hosts = listHostsInLabelCheckCount(t, db, filter, l1.ID, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsPending}, 1)
		checkHosts(t, hosts, []uint{h2.ID})
	})
}

func testAddDeleteLabelsToFromHost(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	host1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("1"),
		NodeKey:       ptr.String("1"),
		UUID:          "1",
		Hostname:      "foo.local",
		Platform:      "darwin",
	})
	require.NoError(t, err)
	host2, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("2"),
		NodeKey:       ptr.String("2"),
		UUID:          "2",
		Hostname:      "bar.local",
		Platform:      "windows",
	})
	require.NoError(t, err)

	err = ds.AddLabelsToHost(ctx, host1.ID, nil)
	require.NoError(t, err)
	err = ds.RemoveLabelsFromHost(ctx, host1.ID, nil)
	require.NoError(t, err)

	label1, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "label1",
		Query:               "SELECT 1;",
		LabelType:           fleet.LabelTypeRegular,
		LabelMembershipType: fleet.LabelMembershipTypeManual,
	})
	require.NoError(t, err)
	label2, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "label2",
		Query:               "SELECT 2;",
		LabelType:           fleet.LabelTypeRegular,
		LabelMembershipType: fleet.LabelMembershipTypeManual,
	})
	require.NoError(t, err)

	// Removing a label and multiple labels that the host is not a member of.
	err = ds.RemoveLabelsFromHost(ctx, host1.ID, []uint{label1.ID})
	require.NoError(t, err)
	err = ds.RemoveLabelsFromHost(ctx, host1.ID, []uint{label1.ID, label2.ID})
	require.NoError(t, err)

	filter := fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}}

	// Adding and removing labels.
	err = ds.AddLabelsToHost(ctx, host1.ID, []uint{label1.ID})
	require.NoError(t, err)
	lbl, hids, err := ds.Label(ctx, label1.ID, filter)
	require.NoError(t, err)
	require.Equal(t, label1.ID, lbl.ID)
	require.ElementsMatch(t, []uint{host1.ID}, hids)
	getLabelUpdatedAt := func(updatedAt *time.Time) func(q sqlx.ExtContext) error {
		return func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, updatedAt, `SELECT updated_at FROM label_membership WHERE host_id = ? AND label_id = ?`, host1.ID, label1.ID)
		}
	}
	var labelUpdatedAt1 time.Time
	ExecAdhocSQL(t, ds, getLabelUpdatedAt(&labelUpdatedAt1))
	time.Sleep(1 * time.Second)
	// Add a label that the host is already member of.
	err = ds.AddLabelsToHost(ctx, host1.ID, []uint{label1.ID})
	require.NoError(t, err)
	var labelUpdatedAt2 time.Time
	ExecAdhocSQL(t, ds, getLabelUpdatedAt(&labelUpdatedAt2))
	require.True(t, labelUpdatedAt2.After(labelUpdatedAt1))
	labels, err := ds.ListLabelsForHost(ctx, host1.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "label1", labels[0].Name)
	labels2, err := ds.ListLabelsForHost(ctx, host2.ID)
	require.NoError(t, err)
	require.Empty(t, labels2)

	// Removing a label that the host is a member of
	// and one that the host is not a member of.
	err = ds.RemoveLabelsFromHost(ctx, host1.ID, []uint{label1.ID, label2.ID})
	require.NoError(t, err)
	labels, err = ds.ListLabelsForHost(ctx, host1.ID)
	require.NoError(t, err)
	require.Empty(t, labels)

	// Add and remove multiple labels.
	err = ds.AddLabelsToHost(ctx, host1.ID, []uint{label1.ID, label2.ID})
	require.NoError(t, err)
	labels, err = ds.ListLabelsForHost(ctx, host1.ID)
	require.NoError(t, err)
	require.Len(t, labels, 2)

	err = ds.AddLabelsToHost(ctx, host2.ID, []uint{label1.ID})
	require.NoError(t, err)
	labels, err = ds.ListLabelsForHost(ctx, host2.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)

	lbl, hids, err = ds.Label(ctx, label1.ID, filter)
	require.NoError(t, err)
	require.Equal(t, label1.ID, lbl.ID)
	require.ElementsMatch(t, []uint{host1.ID, host2.ID}, hids)

	err = ds.RemoveLabelsFromHost(ctx, host1.ID, []uint{label1.ID, label2.ID})
	require.NoError(t, err)
	labels, err = ds.ListLabelsForHost(ctx, host1.ID)
	require.NoError(t, err)
	require.Empty(t, labels)
}

func labelIDFromName(t *testing.T, ds fleet.Datastore, name string) uint {
	allLbls, err := ds.ListLabels(context.Background(), fleet.TeamFilter{User: test.UserAdmin}, fleet.ListOptions{}, false)
	require.Nil(t, err)
	for _, lbl := range allLbls {
		if lbl.Name == name {
			return lbl.ID
		}
	}
	return 0
}

func testSaveLabelMembership(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	filter := fleet.TeamFilter{User: test.UserAdmin}

	host1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("1"),
		NodeKey:       ptr.String("1"),
		UUID:          "1",
		Hostname:      "foo.local",
		Platform:      "darwin",
	})
	require.NoError(t, err)
	host2, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("2"),
		NodeKey:       ptr.String("2"),
		UUID:          "2",
		Hostname:      "bar.local",
		Platform:      "windows",
	})
	require.NoError(t, err)
	// hosts 2 and 3 have the same hostname
	host3, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("3"),
		NodeKey:       ptr.String("3"),
		UUID:          "3",
		Hostname:      "bar.local",
		Platform:      "windows",
	})
	require.NoError(t, err)

	label1, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "label1",
		Query:               "",
		LabelType:           fleet.LabelTypeRegular,
		LabelMembershipType: fleet.LabelMembershipTypeManual,
	})
	require.NoError(t, err)

	// add hosts 1 and 2 to the label
	label, hostIDs, err := ds.SaveLabel(ctx, label1, []uint{host1.ID, host2.ID}, filter)
	require.NoError(t, err)

	require.Equal(t, label.HostCount, 2)

	// expect hosts 1 and 2 to be in the label, but not 3
	require.NoError(t, err)
	// correct hosts were added to label
	require.Len(t, hostIDs, 2)
	require.Equal(t, host1.ID, hostIDs[0])
	require.Equal(t, host2.ID, hostIDs[1])

	labelSpec, err := ds.GetLabelSpec(ctx, fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}, label1.Name)
	require.NoError(t, err)
	// label.Hosts contains hostnames
	require.Len(t, labelSpec.Hosts, 2)
	require.Equal(t, strconv.Itoa(int(host1.ID)), labelSpec.Hosts[0]) //nolint:gosec // dismiss G115
	require.Equal(t, strconv.Itoa(int(host2.ID)), labelSpec.Hosts[1]) //nolint:gosec // dismiss G115

	labels, err := ds.ListLabelsForHost(ctx, host1.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "label1", labels[0].Name)

	labels, err = ds.ListLabelsForHost(ctx, host2.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "label1", labels[0].Name)

	labels, err = ds.ListLabelsForHost(ctx, host3.ID)
	require.NoError(t, err)
	require.Len(t, labels, 0)

	// modify the label to contain hosts 1 and 3, confirm
	label, _, err = ds.SaveLabel(ctx, label1, []uint{host1.ID, host3.ID}, filter)
	require.NoError(t, err)

	require.Equal(t, label.HostCount, 2)

	labels, err = ds.ListLabelsForHost(ctx, host1.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "label1", labels[0].Name)

	labels, err = ds.ListLabelsForHost(ctx, host2.ID)
	require.NoError(t, err)
	require.Len(t, labels, 0)

	labels, err = ds.ListLabelsForHost(ctx, host3.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "label1", labels[0].Name)

	// modify the label to contain hosts 2 and 3, confirm
	label, _, err = ds.SaveLabel(ctx, label1, []uint{host2.ID, host3.ID}, filter)
	require.NoError(t, err)

	require.Equal(t, label.HostCount, 2)

	labels, err = ds.ListLabelsForHost(ctx, host1.ID)
	require.NoError(t, err)
	require.Len(t, labels, 0)

	labels, err = ds.ListLabelsForHost(ctx, host2.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "label1", labels[0].Name)

	labels, err = ds.ListLabelsForHost(ctx, host3.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "label1", labels[0].Name)

	// modify the label to contain no hosts, confirm
	label, _, err = ds.SaveLabel(ctx, label1, []uint{}, filter)
	require.NoError(t, err)
	require.Equal(t, label.HostCount, 0)

	labels, err = ds.ListLabelsForHost(ctx, host1.ID)
	require.NoError(t, err)
	require.Len(t, labels, 0)

	labels, err = ds.ListLabelsForHost(ctx, host2.ID)
	require.NoError(t, err)
	require.Len(t, labels, 0)

	labels, err = ds.ListLabelsForHost(ctx, host3.ID)
	require.NoError(t, err)
	require.Len(t, labels, 0)

	// modify the label to contain all 3 hosts, confirm
	label, hostIDs, err = ds.SaveLabel(ctx, label1, []uint{host1.ID, host2.ID, host3.ID}, filter)
	require.NoError(t, err)

	require.Equal(t, label.HostCount, 3)

	labels, err = ds.ListLabelsForHost(ctx, host1.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "label1", labels[0].Name)

	labels, err = ds.ListLabelsForHost(ctx, host2.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "label1", labels[0].Name)

	labels, err = ds.ListLabelsForHost(ctx, host3.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "label1", labels[0].Name)

	require.NoError(t, err)
	require.Len(t, hostIDs, 3)
	require.Equal(t, host1.ID, hostIDs[0])
	// 2 and 3 have same name
	require.Equal(t, host2.ID, hostIDs[1])
	require.Equal(t, host3.ID, hostIDs[2])

	labelSpec, err = ds.GetLabelSpec(ctx, fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}, label1.Name)
	require.NoError(t, err)

	// label.Hosts contains hostnames
	require.Len(t, labelSpec.Hosts, 3)
	require.Equal(t, strconv.Itoa(int(host1.ID)), labelSpec.Hosts[0]) //nolint:gosec // dismiss G115
	require.Equal(t, strconv.Itoa(int(host2.ID)), labelSpec.Hosts[1]) //nolint:gosec // dismiss G115
	require.Equal(t, strconv.Itoa(int(host3.ID)), labelSpec.Hosts[2]) //nolint:gosec // dismiss G115

	// Test team label host validation behavior
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1_membership"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2_membership"})
	require.NoError(t, err)

	// Create hosts on different teams
	hostTeam1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("team1host"),
		NodeKey:       ptr.String("team1host"),
		UUID:          "team1host",
		Hostname:      "team1host.local",
		Platform:      "darwin",
		TeamID:        &team1.ID,
	})
	require.NoError(t, err)
	hostTeam2, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("team2host"),
		NodeKey:       ptr.String("team2host"),
		UUID:          "team2host",
		Hostname:      "team2host.local",
		Platform:      "darwin",
		TeamID:        &team2.ID,
	})
	require.NoError(t, err)
	hostNoTeam, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("noteamhost"),
		NodeKey:       ptr.String("noteamhost"),
		UUID:          "noteamhost",
		Hostname:      "noteamhost.local",
		Platform:      "darwin",
		TeamID:        nil,
	})
	require.NoError(t, err)

	// Create a team label
	teamLabel, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "team1-membership-label",
		LabelType:           fleet.LabelTypeRegular,
		LabelMembershipType: fleet.LabelMembershipTypeManual,
		TeamID:              &team1.ID,
	})
	require.NoError(t, err)

	// Adding a team1 host to a team1 label should succeed
	teamLabelResult, teamHostIDs, err := ds.SaveLabel(ctx, teamLabel, []uint{hostTeam1.ID}, filter)
	require.NoError(t, err)
	require.Equal(t, 1, teamLabelResult.HostCount)
	require.Len(t, teamHostIDs, 1)
	require.Equal(t, hostTeam1.ID, teamHostIDs[0])

	// Adding a team2 host to a team1 label should fail
	_, _, err = ds.SaveLabel(ctx, teamLabel, []uint{hostTeam2.ID}, filter)
	require.Error(t, err)
	require.ErrorIs(t, err, errLabelMismatchHostTeam)

	// Adding a no-team host to a team1 label should fail
	_, _, err = ds.SaveLabel(ctx, teamLabel, []uint{hostNoTeam.ID}, filter)
	require.Error(t, err)
	require.ErrorIs(t, err, errLabelMismatchHostTeam)

	// Adding mixed hosts (team1 + team2) to a team1 label should fail
	_, _, err = ds.SaveLabel(ctx, teamLabel, []uint{hostTeam1.ID, hostTeam2.ID}, filter)
	require.Error(t, err)
	require.ErrorIs(t, err, errLabelMismatchHostTeam)

	// Global label can have hosts from any team
	globalMembershipLabel, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "global-membership-label",
		LabelType:           fleet.LabelTypeRegular,
		LabelMembershipType: fleet.LabelMembershipTypeManual,
		TeamID:              nil,
	})
	require.NoError(t, err)

	globalLabelResult, globalHostIDs, err := ds.SaveLabel(ctx, globalMembershipLabel, []uint{hostTeam1.ID, hostTeam2.ID, hostNoTeam.ID}, filter)
	require.NoError(t, err)
	require.Equal(t, 3, globalLabelResult.HostCount)
	require.Len(t, globalHostIDs, 3)
}

func testNewManualLabel(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	filter := fleet.TeamFilter{User: test.UserAdmin}
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)
	teamHost := test.NewHost(t, ds, "team-host", "", "team-host-key", "team-host-uuid", time.Now(), test.WithTeamID(team.ID))
	otherHost := test.NewHost(t, ds, "other-host", "", "other-host-key", "other-host-uuid", time.Now())

	t.Run("more hosts than fit in one statement", func(t *testing.T) {
		// label_membership has no foreign key to hosts, so only the first ID needs to be a real host.
		const hostCount = 40_000
		var manyHostIDs []uint
		for i := range uint(hostCount) {
			manyHostIDs = append(manyHostIDs, otherHost.ID+i)
		}
		manyHostIDs = append(manyHostIDs, otherHost.ID) // duplicate in a different batch

		label, hostIDs, err := ds.NewManualLabel(ctx, &fleet.Label{Name: "many", LabelMembershipType: fleet.LabelMembershipTypeManual}, manyHostIDs, filter)
		require.NoError(t, err)
		require.Len(t, hostIDs, hostCount)

		_, hostIDs, err = ds.SaveLabel(ctx, label, manyHostIDs, filter)
		require.NoError(t, err)
		require.Len(t, hostIDs, hostCount)
	})

	t.Run("label is not created when adding hosts fails", func(t *testing.T) {
		label := &fleet.Label{Name: "wrong fleet", LabelMembershipType: fleet.LabelMembershipTypeManual, TeamID: &team.ID}
		_, _, err := ds.NewManualLabel(ctx, label, []uint{teamHost.ID, otherHost.ID}, filter)
		require.ErrorIs(t, err, errLabelMismatchHostTeam)

		// The name would be taken if the failed call had left the label behind.
		_, hostIDs, err := ds.NewManualLabel(ctx, label, []uint{teamHost.ID}, filter)
		require.NoError(t, err)
		require.Equal(t, []uint{teamHost.ID}, hostIDs)
	})
}

func testApplyLabelSpecsForSerialUUID(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	host1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("1"),
		NodeKey:        ptr.String("1"),
		UUID:           "1",
		Hostname:       "foo.local",
		HardwareSerial: "hwd1",
		Platform:       "darwin",
	})
	require.NoError(t, err)
	host2, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("2"),
		NodeKey:        ptr.String("2"),
		UUID:           "2",
		Hostname:       "bar.local",
		HardwareSerial: "hwd2",
		Platform:       "windows",
	})
	require.NoError(t, err)
	host3, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("3"),
		NodeKey:        ptr.String("3"),
		UUID:           "uuid3",
		Hostname:       "baz.local",
		HardwareSerial: "hwd3",
		Platform:       "windows",
	})
	require.NoError(t, err)
	host4, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("4"),
		NodeKey:        ptr.String("4"),
		UUID:           "uuid4",
		Hostname:       "boop.local",
		HardwareSerial: "hwd4",
		Platform:       "linux",
	})
	require.NoError(t, err)

	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{
			Name:                "label1",
			LabelMembershipType: fleet.LabelMembershipTypeManual,
			Hosts: []string{
				"foo.local", // host1's hostname, which isn't a label host identifier
				"hwd2",
				"uuid3",
				strconv.Itoa(int(host4.ID)), //nolint:gosec // dismiss G115
			},
		},
	})
	require.NoError(t, err)

	hosts, err := ds.ListHostsInLabel(ctx, fleet.TeamFilter{User: test.UserAdmin}, 1, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 3)
	require.Equal(t, host2.ID, hosts[0].ID)
	require.Equal(t, host3.ID, hosts[1].ID)
	require.Equal(t, host4.ID, hosts[2].ID)

	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{
			Name:                "label1",
			LabelMembershipType: fleet.LabelMembershipTypeManual,
			Hosts:               []string{"hwd1"},
		},
	})
	require.NoError(t, err)
	hosts, err = ds.ListHostsInLabel(ctx, fleet.TeamFilter{User: test.UserAdmin}, 1, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, host1.ID, hosts[0].ID)
}

func testApplyLabelSpecsWithPlatformChange(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create hosts with different platforms
	hostDarwin1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("darwin1"),
		NodeKey:        ptr.String("darwin1"),
		UUID:           "darwin-uuid-1",
		Hostname:       "darwin1.local",
		HardwareSerial: "darwin-serial-1",
		Platform:       "darwin",
	})
	require.NoError(t, err)

	hostDarwin2, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("darwin2"),
		NodeKey:        ptr.String("darwin2"),
		UUID:           "darwin-uuid-2",
		Hostname:       "darwin2.local",
		HardwareSerial: "darwin-serial-2",
		Platform:       "darwin",
	})
	require.NoError(t, err)

	hostWindows1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("windows1"),
		NodeKey:        ptr.String("windows1"),
		UUID:           "windows-uuid-1",
		Hostname:       "windows1.local",
		HardwareSerial: "windows-serial-1",
		Platform:       "windows",
	})
	require.NoError(t, err)

	hostLinux1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("linux1"),
		NodeKey:        ptr.String("linux1"),
		UUID:           "linux-uuid-1",
		Hostname:       "linux1.local",
		HardwareSerial: "linux-serial-1",
		Platform:       "linux",
	})
	require.NoError(t, err)

	// Test 1: Create a dynamic label for darwin platform
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{
			Name:                "platform_test_label",
			Description:         "Test label for platform changes",
			Query:               "select 1",
			Platform:            "darwin",
			LabelMembershipType: fleet.LabelMembershipTypeDynamic,
		},
	})
	require.NoError(t, err)

	// Get the label ID
	labels, err := ds.LabelsByName(ctx, []string{"platform_test_label"}, fleet.TeamFilter{})
	require.NoError(t, err)
	label := labels["platform_test_label"]
	require.NotNil(t, label)
	require.Equal(t, "darwin", label.Platform)

	// Add hosts to the label to simulate existing memberships
	require.NoError(t, ds.RecordLabelQueryExecutions(ctx, hostDarwin1, map[uint]*bool{label.ID: ptr.Bool(true)}, time.Now(), false))
	require.NoError(t, ds.RecordLabelQueryExecutions(ctx, hostDarwin2, map[uint]*bool{label.ID: ptr.Bool(true)}, time.Now(), false))
	require.NoError(t, ds.RecordLabelQueryExecutions(ctx, hostWindows1, map[uint]*bool{label.ID: ptr.Bool(true)}, time.Now(), false))
	require.NoError(t, ds.RecordLabelQueryExecutions(ctx, hostLinux1, map[uint]*bool{label.ID: ptr.Bool(true)}, time.Now(), false))

	// Verify all hosts are in the label
	hosts, err := ds.ListHostsInLabel(ctx, fleet.TeamFilter{User: test.UserAdmin}, label.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 4)

	// Test 2: Change platform to windows - all memberships are cleared
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{
			Name:                "platform_test_label",
			Description:         "Test label for platform changes",
			Query:               "select 1",
			Platform:            "windows",
			LabelMembershipType: fleet.LabelMembershipTypeDynamic,
		},
	})
	require.NoError(t, err)

	// All memberships should be cleared (label query will repopulate with windows hosts on next execution)
	hosts, err = ds.ListHostsInLabel(ctx, fleet.TeamFilter{User: test.UserAdmin}, label.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 0)
	// Re-seed membership to ensure this step exercises clearing again
	require.NoError(t, ds.RecordLabelQueryExecutions(ctx, hostWindows1, map[uint]*bool{label.ID: ptr.Bool(true)}, time.Now(), false))

	// Test 3: Change platform to empty (all platforms) - all memberships are cleared
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{
			Name:                "platform_test_label",
			Description:         "Test label for platform changes",
			Query:               "select 1",
			Platform:            "",
			LabelMembershipType: fleet.LabelMembershipTypeDynamic,
		},
	})
	require.NoError(t, err)

	// All memberships should be cleared (label query will repopulate on next execution)
	hosts, err = ds.ListHostsInLabel(ctx, fleet.TeamFilter{User: test.UserAdmin}, label.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 0)

	// Add all hosts back
	for _, h := range []*fleet.Host{hostDarwin1, hostDarwin2, hostLinux1} {
		require.NoError(t, ds.RecordLabelQueryExecutions(ctx, h, map[uint]*bool{label.ID: ptr.Bool(true)}, time.Now(), false))
	}

	// Test 4: Change from empty to specific platform (linux) - all memberships are cleared
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{
			Name:                "platform_test_label",
			Description:         "Test label for platform changes",
			Query:               "select 1",
			Platform:            "linux",
			LabelMembershipType: fleet.LabelMembershipTypeDynamic,
		},
	})
	require.NoError(t, err)

	// All memberships should be cleared (label query will repopulate with linux hosts on next execution)
	hosts, err = ds.ListHostsInLabel(ctx, fleet.TeamFilter{User: test.UserAdmin}, label.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 0)
}

type TestHostVitalsLabel struct {
	fleet.Label
}

func (t *TestHostVitalsLabel) CalculateHostVitalsQuery() (string, []interface{}, error) {
	return "SELECT %s FROM %s JOIN host_users ON (host_users.host_id = hosts.id) WHERE host_users.username = ?", []interface{}{"user1"}, nil
}

func (t *TestHostVitalsLabel) GetLabel() *fleet.Label {
	return &t.Label
}

func testUpdateLabelMembershipByHostCriteria(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	hosts := make([]*fleet.Host, 4)
	for i := 1; i <= 4; i++ {
		var teamID *uint
		if i == 1 || i == 2 {
			teamID = &team1.ID
		} else if i == 3 {
			teamID = &team2.ID
		}

		host, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:  ptr.String(fmt.Sprintf("%d", i)),
			NodeKey:        ptr.String(fmt.Sprintf("%d", i)),
			UUID:           fmt.Sprintf("uuid%d", i),
			Hostname:       fmt.Sprintf("host%d.local", i),
			HardwareSerial: fmt.Sprintf("hwd%d", i),
			Platform:       "darwin",
			TeamID:         teamID,
		})
		require.NoError(t, err)
		hosts[i-1] = host
	}
	// Add users to the hosts
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
		INSERT INTO host_users (host_id, uid, username) VALUES
		(?, ?, ?),
		(?, ?, ?),
		(?, ?, ?),
		(?, ?, ?),
		(?, ?, ?)`,
			hosts[0].ID, 1, "user1",
			hosts[1].ID, 2, "user2",
			hosts[2].ID, 1, "user1",
			hosts[2].ID, 3, "user3",
			hosts[3].ID, 3, "user3")
		return err
	})

	criteria, err := json.Marshal(&fleet.HostVitalCriteria{
		Vital: ptr.String("username"),
		Value: ptr.String("user1"),
	})
	require.NoError(t, err)

	var ids []uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		for _, teamID := range []*uint{nil, &team1.ID, &team2.ID} {
			result, err := q.ExecContext(context.Background(),
				"INSERT INTO labels (name, description, platform, label_type, label_membership_type, query, team_id) VALUES (?, ?, ?, ?, ?, ?, ?)",
				fmt.Sprintf("test host vitals label %d", ptr.ValOrZero(teamID)), "test", "", fleet.LabelTypeRegular, fleet.LabelMembershipTypeHostVitals, "", teamID)
			if err != nil {
				return err
			}
			id64, err := result.LastInsertId()
			if err != nil {
				return err
			}
			ids = append(ids, uint(id64)) // nolint:gosec
		}
		return nil
	})

	testCases := []struct {
		LabelID       uint
		TeamID        *uint
		BeforeHostIDs []uint
		AfterHostIDs  []uint
	}{
		{
			ids[0],
			nil,
			[]uint{hosts[0].ID, hosts[2].ID}, // Only hosts 1 and 3 should match the criteria (user1)
			[]uint{hosts[1].ID, hosts[2].ID, hosts[3].ID}, // Only hosts 2, 3 and 4 should match the criteria (user1)
		},
		{
			ids[1],
			&team1.ID,
			[]uint{hosts[0].ID}, // Only host 1 is on the team affected by the label
			[]uint{hosts[1].ID}, // Only host 2 is on the team affected by the label after vitals changes
		},
	}

	makeLabel := func(id uint, teamID *uint) *TestHostVitalsLabel {
		return &TestHostVitalsLabel{
			Label: fleet.Label{
				ID:                  id,
				TeamID:              teamID,
				Name:                fmt.Sprintf("Test Host Vitals Label %d", ptr.ValOrZero(teamID)),
				LabelType:           fleet.LabelTypeRegular,
				LabelMembershipType: fleet.LabelMembershipTypeHostVitals,
				HostVitalsCriteria:  ptr.RawMessage(criteria),
			},
		}
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}

	for _, tt := range testCases {
		updatedLabel, changedHostIDs, err := ds.UpdateLabelMembershipByHostCriteria(ctx, makeLabel(tt.LabelID, tt.TeamID))
		require.NoError(t, err)
		require.Equal(t, len(tt.BeforeHostIDs), updatedLabel.HostCount)
		// fresh label: every member is newly added, so all report as changed
		require.ElementsMatch(t, tt.BeforeHostIDs, changedHostIDs)

		// Check that the label has the correct hosts
		hostsInLabel, err := ds.ListHostsInLabel(ctx, filter, tt.LabelID, fleet.HostListOptions{})
		require.NoError(t, err)
		require.Len(t, hostsInLabel, len(tt.BeforeHostIDs))
		labelHostIDs := make([]uint, 0, len(hostsInLabel))
		for _, host := range hostsInLabel {
			labelHostIDs = append(labelHostIDs, host.ID)
		}
		require.ElementsMatch(t, tt.BeforeHostIDs, labelHostIDs)
	}

	// Update host users.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
		INSERT INTO host_users (host_id, uid, username) VALUES
		(?, ?, ?),
		(?, ?, ?),
		(?, ?, ?) ON DUPLICATE KEY UPDATE username = VALUES(username), uid = VALUES(uid)`,
			hosts[0].ID, 2, "user2",
			hosts[1].ID, 1, "user1",
			hosts[3].ID, 1, "user1")
		return err
	})
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
		DELETE FROM host_users WHERE host_id = ? AND uid = ?`,
			hosts[0].ID, 1) // Remove user1 from host 1
		return err
	})

	for _, tt := range testCases {
		updatedLabel, changedHostIDs, err := ds.UpdateLabelMembershipByHostCriteria(ctx, makeLabel(tt.LabelID, tt.TeamID))
		require.NoError(t, err)
		require.Equal(t, len(tt.AfterHostIDs), updatedLabel.HostCount)
		// hosts whose membership value changed = symmetric difference
		require.ElementsMatch(t, symmetricDiff(tt.BeforeHostIDs, tt.AfterHostIDs), changedHostIDs,
			"changed host IDs must be exactly the added and removed hosts")

		// Check that the label has the correct hosts
		hostsInLabel, err := ds.ListHostsInLabel(ctx, filter, tt.LabelID, fleet.HostListOptions{})
		require.NoError(t, err)
		require.Len(t, hostsInLabel, len(tt.AfterHostIDs))
		labelHostIDs := make([]uint, 0, len(hostsInLabel))
		for _, host := range hostsInLabel {
			labelHostIDs = append(labelHostIDs, host.ID)
		}
		require.ElementsMatch(t, tt.AfterHostIDs, labelHostIDs)
	}
}

// testUpdateLabelMembershipByHostCriteriaIDP exercises the real IdP foreign
// vital query (end_user_idp_group) for both global and fleet/team-scoped host
// vitals labels. This is the path that broke in #46869: fleet-scoped IdP labels
// never got any hosts.
func testUpdateLabelMembershipByHostCriteriaIDP(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "idp-team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "idp-team2"})
	require.NoError(t, err)

	// host1 -> team1, host2 -> team2, host3 -> no team (global).
	hosts := make([]*fleet.Host, 3)
	teamIDs := []*uint{&team1.ID, &team2.ID, nil}
	for i := range 3 {
		host, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:  new(fmt.Sprintf("idp-%d", i)),
			NodeKey:        new(fmt.Sprintf("idp-%d", i)),
			UUID:           fmt.Sprintf("idp-uuid%d", i),
			Hostname:       fmt.Sprintf("idp-host%d.local", i),
			HardwareSerial: fmt.Sprintf("idp-hwd%d", i),
			Platform:       "darwin",
			TeamID:         teamIDs[i],
		})
		require.NoError(t, err)
		hosts[i] = host
	}

	// Create a SCIM user per host, all in the "Engineering" IdP group.
	scimUserIDs := make([]uint, 3)
	for i := range 3 {
		id, err := ds.CreateScimUser(ctx, &fleet.ScimUser{
			UserName: fmt.Sprintf("idp-user%d", i),
			Active:   new(true),
		})
		require.NoError(t, err)
		scimUserIDs[i] = id
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				"INSERT INTO host_scim_user (host_id, scim_user_id) VALUES (?, ?)",
				hosts[i].ID, id)
			return err
		})
	}
	_, err = ds.CreateScimGroup(ctx, &fleet.ScimGroup{
		DisplayName: "Engineering",
		ScimUsers:   scimUserIDs,
	})
	require.NoError(t, err)

	criteria, err := json.Marshal(&fleet.HostVitalCriteria{
		Vital: new("end_user_idp_group"),
		Value: new("Engineering"),
	})
	require.NoError(t, err)
	raw := json.RawMessage(criteria)

	newIDPLabel := func(name string, teamID *uint) *fleet.Label {
		lbl, err := ds.NewLabel(ctx, &fleet.Label{
			Name:                name,
			TeamID:              teamID,
			LabelType:           fleet.LabelTypeRegular,
			LabelMembershipType: fleet.LabelMembershipTypeHostVitals,
			HostVitalsCriteria:  &raw,
		})
		require.NoError(t, err)
		return lbl
	}

	globalLabel := newIDPLabel("idp-global", nil)
	team1Label := newIDPLabel("idp-team1-label", &team1.ID)

	filter := fleet.TeamFilter{User: test.UserAdmin}

	// Global label: all three hosts (all SCIM users are in "Engineering").
	updated, _, err := ds.UpdateLabelMembershipByHostCriteria(ctx, globalLabel)
	require.NoError(t, err)
	require.Equal(t, 3, updated.HostCount)
	globalHosts, err := ds.ListHostsInLabel(ctx, filter, globalLabel.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.ElementsMatch(t, []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID}, hostIDs(globalHosts))

	// Team1 label: only host1 (in team1) despite host2/host3 also being in the
	// "Engineering" IdP group. Before the fix this returned an error / zero hosts.
	updated, _, err = ds.UpdateLabelMembershipByHostCriteria(ctx, team1Label)
	require.NoError(t, err)
	require.Equal(t, 1, updated.HostCount)
	team1Hosts, err := ds.ListHostsInLabel(ctx, filter, team1Label.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.ElementsMatch(t, []uint{hosts[0].ID}, hostIDs(team1Hosts))

	_ = team2 // team2 is used only to give host2 an out-of-team membership.
}

// testUpdateLabelMembershipByHostCriteriaCustomHostVital exercises the real
// custom-host-vital query path: membership is a host's stored value for a
// specific custom_host_vital_id matching the criterion value. It verifies
// multi-host isolation (one host's value doesn't leak to another), that the
// criterion is scoped to its vital id (a matching value on a different vital
// does not count), and that team-scoped labels only include in-team hosts.
func testUpdateLabelMembershipByHostCriteriaCustomHostVital(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "chv-team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "chv-team2"})
	require.NoError(t, err)

	// host1 -> team1, host2 -> team2, host3 -> global, host4 -> global.
	hosts := make([]*fleet.Host, 4)
	teamIDs := []*uint{&team1.ID, &team2.ID, nil, nil}
	for i := range 4 {
		host, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:  new(fmt.Sprintf("chv-%d", i)),
			NodeKey:        new(fmt.Sprintf("chv-%d", i)),
			UUID:           fmt.Sprintf("chv-uuid%d", i),
			Hostname:       fmt.Sprintf("chv-host%d.local", i),
			HardwareSerial: fmt.Sprintf("chv-hwd%d", i),
			Platform:       "darwin",
			TeamID:         teamIDs[i],
		})
		require.NoError(t, err)
		hosts[i] = host
	}

	vitalA, err := ds.CreateCustomHostVital(ctx, "Department")
	require.NoError(t, err)
	vitalB, err := ds.CreateCustomHostVital(ctx, "Function")
	require.NoError(t, err)

	// host1 & host4: vitalA = "Engineering" (should match).
	// host2: vitalA = "Sales" (wrong value -> excluded).
	// host3: vitalB = "Engineering" (right value but wrong vital -> excluded),
	//        and vitalA = "Sales" so it also has a value for the target vital.
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, hosts[0].ID, vitalA.ID, "Engineering"))
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, hosts[3].ID, vitalA.ID, "Engineering"))
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, hosts[1].ID, vitalA.ID, "Sales"))
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, hosts[2].ID, vitalA.ID, "Sales"))
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, hosts[2].ID, vitalB.ID, "Engineering"))

	criteria, err := json.Marshal(&fleet.HostVitalCriteria{
		Vital:             new("custom_host_vital"),
		Value:             new("Engineering"),
		CustomHostVitalID: &vitalA.ID,
	})
	require.NoError(t, err)
	raw := json.RawMessage(criteria)

	newCHVLabel := func(name string, teamID *uint) *fleet.Label {
		lbl, err := ds.NewLabel(ctx, &fleet.Label{
			Name:                name,
			TeamID:              teamID,
			LabelType:           fleet.LabelTypeRegular,
			LabelMembershipType: fleet.LabelMembershipTypeHostVitals,
			HostVitalsCriteria:  &raw,
		})
		require.NoError(t, err)
		return lbl
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}

	// Global label: host1 and host4 (vitalA = "Engineering"). host2 has the
	// wrong value, host3 matches the value only on vitalB.
	globalLabel := newCHVLabel("chv-global", nil)
	updated, _, err := ds.UpdateLabelMembershipByHostCriteria(ctx, globalLabel)
	require.NoError(t, err)
	require.Equal(t, 2, updated.HostCount)
	globalHosts, err := ds.ListHostsInLabel(ctx, filter, globalLabel.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.ElementsMatch(t, []uint{hosts[0].ID, hosts[3].ID}, hostIDs(globalHosts))

	// Team1 label: only host1, even though host4 also matches (it's global).
	team1Label := newCHVLabel("chv-team1-label", &team1.ID)
	updated, _, err = ds.UpdateLabelMembershipByHostCriteria(ctx, team1Label)
	require.NoError(t, err)
	require.Equal(t, 1, updated.HostCount)
	team1Hosts, err := ds.ListHostsInLabel(ctx, filter, team1Label.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.ElementsMatch(t, []uint{hosts[0].ID}, hostIDs(team1Hosts))

	// Changing a host's value re-computes membership: host4 leaves, host2 joins.
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, hosts[3].ID, vitalA.ID, "Sales"))
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, hosts[1].ID, vitalA.ID, "Engineering"))
	updated, _, err = ds.UpdateLabelMembershipByHostCriteria(ctx, globalLabel)
	require.NoError(t, err)
	require.Equal(t, 2, updated.HostCount)
	globalHosts, err = ds.ListHostsInLabel(ctx, filter, globalLabel.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.ElementsMatch(t, []uint{hosts[0].ID, hosts[1].ID}, hostIDs(globalHosts))

	_ = team2 // team2 only gives host2 an out-of-team membership.
}

func hostIDs(hosts []*fleet.Host) []uint {
	ids := make([]uint, 0, len(hosts))
	for _, h := range hosts {
		ids = append(ids, h.ID)
	}
	return ids
}

func testTeamLabels(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	t1, err := ds.NewTeam(ctx, &fleet.Team{
		Name: "t1",
	})
	require.NoError(t, err)
	t2, err := ds.NewTeam(ctx, &fleet.Team{
		Name: "t2",
	})
	require.NoError(t, err)

	gl, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "g1",
		Query:               "SELECT 1;",
		TeamID:              nil,
		LabelType:           fleet.LabelTypeRegular,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
		Platform:            "", // all platforms
	})
	require.NoError(t, err)

	l1t1, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "l1t1",
		Query:               "SELECT 2;",
		TeamID:              &t1.ID,
		Platform:            "darwin",
		LabelType:           fleet.LabelTypeRegular,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
	})
	require.NoError(t, err)

	// Manual label.
	l2t2, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "l2t2",
		TeamID:              &t2.ID,
		Platform:            "", // all platforms
		LabelType:           fleet.LabelTypeRegular,
		LabelMembershipType: fleet.LabelMembershipTypeManual,
	})
	require.NoError(t, err)

	windowsHostT1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("1"),
		NodeKey:       ptr.String("1"),
		UUID:          "1",
		Hostname:      "foo.local",
		Platform:      "windows",
		TeamID:        &t1.ID,
	})
	require.NoError(t, err)
	macOSHostT1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("2"),
		NodeKey:       ptr.String("2"),
		UUID:          "2",
		Hostname:      "foo2.local",
		Platform:      "darwin",
		TeamID:        &t1.ID,
	})
	require.NoError(t, err)
	linuxHostT2, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("3"),
		NodeKey:       ptr.String("3"),
		UUID:          "3",
		Hostname:      "foo3.local",
		Platform:      "ubuntu",
		TeamID:        &t2.ID,
	})
	require.NoError(t, err)
	macOSHostGlobal, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("4"),
		NodeKey:       ptr.String("4"),
		UUID:          "4",
		Hostname:      "foo4.local",
		Platform:      "darwin",
		TeamID:        nil,
	})
	require.NoError(t, err)

	queries, err := ds.LabelQueriesForHost(ctx, macOSHostT1)
	require.NoError(t, err)
	require.Len(t, queries, 2)
	require.Equal(t, queries[fmt.Sprint(gl.ID)], "SELECT 1;")
	require.Equal(t, queries[fmt.Sprint(l1t1.ID)], "SELECT 2;")

	queries, err = ds.LabelQueriesForHost(ctx, windowsHostT1)
	require.NoError(t, err)
	require.Len(t, queries, 1)
	require.Equal(t, queries[fmt.Sprint(gl.ID)], "SELECT 1;")

	queries, err = ds.LabelQueriesForHost(ctx, linuxHostT2)
	require.NoError(t, err)
	require.Len(t, queries, 1)
	require.Equal(t, queries[fmt.Sprint(gl.ID)], "SELECT 1;")
	// l2t2 is not returned here because it's a manual label.

	// Add team (manual) label to host.
	err = ds.AddLabelsToHost(t.Context(), linuxHostT2.ID, []uint{l2t2.ID})
	require.NoError(t, err)
	hosts, err := ds.ListHostsInLabel(t.Context(), fleet.TeamFilter{User: test.UserAdmin}, l2t2.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, hosts[0].ID, linuxHostT2.ID)

	queries, err = ds.LabelQueriesForHost(ctx, macOSHostGlobal)
	require.NoError(t, err)
	require.Len(t, queries, 1)
	require.Equal(t, queries[fmt.Sprint(gl.ID)], "SELECT 1;")
}

func testUpdateLabelMembershipForTransferredHost(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	t1, err := ds.NewTeam(ctx, &fleet.Team{
		Name: "t1",
	})
	require.NoError(t, err)
	t2, err := ds.NewTeam(ctx, &fleet.Team{
		Name: "t2",
	})
	require.NoError(t, err)

	macOSHostT1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("1"),
		NodeKey:       ptr.String("1"),
		UUID:          "1",
		Hostname:      "foo.local",
		Platform:      "darwin",
		TeamID:        &t1.ID,
	})
	require.NoError(t, err)
	windowsHostT2, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: ptr.String("2"),
		NodeKey:       ptr.String("2"),
		UUID:          "2",
		Hostname:      "foo2.local",
		Platform:      "windows",
		TeamID:        &t2.ID,
	})
	require.NoError(t, err)

	globalLabel, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "global",
		Query:               "SELECT 1;",
		LabelType:           fleet.LabelTypeRegular,
		LabelMembershipType: fleet.LabelMembershipTypeManual,
		TeamID:              nil,
	})
	require.NoError(t, err)
	l1t1, err := ds.NewLabel(ctx, &fleet.Label{
		Name:     "l1t1",
		Query:    "SELECT 2;",
		TeamID:   &t1.ID,
		Platform: "", // all platforms
	})
	require.NoError(t, err)
	l2t2, err := ds.NewLabel(ctx, &fleet.Label{
		Name:     "l2t2",
		Query:    "SELECT 3;",
		TeamID:   &t2.ID,
		Platform: "", // all platforms
	})
	require.NoError(t, err)

	err = ds.RecordLabelQueryExecutions(ctx, macOSHostT1, map[uint]*bool{
		globalLabel.ID: ptr.Bool(true),
		l1t1.ID:        ptr.Bool(true),
	}, time.Now(), false)
	require.NoError(t, err)
	err = ds.RecordLabelQueryExecutions(ctx, windowsHostT2, map[uint]*bool{
		globalLabel.ID: ptr.Bool(true),
		l2t2.ID:        ptr.Bool(true),
	}, time.Now(), false)
	require.NoError(t, err)

	// Move hosts to "No team".
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(nil, []uint{macOSHostT1.ID, windowsHostT2.ID}))
	require.NoError(t, err)

	// Both hosts have their team label memberships erased, but the global label membership stays.
	labels, err := ds.ListLabelsForHost(ctx, macOSHostT1.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "global", labels[0].Name)
	labels, err = ds.ListLabelsForHost(ctx, windowsHostT2.ID)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "global", labels[0].Name)
}

func testSetAsideLabels(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1_setaside"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2_setaside"})
	require.NoError(t, err)

	i := 0
	newUser := func(u fleet.User) *fleet.User {
		i++
		u.Name = fmt.Sprintf("SetAsideUser%d", i)
		u.Email = fmt.Sprintf("%s@example.com", u.Name)
		u.Password = []byte("foobar")
		persisted, err := ds.NewUser(ctx, &u)
		require.NoError(t, err)
		return persisted
	}

	// Create users that are reused across tests
	globalAdmin := newUser(fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)})
	team1Admin := newUser(fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleAdmin}}})
	team1Maintainer := newUser(fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleMaintainer}}})
	team1Technician := newUser(fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleTechnician}}})
	multiTeamAdmin := newUser(fleet.User{Teams: []fleet.UserTeam{
		{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleAdmin},
		{Team: fleet.Team{ID: team2.ID}, Role: fleet.RoleAdmin},
	}})
	multiTeamMaintainer := newUser(fleet.User{Teams: []fleet.UserTeam{
		{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleMaintainer},
		{Team: fleet.Team{ID: team2.ID}, Role: fleet.RoleMaintainer},
	}})
	multiTeamTechnician := newUser(fleet.User{Teams: []fleet.UserTeam{
		{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleTechnician},
		{Team: fleet.Team{ID: team2.ID}, Role: fleet.RoleTechnician},
	}})

	type labelSpec struct {
		name     string
		teamID   *uint
		authorID *uint
	}

	type testCase struct {
		name        string
		labels      []labelSpec // labels to create for this test
		notOnTeamID *uint       // team ID being applied to
		labelNames  []string    // names to pass to SetAsideLabels (if nil, uses labels[*].name)
		user        *fleet.User
		fromFleets  map[string][]uint // fleets a global apply moves each name from
		expectError bool
		keep        []string // names expected to stay as they are, since only the other side of the global/fleet boundary is set aside
	}

	cases := []testCase{
		{
			name:        "empty names list is a no-op",
			labels:      nil,
			notOnTeamID: nil,
			labelNames:  []string{},
			user:        globalAdmin,
			expectError: false,
		},
		{
			name:        "global admin can set aside global labels when applying to a team",
			labels:      []labelSpec{{name: "global-setaside-1", teamID: nil, authorID: nil}},
			notOnTeamID: &team1.ID,
			user:        globalAdmin,
			expectError: false,
		},
		{
			name:        "global maintainer can set aside global labels",
			labels:      []labelSpec{{name: "global-setaside-2", teamID: nil, authorID: nil}},
			notOnTeamID: &team1.ID,
			user:        newUser(fleet.User{GlobalRole: ptr.String(fleet.RoleMaintainer)}),
			expectError: false,
		},
		{
			name:        "global gitops can set aside global labels",
			labels:      []labelSpec{{name: "global-setaside-3", teamID: nil, authorID: nil}},
			notOnTeamID: &team1.ID,
			user:        newUser(fleet.User{GlobalRole: ptr.String(fleet.RoleGitOps)}),
			expectError: false,
		},
		{
			name:        "global observer cannot set aside global labels",
			labels:      []labelSpec{{name: "global-setaside-4", teamID: nil, authorID: nil}},
			notOnTeamID: &team1.ID,
			user:        newUser(fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)}),
			expectError: true,
		},
		{
			name:        "global technician can set aside global labels",
			labels:      []labelSpec{{name: "global-setaside-5", teamID: nil, authorID: nil}},
			notOnTeamID: &team1.ID,
			user:        newUser(fleet.User{GlobalRole: ptr.String(fleet.RoleTechnician)}),
			expectError: false,
		},
		{
			name:        "team admin can't set aside their own team's labels if they can't edit the not-on team",
			labels:      []labelSpec{{name: "team1-setaside-1", teamID: &team1.ID, authorID: nil}},
			notOnTeamID: &team2.ID,
			user:        team1Admin,
			expectError: true,
		},
		{
			name:        "team admin can set aside their own team's labels if they can also edit the not-on team",
			labels:      []labelSpec{{name: "team1-setaside-admin", teamID: &team1.ID, authorID: nil}},
			notOnTeamID: &team2.ID,
			user:        multiTeamAdmin,
			expectError: false,
			keep:        []string{"team1-setaside-admin"},
		},
		{
			name:        "team maintainer can set aside their own team's labels if they can also edit the not-on team",
			labels:      []labelSpec{{name: "team1-setaside-maintain", teamID: &team1.ID, authorID: nil}},
			notOnTeamID: &team2.ID,
			user:        multiTeamMaintainer,
			expectError: false,
			keep:        []string{"team1-setaside-maintain"},
		},
		{
			name:        "team technician can set aside their own team's labels if they can also edit the not-on team",
			labels:      []labelSpec{{name: "team1-setaside-technician", teamID: &team1.ID, authorID: nil}},
			notOnTeamID: &team2.ID,
			user:        multiTeamTechnician,
			expectError: false,
			keep:        []string{"team1-setaside-technician"},
		},
		{
			name:        "team gitops can set aside their own team's labels if they can also edit the not-on team",
			labels:      []labelSpec{{name: "team1-setaside-gitops", teamID: &team1.ID, authorID: nil}},
			notOnTeamID: &team2.ID,
			user: newUser(fleet.User{Teams: []fleet.UserTeam{
				{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleGitOps},
				{Team: fleet.Team{ID: team2.ID}, Role: fleet.RoleGitOps},
			}}),
			expectError: false,
			keep:        []string{"team1-setaside-gitops"},
		},
		{
			name:        "team observer cannot set aside team labels",
			labels:      []labelSpec{{name: "team1-setaside-4", teamID: &team1.ID, authorID: nil}},
			notOnTeamID: &team2.ID,
			user:        newUser(fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleObserver}}}),
			expectError: true,
		},
		{
			name:        "cannot set aside labels from the same team we're applying to",
			labels:      []labelSpec{{name: "team1-setaside-5", teamID: &team1.ID, authorID: nil}},
			notOnTeamID: &team1.ID,
			user:        team1Admin,
			expectError: false,
			keep:        []string{"team1-setaside-5"},
		},
		{
			name:        "team admin cannot set aside labels when applying to the same team, even if that user authored",
			labels:      []labelSpec{{name: "team1-setaside-6", teamID: &team1.ID, authorID: &team1Admin.ID}},
			notOnTeamID: &team1.ID,
			user:        team1Admin,
			expectError: false,
			keep:        []string{"team1-setaside-6"},
		},
		{
			name:        "cannot set aside global labels when applying to global",
			labels:      []labelSpec{{name: "global-setaside-5", teamID: nil, authorID: nil}},
			notOnTeamID: nil,
			user:        globalAdmin,
			expectError: false,
			keep:        []string{"global-setaside-5"},
		},
		{
			name:        "team user with write role can set aside their authored global labels",
			labels:      []labelSpec{{name: "global-authored-setaside", teamID: nil, authorID: &team1Maintainer.ID}},
			notOnTeamID: &team1.ID,
			user:        team1Maintainer,
			expectError: false,
		},
		{
			name:        "team user with write role can set aside their authored global labels",
			labels:      []labelSpec{{name: "global-authored-setaside-2", teamID: nil, authorID: &team1Technician.ID}},
			notOnTeamID: &team1.ID,
			user:        team1Technician,
			expectError: false,
		},
		{
			name:        "team user cannot set aside non-authored global labels",
			labels:      []labelSpec{{name: "global-nonauthored-setaside", teamID: nil, authorID: &globalAdmin.ID}},
			notOnTeamID: &team1.ID,
			user:        team1Maintainer,
			expectError: true,
		},
		{
			name:        "multi-team user can set aside labels from teams they have write access to",
			labels:      []labelSpec{{name: "team2-setaside-1", teamID: &team2.ID, authorID: nil}},
			notOnTeamID: &team1.ID,
			user: newUser(fleet.User{Teams: []fleet.UserTeam{
				{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleMaintainer},
				{Team: fleet.Team{ID: team2.ID}, Role: fleet.RoleAdmin},
			}}),
			expectError: false,
			keep:        []string{"team2-setaside-1"},
		},
		{
			name:        "multi-team user cannot set aside labels from teams they don't have write access to",
			labels:      []labelSpec{{name: "team2-setaside-2", teamID: &team2.ID, authorID: nil}},
			notOnTeamID: &team1.ID,
			user: newUser(fleet.User{Teams: []fleet.UserTeam{
				{Team: fleet.Team{ID: team1.ID}, Role: fleet.RoleMaintainer},
				{Team: fleet.Team{ID: team2.ID}, Role: fleet.RoleObserver},
			}}),
			expectError: false,
			keep:        []string{"team2-setaside-2"},
		},
		{
			// e.g. another fleet in the same GitOps run already set aside the global label
			name:        "non-existent label is a no-op",
			labels:      nil,
			notOnTeamID: &team1.ID,
			labelNames:  []string{"nonexistent-label"},
			user:        globalAdmin,
			expectError: false,
			keep:        []string{"nonexistent-label"},
		},
		{
			name: "multiple labels can be set aside at once",
			labels: []labelSpec{
				{name: "multi-setaside-1", teamID: nil, authorID: &multiTeamMaintainer.ID},
				{name: "multi-setaside-2", teamID: &team2.ID, authorID: nil},
			},
			notOnTeamID: &team1.ID,
			user:        multiTeamMaintainer,
			expectError: false,
			keep:        []string{"multi-setaside-2"},
		},
		{
			name: "applying to global sets aside the name on every fleet it moves from",
			labels: []labelSpec{
				{name: "shared-setaside", teamID: &team1.ID, authorID: nil},
				{name: "shared-setaside", teamID: &team2.ID, authorID: nil},
			},
			notOnTeamID: nil,
			labelNames:  []string{"shared-setaside"},
			user:        globalAdmin,
			fromFleets:  map[string][]uint{"shared-setaside": {team1.ID, team2.ID}},
			expectError: false,
		},
		{
			name: "applying to global fails if a fleet that keeps the name has it",
			labels: []labelSpec{
				{name: "partial-setaside", teamID: &team1.ID, authorID: nil},
				{name: "partial-setaside", teamID: &team2.ID, authorID: nil},
			},
			notOnTeamID: nil,
			labelNames:  []string{"partial-setaside"},
			user:        globalAdmin,
			fromFleets:  map[string][]uint{"partial-setaside": {team1.ID}},
			expectError: true,
		},
		{
			name: "applying to global sets aside names moving from different fleets",
			labels: []labelSpec{
				{name: "pair-setaside-a", teamID: &team1.ID, authorID: nil},
				{name: "pair-setaside-b", teamID: &team2.ID, authorID: nil},
			},
			notOnTeamID: nil,
			labelNames:  []string{"pair-setaside-a", "pair-setaside-b"},
			user:        globalAdmin,
			fromFleets:  map[string][]uint{"pair-setaside-a": {team1.ID}, "pair-setaside-b": {team2.ID}},
		},
		{
			name: "applying to global fails if a moving fleet keeps another moving name",
			labels: []labelSpec{
				{name: "keep-setaside-a", teamID: &team1.ID, authorID: nil},
				{name: "keep-setaside-a", teamID: &team2.ID, authorID: nil},
				{name: "keep-setaside-b", teamID: &team2.ID, authorID: nil},
			},
			notOnTeamID: nil,
			labelNames:  []string{"keep-setaside-a", "keep-setaside-b"},
			user:        globalAdmin,
			fromFleets:  map[string][]uint{"keep-setaside-a": {team1.ID}, "keep-setaside-b": {team2.ID}},
			expectError: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Create labels for this test case
			var expectedLabelNames []string
			for _, spec := range tc.labels {
				if !slices.Contains(tc.keep, spec.name) {
					// Build expected renamed name based on label's team ID
					var expectedSuffix string
					if spec.teamID == nil {
						expectedSuffix = "__team_0"
					} else {
						expectedSuffix = fmt.Sprintf("__team_%d", *spec.teamID)
					}
					expectedLabelNames = append(expectedLabelNames, spec.name+expectedSuffix)
				}

				_, err := ds.NewLabel(ctx, &fleet.Label{
					Name:                spec.name,
					Query:               "SELECT 1",
					TeamID:              spec.teamID,
					AuthorID:            spec.authorID,
					LabelMembershipType: fleet.LabelMembershipTypeDynamic,
				})
				require.NoError(t, err)
			}

			// Determine label names to use, and which to expect
			labelNames := tc.labelNames
			if labelNames == nil {
				for _, spec := range tc.labels {
					labelNames = append(labelNames, spec.name)
				}
			}

			var labelsToMove []fleet.LabelToMove
			for _, name := range labelNames {
				if len(tc.fromFleets[name]) == 0 {
					labelsToMove = append(labelsToMove, fleet.LabelToMove{Name: name})
				}
				for _, fleetID := range tc.fromFleets[name] {
					labelsToMove = append(labelsToMove, fleet.LabelToMove{Name: name, FromFleetID: &fleetID})
				}
			}
			err := ds.SetAsideLabels(ctx, tc.notOnTeamID, labelsToMove, *tc.user)

			if tc.expectError {
				require.Error(t, err)
				renamed, err := ds.LabelsByName(ctx, expectedLabelNames, fleet.TeamFilter{User: globalAdmin})
				require.NoError(t, err)
				require.Empty(t, renamed)
				return
			}
			require.NoError(t, err)

			// Only the kept labels should still have their original name
			oldLabels, err := ds.LabelsByName(ctx, labelNames, fleet.TeamFilter{User: globalAdmin})
			require.NoError(t, err)
			for _, name := range labelNames {
				_, ok := oldLabels[name]
				require.Equal(t, slices.Contains(tc.keep, name) && name != "nonexistent-label", ok, name)
			}

			// All renamed labels should exist
			renamedLabels, _ := ds.LabelsByName(ctx, expectedLabelNames, fleet.TeamFilter{User: globalAdmin})
			require.Len(t, renamedLabels, len(expectedLabelNames))
			for _, expected := range expectedLabelNames {
				_, ok := renamedLabels[expected]
				require.Truef(t, ok, "Missing renamed label %s", expected)
			}
		})
	}

	t.Run("set-aside name taken on the other side of the global/fleet boundary", func(t *testing.T) {
		fleetLabel, err := ds.NewLabel(ctx, &fleet.Label{
			Name: "collide-setaside", Query: "SELECT 1", TeamID: &team1.ID, LabelMembershipType: fleet.LabelMembershipTypeDynamic,
		})
		require.NoError(t, err)
		_, err = ds.NewLabel(ctx, &fleet.Label{
			Name: fleet.SetAsideLabelName("collide-setaside", &team1.ID), Query: "SELECT 1", LabelMembershipType: fleet.LabelMembershipTypeDynamic,
		})
		require.NoError(t, err)

		err = ds.SetAsideLabels(ctx, nil, []fleet.LabelToMove{{Name: "collide-setaside", FromFleetID: &team1.ID}}, *globalAdmin)
		var conflictErr *fleet.ConflictError
		require.ErrorAs(t, err, &conflictErr)
		lbl, _, err := ds.Label(ctx, fleetLabel.ID, fleet.TeamFilter{User: globalAdmin})
		require.NoError(t, err)
		require.Equal(t, "collide-setaside", lbl.Name)
	})
}

func testApplyLabelSpecsNamesAcrossFleets(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1_label_conflict"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2_label_conflict"})
	require.NoError(t, err)
	adminFilter := fleet.TeamFilter{User: test.UserAdmin}

	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{Name: "shared-label", Query: "SELECT 1", TeamID: &team1.ID},
	})
	require.NoError(t, err)

	// Another fleet can use the same name, case variants included.
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{Name: "SHARED-label", Query: "SELECT 2", TeamID: &team2.ID},
	})
	require.NoError(t, err)

	// A global label can't, since every fleet sees global labels.
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{Name: "shared-label", Query: "SELECT 3"},
	})
	var conflictErr *fleet.ConflictError
	require.ErrorAs(t, err, &conflictErr)
	require.ErrorContains(t, err, fleet.LabelNameInUseByFleetsErrMsg)

	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{Name: "global-label", Query: "SELECT 4"},
	})
	require.NoError(t, err)

	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{Name: "Global-Label", Query: "SELECT 5", TeamID: &team2.ID},
	})
	require.ErrorAs(t, err, &conflictErr)
	require.ErrorContains(t, err, fleet.LabelNameInUseGloballyErrMsg)

	// Names compare with the column's collation, which also ignores trailing spaces and accents.
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{Name: "global-label ", Query: "SELECT 5", TeamID: &team2.ID},
	})
	require.ErrorAs(t, err, &conflictErr)
	require.ErrorContains(t, err, fleet.LabelNameInUseGloballyErrMsg)
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{Name: "ingeniería", Query: "SELECT 6", TeamID: &team2.ID},
	})
	require.NoError(t, err)
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{Name: "Ingenieria", Query: "SELECT 7"},
	})
	require.ErrorAs(t, err, &conflictErr)
	require.ErrorContains(t, err, fleet.LabelNameInUseByFleetsErrMsg)

	// Updating a fleet's label only touches that fleet's label.
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{Name: "shared-label", Query: "SELECT 1 updated", Platform: "darwin", TeamID: &team1.ID},
	})
	require.NoError(t, err)

	team1Label := labelByName(t, ds, "shared-label", fleet.TeamFilter{User: test.UserAdmin, TeamID: &team1.ID})
	require.NotNil(t, team1Label)
	require.Equal(t, "SELECT 1 updated", team1Label.Query)
	require.Equal(t, "darwin", team1Label.Platform)
	team2Label := labelByName(t, ds, "shared-label", fleet.TeamFilter{User: test.UserAdmin, TeamID: &team2.ID})
	require.NotNil(t, team2Label)
	require.Equal(t, "SELECT 2", team2Label.Query)
	require.Empty(t, team2Label.Platform)
	require.NotEqual(t, team1Label.ID, team2Label.ID)

	ids, err := ds.AllLabelIDsByName(ctx, []string{"shared-label"}, adminFilter)
	require.NoError(t, err)
	require.ElementsMatch(t, []uint{team1Label.ID, team2Label.ID}, slices.Concat(slices.Collect(maps.Values(ids))...))
}

func testLabelNamesSharedAcrossFleets(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1_shared_names"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2_shared_names"})
	require.NoError(t, err)
	adminFilter := fleet.TeamFilter{User: test.UserAdmin}
	scoped := func(teamID uint) fleet.TeamFilter {
		return fleet.TeamFilter{User: test.UserAdmin, TeamID: &teamID}
	}
	newLabel := func(name string, teamID *uint) (*fleet.Label, error) {
		return ds.NewLabel(ctx, &fleet.Label{Name: name, Query: "SELECT 1", TeamID: teamID, LabelMembershipType: fleet.LabelMembershipTypeDynamic})
	}
	requireConflict := func(t *testing.T, err error, msg string) {
		t.Helper()
		var conflictErr *fleet.ConflictError
		require.ErrorAs(t, err, &conflictErr)
		require.ErrorContains(t, err, msg)
	}

	eng1, err := newLabel("Engineering", &team1.ID)
	require.NoError(t, err)
	eng2, err := newLabel("Engineering", &team2.ID)
	require.NoError(t, err)
	ops, err := newLabel("Ops", nil)
	require.NoError(t, err)
	other1, err := newLabel("Other", &team1.ID)
	require.NoError(t, err)

	t.Run("create", func(t *testing.T) {
		_, err := newLabel("engineering", nil)
		requireConflict(t, err, fleet.LabelNameInUseByFleetsErrMsg)
		_, err = newLabel("OPS", &team1.ID)
		requireConflict(t, err, fleet.LabelNameInUseGloballyErrMsg)
		_, err = newLabel("ENGINEERING", &team1.ID)
		require.True(t, IsDuplicate(err), err)
		_, err = newLabel("ops", nil)
		require.True(t, IsDuplicate(err), err)
	})

	t.Run("rename", func(t *testing.T) {
		_, _, err := ds.SaveLabel(ctx, &fleet.Label{ID: other1.ID, Name: "Ops"}, nil, adminFilter)
		requireConflict(t, err, fleet.LabelNameInUseGloballyErrMsg)
		_, _, err = ds.SaveLabel(ctx, &fleet.Label{ID: ops.ID, Name: "Engineering"}, nil, adminFilter)
		requireConflict(t, err, fleet.LabelNameInUseByFleetsErrMsg)
		_, _, err = ds.SaveLabel(ctx, &fleet.Label{ID: other1.ID, Name: "Engineering"}, nil, adminFilter)
		require.True(t, IsDuplicate(err), err)

		// Unchanged names and renames within the rules still work, including a fleet label passed without its fleet.
		_, _, err = ds.SaveLabel(ctx, &fleet.Label{ID: eng1.ID, Name: "Engineering", Description: "team1"}, nil, adminFilter)
		require.NoError(t, err)
		_, _, err = ds.SaveLabel(ctx, &fleet.Label{ID: ops.ID, Name: "Ops", Description: "global"}, nil, adminFilter)
		require.NoError(t, err)
	})

	t.Run("lookups by name", func(t *testing.T) {
		ids, err := ds.LabelIDsByName(ctx, []string{"Engineering", "Ops"}, scoped(team1.ID))
		require.NoError(t, err)
		require.Equal(t, map[string]uint{"Engineering": eng1.ID, "Ops": ops.ID}, ids)
		ids, err = ds.LabelIDsByName(ctx, []string{"Engineering", "Ops"}, scoped(team2.ID))
		require.NoError(t, err)
		require.Equal(t, map[string]uint{"Engineering": eng2.ID, "Ops": ops.ID}, ids)

		_, err = ds.LabelIDsByName(ctx, []string{"Engineering", "Ops"}, adminFilter)
		requireConflict(t, err, `More than one fleet has a label named "Engineering".`)
		all, err := ds.AllLabelIDsByName(ctx, []string{"Engineering", "Ops"}, adminFilter)
		require.NoError(t, err)
		require.ElementsMatch(t, []uint{eng1.ID, eng2.ID}, all["Engineering"])
		require.Equal(t, []uint{ops.ID}, all["Ops"])

		_, err = ds.GetLabelSpec(ctx, adminFilter, "Engineering")
		requireConflict(t, err, `More than one fleet has a label named "Engineering".`)
		spec, err := ds.GetLabelSpec(ctx, scoped(team2.ID), "Engineering")
		require.NoError(t, err)
		require.Equal(t, eng2.ID, spec.ID)
	})

	t.Run("policies and reports resolve names in their fleet", func(t *testing.T) {
		policy, err := ds.NewTeamPolicy(ctx, team2.ID, nil, fleet.PolicyPayload{
			Name: "shared-names-policy", Query: "SELECT 1", LabelsIncludeAny: []string{"Engineering", "Ops"},
		})
		require.NoError(t, err)
		policy, err = ds.Policy(ctx, policy.ID)
		require.NoError(t, err)
		require.ElementsMatch(t, []uint{eng2.ID, ops.ID}, []uint{policy.LabelsIncludeAny[0].LabelID, policy.LabelsIncludeAny[1].LabelID})

		// A name repeated in the request is stored once.
		policy, err = ds.NewTeamPolicy(ctx, team2.ID, nil, fleet.PolicyPayload{
			Name: "shared-names-repeated-policy", Query: "SELECT 1", LabelsIncludeAny: []string{"Engineering", "Engineering"},
		})
		require.NoError(t, err)
		policy, err = ds.Policy(ctx, policy.ID)
		require.NoError(t, err)
		require.Len(t, policy.LabelsIncludeAny, 1)
		require.Equal(t, eng2.ID, policy.LabelsIncludeAny[0].LabelID)

		// A global policy still resolves among all labels, so a shared name is rejected rather than matching every fleet.
		_, err = ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{
			Name: "shared-names-global-policy", Query: "SELECT 1", LabelsIncludeAny: []string{"Engineering"},
		})
		requireConflict(t, err, `More than one fleet has a label named "Engineering".`)

		query, err := ds.NewQuery(ctx, &fleet.Query{
			Name: "shared-names-report", Query: "SELECT 1", TeamID: &team1.ID, Logging: fleet.LoggingSnapshot,
			LabelsIncludeAny: []fleet.LabelIdent{{LabelName: "Engineering"}},
		})
		require.NoError(t, err)
		query, err = ds.Query(ctx, query.ID)
		require.NoError(t, err)
		require.Len(t, query.LabelsIncludeAny, 1)
		require.Equal(t, eng1.ID, query.LabelsIncludeAny[0].LabelID)

		_, err = ds.NewQuery(ctx, &fleet.Query{
			Name: "shared-names-global-report", Query: "SELECT 1", Logging: fleet.LoggingSnapshot,
			LabelsIncludeAny: []fleet.LabelIdent{{LabelName: "Engineering"}},
		})
		requireConflict(t, err, `More than one fleet has a label named "Engineering".`)

		// Repeated or case-variant names in a global policy are still one name that several fleets use.
		for _, names := range [][]string{{"Engineering", "Engineering"}, {"Engineering", "engineering"}} {
			_, err = ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{
				Name: "shared-names-global-policy-" + strings.Join(names, "-"), Query: "SELECT 1", LabelsIncludeAny: names,
			})
			requireConflict(t, err, "More than one fleet has a label named")
		}
	})

	t.Run("reports match names the way the database does", func(t *testing.T) {
		_, err := newLabel("CaseShared", &team1.ID)
		require.NoError(t, err)
		caseShared2, err := newLabel("caseshared", &team2.ID)
		require.NoError(t, err)

		_, err = ds.NewQuery(ctx, &fleet.Query{
			Name: "case-shared-global-report", Query: "SELECT 1", Logging: fleet.LoggingSnapshot,
			LabelsIncludeAny: []fleet.LabelIdent{{LabelName: "CaseShared"}},
		})
		requireConflict(t, err, "More than one fleet has a label named")

		query, err := ds.NewQuery(ctx, &fleet.Query{
			Name: "case-shared-team2-report", Query: "SELECT 1", TeamID: &team2.ID, Logging: fleet.LoggingSnapshot,
			LabelsIncludeAny: []fleet.LabelIdent{{LabelName: "CaseShared"}},
		})
		require.NoError(t, err)
		query, err = ds.Query(ctx, query.ID)
		require.NoError(t, err)
		require.Len(t, query.LabelsIncludeAny, 1)
		require.Equal(t, caseShared2.ID, query.LabelsIncludeAny[0].LabelID)

		// A name that only another fleet has fails rather than leaving the report without its label scope.
		err = ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			return ds.updateQueryLabelsInTx(ctx, []*fleet.Query{{
				ID: query.ID, TeamID: &team2.ID, LabelsIncludeAny: []fleet.LabelIdent{{LabelName: "Other"}},
			}}, tx)
		})
		require.True(t, fleet.IsNotFound(err), err)
	})

	t.Run("delete", func(t *testing.T) {
		require.NoError(t, ds.DeleteLabel(ctx, eng2.ID))
		require.Nil(t, labelByName(t, ds, "Engineering", scoped(team2.ID)))
		label := labelByName(t, ds, "Engineering", scoped(team1.ID))
		require.NotNil(t, label)
		require.Equal(t, eng1.ID, label.ID)
	})
}

func testApplyLabelSpecsCannotModifyBuiltInLabel(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	builtIn, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "All Hosts",
		Description:         "All hosts enrolled in Fleet",
		Query:               "select 1;",
		LabelType:           fleet.LabelTypeBuiltIn,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
	})
	require.NoError(t, err)

	exact := fleet.LabelSpec{
		Name:                "All Hosts",
		Description:         "All hosts enrolled in Fleet",
		Query:               "select 1;",
		LabelType:           fleet.LabelTypeBuiltIn,
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
	}

	for _, tc := range []struct {
		name    string
		spec    fleet.LabelSpec
		wantErr string
	}{
		// a built-in spec is refused outright, so not even an unchanged one can reach
		// the upsert
		{
			name:    "exact reapplication",
			spec:    exact,
			wantErr: "cannot modify or add built-in label 'All Hosts'",
		},
		{
			name:    "changed query",
			spec:    func() fleet.LabelSpec { s := exact; s.Query = "select 'BYPASSED';"; return s }(),
			wantErr: "cannot modify or add built-in label 'All Hosts'",
		},
		{
			name:    "built-in label that does not exist yet",
			spec:    fleet.LabelSpec{Name: "Brand New Built In", Query: "select 1;", LabelType: fleet.LabelTypeBuiltIn},
			wantErr: "cannot modify or add built-in label 'Brand New Built In'",
		},
		// a regular spec still resolves to the built-in row, by exact name or by a
		// case variant the collation treats as equal
		{
			name:    "regular label with a built-in name",
			spec:    fleet.LabelSpec{Name: "All Hosts", Query: "select 'BYPASSED';", LabelType: fleet.LabelTypeRegular},
			wantErr: "cannot modify built-in label 'All Hosts'",
		},
		{
			name:    "regular label with a case variant of a built-in name",
			spec:    fleet.LabelSpec{Name: "all hosts", Query: "select 'BYPASSED';", LabelType: fleet.LabelTypeRegular},
			wantErr: "cannot modify built-in label 'All Hosts'",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{&tc.spec})
			require.ErrorContains(t, err, tc.wantErr)

			stored, _, err := ds.Label(ctx, builtIn.ID, fleet.TeamFilter{User: test.UserAdmin})
			require.NoError(t, err)
			require.Equal(t, "All Hosts", stored.Name)
			require.Equal(t, "All hosts enrolled in Fleet", stored.Description)
			require.Equal(t, "select 1;", stored.Query)
			require.Empty(t, stored.Platform)
			require.Equal(t, fleet.LabelTypeBuiltIn, stored.LabelType)
			require.Equal(t, fleet.LabelMembershipTypeDynamic, stored.LabelMembershipType)
		})
	}

	require.Nil(t, labelByName(t, ds, "Brand New Built In", fleet.TeamFilter{User: test.UserAdmin}),
		"rejected built-in spec must not create a label")
}

func testApplyLabelSpecsWithManualTeamLabels(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	teamFilter := fleet.TeamFilter{User: test.UserAdmin}

	// Create teams.
	t1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	t2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	t3, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team3"})
	require.NoError(t, err)
	t4, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team4"})
	require.NoError(t, err)

	// Create hosts on the teams.
	h1t1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("h1t1"),
		NodeKey:        ptr.String("h1t1"),
		Hostname:       "hostname-h1t1",
		HardwareSerial: "serial-h1t1",
		UUID:           "uuid-h1t1",
		Platform:       "darwin",
		TeamID:         &t1.ID,
	})
	require.NoError(t, err)
	h2t2, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("h2t2"),
		NodeKey:        ptr.String("h2t2"),
		Hostname:       "hostname-h2t2",
		HardwareSerial: "serial-h2t2",
		UUID:           "uuid-h2t2",
		Platform:       "darwin",
		TeamID:         &t2.ID,
	})
	require.NoError(t, err)
	h3t3, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("h3t3"),
		NodeKey:        ptr.String("h3t3"),
		Hostname:       "hostname-h3t3",
		HardwareSerial: "serial-h3t3",
		UUID:           "uuid-h3t3",
		Platform:       "darwin",
		TeamID:         &t3.ID,
	})
	require.NoError(t, err)
	h4t4, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("h4t4"),
		NodeKey:        ptr.String("h4t4"),
		Hostname:       "hostname-h4t4",
		HardwareSerial: "serial-h4t4",
		UUID:           "uuid-h4t4",
		Platform:       "darwin",
		TeamID:         &t4.ID,
	})
	require.NoError(t, err)
	h5Global, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("h5Global"),
		NodeKey:        ptr.String("h5Global"),
		Hostname:       "hostname-h5Global",
		HardwareSerial: "serial-h5Global",
		UUID:           "uuid-h5Global",
		Platform:       "darwin",
		TeamID:         nil,
	})
	require.NoError(t, err)

	// Create a global manual label, make sure you can add all.
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{
			Name:                "global1",
			LabelMembershipType: fleet.LabelMembershipTypeManual,
			Hosts: fleet.HostsSlice{
				h1t1.UUID,
				h2t2.HardwareSerial,
				h3t3.UUID,
				fmt.Sprint(h4t4.ID),
				h5Global.HardwareSerial,
			},
		},
	})
	require.NoError(t, err)

	global1 := labelByName(t, ds, "global1", teamFilter)
	require.NotNil(t, global1)
	hosts, err := ds.ListHostsInLabel(ctx, teamFilter, global1.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 5)

	// Attempt to create team label, make sure we can only add hosts on that team.
	for _, hostIdentifier := range []string{
		h2t2.UUID,
		h3t3.UUID,
		h4t4.HardwareSerial,
		fmt.Sprint(h5Global.ID),
	} {
		err := ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
			{
				Name:                "l1t1",
				LabelMembershipType: fleet.LabelMembershipTypeManual,
				Hosts: fleet.HostsSlice{
					h1t1.UUID,
					hostIdentifier, // conflicting host identifier.
				},
				TeamID: &t1.ID,
			},
		})
		require.Error(t, err)
		require.ErrorIs(t, err, errLabelMismatchHostTeam)
	}
	// Create team label with team host identifiers should work.
	for _, hostIdentifier := range []string{
		h1t1.UUID,
		h1t1.HardwareSerial,
		fmt.Sprint(h1t1.ID),
	} {
		err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
			{
				Name:                "l1t1",
				LabelMembershipType: fleet.LabelMembershipTypeManual,
				Hosts: fleet.HostsSlice{
					hostIdentifier,
				},
				TeamID: &t1.ID,
			},
		})
		require.NoError(t, err)
		l1t1 := labelByName(t, ds, "l1t1", teamFilter)
		require.NotNil(t, l1t1)
		hosts, err := ds.ListHostsInLabel(ctx, teamFilter, l1t1.ID, fleet.HostListOptions{})
		require.NoError(t, err)
		require.Len(t, hosts, 1)
		require.Equal(t, h1t1.ID, hosts[0].ID)
	}
}

func testApplyLabelSpecsIgnoresBlankHostIdentifiers(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	teamFilter := fleet.TeamFilter{User: test.UserAdmin}

	t1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	t2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	newHost := func(name, serial string, teamID *uint) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:  new(name),
			NodeKey:        new(name),
			UUID:           "uuid-" + name,
			Hostname:       name,
			HardwareSerial: serial,
			Platform:       "linux",
			TeamID:         teamID,
		})
		require.NoError(t, err)
		return h
	}
	h1 := newHost("h1", "", &t1.ID)
	newHost("h2", "", &t2.ID)
	newHost("h3", "", nil)
	h4 := newHost("h4", "serial-h4", &t1.ID)

	membership := func(name string) []uint {
		l := labelByName(t, ds, name, teamFilter)
		require.NotNil(t, l)
		hosts, err := ds.ListHostsInLabel(ctx, teamFilter, l.ID, fleet.HostListOptions{})
		require.NoError(t, err)
		var ids []uint
		for _, h := range hosts {
			ids = append(ids, h.ID)
		}
		return ids
	}

	for _, tc := range []struct {
		name     string
		teamID   *uint
		hosts    fleet.HostsSlice
		expected []uint
	}{
		{"global empty", nil, fleet.HostsSlice{""}, nil},
		{"global whitespace", nil, fleet.HostsSlice{" ", "\t"}, nil},
		{"global mixed", nil, fleet.HostsSlice{"", h1.UUID, " "}, []uint{h1.ID}},
		{"team empty", &t1.ID, fleet.HostsSlice{""}, nil},
		{"team mixed", &t1.ID, fleet.HostsSlice{" ", h4.HardwareSerial}, []uint{h4.ID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{{
				Name:                "blank " + tc.name,
				LabelMembershipType: fleet.LabelMembershipTypeManual,
				Hosts:               tc.hosts,
				TeamID:              tc.teamID,
			}})
			require.NoError(t, err)
			assert.ElementsMatch(t, tc.expected, membership("blank "+tc.name))
		})
	}
}

func testApplyLabelSpecsManualNilHosts(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	teamFilter := fleet.TeamFilter{User: test.UserAdmin}

	// Create hosts.
	h1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("nilhosts-1"), //nolint:modernize
		NodeKey:        ptr.String("nilhosts-1"), //nolint:modernize
		UUID:           "nilhosts-1",
		Hostname:       "nilhosts1.local",
		HardwareSerial: "nilhosts-serial-1",
		Platform:       "darwin",
	})
	require.NoError(t, err)
	h2, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("nilhosts-2"), //nolint:modernize
		NodeKey:        ptr.String("nilhosts-2"), //nolint:modernize
		UUID:           "nilhosts-2",
		Hostname:       "nilhosts2.local",
		HardwareSerial: "nilhosts-serial-2",
		Platform:       "darwin",
	})
	require.NoError(t, err)

	// Apply a manual label with hosts.
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{
			Name:                "nilhosts-label",
			LabelMembershipType: fleet.LabelMembershipTypeManual,
			Hosts:               []string{"nilhosts-serial-1", "nilhosts-serial-2"},
		},
	})
	require.NoError(t, err)

	lbl := labelByName(t, ds, "nilhosts-label", teamFilter)
	require.NotNil(t, lbl)
	hosts, err := ds.ListHostsInLabel(ctx, teamFilter, lbl.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 2)

	// Re-apply the same label with nil hosts — membership should be preserved.
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{
			Name:                "nilhosts-label",
			LabelMembershipType: fleet.LabelMembershipTypeManual,
			Hosts:               nil,
		},
	})
	require.NoError(t, err)

	hosts, err = ds.ListHostsInLabel(ctx, teamFilter, lbl.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 2)
	hostIDs := []uint{hosts[0].ID, hosts[1].ID}
	assert.Contains(t, hostIDs, h1.ID)
	assert.Contains(t, hostIDs, h2.ID)

	// Re-apply with empty hosts — membership should be cleared.
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{
			Name:                "nilhosts-label",
			LabelMembershipType: fleet.LabelMembershipTypeManual,
			Hosts:               []string{},
		},
	})
	require.NoError(t, err)

	hosts, err = ds.ListHostsInLabel(ctx, teamFilter, lbl.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 0)

	// Re-apply with specific hosts — membership should be set.
	err = ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{
			Name:                "nilhosts-label",
			LabelMembershipType: fleet.LabelMembershipTypeManual,
			Hosts:               []string{"nilhosts-serial-1"},
		},
	})
	require.NoError(t, err)

	hosts, err = ds.ListHostsInLabel(ctx, teamFilter, lbl.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, h1.ID, hosts[0].ID)
}

func testListLabelsOrderKeys(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	for _, name := range []string{"alpha", "beta", "gamma"} {
		err := ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{{Name: name, Query: "select 1"}})
		require.NoError(t, err)
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}
	for _, key := range []string{
		"id",
		"created_at",
		"updated_at",
		"name",
		"description",
		"query",
		"platform",
		"label_type",
		"label_membership_type",
		"author_id",
		"criteria",
		"fleet_id",
		"host_count",
	} {
		t.Run("order_"+key, func(t *testing.T) {
			labels, err := ds.ListLabels(ctx, filter, fleet.ListOptions{OrderKey: key, PerPage: 100}, true)
			require.NoError(t, err)
			require.GreaterOrEqual(t, len(labels), 3)
		})
	}

	t.Run("rejects_unknown_key", func(t *testing.T) {
		for _, key := range []string{"l.id; SELECT 1", "team_id"} {
			_, err := ds.ListLabels(ctx, filter, fleet.ListOptions{OrderKey: key}, false)
			require.Error(t, err)
		}
	})

	t.Run("page_pagination_with_allowed_key", func(t *testing.T) {
		page0, err := ds.ListLabels(ctx, filter, fleet.ListOptions{OrderKey: "name", PerPage: 2, Page: 0}, false)
		require.NoError(t, err)
		require.NotEmpty(t, page0)
		page1, err := ds.ListLabels(ctx, filter, fleet.ListOptions{OrderKey: "name", PerPage: 2, Page: 1}, false)
		require.NoError(t, err)
		require.NotEmpty(t, page1)
		require.NotEqual(t, page0[0].Name, page1[0].Name)
	})
}

func testLabelMembershipHostIDs(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Make a team and a global label, then place a host on the team into the
	// global label's membership. A team-scoped reader of the label may not
	// "see" the host via team-filtered counts, but LabelMembershipHostIDs must
	// always return the unfiltered membership for activity tracking.
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "membership-team"})
	require.NoError(t, err)
	teamHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("memb-team-host"), //nolint:modernize
		NodeKey:        ptr.String("memb-team-host"), //nolint:modernize
		UUID:           "memb-team-host",
		Hostname:       "memb-team-host.local",
		HardwareSerial: "memb-serial-team",
		Platform:       "darwin",
		TeamID:         &team.ID,
	})
	require.NoError(t, err)
	globalHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("memb-global-host"), //nolint:modernize
		NodeKey:        ptr.String("memb-global-host"), //nolint:modernize
		UUID:           "memb-global-host",
		Hostname:       "memb-global-host.local",
		HardwareSerial: "memb-serial-global",
		Platform:       "darwin",
	})
	require.NoError(t, err)

	require.NoError(t, ds.ApplyLabelSpecs(ctx, []*fleet.LabelSpec{
		{
			Name:                "memb-label",
			LabelMembershipType: fleet.LabelMembershipTypeManual,
			Hosts:               []string{"memb-serial-team", "memb-serial-global"},
		},
	}))

	lbl := labelByName(t, ds, "memb-label", fleet.TeamFilter{User: test.UserAdmin})
	require.NotNil(t, lbl)

	// LabelMembershipHostIDs must return both hosts, regardless of team.
	gotIDs, err := ds.LabelMembershipHostIDs(ctx, lbl.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []uint{teamHost.ID, globalHost.ID}, gotIDs)

	// Empty membership returns no IDs and no error.
	emptyLbl, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "memb-label-empty",
		LabelMembershipType: fleet.LabelMembershipTypeManual,
	})
	require.NoError(t, err)
	gotIDs, err = ds.LabelMembershipHostIDs(ctx, emptyLbl.ID)
	require.NoError(t, err)
	require.Empty(t, gotIDs)
}

// symmetricDiff returns the elements present in exactly one of a and b.
func symmetricDiff(a, b []uint) []uint {
	inA := make(map[uint]struct{}, len(a))
	for _, v := range a {
		inA[v] = struct{}{}
	}
	inB := make(map[uint]struct{}, len(b))
	for _, v := range b {
		inB[v] = struct{}{}
	}
	var out []uint
	for _, v := range a {
		if _, ok := inB[v]; !ok {
			out = append(out, v)
		}
	}
	for _, v := range b {
		if _, ok := inA[v]; !ok {
			out = append(out, v)
		}
	}
	return out
}
