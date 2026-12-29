package mysql

// Tests for apple_mdm_dep.go. See that file for what belongs here.

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestMDMAppleDEP(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"TestListMDMAppleSerials", testListMDMAppleSerials},
		{"TestReconcileDuplicateDEPHostOnDelete", testReconcileDuplicateDEPHostOnDelete},
		{"TestMDMAppleDeleteHostDEPAssignments", testMDMAppleDeleteHostDEPAssignments},
		{"ScreenDEPAssignProfileSerialsForCooldown", testScreenDEPAssignProfileSerialsForCooldown},
		{"DEPAssignmentUpdates", testMDMAppleDEPAssignmentUpdates},
		{"MDMMigrationCompletedIsSticky", testMDMMigrationCompletedIsSticky},
		{"GetHostDEPAssignmentsByHostIDs", testGetHostDEPAssignmentsByHostIDs},
		{"HostDEPAssignmentsDeviceFamily", testHostDEPAssignmentsDeviceFamily},
		{"IngestMDMAppleDevicesFromDEPSyncTvOSTeam", testIngestMDMAppleDevicesFromDEPSyncTvOSTeam},
		{"IngestMDMAppleDevicesFromDEPSyncIOSIPadOS", testIngestMDMAppleDevicesFromDEPSyncIOSIPadOS},
		{"TestGetDEPAssignProfileExpiredCooldowns", testGetDEPAssignProfileExpiredCooldowns},
		{"TestDEPAssignProfileThrottledRetryAfter", testDEPAssignProfileThrottledRetryAfter},
	}

	for _, c := range cases {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func TestIngestMDMAppleDevicesFromDEPSync(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	for i := range 10 {
		_, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        fmt.Sprintf("hostname_%d", i),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   new(fmt.Sprintf("osquery-host-id_%d", i)),
			NodeKey:         new(fmt.Sprintf("node-key_%d", i)),
			UUID:            fmt.Sprintf("uuid_%d", i),
			HardwareSerial:  fmt.Sprintf("serial_%d", i),
		})
		require.NoError(t, err)
	}

	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 10)
	wantSerials := []string{}
	for _, h := range hosts {
		wantSerials = append(wantSerials, h.HardwareSerial)
	}

	// mock results incoming from depsync.Syncer
	depDevices := []godep.Device{
		{SerialNumber: "abc", Model: "MacBook Pro", OS: "OSX", OpType: "added"},                      // ingested; new serial, macOS, "added" op type
		{SerialNumber: "abc", Model: "MacBook Pro", OS: "OSX", OpType: "added"},                      // not ingested; duplicate serial
		{SerialNumber: hosts[0].HardwareSerial, Model: "MacBook Pro", OS: "OSX", OpType: "added"},    // not ingested; existing serial
		{SerialNumber: "ijk", Model: "MacBook Pro", OS: "", OpType: "added"},                         // ingested; empty OS
		{SerialNumber: "tuv", Model: "MacBook Pro", OS: "OSX", OpType: "modified"},                   // ingested; op type "modified", but new serial
		{SerialNumber: hosts[1].HardwareSerial, Model: "MacBook Pro", OS: "OSX", OpType: "modified"}, // not ingested; op type "modified", existing serial
		{SerialNumber: "xyz", Model: "MacBook Pro", OS: "OSX", OpType: "updated"},                    // not ingested; op type "updated"
		{SerialNumber: "xyz", Model: "MacBook Pro", OS: "OSX", OpType: "deleted"},                    // not ingested; op type "deleted"
		{SerialNumber: "xyz", Model: "MacBook Pro", OS: "OSX", OpType: "added"},                      // ingested; new serial, macOS, "added" op type
	}
	wantSerials = append(wantSerials, "abc", "xyz", "ijk", "tuv")

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.EqualValues(t, 4, n) // 4 new hosts ("abc", "xyz", "ijk", "tuv")

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, len(wantSerials))
	gotSerials := []string{}
	for _, h := range hosts {
		gotSerials = append(gotSerials, h.HardwareSerial)
		if hs := h.HardwareSerial; hs == "abc" || hs == "xyz" {
			checkMDMHostRelatedTables(t, ds, h.ID, hs, "MacBook Pro")
		}
	}
	require.ElementsMatch(t, wantSerials, gotSerials)
}

func TestDEPSyncTeamAssignment(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	depDevices := []godep.Device{
		{SerialNumber: "abc", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
		{SerialNumber: "def", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
	}

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.Equal(t, int64(2), n)

	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 2)
	for _, h := range hosts {
		require.Nil(t, h.TeamID)
	}

	// create a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "test team"})
	require.NoError(t, err)

	// assign the team as the default team for DEP devices
	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	err = ds.SaveAppConfig(ctx, ac)
	require.NoError(t, err)

	depDevices = []godep.Device{
		{SerialNumber: "abc", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
		{SerialNumber: "xyz", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
	}

	n, err = ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{MacOS: team, IOS: team, IPadOS: team, TvOS: team})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 3)
	for _, h := range hosts {
		if h.HardwareSerial == "xyz" {
			require.Equal(t, team.ID, *h.TeamID)
		} else {
			require.Nil(t, h.TeamID)
		}
	}

	nonExistentTeam := &fleet.Team{ID: 8888}
	depDevices = []godep.Device{
		{SerialNumber: "jqk", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
	}

	n, err = ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{MacOS: nonExistentTeam, IOS: nonExistentTeam, IPadOS: nonExistentTeam, TvOS: nonExistentTeam})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 4)
	for _, h := range hosts {
		if h.HardwareSerial == "jqk" {
			require.Nil(t, h.TeamID)
		}
	}
}

