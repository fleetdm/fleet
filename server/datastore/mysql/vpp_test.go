package mysql

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push"
	nanomdm_mysql "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/storage/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVPP(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"VPPInstallPushesViaDirectActivation", testVPPInstallPushesViaDirectActivation},
		{"SetTeamVPPApps", testSetTeamVPPApps},
		{"SetTeamVPPAppsKeepsExistingToken", testSetTeamVPPAppsKeepsExistingToken},
		{"SetTeamVPPAppsWithLabels", testSetTeamVPPAppsWithLabels},
		{"VPPAppMetadata", testVPPAppMetadata},
		{"VPPAppStatus", testVPPAppStatus},
		{"VPPApps", testVPPApps},
		{"GetVPPAppByTeamAndTitleID", testGetVPPAppByTeamAndTitleID},
		{"VPPTokensCRUD", testVPPTokensCRUD},
		{"VPPTokenAppTeamAssociations", testVPPTokenAppTeamAssociations},
		{"VPPTokenReassignTeamsToAllTeams", testVPPTokenReassignTeamsToAllTeams},
		{"GetOrInsertSoftwareTitleForVPPApp", testGetOrInsertSoftwareTitleForVPPApp},
		{"GetOrInsertSoftwareTitleForVPPAppMatchesPlatformSource", testGetOrInsertSoftwareTitleForVPPAppMatchesPlatformSource},
		{"DeleteVPPAssignedToPolicy", testDeleteVPPAssignedToPolicy},
		{"TestVPPTokenTeamAssignment", testVPPTokenTeamAssignment},
		{"TestGetAllVPPApps", testGetAllVPPApps},
		{"TestGetUnverifiedVPPInstallsForHost", testGetUnverifiedVPPInstallsForHost},
		{"SoftwareTitleDisplayName", testSoftwareTitleDisplayNameVPP},
		{"AndroidVPPAppStatus", testAndroidVPPAppStatus},
		{"AndroidVPPLatestFailedInstall", testAndroidVPPLatestFailedInstall},
		{"GetVPPAppInstallStatusByCommandUUID", testGetVPPAppInstallStatusByCommandUUID},
		{"AndroidAppConfigs", testAndroidAppConfigs},
		{"VPPAppConfigCRUDFlow", testVPPAppConfigCRUDFlow},
		{"VPPAppConfigHasChanged", testHasVPPAppConfigurationChanged},
		{"VPPAppConfigDeletedOnTeamDelete", testVPPAppConfigDeletedOnTeamDelete},
		{"VPPInstallEnqueuesConfigurationDict", testVPPInstallEnqueuesConfigurationDict},
		{"VPPInstallOmitsConfigurationOnMacOS", testVPPInstallOmitsConfigurationOnMacOS},
		{"VPPInstallEnrollmentChannelRouting", testVPPInstallEnrollmentChannelRouting},
		{"VPPInstallPushesAfterCommit", testVPPInstallPushesAfterCommit},
		{"VPPInstallQueueRowNotBackdated", testVPPInstallQueueRowNotBackdated},
		{"MapAdamIDsPendingInstallVerification", testMapAdamIDsPendingInstallVerification},
		{"MapAdamIDsRecentInstalls", testMapAdamIDsRecentInstalls},
		{"MapAdamIDsRecentlyVerifiedInstalls", testMapAdamIDsRecentlyVerifiedInstalls},
		{"MapAdamIDsQueuedInstalls", testMapAdamIDsQueuedInstalls},
		{"VPPInstallLookupsOnStuckQueue", testVPPInstallLookupsOnStuckQueue},
		{"GetHostVPPInstallByCommandUUID", testGetHostVPPInstallByCommandUUID},
		{"RetryVPPInstallForHost", testRetryVPPAppInstallForHost},
		{"RetryVPPInstallMovesSetupExperienceStep", testRetryVPPInstallMovesSetupExperienceStep},
		{"VPPClientUsers", testVPPClientUsers},
		{"BackfillVPPAppCountriesLowestIDWins", testBackfillVPPAppCountriesLowestIDWins},
		{"GetVPPTokenOwningAppInCountrySkipsExpired", testGetVPPTokenOwningAppInCountrySkipsExpired},
		{"SummaryUpcomingPerHostNoDropout", testVPPSummaryUpcomingPerHostNoDropout},
		{"AndroidAppsInScopeHostVitalsExcludeAnyLabel", testAndroidAppsInScopeHostVitalsExcludeAnyLabel},
		{"ListAndroidAppsInScopeForHosts", testListAndroidAppsInScopeForHosts},
		{"VPPInstallLinksAppStoreAppInstance", testVPPInstallLinksAppStoreAppInstance},
		{"VPPInstallRecordsToken", testVPPInstallRecordsToken},
		{"VPPTokenChoice", testVPPTokenChoice},
		{"VPPInstallStatusOfMovedHosts", testVPPInstallStatusOfMovedHosts},
		{"TwoAppStoreAppInstancesInOneFleet", testTwoAppStoreAppInstancesInOneFleet},
		{"AppStoreAppVersionsStatusCountsOneVersionPerStatus", testAppStoreAppVersionsStatusCountsOneVersionPerStatus},
		{"AppStoreAppVersionsStatusCountsAfterVersionDelete", testAppStoreAppVersionsStatusCountsAfterVersionDelete},
		{"AppStoreAppVersionsEditAndDelete", testAppStoreAppVersionsEditAndDelete},
		{"AppStoreAppVersionEditOfDeletedVersion", testAppStoreAppVersionEditOfDeletedVersion},
		{"SetTeamVPPAppVersions", testSetTeamVPPAppVersions},
		{"ListHostSoftwareAppStoreAppHostVersion", testListHostSoftwareAppStoreAppHostVersion},
		{"AppStoreAppConfigurationResendHosts", testAppStoreAppConfigurationResendHosts},
		{"PastActivityVPPInstallDisplayNameHonorsPlatform", testPastActivityVPPInstallDisplayNameHonorsPlatform},
		{"MicrosoftStoreAppVersionScripts", testMicrosoftStoreAppVersionScripts},
		{"MicrosoftStoreAppTitle", testMicrosoftStoreAppTitle},
		{"MicrosoftStoreAppConflicts", testMicrosoftStoreAppConflicts},
		{"AppStoreAppScriptsOnlyOnWindows", testAppStoreAppScriptsOnlyOnWindows},
		{"SetTeamVPPAppsMicrosoftStore", testSetTeamVPPAppsMicrosoftStore},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Helper()
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func testVPPAppMetadata(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// create teams
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 1"})
	require.NoError(t, err)
	require.NotNil(t, team1)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 2"})
	require.NoError(t, err)
	require.NotNil(t, team2)

	vppTok := test.CreateInsertGlobalVPPToken(t, ds)
	require.NotNil(t, vppTok)

	// get for non-existing title
	meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, nil, 1)
	require.Error(t, err)
	var nfe fleet.NotFoundError
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, meta)

	// create no-team app
	va1, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}, SelfService: true},
	}, nil, nil)
	require.NoError(t, err)
	vpp1, titleID1 := va1.VPPAppID, va1.TitleID

	// get no-team app
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, nil, titleID1)
	require.NoError(t, err)
	require.NotZero(t, meta.VPPAppsTeamsID)
	meta.VPPAppsTeamsID = 0    // we don't care about the VPP app team PK for comparison purposes
	meta.AddedAt = time.Time{} // we don't care about AddedAt here
	require.Equal(t, &fleet.VPPAppStoreApp{VersionName: fleet.DefaultAppStoreAppVersionName, Name: "vpp1", VPPAppID: vpp1, BundleIdentifier: "com.app.vpp1", SelfService: true, VPPTokenID: &vppTok.ID, TitleID: titleID1, InstallDuringSetup: new(false)}, meta)

	// Check that getting metadata in team context works for no team
	_, err = ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, "foo", meta.Platform, nil)
	require.ErrorContains(t, err, "not found")

	gotMeta, err := ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, meta.AdamID, meta.Platform, nil)
	require.NoError(t, err)
	require.Equal(t, "com.app.vpp1", gotMeta.BundleIdentifier)
	require.Equal(t, "vpp1", gotMeta.Name)
	require.Equal(t, titleID1, gotMeta.TitleID)
	require.Equal(t, va1.VPPAppTeam.AppTeamID, gotMeta.VPPAppTeam.AppTeamID)
	require.Equal(t, fleet.VPPAppID{Platform: fleet.MacOSPlatform, AdamID: meta.AdamID}, gotMeta.VPPAppTeam.VPPAppID)
	require.True(t, gotMeta.SelfService)

	// try to add the same app again, update self_service field
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}, SelfService: true},
	}, nil, nil)
	require.NoError(t, err)

	// get no-team app
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, ptr.Uint(0), titleID1)
	require.NoError(t, err)
	title, err := ds.GetTitleInfoFromVPPAppsTeamsID(ctx, meta.VPPAppsTeamsID)
	require.NoError(t, err)
	require.Equal(t, titleID1, title.SoftwareTitleID)
	meta.VPPAppsTeamsID = 0
	meta.AddedAt = time.Time{} // we don't care about AddedAt here
	require.Equal(t, &fleet.VPPAppStoreApp{VersionName: fleet.DefaultAppStoreAppVersionName, VPPTokenID: &vppTok.ID, Name: "vpp1", VPPAppID: vpp1, SelfService: true, BundleIdentifier: "com.app.vpp1", TitleID: titleID1, InstallDuringSetup: new(false)}, meta)

	// get nonexistent title
	_, err = ds.GetTitleInfoFromVPPAppsTeamsID(ctx, 0)
	require.Error(t, err)

	// create team1 app
	va2, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.app.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_2", Platform: fleet.MacOSPlatform}},
	}, &team1.ID, nil)
	require.NoError(t, err)
	vpp2, titleID2 := va2.VPPAppID, va2.TitleID

	// get it for team 1
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team1.ID, titleID2)
	require.NoError(t, err)
	meta.VPPAppsTeamsID = 0
	meta.AddedAt = time.Time{}
	require.Equal(t, &fleet.VPPAppStoreApp{VersionName: fleet.DefaultAppStoreAppVersionName, VPPTokenID: &vppTok.ID, Name: "vpp2", VPPAppID: vpp2, BundleIdentifier: "com.app.vpp2", TitleID: titleID2, InstallDuringSetup: new(false)}, meta)

	// get it for all teams
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, nil, titleID2)
	require.NoError(t, err)
	meta.VPPAppsTeamsID = 0
	meta.AddedAt = time.Time{}
	require.Equal(t, &fleet.VPPAppStoreApp{VersionName: fleet.DefaultAppStoreAppVersionName, VPPTokenID: &vppTok.ID, Name: "vpp2", VPPAppID: vpp2, BundleIdentifier: "com.app.vpp2", TitleID: titleID2, InstallDuringSetup: new(false)}, meta)

	// try to add the same app again, fails
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.app.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_2", Platform: fleet.MacOSPlatform}, SelfService: true},
	}, &team1.ID, nil)
	require.NoError(t, err)

	// get it for team 1
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team1.ID, titleID2)
	require.NoError(t, err)
	meta.VPPAppsTeamsID = 0
	meta.AddedAt = time.Time{}
	require.Equal(t, &fleet.VPPAppStoreApp{VersionName: fleet.DefaultAppStoreAppVersionName, VPPTokenID: &vppTok.ID, Name: "vpp2", VPPAppID: vpp2, SelfService: true, BundleIdentifier: "com.app.vpp2", TitleID: titleID2, InstallDuringSetup: new(false)}, meta)

	// get it for team 2, does not exist
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team2.ID, titleID2)
	require.Error(t, err)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, meta)

	// create the same app for team2
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.app.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_2", Platform: fleet.MacOSPlatform}, SelfService: true},
	}, &team2.ID, nil)
	require.NoError(t, err)

	// get it for team 1 and team 2, both work
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team1.ID, titleID2)
	require.NoError(t, err)
	meta.VPPAppsTeamsID = 0 // we don't care about the VPP app team PK
	meta.AddedAt = time.Time{}
	require.Equal(t, &fleet.VPPAppStoreApp{VersionName: fleet.DefaultAppStoreAppVersionName, VPPTokenID: &vppTok.ID, Name: "vpp2", VPPAppID: vpp2, SelfService: true, BundleIdentifier: "com.app.vpp2", TitleID: titleID2, InstallDuringSetup: new(false)}, meta)
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team2.ID, titleID2)
	require.NoError(t, err)
	meta.VPPAppsTeamsID = 0
	meta.AddedAt = time.Time{}
	require.Equal(t, &fleet.VPPAppStoreApp{VersionName: fleet.DefaultAppStoreAppVersionName, VPPTokenID: &vppTok.ID, Name: "vpp2", VPPAppID: vpp2, BundleIdentifier: "com.app.vpp2", SelfService: true, TitleID: titleID2, InstallDuringSetup: new(false)}, meta)

	// create another no-team app
	va3, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp3", BundleIdentifier: "com.app.vpp3",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_3", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	vpp3, titleID3 := va3.VPPAppID, va3.TitleID

	// get it for team 2, does not exist
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team2.ID, titleID3)
	require.Error(t, err)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, meta)

	// get it for no-team
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, nil, titleID3)
	require.NoError(t, err)
	meta.VPPAppsTeamsID = 0
	meta.AddedAt = time.Time{}
	require.Equal(t, &fleet.VPPAppStoreApp{VersionName: fleet.DefaultAppStoreAppVersionName, VPPTokenID: &vppTok.ID, Name: "vpp3", VPPAppID: vpp3, BundleIdentifier: "com.app.vpp3", TitleID: titleID3, InstallDuringSetup: new(false)}, meta)

	// delete vpp1
	err = ds.DeleteVPPAppFromTeam(ctx, nil, vpp1, nil)
	require.NoError(t, err)
	// it is now not found
	_, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, nil, titleID1)
	require.Error(t, err)
	require.ErrorAs(t, err, &nfe)
	// vpp3 (also in no team) is left untouched
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, nil, titleID3)
	require.NoError(t, err)
	meta.VPPAppsTeamsID = 0 // we don't care about the VPP app team PK
	meta.AddedAt = time.Time{}
	require.Equal(t, &fleet.VPPAppStoreApp{VersionName: fleet.DefaultAppStoreAppVersionName, VPPTokenID: &vppTok.ID, Name: "vpp3", VPPAppID: vpp3, BundleIdentifier: "com.app.vpp3", TitleID: titleID3, InstallDuringSetup: new(false)}, meta)

	// delete vpp2 for team1
	err = ds.DeleteVPPAppFromTeam(ctx, &team1.ID, vpp2, nil)
	require.NoError(t, err)
	// it is now not found for team1
	_, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team1.ID, titleID2)
	require.Error(t, err)
	require.ErrorAs(t, err, &nfe)
	// but still found for team2
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team2.ID, titleID2)
	require.NoError(t, err)
	expectedVPPAppsTeamsID := meta.VPPAppsTeamsID
	meta.VPPAppsTeamsID = 0 // we don't care about the VPP app team PK
	meta.AddedAt = time.Time{}
	require.Equal(t, &fleet.VPPAppStoreApp{VersionName: fleet.DefaultAppStoreAppVersionName, VPPTokenID: &vppTok.ID, Name: "vpp2", VPPAppID: vpp2, BundleIdentifier: "com.app.vpp2", SelfService: true, TitleID: titleID2, InstallDuringSetup: new(false)}, meta)

	// Check that getting metadata in team context works
	_, err = ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, "foo", meta.Platform, &team2.ID)
	require.ErrorContains(t, err, "not found")

	gotMeta, err = ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, meta.AdamID, meta.Platform, &team2.ID)
	require.NoError(t, err)
	require.Equal(t, "com.app.vpp2", gotMeta.BundleIdentifier)
	require.Equal(t, "vpp2", gotMeta.Name)
	require.Equal(t, titleID2, gotMeta.TitleID)
	require.Equal(t, expectedVPPAppsTeamsID, gotMeta.VPPAppTeam.AppTeamID)
	require.Equal(t, fleet.VPPAppID{Platform: fleet.MacOSPlatform, AdamID: meta.AdamID}, gotMeta.VPPAppTeam.VPPAppID)
	require.True(t, gotMeta.SelfService)

	// mark it as install_during_setup for team 2
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE vpp_apps_teams SET install_during_setup = 1 WHERE global_or_team_id = ? AND adam_id = ?`, team2.ID, vpp2.AdamID)
		return err
	})
	// this prevents its deletion
	err = ds.DeleteVPPAppFromTeam(ctx, &team2.ID, vpp2, nil)
	require.Error(t, err)
	require.ErrorIs(t, err, errDeleteInstallerInstalledDuringSetup)

	// delete vpp1 again fails, not found
	err = ds.DeleteVPPAppFromTeam(ctx, nil, vpp1, nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &nfe)

	// delete the software title
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, "DELETE FROM software_titles WHERE id = ?", titleID3)
		return err
	})

	// cannot be returned anymore (deleting the title breaks the relationship)
	meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, nil, titleID3)
	require.Error(t, err)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, meta)
}

func testVPPAppStatus(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// create a user
	user, err := ds.NewUser(ctx, &fleet.User{
		Password:   []byte("p4ssw0rd.123"),
		Name:       "user1",
		Email:      "user1@example.com",
		GlobalRole: ptr.String(fleet.RoleAdmin),
	})
	require.NoError(t, err)

	// create a team
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 1"})
	require.NoError(t, err)
	require.NotNil(t, team1)

	test.CreateInsertGlobalVPPToken(t, ds)

	// create some apps, one for no-team, one for team1, and one in both
	va1, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	vpp1 := va1.VPPAppID
	va2, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.app.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_2", Platform: fleet.MacOSPlatform}},
	}, &team1.ID, nil)
	require.NoError(t, err)
	vpp2 := va2.VPPAppID
	va3, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp3", BundleIdentifier: "com.app.vpp3",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_3", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	vpp3 := va3.VPPAppID
	va3InTeam1, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp3", BundleIdentifier: "com.app.vpp3",
		AdamID: "adam_vpp_app_3", Platform: fleet.MacOSPlatform,
	}, &team1.ID, nil)
	require.NoError(t, err)

	// for now they all return zeroes
	summaries, err := ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 0}, summaries[va1.AppTeamID])
	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va2.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 0}, summaries[va2.AppTeamID])
	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va3.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 0}, summaries[va3.AppTeamID])

	// create a few enrolled hosts
	h1, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "macos-test-1",
		OsqueryHostID:  ptr.String("osquery-macos-1"),
		NodeKey:        ptr.String("node-key-macos-1"),
		UUID:           uuid.NewString(),
		Platform:       "darwin",
		HardwareSerial: "654321a",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, h1, false)

	h2, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "macos-test-2",
		OsqueryHostID:  ptr.String("osquery-macos-2"),
		NodeKey:        ptr.String("node-key-macos-2"),
		UUID:           uuid.NewString(),
		Platform:       "darwin",
		HardwareSerial: "654321b",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, h2, false)

	h3, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "macos-test-3",
		OsqueryHostID:  ptr.String("osquery-macos-3"),
		NodeKey:        ptr.String("node-key-macos-3"),
		UUID:           uuid.NewString(),
		Platform:       "darwin",
		HardwareSerial: "654321c",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, h3, false)

	// move h3 to team1
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h3.ID}))
	require.NoError(t, err)

	// simulate an install request of vpp1 on h1
	cmd1 := createVPPAppInstallRequest(t, ds, h1, vpp1.AdamID, user)

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 1, Failed: 0, Installed: 0}, summaries[va1.AppTeamID])

	// record a failed result
	createVPPAppInstallResult(t, ds, h1, cmd1, fleet.MDMAppleStatusError)

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 1, Installed: 0}, summaries[va1.AppTeamID])

	// create a new request for h1 after the failed one, and a request
	// for h2 with a successful result.
	cmd2 := createVPPAppInstallRequest(t, ds, h1, vpp1.AdamID, user)
	cmd3 := createVPPAppInstallRequest(t, ds, h2, vpp1.AdamID, user)
	createVPPAppInstallResult(t, ds, h2, cmd3, fleet.MDMAppleStatusAcknowledged)

	actUser, act, err := ds.GetPastActivityDataForVPPAppInstall(ctx, &mdm.CommandResults{CommandUUID: cmd3})
	require.NoError(t, err)
	require.Equal(t, user.ID, actUser.ID)
	require.Equal(t, user.Name, actUser.Name)
	require.Equal(t, cmd3, act.CommandUUID)
	require.False(t, act.SelfService)

	// both are pending because h2 is not verified yet, and h1's failure still counts until an install on h1 succeeds
	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 2, Failed: 1, Installed: 0}, summaries[va1.AppTeamID])

	// mark it as verified
	err = ds.SetVPPInstallAsVerified(ctx, h2.ID, cmd3, uuid.NewString())
	require.NoError(t, err)

	// h2 is now installed
	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 1, Failed: 1, Installed: 1}, summaries[va1.AppTeamID])

	// mark the pending request as successful and verified too
	createVPPAppInstallResult(t, ds, h1, cmd2, fleet.MDMAppleStatusAcknowledged)
	err = ds.SetVPPInstallAsVerified(ctx, h1.ID, cmd2, uuid.NewString())
	require.NoError(t, err)

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 2}, summaries[va1.AppTeamID])

	// simulate a successful but unverified request for team app vpp2 on h3
	cmd4 := createVPPAppInstallRequest(t, ds, h3, vpp2.AdamID, user)
	createVPPAppInstallResult(t, ds, h3, cmd4, fleet.MDMAppleStatusAcknowledged)

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va2.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 1, Failed: 0, Installed: 0}, summaries[va2.AppTeamID])

	// verify it as failed
	err = ds.SetVPPInstallAsFailed(ctx, h3.ID, cmd4, uuid.NewString())
	require.NoError(t, err)

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va2.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 1, Installed: 0}, summaries[va2.AppTeamID])

	// simulate a successful, failed and pending request for app vpp3 on team
	// (h3) and no team (h1, h2)
	cmd5 := createVPPAppInstallRequest(t, ds, h3, vpp3.AdamID, user)
	createVPPAppInstallResult(t, ds, h3, cmd5, fleet.MDMAppleStatusAcknowledged)
	err = ds.SetVPPInstallAsVerified(ctx, h3.ID, cmd5, uuid.NewString())
	require.NoError(t, err)
	cmd6 := createVPPAppInstallRequest(t, ds, h1, vpp3.AdamID, user)
	createVPPAppInstallResult(t, ds, h1, cmd6, fleet.MDMAppleStatusCommandFormatError)
	createVPPAppInstallRequest(t, ds, h2, vpp3.AdamID, user)

	// for no team, it sees the failed and pending counts
	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va3.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 1, Failed: 1, Installed: 0}, summaries[va3.AppTeamID])

	// for the team, it sees the successful count
	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va3InTeam1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 1}, summaries[va3InTeam1.AppTeamID])

	// move h1 and h2 to team1, their no team installs should no longer be counted for the no team apps
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h1.ID, h2.ID}))
	require.NoError(t, err)

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 0}, summaries[va1.AppTeamID])

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va3.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 0}, summaries[va3.AppTeamID])

	// the team1 instance of vpp3 should still only count h3
	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va3InTeam1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 1}, summaries[va3InTeam1.AppTeamID])

	// move h3 to no team, its team1 installs should no longer be counted for the team1 apps
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(nil, []uint{h3.ID}))
	require.NoError(t, err)

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va2.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 0}, summaries[va2.AppTeamID])

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va3InTeam1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 0}, summaries[va3InTeam1.AppTeamID])

	// the no team instance of vpp3 should not count h3's team1 install
	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va3.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 0}, summaries[va3.AppTeamID])

	// move h1 and h2 back to no team and h3 back to team1, all installs should be counted again
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(nil, []uint{h1.ID, h2.ID}))
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h3.ID}))
	require.NoError(t, err)

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 2}, summaries[va1.AppTeamID])

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va2.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 1, Installed: 0}, summaries[va2.AppTeamID])

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va3.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 1, Failed: 1, Installed: 0}, summaries[va3.AppTeamID])

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va3InTeam1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 0, Failed: 0, Installed: 1}, summaries[va3InTeam1.AppTeamID])

	// simulate a self-service request
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE host_vpp_software_installs SET self_service = true, user_id = NULL WHERE command_uuid = ?`,
			cmd3)
		return err
	})
	actUser, act, err = ds.GetPastActivityDataForVPPAppInstall(ctx, &mdm.CommandResults{CommandUUID: cmd3})
	require.NoError(t, err)
	require.Nil(t, actUser)
	require.Equal(t, cmd3, act.CommandUUID)
	require.True(t, act.SelfService)

	// queue a configuration re-send install, it should be Fleet-initiated
	cmd8 := uuid.NewString()
	err = ds.InsertHostVPPSoftwareInstall(ctx, h3.ID, vpp3, cmd8, uuid.NewString(), fleet.HostSoftwareInstallOptions{
		ForConfigurationResend: true,
		VPPAppTeamID:           va3InTeam1.AppTeamID,
	})
	require.NoError(t, err)
	var fleetInitiated bool
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &fleetInitiated, `SELECT fleet_initiated FROM upcoming_activities WHERE execution_id = ?`, cmd8)
	})
	require.True(t, fleetInitiated)
	fromAutoUpdate, fromConfigurationResend, err := ds.GetVPPInstallAutomationReasons(ctx, cmd8)
	require.NoError(t, err)
	require.False(t, fromAutoUpdate)
	require.True(t, fromConfigurationResend)
}

func testVPPInstallStatusOfMovedHosts(t *testing.T, ds *Datastore) {
	// reproduces hosts that installed a macOS app in fleet A and then moved to another fleet
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	fleetA, err := ds.NewTeam(ctx, &fleet.Team{Name: "moved-hosts-vpp-fleet-a"})
	require.NoError(t, err)
	fleetB, err := ds.NewTeam(ctx, &fleet.Team{Name: "moved-hosts-vpp-fleet-b"})
	require.NoError(t, err)

	// add the same app to fleet A, fleet B and Unassigned
	appInA, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "moved-hosts-vpp", BundleIdentifier: "com.app.movedhosts",
		AdamID: "adam_moved_hosts", Platform: fleet.MacOSPlatform,
	}, &fleetA.ID, nil)
	require.NoError(t, err)
	appInB, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "moved-hosts-vpp", BundleIdentifier: "com.app.movedhosts",
		AdamID: "adam_moved_hosts", Platform: fleet.MacOSPlatform,
	}, &fleetB.ID, nil)
	require.NoError(t, err)
	appUnassigned, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "moved-hosts-vpp", BundleIdentifier: "com.app.movedhosts",
		AdamID: "adam_moved_hosts", Platform: fleet.MacOSPlatform,
	}, nil, nil)
	require.NoError(t, err)

	// install the app on 3 hosts in fleet A
	now := time.Now()
	installedAndStays := test.NewHost(t, ds, "installed-and-stays", "10.0.1.1", "installed-and-stays", uuid.NewString(), now, test.WithTeamID(fleetA.ID))
	installedThenMovedToB := test.NewHost(t, ds, "installed-then-moved-to-b", "10.0.1.1", "installed-then-moved-to-b", uuid.NewString(), now, test.WithTeamID(fleetA.ID))
	installedThenMovedToUnassigned := test.NewHost(t, ds, "installed-then-moved-to-unassigned", "10.0.1.1", "installed-then-moved-to-unassigned", uuid.NewString(), now, test.WithTeamID(fleetA.ID))
	for _, host := range []*fleet.Host{installedAndStays, installedThenMovedToB, installedThenMovedToUnassigned} {
		nanoEnroll(t, ds, host, false)
		insertVPPAppInstallWithResult(t, ds, host, appInA, "verified")
	}

	// queue the app install on 3 other hosts in fleet A
	queuedAndStays := test.NewHost(t, ds, "queued-and-stays", "10.0.1.1", "queued-and-stays", uuid.NewString(), now, test.WithTeamID(fleetA.ID))
	queuedThenMovedToB := test.NewHost(t, ds, "queued-then-moved-to-b", "10.0.1.1", "queued-then-moved-to-b", uuid.NewString(), now, test.WithTeamID(fleetA.ID))
	queuedThenMovedToUnassigned := test.NewHost(t, ds, "queued-then-moved-to-unassigned", "10.0.1.1", "queued-then-moved-to-unassigned", uuid.NewString(), now, test.WithTeamID(fleetA.ID))
	for _, host := range []*fleet.Host{queuedAndStays, queuedThenMovedToB, queuedThenMovedToUnassigned} {
		nanoEnroll(t, ds, host, false)
		err = ds.InsertHostVPPSoftwareInstall(ctx, host.ID, appInA.VPPAppID, uuid.NewString(), "event", fleet.HostSoftwareInstallOptions{VPPAppTeamID: appInA.AppTeamID})
		require.NoError(t, err)
	}

	// move 2 installed hosts and 2 queued hosts out of fleet A, to fleet B and to Unassigned
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&fleetB.ID, []uint{installedThenMovedToB.ID, queuedThenMovedToB.ID}))
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(nil, []uint{installedThenMovedToUnassigned.ID, queuedThenMovedToUnassigned.ID}))
	require.NoError(t, err)

	// get the app's status summary in fleet A, fleet B and Unassigned
	summaries, err := ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{
		{VPPAppsTeamsID: appInA.AppTeamID}, {VPPAppsTeamsID: appInB.AppTeamID}, {VPPAppsTeamsID: appUnassigned.AppTeamID},
	})
	require.NoError(t, err)
	// fleet A should count the installed host and the queued host that stayed
	require.Equal(t, &fleet.VPPAppStatusSummary{Installed: 1, Pending: 1}, summaries[appInA.AppTeamID])
	// fleet B and Unassigned should count nothing, the moved hosts installed through fleet A's app
	require.Equal(t, &fleet.VPPAppStatusSummary{}, summaries[appInB.AppTeamID])
	require.Equal(t, &fleet.VPPAppStatusSummary{}, summaries[appUnassigned.AppTeamID])

	// list fleet A's hosts with the app installed, without an app store app version id (as the macOS title page does)
	adminFilter := fleet.TeamFilter{User: test.UserAdmin}
	hostOpts := fleet.HostListOptions{
		PerPage:               100,
		SoftwareTitleIDFilter: &appInA.TitleID,
		SoftwareStatusFilter:  new(fleet.SoftwareInstalled),
		TeamFilter:            &fleetA.ID,
	}
	hosts := listHostsCheckCount(t, ds, adminFilter, hostOpts, 1)
	// should list the installed host that stayed, not the 2 installed hosts that moved
	require.Equal(t, installedAndStays.ID, hosts[0].ID)

	// list fleet A's hosts with the app pending
	hostOpts.SoftwareStatusFilter = new(fleet.SoftwareInstallPending)
	hosts = listHostsCheckCount(t, ds, adminFilter, hostOpts, 1)
	// should list the queued host that stayed, not the 2 queued hosts that moved
	require.Equal(t, queuedAndStays.ID, hosts[0].ID)

	// list fleet B's and Unassigned's hosts with the app installed and pending
	for _, teamID := range []uint{fleetB.ID, 0} {
		hostOpts.TeamFilter = &teamID
		for _, status := range []fleet.SoftwareInstallerStatus{fleet.SoftwareInstalled, fleet.SoftwareInstallPending} {
			hostOpts.SoftwareStatusFilter = &status
			// should list nothing, the moved hosts installed through fleet A's app
			listHostsCheckCount(t, ds, adminFilter, hostOpts, 0)
		}
	}

	// put all 6 hosts in a label and list the label's hosts with the app installed in fleet A
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "moved-hosts-vpp-label", Query: "select 1"})
	require.NoError(t, err)
	_, _, err = ds.SaveLabel(ctx, label, []uint{
		installedAndStays.ID, installedThenMovedToB.ID, installedThenMovedToUnassigned.ID,
		queuedAndStays.ID, queuedThenMovedToB.ID, queuedThenMovedToUnassigned.ID,
	}, adminFilter)
	require.NoError(t, err)
	hostOpts.TeamFilter = &fleetA.ID
	hostOpts.SoftwareStatusFilter = new(fleet.SoftwareInstalled)
	labelHosts, err := ds.ListHostsInLabel(ctx, adminFilter, label.ID, hostOpts)
	require.NoError(t, err)
	// should list the installed host that stayed, not the 2 installed hosts that moved
	require.Len(t, labelHosts, 1)
	require.Equal(t, installedAndStays.ID, labelHosts[0].ID)

	// list the label's hosts with the app installed in fleet B
	hostOpts.TeamFilter = &fleetB.ID
	labelHosts, err = ds.ListHostsInLabel(ctx, adminFilter, label.ID, hostOpts)
	require.NoError(t, err)
	// should list nothing, the moved hosts installed through fleet A's app
	require.Empty(t, labelHosts)
}

// simulates creating the VPP app install request on the host, returns the command UUID.
func createVPPAppInstallRequest(t *testing.T, ds *Datastore, host *fleet.Host, adamID string, user *fleet.User) string {
	ctx := context.Background()
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: user})

	cmdUUID := uuid.NewString()
	eventID := uuid.NewString()

	var vppAppTeamID uint
	err := sqlx.GetContext(ctx, ds.reader(ctx), &vppAppTeamID, `
		SELECT COALESCE((
			SELECT vat.id FROM vpp_apps_teams vat
			JOIN hosts h ON h.id = ? AND vat.global_or_team_id = COALESCE(h.team_id, 0)
			WHERE vat.adam_id = ? AND vat.platform = ?
			ORDER BY vat.id LIMIT 1
		), 0)`, host.ID, adamID, host.Platform)
	require.NoError(t, err)

	err = ds.InsertHostVPPSoftwareInstall(ctx, host.ID, fleet.VPPAppID{
		AdamID:   adamID,
		Platform: fleet.InstallableDevicePlatform(host.Platform),
	}, cmdUUID, eventID, fleet.HostSoftwareInstallOptions{VPPAppTeamID: vppAppTeamID})
	require.NoError(t, err)
	return cmdUUID
}

func insertVPPAppInstallWithResult(t *testing.T, ds *Datastore, host *fleet.Host, app *fleet.VPPApp, result string) {
	ctx := t.Context()
	cmdUUID := uuid.NewString()
	err := ds.InsertHostVPPSoftwareInstall(ctx, host.ID, app.VPPAppID, cmdUUID, "event", fleet.HostSoftwareInstallOptions{VPPAppTeamID: app.AppTeamID})
	require.NoError(t, err)

	switch result {
	case "acknowledged":
		createVPPAppInstallResult(t, ds, host, cmdUUID, fleet.MDMAppleStatusAcknowledged)
	case "verified":
		createVPPAppInstallResult(t, ds, host, cmdUUID, fleet.MDMAppleStatusAcknowledged)
		err = ds.SetVPPInstallAsVerified(ctx, host.ID, cmdUUID, uuid.NewString())
		require.NoError(t, err)
	case "mdm_error":
		createVPPAppInstallResult(t, ds, host, cmdUUID, fleet.MDMAppleStatusError)
	case "verification_failed":
		createVPPAppInstallResult(t, ds, host, cmdUUID, fleet.MDMAppleStatusAcknowledged)
		err = ds.SetVPPInstallAsFailed(ctx, host.ID, cmdUUID, uuid.NewString())
		require.NoError(t, err)
	default:
		t.Fatalf("unknown install result %q", result)
	}
}

func createVPPAppInstallResult(t *testing.T, ds *Datastore, host *fleet.Host, cmdUUID string, status string) {
	ctx := context.Background()

	activitySvc := NewTestActivityService(t, ds)

	nanoDB, err := nanomdm_mysql.New(nanomdm_mysql.WithDB(ds.primary.DB))
	require.NoError(t, err)
	nanoCtx := &mdm.Request{EnrollID: &mdm.EnrollID{ID: host.UUID}, Context: ctx}

	cmdRes := &mdm.CommandResults{
		CommandUUID: cmdUUID,
		Status:      status,
		Raw:         []byte(`<?xml version="1.0" encoding="UTF-8"?>`),
	}
	err = nanoDB.StoreCommandReport(nanoCtx, cmdRes)
	require.NoError(t, err)

	// If the attempt was successful, don't create an activity until the install is verified
	if status != fleet.MDMAppleStatusError && status != fleet.MDMAppleStatusCommandFormatError {
		return
	}

	// Fail the install like the MDM result handler does for MDM errors
	err = ds.SetVPPInstallAsFailed(ctx, host.ID, cmdUUID, "")
	require.NoError(t, err)

	// inserting the activity is what marks the upcoming activity as completed
	// (and activates the next one).
	err = activitySvc.NewActivity(ctx, nil, fleet.ActivityInstalledAppStoreApp{
		HostID:      host.ID,
		CommandUUID: cmdUUID,
	})
	require.NoError(t, err)
}

