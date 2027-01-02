package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push"
	nanomdm_mysql "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/storage/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestInHouseApps(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"InHouseAppInstallPushesViaDirectActivation", testInHouseAppInstallPushesViaDirectActivation},
		{"TestInHouseAppsCrud", testInHouseAppsCrud},
		{"TvOS", testInHouseAppsTvOS},
		{"MultipleTeams", testInHouseAppsMultipleTeams},
		{"BatchSetInHouseInstallers", testBatchSetInHouseInstallers},
		{"BatchSetInHouseInstallersScopedViaLabels", testBatchSetInHouseInstallersScopedViaLabels},
		{"EditDeleteInHouseInstallersActivateNextActivity", testEditDeleteInHouseInstallersActivateNextActivity},
		{"Categories", testInHouseAppsCategories},
		{"SoftwareTitleDisplayName", testSoftwareTitleDisplayNameInHouse},
		{"InHouseAppsCancelledOnUnenroll", testInHouseAppsCancelledOnUnenroll},
		{"GetUnverifiedInHouseAppInstallsForHost", testGetUnverifiedInHouseAppInstallsForHost},
		{"InHouseAppConfigCRUDFlow", testInHouseAppConfigCRUDFlow},
		{"InHouseAppConfigSiblingRows", testInHouseAppConfigSiblingRows},
		{"InHouseAppInstallTokens", testInHouseAppInstallTokens},
		{"SummaryUpcomingPerHostNoDropout", testInHouseSummaryUpcomingPerHostNoDropout},
		{"BatchSetInHouseInstallersInstallDuringSetup", testBatchSetInHouseInstallersInstallDuringSetup},
		{"ManifestURLUsesAppleServerURL", testInHouseAppManifestURLUsesAppleServerURL},
		{"RemovePendingInstallsSkipsInstallWithDeletedUpcomingActivity", testRemovePendingInHouseAppInstallsSkipsInstallWithDeletedUpcomingActivity},
		{"InstallCommandUsesUserConfiguration", testInHouseAppInstallCommandUsesUserConfiguration},
		{"RemovePendingInstallsRemovesQueuedInstalls", testRemovePendingInHouseAppInstallsRemovesQueuedInstalls},
		{"DeletedFromHost", testInHouseAppsDeletedFromHost},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func testInHouseAppsCrud(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	host1 := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now())
	host2 := test.NewHost(t, ds, "host2", "2", "host2key", "host2uuid", time.Now())
	host3 := test.NewHost(t, ds, "host3", "3", "host3key", "host3uuid", time.Now())

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 1"})
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host1.ID, host2.ID, host3.ID}))
	require.NoError(t, err)

	nanoEnroll(t, ds, host1, false)
	nanoEnroll(t, ds, host2, false)
	nanoEnroll(t, ds, host3, false)

	payload := fleet.UploadSoftwareInstallerPayload{
		TeamID:           &team.ID,
		UserID:           user1.ID,
		Title:            "foo",
		Filename:         "foo.ipa",
		BundleIdentifier: "com.foo",
		StorageID:        "testingtesting123",
		Platform:         "ios",
		Extension:        "ipa",
		Version:          "1.2.3",
	}

	payloadV2 := fleet.UploadSoftwareInstallerPayload{
		TeamID:           &team.ID,
		UserID:           user1.ID,
		Title:            "foo_v3_different_name", // Not used in code, needed for test
		Filename:         "foo_v3_different_name.ipa",
		BundleIdentifier: "com.foo",
		StorageID:        "testingtesting456",
		Platform:         "ios",
		Extension:        "ipa",
		Version:          "3.0.0",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	}

	// -------------------------
	// Upload software installer
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &payload)
	require.Error(t, err, "ValidatedLabels must not be nil")

	payload.ValidatedLabels = &fleet.LabelIdentsWithScope{}
	installerID, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payload)
	require.NoError(t, err)
	require.NotZero(t, installerID)
	require.NotZero(t, titleID)

	// both ios and ipados apps are created, both installer and title
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		var countI, countS uint
		var ihaFilename, titleName string

		errI := sqlx.GetContext(ctx, q, &countI, `SELECT COUNT(*) FROM in_house_apps`)
		require.NoError(t, errI)
		require.Equal(t, uint(2), countI)
		errS := sqlx.GetContext(ctx, q, &countS, `SELECT COUNT(*) FROM software_titles`)
		require.NoError(t, errS)
		require.Equal(t, uint(2), countS)

		errI = sqlx.GetContext(ctx, q, &ihaFilename, `SELECT filename FROM in_house_apps WHERE id = ?`, installerID)
		require.NoError(t, errI)
		require.Equal(t, "foo.ipa", ihaFilename)
		errS = sqlx.GetContext(ctx, q, &titleName, `SELECT name FROM software_titles WHERE id = ?`, titleID)
		require.NoError(t, errS)
		require.Equal(t, "foo", titleName)
		return nil
	})

	// Try to upload in house app again, expect duplicate error
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &payload)
	require.ErrorContains(t, err, fmt.Sprintf(`In-house app %q already exists`, payload.Title))
	// Try to upload in house app with different version or name but same bundle id
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &payloadV2)
	require.ErrorContains(t, err, fmt.Sprintf(`In-house app %q already exists`, payloadV2.Title))

	// Get new in house app
	installer, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, &team.ID, titleID)
	require.NoError(t, err)
	require.Equal(t, payload.Title, installer.SoftwareTitle)
	require.Equal(t, payload.Version, installer.Version)
	require.WithinDuration(t, time.Now(), installer.UploadedAt, time.Minute)
	require.False(t, payload.SelfService)

	// Install on multiple users with pending, success, failure
	createInHouseAppInstallRequest(t, ds, host1.ID, installerID, titleID, user1)
	cmdUUID2 := createInHouseAppInstallRequest(t, ds, host2.ID, installerID, titleID, user1)
	createInHouseAppInstallResultVerified(t, ds, host2, cmdUUID2, "Acknowledged")
	cmdUUID3 := createInHouseAppInstallRequest(t, ds, host3.ID, installerID, titleID, user1)
	createInHouseAppInstallResult(t, ds, host3, cmdUUID3, "Error")

	// Get summary and expect failed, installed, pending
	summary, err := ds.GetSummaryHostInHouseAppInstalls(ctx, &team.ID, installerID)
	require.NoError(t, err)
	require.Equal(t, fleet.VPPAppStatusSummary{Installed: 1, Pending: 1, Failed: 1}, *summary)

	// -------------------------
	// Update software installer
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "include-any-1", Query: "select 1"})
	require.NoError(t, err)

	validatedLabels := fleet.LabelIdentsWithScope{
		LabelScope: "include_any",
		ByName: map[string]fleet.LabelIdent{
			"include-any-1": {
				LabelID:   label.ID,
				LabelName: label.Name,
			},
		},
	}
	cfg := []byte(`<dict><key>k</key><string>v1</string></dict>`)
	updatePayload := fleet.UpdateSoftwareInstallerPayload{
		TeamID:          &team.ID,
		TitleID:         titleID,
		InstallerID:     installerID,
		Filename:        "ipa_test.ipa",
		StorageID:       "new_storage_id",
		ValidatedLabels: &validatedLabels,
		SelfService:     ptr.Bool(true),
		Configuration:   cfg,
	}

	err = ds.SaveInHouseAppUpdates(ctx, &updatePayload)
	require.NoError(t, err)

	// Installer updates correctly
	var expectedLabels []fleet.SoftwareScopeLabel
	expectedLabels = append(expectedLabels, fleet.SoftwareScopeLabel{LabelID: label.ID, LabelName: label.Name, Exclude: false, TitleID: titleID})

	newInstaller, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, &team.ID, titleID)
	require.NoError(t, err)
	require.Equal(t, "new_storage_id", newInstaller.StorageID)
	require.Equal(t, expectedLabels, newInstaller.LabelsIncludeAny)
	require.True(t, newInstaller.SelfService)

	// Configuration: non-empty = set on the targeted row only.
	gotCfg, err := ds.GetInHouseAppConfiguration(ctx, installerID)
	require.NoError(t, err)
	require.Equal(t, cfg, gotCfg)

	// Configuration: nil = leave unchanged.
	updatePayload.Configuration = nil
	require.NoError(t, ds.SaveInHouseAppUpdates(ctx, &updatePayload))
	gotCfg, err = ds.GetInHouseAppConfiguration(ctx, installerID)
	require.NoError(t, err)
	require.Equal(t, cfg, gotCfg)

	// Configuration: empty = clear.
	updatePayload.Configuration = []byte{}
	require.NoError(t, ds.SaveInHouseAppUpdates(ctx, &updatePayload))
	_, err = ds.GetInHouseAppConfiguration(ctx, installerID)
	require.ErrorContains(t, err, "not found")

	// Summary is unchanged?
	summary2, err := ds.GetSummaryHostInHouseAppInstalls(ctx, &team.ID, installerID)
	require.NoError(t, err)
	require.Equal(t, summary, summary2)

	// -------------------------
	// Delete software installer
	err = ds.DeleteInHouseApp(ctx, installerID)
	require.NoError(t, err)

	// TODO: test RemovePendingInHouseAppInstalls independently

	_, err = ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, &team.ID, titleID)
	require.Error(t, err)
	status, err := ds.GetSummaryHostInHouseAppInstalls(ctx, &team.ID, installerID)
	require.NoError(t, err)
	require.Zero(t, *status)

	// Check that entire tables are empty for this test
	checkEmpty := func(table string) {
		var count int
		err := sqlx.GetContext(ctx, ds.reader(ctx), &count, fmt.Sprintf(`SELECT COUNT(*) FROM %s`, table))
		require.NoError(t, err)
		require.Zero(t, count, "expected %s to be empty", table)
	}

	checkEmpty("in_house_app_labels")
	checkEmpty("host_in_house_software_installs")
	checkEmpty("in_house_app_upcoming_activities")
	checkEmpty("upcoming_activities")

	// ipadOS installer should remain
	var ipadID uint
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &ipadID, `SELECT id FROM in_house_apps LIMIT 1`))

	// Try to upload installer again, expect duplicate error
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &payload)
	require.Error(t, err)

	// Delete ipadOS installer
	require.NoError(t, ds.DeleteInHouseApp(ctx, ipadID))

	var count int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(*) FROM in_house_apps`)
	require.NoError(t, err)
	require.Zero(t, count, "expected in_house_apps to be empty")

	// create one that's self-service at creation time
	payload2 := fleet.UploadSoftwareInstallerPayload{
		TeamID:           &team.ID,
		UserID:           user1.ID,
		Title:            "foo2",
		Filename:         "foo2.ipa",
		BundleIdentifier: "com.foo2",
		StorageID:        "testingtesting1234",
		Platform:         "ios",
		Extension:        "ipa",
		Version:          "1.2.3",
		SelfService:      true,
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	}
	_, titleID2, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payload2)
	require.NoError(t, err)
	require.NotZero(t, installerID)
	require.NotZero(t, titleID)

	installer2, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, &team.ID, titleID2)
	require.NoError(t, err)
	require.Equal(t, payload2.Title, installer2.SoftwareTitle)
	require.True(t, installer2.SelfService)

	// Test that app name is correct
	payloadWithTitle := fleet.UploadSoftwareInstallerPayload{
		TeamID:           &team.ID,
		UserID:           user1.ID,
		Title:            "New Title",
		Filename:         "foo_with_title.ipa",
		BundleIdentifier: "com.foo_with_title",
		StorageID:        "testing5",
		Extension:        "ipa",
		Version:          "1.0.0",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	}
	_, titleIDWithTitle, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payloadWithTitle)
	require.NoError(t, err)
	installerWithTitle, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, &team.ID, titleIDWithTitle)
	require.NoError(t, err)
	require.Equal(t, payloadWithTitle.Title, installerWithTitle.SoftwareTitle)

	// Different bundle id with same name should create new software title
	payloadSameName := fleet.UploadSoftwareInstallerPayload{
		TeamID:           &team.ID,
		UserID:           user1.ID,
		Title:            "New Title",
		Filename:         "different_filename.ipa",
		BundleIdentifier: "com.different.bundle",
		StorageID:        "testing5",
		Extension:        "ipa",
		Version:          "1.0.0",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	}
	_, titleSameName, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payloadSameName)
	require.NoError(t, err)
	require.NotEqual(t, titleIDWithTitle, titleSameName)

	// Upload an app with a different bundle id but a filename already used in the fleet, it
	// should create a new in-house app for a new software title
	payloadSameFilename := fleet.UploadSoftwareInstallerPayload{
		TeamID:           &team.ID,
		UserID:           user1.ID,
		Title:            "Same Filename",
		Filename:         payloadSameName.Filename,
		BundleIdentifier: "com.same.filename",
		StorageID:        "testing6",
		Extension:        "ipa",
		Version:          "1.0.0",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	}
	_, titleSameFilename, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payloadSameFilename)
	require.NoError(t, err)
	require.NotEqual(t, titleSameName, titleSameFilename)
	installerSameFilename, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, &team.ID, titleSameFilename)
	require.NoError(t, err)
	require.Equal(t, payloadSameFilename.Filename, installerSameFilename.Name)
	require.Equal(t, payloadSameFilename.BundleIdentifier, installerSameFilename.BundleIdentifier)
}

func testInHouseAppsMultipleTeams(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	host1 := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now())
	host2 := test.NewHost(t, ds, "host2", "2", "host2key", "host2uuid", time.Now())

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 1"})
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host1.ID}))
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 2"})
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team2.ID, []uint{host2.ID}))
	require.NoError(t, err)

	nanoEnroll(t, ds, host1, false)

	payload1 := fleet.UploadSoftwareInstallerPayload{
		TeamID:           &team1.ID,
		UserID:           user1.ID,
		Title:            "foo",
		BundleIdentifier: "com.foo",
		StorageID:        "testingtesting123",
		Platform:         "ios",
		Extension:        "ipa",
		Version:          "1.2.3",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	}

	payload2 := payload1
	payload2.TeamID = &team2.ID

	payloadNoTeam := payload1
	payloadNoTeam.TeamID = nil

	// Add installers for both teams
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &payload1)
	require.NoError(t, err)
	installerID2, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payload2)
	require.NoError(t, err)
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &payloadNoTeam)
	require.NoError(t, err)

	var count int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(id) FROM software_titles`)
	require.NoError(t, err)
	require.Equal(t, 2, count)

	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(id) FROM in_house_apps`)
	require.NoError(t, err)
	require.Equal(t, 6, count)

	// Team 2: Delete 1 installer from 1 team
	err = ds.DeleteInHouseApp(ctx, installerID2)
	require.NoError(t, err)

	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(id) FROM in_house_apps`)
	require.NoError(t, err)
	require.Equal(t, 5, count)

	// Team 2: Try to add installer again
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &payload2)
	require.Error(t, err)

	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(id) FROM in_house_apps`)
	require.NoError(t, err)
	require.Equal(t, 5, count)

	// Test that software titles for IHA don't get cleaned up
	require.NoError(t, ds.SyncHostsSoftware(ctx, time.Now()))
	require.NoError(t, ds.CleanupSoftwareTitles(ctx))
	require.NoError(t, ds.SyncHostsSoftwareTitles(ctx, time.Now()))

	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(id) FROM software_titles`)
	require.NoError(t, err)
	require.Equal(t, 2, count)
}

