package mysql

// Tests for apple_mdm_profile_status.go. See that file for what belongs here.

import (
	"crypto/md5" // nolint:gosec // used only to hash for efficient comparisons
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetmdm "github.com/fleetdm/fleet/v4/server/mdm"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMDMAppleProfileStatus(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"TestAggregateMacOSSettingsStatusWithFileVault", testAggregateMacOSSettingsStatusWithFileVault},
		{"TestMDMAppleHostsProfilesStatus", testMDMAppleHostsProfilesStatus},
		{"TestMDMAppleHostsDiskEncryption", testMDMAppleHostsDiskEncryption},
		{"AggregateMacOSSettingsAllPlatforms", testAggregateMacOSSettingsAllPlatforms},
		{"AppleMDMStatusRollups", testAppleMDMStatusRollups},
		{"AppleStatusRollupReconcileBatching", testAppleStatusRollupReconcileBatching},
	}

	for _, c := range cases {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func testAggregateMacOSSettingsStatusWithFileVault(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	enableMacOSDiskEncryptionForTest(t, ds, nil)

	checkListHosts := func(status fleet.OSSettingsStatus, teamID *uint, expected []*fleet.Host) bool {
		expectedIDs := []uint{}
		for _, h := range expected {
			expectedIDs = append(expectedIDs, h.ID)
		}

		gotHosts, err := ds.ListHosts(
			ctx,
			fleet.TeamFilter{User: &fleet.User{GlobalRole: new("admin")}},
			fleet.HostListOptions{MacOSSettingsFilter: status, TeamFilter: teamID},
		)
		gotIDs := []uint{}
		for _, h := range gotHosts {
			gotIDs = append(gotIDs, h.ID)
		}

		return assert.NoError(t, err) &&
			assert.Len(t, gotHosts, len(expected)) &&
			assert.ElementsMatch(t, expectedIDs, gotIDs)
	}

	var hosts []*fleet.Host
	for i := range 10 {
		h := test.NewHost(t, ds, fmt.Sprintf("foo.local.%d", i), "1.1.1.1",
			fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now())
		hosts = append(hosts, h)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
	}

	// create somes config profiles for no team
	var noTeamCPs []*fleet.MDMAppleConfigProfile
	for i := range 10 {
		cp, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fmt.Sprintf("name%d", i), fmt.Sprintf("identifier%d", i), 0), nil)
		require.NoError(t, err)
		noTeamCPs = append(noTeamCPs, cp)
	}
	// add filevault profile for no team
	fvNoTeam, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("filevault", "com.fleetdm.fleet.mdm.filevault", 0), nil)
	require.NoError(t, err)

	// upsert all host profiles with nil status, counts all as pending
	upsertHostCPs(hosts, append(noTeamCPs, fvNoTeam), fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	res, err := ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	// upsert all but filevault to verifying
	upsertHostCPs(hosts, noTeamCPs, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // still pending because filevault not installed
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	// upsert all but filevault to verified
	upsertHostCPs(hosts, noTeamCPs, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // still pending because filevault not installed
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	// upsert filevault to pending
	upsertHostCPs(hosts, []*fleet.MDMAppleConfigProfile{fvNoTeam}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryPending, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // still pending because filevault pending
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	upsertHostCPs(hosts, []*fleet.MDMAppleConfigProfile{fvNoTeam}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // still pending because no disk encryption key
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	require.Len(t, hosts, 10)
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[0], "foo", "", nil)
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	// hosts still pending because disk encryption key decryptable is not set
	require.EqualValues(t, len(hosts)-1, res.Pending)
	require.Equal(t, uint(0), res.Failed)
	// one host is verifying because the disk is encrypted and we're verifying the key
	require.Equal(t, uint(1), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[0].ID}, false, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // still pending because disk encryption key decryptable is false
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[0].ID}, true, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-1, res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(1), res.Verifying) // hosts[0] now has filevault fully enforced but not verified
	require.Equal(t, uint(0), res.Verified)

	// upsert hosts[0] filevault to verified
	require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, hosts[0], profilesByIdentifier([]*fleet.HostMacOSProfile{{Identifier: fvNoTeam.Identifier, DisplayName: fvNoTeam.Name, InstallDate: time.Now()}})))
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-1, res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(1), res.Verified) // hosts[0] now has filevault fully enforced and verified

	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[1], "bar", "", nil)
	require.NoError(t, err)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[1].ID}, false, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-1, res.Pending) // hosts[1] still pending because disk encryption key decryptable is false
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(1), res.Verified)

	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[1].ID}, true, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-2, res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(1), res.Verifying) // hosts[1] now has filevault fully enforced
	require.Equal(t, uint(1), res.Verified)

	// check that list hosts by status matches summary
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, hosts[2:]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, hosts[1:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, hosts[0:1]))

	// create a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "test"})
	require.NoError(t, err)
	enableMacOSDiskEncryptionForTest(t, ds, &team.ID)

	// add hosts[9] to team
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{hosts[9].ID}))
	require.NoError(t, err)

	// remove profiles from hosts[9]
	upsertHostCPs(hosts[9:10], append(noTeamCPs, fvNoTeam), fleet.MDMOperationTypeRemove, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &team.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying) // remove operations aren't currently subject to verification and only pending/failed removals are counted in summary
	require.Equal(t, uint(0), res.Verified)

	// create somes config profiles for team
	var teamCPs []*fleet.MDMAppleConfigProfile
	for i := range 2 {
		cp, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fmt.Sprintf("name%d", i), fmt.Sprintf("identifier%d", i), team.ID), nil)
		require.NoError(t, err)
		teamCPs = append(teamCPs, cp)
	}
	// add filevault profile for team
	fvTeam, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fleetmdm.FleetFileVaultProfileName, mobileconfig.FleetFileVaultPayloadIdentifier, team.ID), nil)
	require.NoError(t, err)

	upsertHostCPs(hosts[9:10], append(teamCPs, fvTeam), fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &team.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(1), res.Pending) // hosts[9] is pending because it has no disk encryption key
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[9], "baz", "", nil)
	require.NoError(t, err)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[9].ID}, true, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &team.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(1), res.Verifying) // hosts[9] now has filevault fully enforced but still verifying
	require.Equal(t, uint(0), res.Verified)

	// check that list hosts by status matches summary
	require.True(t, checkListHosts(fleet.OSSettingsPending, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &team.ID, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &team.ID, []*fleet.Host{}))

	upsertHostCPs(hosts[9:10], append(teamCPs, fvTeam), fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &team.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(1), res.Verified) // hosts[9] now has filevault fully enforced and verified

	// set decryptable to false for hosts[9]
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[9].ID}, false, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &team.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(1), res.Pending) // hosts[9] is pending because it has no disk encryption key even though it was previously verified
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	// check that list hosts by status matches summary
	require.True(t, checkListHosts(fleet.OSSettingsPending, &team.ID, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &team.ID, []*fleet.Host{}))

	// set decryptable back to true for hosts[9]
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[9].ID}, true, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &team.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(1), res.Verified) // hosts[9] goes back to verified

	// check that list hosts by status matches summary
	require.True(t, checkListHosts(fleet.OSSettingsPending, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &team.ID, hosts[9:10]))
}