func testVPPApps(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Create a couple of teams
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "foobar"})
	require.NoError(t, err)

	globalTok := test.CreateInsertGlobalVPPToken(t, ds)
	require.NotNil(t, globalTok)

	t.Run("vpp apps with labels", func(t *testing.T) {
		teamWithLabels, err := ds.NewTeam(ctx, &fleet.Team{Name: "labels" + t.Name()})
		require.NoError(t, err)

		// Create some labels
		label1, err := ds.NewLabel(ctx, &fleet.Label{
			Name:        "label1" + t.Name(),
			Description: "a label",
			Query:       "select 1 from processes;",
			Platform:    "darwin",
		})
		require.NoError(t, err)

		label2, err := ds.NewLabel(ctx, &fleet.Label{
			Name:        "label2" + t.Name(),
			Description: "a label",
			Query:       "select 2 from processes;",
			Platform:    "darwin",
		})
		require.NoError(t, err)

		// insert a VPP app with include_any labels
		labeledApp := &fleet.VPPApp{
			Name: "vpp_app_labels_1" + t.Name(),
			VPPAppTeam: fleet.VPPAppTeam{
				VPPAppID: fleet.VPPAppID{AdamID: "5", Platform: fleet.MacOSPlatform},
				ValidatedLabels: &fleet.LabelIdentsWithScope{
					LabelScope: fleet.LabelScopeIncludeAny,
					ByName: map[string]fleet.LabelIdent{label1.Name: {
						LabelID:   label1.ID,
						LabelName: label1.Name,
					}, label2.Name: {LabelID: label2.ID, LabelName: label2.Name}},
				},
			},
			BundleIdentifier: "b5",
		}
		_, err = ds.InsertVPPAppWithTeam(ctx, labeledApp, &teamWithLabels.ID, nil)
		require.NoError(t, err)

		meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &teamWithLabels.ID, labeledApp.TitleID)
		require.NoError(t, err)

		require.Len(t, meta.LabelsIncludeAny, 2)
		require.Len(t, meta.LabelsExcludeAny, 0)
		require.Len(t, meta.LabelsIncludeAll, 0)

		// insert a VPP app with exclude_any labels
		labeledApp = &fleet.VPPApp{
			Name: "vpp_app_labels_2" + t.Name(),
			VPPAppTeam: fleet.VPPAppTeam{
				VPPAppID: fleet.VPPAppID{AdamID: "6", Platform: fleet.MacOSPlatform},
				ValidatedLabels: &fleet.LabelIdentsWithScope{
					LabelScope: fleet.LabelScopeExcludeAny,
					ByName: map[string]fleet.LabelIdent{label1.Name: {
						LabelID:   label1.ID,
						LabelName: label1.Name,
					}, label2.Name: {LabelID: label2.ID, LabelName: label2.Name}},
				},
			},
			BundleIdentifier: "b6",
		}
		_, err = ds.InsertVPPAppWithTeam(ctx, labeledApp, &teamWithLabels.ID, nil)
		require.NoError(t, err)

		meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &teamWithLabels.ID, labeledApp.TitleID)
		require.NoError(t, err)

		require.Len(t, meta.LabelsIncludeAny, 0)
		require.Len(t, meta.LabelsExcludeAny, 2)
		require.Len(t, meta.LabelsIncludeAll, 0)
	})

	// create a host with some non-VPP software
	h1, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "macos-test-1",
		OsqueryHostID:  ptr.String("osquery-macos-1"),
		NodeKey:        ptr.String("node-key-macos-1"),
		UUID:           uuid.NewString(),
		Platform:       "darwin",
		HardwareSerial: "654321a",
	})
	require.NoError(t, err)
	nanoEnrollAndSetHostMDMData(t, ds, h1, false)
	software := []fleet.Software{
		{Name: "foo", Version: "0.0.1", BundleIdentifier: "b1"},
		{Name: "foo", Version: "0.0.2", BundleIdentifier: "b1"},
		{Name: "bar", Version: "0.0.3", BundleIdentifier: "bar"},
	}
	_, err = ds.UpdateHostSoftware(ctx, h1.ID, software)
	require.NoError(t, err)

	// Insert some VPP apps for the team, "vpp_app_1" should match the existing "foo" title
	app1 := &fleet.VPPApp{Name: "vpp_app_1", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "1", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b1"}
	app2 := &fleet.VPPApp{Name: "vpp_app_2", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "2", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b2"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app1, &team.ID, nil)
	require.NoError(t, err)

	_, err = ds.InsertVPPAppWithTeam(ctx, app2, &team.ID, nil)
	require.NoError(t, err)

	// Insert some VPP apps for no team
	appNoTeam1 := &fleet.VPPApp{
		Name: "vpp_no_team_app_1", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "3", Platform: fleet.MacOSPlatform}},
		BundleIdentifier: "b3",
	}
	appNoTeam2 := &fleet.VPPApp{
		Name: "vpp_no_team_app_2", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "4", Platform: fleet.MacOSPlatform}},
		BundleIdentifier: "b4",
	}
	_, err = ds.InsertVPPAppWithTeam(ctx, appNoTeam1, nil, nil)
	require.NoError(t, err)
	_, err = ds.InsertVPPAppWithTeam(ctx, appNoTeam2, nil, nil)
	require.NoError(t, err)

	// Check that inserting pending vpp installs works
	u, err := ds.NewUser(ctx, &fleet.User{
		Password:   []byte("p4ssw0rd.123"),
		Name:       "user1",
		Email:      "user1@example.com",
		GlobalRole: ptr.String(fleet.RoleAdmin),
	})
	require.NoError(t, err)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: u})

	err = ds.InsertHostVPPSoftwareInstall(ctx, h1.ID, app1.VPPAppID, "a", "b", fleet.HostSoftwareInstallOptions{})
	require.NoError(t, err)

	// non-existing host
	err = ds.InsertHostVPPSoftwareInstall(ctx, h1.ID+1, app2.VPPAppID, "c", "d", fleet.HostSoftwareInstallOptions{SelfService: true})
	require.Error(t, err)
	var nfe fleet.NotFoundError
	require.ErrorAs(t, err, &nfe)

	// create host 2
	h2, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "macos-test-2",
		OsqueryHostID:  ptr.String("osquery-macos-2"),
		NodeKey:        ptr.String("node-key-macos-2"),
		UUID:           uuid.NewString(),
		Platform:       "darwin",
		HardwareSerial: "654321b",
	})
	require.NoError(t, err)
	nanoEnrollAndSetHostMDMData(t, ds, h2, false)
	err = ds.InsertHostVPPSoftwareInstall(ctx, h2.ID, app2.VPPAppID, "c", "d", fleet.HostSoftwareInstallOptions{SelfService: true})
	require.NoError(t, err)

	acts, _, err := ds.ListHostUpcomingActivities(ctx, h1.ID, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, acts, 1)
	require.NotNil(t, acts[0].ActorFullName)
	require.Equal(t, u.Name, *acts[0].ActorFullName)
	// app1 software title because it matched an existing software "foo" by bundle identifier
	require.JSONEq(t, fmt.Sprintf(`{
		"app_store_id":"%s",
		"command_uuid":"a",
		"host_display_name":"%s",
		"host_id":%d,
		"host_platform":"darwin",
		"self_service":false,
		"software_display_name":"",
		"software_title":"foo",
		"status":"pending_install",
		"vpp_token":null
	}`, app1.AdamID, h1.DisplayName(), h1.ID), string(*acts[0].Details))

	acts, _, err = ds.ListHostUpcomingActivities(ctx, h2.ID, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, acts, 1)
	require.NotNil(t, acts[0].ActorFullName)
	require.Equal(t, u.Name, *acts[0].ActorFullName)
	require.JSONEq(t, fmt.Sprintf(`{
		"app_store_id":"%s",
		"command_uuid":"c",
		"host_display_name":"%s",
		"host_id":%d,
		"host_platform":"darwin",
		"self_service":true,
		"software_display_name":"",
		"software_title":"vpp_app_2",
		"status":"pending_install",
		"vpp_token":null
	}`, app2.AdamID, h2.DisplayName(), h2.ID), string(*acts[0].Details))

	// Check that getting the assigned apps works
	appSet, err := ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	meta, err := ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, app1.AdamID, app1.Platform, &team.ID)
	require.NoError(t, err)
	appTeamID1 := meta.AppTeamID
	meta, err = ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, app2.AdamID, app2.Platform, &team.ID)
	require.NoError(t, err)
	appTeamID2 := meta.AppTeamID
	assert.Equal(t, map[fleet.VPPAppID]fleet.VPPAppTeam{
		app1.VPPAppID: {VPPAppID: app1.VPPAppID, VPPTokenID: &globalTok.ID, InstallDuringSetup: new(false), VersionName: fleet.DefaultAppStoreAppVersionName, AppTeamID: appTeamID1, AddedAt: appSet[app1.VPPAppID].AddedAt},
		app2.VPPAppID: {VPPAppID: app2.VPPAppID, VPPTokenID: &globalTok.ID, InstallDuringSetup: new(false), VersionName: fleet.DefaultAppStoreAppVersionName, AppTeamID: appTeamID2, AddedAt: appSet[app2.VPPAppID].AddedAt},
	}, appSet)

	appSet, err = ds.GetAssignedVPPApps(ctx, nil)
	require.NoError(t, err)
	meta, err = ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, appNoTeam1.AdamID, app1.Platform, nil)
	require.NoError(t, err)
	appTeamID1 = meta.AppTeamID
	meta, err = ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, appNoTeam2.AdamID, app2.Platform, nil)
	require.NoError(t, err)
	appTeamID2 = meta.AppTeamID
	require.NoError(t, err)
	assert.Equal(t, map[fleet.VPPAppID]fleet.VPPAppTeam{
		appNoTeam1.VPPAppID: {VPPAppID: appNoTeam1.VPPAppID, VPPTokenID: &globalTok.ID, InstallDuringSetup: new(false), VersionName: fleet.DefaultAppStoreAppVersionName, AppTeamID: appTeamID1, AddedAt: appSet[appNoTeam1.VPPAppID].AddedAt},
		appNoTeam2.VPPAppID: {VPPAppID: appNoTeam2.VPPAppID, VPPTokenID: &globalTok.ID, InstallDuringSetup: new(false), VersionName: fleet.DefaultAppStoreAppVersionName, AppTeamID: appTeamID2, AddedAt: appSet[appNoTeam2.VPPAppID].AddedAt},
	}, appSet)

	var appTitles []fleet.SoftwareTitle
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &appTitles, `SELECT name, bundle_identifier FROM software_titles WHERE bundle_identifier IN (?,?) ORDER BY bundle_identifier`, app1.BundleIdentifier, app2.BundleIdentifier)
	require.NoError(t, err)
	require.Len(t, appTitles, 2)
	require.Equal(t, app1.BundleIdentifier, *appTitles[0].BundleIdentifier)
	require.Equal(t, app2.BundleIdentifier, *appTitles[1].BundleIdentifier)
	require.Equal(t, "foo", appTitles[0].Name)
	require.Equal(t, app2.Name, appTitles[1].Name)
}

func testSetTeamVPPApps(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Create a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "vpp gang"})
	require.NoError(t, err)

	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Donkey Kong", "Jungle")
	require.NoError(t, err)
	tok1, err := ds.InsertVPPToken(ctx, dataToken)
	assert.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{})
	assert.NoError(t, err)

	// Insert some VPP apps for no team
	app1 := &fleet.VPPApp{Name: "vpp_app_1", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "1", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b1"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app1, nil, nil)
	require.NoError(t, err)
	app2 := &fleet.VPPApp{Name: "vpp_app_2", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "2", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b2"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app2, nil, nil)
	require.NoError(t, err)
	app3 := &fleet.VPPApp{Name: "vpp_app_3", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "3", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b3"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app3, nil, nil)
	require.NoError(t, err)
	app4 := &fleet.VPPApp{Name: "vpp_app_4", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "4", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b4"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app4, nil, nil)
	require.NoError(t, err)

	assigned, err := ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 0)

	forSetup, err := ds.GetVPPAppsToInstallDuringSetupExperience(ctx, &team.ID, "darwin")
	require.NoError(t, err)
	require.Len(t, forSetup, 0)

	// Assign 2 apps
	// make app1 install_during_setup for that team
	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{
		{VPPAppID: app1.VPPAppID, InstallDuringSetup: ptr.Bool(true)},
		{VPPAppID: app2.VPPAppID, SelfService: true},
	}, map[string]uint{})
	require.NoError(t, err)

	// create policies using two of the apps
	app1Meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team.ID, app1.TitleID)
	require.NoError(t, err)
	app2Meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team.ID, app2.TitleID)
	require.NoError(t, err)
	policy1, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{
		Name:           "Policy 1",
		Query:          "SELECT 1;",
		Platform:       "darwin",
		VPPAppsTeamsID: &app1Meta.VPPAppsTeamsID,
	})
	require.NoError(t, err)
	policy2, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{
		Name:           "Policy 2",
		Query:          "SELECT 1;",
		Platform:       "darwin",
		VPPAppsTeamsID: &app2Meta.VPPAppsTeamsID,
	})
	require.NoError(t, err)

	assigned, err = ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 2)
	assert.Contains(t, assigned, app1.VPPAppID)
	assert.Contains(t, assigned, app2.VPPAppID)
	assert.True(t, assigned[app2.VPPAppID].SelfService)
	assert.True(t, *assigned[app1.VPPAppID].InstallDuringSetup)

	forSetup, err = ds.GetVPPAppsToInstallDuringSetupExperience(ctx, &team.ID, "darwin")
	require.NoError(t, err)
	require.Len(t, forSetup, 1)
	require.Equal(t, app1.VPPAppID.AdamID, forSetup[0].AdamID)

	// Assign an additional app
	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{
		{VPPAppID: app1.VPPAppID, InstallDuringSetup: ptr.Bool(true)},
		{VPPAppID: app2.VPPAppID},
		{VPPAppID: app3.VPPAppID},
	}, nil)
	require.NoError(t, err)

	policy1, err = ds.Policy(ctx, policy1.ID)
	require.NoError(t, err)
	require.NotNil(t, policy1.VPPAppsTeamsID)

	assigned, err = ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 3)
	require.Contains(t, assigned, app1.VPPAppID)
	require.Contains(t, assigned, app2.VPPAppID)
	require.Contains(t, assigned, app3.VPPAppID)
	assert.False(t, assigned[app2.VPPAppID].SelfService)
	assert.True(t, *assigned[app1.VPPAppID].InstallDuringSetup)

	// Swap one app out for another
	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{
		{VPPAppID: app1.VPPAppID, InstallDuringSetup: ptr.Bool(true)},
		{VPPAppID: app2.VPPAppID, SelfService: true},
		{VPPAppID: app4.VPPAppID},
	}, nil)
	require.NoError(t, err)

	policy1, err = ds.Policy(ctx, policy1.ID)
	require.NoError(t, err)
	require.Equal(t, app1Meta.VPPAppsTeamsID, *policy1.VPPAppsTeamsID)

	assigned, err = ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 3)
	require.Contains(t, assigned, app1.VPPAppID)
	require.Contains(t, assigned, app2.VPPAppID)
	require.Contains(t, assigned, app4.VPPAppID)
	assert.True(t, assigned[app2.VPPAppID].SelfService)
	assert.True(t, *assigned[app1.VPPAppID].InstallDuringSetup)

	// Remove app1 fails because it is installed during setup
	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{
		{VPPAppID: app2.VPPAppID, SelfService: true},
		{VPPAppID: app4.VPPAppID},
	}, nil)
	require.Error(t, err)
	require.ErrorIs(t, err, errDeleteInstallerInstalledDuringSetup)

	// make app1 NOT install_during_setup for that team
	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{
		{VPPAppID: app1.VPPAppID, InstallDuringSetup: ptr.Bool(false)},
		{VPPAppID: app2.VPPAppID, SelfService: true},
		{VPPAppID: app4.VPPAppID},
	}, nil)
	require.NoError(t, err)

	// Remove app1 now works
	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{
		{VPPAppID: app2.VPPAppID, SelfService: true},
		{VPPAppID: app4.VPPAppID},
	}, nil)
	require.NoError(t, err)

	policy1, err = ds.Policy(ctx, policy1.ID)
	require.NoError(t, err)
	require.Nil(t, policy1.VPPAppsTeamsID)

	policy2, err = ds.Policy(ctx, policy2.ID)
	require.NoError(t, err)
	require.Equal(t, app2Meta.VPPAppsTeamsID, *policy2.VPPAppsTeamsID)

	// Remove all apps
	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{}, nil)
	require.NoError(t, err)

	assigned, err = ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 0)

	policy1, err = ds.Policy(ctx, policy1.ID)
	require.NoError(t, err)
	require.Nil(t, policy1.VPPAppsTeamsID)

	policy2, err = ds.Policy(ctx, policy2.ID)
	require.NoError(t, err)
	require.Nil(t, policy2.VPPAppsTeamsID)
}