func testInHouseAppsCategories(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	host1 := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now())
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 1"})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host1.ID})))

	nanoEnroll(t, ds, host1, false)

	payload1 := fleet.UploadSoftwareInstallerPayload{
		TeamID:           &team1.ID,
		UserID:           user1.ID,
		BundleIdentifier: "com.foo",
		Filename:         "foo.ipa",
		StorageID:        "id1234",
		Extension:        "ipa",
		SelfService:      false,
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		CategoryIDs:      []uint{1, 2},
	}

	// Add installers for both teams
	installerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payload1)
	require.NoError(t, err)

	var count int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(id) FROM in_house_app_software_categories WHERE in_house_app_id = ?`, installerID)
	require.NoError(t, err)
	require.Equal(t, 2, count)

	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(id) FROM software_titles`)
	require.NoError(t, err)
	require.Equal(t, 2, count)

	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(id) FROM in_house_apps`)
	require.NoError(t, err)
	require.Equal(t, 2, count)

	// Test with empty categories

	payload2 := fleet.UploadSoftwareInstallerPayload{
		TeamID:           &team1.ID,
		UserID:           user1.ID,
		BundleIdentifier: "com.bar",
		Filename:         "bar.ipa",
		StorageID:        "id5678",
		Extension:        "ipa",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		CategoryIDs:      nil, // empty slice should work the same
	}

	secondInstallerID, secondTitleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payload2)
	require.NoError(t, err)

	// Check that this has no categories
	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(id) FROM in_house_app_software_categories WHERE in_house_app_id = ?`, secondInstallerID)
	require.NoError(t, err)
	require.Equal(t, 0, count)

	// Update software categories
	updatePayload := fleet.UpdateSoftwareInstallerPayload{
		TeamID:          payload2.TeamID,
		TitleID:         secondTitleID,
		InstallerID:     secondInstallerID,
		Filename:        payload2.Filename,
		StorageID:       payload2.StorageID,
		ValidatedLabels: payload2.ValidatedLabels,
		CategoryIDs:     []uint{1, 2},
		SelfService:     ptr.Bool(true),
	}

	err = ds.SaveInHouseAppUpdates(ctx, &updatePayload)
	require.NoError(t, err)

	// Categories
	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(id) FROM in_house_app_software_categories WHERE in_house_app_id = ?`, secondInstallerID)
	require.NoError(t, err)
	require.Equal(t, 2, count)
}

func testInHouseAppsDeletedFromHost(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "in-house fleet"})
	require.NoError(t, err)
	vppTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "app store fleet"})
	require.NoError(t, err)

	const bundleID = "com.example.inhouse"
	addInHouseApp := func(name, bundleID string) (appID, titleID uint) {
		appID, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			TeamID:           &team.ID,
			UserID:           user.ID,
			Title:            name,
			Source:           "ios_apps",
			Filename:         name + ".ipa",
			Extension:        "ipa",
			Platform:         "ios",
			Version:          "1.0",
			BundleIdentifier: bundleID,
			StorageID:        name + "-storage",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)
		return appID, titleID
	}
	appID, titleID := addInHouseApp("inhouse", bundleID)
	otherAppID, otherTitleID := addInHouseApp("other", "com.example.other")

	test.CreateInsertGlobalVPPToken(t, ds)
	vppApp, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		AdamID:           "60805",
		Platform:         fleet.IOSPlatform,
		Name:             "inhouse",
		BundleIdentifier: bundleID,
		LatestVersion:    "1.0",
	}, &vppTeam.ID, nil)
	require.NoError(t, err)
	require.Equal(t, titleID, vppApp.TitleID)

	moveHostToTeam := func(host *fleet.Host, teamID uint) {
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&teamID, []uint{host.ID})))
		host.TeamID = &teamID
	}
	var hostCount int
	newHost := func(t *testing.T, platform string) *fleet.Host {
		hostCount++
		name := fmt.Sprintf("in-house-host%d", hostCount)
		host := test.NewHost(t, ds, name, "", name+"key", name+"uuid", time.Now(), test.WithPlatform(platform))
		nanoEnroll(t, ds, host, false)
		moveHostToTeam(host, team.ID)
		t.Cleanup(func() { moveHostToTeam(host, vppTeam.ID) }) // so the next subtest's counts start at 0
		return host
	}

	answerInstall := func(host *fleet.Host, commandUUID, status string) {
		nanoDB, err := nanomdm_mysql.New(nanomdm_mysql.WithDB(ds.primary.DB))
		require.NoError(t, err)
		err = nanoDB.StoreCommandReport(
			&mdm.Request{EnrollID: &mdm.EnrollID{ID: host.UUID}, Context: ctx},
			&mdm.CommandResults{CommandUUID: commandUUID, Status: status, Raw: []byte(`<?xml version="1.0" encoding="UTF-8"?>`)},
		)
		require.NoError(t, err)
	}
	install := func(host *fleet.Host, appID, titleID uint) (commandUUID string) {
		return createInHouseAppInstallRequest(t, ds, host.ID, appID, titleID, user)
	}
	installAndVerify := func(host *fleet.Host, appID, titleID uint) {
		commandUUID := install(host, appID, titleID)
		answerInstall(host, commandUUID, fleet.MDMAppleStatusAcknowledged)
		require.NoError(t, ds.SetInHouseAppInstallAsVerified(ctx, host.ID, commandUUID, uuid.NewString()))
	}
	inHouseOnDevice := fleet.Software{Name: "inhouse", Version: "1.0", Source: "ios_apps", BundleIdentifier: bundleID}
	otherOnDevice := fleet.Software{Name: "other", Version: "1.0", Source: "ios_apps", BundleIdentifier: "com.example.other"}
	refetch := func(host *fleet.Host, software ...fleet.Software) {
		var reportedAt time.Time
		require.NoError(t, ds.writer(ctx).GetContext(ctx, &reportedAt, `SELECT NOW(6)`))
		_, err := ds.UpdateHostSoftware(ctx, host.ID, software, fleet.SoftwareReportedAt(reportedAt))
		require.NoError(t, err)
	}

	const noStatus fleet.SoftwareInstallerStatus = ""
	requireStatus := func(t *testing.T, host *fleet.Host, titleID uint, want fleet.SoftwareInstallerStatus) {
		t.Helper()
		software, _, err := ds.ListHostSoftware(ctx, host, fleet.HostSoftwareTitleListOptions{
			ListOptions:             fleet.ListOptions{PerPage: 10, IncludeMetadata: true, OrderKey: "name", TestSecondaryOrderKey: "source"},
			OnlyAvailableForInstall: true,
			IsMDMEnrolled:           true,
		})
		require.NoError(t, err)
		index := slices.IndexFunc(software, func(s *fleet.HostSoftwareWithInstaller) bool { return s.ID == titleID })
		require.NotEqual(t, -1, index, "title must stay available for install")
		require.Equal(t, want, ptr.ValOrZero(software[index].Status))
		if want == noStatus && software[index].SoftwarePackage != nil {
			require.Nil(t, software[index].SoftwarePackage.LastInstall)
		}
	}
	requireCounts := func(t *testing.T, appID uint, want fleet.VPPAppStatusSummary) {
		t.Helper()
		counts, err := ds.GetSummaryHostInHouseAppInstalls(ctx, &team.ID, appID)
		require.NoError(t, err)
		require.Equal(t, want, *counts)
	}

	t.Run("deleted app is no longer installed", func(t *testing.T) {
		host, otherHost := newHost(t, "ios"), newHost(t, "ios")
		for _, h := range []*fleet.Host{host, otherHost} {
			installAndVerify(h, appID, titleID)
			installAndVerify(h, otherAppID, otherTitleID)
			refetch(h, inHouseOnDevice, otherOnDevice)
		}
		requireStatus(t, host, titleID, fleet.SoftwareInstalled)
		requireCounts(t, appID, fleet.VPPAppStatusSummary{Installed: 2})

		refetch(host, otherOnDevice)

		requireStatus(t, host, titleID, noStatus)
		requireStatus(t, host, otherTitleID, fleet.SoftwareInstalled)
		requireStatus(t, otherHost, titleID, fleet.SoftwareInstalled)
		requireCounts(t, appID, fleet.VPPAppStatusSummary{Installed: 1})
		requireCounts(t, otherAppID, fleet.VPPAppStatusSummary{Installed: 2})
	})

	t.Run("updated app stays installed", func(t *testing.T) {
		host := newHost(t, "ios")
		installAndVerify(host, appID, titleID)
		refetch(host, inHouseOnDevice)
		updated := inHouseOnDevice
		updated.Version = "2.0"
		refetch(host, updated)
		requireStatus(t, host, titleID, fleet.SoftwareInstalled)
		requireCounts(t, appID, fleet.VPPAppStatusSummary{Installed: 1})
	})

	t.Run("deleted from an iPad", func(t *testing.T) {
		var iPadApp struct {
			ID      uint `db:"id"`
			TitleID uint `db:"title_id"`
		}
		require.NoError(t, ds.writer(ctx).GetContext(ctx, &iPadApp,
			`SELECT id, title_id FROM in_house_apps WHERE bundle_identifier = ? AND platform = 'ipados'`, bundleID))
		host := newHost(t, "ipados")
		installAndVerify(host, iPadApp.ID, iPadApp.TitleID)
		onDevice := inHouseOnDevice
		onDevice.Source = "ipados_apps"
		refetch(host, onDevice)
		requireStatus(t, host, iPadApp.TitleID, fleet.SoftwareInstalled)

		refetch(host)
		requireStatus(t, host, iPadApp.TitleID, noStatus)
		requireCounts(t, iPadApp.ID, fleet.VPPAppStatusSummary{})
	})

	t.Run("failed attempts before the install don't come back", func(t *testing.T) {
		host := newHost(t, "ios")
		commandUUID := install(host, appID, titleID)
		answerInstall(host, commandUUID, fleet.MDMAppleStatusError)
		require.NoError(t, ds.SetInHouseAppInstallAsFailed(ctx, host.ID, commandUUID, ""))
		// Fleet used to leave verification_failed_at NULL when the device answered with an error.
		createInHouseAppInstallResult(t, ds, host, install(host, appID, titleID), fleet.MDMAppleStatusError)
		requireStatus(t, host, titleID, fleet.SoftwareInstallFailed)
		installAndVerify(host, appID, titleID)
		refetch(host, inHouseOnDevice)
		requireStatus(t, host, titleID, fleet.SoftwareInstalled)

		refetch(host)
		requireStatus(t, host, titleID, noStatus)
	})

	for _, acknowledged := range []bool{false, true} {
		t.Run(fmt.Sprintf("reinstall in progress keeps its status, acknowledged=%t", acknowledged), func(t *testing.T) {
			host := newHost(t, "ios")
			installAndVerify(host, appID, titleID)
			refetch(host, inHouseOnDevice)
			commandUUID := install(host, appID, titleID)
			if acknowledged {
				answerInstall(host, commandUUID, fleet.MDMAppleStatusAcknowledged)
			}

			refetch(host)
			requireStatus(t, host, titleID, fleet.SoftwareInstallPending)

			if !acknowledged {
				answerInstall(host, commandUUID, fleet.MDMAppleStatusAcknowledged)
			}
			require.NoError(t, ds.SetInHouseAppInstallAsVerified(ctx, host.ID, commandUUID, uuid.NewString()))
			requireStatus(t, host, titleID, fleet.SoftwareInstalled)
			refetch(host, inHouseOnDevice)
			requireStatus(t, host, titleID, fleet.SoftwareInstalled)

			refetch(host)
			requireStatus(t, host, titleID, noStatus)
		})
	}

	for _, want := range []fleet.SoftwareInstallerStatus{fleet.SoftwareInstalled, fleet.SoftwareInstallFailed} {
		t.Run(fmt.Sprintf("reinstall that finished after the app list came in keeps its status, %s", want), func(t *testing.T) {
			host := newHost(t, "ios")
			installAndVerify(host, appID, titleID)
			refetch(host, inHouseOnDevice)
			commandUUID := install(host, appID, titleID)
			answerInstall(host, commandUUID, fleet.MDMAppleStatusAcknowledged)

			var reportedAt time.Time
			require.NoError(t, ds.writer(ctx).GetContext(ctx, &reportedAt, `SELECT NOW(6)`))
			if want == fleet.SoftwareInstalled {
				require.NoError(t, ds.SetInHouseAppInstallAsVerified(ctx, host.ID, commandUUID, uuid.NewString()))
			} else {
				require.NoError(t, ds.SetInHouseAppInstallAsFailed(ctx, host.ID, commandUUID, uuid.NewString()))
			}
			_, err := ds.UpdateHostSoftware(ctx, host.ID, nil, fleet.SoftwareReportedAt(reportedAt))
			require.NoError(t, err)
			requireStatus(t, host, titleID, want)

			if want == fleet.SoftwareInstalled {
				refetch(host, inHouseOnDevice)
				requireStatus(t, host, titleID, fleet.SoftwareInstalled)
				requireCounts(t, appID, fleet.VPPAppStatusSummary{Installed: 1})
			}
		})
	}

	t.Run("app installed from the App Store and in-house", func(t *testing.T) {
		host := newHost(t, "ios")
		installAndVerify(host, appID, titleID)
		moveHostToTeam(host, vppTeam.ID)
		insertVPPAppInstallWithResult(t, ds, host, vppApp, "verified")
		refetch(host, inHouseOnDevice)
		requireStatus(t, host, titleID, fleet.SoftwareInstalled)

		refetch(host)
		requireStatus(t, host, titleID, noStatus)
		moveHostToTeam(host, team.ID)
		requireStatus(t, host, titleID, noStatus)
	})
}

func createInHouseAppInstallRequest(t *testing.T, ds *Datastore, hostID uint, appID uint, titleID uint, user *fleet.User) string {
	ctx := context.Background()
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: user})

	cmdUUID := uuid.NewString()

	err := ds.InsertHostInHouseAppInstall(ctx, hostID, appID, titleID, cmdUUID, fleet.HostSoftwareInstallOptions{})
	require.NoError(t, err)
	return cmdUUID
}

func createInHouseAppInstallResult(t *testing.T, ds *Datastore, host *fleet.Host, cmdUUID string, status string) {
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

	// inserting the activity is what marks the upcoming activity as completed
	// (and activates the next one).
	err = activitySvc.NewActivity(ctx, nil, fleet.ActivityInstalledAppStoreApp{
		HostID:      host.ID,
		CommandUUID: cmdUUID,
	})
	require.NoError(t, err)
}

func createInHouseAppInstallResultVerified(t *testing.T, ds *Datastore, host *fleet.Host, cmdUUID string, status string) {
	createInHouseAppInstallResult(t, ds, host, cmdUUID, status)

	ctx := t.Context()
	timestampCol := "verification_at"
	if status != "Acknowledged" {
		timestampCol = "verification_failed_at"
	}
	ExecAdhocSQL(t, ds, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE host_in_house_software_installs SET
			%s = NOW(6), verification_command_uuid = ? WHERE host_id = ? AND command_uuid = ?`, timestampCol),
			uuid.NewString(), host.ID, cmdUUID)
		return err
	})
}