func testReconcileDuplicateDEPHostOnDelete(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)

	newHostPlatform := func(name, serial, platform string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       name,
			OsqueryHostID:  new("osquery-" + name),
			NodeKey:        new("nodekey-" + name),
			UUID:           "uuid-" + name,
			Platform:       platform,
			HardwareSerial: serial,
		})
		require.NoError(t, err)
		return h
	}
	newHost := func(name, serial string) *fleet.Host {
		return newHostPlatform(name, serial, "darwin")
	}
	assignDEP := func(h *fleet.Host) {
		require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, make(map[uint]time.Time)))
	}
	hasAssignment := func(hostID uint) bool {
		_, err := ds.GetHostDEPAssignment(ctx, hostID)
		if err != nil {
			require.True(t, fleet.IsNotFound(err))
			return false
		}
		return true
	}

	t.Run("no duplicate, assignment untouched", func(t *testing.T) {
		serial := "solo-serial"
		deleted := newHost("solo-deleted", serial)
		assignDEP(deleted)

		dup, err := ds.ReconcileDuplicateDEPHostOnDelete(ctx, serial, "darwin", deleted.ID)
		require.NoError(t, err)
		require.False(t, dup)
		require.True(t, hasAssignment(deleted.ID))
	})

	t.Run("survivor already assigned, no transfer", func(t *testing.T) {
		serial := "dup-serial"
		deleted := newHost("dup-deleted", serial)
		survivor := newHost("dup-survivor", serial)
		assignDEP(deleted)
		assignDEP(survivor)

		dup, err := ds.ReconcileDuplicateDEPHostOnDelete(ctx, serial, "darwin", deleted.ID)
		require.NoError(t, err)
		require.True(t, dup)
		// Both rows remain in place; the deleted host's row becomes a phantom.
		require.True(t, hasAssignment(deleted.ID))
		require.True(t, hasAssignment(survivor.ID))
	})

	t.Run("survivor unassigned, assignment transferred", func(t *testing.T) {
		serial := "xfer-serial"
		deleted := newHost("xfer-deleted", serial)
		survivor := newHost("xfer-survivor", serial)
		assignDEP(deleted)

		dup, err := ds.ReconcileDuplicateDEPHostOnDelete(ctx, serial, "darwin", deleted.ID)
		require.NoError(t, err)
		require.True(t, dup)
		// The deleted host's assignment moved to the surviving host.
		require.False(t, hasAssignment(deleted.ID))
		require.True(t, hasAssignment(survivor.ID))

		transferred, err := ds.GetHostDEPAssignment(ctx, survivor.ID)
		require.NoError(t, err)
		require.Equal(t, survivor.ID, transferred.HostID)
	})

	t.Run("survivor has soft-deleted assignment, no transfer", func(t *testing.T) {
		serial := "softdel-serial"
		deleted := newHost("softdel-deleted", serial)
		survivor := newHost("softdel-survivor", serial)
		assignDEP(deleted)
		assignDEP(survivor)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE host_dep_assignments SET deleted_at = NOW() WHERE host_id = ?`, survivor.ID)
			return err
		})

		dup, err := ds.ReconcileDuplicateDEPHostOnDelete(ctx, serial, "darwin", deleted.ID)
		require.NoError(t, err)
		require.True(t, dup)
		// No transfer: the survivor already has a (soft-deleted) row, so moving
		// the deleted host's row would collide on the primary key.
		require.True(t, hasAssignment(deleted.ID))
		require.True(t, hasAssignment(survivor.ID))
	})

	t.Run("survivor assignment serial mismatch, no transfer", func(t *testing.T) {
		serial := "mismatch-serial"
		deleted := newHost("mm-deleted", serial)
		assignDEP(deleted)
		// Survivor's host row has the serial, but its assignment row carries a
		// stale serial, so it is neither an active match nor a transfer target.
		survivor := newHost("mm-survivor", "mm-temp-serial")
		assignDEP(survivor)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET hardware_serial = ? WHERE id = ?`, serial, survivor.ID)
			return err
		})

		dup, err := ds.ReconcileDuplicateDEPHostOnDelete(ctx, serial, "darwin", deleted.ID)
		require.NoError(t, err)
		require.True(t, dup)
		require.True(t, hasAssignment(deleted.ID))
	})

	t.Run("same serial different platform is not a duplicate", func(t *testing.T) {
		serial := "platform-serial"
		deleted := newHost("plat-deleted", serial)
		assignDEP(deleted)
		// Same serial but a different platform (e.g. a stale iOS record) must not
		// be treated as a duplicate of the darwin host being deleted.
		other := newHostPlatform("plat-other", serial, "ios")
		assignDEP(other)

		dup, err := ds.ReconcileDuplicateDEPHostOnDelete(ctx, serial, "darwin", deleted.ID)
		require.NoError(t, err)
		require.False(t, dup)
		require.True(t, hasAssignment(deleted.ID))
		require.True(t, hasAssignment(other.ID))
	})
}

func testListMDMAppleSerials(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	// create a mix of DEP-enrolled hosts, non-Fleet-MDM, pending DEP-enrollment
	hosts := make([]*fleet.Host, 7)
	for i := range hosts {
		serial := fmt.Sprintf("serial-%d", i)
		if i == 6 {
			serial = ""
		}
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       fmt.Sprintf("test-host%d-name", i),
			OsqueryHostID:  new(fmt.Sprintf("osquery-%d", i)),
			NodeKey:        new(fmt.Sprintf("nodekey-%d", i)),
			UUID:           fmt.Sprintf("test-uuid-%d", i),
			Platform:       "darwin",
			HardwareSerial: serial,
		})
		require.NoError(t, err)
		switch {
		case i <= 3:
			// assigned in ABM to Fleet
			err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, make(map[uint]time.Time))
			require.NoError(t, err)
		case i == 4:
			// not ABM assigned
		case i == 5:
			// ABM assignment was deleted
			err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, make(map[uint]time.Time))
			require.NoError(t, err)
			err = ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{h.HardwareSerial})
			require.NoError(t, err)
		case i == 6:
			// assigned in ABM, but we don't have a serial
			err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, make(map[uint]time.Time))
			require.NoError(t, err)
		}
		hosts[i] = h
		t.Logf("host [%d]: %s - %s", i, h.UUID, h.HardwareSerial)
	}

	// create teams
	tm1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	tm2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	// assign hosts[2,4,5] to tm1
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm1.ID, []uint{hosts[2].ID, hosts[4].ID, hosts[5].ID}))
	require.NoError(t, err)

	// list serials in team 2, has none
	serials, err := ds.ListMDMAppleDEPSerialsInTeam(ctx, &tm2.ID)
	require.NoError(t, err)
	require.Empty(t, serials)

	// list serials in team 1, has one (hosts[2])
	serials, err = ds.ListMDMAppleDEPSerialsInTeam(ctx, &tm1.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"serial-2"}, serials)

	// list serials in no-team, has 3 (hosts[0,1,3]), hosts[6] doesn't have a serial number
	serials, err = ds.ListMDMAppleDEPSerialsInTeam(ctx, nil)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"serial-0", "serial-1", "serial-3"}, serials)

	// list serials with no host IDs returns empty
	serials, err = ds.ListMDMAppleDEPSerialsInHostIDs(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, serials)

	// list serials in hosts[0,1,2,3] returns all of them
	serials, err = ds.ListMDMAppleDEPSerialsInHostIDs(ctx, []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"serial-0", "serial-1", "serial-2", "serial-3"}, serials)

	// list serials in hosts[4,5,6] returns none
	serials, err = ds.ListMDMAppleDEPSerialsInHostIDs(ctx, []uint{hosts[4].ID, hosts[5].ID, hosts[6].ID})
	require.NoError(t, err)
	require.Empty(t, serials)

	// list serials in all hosts returns [0-3]
	serials, err = ds.ListMDMAppleDEPSerialsInHostIDs(ctx, []uint{
		hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID,
		hosts[5].ID, hosts[6].ID,
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"serial-0", "serial-1", "serial-2", "serial-3"}, serials)
}

