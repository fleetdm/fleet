package service

// Host lifecycle and host listing tests for the core (no-license) suite.
//
// Belongs here: listing, counting, searching and filtering hosts; bulk delete;
// fleet assignment; the hosts summary; get-by-identifier; host detail staleness
// bookkeeping; human-device mapping (including IdP-sourced); device tokens and the
// device page URL; reuse of the same host row on re-enrollment; and the software
// listed on a host's detail.
//
// Does not belong here: reads of a host's reported state such as vitals, health,
// activities or the report CSV (integration_core_hosts_reports_test.go), label
// membership (integration_core_labels_test.go), and the osquery/orbit enrollment
// protocol itself (integration_core_osquery_test.go, integration_core_orbit_test.go).

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server"
	chart_api "github.com/fleetdm/fleet/v4/server/chart/api"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (s *integrationTestSuite) TestBulkDeleteHostsFromTeam() {
	t := s.T()

	hosts := s.createHosts(t)

	team1, err := s.ds.NewTeam(context.Background(), &fleet.Team{Name: t.Name() + "team1"})
	require.NoError(t, err)

	require.NoError(t, s.ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{hosts[0].ID})))

	req := deleteHostsRequest{
		Filters: &map[string]any{"fleet_id": float64(team1.ID)},
	}
	resp := deleteHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/delete", req, http.StatusOK, &resp)

	_, err = s.ds.Host(context.Background(), hosts[0].ID)
	require.Error(t, err)
	_, err = s.ds.Host(context.Background(), hosts[1].ID)
	require.NoError(t, err)
	_, err = s.ds.Host(context.Background(), hosts[2].ID)
	require.NoError(t, err)

	err = s.ds.DeleteHosts(context.Background(), []uint{hosts[1].ID, hosts[2].ID})
	require.NoError(t, err)
}

func (s *integrationTestSuite) TestBulkDeleteHostsInLabel() {
	t := s.T()

	hosts := s.createHosts(t)

	label := &fleet.Label{
		Name:  "foo",
		Query: "select * from foo;",
	}
	label, err := s.ds.NewLabel(context.Background(), label)
	require.NoError(t, err)

	require.NoError(t, s.ds.RecordLabelQueryExecutions(context.Background(), hosts[1], map[uint]*bool{label.ID: new(true)}, time.Now(), false))
	require.NoError(t, s.ds.RecordLabelQueryExecutions(context.Background(), hosts[2], map[uint]*bool{label.ID: new(true)}, time.Now(), false))

	req := deleteHostsRequest{
		Filters: &map[string]any{"label_id": float64(label.ID)},
	}
	resp := deleteHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/delete", req, http.StatusOK, &resp)

	_, err = s.ds.Host(context.Background(), hosts[0].ID)
	require.NoError(t, err)
	_, err = s.ds.Host(context.Background(), hosts[1].ID)
	require.Error(t, err)
	_, err = s.ds.Host(context.Background(), hosts[2].ID)
	require.Error(t, err)

	err = s.ds.DeleteHosts(context.Background(), []uint{hosts[0].ID})
	require.NoError(t, err)
}

func (s *integrationTestSuite) TestBulkDeleteHostByIDs() {
	t := s.T()

	hosts := s.createHosts(t)

	req := deleteHostsRequest{
		IDs: []uint{hosts[0].ID, hosts[1].ID},
	}
	resp := deleteHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/delete", req, http.StatusOK, &resp)

	_, err := s.ds.Host(context.Background(), hosts[0].ID)
	require.Error(t, err)
	_, err = s.ds.Host(context.Background(), hosts[1].ID)
	require.Error(t, err)
	_, err = s.ds.Host(context.Background(), hosts[2].ID)
	require.NoError(t, err)

	err = s.ds.DeleteHosts(context.Background(), []uint{hosts[2].ID})
	require.NoError(t, err)
}

func (s *integrationTestSuite) TestBulkDeleteHostByIDsWithTimeout() {
	t := s.T()

	hosts := s.createHosts(t, "debian")

	req := deleteHostsRequest{
		IDs: []uint{hosts[0].ID},
	}
	resp := deleteHostsResponse{}
	originalTimeout := deleteHostsTimeout
	deleteHostsTimeout = 0
	deleteHostsSkipAuthorization = true
	defer func() {
		deleteHostsTimeout = originalTimeout
		deleteHostsSkipAuthorization = false
	}()
	s.DoJSON("POST", "/api/latest/fleet/hosts/delete", req, http.StatusAccepted, &resp)

	// Make sure the host was actually deleted.
	deleteDone := make(chan bool)
	go func() {
		for {
			_, err := s.ds.Host(context.Background(), hosts[0].ID)
			if err != nil {
				deleteDone <- true
				break
			}
		}
	}()
	select {
	case <-deleteDone:
		return
	case <-time.After(2 * time.Second):
		t.Log("http.StatusAccepted (202) means that delete should continue in the background, but we did not see the host deleted after 2 seconds.")
		t.Error("Timeout: delete did not occur.")
	}
}

func (s *integrationTestSuite) TestBulkDeleteHostsAll() {
	t := s.T()

	hosts := s.createHosts(t)

	// All hosts should be deleted when an empty filter is specified
	req := deleteHostsRequest{
		Filters: &map[string]any{},
	}
	resp := deleteHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/delete", req, http.StatusOK, &resp)

	_, err := s.ds.Host(context.Background(), hosts[0].ID)
	require.Error(t, err)
	_, err = s.ds.Host(context.Background(), hosts[1].ID)
	require.Error(t, err)
	_, err = s.ds.Host(context.Background(), hosts[2].ID)
	require.Error(t, err)
}

func (s *integrationTestSuite) TestBulkDeleteHostsErrors() {
	t := s.T()

	hosts := s.createHosts(t)

	req := deleteHostsRequest{
		IDs:     []uint{hosts[0].ID, hosts[1].ID},
		Filters: &map[string]any{"label_id": float64(1)},
	}
	resp := deleteHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/delete", req, http.StatusBadRequest, &resp)

	req = deleteHostsRequest{}
	// No ids or filter specified
	s.DoJSON("POST", "/api/latest/fleet/hosts/delete", req, http.StatusBadRequest, &resp)
}

func (s *integrationTestSuite) TestTechnicianCannotDeleteHostsOnFree() {
	t := s.T()
	ctx := t.Context()

	hosts := s.createHosts(t)
	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)
	require.NoError(t, s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{hosts[1].ID})))

	newTechnicianSession := func(email string, globalRole *string, teams []fleet.UserTeam) string {
		u := &fleet.User{Name: email, Email: email, GlobalRole: globalRole, Teams: teams}
		require.NoError(t, u.SetPassword(test.GoodPassword, 10, 10))
		u, err := s.ds.NewUser(ctx, u)
		require.NoError(t, err)
		return createSession(t, u.ID, s.ds).Key
	}
	globalTechnician := newTechnicianSession("free.global.technician@example.com", new(fleet.RoleTechnician), nil)
	teamTechnician := newTechnicianSession("free.team.technician@example.com", nil,
		[]fleet.UserTeam{{Team: *team, Role: fleet.RoleTechnician}})
	defer func() { s.token = s.getTestAdminToken() }()

	teamFilter := &map[string]any{"fleet_id": float64(team.ID)}

	s.token = globalTechnician
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", hosts[0].ID), nil, http.StatusPaymentRequired)
	s.Do("POST", "/api/latest/fleet/hosts/delete", deleteHostsRequest{IDs: []uint{hosts[0].ID}}, http.StatusPaymentRequired)
	s.Do("POST", "/api/latest/fleet/hosts/delete", deleteHostsRequest{Filters: teamFilter}, http.StatusPaymentRequired)

	s.token = teamTechnician
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", hosts[1].ID), nil, http.StatusPaymentRequired)
	s.Do("POST", "/api/latest/fleet/hosts/delete", deleteHostsRequest{IDs: []uint{hosts[1].ID}}, http.StatusPaymentRequired)
	s.Do("POST", "/api/latest/fleet/hosts/delete", deleteHostsRequest{Filters: teamFilter}, http.StatusPaymentRequired)
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", hosts[0].ID), nil, http.StatusNotFound)

	for _, h := range hosts {
		_, err := s.ds.HostLite(ctx, h.ID)
		require.NoError(t, err)
	}
}

func (s *integrationTestSuite) TestHostsCount() {
	t := s.T()

	hosts := s.createHosts(t, "darwin", "darwin", "darwin")

	// set disk space information for some hosts
	require.NoError(t, s.ds.SetOrUpdateHostDisksSpace(context.Background(), hosts[0].ID, 10.0, 2.0, 500.0, nil))  // low disk
	require.NoError(t, s.ds.SetOrUpdateHostDisksSpace(context.Background(), hosts[1].ID, 40.0, 4.0, 1000.0, nil)) // not low disk

	label := &fleet.Label{
		Name:  t.Name() + "foo",
		Query: "select * from foo;",
	}
	label, err := s.ds.NewLabel(context.Background(), label)
	require.NoError(t, err)

	require.NoError(t, s.ds.RecordLabelQueryExecutions(context.Background(), hosts[0], map[uint]*bool{label.ID: new(true)}, time.Now(), false))

	req := countHostsRequest{}
	resp := countHostsResponse{}
	s.DoJSON(
		"GET", "/api/latest/fleet/hosts/count", req, http.StatusOK, &resp,
		"additional_info_filters", "*",
	)
	assert.Equal(t, 3, resp.Count)

	req = countHostsRequest{}
	resp = countHostsResponse{}
	s.DoJSON(
		"GET", "/api/latest/fleet/hosts/count", req, http.StatusOK, &resp,
		"additional_info_filters", "*",
		"label_id", fmt.Sprint(label.ID),
	)
	assert.Equal(t, 1, resp.Count)

	// the count by label accepts the list's sort keys and ignores its page
	resp = countHostsResponse{}
	s.DoJSON(
		"GET", "/api/latest/fleet/hosts/count", req, http.StatusOK, &resp,
		"label_id", fmt.Sprint(label.ID), "order_key", "issues", "page", "1",
	)
	assert.Equal(t, 1, resp.Count)

	// there are 3 hosts, whos names end with ...local0, ...local1, ...local2
	// query by host name

	req = countHostsRequest{}
	resp = countHostsResponse{}
	s.DoJSON(
		"GET", "/api/latest/fleet/hosts/count", req, http.StatusOK, &resp,
		"query", "local0",
	)
	assert.Equal(t, 1, resp.Count)

	req = countHostsRequest{}
	resp = countHostsResponse{}
	s.DoJSON(
		"GET", "/api/latest/fleet/hosts/count", req, http.StatusOK, &resp,
		"query", "local",
	)
	assert.Equal(t, 3, resp.Count)

	// query by host name with leading/trailing whitespace
	req = countHostsRequest{}
	resp = countHostsResponse{}
	s.DoJSON(
		"GET", "/api/latest/fleet/hosts/count", req, http.StatusOK, &resp,
		"query", " local0  ",
	)
	assert.Equal(t, 1, resp.Count)

	req = countHostsRequest{}
	resp = countHostsResponse{}
	s.DoJSON(
		"GET", "/api/latest/fleet/hosts/count", req, http.StatusOK, &resp,
		"query", " local  ",
	)
	assert.Equal(t, 3, resp.Count)

	// query by host name leading/trailing whitespace and label
	req = countHostsRequest{}
	resp = countHostsResponse{}
	s.DoJSON(
		"GET", "/api/latest/fleet/hosts/count", req, http.StatusOK, &resp,
		"label_id", fmt.Sprint(label.ID),
		"query", "   local0	",
	)
	assert.Equal(t, 1, resp.Count)

	req = countHostsRequest{}
	resp = countHostsResponse{}
	s.DoJSON(
		"GET", "/api/latest/fleet/hosts/count", req, http.StatusOK, &resp,
		"label_id", fmt.Sprint(label.ID),
		// only host 0 has the label
		"query", "   local1	",
	)
	assert.Equal(t, 0, resp.Count)

	// filter by low_disk_space criteria is ignored (premium-only filter)
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &resp, "low_disk_space", "32")
	require.Equal(t, len(hosts), resp.Count)
	// but it is still validated for a correct value when provided (as that happens in a middleware before the handler)
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusBadRequest, &resp, "low_disk_space", "123456")

	// the count accepts the list's sort keys
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &resp, "order_key", "issues")
	require.Equal(t, len(hosts), resp.Count)

	// filter by MDM criteria without any host having such information
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &resp, "mdm_id", fmt.Sprint(999))
	require.Equal(t, 0, resp.Count)
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &resp, "mdm_enrollment_status", "manual")
	require.Equal(t, 0, resp.Count)
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &resp, "connected_to_fleet", "true", "fleet_id", "0")
	require.Equal(t, 0, resp.Count)

	// set MDM information on a host
	require.NoError(t, s.ds.SetOrUpdateMDMData(context.Background(), hosts[1].ID, false, true, "https://simplemdm.com", false, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone))
	// also create server with MDM information, which is ignored.
	require.NoError(t, s.ds.SetOrUpdateMDMData(context.Background(), hosts[2].ID, true, true, "https://simplemdm.com", false, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone))
	var mdmID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(context.Background(), q, &mdmID,
			`SELECT id FROM mobile_device_management_solutions WHERE name = ? AND server_url = ?`, fleet.WellKnownMDMSimpleMDM, "https://simplemdm.com")
	})

	// set MDM information for another host installed from DEP and pending enrollment to Fleet MDM
	pendingMDMHost, err := s.ds.NewHost(context.Background(), &fleet.Host{
		Platform:       "darwin",
		HardwareSerial: "532141num832",
		HardwareModel:  "MacBook Pro",
	})
	require.NoError(t, err)
	require.NoError(t, s.ds.SetOrUpdateMDMData(context.Background(), pendingMDMHost.ID, false, false, "https://fleetdm.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))

	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &resp, "mdm_id", fmt.Sprint(mdmID))
	require.Equal(t, 1, resp.Count)
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &resp, "mdm_enrollment_status", "manual")
	require.Equal(t, 1, resp.Count)
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &resp, "mdm_enrollment_status", "automatic")
	require.Equal(t, 0, resp.Count)
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &resp, "mdm_enrollment_status", "unenrolled")
	require.Equal(t, 0, resp.Count)
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &resp, "mdm_enrollment_status", "manual", "mdm_id", fmt.Sprint(mdmID))
	require.Equal(t, 1, resp.Count)
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &resp, "mdm_enrollment_status", "pending")
	require.Equal(t, 1, resp.Count)

	// get the host's MDM info
	var hostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", pendingMDMHost.ID), nil, http.StatusOK, &hostResp)
	require.Equal(t, pendingMDMHost.ID, hostResp.Host.ID)
	require.Equal(t, "Pending", *hostResp.Host.MDM.EnrollmentStatus)
	require.Equal(t, "https://fleetdm.com", *hostResp.Host.MDM.ServerURL)

	// no apple_settings is returned when MDM is not configured
	require.Nil(t, hostResp.Host.MDM.MacOSSettings)
}