func testBatchSetInHouseInstallers(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	t.Cleanup(func() { ds.testActivateSpecificNextActivities = nil })

	// create a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)

	// create a couple hosts
	host1 := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now(), test.WithPlatform("ios"))
	host2 := test.NewHost(t, ds, "host2", "2", "host2key", "host2uuid", time.Now(), test.WithPlatform("ios"))
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host1.ID, host2.ID}))
	require.NoError(t, err)
	nanoEnroll(t, ds, host1, false)
	nanoEnroll(t, ds, host2, false)
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	assertTitlesAndApps := func(wantTitles []fleet.SoftwareTitleListResult, wantApps []fleet.SoftwareInstaller) {
		tmFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}}
		titles, _, _, err := ds.ListSoftwareTitles(
			ctx,
			fleet.SoftwareTitleListOptions{TeamID: &team.ID},
			tmFilter,
		)
		require.NoError(t, err)
		require.Len(t, titles, len(wantTitles))

		sort.Slice(wantTitles, func(i, j int) bool {
			l, r := wantTitles[i], wantTitles[j]
			return l.Name < r.Name || l.Name == r.Name && l.Source < r.Source
		})
		sort.Slice(titles, func(i, j int) bool {
			l, r := titles[i], titles[j]
			return l.Name < r.Name || l.Name == r.Name && l.Source < r.Source
		})

		titleIDs := make([]uint, len(wantTitles))
		for i, want := range wantTitles {
			got := titles[i]
			require.Equal(t, want.Name, got.Name)
			require.Equal(t, want.Source, got.Source)
			require.Equal(t, want.DisplayName, got.DisplayName)
			require.Equal(t, want.BundleIdentifier == nil, got.BundleIdentifier == nil)
			if want.BundleIdentifier != nil {
				require.Equal(t, *want.BundleIdentifier, *got.BundleIdentifier)
			}
			titleIDs[i] = got.ID
		}

		sort.Slice(wantApps, func(i, j int) bool {
			l, r := wantApps[i], wantApps[j]
			return l.Name < r.Name || l.Name == r.Name && l.Platform < r.Platform
		})
		require.Len(t, wantApps, len(titleIDs))

		for i, want := range wantApps {
			got, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, &team.ID, titleIDs[i])
			require.NoError(t, err)
			require.Equal(t, want.Name, got.Name)
			require.Equal(t, want.Platform, got.Platform)
			require.Equal(t, want.Version, got.Version)
			require.Equal(t, want.StorageID, got.StorageID)
			require.Equal(t, want.DisplayName, got.DisplayName)
			require.Equal(t, want.SelfService, got.SelfService)
			require.Equal(t, want.BundleIdentifier, got.BundleIdentifier)
			require.ElementsMatch(t, want.Categories, got.Categories)
		}
	}

	// batch set with everything empty
	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, nil)
	require.NoError(t, err)
	apps, err := ds.GetSoftwareInstallers(ctx, team.ID)
	require.NoError(t, err)
	require.Empty(t, apps)
	assertTitlesAndApps(nil, nil)

	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{})
	require.NoError(t, err)
	apps, err = ds.GetSoftwareInstallers(ctx, team.ID)
	require.NoError(t, err)
	require.Empty(t, apps)
	assertTitlesAndApps(nil, nil)

	ipa1 := fleet.UploadSoftwareInstallerPayload{
		TeamID:           &team.ID,
		UserID:           user1.ID,
		Title:            "ipa1",
		Filename:         "ipa1.ipa",
		BundleIdentifier: "com.ipa1",
		StorageID:        "ipa1",
		Extension:        "ipa",
		Version:          "1.0.0",
		SelfService:      true,
		DisplayName:      "Yeehaw 1",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	}
	// the batch-upload handler would've generated both iOS and iPadOS entries
	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID:        ipa1.StorageID,
			Filename:         ipa1.Filename,
			Title:            ipa1.Title,
			Source:           "ios_apps",
			Version:          ipa1.Version,
			UserID:           user1.ID,
			Platform:         "ios",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa1.BundleIdentifier,
			SelfService:      ipa1.SelfService,
			DisplayName:      ipa1.DisplayName,
		},
		{
			StorageID:        ipa1.StorageID,
			Filename:         ipa1.Filename,
			Title:            ipa1.Title,
			Source:           "ipados_apps",
			Version:          ipa1.Version,
			UserID:           user1.ID,
			Platform:         "ipados",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa1.BundleIdentifier,
			SelfService:      ipa1.SelfService,
			DisplayName:      ipa1.DisplayName,
		},
	})
	require.NoError(t, err)

	apps, err = ds.GetSoftwareInstallers(ctx, team.ID)
	require.NoError(t, err)
	require.Len(t, apps, 2)
	require.NotNil(t, apps[0].TeamID)
	require.Equal(t, team.ID, *apps[0].TeamID)
	require.NotNil(t, apps[0].TitleID)
	require.Equal(t, "https://example.com/1", apps[0].URL)

	assertTitlesAndApps([]fleet.SoftwareTitleListResult{
		{Name: ipa1.Title, Source: "ios_apps", BundleIdentifier: ptr.String("com.ipa1"), DisplayName: ipa1.DisplayName},
		{Name: ipa1.Title, Source: "ipados_apps", BundleIdentifier: ptr.String("com.ipa1"), DisplayName: ipa1.DisplayName},
	}, []fleet.SoftwareInstaller{
		{Name: ipa1.Filename, Platform: "ios", Version: ipa1.Version, StorageID: ipa1.StorageID, SelfService: ipa1.SelfService, BundleIdentifier: ipa1.BundleIdentifier, DisplayName: ipa1.DisplayName},
		{Name: ipa1.Filename, Platform: "ipados", Version: ipa1.Version, StorageID: ipa1.StorageID, SelfService: ipa1.SelfService, BundleIdentifier: ipa1.BundleIdentifier, DisplayName: ipa1.DisplayName},
	})

	// add a new installer + ipa1 installer
	ipa2 := fleet.UploadSoftwareInstallerPayload{
		TeamID:           &team.ID,
		UserID:           user1.ID,
		Title:            "ipa2",
		Filename:         "ipa2.ipa",
		BundleIdentifier: "com.ipa2",
		StorageID:        "ipa2",
		Extension:        "ipa",
		Version:          "2.0.0",
		SelfService:      false,
		DisplayName:      "Yeehaw 2",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	}

	// the batch-upload handler would've generated both iOS and iPadOS entries
	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID:        ipa1.StorageID,
			Filename:         ipa1.Filename,
			Title:            ipa1.Title,
			Source:           "ios_apps",
			Version:          ipa1.Version,
			UserID:           user1.ID,
			Platform:         "ios",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa1.BundleIdentifier,
			SelfService:      ipa1.SelfService,
			DisplayName:      ipa1.DisplayName,
		},
		{
			StorageID:        ipa1.StorageID,
			Filename:         ipa1.Filename,
			Title:            ipa1.Title,
			Source:           "ipados_apps",
			Version:          ipa1.Version,
			UserID:           user1.ID,
			Platform:         "ipados",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa1.BundleIdentifier,
			SelfService:      ipa1.SelfService,
			DisplayName:      ipa1.DisplayName,
		},
		{
			StorageID:        ipa2.StorageID,
			Filename:         ipa2.Filename,
			Title:            ipa2.Title,
			Source:           "ios_apps",
			Version:          ipa2.Version,
			UserID:           user1.ID,
			Platform:         "ios",
			URL:              "https://example.com/2",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa2.BundleIdentifier,
			SelfService:      ipa2.SelfService,
			DisplayName:      ipa2.DisplayName,
		},
		{
			StorageID:        ipa2.StorageID,
			Filename:         ipa2.Filename,
			Title:            ipa2.Title,
			Source:           "ipados_apps",
			Version:          ipa2.Version,
			UserID:           user1.ID,
			Platform:         "ipados",
			URL:              "https://example.com/2",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa2.BundleIdentifier,
			SelfService:      ipa2.SelfService,
			DisplayName:      ipa2.DisplayName,
		},
	})
	require.NoError(t, err)

	apps, err = ds.GetSoftwareInstallers(ctx, team.ID)
	require.NoError(t, err)
	sort.Slice(apps, func(i, j int) bool {
		l, r := apps[i], apps[j]
		return l.URL < r.URL
	})
	require.Len(t, apps, 4)
	require.NotNil(t, apps[0].TeamID)
	require.Equal(t, team.ID, *apps[0].TeamID)
	require.NotNil(t, apps[0].TitleID)
	require.Equal(t, "https://example.com/1", apps[0].URL)

	assertTitlesAndApps([]fleet.SoftwareTitleListResult{
		{Name: ipa1.Title, Source: "ios_apps", BundleIdentifier: ptr.String("com.ipa1"), DisplayName: ipa1.DisplayName},
		{Name: ipa1.Title, Source: "ipados_apps", BundleIdentifier: ptr.String("com.ipa1"), DisplayName: ipa1.DisplayName},
		{Name: ipa2.Title, Source: "ios_apps", BundleIdentifier: ptr.String("com.ipa2"), DisplayName: ipa2.DisplayName},
		{Name: ipa2.Title, Source: "ipados_apps", BundleIdentifier: ptr.String("com.ipa2"), DisplayName: ipa2.DisplayName},
	}, []fleet.SoftwareInstaller{
		{Name: ipa1.Filename, Platform: "ios", Version: ipa1.Version, StorageID: ipa1.StorageID, SelfService: ipa1.SelfService, BundleIdentifier: ipa1.BundleIdentifier, DisplayName: ipa1.DisplayName},
		{Name: ipa1.Filename, Platform: "ipados", Version: ipa1.Version, StorageID: ipa1.StorageID, SelfService: ipa1.SelfService, BundleIdentifier: ipa1.BundleIdentifier, DisplayName: ipa1.DisplayName},
		{Name: ipa2.Filename, Platform: "ios", Version: ipa2.Version, StorageID: ipa2.StorageID, SelfService: ipa2.SelfService, BundleIdentifier: ipa2.BundleIdentifier, DisplayName: ipa2.DisplayName},
		{Name: ipa2.Filename, Platform: "ipados", Version: ipa2.Version, StorageID: ipa2.StorageID, SelfService: ipa2.SelfService, BundleIdentifier: ipa2.BundleIdentifier, DisplayName: ipa2.DisplayName},
	})

	// rerun with no change
	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID:        ipa1.StorageID,
			Filename:         ipa1.Filename,
			Title:            ipa1.Title,
			Source:           "ios_apps",
			Version:          ipa1.Version,
			UserID:           user1.ID,
			Platform:         "ios",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa1.BundleIdentifier,
			SelfService:      ipa1.SelfService,
			DisplayName:      ipa1.DisplayName,
		},
		{
			StorageID:        ipa1.StorageID,
			Filename:         ipa1.Filename,
			Title:            ipa1.Title,
			Source:           "ipados_apps",
			Version:          ipa1.Version,
			UserID:           user1.ID,
			Platform:         "ipados",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa1.BundleIdentifier,
			SelfService:      ipa1.SelfService,
			DisplayName:      ipa1.DisplayName,
		},
		{
			StorageID:        ipa2.StorageID,
			Filename:         ipa2.Filename,
			Title:            ipa2.Title,
			Source:           "ios_apps",
			Version:          ipa2.Version,
			UserID:           user1.ID,
			Platform:         "ios",
			URL:              "https://example.com/2",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa2.BundleIdentifier,
			SelfService:      ipa2.SelfService,
			DisplayName:      ipa2.DisplayName,
		},
		{
			StorageID:        ipa2.StorageID,
			Filename:         ipa2.Filename,
			Title:            ipa2.Title,
			Source:           "ipados_apps",
			Version:          ipa2.Version,
			UserID:           user1.ID,
			Platform:         "ipados",
			URL:              "https://example.com/2",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa2.BundleIdentifier,
			SelfService:      ipa2.SelfService,
			DisplayName:      ipa2.DisplayName,
		},
	})
	require.NoError(t, err)

	apps, err = ds.GetSoftwareInstallers(ctx, team.ID)
	require.NoError(t, err)
	require.Len(t, apps, 4)

	assertTitlesAndApps([]fleet.SoftwareTitleListResult{
		{Name: ipa1.Title, Source: "ios_apps", BundleIdentifier: ptr.String("com.ipa1"), DisplayName: ipa1.DisplayName},
		{Name: ipa1.Title, Source: "ipados_apps", BundleIdentifier: ptr.String("com.ipa1"), DisplayName: ipa1.DisplayName},
		{Name: ipa2.Title, Source: "ios_apps", BundleIdentifier: ptr.String("com.ipa2"), DisplayName: ipa2.DisplayName},
		{Name: ipa2.Title, Source: "ipados_apps", BundleIdentifier: ptr.String("com.ipa2"), DisplayName: ipa2.DisplayName},
	}, []fleet.SoftwareInstaller{
		{Name: ipa1.Filename, Platform: "ios", Version: ipa1.Version, StorageID: ipa1.StorageID, SelfService: ipa1.SelfService, BundleIdentifier: ipa1.BundleIdentifier, DisplayName: ipa1.DisplayName},
		{Name: ipa1.Filename, Platform: "ipados", Version: ipa1.Version, StorageID: ipa1.StorageID, SelfService: ipa1.SelfService, BundleIdentifier: ipa1.BundleIdentifier, DisplayName: ipa1.DisplayName},
		{Name: ipa2.Filename, Platform: "ios", Version: ipa2.Version, StorageID: ipa2.StorageID, SelfService: ipa2.SelfService, BundleIdentifier: ipa2.BundleIdentifier, DisplayName: ipa2.DisplayName},
		{Name: ipa2.Filename, Platform: "ipados", Version: ipa2.Version, StorageID: ipa2.StorageID, SelfService: ipa2.SelfService, BundleIdentifier: ipa2.BundleIdentifier, DisplayName: ipa2.DisplayName},
	})

	// change ipa2 self-service and add categories
	ipa2.SelfService = !ipa2.SelfService
	ipa2.Categories = []string{"👬 Communication", "🖥️ Productivity"}
	catIDsByName, err := ds.GetSoftwareCategoryNameToIDMap(ctx, team.ID, ipa2.Categories)
	require.NoError(t, err)
	require.Len(t, catIDsByName, 2)
	ipa2.CategoryIDs = []uint{catIDsByName[ipa2.Categories[0]], catIDsByName[ipa2.Categories[1]]}

	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID:        ipa1.StorageID,
			Filename:         ipa1.Filename,
			Title:            ipa1.Title,
			Source:           "ios_apps",
			Version:          ipa1.Version,
			UserID:           user1.ID,
			Platform:         "ios",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa1.BundleIdentifier,
			SelfService:      ipa1.SelfService,
			DisplayName:      ipa1.DisplayName,
		},
		{
			StorageID:        ipa1.StorageID,
			Filename:         ipa1.Filename,
			Title:            ipa1.Title,
			Source:           "ipados_apps",
			Version:          ipa1.Version,
			UserID:           user1.ID,
			Platform:         "ipados",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa1.BundleIdentifier,
			SelfService:      ipa1.SelfService,
			DisplayName:      ipa1.DisplayName,
		},
		{
			StorageID:        ipa2.StorageID,
			Filename:         ipa2.Filename,
			Title:            ipa2.Title,
			Source:           "ios_apps",
			Version:          ipa2.Version,
			UserID:           user1.ID,
			Platform:         "ios",
			URL:              "https://example.com/2",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa2.BundleIdentifier,
			SelfService:      ipa2.SelfService,
			DisplayName:      ipa2.DisplayName,
			CategoryIDs:      ipa2.CategoryIDs,
		},
		{
			StorageID:        ipa2.StorageID,
			Filename:         ipa2.Filename,
			Title:            ipa2.Title,
			Source:           "ipados_apps",
			Version:          ipa2.Version,
			UserID:           user1.ID,
			Platform:         "ipados",
			URL:              "https://example.com/2",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa2.BundleIdentifier,
			SelfService:      ipa2.SelfService,
			DisplayName:      ipa2.DisplayName,
			CategoryIDs:      ipa2.CategoryIDs,
		},
	})
	require.NoError(t, err)

	apps, err = ds.GetSoftwareInstallers(ctx, team.ID)
	require.NoError(t, err)
	require.Len(t, apps, 4)

	assertTitlesAndApps([]fleet.SoftwareTitleListResult{
		{Name: ipa1.Title, Source: "ios_apps", BundleIdentifier: ptr.String("com.ipa1"), DisplayName: ipa1.DisplayName},
		{Name: ipa1.Title, Source: "ipados_apps", BundleIdentifier: ptr.String("com.ipa1"), DisplayName: ipa1.DisplayName},
		{Name: ipa2.Title, Source: "ios_apps", BundleIdentifier: ptr.String("com.ipa2"), DisplayName: ipa2.DisplayName},
		{Name: ipa2.Title, Source: "ipados_apps", BundleIdentifier: ptr.String("com.ipa2"), DisplayName: ipa2.DisplayName},
	}, []fleet.SoftwareInstaller{
		{Name: ipa1.Filename, Platform: "ios", Version: ipa1.Version, StorageID: ipa1.StorageID, SelfService: ipa1.SelfService, BundleIdentifier: ipa1.BundleIdentifier, DisplayName: ipa1.DisplayName},
		{Name: ipa1.Filename, Platform: "ipados", Version: ipa1.Version, StorageID: ipa1.StorageID, SelfService: ipa1.SelfService, BundleIdentifier: ipa1.BundleIdentifier, DisplayName: ipa1.DisplayName},
		{Name: ipa2.Filename, Platform: "ios", Version: ipa2.Version, StorageID: ipa2.StorageID, SelfService: ipa2.SelfService, BundleIdentifier: ipa2.BundleIdentifier, Categories: ipa2.Categories, DisplayName: ipa2.DisplayName},
		{Name: ipa2.Filename, Platform: "ipados", Version: ipa2.Version, StorageID: ipa2.StorageID, SelfService: ipa2.SelfService, BundleIdentifier: ipa2.BundleIdentifier, Categories: ipa2.Categories, DisplayName: ipa2.DisplayName},
	})

	// remove ipa1
	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID:        ipa2.StorageID,
			Filename:         ipa2.Filename,
			Title:            ipa2.Title,
			Source:           "ios_apps",
			Version:          ipa2.Version,
			UserID:           user1.ID,
			Platform:         "ios",
			URL:              "https://example.com/2",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa2.BundleIdentifier,
			SelfService:      ipa2.SelfService,
			DisplayName:      ipa2.DisplayName,
			CategoryIDs:      ipa2.CategoryIDs,
		},
		{
			StorageID:        ipa2.StorageID,
			Filename:         ipa2.Filename,
			Title:            ipa2.Title,
			Source:           "ipados_apps",
			Version:          ipa2.Version,
			UserID:           user1.ID,
			Platform:         "ipados",
			URL:              "https://example.com/2",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa2.BundleIdentifier,
			SelfService:      ipa2.SelfService,
			DisplayName:      ipa2.DisplayName,
			CategoryIDs:      ipa2.CategoryIDs,
		},
	})
	require.NoError(t, err)

	apps, err = ds.GetSoftwareInstallers(ctx, team.ID)
	require.NoError(t, err)
	require.Len(t, apps, 2)

	var iosInHouseID2, iosTitleID2 uint
	for _, app := range apps {
		require.NotNil(t, app.TitleID)
		meta, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, &team.ID, *app.TitleID)
		require.NoError(t, err)
		if meta.Platform == "ios" {
			iosInHouseID2 = meta.InstallerID
			iosTitleID2 = *app.TitleID
		}
	}

	assertTitlesAndApps([]fleet.SoftwareTitleListResult{
		{Name: ipa2.Title, Source: "ios_apps", BundleIdentifier: ptr.String("com.ipa2"), DisplayName: ipa2.DisplayName},
		{Name: ipa2.Title, Source: "ipados_apps", BundleIdentifier: ptr.String("com.ipa2"), DisplayName: ipa2.DisplayName},
	}, []fleet.SoftwareInstaller{
		{Name: ipa2.Filename, Platform: "ios", Version: ipa2.Version, StorageID: ipa2.StorageID, SelfService: ipa2.SelfService, BundleIdentifier: ipa2.BundleIdentifier, Categories: ipa2.Categories, DisplayName: ipa2.DisplayName},
		{Name: ipa2.Filename, Platform: "ipados", Version: ipa2.Version, StorageID: ipa2.StorageID, SelfService: ipa2.SelfService, BundleIdentifier: ipa2.BundleIdentifier, Categories: ipa2.Categories, DisplayName: ipa2.DisplayName},
	})

	// add pending and completed installs for ipa2
	completedCmd := createInHouseAppInstallRequest(t, ds, host1.ID, iosInHouseID2, iosTitleID2, user1)
	createInHouseAppInstallRequest(t, ds, host2.ID, iosInHouseID2, iosTitleID2, user1)
	createInHouseAppInstallResultVerified(t, ds, host1, completedCmd, "Acknowledged")

	summary, err := ds.GetSummaryHostInHouseAppInstalls(ctx, &team.ID, iosInHouseID2)
	require.NoError(t, err)
	require.Equal(t, fleet.VPPAppStatusSummary{Installed: 1, Pending: 1}, *summary)

	// batch-set without changes, should not affect installs
	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID:        ipa2.StorageID,
			Filename:         ipa2.Filename,
			Title:            ipa2.Title,
			Source:           "ios_apps",
			Version:          ipa2.Version,
			UserID:           user1.ID,
			Platform:         "ios",
			URL:              "https://example.com/2",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa2.BundleIdentifier,
			SelfService:      ipa2.SelfService,
			DisplayName:      ipa2.DisplayName,
			CategoryIDs:      ipa2.CategoryIDs,
		},
		{
			StorageID:        ipa2.StorageID,
			Filename:         ipa2.Filename,
			Title:            ipa2.Title,
			Source:           "ipados_apps",
			Version:          ipa2.Version,
			UserID:           user1.ID,
			Platform:         "ipados",
			URL:              "https://example.com/2",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa2.BundleIdentifier,
			SelfService:      ipa2.SelfService,
			DisplayName:      ipa2.DisplayName,
			CategoryIDs:      ipa2.CategoryIDs,
		},
	})
	require.NoError(t, err)

	apps, err = ds.GetSoftwareInstallers(ctx, team.ID)
	require.NoError(t, err)
	require.Len(t, apps, 2)
	assertTitlesAndApps([]fleet.SoftwareTitleListResult{
		{Name: ipa2.Title, Source: "ios_apps", BundleIdentifier: ptr.String("com.ipa2"), DisplayName: ipa2.DisplayName},
		{Name: ipa2.Title, Source: "ipados_apps", BundleIdentifier: ptr.String("com.ipa2"), DisplayName: ipa2.DisplayName},
	}, []fleet.SoftwareInstaller{
		{Name: ipa2.Filename, Platform: "ios", Version: ipa2.Version, StorageID: ipa2.StorageID, SelfService: ipa2.SelfService, BundleIdentifier: ipa2.BundleIdentifier, Categories: ipa2.Categories, DisplayName: ipa2.DisplayName},
		{Name: ipa2.Filename, Platform: "ipados", Version: ipa2.Version, StorageID: ipa2.StorageID, SelfService: ipa2.SelfService, BundleIdentifier: ipa2.BundleIdentifier, Categories: ipa2.Categories, DisplayName: ipa2.DisplayName},
	})

	summary, err = ds.GetSummaryHostInHouseAppInstalls(ctx, &team.ID, iosInHouseID2)
	require.NoError(t, err)
	require.Equal(t, fleet.VPPAppStatusSummary{Installed: 1, Pending: 1}, *summary)

	ipa2TitleID := apps[0].TitleID
	name, err := ds.getSoftwareTitleDisplayName(ctx, team.ID, *ipa2TitleID)
	require.NoError(t, err)
	require.Equal(t, ipa2.DisplayName, name)

	// remove ipa2 and add ipa1
	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID:        ipa1.StorageID,
			Filename:         ipa1.Filename,
			Title:            ipa1.Title,
			Source:           "ios_apps",
			Version:          ipa1.Version,
			UserID:           user1.ID,
			Platform:         "ios",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa1.BundleIdentifier,
			SelfService:      ipa1.SelfService,
			DisplayName:      ipa1.DisplayName,
		},
		{
			StorageID:        ipa1.StorageID,
			Filename:         ipa1.Filename,
			Title:            ipa1.Title,
			Source:           "ipados_apps",
			Version:          ipa1.Version,
			UserID:           user1.ID,
			Platform:         "ipados",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa1.BundleIdentifier,
			SelfService:      ipa1.SelfService,
			DisplayName:      ipa1.DisplayName,
		},
	})
	require.NoError(t, err)

	apps, err = ds.GetSoftwareInstallers(ctx, team.ID)
	require.NoError(t, err)
	require.Len(t, apps, 2)

	var iosInHouseID1, iosTitleID1 uint
	for _, app := range apps {
		require.NotNil(t, app.TitleID)
		meta, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, &team.ID, *app.TitleID)
		require.NoError(t, err)
		if meta.Platform == "ios" {
			iosInHouseID1 = meta.InstallerID
			iosTitleID1 = *app.TitleID
		}
	}

	assertTitlesAndApps([]fleet.SoftwareTitleListResult{
		{Name: ipa1.Title, Source: "ios_apps", BundleIdentifier: ptr.String("com.ipa1"), DisplayName: ipa1.DisplayName},
		{Name: ipa1.Title, Source: "ipados_apps", BundleIdentifier: ptr.String("com.ipa1"), DisplayName: ipa1.DisplayName},
	}, []fleet.SoftwareInstaller{
		{Name: ipa1.Filename, Platform: "ios", Version: ipa1.Version, StorageID: ipa1.StorageID, SelfService: ipa1.SelfService, BundleIdentifier: ipa1.BundleIdentifier, DisplayName: ipa1.DisplayName},
		{Name: ipa1.Filename, Platform: "ipados", Version: ipa1.Version, StorageID: ipa1.StorageID, SelfService: ipa1.SelfService, BundleIdentifier: ipa1.BundleIdentifier, DisplayName: ipa1.DisplayName},
	})

	// stats don't report anything about ipa2 anymore
	summary, err = ds.GetSummaryHostInHouseAppInstalls(ctx, &team.ID, iosInHouseID2)
	require.NoError(t, err)
	require.Equal(t, fleet.VPPAppStatusSummary{Installed: 0, Pending: 0}, *summary)

	pendingHost1, _, err := ds.ListHostUpcomingActivities(ctx, host1.ID, fleet.ListOptions{PerPage: 10})
	require.NoError(t, err)
	require.Empty(t, pendingHost1)
	pendingHost2, _, err := ds.ListHostUpcomingActivities(ctx, host2.ID, fleet.ListOptions{PerPage: 10})
	require.NoError(t, err)
	require.Empty(t, pendingHost2)

	// display names for ipa2 are removed
	_, err = ds.getSoftwareTitleDisplayName(ctx, team.ID, *ipa2TitleID)
	require.ErrorContains(t, err, "not found")

	// add pending and completed installs for ipa1
	completedCmd = createInHouseAppInstallRequest(t, ds, host1.ID, iosInHouseID1, iosTitleID1, user1)
	createInHouseAppInstallRequest(t, ds, host2.ID, iosInHouseID1, iosTitleID1, user1)
	createInHouseAppInstallResultVerified(t, ds, host1, completedCmd, "Acknowledged")

	summary, err = ds.GetSummaryHostInHouseAppInstalls(ctx, &team.ID, iosInHouseID1)
	require.NoError(t, err)
	require.Equal(t, fleet.VPPAppStatusSummary{Installed: 1, Pending: 1}, *summary)

	// update the storage ID of ipa1 (so it is a different installer binary)
	ipa1.StorageID = "ipa1-new"
	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID:        ipa1.StorageID,
			Filename:         ipa1.Filename,
			Title:            ipa1.Title,
			Source:           "ios_apps",
			Version:          ipa1.Version,
			UserID:           user1.ID,
			Platform:         "ios",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa1.BundleIdentifier,
			SelfService:      ipa1.SelfService,
		},
		{
			StorageID:        ipa1.StorageID,
			Filename:         ipa1.Filename,
			Title:            ipa1.Title,
			Source:           "ipados_apps",
			Version:          ipa1.Version,
			UserID:           user1.ID,
			Platform:         "ipados",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: ipa1.BundleIdentifier,
			SelfService:      ipa1.SelfService,
		},
	})
	require.NoError(t, err)

	apps, err = ds.GetSoftwareInstallers(ctx, team.ID)
	require.NoError(t, err)
	require.Len(t, apps, 2)

	assertTitlesAndApps([]fleet.SoftwareTitleListResult{
		{Name: ipa1.Title, Source: "ios_apps", BundleIdentifier: ptr.String("com.ipa1")},
		{Name: ipa1.Title, Source: "ipados_apps", BundleIdentifier: ptr.String("com.ipa1")},
	}, []fleet.SoftwareInstaller{
		{Name: ipa1.Filename, Platform: "ios", Version: ipa1.Version, StorageID: ipa1.StorageID, SelfService: ipa1.SelfService, BundleIdentifier: ipa1.BundleIdentifier},
		{Name: ipa1.Filename, Platform: "ipados", Version: ipa1.Version, StorageID: ipa1.StorageID, SelfService: ipa1.SelfService, BundleIdentifier: ipa1.BundleIdentifier},
	})

	// stats don't report anything about ipa1 anymore (as if it was deleted)
	summary, err = ds.GetSummaryHostInHouseAppInstalls(ctx, &team.ID, iosInHouseID1)
	require.NoError(t, err)
	require.Equal(t, fleet.VPPAppStatusSummary{Installed: 0, Pending: 0}, *summary)

	pendingHost1, _, err = ds.ListHostUpcomingActivities(ctx, host1.ID, fleet.ListOptions{PerPage: 10})
	require.NoError(t, err)
	require.Empty(t, pendingHost1)
	pendingHost2, _, err = ds.ListHostUpcomingActivities(ctx, host2.ID, fleet.ListOptions{PerPage: 10})
	require.NoError(t, err)
	require.Empty(t, pendingHost2)

	// batch-set ipa1 with a new filename in the team and in unassigned, the existing in-house app
	// of each title should be updated instead of a second one being added
	for _, batchTeamID := range []*uint{&team.ID, nil} {
		var globalOrTeamID uint
		if batchTeamID != nil {
			globalOrTeamID = *batchTeamID
		}
		ipa1Payloads := func(filename string) []*fleet.UploadSoftwareInstallerPayload {
			return []*fleet.UploadSoftwareInstallerPayload{
				{
					StorageID:        ipa1.StorageID,
					Filename:         filename,
					Title:            ipa1.Title,
					Source:           "ios_apps",
					Version:          ipa1.Version,
					UserID:           user1.ID,
					Platform:         "ios",
					URL:              "https://example.com/1",
					ValidatedLabels:  &fleet.LabelIdentsWithScope{},
					BundleIdentifier: ipa1.BundleIdentifier,
					SelfService:      ipa1.SelfService,
				},
				{
					StorageID:        ipa1.StorageID,
					Filename:         filename,
					Title:            ipa1.Title,
					Source:           "ipados_apps",
					Version:          ipa1.Version,
					UserID:           user1.ID,
					Platform:         "ipados",
					URL:              "https://example.com/1",
					ValidatedLabels:  &fleet.LabelIdentsWithScope{},
					BundleIdentifier: ipa1.BundleIdentifier,
					SelfService:      ipa1.SelfService,
				},
			}
		}

		err = ds.BatchSetInHouseAppsInstallers(ctx, batchTeamID, ipa1Payloads(ipa1.Filename))
		require.NoError(t, err)
		appsBeforeRename, err := ds.GetSoftwareInstallers(ctx, globalOrTeamID)
		require.NoError(t, err)
		require.Len(t, appsBeforeRename, 2)
		iosTitleID := *appsBeforeRename[0].TitleID
		ipadosTitleID := *appsBeforeRename[1].TitleID
		iosAppBeforeRename, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, batchTeamID, iosTitleID)
		require.NoError(t, err)
		ipadosAppBeforeRename, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, batchTeamID, ipadosTitleID)
		require.NoError(t, err)

		err = ds.BatchSetInHouseAppsInstallers(ctx, batchTeamID, ipa1Payloads("ipa1-renamed.ipa"))
		require.NoError(t, err)
		appsAfterRename, err := ds.GetSoftwareInstallers(ctx, globalOrTeamID)
		require.NoError(t, err)
		require.Len(t, appsAfterRename, 2)
		iosAppAfterRename, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, batchTeamID, iosTitleID)
		require.NoError(t, err)
		ipadosAppAfterRename, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, batchTeamID, ipadosTitleID)
		require.NoError(t, err)

		require.Equal(t, iosAppBeforeRename.InstallerID, iosAppAfterRename.InstallerID)
		require.Equal(t, "ipa1-renamed.ipa", iosAppAfterRename.Name)
		require.Equal(t, ipadosAppBeforeRename.InstallerID, ipadosAppAfterRename.InstallerID)
		require.Equal(t, "ipa1-renamed.ipa", ipadosAppAfterRename.Name)
	}

	// remove everything
	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{})
	require.NoError(t, err)
	apps, err = ds.GetSoftwareInstallers(ctx, team.ID)
	require.NoError(t, err)
	require.Empty(t, apps)
	assertTitlesAndApps(nil, nil)
}