func testMDMAppleHostsProfilesStatus(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	checkFilterHostsByMacOSSettings := func(status fleet.OSSettingsStatus, teamID *uint, expected []*fleet.Host) bool {
		expectedIDs := []uint{}
		for _, h := range expected {
			expectedIDs = append(expectedIDs, h.ID)
		}

		// check that list hosts by macos settings status matches summary
		gotHosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: &fleet.User{GlobalRole: new("admin")}}, fleet.HostListOptions{MacOSSettingsFilter: status, TeamFilter: teamID})
		gotIDs := []uint{}
		for _, h := range gotHosts {
			gotIDs = append(gotIDs, h.ID)
		}

		return assert.NoError(t, err) && assert.Len(t, gotHosts, len(expected)) && assert.ElementsMatch(t, expectedIDs, gotIDs)
	}

	// check that list hosts by os settings status matches summary
	checkFilterHostsByOSSettings := func(status fleet.OSSettingsStatus, teamID *uint, expected []*fleet.Host) bool {
		expectedIDs := []uint{}
		for _, h := range expected {
			expectedIDs = append(expectedIDs, h.ID)
		}

		gotHosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: &fleet.User{GlobalRole: new("admin")}}, fleet.HostListOptions{OSSettingsFilter: status, TeamFilter: teamID})
		gotIDs := []uint{}
		for _, h := range gotHosts {
			gotIDs = append(gotIDs, h.ID)
		}

		return assert.NoError(t, err) && assert.Len(t, gotHosts, len(expected)) && assert.ElementsMatch(t, expectedIDs, gotIDs)
	}

	checkListHosts := func(status fleet.OSSettingsStatus, teamID *uint, expected []*fleet.Host) bool {
		return checkFilterHostsByMacOSSettings(status, teamID, expected) && checkFilterHostsByOSSettings(status, teamID, expected)
	}

	var hosts []*fleet.Host
	for i := range 10 {
		h := test.NewHost(t, ds, fmt.Sprintf("foo.local.%d", i), "1.1.1.1",
			fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now())
		hosts = append(hosts, h)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
	}

	// create somes config profiles for no team
	var noTeamCPs []*fleet.MDMAppleConfigProfile
	for i := range 10 {
		cp, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fmt.Sprintf("name%d", i), fmt.Sprintf("identifier%d", i), 0), nil)
		require.NoError(t, err)
		noTeamCPs = append(noTeamCPs, cp)
	}

	// all hosts nil status (pending install) for all profiles
	upsertHostCPs(hosts, noTeamCPs, fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	res, err := ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // each host only counts once
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, hosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, new(uint(0)), hosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, new(uint(0)), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, new(uint(0)), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, new(uint(0)), []*fleet.Host{}))

	// all hosts pending install of all profiles
	upsertHostCPs(hosts, noTeamCPs, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryPending, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // each host only counts once
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, hosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, new(uint(0)), hosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, new(uint(0)), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, new(uint(0)), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, new(uint(0)), []*fleet.Host{}))

	require.Len(t, hosts, 10)
	require.Len(t, noTeamCPs, 10)
	// hosts[0] and hosts[1] failed one profile
	upsertHostCPs(hosts[0:2], noTeamCPs[0:1], fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)
	// hosts[0] and hosts[1] have one profile pending as nil
	upsertHostCPs(hosts[0:2], noTeamCPs[3:4], fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	// hosts[0] also failed another profile
	upsertHostCPs(hosts[0:1], noTeamCPs[1:2], fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)
	// hosts[4] has all profiles reported as nil (pending)
	upsertHostCPs(hosts[4:5], noTeamCPs, fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	// hosts[5] has one profile reported as nil (pending)
	upsertHostCPs(hosts[5:6], noTeamCPs[0:1], fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil) // get summary for profiles with no team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-2, res.Pending) // two hosts are failing at least one profile (hosts[0] and hosts[1])
	require.Equal(t, uint(2), res.Failed)             // only count one failure per host (hosts[0] failed two profiles but only counts once)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, hosts[2:]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, new(uint(0)), hosts[2:]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, new(uint(0)), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, new(uint(0)), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, new(uint(0)), []*fleet.Host{}))

	// hosts[0:3] installed a third profile
	upsertHostCPs(hosts[0:3], noTeamCPs[2:3], fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil) // get summary for profiles with no team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-2, res.Pending) // no change
	require.Equal(t, uint(2), res.Failed)             // no change
	require.Equal(t, uint(0), res.Verifying)          // no change, host must apply all profiles count as latest
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, hosts[2:]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, new(uint(0)), hosts[2:]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, new(uint(0)), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, new(uint(0)), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, new(uint(0)), []*fleet.Host{}))

	// hosts[6] deletes all its profiles
	tx, err := ds.writer(ctx).BeginTxx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, ds.deleteMDMOSCustomSettingsForHost(ctx, tx, hosts[6].UUID, "darwin"))
	require.NoError(t, tx.Commit())
	pendingHosts := hosts[2:6:6]
	pendingHosts = append(pendingHosts, hosts[7:]...)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil) // get summary for profiles with no team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-3, res.Pending) // hosts[6] not reported here anymore
	require.Equal(t, uint(2), res.Failed)             // no change
	require.Equal(t, uint(0), res.Verifying)          // no change, host must apply all profiles count as latest
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, new(uint(0)), pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, new(uint(0)), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, new(uint(0)), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, new(uint(0)), []*fleet.Host{}))

	// hosts[9] installed all profiles but one is with status nil (pending)
	upsertHostCPs(hosts[9:10], noTeamCPs[:9], fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	upsertHostCPs(hosts[9:10], noTeamCPs[9:10], fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	pendingHosts = hosts[2:6:6]
	pendingHosts = append(pendingHosts, hosts[7:]...)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil) // get summary for profiles with no team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-3, res.Pending) // hosts[6] not reported here anymore, hosts[9] still pending
	require.Equal(t, uint(2), res.Failed)             // no change
	require.Equal(t, uint(0), res.Verifying)          // no change, host must apply all profiles count as latest
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, new(uint(0)), pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, new(uint(0)), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, new(uint(0)), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, new(uint(0)), []*fleet.Host{}))

	// hosts[9] installed all profiles
	upsertHostCPs(hosts[9:10], noTeamCPs, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	pendingHosts = hosts[2:6:6]
	pendingHosts = append(pendingHosts, hosts[7:9]...)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil) // get summary for profiles with no team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-4, res.Pending) // subtract hosts[6 and 9] from pending
	require.Equal(t, uint(2), res.Failed)             // no change
	require.Equal(t, uint(1), res.Verifying)          // add one host that has installed all profiles
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, new(uint(0)), pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, new(uint(0)), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, new(uint(0)), hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, new(uint(0)), []*fleet.Host{}))

	// create a team
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "rocket"})
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID) // get summary new team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)   // no profiles yet
	require.Equal(t, uint(0), res.Failed)    // no profiles yet
	require.Equal(t, uint(0), res.Verifying) // no profiles yet
	require.Equal(t, uint(0), res.Verified)  // no profiles yet
	require.True(t, checkListHosts(fleet.OSSettingsPending, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &tm.ID, []*fleet.Host{}))

	// transfer hosts[9] to new team
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm.ID, []uint{hosts[9].ID}))
	require.NoError(t, err)
	// remove all no team profiles from hosts[9]
	upsertHostCPs(hosts[9:10], noTeamCPs, fleet.MDMOperationTypeRemove, &fleet.MDMDeliveryPending, ctx, ds, t)

	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil) // get summary for profiles with no team
	require.NoError(t, err)
	require.NotNil(t, res)
	pendingHosts = hosts[2:6:6]
	pendingHosts = append(pendingHosts, hosts[7:9]...)
	require.EqualValues(t, len(hosts)-4, res.Pending) // hosts[9] is still not pending, transferred to team
	require.Equal(t, uint(2), res.Failed)             // no change
	require.Equal(t, uint(0), res.Verifying)          // hosts[9] was transferred so this is now zero
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, new(uint(0)), pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, new(uint(0)), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, new(uint(0)), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, new(uint(0)), []*fleet.Host{}))

	res, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID) // get summary for new team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(1), res.Pending) // hosts[9] is pending removal of old profiles
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, &tm.ID, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &tm.ID, []*fleet.Host{}))

	// create somes config profiles for the new team
	var teamCPs []*fleet.MDMAppleConfigProfile
	for i := range 10 {
		cp, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fmt.Sprintf("name%d", i), fmt.Sprintf("identifier%d", i), tm.ID), nil)
		require.NoError(t, err)
		teamCPs = append(teamCPs, cp)
	}

	// install all team profiles on hosts[9]
	upsertHostCPs(hosts[9:10], teamCPs, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(1), res.Pending) // hosts[9] is still pending removal of old profiles
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, &tm.ID, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &tm.ID, []*fleet.Host{}))

	// hosts[9] successfully removed old profiles
	upsertHostCPs(hosts[9:10], noTeamCPs, fleet.MDMOperationTypeRemove, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(1), res.Verifying) // hosts[9] is verifying all new profiles
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &tm.ID, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &tm.ID, []*fleet.Host{}))

	require.Len(t, teamCPs, 10)
	// verify one profile on hosts[9]
	upsertHostCPs(hosts[9:10], teamCPs[0:1], fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(1), res.Verifying) // hosts[9] is still verifying other profiles
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &tm.ID, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &tm.ID, []*fleet.Host{}))

	// verify the other profiles on hosts[9]
	upsertHostCPs(hosts[9:10], teamCPs[1:], fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(1), res.Verified) // hosts[9] is all verified
	require.True(t, checkListHosts(fleet.OSSettingsPending, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &tm.ID, hosts[9:10]))

	// confirm no changes in summary for profiles with no team
	res, err = ds.GetMDMAppleProfilesSummary(ctx, new(uint(0))) // team id zero represents no team
	require.NoError(t, err)
	require.NotNil(t, res)
	pendingHosts = hosts[2:6:6]
	pendingHosts = append(pendingHosts, hosts[7:9]...)
	require.EqualValues(t, len(hosts)-4, res.Pending) // subtract two failed hosts, one without profiles and hosts[9] transferred
	require.Equal(t, uint(2), res.Failed)             // two failed hosts
	require.Equal(t, uint(0), res.Verifying)          // hosts[9] transferred to new team so is not counted under no team
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, new(uint(0)), pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, new(uint(0)), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, new(uint(0)), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, new(uint(0)), []*fleet.Host{}))
}