func (s *integrationTestSuite) TestListHosts() {
	t := s.T()

	hosts := s.createHosts(t, "darwin", "darwin", "darwin")

	// set disk space information for some hosts
	require.NoError(t, s.ds.SetOrUpdateHostDisksSpace(context.Background(), hosts[0].ID, 10.0, 2.0, 500.0, nil))  // low disk
	require.NoError(t, s.ds.SetOrUpdateHostDisksSpace(context.Background(), hosts[1].ID, 40.0, 4.0, 1000.0, nil)) // not low disk

	var resp listHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp)
	require.Len(t, resp.Hosts, len(hosts))
	for _, h := range resp.Hosts {
		switch h.ID {
		case hosts[0].ID:
			assert.InDelta(t, 10.0, h.GigsDiskSpaceAvailable, 0.001)
			assert.InDelta(t, 2.0, h.PercentDiskSpaceAvailable, 0.001)
		case hosts[1].ID:
			assert.InDelta(t, 40.0, h.GigsDiskSpaceAvailable, 0.001)
			assert.InDelta(t, 4.0, h.PercentDiskSpaceAvailable, 0.001)
		}
		assert.Equal(t, h.SoftwareUpdatedAt, h.CreatedAt)
	}

	// setting the low_disk_space criteria is ignored (premium-only)
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "low_disk_space", "32")
	require.Len(t, resp.Hosts, len(hosts))

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "per_page", "1")
	require.Len(t, resp.Hosts, 1)
	assert.Nil(t, resp.Software)
	assert.Nil(t, resp.MDMSolution)
	assert.Nil(t, resp.MunkiIssue)

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "order_key", "id", "after", fmt.Sprint(hosts[1].ID))
	require.Len(t, resp.Hosts, len(hosts)-2)

	// invalid order_key returns 422
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusUnprocessableEntity, &resp, "order_key", "invalid_column")

	t.Run("order by fleet_name", func(t *testing.T) {
		ctx := t.Context()
		// created in reverse name order, so that sorting by fleet_id or by name gives different results
		fleetB, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "-b"})
		require.NoError(t, err)
		fleetA, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "-a"})
		require.NoError(t, err)
		require.NoError(t, s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&fleetB.ID, []uint{hosts[0].ID})))
		require.NoError(t, s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&fleetA.ID, []uint{hosts[1].ID})))

		// hosts[2] has no fleet, which sorts first
		for direction, want := range map[string][]uint{
			"asc":  {hosts[2].ID, hosts[1].ID, hosts[0].ID},
			"desc": {hosts[0].ID, hosts[1].ID, hosts[2].ID},
		} {
			var sorted listHostsResponse
			s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &sorted, "order_key", "fleet_name", "order_direction", direction)
			require.Len(t, sorted.Hosts, len(hosts))
			for i, h := range sorted.Hosts {
				assert.Equal(t, want[i], h.ID, "order_direction=%s, position %d", direction, i)
			}
		}
	})

	time.Sleep(1 * time.Second)

	// create some software for various hosts
	host2 := hosts[2]
	software := []fleet.Software{
		{Name: "foo", Version: "0.0.1", Source: "chrome_extensions"},
	}
	_, err := s.ds.UpdateHostSoftware(context.Background(), host2.ID, software)
	require.NoError(t, err)
	require.NoError(t, s.ds.LoadHostSoftware(context.Background(), host2, false))

	host1 := hosts[1]
	software = []fleet.Software{
		{Name: "foo", Version: "0.0.2", Source: "chrome_extensions"},
		{Name: "bar", Version: "0.1.0", Source: "application"},
	}
	_, err = s.ds.UpdateHostSoftware(context.Background(), host1.ID, software)
	require.NoError(t, err)
	require.NoError(t, s.ds.LoadHostSoftware(context.Background(), host1, false))

	host0 := hosts[0]
	software = []fleet.Software{
		{Name: "foo", Version: "0.0.2", Source: "chrome_extensions"},
		{Name: "bar", Version: "0.2.0", Source: "not_application"},
	}
	_, err = s.ds.UpdateHostSoftware(context.Background(), host0.ID, software)
	require.NoError(t, err)
	require.NoError(t, s.ds.LoadHostSoftware(context.Background(), host0, false))

	err = s.ds.SyncHostsSoftware(context.Background(), time.Now())
	require.NoError(t, err)
	err = s.ds.SyncHostsSoftwareTitles(context.Background(), time.Now())
	require.NoError(t, err)

	var fooV1ID, fooV2ID, barAppTitleID, fooTitleID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		err := sqlx.GetContext(context.Background(), q, &fooV1ID,
			`SELECT id FROM software WHERE name = ? AND source = ? AND version = ?`, "foo", "chrome_extensions", "0.0.1")
		if err != nil {
			return err
		}
		err = sqlx.GetContext(context.Background(), q, &fooV2ID,
			`SELECT id FROM software WHERE name = ? AND source = ? AND version = ?`, "foo", "chrome_extensions", "0.0.2")
		if err != nil {
			return err
		}
		err = sqlx.GetContext(context.Background(), q, &barAppTitleID,
			`SELECT id FROM software_titles WHERE name = ? AND source = ?`, "bar", "application")
		if err != nil {
			return err
		}
		err = sqlx.GetContext(context.Background(), q, &fooTitleID,
			`SELECT id FROM software_titles WHERE name = ? AND source = ?`, "foo", "chrome_extensions")
		if err != nil {
			return err
		}
		return nil
	})

	// foo v0.0.1 is only installed on host2
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "software_version_id", fmt.Sprint(fooV1ID))
	require.Len(t, resp.Hosts, 1)
	assert.Equal(t, host2.ID, resp.Hosts[0].ID)
	assert.Equal(t, "foo", resp.Software.Name)
	assert.Greater(t, resp.Hosts[0].SoftwareUpdatedAt, resp.Hosts[0].CreatedAt)
	assert.Nil(t, resp.SoftwareTitle)

	var countResp countHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_version_id", fmt.Sprint(fooV1ID))
	require.Equal(t, 1, countResp.Count)

	// foo v0.0.2 is installed on hosts 0 and 1
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "software_version_id", fmt.Sprint(fooV2ID))
	require.Len(t, resp.Hosts, 2)
	require.ElementsMatch(t, []uint{host0.ID, host1.ID}, []uint{resp.Hosts[0].ID, resp.Hosts[1].ID})

	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_version_id", fmt.Sprint(fooV2ID))
	require.Equal(t, 2, countResp.Count)

	// bar/application title is only on host1
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "software_title_id", fmt.Sprint(barAppTitleID))
	require.Len(t, resp.Hosts, 1)
	require.ElementsMatch(t, []uint{host1.ID}, []uint{resp.Hosts[0].ID})
	assert.Equal(t, "bar", resp.SoftwareTitle.Name)
	assert.Equal(t, "application", resp.SoftwareTitle.Source)
	assert.Equal(t, uint(1), resp.SoftwareTitle.HostsCount)
	require.Len(t, resp.SoftwareTitle.Versions, 1)
	assert.Equal(t, "0.1.0", resp.SoftwareTitle.Versions[0].Version)
	assert.Nil(t, resp.Software)

	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_title_id", fmt.Sprint(barAppTitleID))
	require.Equal(t, 1, countResp.Count)

	// foo title is on all 3 hosts
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "software_title_id", fmt.Sprint(fooTitleID))
	require.Len(t, resp.Hosts, 3)
	require.ElementsMatch(t, []uint{host0.ID, host1.ID, host2.ID}, []uint{resp.Hosts[0].ID, resp.Hosts[1].ID, resp.Hosts[2].ID})

	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_title_id", fmt.Sprint(fooTitleID))
	require.Equal(t, 3, countResp.Count)

	// verify invalid combinations of software filters
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusBadRequest, &resp, "software_title_id", fmt.Sprint(fooTitleID), "software_version_id", fmt.Sprint(fooV1ID))
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusBadRequest, &countResp, "software_title_id", fmt.Sprint(fooTitleID), "software_version_id", fmt.Sprint(fooV1ID))

	removedSoftwareIDMessage := `The "software_id" parameter is not available anymore. ` +
		`What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade`
	allHostsLabelIDs, err := s.ds.LabelIDsByName(context.Background(), []string{"All Hosts"}, fleet.TeamFilter{})
	require.NoError(t, err)
	labelHostsPath := fmt.Sprintf("/api/latest/fleet/labels/%d/hosts", allHostsLabelIDs["All Hosts"])
	idParam := fmt.Sprint(fooV1ID)
	getUnprocessableErrorText := func(path string, queryParams ...string) string {
		res := s.DoRaw("GET", path, nil, http.StatusUnprocessableEntity, queryParams...)
		return extractServerErrorText(res.Body)
	}

	// send software_id to each hosts endpoint, the request should be rejected with the Fleet 5 message
	require.Contains(t, getUnprocessableErrorText("/api/latest/fleet/hosts", "software_id", idParam), removedSoftwareIDMessage)
	require.Contains(t, getUnprocessableErrorText("/api/latest/fleet/hosts/count", "software_id", idParam), removedSoftwareIDMessage)
	require.Contains(t, getUnprocessableErrorText("/api/latest/fleet/hosts/report", "software_id", idParam, "format", "csv"), removedSoftwareIDMessage)
	require.Contains(t, getUnprocessableErrorText(labelHostsPath, "software_id", idParam), removedSoftwareIDMessage)

	// send software_id with software_version_id to each hosts endpoint, the request should be rejected with the Fleet 5 message
	require.Contains(t, getUnprocessableErrorText("/api/latest/fleet/hosts", "software_id", idParam, "software_version_id", idParam), removedSoftwareIDMessage)
	require.Contains(t, getUnprocessableErrorText("/api/latest/fleet/hosts/count", "software_id", idParam, "software_version_id", idParam), removedSoftwareIDMessage)
	require.Contains(t, getUnprocessableErrorText("/api/latest/fleet/hosts/report", "software_id", idParam, "software_version_id", idParam, "format", "csv"), removedSoftwareIDMessage)
	require.Contains(t, getUnprocessableErrorText(labelHostsPath, "software_id", idParam, "software_version_id", idParam), removedSoftwareIDMessage)

	user1 := test.NewUser(t, s.ds, "Alice", "alice@example.com", true)
	q := test.NewQuery(t, s.ds, nil, "query1", "select 1", 0, true)
	defer s.cleanupQuery(q.ID)
	globalPolicy0, err := s.ds.NewGlobalPolicy(
		context.Background(), &user1.ID, fleet.PolicyPayload{
			Name:        q.Name,
			Query:       q.Query,
			Description: q.Description,
		},
	)
	require.NoError(t, err)

	require.NoError(
		t,
		errOnly(s.ds.RecordPolicyQueryExecutions(context.Background(), host2, map[uint]*bool{globalPolicy0.ID: new(false)}, time.Now(), false, nil)),
	)

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "software_version_id", fmt.Sprint(fooV1ID))
	require.Len(t, resp.Hosts, 1)
	assert.Equal(t, uint64(1), resp.Hosts[0].HostIssues.FailingPoliciesCount)
	assert.Equal(t, uint64(1), resp.Hosts[0].HostIssues.TotalIssuesCount)
	assert.Nil(t, resp.Hosts[0].HostIssues.CriticalVulnerabilitiesCount)

	resp = listHostsResponse{}
	// disable_failing_policies has been deprecated and is no longer documented; it is an alias for disable_issues
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "software_version_id", fmt.Sprint(fooV1ID), "disable_failing_policies", "true")
	require.Len(t, resp.Hosts, 1)
	assert.Zero(t, resp.Hosts[0].HostIssues.FailingPoliciesCount)
	assert.Zero(t, resp.Hosts[0].HostIssues.TotalIssuesCount)
	assert.Nil(t, resp.Hosts[0].HostIssues.CriticalVulnerabilitiesCount)

	resp = listHostsResponse{}
	s.DoJSON(
		"GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "software_version_id", fmt.Sprint(fooV1ID), "disable_issues", "true",
	)
	require.Len(t, resp.Hosts, 1)
	assert.Zero(t, resp.Hosts[0].HostIssues.FailingPoliciesCount)
	assert.Zero(t, resp.Hosts[0].HostIssues.TotalIssuesCount)
	assert.Nil(t, resp.Hosts[0].HostIssues.CriticalVulnerabilitiesCount)

	// filter by MDM criteria without any host having such information
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "mdm_id", fmt.Sprint(999))
	require.Empty(t, resp.Hosts)
	assert.Nil(t, resp.Software)
	assert.Nil(t, resp.MDMSolution)
	assert.Nil(t, resp.MunkiIssue)
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "mdm_enrollment_status", "manual")
	require.Empty(t, resp.Hosts)
	assert.Nil(t, resp.Software)
	assert.Nil(t, resp.MDMSolution)
	assert.Nil(t, resp.MunkiIssue)
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "connected_to_fleet", "true", "fleet_id", "0")
	require.Empty(t, resp.Hosts)
	// and same by munki issue id
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "munki_issue_id", fmt.Sprint(999))
	require.Empty(t, resp.Hosts)
	assert.Nil(t, resp.Software)
	assert.Nil(t, resp.MDMSolution)
	assert.Nil(t, resp.MunkiIssue)

	// set MDM information on a host
	require.NoError(t, s.ds.SetOrUpdateMDMData(context.Background(), host2.ID, false, true, "https://simplemdm.com", false, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone))
	var mdmID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(context.Background(), q, &mdmID,
			`SELECT id FROM mobile_device_management_solutions WHERE name = ? AND server_url = ?`, fleet.WellKnownMDMSimpleMDM, "https://simplemdm.com")
	})

	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp)

	// set MDM information for another host installed from DEP and pending enrollment to Fleet MDM
	pendingMDMHost, err := s.ds.NewHost(context.Background(), &fleet.Host{
		Platform:       "darwin",
		HardwareSerial: "532141num832",
		HardwareModel:  "MacBook Pro",
	})
	require.NoError(t, err)
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(context.Background(), "INSERT INTO mobile_device_management_solutions (name, server_url) VALUES ('https://fleetdm.com', 'Fleet')")
		require.NoError(t, err)
		return err
	})
	require.NoError(t, s.ds.SetOrUpdateMDMData(context.Background(), pendingMDMHost.ID, false, false, "https://fleetdm.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))

	// generate aggregated stats
	require.NoError(t, s.ds.GenerateAggregatedMunkiAndMDM(context.Background()))

	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "mdm_enrollment_status", "pending")
	require.Len(t, resp.Hosts, 1)
	require.Equal(t, "532141num832", resp.Hosts[0].HardwareSerial)
	assert.Nil(t, resp.Software)
	assert.Nil(t, resp.MunkiIssue)
	require.Nil(t, resp.MDMSolution) // MDM solution is included only if `mdm_id` query param is specified`

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "mdm_enrollment_status", "manual")
	require.Len(t, resp.Hosts, 1)
	assert.Nil(t, resp.Software)
	assert.Nil(t, resp.MDMSolution)
	assert.Nil(t, resp.MunkiIssue)

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "mdm_enrollment_status", "automatic")
	require.Empty(t, resp.Hosts)
	assert.Nil(t, resp.Software)
	assert.Nil(t, resp.MDMSolution)
	assert.Nil(t, resp.MunkiIssue)

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "mdm_enrollment_status", "unenrolled")
	require.Empty(t, resp.Hosts)
	assert.Nil(t, resp.Software)
	assert.Nil(t, resp.MDMSolution)
	assert.Nil(t, resp.MunkiIssue)

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "mdm_id", fmt.Sprint(mdmID))
	require.Len(t, resp.Hosts, 1)
	assert.Nil(t, resp.Software)
	assert.Nil(t, resp.MunkiIssue)
	require.NotNil(t, resp.MDMSolution)
	assert.Equal(t, mdmID, resp.MDMSolution.ID)
	assert.Equal(t, fleet.WellKnownMDMSimpleMDM, resp.MDMSolution.Name)
	assert.Equal(t, "https://simplemdm.com", resp.MDMSolution.ServerURL)

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "mdm_id", fmt.Sprint(mdmID), "mdm_enrollment_status", "manual")
	require.Len(t, resp.Hosts, 1)
	assert.Nil(t, resp.Software)
	assert.Nil(t, resp.MunkiIssue)
	assert.NotNil(t, resp.MDMSolution)
	assert.Equal(t, mdmID, resp.MDMSolution.ID)

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusBadRequest, &resp, "mdm_enrollment_status", "invalid-status")

	// Filter by inexistent software.
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "software_version_id", fmt.Sprint(9999))
	require.Empty(t, resp.Hosts)
	assert.Nil(t, resp.Software)

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "software_title_id", fmt.Sprint(9999))
	require.Empty(t, resp.Hosts)
	assert.Nil(t, resp.SoftwareTitle)

	// Filter by non-existent team.
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusBadRequest, &resp, "fleet_id", fmt.Sprint(9999))

	// set munki information on a host
	require.NoError(t, s.ds.SetOrUpdateMunkiInfo(context.Background(), host2.ID, "1.2.3", []string{"err"}, []string{"warn"}))
	var errMunkiID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(context.Background(), q, &errMunkiID,
			`SELECT id FROM munki_issues WHERE name = 'err' AND issue_type = 'error'`)
	})
	// generate aggregated stats
	require.NoError(t, s.ds.GenerateAggregatedMunkiAndMDM(context.Background()))

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "munki_issue_id", fmt.Sprint(errMunkiID))
	require.Len(t, resp.Hosts, 1)
	assert.Nil(t, resp.Software)
	assert.Nil(t, resp.MDMSolution)
	require.NotNil(t, resp.MunkiIssue)
	assert.Equal(t, fleet.MunkiIssue{
		ID:        errMunkiID,
		Name:      "err",
		IssueType: "error",
	}, *resp.MunkiIssue)

	// filters can be combined, no problem
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "munki_issue_id", fmt.Sprint(errMunkiID), "mdm_id", fmt.Sprint(mdmID))
	require.Len(t, resp.Hosts, 1)
	assert.Nil(t, resp.Software)
	assert.NotNil(t, resp.MDMSolution)
	assert.NotNil(t, resp.MunkiIssue)

	// set operating system information on a host
	testOS := fleet.OperatingSystem{Name: "fooOS", Version: "4.2", Arch: "64bit", KernelVersion: "13.37", Platform: "bar"}
	require.NoError(t, s.ds.UpdateHostOperatingSystem(context.Background(), host2.ID, testOS))
	var osID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(context.Background(), q, &osID,
			`SELECT id FROM operating_systems WHERE name = ? AND version = ?`, "fooOS", "4.2")
	})
	require.Positive(t, osID)

	// generate aggregated stats
	require.NoError(t, s.ds.UpdateOSVersions(context.Background()))

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "os_name", testOS.Name, "os_version", testOS.Version)
	require.Len(t, resp.Hosts, 1)

	expected := resp.Hosts[0]
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "os_id", fmt.Sprintf("%d", osID))
	require.Len(t, resp.Hosts, 1)
	require.Equal(t, expected, resp.Hosts[0])

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "os_name", "unknownOS", "os_version", "4.2")
	require.Empty(t, resp.Hosts)

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "os_id", fmt.Sprintf("%d", osID+1337))
	require.Empty(t, resp.Hosts)

	// populate software for hosts
	now := time.Now()

	inserted, err := s.ds.InsertSoftwareVulnerability(context.Background(), fleet.SoftwareVulnerability{
		SoftwareID: host2.Software[0].ID,
		CVE:        "cve-123-123-123",
	}, fleet.NVDSource)
	require.NoError(t, err)
	require.True(t, inserted)

	require.NoError(t, s.ds.InsertCVEMeta(context.Background(), []fleet.CVEMeta{{
		CVE:              "cve-123-123-123",
		CVSSScore:        new(5.4),
		EPSSProbability:  new(0.5),
		CISAKnownExploit: new(true),
		Published:        &now,
		Description:      "a long description of the cve",
	}}))

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "populate_software", "true")
	require.Len(t, resp.Hosts, 4)
	for _, h := range resp.Hosts {
		if h.ID == hosts[2].ID {
			require.NotEmpty(t, h.Software)
			require.Len(t, h.Software, 1)
			require.NotEmpty(t, h.Software[0].Vulnerabilities)

			// all these should be nil because this isn't Premium
			require.Nil(t, h.Software[0].Vulnerabilities[0].CVSSScore)
			require.Nil(t, h.Software[0].Vulnerabilities[0].EPSSProbability)
			require.Nil(t, h.Software[0].Vulnerabilities[0].CISAKnownExploit)
			require.Nil(t, h.Software[0].Vulnerabilities[0].CVEPublished)
			require.Nil(t, h.Software[0].Vulnerabilities[0].Description)
			require.Nil(t, h.Software[0].Vulnerabilities[0].ResolvedInVersion)
		}
		assert.Nil(t, h.Policies)
	}

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "populate_software", "false", "populate_policies", "false")
	require.Len(t, resp.Hosts, 4)
	for _, h := range resp.Hosts {
		require.Empty(t, h.Software)
		assert.Nil(t, h.Policies)
	}

	// Populate policies for hosts. One policy was created earlier.
	ctx := context.Background()
	globalPolicy1, err := s.ds.NewGlobalPolicy(
		ctx, &test.UserAdmin.ID, fleet.PolicyPayload{
			Name:  "foobar0",
			Query: "SELECT 0;",
		},
	)
	require.NoError(t, err)

	for _, host := range hosts {
		// All hosts pass the globalPolicy1
		_, err := s.ds.RecordPolicyQueryExecutions(
			context.Background(), host, map[uint]*bool{globalPolicy1.ID: new(true)}, time.Now(), false, nil,
		)
		require.NoError(t, err)
	}

	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "populate_policies", "true")
	require.Len(t, resp.Hosts, len(hosts)+1) // +1 for the pending MDM host
	for _, h := range resp.Hosts {
		if h.ID == hosts[0].ID {
			policies := *h.Policies
			require.Len(t, policies, 2)
			assert.Equal(t, globalPolicy0.Name, policies[0].Name)
			assert.Empty(t, policies[0].Response)
			assert.Equal(t, globalPolicy1.Name, policies[1].Name)
			assert.Equal(t, "pass", policies[1].Response)
		} else if h.ID == hosts[2].ID {
			policies := *h.Policies
			require.Len(t, policies, 2)
			assert.Equal(t, globalPolicy0.Name, policies[0].Name)
			assert.Equal(t, "fail", policies[0].Response)
			assert.Equal(t, globalPolicy1.Name, policies[1].Name)
			assert.Equal(t, "pass", policies[1].Response)
		}
	}

	// there are 3 hosts, whos names end with ...local0, ...local1, ...local2
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "query", "local0")
	require.Len(t, resp.Hosts, 1)
	require.Contains(t, resp.Hosts[0].Hostname, "local0")
	resp = listHostsResponse{}
	// now with leading/trailing whitespace
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "query", " local0 ")
	require.Len(t, resp.Hosts, 1)
	require.Contains(t, resp.Hosts[0].Hostname, "local0")

	// Add users to hosts
	users := []fleet.HostUser{
		{
			Uid:       1,
			Username:  "root",
			Type:      "local",
			GroupName: "root",
			Shell:     "/bin/sh",
		},
		{
			Uid:       1001,
			Username:  "username",
			Type:      "local",
			GroupName: "usergroup",
			Shell:     "/bin/sh",
		},
	}
	err = s.ds.SaveHostUsers(ctx, host0.ID, users)
	require.NoError(t, err)

	// Add labels to host
	label1, err := s.ds.NewLabel(ctx, &fleet.Label{Name: "First Label"})
	require.NoError(t, err)
	label2, err := s.ds.NewLabel(ctx, &fleet.Label{Name: "Second Label"})
	require.NoError(t, err)

	err = s.ds.AddLabelsToHost(ctx, host0.ID, []uint{label1.ID, label2.ID})
	require.NoError(t, err)

	// Without "populate_users" and "populate_labels" query params, no users or labels
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "query", "local0")
	require.Len(t, resp.Hosts, 1)
	require.Contains(t, resp.Hosts[0].Hostname, "local0")
	require.Empty(t, resp.Hosts[0].Users)
	require.Empty(t, resp.Hosts[0].Labels)

	// With "populate_users" query param
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "query", "local0", "populate_users", "true")
	require.Len(t, resp.Hosts, 1)
	require.Contains(t, resp.Hosts[0].Hostname, "local0")
	require.Len(t, resp.Hosts[0].Users, 2)
	require.Equal(t, resp.Hosts[0].Users[0], users[0])
	require.Equal(t, resp.Hosts[0].Users[1], users[1])

	// With "populate_labels" query param
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "query", "local0", "populate_labels", "true")
	require.Len(t, resp.Hosts, 1)
	require.Contains(t, resp.Hosts[0].Hostname, "local0")
	require.Len(t, resp.Hosts[0].Labels, 2)
	require.Equal(t, label1.Name, resp.Hosts[0].Labels[0].Name)
	require.Equal(t, label2.Name, resp.Hosts[0].Labels[1].Name)

	// With "include_device_status" query param
	resp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &resp, "query", "local0", "include_device_status", "true")
	require.Len(t, resp.Hosts, 1)
	require.Contains(t, resp.Hosts[0].Hostname, "local0")
	require.Equal(t, string(fleet.DeviceStatusUnlocked), *resp.Hosts[0].MDM.DeviceStatus)
	require.Equal(t, string(fleet.PendingActionNone), *resp.Hosts[0].MDM.PendingAction)
}

