package mysql

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestMicrosoftStoreDelivery(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"InstallActivationAndDetails", testMicrosoftStoreInstallActivationAndDetails},
		{"UninstallActivationAndDetails", testMicrosoftStoreUninstallActivationAndDetails},
		{"Cancel", testMicrosoftStoreCancel},
		{"UpcomingList", testMicrosoftStoreUpcomingList},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

type storeDeliveryFixture struct {
	host *fleet.Host
	app  *fleet.VPPApp
}

func newStoreDeliveryFixture(t *testing.T, ds *Datastore) storeDeliveryFixture {
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "store fleet"})
	require.NoError(t, err)
	host := test.NewHost(t, ds, "win1", "1", "win1key", "win1uuid", time.Now(), test.WithPlatform("windows"))
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))

	app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "ChatGPT", BundleIdentifier: "OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0",
		AdamID: "9PLM9XGG6VKS", Platform: fleet.WindowsPlatform,
		InstallScript: new("install $MICROSOFT_STORE_ID"), UninstallScript: new("uninstall $PACKAGE_ID"),
		PreInstallQuery: new("SELECT 1;"), PostInstallScript: new("post $PACKAGE_ID"),
	}, &team.ID, nil)
	require.NoError(t, err)
	return storeDeliveryFixture{host: host, app: app}
}

// queueStoreActivity inserts a Microsoft Store queue row the way the queue helper does and activates the host's queue.
func queueStoreActivity(t *testing.T, ds *Datastore, hostID, vppAppTeamID uint, activityType string, withRetries bool) string {
	ctx := t.Context()
	execID := uuid.NewString()
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx, `
INSERT INTO upcoming_activities (host_id, priority, user_id, fleet_initiated, activity_type, execution_id, payload)
VALUES (?, 0, NULL, 0, ?, ?, JSON_OBJECT('installer_filename', '', 'version', 'Latest',
	'software_title_name', 'ChatGPT', 'self_service', 0, 'with_retries', ?))`,
			hostID, activityType, execID, withRetries)
		if err != nil {
			return err
		}
		uaID, _ := res.LastInsertId()
		_, err = q.ExecContext(ctx, `INSERT INTO software_install_upcoming_activities (upcoming_activity_id, vpp_app_team_id) VALUES (?, ?)`,
			uaID, vppAppTeamID)
		return err
	})
	require.NoError(t, ds.ActivateNextUpcomingActivityForHost(ctx, hostID, ""))
	return execID
}

type storeHSIRow struct {
	SoftwareInstallerID *uint   `db:"software_installer_id"`
	VPPAppTeamID        *uint   `db:"vpp_app_team_id"`
	InstallerFilename   string  `db:"installer_filename"`
	Version             string  `db:"version"`
	SoftwareTitleID     *uint   `db:"software_title_id"`
	SoftwareTitleName   *string `db:"software_title_name"`
	AttemptNumber       *int    `db:"attempt_number"`
	Uninstall           bool    `db:"uninstall"`
	Canceled            bool    `db:"canceled"`
}

func readStoreHSI(t *testing.T, ds *Datastore, execID string) storeHSIRow {
	var row storeHSIRow
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &row, `SELECT software_installer_id, vpp_app_team_id, installer_filename, version,
			software_title_id, software_title_name, attempt_number, uninstall, canceled
			FROM host_software_installs WHERE execution_id = ?`, execID)
	})
	return row
}