func testGetVPPAppByTeamAndTitleID(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 2"})
	require.NoError(t, err)

	test.CreateInsertGlobalVPPToken(t, ds)

	var nfe fleet.NotFoundError

	fooApp, err := ds.InsertVPPAppWithTeam(ctx,
		&fleet.VPPApp{VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "foo", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b1", Name: "Foo"},
		&team.ID, nil)
	require.NoError(t, err)

	fooTitleID := fooApp.TitleID
	gotVPPApp, err := ds.GetVPPAppByTeamAndTitleID(ctx, &team.ID, fooTitleID, fooApp.AppTeamID)
	require.NoError(t, err)
	require.Equal(t, "foo", gotVPPApp.AdamID)
	require.Equal(t, fooTitleID, gotVPPApp.TitleID)
	// title that doesn't exist
	_, err = ds.GetVPPAppByTeamAndTitleID(ctx, &team.ID, 999, fooApp.AppTeamID)
	require.ErrorAs(t, err, &nfe)

	// create an entry for the global team
	barApp, err := ds.InsertVPPAppWithTeam(ctx,
		&fleet.VPPApp{AdamID: "bar", Platform: fleet.MacOSPlatform, BundleIdentifier: "b2", Name: "Bar"}, nil, nil)
	require.NoError(t, err)
	barTitleID := barApp.TitleID
	// not found providing the team id
	_, err = ds.GetVPPAppByTeamAndTitleID(ctx, &team.ID, barTitleID, barApp.AppTeamID)
	require.ErrorAs(t, err, &nfe)
	// found for the global team
	gotVPPApp, err = ds.GetVPPAppByTeamAndTitleID(ctx, nil, barTitleID, barApp.AppTeamID)
	require.NoError(t, err)
	require.Equal(t, "bar", gotVPPApp.AdamID)
	require.Equal(t, barTitleID, gotVPPApp.TitleID)
}

func testVPPTokensCRUD(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Kritters"})
	assert.NoError(t, err)

	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "Zingers"})
	assert.NoError(t, err)

	tokens, err := ds.ListVPPTokens(ctx)
	assert.NoError(t, err)
	assert.Len(t, tokens, 0)

	orgName := "Donkey Kong"
	location := "Jungle"
	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), orgName, location)
	require.NoError(t, err)

	orgName2 := "Diddy Kong"
	location2 := "Mines"
	dataToken2, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), orgName2, location2)
	require.NoError(t, err)

	orgName3 := "Cranky Cong"
	location3 := "Cranky's Cabin"
	dataToken3, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), orgName3, location3)
	require.NoError(t, err)

	orgName4 := "Funky Kong"
	location4 := "Funky's Fishing Shack"
	dataToken4, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), orgName4, location4)
	require.NoError(t, err)

	orgName5 := "Lanky Kong"
	location5 := "Lanky Kong's Pool"
	dataToken5, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), orgName5, location5)
	require.NoError(t, err)

	orgName6 := "Dixie Kong"
	location6 := "Dixie's Island"
	dataToken6, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), orgName6, location6)
	require.NoError(t, err)

	// No assignments / disabled token
	tok, err := ds.InsertVPPToken(ctx, dataToken)
	tokID := tok.ID
	assert.NoError(t, err)
	assert.Equal(t, dataToken.Location, tok.Location)
	assert.Equal(t, dataToken.Token, tok.Token)
	assert.Equal(t, orgName, tok.OrgName)
	assert.Equal(t, location, tok.Location)
	assert.Nil(t, tok.Teams) // No team assigned
	require.NotNil(t, tok.CreatedAt)
	createdAt := *tok.CreatedAt
	requireCreatedAt := func(got *fleet.VPPTokenDB) {
		t.Helper()
		require.NotNil(t, got.CreatedAt)
		require.True(t, createdAt.Equal(*got.CreatedAt))
	}

	tok, err = ds.GetVPPToken(ctx, tokID)
	assert.NoError(t, err)
	assert.Equal(t, tokID, tok.ID)
	assert.Equal(t, dataToken.Location, tok.Location)
	assert.Equal(t, dataToken.Token, tok.Token)
	assert.Equal(t, orgName, tok.OrgName)
	assert.Equal(t, location, tok.Location)
	assert.Nil(t, tok.Teams)
	requireCreatedAt(tok)

	toks, err := ds.ListVPPTokens(ctx)
	assert.NoError(t, err)
	assert.Len(t, toks, 1)
	assert.Equal(t, tokID, toks[0].ID)
	assert.Equal(t, dataToken.Location, toks[0].Location)
	assert.Equal(t, dataToken.Token, toks[0].Token)
	assert.Equal(t, orgName, toks[0].OrgName)
	assert.Equal(t, location, toks[0].Location)
	assert.Nil(t, toks[0].Teams)
	requireCreatedAt(toks[0])

	teamTok, err := ds.GetVPPTokenByTeamID(ctx, nil)
	assert.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))
	assert.Nil(t, teamTok)

	teamTok, err = ds.GetVPPTokenByTeamID(ctx, &team.ID)
	assert.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))
	assert.Nil(t, teamTok)

	// Assign to all teams
	upTok, err := ds.UpdateVPPTokenTeams(ctx, tok.ID, []uint{})
	assert.NoError(t, err)
	assert.Equal(t, tokID, upTok.ID)
	assert.Equal(t, dataToken.Location, upTok.Location)
	assert.Equal(t, dataToken.Token, upTok.Token)
	assert.Equal(t, orgName, upTok.OrgName)
	assert.Equal(t, location, upTok.Location)
	assert.NotNil(t, upTok.Teams) // "All Teams" team array is non-nil but empty
	assert.Len(t, upTok.Teams, 0)
	requireCreatedAt(upTok)

	tok, err = ds.GetVPPToken(ctx, tok.ID)
	assert.NoError(t, err)
	assert.Equal(t, tokID, tok.ID)
	assert.Equal(t, dataToken.Location, tok.Location)
	assert.Equal(t, dataToken.Token, tok.Token)
	assert.Equal(t, orgName, tok.OrgName)
	assert.Equal(t, location, tok.Location)
	assert.NotNil(t, tok.Teams) // "All Teams" teams array is non-nil but empty
	assert.Len(t, tok.Teams, 0)

	toks, err = ds.ListVPPTokens(ctx)
	assert.NoError(t, err)
	assert.Len(t, toks, 1)
	assert.Equal(t, dataToken.Location, toks[0].Location)
	assert.Equal(t, dataToken.Token, toks[0].Token)
	assert.Equal(t, orgName, toks[0].OrgName)
	assert.Equal(t, location, toks[0].Location)
	assert.NotNil(t, toks[0].Teams)
	assert.Len(t, toks[0].Teams, 0)

	teamTok, err = ds.GetVPPTokenByTeamID(ctx, nil)
	assert.NoError(t, err)
	assert.Equal(t, tokID, teamTok.ID)
	assert.Equal(t, dataToken.Location, teamTok.Location)
	assert.Equal(t, dataToken.Token, teamTok.Token)
	assert.Equal(t, orgName, teamTok.OrgName)
	assert.Equal(t, location, teamTok.Location)
	assert.NotNil(t, teamTok.Teams)
	assert.Len(t, teamTok.Teams, 0)
	requireCreatedAt(teamTok)

	teamTok, err = ds.GetVPPTokenByTeamID(ctx, &team.ID)
	assert.NoError(t, err)
	assert.Equal(t, tokID, teamTok.ID)
	assert.Equal(t, dataToken.Location, teamTok.Location)
	assert.Equal(t, dataToken.Token, teamTok.Token)
	assert.Equal(t, orgName, teamTok.OrgName)
	assert.Equal(t, location, teamTok.Location)
	assert.NotNil(t, teamTok.Teams)
	assert.Len(t, teamTok.Teams, 0)

	// Assign to team "No Team"
	upTok, err = ds.UpdateVPPTokenTeams(ctx, tok.ID, []uint{0})
	require.NoError(t, err)
	assert.Len(t, upTok.Teams, 1)
	assert.Equal(t, tokID, upTok.ID)
	assert.Equal(t, uint(0), upTok.Teams[0].ID)
	assert.Equal(t, fleet.DisplayNameNoTeam, upTok.Teams[0].Name)

	tok, err = ds.GetVPPToken(ctx, tok.ID)
	assert.NoError(t, err)
	assert.Len(t, tok.Teams, 1)
	assert.Equal(t, tokID, tok.ID)
	assert.Equal(t, uint(0), tok.Teams[0].ID)
	assert.Equal(t, fleet.DisplayNameNoTeam, tok.Teams[0].Name)

	toks, err = ds.ListVPPTokens(ctx)
	assert.NoError(t, err)
	assert.Len(t, toks, 1)
	assert.Len(t, toks[0].Teams, 1)
	assert.Equal(t, tokID, toks[0].ID)
	assert.Equal(t, uint(0), toks[0].Teams[0].ID)
	assert.Equal(t, fleet.DisplayNameNoTeam, toks[0].Teams[0].Name)

	teamTok, err = ds.GetVPPTokenByTeamID(ctx, nil)
	assert.NoError(t, err)
	assert.Equal(t, tokID, teamTok.ID)
	assert.Equal(t, dataToken.Location, teamTok.Location)
	assert.Equal(t, dataToken.Token, teamTok.Token)
	assert.Equal(t, orgName, teamTok.OrgName)
	assert.Equal(t, location, teamTok.Location)
	assert.Len(t, teamTok.Teams, 1)
	assert.Equal(t, uint(0), teamTok.Teams[0].ID)
	assert.Equal(t, fleet.DisplayNameNoTeam, teamTok.Teams[0].Name)

	_, err = ds.GetVPPTokenByTeamID(ctx, &team.ID)
	assert.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))

	// Assign to normal team
	upTok, err = ds.UpdateVPPTokenTeams(ctx, tok.ID, []uint{team.ID})
	assert.NoError(t, err)
	assert.Len(t, upTok.Teams, 1)
	assert.Equal(t, team.ID, upTok.Teams[0].ID)
	assert.Equal(t, team.Name, upTok.Teams[0].Name)

	tok, err = ds.GetVPPToken(ctx, tok.ID)
	assert.NoError(t, err)
	assert.Len(t, tok.Teams, 1)
	assert.Equal(t, team.ID, tok.Teams[0].ID)
	assert.Equal(t, team.Name, tok.Teams[0].Name)

	toks, err = ds.ListVPPTokens(ctx)
	assert.NoError(t, err)
	assert.Len(t, toks, 1)
	assert.Len(t, toks[0].Teams, 1)
	assert.Equal(t, team.ID, toks[0].Teams[0].ID)
	assert.Equal(t, team.Name, toks[0].Teams[0].Name)

	_, err = ds.GetVPPTokenByTeamID(ctx, nil)
	assert.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))

	teamTok, err = ds.GetVPPTokenByTeamID(ctx, &team.ID)
	assert.NoError(t, err)
	assert.Equal(t, tokID, teamTok.ID)
	assert.Equal(t, dataToken.Location, teamTok.Location)
	assert.Equal(t, dataToken.Token, teamTok.Token)
	assert.Equal(t, orgName, teamTok.OrgName)
	assert.Equal(t, location, teamTok.Location)
	assert.NotNil(t, teamTok.Teams)
	assert.Len(t, teamTok.Teams, 1)
	assert.Equal(t, team.ID, teamTok.Teams[0].ID)
	assert.Equal(t, team.Name, teamTok.Teams[0].Name)

	// make sure renewing a VPP token doesn't affect associated VPP install automations
	t1app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}},
	}, &team.ID, nil)
	require.NoError(t, err)
	t1meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team.ID, t1app.TitleID)
	require.NoError(t, err)

	t1Policy, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{
		Name:           "p1",
		Query:          "SELECT 1;",
		VPPAppsTeamsID: &t1meta.VPPAppsTeamsID,
	})
	require.NoError(t, err)

	// Renew flow
	createdAt = time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE vpp_tokens SET created_at = ? WHERE id = ?`, createdAt, tokID)
		return err
	})
	upTok, err = ds.UpdateVPPToken(ctx, tokID, dataToken6)
	assert.NoError(t, err)
	assert.Equal(t, tokID, upTok.ID)
	assert.Equal(t, dataToken6.Location, upTok.Location)
	assert.Equal(t, dataToken6.Token, upTok.Token)
	assert.Equal(t, orgName6, upTok.OrgName)
	assert.Equal(t, location6, upTok.Location)
	assert.NotNil(t, upTok.Teams)
	assert.Len(t, upTok.Teams, 1)
	assert.Equal(t, team.ID, upTok.Teams[0].ID)
	assert.Equal(t, team.Name, upTok.Teams[0].Name)
	requireCreatedAt(upTok) // renew updates the row in place

	t1Policy, err = ds.Policy(ctx, t1Policy.ID)
	require.NoError(t, err)
	require.Equal(t, t1Policy.VPPAppsTeamsID, &t1meta.VPPAppsTeamsID)

	tok, err = ds.GetVPPToken(ctx, tok.ID)
	assert.NoError(t, err)
	assert.Equal(t, tokID, tok.ID)
	assert.Equal(t, dataToken6.Location, tok.Location)
	assert.Equal(t, dataToken6.Token, tok.Token)
	assert.Equal(t, orgName6, tok.OrgName)
	assert.Equal(t, location6, tok.Location)
	assert.NotNil(t, tok.Teams)
	assert.Len(t, tok.Teams, 1)
	assert.Equal(t, team.ID, tok.Teams[0].ID)
	assert.Equal(t, team.Name, tok.Teams[0].Name)

	// Assign back to no team / disabled
	upTok, err = ds.UpdateVPPTokenTeams(ctx, tokID, nil)
	assert.NoError(t, err)
	assert.Nil(t, upTok.Teams)

	toks, err = ds.ListVPPTokens(ctx)
	assert.NoError(t, err)
	assert.Len(t, toks, 1)

	_, err = ds.GetVPPTokenByTeamID(ctx, &team.ID)
	assert.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))

	_, err = ds.GetVPPTokenByTeamID(ctx, nil)
	assert.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))

	// Delete
	err = ds.DeleteVPPToken(ctx, tokID)
	assert.NoError(t, err)

	toks, err = ds.ListVPPTokens(ctx)
	assert.NoError(t, err)
	assert.Len(t, toks, 0)

	// Multiple tokens and constraints tests
	tokNone, err := ds.InsertVPPToken(ctx, dataToken)
	assert.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tokNone.ID, nil)
	assert.NoError(t, err)

	toks, err = ds.ListVPPTokens(ctx)
	assert.NoError(t, err)
	assert.Len(t, toks, 1)

	_, err = ds.InsertVPPToken(ctx, dataToken)
	assert.Error(t, err)

	tokAll, err := ds.InsertVPPToken(ctx, dataToken2)
	assert.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tokAll.ID, []uint{})
	assert.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tokAll.ID, []uint{})
	assert.NoError(t, err)

	toks, err = ds.ListVPPTokens(ctx)
	assert.NoError(t, err)
	assert.Len(t, toks, 2)

	// Remove tokAll from All teams
	tokAll, err = ds.UpdateVPPTokenTeams(ctx, tokAll.ID, nil)
	assert.NoError(t, err)

	tokTeam, err := ds.InsertVPPToken(ctx, dataToken3)
	assert.NoError(t, err)

	_, err = ds.UpdateVPPTokenTeams(ctx, tokTeam.ID, []uint{team.ID})
	assert.NoError(t, err)
	// duplicate IDs are stored once
	upTok, err = ds.UpdateVPPTokenTeams(ctx, tokTeam.ID, []uint{team.ID, team.ID})
	require.NoError(t, err)
	require.Equal(t, []fleet.TeamTuple{{ID: team.ID, Name: team.Name}}, upTok.Teams)

	// All fleets stacks with fleet and Unassigned tokens
	_, err = ds.UpdateVPPTokenTeams(ctx, tokAll.ID, []uint{})
	require.NoError(t, err)

	_, err = ds.UpdateVPPTokenTeams(ctx, tokTeam.ID, []uint{0})
	assert.NoError(t, err)

	_, err = ds.UpdateVPPTokenTeams(ctx, tokAll.ID, []uint{})
	require.NoError(t, err)

	_, err = ds.UpdateVPPTokenTeams(ctx, tokTeam.ID, []uint{team.ID})
	assert.NoError(t, err)

	_, err = ds.UpdateVPPTokenTeams(ctx, tokAll.ID, nil)
	require.NoError(t, err)

	///

	toks, err = ds.ListVPPTokens(ctx)
	assert.NoError(t, err)
	assert.Len(t, toks, 3)

	tokTeams, err := ds.InsertVPPToken(ctx, dataToken4)
	assert.NoError(t, err)

	// a fleet can hold several tokens
	_, err = ds.UpdateVPPTokenTeams(ctx, tokTeams.ID, []uint{team.ID, team2.ID})
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tokTeams.ID, []uint{team2.ID})
	assert.NoError(t, err)

	// make sure updating a VPP token auto-clears associated VPP install automations
	t2app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}},
	}, &team2.ID, nil)
	require.NoError(t, err)
	t2meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team2.ID, t2app.TitleID)
	require.NoError(t, err)

	t2Policy, err := ds.NewTeamPolicy(ctx, team2.ID, nil, fleet.PolicyPayload{
		Name:           "p1",
		Query:          "SELECT 1;",
		VPPAppsTeamsID: &t2meta.VPPAppsTeamsID,
	})
	require.NoError(t, err)

	// adding a fleet to the token keeps the automation on the fleet it stays on
	_, err = ds.UpdateVPPTokenTeams(ctx, tokTeams.ID, []uint{team.ID, team2.ID})
	require.NoError(t, err)

	t2Policy, err = ds.Policy(ctx, t2Policy.ID)
	assert.NoError(t, err)
	assert.Equal(t, t2meta.VPPAppsTeamsID, *t2Policy.VPPAppsTeamsID)

	_, err = ds.UpdateVPPTokenTeams(ctx, tokTeams.ID, []uint{team2.ID, 0})
	assert.NoError(t, err)

	// add no team to the token, the automation on team2 should be kept
	t2Policy, err = ds.Policy(ctx, t2Policy.ID)
	assert.NoError(t, err)
	require.NotNil(t, t2Policy.VPPAppsTeamsID)
	assert.Equal(t, t2meta.VPPAppsTeamsID, *t2Policy.VPPAppsTeamsID)

	toks, err = ds.ListVPPTokens(ctx)
	assert.NoError(t, err)
	assert.Len(t, toks, 4)

	tokTeams, err = ds.GetVPPToken(ctx, tokTeams.ID)
	assert.NoError(t, err)
	assert.Len(t, tokTeams.Teams, 2)
	assert.Contains(t, tokTeams.Teams, fleet.TeamTuple{ID: team2.ID, Name: team2.Name})
	assert.Contains(t, tokTeams.Teams, fleet.TeamTuple{ID: 0, Name: fleet.DisplayNameNoTeam})

	// add an app with an automation to no team
	noTeamApp, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.app.vpp2",
		AdamID: "adam_vpp_app_2", Platform: fleet.MacOSPlatform,
	}, nil, nil)
	require.NoError(t, err)
	noTeamMeta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, new(uint(0)), noTeamApp.TitleID)
	require.NoError(t, err)
	noTeamPolicy, err := ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, nil, fleet.PolicyPayload{
		Name:           "p2",
		Query:          "SELECT 1;",
		VPPAppsTeamsID: &noTeamMeta.VPPAppsTeamsID,
	})
	require.NoError(t, err)

	// remove team2 from the token, the automation on team2 should be cleared and the automation on no team kept
	_, err = ds.UpdateVPPTokenTeams(ctx, tokTeams.ID, []uint{0})
	require.NoError(t, err)
	t2Policy, err = ds.Policy(ctx, t2Policy.ID)
	require.NoError(t, err)
	require.Nil(t, t2Policy.VPPAppsTeamsID)
	noTeamPolicy, err = ds.Policy(ctx, noTeamPolicy.ID)
	require.NoError(t, err)
	require.NotNil(t, noTeamPolicy.VPPAppsTeamsID)
	require.Equal(t, noTeamMeta.VPPAppsTeamsID, *noTeamPolicy.VPPAppsTeamsID)

	// remove no team from the token, the automation on no team should be cleared
	_, err = ds.UpdateVPPTokenTeams(ctx, tokTeams.ID, []uint{team2.ID})
	require.NoError(t, err)
	noTeamPolicy, err = ds.Policy(ctx, noTeamPolicy.ID)
	require.NoError(t, err)
	require.Nil(t, noTeamPolicy.VPPAppsTeamsID)

	// add team2 and no team back to the token for the checks below
	_, err = ds.UpdateVPPTokenTeams(ctx, tokTeams.ID, []uint{team2.ID, 0})
	require.NoError(t, err)

	tokExtra, err := ds.InsertVPPToken(ctx, dataToken5)
	assert.NoError(t, err)

	toks, err = ds.ListVPPTokens(ctx)
	assert.NoError(t, err)
	assert.Len(t, toks, 5)

	// Fleets, Unassigned and All fleets can each hold several tokens, and GetVPPTokenByTeamID
	// returns the lowest token id among the matches. tokAll < tokTeam < tokTeams < tokExtra.
	_, err = ds.UpdateVPPTokenTeams(ctx, tokExtra.ID, []uint{team.ID, 0})
	require.NoError(t, err)
	tokByTeam, err := ds.GetVPPTokenByTeamID(ctx, &team.ID)
	require.NoError(t, err)
	assert.Equal(t, tokTeam.ID, tokByTeam.ID)
	tokByTeam, err = ds.GetVPPTokenByTeamID(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, tokTeams.ID, tokByTeam.ID)
	tokByTeam, err = ds.GetVPPTokenByTeamID(ctx, new(uint(0)))
	require.NoError(t, err)
	assert.Equal(t, tokTeams.ID, tokByTeam.ID)

	// All fleets with the highest id loses to the fleet token, with the lowest id it wins
	_, err = ds.UpdateVPPTokenTeams(ctx, tokExtra.ID, []uint{})
	require.NoError(t, err)
	tokByTeam, err = ds.GetVPPTokenByTeamID(ctx, &team.ID)
	require.NoError(t, err)
	assert.Equal(t, tokTeam.ID, tokByTeam.ID)
	tokByTeam, err = ds.GetVPPTokenByTeamID(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, tokTeams.ID, tokByTeam.ID)

	// Unassigned with only an All fleets token next to it, which has the highest id
	_, err = ds.UpdateVPPTokenTeams(ctx, tokTeams.ID, []uint{team2.ID})
	require.NoError(t, err)
	tokByTeam, err = ds.GetVPPTokenByTeamID(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, tokExtra.ID, tokByTeam.ID)
	_, err = ds.UpdateVPPTokenTeams(ctx, tokTeams.ID, []uint{team2.ID, 0})
	require.NoError(t, err)

	_, err = ds.UpdateVPPTokenTeams(ctx, tokAll.ID, []uint{})
	require.NoError(t, err)
	for _, tid := range []*uint{nil, &team.ID, &team2.ID} {
		tokByTeam, err = ds.GetVPPTokenByTeamID(ctx, tid)
		require.NoError(t, err)
		assert.Equal(t, tokAll.ID, tokByTeam.ID)
	}

	// restore the assignments the checks below expect
	_, err = ds.UpdateVPPTokenTeams(ctx, tokAll.ID, nil)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tokExtra.ID, nil)
	require.NoError(t, err)

	///
	tokNil, err := ds.GetVPPTokenByTeamID(ctx, nil)
	assert.NoError(t, err)
	assert.Equal(t, tokTeams.ID, tokNil.ID)

	tokTeam1, err := ds.GetVPPTokenByTeamID(ctx, &team.ID)
	assert.NoError(t, err)
	assert.Equal(t, tokTeam.ID, tokTeam1.ID)

	tokTeam2, err := ds.GetVPPTokenByTeamID(ctx, &team2.ID)
	assert.NoError(t, err)
	assert.Equal(t, tokTeam2.ID, tokTeam2.ID)
	assert.Len(t, tokTeam2.Teams, 2)
	assert.Contains(t, tokTeam2.Teams, fleet.TeamTuple{ID: team2.ID, Name: team2.Name})
	assert.Contains(t, tokTeam2.Teams, fleet.TeamTuple{ID: 0, Name: fleet.DisplayNameNoTeam})

	////

	// make sure deleting a VPP token auto-clears associated VPP install automations
	t1app, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}},
	}, &team.ID, nil)
	require.NoError(t, err)
	t1meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team.ID, t1app.TitleID)
	require.NoError(t, err)

	t1Policy2, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{
		Name:           "t1p2",
		Query:          "SELECT 1;",
		VPPAppsTeamsID: &t1meta.VPPAppsTeamsID,
	})
	require.NoError(t, err)

	err = ds.DeleteVPPToken(ctx, tokTeam.ID)
	assert.NoError(t, err)

	t1Policy2, err = ds.Policy(ctx, t1Policy2.ID)
	assert.NoError(t, err)
	assert.Nil(t, t1Policy2.VPPAppsTeamsID)

	tokNil, err = ds.GetVPPTokenByTeamID(ctx, nil)
	assert.NoError(t, err)
	assert.Equal(t, tokTeams.ID, tokNil.ID)

	_, err = ds.GetVPPTokenByTeamID(ctx, &team.ID)
	assert.Error(t, err)

	tokTeam2, err = ds.GetVPPTokenByTeamID(ctx, &team2.ID)
	assert.NoError(t, err)
	assert.Equal(t, tokTeams.ID, tokTeam2.ID)

	////
	err = ds.DeleteVPPToken(ctx, tokTeams.ID)
	assert.NoError(t, err)

	_, err = ds.GetVPPTokenByTeamID(ctx, nil)
	assert.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))

	_, err = ds.GetVPPTokenByTeamID(ctx, &team.ID)
	assert.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))

	_, err = ds.GetVPPTokenByTeamID(ctx, &team2.ID)
	assert.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))

	////
	tokAll, err = ds.UpdateVPPTokenTeams(ctx, tokAll.ID, []uint{})
	assert.NoError(t, err)

	tokNil, err = ds.GetVPPTokenByTeamID(ctx, nil)
	assert.NoError(t, err)
	assert.Equal(t, tokAll.ID, tokNil.ID)

	tokTeam1, err = ds.GetVPPTokenByTeamID(ctx, &team.ID)
	assert.NoError(t, err)
	assert.Equal(t, tokAll.ID, tokTeam1.ID)

	tokTeam2, err = ds.GetVPPTokenByTeamID(ctx, &team2.ID)
	assert.NoError(t, err)
	assert.Equal(t, tokAll.ID, tokTeam2.ID)

	err = ds.DeleteVPPToken(ctx, tokAll.ID)
	assert.NoError(t, err)

	////
	// duplicate IDs are stored once, including repeated "No fleet"
	upTok, err = ds.UpdateVPPTokenTeams(ctx, tokNone.ID, []uint{team.ID, team.ID, 0, 0})
	require.NoError(t, err)
	require.ElementsMatch(t, []fleet.TeamTuple{{ID: team.ID, Name: team.Name}, {ID: 0, Name: fleet.DisplayNameNoTeam}}, upTok.Teams)
	var rows int
	require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &rows, `SELECT COUNT(*) FROM vpp_token_teams WHERE vpp_token_id = ?`, tokNone.ID))
	assert.Equal(t, 2, rows)

	// a fleet that doesn't exist is still rejected
	_, err = ds.UpdateVPPTokenTeams(ctx, tokNone.ID, []uint{team.ID, 99999})
	require.Error(t, err)
	require.True(t, fleet.IsForeignKey(err), "got %v", err)

	_, err = ds.UpdateVPPTokenTeams(ctx, tokNone.ID, []uint{0, team.ID, team2.ID})
	assert.NoError(t, err)

	tokNil, err = ds.GetVPPTokenByTeamID(ctx, nil)
	assert.NoError(t, err)
	assert.Equal(t, tokNone.ID, tokNil.ID)

	tokTeam1, err = ds.GetVPPTokenByTeamID(ctx, &team.ID)
	assert.NoError(t, err)
	assert.Equal(t, tokNone.ID, tokTeam1.ID)

	tokTeam2, err = ds.GetVPPTokenByTeamID(ctx, &team2.ID)
	assert.NoError(t, err)
	assert.Equal(t, tokNone.ID, tokTeam2.ID)

	////
	err = ds.DeleteVPPToken(ctx, tokNone.ID)
	assert.NoError(t, err)
}

func testVPPTokenAppTeamAssociations(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "Kritters"})
	assert.NoError(t, err)

	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "Zingers"})
	assert.NoError(t, err)

	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Donkey Kong", "Jungle")
	require.NoError(t, err)

	dataToken2, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Diddy Kong", "Mines")
	require.NoError(t, err)

	tok1, err := ds.InsertVPPToken(ctx, dataToken)
	assert.NoError(t, err)

	tok2, err := ds.InsertVPPToken(ctx, dataToken2)
	assert.NoError(t, err)

	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{team1.ID})
	assert.NoError(t, err)

	_, err = ds.UpdateVPPTokenTeams(ctx, tok2.ID, []uint{team2.ID})
	assert.NoError(t, err)

	app1 := &fleet.VPPApp{
		Name: "app1",
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "1",
				Platform: fleet.MacOSPlatform,
			},
		},
		BundleIdentifier: "app1",
	}
	_, err = ds.InsertVPPAppWithTeam(ctx, app1, &team1.ID, nil)
	assert.NoError(t, err)
	_, err = ds.InsertVPPAppWithTeam(ctx, app1, &team2.ID, nil)
	assert.NoError(t, err)

	app2 := &fleet.VPPApp{
		Name: "app2",
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "2",
				Platform: fleet.MacOSPlatform,
			},
		},
		BundleIdentifier: "app2",
	}
	vppApp2, err := ds.InsertVPPAppWithTeam(ctx, app2, &team1.ID, nil)
	_ = vppApp2
	assert.NoError(t, err)

	// team1: token 1, app1, app2
	// team2: token 2, app 1

	apps, err := ds.GetAssignedVPPApps(ctx, &team1.ID)
	assert.NoError(t, err)
	assert.Len(t, apps, 2)
	assert.Contains(t, apps, app1.VPPAppID)
	assert.Contains(t, apps, app2.VPPAppID)

	apps, err = ds.GetAssignedVPPApps(ctx, &team2.ID)
	assert.NoError(t, err)
	assert.Len(t, apps, 1)
	assert.Contains(t, apps, app1.VPPAppID)

	/// Move team 1 token to team 2, which already has a token

	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{team2.ID})
	require.NoError(t, err)

	// team1: no token, no apps
	// team2: token 1, token 2, app 1 (token 2's)

	apps, err = ds.GetAssignedVPPApps(ctx, &team1.ID)
	assert.NoError(t, err)
	assert.Empty(t, apps)

	apps, err = ds.GetAssignedVPPApps(ctx, &team2.ID)
	assert.NoError(t, err)
	assert.Len(t, apps, 1)
	assert.Contains(t, apps, app1.VPPAppID)

	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, nil)
	assert.NoError(t, err)

	// team1: no token, no apps
	// team2: token 2, app 1

	apps, err = ds.GetAssignedVPPApps(ctx, &team1.ID)
	assert.NoError(t, err)
	assert.Len(t, apps, 0)

	apps, err = ds.GetAssignedVPPApps(ctx, &team2.ID)
	assert.NoError(t, err)
	assert.Len(t, apps, 1)
	assert.Contains(t, apps, app1.VPPAppID)

	// Move team 2 token to team 1

	_, err = ds.UpdateVPPTokenTeams(ctx, tok2.ID, []uint{team1.ID})
	assert.NoError(t, err)

	// team1: token 2, app 1
	// team2: no token, no apps

	apps, err = ds.GetAssignedVPPApps(ctx, &team1.ID)
	assert.NoError(t, err)
	assert.Len(t, apps, 0)

	apps, err = ds.GetAssignedVPPApps(ctx, &team2.ID)
	assert.NoError(t, err)
	assert.Len(t, apps, 0)

	/// Can't assign apps with no token

	_, err = ds.InsertVPPAppWithTeam(ctx, app1, &team2.ID, nil)
	assert.Error(t, err)
}

func testVPPTokenReassignTeamsToAllTeams(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Set up two teams
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "All Teams Reassign Team 1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "All Teams Reassign Team 2"})
	require.NoError(t, err)

	// Insert token
	tokenData, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Org For Reassign", "Loc For Reassign")
	require.NoError(t, err)
	tok, err := ds.InsertVPPToken(ctx, tokenData)
	require.NoError(t, err)
	tokenID := tok.ID

	// Assign token to team1 and team2
	upTok, err := ds.UpdateVPPTokenTeams(ctx, tokenID, []uint{team1.ID, team2.ID})
	require.NoError(t, err)
	require.Len(t, upTok.Teams, 2)

	// Now, reassign to ALL TEAMS (teams = [])
	upTok, err = ds.UpdateVPPTokenTeams(ctx, tokenID, []uint{})
	require.NoError(t, err)
	require.NotNil(t, upTok.Teams)
	require.Len(t, upTok.Teams, 0, "After reassigning to all teams, Teams should be zero-length (all teams)")

	// Confirm that the assignment is present as "All teams"
	gotTok, err := ds.GetVPPToken(ctx, tokenID)
	require.NoError(t, err)
	require.NotNil(t, gotTok.Teams)
	require.Len(t, gotTok.Teams, 0, "After reassigning to all teams, Teams should be zero-length (all teams)")

	// Now, assign back to just team1
	upTok, err = ds.UpdateVPPTokenTeams(ctx, tokenID, []uint{team1.ID})
	require.NoError(t, err)
	require.Len(t, upTok.Teams, 1)
	require.Equal(t, team1.ID, upTok.Teams[0].ID)

	// A second token on team1 doesn't block moving the first one to All fleets
	tokenData2, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Second Org For Reassign", "Second Loc For Reassign")
	require.NoError(t, err)
	tok2, err := ds.InsertVPPToken(ctx, tokenData2)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok2.ID, []uint{team1.ID})
	require.NoError(t, err)
	upTok, err = ds.UpdateVPPTokenTeams(ctx, tokenID, []uint{})
	require.NoError(t, err)
	require.NotNil(t, upTok.Teams)
	require.Empty(t, upTok.Teams)
}

func testGetOrInsertSoftwareTitleForVPPApp(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	host1 := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now())
	host2 := test.NewHost(t, ds, "host2", "", "host2key", "host2uuid", time.Now())

	software1 := []fleet.Software{
		{Name: "Existing Title", Version: "0.0.1", Source: "apps", BundleIdentifier: "existing.title"},
	}
	software2 := []fleet.Software{
		{Name: "Existing Title", Version: "v0.0.2", Source: "apps", BundleIdentifier: "existing.title"},
		{Name: "Existing Title", Version: "0.0.3", Source: "apps", BundleIdentifier: "existing.title"},
		{Name: "Existing Title Without Bundle", Version: "0.0.3", Source: "apps"},
		{Name: "Existing Title from windows", Version: "0.0.3", Source: "programs"},
	}

	_, err := ds.UpdateHostSoftware(ctx, host1.ID, software1)
	require.NoError(t, err)
	_, err = ds.UpdateHostSoftware(ctx, host2.ID, software2)
	require.NoError(t, err)
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	// get the ID of the windows title so we can validate that it is not re-used
	sw, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{}, fleet.TeamFilter{TeamID: host2.TeamID})
	require.NoError(t, err)
	require.Len(t, sw, 3)
	var tid uint
	for _, s := range sw {
		if s.Name == "Existing Title from windows" {
			tid = s.ID
		}
	}

	tests := []struct {
		name            string
		app             *fleet.VPPApp
		existingTitleID uint
		expectDiffID    bool
	}{
		{
			name: "title that already exists, no bundle identifier in payload",
			app: &fleet.VPPApp{
				Name:             "Existing Title",
				LatestVersion:    "0.0.1",
				BundleIdentifier: "",
			},
		},
		{
			name: "title that already exists, bundle identifier in payload",
			app: &fleet.VPPApp{
				Name:             "Existing Title",
				LatestVersion:    "0.0.2",
				BundleIdentifier: "existing.title",
			},
		},
		{
			name: "title that already exists but doesn't have a bundle identifier",
			app: &fleet.VPPApp{
				Name:             "Existing Title Without Bundle",
				LatestVersion:    "0.0.3",
				BundleIdentifier: "",
			},
		},
		{
			name: "title that already exists, no bundle identifier in DB, bundle identifier in payload",
			app: &fleet.VPPApp{
				Name:             "Existing Title Without Bundle",
				LatestVersion:    "0.0.3",
				BundleIdentifier: "new.bundle.id",
			},
		},
		{
			name: "title that already exists for windows",
			app: &fleet.VPPApp{
				Name:             "Existing Title from windows",
				LatestVersion:    "0.0.4",
				BundleIdentifier: "com.bundle.id",
			},
			existingTitleID: tid,
			expectDiffID:    true,
		},
		{
			name: "title that doesn't exist, no bundle identifier in payload",
			app: &fleet.VPPApp{
				Name:             "New Title",
				LatestVersion:    "0.1.0",
				BundleIdentifier: "",
			},
		},
		{
			name: "title that doesn't exist, with bundle identifier in payload",
			app: &fleet.VPPApp{
				Name:             "New Title",
				LatestVersion:    "0.1.0",
				BundleIdentifier: "new.title.bundle",
			},
		},
	}

	for _, platform := range fleet.AppStoreAppsPlatforms {
		// Microsoft Store titles key on the package family name, covered by the Microsoft Store tests
		if platform == fleet.WindowsPlatform {
			continue
		}
		for _, tt := range tests {
			t.Run(fmt.Sprintf("%s_%v", tt.name, platform), func(t *testing.T) {
				tt.app.Platform = platform
				var id uint
				err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
					var err error
					id, err = ds.getOrInsertSoftwareTitleForVPPApp(ctx, tx, tt.app)
					return err
				})
				require.NoError(t, err)
				require.NotEmpty(t, id)
				if tt.expectDiffID {
					require.NotEqual(t, tt.existingTitleID, id)
				}
			})
		}
	}
}

// Apple hosts inventory their apps into a per-platform source (ios_apps,
// ipados_apps, tvos_apps), each of which gets its own software title because
// additional_identifier discriminates them. Adding the same app from the App
// Store has to resolve to that platform's existing title: a lookup that ignores
// the source finds the macOS title instead, and then the insert collides with
// the real row on the bundle_identifier unique key.
func testGetOrInsertSoftwareTitleForVPPAppMatchesPlatformSource(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	for _, tc := range []struct {
		platform fleet.InstallableDevicePlatform
		source   string
	}{
		{fleet.IOSPlatform, "ios_apps"},
		{fleet.IPadOSPlatform, "ipados_apps"},
		{fleet.TVOSPlatform, "tvos_apps"},
	} {
		t.Run(string(tc.platform), func(t *testing.T) {
			bundleID := "com.example." + string(tc.platform)
			name := "Shared Name " + string(tc.platform)

			// The macOS title shares the bundle identifier, which is what an
			// unscoped lookup would wrongly match.
			macHost := test.NewHost(t, ds, "mac-"+string(tc.platform), "", "mackey-"+string(tc.platform),
				"macuuid-"+string(tc.platform), time.Now())
			_, err := ds.UpdateHostSoftware(ctx, macHost.ID, []fleet.Software{
				{Name: name, Version: "1.0", Source: "apps", BundleIdentifier: bundleID},
			})
			require.NoError(t, err)

			mdmHost := test.NewHost(t, ds, "mdm-"+string(tc.platform), "", "mdmkey-"+string(tc.platform),
				"mdmuuid-"+string(tc.platform), time.Now())
			_, err = ds.UpdateHostSoftware(ctx, mdmHost.ID, []fleet.Software{
				{Name: name, Version: "1.0", Source: tc.source, BundleIdentifier: bundleID},
			})
			require.NoError(t, err)
			require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
			require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

			var wantTitleID uint
			require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &wantTitleID,
				`SELECT id FROM software_titles WHERE bundle_identifier = ? AND source = ?`, bundleID, tc.source))

			var gotTitleID uint
			require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
				var err error
				gotTitleID, err = ds.getOrInsertSoftwareTitleForVPPApp(ctx, tx, &fleet.VPPApp{
					Name:             name,
					BundleIdentifier: bundleID,
					Platform:         tc.platform,
				})
				return err
			}))
			require.Equal(t, wantTitleID, gotTitleID)
		})
	}
}

func testDeleteVPPAssignedToPolicy(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	test.CreateInsertGlobalVPPToken(t, ds)

	va1, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, ptr.Uint(0), va1.TitleID)
	require.NoError(t, err)

	p1, err := ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, nil, fleet.PolicyPayload{
		Name:           "p1",
		Query:          "SELECT 1;",
		VPPAppsTeamsID: &meta.VPPAppsTeamsID,
	})
	require.NoError(t, err)

	err = ds.DeleteVPPAppFromTeam(ctx, new(uint(0)), va1.VPPAppID, nil)
	require.Error(t, err)
	require.ErrorIs(t, err, errDeleteInstallerWithAssociatedInstallPolicy)

	_, err = ds.DeleteTeamPolicies(ctx, fleet.PolicyNoTeamID, []uint{p1.ID})
	require.NoError(t, err)

	err = ds.DeleteVPPAppFromTeam(ctx, new(uint(0)), va1.VPPAppID, nil)
	require.NoError(t, err)
}

func testVPPTokenTeamAssignment(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Create a couple of teams
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1" + t.Name()})
	require.NoError(t, err)

	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2" + t.Name()})
	require.NoError(t, err)

	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "vpp_org"+t.Name(), "vpp location"+t.Name())
	require.NoError(t, err)
	tok1, err := ds.InsertVPPToken(ctx, dataToken)
	assert.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{})
	assert.NoError(t, err)

	// Insert some VPP apps for no team
	app1 := &fleet.VPPApp{Name: "vpp_app_1", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "1", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b1"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app1, nil, nil)
	require.NoError(t, err)
	app2 := &fleet.VPPApp{Name: "vpp_app_2", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "2", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b2"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app2, nil, nil)
	require.NoError(t, err)
	app3 := &fleet.VPPApp{Name: "vpp_app_3", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "3", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b3"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app3, nil, nil)
	require.NoError(t, err)
	app4 := &fleet.VPPApp{Name: "vpp_app_4", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "4", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b4"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app4, nil, nil)
	require.NoError(t, err)

	assigned, err := ds.GetAssignedVPPApps(ctx, &team1.ID)
	require.NoError(t, err)
	require.Empty(t, assigned)

	assigned, err = ds.GetAssignedVPPApps(ctx, &team2.ID)
	require.NoError(t, err)
	require.Empty(t, assigned)

	// assign app1 and app2 to team1
	_, err = ds.SetTeamVPPApps(ctx, &team1.ID, []fleet.VPPAppTeam{
		{VPPAppID: app1.VPPAppID, VPPTokenID: &tok1.ID, InstallDuringSetup: new(true)},
		{VPPAppID: app2.VPPAppID, VPPTokenID: &tok1.ID, SelfService: true},
	}, nil)
	require.NoError(t, err)

	assigned, err = ds.GetAssignedVPPApps(ctx, &team1.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 2)
	assert.Contains(t, assigned, app1.VPPAppID)
	assert.Contains(t, assigned, app2.VPPAppID)
	assert.True(t, assigned[app2.VPPAppID].SelfService)
	assert.True(t, *assigned[app1.VPPAppID].InstallDuringSetup)

	// assign token to team1 and team 2 explicitly
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{team1.ID, team2.ID})
	require.NoError(t, err)

	// team1 should still have its apps
	assigned, err = ds.GetAssignedVPPApps(ctx, &team1.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 2)
	assert.Contains(t, assigned, app1.VPPAppID)
	assert.Contains(t, assigned, app2.VPPAppID)
	assert.True(t, assigned[app2.VPPAppID].SelfService)
	assert.True(t, *assigned[app1.VPPAppID].InstallDuringSetup)

	// assign token to just team2
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{team2.ID})
	require.NoError(t, err)
	// team1 should no longer have its apps, since the token was removed
	assigned, err = ds.GetAssignedVPPApps(ctx, &team1.ID)
	require.NoError(t, err)
	require.Empty(t, assigned)

	// a second token on team2 leaves the first token's apps alone, in both directions
	dataToken2, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "vpp_org2"+t.Name(), "vpp location2"+t.Name())
	require.NoError(t, err)
	tok2, err := ds.InsertVPPToken(ctx, dataToken2)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok2.ID, []uint{team2.ID})
	require.NoError(t, err)

	// the app binds to the token on the incoming app
	_, err = ds.SetTeamVPPApps(ctx, &team2.ID, []fleet.VPPAppTeam{{VPPAppID: app3.VPPAppID, VPPTokenID: &tok1.ID}}, nil)
	require.NoError(t, err)
	var boundTokenID uint
	require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &boundTokenID,
		`SELECT vpp_token_id FROM vpp_apps_teams WHERE team_id = ? AND adam_id = ?`, team2.ID, app3.AdamID))
	require.Equal(t, tok1.ID, boundTokenID)

	_, err = ds.UpdateVPPTokenTeams(ctx, tok2.ID, nil)
	require.NoError(t, err)
	assigned, err = ds.GetAssignedVPPApps(ctx, &team2.ID)
	require.NoError(t, err)
	require.Contains(t, assigned, app3.VPPAppID)

	// removing the second token from a fleet it holds with the first token keeps the first token's apps
	_, err = ds.UpdateVPPTokenTeams(ctx, tok2.ID, []uint{team2.ID})
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok2.ID, []uint{team1.ID})
	require.NoError(t, err)
	assigned, err = ds.GetAssignedVPPApps(ctx, &team2.ID)
	require.NoError(t, err)
	require.Contains(t, assigned, app3.VPPAppID)

	// removing the first token from the fleet deletes the apps bound to it
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{team1.ID})
	require.NoError(t, err)
	assigned, err = ds.GetAssignedVPPApps(ctx, &team2.ID)
	require.NoError(t, err)
	require.Empty(t, assigned)
}

func testSetTeamVPPAppsKeepsExistingToken(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "keeps-token" + t.Name()})
	require.NoError(t, err)

	insertToken := func(org, location string) *fleet.VPPTokenDB {
		data, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), org, location)
		require.NoError(t, err)
		tok, err := ds.InsertVPPToken(ctx, data)
		require.NoError(t, err)
		tok, err = ds.UpdateVPPTokenTeams(ctx, tok.ID, []uint{})
		require.NoError(t, err)
		return tok
	}
	tok1 := insertToken("org1"+t.Name(), "location1"+t.Name())
	tok2 := insertToken("org2"+t.Name(), "location2"+t.Name())

	app := &fleet.VPPApp{Name: "vpp_app_1", AdamID: "1", Platform: fleet.IOSPlatform, BundleIdentifier: "b1"}
	require.NoError(t, ds.BatchInsertVPPApps(ctx, []*fleet.VPPApp{app}))

	boundToken := func() uint {
		var id uint
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &id,
			`SELECT vpp_token_id FROM vpp_apps_teams WHERE team_id = ? AND adam_id = ?`, team.ID, app.AdamID))
		return id
	}

	// a new row takes the token of the incoming app, not the first-added token of the fleet
	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{{VPPAppID: app.VPPAppID, VPPTokenID: &tok2.ID}}, map[string]uint{})
	require.NoError(t, err)
	require.Equal(t, tok2.ID, boundToken())

	// an existing row keeps its token when the incoming app carries another one, and still takes the other changes
	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{{VPPAppID: app.VPPAppID, VPPTokenID: &tok1.ID, SelfService: true}}, map[string]uint{})
	require.NoError(t, err)
	require.Equal(t, tok2.ID, boundToken())
	assigned, err := ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	require.True(t, assigned[app.VPPAppID].SelfService)
	require.Equal(t, tok2.ID, *assigned[app.VPPAppID].VPPTokenID)
}

func testSetTeamVPPAppsWithLabels(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Create a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "vpp_app_labels" + t.Name()})
	require.NoError(t, err)

	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Org"+t.Name(), "Location"+t.Name())
	require.NoError(t, err)
	tok1, err := ds.InsertVPPToken(ctx, dataToken)
	assert.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{})
	assert.NoError(t, err)

	// Create some labels
	label1, err := ds.NewLabel(ctx, &fleet.Label{
		Name:        "label1" + t.Name(),
		Description: "a label",
		Query:       "select 1 from processes;",
		Platform:    "darwin",
	})
	require.NoError(t, err)

	label2, err := ds.NewLabel(ctx, &fleet.Label{
		Name:        "label2" + t.Name(),
		Description: "a label",
		Query:       "select 2 from processes;",
		Platform:    "darwin",
	})
	require.NoError(t, err)

	app1 := &fleet.VPPApp{Name: "vpp_app_1", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "1", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b1"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app1, nil, nil)
	require.NoError(t, err)

	app2 := &fleet.VPPApp{Name: "vpp_app_2", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "2", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b2"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app2, nil, nil)
	require.NoError(t, err)

	assigned, err := ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 0)

	app1.VPPAppTeam = fleet.VPPAppTeam{VPPAppID: app1.VPPAppID, ValidatedLabels: &fleet.LabelIdentsWithScope{
		LabelScope: fleet.LabelScopeIncludeAny,
		ByName: map[string]fleet.LabelIdent{
			label1.Name: {
				LabelID:   label1.ID,
				LabelName: label1.Name,
			},
			label2.Name: {
				LabelID:   label2.ID,
				LabelName: label2.Name,
			},
		},
	}}

	app2.VPPAppTeam = fleet.VPPAppTeam{VPPAppID: app2.VPPAppID, ValidatedLabels: &fleet.LabelIdentsWithScope{
		LabelScope: fleet.LabelScopeExcludeAny,
		ByName: map[string]fleet.LabelIdent{
			label1.Name: {
				LabelID:   label1.ID,
				LabelName: label1.Name,
			},
			label2.Name: {
				LabelID:   label2.ID,
				LabelName: label2.Name,
			},
		},
	}}

	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{
		app1.VPPAppTeam,
		app2.VPPAppTeam,
	}, nil)
	require.NoError(t, err)

	assigned, err = ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 2)

	app1Meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team.ID, app1.TitleID)
	require.NoError(t, err)

	app2Meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team.ID, app2.TitleID)
	require.NoError(t, err)

	require.Len(t, app1Meta.LabelsIncludeAny, 2)
	require.Len(t, app1Meta.LabelsExcludeAny, 0)
	require.Len(t, app1Meta.LabelsIncludeAll, 0)
	for _, l := range app1Meta.LabelsIncludeAny {
		_, ok := app1.VPPAppTeam.ValidatedLabels.ByName[l.LabelName]
		require.True(t, ok)
	}

	require.Len(t, app2Meta.LabelsExcludeAny, 2)
	require.Len(t, app2Meta.LabelsIncludeAny, 0)
	require.Len(t, app2Meta.LabelsIncludeAll, 0)
	for _, l := range app2Meta.LabelsExcludeAny {
		_, ok := app2.VPPAppTeam.ValidatedLabels.ByName[l.LabelName]
		require.True(t, ok)
	}

	// switch label types
	app1.VPPAppTeam = fleet.VPPAppTeam{VPPAppID: app1.VPPAppID, ValidatedLabels: &fleet.LabelIdentsWithScope{
		LabelScope: fleet.LabelScopeExcludeAny,
		ByName: map[string]fleet.LabelIdent{
			label1.Name: {
				LabelID:   label1.ID,
				LabelName: label1.Name,
			},
			label2.Name: {
				LabelID:   label2.ID,
				LabelName: label2.Name,
			},
		},
	}}

	app2.VPPAppTeam = fleet.VPPAppTeam{VPPAppID: app2.VPPAppID, ValidatedLabels: &fleet.LabelIdentsWithScope{
		LabelScope: fleet.LabelScopeIncludeAny,
		ByName: map[string]fleet.LabelIdent{
			label1.Name: {
				LabelID:   label1.ID,
				LabelName: label1.Name,
			},
			label2.Name: {
				LabelID:   label2.ID,
				LabelName: label2.Name,
			},
		},
	}}

	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{
		app1.VPPAppTeam,
		app2.VPPAppTeam,
	}, nil)
	require.NoError(t, err)

	assigned, err = ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 2)

	app1Meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team.ID, app1.TitleID)
	require.NoError(t, err)

	app2Meta, err = ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team.ID, app2.TitleID)
	require.NoError(t, err)

	require.Len(t, app1Meta.LabelsIncludeAny, 0)
	require.Len(t, app1Meta.LabelsExcludeAny, 2)
	require.Len(t, app1Meta.LabelsIncludeAll, 0)
	for _, l := range app1Meta.LabelsExcludeAny {
		_, ok := app1.VPPAppTeam.ValidatedLabels.ByName[l.LabelName]
		require.True(t, ok)
	}

	require.Len(t, app2Meta.LabelsExcludeAny, 0)
	require.Len(t, app2Meta.LabelsIncludeAny, 2)
	require.Len(t, app2Meta.LabelsIncludeAll, 0)
	for _, l := range app2Meta.LabelsIncludeAny {
		_, ok := app2.VPPAppTeam.ValidatedLabels.ByName[l.LabelName]
		require.True(t, ok)
	}
}

func testGetAllVPPApps(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Org"+t.Name(), "Location"+t.Name())
	require.NoError(t, err)
	tok1, err := ds.InsertVPPToken(ctx, dataToken)
	assert.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{})
	assert.NoError(t, err)

	app1 := &fleet.VPPApp{Name: "vpp_app_1", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "1", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b1"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app1, nil, nil)
	require.NoError(t, err)

	app2 := &fleet.VPPApp{Name: "vpp_app_2", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "2", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b2"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app2, nil, nil)
	require.NoError(t, err)

	app3 := &fleet.VPPApp{Name: "vpp_app_3", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "3", Platform: fleet.MacOSPlatform}}, BundleIdentifier: "b3"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app3, nil, nil)
	require.NoError(t, err)

	// Include an Android app. it shouldn't show up since this is an Apple-only operation.
	app4 := &fleet.VPPApp{Name: "vpp_app_4", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "com.an.android.app", Platform: fleet.AndroidPlatform}}, BundleIdentifier: "com.an.android.app"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app4, nil, nil)
	require.NoError(t, err)

	// this method doesn't pull the VPPAppTeamID
	app1.AppTeamID = 0
	app2.AppTeamID = 0
	app3.AppTeamID = 0

	apps, err := ds.GetAllVPPApps(ctx)
	require.NoError(t, err)

	require.Equal(t, apps, []*fleet.VPPApp{app1, app2, app3})
}

func testGetUnverifiedVPPInstallsForHost(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	test.CreateInsertGlobalVPPToken(t, ds)

	va1, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	vpp1 := va1.VPPAppID

	va2, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.app.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_2", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	vpp2 := va2.VPPAppID

	va3, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp3", BundleIdentifier: "com.app.vpp3",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_3", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	vpp3 := va3.VPPAppID

	h1, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "macos-test-1",
		OsqueryHostID:  ptr.String("osquery-macos-1"),
		NodeKey:        ptr.String("node-key-macos-1"),
		UUID:           uuid.NewString(),
		Platform:       "darwin",
		HardwareSerial: "654321a",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, h1, false)

	// queue a script run before, to make the vpp installs get activated together
	script, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{HostID: h1.ID, ScriptContents: "echo"})
	require.NoError(t, err)
	cmdUUID1 := createVPPAppInstallRequest(t, ds, h1, vpp1.AdamID, nil)
	cmdUUID2 := createVPPAppInstallRequest(t, ds, h1, vpp2.AdamID, nil)
	cmdUUID3 := createVPPAppInstallRequest(t, ds, h1, vpp3.AdamID, nil)
	_, _, err = ds.SetHostScriptExecutionResult(ctx, &fleet.HostScriptResultPayload{HostID: h1.ID, ExecutionID: script.ExecutionID}, nil)
	require.NoError(t, err)

	createVPPAppInstallResult(t, ds, h1, cmdUUID1, "Acknowledged")
	createVPPAppInstallResult(t, ds, h1, cmdUUID2, "Acknowledged")
	createVPPAppInstallResult(t, ds, h1, cmdUUID3, "Acknowledged")

	for _, step := range []struct {
		installUUID string
		before      int
		after       int
	}{
		{installUUID: cmdUUID1, before: 3, after: 2},
		{installUUID: cmdUUID2, before: 2, after: 1},
		{installUUID: cmdUUID3, before: 1, after: 0},
	} {

		x, err := ds.GetUnverifiedVPPInstallsForHost(ctx, h1.UUID)
		require.NoError(t, err)
		assert.Len(t, x, step.before)

		err = ds.SetVPPInstallAsVerified(ctx, h1.ID, step.installUUID, fleet.VerifySoftwareInstallCommandUUID())
		require.NoError(t, err)

		x, err = ds.GetUnverifiedVPPInstallsForHost(ctx, h1.UUID)
		require.NoError(t, err)
		assert.Len(t, x, step.after)
	}

	// acknowledge a new install, it should be returned until it is canceled
	cmdUUID4 := createVPPAppInstallRequest(t, ds, h1, vpp1.AdamID, nil)
	createVPPAppInstallResult(t, ds, h1, cmdUUID4, "Acknowledged")

	unverified, err := ds.GetUnverifiedVPPInstallsForHost(ctx, h1.UUID)
	require.NoError(t, err)
	require.Len(t, unverified, 1)
	require.Equal(t, cmdUUID4, unverified[0].InstallCommandUUID)

	ExecAdhocSQL(t, ds, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, `UPDATE host_vpp_software_installs SET canceled = 1 WHERE command_uuid = ?`, cmdUUID4)
		return err
	})
	unverified, err = ds.GetUnverifiedVPPInstallsForHost(ctx, h1.UUID)
	require.NoError(t, err)
	require.Empty(t, unverified)
}

func testSoftwareTitleDisplayNameVPP(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	test.CreateInsertGlobalVPPToken(t, ds)

	va1, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	titleID := va1.TitleID

	// Display name is empty by default
	titles, _, _, err := ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{TeamID: ptr.Uint(0)},
		fleet.TeamFilter{User: &fleet.User{
			GlobalRole: ptr.String(fleet.RoleAdmin),
		}},
	)
	require.NoError(t, err)
	assert.Len(t, titles, 1)
	assert.Empty(t, titles[0].DisplayName)

	title, err := ds.SoftwareTitleByID(ctx, titleID, ptr.Uint(0), fleet.TeamFilter{})
	require.NoError(t, err)
	assert.Empty(t, title.DisplayName)

	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID:    fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform},
			DisplayName: ptr.String("vpp_update1"),
		},
	}, nil, nil)
	require.NoError(t, err)

	// Display name entry should be in join table
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		type result struct {
			DisplayName     string `db:"display_name"`
			SoftwareTitleID uint   `db:"software_title_id"`
			TeamID          uint   `db:"team_id"`
		}
		var r []result

		err := sqlx.SelectContext(ctx, q, &r, "SELECT display_name, software_title_id, team_id FROM software_title_display_names")
		require.NoError(t, err)

		assert.Len(t, r, 1)
		assert.Equal(t, r[0], result{"vpp_update1", titleID, 0})
		return nil
	})

	// List contains display name
	titles, _, _, err = ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{TeamID: ptr.Uint(0)},
		fleet.TeamFilter{User: &fleet.User{
			GlobalRole: ptr.String(fleet.RoleAdmin),
		}},
	)
	require.NoError(t, err)
	assert.Len(t, titles, 1)
	assert.Equal(t, "vpp_update1", titles[0].DisplayName)

	// Entity contains display name
	title, err = ds.SoftwareTitleByID(ctx, titleID, ptr.Uint(0), fleet.TeamFilter{})
	require.NoError(t, err)
	assert.Equal(t, "vpp_update1", title.DisplayName)

	// Update the display name again, should see the change
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID:    fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform},
			DisplayName: ptr.String("vpp_update2"),
		},
	}, nil, nil)
	require.NoError(t, err)

	// List contains display name
	titles, _, _, err = ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{TeamID: ptr.Uint(0)},
		fleet.TeamFilter{User: &fleet.User{
			GlobalRole: ptr.String(fleet.RoleAdmin),
		}},
	)
	require.NoError(t, err)
	assert.Len(t, titles, 1)
	assert.Equal(t, "vpp_update2", titles[0].DisplayName)

	// Entity contains display name
	title, err = ds.SoftwareTitleByID(ctx, titleID, ptr.Uint(0), fleet.TeamFilter{})
	require.NoError(t, err)
	assert.Equal(t, "vpp_update2", title.DisplayName)

	// Update display name to be empty
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{
			DisplayName: ptr.String(""),
			VPPAppID:    fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform},
		},
	}, nil, nil)
	require.NoError(t, err)

	// List contains display name
	titles, _, _, err = ds.ListSoftwareTitles(
		ctx,
		fleet.SoftwareTitleListOptions{TeamID: ptr.Uint(0)},
		fleet.TeamFilter{User: &fleet.User{
			GlobalRole: ptr.String(fleet.RoleAdmin),
		}},
	)
	require.NoError(t, err)
	assert.Len(t, titles, 1)
	assert.Empty(t, titles[0].DisplayName)

	// Entity contains display name
	title, err = ds.SoftwareTitleByID(ctx, titleID, ptr.Uint(0), fleet.TeamFilter{})
	require.NoError(t, err)
	assert.Empty(t, title.DisplayName)

	// Delete vpp app, display name should be deleted
	err = ds.DeleteVPPAppFromTeam(ctx, new(uint(0)), fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}, nil)
	require.NoError(t, err)
	_, err = ds.getSoftwareTitleDisplayName(ctx, 0, titleID)
	require.ErrorContains(t, err, "not found")
}

func testAndroidVPPAppStatus(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// create a few android devices, including one on a team
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 1"})
	require.NoError(t, err)

	host1 := createAndroidHost(uuid.NewString())
	host1, err = ds.NewAndroidHost(ctx, host1, false)
	require.NoError(t, err)

	host2 := createAndroidHost(uuid.NewString())
	host2, err = ds.NewAndroidHost(ctx, host2, false)
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm.ID, []uint{host2.Host.ID}))
	require.NoError(t, err)
	host2.Host.TeamID = &tm.ID

	host3 := createAndroidHost(uuid.NewString())
	host3, err = ds.NewAndroidHost(ctx, host3, false)
	require.NoError(t, err)

	// create no-team app
	va1, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "com.app.vpp1", Platform: fleet.AndroidPlatform}, SelfService: true},
	}, nil, nil)
	require.NoError(t, err)
	vpp1, titleID1 := va1.VPPAppID, va1.TitleID

	// create team app
	va2, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.app.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "com.app.vpp2", Platform: fleet.AndroidPlatform}, SelfService: true},
	}, &tm.ID, nil)
	require.NoError(t, err)
	vpp2, titleID2 := va2.VPPAppID, va2.TitleID

	installs, err := ds.ListHostMDMAndroidVPPAppsPendingInstallWithVersion(ctx, host1.Host.UUID, 100)
	require.NoError(t, err)
	require.Len(t, installs, 0)

	// unknown host uuid returns nothing
	installs, err = ds.ListHostMDMAndroidVPPAppsPendingInstallWithVersion(ctx, "no-such-uuid", 1)
	require.NoError(t, err)
	require.Len(t, installs, 0)

	// insert pending install for no-team app on host1
	cmdVpp1 := uuid.NewString()
	err = ds.InsertAndroidSetupExperienceSoftwareInstall(ctx, &fleet.HostAndroidVPPSoftwareInstall{
		HostID:            host1.Host.ID,
		AdamID:            vpp1.AdamID,
		CommandUUID:       cmdVpp1,
		AssociatedEventID: "1",
		VPPAppTeamID:      va1.AppTeamID,
	})
	require.NoError(t, err)

	// requesting pending installs with any version equal or greater returns it
	installs, err = ds.ListHostMDMAndroidVPPAppsPendingInstallWithVersion(ctx, host1.Host.UUID, 1)
	require.NoError(t, err)
	require.Len(t, installs, 1)
	require.Equal(t, cmdVpp1, installs[0].CommandUUID)
	// the service fails an install left unreported for too long, based on this age
	require.NotNil(t, installs[0].CreatedAt)
	require.WithinDuration(t, time.Now(), *installs[0].CreatedAt, time.Minute)

	installs, err = ds.ListHostMDMAndroidVPPAppsPendingInstallWithVersion(ctx, host1.Host.UUID, 3)
	require.NoError(t, err)
	require.Len(t, installs, 1)
	require.Equal(t, cmdVpp1, installs[0].CommandUUID)

	// smaller version doesn't return it
	installs, err = ds.ListHostMDMAndroidVPPAppsPendingInstallWithVersion(ctx, host1.Host.UUID, 0)
	require.NoError(t, err)
	require.Len(t, installs, 0)

	// insert pending install for team app on host2
	cmdVpp2 := uuid.NewString()
	err = ds.InsertAndroidSetupExperienceSoftwareInstall(ctx, &fleet.HostAndroidVPPSoftwareInstall{
		HostID:            host2.Host.ID,
		AdamID:            vpp2.AdamID,
		CommandUUID:       cmdVpp2,
		AssociatedEventID: "123",
		VPPAppTeamID:      va2.AppTeamID,
	})
	require.NoError(t, err)

	installs, err = ds.ListHostMDMAndroidVPPAppsPendingInstallWithVersion(ctx, host2.Host.UUID, 3)
	require.NoError(t, err)
	require.Len(t, installs, 0)

	installs, err = ds.ListHostMDMAndroidVPPAppsPendingInstallWithVersion(ctx, host2.Host.UUID, 123)
	require.NoError(t, err)
	require.Len(t, installs, 1)
	require.Equal(t, cmdVpp2, installs[0].CommandUUID)

	// insert pending install for no-team app on host3
	cmdVpp3 := uuid.NewString()
	err = ds.InsertAndroidSetupExperienceSoftwareInstall(ctx, &fleet.HostAndroidVPPSoftwareInstall{
		HostID:            host3.Host.ID,
		AdamID:            vpp1.AdamID,
		CommandUUID:       cmdVpp3,
		AssociatedEventID: "1",
		VPPAppTeamID:      va1.AppTeamID,
	})
	require.NoError(t, err)

	// list software available for install on no-team
	tmFilter := fleet.TeamFilter{User: test.UserAdmin}
	titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: ptr.Uint(0), Platform: "android", AvailableForInstall: true}, tmFilter)
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Equal(t, titleID1, titles[0].ID)
	require.Len(t, titles[0].AppStoreApps, 1)
	require.Equal(t, titles[0].AppStoreApps[0].AppStoreID, vpp1.AdamID)

	// list software available for install on team
	titles, _, _, err = ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &tm.ID, Platform: "android", AvailableForInstall: true}, tmFilter)
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Equal(t, titleID2, titles[0].ID)
	require.Len(t, titles[0].AppStoreApps, 1)
	require.Equal(t, titles[0].AppStoreApps[0].AppStoreID, vpp2.AdamID)

	// list host software, should show as pending
	hostTitles, _, err := ds.ListHostSoftware(ctx, host1.Host, fleet.HostSoftwareTitleListOptions{IncludeAvailableForInstall: true})
	require.NoError(t, err)
	require.Len(t, hostTitles, 1)
	require.NotNil(t, hostTitles[0].AppStoreApp)
	require.Equal(t, vpp1.AdamID, hostTitles[0].AppStoreApp.AppStoreID)
	require.NotNil(t, hostTitles[0].Status)
	require.Equal(t, fleet.SoftwareInstallPending, *hostTitles[0].Status)

	hostTitles, _, err = ds.ListHostSoftware(ctx, host2.Host, fleet.HostSoftwareTitleListOptions{IncludeAvailableForInstall: true})
	require.NoError(t, err)
	require.Len(t, hostTitles, 1)
	require.NotNil(t, hostTitles[0].AppStoreApp)
	require.Equal(t, vpp2.AdamID, hostTitles[0].AppStoreApp.AppStoreID)
	require.NotNil(t, hostTitles[0].Status)
	require.Equal(t, fleet.SoftwareInstallPending, *hostTitles[0].Status)

	// bulk-set nothing as verified
	err = ds.BulkSetVPPInstallsAsVerified(ctx, host1.Host.ID, []string{})
	require.NoError(t, err)

	summaries, err := ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 2}, summaries[va1.AppTeamID])

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va2.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 1}, summaries[va2.AppTeamID])

	// mark vpp1 as installed on host1
	err = ds.BulkSetVPPInstallsAsVerified(ctx, host1.Host.ID, []string{cmdVpp1})
	require.NoError(t, err)

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va1.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 1, Installed: 1}, summaries[va1.AppTeamID])

	// mark vpp2 as failed on host2
	err = ds.BulkSetVPPInstallsAsFailed(ctx, host2.Host.ID, []string{cmdVpp2})
	require.NoError(t, err)

	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: va2.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Failed: 1}, summaries[va2.AppTeamID])

	// get vpp command result for an android command returns nothing (but doesn't fail)
	res, err := ds.GetVPPCommandResults(ctx, cmdVpp1, host1.Host.UUID)
	require.NoError(t, err)
	require.Nil(t, res)

	// set an unknown host install or an unknown app ID as pending due to config change has no effect
	err = ds.SetAndroidAppInstallPendingApplyConfig(ctx, "no-such-host", vpp1.AdamID, 123)
	require.NoError(t, err)
	err = ds.SetAndroidAppInstallPendingApplyConfig(ctx, host1.Host.UUID, "no-such-app-id", 123)
	require.NoError(t, err)

	// list hosts filtering by vpp1 installed status
	hosts, err := ds.ListHosts(ctx, tmFilter, fleet.HostListOptions{SoftwareTitleIDFilter: &titleID1, SoftwareStatusFilter: new(fleet.SoftwareInstalled)})
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, host1.Host.ID, hosts[0].ID)

	// list hosts filtering by vpp2 failed status
	hosts, err = ds.ListHosts(ctx, tmFilter, fleet.HostListOptions{TeamFilter: &tm.ID, SoftwareTitleIDFilter: &titleID2, SoftwareStatusFilter: new(fleet.SoftwareInstallFailed)})
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, host2.Host.ID, hosts[0].ID)

	// list hosts filtering by vpp2 pending status
	hosts, err = ds.ListHosts(ctx, tmFilter, fleet.HostListOptions{TeamFilter: &tm.ID, SoftwareTitleIDFilter: &titleID2, SoftwareStatusFilter: new(fleet.SoftwareInstallPending)})
	require.NoError(t, err)
	require.Len(t, hosts, 0)

	// list hosts filtering by vpp1 pending status
	hosts, err = ds.ListHosts(ctx, tmFilter, fleet.HostListOptions{TeamFilter: nil, SoftwareTitleIDFilter: &titleID1, SoftwareStatusFilter: new(fleet.SoftwareInstallPending)})
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, host3.Host.ID, hosts[0].ID)

	// set vpp1 as pending due to config change on host1
	err = ds.SetAndroidAppInstallPendingApplyConfig(ctx, host1.Host.UUID, vpp1.AdamID, 123)
	require.NoError(t, err)

	// now nothing is returned for Installed for vpp1
	hosts, err = ds.ListHosts(ctx, tmFilter, fleet.HostListOptions{SoftwareTitleIDFilter: &titleID1, SoftwareStatusFilter: new(fleet.SoftwareInstalled)})
	require.NoError(t, err)
	require.Len(t, hosts, 0)

	// and host1 is returned for pending for vpp1
	hosts, err = ds.ListHosts(ctx, tmFilter, fleet.HostListOptions{TeamFilter: nil, SoftwareTitleIDFilter: &titleID1, SoftwareStatusFilter: new(fleet.SoftwareInstallPending), ListOptions: fleet.ListOptions{OrderKey: "id"}})
	require.NoError(t, err)
	require.Len(t, hosts, 2)
	require.Equal(t, host1.Host.ID, hosts[0].ID)
	require.Equal(t, host3.Host.ID, hosts[1].ID)

	// set vpp2 as pending due to config change on host2
	err = ds.SetAndroidAppInstallPendingApplyConfig(ctx, host2.Host.UUID, vpp2.AdamID, 123)
	require.NoError(t, err)

	// has no effect because the install was failed, it stays failed
	// list hosts filtering by vpp2 failed status
	hosts, err = ds.ListHosts(ctx, tmFilter, fleet.HostListOptions{TeamFilter: &tm.ID, SoftwareTitleIDFilter: &titleID2, SoftwareStatusFilter: new(fleet.SoftwareInstallFailed)})
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, host2.Host.ID, hosts[0].ID)
}

func testAndroidVPPLatestFailedInstall(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host := createAndroidHost(uuid.NewString())
	host, err := ds.NewAndroidHost(ctx, host, false)
	require.NoError(t, err)
	otherHost := createAndroidHost(uuid.NewString())
	otherHost, err = ds.NewAndroidHost(ctx, otherHost, false)
	require.NoError(t, err)

	newApp := func(adamID string) *fleet.VPPApp {
		app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name: adamID, BundleIdentifier: adamID,
			AdamID: adamID, Platform: fleet.AndroidPlatform,
		}, nil, nil)
		require.NoError(t, err)
		return app
	}
	reinstalled, failed, canceled := newApp("com.app.reinstalled"), newApp("com.app.failed"), newApp("com.app.canceled")
	removed, previousEnrollment := newApp("com.app.removed"), newApp("com.app.previous.enrollment")

	insertInstall := func(hostID uint, app *fleet.VPPApp) string {
		cmdUUID := uuid.NewString()
		require.NoError(t, ds.InsertAndroidSetupExperienceSoftwareInstall(ctx, &fleet.HostAndroidVPPSoftwareInstall{
			HostID: hostID, AdamID: app.AdamID, CommandUUID: cmdUUID, AssociatedEventID: "1", VPPAppTeamID: app.AppTeamID,
		}))
		return cmdUUID
	}
	listFailed := func(hostID uint) []string {
		installs, err := ds.ListHostMDMAndroidVPPAppsLatestFailedInstall(ctx, hostID)
		require.NoError(t, err)
		var cmdUUIDs []string
		for _, install := range installs {
			cmdUUIDs = append(cmdUUIDs, install.CommandUUID)
		}
		return cmdUUIDs
	}

	// A failure replaced by a later install (as on re-enrollment) is not returned.
	reinstalledFailedCmd := insertInstall(host.Host.ID, reinstalled)
	require.NoError(t, ds.BulkSetVPPInstallsAsFailed(ctx, host.Host.ID, []string{reinstalledFailedCmd}))
	insertInstall(host.Host.ID, reinstalled)

	// A canceled or removed install after a failure doesn't hide it, as in the host software status.
	failedCmd := insertInstall(host.Host.ID, failed)
	canceledFailedCmd := insertInstall(host.Host.ID, canceled)
	removedFailedCmd := insertInstall(host.Host.ID, removed)
	otherHostFailedCmd := insertInstall(otherHost.Host.ID, failed)
	// A failure from before the host's current enrollment is not returned.
	previousEnrollmentFailedCmd := insertInstall(host.Host.ID, previousEnrollment)
	require.NoError(t, ds.BulkSetVPPInstallsAsFailed(ctx, host.Host.ID,
		[]string{failedCmd, canceledFailedCmd, removedFailedCmd, otherHostFailedCmd, previousEnrollmentFailedCmd}))
	canceledCmd := insertInstall(host.Host.ID, canceled)
	removedCmd := insertInstall(host.Host.ID, removed)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(ctx, `UPDATE host_vpp_software_installs SET canceled = 1 WHERE command_uuid = ?`, canceledCmd); err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx, `UPDATE host_vpp_software_installs SET removed = 1 WHERE command_uuid = ?`, removedCmd); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx, `UPDATE host_vpp_software_installs SET created_at = created_at - INTERVAL 1 HOUR WHERE command_uuid = ?`,
			previousEnrollmentFailedCmd)
		return err
	})

	require.ElementsMatch(t, []string{failedCmd, canceledFailedCmd, removedFailedCmd}, listFailed(host.Host.ID))
	require.Equal(t, []string{otherHostFailedCmd}, listFailed(otherHost.Host.ID))
	require.Empty(t, listFailed(otherHost.Host.ID+1000))

	hostStatus := func(app *fleet.VPPApp) fleet.SoftwareInstallerStatus {
		titles, _, err := ds.ListHostSoftware(ctx, host.Host, fleet.HostSoftwareTitleListOptions{IncludeAvailableForInstall: true})
		require.NoError(t, err)
		for _, title := range titles {
			if title.AppStoreApp != nil && title.AppStoreApp.AppStoreID == app.AdamID {
				require.NotNil(t, title.Status)
				return *title.Status
			}
		}
		require.FailNow(t, "app not in host software", app.AdamID)
		return ""
	}
	require.Equal(t, fleet.SoftwareInstallFailed, hostStatus(failed))

	// Verifying a failed install clears the failure, so the host shows it installed.
	require.NoError(t, ds.BulkSetVPPInstallsAsVerified(ctx, host.Host.ID, []string{failedCmd}))
	require.Equal(t, fleet.SoftwareInstalled, hostStatus(failed))
	require.ElementsMatch(t, []string{canceledFailedCmd, removedFailedCmd}, listFailed(host.Host.ID))
	require.Equal(t, []string{otherHostFailedCmd}, listFailed(otherHost.Host.ID))

	summaries, err := ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: failed.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Installed: 1, Failed: 1}, summaries[failed.AppTeamID])
}

func testGetVPPAppInstallStatusByCommandUUID(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// team
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	// Create VPP token for the team
	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Test org"+t.Name(), "Test location"+t.Name())
	require.NoError(t, err)
	tok1, err := ds.InsertVPPToken(ctx, dataToken)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{tm.ID})
	require.NoError(t, err)

	// user
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// create host
	host := test.NewHost(t, ds, "host1", "", "host1key", "host1uuid", time.Now(), test.WithPlatform("darwin"))
	nanoEnroll(t, ds, host, false)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm.ID, []uint{host.ID}))
	require.NoError(t, err)
	host.TeamID = &tm.ID

	// create host2 with different UUID and hostname
	host2 := test.NewHost(t, ds, "host2", "", "host2key", "host2uuid", time.Now(), test.WithPlatform("darwin"))
	nanoEnroll(t, ds, host2, false)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm.ID, []uint{host2.ID}))
	require.NoError(t, err)
	host2.TeamID = &tm.ID

	vPPApp := &fleet.VPPApp{
		VPPAppTeam:       fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_1", Platform: fleet.MacOSPlatform}},
		Name:             "vpp1",
		BundleIdentifier: "com.app.vpp1",
		LatestVersion:    "1.0.0",
	}
	va1, err := ds.InsertVPPAppWithTeam(ctx, vPPApp, &tm.ID, nil)
	require.NoError(t, err)
	vpp1 := va1.AdamID
	// Insert software entry for vpp app
	res, err := ds.writer(ctx).ExecContext(ctx, `
        INSERT INTO software (name, version, source, bundle_identifier, title_id, checksum)
        VALUES (?, ?, ?, ?, ?, ?)
	`,
		vPPApp.Name, "0.1.1", "apps", vPPApp.BundleIdentifier, vPPApp.TitleID, hex.EncodeToString([]byte("vpp1")),
	)
	require.NoError(t, err)
	vppSoftwareID, err := res.LastInsertId()
	require.NoError(t, err)

	// install on host 1
	vpp1CmdUUID := createVPPAppInstallRequest(t, ds, host, vpp1, user)
	_, err = ds.activateNextUpcomingActivity(ctx, ds.writer(ctx), host.ID, "")
	require.NoError(t, err)
	createVPPAppInstallResult(t, ds, host, vpp1CmdUUID, fleet.MDMAppleStatusAcknowledged)

	_, err = ds.writer(ctx).ExecContext(ctx, `
		INSERT INTO host_software (host_id, software_id)
		VALUES (?, ?)
	`, host.ID, vppSoftwareID)
	require.NoError(t, err)

	// host 2 no entry in host_software
	vpp2CmdUUID := createVPPAppInstallRequest(t, ds, host2, vpp1, user)
	_, err = ds.activateNextUpcomingActivity(ctx, ds.writer(ctx), host2.ID, "")
	require.NoError(t, err)
	createVPPAppInstallResult(t, ds, host2, vpp2CmdUUID, fleet.MDMAppleStatusAcknowledged)

	// Test 1: Get install status for host1 (app is installed)
	isInstalled, err := ds.GetVPPAppInstallStatusByCommandUUID(ctx, vpp1CmdUUID)
	require.NoError(t, err)
	require.True(t, isInstalled, "app should be installed on host1")

	// Test 2: Get install status for host2 (app is NOT installed)
	isInstalled, err = ds.GetVPPAppInstallStatusByCommandUUID(ctx, vpp2CmdUUID)
	require.NoError(t, err)
	require.False(t, isInstalled, "app should NOT be installed on host2")

	// Test 3: Get install status for non-existent command UUID (returns false)
	isInstalled, err = ds.GetVPPAppInstallStatusByCommandUUID(ctx, "non-existent-uuid")
	require.NoError(t, err)
	require.False(t, isInstalled, "should return false for non-existent command")
}

func testAndroidAppConfigs(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Create a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "androids"})
	require.NoError(t, err)

	// Insert some VPP apps for no team
	app1 := &fleet.VPPApp{Name: "android_app_1", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "1", Platform: fleet.AndroidPlatform}}, BundleIdentifier: "b1"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app1, nil, nil)
	require.NoError(t, err)
	app2 := &fleet.VPPApp{Name: "android_app_2", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "2", Platform: fleet.AndroidPlatform}}, BundleIdentifier: "b2"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app2, nil, nil)
	require.NoError(t, err)
	app3 := &fleet.VPPApp{Name: "android_app_3", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "3", Platform: fleet.AndroidPlatform}}, BundleIdentifier: "b3"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app3, nil, nil)
	require.NoError(t, err)
	app4 := &fleet.VPPApp{Name: "android_app_4", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "4", Platform: fleet.AndroidPlatform}}, BundleIdentifier: "b4"}
	_, err = ds.InsertVPPAppWithTeam(ctx, app4, nil, nil)
	require.NoError(t, err)

	config1 := json.RawMessage(`{"workProfileWidgets":"WORK_PROFILE_WIDGETS_ALLOWED", "managedConfiguration": {"1":1}}`)
	expectedConfig1 := []byte(`{"workProfileWidgets":"WORK_PROFILE_WIDGETS_ALLOWED", "managedConfiguration": {"1":1}}`)

	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{
		{VPPAppID: app1.VPPAppID, SelfService: true, DisplayName: ptr.String("name 1")},
		{VPPAppID: app2.VPPAppID, SelfService: true, DisplayName: ptr.String("name 2"), Configuration: json.RawMessage(nil)},
		{VPPAppID: app3.VPPAppID, SelfService: true, DisplayName: ptr.String("name 3"), Configuration: json.RawMessage(`{}`)},
		{VPPAppID: app4.VPPAppID, SelfService: true, DisplayName: ptr.String("name 4"), Configuration: config1},
	}, map[string]uint{"1_android": 1, "2_android": 2, "3_android": 3, "4_android": 4})
	require.NoError(t, err)

	assigned, err := ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 4)

	for _, a := range assigned {
		configsByAppID, err := ds.BulkGetAndroidAppConfigurations(ctx, []uint{a.AppTeamID})
		require.NoError(t, err)
		if config, ok := configsByAppID[a.AdamID]; ok {
			a.Configuration = config
			assigned[a.VPPAppID] = a
		}
	}

	require.Equal(t, []byte(nil), assigned[app1.VPPAppID].Configuration)
	require.Equal(t, []byte(nil), assigned[app2.VPPAppID].Configuration)
	require.Equal(t, []byte(`{}`), assigned[app3.VPPAppID].Configuration)
	require.Equal(t, expectedConfig1, assigned[app4.VPPAppID].Configuration)

	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{
		{VPPAppID: app1.VPPAppID}, // stays nil
		{VPPAppID: app2.VPPAppID, Configuration: json.RawMessage(`{"managedConfiguration": {"key": 1}}`)}, // updates
		{VPPAppID: app3.VPPAppID, Configuration: json.RawMessage(nil)},
		{VPPAppID: app4.VPPAppID, Configuration: config1},
	}, map[string]uint{"1": 1, "2": 2, "3": 3, "4": 4})
	require.NoError(t, err)

	assigned, err = ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 4)

	for _, a := range assigned {
		configsByAppID, err := ds.BulkGetAndroidAppConfigurations(ctx, []uint{a.AppTeamID})
		require.NoError(t, err)
		if config, ok := configsByAppID[a.AdamID]; ok {
			a.Configuration = config
			assigned[a.VPPAppID] = a
		}
	}

	require.Equal(t, []byte(nil), assigned[app1.VPPAppID].Configuration)
	require.Equal(t, []byte(`{"managedConfiguration": {"key": 1}}`), assigned[app2.VPPAppID].Configuration)
	require.Equal(t, []byte(`{}`), assigned[app3.VPPAppID].Configuration)
	require.Equal(t, expectedConfig1, assigned[app4.VPPAppID].Configuration)

	// Omitting the configuration for an app that currently has one should clear it.
	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{
		{VPPAppID: app1.VPPAppID},
		{VPPAppID: app2.VPPAppID},
		{VPPAppID: app3.VPPAppID},
		{VPPAppID: app4.VPPAppID},
	}, map[string]uint{"1": 1, "2": 2, "3": 3, "4": 4})
	require.NoError(t, err)

	assigned, err = ds.GetAssignedVPPApps(ctx, &team.ID)
	require.NoError(t, err)
	require.Len(t, assigned, 4)

	for _, a := range assigned {
		configsByAppID, err := ds.BulkGetAndroidAppConfigurations(ctx, []uint{a.AppTeamID})
		require.NoError(t, err)
		if config, ok := configsByAppID[a.AdamID]; ok {
			a.Configuration = config
			assigned[a.VPPAppID] = a
		}
	}

	require.Equal(t, []byte(nil), assigned[app1.VPPAppID].Configuration, "app with no prior configuration should stay nil")
	require.Equal(t, []byte(`{}`), assigned[app2.VPPAppID].Configuration, "configuration should be cleared when omitted")
	require.Equal(t, []byte(`{}`), assigned[app4.VPPAppID].Configuration, "configuration should be cleared when omitted")

	// Delete all
	_, err = ds.SetTeamVPPApps(ctx, &team.ID, []fleet.VPPAppTeam{}, nil)
	require.NoError(t, err)
}

func testMapAdamIDsPendingInstallVerification(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	// Create VPP token for the team
	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Test org"+t.Name(), "Test location"+t.Name())
	require.NoError(t, err)
	tok1, err := ds.InsertVPPToken(ctx, dataToken)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{tm.ID})
	require.NoError(t, err)

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// Create iOS host.
	iOSHost, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "ios-test-1",
		UUID:           uuid.NewString(),
		Platform:       string(fleet.IOSPlatform),
		HardwareSerial: uuid.NewString(),
		TeamID:         &tm.ID,
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, iOSHost, false)

	// Create iPadOS host.
	iPadOSHost, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "ipados-test-1",
		UUID:           uuid.NewString(),
		Platform:       string(fleet.IPadOSPlatform),
		HardwareSerial: uuid.NewString(),
		TeamID:         &tm.ID,
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, iPadOSHost, false)

	// Create iOS VPP app on the team.
	iOSVPPApp := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{
			AdamID:   "adam_vpp_1",
			Platform: fleet.IOSPlatform,
		}},
		Name:             "vpp1",
		BundleIdentifier: "com.app.vpp1",
		LatestVersion:    "1.0.0",
	}
	va1, err := ds.InsertVPPAppWithTeam(ctx, iOSVPPApp, &tm.ID, nil)
	require.NoError(t, err)
	iOSVPPApp1 := va1.AdamID

	// Create iPadOS VPP app on the team.
	iPadOSVPPApp := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{
			AdamID:   "adam_vpp_1", // iOS/iPadOS apps usually share Adam ID
			Platform: fleet.IPadOSPlatform,
		}},
		Name:             "vpp1",
		BundleIdentifier: "com.app.vpp1",
		LatestVersion:    "1.0.0",
	}
	va2, err := ds.InsertVPPAppWithTeam(ctx, iPadOSVPPApp, &tm.ID, nil)
	require.NoError(t, err)
	iPadOSVPPApp1 := va2.AdamID

	t.Run("ios_host_happy_path", func(t *testing.T) {
		ctx := t.Context()

		// Should get no pending Adam IDs.
		adamIDs, err := ds.MapAdamIDsPendingInstallVerification(ctx, iOSHost.ID)
		require.NoError(t, err)
		require.Empty(t, adamIDs)

		// Issue installation of VPP app on iOSHost.
		vpp1CmdUUID := createVPPAppInstallRequest(t, ds, iOSHost, iOSVPPApp1, user)
		_, err = ds.activateNextUpcomingActivity(ctx, ds.writer(ctx), iOSHost.ID, "")
		require.NoError(t, err)

		// Should get adam_vpp_1 as pending installation.
		adamIDs, err = ds.MapAdamIDsPendingInstallVerification(ctx, iOSHost.ID)
		require.NoError(t, err)
		require.Len(t, adamIDs, 1)
		require.Contains(t, adamIDs, "adam_vpp_1")

		createVPPAppInstallResult(t, ds, iOSHost, vpp1CmdUUID, fleet.MDMAppleStatusAcknowledged)

		// Should get adam_vpp_1 as pending installation.
		// The installation command was acknowledged but the installation was not verified.
		adamIDs, err = ds.MapAdamIDsPendingInstallVerification(ctx, iOSHost.ID)
		require.NoError(t, err)
		require.Len(t, adamIDs, 1)
		require.Contains(t, adamIDs, "adam_vpp_1")

		// Mark the installation as verified.
		err = ds.SetVPPInstallAsVerified(ctx, iOSHost.ID, vpp1CmdUUID, uuid.NewString())
		require.NoError(t, err)

		// Should not get pending Adam IDs anymore (installation succeeded).
		adamIDs, err = ds.MapAdamIDsPendingInstallVerification(ctx, iOSHost.ID)
		require.NoError(t, err)
		require.Empty(t, adamIDs)
	})

	t.Run("ipados_host_cancel_install", func(t *testing.T) {
		ctx := t.Context()

		// Should get no pending Adam IDs.
		adamIDs, err := ds.MapAdamIDsPendingInstallVerification(ctx, iPadOSHost.ID)
		require.NoError(t, err)
		require.Empty(t, adamIDs)

		// Issue installation of VPP app on iPadOSHost.
		installCmdUUID := createVPPAppInstallRequest(t, ds, iPadOSHost, iPadOSVPPApp1, user)
		_, err = ds.activateNextUpcomingActivity(ctx, ds.writer(ctx), iPadOSHost.ID, "")
		require.NoError(t, err)

		// Should get adam_vpp_1 as pending installation.
		adamIDs, err = ds.MapAdamIDsPendingInstallVerification(ctx, iPadOSHost.ID)
		require.NoError(t, err)
		require.Len(t, adamIDs, 1)
		require.Contains(t, adamIDs, "adam_vpp_1")

		_, err = ds.cancelHostUpcomingActivity(ctx, ds.writer(ctx), iPadOSHost.ID, installCmdUUID, true)
		require.NoError(t, err)

		// Should get adam_vpp_1 as pending installation.
		// The installation command was canceled.
		adamIDs, err = ds.MapAdamIDsPendingInstallVerification(ctx, iPadOSHost.ID)
		require.NoError(t, err)
		require.Empty(t, adamIDs)
	})

	t.Run("ios_host_failed_install", func(t *testing.T) {
		ctx := t.Context()

		// Create another iOS VPP app on the team.
		iOSVPPApp := &fleet.VPPApp{
			VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{
				AdamID:   "adam_vpp_2",
				Platform: fleet.IOSPlatform,
			}},
			Name:             "vpp2",
			BundleIdentifier: "com.app.vpp2",
			LatestVersion:    "2.0.0",
		}
		va1, err := ds.InsertVPPAppWithTeam(ctx, iOSVPPApp, &tm.ID, nil)
		require.NoError(t, err)
		iOSVPPApp2 := va1.AdamID

		// Should get no pending Adam IDs.
		adamIDs, err := ds.MapAdamIDsPendingInstallVerification(ctx, iOSHost.ID)
		require.NoError(t, err)
		require.Empty(t, adamIDs)

		// Issue installation of VPP app on iOSHost.
		vpp1CmdUUID := createVPPAppInstallRequest(t, ds, iOSHost, iOSVPPApp2, user)
		_, err = ds.activateNextUpcomingActivity(ctx, ds.writer(ctx), iOSHost.ID, "")
		require.NoError(t, err)

		// Should get adam_vpp_1 as pending installation.
		adamIDs, err = ds.MapAdamIDsPendingInstallVerification(ctx, iOSHost.ID)
		require.NoError(t, err)
		require.Len(t, adamIDs, 1)
		require.Contains(t, adamIDs, "adam_vpp_2")

		createVPPAppInstallResult(t, ds, iOSHost, vpp1CmdUUID, fleet.MDMAppleStatusAcknowledged)

		// Should get adam_vpp_1 as pending installation.
		// The installation command was acknowledged but the installation was not verified.
		adamIDs, err = ds.MapAdamIDsPendingInstallVerification(ctx, iOSHost.ID)
		require.NoError(t, err)
		require.Len(t, adamIDs, 1)
		require.Contains(t, adamIDs, "adam_vpp_2")

		// Mark the installation as verified.
		err = ds.SetVPPInstallAsVerified(ctx, iOSHost.ID, vpp1CmdUUID, uuid.NewString())
		require.NoError(t, err)

		// Should not get pending Adam IDs anymore (installation verified).
		adamIDs, err = ds.MapAdamIDsPendingInstallVerification(ctx, iOSHost.ID)
		require.NoError(t, err)
		require.Empty(t, adamIDs)
	})
}

func testMapAdamIDsRecentInstalls(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	// Create VPP token for the team
	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Test org"+t.Name(), "Test location"+t.Name())
	require.NoError(t, err)
	tok1, err := ds.InsertVPPToken(ctx, dataToken)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{tm.ID})
	require.NoError(t, err)

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// Create iOS host.
	iOSHost, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "ios-test-1",
		UUID:           uuid.NewString(),
		Platform:       string(fleet.IOSPlatform),
		HardwareSerial: uuid.NewString(),
		TeamID:         &tm.ID,
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, iOSHost, false)

	// Create iPadOS host.
	iPadOSHost, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "ipados-test-1",
		UUID:           uuid.NewString(),
		Platform:       string(fleet.IPadOSPlatform),
		HardwareSerial: uuid.NewString(),
		TeamID:         &tm.ID,
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, iPadOSHost, false)

	// Create iOS VPP app on the team.
	iOSVPPApp := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{
			AdamID:   "adam_vpp_1",
			Platform: fleet.IOSPlatform,
		}},
		Name:             "vpp1",
		BundleIdentifier: "com.app.vpp1",
		LatestVersion:    "1.0.0",
	}
	va1, err := ds.InsertVPPAppWithTeam(ctx, iOSVPPApp, &tm.ID, nil)
	require.NoError(t, err)
	iOSVPPApp1 := va1.AdamID

	// Create iPadOS VPP app on the team.
	iPadOSVPPApp := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{
			AdamID:   "adam_vpp_1", // iOS/iPadOS apps usually share Adam ID
			Platform: fleet.IPadOSPlatform,
		}},
		Name:             "vpp1",
		BundleIdentifier: "com.app.vpp1",
		LatestVersion:    "1.0.0",
	}
	va2, err := ds.InsertVPPAppWithTeam(ctx, iPadOSVPPApp, &tm.ID, nil)
	require.NoError(t, err)
	iPadOSVPPApp1 := va2.AdamID

	t.Run("ios_host_happy_path", func(t *testing.T) {
		ctx := t.Context()

		// Should get no recently installed Adam IDs.
		adamIDs, err := ds.MapAdamIDsRecentInstalls(ctx, iOSHost.ID, 3600)
		require.NoError(t, err)
		require.Empty(t, adamIDs)

		// Issue installation of VPP app on iOSHost.
		vpp1CmdUUID := createVPPAppInstallRequest(t, ds, iOSHost, iOSVPPApp1, user)
		_, err = ds.activateNextUpcomingActivity(ctx, ds.writer(ctx), iOSHost.ID, "")
		require.NoError(t, err)

		// Should get the install request (even if it wasn't acknowledged and verified).
		adamIDs, err = ds.MapAdamIDsRecentInstalls(ctx, iOSHost.ID, 3600)
		require.NoError(t, err)
		require.Len(t, adamIDs, 1)
		require.Contains(t, adamIDs, "adam_vpp_1")

		// Acknowledge installation.
		createVPPAppInstallResult(t, ds, iOSHost, vpp1CmdUUID, fleet.MDMAppleStatusAcknowledged)

		// Should get the install request (even if it wasn't verified).
		adamIDs, err = ds.MapAdamIDsRecentInstalls(ctx, iOSHost.ID, 3600)
		require.NoError(t, err)
		require.Len(t, adamIDs, 1)
		require.Contains(t, adamIDs, "adam_vpp_1")

		// Mark the installation as verified.
		err = ds.SetVPPInstallAsVerified(ctx, iOSHost.ID, vpp1CmdUUID, uuid.NewString())
		require.NoError(t, err)

		// Should get the install request (verified).
		adamIDs, err = ds.MapAdamIDsRecentInstalls(ctx, iOSHost.ID, 3600)
		require.NoError(t, err)
		require.Len(t, adamIDs, 1)
		require.Contains(t, adamIDs, "adam_vpp_1")

		time.Sleep(2 * time.Second)

		// Should not get the install request (more than 1 second has passed since the install request).
		adamIDs, err = ds.MapAdamIDsRecentInstalls(ctx, iOSHost.ID, 1)
		require.NoError(t, err)
		require.Empty(t, adamIDs)
	})

	t.Run("ipados_host_canceled", func(t *testing.T) {
		ctx := t.Context()

		// Should get no recently installed Adam IDs.
		adamIDs, err := ds.MapAdamIDsRecentInstalls(ctx, iPadOSHost.ID, 3600)
		require.NoError(t, err)
		require.Empty(t, adamIDs)

		// Issue installation of VPP app on iPadOSHost.
		vpp1CmdUUID := createVPPAppInstallRequest(t, ds, iPadOSHost, iPadOSVPPApp1, user)
		_, err = ds.activateNextUpcomingActivity(ctx, ds.writer(ctx), iPadOSHost.ID, "")
		require.NoError(t, err)

		// Should get the install request (even if it wasn't acknowledged and verified).
		adamIDs, err = ds.MapAdamIDsRecentInstalls(ctx, iPadOSHost.ID, 3600)
		require.NoError(t, err)
		require.Len(t, adamIDs, 1)
		require.Contains(t, adamIDs, "adam_vpp_1")

		// Cancel the installation.
		_, err = ds.cancelHostUpcomingActivity(ctx, ds.writer(ctx), iPadOSHost.ID, vpp1CmdUUID, true)
		require.NoError(t, err)

		// Should not get the install request (more than 1 second has passed since the install request).
		adamIDs, err = ds.MapAdamIDsRecentInstalls(ctx, iPadOSHost.ID, 3600)
		require.NoError(t, err)
		require.Empty(t, adamIDs)
	})
}

func testMapAdamIDsRecentlyVerifiedInstalls(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Test org"+t.Name(), "Test location"+t.Name())
	require.NoError(t, err)
	tok1, err := ds.InsertVPPToken(ctx, dataToken)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{tm.ID})
	require.NoError(t, err)

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	iOSHost, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "ios-test-1",
		UUID:           uuid.NewString(),
		Platform:       string(fleet.IOSPlatform),
		HardwareSerial: uuid.NewString(),
		TeamID:         &tm.ID,
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, iOSHost, false)

	iOSVPPApp := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{
			AdamID:   "adam_vpp_1",
			Platform: fleet.IOSPlatform,
		}},
		Name:             "vpp1",
		BundleIdentifier: "com.app.vpp1",
		LatestVersion:    "1.0.0",
	}
	va1, err := ds.InsertVPPAppWithTeam(ctx, iOSVPPApp, &tm.ID, nil)
	require.NoError(t, err)
	adamID := va1.AdamID

	// No installs yet.
	adamIDs, err := ds.MapAdamIDsRecentlyVerifiedInstalls(ctx, iOSHost.ID, 3600)
	require.NoError(t, err)
	require.Empty(t, adamIDs)

	// Issue and acknowledge an install: not yet verified, so it must not be returned
	// (only successful/verified installs request the refetch that drives the loop).
	cmdUUID := createVPPAppInstallRequest(t, ds, iOSHost, adamID, user)
	_, err = ds.activateNextUpcomingActivity(ctx, ds.writer(ctx), iOSHost.ID, "")
	require.NoError(t, err)
	createVPPAppInstallResult(t, ds, iOSHost, cmdUUID, fleet.MDMAppleStatusAcknowledged)

	adamIDs, err = ds.MapAdamIDsRecentlyVerifiedInstalls(ctx, iOSHost.ID, 3600)
	require.NoError(t, err)
	require.Empty(t, adamIDs, "an acknowledged-but-not-verified install must not count")

	// Mark the install as verified: now it must be returned.
	err = ds.SetVPPInstallAsVerified(ctx, iOSHost.ID, cmdUUID, uuid.NewString())
	require.NoError(t, err)

	adamIDs, err = ds.MapAdamIDsRecentlyVerifiedInstalls(ctx, iOSHost.ID, 3600)
	require.NoError(t, err)
	require.Len(t, adamIDs, 1)
	require.Contains(t, adamIDs, adamID)

	// Verified before the lookback window: not returned. Move verification_at into the
	// past deterministically rather than sleeping.
	_, err = ds.writer(ctx).ExecContext(ctx,
		`UPDATE host_vpp_software_installs SET verification_at = NOW() - INTERVAL 2 HOUR WHERE command_uuid = ?`, cmdUUID)
	require.NoError(t, err)
	adamIDs, err = ds.MapAdamIDsRecentlyVerifiedInstalls(ctx, iOSHost.ID, 3600)
	require.NoError(t, err)
	require.Empty(t, adamIDs, "an install verified before the lookback window must not count")

	// Recently verified but removed: not returned. Removed software is no longer on the
	// host and should be reinstalled rather than throttled.
	_, err = ds.writer(ctx).ExecContext(ctx,
		`UPDATE host_vpp_software_installs SET verification_at = NOW(), removed = 1 WHERE command_uuid = ?`, cmdUUID)
	require.NoError(t, err)
	adamIDs, err = ds.MapAdamIDsRecentlyVerifiedInstalls(ctx, iOSHost.ID, 3600)
	require.NoError(t, err)
	require.Empty(t, adamIDs, "a removed install must not count")
}

// acknowledgeVPPInstallCommand stores an Acknowledged result for the install command without
// recording the activity, which is what completes the upcoming activity. This leaves the state a
// host gets stuck in, where the command was delivered but the queue never advances.
func acknowledgeVPPInstallCommand(t *testing.T, ds *Datastore, host *fleet.Host, cmdUUID string) {
	nanoDB, err := nanomdm_mysql.New(nanomdm_mysql.WithDB(ds.primary.DB))
	require.NoError(t, err)
	err = nanoDB.StoreCommandReport(
		&mdm.Request{EnrollID: &mdm.EnrollID{ID: host.UUID}, Context: t.Context()},
		&mdm.CommandResults{
			CommandUUID: cmdUUID,
			Status:      fleet.MDMAppleStatusAcknowledged,
			Raw:         []byte(`<?xml version="1.0" encoding="UTF-8"?>`),
		},
	)
	require.NoError(t, err)
}

func testMapAdamIDsQueuedInstalls(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Test org"+t.Name(), "Test location"+t.Name())
	require.NoError(t, err)
	tok1, err := ds.InsertVPPToken(ctx, dataToken)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{tm.ID})
	require.NoError(t, err)

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	newIOSHost := func(name string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       name,
			UUID:           uuid.NewString(),
			Platform:       string(fleet.IOSPlatform),
			HardwareSerial: uuid.NewString(),
			TeamID:         &tm.ID,
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, h, false)
		return h
	}
	host := newIOSHost("ios-test-1")
	otherHost := newIOSHost("ios-test-2")

	newIOSApp := func(adamID, name string) string {
		app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{
				AdamID:   adamID,
				Platform: fleet.IOSPlatform,
			}},
			Name:             name,
			BundleIdentifier: "com.app." + name,
			LatestVersion:    "1.0.0",
		}, &tm.ID, nil)
		require.NoError(t, err)
		return app.AdamID
	}
	adamHead := newIOSApp("adam_vpp_1", "vpp1")
	adamBehind := newIOSApp("adam_vpp_2", "vpp2")

	adamIDs, err := ds.MapAdamIDsQueuedInstalls(ctx, host.ID)
	require.NoError(t, err)
	require.Empty(t, adamIDs)

	headCmdUUID := createVPPAppInstallRequest(t, ds, host, adamHead, user)
	_, err = ds.activateNextUpcomingActivity(ctx, ds.writer(ctx), host.ID, "")
	require.NoError(t, err)
	adamIDs, err = ds.MapAdamIDsQueuedInstalls(ctx, host.ID)
	require.NoError(t, err)
	require.Len(t, adamIDs, 1)
	require.Contains(t, adamIDs, adamHead)

	// The host_vpp_software_installs lookups cannot see this second install, because their row is
	// only written at activation.
	behindCmdUUID := createVPPAppInstallRequest(t, ds, host, adamBehind, user)
	adamIDs, err = ds.MapAdamIDsQueuedInstalls(ctx, host.ID)
	require.NoError(t, err)
	require.Len(t, adamIDs, 2)
	require.Contains(t, adamIDs, adamHead)
	require.Contains(t, adamIDs, adamBehind)

	// otherHost gets a queued install of its own, so a missing host_id predicate would show up here
	// as one host's apps leaking into the other's result.
	adamOtherHost := newIOSApp("adam_vpp_3", "vpp3")
	createVPPAppInstallRequest(t, ds, otherHost, adamOtherHost, user)
	adamIDs, err = ds.MapAdamIDsQueuedInstalls(ctx, otherHost.ID)
	require.NoError(t, err)
	require.Equal(t, map[string]struct{}{adamOtherHost: {}}, adamIDs)

	adamIDs, err = ds.MapAdamIDsQueuedInstalls(ctx, host.ID)
	require.NoError(t, err)
	require.NotContains(t, adamIDs, adamOtherHost)
	require.Len(t, adamIDs, 2)

	// Completing the install removes its queue row.
	createVPPAppInstallResult(t, ds, host, headCmdUUID, fleet.MDMAppleStatusAcknowledged)
	err = ds.SetVPPInstallAsVerified(ctx, host.ID, headCmdUUID, uuid.NewString())
	require.NoError(t, err)
	adamIDs, err = ds.MapAdamIDsQueuedInstalls(ctx, host.ID)
	require.NoError(t, err)
	require.Len(t, adamIDs, 1)
	require.Contains(t, adamIDs, adamBehind)

	// Cancelling deletes the queue row, which is why there is no canceled column to filter on,
	// unlike the other lookups.
	_, err = ds.CancelHostUpcomingActivity(ctx, host.ID, behindCmdUUID)
	require.NoError(t, err)
	adamIDs, err = ds.MapAdamIDsQueuedInstalls(ctx, host.ID)
	require.NoError(t, err)
	require.Empty(t, adamIDs)

	// A queued install of another platform's build of the same app IS reported. InstallApplication
	// carries only the store id, so that row will send this host a command for the same app, and
	// treating it as unrelated would put two identical commands on one device.
	macOSApp, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{
			AdamID:   adamHead,
			Platform: fleet.MacOSPlatform,
		}},
		Name:             "vpp1",
		BundleIdentifier: "com.app.vpp1",
		LatestVersion:    "1.0.0",
	}, &tm.ID, nil)
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx, `
			INSERT INTO upcoming_activities (host_id, activity_type, execution_id, payload)
			VALUES (?, 'vpp_app_install', ?, '{}')`, host.ID, uuid.NewString())
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = q.ExecContext(ctx, `
			INSERT INTO vpp_app_upcoming_activities (upcoming_activity_id, adam_id, platform)
			VALUES (?, ?, ?)`, id, macOSApp.AdamID, fleet.MacOSPlatform)
		return err
	})
	adamIDs, err = ds.MapAdamIDsQueuedInstalls(ctx, host.ID)
	require.NoError(t, err)
	require.Equal(t, map[string]struct{}{adamHead: {}}, adamIDs,
		"a queued install of another platform's build of the same app must still be reported")
}

// testVPPInstallLookupsOnStuckQueue characterises what each per-host VPP install lookup reports for
// a host whose queue is stuck on an acknowledged-but-unverified install. Only the queue lookup sees
// the install waiting behind it. This covers the lookups, not the service filters that consume them.
func testVPPInstallLookupsOnStuckQueue(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Test org"+t.Name(), "Test location"+t.Name())
	require.NoError(t, err)
	tok1, err := ds.InsertVPPToken(ctx, dataToken)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{tm.ID})
	require.NoError(t, err)

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "ios-test-1",
		UUID:           uuid.NewString(),
		Platform:       string(fleet.IOSPlatform),
		HardwareSerial: uuid.NewString(),
		TeamID:         &tm.ID,
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	newIOSApp := func(adamID, name string) string {
		app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{
				AdamID:   adamID,
				Platform: fleet.IOSPlatform,
			}},
			Name:             name,
			BundleIdentifier: "com.app." + name,
			LatestVersion:    "1.0.0",
		}, &tm.ID, nil)
		require.NoError(t, err)
		return app.AdamID
	}
	adamBlocker := newIOSApp("adam_vpp_1", "vpp1")
	adamQueued := newIOSApp("adam_vpp_2", "vpp2")

	countInstallRows := func() (count int) {
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &count,
			`SELECT COUNT(*) FROM host_vpp_software_installs WHERE host_id = ?`, host.ID))
		return count
	}
	countActivatedRows := func() (count int) {
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &count,
			`SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ? AND activated_at IS NOT NULL`, host.ID))
		return count
	}

	// The blocker activates immediately, which is what writes its host_vpp_software_installs row.
	blockerCmdUUID := createVPPAppInstallRequest(t, ds, host, adamBlocker, user)
	_, err = ds.activateNextUpcomingActivity(ctx, ds.writer(ctx), host.ID, "")
	require.NoError(t, err)
	require.Equal(t, 1, countActivatedRows())
	require.Equal(t, 1, countInstallRows())

	// The command is acknowledged but never verified, so the activity stays activated and the
	// queue stops draining.
	acknowledgeVPPInstallCommand(t, ds, host, blockerCmdUUID)

	createVPPAppInstallRequest(t, ds, host, adamQueued, user)
	require.Equal(t, 1, countActivatedRows(), "the queued install must stay behind the blocker")
	require.Equal(t, 1, countInstallRows(), "an unactivated install has no install row")

	// The existing lookups see the blocker but not the install queued behind it, which is why every
	// refetch queued another one. These three assertions record today's blindness, so the work that
	// widens those lookups is expected to delete them rather than treat them as a regression.
	pendingVerification, err := ds.MapAdamIDsPendingInstallVerification(ctx, host.ID)
	require.NoError(t, err)
	require.Contains(t, pendingVerification, adamBlocker)
	require.NotContains(t, pendingVerification, adamQueued)

	recent, err := ds.MapAdamIDsRecentInstalls(ctx, host.ID, 3600)
	require.NoError(t, err)
	require.Contains(t, recent, adamBlocker)
	require.NotContains(t, recent, adamQueued)

	// This one sees neither, because it requires the install command to be undelivered.
	pending, err := ds.MapAdamIDsPendingInstall(ctx, host.ID)
	require.NoError(t, err)
	require.Empty(t, pending)

	queued, err := ds.MapAdamIDsQueuedInstalls(ctx, host.ID)
	require.NoError(t, err)
	require.Contains(t, queued, adamBlocker)
	require.Contains(t, queued, adamQueued)
}

func testGetHostVPPInstallByCommandUUID(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "test-host",
		UUID:           uuid.NewString(),
		Platform:       string(fleet.IOSPlatform),
		HardwareSerial: uuid.NewString(),
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	// Non-existent command UUID returns nil
	install, err := ds.GetHostVPPInstallByCommandUUID(ctx, "no-such-cmd")
	require.NoError(t, err)
	require.Nil(t, install)

	// Fake inserting some data only in to the host_vpp_software_installs table
	firstCmd := "cmd-uuid-1"
	adamId := "adam_vpp_1"
	vpp := &fleet.VPPApp{
		Name: "name_1",
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   adamId,
				Platform: fleet.MacOSPlatform,
			},
		},
		BundleIdentifier: adamId,
	}
	_, err = ds.InsertVPPAppWithTeam(ctx, vpp, nil, nil)
	require.NoError(t, err)
	err = ds.InsertHostVPPSoftwareInstall(ctx, host.ID, vpp.VPPAppID, firstCmd, "event-1", fleet.HostSoftwareInstallOptions{})
	require.NoError(t, err)

	install, err = ds.GetHostVPPInstallByCommandUUID(ctx, firstCmd)
	require.NoError(t, err)
	require.NotNil(t, install)
	require.Equal(t, host.ID, install.HostID)
	require.Equal(t, firstCmd, install.InstallCommandUUID)
}

func testRetryVPPAppInstallForHost(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "test-host",
		UUID:           uuid.NewString(),
		Platform:       string(fleet.IOSPlatform),
		HardwareSerial: uuid.NewString(),
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	adamId := "adam_vpp_1"
	vpp := &fleet.VPPApp{
		Name: "name_1",
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   adamId,
				Platform: fleet.MacOSPlatform,
			},
		},
		BundleIdentifier: adamId,
	}
	_, err = ds.InsertVPPAppWithTeam(ctx, vpp, nil, nil)
	require.NoError(t, err)

	cmdUUID := "cmd-uuid-1"
	err = ds.InsertHostVPPSoftwareInstall(ctx, host.ID, vpp.VPPAppID, cmdUUID, "event-1", fleet.HostSoftwareInstallOptions{})
	require.NoError(t, err)

	// Get the host install
	install, err := ds.GetHostVPPInstallByCommandUUID(ctx, cmdUUID)
	require.NoError(t, err)
	require.NotNil(t, install)
	require.Equal(t, 0, install.RetryCount)
	require.Equal(t, cmdUUID, install.InstallCommandUUID)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		var upcomingActivityExecutionID string
		err := sqlx.GetContext(ctx, q, &upcomingActivityExecutionID, "SELECT execution_id FROM upcoming_activities WHERE host_id = ?", host.ID)
		require.NoError(t, err)
		require.Equal(t, install.InstallCommandUUID, upcomingActivityExecutionID)

		var nanoCommandCount int
		err = sqlx.GetContext(ctx, q, &nanoCommandCount, "SELECT COUNT(*) FROM nano_commands WHERE command_uuid = ?", install.InstallCommandUUID)
		require.NoError(t, err)
		require.Equal(t, 1, nanoCommandCount)

		var queueCommandCount int
		err = sqlx.GetContext(ctx, q, &queueCommandCount, "SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = ?", install.InstallCommandUUID)
		require.NoError(t, err)
		require.Equal(t, 1, queueCommandCount)
		return nil
	})

	// Call the retry method
	err = ds.RetryVPPInstall(ctx, install)
	require.NoError(t, err)

	// Manually grab the new command UUID
	var newCmdUUID string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &newCmdUUID, "SELECT command_uuid FROM host_vpp_software_installs WHERE host_id = ?", install.HostID)
	})

	// Get the host install again and verify the retry count increased
	install, err = ds.GetHostVPPInstallByCommandUUID(ctx, newCmdUUID)
	require.NoError(t, err)
	require.NotNil(t, install)
	require.Equal(t, 1, install.RetryCount)
	require.NotEqual(t, cmdUUID, install.InstallCommandUUID)

	// Verify the upcoming activity has the new command UUID and the nano_commands and nano_enrollment_queue has the new command
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		var upcomingActivityExecutionID string
		err := sqlx.GetContext(ctx, q, &upcomingActivityExecutionID, "SELECT execution_id FROM upcoming_activities WHERE host_id = ?", host.ID)
		require.NoError(t, err)
		require.Equal(t, install.InstallCommandUUID, upcomingActivityExecutionID)

		var nanoCommandCount int
		err = sqlx.GetContext(ctx, q, &nanoCommandCount, "SELECT COUNT(*) FROM nano_commands WHERE command_uuid = ?", install.InstallCommandUUID)
		require.NoError(t, err)
		require.Equal(t, 1, nanoCommandCount)

		var queueCommandCount int
		err = sqlx.GetContext(ctx, q, &queueCommandCount, "SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = ?", install.InstallCommandUUID)
		require.NoError(t, err)
		require.Equal(t, 1, queueCommandCount)
		return nil
	})
}

// testVPPInstallPushesAfterCommit pins the ordering between the best-effort
// APNs ping and the transaction that enqueues the command. The ping is
// registered as an on-commit hook (see nanoEnqueueVPPInstall), so by the time
// it fires the nano_commands and nano_enrollment_queue rows must be visible on
// every other connection: a device that checks in on the strength of the ping
// always finds the command waiting for it.
func testVPPInstallPushesAfterCommit(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "push-after-commit-host",
		UUID:           uuid.NewString(),
		Platform:       string(fleet.IOSPlatform),
		HardwareSerial: uuid.NewString(),
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	const adamID = "push_after_commit"
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)
	appID := fleet.VPPAppID{AdamID: adamID, Platform: fleet.IOSPlatform}

	const cmdUUID = "push-after-commit-cmd"
	var (
		pushedIDs          []string
		cmdRows, queueRows int
	)
	ds.WithPusher(pusherFunc(func(ctx context.Context, ids []string) (map[string]*push.Response, error) {
		pushedIDs = append(pushedIDs, ids...)
		// ExecAdhocSQL runs on a connection of its own, outside the enqueue
		// transaction, so it only sees the command once that transaction has
		// committed.
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if err := sqlx.GetContext(ctx, q, &cmdRows,
				"SELECT COUNT(*) FROM nano_commands WHERE command_uuid = ?", cmdUUID); err != nil {
				return err
			}
			return sqlx.GetContext(ctx, q, &queueRows,
				"SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = ?", cmdUUID)
		})
		return okPusherFunc(ctx, ids)
	}))
	t.Cleanup(func() { ds.WithPusher(nil) })

	require.NoError(t, ds.InsertHostVPPSoftwareInstall(ctx, host.ID, appID, cmdUUID, "evt-push-after-commit", fleet.HostSoftwareInstallOptions{}))

	require.Equal(t, []string{host.UUID}, pushedIDs, "no APNs push for the activated VPP install")
	require.Equal(t, 1, cmdRows, "push fired before the nano_commands row was committed")
	require.Equal(t, 1, queueRows, "push fired before the nano_enrollment_queue row was committed")
}

func testVPPInstallPushesViaDirectActivation(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "direct-activation-host",
		UUID:           uuid.NewString(),
		Platform:       string(fleet.IOSPlatform),
		HardwareSerial: uuid.NewString(),
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	const adamID = "direct_activation"
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)
	appID := fleet.VPPAppID{AdamID: adamID, Platform: fleet.IOSPlatform}

	var pushedIDs []string
	ds.WithPusher(pusherFunc(func(ctx context.Context, ids []string) (map[string]*push.Response, error) {
		pushedIDs = append(pushedIDs, ids...)
		return okPusherFunc(ctx, ids)
	}))
	t.Cleanup(func() { ds.WithPusher(nil) })

	const cmd1, cmd2 = "direct-activation-cmd-1", "direct-activation-cmd-2"
	require.NoError(t, ds.InsertHostVPPSoftwareInstall(ctx, host.ID, appID, cmd1, "evt-1", fleet.HostSoftwareInstallOptions{}))
	// cmd2 stays queued behind cmd1, which is still activated.
	require.NoError(t, ds.InsertHostVPPSoftwareInstall(ctx, host.ID, appID, cmd2, "evt-2", fleet.HostSoftwareInstallOptions{}))

	// cmd1's insert already pushed once; isolate the push triggered by activating cmd2.
	pushedIDs = nil

	// Mirrors production: the activity ACL adapter calls this directly against
	// ds.writer(ctx) once cmd1 completes, with no surrounding transaction.
	require.NoError(t, ds.ActivateNextUpcomingActivityForHost(ctx, host.ID, cmd1))

	require.Equal(t, []string{host.UUID}, pushedIDs, "no APNs push when activation runs outside a transaction")

	var cmd2Rows int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &cmd2Rows, "SELECT COUNT(*) FROM nano_commands WHERE command_uuid = ?", cmd2)
	})
	require.Equal(t, 1, cmd2Rows)
}

// testVPPInstallQueueRowNotBackdated ensures we don't backdate VPP installs into the nano commands table.
func testVPPInstallQueueRowNotBackdated(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "backdate-host",
		UUID:           uuid.NewString(),
		Platform:       string(fleet.IOSPlatform),
		HardwareSerial: uuid.NewString(),
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	const adamID = "not_backdated"
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)
	appID := fleet.VPPAppID{AdamID: adamID, Platform: fleet.IOSPlatform}

	const cmdUUID = "not-backdated-cmd"
	require.NoError(t, ds.InsertHostVPPSoftwareInstall(ctx, host.ID, appID, cmdUUID, "evt-not-backdated", fleet.HostSoftwareInstallOptions{}))

	install, err := ds.GetHostVPPInstallByCommandUUID(ctx, cmdUUID)
	require.NoError(t, err)
	require.NotNil(t, install)

	// Age the upcoming activity the way a long wait behind another install
	// does. The first attempt's queue row is aged along with it so the
	// pending-command assertion below can only be satisfied by the re-enqueued
	// command.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(ctx,
			"UPDATE upcoming_activities SET created_at = NOW(6) - INTERVAL 10 DAY WHERE execution_id = ?", cmdUUID); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx,
			"UPDATE nano_enrollment_queue SET created_at = NOW(6) - INTERVAL 10 DAY WHERE command_uuid = ?", cmdUUID)
		return err
	})

	require.NoError(t, ds.RetryVPPInstall(ctx, install))

	var newCmdUUID string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &newCmdUUID,
			"SELECT command_uuid FROM host_vpp_software_installs WHERE host_id = ?", host.ID)
	})
	require.NotEqual(t, cmdUUID, newCmdUUID)

	// The consequence that matters: the cron that re-pings hosts with pending
	// commands still sees this host.
	pendingIDs, err := ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.Contains(t, pendingIDs, host.UUID)
}

// setupTestVPPApp creates a VPP app for use in datastore tests. Caller is
// responsible for creating the global VPP token first (test.CreateInsertGlobalVPPToken).
func setupTestVPPApp(t *testing.T, ds *Datastore, adamID string, platform fleet.InstallableDevicePlatform) {
	_, err := ds.InsertVPPAppWithTeam(testCtx(), &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   adamID,
				Platform: platform,
			},
			ValidatedLabels: &fleet.LabelIdentsWithScope{},
		},
		BundleIdentifier: "com.example." + adamID,
		Name:             "Test App",
		LatestVersion:    "1.0",
	}, nil, nil)
	require.NoError(t, err)
}

const testIOSPlist = `<dict>
	<key>ServerURL</key>
	<string>https://example.com</string>
	<key>EnableTelemetry</key>
	<true/>