func TestHostDEPAssignments(t *testing.T) {
	ds := CreateMySQLDS(t)
	defer ds.Close()

	ctx := t.Context()
	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	expectedMDMServerURL, err := apple_mdm.ResolveAppleEnrollMDMURL(ac.ServerSettings.ServerURL)
	require.NoError(t, err)

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	t.Run("DEP enrollment", func(t *testing.T) {
		depSerial := "dep-serial"
		depUUID := "dep-uuid"
		depOrbitNodeKey := "dep-orbit-node-key"
		depDeviceTok := "dep-device-token"

		n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, []godep.Device{{SerialNumber: depSerial}}, abmToken.ID, fleet.ABDefaultTeams{})
		require.NoError(t, err)
		require.Equal(t, int64(1), n)

		var depHostID uint
		err = sqlx.GetContext(ctx, ds.reader(ctx), &depHostID, "SELECT id FROM hosts WHERE hardware_serial = ?", depSerial)
		require.NoError(t, err)

		// host MDM row is created when DEP device is ingested
		getHostResp, err := ds.Host(ctx, depHostID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, depHostID, getHostResp.ID)
		require.Equal(t, "Pending", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// host DEP assignment is created when DEP device is ingested
		depAssignment, err := ds.GetHostDEPAssignment(ctx, depHostID)
		require.NoError(t, err)
		require.Equal(t, depHostID, depAssignment.HostID)
		require.Nil(t, depAssignment.DeletedAt)
		require.WithinDuration(t, time.Now(), depAssignment.AddedAt, 5*time.Second)
		require.NotNil(t, depAssignment.ABMTokenID)
		require.Equal(t, *depAssignment.ABMTokenID, abmToken.ID)

		// simulate initial osquery enrollment via Orbit
		testHost, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitMDMEnabled(true),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareSerial: depSerial, Platform: "darwin", HardwareUUID: depUUID, Hostname: "dep-host"}),
			fleet.WithEnrollOrbitNodeKey(depOrbitNodeKey),
		)
		require.NoError(t, err)
		require.NotNil(t, testHost)

		// create device auth token for host
		err = ds.SetOrUpdateDeviceAuthToken(ctx, depHostID, depDeviceTok)
		require.NoError(t, err)

		// host MDM doesn't change upon Orbit enrollment
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.Equal(t, "Pending", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// host DEP assignment is reported for load host by Orbit node key and by device token
		h, err := ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// simulate osquery report of MDM detail query
		err = ds.SetOrUpdateMDMData(ctx, testHost.ID, false, true, expectedMDMServerURL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		// enrollment status changes to "On (automatic)"
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.Equal(t, "On (automatic)", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// host DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// Host should not be marked as migrating
		checkinInfo, err := ds.GetHostMDMCheckinInfo(ctx, depUUID)
		require.NoError(t, err)
		// Migration is complete
		require.False(t, checkinInfo.MigrationInProgress)

		// simulate MDM unenroll
		_, _, err = ds.MDMTurnOff(ctx, depUUID)
		require.NoError(t, err)

		// host MDM row is set to defaults on unenrollment
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.NotNil(t, getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, "Off", *getHostResp.MDM.EnrollmentStatus)
		require.Empty(t, getHostResp.MDM.ServerURL)
		require.Empty(t, getHostResp.MDM.Name)

		// host DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// simulate osquery report of MDM detail query reflecting re-enrollment to MDM
		err = ds.SetOrUpdateMDMData(ctx, testHost.ID, false, true, expectedMDMServerURL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		// host MDM row is re-created when osquery reports MDM detail query
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.Equal(t, "On (automatic)", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// simulate osquery report of MDM detail query with empty server URL (signals unenrollment
		// from MDM)
		err = ds.SetOrUpdateMDMData(ctx, testHost.ID, false, false, "", false, "", "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		// host MDM row is reset to defaults when osquery reports MDM detail query with empty server URL
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.NotNil(t, getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, "Off", *getHostResp.MDM.EnrollmentStatus)
		require.Empty(t, getHostResp.MDM.ServerURL)
		require.Empty(t, getHostResp.MDM.Name)

		// DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		hdepa, err := ds.GetHostDEPAssignment(ctx, depHostID)
		require.NoError(t, err)
		require.Equal(t, depHostID, hdepa.HostID)
		require.Nil(t, hdepa.DeletedAt)
		require.Equal(t, depAssignment.AddedAt, hdepa.AddedAt)
	})

	t.Run("DEP enrollment with migration", func(t *testing.T) {
		depSerial := "dep-migration-serial"
		depUUID := "dep-migration-uuid"
		depOrbitNodeKey := "dep-migration-orbit-node-key"
		depDeviceTok := "dep-migration-device-token"

		migrationDeadline := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Millisecond)

		n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, []godep.Device{{SerialNumber: depSerial, MDMMigrationDeadline: &migrationDeadline}}, abmToken.ID, fleet.ABDefaultTeams{})
		require.NoError(t, err)
		require.Equal(t, int64(1), n)

		var depHostID uint
		err = sqlx.GetContext(ctx, ds.reader(ctx), &depHostID, "SELECT id FROM hosts WHERE hardware_serial = ?", depSerial)
		require.NoError(t, err)

		// host MDM row is created when DEP device is ingested
		getHostResp, err := ds.Host(ctx, depHostID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, depHostID, getHostResp.ID)
		require.Equal(t, "Pending", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// host DEP assignment is created when DEP device is ingested
		depAssignment, err := ds.GetHostDEPAssignment(ctx, depHostID)
		require.NoError(t, err)
		require.Equal(t, depHostID, depAssignment.HostID)
		require.Nil(t, depAssignment.DeletedAt)
		require.WithinDuration(t, time.Now(), depAssignment.AddedAt, 5*time.Second)
		require.NotNil(t, depAssignment.ABMTokenID)
		require.Equal(t, *depAssignment.ABMTokenID, abmToken.ID)

		// simulate initial osquery enrollment via Orbit
		testHost, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitMDMEnabled(true),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareSerial: depSerial, Platform: "darwin", HardwareUUID: depUUID, Hostname: "dep-host"}),
			fleet.WithEnrollOrbitNodeKey(depOrbitNodeKey),
		)
		require.NoError(t, err)
		require.NotNil(t, testHost)

		// create device auth token for host
		err = ds.SetOrUpdateDeviceAuthToken(ctx, depHostID, depDeviceTok)
		require.NoError(t, err)

		// host MDM doesn't change upon Orbit enrollment
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.Equal(t, "Pending", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// host DEP assignment is reported for load host by Orbit node key and by device token
		h, err := ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// simulate osquery report of MDM detail query
		err = ds.SetOrUpdateMDMData(ctx, testHost.ID, false, true, expectedMDMServerURL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		// enrollment status changes to "On (automatic)"
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.Equal(t, "On (automatic)", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// host DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		checkinInfo, err := ds.GetHostMDMCheckinInfo(ctx, depUUID)
		require.NoError(t, err)
		require.NotNil(t, checkinInfo)
		require.Equal(t, testHost.ID, checkinInfo.HostID)
		require.True(t, checkinInfo.DEPAssignedToFleet)
		require.True(t, checkinInfo.MigrationInProgress)

		err = ds.SetHostMDMMigrationCompleted(ctx, testHost.ID)
		require.NoError(t, err)

		checkinInfo, err = ds.GetHostMDMCheckinInfo(ctx, depUUID)
		require.NoError(t, err)
		// Migration is complete
		require.False(t, checkinInfo.MigrationInProgress)

		// simulate MDM unenroll
		_, _, err = ds.MDMTurnOff(ctx, depUUID)
		require.NoError(t, err)

		// host MDM row is set to defaults on unenrollment
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.NotNil(t, getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, "Off", *getHostResp.MDM.EnrollmentStatus)
		require.Empty(t, getHostResp.MDM.ServerURL)
		require.Empty(t, getHostResp.MDM.Name)

		// host DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// simulate osquery report of MDM detail query reflecting re-enrollment to MDM
		err = ds.SetOrUpdateMDMData(ctx, testHost.ID, false, true, expectedMDMServerURL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		// host MDM row is re-created when osquery reports MDM detail query
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.Equal(t, "On (automatic)", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// simulate osquery report of MDM detail query with empty server URL (signals unenrollment
		// from MDM)
		err = ds.SetOrUpdateMDMData(ctx, testHost.ID, false, false, "", false, "", "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		// host MDM row is reset to defaults when osquery reports MDM detail query with empty server URL
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.NotNil(t, getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, "Off", *getHostResp.MDM.EnrollmentStatus)
		require.Empty(t, getHostResp.MDM.ServerURL)
		require.Empty(t, getHostResp.MDM.Name)

		// DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		hdepa, err := ds.GetHostDEPAssignment(ctx, depHostID)
		require.NoError(t, err)
		require.Equal(t, depHostID, hdepa.HostID)
		require.Nil(t, hdepa.DeletedAt)
		require.Equal(t, depAssignment.AddedAt, hdepa.AddedAt)
	})

	t.Run("manual enrollment", func(t *testing.T) {
		// create a non-DEP host
		manualSerial := "manual-serial"
		manualUUID := "manual-uuid"
		manualOrbitNodeKey := "manual-orbit-node-key"
		manualDeviceToken := "manual-device-token"

		err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{HardwareSerial: manualSerial, UUID: manualUUID}, fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		var manualHostID uint
		err = sqlx.GetContext(ctx, ds.reader(ctx), &manualHostID, "SELECT id FROM hosts WHERE hardware_serial = ?", manualSerial)
		require.NoError(t, err)

		// host MDM is "On (manual)"
		getHostResp, err := ds.Host(ctx, manualHostID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, manualHostID, getHostResp.ID)
		require.Equal(t, "On (manual)", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// check host DEP assignment not created for non-DEP host
		hdepa, err := ds.GetHostDEPAssignment(ctx, manualHostID)
		require.ErrorIs(t, err, sql.ErrNoRows)
		require.Nil(t, hdepa)

		// simulate initial osquery enrollment via Orbit
		manualHost, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitMDMEnabled(true),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareSerial: manualSerial, Platform: "darwin", HardwareUUID: manualUUID, Hostname: "maunual-host"}),
			fleet.WithEnrollOrbitNodeKey(manualOrbitNodeKey),
		)
		require.NoError(t, err)
		require.Equal(t, manualHostID, manualHost.ID)

		// create device auth token for host
		err = ds.SetOrUpdateDeviceAuthToken(ctx, manualHostID, manualDeviceToken)
		require.NoError(t, err)

		// host MDM doesn't change upon Orbit enrollment
		getHostResp, err = ds.Host(ctx, manualHostID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, manualHostID, getHostResp.ID)
		require.Equal(t, "On (manual)", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		h, err := ds.LoadHostByOrbitNodeKey(ctx, manualOrbitNodeKey)
		require.NoError(t, err)
		require.False(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, manualDeviceToken, 1*time.Hour)
		require.NoError(t, err)
		require.False(t, *h.DEPAssignedToFleet)
	})
}

func testMDMAppleDeleteHostDEPAssignments(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	cases := []struct {
		name string
		in   []string
		want []string
		err  string
	}{
		{"no serials provided", []string{}, []string{"foo", "bar", "baz"}, ""},
		{"no matching serials", []string{"oof", "rab"}, []string{"foo", "bar", "baz"}, ""},
		{"partial matches", []string{"foo", "rab"}, []string{"bar", "baz"}, ""},
		{"all matching", []string{"foo", "bar", "baz"}, []string{}, ""},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			devices := []godep.Device{
				{SerialNumber: "foo"},
				{SerialNumber: "bar"},
				{SerialNumber: "baz"},
			}
			_, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, devices, abmToken.ID, fleet.ABDefaultTeams{})
			require.NoError(t, err)

			err = ds.DeleteHostDEPAssignments(ctx, abmToken.ID, tt.in)
			if tt.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.err)
			}
			var got []string
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.SelectContext(
					ctx, q, &got,
					`SELECT h.hardware_serial FROM hosts h
                                         JOIN host_dep_assignments hda ON hda.host_id = h.id
                                         WHERE hda.deleted_at IS NULL`,
				)
			})
			require.ElementsMatch(t, tt.want, got)
		})
	}
}