func TestMDMAppleFileVaultSummary(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()
	enableMacOSDiskEncryptionForTest(t, ds, nil)

	// 10 new hosts
	var hosts []*fleet.Host
	for i := range 7 {
		h := test.NewHost(t, ds, fmt.Sprintf("foo.local.%d", i), "1.1.1.1",
			fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now())
		nanoEnrollUserDeviceAndSetHostMDMData(t, ds, h)
		hosts = append(hosts, h)
	}

	hostCountEncryptionStatus := func(status fleet.DiskEncryptionStatus, teamID *uint) int {
		gotHosts, err := ds.ListHosts(
			ctx,
			fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}},
			fleet.HostListOptions{OSSettingsDiskEncryptionFilter: status, TeamFilter: teamID},
		)
		require.NoError(t, err)
		return len(gotHosts)
	}

	// no teams tests =====
	noTeamFVProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fleetmdm.FleetFileVaultProfileName, mobileconfig.FleetFileVaultPayloadIdentifier, 0), nil)
	require.NoError(t, err)

	// verifying status
	require.Len(t, hosts, 7)
	verifyingHost := hosts[0]
	upsertHostCPs(
		[]*fleet.Host{verifyingHost},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryVerifying,
		ctx, ds, t,
	)
	oneMinuteAfterThreshold := time.Now().Add(+1 * time.Minute)
	createDiskEncryptionRecord(ctx, ds, t, verifyingHost, "key-1", true, oneMinuteAfterThreshold)

	fvProfileSummary, err := ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(0), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(0), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))

	allProfilesSummary, err := ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(0), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))

	// action required status
	requiredActionHost := hosts[1]
	upsertHostCPs(
		[]*fleet.Host{requiredActionHost},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryVerifying, ctx, ds, t,
	)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{requiredActionHost.ID}, false, oneMinuteAfterThreshold)
	require.NoError(t, err)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(1), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(0), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionActionRequired, nil))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// enforcing status
	enforcingHost := hosts[2]

	// host profile status is `pending`
	upsertHostCPs(
		[]*fleet.Host{enforcingHost},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryPending, ctx, ds, t,
	)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(1), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(1), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionActionRequired, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionEnforcing, nil))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(2), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// host profile status does not exist
	upsertHostCPs(
		[]*fleet.Host{enforcingHost},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		nil, ctx, ds, t,
	)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(1), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(1), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionActionRequired, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionEnforcing, nil))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(2), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// host profile status is verifying but decryptable key field does not exist
	upsertHostCPs(
		[]*fleet.Host{enforcingHost},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryPending, ctx, ds, t,
	)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{enforcingHost.ID}, false, oneMinuteAfterThreshold)
	require.NoError(t, err)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(1), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(1), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionActionRequired, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionEnforcing, nil))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(2), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// failed status
	failedHost := hosts[3]
	upsertHostCPs([]*fleet.Host{failedHost}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(1), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(1), fvProfileSummary.Enforcing)
	require.Equal(t, uint(1), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionActionRequired, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionEnforcing, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionFailed, nil))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(2), allProfilesSummary.Pending)
	require.Equal(t, uint(1), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// removing enforcement status
	removingEnforcementHost := hosts[4]
	upsertHostCPs([]*fleet.Host{removingEnforcementHost}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeRemove, &fleet.MDMDeliveryPending, ctx, ds, t)
	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)

	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(1), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(1), fvProfileSummary.Enforcing)
	require.Equal(t, uint(1), fvProfileSummary.Failed)
	require.Equal(t, uint(1), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionActionRequired, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionEnforcing, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionFailed, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionRemovingEnforcement, nil))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(3), allProfilesSummary.Pending)
	require.Equal(t, uint(1), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// teams filter tests =====
	verifyingTeam1Host := hosts[6]
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team-1"})
	require.NoError(t, err)
	enableMacOSDiskEncryptionForTest(t, ds, &tm.ID)
	team1FVProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fleetmdm.FleetFileVaultProfileName, mobileconfig.FleetFileVaultPayloadIdentifier, tm.ID), nil)
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm.ID, []uint{verifyingTeam1Host.ID}))
	require.NoError(t, err)

	upsertHostCPs([]*fleet.Host{verifyingTeam1Host}, []*fleet.MDMAppleConfigProfile{team1FVProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	createDiskEncryptionRecord(ctx, ds, t, verifyingTeam1Host, "key-2", true, oneMinuteAfterThreshold)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(0), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(0), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, &tm.ID))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(0), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// verified status
	upsertHostCPs(
		[]*fleet.Host{verifyingTeam1Host},
		[]*fleet.MDMAppleConfigProfile{team1FVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryVerified,
		ctx, ds, t,
	)
	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(0), fvProfileSummary.Verifying)
	require.Equal(t, uint(1), fvProfileSummary.Verified)
	require.Equal(t, uint(0), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(0), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerified, &tm.ID))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(0), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(0), allProfilesSummary.Verifying)
	require.Equal(t, uint(1), allProfilesSummary.Verified)
}