</dict>`

func testVPPAppConfigCRUDFlow(t *testing.T, ds *Datastore) {
	ctx := testCtx()
	const adamID = "1234567890"
	test.CreateInsertGlobalVPPToken(t, ds)
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)
	setupTestVPPApp(t, ds, adamID, fleet.IPadOSPlatform)
	teamID := setupTestTeam(t, ds)
	iosAppTeamID := setupTestAppInFleet(t, ds, adamID, fleet.IOSPlatform, teamID)
	ipadAppTeamID := setupTestAppInFleet(t, ds, adamID, fleet.IPadOSPlatform, teamID)

	// NotFound on empty table.
	_, err := ds.GetVPPAppConfiguration(ctx, iosAppTeamID)
	require.ErrorContains(t, err, "not found")

	// BulkGet: empty input returns nil map without a query.
	got, err := ds.BulkGetVPPAppConfigurations(ctx, nil)
	require.NoError(t, err)
	require.Nil(t, got)

	// Insert: same adam_id, separate config per platform.
	iosCfg := []byte(testIOSPlist)
	ipadCfg := []byte(`<dict><key>p</key><string>ipados</string></dict>`)
	require.NoError(t, ds.updateVPPAppConfigurationTx(ctx, ds.writer(ctx), iosAppTeamID, iosCfg))
	require.NoError(t, ds.updateVPPAppConfigurationTx(ctx, ds.writer(ctx), ipadAppTeamID, ipadCfg))

	// Get: per-platform isolation, byte-for-byte round-trip including newlines.
	gotIOS, err := ds.GetVPPAppConfiguration(ctx, iosAppTeamID)
	require.NoError(t, err)
	require.Equal(t, iosCfg, gotIOS)
	gotIPad, err := ds.GetVPPAppConfiguration(ctx, ipadAppTeamID)
	require.NoError(t, err)
	require.Equal(t, ipadCfg, gotIPad)

	// BulkGet: returns matched rows, ignores unknown version ids.
	bulk, err := ds.BulkGetVPPAppConfigurations(ctx, []uint{iosAppTeamID, 999999})
	require.NoError(t, err)
	require.Len(t, bulk, 1)
	require.Equal(t, iosCfg, bulk[iosAppTeamID])

	// Cross-team isolation: same (adamID, platform) on a different team is independent.
	otherTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "Other Team"})
	require.NoError(t, err)
	otherTeamID := otherTeam.ID
	otherTeamAppTeamID := setupTestAppInFleet(t, ds, adamID, fleet.IOSPlatform, otherTeamID)
	otherTeamCfg := []byte(`<dict><key>team</key><string>other</string></dict>`)
	require.NoError(t, ds.updateVPPAppConfigurationTx(ctx, ds.writer(ctx), otherTeamAppTeamID, otherTeamCfg))
	gotOther, err := ds.GetVPPAppConfiguration(ctx, otherTeamAppTeamID)
	require.NoError(t, err)
	require.Equal(t, otherTeamCfg, gotOther)
	// The original team's row was not touched.
	gotOriginal, err := ds.GetVPPAppConfiguration(ctx, iosAppTeamID)
	require.NoError(t, err)
	require.Equal(t, iosCfg, gotOriginal)
	// BulkGet with the other team's version only returns its row.
	bulk, err = ds.BulkGetVPPAppConfigurations(ctx, []uint{otherTeamAppTeamID})
	require.NoError(t, err)
	require.Equal(t, otherTeamCfg, bulk[otherTeamAppTeamID])

	// Update: upsert overwrites.
	updated := []byte(`<dict><key>v</key><integer>2</integer></dict>`)
	require.NoError(t, ds.updateVPPAppConfigurationTx(ctx, ds.writer(ctx), iosAppTeamID, updated))
	gotIOS, err = ds.GetVPPAppConfiguration(ctx, iosAppTeamID)
	require.NoError(t, err)
	require.Equal(t, updated, gotIOS)

	// Cascade: dropping the parent vpp_apps row removes the config row.
	_, err = ds.writer(ctx).ExecContext(ctx, `DELETE FROM vpp_apps WHERE adam_id = ? AND platform = ?`, adamID, fleet.IPadOSPlatform)
	require.NoError(t, err)
	_, err = ds.GetVPPAppConfiguration(ctx, ipadAppTeamID)
	require.ErrorContains(t, err, "not found")
}

// testVPPAppConfigDeletedOnTeamDelete asserts DeleteTeam clears
// the team's app store app configurations.
func testVPPAppConfigDeletedOnTeamDelete(t *testing.T, ds *Datastore) {
	ctx := testCtx()
	const adamID = "vppcfg-team-delete"
	test.CreateInsertGlobalVPPToken(t, ds)
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "vpp-cfg-team-delete"})
	require.NoError(t, err)
	appTeamID := setupTestAppInFleet(t, ds, adamID, fleet.IOSPlatform, team.ID)

	require.NoError(t, ds.updateVPPAppConfigurationTx(ctx, ds.writer(ctx), appTeamID, []byte(`<dict/>`)))

	var beforeCount int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &beforeCount,
		`SELECT COUNT(*) FROM vpp_apps_teams WHERE global_or_team_id = ? AND configuration IS NOT NULL`, team.ID))
	require.Equal(t, 1, beforeCount)

	require.NoError(t, ds.DeleteTeam(ctx, team.ID))

	var afterCount int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &afterCount,
		`SELECT COUNT(*) FROM vpp_apps_teams WHERE global_or_team_id = ? AND configuration IS NOT NULL`, team.ID))
	require.Zero(t, afterCount, "app store app configurations orphaned after DeleteTeam")
}

// testVPPInstallEnqueuesConfigurationDict exercises the fan-in point that
// every VPP InstallApplication enqueue path lands on (nanoEnqueueVPPInstall):
//   - first install (manual / self-service / policy auto-install fulfillment)
//   - scheduled auto-update
//   - setup experience
//   - admin reinstall
//   - retry
//
// They all funnel through InsertHostVPPSoftwareInstall → activateNextUpcomingActivity
// → activateNextVPPAppInstallActivity → nanoEnqueueVPPInstall, so verifying
// that one path produces a command with the Configuration dict (and
// substituted host UUID) covers all of them by construction.
func testVPPInstallEnqueuesConfigurationDict(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "iosmac-host",
		UUID:           "test-host-uuid-9001",
		Platform:       string(fleet.IOSPlatform),
		HardwareSerial: "ABC-SERIAL",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	const adamID = "55556666"
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)
	vpp := &fleet.VPPApp{
		Name: "ConfigApp",
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   adamID,
				Platform: fleet.IOSPlatform,
			},
		},
		BundleIdentifier: adamID,
	}
	insertedApp, err := ds.InsertVPPAppWithTeam(ctx, vpp, nil, nil)
	require.NoError(t, err)

	// Configuration that exercises both static plist content and a
	// $FLEET_VAR_HOST_UUID substitution. global_or_team_id = 0 for "no team".
	const cfg = `<dict><key>S</key><string>$FLEET_VAR_HOST_UUID</string></dict>`
	require.NoError(t, ds.updateVPPAppConfigurationTx(ctx, ds.writer(ctx), insertedApp.AppTeamID, []byte(cfg)))

	const cmdUUID = "iosmac-cmd-1"
	require.NoError(t, ds.InsertHostVPPSoftwareInstall(ctx, host.ID, vpp.VPPAppID, cmdUUID, "evt-1", fleet.HostSoftwareInstallOptions{}))

	var commandXML string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &commandXML, "SELECT command FROM nano_commands WHERE command_uuid = ?", cmdUUID)
	})

	require.Contains(t, commandXML, "<key>Configuration</key>", "Configuration dict missing from InstallApplication command")
	require.Contains(t, commandXML, "test-host-uuid-9001", "$FLEET_VAR_HOST_UUID was not substituted")
	require.NotContains(t, commandXML, "$FLEET_VAR_HOST_UUID", "raw token leaked into device-bound XML")
	require.Contains(t, commandXML, "<key>iTunesStoreID</key>")
	require.Contains(t, commandXML, "<integer>"+adamID+"</integer>")
}

// testVPPInstallOmitsConfigurationOnMacOS confirms that when the configuration
// is set up under iOS but a macOS install runs, the macOS InstallApplication
// command does not carry a Configuration dict. Apple's MDM does not accept
// the same Configuration shape on macOS, so this is both a correctness and a
// safety check.
func testVPPInstallOmitsConfigurationOnMacOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "macos-host",
		UUID:           uuid.NewString(),
		Platform:       "darwin",
		HardwareSerial: uuid.NewString(),
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	const adamID = "macos-app-1"
	setupTestVPPApp(t, ds, adamID, fleet.MacOSPlatform)
	vpp := &fleet.VPPApp{
		Name: "MacApp",
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{AdamID: adamID, Platform: fleet.MacOSPlatform},
		},
		BundleIdentifier: adamID,
	}
	insertedApp, err := ds.InsertVPPAppWithTeam(ctx, vpp, nil, nil)
	require.NoError(t, err)

	// Seed a config row so we actually exercise the macOS guard, not just the
	// trivial "no config → no dict" case.
	const cfg = `<dict><key>S</key><string>$FLEET_VAR_HOST_UUID</string></dict>`
	require.NoError(t, ds.updateVPPAppConfigurationTx(ctx, ds.writer(ctx), insertedApp.AppTeamID, []byte(cfg)))

	const cmdUUID = "macos-cmd-1"
	require.NoError(t, ds.InsertHostVPPSoftwareInstall(ctx, host.ID, vpp.VPPAppID, cmdUUID, "evt-mac", fleet.HostSoftwareInstallOptions{}))

	var commandXML string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &commandXML, "SELECT command FROM nano_commands WHERE command_uuid = ?", cmdUUID)
	})
	require.NotContains(t, commandXML, "<key>Configuration</key>", "macOS VPP install must not carry Configuration dict even when config row exists")
	require.Contains(t, commandXML, "<key>iTunesStoreID</key>")
}

// testVPPInstallEnrollmentChannelRouting is the #48879 regression at the
// enqueue layer. The InstallApplication command's IsUserEnrollment flag (which
// omits ChangeManagementState, valid only on Apple's Account-Driven User
// Enrollment channel) must be driven by the actual enrollment CHANNEL — the
// host's primary nano_enrollments row (id = host UUID) being type
// "User Enrollment (Device)" — NOT by host_mdm.is_personal_enrollment. A
// manual-profile BYOD host has is_personal_enrollment=1 but is device-channel
// (primary row type "Device"), so its command must include ChangeManagementState
// exactly like company-owned manual.
func testVPPInstallEnrollmentChannelRouting(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	const adamID = "77778888"
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)
	vppApp := &fleet.VPPApp{
		Name:             "ChannelApp",
		VPPAppTeam:       fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: adamID, Platform: fleet.IOSPlatform}},
		BundleIdentifier: adamID,
	}
	_, err := ds.InsertVPPAppWithTeam(ctx, vppApp, nil, nil)
	require.NoError(t, err)

	enqueueAndReadCommand := func(t *testing.T, host *fleet.Host, cmdUUID string) string {
		require.NoError(t, ds.InsertHostVPPSoftwareInstall(ctx, host.ID, vppApp.VPPAppID, cmdUUID, "evt-"+cmdUUID, fleet.HostSoftwareInstallOptions{}))
		var commandXML string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &commandXML, "SELECT command FROM nano_commands WHERE command_uuid = ?", cmdUUID)
		})
		return commandXML
	}

	t.Run("manual-profile BYOD (personal flag, device channel) includes ChangeManagementState", func(t *testing.T) {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       "byod-manual-ios",
			UUID:           "byod-manual-uuid",
			Platform:       string(fleet.IOSPlatform),
			HardwareSerial: "BYOD-SERIAL",
		})
		require.NoError(t, err)
		// Device-channel enrollment (primary row type "Device") ...
		nanoEnroll(t, ds, host, false)
		// ... but flagged personal in host_mdm, like a manual BYOD profile.
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, host.ID, false, true, "https://fleetdm.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeManualProfile))

		commandXML := enqueueAndReadCommand(t, host, "byod-manual-cmd")
		require.Contains(t, commandXML, "<key>ChangeManagementState</key>",
			"manual-profile BYOD is device-channel and must include ChangeManagementState despite is_personal_enrollment=1 (#48879)")
	})

	t.Run("account-driven user enrollment omits ChangeManagementState", func(t *testing.T) {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       "adue-ios",
			UUID:           "adue-uuid",
			Platform:       string(fleet.IOSPlatform),
			HardwareSerial: "ADUE-SERIAL",
		})
		require.NoError(t, err)
		// Account-Driven User Enrollment: the primary enrollment row (id = host
		// UUID) is type "User Enrollment (Device)".
		nanoEnrollUserDevice(t, ds, host)
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, host.ID, false, true, "https://fleetdm.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeAccountDriven))

		commandXML := enqueueAndReadCommand(t, host, "adue-cmd")
		require.NotContains(t, commandXML, "<key>ChangeManagementState</key>",
			"account-driven user enrollment must omit ChangeManagementState")
	})
}

func testHasVPPAppConfigurationChanged(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	const adamID = "1234567890"
	test.CreateInsertGlobalVPPToken(t, ds)
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)
	teamID := setupTestTeam(t, ds)
	appTeamID := setupTestAppInFleet(t, ds, adamID, fleet.IOSPlatform, teamID)

	stored := []byte(`<dict><key>v</key><integer>1</integer></dict>`)
	require.NoError(t, ds.updateVPPAppConfigurationTx(testCtx(), ds.writer(testCtx()), appTeamID, stored))

	cases := []struct {
		desc      string
		incoming  []byte
		compareID string
		want      bool
	}{
		{"identical", stored, adamID, false},
		{"different content", []byte(`<dict><key>v</key><integer>2</integer></dict>`), adamID, true},
		{"empty incoming against existing means delete", nil, adamID, true},
		{"empty incoming against non-existing", nil, "9999999999", false},
		{"non-empty against non-existing", stored, "9999999999", true},
	}
	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			got, err := ds.HasVPPAppConfigurationChanged(ctx, fleet.IOSPlatform, c.compareID, teamID, nil, c.incoming)
			require.NoError(t, err)
			require.Equal(t, c.want, got)
		})
	}
}

func testVPPClientUsers(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	tokenA, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "fleet-org-A", "loc-a")
	require.NoError(t, err)
	tokenADB, err := ds.InsertVPPToken(ctx, tokenA)
	require.NoError(t, err)
	tokenB, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "fleet-org-B", "loc-b")
	require.NoError(t, err)
	tokenBDB, err := ds.InsertVPPToken(ctx, tokenB)
	require.NoError(t, err)

	// Not-found returns the standard fleet.IsNotFound error.
	_, err = ds.GetVPPClientUser(ctx, tokenADB.ID, "user@example.com")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	// Insert a pending row.
	require.NoError(t, ds.InsertVPPClientUser(ctx, &fleet.VPPClientUser{
		VPPTokenID:     tokenADB.ID,
		ManagedAppleID: "user@example.com",
		ClientUserID:   "11111111-1111-1111-1111-111111111111",
		Status:         fleet.VPPClientUserStatusPending,
	}))

	got, err := ds.GetVPPClientUser(ctx, tokenADB.ID, "user@example.com")
	require.NoError(t, err)
	require.Equal(t, fleet.VPPClientUserStatusPending, got.Status)
	require.Equal(t, "11111111-1111-1111-1111-111111111111", got.ClientUserID)
	require.Nil(t, got.AppleUserID)

	// Upsert: same (vpp_token_id, managed_apple_id) updates client_user_id, status, apple_user_id.
	appleUserID := "apple-user-1"
	require.NoError(t, ds.InsertVPPClientUser(ctx, &fleet.VPPClientUser{
		VPPTokenID:     tokenADB.ID,
		ManagedAppleID: "user@example.com",
		ClientUserID:   "22222222-2222-2222-2222-222222222222",
		AppleUserID:    &appleUserID,
		Status:         fleet.VPPClientUserStatusRegistered,
	}))

	got, err = ds.GetVPPClientUser(ctx, tokenADB.ID, "user@example.com")
	require.NoError(t, err)
	require.Equal(t, fleet.VPPClientUserStatusRegistered, got.Status)
	require.Equal(t, "22222222-2222-2222-2222-222222222222", got.ClientUserID)
	require.NotNil(t, got.AppleUserID)
	require.Equal(t, "apple-user-1", *got.AppleUserID)

	// Same Managed Apple ID under a different token coexists (separate VPP location).
	require.NoError(t, ds.InsertVPPClientUser(ctx, &fleet.VPPClientUser{
		VPPTokenID:     tokenBDB.ID,
		ManagedAppleID: "user@example.com",
		ClientUserID:   "33333333-3333-3333-3333-333333333333",
		Status:         fleet.VPPClientUserStatusRegistered,
	}))

	gotA, err := ds.GetVPPClientUser(ctx, tokenADB.ID, "user@example.com")
	require.NoError(t, err)
	gotB, err := ds.GetVPPClientUser(ctx, tokenBDB.ID, "user@example.com")
	require.NoError(t, err)
	require.NotEqual(t, gotA.ClientUserID, gotB.ClientUserID)

	// Defaulting: empty status field falls back to 'pending'.
	require.NoError(t, ds.InsertVPPClientUser(ctx, &fleet.VPPClientUser{
		VPPTokenID:     tokenADB.ID,
		ManagedAppleID: "second@example.com",
		ClientUserID:   "44444444-4444-4444-4444-444444444444",
	}))
	gotDefault, err := ds.GetVPPClientUser(ctx, tokenADB.ID, "second@example.com")
	require.NoError(t, err)
	require.Equal(t, fleet.VPPClientUserStatusPending, gotDefault.Status)

	// FK CASCADE: deleting the parent token clears the rows.
	require.NoError(t, ds.DeleteVPPToken(ctx, tokenBDB.ID))
	_, err = ds.GetVPPClientUser(ctx, tokenBDB.ID, "user@example.com")
	require.True(t, fleet.IsNotFound(err))
}

// testBackfillVPPAppCountriesLowestIDWins guards the deterministic
// lowest-id-wins behavior of the backfill SQL when multiple eligible
// (token, country) candidates exist via vpp_apps_teams. Without this,
// MySQL's join-row choice could silently flip across runs.
func testBackfillVPPAppCountriesLowestIDWins(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "country-backfill-team-1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "country-backfill-team-2"})
	require.NoError(t, err)

	// tok1 is set up to be the lower-id (US) candidate, tok2 the higher-id
	// (DE) candidate, so the assertion below pins which country wins.
	tok1Data, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "BackfillUS", "US Library")
	require.NoError(t, err)
	tok1Data.CountryCode = "us"
	tok1, err := ds.InsertVPPToken(ctx, tok1Data)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok1.ID, []uint{team1.ID})
	require.NoError(t, err)

	tok2Data, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "BackfillDE", "DE Library")
	require.NoError(t, err)
	tok2Data.CountryCode = "de"
	tok2, err := ds.InsertVPPToken(ctx, tok2Data)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok2.ID, []uint{team2.ID})
	require.NoError(t, err)
	require.Less(t, tok1.ID, tok2.ID, "test setup expects tok1 to have the lower id")

	// Both teams own the same app, so the backfill UPDATE has two candidate
	// (token, country) tuples to choose from.
	app := &fleet.VPPApp{
		Name:             "Backfill App",
		BundleIdentifier: "com.app.backfill",
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{AdamID: "adam_backfill_low_id", Platform: fleet.MacOSPlatform},
		},
	}
	_, err = ds.InsertVPPAppWithTeam(ctx, app, &team1.ID, nil)
	require.NoError(t, err)
	_, err = ds.InsertVPPAppWithTeam(ctx, app, &team2.ID, nil)
	require.NoError(t, err)

	// InsertVPPAppWithTeam may have already populated country_code from the
	// adding token, so reset it to NULL to force the backfill to do work.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE vpp_apps SET country_code = NULL WHERE adam_id = ? AND platform = ?`,
			"adam_backfill_low_id", fleet.MacOSPlatform)
		return err
	})

	rows, err := ds.BackfillVPPAppCountriesFromTokens(ctx)
	require.NoError(t, err)
	require.GreaterOrEqual(t, rows, int64(1))

	got, err := ds.GetVPPAppByAdamIDPlatform(ctx, "adam_backfill_low_id", fleet.MacOSPlatform)
	require.NoError(t, err)
	require.Equal(t, "us", got.CountryCode, "lowest-id token's country should win")

	// A second run should be idempotent once everything is filled.
	rows, err = ds.BackfillVPPAppCountriesFromTokens(ctx)
	require.NoError(t, err)
	require.Zero(t, rows, "second run should be a no-op")
}