func testScreenDEPAssignProfileSerialsForCooldown(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	skip, assign, err := ds.ScreenDEPAssignProfileSerialsForCooldown(ctx, []string{})
	require.NoError(t, err)
	require.Empty(t, skip)
	require.Empty(t, assign)
}

func TestRestorePendingDEPHost(t *testing.T) {
	ds := CreateMySQLDS(t)
	defer ds.Close()

	ctx := t.Context()
	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	expectedMDMServerURL, err := apple_mdm.ResolveAppleEnrollMDMURL(ac.ServerSettings.ServerURL)
	require.NoError(t, err)

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	t.Run("DEP enrollment", func(t *testing.T) {
		checkHostExistsInTable := func(t *testing.T, tableName string, hostID uint, expected bool, where ...string) {
			stmt := "SELECT 1 FROM " + tableName + " WHERE host_id = ?"
			if len(where) != 0 {
				stmt += " AND " + strings.Join(where, " AND ")
			}
			var exists bool
			err := sqlx.GetContext(ctx, ds.primary, &exists, stmt, hostID)
			if expected {
				require.NoError(t, err, tableName)
				require.True(t, exists, tableName)
			} else {
				require.ErrorIs(t, err, sql.ErrNoRows, tableName)
				require.False(t, exists, tableName)
			}
		}

		checkStoredHost := func(t *testing.T, hostID uint, expectedHost *fleet.Host) {
			h, err := ds.Host(ctx, hostID)
			if expectedHost != nil {
				require.NoError(t, err)
				require.NotNil(t, h)
				require.Equal(t, expectedHost.ID, h.ID)
				require.Equal(t, expectedHost.OrbitNodeKey, h.OrbitNodeKey)
				require.Equal(t, expectedHost.HardwareModel, h.HardwareModel)
				require.Equal(t, expectedHost.HardwareSerial, h.HardwareSerial)
				require.Equal(t, expectedHost.UUID, h.UUID)
				require.Equal(t, expectedHost.Platform, h.Platform)
				require.Equal(t, expectedHost.TeamID, h.TeamID)
			} else {
				nfe := &common_mysql.NotFoundError{}
				require.ErrorAs(t, err, &nfe)
			}

			for _, table := range []string{
				"host_mdm",
				"host_display_names",
				// "label_membership", // TODO: uncomment this if/when we add the builtin labels to the mysql test setup
			} {
				checkHostExistsInTable(t, table, hostID, expectedHost != nil)
			}

			// host DEP assignment row is NEVER deleted
			checkHostExistsInTable(t, "host_dep_assignments", hostID, true, "deleted_at IS NULL")
		}

		setupTestHost := func(t *testing.T) (pendingHost, mdmEnrolledHost *fleet.Host) {
			depSerial := "dep-serial"
			depUUID := "dep-uuid"
			depOrbitNodeKey := "dep-orbit-node-key"

			n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, []godep.Device{{SerialNumber: depSerial}}, abmToken.ID, fleet.ABDefaultTeams{})
			require.NoError(t, err)
			require.Equal(t, int64(1), n)

			var depHostID uint
			err = sqlx.GetContext(ctx, ds.reader(ctx), &depHostID, "SELECT id FROM hosts WHERE hardware_serial = ?", depSerial)
			require.NoError(t, err)

			// host MDM row is created when DEP device is ingested
			pendingHost, err = ds.Host(ctx, depHostID)
			require.NoError(t, err)
			require.NotNil(t, pendingHost)
			require.Equal(t, depHostID, pendingHost.ID)
			require.Equal(t, "Pending", *pendingHost.MDM.EnrollmentStatus)
			require.Equal(t, fleet.WellKnownMDMFleet, pendingHost.MDM.Name)
			require.Nil(t, pendingHost.OsqueryHostID)

			// host DEP assignment is created when DEP device is ingested
			depAssignment, err := ds.GetHostDEPAssignment(ctx, depHostID)
			require.NoError(t, err)
			require.Equal(t, depHostID, depAssignment.HostID)
			require.Nil(t, depAssignment.DeletedAt)
			require.WithinDuration(t, time.Now(), depAssignment.AddedAt, 5*time.Second)

			// simulate initial osquery enrollment via Orbit
			h, err := ds.EnrollOrbit(
				ctx,
				fleet.WithEnrollOrbitMDMEnabled(true),
				fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
					HardwareSerial: depSerial,
					Platform:       "darwin",
					HardwareUUID:   depUUID,
					Hostname:       "dep-host",
				}),
				fleet.WithEnrollOrbitNodeKey(depOrbitNodeKey),
			)
			require.NoError(t, err)
			require.NotNil(t, h)
			require.Equal(t, depHostID, h.ID)

			// simulate osquery report of MDM detail query
			err = ds.SetOrUpdateMDMData(ctx, depHostID, false, true, expectedMDMServerURL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
			require.NoError(t, err)

			// enrollment status changes to "On (automatic)"
			mdmEnrolledHost, err = ds.Host(ctx, depHostID)
			require.NoError(t, err)
			require.Equal(t, "On (automatic)", *mdmEnrolledHost.MDM.EnrollmentStatus)
			require.Equal(t, fleet.WellKnownMDMFleet, mdmEnrolledHost.MDM.Name)
			require.Equal(t, depUUID, *mdmEnrolledHost.OsqueryHostID)

			return pendingHost, mdmEnrolledHost
		}

		pendingHost, mdmEnrolledHost := setupTestHost(t)
		require.Equal(t, pendingHost.ID, mdmEnrolledHost.ID)
		checkStoredHost(t, mdmEnrolledHost.ID, mdmEnrolledHost)

		// delete the host from Fleet
		err = ds.DeleteHost(ctx, mdmEnrolledHost.ID)
		require.NoError(t, err)
		checkStoredHost(t, mdmEnrolledHost.ID, nil)

		// host is restored
		err = ds.RestoreMDMApplePendingDEPHost(ctx, mdmEnrolledHost)
		require.NoError(t, err)
		expectedHost := *pendingHost
		// host uuid is preserved for restored hosts. It isn't available via DEP so the original
		// pending host record did not include it so we add it to our expected host here.
		expectedHost.UUID = mdmEnrolledHost.UUID
		checkStoredHost(t, mdmEnrolledHost.ID, &expectedHost)
	})
}