func (s *integrationTestSuite) TestListHostsPopulateSoftwareWithInstalledPaths() {
	t := s.T()
	ctx := context.Background()

	// Create a host for this test
	host, err := s.ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         new(t.Name() + "1"),
		OsqueryHostID:   new(t.Name() + "1"),
		UUID:            t.Name() + "1",
		Hostname:        t.Name() + "foo.local",
		PrimaryIP:       "192.168.1.10",
		PrimaryMac:      "30-65-EC-6F-C4-58",
		Platform:        "darwin",
	})
	require.NoError(t, err)
	require.NotNil(t, host)

	// Create software with installed paths and signature information
	software := []fleet.Software{
		{
			Name:             "Google Chrome.app",
			Version:          "121.0.6167.160",
			Source:           "chrome_extensions",
			ExtensionID:      "test-extension-id",
			ExtensionFor:     "chrome",
			BundleIdentifier: "com.google.Chrome",
		},
	}
	hostSoftware, err := s.ds.UpdateHostSoftware(ctx, host.ID, software)
	require.NoError(t, err)
	require.Len(t, hostSoftware.CurrInstalled(), 1)

	// Add installed paths and signature information
	swPaths := map[string]fleet.ExecutableHashes{}
	testCdHash := "abc123hash"
	testExecHash := "def456hash"
	testExecPath := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	for _, s := range software {
		pathItems := [][5]string{
			{"/Applications/Google Chrome.app", "EQHXZ8M8AV", testCdHash, testExecHash, testExecPath},
			{"/Users/test/Applications/Google Chrome.app", "", "", "", ""},
		}
		for _, pathItem := range pathItems {
			path := pathItem[0]
			teamIdentifier := pathItem[1]
			cdHash := pathItem[2]
			eHash := pathItem[3]
			ePath := pathItem[4]
			key := fmt.Sprintf(
				"%s%s%s%s%s%s%s%s%s%s%s",
				path, fleet.SoftwareFieldSeparator, teamIdentifier, fleet.SoftwareFieldSeparator, cdHash, fleet.SoftwareFieldSeparator, eHash, fleet.SoftwareFieldSeparator, ePath, fleet.SoftwareFieldSeparator, s.ToUniqueStr(),
			)
			swPaths[key] = nil
		}
	}
	err = s.ds.UpdateHostSoftwareInstalledPaths(ctx, host.ID, swPaths, hostSoftware)
	require.NoError(t, err)

	// Sync to ensure counts are updated
	err = s.ds.SyncHostsSoftware(ctx, time.Now().UTC())
	require.NoError(t, err)

	// Test: GET /api/latest/fleet/hosts with populate_software=true
	var listResp listHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "populate_software", "true")

	// Find our test host in the response
	var testHost *fleet.HostResponse
	for i, h := range listResp.Hosts {
		if h.ID == host.ID {
			testHost = &listResp.Hosts[i]
			break
		}
	}
	require.NotNil(t, testHost, "test host not found in response")

	// Verify software is populated
	require.NotEmpty(t, testHost.Software, "software should be populated")
	require.Len(t, testHost.Software, 1, "expected 1 software entry")

	// Verify the software entry has the expected fields
	sw := testHost.Software[0]
	assert.Equal(t, "Google Chrome.app", sw.Name)
	assert.Equal(t, "121.0.6167.160", sw.Version)
	assert.Equal(t, "chrome_extensions", sw.Source)
	assert.Equal(t, "test-extension-id", sw.ExtensionID)
	assert.Equal(t, "chrome", sw.ExtensionFor)
	assert.Equal(t, "com.google.Chrome", sw.BundleIdentifier)

	// Verify installed_paths is populated and not empty
	assert.NotEmpty(t, sw.InstalledPaths, "installed_paths should be populated")
	assert.Len(t, sw.InstalledPaths, 2, "expected 2 installed paths")
	assert.Contains(t, sw.InstalledPaths, "/Applications/Google Chrome.app")
	assert.Contains(t, sw.InstalledPaths, "/Users/test/Applications/Google Chrome.app")

	// Verify signature_information is populated
	assert.NotEmpty(t, sw.PathSignatureInformation, "signature_information should be populated")
	assert.Len(t, sw.PathSignatureInformation, 2, "expected 2 signature information entries")

	// Sort by installed path for consistent ordering
	sort.Slice(sw.PathSignatureInformation, func(i, j int) bool {
		return sw.PathSignatureInformation[i].InstalledPath < sw.PathSignatureInformation[j].InstalledPath
	})

	// Verify first signature information (system-level with team identifier)
	sigInfo0 := sw.PathSignatureInformation[0]
	assert.Equal(t, "/Applications/Google Chrome.app", sigInfo0.InstalledPath)
	assert.Equal(t, "EQHXZ8M8AV", sigInfo0.TeamIdentifier)
	assert.NotNil(t, sigInfo0.CDHashSHA256)
	assert.Equal(t, testCdHash, *sigInfo0.CDHashSHA256)
	assert.NotNil(t, *sigInfo0.ExecutableSHA256)
	assert.Equal(t, testExecHash, *sigInfo0.ExecutableSHA256)
	assert.NotNil(t, *sigInfo0.ExecutablePath)
	assert.Equal(t, testExecPath, *sigInfo0.ExecutablePath)

	// Verify second signature information (user-level without team identifier)
	sigInfo1 := sw.PathSignatureInformation[1]
	assert.Equal(t, "/Users/test/Applications/Google Chrome.app", sigInfo1.InstalledPath)
	assert.Empty(t, sigInfo1.TeamIdentifier)
	assert.Nil(t, sigInfo1.CDHashSHA256)
	assert.Nil(t, sigInfo1.ExecutableSHA256)
	assert.Nil(t, sigInfo1.ExecutablePath)

	// Also verify the JSON marshaling by checking the raw JSON response
	rawResp := s.Do("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, "populate_software", "true")
	defer rawResp.Body.Close()
	body, err := io.ReadAll(rawResp.Body)
	require.NoError(t, err)

	// Verify the JSON contains our expected fields
	assert.Contains(t, string(body), "installed_paths", "JSON should contain installed_paths field")
	assert.Contains(t, string(body), "signature_information", "JSON should contain signature_information field")
	assert.Contains(t, string(body), "/Applications/Google Chrome.app", "JSON should contain the installed path")
	assert.Contains(t, string(body), "EQHXZ8M8AV", "JSON should contain the team identifier")
	assert.Contains(t, string(body), "abc123hash", "JSON should contain the hash")
}