func testBatchSetInHouseInstallersScopedViaLabels(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// create a host to have a pending install request
	host := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now(), test.WithPlatform("ios"))
	nanoEnroll(t, ds, host, false)

	// create a couple teams and a user
	tm1, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "1"})
	require.NoError(t, err)
	tm2, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "2"})
	require.NoError(t, err)
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// create some installer payloads to be used by test cases
	installers := make([]*fleet.UploadSoftwareInstallerPayload, 3)
	for i := range installers {
		installers[i] = &fleet.UploadSoftwareInstallerPayload{
			UserID:           user.ID,
			Title:            "ipa" + fmt.Sprint(i),
			Filename:         fmt.Sprintf("ipa%d.ipa", i),
			BundleIdentifier: "com.ipa" + fmt.Sprint(i),
			StorageID:        "ipa" + fmt.Sprint(i),
			Extension:        "ipa",
			Version:          "1.0.0",
			URL:              "https://example.com/" + fmt.Sprint(i),
			Source:           "ios_apps",
			Platform:         "ios",
		}
	}

	// create some labels to be used by test cases
	labels := make([]*fleet.Label, 4)
	for i := range labels {
		lbl, err := ds.NewLabel(ctx, &fleet.Label{Name: "label" + fmt.Sprint(i)})
		require.NoError(t, err)
		labels[i] = lbl
	}

	type testPayload struct {
		Installer           *fleet.UploadSoftwareInstallerPayload
		Labels              []*fleet.Label
		Exclude             bool
		ShouldCancelPending *bool // nil if the installer is new (could not have pending), otherwise true/false if it was edited
	}

	// test scenarios - note that subtests must NOT be used as the sequence of
	// tests matters - they cannot be run in isolation.
	cases := []struct {
		desc    string
		team    *fleet.Team
		payload []testPayload
	}{
		{
			desc:    "empty payload",
			payload: nil,
		},
		{
			desc: "no team, installer0, no label",
			payload: []testPayload{
				{Installer: installers[0]},
			},
		},
		{
			desc: "team 1, installer0, include label0",
			team: tm1,
			payload: []testPayload{
				{Installer: installers[0], Labels: []*fleet.Label{labels[0]}},
			},
		},
		{
			desc: "no team, installer0 no change, add installer1 with exclude label1",
			payload: []testPayload{
				{Installer: installers[0], ShouldCancelPending: ptr.Bool(false)},
				{Installer: installers[1], Labels: []*fleet.Label{labels[1]}, Exclude: true},
			},
		},
		{
			desc: "no team, installer0 no change, installer1 change to include label1",
			payload: []testPayload{
				{Installer: installers[0], ShouldCancelPending: ptr.Bool(false)},
				{Installer: installers[1], Labels: []*fleet.Label{labels[1]}, Exclude: false, ShouldCancelPending: ptr.Bool(true)},
			},
		},
		{
			desc: "team 1, installer0, include label0 and add label1",
			team: tm1,
			payload: []testPayload{
				{Installer: installers[0], Labels: []*fleet.Label{labels[0], labels[1]}, ShouldCancelPending: ptr.Bool(true)},
			},
		},
		{
			desc: "team 1, installer0, remove label0 and keep label1",
			team: tm1,
			payload: []testPayload{
				{Installer: installers[0], Labels: []*fleet.Label{labels[1]}, ShouldCancelPending: ptr.Bool(true)},
			},
		},
		{
			desc: "team 1, installer0, switch to label0 and label2",
			team: tm1,
			payload: []testPayload{
				{Installer: installers[0], Labels: []*fleet.Label{labels[0], labels[2]}, ShouldCancelPending: ptr.Bool(true)},
			},
		},
		{
			desc: "team 2, 3 installers, mix of labels",
			team: tm2,
			payload: []testPayload{
				{Installer: installers[0], Labels: []*fleet.Label{labels[0]}, Exclude: false},
				{Installer: installers[1], Labels: []*fleet.Label{labels[0], labels[1], labels[2]}, Exclude: true},
				{Installer: installers[2], Labels: []*fleet.Label{labels[1], labels[2]}, Exclude: false},
			},
		},
		{
			desc: "team 1, installer0 no change and add installer2",
			team: tm1,
			payload: []testPayload{
				{Installer: installers[0], Labels: []*fleet.Label{labels[0], labels[2]}, ShouldCancelPending: ptr.Bool(false)},
				{Installer: installers[2]},
			},
		},
		{
			desc: "team 1, installer0 switch to labels 1 and 3, installer2 no change",
			team: tm1,
			payload: []testPayload{
				{Installer: installers[0], Labels: []*fleet.Label{labels[1], labels[3]}, ShouldCancelPending: ptr.Bool(true)},
				{Installer: installers[2], ShouldCancelPending: ptr.Bool(false)},
			},
		},
		{
			desc: "team 2, remove installer0, labels of install1 and no change installer2",
			team: tm2,
			payload: []testPayload{
				{Installer: installers[1], ShouldCancelPending: ptr.Bool(true)},
				{Installer: installers[2], Labels: []*fleet.Label{labels[1], labels[2]}, Exclude: false, ShouldCancelPending: ptr.Bool(false)},
			},
		},
		{
			desc:    "no team, remove all",
			payload: []testPayload{},
		},
	}
	for _, c := range cases {
		t.Log("Running test case ", c.desc)

		var teamID *uint
		var globalOrTeamID uint
		if c.team != nil {
			teamID = &c.team.ID
			globalOrTeamID = c.team.ID
		}

		// cleanup any existing install requests for the host
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx, `DELETE FROM upcoming_activities WHERE host_id = ?`, host.ID); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `DELETE FROM host_in_house_software_installs WHERE host_id = ?`, host.ID)
			return err
		})

		installerIDs := make([]uint, len(c.payload))
		if len(c.payload) > 0 {
			// create pending install requests for each updated installer, to see if
			// it cancels it or not as expected.
			err := ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(teamID, []uint{host.ID}))
			require.NoError(t, err)
			for i, payload := range c.payload {
				if payload.ShouldCancelPending != nil {
					// the installer must exist
					var ihaID, titleID uint
					ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
						err := sqlx.GetContext(ctx, q, &titleID, `SELECT id FROM software_titles WHERE name = ? AND source = ? AND extension_for = ''`,
							payload.Installer.Title, payload.Installer.Source)
						if err != nil {
							return err
						}
						err = sqlx.GetContext(ctx, q, &ihaID, `SELECT id FROM in_house_apps WHERE global_or_team_id = ?
							AND title_id = ?`, globalOrTeamID, titleID)
						return err
					})
					createInHouseAppInstallRequest(t, ds, host.ID, ihaID, titleID, user)
					installerIDs[i] = ihaID
				}
			}
		}

		// create the payload by copying the test one, so that the original installers
		// structs are not modified
		payload := make([]*fleet.UploadSoftwareInstallerPayload, len(c.payload))
		for i, p := range c.payload {
			installer := *p.Installer
			installer.ValidatedLabels = &fleet.LabelIdentsWithScope{LabelScope: fleet.LabelScopeIncludeAny}
			if p.Exclude {
				installer.ValidatedLabels.LabelScope = fleet.LabelScopeExcludeAny
			}
			byName := make(map[string]fleet.LabelIdent, len(p.Labels))
			for _, lbl := range p.Labels {
				byName[lbl.Name] = fleet.LabelIdent{LabelName: lbl.Name, LabelID: lbl.ID}
			}
			installer.ValidatedLabels.ByName = byName
			payload[i] = &installer
		}

		err = ds.BatchSetInHouseAppsInstallers(ctx, teamID, payload)
		require.NoError(t, err)
		installers, err := ds.GetSoftwareInstallers(ctx, globalOrTeamID)
		require.NoError(t, err)
		require.Len(t, installers, len(c.payload))

		// get the metadata for each installer to assert the batch did set the
		// expected ones.
		installersByFilename := make(map[string]*fleet.SoftwareInstaller, len(installers))
		for _, ins := range installers {
			meta, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, teamID, *ins.TitleID)
			require.NoError(t, err)
			installersByFilename[meta.Name] = meta
		}

		// validate that the inserted software is as expected
		for i, payload := range c.payload {
			meta, ok := installersByFilename[payload.Installer.Filename]
			require.True(t, ok, "installer %s was not created", payload.Installer.Filename)
			require.Equal(t, meta.SoftwareTitle, payload.Installer.Title)

			wantLabelIDs := make([]uint, len(payload.Labels))
			for j, lbl := range payload.Labels {
				wantLabelIDs[j] = lbl.ID
			}
			if payload.Exclude {
				require.Empty(t, meta.LabelsIncludeAny)
				gotLabelIDs := make([]uint, len(meta.LabelsExcludeAny))
				for i, lbl := range meta.LabelsExcludeAny {
					gotLabelIDs[i] = lbl.LabelID
				}
				require.ElementsMatch(t, wantLabelIDs, gotLabelIDs)
			} else {
				require.Empty(t, meta.LabelsExcludeAny)
				gotLabelIDs := make([]uint, len(meta.LabelsIncludeAny))
				for j, lbl := range meta.LabelsIncludeAny {
					gotLabelIDs[j] = lbl.LabelID
				}
				require.ElementsMatch(t, wantLabelIDs, gotLabelIDs)
			}

			// check if it deleted pending installs or not
			if payload.ShouldCancelPending != nil {
				var exists bool
				ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					err := sqlx.GetContext(ctx, q, &exists, `SELECT 1
						FROM upcoming_activities ua
						INNER JOIN in_house_app_upcoming_activities ihua
							ON ua.id = ihua.upcoming_activity_id AND ua.activity_type = 'in_house_app_install'
						WHERE ua.host_id = ? AND ihua.in_house_app_id = ?`, host.ID, installerIDs[i])
					if err == sql.ErrNoRows {
						err = nil
					}
					return err
				})
				if *payload.ShouldCancelPending {
					require.False(t, exists, "pending install for installer %s was not cancelled but it should have been", payload.Installer.Filename)
				} else {
					require.True(t, exists, "pending install for installer %s was cancelled but it should not have been", payload.Installer.Filename)
				}
			}
		}
	}
}