func testMDMAppleDEPAssignmentUpdates(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	n := t.Name()
	h, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       fmt.Sprintf("test-host%s-name", n),
		OsqueryHostID:  new(fmt.Sprintf("osquery-%s", n)),
		NodeKey:        new(fmt.Sprintf("nodekey-%s", n)),
		UUID:           fmt.Sprintf("test-uuid-%s", n),
		Platform:       "darwin",
		HardwareSerial: n,
	})
	require.NoError(t, err)

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	_, err = ds.GetHostDEPAssignment(ctx, h.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, make(map[uint]time.Time))
	require.NoError(t, err)

	assignment, err := ds.GetHostDEPAssignment(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, h.ID, assignment.HostID)
	require.Nil(t, assignment.DeletedAt)
	// profile fields are nil before any assignment response has been recorded
	require.Nil(t, assignment.ProfileUUID)
	require.Nil(t, assignment.AssignProfileResponse)
	require.Nil(t, assignment.ResponseUpdatedAt)

	// simulate a successful profile assignment response from Apple
	profileUUID := uuid.NewString()
	err = ds.UpdateHostDEPAssignProfileResponses(ctx, &godep.ProfileResponse{
		ProfileUUID: profileUUID,
		Devices:     map[string]string{h.HardwareSerial: string(fleet.DEPAssignProfileResponseSuccess)},
	}, abmToken.ID)
	require.NoError(t, err)

	beforeDelete, err := ds.GetHostDEPAssignment(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, h.ID, beforeDelete.HostID)
	require.Nil(t, beforeDelete.DeletedAt)
	// profile fields are now populated
	require.NotNil(t, beforeDelete.ProfileUUID)
	require.Equal(t, profileUUID, *beforeDelete.ProfileUUID)
	require.NotNil(t, beforeDelete.AssignProfileResponse)
	require.Equal(t, fleet.DEPAssignProfileResponseSuccess, *beforeDelete.AssignProfileResponse)
	require.NotNil(t, beforeDelete.ResponseUpdatedAt)
	require.WithinDuration(t, time.Now(), *beforeDelete.ResponseUpdatedAt, 5*time.Second)

	// simulate a failed profile assignment response — fields should be updated
	profileUUID2 := uuid.NewString()
	err = ds.UpdateHostDEPAssignProfileResponses(ctx, &godep.ProfileResponse{
		ProfileUUID: profileUUID2,
		Devices:     map[string]string{h.HardwareSerial: string(fleet.DEPAssignProfileResponseFailed)},
	}, abmToken.ID)
	require.NoError(t, err)

	afterFail, err := ds.GetHostDEPAssignment(ctx, h.ID)
	require.NoError(t, err)
	require.NotNil(t, afterFail.ProfileUUID)
	require.Equal(t, profileUUID2, *afterFail.ProfileUUID)
	require.NotNil(t, afterFail.AssignProfileResponse)
	require.Equal(t, fleet.DEPAssignProfileResponseFailed, *afterFail.AssignProfileResponse)
	require.NotNil(t, afterFail.ResponseUpdatedAt)

	err = ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{h.HardwareSerial})
	require.NoError(t, err)

	assignment, err = ds.GetHostDEPAssignment(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, h.ID, assignment.HostID)
	require.NotNil(t, assignment.DeletedAt)

	err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, make(map[uint]time.Time))
	require.NoError(t, err)
	assignment, err = ds.GetHostDEPAssignment(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, h.ID, assignment.HostID)
	require.Nil(t, assignment.DeletedAt)
	// profile fields survive an upsert (the upsert only resets added_at/deleted_at)
	require.NotNil(t, assignment.ProfileUUID)
	require.Equal(t, profileUUID2, *assignment.ProfileUUID)
	require.NotNil(t, assignment.AssignProfileResponse)
	require.Equal(t, fleet.DEPAssignProfileResponseFailed, *assignment.AssignProfileResponse)
}