func (s *integrationTestSuite) TestListHostsPopulateEndUsers() {
	t := s.T()
	ctx := context.Background()

	host, err := s.ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         new(t.Name() + "1"),
		OsqueryHostID:   new(t.Name() + "1"),
		UUID:            t.Name() + "1",
		Hostname:        t.Name() + "foo.local",
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// ReplaceHostDeviceMapping rejects mixed sources, so write one source at a time.
	require.NoError(t, s.ds.ReplaceHostDeviceMapping(ctx, host.ID, []*fleet.HostDeviceMapping{
		{HostID: host.ID, Email: "anna@acme.com", Source: fleet.DeviceMappingMDMIdpAccounts},
	}, fleet.DeviceMappingMDMIdpAccounts))
	require.NoError(t, s.ds.ReplaceHostDeviceMapping(ctx, host.ID, []*fleet.HostDeviceMapping{
		{HostID: host.ID, Email: "anna@example.com", Source: "google_chrome_profiles"},
	}, "google_chrome_profiles"))

	findHost := func(resp listHostsResponse) *fleet.HostResponse {
		for i, h := range resp.Hosts {
			if h.ID == host.ID {
				return &resp.Hosts[i]
			}
		}
		return nil
	}

	// end users are omitted unless populate_end_users is set
	var listResp listHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp)
	got := findHost(listResp)
	require.NotNil(t, got)
	require.Empty(t, got.EndUsers)

	listResp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "populate_end_users", "true")
	got = findHost(listResp)
	require.NotNil(t, got)
	require.Len(t, got.EndUsers, 1)
	assert.Equal(t, "anna@acme.com", got.EndUsers[0].IdpUserName)
	require.Len(t, got.EndUsers[0].OtherEmails, 1)
	assert.Equal(t, "anna@example.com", got.EndUsers[0].OtherEmails[0].Email)
	assert.Equal(t, "google_chrome_profiles", got.EndUsers[0].OtherEmails[0].Source)

	s.Do("GET", "/api/latest/fleet/hosts", nil, http.StatusBadRequest, "populate_end_users", "foo").Body.Close()
}

func (s *integrationTestSuite) TestGetHostSummary() {
	t := s.T()
	ctx := context.Background()

	hosts := s.createHosts(t)

	team1, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "team1"})
	require.NoError(t, err)
	team2, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "team2"})
	require.NoError(t, err)

	require.NoError(t, s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{hosts[0].ID})))

	// set disk space information for hosts [0] and [1]
	require.NoError(t, s.ds.SetOrUpdateHostDisksSpace(ctx, hosts[0].ID, 1.0, 2.0, 500.0, new(600.0)))
	require.NoError(t, s.ds.SetOrUpdateHostDisksSpace(ctx, hosts[1].ID, 3.0, 4.0, 1000.0, new(1200.0)))

	var getHostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hosts[0].ID), nil, http.StatusOK, &getHostResp)
	assert.InDelta(t, 1.0, getHostResp.Host.GigsDiskSpaceAvailable, 0.001)
	assert.InDelta(t, 2.0, getHostResp.Host.PercentDiskSpaceAvailable, 0.001)
	assert.InDelta(t, 500.0, getHostResp.Host.GigsTotalDiskSpace, 0.001)
	assert.Equal(t, new(600.0), getHostResp.Host.GigsAllDiskSpace)

	var resp getHostSummaryResponse

	// no team filter
	s.DoJSON("GET", "/api/latest/fleet/host_summary", nil, http.StatusOK, &resp)
	require.Equal(t, resp.TotalsHostsCount, uint(len(hosts)))
	require.Nil(t, resp.LowDiskSpaceCount)
	require.Len(t, resp.Platforms, 3)
	gotPlatforms, wantPlatforms := make([]string, 3), []string{"linux", "debian", "rhel"}
	for i, p := range resp.Platforms {
		gotPlatforms[i] = p.Platform
		// each platform has a count of 1
		require.Equal(t, uint(1), p.HostsCount)
	}
	require.ElementsMatch(t, wantPlatforms, gotPlatforms)
	require.Nil(t, resp.TeamID)
	assert.NotEmpty(t, resp.BuiltinLabels)
	// the Linux total was removed; the "All Linux" label count replaces it
	rawSummary, err := io.ReadAll(s.DoRaw("GET", "/api/latest/fleet/host_summary", nil, http.StatusOK).Body)
	require.NoError(t, err)
	require.NotContains(t, string(rawSummary), "all_linux_count")
	for _, lbl := range resp.BuiltinLabels {
		assert.Equal(t, fleet.LabelTypeBuiltIn, lbl.LabelType)
	}
	builtinsCount := len(resp.BuiltinLabels)

	// host summary builtin labels match list labels response
	var listResp fleet.ListLabelsResponse
	s.DoJSON("GET", "/api/latest/fleet/labels", nil, http.StatusOK, &listResp)
	assert.NotEmpty(t, listResp.Labels)
	for _, lbl := range listResp.Labels {
		assert.Equal(t, fleet.LabelTypeBuiltIn, lbl.LabelType)
	}
	assert.Equal(t, len(listResp.Labels), builtinsCount)

	// 'after' param is not supported for labels
	s.DoJSON("GET", "/api/latest/fleet/labels", nil, http.StatusBadRequest, &listResp, "order_key", "id", "after", "1")

	// ordering by host_count when include_host_counts=false is rejected
	res := s.Do("GET", "/api/latest/fleet/labels", nil, http.StatusBadRequest, "order_key", "host_count", "include_host_counts", "false")
	require.Contains(t, extractServerErrorText(res.Body), "Invalid order_key (host_count cannot be ordered when they are disabled)")

	// ordering by host_count with include_host_counts=true is allowed
	listResp = fleet.ListLabelsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/labels", nil, http.StatusOK, &listResp, "order_key", "host_count", "include_host_counts", "true")

	// ordering by host_count without include_host_counts (default true) is allowed
	listResp = fleet.ListLabelsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/labels", nil, http.StatusOK, &listResp, "order_key", "host_count")

	// include_host_counts=false with a different order_key is allowed
	listResp = fleet.ListLabelsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/labels", nil, http.StatusOK, &listResp, "order_key", "name", "include_host_counts", "false")

	// team filter, no host
	s.DoJSON("GET", "/api/latest/fleet/host_summary", nil, http.StatusOK, &resp, "fleet_id", fmt.Sprint(team2.ID))
	require.Equal(t, uint(0), resp.TotalsHostsCount)
	require.Empty(t, resp.Platforms)
	require.Equal(t, team2.ID, *resp.TeamID)

	// team filter, one host, low_disk_count is ignored as not premium
	s.DoJSON("GET", "/api/latest/fleet/host_summary", nil, http.StatusOK, &resp, "fleet_id", fmt.Sprint(team1.ID), "low_disk_space", "2")
	require.Equal(t, uint(1), resp.TotalsHostsCount)
	require.Nil(t, resp.LowDiskSpaceCount)
	require.Len(t, resp.Platforms, 1)
	require.Equal(t, "debian", resp.Platforms[0].Platform)
	require.Equal(t, uint(1), resp.Platforms[0].HostsCount)
	require.Equal(t, team1.ID, *resp.TeamID)

	s.DoJSON("GET", "/api/latest/fleet/host_summary", nil, http.StatusOK, &resp, "fleet_id", fmt.Sprint(team1.ID), "platform", "linux")
	require.Equal(t, uint(1), resp.TotalsHostsCount)
	require.Equal(t, "debian", resp.Platforms[0].Platform)

	s.DoJSON("GET", "/api/latest/fleet/host_summary", nil, http.StatusOK, &resp, "platform", "rhel")
	require.Equal(t, uint(1), resp.TotalsHostsCount)
	require.Equal(t, "rhel", resp.Platforms[0].Platform)

	s.DoJSON("GET", "/api/latest/fleet/host_summary", nil, http.StatusOK, &resp, "platform", "linux")
	require.Equal(t, uint(3), resp.TotalsHostsCount)
	require.Len(t, resp.Platforms, 3)
	for i, p := range resp.Platforms {
		gotPlatforms[i] = p.Platform
		// each platform has a count of 1
		require.Equal(t, uint(1), p.HostsCount)
	}
	require.ElementsMatch(t, wantPlatforms, gotPlatforms)

	s.DoJSON("GET", "/api/latest/fleet/host_summary", nil, http.StatusOK, &resp, "platform", "darwin")
	require.Equal(t, uint(0), resp.TotalsHostsCount)
	require.Empty(t, resp.Platforms)

	// invalid low_disk_space value is still validated and results in error
	s.DoJSON("GET", "/api/latest/fleet/host_summary", nil, http.StatusBadRequest, &resp, "low_disk_space", "1234")
}

func (s *integrationTestSuite) TestHostDetailsUpdatesStaleHostIssues() {
	t := s.T()
	ctx := context.Background()

	// create host
	hosts := s.createHosts(t, "linux")
	host := hosts[0]

	staleIssuesCount, freshIssueCount := uint64(500), uint64(0)
	// create host_issues for it with stale data
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO host_issues (host_id, total_issues_count) VALUES (?, ?)`, host.ID, staleIssuesCount)
		return err
	})

	// hit endpoint: host issues should still be stale, since last updated was less than a minute ago
	hostResp := getHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", host.ID), nil, http.StatusOK, &hostResp)

	require.Equal(t, hostResp.Host.HostIssues.TotalIssuesCount, staleIssuesCount)

	// set updated_at to longer than minute ago
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE host_issues SET updated_at = ? WHERE host_id = ?`, time.Now().Add(-2*time.Minute), host.ID)
		return err
	})
	// hit endpoint: should have been updated this time
	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", host.ID), nil, http.StatusOK, &hostResp)
	require.Equal(t, hostResp.Host.HostIssues.TotalIssuesCount, freshIssueCount)
}

func (s *integrationTestSuite) TestHostsAddToTeam() {
	t := s.T()

	ctx := context.Background()

	tm1, err := s.ds.NewTeam(ctx, &fleet.Team{
		Name: uuid.New().String(),
	})
	require.NoError(t, err)
	tm2, err := s.ds.NewTeam(ctx, &fleet.Team{
		Name: uuid.New().String(),
	})
	require.NoError(t, err)

	hosts := s.createHosts(t)
	var refetchResp refetchHostResponse
	// refetch existing
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/refetch", hosts[0].ID), nil, http.StatusOK, &refetchResp)
	require.NoError(t, refetchResp.Err)

	// refetch unknown
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/refetch", hosts[2].ID+1), nil, http.StatusNotFound, &refetchResp)

	// get by identifier unknown
	var getResp getHostResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts/no-such-host", nil, http.StatusNotFound, &getResp)

	// get by identifier valid
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%s", hosts[0].UUID), nil, http.StatusOK, &getResp)
	require.Equal(t, hosts[0].ID, getResp.Host.ID)
	require.Nil(t, getResp.Host.TeamID)

	// assign host0 and host1 to team 1
	var addResp addHostsToTeamResponse
	s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{
		TeamID:  &tm1.ID,
		HostIDs: []uint{hosts[0].ID, hosts[1].ID},
	}, http.StatusOK, &addResp)
	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeTransferredHostsToTeam{}.ActivityName(),
		fmt.Sprintf(`{"fleet_id": %d, "fleet_name": %q, "host_ids": [%d, %d], "host_display_names": [%q, %q]}`,
			tm1.ID, tm1.Name, hosts[0].ID, hosts[1].ID, hosts[0].DisplayName(), hosts[1].DisplayName()),
		0,
	)

	// transferring a mix of real and non-existent host IDs is rejected as not
	// found, so fabricated IDs can't reach the audit trail: the latest
	// transferred_hosts activity is still the one recorded above.
	lastTransferActivityID := s.lastActivityOfTypeMatches(fleet.ActivityTypeTransferredHostsToTeam{}.ActivityName(), "", 0)
	nonExistentHostID := hosts[2].ID + 1000
	s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{
		TeamID:  &tm1.ID,
		HostIDs: []uint{hosts[0].ID, nonExistentHostID},
	}, http.StatusNotFound, &addResp)
	s.lastActivityOfTypeMatches(fleet.ActivityTypeTransferredHostsToTeam{}.ActivityName(), "", lastTransferActivityID)

	// transferring only non-existent host IDs is rejected the same way.
	s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{
		TeamID:  &tm1.ID,
		HostIDs: []uint{nonExistentHostID},
	}, http.StatusNotFound, &addResp)
	s.lastActivityOfTypeMatches(fleet.ActivityTypeTransferredHostsToTeam{}.ActivityName(), "", lastTransferActivityID)

	// a host listed more than once is recorded once
	s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{
		TeamID:  &tm1.ID,
		HostIDs: []uint{hosts[0].ID, hosts[0].ID, hosts[1].ID, hosts[0].ID},
	}, http.StatusOK, &addResp)
	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeTransferredHostsToTeam{}.ActivityName(),
		fmt.Sprintf(`{"fleet_id": %d, "fleet_name": %q, "host_ids": [%d, %d], "host_display_names": [%q, %q]}`,
			tm1.ID, tm1.Name, hosts[0].ID, hosts[1].ID, hosts[0].DisplayName(), hosts[1].DisplayName()),
		0,
	)

	// check that hosts are now part of team 1
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hosts[0].ID), nil, http.StatusOK, &getResp)
	require.NotNil(t, getResp.Host.TeamID)
	require.Equal(t, tm1.ID, *getResp.Host.TeamID)

	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%s", hosts[0].UUID), nil, http.StatusOK, &getResp)
	require.NotNil(t, getResp.Host.TeamID)
	require.Equal(t, tm1.ID, *getResp.Host.TeamID)
	require.NotNil(t, getResp.Host.TeamName)
	require.Equal(t, tm1.Name, *getResp.Host.TeamName)

	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hosts[1].ID), nil, http.StatusOK, &getResp)
	require.NotNil(t, getResp.Host.TeamID)
	require.Equal(t, tm1.ID, *getResp.Host.TeamID)
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hosts[2].ID), nil, http.StatusOK, &getResp)
	require.Nil(t, getResp.Host.TeamID)

	// assign host2 to team 2 with filter
	var addfResp addHostsToTeamByFilterResponse
	req := addHostsToTeamByFilterRequest{
		TeamID:  &tm2.ID,
		Filters: &map[string]any{"query": hosts[2].Hostname},
	}

	s.DoJSON("POST", "/api/latest/fleet/hosts/transfer/filter", req, http.StatusOK, &addfResp)
	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeTransferredHostsToTeam{}.ActivityName(),
		fmt.Sprintf(`{"fleet_id": %d, "fleet_name": %q, "host_ids": [%d], "host_display_names": [%q]}`,
			tm2.ID, tm2.Name, hosts[2].ID, hosts[2].DisplayName()),
		0,
	)

	// check that host2 is now part of team 2
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hosts[2].ID), nil, http.StatusOK, &getResp)
	require.NotNil(t, getResp.Host.TeamID)
	require.Equal(t, tm2.ID, *getResp.Host.TeamID)

	// get all hosts label
	lblIDs, err := s.ds.LabelIDsByName(context.Background(), []string{"All Hosts"}, fleet.TeamFilter{})
	require.NoError(t, err)
	labelID := lblIDs["All Hosts"]

	// Add label to host0
	err = s.ds.RecordLabelQueryExecutions(context.Background(), hosts[0], map[uint]*bool{labelID: new(true)}, time.Now(), false)
	require.NoError(t, err)

	// offline status filter request should not move hosts
	req = addHostsToTeamByFilterRequest{
		TeamID:  &tm2.ID,
		Filters: &map[string]any{"status": "offline", "label_id": float64(labelID)},
	}
	var hostsResp listHostsResponse
	s.DoJSON("POST", "/api/latest/fleet/hosts/transfer/filter", req, http.StatusOK, &addfResp)
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &hostsResp)
	require.Len(t, hostsResp.Hosts, 3)
	require.Equal(t, tm1.ID, *hostsResp.Hosts[0].TeamID)
	require.Equal(t, tm1.ID, *hostsResp.Hosts[1].TeamID)
	require.Equal(t, tm2.ID, *hostsResp.Hosts[2].TeamID)

	// assign host0 to team 2 with filter
	req = addHostsToTeamByFilterRequest{
		TeamID:  &tm2.ID,
		Filters: &map[string]any{"status": "online", "label_id": float64(labelID)},
	}
	s.DoJSON("POST", "/api/latest/fleet/hosts/transfer/filter", req, http.StatusOK, &addfResp)

	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hosts[0].ID), nil, http.StatusOK, &getResp)
	require.NotNil(t, getResp.Host.TeamID)
	require.Equal(t, tm2.ID, *getResp.Host.TeamID)

	// status filter request should not delete hosts
	dreq := deleteHostsRequest{
		Filters: &map[string]any{"status": "offline", "label_id": float64(labelID)},
	}
	s.DoJSON("POST", "/api/latest/fleet/hosts/transfer/filter", req, http.StatusOK, &dreq)
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &hostsResp)
	require.Len(t, hostsResp.Hosts, 3)

	// delete host 0 with filter
	dreq = deleteHostsRequest{
		Filters: &map[string]any{"status": "online", "label_id": float64(labelID)},
	}
	var delHostsResp deleteHostsResponse
	s.DoJSON("POST", "/api/latest/fleet/hosts/delete", dreq, http.StatusOK, &delHostsResp)
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hosts[0].ID), nil, http.StatusNotFound, &getResp)

	// delete non-existing host
	var delResp deleteHostResponse
	s.DoJSON("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", hosts[2].ID+1), nil, http.StatusNotFound, &delResp)

	// assign host 1 to no team
	s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{
		TeamID:  nil,
		HostIDs: []uint{hosts[1].ID},
	}, http.StatusOK, &addResp)
	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeTransferredHostsToTeam{}.ActivityName(),
		fmt.Sprintf(`{"fleet_id": null, "fleet_name": null, "host_ids": [%d], "host_display_names": [%q]}`,
			hosts[1].ID, hosts[1].DisplayName()),
		0,
	)

	// list the hosts
	var listResp listHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "per_page", "3")
	require.Len(t, listResp.Hosts, 2)
	ids := []uint{listResp.Hosts[0].ID, listResp.Hosts[1].ID}
	require.ElementsMatch(t, ids, []uint{hosts[1].ID, hosts[2].ID})
}

