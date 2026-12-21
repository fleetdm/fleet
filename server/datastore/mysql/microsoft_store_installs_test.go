package mysql

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestMicrosoftStoreInstalls(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"InstallAndUninstallRequests", testStoreInstallAndUninstallRequests},
		{"DownloadGate", testStoreDownloadGate},
		{"PendingAndRecentMaps", testStorePendingAndRecentMaps},
		{"Attempts", testStoreAttempts},
		{"InstallResults", testStoreInstallResults},
		{"CountsAndHostFilters", testStoreCountsAndHostFilters},
		{"CancelPaths", testStoreCancelPaths},
		{"PolicyRunResults", testStorePolicyRunResults},
		{"Retention", testStoreRetention},
		{"HostSoftwareWithoutMDM", testStoreHostSoftwareWithoutMDM},
		{"HostSoftwareInstalledVersions", testStoreHostSoftwareInstalledVersions},
		{"HostSoftwareSelfServiceLaterVersion", testStoreHostSoftwareSelfServiceLaterVersion},
		{"PolicyResetKeepsSuccessTime", testStorePolicyResetKeepsSuccessTime},
		{"HostSoftwareDeletedVersionHistory", testStoreHostSoftwareDeletedVersionHistory},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

const storeTestAdamID = "9PLM9XGG6VKS"

func newStoreTestApp(t *testing.T, ds *Datastore, teamName string, selfService bool) (*fleet.Team, *fleet.VPPApp) {
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: teamName})
	require.NoError(t, err)
	app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "ChatGPT", BundleIdentifier: "OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0",
		AdamID: storeTestAdamID, Platform: fleet.WindowsPlatform,
		SelfService:   selfService,
		InstallScript: new("install $MICROSOFT_STORE_ID"), UninstallScript: new("uninstall $PACKAGE_ID"),
	}, &team.ID, nil)
	require.NoError(t, err)
	return team, app
}

func newStoreTestHost(t *testing.T, ds *Datastore, name string, teamID *uint) *fleet.Host {
	ctx := t.Context()
	h := test.NewHost(t, ds, name, "", name+"key", name+"uuid", time.Now(), test.WithPlatform("windows"))
	if teamID != nil {
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(teamID, []uint{h.ID})))
	}
	h, err := ds.Host(ctx, h.ID)
	require.NoError(t, err)
	return h
}

func storeInstall(t *testing.T, ds *Datastore, hostID, versionID uint, opts fleet.HostSoftwareInstallOptions) string {
	execID, err := ds.InsertMicrosoftStoreAppInstallRequest(t.Context(), hostID, versionID, opts)
	require.NoError(t, err)
	return execID
}

func storeUninstall(t *testing.T, ds *Datastore, hostID, versionID uint) string {
	execID := uuid.NewString()
	require.NoError(t, ds.InsertMicrosoftStoreAppUninstallRequest(t.Context(), execID, hostID, versionID, false))
	return execID
}

func storeInstallResult(t *testing.T, ds *Datastore, hostID uint, execID string, exitCode int, attempt *int) {
	_, err := ds.SetHostSoftwareInstallResult(t.Context(), &fleet.HostSoftwareInstallResultPayload{
		HostID: hostID, InstallUUID: execID, InstallScriptExitCode: new(exitCode), InstallScriptOutput: new("output"),
	}, attempt)
	require.NoError(t, err)
}

func storeUninstallResult(t *testing.T, ds *Datastore, hostID uint, execID string, exitCode int) {
	_, _, err := ds.SetHostScriptExecutionResult(t.Context(), &fleet.HostScriptResultPayload{
		HostID: hostID, ExecutionID: execID, Output: "uninstalled", ExitCode: exitCode,
	}, nil)
	require.NoError(t, err)
}

type storeTestHSI struct {
	Status              *string `db:"status"`
	VPPAppTeamID        *uint   `db:"vpp_app_team_id"`
	SoftwareInstallerID *uint   `db:"software_installer_id"`
	Canceled            bool    `db:"canceled"`
	AttemptNumber       *int    `db:"attempt_number"`
}

func storeTestReadHSI(t *testing.T, ds *Datastore, execID string) storeTestHSI {
	var row storeTestHSI
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &row, `SELECT status, vpp_app_team_id, software_installer_id, canceled, attempt_number
			FROM host_software_installs WHERE execution_id = ?`, execID)
	})
	return row
}

// storeTestQueueState returns whether the execution is in upcoming_activities and whether it is activated.
func storeTestQueueState(t *testing.T, ds *Datastore, execID string) (queued, activated bool) {
	var rows []bool
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(t.Context(), q, &rows, `SELECT activated_at IS NOT NULL FROM upcoming_activities WHERE execution_id = ?`, execID)
	})
	if len(rows) == 0 {
		return false, false
	}
	return true, rows[0]
}