// TestMDMAppleFileVaultSummary_NullDecryptableKey is a regression test for the
// SQL aggregate gap surfaced while investigating
// https://github.com/fleetdm/fleet/issues/45369. When a host has a key row in
// host_disk_encryption_keys with decryptable=NULL (the host reported its key but
// the decryption-verifier hasn't run yet) and the FileVault profile is verifying
// or verified, PopulateOSSettingsAndMacOSSettings (server/fleet/hosts.go) classifies
// the host as Verifying. The previous subqueryFileVaultVerifying only matched the
// Verified-status case, so dashboard aggregates miscounted a Verifying-status host
// in this state.
func TestMDMAppleFileVaultSummary_NullDecryptableKey(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()
	enableMacOSDiskEncryptionForTest(t, ds, nil)

	fvProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fleetmdm.FleetFileVaultProfileName, mobileconfig.FleetFileVaultPayloadIdentifier, 0), nil)
	require.NoError(t, err)

	// Two hosts: one with profile in Verifying status, one in Verified. Both have
	// a key row with NULL decryptable. Both should be classified as Verifying.
	verifyingHost := test.NewHost(t, ds, "fv-verifying.local", "1.1.1.1", "fv-verifying-key", "fv-verifying-uuid", time.Now())
	verifiedHost := test.NewHost(t, ds, "fv-verified.local", "1.1.1.2", "fv-verified-key", "fv-verified-uuid", time.Now())
	nanoEnrollUserDeviceAndSetHostMDMData(t, ds, verifyingHost)
	nanoEnrollUserDeviceAndSetHostMDMData(t, ds, verifiedHost)

	upsertHostCPs([]*fleet.Host{verifyingHost}, []*fleet.MDMAppleConfigProfile{fvProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	upsertHostCPs([]*fleet.Host{verifiedHost}, []*fleet.MDMAppleConfigProfile{fvProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	// Key rows exist, decryptability has not been confirmed (nil → NULL).
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, verifyingHost, "key-a", "", nil)
	require.NoError(t, err)
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, verifiedHost, "key-b", "", nil)
	require.NoError(t, err)

	summary, err := ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, summary)
	assert.Equal(t, uint(2), summary.Verifying, "both hosts must count as verifying")
	assert.Equal(t, uint(0), summary.ActionRequired)
	assert.Equal(t, uint(0), summary.Verified)
	assert.Equal(t, uint(0), summary.Enforcing)
	assert.Equal(t, uint(0), summary.Failed)

	gotVerifying, err := ds.ListHosts(
		ctx,
		fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}},
		fleet.HostListOptions{OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying},
	)
	require.NoError(t, err)
	assert.Len(t, gotVerifying, 2)

	// Host-details classification agrees for both hosts.
	for _, h := range []*fleet.Host{verifyingHost, verifiedHost} {
		profs, err := ds.GetHostMDMAppleProfiles(ctx, h.UUID)
		require.NoError(t, err)
		mdmData := fleet.MDMHostData{}
		mdmData.PopulateOSSettingsAndMacOSSettings(profs, mobileconfig.FleetFileVaultPayloadIdentifier, fleet.DiskEncryptionConfig{MacOSEnabled: true, MacOSEscrowEnabled: true}, nil)
		require.NotNil(t, mdmData.MacOSSettings)
		require.NotNil(t, mdmData.MacOSSettings.DiskEncryption)
		assert.Equal(t, fleet.DiskEncryptionVerifying, *mdmData.MacOSSettings.DiskEncryption,
			"host %s details must report verifying", h.Hostname)
	}
}

func testAggregateMacOSSettingsAllPlatforms(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create macOS/iOS/iPadOS devices on "No team".
	var hosts []*fleet.Host
	for i, platform := range []string{"darwin", "ios", "ipados"} {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        fmt.Sprintf("hostname_%d", i),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   new(fmt.Sprintf("osquery-host-id_%d", i)),
			NodeKey:         new(fmt.Sprintf("node-key_%d", i)),
			UUID:            fmt.Sprintf("uuid_%d", i),
			HardwareSerial:  fmt.Sprintf("serial_%d", i),
			Platform:        platform,
		})
		require.NoError(t, err)
		nanoEnrollAndSetHostMDMData(t, ds, host, false)
		hosts = append(hosts, host)
	}

	// Create a profile for "No team".
	cp, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("foobar", "barfoo", 0), nil)
	require.NoError(t, err)

	// Upsert the profile with nil status, should be counted as pending.
	upsertHostCPs(hosts, []*fleet.MDMAppleConfigProfile{cp}, fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	res, err := ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending)
	require.EqualValues(t, 0, res.Failed)
	require.EqualValues(t, 0, res.Verifying)
	require.EqualValues(t, 0, res.Verified)
}