func testEditDeleteInHouseInstallersActivateNextActivity(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// create a label
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "A"})
	require.NoError(t, err)

	// create a few installers
	err = ds.BatchSetInHouseAppsInstallers(ctx, nil, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID:        "ipa0",
			Filename:         "ipa0.ipa",
			Title:            "ipa0",
			Source:           "ios_apps",
			Version:          "1.0.0",
			UserID:           user.ID,
			Platform:         "ios",
			URL:              "https://example.com/0",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: "com.ipa0",
			SelfService:      false,
		},
		{
			StorageID:        "ipa1",
			Filename:         "ipa1.ipa",
			Title:            "ipa1",
			Source:           "ios_apps",
			Version:          "1.0.0",
			UserID:           user.ID,
			Platform:         "ios",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: "com.ipa1",
			SelfService:      false,
		},
	})
	require.NoError(t, err)

	installers, err := ds.GetSoftwareInstallers(ctx, 0)
	require.NoError(t, err)
	require.Len(t, installers, 2)
	sort.Slice(installers, func(i, j int) bool {
		return installers[i].URL < installers[j].URL
	})
	ipa0, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, nil, *installers[0].TitleID)
	require.NoError(t, err)
	ipa1, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, nil, *installers[1].TitleID)
	require.NoError(t, err)

	// create a few hosts
	host1 := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now(), test.WithPlatform("ios"))
	host2 := test.NewHost(t, ds, "host2", "2", "host2key", "host2uuid", time.Now(), test.WithPlatform("ios"))
	host3 := test.NewHost(t, ds, "host3", "3", "host3key", "host3uuid", time.Now(), test.WithPlatform("ios"))
	nanoEnroll(t, ds, host1, false)
	nanoEnroll(t, ds, host2, false)
	nanoEnroll(t, ds, host3, false)

	// enqueue software installs on each host
	host1Ipa0 := createInHouseAppInstallRequest(t, ds, host1.ID, ipa0.InstallerID, *installers[0].TitleID, user)
	host1Ipa1 := createInHouseAppInstallRequest(t, ds, host1.ID, ipa1.InstallerID, *installers[1].TitleID, user)
	// add a script exec as last activity for host1
	host1Script, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{
		HostID: host1.ID, ScriptContents: "echo", UserID: &user.ID, SyncRequest: true,
	})
	require.NoError(t, err)
	host2Ipa0 := createInHouseAppInstallRequest(t, ds, host2.ID, ipa0.InstallerID, *installers[0].TitleID, user)
	host2Ipa1 := createInHouseAppInstallRequest(t, ds, host2.ID, ipa1.InstallerID, *installers[1].TitleID, user)
	// add a script exec as first activity for host3
	host3Script, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{
		HostID: host3.ID, ScriptContents: "echo", UserID: &user.ID, SyncRequest: true,
	})
	require.NoError(t, err)
	host3Ipa1 := createInHouseAppInstallRequest(t, ds, host3.ID, ipa1.InstallerID, *installers[1].TitleID, user)

	checkUpcomingActivities(t, ds, host1, host1Ipa0, host1Ipa1, host1Script.ExecutionID)
	checkUpcomingActivities(t, ds, host2, host2Ipa0, host2Ipa1)
	checkUpcomingActivities(t, ds, host3, host3Script.ExecutionID, host3Ipa1)

	// update installer ipa0 metadata (label condition)
	err = ds.BatchSetInHouseAppsInstallers(ctx, nil, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID: "ipa0",
			Filename:  "ipa0.ipa",
			Title:     "ipa0",
			Source:    "ios_apps",
			Version:   "1.0.0",
			UserID:    user.ID,
			Platform:  "ios",
			URL:       "https://example.com/0",
			ValidatedLabels: &fleet.LabelIdentsWithScope{
				LabelScope: fleet.LabelScopeIncludeAny,
				ByName:     map[string]fleet.LabelIdent{label.Name: {LabelID: label.ID, LabelName: label.Name}},
			},
			BundleIdentifier: "com.ipa0",
			SelfService:      false,
		},
		{
			StorageID:        "ipa1",
			Filename:         "ipa1.ipa",
			Title:            "ipa1",
			Source:           "ios_apps",
			Version:          "1.0.0",
			UserID:           user.ID,
			Platform:         "ios",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: "com.ipa1",
			SelfService:      false,
		},
	})
	require.NoError(t, err)

	// installer ipa0 activities were deleted, next activity was activated
	checkUpcomingActivities(t, ds, host1, host1Ipa1, host1Script.ExecutionID)
	checkUpcomingActivities(t, ds, host2, host2Ipa1)
	checkUpcomingActivities(t, ds, host3, host3Script.ExecutionID, host3Ipa1)

	// delete ipa1
	err = ds.BatchSetInHouseAppsInstallers(ctx, nil, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID: "ipa0",
			Filename:  "ipa0.ipa",
			Title:     "ipa0",
			Source:    "ios_apps",
			Version:   "1.0.0",
			UserID:    user.ID,
			Platform:  "ios",
			URL:       "https://example.com/0",
			ValidatedLabels: &fleet.LabelIdentsWithScope{
				LabelScope: fleet.LabelScopeIncludeAny,
				ByName:     map[string]fleet.LabelIdent{label.Name: {LabelID: label.ID, LabelName: label.Name}},
			},
			BundleIdentifier: "com.ipa0",
			SelfService:      false,
		},
	})
	require.NoError(t, err)

	// installer ipa1 activities were deleted, next activity was activated for host1 and host2
	checkUpcomingActivities(t, ds, host1, host1Script.ExecutionID)
	checkUpcomingActivities(t, ds, host2)
	checkUpcomingActivities(t, ds, host3, host3Script.ExecutionID)
}