func testStoreInstallAndUninstallRequests(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, app := newStoreTestApp(t, ds, "fleet", false)
	h1 := newStoreTestHost(t, ds, "h1", &team.ID)
	h2 := newStoreTestHost(t, ds, "h2", &team.ID)
	h3 := newStoreTestHost(t, ds, "h3", &team.ID)
	policy, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{Name: "p", Query: "SELECT 1"})
	require.NoError(t, err)

	// an install on an idle host activates at once
	exec1 := storeInstall(t, ds, h1.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{SelfService: true, WithRetries: true})
	_, activated := storeTestQueueState(t, ds, exec1)
	require.True(t, activated)
	row := storeTestReadHSI(t, ds, exec1)
	require.Equal(t, "pending_install", *row.Status)
	require.Equal(t, app.AppTeamID, *row.VPPAppTeamID)
	require.Nil(t, row.SoftwareInstallerID)

	var queueRow struct {
		Payload             json.RawMessage `db:"payload"`
		VPPAppTeamID        *uint           `db:"vpp_app_team_id"`
		SoftwareInstallerID *uint           `db:"software_installer_id"`
		SoftwareTitleID     *uint           `db:"software_title_id"`
		PolicyID            *uint           `db:"policy_id"`
		FleetInitiated      bool            `db:"fleet_initiated"`
	}
	readQueue := func(execID string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &queueRow, `SELECT ua.payload, ua.fleet_initiated, siua.vpp_app_team_id, siua.software_installer_id,
				siua.software_title_id, siua.policy_id
				FROM upcoming_activities ua JOIN software_install_upcoming_activities siua ON siua.upcoming_activity_id = ua.id
				WHERE ua.execution_id = ?`, execID)
		})
	}
	readQueue(exec1)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(queueRow.Payload, &payload))
	require.Contains(t, payload, "installer_filename")
	require.Empty(t, payload["installer_filename"])
	require.Equal(t, "Latest", payload["version"])
	require.Equal(t, "ChatGPT", payload["software_title_name"])
	require.Equal(t, "programs", payload["source"])
	// bound from Go bools, stored as JSON numbers like the package helper's
	require.EqualValues(t, 1, payload["self_service"])
	require.EqualValues(t, 1, payload["with_retries"])
	require.Contains(t, payload, "user")
	require.Equal(t, app.AppTeamID, *queueRow.VPPAppTeamID)
	require.Nil(t, queueRow.SoftwareInstallerID)
	require.Equal(t, app.TitleID, *queueRow.SoftwareTitleID)
	require.Nil(t, queueRow.PolicyID)

	// a second install waits behind the first
	exec2 := storeInstall(t, ds, h1.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{PolicyID: &policy.ID})
	queued, activated := storeTestQueueState(t, ds, exec2)
	require.True(t, queued)
	require.False(t, activated)
	readQueue(exec2)
	require.Equal(t, policy.ID, *queueRow.PolicyID)
	require.True(t, queueRow.FleetInitiated)

	// a deferred install on an idle host stays queued
	exec3 := storeInstall(t, ds, h2.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{PolicyID: &policy.ID, DeferActivation: true})
	queued, activated = storeTestQueueState(t, ds, exec3)
	require.True(t, queued)
	require.False(t, activated)

	// an uninstall activates and copies the version's uninstall script
	execU := storeUninstall(t, ds, h3.ID, app.AppTeamID)
	row = storeTestReadHSI(t, ds, execU)
	require.Equal(t, "pending_uninstall", *row.Status)
	require.Equal(t, app.AppTeamID, *row.VPPAppTeamID)
	var scriptContentID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &scriptContentID, `SELECT script_content_id FROM host_script_results WHERE execution_id = ?`, execU)
	})
	var versionUninstallID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &versionUninstallID, `SELECT uninstall_script_content_id FROM vpp_apps_teams WHERE id = ?`, app.AppTeamID)
	})
	require.Equal(t, versionUninstallID, scriptContentID)
	readQueue(execU)
	payload = nil
	require.NoError(t, json.Unmarshal(queueRow.Payload, &payload))
	require.Contains(t, payload, "installer_filename")
	require.Empty(t, payload["installer_filename"])
	require.Equal(t, "ChatGPT", payload["software_title_name"])

	// a missing version, a non-Windows version, and a missing host are not found
	var darwinVersionID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(ctx, `INSERT INTO vpp_apps (adam_id, platform, name) VALUES ('mac-app', 'darwin', 'Mac')`); err != nil {
			return err
		}
		res, err := q.ExecContext(ctx, `INSERT INTO vpp_apps_teams (adam_id, platform, global_or_team_id, team_id, name) VALUES ('mac-app', 'darwin', ?, ?, 'v')`,
			team.ID, team.ID)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		darwinVersionID = uint(id) //nolint:gosec // test fixture
		return nil
	})
	for _, versionID := range []uint{app.AppTeamID + 1000, darwinVersionID} {
		_, err = ds.InsertMicrosoftStoreAppInstallRequest(ctx, h2.ID, versionID, fleet.HostSoftwareInstallOptions{})
		require.True(t, fleet.IsNotFound(err), err)
		err = ds.InsertMicrosoftStoreAppUninstallRequest(ctx, uuid.NewString(), h2.ID, versionID, false)
		require.True(t, fleet.IsNotFound(err), err)
	}
	_, err = ds.InsertMicrosoftStoreAppInstallRequest(ctx, h3.ID+1000, app.AppTeamID, fleet.HostSoftwareInstallOptions{})
	require.True(t, fleet.IsNotFound(err), err)
}