// testGetVPPTokenOwningAppInCountrySkipsExpired guards the renew_at filter
// so an expired token is treated as no eligible owner instead of being
// returned and used for an Apple call that would fail.
func testGetVPPTokenOwningAppInCountrySkipsExpired(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "expired-token-team-1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "expired-token-team-2"})
	require.NoError(t, err)

	expiredData, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "ExpiredUS", "Expired Library")
	require.NoError(t, err)
	expiredData.CountryCode = "us"
	expiredTok, err := ds.InsertVPPToken(ctx, expiredData)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, expiredTok.ID, []uint{team1.ID})
	require.NoError(t, err)
	// renew_at is forced into the past so the filter has to exclude this
	// token, since CreateVPPTokenData picks a future expiration.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE vpp_tokens SET renew_at = ? WHERE id = ?`,
			time.Now().Add(-1*time.Hour), expiredTok.ID)
		return err
	})

	validData, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "ValidUS", "Valid Library")
	require.NoError(t, err)
	validData.CountryCode = "us"
	validTok, err := ds.InsertVPPToken(ctx, validData)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, validTok.ID, []uint{team2.ID})
	require.NoError(t, err)

	app := &fleet.VPPApp{
		Name:             "Expired-Filter App",
		BundleIdentifier: "com.app.expired",
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{AdamID: "adam_expired_filter", Platform: fleet.MacOSPlatform},
		},
	}
	_, err = ds.InsertVPPAppWithTeam(ctx, app, &team1.ID, nil)
	require.NoError(t, err)
	_, err = ds.InsertVPPAppWithTeam(ctx, app, &team2.ID, nil)
	require.NoError(t, err)

	got, err := ds.GetVPPTokenOwningAppInCountry(ctx, "adam_expired_filter", fleet.MacOSPlatform, "us")
	require.NoError(t, err)
	require.Equal(t, validTok.ID, got.ID, "expected the non-expired token to be picked")

	// With the valid token gone the only eligible candidate is expired, so
	// NotFound signals callers to take the re-anchor path.
	require.NoError(t, ds.DeleteVPPToken(ctx, validTok.ID))
	_, err = ds.GetVPPTokenOwningAppInCountry(ctx, "adam_expired_filter", fleet.MacOSPlatform, "us")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err), "expected NotFound when only expired tokens remain")
}