func testSoftwareTitleDisplayNameInHouse(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	payload := fleet.UploadSoftwareInstallerPayload{
		UserID:           user1.ID,
		Title:            "foo",
		BundleIdentifier: "com.foo",
		Filename:         "foo.ipa",
		StorageID:        "testingtesting123",
		Platform:         "ios",
		Extension:        "ipa",
		Version:          "1.2.3",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	}
	installerID, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payload)
	require.NoError(t, err)

	err = ds.SaveInHouseAppUpdates(ctx, &fleet.UpdateSoftwareInstallerPayload{
		TitleID:     titleID,
		InstallerID: installerID,
		Filename:    "new_foo_file.ipa",
		StorageID:   "new_storage_id",
		Version:     "2.0.0",
		SelfService: ptr.Bool(true),
		DisplayName: ptr.String("super foo"),
	})
	require.NoError(t, err)

	// Delete in-house app, display name should be deleted
	require.NoError(t, ds.DeleteInHouseApp(ctx, installerID))
	_, err = ds.getSoftwareTitleDisplayName(ctx, 0, titleID)
	require.ErrorContains(t, err, "not found")

	// Delete ipadOS installer
	var ipadID uint
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &ipadID, `SELECT id FROM in_house_apps LIMIT 1`))
	require.NoError(t, ds.DeleteInHouseApp(ctx, ipadID))

	// Add ipa, regular installer, vpp with names
	installerID, titleID, err = ds.MatchOrCreateSoftwareInstaller(ctx, &payload)
	require.NoError(t, err)
	err = ds.SaveInHouseAppUpdates(ctx, &fleet.UpdateSoftwareInstallerPayload{
		TitleID:     titleID,
		InstallerID: installerID,
		Filename:    "foo.ipa",
		Version:     "1.0.0",
		DisplayName: ptr.String("super foo"),
	})
	require.NoError(t, err)

	payloadPkg := fleet.UploadSoftwareInstallerPayload{
		UserID:           user1.ID,
		Title:            "bar",
		Filename:         "bar.pkg",
		InstallScript:    "echo install",
		BundleIdentifier: "com.bar",
		Version:          "1.2.3",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	}
	_, pkgTitleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payloadPkg)
	require.NoError(t, err)

	err = ds.SaveInstallerUpdates(ctx, &fleet.UpdateSoftwareInstallerPayload{
		DisplayName:       ptr.String("update1"),
		TitleID:           pkgTitleID,
		InstallerFile:     &fleet.TempFileReader{},
		InstallScript:     new(string),
		PreInstallQuery:   new(string),
		PostInstallScript: new(string),
		SelfService:       ptr.Bool(false),
		UninstallScript:   new(string),
	})
	require.NoError(t, err)

	test.CreateInsertGlobalVPPToken(t, ds)
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		VPPAppTeam:       fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_1", Platform: "darwin"}, DisplayName: ptr.String("VPP 1")},
		Name:             "vpp1",
		BundleIdentifier: "com.app.vpp1",
	}, nil, nil)
	require.NoError(t, err)

	getAllDisplayNames := func() []string {
		var names []string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			err := sqlx.SelectContext(ctx, q, &names, `SELECT display_name FROM software_title_display_names`)
			require.NoError(t, err)
			return nil
		})
		return names
	}

	names := getAllDisplayNames()
	require.Len(t, names, 3)

	// Batch set in-house apps, previous names should be deleted
	err = ds.BatchSetInHouseAppsInstallers(ctx, ptr.Uint(0), []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID:        "ipa1storageid",
			Filename:         "ipa1.ipa",
			Title:            "App Name",
			Source:           "ios_apps",
			Version:          "1.0.0",
			UserID:           user1.ID,
			Platform:         "ios",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: "com.ipa1",
			SelfService:      true,
			DisplayName:      "Yeehaw",
		},
		{
			StorageID:        "ipa1storageid",
			Filename:         "ipa1.ipa",
			Title:            "App Name",
			Source:           "ipados_apps",
			Version:          "1.0.0",
			UserID:           user1.ID,
			Platform:         "ipados",
			URL:              "https://example.com/1",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: "com.ipa1",
			SelfService:      true,
			DisplayName:      "Yeehaw",
		},
	})
	require.NoError(t, err)

	names = getAllDisplayNames()
	require.Len(t, names, 4)                   // installer and vpp display names aren't deleted
	require.NotContains(t, names, "super foo") // previous in-house display names are deleted

	// Delete all in-house apps
	err = ds.BatchSetInHouseAppsInstallers(ctx, ptr.Uint(0), []*fleet.UploadSoftwareInstallerPayload{})
	require.NoError(t, err)
	names = getAllDisplayNames()
	require.Len(t, names, 2)
}

func testInHouseAppsCancelledOnUnenroll(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.CreateInsertGlobalVPPToken(t, ds)
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// create an mdm enrolled host
	iosHost, err := ds.NewHost(testCtx(), &fleet.Host{
		Hostname:       "host1",
		UUID:           "host1uuid",
		HardwareSerial: "host1serial",
		NodeKey:        ptr.String("host1key"),
		Platform:       string(fleet.IOSPlatform),
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, iosHost, false)

	hosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 1)

	vppApp, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.IOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)

	payload := fleet.UploadSoftwareInstallerPayload{
		UserID:           user.ID,
		BundleIdentifier: "com.foo",
		Filename:         "foo.ipa",
		StorageID:        "id1234",
		Extension:        "ipa",
		SelfService:      false,
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	}

	payload2 := payload
	payload2.BundleIdentifier = "com.bar"
	payload2.Filename = "bar.ipa"
	payload2.StorageID = "id5678"

	inHouseAppID, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payload)
	require.NoError(t, err)
	inHouseAppID2, titleID2, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payload2)
	require.NoError(t, err)

	ipaCmd := createInHouseAppInstallRequest(t, ds, iosHost.ID, inHouseAppID, titleID, user)
	ipaCmd2 := createInHouseAppInstallRequest(t, ds, iosHost.ID, inHouseAppID2, titleID2, user)
	vppCmd := createVPPAppInstallRequest(t, ds, iosHost, vppApp.AdamID, user)

	// there should be 3 upcoming activities and 1 pending install
	checkUpcomingActivities(t, ds, iosHost, ipaCmd, ipaCmd2, vppCmd)
	summary, err := ds.GetSummaryHostInHouseAppInstalls(ctx, ptr.Uint(0), inHouseAppID)
	require.NoError(t, err)
	require.Equal(t, fleet.VPPAppStatusSummary{Installed: 0, Pending: 1, Failed: 0}, *summary)

	// Create activity service for checking past activities
	activitySvc := NewTestActivityService(t, ds)

	// no past activities yet
	acts, _, err := activitySvc.ListHostPastActivities(ctx, fmt.Sprint(iosHost.ID), activity_api.ListOptions{})
	require.NoError(t, err)
	require.Len(t, acts, 0)

	// turn off MDM for the host
	users, activitiesToCreate, err := ds.MDMTurnOff(ctx, iosHost.UUID)
	require.NoError(t, err)
	for i, act := range activitiesToCreate {
		// caller's responsibility to create new activities
		var apiUser *activity_api.User
		if users[i] != nil {
			apiUser = &activity_api.User{ID: users[i].ID, Name: users[i].Name, Email: users[i].Email}
		}
		require.NoError(t, activitySvc.NewActivity(ctx, apiUser, act))
	}

	// fleet needs to receive some command result at some
	// point for it to show up in the install summary
	createInHouseAppInstallResult(t, ds, iosHost, ipaCmd, "Acknowledged")

	// past activity for the failed install (ordered by created_at DESC - newest first)
	acts, _, err = activitySvc.ListHostPastActivities(ctx, fmt.Sprint(iosHost.ID), activity_api.ListOptions{})
	require.NoError(t, err)
	require.Len(t, acts, 2)
	// newest: created by createInHouseAppInstallResult with nil user
	require.Nil(t, acts[0].ActorID)
	require.Equal(t, acts[0].Type, fleet.ActivityInstalledAppStoreApp{}.ActivityName())
	// older: created by MDMTurnOff with user
	require.NotNil(t, acts[1].ActorID)
	require.Equal(t, *acts[1].ActorID, user.ID)
	require.Equal(t, acts[1].Type, fleet.ActivityTypeInstalledSoftware{}.ActivityName())

	// there should be no upcoming activities and 1 failed install
	checkUpcomingActivities(t, ds, iosHost)
	summary, err = ds.GetSummaryHostInHouseAppInstalls(ctx, ptr.Uint(0), inHouseAppID)
	require.NoError(t, err)
	require.Equal(t, fleet.VPPAppStatusSummary{Installed: 0, Pending: 0, Failed: 1}, *summary)
}