func testStoreDownloadGate(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, app := newStoreTestApp(t, ds, "fleet", false)
	hA := newStoreTestHost(t, ds, "hA", &team.ID)
	hB := newStoreTestHost(t, ds, "hB", &team.ID)

	gate := func(hostID uint) bool {
		ok, err := ds.HostHasActiveStoreAppInstall(ctx, hostID)
		require.NoError(t, err)
		return ok
	}
	require.False(t, gate(hA.ID))

	// an active uninstall doesn't open it
	execU := storeUninstall(t, ds, hA.ID, app.AppTeamID)
	require.False(t, gate(hA.ID))
	storeUninstallResult(t, ds, hA.ID, execU, 0)

	// an active install opens it for its host only
	exec1 := storeInstall(t, ds, hA.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{})
	require.True(t, gate(hA.ID))
	require.False(t, gate(hB.ID))

	// a failed pre-install query closes it
	_, err := ds.SetHostSoftwareInstallResult(ctx, &fleet.HostSoftwareInstallResultPayload{
		HostID: hA.ID, InstallUUID: exec1, PreInstallConditionOutput: new(""),
	}, nil)
	require.NoError(t, err)
	require.False(t, gate(hA.ID))

	// a finished install closes it
	exec2 := storeInstall(t, ds, hA.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{})
	require.True(t, gate(hA.ID))
	storeInstallResult(t, ds, hA.ID, exec2, 0, nil)
	require.False(t, gate(hA.ID))

	// a canceled install closes it
	exec3 := storeInstall(t, ds, hA.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{})
	require.True(t, gate(hA.ID))
	_, err = ds.CancelHostUpcomingActivity(ctx, hA.ID, exec3)
	require.NoError(t, err)
	require.False(t, gate(hA.ID))

	// a package install doesn't open it
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	tfr, err := fleet.NewTempFileReader(strings.NewReader("hello"), t.TempDir)
	require.NoError(t, err)
	installerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript: "install", InstallerFile: tfr, Filename: "pkg.msi", Title: "pkg", Source: "programs", Platform: "windows",
		StorageID: "storage", TeamID: &team.ID, Version: "1.0", UserID: user.ID, ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	_, err = ds.InsertSoftwareInstallRequest(ctx, hB.ID, installerID, fleet.HostSoftwareInstallOptions{})
	require.NoError(t, err)
	require.False(t, gate(hB.ID))
}