func (s *integrationTestSuite) TestHostsAddToTeamByFilterActivityNames() {
	t := s.T()
	ctx := t.Context()

	tmA, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "A"})
	require.NoError(t, err)
	tmB, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "B"})
	require.NoError(t, err)

	// alternate fleets so a user on both lists the hosts out of ID order
	hosts := s.createHosts(t, "debian", "debian", "debian", "debian")
	nameByID := make(map[uint]string, len(hosts))
	for i, h := range hosts {
		tm := tmA.ID
		if i%2 == 0 {
			tm = tmB.ID
		}
		require.NoError(t, s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm, []uint{h.ID})))
		nameByID[h.ID] = h.DisplayName()
	}

	password := test.GoodPassword
	admin := &fleet.User{
		Name:  "two fleets admin",
		Email: t.Name() + "_admin@example.com",
		Teams: []fleet.UserTeam{{Team: *tmA, Role: fleet.RoleAdmin}, {Team: *tmB, Role: fleet.RoleAdmin}},
	}
	require.NoError(t, admin.SetPassword(password, 10, 10))
	_, err = s.ds.NewUser(ctx, admin)
	require.NoError(t, err)
	s.setTokenForTest(t, admin.Email, password)

	var resp addHostsToTeamByFilterResponse
	s.DoJSON("POST", "/api/latest/fleet/hosts/transfer/filter", addHostsToTeamByFilterRequest{
		TeamID:  &tmA.ID,
		Filters: &map[string]any{"query": t.Name() + "foo.local"},
	}, http.StatusOK, &resp)

	s.token = s.getTestAdminToken()
	var listActivities listActivitiesResponse
	s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &listActivities,
		"order_key", "id", "order_direction", "desc", "per_page", "1")
	require.Len(t, listActivities.Activities, 1)
	require.Equal(t, fleet.ActivityTypeTransferredHostsToTeam{}.ActivityName(), listActivities.Activities[0].Type)
	var details fleet.ActivityTypeTransferredHostsToTeam
	require.NoError(t, json.Unmarshal(*listActivities.Activities[0].Details, &details))

	require.Len(t, details.HostIDs, len(hosts))
	require.Len(t, details.HostDisplayNames, len(hosts))
	for i, id := range details.HostIDs {
		require.Equal(t, nameByID[id], details.HostDisplayNames[i], "host %d listed with the wrong name", id)
	}
}

func (s *integrationTestSuite) TestGetHostByIDOrIdentifier() {
	t := s.T()
	ctx := t.Context()

	newHost := func(name string, mutate func(*fleet.Host)) *fleet.Host {
		host := &fleet.Host{
			Hostname:       "any-identifier-hostname-" + name,
			OsqueryHostID:  new("any-identifier-osquery-" + name),
			NodeKey:        new("any-identifier-nodekey-" + name),
			UUID:           "any-identifier-uuid-" + name,
			Platform:       "darwin",
			HardwareSerial: "any-identifier-serial-" + name,
		}
		if mutate != nil {
			mutate(host)
		}
		created, err := s.ds.NewHost(ctx, host)
		require.NoError(t, err)
		return created
	}
	target := newHost("target", nil)
	// Another host whose serial is the target's ID: the ID has to win.
	newHost("numeric-serial", func(h *fleet.Host) { h.HardwareSerial = fmt.Sprint(target.ID) })
	// A blank or zero width identifier must not match this host's empty serial.
	newHost("empty-serial", func(h *fleet.Host) { h.HardwareSerial = "" })
	// A numeric hostname that no host ID uses resolves as a hostname.
	const unusedHostID = "4294967295"
	numericHostname := newHost("numeric-hostname", func(h *fleet.Host) { h.Hostname = unusedHostID })
	// A serial with leading zeros resolves as a serial when the number is not a host ID.
	const leadingZerosSerial = "0004294967293"
	leadingZeros := newHost("leading-zeros", func(h *fleet.Host) { h.HardwareSerial = leadingZerosSerial })

	testCases := []struct {
		name       string
		identifier string
		wantHostID uint
	}{
		{name: "id beats a matching serial", identifier: fmt.Sprint(target.ID), wantHostID: target.ID},
		{name: "serial", identifier: target.HardwareSerial, wantHostID: target.ID},
		{name: "uuid", identifier: target.UUID, wantHostID: target.ID},
		{name: "hostname", identifier: target.Hostname, wantHostID: target.ID},
		{name: "numeric hostname that is not an id", identifier: unusedHostID, wantHostID: numericHostname.ID},
		{name: "id with leading zeros", identifier: fmt.Sprintf("000%d", target.ID), wantHostID: target.ID},
		{name: "serial with leading zeros that is not an id", identifier: leadingZerosSerial, wantHostID: leadingZeros.ID},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var resp getHostResponse
			s.DoJSON("GET", "/api/latest/fleet/hosts/"+tc.identifier, nil, http.StatusOK, &resp)
			require.Equal(t, tc.wantHostID, resp.Host.ID)
		})
	}

	t.Run("not found", func(t *testing.T) {
		s.Do("GET", "/api/latest/fleet/hosts/"+*target.OsqueryHostID, nil, http.StatusNotFound)
		s.Do("GET", "/api/latest/fleet/hosts/"+*target.NodeKey, nil, http.StatusNotFound)
		s.Do("GET", "/api/latest/fleet/hosts/no-such-host", nil, http.StatusNotFound)
		s.Do("GET", "/api/latest/fleet/hosts/4294967294", nil, http.StatusNotFound)
		s.Do("GET", "/api/latest/fleet/hosts/%20", nil, http.StatusNotFound)
		s.Do("GET", "/api/latest/fleet/hosts/%E2%80%8B", nil, http.StatusNotFound)
		s.Do("GET", "/api/latest/fleet/hosts/99999999999999999999", nil, http.StatusNotFound)
	})
}

func (s *integrationTestSuite) TestHostEndpointsAcceptIdentifiers() {
	t := s.T()
	ctx := t.Context()

	newHost := func(name string, mutate func(*fleet.Host)) *fleet.Host {
		host := &fleet.Host{
			Hostname:        "endpoint-identifier-hostname-" + name,
			OsqueryHostID:   new("endpoint-identifier-osquery-" + name),
			NodeKey:         new("endpoint-identifier-nodekey-" + name),
			UUID:            "endpoint-identifier-uuid-" + name,
			Platform:        "darwin",
			HardwareSerial:  "endpoint-identifier-serial-" + name,
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			// Offline, so a live report returns right away instead of waiting for the host.
			SeenTime: time.Now().Add(-time.Hour),
		}
		if mutate != nil {
			mutate(host)
		}
		created, err := s.ds.NewHost(ctx, host)
		require.NoError(t, err)
		return created
	}
	target := newHost("target", nil)

	admin := s.users[TestAdminUserEmail]
	report, err := s.ds.NewQuery(ctx, &fleet.Query{
		Name:     t.Name(),
		Query:    "SELECT 1",
		AuthorID: &admin.ID,
		Saved:    true,
		Logging:  fleet.LoggingSnapshot,
	})
	require.NoError(t, err)

	// Error responses carry a random uuid, so compare everything else.
	responseFor := func(t *testing.T, path string, wantStatus int) map[string]any {
		var body map[string]any
		s.DoJSON("GET", path, nil, wantStatus, &body)
		delete(body, "uuid")
		return body
	}

	endpoints := []struct {
		path string
		// wantStatus is not 200 for the endpoints that need something this host doesn't have (MDM, a premium license); they must still
		// resolve the host the same way.
		wantStatus int
		// unknownHostStatus overrides the 404 for an endpoint whose middleware answers before it looks up the host.
		unknownHostStatus int
	}{
		{path: "/api/latest/fleet/hosts/%s/health", wantStatus: http.StatusOK},
		{path: "/api/latest/fleet/hosts/%s/mdm", wantStatus: http.StatusOK},
		{path: "/api/latest/fleet/hosts/%s/macadmins", wantStatus: http.StatusOK},
		{path: "/api/latest/fleet/hosts/%s/software", wantStatus: http.StatusOK},
		{path: "/api/latest/fleet/hosts/%s/encryption_key", wantStatus: http.StatusBadRequest},
		{path: "/api/latest/fleet/hosts/%s/recovery_lock_password", wantStatus: http.StatusPaymentRequired},
		{path: "/api/latest/fleet/hosts/%s/certificates", wantStatus: http.StatusOK},
		{path: "/api/latest/fleet/hosts/%s/configuration_profiles", wantStatus: http.StatusBadRequest, unknownHostStatus: http.StatusBadRequest},
		{path: "/api/latest/fleet/hosts/%s/activities", wantStatus: http.StatusOK},
		{path: "/api/latest/fleet/hosts/%s/activities/upcoming", wantStatus: http.StatusOK},
		{path: "/api/latest/fleet/hosts/%s/managed_account_password", wantStatus: http.StatusPaymentRequired},
		{path: "/api/latest/fleet/hosts/%s/reports", wantStatus: http.StatusOK},
		{path: "/api/latest/fleet/hosts/%s/reports/" + fmt.Sprint(report.ID), wantStatus: http.StatusOK},
		{path: "/api/latest/fleet/hosts/%s/scripts", wantStatus: http.StatusOK},
		{path: "/api/latest/fleet/hosts/%s/ai_sessions", wantStatus: http.StatusPaymentRequired},
		{path: "/api/latest/fleet/hosts/%s/ai_sessions/1", wantStatus: http.StatusPaymentRequired},
		{path: "/api/latest/fleet/hosts/%s/ai_sessions/1/events", wantStatus: http.StatusPaymentRequired},
	}
	identifiers := map[string]string{"serial": target.HardwareSerial, "uuid": target.UUID, "hostname": target.Hostname}
	for _, endpoint := range endpoints {
		t.Run(endpoint.path, func(t *testing.T) {
			byID := responseFor(t, fmt.Sprintf(endpoint.path, fmt.Sprint(target.ID)), endpoint.wantStatus)
			for name, identifier := range identifiers {
				require.Equal(t, byID, responseFor(t, fmt.Sprintf(endpoint.path, identifier), endpoint.wantStatus), name)
			}
			unknownHostStatus := http.StatusNotFound
			if endpoint.unknownHostStatus != 0 {
				unknownHostStatus = endpoint.unknownHostStatus
			}
			s.Do("GET", fmt.Sprintf(endpoint.path, "no-such-host"), nil, unknownHostStatus)
		})
	}

	t.Run("live report", func(t *testing.T) {
		for _, identifier := range []string{fmt.Sprint(target.ID), target.HardwareSerial, target.UUID, target.Hostname} {
			var resp runLiveQueryOnHostResponse
			s.DoJSON("POST", "/api/latest/fleet/hosts/"+identifier+"/query", runLiveQueryOnHostRequest{Query: "SELECT 1"}, http.StatusOK, &resp)
			require.Equal(t, target.ID, resp.HostID, identifier)
			require.Equal(t, fleet.StatusOffline, resp.Status, identifier)
		}
		s.Do("POST", "/api/latest/fleet/hosts/no-such-host/query", runLiveQueryOnHostRequest{Query: "SELECT 1"}, http.StatusBadRequest)
	})

	t.Run("newest host wins on a shared serial", func(t *testing.T) {
		const sharedSerial = "endpoint-identifier-shared-serial"
		newHost("stale-duplicate", func(h *fleet.Host) { h.HardwareSerial = sharedSerial })
		newest := newHost("newest-duplicate", func(h *fleet.Host) { h.HardwareSerial = sharedSerial })

		var hostResp getHostResponse
		s.DoJSON("GET", "/api/latest/fleet/hosts/"+sharedSerial, nil, http.StatusOK, &hostResp)
		require.Equal(t, newest.ID, hostResp.Host.ID)
	})

	t.Run("device url only takes a host ID", func(t *testing.T) {
		s.Do("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", target.ID), nil, http.StatusOK)
		s.Do("GET", "/api/latest/fleet/hosts/"+target.HardwareSerial+"/device_url", nil, http.StatusNotFound)
	})
}