// A host with two queued VPP installs for the same app (one lower priority, the
// other later created_at) must still be counted once: the old OR-based anti-join
// let each row dominate the other and dropped the host entirely.
func testVPPSummaryUpcomingPerHostNoDropout(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	test.CreateInsertGlobalVPPToken(t, ds)
	app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vppdrop", BundleIdentifier: "com.app.vppdrop",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_drop", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	appID := app.VPPAppID

	host := test.NewHost(t, ds, "vppdrop-host", "1", "vppdropkey", "vppdropuuid", time.Now())

	// Seed two cross-dominant upcoming vpp_app_install rows for the same
	// host+app: row B has the lower priority, row A has the later created_at.
	insert := func(execID string, priority, createdOffsetMicros int) {
		res, err := ds.writer(ctx).ExecContext(ctx, `
INSERT INTO upcoming_activities
	(host_id, priority, fleet_initiated, activity_type, execution_id, payload, created_at)
VALUES
	(?, ?, 1, 'vpp_app_install', ?, JSON_OBJECT('self_service', false), NOW(6) + INTERVAL ? MICROSECOND)`,
			host.ID, priority, execID, createdOffsetMicros)
		require.NoError(t, err)
		uaID, err := res.LastInsertId()
		require.NoError(t, err)
		_, err = ds.writer(ctx).ExecContext(ctx, `
INSERT INTO vpp_app_upcoming_activities
	(upcoming_activity_id, adam_id, platform, vpp_app_team_id)
VALUES (?, ?, ?, ?)`, uaID, appID.AdamID, appID.Platform, app.AppTeamID)
		require.NoError(t, err)
	}
	insert("vppdrop-B", -1, 0)  // lower priority, earlier created_at
	insert("vppdrop-A", 0, 100) // higher priority, later created_at

	summaries, err := ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: app.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 1}, summaries[app.AppTeamID])
}

func testAndroidAppsInScopeHostVitalsExcludeAnyLabel(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newNonMember, err := ds.NewAndroidHost(ctx, createAndroidHost("es-id-non-member"), false)
	require.NoError(t, err)
	nonMember := newNonMember.Host
	newMember, err := ds.NewAndroidHost(ctx, createAndroidHost("es-id-member"), false)
	require.NoError(t, err)
	member := newMember.Host
	setAndroidHostAppliedPolicy(t, ds, nonMember.UUID, &nonMember.UUID)
	setAndroidHostAppliedPolicy(t, ds, member.UUID, &member.UUID)

	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Test org"+t.Name(), "Test location"+t.Name())
	require.NoError(t, err)
	tok, err := ds.InsertVPPToken(ctx, dataToken)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok.ID, []uint{})
	require.NoError(t, err)

	const adamID = "com.example.app"
	app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name:             "android-app",
		BundleIdentifier: adamID,
		LatestVersion:    "1.0",
		VPPAppTeam:       fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: adamID, Platform: fleet.AndroidPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	appTeamID := app.VPPAppTeam.AppTeamID

	hostVitalsLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "exclude-hv", LabelMembershipType: fleet.LabelMembershipTypeHostVitals})
	require.NoError(t, err)
	dynamicLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "exclude-dyn", Query: "select 1"})
	require.NoError(t, err)
	require.NoError(t, ds.AddLabelsToHost(ctx, member.ID, []uint{hostVitalsLabel.ID}))

	require.NoError(t, setOrUpdateSoftwareInstallerLabelsDB(ctx, ds.writer(ctx), appTeamID, excludeAnyLabelScope(hostVitalsLabel), softwareTypeVPP))

	expectedApps := []fleet.VPPAppTeam{{AdamID: adamID, AppTeamID: appTeamID}}
	appIDs, err := ds.GetAndroidAppsInScopeForHost(ctx, nonMember.ID)
	require.NoError(t, err)
	require.Equal(t, expectedApps, appIDs)

	appIDs, err = ds.GetAndroidAppsInScopeForHost(ctx, member.ID)
	require.NoError(t, err)
	require.Empty(t, appIDs)

	// a dynamic exclude label the host has never reported on still withholds the app.
	require.NoError(t, setOrUpdateSoftwareInstallerLabelsDB(ctx, ds.writer(ctx), appTeamID, excludeAnyLabelScope(dynamicLabel), softwareTypeVPP))

	appIDs, err = ds.GetAndroidAppsInScopeForHost(ctx, nonMember.ID)
	require.NoError(t, err)
	require.Empty(t, appIDs)
}

func testListAndroidAppsInScopeForHosts(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "apps-in-scope-for-hosts"})
	require.NoError(t, err)

	unassigned, err := ds.NewAndroidHost(ctx, createAndroidHost("scope-unassigned"), false)
	require.NoError(t, err)
	memberHost := createAndroidHost("scope-member")
	memberHost.Host.TeamID = &team.ID
	member, err := ds.NewAndroidHost(ctx, memberHost, false)
	require.NoError(t, err)
	nonMemberHost := createAndroidHost("scope-non-member")
	nonMemberHost.Host.TeamID = &team.ID
	nonMember, err := ds.NewAndroidHost(ctx, nonMemberHost, false)
	require.NoError(t, err)

	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Test org"+t.Name(), "Test location"+t.Name())
	require.NoError(t, err)
	tok, err := ds.InsertVPPToken(ctx, dataToken)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok.ID, []uint{})
	require.NoError(t, err)

	// add an Unassigned app, a fleet app without labels and a fleet app that includes a manual label only the member has
	unassignedApp, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "unassigned-app", BundleIdentifier: "com.scope.unassigned", LatestVersion: "1.0",
		AdamID: "com.scope.unassigned", Platform: fleet.AndroidPlatform,
	}, nil, nil)
	require.NoError(t, err)
	allApp, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "all-app", BundleIdentifier: "com.scope.all", LatestVersion: "1.0",
		AdamID: "com.scope.all", Platform: fleet.AndroidPlatform,
	}, &team.ID, nil)
	require.NoError(t, err)
	labeledApp, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "labeled-app", BundleIdentifier: "com.scope.labeled", LatestVersion: "1.0",
		AdamID: "com.scope.labeled", Platform: fleet.AndroidPlatform,
	}, &team.ID, nil)
	require.NoError(t, err)
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "scope-include", LabelMembershipType: fleet.LabelMembershipTypeManual})
	require.NoError(t, err)
	require.NoError(t, ds.AddLabelsToHost(ctx, member.Host.ID, []uint{label.ID}))
	includeAnyScope := fleet.LabelIdentsWithScope{
		LabelScope: fleet.LabelScopeIncludeAny,
		ByName:     map[string]fleet.LabelIdent{label.Name: {LabelName: label.Name, LabelID: label.ID}},
	}
	require.NoError(t, setOrUpdateSoftwareInstallerLabelsDB(ctx, ds.writer(ctx), labeledApp.VPPAppTeam.AppTeamID, includeAnyScope, softwareTypeVPP))

	// list the apps in scope for the three hosts, each host should get its fleet's apps its labels include
	hostIDs := []uint{unassigned.Host.ID, member.Host.ID, nonMember.Host.ID}
	appsByHostID, err := ds.ListAndroidAppsInScopeForHosts(ctx, hostIDs)
	require.NoError(t, err)
	require.Equal(t, []fleet.VPPAppTeam{{AdamID: "com.scope.unassigned", AppTeamID: unassignedApp.VPPAppTeam.AppTeamID}}, appsByHostID[unassigned.Host.ID])
	require.Equal(t, []fleet.VPPAppTeam{
		{AdamID: "com.scope.all", AppTeamID: allApp.VPPAppTeam.AppTeamID},
		{AdamID: "com.scope.labeled", AppTeamID: labeledApp.VPPAppTeam.AppTeamID},
	}, appsByHostID[member.Host.ID])
	require.Equal(t, []fleet.VPPAppTeam{{AdamID: "com.scope.all", AppTeamID: allApp.VPPAppTeam.AppTeamID}}, appsByHostID[nonMember.Host.ID])

	// list each host's apps on its own, they should be the apps listed for all the hosts at once
	for _, hostID := range hostIDs {
		singleHostApps, err := ds.GetAndroidAppsInScopeForHost(ctx, hostID)
		require.NoError(t, err)
		require.Equal(t, singleHostApps, appsByHostID[hostID])
	}
}

func testRetryVPPInstallMovesSetupExperienceStep(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "test-host-setup-experience",
		UUID:           uuid.NewString(),
		Platform:       "darwin",
		HardwareSerial: uuid.NewString(),
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	adamID := "adam_vpp_setup_experience"
	vpp := &fleet.VPPApp{
		Name:             "setup experience app",
		AdamID:           adamID,
		Platform:         fleet.MacOSPlatform,
		BundleIdentifier: adamID,
	}
	_, err = ds.InsertVPPAppWithTeam(ctx, vpp, nil, nil)
	require.NoError(t, err)

	cmdUUID := "cmd-uuid-setup-experience"
	err = ds.InsertHostVPPSoftwareInstall(ctx, host.ID, vpp.VPPAppID, cmdUUID, "event-1",
		fleet.HostSoftwareInstallOptions{ForSetupExperience: true})
	require.NoError(t, err)

	var vppAppsTeamsID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &vppAppsTeamsID, `SELECT id FROM vpp_apps_teams WHERE adam_id = ?`, adamID)
	})

	// Point the step at the install's command uuid, the way SetupExperienceNextStep records it
	// when it enqueues the install
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO setup_experience_status_results (host_uuid, name, status, vpp_app_team_id, nano_command_uuid) VALUES (?, ?, ?, ?, ?)`,
			host.UUID, vpp.Name, fleet.SetupExperienceStatusRunning, vppAppsTeamsID, cmdUUID)
		return err
	})

	install, err := ds.GetHostVPPInstallByCommandUUID(ctx, cmdUUID)
	require.NoError(t, err)
	require.NotNil(t, install)

	err = ds.RetryVPPInstall(ctx, install)
	require.NoError(t, err)

	// Check the step followed the install to its new command uuid, without which no later command
	// result can match the step again
	var newCmdUUID, stepCmdUUID string
	var stepStatus fleet.SetupExperienceStatusResultStatus
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		err := sqlx.GetContext(ctx, q, &newCmdUUID,
			`SELECT command_uuid FROM host_vpp_software_installs WHERE host_id = ?`, host.ID)
		if err != nil {
			return err
		}
		return sqlx.GetContext(ctx, q, &stepCmdUUID,
			`SELECT nano_command_uuid FROM setup_experience_status_results WHERE host_uuid = ?`, host.UUID)
	})
	require.NotEqual(t, cmdUUID, newCmdUUID)
	require.Equal(t, newCmdUUID, stepCmdUUID)

	// Check the retry left the step running, it only resolves once the attempts are used up
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &stepStatus,
			`SELECT status FROM setup_experience_status_results WHERE host_uuid = ?`, host.UUID)
	})
	require.Equal(t, fleet.SetupExperienceStatusRunning, stepStatus)

	// Check the result of the retried command can still resolve the step, which is how it gets
	// marked failed once the attempts are used up
	updated, err := ds.MaybeUpdateSetupExperienceVPPStatus(ctx, host.UUID, newCmdUUID, fleet.SetupExperienceStatusFailure)
	require.NoError(t, err)
	require.True(t, updated)

	// Check a retry arriving after the step is already resolved leaves it pointing at the command
	// that resolved it, rather than re-pointing a finished result at an unrelated command
	install, err = ds.GetHostVPPInstallByCommandUUID(ctx, newCmdUUID)
	require.NoError(t, err)
	require.NoError(t, ds.RetryVPPInstall(ctx, install))

	var resolvedStepCmdUUID string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &resolvedStepCmdUUID,
			`SELECT nano_command_uuid FROM setup_experience_status_results WHERE host_uuid = ?`, host.UUID)
	})
	require.Equal(t, newCmdUUID, resolvedStepCmdUUID)
}

func testVPPInstallLinksAppStoreAppInstance(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "vpp-instance-link-team"})
	require.NoError(t, err)

	const adamID = "77778888"
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)
	noTeamApp, err := ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, adamID, fleet.IOSPlatform, nil)
	require.NoError(t, err)
	teamApp, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name:             "InstanceApp",
		AdamID:           adamID,
		Platform:         fleet.IOSPlatform,
		BundleIdentifier: adamID,
	}, &team.ID, nil)
	require.NoError(t, err)

	noTeamHost, err := ds.NewHost(ctx, &fleet.Host{Hostname: "no-team-host", UUID: "vpp-instance-link-no-team", Platform: string(fleet.IOSPlatform), HardwareSerial: "SERIAL-1"})
	require.NoError(t, err)
	nanoEnroll(t, ds, noTeamHost, false)
	teamHost, err := ds.NewHost(ctx, &fleet.Host{Hostname: "team-host", UUID: "vpp-instance-link-team", Platform: string(fleet.IOSPlatform), HardwareSerial: "SERIAL-2", TeamID: &team.ID})
	require.NoError(t, err)
	nanoEnroll(t, ds, teamHost, false)

	const selectQueuedAppTeamID = `SELECT vaua.vpp_app_team_id FROM vpp_app_upcoming_activities vaua JOIN upcoming_activities ua ON ua.id = vaua.upcoming_activity_id WHERE ua.execution_id = ?`
	const selectInstallAppTeamID = `SELECT vpp_app_team_id FROM host_vpp_software_installs WHERE command_uuid = ?`

	// install the app on the host in no team, the queued and started install should link to the no team instance
	err = ds.InsertHostVPPSoftwareInstall(ctx, noTeamHost.ID, noTeamApp.VPPAppID, "no-team-cmd", "evt-1", fleet.HostSoftwareInstallOptions{VPPAppTeamID: noTeamApp.AppTeamID})
	require.NoError(t, err)
	var linkedAppTeamID *uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &linkedAppTeamID, selectQueuedAppTeamID, "no-team-cmd")
	})
	require.NotNil(t, linkedAppTeamID)
	require.Equal(t, noTeamApp.AppTeamID, *linkedAppTeamID)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &linkedAppTeamID, selectInstallAppTeamID, "no-team-cmd")
	})
	require.NotNil(t, linkedAppTeamID)
	require.Equal(t, noTeamApp.AppTeamID, *linkedAppTeamID)

	// install the app on the host in the team, the queued and started install should link to the team instance
	err = ds.InsertHostVPPSoftwareInstall(ctx, teamHost.ID, teamApp.VPPAppID, "team-cmd", "evt-2", fleet.HostSoftwareInstallOptions{VPPAppTeamID: teamApp.AppTeamID})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &linkedAppTeamID, selectQueuedAppTeamID, "team-cmd")
	})
	require.NotNil(t, linkedAppTeamID)
	require.Equal(t, teamApp.AppTeamID, *linkedAppTeamID)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &linkedAppTeamID, selectInstallAppTeamID, "team-cmd")
	})
	require.NotNil(t, linkedAppTeamID)
	require.Equal(t, teamApp.AppTeamID, *linkedAppTeamID)

	// record a failed install on the host in the team, the install should link to the team instance
	_, _, err = ds.RecordFailedVPPAppInstall(ctx, teamHost.ID, teamApp.VPPAppID, "team-failed-cmd", "failed", fleet.HostSoftwareInstallOptions{VPPAppTeamID: teamApp.AppTeamID})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &linkedAppTeamID, selectInstallAppTeamID, "team-failed-cmd")
	})
	require.NotNil(t, linkedAppTeamID)
	require.Equal(t, teamApp.AppTeamID, *linkedAppTeamID)
}

func testVPPInstallRecordsToken(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	tok := test.CreateInsertGlobalVPPToken(t, ds)
	require.NotNil(t, tok)

	const adamID1, adamID2 = "55550001", "55550002"
	setupTestVPPApp(t, ds, adamID1, fleet.IOSPlatform)
	setupTestVPPApp(t, ds, adamID2, fleet.IOSPlatform)
	app1, err := ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, adamID1, fleet.IOSPlatform, nil)
	require.NoError(t, err)
	app2, err := ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, adamID2, fleet.IOSPlatform, nil)
	require.NoError(t, err)

	host, err := ds.NewHost(ctx, &fleet.Host{Hostname: "token-host", UUID: "vpp-record-token", Platform: string(fleet.IOSPlatform), HardwareSerial: "SERIAL-TOKEN"})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	selectToken := func(query, cmd string) *uint {
		var id *uint
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			err := sqlx.GetContext(ctx, q, &id, query, cmd)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		})
		return id
	}
	const (
		selectQueued  = `SELECT vaua.vpp_token_id FROM vpp_app_upcoming_activities vaua JOIN upcoming_activities ua ON ua.id = vaua.upcoming_activity_id WHERE ua.execution_id = ?`
		selectInstall = `SELECT vpp_token_id FROM host_vpp_software_installs WHERE command_uuid = ?`
	)

	// the first install activates right away, the token follows it from the queue row to the install row
	require.NoError(t, ds.InsertHostVPPSoftwareInstall(ctx, host.ID, app1.VPPAppID, "token-cmd-1", "evt-1",
		fleet.HostSoftwareInstallOptions{VPPAppTeamID: app1.AppTeamID, VPPTokenID: tok.ID}))
	require.Equal(t, &tok.ID, selectToken(selectQueued, "token-cmd-1"))
	require.Equal(t, &tok.ID, selectToken(selectInstall, "token-cmd-1"))

	info, err := ds.GetVPPInstallReleaseInfoForCancel(ctx, host.ID, "token-cmd-1")
	require.NoError(t, err)
	require.Equal(t, &tok.ID, info.VPPTokenID)

	// the second install stays queued behind the first
	require.NoError(t, ds.InsertHostVPPSoftwareInstall(ctx, host.ID, app2.VPPAppID, "token-cmd-2", "evt-2",
		fleet.HostSoftwareInstallOptions{VPPAppTeamID: app2.AppTeamID, VPPTokenID: tok.ID}))
	require.Equal(t, &tok.ID, selectToken(selectQueued, "token-cmd-2"))
	require.Nil(t, selectToken(selectInstall, "token-cmd-2"))
	info, err = ds.GetVPPInstallReleaseInfoForCancel(ctx, host.ID, "token-cmd-2")
	require.NoError(t, err)
	require.Equal(t, &tok.ID, info.VPPTokenID)

	// a queued install without a recorded token falls back to the app's token
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE vpp_app_upcoming_activities vaua JOIN upcoming_activities ua ON ua.id = vaua.upcoming_activity_id
			SET vaua.vpp_token_id = NULL WHERE ua.execution_id = 'token-cmd-2'`)
		return err
	})
	info, err = ds.GetVPPInstallReleaseInfoForCancel(ctx, host.ID, "token-cmd-2")
	require.NoError(t, err)
	require.Equal(t, &tok.ID, info.VPPTokenID)

	// an activated install without a recorded token falls back to the app's token too
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_vpp_software_installs SET vpp_token_id = NULL WHERE command_uuid = 'token-cmd-1'`)
		return err
	})
	info, err = ds.GetVPPInstallReleaseInfoForCancel(ctx, host.ID, "token-cmd-1")
	require.NoError(t, err)
	require.Equal(t, &tok.ID, info.VPPTokenID)

	// neither the install nor the app row knows the token
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(ctx, `UPDATE vpp_apps_teams SET vpp_token_id = NULL WHERE id IN (?, ?)`, app1.AppTeamID, app2.AppTeamID); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx, `UPDATE vpp_app_upcoming_activities vaua JOIN upcoming_activities ua ON ua.id = vaua.upcoming_activity_id
			SET vaua.vpp_token_id = NULL WHERE ua.execution_id = 'token-cmd-2'`)
		return err
	})
	for _, cmd := range []string{"token-cmd-1", "token-cmd-2"} {
		info, err = ds.GetVPPInstallReleaseInfoForCancel(ctx, host.ID, cmd)
		require.NoError(t, err)
		require.Nil(t, info.VPPTokenID, cmd)
	}

	// a failed install records the token, and none when unknown
	_, act, err := ds.RecordFailedVPPAppInstall(ctx, host.ID, app1.VPPAppID, "token-failed-cmd", "failed",
		fleet.HostSoftwareInstallOptions{VPPAppTeamID: app1.AppTeamID, VPPTokenID: tok.ID})
	require.NoError(t, err)
	require.NotNil(t, act)
	require.Equal(t, &tok.ID, selectToken(selectInstall, "token-failed-cmd"))
	require.Equal(t, &fleet.ActivityVPPToken{ID: tok.ID, Location: tok.Location, CountryCode: tok.CountryCode}, act.VPPToken)
	_, act, err = ds.RecordFailedVPPAppInstall(ctx, host.ID, app1.VPPAppID, "token-failed-cmd-2", "failed",
		fleet.HostSoftwareInstallOptions{VPPAppTeamID: app1.AppTeamID})
	require.NoError(t, err)
	require.NotNil(t, act)
	require.Nil(t, selectToken(selectInstall, "token-failed-cmd-2"))
	require.Nil(t, act.VPPToken)

	// the recorded token wins over the app row's token, for queued and activated installs,
	// and survives the app row being deleted
	otherData, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Diddy Kong", "Treehouse")
	require.NoError(t, err)
	otherTok, err := ds.InsertVPPToken(ctx, otherData)
	require.NoError(t, err)

	const adamID3, adamID4 = "55550003", "55550004"
	setupTestVPPApp(t, ds, adamID3, fleet.IOSPlatform)
	setupTestVPPApp(t, ds, adamID4, fleet.IOSPlatform)
	app3, err := ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, adamID3, fleet.IOSPlatform, nil)
	require.NoError(t, err)
	app4, err := ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, adamID4, fleet.IOSPlatform, nil)
	require.NoError(t, err)
	host2, err := ds.NewHost(ctx, &fleet.Host{Hostname: "token-host-2", UUID: "vpp-record-token-2", Platform: string(fleet.IOSPlatform), HardwareSerial: "SERIAL-TOKEN-2"})
	require.NoError(t, err)
	nanoEnroll(t, ds, host2, false)

	// activated install and queued install, both recording otherTok while the app rows hold tok
	require.NoError(t, ds.InsertHostVPPSoftwareInstall(ctx, host2.ID, app3.VPPAppID, "token-cmd-3", "evt-3",
		fleet.HostSoftwareInstallOptions{VPPAppTeamID: app3.AppTeamID, VPPTokenID: otherTok.ID}))
	require.NoError(t, ds.InsertHostVPPSoftwareInstall(ctx, host2.ID, app4.VPPAppID, "token-cmd-4", "evt-4",
		fleet.HostSoftwareInstallOptions{VPPAppTeamID: app4.AppTeamID, VPPTokenID: otherTok.ID}))
	require.NotNil(t, selectToken(selectInstall, "token-cmd-3"))
	require.Nil(t, selectToken(selectInstall, "token-cmd-4"))
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE vpp_apps_teams SET vpp_token_id = ? WHERE id IN (?, ?)`, tok.ID, app3.AppTeamID, app4.AppTeamID)
		return err
	})
	for _, cmd := range []string{"token-cmd-3", "token-cmd-4"} {
		info, err = ds.GetVPPInstallReleaseInfoForCancel(ctx, host2.ID, cmd)
		require.NoError(t, err)
		require.Equal(t, &otherTok.ID, info.VPPTokenID, cmd)
	}

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM vpp_apps_teams WHERE id IN (?, ?)`, app3.AppTeamID, app4.AppTeamID)
		return err
	})
	for _, cmd := range []string{"token-cmd-3", "token-cmd-4"} {
		info, err = ds.GetVPPInstallReleaseInfoForCancel(ctx, host2.ID, cmd)
		require.NoError(t, err)
		require.Equal(t, &otherTok.ID, info.VPPTokenID, cmd)
	}

	// the MDM result activity carries the install's own token, and nil once that token is deleted
	cmdResult := &mdm.CommandResults{CommandUUID: "token-cmd-3", Status: fleet.MDMAppleStatusAcknowledged}
	_, act, err = ds.GetPastActivityDataForVPPAppInstall(ctx, cmdResult)
	require.NoError(t, err)
	require.Equal(t, &fleet.ActivityVPPToken{ID: otherTok.ID, Location: otherTok.Location, CountryCode: otherTok.CountryCode}, act.VPPToken)

	require.NoError(t, ds.DeleteVPPToken(ctx, otherTok.ID))
	require.Nil(t, selectToken(selectInstall, "token-cmd-3"))
	_, act, err = ds.GetPastActivityDataForVPPAppInstall(ctx, cmdResult)
	require.NoError(t, err)
	require.Nil(t, act.VPPToken)
}

func testVPPTokenChoice(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "token-choice"})
	require.NoError(t, err)

	// the first token added sorts last by org name
	dataZ, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Zed Org", "Zed Location")
	require.NoError(t, err)
	dataA, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Alpha Org", "Alpha Location")
	require.NoError(t, err)
	tokZ, err := ds.InsertVPPToken(ctx, dataZ)
	require.NoError(t, err)
	tokA, err := ds.InsertVPPToken(ctx, dataA)
	require.NoError(t, err)
	require.Less(t, tokZ.ID, tokA.ID)
	for _, id := range []uint{tokZ.ID, tokA.ID} {
		_, err = ds.UpdateVPPTokenTeams(ctx, id, []uint{team.ID})
		require.NoError(t, err)
	}

	toks, err := ds.ListVPPTokens(ctx)
	require.NoError(t, err)
	require.Len(t, toks, 2)
	require.Equal(t, tokZ.ID, toks[0].ID)
	require.Equal(t, tokA.ID, toks[1].ID)

	// a NULL created_at reads back as nil
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE vpp_tokens SET created_at = NULL WHERE id = ?`, tokZ.ID)
		return err
	})
	got, err := ds.GetVPPToken(ctx, tokZ.ID)
	require.NoError(t, err)
	require.Nil(t, got.CreatedAt)
	got, err = ds.GetVPPTokenByTeamID(ctx, &team.ID)
	require.NoError(t, err)
	require.Equal(t, tokZ.ID, got.ID)
	require.Nil(t, got.CreatedAt)
	toks, err = ds.ListVPPTokens(ctx)
	require.NoError(t, err)
	require.Len(t, toks, 2)
	require.Nil(t, toks[0].CreatedAt)
	require.NotNil(t, toks[1].CreatedAt)

	newApp := func(adamID string, platform fleet.InstallableDevicePlatform, tokenID *uint) *fleet.VPPApp {
		app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			AdamID:           adamID,
			Platform:         platform,
			VPPTokenID:       tokenID,
			BundleIdentifier: "com.example." + adamID,
			Name:             "App " + adamID,
			LatestVersion:    "1.0",
		}, &team.ID, nil)
		require.NoError(t, err)
		return app
	}
	boundToken := func(app *fleet.VPPApp) *uint {
		var id *uint
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &id, `SELECT vpp_token_id FROM vpp_apps_teams WHERE id = ?`, app.AppTeamID)
		})
		return id
	}

	// an explicit token is bound even when it isn't the lowest id
	chosen := newApp("66660001", fleet.IOSPlatform, &tokA.ID)
	require.Equal(t, &tokA.ID, boundToken(chosen))

	meta, err := ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, "66660001", fleet.IOSPlatform, &team.ID)
	require.NoError(t, err)
	require.Equal(t, &tokA.ID, meta.VPPTokenID)

	versions, err := ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, team.ID, chosen.TitleID)
	require.NoError(t, err)
	require.Len(t, versions, 1)
	require.Equal(t, &tokA.ID, versions[0].VPPTokenID)

	// no token falls back to the fleet's lowest id
	fallback := newApp("66660002", fleet.IOSPlatform, nil)
	require.Equal(t, &tokZ.ID, boundToken(fallback))

	// adding the same app again keeps the bound token
	again := newApp("66660001", fleet.IOSPlatform, &tokZ.ID)
	require.Equal(t, chosen.AppTeamID, again.AppTeamID)
	require.Equal(t, &tokA.ID, boundToken(again))

	// Android apps never bind a token
	android := newApp("com.example.android", fleet.AndroidPlatform, &tokA.ID)
	require.Nil(t, boundToken(android))
}

func testTwoAppStoreAppInstancesInOneFleet(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "two-instances-team"})
	require.NoError(t, err)

	const adamID = "88889999"
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)
	tmFilter := fleet.TeamFilter{User: test.UserAdmin}

	cases := []struct {
		name       string
		fleetID    uint
		hostTeamID *uint
	}{
		{name: "no team", fleetID: 0, hostTeamID: nil},
		{name: "team", fleetID: team.ID, hostTeamID: &team.ID},
	}
	for _, c := range cases {
		t.Log(c.name)

		// add the app to the fleet, then add a self-service second instance with an update schedule
		var firstInstance *fleet.VPPApp
		if c.fleetID == 0 {
			firstInstance, err = ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, adamID, fleet.IOSPlatform, nil)
		} else {
			firstInstance, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
				Name:             "TwoInstancesApp",
				AdamID:           adamID,
				Platform:         fleet.IOSPlatform,
				BundleIdentifier: "com.example." + adamID,
			}, &team.ID, nil)
		}
		require.NoError(t, err)
		require.NotNil(t, firstInstance)
		var secondInstanceID int64
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			res, err := q.ExecContext(ctx, `
				INSERT INTO vpp_apps_teams (adam_id, platform, team_id, global_or_team_id, name, self_service, update_schedule_enabled, start_time, end_time)
				VALUES (?, 'ios', ?, ?, 'Second', 1, 1, '01:00', '03:00')`, adamID, c.hostTeamID, c.fleetID)
			if err != nil {
				return err
			}
			secondInstanceID, err = res.LastInsertId()
			return err
		})
		secondAppTeamID := uint(secondInstanceID) //nolint:gosec // dismiss G115
		titleID := firstInstance.TitleID
		fleetID := c.fleetID

		// list the fleet's titles, the app should be listed once with the first instance's self-service value
		titles, _, _, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &fleetID, AvailableForInstall: true}, tmFilter)
		require.NoError(t, err)
		require.Len(t, titles, 1)
		require.Equal(t, titleID, titles[0].ID)
		require.Len(t, titles[0].AppStoreApps, 2)
		require.False(t, titles[0].AppStoreApps[0].SelfService)

		// list only self-service titles, the app should be listed because the second instance is self-service
		titles, _, _, err = ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &fleetID, AvailableForInstall: true, SelfServiceOnly: true}, tmFilter)
		require.NoError(t, err)
		require.Len(t, titles, 1)
		require.Equal(t, titleID, titles[0].ID)

		// read the title, the auto-update fields should come from the first instance, which has no schedule
		title, err := ds.SoftwareTitleByID(ctx, titleID, &fleetID, tmFilter)
		require.NoError(t, err)
		require.Nil(t, title.AutoUpdateEnabled)

		// read the app metadata, the first instance should be returned
		meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &fleetID, titleID)
		require.NoError(t, err)
		require.Equal(t, firstInstance.AppTeamID, meta.VPPAppsTeamsID)

		// queue an install of the second instance, only the second instance's counts should include it
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       "two-instances-" + c.name,
			UUID:           "two-instances-" + c.name,
			Platform:       string(fleet.IOSPlatform),
			HardwareSerial: "two-instances-" + c.name,
			TeamID:         c.hostTeamID,
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, host, false)
		err = ds.InsertHostVPPSoftwareInstall(ctx, host.ID, firstInstance.VPPAppID, "two-instances-cmd-"+c.name, "evt", fleet.HostSoftwareInstallOptions{VPPAppTeamID: secondAppTeamID})
		require.NoError(t, err)
		summaries, err := ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: firstInstance.AppTeamID}, {VPPAppsTeamsID: secondAppTeamID}})
		require.NoError(t, err)
		require.Equal(t, &fleet.VPPAppStatusSummary{}, summaries[firstInstance.AppTeamID])
		require.Equal(t, &fleet.VPPAppStatusSummary{Pending: 1}, summaries[secondAppTeamID])
	}
}