func testMicrosoftStoreInstallActivationAndDetails(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	f := newStoreDeliveryFixture(t, ds)

	exec1 := queueStoreActivity(t, ds, f.host.ID, f.app.AppTeamID, "software_install", true)
	exec2 := queueStoreActivity(t, ds, f.host.ID, f.app.AppTeamID, "software_install", true)

	// first is active, with the version and title copied over
	row := readStoreHSI(t, ds, exec1)
	require.Nil(t, row.SoftwareInstallerID)
	require.Equal(t, &f.app.AppTeamID, row.VPPAppTeamID)
	require.Empty(t, row.InstallerFilename)
	require.Equal(t, "Latest", row.Version)
	require.Equal(t, &f.app.TitleID, row.SoftwareTitleID)
	require.Equal(t, "ChatGPT", *row.SoftwareTitleName)
	require.Equal(t, new(1), row.AttemptNumber)

	// details for the active and the queued row come from the version
	for _, execID := range []string{exec1, exec2} {
		d, err := ds.GetSoftwareInstallDetails(ctx, execID)
		require.NoError(t, err)
		require.Equal(t, f.host.ID, d.HostID)
		require.Zero(t, d.InstallerID)
		require.Equal(t, "install $MICROSOFT_STORE_ID", d.InstallScript)
		require.Equal(t, "uninstall $PACKAGE_ID", d.UninstallScript)
		require.Equal(t, "post $PACKAGE_ID", d.PostInstallScript)
		require.Equal(t, "SELECT 1;", d.PreInstallCondition)
		require.Equal(t, &f.app.AppTeamID, d.VPPAppTeamID)
		require.Equal(t, "9PLM9XGG6VKS", d.AppStoreID)
		require.Equal(t, "OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0", d.PackageFamilyName)
	}

	storeID, pfn, err := ds.GetMicrosoftStoreAppForExecution(ctx, exec1)
	require.NoError(t, err)
	require.Equal(t, "9PLM9XGG6VKS", storeID)
	require.Equal(t, "OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0", pfn)

	// the next attempt for the same version counts the failed one
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_software_installs SET install_script_exit_code = 1 WHERE execution_id = ?`, exec1)
		return err
	})
	require.NoError(t, ds.ActivateNextUpcomingActivityForHost(ctx, f.host.ID, exec1))
	row = readStoreHSI(t, ds, exec2)
	require.Equal(t, new(2), row.AttemptNumber)

	// a canceled row has no details
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_software_installs SET canceled = 1 WHERE execution_id = ?`, exec2)
		return err
	})
	_, err = ds.GetSoftwareInstallDetails(ctx, exec2)
	require.True(t, fleet.IsNotFound(err))
}

func testMicrosoftStoreUninstallActivationAndDetails(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	f := newStoreDeliveryFixture(t, ds)

	execInstall := queueStoreActivity(t, ds, f.host.ID, f.app.AppTeamID, "software_install", false)
	execUninstall := queueStoreActivity(t, ds, f.host.ID, f.app.AppTeamID, "software_uninstall", false)

	// queued uninstall reads through the queue row
	title, displayName, selfService, appStoreID, versionName, err := ds.GetDetailsForUninstallFromExecutionID(ctx, execUninstall)
	require.NoError(t, err)
	require.Equal(t, "ChatGPT", title)
	require.Equal(t, fleet.DefaultAppStoreAppVersionName, versionName)
	require.Nil(t, displayName)
	require.False(t, selfService)
	require.Equal(t, new("9PLM9XGG6VKS"), appStoreID)

	// an install has no uninstall details, and isn't a Store uninstall execution
	_, _, _, _, _, err = ds.GetDetailsForUninstallFromExecutionID(ctx, execInstall)
	require.Error(t, err)

	// finish the install, which activates the uninstall
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_software_installs SET install_script_exit_code = 0 WHERE execution_id = ?`, execInstall)
		return err
	})
	require.NoError(t, ds.ActivateNextUpcomingActivityForHost(ctx, f.host.ID, execInstall))

	row := readStoreHSI(t, ds, execUninstall)
	require.True(t, row.Uninstall)
	require.Nil(t, row.SoftwareInstallerID)
	require.Equal(t, &f.app.AppTeamID, row.VPPAppTeamID)
	require.Equal(t, &f.app.TitleID, row.SoftwareTitleID)

	script, err := ds.GetHostScriptExecutionResult(ctx, execUninstall)
	require.NoError(t, err)
	require.Equal(t, "uninstall $PACKAGE_ID", script.ScriptContents)

	storeID, pfn, err := ds.GetMicrosoftStoreAppForExecution(ctx, execUninstall)
	require.NoError(t, err)
	require.Equal(t, "9PLM9XGG6VKS", storeID)
	require.Equal(t, "OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0", pfn)

	_, _, _, appStoreID, _, err = ds.GetDetailsForUninstallFromExecutionID(ctx, execUninstall)
	require.NoError(t, err)
	require.Equal(t, new("9PLM9XGG6VKS"), appStoreID)

	// after the version is deleted, the active uninstall stays readable with an empty Store ID
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM vpp_apps_teams WHERE id = ?`, f.app.AppTeamID)
		return err
	})
	title, _, _, appStoreID, _, err = ds.GetDetailsForUninstallFromExecutionID(ctx, execUninstall)
	require.NoError(t, err)
	require.Equal(t, "ChatGPT", title)
	require.Equal(t, new(""), appStoreID)

	storeID, pfn, err = ds.GetMicrosoftStoreAppForExecution(ctx, execUninstall)
	require.NoError(t, err)
	require.Empty(t, storeID)
	require.Empty(t, pfn)

	// an unknown execution isn't a Store one
	_, _, err = ds.GetMicrosoftStoreAppForExecution(ctx, uuid.NewString())
	require.True(t, fleet.IsNotFound(err))
}