func testGetUnverifiedInHouseAppInstallsForHost(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	iosHost, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "host1",
		UUID:           "host1uuid",
		HardwareSerial: "host1serial",
		NodeKey:        new("host1key"),
		Platform:       string(fleet.IOSPlatform),
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, iosHost, false)

	inHouseAppID, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		UserID:           user.ID,
		BundleIdentifier: "com.foo",
		Filename:         "foo.ipa",
		StorageID:        "id1234",
		Extension:        "ipa",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	cmdUUID := createInHouseAppInstallRequest(t, ds, iosHost.ID, inHouseAppID, titleID, user)
	createInHouseAppInstallResult(t, ds, iosHost, cmdUUID, "Acknowledged")

	// an acknowledged install that is not verified yet should be returned
	unverified, err := ds.GetUnverifiedInHouseAppInstallsForHost(ctx, iosHost.UUID)
	require.NoError(t, err)
	require.Len(t, unverified, 1)
	require.Equal(t, cmdUUID, unverified[0].InstallCommandUUID)

	// cancel the install, it should no longer be returned
	ExecAdhocSQL(t, ds, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, `UPDATE host_in_house_software_installs SET canceled = 1 WHERE command_uuid = ?`, cmdUUID)
		return err
	})
	unverified, err = ds.GetUnverifiedInHouseAppInstallsForHost(ctx, iosHost.UUID)
	require.NoError(t, err)
	require.Empty(t, unverified)
}

// setupTestInHouseApp inserts both iOS and iPadOS rows for the given filename
// (insertInHouseApp creates them as a pair) and returns both IDs.
func setupTestInHouseApp(t *testing.T, ds *Datastore, filename string) (iosID, ipadID uint) {
	iosID, _, err := ds.insertInHouseApp(testCtx(), &fleet.InHouseAppPayload{
		Title:           filename,
		Filename:        filename,
		BundleID:        "com.example." + filename,
		StorageID:       uuid.NewString(),
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	err = sqlx.GetContext(testCtx(), ds.reader(testCtx()), &ipadID,
		`SELECT id FROM in_house_apps WHERE filename = ? AND platform = 'ipados'`, filename)
	require.NoError(t, err)
	return iosID, ipadID
}

func testInHouseAppConfigCRUDFlow(t *testing.T, ds *Datastore) {
	ctx := testCtx()
	iosID, ipadID := setupTestInHouseApp(t, ds, "test.ipa")

	// NotFound on empty table.
	_, err := ds.GetInHouseAppConfiguration(ctx, iosID)
	require.ErrorContains(t, err, "not found")

	// Insert: one row per in_house_app_id (parent already pins team and platform).
	iosCfg := []byte(testIOSPlist)
	ipadCfg := []byte(`<dict><key>p</key><string>ipados</string></dict>`)
	require.NoError(t, ds.updateInHouseAppConfigurationTx(ctx, ds.writer(ctx), iosID, iosCfg))
	require.NoError(t, ds.updateInHouseAppConfigurationTx(ctx, ds.writer(ctx), ipadID, ipadCfg))

	// Get: byte-for-byte round-trip.
	gotIOS, err := ds.GetInHouseAppConfiguration(ctx, iosID)
	require.NoError(t, err)
	require.Equal(t, iosCfg, gotIOS)
	gotIPad, err := ds.GetInHouseAppConfiguration(ctx, ipadID)
	require.NoError(t, err)
	require.Equal(t, ipadCfg, gotIPad)

	// Update: upsert overwrites.
	updated := []byte(`<dict><key>v</key><integer>2</integer></dict>`)
	require.NoError(t, ds.updateInHouseAppConfigurationTx(ctx, ds.writer(ctx), iosID, updated))
	gotIOS, err = ds.GetInHouseAppConfiguration(ctx, iosID)
	require.NoError(t, err)
	require.Equal(t, updated, gotIOS)

	// Cascade: dropping the parent in_house_apps row removes the config row.
	require.NoError(t, ds.DeleteInHouseApp(ctx, ipadID))
	_, err = ds.GetInHouseAppConfiguration(ctx, ipadID)
	require.ErrorContains(t, err, "not found")
}

func testInHouseAppConfigSiblingRows(t *testing.T, ds *Datastore) {
	ctx := testCtx()

	// Upload an .ipa with a configuration. insertInHouseApp creates two rows
	// (ios + ipados) for the same bundle; both rows must end up with the
	// configuration so platform-specific installer-ID lookups don't return
	// "not found" on iPadOS (the bug this guards against).
	cfg := []byte(`<dict><key>K</key><string>v</string></dict>`)
	iosID, _, err := ds.insertInHouseApp(ctx, &fleet.InHouseAppPayload{
		Title:           "siblings.ipa",
		Filename:        "siblings.ipa",
		BundleID:        "com.example.siblings",
		StorageID:       uuid.NewString(),
		Configuration:   cfg,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	var ipadID uint
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &ipadID,
		`SELECT id FROM in_house_apps WHERE filename = ? AND platform = 'ipados'`, "siblings.ipa"))

	gotIOS, err := ds.GetInHouseAppConfiguration(ctx, iosID)
	require.NoError(t, err)
	require.Equal(t, cfg, gotIOS)

	gotIPad, err := ds.GetInHouseAppConfiguration(ctx, ipadID)
	require.NoError(t, err, "iPadOS row must also have the configuration set at upload time")
	require.Equal(t, cfg, gotIPad)
}

func testInHouseAppInstallTokens(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	t.Run("create and read back round-trip", func(t *testing.T) {
		token := uuid.NewString()
		require.NoError(t, ds.CreateInHouseAppInstallToken(ctx, ds.writer(ctx), token, 42, 3, 7))

		meta, err := ds.GetInHouseAppInstallTokenMetadata(ctx, token)
		require.NoError(t, err)
		require.Equal(t, token, meta.Token)
		require.EqualValues(t, 42, meta.SoftwareTitleID)
		require.EqualValues(t, 3, meta.TeamID)
		require.EqualValues(t, 7, meta.HostID)
		require.WithinDuration(t, time.Now().UTC().Add(fleet.InHouseAppInstallTokenTTL), meta.ExpiresAt, time.Minute)
	})

	t.Run("unknown token reports not found", func(t *testing.T) {
		_, err := ds.GetInHouseAppInstallTokenMetadata(ctx, uuid.NewString())
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err), "expected NotFound, got %v", err)
	})

	t.Run("expired token reports not found", func(t *testing.T) {
		token := uuid.NewString()
		require.NoError(t, ds.CreateInHouseAppInstallToken(ctx, ds.writer(ctx), token, 1, 0, 1))

		_, err := ds.writer(ctx).ExecContext(ctx,
			`UPDATE in_house_app_install_tokens SET expires_at = ? WHERE token = ?`,
			time.Now().UTC().Add(-1*time.Hour), token,
		)
		require.NoError(t, err)

		_, err = ds.GetInHouseAppInstallTokenMetadata(ctx, token)
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err), "expected NotFound, got %v", err)
	})

	t.Run("cleanup deletes only expired", func(t *testing.T) {
		fresh := uuid.NewString()
		expired := uuid.NewString()
		require.NoError(t, ds.CreateInHouseAppInstallToken(ctx, ds.writer(ctx), fresh, 1, 0, 1))
		require.NoError(t, ds.CreateInHouseAppInstallToken(ctx, ds.writer(ctx), expired, 1, 0, 1))

		_, err := ds.writer(ctx).ExecContext(ctx,
			`UPDATE in_house_app_install_tokens SET expires_at = ? WHERE token = ?`,
			time.Now().UTC().Add(-1*time.Hour), expired,
		)
		require.NoError(t, err)

		n, err := ds.DeleteExpiredInHouseAppInstallTokens(ctx)
		require.NoError(t, err)
		require.GreaterOrEqual(t, n, int64(1))

		_, err = ds.GetInHouseAppInstallTokenMetadata(ctx, fresh)
		require.NoError(t, err)

		var count int
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &count,
			`SELECT COUNT(*) FROM in_house_app_install_tokens WHERE token = ?`, expired))
		require.Zero(t, count)
	})

	t.Run("duplicate token rejected by primary key", func(t *testing.T) {
		token := uuid.NewString()
		require.NoError(t, ds.CreateInHouseAppInstallToken(ctx, ds.writer(ctx), token, 1, 0, 1))
		err := ds.CreateInHouseAppInstallToken(ctx, ds.writer(ctx), token, 2, 1, 2)
		require.Error(t, err)
	})

	t.Run("mint inside transaction rolls back with the tx", func(t *testing.T) {
		token := uuid.NewString()
		err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			if err := ds.CreateInHouseAppInstallToken(ctx, tx, token, 1, 0, 1); err != nil {
				return err
			}
			return sql.ErrConnDone // force rollback
		})
		require.Error(t, err)

		_, err = ds.GetInHouseAppInstallTokenMetadata(ctx, token)
		require.True(t, fleet.IsNotFound(err))
	})
}

// A host with two queued in-house app installs for the same app (one lower
// priority, the other later created_at) must still be counted once: the old
// OR-based anti-join let each row dominate the other and dropped the host.
func testInHouseSummaryUpcomingPerHostNoDropout(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team drop"})
	require.NoError(t, err)
	host := test.NewHost(t, ds, "ihadrop-host", "1", "ihadropkey", "ihadropuuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))

	appID, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		TeamID: &team.ID, UserID: user.ID,
		Title: "ihadrop", Filename: "ihadrop.ipa", BundleIdentifier: "com.ihadrop",
		StorageID: "ihadropstorage", Platform: "ios", Extension: "ipa", Version: "1.0",
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	// Seed two cross-dominant upcoming in_house_app_install rows for the same
	// host+app: row B has the lower priority, row A has the later created_at.
	insert := func(execID string, priority, createdOffsetMicros int) {
		res, err := ds.writer(ctx).ExecContext(ctx, `
INSERT INTO upcoming_activities
	(host_id, priority, fleet_initiated, activity_type, execution_id, payload, created_at)
VALUES
	(?, ?, 1, 'in_house_app_install', ?, JSON_OBJECT('self_service', false), NOW(6) + INTERVAL ? MICROSECOND)`,
			host.ID, priority, execID, createdOffsetMicros)
		require.NoError(t, err)
		uaID, err := res.LastInsertId()
		require.NoError(t, err)
		_, err = ds.writer(ctx).ExecContext(ctx, `
INSERT INTO in_house_app_upcoming_activities
	(upcoming_activity_id, in_house_app_id, software_title_id)
VALUES (?, ?, ?)`, uaID, appID, titleID)
		require.NoError(t, err)
	}
	insert("ihadrop-B", -1, 0)  // lower priority, earlier created_at
	insert("ihadrop-A", 0, 100) // higher priority, later created_at

	summary, err := ds.GetSummaryHostInHouseAppInstalls(ctx, &team.ID, appID)
	require.NoError(t, err)
	require.Equal(t, fleet.VPPAppStatusSummary{Pending: 1}, *summary)
}

func testBatchSetInHouseInstallersInstallDuringSetup(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 1"})
	require.NoError(t, err)
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	payloadForPlatform := func(platform string, installDuringSetup *bool) *fleet.UploadSoftwareInstallerPayload {
		source := "ios_apps"
		if platform == "ipados" {
			source = "ipados_apps"
		}
		return &fleet.UploadSoftwareInstallerPayload{
			StorageID:          "ipa1",
			Filename:           "ipa1.ipa",
			Title:              "ipa1",
			Source:             source,
			Version:            "1.0.0",
			UserID:             user1.ID,
			Platform:           platform,
			URL:                "https://example.com/1",
			ValidatedLabels:    &fleet.LabelIdentsWithScope{},
			BundleIdentifier:   "com.ipa1",
			InstallDuringSetup: installDuringSetup,
		}
	}

	flagsByPlatform := func() map[string]bool {
		rows := map[string]bool{}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			var apps []struct {
				Platform           string `db:"platform"`
				InstallDuringSetup bool   `db:"install_during_setup"`
			}
			if err := sqlx.SelectContext(ctx, q, &apps,
				`SELECT platform, install_during_setup FROM in_house_apps WHERE global_or_team_id = ?`, team.ID); err != nil {
				return err
			}
			for _, app := range apps {
				rows[app.Platform] = app.InstallDuringSetup
			}
			return nil
		})
		return rows
	}

	// setup_experience_platform: [ios] → only the iOS row is flagged
	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{
		payloadForPlatform("ios", new(true)),
		payloadForPlatform("ipados", new(false)),
	})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"ios": true, "ipados": false}, flagsByPlatform())

	// omitting the field preserves stored state on re-apply
	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{
		payloadForPlatform("ios", nil),
		payloadForPlatform("ipados", nil),
	})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"ios": true, "ipados": false}, flagsByPlatform())

	// an explicit value overwrites in both directions
	err = ds.BatchSetInHouseAppsInstallers(ctx, &team.ID, []*fleet.UploadSoftwareInstallerPayload{
		payloadForPlatform("ios", new(false)),
		payloadForPlatform("ipados", new(true)),
	})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"ios": false, "ipados": true}, flagsByPlatform())
}

func testInHouseAppManifestURLUsesAppleServerURL(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	const (
		adminURL  = "https://admin.example.com"
		deviceURL = "https://devices.example.com"
	)
	appCfg, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	appCfg.ServerSettings.ServerURL = adminURL
	appCfg.MDM.AppleServerURL = deviceURL
	require.NoError(t, ds.SaveAppConfig(ctx, appCfg))

	err = ds.BatchSetInHouseAppsInstallers(ctx, nil, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID:        "ipa0",
			Filename:         "ipa0.ipa",
			Title:            "ipa0",
			Source:           "ios_apps",
			Version:          "1.0.0",
			UserID:           user.ID,
			Platform:         "ios",
			URL:              "https://example.com/0",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: "com.ipa0",
		},
	})
	require.NoError(t, err)

	installers, err := ds.GetSoftwareInstallers(ctx, 0)
	require.NoError(t, err)
	require.Len(t, installers, 1)
	ipa, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, nil, *installers[0].TitleID)
	require.NoError(t, err)

	host := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now(), test.WithPlatform("ios"))
	nanoEnroll(t, ds, host, false)

	cmdUUID := createInHouseAppInstallRequest(t, ds, host.ID, ipa.InstallerID, *installers[0].TitleID, user)

	var rawCmd string
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &rawCmd,
		`SELECT command FROM nano_commands WHERE command_uuid = ?`, cmdUUID))

	// The device fetches the manifest itself, so the command has to carry the
	// hostname Apple devices reach Fleet on rather than the admin one, which a
	// split-hostname deployment does not expose to them.
	require.Contains(t, rawCmd, deviceURL+"/api/latest/fleet/software/titles/")
	require.NotContains(t, rawCmd, adminURL)
}