func testAppStoreAppVersionsStatusCountsOneVersionPerStatus(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "versions-status-team"})
	require.NoError(t, err)

	const adamID = "77776666"
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)

	cases := []struct {
		name       string
		fleetID    uint
		hostTeamID *uint
	}{
		{name: "no team", fleetID: 0, hostTeamID: nil},
		{name: "team", fleetID: team.ID, hostTeamID: &team.ID},
	}
	for _, c := range cases {
		t.Log(c.name)
		fleetID := c.fleetID

		// add the app to the fleet as version A, then add version B
		var versionA *fleet.VPPApp
		if c.fleetID == 0 {
			versionA, err = ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, adamID, fleet.IOSPlatform, nil)
		} else {
			versionA, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
				Name:             "VersionsStatusApp",
				AdamID:           adamID,
				Platform:         fleet.IOSPlatform,
				BundleIdentifier: "com.example." + adamID,
			}, &team.ID, nil)
		}
		require.NoError(t, err)
		require.NotNil(t, versionA)
		versionB, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name:             "VersionsStatusApp",
			BundleIdentifier: "com.example." + adamID,
			AdamID:           adamID,
			Platform:         fleet.IOSPlatform,
			VersionName:      "Beta",
		}, &fleetID, nil)
		require.NoError(t, err)

		newHost := func(name string) *fleet.Host {
			host, err := ds.NewHost(ctx, &fleet.Host{
				Hostname:       name + "-" + c.name,
				UUID:           name + "-" + c.name,
				Platform:       string(fleet.IOSPlatform),
				HardwareSerial: name + "-" + c.name,
				TeamID:         c.hostTeamID,
			})
			require.NoError(t, err)
			nanoEnroll(t, ds, host, false)
			return host
		}
		hostInstalledAThenB := newHost("installed-a-then-b")
		hostInstalledAFailedB := newHost("installed-a-failed-b")
		hostInstalledAPendingB := newHost("installed-a-pending-b")
		hostFailedAThenInstalledA := newHost("failed-a-then-installed-a")

		// install A on each host, failing it first on one host
		insertVPPAppInstallWithResult(t, ds, hostFailedAThenInstalledA, versionA, "mdm_error")
		insertVPPAppInstallWithResult(t, ds, hostInstalledAThenB, versionA, "verified")
		insertVPPAppInstallWithResult(t, ds, hostInstalledAFailedB, versionA, "verified")
		insertVPPAppInstallWithResult(t, ds, hostInstalledAPendingB, versionA, "verified")
		insertVPPAppInstallWithResult(t, ds, hostFailedAThenInstalledA, versionA, "verified")
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE host_vpp_software_installs SET created_at = DATE_SUB(created_at, INTERVAL 1 HOUR) WHERE vpp_app_team_id = ?`, versionA.AppTeamID)
			return err
		})

		// install A and B in the same second on another host
		hostInstalledAAndBSameSecond := newHost("installed-a-and-b-same-second")
		insertVPPAppInstallWithResult(t, ds, hostInstalledAAndBSameSecond, versionA, "verified")
		insertVPPAppInstallWithResult(t, ds, hostInstalledAAndBSameSecond, versionB, "verified")
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE host_vpp_software_installs SET created_at = '2026-01-01 00:00:00' WHERE host_id = ?`, hostInstalledAAndBSameSecond.ID)
			return err
		})

		// install B successfully on one host, failing on another, and queue it without a result on a third
		insertVPPAppInstallWithResult(t, ds, hostInstalledAThenB, versionB, "verified")
		insertVPPAppInstallWithResult(t, ds, hostInstalledAFailedB, versionB, "mdm_error")
		err = ds.InsertHostVPPSoftwareInstall(ctx, hostInstalledAPendingB.ID, versionB.VPPAppID, uuid.NewString(), "event", fleet.HostSoftwareInstallOptions{VPPAppTeamID: versionB.AppTeamID})
		require.NoError(t, err)

		// count the statuses of both versions from A, only installs should count for A
		summaries, err := ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: versionA.AppTeamID}, {VPPAppsTeamsID: versionB.AppTeamID}})
		require.NoError(t, err)
		require.Len(t, summaries, 2)
		summaryA := summaries[versionA.AppTeamID]
		require.NotNil(t, summaryA)
		require.Zero(t, summaryA.Failed)
		require.Zero(t, summaryA.Pending)

		// count the statuses of B, the failed and pending hosts should count once
		summaryB := summaries[versionB.AppTeamID]
		require.NotNil(t, summaryB)
		require.Equal(t, uint(1), summaryB.Failed)
		require.Equal(t, uint(1), summaryB.Pending)

		// count the installs of A and B together, each of the five hosts should count once
		installedCount := summaryA.Installed + summaryB.Installed
		require.Equal(t, uint(5), installedCount)

		// list the installed hosts of each version, the lists should match the counts and the host with both installs in the same second should be in either list
		hostFilter := fleet.TeamFilter{User: test.UserAdmin}
		installed := fleet.SoftwareInstalled
		failed := fleet.SoftwareFailed
		pending := fleet.SoftwarePending
		installedHostsA := listHostsCheckCount(t, ds, hostFilter, fleet.HostListOptions{TeamFilter: &fleetID, SoftwareTitleIDFilter: &versionA.TitleID, AppStoreAppVersionIDFilter: &versionA.AppTeamID, SoftwareStatusFilter: &installed}, int(summaryA.Installed))
		installedHostsB := listHostsCheckCount(t, ds, hostFilter, fleet.HostListOptions{TeamFilter: &fleetID, SoftwareTitleIDFilter: &versionA.TitleID, AppStoreAppVersionIDFilter: &versionB.AppTeamID, SoftwareStatusFilter: &installed}, int(summaryB.Installed))
		require.Subset(t, hostIDs(installedHostsA), []uint{hostInstalledAFailedB.ID, hostInstalledAPendingB.ID, hostFailedAThenInstalledA.ID})
		require.Contains(t, hostIDs(installedHostsB), hostInstalledAThenB.ID)
		allInstalledHostIDs := append(hostIDs(installedHostsA), hostIDs(installedHostsB)...)
		require.ElementsMatch(t, []uint{hostInstalledAThenB.ID, hostInstalledAFailedB.ID, hostInstalledAPendingB.ID, hostFailedAThenInstalledA.ID, hostInstalledAAndBSameSecond.ID}, allInstalledHostIDs)

		// list the failed and pending hosts of each version, they should match the counts
		listHostsCheckCount(t, ds, hostFilter, fleet.HostListOptions{TeamFilter: &fleetID, SoftwareTitleIDFilter: &versionA.TitleID, AppStoreAppVersionIDFilter: &versionA.AppTeamID, SoftwareStatusFilter: &failed}, 0)
		hosts := listHostsCheckCount(t, ds, hostFilter, fleet.HostListOptions{TeamFilter: &fleetID, SoftwareTitleIDFilter: &versionA.TitleID, AppStoreAppVersionIDFilter: &versionB.AppTeamID, SoftwareStatusFilter: &failed}, 1)
		require.Equal(t, hostInstalledAFailedB.ID, hosts[0].ID)
		hosts = listHostsCheckCount(t, ds, hostFilter, fleet.HostListOptions{TeamFilter: &fleetID, SoftwareTitleIDFilter: &versionA.TitleID, AppStoreAppVersionIDFilter: &versionB.AppTeamID, SoftwareStatusFilter: &pending}, 1)
		require.Equal(t, hostInstalledAPendingB.ID, hosts[0].ID)

		// age the MDM command results of the host that installed B after A past the retention and run the MDM command cleanup, the results should be deleted and the host should still count as installed
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE nano_command_results ncr JOIN host_vpp_software_installs hvsi ON hvsi.command_uuid = ncr.command_uuid SET ncr.updated_at = NOW(6) - INTERVAL 31 DAY WHERE hvsi.host_id = ?`, hostInstalledAThenB.ID)
			return err
		})
		_, _, err = ds.CleanupNanoCommands(ctx, fleet.MDMAppleCommandCleanupOptions{StandardRetention: 30 * 24 * time.Hour, MaxRowDeletions: 1000, MaxCmdDeletions: 1000}, nil)
		require.NoError(t, err)
		var remainingResults int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &remainingResults, `SELECT COUNT(*) FROM nano_command_results ncr JOIN host_vpp_software_installs hvsi ON hvsi.command_uuid = ncr.command_uuid WHERE hvsi.host_id = ?`, hostInstalledAThenB.ID)
		})
		require.Zero(t, remainingResults)
		summariesWithoutResults, err := ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: versionA.AppTeamID}, {VPPAppsTeamsID: versionB.AppTeamID}})
		require.NoError(t, err)
		require.Equal(t, summaryB, summariesWithoutResults[versionB.AppTeamID])
		hosts = listHostsCheckCount(t, ds, hostFilter, fleet.HostListOptions{TeamFilter: &fleetID, SoftwareTitleIDFilter: &versionA.TitleID, AppStoreAppVersionIDFilter: &versionB.AppTeamID, SoftwareStatusFilter: &installed}, int(summaryB.Installed))
		require.Contains(t, hostIDs(hosts), hostInstalledAThenB.ID)

		// list the installed hosts of the title without a version, the host without MDM command results should be listed
		titleInstalledHosts, err := ds.ListHosts(ctx, hostFilter, fleet.HostListOptions{TeamFilter: &fleetID, SoftwareTitleIDFilter: &versionA.TitleID, SoftwareStatusFilter: &installed})
		require.NoError(t, err)
		require.Contains(t, hostIDs(titleInstalledHosts), hostInstalledAThenB.ID)

		// install A on a new host, then fail to install A again, the host should count as installed and failed for A
		hostInstalledAThenFailedA := newHost("installed-a-then-failed-a")
		insertVPPAppInstallWithResult(t, ds, hostInstalledAThenFailedA, versionA, "verified")
		insertVPPAppInstallWithResult(t, ds, hostInstalledAThenFailedA, versionA, "mdm_error")
		summariesAfterFailedReinstall, err := ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: versionA.AppTeamID}, {VPPAppsTeamsID: versionB.AppTeamID}})
		require.NoError(t, err)
		summaryAAfterFailedReinstall := summariesAfterFailedReinstall[versionA.AppTeamID]
		require.NotNil(t, summaryAAfterFailedReinstall)
		require.Equal(t, uint(1), summaryAAfterFailedReinstall.Failed)
		require.Equal(t, summaryA.Installed+1, summaryAAfterFailedReinstall.Installed)
		hosts = listHostsCheckCount(t, ds, hostFilter, fleet.HostListOptions{TeamFilter: &fleetID, SoftwareTitleIDFilter: &versionA.TitleID, AppStoreAppVersionIDFilter: &versionA.AppTeamID, SoftwareStatusFilter: &failed}, 1)
		require.Equal(t, hostInstalledAThenFailedA.ID, hosts[0].ID)
		hosts = listHostsCheckCount(t, ds, hostFilter, fleet.HostListOptions{TeamFilter: &fleetID, SoftwareTitleIDFilter: &versionA.TitleID, AppStoreAppVersionIDFilter: &versionA.AppTeamID, SoftwareStatusFilter: &installed}, int(summaryAAfterFailedReinstall.Installed))
		require.Contains(t, hostIDs(hosts), hostInstalledAThenFailedA.ID)

		// queue an install of A and then of B on a new host, the host should count as pending for B only
		hostQueuedAThenB := newHost("queued-a-then-b")
		err = ds.InsertHostVPPSoftwareInstall(ctx, hostQueuedAThenB.ID, versionA.VPPAppID, uuid.NewString(), "event", fleet.HostSoftwareInstallOptions{VPPAppTeamID: versionA.AppTeamID})
		require.NoError(t, err)
		err = ds.InsertHostVPPSoftwareInstall(ctx, hostQueuedAThenB.ID, versionB.VPPAppID, uuid.NewString(), "event", fleet.HostSoftwareInstallOptions{VPPAppTeamID: versionB.AppTeamID})
		require.NoError(t, err)
		hosts = listHostsCheckCount(t, ds, hostFilter, fleet.HostListOptions{TeamFilter: &fleetID, SoftwareTitleIDFilter: &versionA.TitleID, AppStoreAppVersionIDFilter: &versionB.AppTeamID, SoftwareStatusFilter: &pending}, 2)
		require.ElementsMatch(t, []uint{hostInstalledAPendingB.ID, hostQueuedAThenB.ID}, hostIDs(hosts))
		listHostsCheckCount(t, ds, hostFilter, fleet.HostListOptions{TeamFilter: &fleetID, SoftwareTitleIDFilter: &versionA.TitleID, AppStoreAppVersionIDFilter: &versionA.AppTeamID, SoftwareStatusFilter: &pending}, 0)

		// install another app on a new host and list the hosts of A's title with the other app's version, the version should be rejected
		otherApp, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name:             "OtherVersionsStatusApp",
			BundleIdentifier: "com.example.other." + adamID,
			AdamID:           adamID + "1",
			Platform:         fleet.IOSPlatform,
		}, &fleetID, nil)
		require.NoError(t, err)
		hostInstalledOtherApp := newHost("installed-other-app")
		insertVPPAppInstallWithResult(t, ds, hostInstalledOtherApp, otherApp, "verified")
		_, err = ds.ListHosts(ctx, hostFilter, fleet.HostListOptions{TeamFilter: &fleetID, SoftwareTitleIDFilter: &versionA.TitleID, AppStoreAppVersionIDFilter: &otherApp.AppTeamID, SoftwareStatusFilter: &installed})
		var badRequestErr *fleet.BadRequestError
		require.ErrorAs(t, err, &badRequestErr)
	}
}

func testAppStoreAppVersionsStatusCountsAfterVersionDelete(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "versions-delete-status-team"})
	require.NoError(t, err)

	const adamID = "77775555"
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)

	// add versions A and B to the fleet
	newVersion := func(name string) *fleet.VPPApp {
		version, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name:             "VersionsDeleteApp",
			BundleIdentifier: "com.example." + adamID,
			AdamID:           adamID,
			Platform:         fleet.IOSPlatform,
			VersionName:      name,
		}, &team.ID, nil)
		require.NoError(t, err)
		return version
	}
	versionA := newVersion("A")
	versionB := newVersion("B")

	newHost := func(name string) *fleet.Host {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       name,
			UUID:           name,
			Platform:       string(fleet.IOSPlatform),
			HardwareSerial: name,
			TeamID:         &team.ID,
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, host, false)
		return host
	}

	// install B and then A on one host, fail B and then install A on another, and install A and then B on a third
	hostInstalledBThenA := newHost("delete-installed-b-then-a")
	insertVPPAppInstallWithResult(t, ds, hostInstalledBThenA, versionB, "verified")
	insertVPPAppInstallWithResult(t, ds, hostInstalledBThenA, versionA, "verified")
	hostFailedBThenInstalledA := newHost("delete-failed-b-then-installed-a")
	insertVPPAppInstallWithResult(t, ds, hostFailedBThenInstalledA, versionB, "mdm_error")
	insertVPPAppInstallWithResult(t, ds, hostFailedBThenInstalledA, versionA, "verified")
	hostInstalledAThenB := newHost("delete-installed-a-then-b")
	insertVPPAppInstallWithResult(t, ds, hostInstalledAThenB, versionA, "verified")
	insertVPPAppInstallWithResult(t, ds, hostInstalledAThenB, versionB, "verified")

	summaries, err := ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: versionA.AppTeamID}, {VPPAppsTeamsID: versionB.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Installed: 2}, summaries[versionA.AppTeamID])
	require.Equal(t, &fleet.VPPAppStatusSummary{Installed: 1}, summaries[versionB.AppTeamID])

	// delete A, the hosts whose latest install was A should not count under B
	err = ds.DeleteVPPAppFromTeam(ctx, &team.ID, versionA.VPPAppID, &versionA.AppTeamID)
	require.NoError(t, err)
	summaries, err = ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: versionB.AppTeamID}})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Installed: 1}, summaries[versionB.AppTeamID])

	hostFilter := fleet.TeamFilter{User: test.UserAdmin}
	installed := fleet.SoftwareInstalled
	failed := fleet.SoftwareFailed
	hosts := listHostsCheckCount(t, ds, hostFilter, fleet.HostListOptions{TeamFilter: &team.ID, SoftwareTitleIDFilter: &versionB.TitleID, AppStoreAppVersionIDFilter: &versionB.AppTeamID, SoftwareStatusFilter: &installed}, 1)
	require.Equal(t, hostInstalledAThenB.ID, hosts[0].ID)
	listHostsCheckCount(t, ds, hostFilter, fleet.HostListOptions{TeamFilter: &team.ID, SoftwareTitleIDFilter: &versionB.TitleID, AppStoreAppVersionIDFilter: &versionB.AppTeamID, SoftwareStatusFilter: &failed}, 0)
}

func testAppStoreAppVersionsEditAndDelete(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "versions-edit-delete-team"})
	require.NoError(t, err)

	const adamID = "99990000"
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)

	cases := []struct {
		name       string
		fleetID    uint
		hostTeamID *uint
	}{
		{name: "no team", fleetID: 0, hostTeamID: nil},
		{name: "team", fleetID: team.ID, hostTeamID: &team.ID},
	}
	for _, c := range cases {
		t.Log(c.name)
		fleetID := c.fleetID

		// add the app to the fleet under the default name, then add a second version named "Beta"
		var firstVersion *fleet.VPPApp
		if c.fleetID == 0 {
			firstVersion, err = ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, adamID, fleet.IOSPlatform, nil)
		} else {
			firstVersion, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
				Name:             "VersionsApp",
				AdamID:           adamID,
				Platform:         fleet.IOSPlatform,
				BundleIdentifier: "com.example." + adamID,
			}, &team.ID, nil)
		}
		require.NoError(t, err)
		require.NotNil(t, firstVersion)
		secondVersion, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name:             "VersionsApp",
			BundleIdentifier: "com.example." + adamID,
			AdamID:           adamID,
			Platform:         fleet.IOSPlatform,
			VersionName:      "Beta",
		}, &fleetID, nil)
		require.NoError(t, err)
		require.NotEqual(t, firstVersion.AppTeamID, secondVersion.AppTeamID)

		// set a configuration on the second version only, the bulk read of the first version should return no configuration
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE vpp_apps_teams SET configuration = '<dict></dict>' WHERE id = ?`, secondVersion.AppTeamID)
			return err
		})
		configsByVersionID, err := ds.BulkGetVPPAppConfigurations(ctx, []uint{firstVersion.AppTeamID})
		require.NoError(t, err)
		require.Empty(t, configsByVersionID)

		// count the versions with names that differ from "Beta" by accent, case, or trailing space, the names should match "Beta"
		for _, matchingName := range []string{"Bêta", "BETA", "Beta "} {
			versionCount, versionNameExists, err := ds.GetAppStoreAppVersionCount(ctx, &fleetID, firstVersion.VPPAppID, matchingName)
			require.NoError(t, err)
			require.Equal(t, uint(2), versionCount, matchingName)
			require.True(t, versionNameExists, matchingName)
		}

		// count the versions with names that differ from "Beta" by a leading space or extra letters, the names should not match
		for _, otherName := range []string{" Beta", "Betas"} {
			versionCount, versionNameExists, err := ds.GetAppStoreAppVersionCount(ctx, &fleetID, firstVersion.VPPAppID, otherName)
			require.NoError(t, err)
			require.Equal(t, uint(2), versionCount, otherName)
			require.False(t, versionNameExists, otherName)
		}

		// read the versions, both should be returned first-added first
		versions, err := ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, secondVersion.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 2)
		require.Equal(t, firstVersion.AppTeamID, versions[0].VPPAppsTeamsID)
		require.Equal(t, secondVersion.AppTeamID, versions[1].VPPAppsTeamsID)

		// rename the second version and turn on its automatic updates, the first version should not change
		secondVersion.VersionName = "Renamed"
		secondVersion.SelfService = true
		secondVersion.AutoUpdateEnabled = new(true)
		secondVersion.AutoUpdateStartTime = new("01:00")
		secondVersion.AutoUpdateEndTime = new("03:00")
		_, err = ds.InsertVPPAppWithTeam(ctx, secondVersion, &fleetID, &secondVersion.AppTeamID)
		require.NoError(t, err)
		versions, err = ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, secondVersion.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 2)
		require.Equal(t, fleet.DefaultAppStoreAppVersionName, versions[0].VersionName)
		require.False(t, versions[0].SelfService)
		require.Nil(t, versions[0].AutoUpdateEnabled)
		require.Equal(t, "Renamed", versions[1].VersionName)
		require.True(t, versions[1].SelfService)
		require.NotNil(t, versions[1].AutoUpdateEnabled)
		require.True(t, *versions[1].AutoUpdateEnabled)
		require.Equal(t, "01:00", *versions[1].AutoUpdateStartTime)
		require.Equal(t, "03:00", *versions[1].AutoUpdateEndTime)

		// rename the second version to the first version's name, the rename should conflict
		secondVersion.VersionName = fleet.DefaultAppStoreAppVersionName
		_, err = ds.InsertVPPAppWithTeam(ctx, secondVersion, &fleetID, &secondVersion.AppTeamID)
		require.Error(t, err)
		var conflictErr fleet.ConflictError
		require.ErrorAs(t, err, &conflictErr)
		secondVersion.VersionName = "Renamed"

		// read the versions after the failed rename, the first version should not have changed
		versions, err = ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, secondVersion.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 2)
		require.Equal(t, fleet.DefaultAppStoreAppVersionName, versions[0].VersionName)
		require.False(t, versions[0].SelfService)
		require.Equal(t, "Renamed", versions[1].VersionName)

		// record a failed install of the second version, the activity should carry the second version's name
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       "versions-edit-delete-" + c.name,
			UUID:           "versions-edit-delete-" + c.name,
			Platform:       string(fleet.IOSPlatform),
			HardwareSerial: "versions-edit-delete-" + c.name,
			TeamID:         c.hostTeamID,
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, host, false)
		_, act, err := ds.RecordFailedVPPAppInstall(ctx, host.ID, secondVersion.VPPAppID, "versions-edit-delete-cmd-"+c.name, "failed", fleet.HostSoftwareInstallOptions{VPPAppTeamID: secondVersion.AppTeamID})
		require.NoError(t, err)
		require.NotNil(t, act)
		require.Equal(t, "Renamed", act.VersionName)

		// delete the second version, the first version should be the only one returned
		err = ds.DeleteVPPAppFromTeam(ctx, &fleetID, secondVersion.VPPAppID, &secondVersion.AppTeamID)
		require.NoError(t, err)
		versions, err = ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, secondVersion.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 1)
		require.Equal(t, firstVersion.AppTeamID, versions[0].VPPAppsTeamsID)

		// delete the second version again, the version should not be found
		err = ds.DeleteVPPAppFromTeam(ctx, &fleetID, secondVersion.VPPAppID, &secondVersion.AppTeamID)
		require.True(t, fleet.IsNotFound(err))
	}
}

func testAppStoreAppVersionEditOfDeletedVersion(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	appID := fleet.VPPAppID{AdamID: "546505307", Platform: fleet.IOSPlatform}
	newVersion := func(versionName string) *fleet.VPPApp {
		return &fleet.VPPApp{
			Name:             "Zoom Workplace",
			BundleIdentifier: "us.zoom.videomeetings",
			VPPAppID:         appID,
			VersionName:      versionName,
		}
	}

	// add the app to a new fleet with two versions, the first one is kept and the second one is deleted
	addVersions := func(t *testing.T, teamName string) (team *fleet.Team, kept *fleet.VPPApp, deleted *fleet.VPPApp) {
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: teamName})
		require.NoError(t, err)
		kept, err = ds.InsertVPPAppWithTeam(ctx, newVersion("Production"), &team.ID, nil)
		require.NoError(t, err)
		deleted, err = ds.InsertVPPAppWithTeam(ctx, newVersion("Beta"), &team.ID, nil)
		require.NoError(t, err)
		return team, kept, deleted
	}

	editVersion := func(team *fleet.Team, versionID uint) error {
		_, err := ds.InsertVPPAppWithTeam(ctx, newVersion("Renamed"), &team.ID, &versionID)
		return err
	}

	requireOnlyKeptVersion := func(t *testing.T, team *fleet.Team, kept *fleet.VPPApp) {
		versions, err := ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, team.ID, kept.TitleID)
		require.NoError(t, err)
		versionNames := make([]string, 0, len(versions))
		for _, v := range versions {
			versionNames = append(versionNames, v.VersionName)
		}
		require.Equal(t, []string{"Production"}, versionNames)
		require.Equal(t, kept.AppTeamID, versions[0].VPPAppsTeamsID)
	}

	// start the edit and wait until it waits on a lock held by blockingTx, or returns
	startEditBehind := func(t *testing.T, blockingTx *sqlx.Tx, team *fleet.Team, versionID uint) <-chan error {
		// performance_schema is read live, unlike information_schema.innodb_trx which can return a cached copy on a busy server
		var blockingThreadID uint64
		require.NoError(t, sqlx.GetContext(ctx, blockingTx, &blockingThreadID, `SELECT PS_CURRENT_THREAD_ID()`))

		editErr := make(chan error, 1)
		go func() {
			editErr <- editVersion(team, versionID)
		}()
		editWaited := false
		require.Eventually(t, func() bool {
			if len(editErr) > 0 {
				return true
			}
			var waiting int
			err := sqlx.GetContext(ctx, ds.writer(ctx), &waiting,
				`SELECT COUNT(*) FROM performance_schema.data_lock_waits WHERE BLOCKING_THREAD_ID = ?`, blockingThreadID)
			editWaited = err == nil && waiting > 0
			return editWaited
		}, 10*time.Second, 50*time.Millisecond)
		if !editWaited {
			require.FailNow(t, "the edit returned before it waited on the lock", "edit error: %v", <-editErr)
		}
		return editErr
	}

	t.Run("delete committed before the edit", func(t *testing.T) {
		team, kept, deleted := addVersions(t, "version-edit-after-delete-team")

		err := ds.DeleteVPPAppFromTeam(ctx, &team.ID, appID, &deleted.AppTeamID)
		require.NoError(t, err)

		err = editVersion(team, deleted.AppTeamID)
		assert.True(t, fleet.IsNotFound(err), "expected not found, got: %v", err)
		requireOnlyKeptVersion(t, team, kept)
	})

	t.Run("delete in flight during the edit", func(t *testing.T) {
		team, kept, deleted := addVersions(t, "version-edit-during-delete-team")

		// delete the version without committing, so the edit has to wait on the version's row
		deleteTx, err := ds.writer(ctx).BeginTxx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = deleteTx.Rollback() }()
		_, err = deleteTx.ExecContext(ctx,
			`DELETE vat FROM vpp_apps_teams vat WHERE vat.global_or_team_id = ? AND vat.adam_id = ? AND vat.platform = ? AND vat.id = ? AND vat.install_during_setup = 0`,
			team.ID, appID.AdamID, appID.Platform, deleted.AppTeamID)
		require.NoError(t, err)
		editErr := startEditBehind(t, deleteTx, team, deleted.AppTeamID)

		require.NoError(t, deleteTx.Commit())
		err = <-editErr
		assert.True(t, fleet.IsNotFound(err), "expected not found, got: %v", err)
		requireOnlyKeptVersion(t, team, kept)
	})

	t.Run("delete committed while the edit waits for the app", func(t *testing.T) {
		team, kept, deleted := addVersions(t, "version-edit-behind-app-team")

		// hold the app's row as another add or edit of the app does, so the delete commits while the edit waits inside its transaction
		appTx, err := ds.writer(ctx).BeginTxx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = appTx.Rollback() }()
		var locked int
		require.NoError(t, sqlx.GetContext(ctx, appTx, &locked, `SELECT 1 FROM vpp_apps WHERE adam_id = ? AND platform = ? FOR UPDATE`, appID.AdamID, appID.Platform))
		editErr := startEditBehind(t, appTx, team, deleted.AppTeamID)

		require.NoError(t, ds.DeleteVPPAppFromTeam(ctx, &team.ID, appID, &deleted.AppTeamID))
		require.NoError(t, appTx.Rollback())
		err = <-editErr
		assert.True(t, fleet.IsNotFound(err), "expected not found, got: %v", err)
		requireOnlyKeptVersion(t, team, kept)
	})
}

func testSetTeamVPPAppVersions(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "set-versions-team"})
	require.NoError(t, err)

	app := &fleet.VPPApp{
		Name:             "SetVersionsApp",
		BundleIdentifier: "com.example.setversions",
		LatestVersion:    "1.0",
		AdamID:           "77776666",
		Platform:         fleet.IOSPlatform,
	}
	err = ds.BatchInsertVPPApps(ctx, []*fleet.VPPApp{app})
	require.NoError(t, err)

	for _, fleetID := range []uint{0, team.ID} {
		t.Logf("fleet %d", fleetID)

		// set two new versions with configurations that aren't valid XML, it should return an error and add no versions
		_, err = ds.SetTeamVPPApps(ctx, &fleetID, []fleet.VPPAppTeam{
			{VPPAppID: app.VPPAppID, VersionName: "Production", Configuration: []byte("<dict>production</dict>")},
			{VPPAppID: app.VPPAppID, VersionName: "Test", Configuration: []byte("<dict>test</dict>")},
		}, map[string]uint{})
		require.ErrorContains(t, err, "The configuration isn't valid XML.")
		_, err = ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, app.TitleID)
		require.True(t, fleet.IsNotFound(err))

		// set two new versions that both install during setup, they should be added in list order and only the first version should install during setup
		_, err = ds.SetTeamVPPApps(ctx, &fleetID, []fleet.VPPAppTeam{
			{VPPAppID: app.VPPAppID, VersionName: "Production", InstallDuringSetup: new(true), Configuration: []byte("<dict><key>K</key><string>production</string></dict>")},
			{
				VPPAppID: app.VPPAppID, VersionName: "Test", InstallDuringSetup: new(true), SelfService: true, Configuration: []byte("<dict><key>K</key><string>test</string></dict>"),
				AutoUpdateEnabled: new(true), AutoUpdateStartTime: new("01:00"), AutoUpdateEndTime: new("03:00"),
			},
		}, map[string]uint{})
		require.NoError(t, err)
		versions, err := ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, app.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 2)
		productionID := versions[0].VPPAppsTeamsID
		testID := versions[1].VPPAppsTeamsID
		require.Equal(t, "Production", versions[0].VersionName)
		require.False(t, versions[0].SelfService)
		require.Equal(t, "<dict><key>K</key><string>production</string></dict>", string(versions[0].Configuration))
		require.Nil(t, versions[0].AutoUpdateEnabled)
		require.Equal(t, "Test", versions[1].VersionName)
		require.True(t, versions[1].SelfService)
		require.Equal(t, "<dict><key>K</key><string>test</string></dict>", string(versions[1].Configuration))
		require.True(t, *versions[1].AutoUpdateEnabled)
		require.Equal(t, "01:00", *versions[1].AutoUpdateStartTime)
		require.Equal(t, "03:00", *versions[1].AutoUpdateEndTime)
		forSetup, err := ds.GetVPPAppsToInstallDuringSetupExperience(ctx, &fleetID, string(fleet.IOSPlatform))
		require.NoError(t, err)
		require.Len(t, forSetup, 1)
		require.Equal(t, productionID, forSetup[0].AppTeamID)

		// set the same versions in reverse order, the versions should keep their ids and order
		_, err = ds.SetTeamVPPApps(ctx, &fleetID, []fleet.VPPAppTeam{
			{
				VPPAppID: app.VPPAppID, VersionName: "Test", InstallDuringSetup: new(true), SelfService: true, Configuration: []byte("<dict><key>K</key><string>test</string></dict>"),
				AutoUpdateEnabled: new(true), AutoUpdateStartTime: new("01:00"), AutoUpdateEndTime: new("03:00"),
			},
			{VPPAppID: app.VPPAppID, VersionName: "Production", InstallDuringSetup: new(true), Configuration: []byte("<dict><key>K</key><string>production</string></dict>")},
		}, map[string]uint{})
		require.NoError(t, err)
		versions, err = ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, app.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 2)
		require.Equal(t, productionID, versions[0].VPPAppsTeamsID)
		require.Equal(t, testID, versions[1].VPPAppsTeamsID)
		forSetup, err = ds.GetVPPAppsToInstallDuringSetupExperience(ctx, &fleetID, string(fleet.IOSPlatform))
		require.NoError(t, err)
		require.Len(t, forSetup, 1)
		require.Equal(t, productionID, forSetup[0].AppTeamID)

		// change the configuration and turn off automatic updates of the Test version, only the Test version should change
		_, err = ds.SetTeamVPPApps(ctx, &fleetID, []fleet.VPPAppTeam{
			{VPPAppID: app.VPPAppID, VersionName: "Production", InstallDuringSetup: new(true), Configuration: []byte("<dict><key>K</key><string>production</string></dict>")},
			{VPPAppID: app.VPPAppID, VersionName: "Test", InstallDuringSetup: new(true), SelfService: true, Configuration: []byte("<dict><key>K</key><string>test v2</string></dict>"), AutoUpdateEnabled: new(false)},
		}, map[string]uint{})
		require.NoError(t, err)
		versions, err = ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, app.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 2)
		require.Equal(t, productionID, versions[0].VPPAppsTeamsID)
		require.Equal(t, "<dict><key>K</key><string>production</string></dict>", string(versions[0].Configuration))
		require.Equal(t, testID, versions[1].VPPAppsTeamsID)
		require.Equal(t, "<dict><key>K</key><string>test v2</string></dict>", string(versions[1].Configuration))
		require.False(t, *versions[1].AutoUpdateEnabled)

		// remove the Production version, the Test version should be the only version left and install during setup
		_, err = ds.SetTeamVPPApps(ctx, &fleetID, []fleet.VPPAppTeam{
			{VPPAppID: app.VPPAppID, VersionName: "Test", InstallDuringSetup: new(true), SelfService: true, Configuration: []byte("<dict><key>K</key><string>test v2</string></dict>"), AutoUpdateEnabled: new(false)},
		}, map[string]uint{})
		require.NoError(t, err)
		versions, err = ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, app.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 1)
		require.Equal(t, testID, versions[0].VPPAppsTeamsID)
		forSetup, err = ds.GetVPPAppsToInstallDuringSetupExperience(ctx, &fleetID, string(fleet.IOSPlatform))
		require.NoError(t, err)
		require.Len(t, forSetup, 1)
		require.Equal(t, testID, forSetup[0].AppTeamID)

		// set the Test version with its name in lower case, the version should keep its id and take the lower case name
		_, err = ds.SetTeamVPPApps(ctx, &fleetID, []fleet.VPPAppTeam{
			{VPPAppID: app.VPPAppID, VersionName: "test", InstallDuringSetup: new(true), SelfService: true, Configuration: []byte("<dict><key>K</key><string>test v2</string></dict>"), AutoUpdateEnabled: new(false)},
		}, map[string]uint{})
		require.NoError(t, err)
		versions, err = ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, app.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 1)
		require.Equal(t, testID, versions[0].VPPAppsTeamsID)
		require.Equal(t, "test", versions[0].VersionName)

		// rename the Test version to Staging, the Test version should be replaced by a new Staging version that installs during setup
		_, err = ds.SetTeamVPPApps(ctx, &fleetID, []fleet.VPPAppTeam{
			{VPPAppID: app.VPPAppID, VersionName: "Staging", InstallDuringSetup: new(true), AutoUpdateEnabled: new(false)},
		}, map[string]uint{})
		require.NoError(t, err)
		versions, err = ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, app.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 1)
		require.Equal(t, "Staging", versions[0].VersionName)
		require.NotEqual(t, testID, versions[0].VPPAppsTeamsID)
		forSetup, err = ds.GetVPPAppsToInstallDuringSetupExperience(ctx, &fleetID, string(fleet.IOSPlatform))
		require.NoError(t, err)
		require.Len(t, forSetup, 1)
		require.Equal(t, versions[0].VPPAppsTeamsID, forSetup[0].AppTeamID)
		stagingID := versions[0].VPPAppsTeamsID

		// set the app without a version name, the Staging version should be replaced by a new Default version
		_, err = ds.SetTeamVPPApps(ctx, &fleetID, []fleet.VPPAppTeam{
			{VPPAppID: app.VPPAppID, InstallDuringSetup: new(true), AutoUpdateEnabled: new(false)},
		}, map[string]uint{})
		require.NoError(t, err)
		versions, err = ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, app.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 1)
		require.Equal(t, fleet.DefaultAppStoreAppVersionName, versions[0].VersionName)
		require.NotEqual(t, stagingID, versions[0].VPPAppsTeamsID)

		// set a Beta version, then rename it to Bêta, the Beta version should be renamed and keep its id
		_, err = ds.SetTeamVPPApps(ctx, &fleetID, []fleet.VPPAppTeam{
			{VPPAppID: app.VPPAppID, VersionName: "Beta", InstallDuringSetup: new(true), AutoUpdateEnabled: new(false)},
		}, map[string]uint{})
		require.NoError(t, err)
		versions, err = ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, app.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 1)
		betaID := versions[0].VPPAppsTeamsID
		_, err = ds.SetTeamVPPApps(ctx, &fleetID, []fleet.VPPAppTeam{
			{VPPAppID: app.VPPAppID, VersionName: "Bêta", InstallDuringSetup: new(true), AutoUpdateEnabled: new(false)},
		}, map[string]uint{})
		require.NoError(t, err)
		versions, err = ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, app.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 1)
		require.Equal(t, betaID, versions[0].VPPAppsTeamsID)
		require.Equal(t, "Bêta", versions[0].VersionName)

		// set no apps, every version of the app should be deleted
		_, err = ds.SetTeamVPPApps(ctx, &fleetID, []fleet.VPPAppTeam{}, map[string]uint{})
		require.NoError(t, err)
		versionCount, _, err := ds.GetAppStoreAppVersionCount(ctx, &fleetID, app.VPPAppID, "")
		require.NoError(t, err)
		require.Zero(t, versionCount)
	}

	// names equal by case, accents or trailing spaces are grouped, names too long for the column never are
	longName := strings.Repeat("a", 256)
	groups, err := ds.GetDuplicateStringGroupsUnderCollation(ctx, []string{longName, longName + "b", "alpha", "Beta", "gamma", "bêta", "Gamma", "beta "})
	require.NoError(t, err)
	require.Equal(t, []fleet.DuplicateStringGroup{{Indices: []int{3, 5, 7}}, {Indices: []int{4, 6}}}, groups)
}