func testMDMMigrationCompletedIsSticky(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)

	newHost := func(name string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       name,
			OsqueryHostID:  new("osquery-" + name),
			NodeKey:        new("nodekey-" + name),
			UUID:           "uuid-" + name,
			Platform:       "darwin",
			HardwareSerial: "serial-" + name,
		})
		require.NoError(t, err)
		return h
	}
	firstDeadline := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	secondDeadline := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)

	upsertWithDeadline := func(h *fleet.Host, deadline time.Time) {
		err := ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, map[uint]time.Time{h.ID: deadline})
		require.NoError(t, err)
	}
	checkinInfo := func(h *fleet.Host) *fleet.HostMDMCheckinInfo {
		info, err := ds.GetHostMDMCheckinInfo(ctx, h.UUID)
		require.NoError(t, err)
		return info
	}
	requireTime := func(want time.Time, got *time.Time) {
		require.NotNil(t, got)
		require.True(t, want.Equal(*got), "want %s, got %s", want, *got)
	}

	migrated := newHost("migrated")
	upsertWithDeadline(migrated, firstDeadline)
	info := checkinInfo(migrated)
	require.True(t, info.MigrationInProgress)
	requireTime(firstDeadline, info.MDMMigrationDeadline)
	require.Nil(t, info.MDMMigrationCompleted)

	require.NoError(t, ds.SetHostMDMMigrationCompleted(ctx, migrated.ID))
	info = checkinInfo(migrated)
	require.False(t, info.MigrationInProgress)
	requireTime(firstDeadline, info.MDMMigrationCompleted)

	// ABM reports a new deadline for an already-migrated host
	upsertWithDeadline(migrated, secondDeadline)
	info = checkinInfo(migrated)
	require.False(t, info.MigrationInProgress)
	requireTime(secondDeadline, info.MDMMigrationDeadline)
	requireTime(firstDeadline, info.MDMMigrationCompleted)

	// removing the ABM assignment clears the marker: ABM drops the deadline when a device leaves this
	// server, so a deadline it comes back with is a new migration
	removals := map[string]func() error{
		"DeleteHostDEPAssignments": func() error {
			return ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{migrated.HardwareSerial})
		},
		"MarkHostDEPAssignmentDeleted": func() error { return ds.MarkHostDEPAssignmentDeleted(ctx, migrated.ID) },
		"MarkHostDEPAssignmentsDeleted": func() error {
			return ds.MarkHostDEPAssignmentsDeleted(ctx, []uint{migrated.ID})
		},
	}
	for name, remove := range removals {
		upsertWithDeadline(migrated, firstDeadline)
		require.NoError(t, ds.SetHostMDMMigrationCompleted(ctx, migrated.ID), name)
		require.False(t, checkinInfo(migrated).MigrationInProgress, name)

		require.NoError(t, remove(), name)
		info = checkinInfo(migrated)
		require.False(t, info.DEPAssignedToFleet, name)
		require.Nil(t, info.MDMMigrationDeadline, name)
		require.Nil(t, info.MDMMigrationCompleted, name)

		upsertWithDeadline(migrated, secondDeadline)
		info = checkinInfo(migrated)
		require.True(t, info.DEPAssignedToFleet, name)
		require.True(t, info.MigrationInProgress, name)
	}
}

func testGetHostDEPAssignmentsByHostIDs(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	n := t.Name()

	newHost := func(suffix string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       fmt.Sprintf("%s-%s", n, suffix),
			OsqueryHostID:  new(fmt.Sprintf("osquery-%s-%s", n, suffix)),
			NodeKey:        new(fmt.Sprintf("nodekey-%s-%s", n, suffix)),
			UUID:           fmt.Sprintf("uuid-%s-%s", n, suffix),
			Platform:       "darwin",
			HardwareSerial: fmt.Sprintf("serial-%s-%s", n, suffix),
		})
		require.NoError(t, err)
		return h
	}

	assigned := newHost("assigned")
	deleted := newHost("deleted")
	unassigned := newHost("unassigned")

	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: n, EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)

	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*assigned, *deleted}, abmToken.ID, make(map[uint]time.Time)))
	// Soft-delete one assignment so we can confirm it is excluded.
	require.NoError(t, ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{deleted.HardwareSerial}))

	// No matching host IDs returns an empty result, not an error.
	res, err := ds.GetHostDEPAssignmentsByHostIDs(ctx, []uint{unassigned.ID})
	require.NoError(t, err)
	require.Empty(t, res)

	// Only the live assignment is returned, with its token and serial populated.
	res, err = ds.GetHostDEPAssignmentsByHostIDs(ctx, []uint{assigned.ID, deleted.ID, unassigned.ID})
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.Equal(t, assigned.ID, res[0].HostID)
	require.Equal(t, assigned.HardwareSerial, res[0].HardwareSerial)
	require.NotNil(t, res[0].ABMTokenID)
	require.Equal(t, abmToken.ID, *res[0].ABMTokenID)
	require.Nil(t, res[0].DeletedAt)
}