func testStorePendingAndRecentMaps(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, app := newStoreTestApp(t, ds, "fleet", false)
	h := newStoreTestHost(t, ds, "h", &team.ID)

	pending := func() map[uint]struct{} {
		m, err := ds.MapStoreAppTitlesPending(ctx, h.ID)
		require.NoError(t, err)
		return m
	}
	recent := func(seconds int) map[uint]struct{} {
		m, err := ds.MapStoreAppTitlesRecentlyInstalled(ctx, h.ID, seconds)
		require.NoError(t, err)
		return m
	}
	require.Empty(t, pending())
	require.Empty(t, recent(3600))

	// active install, then an uninstall queued behind it
	exec1 := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{})
	require.Contains(t, pending(), app.TitleID)
	execU := storeUninstall(t, ds, h.ID, app.AppTeamID)
	storeInstallResult(t, ds, h.ID, exec1, 0, nil)
	// the uninstall is now active
	require.Contains(t, pending(), app.TitleID)
	require.Contains(t, recent(3600), app.TitleID)
	storeUninstallResult(t, ds, h.ID, execU, 0)
	require.Empty(t, pending())

	// a failed install isn't a recent install, and an old success falls out of the window
	exec2 := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{})
	storeInstallResult(t, ds, h.ID, exec2, 1, nil)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_software_installs SET updated_at = NOW(6) - INTERVAL 2 HOUR WHERE execution_id = ?`, exec1)
		return err
	})
	require.Empty(t, recent(3600))
	require.Contains(t, recent(3*3600), app.TitleID)

	// resetting attempts for a new install request doesn't make the old success look recent
	require.NoError(t, ds.ResetNonPolicyStoreAppInstallAttempts(ctx, h.ID, app.AppTeamID))
	require.Empty(t, recent(3600))
}

func testStoreAttempts(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, app := newStoreTestApp(t, ds, "fleet", false)
	h := newStoreTestHost(t, ds, "h", &team.ID)
	policy, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{Name: "p", Query: "SELECT 1"})
	require.NoError(t, err)
	otherPolicy, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{Name: "p2", Query: "SELECT 2"})
	require.NoError(t, err)

	count := func(versionID, policyID uint) int {
		n, err := ds.CountHostStoreAppInstallAttempts(ctx, h.ID, versionID, policyID)
		require.NoError(t, err)
		return n
	}
	for range 2 {
		execID := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{PolicyID: &policy.ID})
		storeInstallResult(t, ds, h.ID, execID, 1, nil)
	}
	require.Equal(t, 2, count(app.AppTeamID, policy.ID))
	require.Zero(t, count(app.AppTeamID, otherPolicy.ID))
	require.Zero(t, count(app.AppTeamID+1000, policy.ID))

	// a non-policy failure, then its retry activates with the next attempt number
	exec1 := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{WithRetries: true})
	require.Equal(t, new(1), storeTestReadHSI(t, ds, exec1).AttemptNumber)
	storeInstallResult(t, ds, h.ID, exec1, 1, new(1))
	exec2 := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{WithRetries: true})
	require.Equal(t, new(2), storeTestReadHSI(t, ds, exec2).AttemptNumber)

	// a reset supersedes the old sequence and cancels the active retry, leaving policy attempts alone
	require.NoError(t, ds.ResetNonPolicyStoreAppInstallAttempts(ctx, h.ID, app.AppTeamID))
	require.Equal(t, new(0), storeTestReadHSI(t, ds, exec1).AttemptNumber)
	row := storeTestReadHSI(t, ds, exec2)
	require.True(t, row.Canceled)
	queued, _ := storeTestQueueState(t, ds, exec2)
	require.False(t, queued)
	require.Equal(t, 2, count(app.AppTeamID, policy.ID))

	// the next install starts a new sequence
	exec3 := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{WithRetries: true})
	require.Equal(t, new(1), storeTestReadHSI(t, ds, exec3).AttemptNumber)
}

func testStoreInstallResults(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, app := newStoreTestApp(t, ds, "fleet", false)
	h := newStoreTestHost(t, ds, "h", &team.ID)

	active := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{})
	queued := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{})

	var versionName string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &versionName, `SELECT name FROM vpp_apps_teams WHERE id = ?`, app.AppTeamID)
	})

	// appStoreID and versionName are nil once the version is deleted
	check := func(execID string, status fleet.SoftwareInstallerStatus, appStoreID, versionName *string) {
		res, err := ds.GetSoftwareInstallResults(ctx, execID)
		require.NoError(t, err)
		require.Equal(t, execID, res.InstallUUID)
		require.Equal(t, status, res.Status)
		require.Empty(t, res.SoftwarePackage)
		require.Nil(t, res.SoftwareInstallerID)
		require.Equal(t, &app.AppTeamID, res.VPPAppTeamID)
		require.Equal(t, appStoreID, res.AppStoreID)
		require.Equal(t, versionName, res.VersionName)
		require.Equal(t, "ChatGPT", res.SoftwareTitle)
		require.Equal(t, h.ID, res.HostID)
	}
	check(queued, fleet.SoftwareInstallPending, new(storeTestAdamID), &versionName)
	check(active, fleet.SoftwareInstallPending, new(storeTestAdamID), &versionName)

	storeInstallResult(t, ds, h.ID, active, 0, nil)
	check(active, fleet.SoftwareInstalled, new(storeTestAdamID), &versionName)

	// deleting the version cancels the queued install and keeps the finished one readable
	require.NoError(t, ds.DeleteVPPAppFromTeam(ctx, &team.ID, fleet.VPPAppID{AdamID: storeTestAdamID, Platform: fleet.WindowsPlatform}, &app.AppTeamID))
	check(active, fleet.SoftwareInstalled, nil, nil)
	_, err := ds.GetSoftwareInstallResults(ctx, queued)
	require.True(t, fleet.IsNotFound(err), err)
}

func testStoreCountsAndHostFilters(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, app := newStoreTestApp(t, ds, "fleet", false)
	otherTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "other"})
	require.NoError(t, err)
	v1 := app.AppTeamID
	var v2 uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx, `INSERT INTO vpp_apps_teams (adam_id, platform, global_or_team_id, team_id, name)
			VALUES (?, 'windows', ?, ?, 'Second version')`, storeTestAdamID, team.ID, team.ID)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		v2 = uint(id) //nolint:gosec // test fixture
		return nil
	})

	hosts := make(map[string]uint)
	for _, name := range []string{"installed", "failed", "pending", "pendingUninstall", "installedV2", "moved", "failedUninstall", "uninstalled"} {
		hosts[name] = newStoreTestHost(t, ds, name, &team.ID).ID
	}
	installed := func(name string, versionID uint) {
		execID := storeInstall(t, ds, hosts[name], versionID, fleet.HostSoftwareInstallOptions{})
		storeInstallResult(t, ds, hosts[name], execID, 0, nil)
	}
	installed("installed", v1)
	execID := storeInstall(t, ds, hosts["failed"], v1, fleet.HostSoftwareInstallOptions{})
	storeInstallResult(t, ds, hosts["failed"], execID, 1, nil)
	storeInstall(t, ds, hosts["pending"], v1, fleet.HostSoftwareInstallOptions{})
	installed("pendingUninstall", v1)
	storeUninstall(t, ds, hosts["pendingUninstall"], v1)
	installed("installedV2", v2)
	installed("moved", v1)
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&otherTeam.ID, []uint{hosts["moved"]})))
	installed("failedUninstall", v1)
	storeUninstallResult(t, ds, hosts["failedUninstall"], storeUninstall(t, ds, hosts["failedUninstall"], v1), 1)
	installed("uninstalled", v1)
	storeUninstallResult(t, ds, hosts["uninstalled"], storeUninstall(t, ds, hosts["uninstalled"], v1), 0)

	appID := fleet.VPPAppID{AdamID: storeTestAdamID, Platform: fleet.WindowsPlatform}
	summaries, err := ds.GetSummaryHostVPPAppInstalls(ctx, []*fleet.VPPAppStoreApp{
		{VPPAppID: appID, VPPAppsTeamsID: v1},
		{VPPAppID: appID, VPPAppsTeamsID: v2},
	})
	require.NoError(t, err)
	require.Equal(t, &fleet.VPPAppStatusSummary{Installed: 1, Pending: 2, Failed: 2}, summaries[v1])
	require.Equal(t, &fleet.VPPAppStatusSummary{Installed: 1}, summaries[v2])

	filter := fleet.TeamFilter{User: test.UserAdmin}
	list := func(versionID *uint, status fleet.SoftwareInstallerStatus) []string {
		opts := fleet.HostListOptions{TeamFilter: &team.ID, SoftwareTitleIDFilter: &app.TitleID, AppStoreAppVersionIDFilter: versionID}
		if status != "" {
			opts.SoftwareStatusFilter = &status
		}
		listed, err := ds.ListHosts(ctx, filter, opts)
		require.NoError(t, err)
		count, err := ds.CountHosts(ctx, filter, opts)
		require.NoError(t, err)
		require.Len(t, listed, count)
		var names []string
		for _, h := range listed {
			names = append(names, h.Hostname)
		}
		return names
	}
	require.ElementsMatch(t, []string{"installed"}, list(&v1, fleet.SoftwareInstalled))
	require.ElementsMatch(t, []string{"pending", "pendingUninstall"}, list(&v1, fleet.SoftwarePending))
	require.ElementsMatch(t, []string{"pending"}, list(&v1, fleet.SoftwareInstallPending))
	require.ElementsMatch(t, []string{"pendingUninstall"}, list(&v1, fleet.SoftwareUninstallPending))
	require.ElementsMatch(t, []string{"failed", "failedUninstall"}, list(&v1, fleet.SoftwareFailed))
	require.ElementsMatch(t, []string{"failed"}, list(&v1, fleet.SoftwareInstallFailed))
	require.ElementsMatch(t, []string{"failedUninstall"}, list(&v1, fleet.SoftwareUninstallFailed))
	require.ElementsMatch(t, []string{"installedV2"}, list(&v2, fleet.SoftwareInstalled))
	require.Empty(t, list(&v2, fleet.SoftwarePending))
	// the title filter sums its versions
	require.ElementsMatch(t, []string{"installed", "installedV2"}, list(nil, fleet.SoftwareInstalled))
	require.ElementsMatch(t, []string{"failed", "failedUninstall"}, list(nil, fleet.SoftwareFailed))

	// the version filter without a status matches any host with a Store install of it
	listed, err := ds.ListHosts(ctx, filter, fleet.HostListOptions{TeamFilter: &team.ID, AppStoreAppVersionIDFilter: &v2})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, hosts["installedV2"], listed[0].ID)
}

func testStoreCancelPaths(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	type queued struct {
		host       *fleet.Host
		install    string
		queuedNext string
		script     string
	}
	// queue an active install, another install of the version behind it, then a script
	queueOn := func(t *testing.T, h *fleet.Host, versionID uint, opts fleet.HostSoftwareInstallOptions) queued {
		q := queued{host: h}
		q.install = storeInstall(t, ds, h.ID, versionID, opts)
		q.queuedNext = storeInstall(t, ds, h.ID, versionID, opts)
		res, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{HostID: h.ID, ScriptContents: "echo hi"})
		require.NoError(t, err)
		q.script = res.ExecutionID
		_, activated := storeTestQueueState(t, ds, q.script)
		require.False(t, activated)
		return q
	}
	requireCanceled := func(t *testing.T, q queued) {
		t.Helper()
		row := storeTestReadHSI(t, ds, q.install)
		require.True(t, row.Canceled)
		require.Equal(t, "canceled_install", *row.Status)
		for _, execID := range []string{q.install, q.queuedNext} {
			inQueue, _ := storeTestQueueState(t, ds, execID)
			require.False(t, inQueue, execID)
		}
		_, activated := storeTestQueueState(t, ds, q.script)
		require.True(t, activated, "script behind the canceled install runs")
	}
	requireUntouched := func(t *testing.T, q queued) {
		t.Helper()
		require.Equal(t, "pending_install", *storeTestReadHSI(t, ds, q.install).Status)
		inQueue, _ := storeTestQueueState(t, ds, q.queuedNext)
		require.True(t, inQueue)
	}
	appID := fleet.VPPAppID{AdamID: storeTestAdamID, Platform: fleet.WindowsPlatform}

	t.Run("version delete", func(t *testing.T) {
		team, app := newStoreTestApp(t, ds, "version delete", false)
		q := queueOn(t, newStoreTestHost(t, ds, "vd1", &team.ID), app.AppTeamID, fleet.HostSoftwareInstallOptions{})

		// a pending uninstall is canceled and its script removed
		hU := newStoreTestHost(t, ds, "vd2", &team.ID)
		execU := storeUninstall(t, ds, hU.ID, app.AppTeamID)
		res, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{HostID: hU.ID, ScriptContents: "echo hi"})
		require.NoError(t, err)

		require.NoError(t, ds.DeleteVPPAppFromTeam(ctx, &team.ID, appID, &app.AppTeamID))
		requireCanceled(t, q)
		require.Equal(t, "canceled_uninstall", *storeTestReadHSI(t, ds, execU).Status)
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, `SELECT COUNT(*) FROM host_script_results WHERE execution_id = ?`, execU)
		})
		require.Zero(t, n)
		_, activated := storeTestQueueState(t, ds, res.ExecutionID)
		require.True(t, activated)
	})

	t.Run("fleet delete", func(t *testing.T) {
		team, app := newStoreTestApp(t, ds, "fleet delete", false)
		q := queueOn(t, newStoreTestHost(t, ds, "fd1", &team.ID), app.AppTeamID, fleet.HostSoftwareInstallOptions{})
		require.NoError(t, ds.DeleteTeam(ctx, team.ID))
		requireCanceled(t, q)
	})

	t.Run("host move", func(t *testing.T) {
		team, app := newStoreTestApp(t, ds, "host move", false)
		dest, err := ds.NewTeam(ctx, &fleet.Team{Name: "host move dest"})
		require.NoError(t, err)
		h := newStoreTestHost(t, ds, "hm1", &team.ID)
		q := queueOn(t, h, app.AppTeamID, fleet.HostSoftwareInstallOptions{ForSetupExperience: true})
		ExecAdhocSQL(t, ds, func(qc sqlx.ExtContext) error {
			_, err := qc.ExecContext(ctx, `INSERT INTO setup_experience_status_results
				(host_uuid, name, status, vpp_app_team_id, host_software_installs_execution_id) VALUES (?, 'ChatGPT', 'running', ?, ?)`,
				h.UUID, app.AppTeamID, q.install)
			return err
		})

		// a move into the same fleet changes nothing
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{h.ID})))
		requireUntouched(t, q)

		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&dest.ID, []uint{h.ID})))
		requireCanceled(t, q)
		var status string
		ExecAdhocSQL(t, ds, func(qc sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, qc, &status, `SELECT status FROM setup_experience_status_results WHERE host_software_installs_execution_id = ?`, q.install)
		})
		require.Equal(t, string(fleet.SetupExperienceStatusFailure), status)
	})

	t.Run("host move keeps a finished setup result", func(t *testing.T) {
		team, app := newStoreTestApp(t, ds, "host move finished", false)
		dest, err := ds.NewTeam(ctx, &fleet.Team{Name: "host move finished dest"})
		require.NoError(t, err)
		h := newStoreTestHost(t, ds, "hm2", &team.ID)
		q := queueOn(t, h, app.AppTeamID, fleet.HostSoftwareInstallOptions{ForSetupExperience: true})
		// setup recorded success before the install result cleared the queue row
		ExecAdhocSQL(t, ds, func(qc sqlx.ExtContext) error {
			_, err := qc.ExecContext(ctx, `INSERT INTO setup_experience_status_results
				(host_uuid, name, status, vpp_app_team_id, host_software_installs_execution_id) VALUES (?, 'ChatGPT', 'success', ?, ?)`,
				h.UUID, app.AppTeamID, q.install)
			return err
		})

		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&dest.ID, []uint{h.ID})))
		requireCanceled(t, q)
		var status string
		ExecAdhocSQL(t, ds, func(qc sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, qc, &status, `SELECT status FROM setup_experience_status_results WHERE host_software_installs_execution_id = ?`, q.install)
		})
		require.Equal(t, string(fleet.SetupExperienceStatusSuccess), status)
	})

	t.Run("GitOps removal", func(t *testing.T) {
		team, app := newStoreTestApp(t, ds, "gitops", false)
		q := queueOn(t, newStoreTestHost(t, ds, "go1", &team.ID), app.AppTeamID, fleet.HostSoftwareInstallOptions{})
		_, err := ds.SetTeamVPPApps(ctx, &team.ID, nil, nil)
		require.NoError(t, err)
		requireCanceled(t, q)
	})

	t.Run("policy delete", func(t *testing.T) {
		team, app := newStoreTestApp(t, ds, "policy delete", false)
		policy, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{Name: "p", Query: "SELECT 1"})
		require.NoError(t, err)
		q := queueOn(t, newStoreTestHost(t, ds, "pd1", &team.ID), app.AppTeamID, fleet.HostSoftwareInstallOptions{PolicyID: &policy.ID})
		// a non-policy install on another host is left alone
		other := queueOn(t, newStoreTestHost(t, ds, "pd2", &team.ID), app.AppTeamID, fleet.HostSoftwareInstallOptions{})
		_, err = ds.DeleteTeamPolicies(ctx, team.ID, []uint{policy.ID})
		require.NoError(t, err)
		requireCanceled(t, q)
		requireUntouched(t, other)
	})
}

func testStorePolicyRunResults(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	activitySvc := NewTestActivityService(t, ds)
	team, app := newStoreTestApp(t, ds, "fleet", false)
	h := newStoreTestHost(t, ds, "h", &team.ID)
	policy, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{Name: "p", Query: "SELECT 1"})
	require.NoError(t, err)

	execOK := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{PolicyID: &policy.ID})
	storeInstallResult(t, ds, h.ID, execOK, 0, nil)
	execFail := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{PolicyID: &policy.ID})
	storeInstallResult(t, ds, h.ID, execFail, 1, nil)
	for execID, status := range map[string]string{execOK: "installed", execFail: "failed_install"} {
		require.NoError(t, activitySvc.NewActivity(ctx, nil, dummyActivity{
			name: "installed_app_store_app",
			details: map[string]any{"install_uuid": execID, "command_uuid": "", "software_title": "ChatGPT",
				"status": status, "policy_id": policy.ID},
			hostIDs: []uint{h.ID},
		}))
	}

	filter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new("admin")}, IncludeObserver: true}
	activities, _, err := ds.ListPolicyAutomationActivities(ctx, policy.ID, filter, fleet.ListOptions{PerPage: 10}, "", nil)
	require.NoError(t, err)
	require.Len(t, activities, 2)
	outputByStatus := make(map[string]*string)
	for _, a := range activities {
		require.Equal(t, "installed_app_store_app", a.Type)
		require.Equal(t, h.ID, a.HostID)
		outputByStatus[a.Status] = a.Output
	}
	require.Equal(t, map[string]*string{"success": new("output"), "error": new("output")}, outputByStatus)

	errorsOnly, _, err := ds.ListPolicyAutomationActivities(ctx, policy.ID, filter, fleet.ListOptions{PerPage: 10}, "error", nil)
	require.NoError(t, err)
	require.Len(t, errorsOnly, 1)
}

func testStoreRetention(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, app := newStoreTestApp(t, ds, "fleet", false)
	h := newStoreTestHost(t, ds, "h", &team.ID)
	policy, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{Name: "p", Query: "SELECT 1"})
	require.NoError(t, err)
	var v2 uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx, `INSERT INTO vpp_apps_teams (adam_id, platform, global_or_team_id, team_id, name)
			VALUES (?, 'windows', ?, ?, 'Second version')`, storeTestAdamID, team.ID, team.ID)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		v2 = uint(id) //nolint:gosec // test fixture
		return nil
	})

	// in creation order: an old policy failure and the newer policy failure superseding it, then a lone install of the
	// other version
	oldExec := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{PolicyID: &policy.ID})
	storeInstallResult(t, ds, h.ID, oldExec, 1, nil)
	newExec := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{PolicyID: &policy.ID})
	storeInstallResult(t, ds, h.ID, newExec, 1, nil)
	loneExec := storeInstall(t, ds, h.ID, v2, fleet.HostSoftwareInstallOptions{})
	storeInstallResult(t, ds, h.ID, loneExec, 0, nil)
	for i, execID := range []string{oldExec, newExec, loneExec} {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, fmt.Sprintf(`UPDATE host_software_installs
				SET created_at = NOW(6) - INTERVAL %d DAY, updated_at = NOW(6) - INTERVAL %d DAY WHERE execution_id = ?`, 60-i, 60-i), execID)
			return err
		})
	}

	// the App Store counter counts the policy failures, the package counter is unrelated
	require.NoError(t, ds.IncrementHostPolicyAutomationRunCount(ctx, policy.ID, h.ID, fleet.ActivityInstalledAppStoreApp{}, false))
	require.NoError(t, ds.IncrementHostPolicyAutomationRunCount(ctx, policy.ID, h.ID, fleet.ActivityInstalledAppStoreApp{}, false))
	require.NoError(t, ds.IncrementHostPolicyAutomationRunCount(ctx, policy.ID, h.ID, fleet.ActivityTypeInstalledSoftware{}, false))

	deleted, err := cleanupHostSoftwareInstallsDB(ctx, ds, time.Now().Add(-30*24*time.Hour), 10, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)

	var remaining []string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &remaining, `SELECT execution_id FROM host_software_installs WHERE host_id = ?`, h.ID)
	})
	require.ElementsMatch(t, []string{newExec, loneExec}, remaining)

	failCounts := make(map[string]uint)
	var rows []struct {
		ActivityType string `db:"activity_type"`
		FailCount    uint   `db:"fail_count"`
	}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &rows, `SELECT activity_type, fail_count FROM host_policy_automation_run_counts WHERE host_id = ?`, h.ID)
	})
	for _, r := range rows {
		failCounts[r.ActivityType] = r.FailCount
	}
	require.Equal(t, map[string]uint{"installed_app_store_app": 1, "installed_software": 1}, failCounts)
}

func testStoreHostSoftwareWithoutMDM(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, app := newStoreTestApp(t, ds, "fleet", true)
	h := newStoreTestHost(t, ds, "h", &team.ID)

	selfService := fleet.HostSoftwareTitleListOptions{
		SelfServiceOnly: true, IncludeAvailableForInstall: true, IsMDMEnrolled: false,
		ListOptions: fleet.ListOptions{PerPage: 10},
	}
	find := func(opts fleet.HostSoftwareTitleListOptions) *fleet.HostSoftwareWithInstaller {
		sw, _, err := ds.ListHostSoftware(ctx, h, opts)
		require.NoError(t, err)
		for _, s := range sw {
			if s.ID == app.TitleID {
				return s
			}
		}
		return nil
	}

	// available as self-service without MDM
	s := find(selfService)
	require.NotNil(t, s)
	require.NotNil(t, s.AppStoreApp)
	require.Equal(t, storeTestAdamID, s.AppStoreApp.AppStoreID)
	require.Nil(t, s.Status)

	// an install shows its status and install UUID
	execID := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{SelfService: true})
	s = find(selfService)
	require.NotNil(t, s)
	require.Equal(t, fleet.SoftwareInstallPending, *s.Status)
	require.NotNil(t, s.AppStoreApp.LastInstall)
	require.Equal(t, execID, s.AppStoreApp.LastInstall.InstallUUID)
	require.Empty(t, s.AppStoreApp.LastInstall.CommandUUID)

	storeInstallResult(t, ds, h.ID, execID, 0, nil)
	s = find(fleet.HostSoftwareTitleListOptions{IncludeAvailableForInstall: true, ListOptions: fleet.ListOptions{PerPage: 10}})
	require.NotNil(t, s)
	require.Equal(t, fleet.SoftwareInstalled, *s.Status)
	require.Equal(t, execID, s.AppStoreApp.LastInstall.InstallUUID)

	// an uninstall keeps the last install and adds the uninstall's execution ID
	execU := storeUninstall(t, ds, h.ID, app.AppTeamID)
	s = find(selfService)
	require.NotNil(t, s)
	require.Equal(t, fleet.SoftwareUninstallPending, *s.Status)
	require.Equal(t, execID, s.AppStoreApp.LastInstall.InstallUUID)
	require.NotNil(t, s.AppStoreApp.LastUninstall)
	require.Equal(t, execU, s.AppStoreApp.LastUninstall.ExecutionID)

	// a version that isn't self-service isn't listed for self-service
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE vpp_apps_teams SET self_service = 0 WHERE id = ?`, app.AppTeamID)
		return err
	})
	require.Nil(t, find(selfService))
}