func testInHouseAppInstallPushesViaDirectActivation(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	host := test.NewHost(t, ds, "ipa-direct-activation-host", "ipa-direct-1", "ipa-direct-1-key", "ipa-direct-1-uuid", time.Now())
	nanoEnroll(t, ds, host, false)

	user := test.NewUser(t, ds, "Direct Activation", "direct-activation@example.com", true)

	payload := fleet.UploadSoftwareInstallerPayload{
		UserID:           user.ID,
		Title:            "direct-activation-app",
		Filename:         "direct-activation.ipa",
		BundleIdentifier: "com.direct.activation",
		StorageID:        "direct-activation-storage",
		Platform:         "ios",
		Extension:        "ipa",
		Version:          "1.0.0",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	}
	installerID, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &payload)
	require.NoError(t, err)

	var pushedIDs []string
	ds.WithPusher(pusherFunc(func(ctx context.Context, ids []string) (map[string]*push.Response, error) {
		pushedIDs = append(pushedIDs, ids...)
		return okPusherFunc(ctx, ids)
	}))
	t.Cleanup(func() { ds.WithPusher(nil) })

	cmd1 := createInHouseAppInstallRequest(t, ds, host.ID, installerID, titleID, user)
	// cmd2 stays queued behind cmd1, which is still activated.
	cmd2 := createInHouseAppInstallRequest(t, ds, host.ID, installerID, titleID, user)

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
}

func testRemovePendingInHouseAppInstallsSkipsInstallWithDeletedUpcomingActivity(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	host1 := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now())
	host2 := test.NewHost(t, ds, "host2", "2", "host2key", "host2uuid", time.Now())
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 1"})
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host1.ID, host2.ID}))
	require.NoError(t, err)
	nanoEnroll(t, ds, host1, false)
	nanoEnroll(t, ds, host2, false)

	installerID, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		TeamID:           &team.ID,
		UserID:           user1.ID,
		Title:            "foo",
		Filename:         "foo.ipa",
		BundleIdentifier: "com.foo",
		StorageID:        "testingtesting123",
		Platform:         "ios",
		Extension:        "ipa",
		Version:          "1.2.3",
		ValidatedLabels:  &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	// queue an install on host1 and store an Error result without setting verification_failed_at, the upcoming activity should be deleted and the install row should still read as pending
	cmdUUID1 := createInHouseAppInstallRequest(t, ds, host1.ID, installerID, titleID, user1)
	createInHouseAppInstallResult(t, ds, host1, cmdUUID1, "Error")
	var host1UpcomingCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &host1UpcomingCount, `SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ?`, host1.ID)
	})
	require.Zero(t, host1UpcomingCount)

	// queue the install on host2, it should be pending
	cmdUUID2 := createInHouseAppInstallRequest(t, ds, host2.ID, installerID, titleID, user1)

	// remove the pending installs, the call should succeed, host1's install row should be left unchanged and host2's install should be canceled
	err = ds.RemovePendingInHouseAppInstalls(ctx, installerID)
	require.NoError(t, err)

	var host2UpcomingCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &host2UpcomingCount, `SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ?`, host2.ID)
	})
	require.Zero(t, host2UpcomingCount)

	var host2Canceled bool
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &host2Canceled, `SELECT canceled FROM host_in_house_software_installs WHERE command_uuid = ?`, cmdUUID2)
	})
	require.True(t, host2Canceled)

	var host1Canceled bool
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &host1Canceled, `SELECT canceled FROM host_in_house_software_installs WHERE command_uuid = ?`, cmdUUID1)
	})
	require.False(t, host1Canceled)
}

func testInHouseAppInstallCommandUsesUserConfiguration(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// add an in-house app with a Command user configuration through the batch path GitOps uses
	const userConfiguration = `<dict>
	<key>Command</key>
	<dict>
		<key>ManagementFlags</key>
		<integer>0</integer>
		<key>Configuration</key>
		<dict>
			<key>HostUUID</key>
			<string>$FLEET_VAR_HOST_UUID</string>
		</dict>
		<key>Attributes</key>
		<dict>
			<key>VPNUUID</key>
			<string>3B7C0E5A-9D21-4F6B-8E3C-A51F02D7B6E4</string>
		</dict>
	</dict>
</dict>`
	err := ds.BatchSetInHouseAppsInstallers(ctx, nil, []*fleet.UploadSoftwareInstallerPayload{
		{
			StorageID:        "ipa0",
			Filename:         "ipa0.ipa",
			Title:            "ipa0",
			Source:           "ios_apps",
			Version:          "1.0.0",
			UserID:           user.ID,
			Platform:         "ios",
			URL:              "https://example.com/0",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			BundleIdentifier: "com.ipa0",
			Configuration:    []byte(userConfiguration),
		},
	})
	require.NoError(t, err)

	installers, err := ds.GetSoftwareInstallers(ctx, 0)
	require.NoError(t, err)
	require.Len(t, installers, 1)
	ipa, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, nil, *installers[0].TitleID)
	require.NoError(t, err)

	host := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now(), test.WithPlatform("ios"))
	nanoEnroll(t, ds, host, false)

	// install the app on the host, the command should contain the keys from the user configuration
	// with the variable filled in, and the ManifestURL Fleet sets
	cmdUUID := createInHouseAppInstallRequest(t, ds, host.ID, ipa.InstallerID, *installers[0].TitleID, user)

	var rawCmd string
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &rawCmd,
		`SELECT command FROM nano_commands WHERE command_uuid = ?`, cmdUUID))

	require.Contains(t, rawCmd, "<key>ManagementFlags</key>\n    <integer>0</integer>")
	require.Contains(t, rawCmd, "<key>Configuration</key>")
	require.Contains(t, rawCmd, "<key>HostUUID</key>")
	require.Contains(t, rawCmd, "<string>host1uuid</string>")
	require.NotContains(t, rawCmd, "$FLEET_VAR_HOST_UUID")
	require.Contains(t, rawCmd, "<key>Attributes</key>")
	require.Contains(t, rawCmd, "<key>VPNUUID</key>")
	require.Contains(t, rawCmd, "<string>3B7C0E5A-9D21-4F6B-8E3C-A51F02D7B6E4</string>")
	require.Contains(t, rawCmd, "<key>ManifestURL</key>")
	require.NotContains(t, rawCmd, "<key>iTunesStoreID</key>")
	commandKeyCount := strings.Count(rawCmd, "<key>Command</key>")
	require.Equal(t, 1, commandKeyCount)
}

func testInHouseAppsTvOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 1"})
	require.NoError(t, err)

	payload := func(platform, storageID string) *fleet.UploadSoftwareInstallerPayload {
		return &fleet.UploadSoftwareInstallerPayload{
			TeamID:           &team.ID,
			UserID:           user.ID,
			Title:            "foo",
			Filename:         "foo.ipa",
			BundleIdentifier: "com.foo",
			StorageID:        storageID,
			Platform:         platform,
			Source:           fleet.AppleSoftwareSourceForPlatform(platform),
			Extension:        "ipa",
			Version:          "1.2.3",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
			Configuration:    []byte("<dict/>"),
		}
	}
	type row struct {
		ID       uint   `db:"id"`
		Platform string `db:"platform"`
		Source   string `db:"source"`
		TitleID  uint   `db:"title_id"`
	}
	rows := func() []row {
		var got []row
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &got, `
				SELECT iha.id, iha.platform, st.source, iha.title_id
				FROM in_house_apps iha JOIN software_titles st ON st.id = iha.title_id
				WHERE iha.global_or_team_id = ? ORDER BY iha.platform`, team.ID)
		})
		return got
	}

	// a tvOS app is added for tvOS only
	tvInstallerID, tvTitleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, payload("tvos", "tvos-hash"))
	require.NoError(t, err)
	got := rows()
	require.Len(t, got, 1)
	require.Equal(t, row{ID: tvInstallerID, Platform: "tvos", Source: "tvos_apps", TitleID: tvTitleID}, got[0])

	cfg, err := ds.GetInHouseAppConfiguration(ctx, tvInstallerID)
	require.NoError(t, err)
	require.Equal(t, "<dict/>", string(cfg))

	// the iOS build of the same app can be added next to it
	iosInstallerID, iosTitleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, payload("ios", "ios-hash"))
	require.NoError(t, err)
	got = rows()
	require.Len(t, got, 3)
	require.Equal(t, []string{"ios", "ipados", "tvos"}, []string{got[0].Platform, got[1].Platform, got[2].Platform})
	require.Equal(t, row{ID: iosInstallerID, Platform: "ios", Source: "ios_apps", TitleID: iosTitleID}, got[0])
	require.NotEqual(t, tvTitleID, iosTitleID)

	// each can only be added once
	for _, platform := range []string{"tvos", "ios"} {
		_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, payload(platform, platform+"-hash-2"))
		require.Error(t, err)
		var existsErr fleet.AlreadyExistsError
		require.ErrorAs(t, err, &existsErr)
	}
	require.Len(t, rows(), 3)

	// each is found by its own title
	meta, err := ds.GetInHouseAppMetadataByTeamAndTitleID(ctx, &team.ID, tvTitleID)
	require.NoError(t, err)
	require.Equal(t, "tvos", meta.Platform)
	require.Equal(t, "tvos-hash", meta.StorageID)

	exists, err := ds.CheckConflictingInHouseAppExists(ctx, &team.ID, "com.foo", "tvos")
	require.NoError(t, err)
	require.True(t, exists)
	exists, err = ds.CheckConflictingInHouseAppExists(ctx, &team.ID, "com.foo", "darwin")
	require.NoError(t, err)
	require.False(t, exists)

	// removing the tvOS app leaves the iOS and iPadOS ones
	require.NoError(t, ds.DeleteInHouseApp(ctx, tvInstallerID))
	got = rows()
	require.Len(t, got, 2)
	require.Equal(t, []string{"ios", "ipados"}, []string{got[0].Platform, got[1].Platform})

	// an App Store app only conflicts on its own platform
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team 2"})
	require.NoError(t, err)
	test.CreateInsertGlobalVPPToken(t, ds)
	_, err = ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "foo", BundleIdentifier: "com.foo",
		AdamID: "1", Platform: fleet.TVOSPlatform,
	}, &team2.ID, nil)
	require.NoError(t, err)

	inTeam2 := func(platform string) *fleet.UploadSoftwareInstallerPayload {
		p := payload(platform, platform+"-team2-hash")
		p.TeamID = &team2.ID
		return p
	}
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, inTeam2("tvos"))
	var conflictErr fleet.ConflictError
	require.ErrorAs(t, err, &conflictErr)
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, inTeam2("ios"))
	require.NoError(t, err)
}

// A queued install exists only as an upcoming_activities row joined to
// in_house_app_upcoming_activities: its host_in_house_software_installs row is
// created when the activity is activated, i.e. when the InstallApplication
// command is actually sent. Removing the pending installs of an in-house app
// must delete those queued installs too, otherwise they get sent later with
// the post-edit settings (and to hosts the edited labels may exclude).
func testRemovePendingInHouseAppInstallsRemovesQueuedInstalls(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team queued"})
	require.NoError(t, err)

	host1 := test.NewHost(t, ds, "ihq-host1", "1", "ihq-host1key", "ihq-host1uuid", time.Now(), test.WithPlatform("ios"))
	host2 := test.NewHost(t, ds, "ihq-host2", "2", "ihq-host2key", "ihq-host2uuid", time.Now(), test.WithPlatform("ios"))
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host1.ID, host2.ID})))
	nanoEnroll(t, ds, host1, false)
	nanoEnroll(t, ds, host2, false)

	appID1, titleID1, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		TeamID: &team.ID, UserID: user.ID,
		Title: "ihq-one", Filename: "ihq-one.ipa", BundleIdentifier: "com.ihq.one",
		StorageID: "ihq-one-storage", Platform: "ios", Extension: "ipa", Version: "1.0",
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	appID2, titleID2, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		TeamID: &team.ID, UserID: user.ID,
		Title: "ihq-two", Filename: "ihq-two.ipa", BundleIdentifier: "com.ihq.two",
		StorageID: "ihq-two-storage", Platform: "ios", Extension: "ipa", Version: "1.0",
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	// host1: the first app1 install is sent (activated), a second app1 install
	// stays queued behind it and an app2 install queues behind both.
	sentHost1 := createInHouseAppInstallRequest(t, ds, host1.ID, appID1, titleID1, user)
	queuedHost1 := createInHouseAppInstallRequest(t, ds, host1.ID, appID1, titleID1, user)
	nextHost1 := createInHouseAppInstallRequest(t, ds, host1.ID, appID2, titleID2, user)
	// host2: an app2 install is sent and an app1 install queues behind it.
	otherHost2 := createInHouseAppInstallRequest(t, ds, host2.ID, appID2, titleID2, user)
	queuedHost2 := createInHouseAppInstallRequest(t, ds, host2.ID, appID1, titleID1, user)

	checkUpcomingActivities(t, ds, host1, sentHost1, queuedHost1, nextHost1)
	checkUpcomingActivities(t, ds, host2, otherHost2, queuedHost2)

	require.NoError(t, ds.RemovePendingInHouseAppInstalls(ctx, appID1))

	// The queued app1 installs are gone, the sent one was canceled, and the
	// next queued activity on host1 was activated to take its place.
	checkUpcomingActivities(t, ds, host1, nextHost1)
	checkUpcomingActivities(t, ds, host2, otherHost2)

	var sentCanceled, otherCanceled bool
	var queuedInstallRows, remainingUpcoming int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if err := sqlx.GetContext(ctx, q, &sentCanceled,
			`SELECT canceled FROM host_in_house_software_installs WHERE command_uuid = ?`, sentHost1); err != nil {
			return err
		}
		if err := sqlx.GetContext(ctx, q, &otherCanceled,
			`SELECT canceled FROM host_in_house_software_installs WHERE command_uuid = ?`, otherHost2); err != nil {
			return err
		}
		if err := sqlx.GetContext(ctx, q, &queuedInstallRows,
			`SELECT COUNT(*) FROM host_in_house_software_installs WHERE command_uuid IN (?, ?)`,
			queuedHost1, queuedHost2); err != nil {
			return err
		}
		return sqlx.GetContext(ctx, q, &remainingUpcoming, `
SELECT COUNT(*) FROM upcoming_activities ua
INNER JOIN in_house_app_upcoming_activities ihua ON ua.id = ihua.upcoming_activity_id
WHERE ihua.in_house_app_id = ?`, appID1)
	})
	require.True(t, sentCanceled, "the sent install of the edited app must be canceled")
	require.Zero(t, queuedInstallRows, "queued installs must never reach host_in_house_software_installs")
	require.Zero(t, remainingUpcoming, "no upcoming activity may remain for the edited app")
	require.False(t, otherCanceled, "another app's sent install must be left alone")
}