func (s *integrationTestSuite) TestHostDeviceMapping() {
	t := s.T()
	ctx := context.Background()

	orbitHost := createOrbitEnrolledHost(t, "windows", "device_mapping", s.ds)
	hosts := s.createHosts(t)

	// get host device mappings of invalid host
	var listResp listHostDeviceMappingResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", hosts[2].ID+1), nil, http.StatusNotFound, &listResp)

	// existing host but none yet
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", hosts[0].ID), nil, http.StatusOK, &listResp)
	require.Empty(t, listResp.DeviceMapping)
	var hostResp getHostResponse
	s.DoJSON("GET", "/api/v1/fleet/hosts/"+hosts[0].UUID, nil, http.StatusOK, &hostResp)
	assert.Empty(t, hostResp.Host.EndUsers)
	hostResp = getHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", hosts[0].ID), nil, http.StatusOK, &hostResp)
	assert.Empty(t, hostResp.Host.EndUsers)

	// create a custom mapping of a non-existing host
	var putResp putHostDeviceMappingResponse
	s.DoJSON("PUT", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", hosts[2].ID+1), nil, http.StatusNotFound, &putResp)

	// create some google mappings
	require.NoError(t, s.ds.ReplaceHostDeviceMapping(ctx, hosts[0].ID, []*fleet.HostDeviceMapping{
		{HostID: hosts[0].ID, Email: "a@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{HostID: hosts[0].ID, Email: "b@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
	}, fleet.DeviceMappingGoogleChromeProfiles))

	// create a custom mapping
	s.DoJSON("PUT", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", hosts[0].ID), putHostDeviceMappingRequest{Email: "c@b.c"}, http.StatusOK, &putResp)
	require.Equal(t, hosts[0].ID, putResp.HostID)
	require.ElementsMatch(t, putResp.DeviceMapping, []*fleet.HostDeviceMapping{
		{Email: "a@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "b@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "c@b.c", Source: fleet.DeviceMappingCustomReplacement},
	})

	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", hosts[0].ID), nil, http.StatusOK, &listResp)
	require.Equal(t, hosts[0].ID, listResp.HostID)
	require.ElementsMatch(t, listResp.DeviceMapping, []*fleet.HostDeviceMapping{
		{Email: "a@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "b@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "c@b.c", Source: fleet.DeviceMappingCustomReplacement},
	})
	// Check that mappings show up in host details
	hostResp = getHostResponse{}
	s.DoJSON("GET", "/api/v1/fleet/hosts/"+hosts[0].UUID, nil, http.StatusOK, &hostResp)
	checkEndUser := func() {
		require.Len(t, hostResp.Host.EndUsers, 1)
		endUser := hostResp.Host.EndUsers[0]
		assert.Empty(t, endUser.IdpUserName)
		assert.Nil(t, endUser.IdpInfoUpdatedAt)
		assert.Empty(t, endUser.IdpID)
		assert.Empty(t, endUser.IdpFullName)
		assert.Empty(t, endUser.IdpGroups)
		require.Len(t, endUser.OtherEmails, 3)
		othersByEmail := make(map[string]string, 3)
		for _, otherEmail := range endUser.OtherEmails {
			othersByEmail[otherEmail.Email] = otherEmail.Source
		}
		source, ok := othersByEmail["a@b.c"]
		require.True(t, ok)
		assert.Equal(t, fleet.DeviceMappingGoogleChromeProfiles, source)
		source, ok = othersByEmail["b@b.c"]
		require.True(t, ok)
		assert.Equal(t, fleet.DeviceMappingGoogleChromeProfiles, source)
		source, ok = othersByEmail["c@b.c"]
		require.True(t, ok)
		assert.Equal(t, fleet.DeviceMappingCustomReplacement, source)
	}
	checkEndUser()
	hostResp = getHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", hosts[0].ID), nil, http.StatusOK, &hostResp)
	checkEndUser()

	// other host still has none
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", hosts[1].ID), nil, http.StatusOK, &listResp)
	require.Empty(t, listResp.DeviceMapping)

	var listHosts listHostsResponse
	// list hosts response includes device mappings
	s.DoJSON("GET", "/api/latest/fleet/hosts?device_mapping=true", nil, http.StatusOK, &listHosts)
	require.Len(t, listHosts.Hosts, len(hosts)+1)
	hostsByID := make(map[uint]fleet.HostResponse)
	for _, h := range listHosts.Hosts {
		hostsByID[h.ID] = h
	}
	var dm []*fleet.HostDeviceMapping

	// device mapping for host 1
	host1 := hosts[0]
	require.NotNil(t, *hostsByID[host1.ID].DeviceMapping)

	err := json.Unmarshal(*hostsByID[host1.ID].DeviceMapping, &dm)
	require.NoError(t, err)
	require.ElementsMatch(t, dm, []*fleet.HostDeviceMapping{
		{Email: "a@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "b@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "c@b.c", Source: fleet.DeviceMappingCustomReplacement},
	})

	// no device mapping for other hosts
	assert.Nil(t, hostsByID[hosts[1].ID].DeviceMapping)
	assert.Nil(t, hostsByID[hosts[2].ID].DeviceMapping)
	assert.Nil(t, hostsByID[orbitHost.ID].DeviceMapping)

	// update custom email for hosts[0]
	s.DoJSON("PUT", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", hosts[0].ID), putHostDeviceMappingRequest{Email: "d@b.c"}, http.StatusOK, &putResp)
	require.Equal(t, hosts[0].ID, putResp.HostID)
	require.ElementsMatch(t, putResp.DeviceMapping, []*fleet.HostDeviceMapping{
		{Email: "a@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "b@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "d@b.c", Source: fleet.DeviceMappingCustomReplacement},
	})

	// create a custom_installer email for orbit host
	s.Do("PUT", "/api/fleet/orbit/device_mapping", fleet.OrbitPutDeviceMappingRequest{
		OrbitNodeKey: *orbitHost.OrbitNodeKey,
		Email:        "e@b.c",
	}, http.StatusOK)

	// search host by email address finds the corresponding host
	s.DoJSON("GET", "/api/latest/fleet/hosts?device_mapping=true", nil, http.StatusOK, &listHosts, "query", "a@b.c")
	require.Len(t, listHosts.Hosts, 1)
	require.Equal(t, host1.ID, listHosts.Hosts[0].ID)
	require.NotNil(t, listHosts.Hosts[0].DeviceMapping)

	err = json.Unmarshal(*listHosts.Hosts[0].DeviceMapping, &dm)
	require.NoError(t, err)
	require.ElementsMatch(t, putResp.DeviceMapping, []*fleet.HostDeviceMapping{
		{Email: "a@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "b@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "d@b.c", Source: fleet.DeviceMappingCustomReplacement},
	})

	// search host by the custom email address finds the corresponding host
	s.DoJSON("GET", "/api/latest/fleet/hosts?device_mapping=true", nil, http.StatusOK, &listHosts, "query", "d@b.c")
	require.Len(t, listHosts.Hosts, 1)
	require.Equal(t, hosts[0].ID, listHosts.Hosts[0].ID)

	s.DoJSON("GET", "/api/latest/fleet/hosts?device_mapping=true", nil, http.StatusOK, &listHosts, "query", "e@b.c")
	require.Len(t, listHosts.Hosts, 1)
	require.Equal(t, orbitHost.ID, listHosts.Hosts[0].ID)

	// override the custom email for the orbit host
	s.DoJSON("PUT", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", orbitHost.ID), putHostDeviceMappingRequest{Email: "f@b.c"}, http.StatusOK, &putResp)

	// update the custom_installer email for orbit host, will get ignored (because a custom_override exists)
	s.Do("PUT", "/api/fleet/orbit/device_mapping", fleet.OrbitPutDeviceMappingRequest{
		OrbitNodeKey: *orbitHost.OrbitNodeKey,
		Email:        "g@b.c",
	}, http.StatusOK)

	// searching by the old custom installer email doesn't work anymore
	s.DoJSON("GET", "/api/latest/fleet/hosts?device_mapping=true", nil, http.StatusOK, &listHosts, "query", "e@b.c")
	require.Empty(t, listHosts.Hosts)

	// searching by the new custom email address finds it
	s.DoJSON("GET", "/api/latest/fleet/hosts?device_mapping=true", nil, http.StatusOK, &listHosts, "query", "f@b.c")
	require.Len(t, listHosts.Hosts, 1)
	require.Equal(t, orbitHost.ID, listHosts.Hosts[0].ID)

	// searching by a never-used email returns nothing
	s.DoJSON("GET", "/api/latest/fleet/hosts?device_mapping=true", nil, http.StatusOK, &listHosts, "query", "Z@b.c")
	require.Empty(t, listHosts.Hosts)
}

func (s *integrationTestSuite) TestHostDeviceMappingIDP() {
	t := s.T()
	hosts := s.createHosts(t)
	host := hosts[0]

	// Test 1: Test invalid source parameter validation
	var putResp putHostDeviceMappingResponse
	s.DoJSON("PUT", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", host.ID),
		putHostDeviceMappingRequest{Email: "test@example.com", Source: "invalid"},
		http.StatusUnprocessableEntity, &putResp)

	// Test 2: Test endpoint routing - empty source defaults to custom (should work without premium)
	s.DoJSON("PUT", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", host.ID),
		putHostDeviceMappingRequest{Email: "default@example.com"},
		http.StatusOK, &putResp)

	// Find the new mapping in the response
	var foundCustom bool
	for _, mapping := range putResp.DeviceMapping {
		if mapping.Email == "default@example.com" {
			assert.Equal(t, fleet.DeviceMappingCustomReplacement, mapping.Source)
			foundCustom = true
			break
		}
	}
	assert.True(t, foundCustom, "Should find the default custom mapping")

	// Test 3: Explicit custom source should work without premium
	s.DoJSON("PUT", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", host.ID),
		putHostDeviceMappingRequest{Email: "custom@example.com", Source: "custom"},
		http.StatusOK, &putResp)

	// Find the custom mapping in the response
	var foundExplicitCustom bool
	for _, mapping := range putResp.DeviceMapping {
		if mapping.Email == "custom@example.com" {
			assert.Equal(t, fleet.DeviceMappingCustomReplacement, mapping.Source)
			foundExplicitCustom = true
			break
		}
	}
	assert.True(t, foundExplicitCustom, "Should find the explicit custom mapping")

	// Test 4: Verify custom mappings appear in host details via getHostEndpoint
	var hostResp getHostResponse
	s.DoJSON("GET", "/api/v1/fleet/hosts/"+host.UUID, nil, http.StatusOK, &hostResp)

	// Should have at least 1 end user with device mappings
	require.GreaterOrEqual(t, len(hostResp.Host.EndUsers), 1)

	// Find mappings by checking OtherEmails in EndUsers
	foundMappings := make(map[string]string) // email -> source
	for _, endUser := range hostResp.Host.EndUsers {
		for _, otherEmail := range endUser.OtherEmails {
			foundMappings[otherEmail.Email] = otherEmail.Source
		}
	}

	// Verify that we have at least one custom mapping
	// (the exact emails present may vary based on how the system consolidates mappings)
	hasCustomMapping := false
	for email, source := range foundMappings {
		if source == fleet.DeviceMappingCustomReplacement {
			hasCustomMapping = true
			t.Logf("Found custom mapping: %s -> %s", email, source)
		}
	}
	assert.True(t, hasCustomMapping, "Should find at least one custom mapping in host details")

	// Verify that if we find specific mappings, they have the correct source
	if source, found := foundMappings["default@example.com"]; found {
		assert.Equal(t, fleet.DeviceMappingCustomReplacement, source)
	}
	if source, found := foundMappings["custom@example.com"]; found {
		assert.Equal(t, fleet.DeviceMappingCustomReplacement, source)
	}

	// Also test the ID-based endpoint
	hostResp = getHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", host.ID), nil, http.StatusOK, &hostResp)

	// Verify mappings are consistent between identifier and ID endpoints
	foundMappingsById := make(map[string]string) // email -> source
	for _, endUser := range hostResp.Host.EndUsers {
		for _, otherEmail := range endUser.OtherEmails {
			foundMappingsById[otherEmail.Email] = otherEmail.Source
		}
	}
	assert.Equal(t, foundMappings, foundMappingsById, "Host details should be consistent between identifier and ID endpoints")

	// Test 5: IDP source validation (requires Fleet Premium)
	// This test verifies that the endpoint rejects IDP requests appropriately on free tier
	s.DoJSON("PUT", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", host.ID),
		putHostDeviceMappingRequest{Email: "idp.user1@example.com", Source: "idp"},
		http.StatusPaymentRequired, &putResp)

	// Test 6: Delete IDP endpoint rejects request on Fleet Free
	var delResp deleteHostIDPResponse
	s.DoJSON("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping/idp", host.ID),
		deleteHostIDPRequest{},
		http.StatusPaymentRequired, &delResp)
}

func (s *integrationTestSuite) TestListHostsDeviceMappingSize() {
	t := s.T()
	ctx := context.Background()
	hosts := s.createHosts(t)

	testSize := 50
	var mappings []*fleet.HostDeviceMapping
	for range testSize {
		testEmail, _ := server.GenerateRandomText(14)
		mappings = append(mappings, &fleet.HostDeviceMapping{HostID: hosts[0].ID, Email: testEmail, Source: "google_chrome_profiles"})
	}

	require.NoError(t, s.ds.ReplaceHostDeviceMapping(ctx, hosts[0].ID, mappings, "google_chrome_profiles"))

	var listHosts listHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts?device_mapping=true", nil, http.StatusOK, &listHosts)

	hostsByID := make(map[uint]fleet.HostResponse)
	for _, h := range listHosts.Hosts {
		hostsByID[h.ID] = h
	}
	require.NotNil(t, *hostsByID[hosts[0].ID].DeviceMapping)

	var dm []*fleet.HostDeviceMapping
	err := json.Unmarshal(*hostsByID[hosts[0].ID].DeviceMapping, &dm)
	require.NoError(t, err)
	require.Len(t, dm, testSize)
}

func (s *integrationTestSuite) TestListHostsDeviceMappingManyChromeProfiles() {
	t := s.T()
	ctx := t.Context()

	// The noisy host is created first so the other hosts sort after it.
	noisyHost := createOrbitEnrolledHost(t, "darwin", "noisy", s.ds)
	otherHosts := []*fleet.Host{
		createOrbitEnrolledHost(t, "linux", "other1", s.ds),
		createOrbitEnrolledHost(t, "windows", "other2", s.ds),
	}

	label, err := s.ds.NewLabel(ctx, &fleet.Label{Name: t.Name(), Query: "select 1"})
	require.NoError(t, err)
	for _, h := range append([]*fleet.Host{noisyHost}, otherHosts...) {
		require.NoError(t, s.ds.AddLabelsToHost(ctx, h.ID, []uint{label.ID}))
	}

	// Enough long emails that a GROUP_CONCAT of all of them exceeds group_concat_max_len (4 MiB),
	// led by one email longer than the column that MySQL would reject.
	rows := []map[string]string{{"email": strings.Repeat("a", 256-len("@example.com")) + "@example.com"}}
	for i := range 14500 {
		rows = append(rows, map[string]string{"email": fmt.Sprintf("%05d%s@example.com", i, strings.Repeat("a", 230))})
	}
	rowsJSON, err := json.Marshal(rows)
	require.NoError(t, err)
	distributedResp := submitDistributedQueryResultsResponse{}
	s.DoJSON("POST", "/api/osquery/distributed/write", submitDistributedQueryResultsRequestShim{
		NodeKey:  *noisyHost.NodeKey,
		Results:  map[string]json.RawMessage{hostDetailQueryPrefix + "google_chrome_profiles": rowsJSON},
		Statuses: map[string]any{hostDistributedQueryPrefix + "google_chrome_profiles": 0},
		Messages: map[string]string{},
		Stats:    map[string]*fleet.Stats{},
	}, http.StatusOK, &distributedResp)

	stored, err := s.ds.ListHostDeviceMapping(ctx, noisyHost.ID)
	require.NoError(t, err)
	require.Len(t, stored, 100)
	assert.Equal(t, rows[1]["email"], stored[0].Email)
	assert.Equal(t, rows[100]["email"], stored[99].Email)

	for _, path := range []string{
		"/api/latest/fleet/hosts",
		fmt.Sprintf("/api/latest/fleet/labels/%d/hosts", label.ID),
	} {
		t.Run(path, func(t *testing.T) {
			res := s.Do("GET", path, nil, http.StatusOK, "device_mapping", "true", "order_key", "id")
			var listResp struct {
				Hosts []fleet.HostResponse `json:"hosts"`
				Error string               `json:"error"`
			}
			require.NoError(t, json.NewDecoder(res.Body).Decode(&listResp))
			require.NoError(t, res.Body.Close())

			require.Empty(t, listResp.Error)
			require.Len(t, listResp.Hosts, 3)
			assert.Equal(t, noisyHost.ID, listResp.Hosts[0].ID)
			assert.Equal(t, otherHosts[0].ID, listResp.Hosts[1].ID)
			assert.Equal(t, otherHosts[1].ID, listResp.Hosts[2].ID)

			var dm []*fleet.HostDeviceMapping
			require.NoError(t, json.Unmarshal(*listResp.Hosts[0].DeviceMapping, &dm))
			assert.Len(t, dm, 100)
		})
	}
}

func (s *integrationTestSuite) TestSearchHosts() {
	t := s.T()
	ctx := context.Background()

	hosts := s.createHosts(t)

	// set disk space information for hosts [0] and [1]
	require.NoError(t, s.ds.SetOrUpdateHostDisksSpace(ctx, hosts[0].ID, 1.0, 2.0, 500.0, new(600.0)))
	require.NoError(t, s.ds.SetOrUpdateHostDisksSpace(ctx, hosts[1].ID, 3.0, 4.0, 1000.0, new(1200.0)))

	// no search criteria
	var searchResp searchHostsResponse
	s.DoJSON("POST", "/api/latest/fleet/hosts/search", searchHostsRequest{}, http.StatusOK, &searchResp)
	require.Len(t, searchResp.Hosts, len(hosts)) // no request params
	require.Equal(t, len(hosts), searchResp.TotalHosts)
	for _, h := range searchResp.Hosts {
		switch h.ID {
		case hosts[0].ID:
			assert.InDelta(t, 1.0, h.GigsDiskSpaceAvailable, 0.001)
			assert.InDelta(t, 2.0, h.PercentDiskSpaceAvailable, 0.001)
			assert.InDelta(t, 500.0, h.GigsTotalDiskSpace, 0.001)
			assert.Equal(t, new(600.0), h.GigsAllDiskSpace)
		case hosts[1].ID:
			assert.InDelta(t, 3.0, h.GigsDiskSpaceAvailable, 0.001)
			assert.InDelta(t, 4.0, h.PercentDiskSpaceAvailable, 0.001)
			assert.InDelta(t, 1000.0, h.GigsTotalDiskSpace, 0.001)
			assert.Equal(t, new(1200.0), h.GigsAllDiskSpace)
		}
		assert.Equal(t, h.SoftwareUpdatedAt, h.CreatedAt)
	}

	searchResp = searchHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/search", searchHostsRequest{ExcludedHostIDs: []uint{}}, http.StatusOK, &searchResp)
	require.Len(t, searchResp.Hosts, len(hosts)) // no omitted host id

	searchResp = searchHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/search", searchHostsRequest{ExcludedHostIDs: []uint{hosts[1].ID}}, http.StatusOK, &searchResp)
	require.Len(t, searchResp.Hosts, len(hosts)-1) // one omitted host id
	require.Equal(t, len(hosts)-1, searchResp.TotalHosts)

	searchResp = searchHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/search", searchHostsRequest{MatchQuery: "foo.local1"}, http.StatusOK, &searchResp)
	require.Len(t, searchResp.Hosts, 1)
	require.Equal(t, 1, searchResp.TotalHosts)
	require.Contains(t, searchResp.Hosts[0].Hostname, "foo.local1")

	// Update software and check that the software_updated_at is updated for the host returned by the search.
	time.Sleep(1 * time.Second)
	software := []fleet.Software{
		{Name: "foo", Version: "0.0.1", Source: "chrome_extensions"},
	}
	_, err := s.ds.UpdateHostSoftware(context.Background(), hosts[0].ID, software)
	require.NoError(t, err)
	searchResp = searchHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/search", searchHostsRequest{MatchQuery: "foo.local0"}, http.StatusOK, &searchResp)
	require.Len(t, searchResp.Hosts, 1)
	require.Greater(t, searchResp.Hosts[0].SoftwareUpdatedAt, searchResp.Hosts[0].CreatedAt)

	mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
		_, err := db.ExecContext(
			context.Background(),
			`INSERT INTO host_emails (host_id, email, source) VALUES (?, ?, ?)`,
			hosts[0].ID, "a@b.c", "src1",
		)

		return err
	})

	s.DoJSON("POST", "/api/latest/fleet/hosts/search", searchHostsRequest{MatchQuery: "a@b.c"}, http.StatusOK, &searchResp)
	require.Len(t, searchResp.Hosts, 1)

	// search for non-existent email, shouldn't get anything back
	s.DoJSON("POST", "/api/latest/fleet/hosts/search", searchHostsRequest{MatchQuery: "not@found.com"}, http.StatusOK, &searchResp)
	require.Empty(t, searchResp.Hosts)

	iosHost, err := s.ds.NewHost(ctx, &fleet.Host{
		Hostname:        "search-ios-host",
		Platform:        "ios",
		OsqueryHostID:   new(t.Name() + "-ios"),
		NodeKey:         new(t.Name() + "-ios"),
		UUID:            t.Name() + "-ios",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	searchResp = searchHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/search", searchHostsRequest{MatchQuery: "search-ios-host"}, http.StatusOK, &searchResp)
	require.Len(t, searchResp.Hosts, 1)
	require.Equal(t, iosHost.ID, searchResp.Hosts[0].ID)

	searchResp = searchHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/search", searchHostsRequest{MatchQuery: "search-ios-host", ExcludeMobileHosts: true}, http.StatusOK, &searchResp)
	require.Empty(t, searchResp.Hosts)
}

func (s *integrationTestSuite) TestSearchHostsLimit() {
	t := s.T()

	platforms := make([]string, 15)
	for i := range platforms {
		platforms[i] = "linux"
	}
	hosts := s.createHosts(t, platforms...)

	var searchResp searchHostsResponse
	s.DoJSON("POST", "/api/latest/fleet/hosts/search", searchHostsRequest{MatchQuery: "foo.local"}, http.StatusOK, &searchResp)
	require.Len(t, searchResp.Hosts, 10)
	require.Equal(t, 15, searchResp.TotalHosts)

	searchResp = searchHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/search", searchHostsRequest{
		MatchQuery:      "foo.local",
		ExcludedHostIDs: []uint{hosts[0].ID},
	}, http.StatusOK, &searchResp)
	require.Len(t, searchResp.Hosts, 10)
	require.Equal(t, 14, searchResp.TotalHosts)
}

func (s *integrationTestSuite) TestHostDeviceToken() {
	t := s.T()
	type response struct {
		Err string `json:"error"`
	}

	orbitHost := createOrbitEnrolledHost(t, "windows", "device_token", s.ds)

	// Write empty token
	body := fleet.SetOrUpdateDeviceTokenRequest{
		OrbitNodeKey:    *orbitHost.OrbitNodeKey,
		DeviceAuthToken: "",
	}
	s.DoJSON("POST", "/api/fleet/orbit/device_token", body, http.StatusBadRequest, &response{})

	// Use illegal characters
	body = fleet.SetOrUpdateDeviceTokenRequest{
		OrbitNodeKey:    *orbitHost.OrbitNodeKey,
		DeviceAuthToken: "../.",
	}
	s.DoJSON("POST", "/api/fleet/orbit/device_token", body, http.StatusBadRequest, &response{})

	// Write bad node key
	body = fleet.SetOrUpdateDeviceTokenRequest{
		OrbitNodeKey:    "",
		DeviceAuthToken: "token",
	}
	s.DoJSON("POST", "/api/fleet/orbit/device_token", body, http.StatusUnauthorized, &response{})

	// Write a good token.
	body = fleet.SetOrUpdateDeviceTokenRequest{
		OrbitNodeKey:    *orbitHost.OrbitNodeKey,
		DeviceAuthToken: "token",
	}
	s.DoJSON("POST", "/api/fleet/orbit/device_token", body, http.StatusOK, &response{})

	// Try to write the token again for a different host.
	// First write a valid token.
	orbitHost2 := createOrbitEnrolledHost(t, "darwin", "device_token2", s.ds)
	body = fleet.SetOrUpdateDeviceTokenRequest{
		OrbitNodeKey:    *orbitHost2.OrbitNodeKey,
		DeviceAuthToken: "token2",
	}
	s.DoJSON("POST", "/api/fleet/orbit/device_token", body, http.StatusOK, &response{})

	// Now write a duplicate token, which will result in a conflict with the first host.
	body = fleet.SetOrUpdateDeviceTokenRequest{
		OrbitNodeKey:    *orbitHost2.OrbitNodeKey,
		DeviceAuthToken: "token",
	}
	s.DoJSON("POST", "/api/fleet/orbit/device_token", body, http.StatusConflict, &response{})
}

func (s *integrationTestSuite) TestHostSoftwareWithTeamIdentifier() {
	t := s.T()
	ctx := context.Background()

	host, err := s.ds.NewHost(ctx, &fleet.Host{
		NodeKey:       new(t.Name()),
		OsqueryHostID: new(t.Name()),
		UUID:          t.Name(),
		Hostname:      t.Name() + "foo.local",
		Platform:      "darwin",
	})
	require.NoError(t, err)

	safariApp := fleet.Software{
		Name:             "Safari.app",
		BundleIdentifier: "com.apple.safari",
		Version:          "18.1",
		Source:           "apps",
	}
	googleChromeApp := fleet.Software{
		Name:             "Google Chrome.app",
		BundleIdentifier: "com.google.Chrome",
		Version:          "130.0.6723.117",
		Source:           "apps",
	}
	ghCli := fleet.Software{
		Name:    "gh",
		Version: "2.55.0",
		Source:  "homebrew_packages",
	}
	axiosPackage := fleet.Software{
		Name:    "axios",
		Version: "1.7.7",
		Source:  "npm_packages",
	}

	// Update the host's software.
	software := []fleet.Software{
		safariApp, googleChromeApp, ghCli, axiosPackage,
	}
	hostSoftware, err := s.ds.UpdateHostSoftware(context.Background(), host.ID, software)
	require.NoError(t, err)
	require.Len(t, hostSoftware.CurrInstalled(), 4)

	// Update the host's software installed paths for the software above.
	// Google Chrome.app will have two installed paths one with team identifier set
	// the other one set to empty.
	swPaths := map[string]fleet.ExecutableHashes{}
	testCdHash := "e5b4ca9dd782162e526b95b2a37b25a55ddc8fdb"
	testExecHash := "f5b4ca9dd782162e526b95b2a37b25a55ddc8fdb"
	testExecPath := "/some/path/Google Chrome.app/Contents/MacOS/Google Chrome"
	ghKegPath := "/opt/homebrew/Cellar/gh"
	for _, s := range software {
		pathItems := [][5]string{{fmt.Sprintf("/some/path/%s", s.Name), "", "", "", ""}}
		if s.Name == "Safari.app" {
			pathItems = [][5]string{
				{fmt.Sprintf("/some/path/%s", s.Name), "", testCdHash, testExecHash, testExecPath},
			}
		}
		if s.Name == "Google Chrome.app" {
			pathItems = [][5]string{
				{fmt.Sprintf("/some/path/%s", s.Name), "EQHXZ8M8AV", "", "", ""},
				{fmt.Sprintf("/some/other/path/%s", s.Name), "", "", "", ""},
			}
		}
		if s.Name == "gh" {
			// A Homebrew keg is one row carrying the executables it installs.
			pathItems = [][5]string{{ghKegPath, "", "", "", ""}}
		}
		for _, pathItem := range pathItems {
			path := pathItem[0]
			teamIdentifier := pathItem[1]
			cdHash := pathItem[2]
			execHash := pathItem[3]
			execPath := pathItem[4]
			key := fmt.Sprintf(
				"%s%s%s%s%s%s%s%s%s%s%s",
				path, fleet.SoftwareFieldSeparator, teamIdentifier, fleet.SoftwareFieldSeparator, cdHash, fleet.SoftwareFieldSeparator, execHash, fleet.SoftwareFieldSeparator, execPath, fleet.SoftwareFieldSeparator, s.ToUniqueStr(),
			)
			swPaths[key] = nil
			if path == ghKegPath {
				// gh-deferred is a file fleetd found but has not hashed yet.
				swPaths[key] = fleet.ExecutableHashes{
					"2.55.0/bin/gh":          "1111",
					"2.55.0/bin/gh-helper":   "2222",
					"2.55.0/bin/gh-deferred": "",
				}
			}
		}
	}
	err = s.ds.UpdateHostSoftwareInstalledPaths(ctx, host.ID, swPaths, hostSoftware)
	require.NoError(t, err)

	hostsCountTs := time.Now().UTC()
	err = s.ds.SyncHostsSoftware(context.Background(), hostsCountTs)
	require.NoError(t, err)

	getHostSoftwareResp := getHostSoftwareResponse{}
	s.DoJSON(
		"GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", host.ID),
		nil, http.StatusOK, &getHostSoftwareResp,
		"per_page", "5", "page", "0", "order_key", "name", "order_direction", "desc",
	)
	require.Len(t, getHostSoftwareResp.Software, 4)
	require.Equal(t, "Safari.app", getHostSoftwareResp.Software[0].Name)
	require.Len(t, getHostSoftwareResp.Software[0].InstalledVersions, 1)
	require.Len(t, getHostSoftwareResp.Software[0].InstalledVersions[0].InstalledPaths, 1)
	require.Equal(t, "/some/path/Safari.app", getHostSoftwareResp.Software[0].InstalledVersions[0].InstalledPaths[0])
	require.Len(t, getHostSoftwareResp.Software[0].InstalledVersions[0].SignatureInformation, 1)
	require.Equal(t, "/some/path/Safari.app", getHostSoftwareResp.Software[0].InstalledVersions[0].SignatureInformation[0].InstalledPath)
	require.Empty(t, getHostSoftwareResp.Software[0].InstalledVersions[0].SignatureInformation[0].TeamIdentifier)
	require.Equal(t, testCdHash, *getHostSoftwareResp.Software[0].InstalledVersions[0].SignatureInformation[0].CDHashSHA256)
	require.Equal(t, testExecHash, *getHostSoftwareResp.Software[0].InstalledVersions[0].SignatureInformation[0].ExecutableSHA256)
	require.Equal(t, testExecPath, *getHostSoftwareResp.Software[0].InstalledVersions[0].SignatureInformation[0].ExecutablePath)

	require.Equal(t, "Google Chrome.app", getHostSoftwareResp.Software[1].Name)
	require.Len(t, getHostSoftwareResp.Software[1].InstalledVersions, 1)
	require.Len(t, getHostSoftwareResp.Software[1].InstalledVersions[0].InstalledPaths, 2)
	slices.Sort(getHostSoftwareResp.Software[1].InstalledVersions[0].InstalledPaths)
	require.Equal(t, "/some/other/path/Google Chrome.app", getHostSoftwareResp.Software[1].InstalledVersions[0].InstalledPaths[0])
	require.Equal(t, "/some/path/Google Chrome.app", getHostSoftwareResp.Software[1].InstalledVersions[0].InstalledPaths[1])
	require.Len(t, getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation, 2)
	sort.Slice(getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation, func(i, j int) bool {
		return getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation[i].InstalledPath < getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation[j].InstalledPath
	})
	require.Equal(t, "/some/other/path/Google Chrome.app", getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation[0].InstalledPath)
	require.Empty(t, getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation[0].TeamIdentifier)
	require.Nil(t, getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation[0].CDHashSHA256)
	require.Nil(t, getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation[0].ExecutableSHA256)
	require.Nil(t, getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation[0].ExecutablePath)
	require.Nil(t, getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation[1].CDHashSHA256)
	require.Nil(t, getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation[1].ExecutableSHA256)
	require.Nil(t, getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation[1].ExecutablePath)
	require.Equal(t, "/some/path/Google Chrome.app", getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation[1].InstalledPath)
	require.Equal(t, "EQHXZ8M8AV", getHostSoftwareResp.Software[1].InstalledVersions[0].SignatureInformation[1].TeamIdentifier)

	// The Homebrew keg lists its path once, and expands its executables into one signature
	// information entry each. The one fleetd has not hashed yet is left out.
	require.Equal(t, "gh", getHostSoftwareResp.Software[2].Name)
	require.Len(t, getHostSoftwareResp.Software[2].InstalledVersions, 1)
	ghVersion := getHostSoftwareResp.Software[2].InstalledVersions[0]
	require.Equal(t, []string{ghKegPath}, ghVersion.InstalledPaths)
	require.Len(t, ghVersion.SignatureInformation, 2)
	sort.Slice(ghVersion.SignatureInformation, func(i, j int) bool {
		return *ghVersion.SignatureInformation[i].ExecutablePath < *ghVersion.SignatureInformation[j].ExecutablePath
	})
	for i, binary := range []string{"gh", "gh-helper"} {
		sigInfo := ghVersion.SignatureInformation[i]
		require.Equal(t, ghKegPath, sigInfo.InstalledPath)
		require.Empty(t, sigInfo.TeamIdentifier)
		require.Nil(t, sigInfo.CDHashSHA256)
		require.Equal(t, ghKegPath+"/2.55.0/bin/"+binary, *sigInfo.ExecutablePath)
	}
	require.Equal(t, "1111", *ghVersion.SignatureInformation[0].ExecutableSHA256)
	require.Equal(t, "2222", *ghVersion.SignatureInformation[1].ExecutableSHA256)

	// Sources that report no hashes keep an empty signature information list.
	require.Equal(t, "axios", getHostSoftwareResp.Software[3].Name)
	require.Len(t, getHostSoftwareResp.Software[3].InstalledVersions, 1)
	require.Equal(t, []string{"/some/path/axios"}, getHostSoftwareResp.Software[3].InstalledVersions[0].InstalledPaths)
	require.Nil(t, getHostSoftwareResp.Software[3].InstalledVersions[0].SignatureInformation)

	// filter by source
	for _, c := range softwareTypeFilterErrorCases {
		res := s.Do("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", host.ID), nil, http.StatusUnprocessableEntity, c.params...)
		require.Contains(t, extractServerErrorText(res.Body), c.reason)
	}
	res := s.Do("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", host.ID), nil, http.StatusPaymentRequired, "ai_tool", "true")
	require.NoError(t, res.Body.Close())
	res = s.Do("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", host.ID), nil, http.StatusOK, "source", "mcp_servers")
	require.NoError(t, res.Body.Close())
	getHostSoftwareResp = getHostSoftwareResponse{}
	s.DoJSON(
		"GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", host.ID),
		nil, http.StatusOK, &getHostSoftwareResp,
		"source", "homebrew_packages,npm_packages", "order_key", "name", "order_direction", "desc",
	)
	require.Equal(t, 2, getHostSoftwareResp.Count)
	require.Len(t, getHostSoftwareResp.Software, 2)
	require.Equal(t, "gh", getHostSoftwareResp.Software[0].Name)
	require.Equal(t, "axios", getHostSoftwareResp.Software[1].Name)
}