func testStoreHostSoftwareInstalledVersions(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, app := newStoreTestApp(t, ds, "fleet", false)
	h := newStoreTestHost(t, ds, "h", &team.ID)

	execID := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{})
	storeInstallResult(t, ds, h.ID, execID, 0, nil)

	// the host's inventory reports the app on the Store title
	_, err := ds.UpdateHostSoftware(ctx, h.ID, []fleet.Software{{Name: "ChatGPT", Version: "1.2025.1", Source: "programs"}})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE software SET title_id = ? WHERE name = 'ChatGPT' AND source = 'programs'`, app.TitleID)
		return err
	})

	for name, opts := range map[string]fleet.HostSoftwareTitleListOptions{
		"inventory": {ListOptions: fleet.ListOptions{PerPage: 10}},
		"library":   {IncludeAvailableForInstall: true, ListOptions: fleet.ListOptions{PerPage: 10}},
		"search":    {ListOptions: fleet.ListOptions{PerPage: 10, MatchQuery: "ChatGPT"}},
	} {
		t.Run(name, func(t *testing.T) {
			sw, _, err := ds.ListHostSoftware(ctx, h, opts)
			require.NoError(t, err)
			require.Len(t, sw, 1)
			require.Equal(t, app.TitleID, sw[0].ID)
			require.NotNil(t, sw[0].AppStoreApp)
			require.Equal(t, fleet.SoftwareInstalled, *sw[0].Status)
			require.Len(t, sw[0].InstalledVersions, 1)
			require.Equal(t, "1.2025.1", sw[0].InstalledVersions[0].Version)
			require.Equal(t, "programs", sw[0].InstalledVersions[0].Source)
		})
	}
}

func testStoreHostSoftwareSelfServiceLaterVersion(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, v1 := newStoreTestApp(t, ds, "fleet", false)
	h := newStoreTestHost(t, ds, "h", &team.ID)
	v2, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "ChatGPT", BundleIdentifier: "OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0",
		AdamID: storeTestAdamID, Platform: fleet.WindowsPlatform, VersionName: "Beta",
		SelfService:   true,
		InstallScript: new("install $MICROSOFT_STORE_ID"), UninstallScript: new("uninstall $PACKAGE_ID"),
	}, &team.ID, nil)
	require.NoError(t, err)
	require.NotEqual(t, v1.AppTeamID, v2.AppTeamID)

	// scope the first-added version to a label the host isn't in, so the host gets the self-service one
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "store-v1-only", Query: "select 1"})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO vpp_app_team_labels (vpp_app_team_id, label_id, exclude) VALUES (?, ?, 0)`, v1.AppTeamID, label.ID)
		return err
	})

	// a self-service install of that version is listed even though the first-added version isn't self-service
	execID := storeInstall(t, ds, h.ID, v2.AppTeamID, fleet.HostSoftwareInstallOptions{SelfService: true})
	sw, _, err := ds.ListHostSoftware(ctx, h, fleet.HostSoftwareTitleListOptions{
		SelfServiceOnly: true, IncludeAvailableForInstall: true, IsMDMEnrolled: false,
		ListOptions: fleet.ListOptions{PerPage: 10},
	})
	require.NoError(t, err)
	require.Len(t, sw, 1)
	require.Equal(t, v1.TitleID, sw[0].ID)
	require.NotNil(t, sw[0].AppStoreApp)
	require.NotNil(t, sw[0].AppStoreApp.LastInstall)
	require.Equal(t, execID, sw[0].AppStoreApp.LastInstall.InstallUUID)
}