func testIngestMDMAppleDevicesFromDEPSyncTvOSTeam(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tvOSTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "Apple TVs"})
	require.NoError(t, err)
	macOSTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "Workstations"})
	require.NoError(t, err)

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)

	depDevices := []godep.Device{
		{SerialNumber: "tvOS0_SERIAL", DeviceFamily: "AppleTV", OpType: "added"},
		{SerialNumber: "mac0_SERIAL", DeviceFamily: "Mac", OpType: "added"},
	}
	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{
		MacOS: macOSTeam,
		TvOS:  tvOSTeam,
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), n)

	// Before tvOS had its own default team, Apple TVs fell through to the macOS
	// team; they must now land in the tvOS team instead.
	tvOSHost, err := ds.HostByIdentifier(ctx, "tvOS0_SERIAL")
	require.NoError(t, err)
	require.Equal(t, "tvos", tvOSHost.Platform)
	require.NotNil(t, tvOSHost.TeamID)
	require.Equal(t, tvOSTeam.ID, *tvOSHost.TeamID)

	macHost, err := ds.HostByIdentifier(ctx, "mac0_SERIAL")
	require.NoError(t, err)
	require.NotNil(t, macHost.TeamID)
	require.Equal(t, macOSTeam.ID, *macHost.TeamID)
}

func testIngestMDMAppleDevicesFromDEPSyncIOSIPadOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Mock results incoming from depsync.Syncer
	depDevices := []godep.Device{
		{SerialNumber: "iOS0_SERIAL", DeviceFamily: "iPhone", OpType: "added"},
		{SerialNumber: "iPadOS0_SERIAL", DeviceFamily: "iPad", OpType: "added"},
		{SerialNumber: "iPod_SERIAL", DeviceFamily: "iPod", OpType: "added"},
		{SerialNumber: "tvOS0_SERIAL", DeviceFamily: "AppleTV", OpType: "added"},
		{SerialNumber: "mac0_SERIAL", DeviceFamily: "Mac", OpType: "added"},
	}

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.Equal(t, int64(5), n)

	hosts, err := ds.ListHosts(ctx, fleet.TeamFilter{
		User: &fleet.User{
			GlobalRole: new(fleet.RoleAdmin),
		},
	}, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 5)

	platformsBySerial := map[string]string{}
	for _, h := range hosts {
		platformsBySerial[h.HardwareSerial] = h.Platform
		// Apple MDM devices are only flagged for refetch once they actually
		// enroll, not while they are still DEP-pending. macOS refetches via
		// osquery instead.
		require.Equal(t, h.Platform == "darwin", h.RefetchRequested, h.HardwareSerial)
	}
	require.Equal(t, map[string]string{
		"iOS0_SERIAL":    "ios",
		"iPadOS0_SERIAL": "ipados",
		"iPod_SERIAL":    "ios",
		"tvOS0_SERIAL":   "tvos",
		"mac0_SERIAL":    "darwin",
	}, platformsBySerial)
}

func testGetDEPAssignProfileExpiredCooldowns(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host := newTestHostWithPlatform(t, ds, "macos", "macos", nil)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO host_dep_assignments (host_id, profile_uuid, hardware_serial) VALUES (?, ?, ?)`, host.ID, uuid.NewString(), host.HardwareSerial)
		return err
	})

	cooldowns, err := ds.GetDEPAssignProfileExpiredCooldowns(ctx)
	require.NoError(t, err)
	require.Empty(t, cooldowns, "no failed assign response")

	// Set failed and assigned response within the last minute
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_dep_assignments SET assign_profile_response = ?, retry_job_id = 0, response_updated_at = NOW() WHERE host_id = ?`, fleet.DEPAssignProfileResponseFailed, host.ID)
		return err
	})
	cooldowns, err = ds.GetDEPAssignProfileExpiredCooldowns(ctx)
	require.NoError(t, err)
	require.Empty(t, cooldowns, "failed but still in cooldown")

	// Set response_updated_at to be dep cooldown + 10 seconds to avoid timing issues
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_dep_assignments SET response_updated_at = DATE_SUB(NOW(), INTERVAL ? SECOND) WHERE host_id = ?`, depFailedCooldownPeriod.Seconds()+10, host.ID)
		return err
	})
	cooldowns, err = ds.GetDEPAssignProfileExpiredCooldowns(ctx)
	require.NoError(t, err)
	require.Len(t, cooldowns, 1, "failed and cooldown expired")

	// Generate 200 entries to test limit and order by
	for i := range 200 {
		h := newTestHostWithPlatform(t, ds, fmt.Sprintf("host-%d", i), "macos", nil)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_dep_assignments (host_id, profile_uuid, assign_profile_response, response_updated_at, retry_job_id, hardware_serial) VALUES (?, ?, ?, DATE_SUB(NOW(), INTERVAL ? SECOND), 0, ?)`, h.ID, uuid.NewString(), fleet.DEPAssignProfileResponseFailed, depFailedCooldownPeriod.Seconds()+10, h.HardwareSerial)
			return err
		})
	}

	cooldowns, err = ds.GetDEPAssignProfileExpiredCooldowns(ctx)
	require.NoError(t, err)
	require.Len(t, cooldowns, 1, "only expect no team ID")
	allSerials := []string{}
	for _, cd := range cooldowns {
		allSerials = append(allSerials, cd...)
	}
	require.Len(t, allSerials, apple_mdm.DEPSyncLimit, "limit process cooldowns to sync limit")
	require.LessOrEqual(t, len(allSerials), 1000, "never go above 1000 devices as per Apple's recommendations")
}