func testMDMAppleHostsDiskEncryption(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	enableMacOSDiskEncryptionForTest(t, ds, nil)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "test team"})
	require.NoError(t, err)
	enableMacOSDiskEncryptionForTest(t, ds, &team.ID)

	hostCountEncryptionStatus := func(status fleet.DiskEncryptionStatus, teamID *uint) int {
		gotHosts, err := ds.ListHosts(
			ctx,
			fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}},
			fleet.HostListOptions{OSSettingsDiskEncryptionFilter: status, TeamFilter: teamID},
		)
		require.NoError(t, err)
		return len(gotHosts)
	}

	hostUnenrolled := test.NewHost(t, ds, "host-unenrolled", "", "key-1", "uuid-1", time.Now())
	hostEnrolled := test.NewHost(t, ds, "host-enrolled", "", "key-2", "uuid-2", time.Now())
	nanoEnrollUserDeviceAndSetHostMDMData(t, ds, hostEnrolled)

	FVProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fleetmdm.FleetFileVaultProfileName, mobileconfig.FleetFileVaultPayloadIdentifier, team.ID), nil)
	require.NoError(t, err)

	upsertHostCPs(
		[]*fleet.Host{hostUnenrolled},
		[]*fleet.MDMAppleConfigProfile{FVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryVerifying,
		ctx, ds, t,
	)
	oneMinuteAfterThreshold := time.Now().Add(+1 * time.Minute)
	createDiskEncryptionRecord(ctx, ds, t, hostUnenrolled, "key-1", true, oneMinuteAfterThreshold)

	fvProfileSummary, err := ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(0), fvProfileSummary.Verifying)
	require.Equal(t, 0, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))

	upsertHostCPs(
		[]*fleet.Host{hostEnrolled},
		[]*fleet.MDMAppleConfigProfile{FVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryVerifying,
		ctx, ds, t,
	)
	oneMinuteAfterThreshold = time.Now().Add(+1 * time.Minute)
	createDiskEncryptionRecord(ctx, ds, t, hostEnrolled, "key-2", true, oneMinuteAfterThreshold)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))

	upsertHostCPs(
		[]*fleet.Host{hostEnrolled},
		[]*fleet.MDMAppleConfigProfile{FVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryPending,
		ctx, ds, t,
	)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Enforcing)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionEnforcing, nil))
}

// Matrix over the four enforce/escrow combinations: FileVault summary, OS
// settings aggregate, host-list filters (new and legacy params) and per-host
// derivation must agree.
func TestMDMAppleFileVaultSummaryPerPlatformSettings(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	setGlobalMacOSSettings := func(enforce, escrow bool) {
		ac, err := ds.AppConfig(ctx)
		require.NoError(t, err)
		ac.MDM.MacOSSettings.EnableDiskEncryption = optjson.SetBool(enforce)
		ac.MDM.MacOSSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(escrow)
		require.NoError(t, ds.SaveAppConfig(ctx, ac))
	}

	fvProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fleetmdm.FleetFileVaultProfileName, mobileconfig.FleetFileVaultPayloadIdentifier, 0), nil)
	require.NoError(t, err)

	setProfile := func(h *fleet.Host, op fleet.MDMOperationType, status fleet.MDMDeliveryStatus) {
		upsertHostCPs([]*fleet.Host{h}, []*fleet.MDMAppleConfigProfile{fvProfile}, op, &status, ctx, ds, t)
	}
	// nil decryptable: key stored, not yet checked by the cron
	setKey := func(h *fleet.Host, decryptable *bool) {
		_, err := ds.SetOrUpdateHostDiskEncryptionKey(ctx, h, "key-"+h.UUID, "", nil)
		require.NoError(t, err)
		if decryptable != nil {
			require.NoError(t, ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{h.ID}, *decryptable, time.Now().Add(time.Minute)))
		}
	}
	setDisk := func(h *fleet.Host, encrypted bool) {
		require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, h.ID, encrypted, nil))
	}

	hosts := make([]*fleet.Host, 13)
	for i := range hosts {
		h := test.NewHost(t, ds, fmt.Sprintf("host-%d", i), "1.1.1.1", fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now())
		nanoEnrollUserDeviceAndSetHostMDMData(t, ds, h)
		hosts[i] = h
	}

	// host states: profile × key (none / undecryptable / unknown / decryptable) × disk (unknown / unencrypted / encrypted)
	setProfile(hosts[0], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryPending)
	setProfile(hosts[1], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying) // no key, disk unknown
	setProfile(hosts[2], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	setKey(hosts[2], nil) // key unknown, disk unknown
	setProfile(hosts[3], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	setKey(hosts[3], new(true))
	setDisk(hosts[3], false)
	setProfile(hosts[4], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
	setKey(hosts[4], new(true))
	setDisk(hosts[4], true)
	setProfile(hosts[5], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
	setKey(hosts[5], new(false))
	setDisk(hosts[5], true)
	setProfile(hosts[6], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified) // no key
	setDisk(hosts[6], false)
	setProfile(hosts[7], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
	setKey(hosts[7], nil)
	setDisk(hosts[7], true)
	setProfile(hosts[8], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryFailed)
	setProfile(hosts[9], fleet.MDMOperationTypeRemove, fleet.MDMDeliveryPending)
	setProfile(hosts[10], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	setKey(hosts[10], new(true))
	setDisk(hosts[10], true)
	setProfile(hosts[11], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
	setKey(hosts[11], new(false)) // disk unknown
	// hosts[12] has no FileVault profile and is never counted

	ids := func(idx ...int) []uint {
		out := make([]uint, 0, len(idx))
		for _, i := range idx {
			out = append(out, hosts[i].ID)
		}
		return out
	}
	type expected map[fleet.DiskEncryptionStatus][]uint
	keyBased := expected{
		fleet.DiskEncryptionEnforcing:           ids(0),
		fleet.DiskEncryptionVerifying:           ids(2, 3, 7, 10),
		fleet.DiskEncryptionVerified:            ids(4),
		fleet.DiskEncryptionActionRequired:      ids(1, 5, 6, 11),
		fleet.DiskEncryptionFailed:              ids(8),
		fleet.DiskEncryptionRemovingEnforcement: ids(9),
	}
	diskBased := expected{
		fleet.DiskEncryptionEnforcing:           ids(0),
		fleet.DiskEncryptionVerifying:           ids(1, 2, 10, 11),
		fleet.DiskEncryptionVerified:            ids(4, 5, 7),
		fleet.DiskEncryptionActionRequired:      ids(3, 6),
		fleet.DiskEncryptionFailed:              ids(8),
		fleet.DiskEncryptionRemovingEnforcement: ids(9),
	}
	// with both settings off the fleet delivers no FileVault profile, so every
	// delivered one is awaiting removal whatever the key or disk say
	fileVaultOff := expected{
		fleet.DiskEncryptionEnforcing:           ids(0),
		fleet.DiskEncryptionVerifying:           ids(),
		fleet.DiskEncryptionVerified:            ids(),
		fleet.DiskEncryptionActionRequired:      ids(),
		fleet.DiskEncryptionFailed:              ids(8),
		fleet.DiskEncryptionRemovingEnforcement: ids(1, 2, 3, 4, 5, 6, 7, 9, 10, 11),
	}
	// OS settings aggregate: enforcing, action required and removing enforcement
	// all report as pending.
	osSettingsStatus := map[fleet.DiskEncryptionStatus]fleet.OSSettingsStatus{
		fleet.DiskEncryptionEnforcing:           fleet.OSSettingsPending,
		fleet.DiskEncryptionActionRequired:      fleet.OSSettingsPending,
		fleet.DiskEncryptionRemovingEnforcement: fleet.OSSettingsPending,
		fleet.DiskEncryptionVerifying:           fleet.OSSettingsVerifying,
		fleet.DiskEncryptionVerified:            fleet.OSSettingsVerified,
		fleet.DiskEncryptionFailed:              fleet.OSSettingsFailed,
	}

	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}
	listIDs := func(opt fleet.HostListOptions) []uint {
		got, err := ds.ListHosts(ctx, adminFilter, opt)
		require.NoError(t, err)
		out := make([]uint, 0, len(got))
		for _, h := range got {
			out = append(out, h.ID)
		}
		return out
	}

	checkMatrix := func(t *testing.T, teamID *uint, cfg fleet.DiskEncryptionConfig, exp expected) {
		count := func(s fleet.DiskEncryptionStatus) uint { return uint(len(exp[s])) }

		fvSummary, err := ds.GetMDMAppleFileVaultSummary(ctx, teamID)
		require.NoError(t, err)
		require.Equal(t, &fleet.MDMAppleFileVaultSummary{
			Verified:            count(fleet.DiskEncryptionVerified),
			Verifying:           count(fleet.DiskEncryptionVerifying),
			ActionRequired:      count(fleet.DiskEncryptionActionRequired),
			Enforcing:           count(fleet.DiskEncryptionEnforcing),
			Failed:              count(fleet.DiskEncryptionFailed),
			RemovingEnforcement: count(fleet.DiskEncryptionRemovingEnforcement),
		}, fvSummary)

		wantOSSettings := map[fleet.OSSettingsStatus][]uint{}
		for status, hostIDs := range exp {
			wantOSSettings[osSettingsStatus[status]] = append(wantOSSettings[osSettingsStatus[status]], hostIDs...)
		}
		profSummary, err := ds.GetMDMAppleProfilesSummary(ctx, teamID)
		require.NoError(t, err)
		require.Equal(t, &fleet.MDMProfilesSummary{
			Pending:   uint(len(wantOSSettings[fleet.OSSettingsPending])),
			Verifying: uint(len(wantOSSettings[fleet.OSSettingsVerifying])),
			Verified:  uint(len(wantOSSettings[fleet.OSSettingsVerified])),
			Failed:    uint(len(wantOSSettings[fleet.OSSettingsFailed])),
		}, profSummary)

		for status, hostIDs := range exp {
			require.ElementsMatch(t, hostIDs, listIDs(fleet.HostListOptions{OSSettingsDiskEncryptionFilter: status, TeamFilter: teamID}), "os_settings_disk_encryption=%s", status)
			require.ElementsMatch(t, hostIDs, listIDs(fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: status, TeamFilter: teamID}), "macos_settings.disk_encryption=%s", status)
		}
		for status, hostIDs := range wantOSSettings {
			require.ElementsMatch(t, hostIDs, listIDs(fleet.HostListOptions{OSSettingsFilter: status, TeamFilter: teamID}), "os_settings=%s", status)
			require.ElementsMatch(t, hostIDs, listIDs(fleet.HostListOptions{MacOSSettingsFilter: status, TeamFilter: teamID}), "macos_settings=%s", status)
		}

		for status, hostIDs := range exp {
			for _, id := range hostIDs {
				h, err := ds.Host(ctx, id)
				require.NoError(t, err)
				profs, err := ds.GetHostMDMAppleProfiles(ctx, h.UUID)
				require.NoError(t, err)
				h.MDM.PopulateOSSettingsAndMacOSSettings(profs, mobileconfig.FleetFileVaultPayloadIdentifier, cfg, h.DiskEncryptionEnabled)
				require.NotNil(t, h.MDM.MacOSSettings.DiskEncryption, "host %d", id)
				require.Equal(t, status, *h.MDM.MacOSSettings.DiskEncryption, "host %d", id)
			}
		}
	}

	for _, combo := range []struct {
		name            string
		enforce, escrow bool
		exp             expected
	}{
		{"enforce on, escrow on", true, true, keyBased},
		{"enforce off, escrow on", false, true, keyBased},
		{"enforce off, escrow off", false, false, fileVaultOff},
		{"enforce on, escrow off", true, false, diskBased},
	} {
		t.Run(combo.name, func(t *testing.T) {
			setGlobalMacOSSettings(combo.enforce, combo.escrow)
			checkMatrix(t, nil, fleet.DiskEncryptionConfig{MacOSEnabled: combo.enforce, MacOSEscrowEnabled: combo.escrow}, combo.exp)
		})
	}

	t.Run("fleet-level settings override the global ones", func(t *testing.T) {
		setGlobalMacOSSettings(true, true)
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "enforce-only", Config: fleet.TeamConfig{MDM: fleet.TeamMDM{MacOSSettings: fleet.MacOSSettings{
			EnableDiskEncryption:          optjson.SetBool(true),
			EnableEscrowDiskEncryptionKey: optjson.SetBool(false),
		}}}})
		require.NoError(t, err)
		// host 5 (verified profile, undecryptable key, encrypted disk) is action
		// required key-based, verified enforce-only
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, ids(5))))

		teamEnforceOnly := fleet.DiskEncryptionConfig{MacOSEnabled: true}
		checkMatrix(t, &team.ID, teamEnforceOnly, expected{fleet.DiskEncryptionVerified: ids(5)})
		noTeamKeyBased := expected{}
		maps.Copy(noTeamKeyBased, keyBased)
		noTeamKeyBased[fleet.DiskEncryptionActionRequired] = ids(1, 6, 11)
		checkMatrix(t, nil, fleet.DiskEncryptionConfig{MacOSEnabled: true, MacOSEscrowEnabled: true}, noTeamKeyBased)

		team.Config.MDM.MacOSSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(true)
		_, err = ds.SaveTeam(ctx, team)
		require.NoError(t, err)
		checkMatrix(t, &team.ID, fleet.DiskEncryptionConfig{MacOSEnabled: true, MacOSEscrowEnabled: true}, expected{fleet.DiskEncryptionActionRequired: ids(5)})
	})
}