func testStorePolicyResetKeepsSuccessTime(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, app := newStoreTestApp(t, ds, "fleet", false)
	h := newStoreTestHost(t, ds, "h", &team.ID)
	policy, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{Name: "p", Query: "SELECT 1"})
	require.NoError(t, err)

	execID := storeInstall(t, ds, h.ID, app.AppTeamID, fleet.HostSoftwareInstallOptions{PolicyID: &policy.ID})
	storeInstallResult(t, ds, h.ID, execID, 0, nil)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_software_installs SET updated_at = NOW(6) - INTERVAL 2 HOUR WHERE execution_id = ?`, execID)
		return err
	})
	recent, err := ds.MapStoreAppTitlesRecentlyInstalled(ctx, h.ID, 3600)
	require.NoError(t, err)
	require.Empty(t, recent)

	// a continuous re-fire resets the policy's attempts, which mustn't make the old success look recent
	require.NoError(t, ds.ResetPolicyAutomationRetryAttemptsForHost(ctx, h.ID, []uint{policy.ID}))
	require.Equal(t, 0, *storeTestReadHSI(t, ds, execID).AttemptNumber)
	recent, err = ds.MapStoreAppTitlesRecentlyInstalled(ctx, h.ID, 3600)
	require.NoError(t, err)
	require.Empty(t, recent)
}

func testStoreHostSoftwareDeletedVersionHistory(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, v1 := newStoreTestApp(t, ds, "fleet", false)
	h := newStoreTestHost(t, ds, "h", &team.ID)
	v2, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "ChatGPT", BundleIdentifier: "OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0",
		AdamID: storeTestAdamID, Platform: fleet.WindowsPlatform, VersionName: "Beta",
		SelfService:   true,
		InstallScript: new("install $MICROSOFT_STORE_ID"), UninstallScript: new("uninstall $PACKAGE_ID"),
	}, &team.ID, nil)
	require.NoError(t, err)

	execID := storeInstall(t, ds, h.ID, v1.AppTeamID, fleet.HostSoftwareInstallOptions{})
	storeInstallResult(t, ds, h.ID, execID, 0, nil)
	require.NoError(t, ds.DeleteVPPAppFromTeam(ctx, &team.ID, fleet.VPPAppID{AdamID: storeTestAdamID, Platform: fleet.WindowsPlatform}, &v1.AppTeamID))

	// the install from the deleted version stays the app's last install, with the remaining version's settings
	for name, opts := range map[string]fleet.HostSoftwareTitleListOptions{
		"library":      {IncludeAvailableForInstall: true, ListOptions: fleet.ListOptions{PerPage: 10}},
		"self-service": {SelfServiceOnly: true, IncludeAvailableForInstall: true, ListOptions: fleet.ListOptions{PerPage: 10}},
	} {
		t.Run(name, func(t *testing.T) {
			sw, _, err := ds.ListHostSoftware(ctx, h, opts)
			require.NoError(t, err)
			require.Len(t, sw, 1)
			require.Equal(t, v2.TitleID, sw[0].ID)
			require.NotNil(t, sw[0].AppStoreApp)
			require.True(t, ptr.ValOrZero(sw[0].AppStoreApp.SelfService))
			require.NotNil(t, sw[0].AppStoreApp.LastInstall)
			require.Equal(t, execID, sw[0].AppStoreApp.LastInstall.InstallUUID)
			require.Equal(t, fleet.SoftwareInstalled, *sw[0].Status)
		})
	}
}