func testDEPAssignProfileThrottledRetryAfter(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(24 * time.Hour)})
	require.NoError(t, err)
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname: "throttled", OsqueryHostID: new("throttled"), NodeKey: new("throttled"),
		UUID: "throttled-uuid", HardwareSerial: "throttled-serial", Platform: "darwin",
	})
	require.NoError(t, err)
	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*host}, abmToken.ID, make(map[uint]time.Time)))

	respond := func(status fleet.DEPAssignProfileResponseStatus, retryAfterSeconds int) {
		require.NoError(t, ds.UpdateHostDEPAssignProfileResponses(ctx, &godep.ProfileResponse{
			ProfileUUID:       "profile",
			Devices:           map[string]string{host.HardwareSerial: string(status)},
			RetryAfterSeconds: retryAfterSeconds,
		}, abmToken.ID))
	}
	retryAfter := func() *time.Time {
		a, err := ds.GetHostDEPAssignment(ctx, host.ID)
		require.NoError(t, err)
		return a.ThrottledRetryAfter
	}
	// ageResponse moves the stored times back as if the response arrived d ago.
	ageResponse := func(d time.Duration) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE host_dep_assignments SET
				response_updated_at = DATE_SUB(response_updated_at, INTERVAL ? SECOND),
				throttled_retry_after = DATE_SUB(throttled_retry_after, INTERVAL ? SECOND)
				WHERE host_id = ?`, d.Seconds(), d.Seconds(), host.ID)
			return err
		})
	}
	requireCooldown := func(want bool) {
		t.Helper()
		skip, assign, err := ds.ScreenDEPAssignProfileSerialsForCooldown(ctx, []string{host.HardwareSerial})
		require.NoError(t, err)
		expired, err := ds.GetDEPAssignProfileExpiredCooldowns(ctx)
		require.NoError(t, err)
		if want {
			require.Equal(t, []string{host.HardwareSerial}, skip["org"])
			require.Empty(t, assign)
			require.Empty(t, expired)
		} else {
			require.Empty(t, skip)
			require.Equal(t, []string{host.HardwareSerial}, assign["org"])
			require.Equal(t, map[uint][]string{0: {host.HardwareSerial}}, expired)
		}
	}

	// Apple's wait shorter than the fixed cooldown is honored
	respond(fleet.DEPAssignProfileResponseThrottled, 7200)
	require.NotNil(t, retryAfter())
	require.WithinDuration(t, time.Now().Add(2*time.Hour), *retryAfter(), time.Minute)
	requireCooldown(true)
	ageResponse(2*time.Hour + time.Minute)
	requireCooldown(false)

	// and so is a wait longer than the fixed cooldown
	respond(fleet.DEPAssignProfileResponseThrottled, int((30 * time.Hour).Seconds()))
	ageResponse(depThrottledCooldownPeriod + time.Hour)
	requireCooldown(true)
	ageResponse(6 * time.Hour)
	requireCooldown(false)

	// but it's capped
	respond(fleet.DEPAssignProfileResponseThrottled, int((30 * 24 * time.Hour).Seconds()))
	require.WithinDuration(t, time.Now().Add(depThrottledMaxRetryAfter), *retryAfter(), time.Minute)

	// without Apple's wait, the fixed cooldown applies
	for _, seconds := range []int{0, -1} {
		respond(fleet.DEPAssignProfileResponseThrottled, seconds)
		require.Nil(t, retryAfter())
		requireCooldown(true)
		ageResponse(depThrottledCooldownPeriod - time.Hour)
		requireCooldown(true)
		ageResponse(time.Hour + time.Minute)
		requireCooldown(false)
	}

	// any other response clears it, even when Apple throttled other devices in the same request
	respond(fleet.DEPAssignProfileResponseThrottled, 7200)
	require.NotNil(t, retryAfter())
	respond(fleet.DEPAssignProfileResponseSuccess, 7200)
	require.Nil(t, retryAfter())
}

func testHostDEPAssignmentsDeviceFamily(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	tok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org1", EncryptedToken: []byte("token"), RenewAt: time.Now()})
	require.NoError(t, err)
	otherTok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org2", EncryptedToken: []byte("token"), RenewAt: time.Now()})
	require.NoError(t, err)

	newDEPHost := func(serial string, tokenID uint) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       serial,
			HardwareSerial: serial,
			UUID:           "uuid-" + serial,
			OsqueryHostID:  new("osquery-" + serial),
			NodeKey:        new("nodekey-" + serial),
			Platform:       "darwin",
		})
		require.NoError(t, err)
		require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, tokenID, nil))
		return h
	}
	tv := newDEPHost("tv1", tok.ID)
	mac := newDEPHost("mac1", tok.ID)
	otherTokenTV := newDEPHost("tv2", otherTok.ID)

	family := func(h *fleet.Host) *string {
		assignments, err := ds.GetHostDEPAssignmentsBySerial(ctx, h.HardwareSerial)
		require.NoError(t, err)
		require.Len(t, assignments, 1)
		byID, err := ds.GetHostDEPAssignment(ctx, h.ID)
		require.NoError(t, err)
		require.Equal(t, assignments[0].DeviceFamily, byID.DeviceFamily)
		require.Equal(t, assignments[0].DeviceFamily != nil && *assignments[0].DeviceFamily == fleet.DEPDeviceFamilyAppleTV, assignments[0].IsAppleTV())
		return assignments[0].DeviceFamily
	}
	require.Nil(t, family(tv))

	// only the token's own assignments are updated
	require.NoError(t, ds.SetHostDEPAssignmentsDeviceFamily(ctx, tok.ID, fleet.DEPDeviceFamilyAppleTV, []string{"tv1", "tv2", "unknown"}))
	require.NoError(t, ds.SetHostDEPAssignmentsDeviceFamily(ctx, tok.ID, "Mac", []string{"mac1"}))
	require.NoError(t, ds.SetHostDEPAssignmentsDeviceFamily(ctx, tok.ID, "Mac", nil))
	require.Equal(t, new(fleet.DEPDeviceFamilyAppleTV), family(tv))
	require.Equal(t, new("Mac"), family(mac))
	require.Nil(t, family(otherTokenTV))

	serials, err := ds.ListDEPSerialsWithDeviceFamily(ctx, fleet.DEPDeviceFamilyAppleTV, []string{"tv1", "tv2", "mac1", "unknown"})
	require.NoError(t, err)
	require.Equal(t, []string{"tv1"}, serials)
	serials, err = ds.ListDEPSerialsWithDeviceFamily(ctx, fleet.DEPDeviceFamilyAppleTV, nil)
	require.NoError(t, err)
	require.Empty(t, serials)

	// a later sync that re-creates the assignment keeps the device family
	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*tv}, tok.ID, nil))
	require.Equal(t, new(fleet.DEPDeviceFamilyAppleTV), family(tv))

	// a device removed from Apple Business is no longer listed
	require.NoError(t, ds.DeleteHostDEPAssignments(ctx, tok.ID, []string{"tv1"}))
	serials, err = ds.ListDEPSerialsWithDeviceFamily(ctx, fleet.DEPDeviceFamilyAppleTV, []string{"tv1"})
	require.NoError(t, err)
	require.Empty(t, serials)
}