func testListHostSoftwareAppStoreAppHostVersion(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "host-version-team"})
	require.NoError(t, err)

	const adamID = "77776666"
	setupTestVPPApp(t, ds, adamID, fleet.IOSPlatform)

	labelA, err := ds.NewLabel(ctx, &fleet.Label{Name: "host-version-label-a", LabelMembershipType: fleet.LabelMembershipTypeManual})
	require.NoError(t, err)
	labelB, err := ds.NewLabel(ctx, &fleet.Label{Name: "host-version-label-b", LabelMembershipType: fleet.LabelMembershipTypeManual})
	require.NoError(t, err)

	cases := []struct {
		name       string
		fleetID    uint
		hostTeamID *uint
	}{
		{name: "no team", fleetID: 0, hostTeamID: nil},
		{name: "team", fleetID: team.ID, hostTeamID: &team.ID},
	}
	for _, c := range cases {
		t.Log(c.name)
		fleetID := c.fleetID

		// add version A scoped to label A, then version B scoped to label B
		var versionA *fleet.VPPApp
		if c.fleetID == 0 {
			versionA, err = ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, adamID, fleet.IOSPlatform, nil)
		} else {
			versionA, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
				Name:             "HostVersionApp",
				AdamID:           adamID,
				Platform:         fleet.IOSPlatform,
				BundleIdentifier: "com.example." + adamID,
			}, &team.ID, nil)
		}
		require.NoError(t, err)
		require.NotNil(t, versionA)
		versionB, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name:             "HostVersionApp",
			BundleIdentifier: "com.example." + adamID,
			AdamID:           adamID,
			Platform:         fleet.IOSPlatform,
			VersionName:      "Beta",
		}, &fleetID, nil)
		require.NoError(t, err)
		err = setOrUpdateSoftwareInstallerLabelsDB(ctx, ds.writer(ctx), versionA.AppTeamID, fleet.LabelIdentsWithScope{
			LabelScope: fleet.LabelScopeIncludeAny,
			ByName:     map[string]fleet.LabelIdent{labelA.Name: {LabelName: labelA.Name, LabelID: labelA.ID}},
		}, softwareTypeVPP)
		require.NoError(t, err)
		err = setOrUpdateSoftwareInstallerLabelsDB(ctx, ds.writer(ctx), versionB.AppTeamID, fleet.LabelIdentsWithScope{
			LabelScope: fleet.LabelScopeIncludeAny,
			ByName:     map[string]fleet.LabelIdent{labelB.Name: {LabelName: labelB.Name, LabelID: labelB.ID}},
		}, softwareTypeVPP)
		require.NoError(t, err)

		hostInBoth := test.NewHost(t, ds, "both-"+c.name, "", "both-"+c.name, "both-"+c.name, time.Now(), test.WithPlatform("ios"))
		hostInB := test.NewHost(t, ds, "b-only-"+c.name, "", "b-only-"+c.name, "b-only-"+c.name, time.Now(), test.WithPlatform("ios"))
		hostInNeither := test.NewHost(t, ds, "neither-"+c.name, "", "neither-"+c.name, "neither-"+c.name, time.Now(), test.WithPlatform("ios"))
		if c.hostTeamID != nil {
			err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(c.hostTeamID, []uint{hostInBoth.ID, hostInB.ID, hostInNeither.ID}))
			require.NoError(t, err)
			hostInBoth.TeamID = c.hostTeamID
			hostInB.TeamID = c.hostTeamID
			hostInNeither.TeamID = c.hostTeamID
		}
		require.NoError(t, ds.AddLabelsToHost(ctx, hostInBoth.ID, []uint{labelA.ID, labelB.ID}))
		require.NoError(t, ds.AddLabelsToHost(ctx, hostInB.ID, []uint{labelB.ID}))

		opts := fleet.HostSoftwareTitleListOptions{IncludeAvailableForInstall: true, IsMDMEnrolled: true}

		// list software for the host in scope for A and B, the title should be listed once with version A
		hostTitles, _, err := ds.ListHostSoftware(ctx, hostInBoth, opts)
		require.NoError(t, err)
		require.Len(t, hostTitles, 1)
		require.Equal(t, versionA.TitleID, hostTitles[0].ID)
		require.NotNil(t, hostTitles[0].AppStoreApp)
		require.Equal(t, fleet.DefaultAppStoreAppVersionName, hostTitles[0].AppStoreApp.VersionName)

		// list software for the host in scope for B only, the title should be listed once with version B
		hostTitles, _, err = ds.ListHostSoftware(ctx, hostInB, opts)
		require.NoError(t, err)
		require.Len(t, hostTitles, 1)
		require.Equal(t, versionA.TitleID, hostTitles[0].ID)
		require.NotNil(t, hostTitles[0].AppStoreApp)
		require.Equal(t, "Beta", hostTitles[0].AppStoreApp.VersionName)

		// list software for the host in scope for neither version, the title should not be listed
		hostTitles, _, err = ds.ListHostSoftware(ctx, hostInNeither, opts)
		require.NoError(t, err)
		require.Empty(t, hostTitles)
	}
}

func testAppStoreAppConfigurationResendHosts(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	globalToken := test.CreateInsertGlobalVPPToken(t, ds)
	require.NotNil(t, globalToken)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "resend-hosts-team"})
	require.NoError(t, err)
	otherTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "resend-hosts-other-team"})
	require.NoError(t, err)

	cases := []struct {
		name       string
		fleetID    uint
		hostTeamID *uint
	}{
		{name: "no team", fleetID: 0, hostTeamID: nil},
		{name: "team", fleetID: team.ID, hostTeamID: &team.ID},
	}
	for i, c := range cases {
		t.Log(c.name)
		fleetID := c.fleetID
		adamID := fmt.Sprintf("5555000%d", i)
		bundleID := "com.example.resend" + adamID

		newIOSHost := func(name string) *fleet.Host {
			host := test.NewHost(t, ds, name+c.name, "", name+c.name, name+c.name, time.Now(), test.WithPlatform("ios"))
			if c.hostTeamID != nil {
				err := ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(c.hostTeamID, []uint{host.ID}))
				require.NoError(t, err)
				host.TeamID = c.hostTeamID
			}
			nanoEnroll(t, ds, host, false)
			return host
		}
		hostWithActivatedInstall := newIOSHost("activated-")
		hostWithUnactivatedInstall := newIOSHost("unactivated-")
		hostWithoutApp := newIOSHost("without-app-")
		for _, host := range []*fleet.Host{hostWithActivatedInstall, hostWithUnactivatedInstall} {
			_, err = ds.UpdateHostSoftware(ctx, host.ID, []fleet.Software{{Name: "ResendApp", Version: "1.0", Source: "ios_apps", BundleIdentifier: bundleID}})
			require.NoError(t, err)
		}

		app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name:             "ResendApp",
			BundleIdentifier: bundleID,
			AdamID:           adamID,
			Platform:         fleet.IOSPlatform,
		}, c.hostTeamID, nil)
		require.NoError(t, err)

		// queue an install that activates, one that waits for the release cron, and one on a host without the app in inventory
		activatedCmdUUID := uuid.NewString()
		err = ds.InsertHostVPPSoftwareInstall(ctx, hostWithActivatedInstall.ID, app.VPPAppID, activatedCmdUUID, "event", fleet.HostSoftwareInstallOptions{VPPAppTeamID: app.AppTeamID})
		require.NoError(t, err)
		err = ds.InsertHostVPPSoftwareInstall(ctx, hostWithUnactivatedInstall.ID, app.VPPAppID, uuid.NewString(), "event", fleet.HostSoftwareInstallOptions{VPPAppTeamID: app.AppTeamID, DeferActivation: true})
		require.NoError(t, err)
		err = ds.InsertHostVPPSoftwareInstall(ctx, hostWithoutApp.ID, app.VPPAppID, uuid.NewString(), "event", fleet.HostSoftwareInstallOptions{VPPAppTeamID: app.AppTeamID})
		require.NoError(t, err)

		allHostIDs := []uint{hostWithActivatedInstall.ID, hostWithUnactivatedInstall.ID, hostWithoutApp.ID}

		// add an iOS host without MDM, then list the iOS and iPadOS hosts with MDM on from the first host, only the three hosts with MDM on should be returned in id order with their fleet
		test.NewHost(t, ds, "without-mdm-"+c.name, "", "without-mdm-"+c.name, "without-mdm-"+c.name, time.Now(), test.WithPlatform("ios"))
		mdmHosts, err := ds.ListIOSAndIPadOSMDMHostsAfterID(ctx, hostWithActivatedInstall.ID-1, 10)
		require.NoError(t, err)
		require.Len(t, mdmHosts, 3)
		require.Equal(t, hostWithActivatedInstall.ID, mdmHosts[0].ID)
		require.Equal(t, hostWithUnactivatedInstall.ID, mdmHosts[1].ID)
		require.Equal(t, hostWithoutApp.ID, mdmHosts[2].ID)
		require.Equal(t, c.hostTeamID, mdmHosts[0].TeamID)

		// list with a limit of one after the first host, only the second host should be returned
		mdmHosts, err = ds.ListIOSAndIPadOSMDMHostsAfterID(ctx, hostWithActivatedInstall.ID, 1)
		require.NoError(t, err)
		require.Len(t, mdmHosts, 1)
		require.Equal(t, hostWithUnactivatedInstall.ID, mdmHosts[0].ID)

		// get the hosts in scope of the app among two of the hosts, only those two should be returned
		includedHostIDs, err := ds.GetIncludedHostIDMapForVPPAppHosts(ctx, app.AppTeamID, []uint{hostWithActivatedInstall.ID, hostWithoutApp.ID})
		require.NoError(t, err)
		require.Equal(t, map[uint]struct{}{hostWithActivatedInstall.ID: {}, hostWithoutApp.ID: {}}, includedHostIDs)

		// add a second version of the app, it should get its own version id
		otherVersion, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name:             "ResendApp",
			BundleIdentifier: bundleID,
			AdamID:           adamID,
			Platform:         fleet.IOSPlatform,
			VersionName:      "Other",
		}, c.hostTeamID, nil)
		require.NoError(t, err)
		require.NotEqual(t, app.AppTeamID, otherVersion.AppTeamID)

		// add a macOS version of the app and give the second version a label and a configuration, then get every fleet's iOS and iPadOS versions, only the two iOS versions should be returned for this fleet first-added first
		platforms := []fleet.InstallableDevicePlatform{fleet.IOSPlatform, fleet.IPadOSPlatform}
		macOSApp, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name:             "ResendApp",
			BundleIdentifier: bundleID,
			AdamID:           adamID,
			Platform:         fleet.MacOSPlatform,
		}, c.hostTeamID, nil)
		require.NoError(t, err)
		label, err := ds.NewLabel(ctx, &fleet.Label{Name: "resend-hosts-label-" + c.name, Query: "select 1"})
		require.NoError(t, err)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO vpp_app_team_labels (vpp_app_team_id, label_id, exclude) VALUES (?, ?, 0)`, otherVersion.AppTeamID, label.ID)
			if err != nil {
				return err
			}
			_, err = q.ExecContext(ctx, `UPDATE vpp_apps_teams SET configuration = '<dict/>' WHERE id = ?`, otherVersion.AppTeamID)
			return err
		})
		versionsByTitleIDByFleetID, err := ds.GetAppStoreAppVersionsByFleetAndTitle(ctx, platforms)
		require.NoError(t, err)
		versionsByTitleID := versionsByTitleIDByFleetID[fleetID]
		require.NotContains(t, versionsByTitleID, macOSApp.TitleID)
		versions := versionsByTitleID[app.TitleID]
		require.Len(t, versions, 2)
		require.Equal(t, app.AppTeamID, versions[0].VPPAppsTeamsID)
		require.Equal(t, app.VPPAppID, versions[0].VPPAppID)
		require.False(t, versions[0].HasLabels)
		require.Empty(t, versions[0].Configuration)
		require.Equal(t, new(globalToken.ID), versions[0].VPPTokenID)
		require.Equal(t, otherVersion.AppTeamID, versions[1].VPPAppsTeamsID)
		require.True(t, versions[1].HasLabels)
		require.Equal(t, `<dict/>`, string(versions[1].Configuration))

		// list the hosts' install versions, only the activated install on a host with the app in inventory should be returned, with no queued install
		installByHostIDByTitleID, err := ds.ListHostAppStoreAppInstallVersions(ctx, fleetID, allHostIDs, platforms)
		require.NoError(t, err)
		installByHostID := installByHostIDByTitleID[app.TitleID]
		require.Len(t, installByHostID, 1)
		require.Equal(t, new(app.AppTeamID), installByHostID[hostWithActivatedInstall.ID].VPPAppTeamID)
		require.Nil(t, installByHostID[hostWithActivatedInstall.ID].UpcomingVPPAppTeamID)
		require.NotContains(t, installByHostID, hostWithoutApp.ID)

		// verify the first version, then fail the MDM command for the other version, the host should be returned with the first version
		createVPPAppInstallResult(t, ds, hostWithActivatedInstall, activatedCmdUUID, fleet.MDMAppleStatusAcknowledged)
		err = ds.SetVPPInstallAsVerified(ctx, hostWithActivatedInstall.ID, activatedCmdUUID, uuid.NewString())
		require.NoError(t, err)
		insertVPPAppInstallWithResult(t, ds, hostWithActivatedInstall, otherVersion, "mdm_error")
		installByHostIDByTitleID, err = ds.ListHostAppStoreAppInstallVersions(ctx, fleetID, allHostIDs, platforms)
		require.NoError(t, err)
		installByHostID = installByHostIDByTitleID[app.TitleID]
		require.Len(t, installByHostID, 1)
		require.Equal(t, new(app.AppTeamID), installByHostID[hostWithActivatedInstall.ID].VPPAppTeamID)

		// clear the install's version as a version delete does, the host should be returned with no version
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE host_vpp_software_installs SET vpp_app_team_id = NULL WHERE host_id = ?`, hostWithActivatedInstall.ID)
			return err
		})
		installByHostIDByTitleID, err = ds.ListHostAppStoreAppInstallVersions(ctx, fleetID, allHostIDs, platforms)
		require.NoError(t, err)
		installByHostID = installByHostIDByTitleID[app.TitleID]
		require.Len(t, installByHostID, 1)
		require.Nil(t, installByHostID[hostWithActivatedInstall.ID].VPPAppTeamID)

		// move the host to another fleet, it should no longer be returned for this fleet
		err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&otherTeam.ID, []uint{hostWithActivatedInstall.ID}))
		require.NoError(t, err)
		installByHostIDByTitleID, err = ds.ListHostAppStoreAppInstallVersions(ctx, fleetID, allHostIDs, platforms)
		require.NoError(t, err)
		installByHostID = installByHostIDByTitleID[app.TitleID]
		require.Empty(t, installByHostID)

		hostWithPendingInstall := newIOSHost("pending-install-")
		hostWithFailedVerification := newIOSHost("failed-verification-")
		hostWithOnlyFailedInstalls := newIOSHost("only-failed-installs-")
		for _, host := range []*fleet.Host{hostWithPendingInstall, hostWithFailedVerification, hostWithOnlyFailedInstalls} {
			_, err = ds.UpdateHostSoftware(ctx, host.ID, []fleet.Software{{Name: "ResendApp", Version: "1.0", Source: "ios_apps", BundleIdentifier: bundleID}})
			require.NoError(t, err)
		}

		// verify the first version, then acknowledge the other version, the host should be returned with the other version
		insertVPPAppInstallWithResult(t, ds, hostWithPendingInstall, app, "verified")
		insertVPPAppInstallWithResult(t, ds, hostWithPendingInstall, otherVersion, "acknowledged")

		// verify the first version, then fail verification of the other version, the host should be returned with the first version
		insertVPPAppInstallWithResult(t, ds, hostWithFailedVerification, app, "verified")
		insertVPPAppInstallWithResult(t, ds, hostWithFailedVerification, otherVersion, "verification_failed")

		// fail the MDM command for the first version, then fail verification of the other version, the host should not be returned
		insertVPPAppInstallWithResult(t, ds, hostWithOnlyFailedInstalls, app, "mdm_error")
		insertVPPAppInstallWithResult(t, ds, hostWithOnlyFailedInstalls, otherVersion, "verification_failed")

		installByHostIDByTitleID, err = ds.ListHostAppStoreAppInstallVersions(ctx, fleetID, []uint{hostWithPendingInstall.ID, hostWithFailedVerification.ID, hostWithOnlyFailedInstalls.ID}, platforms)
		require.NoError(t, err)
		installByHostID = installByHostIDByTitleID[app.TitleID]
		require.Len(t, installByHostID, 2)
		require.Equal(t, new(otherVersion.AppTeamID), installByHostID[hostWithPendingInstall.ID].VPPAppTeamID)
		require.Equal(t, new(app.AppTeamID), installByHostID[hostWithFailedVerification.ID].VPPAppTeamID)

		// mark the pending host's installs removed and flag them for a configuration re-send, the host should still be returned with the flag
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE host_vpp_software_installs SET removed = 1, needs_resend = 1 WHERE host_id = ?`, hostWithPendingInstall.ID)
			return err
		})
		installByHostIDByTitleID, err = ds.ListHostAppStoreAppInstallVersions(ctx, fleetID, []uint{hostWithPendingInstall.ID}, platforms)
		require.NoError(t, err)
		installByHostID = installByHostIDByTitleID[app.TitleID]
		require.Len(t, installByHostID, 1)
		require.True(t, installByHostID[hostWithPendingInstall.ID].NeedsResend)

		// queue an install of the other version on the host with a verified install of the first version, the host should be returned with the first version and the queued other version
		err = ds.InsertHostVPPSoftwareInstall(ctx, hostWithFailedVerification.ID, app.VPPAppID, uuid.NewString(), "event", fleet.HostSoftwareInstallOptions{VPPAppTeamID: otherVersion.AppTeamID, DeferActivation: true})
		require.NoError(t, err)
		installByHostIDByTitleID, err = ds.ListHostAppStoreAppInstallVersions(ctx, fleetID, []uint{hostWithFailedVerification.ID}, platforms)
		require.NoError(t, err)
		installByHostID = installByHostIDByTitleID[app.TitleID]
		require.Len(t, installByHostID, 1)
		require.Equal(t, new(app.AppTeamID), installByHostID[hostWithFailedVerification.ID].VPPAppTeamID)
		require.Equal(t, new(otherVersion.AppTeamID), installByHostID[hostWithFailedVerification.ID].UpcomingVPPAppTeamID)

		// get the hosts with a failed install of the other version in the last hour, the two hosts whose verification failed should be returned
		failedHostIDs := []uint{hostWithPendingInstall.ID, hostWithFailedVerification.ID, hostWithOnlyFailedInstalls.ID}
		recentFailedHostIDs, err := ds.GetHostIDsWithRecentFailedVPPAppInstall(ctx, otherVersion.AppTeamID, time.Now().Add(-time.Hour), failedHostIDs)
		require.NoError(t, err)
		require.Equal(t, map[uint]struct{}{hostWithFailedVerification.ID: {}, hostWithOnlyFailedInstalls.ID: {}}, recentFailedHostIDs)

		// get the hosts with a failed install of the other version after now, no host should be returned
		recentFailedHostIDs, err = ds.GetHostIDsWithRecentFailedVPPAppInstall(ctx, otherVersion.AppTeamID, time.Now().Add(time.Hour), failedHostIDs)
		require.NoError(t, err)
		require.Empty(t, recentFailedHostIDs)

		getConfigurationUpdatedAt := func() *time.Time {
			var configurationUpdatedAt *time.Time
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(ctx, q, &configurationUpdatedAt, `SELECT configuration_updated_at FROM vpp_apps_teams WHERE id = ?`, app.AppTeamID)
			})
			return configurationUpdatedAt
		}
		countVariableLinks := func() int {
			var count int
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM mdm_configuration_profile_variables WHERE vpp_app_team_id = ?`, app.AppTeamID)
			})
			return count
		}

		// write a configuration that uses a Fleet variable, the configuration time should be set and the variable linked
		configuration := []byte(`<dict><key>value</key><string>$FLEET_VAR_HOST_UUID</string></dict>`)
		require.NoError(t, ds.updateVPPAppConfigurationTx(ctx, ds.writer(ctx), app.AppTeamID, configuration))
		firstConfigurationUpdatedAt := getConfigurationUpdatedAt()
		require.NotNil(t, firstConfigurationUpdatedAt)
		require.Equal(t, 1, countVariableLinks())

		// write the same configuration again, the configuration time should not change
		require.NoError(t, ds.updateVPPAppConfigurationTx(ctx, ds.writer(ctx), app.AppTeamID, configuration))
		require.Equal(t, firstConfigurationUpdatedAt, getConfigurationUpdatedAt())

		// clear the configuration, the configuration time should change and the variable should no longer be linked
		_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			VPPAppID:         app.VPPAppID,
			VersionName:      app.VersionName,
			Configuration:    []byte{},
			Name:             "ResendApp",
			BundleIdentifier: bundleID,
		}, c.hostTeamID, &app.AppTeamID)
		require.NoError(t, err)
		require.NotEqual(t, firstConfigurationUpdatedAt, getConfigurationUpdatedAt())
		require.Zero(t, countVariableLinks())
	}
}

// When the same adam_id is added for both iOS and iPadOS, each with its own
// display name, past-install activity for an iPad install must return the
// iPadOS title's display name, not the iOS one.
func testPastActivityVPPInstallDisplayNameHonorsPlatform(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	dataToken, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Test org"+t.Name(), "Test location"+t.Name())
	require.NoError(t, err)
	tok, err := ds.InsertVPPToken(ctx, dataToken)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok.ID, []uint{tm.ID})
	require.NoError(t, err)

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	iPadOSHost, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "ipados-test-1",
		UUID:           uuid.NewString(),
		Platform:       string(fleet.IPadOSPlatform),
		HardwareSerial: uuid.NewString(),
		TeamID:         &tm.ID,
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, iPadOSHost, false)

	// Same adam_id registered on both platforms, each with a distinct display
	// name. Insert iOS first so MySQL would naturally return the iOS row first
	// on an unqualified join — the fix must prefer the platform-matching row.
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		AdamID: "adam_vpp_1", Platform: fleet.IOSPlatform,
		DisplayName: new("QA51285 VPP iPhone Name"),
	}, &tm.ID, nil)
	require.NoError(t, err)

	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		AdamID: "adam_vpp_1", Platform: fleet.IPadOSPlatform,
		DisplayName: new("QA51285 VPP iPad Name"),
	}, &tm.ID, nil)
	require.NoError(t, err)

	cmdUUID := createVPPAppInstallRequest(t, ds, iPadOSHost, "adam_vpp_1", user)
	createVPPAppInstallResult(t, ds, iPadOSHost, cmdUUID, fleet.MDMAppleStatusAcknowledged)

	_, act, err := ds.GetPastActivityDataForVPPAppInstall(ctx, &mdm.CommandResults{
		CommandUUID: cmdUUID,
		Status:      fleet.MDMAppleStatusAcknowledged,
	})
	require.NoError(t, err)
	assert.Equal(t, "QA51285 VPP iPad Name", act.SoftwareDisplayName)
}

func testMicrosoftStoreAppVersionScripts(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 2"})
	require.NoError(t, err)

	storeID := fleet.VPPAppID{AdamID: "9PLM9XGG6VKS", Platform: fleet.WindowsPlatform}
	newApp := func(versionName string, install, uninstall, query, post *string) *fleet.VPPApp {
		return &fleet.VPPApp{
			Name: "ChatGPT", BundleIdentifier: "OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0",
			AdamID: storeID.AdamID, Platform: storeID.Platform, VersionName: versionName,
			InstallScript: install, UninstallScript: uninstall, PreInstallQuery: query, PostInstallScript: post,
		}
	}
	readVersions := func(teamID, titleID uint) []*fleet.VPPAppStoreApp {
		versions, err := ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, teamID, titleID)
		require.NoError(t, err)
		return versions
	}
	readTokenID := func(versionID uint) *uint {
		var id *uint
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &id, `SELECT vpp_token_id FROM vpp_apps_teams WHERE id = ?`, versionID))
		return id
	}

	// No VPP token exists
	app1, err := ds.InsertVPPAppWithTeam(ctx, newApp("", new("install $MICROSOFT_STORE_ID"), new("uninstall $PACKAGE_ID"), new("SELECT 1;"), new("post")), &team1.ID, nil)
	require.NoError(t, err)
	require.Nil(t, readTokenID(app1.AppTeamID))
	v := readVersions(team1.ID, app1.TitleID)
	require.Len(t, v, 1)
	require.Equal(t, new("install $MICROSOFT_STORE_ID"), v[0].InstallScript)
	require.Equal(t, new("uninstall $PACKAGE_ID"), v[0].UninstallScript)
	require.Equal(t, new("SELECT 1;"), v[0].PreInstallQuery)
	require.Equal(t, new("post"), v[0].PostInstallScript)
	require.Empty(t, v[0].LatestVersion)
	require.Equal(t, fleet.WindowsPlatform, v[0].Platform)

	// Edit writes exactly the values sent; an unset pre-install query or post-install script reads as ""
	_, err = ds.InsertVPPAppWithTeam(ctx, newApp("", new("install v2"), new("uninstall $PACKAGE_ID"), new("SELECT 2;"), nil), &team1.ID, &app1.AppTeamID)
	require.NoError(t, err)
	v = readVersions(team1.ID, app1.TitleID)
	require.Len(t, v, 1)
	require.Equal(t, new("install v2"), v[0].InstallScript)
	require.Equal(t, new("uninstall $PACKAGE_ID"), v[0].UninstallScript)
	require.Equal(t, new("SELECT 2;"), v[0].PreInstallQuery)
	require.Equal(t, new(""), v[0].PostInstallScript)

	// A token that applies to fleet 2 isn't assigned to its Microsoft Store version
	tok := test.CreateInsertGlobalVPPToken(t, ds)
	require.NotNil(t, tok)
	fleetTok, err := ds.GetVPPTokenByTeamID(ctx, &team2.ID)
	require.NoError(t, err)
	require.Equal(t, tok.ID, fleetTok.ID)
	app2, err := ds.InsertVPPAppWithTeam(ctx, newApp("", new("install fleet 2"), new("uninstall $PACKAGE_ID"), nil, nil), &team2.ID, nil)
	require.NoError(t, err)
	require.Nil(t, readTokenID(app2.AppTeamID))
	require.Equal(t, app1.TitleID, app2.TitleID)

	// Each fleet keeps its own scripts
	v = readVersions(team2.ID, app2.TitleID)
	require.Len(t, v, 1)
	require.Equal(t, new("install fleet 2"), v[0].InstallScript)
	require.Equal(t, new(""), v[0].PreInstallQuery)
	v = readVersions(team1.ID, app1.TitleID)
	require.Len(t, v, 1)
	require.Equal(t, new("install v2"), v[0].InstallScript)

	// Identical scripts share one row
	var uninstallIDs []uint
	require.NoError(t, sqlx.SelectContext(ctx, ds.reader(ctx), &uninstallIDs,
		`SELECT DISTINCT uninstall_script_content_id FROM vpp_apps_teams WHERE adam_id = ?`, storeID.AdamID))
	require.Len(t, uninstallIDs, 1)
	var rows int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &rows, `SELECT COUNT(*) FROM script_contents WHERE contents = 'uninstall $PACKAGE_ID'`))
	require.Equal(t, 1, rows)

	// Another version lands under the same title
	app3, err := ds.InsertVPPAppWithTeam(ctx, newApp("Beta", new("install beta"), new("uninstall beta"), nil, nil), &team1.ID, nil)
	require.NoError(t, err)
	require.Equal(t, app1.TitleID, app3.TitleID)
	require.Len(t, readVersions(team1.ID, app1.TitleID), 2)

	count, exists, err := ds.GetAppStoreAppVersionCount(ctx, &team1.ID, storeID, "Beta")
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	require.True(t, exists)

	meta, err := ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, storeID.AdamID, storeID.Platform, &team1.ID)
	require.NoError(t, err)
	require.Equal(t, app1.AppTeamID, meta.AppTeamID)
	require.Equal(t, app1.TitleID, meta.TitleID)
	require.Nil(t, meta.VPPTokenID)
}

func testMicrosoftStoreAppTitle(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	type title struct {
		ID               uint    `db:"id"`
		Name             string  `db:"name"`
		Source           string  `db:"source"`
		ExtensionFor     string  `db:"extension_for"`
		BundleIdentifier *string `db:"bundle_identifier"`
		ApplicationID    *string `db:"application_id"`
		UniqueIdentifier string  `db:"unique_identifier"`
	}
	getTitle := func(id uint) title {
		var tl title
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &tl,
			`SELECT id, name, source, extension_for, bundle_identifier, application_id, unique_identifier FROM software_titles WHERE id = ?`, id))
		return tl
	}
	insertTitle := func(name, source string, upgradeCode *string) uint {
		res, err := ds.writer(ctx).ExecContext(ctx, `INSERT INTO software_titles (name, source, extension_for, upgrade_code) VALUES (?, ?, '', ?)`, name, source, upgradeCode)
		require.NoError(t, err)
		id, err := res.LastInsertId()
		require.NoError(t, err)
		return uint(id) //nolint:gosec // dismiss G115
	}
	getOrInsert := func(name, pfn string) uint {
		var id uint
		require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			var err error
			id, err = ds.getOrInsertSoftwareTitleForVPPApp(ctx, tx, &fleet.VPPApp{
				Name: name, BundleIdentifier: pfn, AdamID: "9PLM9XGG6VKS", Platform: fleet.WindowsPlatform,
			})
			return err
		}))
		return id
	}

	// No match: a new title keyed on the package family name
	const pfn = "OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0"
	chatGPT := getOrInsert("ChatGPT", pfn)
	require.Equal(t, title{ID: chatGPT, Name: "ChatGPT", Source: "programs", ApplicationID: new(pfn), UniqueIdentifier: pfn}, getTitle(chatGPT))
	require.Equal(t, chatGPT, getOrInsert("ChatGPT", pfn))

	// The key wins over a name-keyed title with the same name
	nameKeyed := insertTitle("ChatGPT", "programs", new(""))
	require.Equal(t, chatGPT, getOrInsert("ChatGPT", pfn))
	require.Nil(t, getTitle(nameKeyed).ApplicationID)

	// A name-keyed programs title with an empty or missing upgrade code is adopted
	for _, upgradeCode := range []*string{new(""), nil} {
		adopted := insertTitle("Notepad++", "programs", upgradeCode)
		require.Equal(t, adopted, getOrInsert("Notepad++", "NotepadPlusPlus_7njy0v32s6xk6"))
		require.Equal(t, title{ID: adopted, Name: "Notepad++", Source: "programs", ApplicationID: new("NotepadPlusPlus_7njy0v32s6xk6"), UniqueIdentifier: "NotepadPlusPlus_7njy0v32s6xk6"}, getTitle(adopted))
		_, err := ds.writer(ctx).ExecContext(ctx, `DELETE FROM software_titles WHERE id = ?`, adopted)
		require.NoError(t, err)
	}

	// A title with an upgrade code isn't adopted
	withCode := insertTitle("Slack", "programs", new("{12345678-1234-1234-1234-123456789012}"))
	require.NotEqual(t, withCode, getOrInsert("Slack", "91750D7E.Slack_8she8kybcnzg4"))
	require.Nil(t, getTitle(withCode).ApplicationID)

	// A title from another source isn't adopted
	macTitle := insertTitle("Notion", "apps", nil)
	require.NotEqual(t, macTitle, getOrInsert("Notion", "Notion.Notion_vd4v4ddkbazg8"))
	require.Nil(t, getTitle(macTitle).ApplicationID)
}

func testMicrosoftStoreAppConflicts(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 2"})
	require.NoError(t, err)
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	pkg := func(teamID uint, filename string) *fleet.UploadSoftwareInstallerPayload {
		tfr, err := fleet.NewTempFileReader(strings.NewReader(filename), t.TempDir)
		require.NoError(t, err)
		return &fleet.UploadSoftwareInstallerPayload{
			Title: "Notepad++", Source: "programs", Platform: "windows", Filename: filename, Version: "1.0",
			InstallScript: "install", UninstallScript: "uninstall", InstallerFile: tfr, StorageID: filename,
			TeamID: &teamID, UserID: user.ID, ValidatedLabels: &fleet.LabelIdentsWithScope{},
		}
	}
	storeApp := func() *fleet.VPPApp {
		return &fleet.VPPApp{
			Name: "Notepad++", BundleIdentifier: "NotepadPlusPlus_7njy0v32s6xk6", AdamID: "9NBLGGH4Z5TX", Platform: fleet.WindowsPlatform,
		}
	}
	requireConflict := func(err error, msg string) {
		var conflictErr fleet.ConflictError
		require.ErrorAs(t, err, &conflictErr)
		require.Equal(t, msg, conflictErr.Message)
	}

	// A package on fleet 1 blocks the Microsoft Store app there
	_, pkgTitleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, pkg(team1.ID, "npp1.exe"))
	require.NoError(t, err)
	_, err = ds.InsertVPPAppWithTeam(ctx, storeApp(), &team1.ID, nil)
	requireConflict(err, fmt.Sprintf(fleet.CantAddSoftwareConflictMessage, "Notepad++", team1.Name))

	// Fleet 2 has no package, so the Microsoft Store app is added on the package's title
	app, err := ds.InsertVPPAppWithTeam(ctx, storeApp(), &team2.ID, nil)
	require.NoError(t, err)
	require.Equal(t, pkgTitleID, app.TitleID)

	// A package on fleet 2 is blocked by the Microsoft Store app, on single add and batch
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, pkg(team2.ID, "npp2.exe"))
	requireConflict(err, fmt.Sprintf(fleet.SoftwareAlreadyHasMicrosoftStoreAppMessage, "Notepad++", team2.Name))
	_, err = ds.BatchSetSoftwareInstallers(ctx, &team2.ID, []*fleet.UploadSoftwareInstallerPayload{pkg(team2.ID, "npp3.exe")})
	requireConflict(err, fmt.Sprintf(fleet.SoftwareAlreadyHasMicrosoftStoreAppMessage, "Notepad++", team2.Name))
}

func testAppStoreAppScriptsOnlyOnWindows(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)

	for _, platform := range fleet.AppStoreAppsPlatforms {
		if platform == fleet.WindowsPlatform {
			continue
		}
		app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name: "app " + string(platform), BundleIdentifier: "com.example." + string(platform), AdamID: "1", Platform: platform,
			InstallScript: new("install"), UninstallScript: new("uninstall"), PreInstallQuery: new("SELECT 1;"), PostInstallScript: new("post"),
		}, nil, nil)
		require.NoError(t, err)

		versions, err := ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, 0, app.TitleID)
		require.NoError(t, err)
		require.Len(t, versions, 1)
		require.Nil(t, versions[0].InstallScript, platform)
		require.Nil(t, versions[0].UninstallScript, platform)
		require.Nil(t, versions[0].PreInstallQuery, platform)
		require.Nil(t, versions[0].PostInstallScript, platform)
	}
}

func testSetTeamVPPAppsMicrosoftStore(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "store gitops"})
	require.NoError(t, err)

	// The batch inserts the app's metadata, then sets its versions with the default scripts filled in
	const pfn = "OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0"
	app := &fleet.VPPApp{Name: "ChatGPT", BundleIdentifier: pfn, AdamID: storeTestAdamID, Platform: fleet.WindowsPlatform}
	require.NoError(t, ds.BatchInsertVPPApps(ctx, []*fleet.VPPApp{app}))
	titleIDs := map[string]uint{app.VPPAppID.String(): app.TitleID}

	// Label validation returns an empty scope for no labels, which is what the batch passes
	stable := fleet.VPPAppTeam{
		VPPAppID: app.VPPAppID, VersionName: "Stable", InstallDuringSetup: new(false), ValidatedLabels: &fleet.LabelIdentsWithScope{},
		InstallScript: new("install default"), UninstallScript: new("uninstall default"),
	}
	beta := fleet.VPPAppTeam{
		VPPAppID: app.VPPAppID, VersionName: "Beta", InstallDuringSetup: new(false), SelfService: true, ValidatedLabels: &fleet.LabelIdentsWithScope{},
		InstallScript: new("install beta"), UninstallScript: new("uninstall beta"), PostInstallScript: new("Write-Host done"),
	}
	set := func(versions ...fleet.VPPAppTeam) {
		t.Helper()
		_, err := ds.SetTeamVPPApps(ctx, &team.ID, versions, titleIDs)
		require.NoError(t, err)
	}
	readVersions := func() map[string]*fleet.VPPAppStoreApp {
		t.Helper()
		versions, err := ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, team.ID, app.TitleID)
		require.NoError(t, err)
		byName := make(map[string]*fleet.VPPAppStoreApp, len(versions))
		for _, v := range versions {
			byName[v.VersionName] = v
		}
		return byName
	}
	version := func(v map[string]*fleet.VPPAppStoreApp, name string) *fleet.VPPAppStoreApp {
		t.Helper()
		got := v[name]
		require.NotNil(t, got, name)
		return got
	}
	// An empty pre-install query reads the same as none, and any write of a version without one stores NULL, so a
	// version that still holds '' wasn't written.
	markUnwritten := func() {
		t.Helper()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE vpp_apps_teams SET pre_install_query = '' WHERE global_or_team_id = ? AND pre_install_query IS NULL`, team.ID)
			return err
		})
	}
	written := func(versionID uint) bool {
		t.Helper()
		var query *string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &query, `SELECT pre_install_query FROM vpp_apps_teams WHERE id = ?`, versionID)
		})
		return query == nil
	}
	requireScripts := func(want fleet.VPPAppTeam, got *fleet.VPPAppStoreApp) {
		t.Helper()
		require.Equal(t, want.InstallScript, got.InstallScript)
		require.Equal(t, want.UninstallScript, got.UninstallScript)
		// The reader returns an unset post-install script or pre-install query as ""
		require.Equal(t, ptr.ValOrZero(want.PostInstallScript), ptr.ValOrZero(got.PostInstallScript))
		require.Equal(t, ptr.ValOrZero(want.PreInstallQuery), ptr.ValOrZero(got.PreInstallQuery))
	}

	set(stable, beta)
	v := readVersions()
	require.Len(t, v, 2)
	stableID, betaID := version(v, "Stable").VPPAppsTeamsID, version(v, "Beta").VPPAppsTeamsID
	requireScripts(stable, version(v, "Stable"))
	requireScripts(beta, version(v, "Beta"))
	require.Nil(t, version(v, "Beta").VPPTokenID)

	// Both versions are on one programs title keyed on the package family name
	var title struct {
		Source           string  `db:"source"`
		ApplicationID    *string `db:"application_id"`
		BundleIdentifier *string `db:"bundle_identifier"`
	}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &title, `SELECT source, application_id, bundle_identifier FROM software_titles WHERE id = ?`, app.TitleID)
	})
	require.Equal(t, "programs", title.Source)
	require.Equal(t, new(pfn), title.ApplicationID)
	require.Nil(t, title.BundleIdentifier)

	// An identical re-apply writes nothing
	markUnwritten()
	set(stable, beta)
	require.False(t, written(stableID))
	require.False(t, written(betaID))
	v = readVersions()
	require.Equal(t, stableID, version(v, "Stable").VPPAppsTeamsID)
	require.Equal(t, betaID, version(v, "Beta").VPPAppsTeamsID)

	// Changing one script or the query of Beta writes Beta only
	for _, tc := range []struct {
		name   string
		change func(*fleet.VPPAppTeam)
	}{
		{"install_script", func(a *fleet.VPPAppTeam) { a.InstallScript = new("install beta v2") }},
		{"uninstall_script", func(a *fleet.VPPAppTeam) { a.UninstallScript = new("uninstall beta v2") }},
		{"post_install_script removed", func(a *fleet.VPPAppTeam) { a.PostInstallScript = nil }},
		{"pre_install_query", func(a *fleet.VPPAppTeam) { a.PreInstallQuery = new("SELECT 1;") }},
	} {
		t.Log(tc.name)
		markUnwritten()
		tc.change(&beta)
		set(stable, beta)
		v = readVersions()
		requireScripts(beta, version(v, "Beta"))
		requireScripts(stable, version(v, "Stable"))
		require.False(t, written(stableID))
		require.Equal(t, betaID, version(v, "Beta").VPPAppsTeamsID)
	}

	// Removing Beta cancels its pending install and leaves Stable's queued
	hostStable := newStoreTestHost(t, ds, "stable", &team.ID)
	hostBeta := newStoreTestHost(t, ds, "beta", &team.ID)
	stableExec := storeInstall(t, ds, hostStable.ID, stableID, fleet.HostSoftwareInstallOptions{})
	betaExec := storeInstall(t, ds, hostBeta.ID, betaID, fleet.HostSoftwareInstallOptions{})
	set(stable)
	v = readVersions()
	require.Len(t, v, 1)
	require.Equal(t, stableID, version(v, "Stable").VPPAppsTeamsID)

	row := storeTestReadHSI(t, ds, betaExec)
	require.True(t, row.Canceled)
	require.Equal(t, "canceled_install", *row.Status)
	queued, _ := storeTestQueueState(t, ds, betaExec)
	require.False(t, queued)

	require.Equal(t, "pending_install", *storeTestReadHSI(t, ds, stableExec).Status)
	queued, _ = storeTestQueueState(t, ds, stableExec)
	require.True(t, queued)
}