type appleStatusRollupRow struct {
	Status    string `db:"status"`
	FileVault string `db:"filevault_status"`
}

// readAppleStatusRollups returns the host_mdm_apple_profiles_status and host_mdm_apple_declarations_status rows keyed by host
// UUID, read directly from the tables (no reconcile).
func readAppleStatusRollups(t *testing.T, ds *Datastore) (profiles map[string]appleStatusRollupRow, decls map[string]string) {
	profiles, decls = map[string]appleStatusRollupRow{}, map[string]string{}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		var profRows []struct {
			HostUUID string `db:"host_uuid"`
			appleStatusRollupRow
		}
		if err := sqlx.SelectContext(t.Context(), q, &profRows,
			`SELECT host_uuid, status, filevault_status FROM host_mdm_apple_profiles_status`); err != nil {
			return err
		}
		for _, r := range profRows {
			profiles[r.HostUUID] = r.appleStatusRollupRow
		}
		var declRows []struct {
			HostUUID string `db:"host_uuid"`
			Status   string `db:"status"`
		}
		if err := sqlx.SelectContext(t.Context(), q, &declRows,
			`SELECT host_uuid, status FROM host_mdm_apple_declarations_status`); err != nil {
			return err
		}
		for _, r := range declRows {
			decls[r.HostUUID] = r.Status
		}
		return nil
	})
	return profiles, decls
}