func (s *integrationTestSuite) TestHostReenrollWithSameHostRowRefetchOsquery() {
	t := s.T()

	// create a mac, linux and windows host
	host1 := createOrbitEnrolledHost(t, "darwin", "host1", s.ds)
	host2 := createOrbitEnrolledHost(t, "linux", "host2", s.ds)
	host3 := createOrbitEnrolledHost(t, "windows", "host3", s.ds)

	// set a chrome profile for each host
	for i, h := range []*fleet.Host{host1, host2, host3} {
		distributedReq := submitDistributedQueryResultsRequestShim{
			NodeKey: *h.NodeKey,
			Results: map[string]json.RawMessage{
				hostDetailQueryPrefix + "google_chrome_profiles": json.RawMessage(fmt.Sprintf(
					`[{"email": "%s"}]`, fmt.Sprintf("user%d@example.com", i),
				)),
			},
			Statuses: map[string]any{
				hostDistributedQueryPrefix + "google_chrome_profiles": 0,
			},
			Messages: map[string]string{},
			Stats:    map[string]*fleet.Stats{},
		}
		distributedResp := submitDistributedQueryResultsResponse{}
		s.DoJSON("POST", "/api/osquery/distributed/write", distributedReq, http.StatusOK, &distributedResp)
	}

	oldHosts := make([]fleet.Host, 3)
	for i, h := range []*fleet.Host{host1, host2, host3} {
		var hostResponse getHostResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", h.ID), nil, http.StatusOK, &hostResponse)
		require.False(t, hostResponse.Host.RefetchRequested)
		require.Len(t, hostResponse.Host.EndUsers, 1)
		require.Len(t, hostResponse.Host.EndUsers[0].OtherEmails, 1)
		require.Equal(t, "google_chrome_profiles", hostResponse.Host.EndUsers[0].OtherEmails[0].Source)
		oldHosts[i] = hostResponse.Host.Host
	}

	// do an orbit re-enrollment of the hosts, should set refetch requested
	orbitKey := setOrbitEnrollment(t, host1, s.ds)
	host1.OrbitNodeKey = &orbitKey
	orbitKey = setOrbitEnrollment(t, host2, s.ds)
	host2.OrbitNodeKey = &orbitKey
	orbitKey = setOrbitEnrollment(t, host3, s.ds)
	host3.OrbitNodeKey = &orbitKey

	for i, h := range []*fleet.Host{host1, host2, host3} {
		var hostResponse getHostResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", h.ID), nil, http.StatusOK, &hostResponse)
		require.True(t, hostResponse.Host.RefetchRequested)
		require.Len(t, hostResponse.Host.EndUsers, 1)
		require.Len(t, hostResponse.Host.EndUsers[0].OtherEmails, 1)
		require.Equal(t, "google_chrome_profiles", hostResponse.Host.EndUsers[0].OtherEmails[0].Source)
		require.Equal(t, oldHosts[i].ID, h.ID)
	}

	// send a response for the refetch request
	for _, h := range []*fleet.Host{host1, host2, host3} {
		distributedReq := submitDistributedQueryResultsRequestShim{
			NodeKey: *h.NodeKey,
			Results: map[string]json.RawMessage{
				hostDetailQueryPrefix + "google_chrome_profiles": json.RawMessage(`[]`),
			},
			Statuses: map[string]any{
				hostDistributedQueryPrefix + "google_chrome_profiles": 0,
			},
			Messages: map[string]string{},
			Stats:    map[string]*fleet.Stats{},
		}
		distributedResp := submitDistributedQueryResultsResponse{}
		s.DoJSON("POST", "/api/osquery/distributed/write", distributedReq, http.StatusOK, &distributedResp)
	}

	for i, h := range []*fleet.Host{host1, host2, host3} {
		var hostResponse getHostResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", h.ID), nil, http.StatusOK, &hostResponse)
		require.False(t, hostResponse.Host.RefetchRequested)
		require.Empty(t, hostResponse.Host.EndUsers)
		require.Equal(t, oldHosts[i].ID, h.ID)
	}
}