func testMicrosoftStoreCancel(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	f := newStoreDeliveryFixture(t, ds)

	execActive := queueStoreActivity(t, ds, f.host.ID, f.app.AppTeamID, "software_install", false)
	execQueued := queueStoreActivity(t, ds, f.host.ID, f.app.AppTeamID, "software_install", false)
	execUninstall := queueStoreActivity(t, ds, f.host.ID, f.app.AppTeamID, "software_uninstall", false)

	want := fleet.ActivityTypeCanceledInstallAppStoreApp{
		HostID:          f.host.ID,
		HostDisplayName: f.host.DisplayName(),
		SoftwareTitle:   "ChatGPT",
		SoftwareTitleID: f.app.TitleID,
		VersionName:     fleet.DefaultAppStoreAppVersionName,
		HostPlatform:    f.host.Platform,
	}

	act, err := ds.CancelHostUpcomingActivity(ctx, f.host.ID, execQueued)
	require.NoError(t, err)
	require.Equal(t, want, act)

	act, err = ds.CancelHostUpcomingActivity(ctx, f.host.ID, execActive)
	require.NoError(t, err)
	require.Equal(t, want, act)
	require.True(t, readStoreHSI(t, ds, execActive).Canceled)

	// canceling the install activated the uninstall
	act, err = ds.CancelHostUpcomingActivity(ctx, f.host.ID, execUninstall)
	require.NoError(t, err)
	require.Equal(t, fleet.ActivityCanceledUninstallAppStoreApp{
		HostID:          f.host.ID,
		HostDisplayName: f.host.DisplayName(),
		SoftwareTitle:   "ChatGPT",
		SoftwareTitleID: f.app.TitleID,
		VersionName:     fleet.DefaultAppStoreAppVersionName,
	}, act)
	require.True(t, readStoreHSI(t, ds, execUninstall).Canceled)
}

func testMicrosoftStoreUpcomingList(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	f := newStoreDeliveryFixture(t, ds)

	execInstall := queueStoreActivity(t, ds, f.host.ID, f.app.AppTeamID, "software_install", false)
	execUninstall := queueStoreActivity(t, ds, f.host.ID, f.app.AppTeamID, "software_uninstall", false)

	acts, _, err := ds.ListHostUpcomingActivities(ctx, f.host.ID, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, acts, 2)

	require.Equal(t, execInstall, acts[0].UUID)
	require.Equal(t, fleet.ActivityInstalledAppStoreApp{}.ActivityName(), acts[0].Type)
	var install fleet.ActivityInstalledAppStoreApp
	require.NoError(t, json.Unmarshal(*acts[0].Details, &install))
	require.Equal(t, fleet.ActivityInstalledAppStoreApp{
		HostID:          f.host.ID,
		HostDisplayName: f.host.DisplayName(),
		SoftwareTitle:   "ChatGPT",
		AppStoreID:      "9PLM9XGG6VKS",
		InstallUUID:     execInstall,
		Status:          "pending_install",
		HostPlatform:    "windows",
	}, install)

	require.Equal(t, execUninstall, acts[1].UUID)
	require.Equal(t, fleet.ActivityUninstalledAppStoreApp{}.ActivityName(), acts[1].Type)
	var uninstall fleet.ActivityUninstalledAppStoreApp
	require.NoError(t, json.Unmarshal(*acts[1].Details, &uninstall))
	require.Equal(t, fleet.ActivityUninstalledAppStoreApp{
		HostID:          f.host.ID,
		HostDisplayName: f.host.DisplayName(),
		SoftwareTitle:   "ChatGPT",
		AppStoreID:      "9PLM9XGG6VKS",
		ExecutionID:     execUninstall,
		Status:          "pending_uninstall",
		HostPlatform:    "windows",
	}, uninstall)
}