// testAppleMDMStatusRollups verifies that the per-host Apple profile and declaration status rollups are maintained
// INCREMENTALLY by the real write paths, with no reconcile.
func testAppleMDMStatusRollups(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	ds.testSynchronousAppleRollupDispatch = true
	t.Cleanup(func() { ds.testSynchronousAppleRollupDispatch = false })

	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	setAppConfigDiskEncryptionForTest(ac, false)
	require.NoError(t, ds.SaveAppConfig(ctx, ac))

	newEnrolledMacHost := func(t *testing.T, name string) *fleet.Host {
		h := newTestHostWithPlatform(t, ds, name, "darwin", nil)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
		return h
	}
	profileStatus := func(t *testing.T, hostUUID string) (appleStatusRollupRow, bool) {
		profs, _ := readAppleStatusRollups(t, ds)
		r, ok := profs[hostUUID]
		return r, ok
	}
	declStatus := func(t *testing.T, hostUUID string) (string, bool) {
		_, decls := readAppleStatusRollups(t, ds)
		s, ok := decls[hostUUID]
		return s, ok
	}
	requireProfileStatus := func(t *testing.T, hostUUID string, status, filevault fleet.MDMDeliveryStatus) {
		t.Helper()
		got, ok := profileStatus(t, hostUUID)
		require.True(t, ok, "missing profiles rollup row")
		require.Equal(t, appleStatusRollupRow{Status: string(status), FileVault: string(filevault)}, got)
	}
	requireDeclStatus := func(t *testing.T, hostUUID string, status fleet.MDMDeliveryStatus) {
		t.Helper()
		got, ok := declStatus(t, hostUUID)
		require.True(t, ok, "missing declarations rollup row")
		require.Equal(t, string(status), got)
	}
	assertSummary := func(t *testing.T, expected fleet.MDMProfilesSummary) {
		t.Helper()
		ps, err := ds.GetMDMAppleProfilesSummary(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, expected, *ps)
	}
	newProfile := func(t *testing.T, name string) *fleet.MDMAppleConfigProfile {
		p, err := ds.NewMDMAppleConfigProfile(ctx, *configProfileForTest(t, name, "com.test."+name, uuid.NewString()), nil)
		require.NoError(t, err)
		return p
	}
	ack := func(t *testing.T, h *fleet.Host, p *fleet.MDMAppleConfigProfile, op fleet.MDMOperationType, status fleet.MDMDeliveryStatus) {
		// upsertHostCPs stores an empty command_uuid, which is what the ack matches on.
		require.NoError(t, ds.UpdateOrDeleteHostMDMAppleProfile(ctx, &fleet.HostMDMAppleProfile{
			HostUUID: h.UUID, ProfileUUID: p.ProfileUUID, OperationType: op, Status: &status,
		}))
	}

	hostA := newEnrolledMacHost(t, "rollup-a")
	hostB := newEnrolledMacHost(t, "rollup-b")
	p1 := newProfile(t, "p1")
	p2 := newProfile(t, "p2")
	const none = fleet.MDMDeliveryStatus("")

	// 1) BulkUpsertMDMAppleHostProfiles: hostA pending, hostB verified.
	upsertHostCPs([]*fleet.Host{hostA}, []*fleet.MDMAppleConfigProfile{p1}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryPending, ctx, ds, t)
	upsertHostCPs([]*fleet.Host{hostB}, []*fleet.MDMAppleConfigProfile{p1}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	requireProfileStatus(t, hostA.UUID, fleet.MDMDeliveryPending, none)
	requireProfileStatus(t, hostB.UUID, fleet.MDMDeliveryVerified, none)
	assertSummary(t, fleet.MDMProfilesSummary{Pending: 1, Verified: 1})

	// 2) Device ack (UpdateOrDeleteHostMDMAppleProfile) moves hostA to verifying.
	ack(t, hostA, p1, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	requireProfileStatus(t, hostA.UUID, fleet.MDMDeliveryVerifying, none)
	assertSummary(t, fleet.MDMProfilesSummary{Verifying: 1, Verified: 1})

	// 3) The FileVault profile lands in its own bucket and leaves the other-profiles bucket alone.
	fv := &fleet.MDMAppleConfigProfile{ProfileUUID: "a" + uuid.NewString(), Identifier: mobileconfig.FleetFileVaultPayloadIdentifier, Name: "FileVault"}
	upsertHostCPs([]*fleet.Host{hostB}, []*fleet.MDMAppleConfigProfile{fv}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)
	requireProfileStatus(t, hostB.UUID, fleet.MDMDeliveryVerified, fleet.MDMDeliveryFailed)

	// 4) Single resend (ResendHostMDMProfile) sets status NULL, which counts as pending.
	require.NoError(t, ds.ResendHostMDMProfile(ctx, hostB.UUID, p1.ProfileUUID))
	requireProfileStatus(t, hostB.UUID, fleet.MDMDeliveryPending, fleet.MDMDeliveryFailed)

	// 5) Batch resend (BatchResendMDMProfileToHosts, async dispatch): both hosts' failed p2 goes back to pending.
	upsertHostCPs([]*fleet.Host{hostA, hostB}, []*fleet.MDMAppleConfigProfile{p2}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)
	requireProfileStatus(t, hostA.UUID, fleet.MDMDeliveryFailed, none)
	resent, err := ds.BatchResendMDMProfileToHosts(ctx, p2.ProfileUUID, fleet.BatchResendMDMProfileFilters{ProfileStatus: fleet.MDMDeliveryFailed})
	require.NoError(t, err)
	require.EqualValues(t, 2, resent)
	requireProfileStatus(t, hostA.UUID, fleet.MDMDeliveryPending, none)
	requireProfileStatus(t, hostB.UUID, fleet.MDMDeliveryPending, fleet.MDMDeliveryFailed)

	// 6) Deleting p2 (DeleteMDMAppleConfigProfile, async dispatch) drops its unsent rows: hostA recomputes back to verifying.
	require.NoError(t, ds.DeleteMDMAppleConfigProfile(ctx, p2.ProfileUUID))
	requireProfileStatus(t, hostA.UUID, fleet.MDMDeliveryVerifying, none)

	// 7) Queued removal (QueueHostMDMAppleProfileRemoval) is pending; acking it deletes hostA's last row and its rollup row.
	require.NoError(t, ds.QueueHostMDMAppleProfileRemoval(ctx, hostA.UUID, p1.ProfileUUID))
	requireProfileStatus(t, hostA.UUID, fleet.MDMDeliveryPending, none)
	ack(t, hostA, p1, fleet.MDMOperationTypeRemove, fleet.MDMDeliveryVerified)
	_, ok := profileStatus(t, hostA.UUID)
	require.False(t, ok, "profiles rollup row should be removed with the host's last profile")

	// 8) Declarations (BulkUpsertMDMAppleHostDeclarations); the reserved OS updates declaration is excluded.
	decl, err := ds.NewMDMAppleDeclaration(ctx, declForTest("D1", "D1", "foo"), nil)
	require.NoError(t, err)
	declRow := func(h *fleet.Host, declUUID, name string, status fleet.MDMDeliveryStatus) *fleet.MDMAppleHostDeclaration {
		sum := md5.Sum([]byte(declUUID)) // nolint:gosec // test token only
		return &fleet.MDMAppleHostDeclaration{
			HostUUID: h.UUID, DeclarationUUID: declUUID, Name: name, Identifier: "id-" + name,
			Status: &status, OperationType: fleet.MDMOperationTypeInstall, Token: string(sum[:]),
		}
	}
	require.NoError(t, ds.BulkUpsertMDMAppleHostDeclarations(ctx, []*fleet.MDMAppleHostDeclaration{
		declRow(hostA, decl.DeclarationUUID, decl.Name, fleet.MDMDeliveryVerified),
		declRow(hostB, decl.DeclarationUUID, decl.Name, fleet.MDMDeliveryPending),
		declRow(hostB, "d"+uuid.NewString(), fleetmdm.FleetMacOSUpdatesProfileName, fleet.MDMDeliveryFailed),
	}))
	requireDeclStatus(t, hostA.UUID, fleet.MDMDeliveryVerified)
	requireDeclStatus(t, hostB.UUID, fleet.MDMDeliveryPending)

	// 9) SetHostMDMAppleDeclarationStatus and the declaration resend path.
	require.NoError(t, ds.SetHostMDMAppleDeclarationStatus(ctx, hostB.UUID, decl.DeclarationUUID, &fleet.MDMDeliveryVerified, "", nil))
	requireDeclStatus(t, hostB.UUID, fleet.MDMDeliveryVerified)
	require.NoError(t, ds.ResendHostMDMProfile(ctx, hostB.UUID, decl.DeclarationUUID))
	requireDeclStatus(t, hostB.UUID, fleet.MDMDeliveryPending)

	// 10) Deleting the declaration (DeleteMDMAppleDeclaration, async dispatch): hostA's verified row flips to a pending remove;
	// hostB's unsent (NULL) row is updated too, and the reserved declaration still doesn't count.
	require.NoError(t, ds.DeleteMDMAppleDeclaration(ctx, decl.DeclarationUUID))
	requireDeclStatus(t, hostA.UUID, fleet.MDMDeliveryPending)

	// 11) MDMTurnOff and DeleteHost remove both rollup rows.
	_, _, err = ds.MDMTurnOff(ctx, hostA.UUID)
	require.NoError(t, err)
	require.NoError(t, ds.DeleteHost(ctx, hostB.ID))
	profs, decls := readAppleStatusRollups(t, ds)
	for _, h := range []*fleet.Host{hostA, hostB} {
		require.NotContains(t, profs, h.UUID)
		require.NotContains(t, decls, h.UUID)
	}

	// 12) A reconcile over the incrementally maintained state changes nothing.
	hostC := newEnrolledMacHost(t, "rollup-c")
	upsertHostCPs([]*fleet.Host{hostC}, []*fleet.MDMAppleConfigProfile{p1}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)
	profsBefore, declsBefore := readAppleStatusRollups(t, ds)
	require.NoError(t, ds.ReconcileAppleMDMStatusRollups(ctx))
	profsAfter, declsAfter := readAppleStatusRollups(t, ds)
	require.Equal(t, profsBefore, profsAfter)
	require.Equal(t, declsBefore, declsAfter)

	// 13) The production async dispatch (goroutine, detached context) converges on its own.
	ds.testSynchronousAppleRollupDispatch = false
	resent, err = ds.BatchResendMDMProfileToHosts(ctx, p1.ProfileUUID, fleet.BatchResendMDMProfileFilters{ProfileStatus: fleet.MDMDeliveryFailed})
	require.NoError(t, err)
	require.EqualValues(t, 1, resent)
	require.Eventually(t, func() bool {
		r, ok := profileStatus(t, hostC.UUID)
		return ok && r.Status == string(fleet.MDMDeliveryPending)
	}, 10*time.Second, 100*time.Millisecond, "async rollup dispatch should converge without a reconcile")
}

// testAppleStatusRollupReconcileBatching verifies that ReconcileAppleMDMStatusRollups pages correctly: with a page size smaller
// than the host count, every host resolves to the right bucket and every orphan rollup row is removed.
func testAppleStatusRollupReconcileBatching(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	ds.testAppleStatusRollupReconcileBatchSize = 2
	t.Cleanup(func() { ds.testAppleStatusRollupReconcileBatchSize = 0 })

	// Seed source rows directly, bypassing the write paths that maintain the rollups.
	insertProfile := func(hostUUID, identifier string, status *fleet.MDMDeliveryStatus) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
				INSERT INTO host_mdm_apple_profiles
					(host_uuid, profile_uuid, profile_identifier, command_uuid, checksum, operation_type, status)
				VALUES (?, ?, ?, ?, UNHEX(MD5(?)), 'install', ?)`,
				hostUUID, "a"+identifier, identifier, "cmd-"+hostUUID+identifier, identifier, status)
			return err
		})
	}
	insertDecl := func(hostUUID string, status *fleet.MDMDeliveryStatus) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
				INSERT INTO host_mdm_apple_declarations
					(host_uuid, declaration_uuid, declaration_identifier, declaration_name, token, operation_type, status)
				VALUES (?, 'd1', 'id-d1', 'D1', UNHEX(MD5(?)), 'install', ?)`,
				hostUUID, hostUUID, status)
			return err
		})
	}
	fv := mobileconfig.FleetFileVaultPayloadIdentifier
	insertProfile("batch-host-a", "com.a", new(fleet.MDMDeliveryFailed))
	insertProfile("batch-host-b", "com.a", nil)
	insertProfile("batch-host-c", "com.a", new(fleet.MDMDeliveryVerifying))
	insertProfile("batch-host-c", fv, new(fleet.MDMDeliveryVerified))
	insertProfile("batch-host-d", "com.a", new(fleet.MDMDeliveryVerified))
	insertProfile("batch-host-e", fv, new(fleet.MDMDeliveryPending))
	insertDecl("batch-host-a", new(fleet.MDMDeliveryVerified))
	insertDecl("batch-host-b", new(fleet.MDMDeliveryFailed))
	insertDecl("batch-host-c", nil)

	// Seed orphan rollup rows: hosts with a rollup row but no source rows.
	for _, orphan := range []string{"batch-orphan-a", "batch-orphan-b", "batch-orphan-c"} {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx, `INSERT INTO host_mdm_apple_profiles_status (host_uuid, status) VALUES (?, 'verified')`, orphan); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_apple_declarations_status (host_uuid, status) VALUES (?, 'verified')`, orphan)
			return err
		})
	}

	require.NoError(t, ds.ReconcileAppleMDMStatusRollups(ctx))
	profs, decls := readAppleStatusRollups(t, ds)
	require.Equal(t, map[string]appleStatusRollupRow{
		"batch-host-a": {Status: "failed"},
		"batch-host-b": {Status: "pending"},
		"batch-host-c": {Status: "verifying", FileVault: "verified"},
		"batch-host-d": {Status: "verified"},
		"batch-host-e": {FileVault: "pending"},
	}, profs)
	require.Equal(t, map[string]string{
		"batch-host-a": "verified",
		"batch-host-b": "failed",
		"batch-host-c": "pending",
	}, decls)
}