func (s *integrationTestSuite) TestHostDeviceURL() {
	t := s.T()
	ctx := context.Background()

	// Pin the server URL so the assertion below is stable. Restore the original
	// on cleanup so other tests aren't affected.
	origAC, err := s.ds.AppConfig(ctx)
	require.NoError(t, err)
	origServerURL := origAC.ServerSettings.ServerURL
	// Trailing slash exercises the TrimRight in HostDeviceURL.
	origAC.ServerSettings.ServerURL = "https://fleet.example.com/"
	require.NoError(t, s.ds.SaveAppConfig(ctx, origAC))
	t.Cleanup(func() {
		ac, err := s.ds.AppConfig(ctx)
		require.NoError(t, err)
		ac.ServerSettings.ServerURL = origServerURL
		require.NoError(t, s.ds.SaveAppConfig(ctx, ac))
	})

	const freshToken = "my-device-link-fresh-token" //nolint:gosec // G101 false positive, test fixture value
	host := createOrbitEnrolledHost(t, "linux", "device-url-host", s.ds)
	createDeviceTokenForHost(t, s.ds, host.ID, freshToken)

	retrievedActivity := fleet.ActivityTypeRetrievedHostMyDeviceURL{}.ActivityName()
	expectedActivityDetails := fmt.Sprintf(
		`{"host_id": %d, "host_display_name": %q}`, host.ID, host.DisplayName(),
	)

	// Case 1: host has a fresh token → it should be reused as-is.
	var resp getHostDeviceURLResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", host.ID), nil, http.StatusOK, &resp)
	require.Equal(t, host.ID, resp.HostID)
	require.Equal(t, "https://fleet.example.com/device/"+freshToken, resp.DeviceURL)
	// Each successful retrieval logs an audit activity tied to the host.
	s.lastActivityOfTypeMatches(retrievedActivity, expectedActivityDetails, 0)

	// A second call also reuses the same token (still fresh).
	var resp2 getHostDeviceURLResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", host.ID), nil, http.StatusOK, &resp2)
	require.Equal(t, resp.DeviceURL, resp2.DeviceURL)

	// Case 2: host has a token but it's expired. Push updated_at into the
	// past, then expect a freshly generated token (different from the stale
	// one).
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_device_auth SET updated_at = DATE_SUB(NOW(), INTERVAL 2 HOUR) WHERE host_id = ?`, host.ID)
		return err
	})

	var respExpired getHostDeviceURLResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", host.ID), nil, http.StatusOK, &respExpired)
	require.True(t, strings.HasPrefix(respExpired.DeviceURL, "https://fleet.example.com/device/"), "URL: %s", respExpired.DeviceURL)
	require.NotEqual(t, resp.DeviceURL, respExpired.DeviceURL, "expected stale token to be rotated")

	regenToken, err := s.ds.GetDeviceAuthToken(ctx, host.ID)
	require.NoError(t, err)
	require.NotEqual(t, freshToken, regenToken)
	require.Equal(t, "https://fleet.example.com/device/"+regenToken, respExpired.DeviceURL)

	// Case 3: host has never had a token row → Fleet generates one.
	hostNoToken := createOrbitEnrolledHost(t, "linux", "device-url-no-token", s.ds)
	var respNew getHostDeviceURLResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", hostNoToken.ID), nil, http.StatusOK, &respNew)
	require.True(t, strings.HasPrefix(respNew.DeviceURL, "https://fleet.example.com/device/"), "URL: %s", respNew.DeviceURL)
	newlyMintedToken, err := s.ds.GetDeviceAuthToken(ctx, hostNoToken.ID)
	require.NoError(t, err)
	require.Equal(t, "https://fleet.example.com/device/"+newlyMintedToken, respNew.DeviceURL)

	// Unknown host ID: 404.
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", host.ID+9999), nil, http.StatusNotFound, &resp)

	// iOS and iPadOS hosts have no device auth token; their URL is the host
	// UUID landing on the self-service tab, matching the Web Clip profile in
	// docs/solutions/ios-ipados.
	iosHost := createOrbitEnrolledHost(t, "ios", "device-url-ios", s.ds)
	var iosResp getHostDeviceURLResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", iosHost.ID), nil, http.StatusOK, &iosResp)
	require.Equal(t, "https://fleet.example.com/device/"+iosHost.UUID+"/self-service", iosResp.DeviceURL)
	ipadHost := createOrbitEnrolledHost(t, "ipados", "device-url-ipad", s.ds)
	var ipadResp getHostDeviceURLResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", ipadHost.ID), nil, http.StatusOK, &ipadResp)
	require.Equal(t, "https://fleet.example.com/device/"+ipadHost.UUID+"/self-service", ipadResp.DeviceURL)

	// An iOS host assigned in Apple Business but not yet enrolled has no UUID to
	// build the URL from.
	pendingIOSHost := createOrbitEnrolledHost(t, "ios", "device-url-ios-pending", s.ds)
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET uuid = '' WHERE id = ?`, pendingIOSHost.ID)
		return err
	})
	res := s.Do("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", pendingIOSHost.ID), nil, http.StatusBadRequest)
	require.Contains(t, extractServerErrorText(res.Body), fleet.MyDeviceURLNotEnrolledMessage)

	// Android and ChromeOS have no My device page at all, so the endpoint explains
	// that rather than minting a URL that leads nowhere. See #48439.
	for _, platform := range []string{"android", "chrome", "CrOS"} {
		unsupportedHost := createOrbitEnrolledHost(t, platform, "device-url-"+platform, s.ds)
		res := s.Do("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", unsupportedHost.ID), nil, http.StatusBadRequest)
		require.Contains(t, extractServerErrorText(res.Body), fleet.MyDeviceURLUnsupportedPlatformMessage, "platform %s", platform)
	}

	// Non-global-admin roles: 403. Switch tokens, then restore admin token at end.
	defer func() { s.token = s.getTestAdminToken() }()

	t.Run("global maintainer is forbidden", func(t *testing.T) {
		s.setTokenForTest(t, TestMaintainerUserEmail, test.GoodPassword)
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", host.ID), nil, http.StatusForbidden, &resp)
	})
	t.Run("global observer is forbidden", func(t *testing.T) {
		s.setTokenForTest(t, TestObserverUserEmail, test.GoodPassword)
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", host.ID), nil, http.StatusForbidden, &resp)
	})
}

func (s *integrationTestSuite) TestAndroidHostRefetchNotSupported() {
	t := s.T()

	hostID := createAndroidHostForTest(t, s.ds, nil, false)

	res := s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/refetch", hostID), nil, http.StatusBadRequest)
	require.Contains(t, extractServerErrorText(res.Body), "Refetch is not supported for Android hosts")

	// Nothing ever clears refetch_requested for an Android host, so a request that
	// will never be acted on must not set it.
	var hostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hostID), nil, http.StatusOK, &hostResp)
	require.NotNil(t, hostResp.Host)
	require.False(t, hostResp.Host.RefetchRequested)

	// The device-authenticated route is rejected too. GET /hosts/:id/device_url no
	// longer mints a token for Android (#48439), but one issued by an earlier version
	// still reaches this route.
	const androidDeviceToken = "android-refetch-device-token" //nolint:gosec // G101 false positive, test fixture value
	createDeviceTokenForHost(t, s.ds, hostID, androidDeviceToken)

	res = s.DoRawNoAuth("POST", fmt.Sprintf("/api/latest/fleet/device/%s/refetch", androidDeviceToken), nil, http.StatusBadRequest)
	require.Contains(t, extractServerErrorText(res.Body), "Refetch is not supported for Android hosts")

	hostResp = getHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hostID), nil, http.StatusOK, &hostResp)
	require.NotNil(t, hostResp.Host)
	require.False(t, hostResp.Host.RefetchRequested)
}

func (s *integrationTestSuite) TestChartsLinuxPlatformFilter() {
	t := s.T()
	s.createHosts(t, "ubuntu", "rhel", "debian", "linux", "darwin")

	var resp chart_api.Response
	s.DoJSON("GET", "/api/latest/fleet/charts/uptime", nil, http.StatusOK, &resp, "days", "7", "platforms", "linux")
	assert.Equal(t, 4, resp.TotalHosts)
	assert.Equal(t, []string{"linux"}, resp.Filters.Platforms)

	resp = chart_api.Response{}
	s.DoJSON("GET", "/api/latest/fleet/charts/uptime", nil, http.StatusOK, &resp, "days", "7", "platforms", "ubuntu")
	assert.Equal(t, 1, resp.TotalHosts)

	resp = chart_api.Response{}
	s.DoJSON("GET", "/api/latest/fleet/charts/uptime", nil, http.StatusOK, &resp, "days", "7", "platforms", "darwin")
	assert.Equal(t, 1, resp.TotalHosts)
}
