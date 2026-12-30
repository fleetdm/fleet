package mysql

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/WatchBeam/clock"
	"github.com/fleetdm/fleet/v4/server/fleet"
	notifications_api "github.com/fleetdm/fleet/v4/server/notifications/api"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestPatchNotifications(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"ExistsForApp", testPatchNotificationExistsForApp},
		{"DisplayedExistsForApp", testPatchNotificationDisplayedExistsForApp},
		{"AddAndListApps", testPatchNotificationAddAndListApps},
		{"AppInstallStatuses", testPatchNotificationAppInstallStatuses},
		{"ListAppsForNotifications", testPatchNotificationListAppsForNotifications},
		{"DeleteApps", testPatchNotificationDeleteApps},
		{"FailWithNoApps", testPatchNotificationFailWithNoApps},
		{"InstallAt", testPatchNotificationInstallAt},
		{"ListDue", testPatchNotificationListDue},
		{"HostPatchDeadlineAt", testPatchNotificationHostPatchDeadlineAt},
		{"PolicyOptionChanged", testPatchNotificationPolicyOptionChanged},
		{"HostTransfer", testPatchNotificationHostTransfer},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func newPatchNotification(t *testing.T, ds *Datastore, hostID uint, status string, attemptCount uint) string {
	t.Helper()
	notificationUUID := uuid.NewString()
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(context.Background(), `
			INSERT INTO notifications_end_user (uuid, host_id, status, kind, payload, attempt_count, expires_at)
			VALUES (?, ?, ?, ?, '{}', ?, NOW(6) + INTERVAL 1 DAY)`,
			notificationUUID, hostID, status, fleet.PatchNotificationKind, attemptCount); err != nil {
			return err
		}
		_, err := q.ExecContext(context.Background(),
			`INSERT INTO patch_notifications (notification_uuid) VALUES (?)`, notificationUUID)
		return err
	})
	return notificationUUID
}

// newPatchDeadlinePolicy returns a policy with patch_deadline set as given, or notify_before_patching
// when not, for a notification app to point at.
func newPatchDeadlinePolicy(t *testing.T, ds *Datastore, name string, deadline bool) uint {
	t.Helper()
	policy, err := ds.NewGlobalPolicy(t.Context(), nil, fleet.PolicyPayload{Name: name, Query: "SELECT 1"})
	require.NoError(t, err)
	setPolicyPatchDeadline(t, ds, policy.ID, deadline)
	return policy.ID
}

func setPolicyPatchDeadline(t *testing.T, ds *Datastore, policyID uint, deadline bool) {
	t.Helper()
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), `UPDATE policies SET patch_deadline = ?, notify_before_patching = ? WHERE id = ?`,
			deadline, !deadline, policyID)
		return err
	})
}

func newTestSoftwareTitle(t *testing.T, ds *Datastore, name string) uint {
	t.Helper()
	var titleID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(context.Background(),
			`INSERT INTO software_titles (name, source) VALUES (?, 'apps')`, name); err != nil {
			return err
		}
		return sqlx.GetContext(context.Background(), q, &titleID,
			`SELECT id FROM software_titles WHERE name = ? AND source = 'apps'`, name)
	})
	return titleID
}

func testPatchNotificationExistsForApp(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "exists-host", "", "exists-key", "exists-uuid", time.Now())

	// A pending or dispatched notification has not queued its install requests yet, so a second
	// app-open skip for one of its software titles is dropped. A failed, expired or acted
	// notification will not queue them, so a later skip creates a new notification instead.
	stillCounts := map[string]bool{
		notifications_api.EndUserNotificationPending:    true,
		notifications_api.EndUserNotificationDispatched: true,
		notifications_api.EndUserNotificationFailed:     false,
		notifications_api.EndUserNotificationExpired:    false,
		notifications_api.EndUserNotificationActed:      false,
	}

	for status, wantExists := range stillCounts {
		titleID := newTestSoftwareTitle(t, ds, "app-"+status)
		notificationUUID := newPatchNotification(t, ds, host.ID, status, 0)
		require.NoError(t, ds.AddPatchNotificationApp(ctx, notificationUUID,
			fleet.PatchNotificationApp{SoftwareTitleID: titleID}))

		exists, err := ds.PatchNotificationExistsForApp(ctx, host.ID, titleID)
		require.NoError(t, err)
		require.Equal(t, wantExists, exists, "status %s", status)

		// a notification is only ever for one host, so the same app on another
		// host is not listed by this notification
		otherHost := test.NewHost(t, ds, "other-host-"+status, "", "key-"+status, "uuid-"+status, time.Now())
		exists, err = ds.PatchNotificationExistsForApp(ctx, otherHost.ID, titleID)
		require.NoError(t, err)
		require.False(t, exists)
	}

	// a software title no notification lists at all is not reported as existing
	exists, err := ds.PatchNotificationExistsForApp(ctx, host.ID, newTestSoftwareTitle(t, ds, "unlisted"))
	require.NoError(t, err)
	require.False(t, exists)
}

func testPatchNotificationDisplayedExistsForApp(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "displayed-host", "", "displayed-key", "displayed-uuid", time.Now())

	// Only a dispatched notification the end user has seen is counting down to an install. One that
	// has not displayed has no deadline, and an acted one has already queued what it is going to.
	cases := []struct {
		name       string
		status     string
		displayed  bool
		wantExists bool
	}{
		{"a dispatched notification the end user has seen is found for the app", notifications_api.EndUserNotificationDispatched, true, true},
		{"a dispatched notification nobody has seen is not found", notifications_api.EndUserNotificationDispatched, false, false},
		{"a pending notification is not found", notifications_api.EndUserNotificationPending, false, false},
		{"an acted notification is not found", notifications_api.EndUserNotificationActed, true, false},
	}

	for _, c := range cases {
		titleID := newTestSoftwareTitle(t, ds, "displayed-app-"+c.name)
		notificationUUID := newPatchNotification(t, ds, host.ID, c.status, 0)
		require.NoError(t, ds.AddPatchNotificationApp(ctx, notificationUUID,
			fleet.PatchNotificationApp{SoftwareTitleID: titleID}))
		if c.displayed {
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx,
					`UPDATE notifications_end_user SET displayed_at = NOW(6) WHERE uuid = ?`, notificationUUID)
				return err
			})
		}

		exists, err := ds.DisplayedPatchNotificationExistsForApp(ctx, host.ID, titleID)
		require.NoError(t, err)
		require.Equal(t, c.wantExists, exists, c.name)
	}

	// a software title no notification lists at all is not reported as existing
	exists, err := ds.DisplayedPatchNotificationExistsForApp(ctx, host.ID, newTestSoftwareTitle(t, ds, "displayed-unlisted"))
	require.NoError(t, err)
	require.False(t, exists)
}

func testPatchNotificationAddAndListApps(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "apps-host", "", "apps-key", "apps-uuid", time.Now())
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "patch-notification-team"})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))

	user, err := ds.NewUser(ctx, &fleet.User{
		Name: "Admin", Password: []byte("p4ssw0rd.123"), Email: "patch-notifications@example.com",
		GlobalRole: new(fleet.RoleAdmin),
	})
	require.NoError(t, err)

	installerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript: "echo", Filename: "app.pkg", StorageID: uuid.NewString(),
		Title: "Notified App", Version: "1.0.0", Source: "apps", Platform: "darwin",
		UserID: user.ID, TeamID: &team.ID, ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	// MatchOrCreateSoftwareInstaller creates the software title too
	var titleID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &titleID,
			`SELECT title_id FROM software_installers WHERE id = ?`, installerID)
	})

	policy, err := ds.NewTeamPolicy(ctx, team.ID, &user.ID, fleet.PolicyPayload{Name: "notify", Query: "SELECT 1;"})
	require.NoError(t, err)

	notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 0)
	app := fleet.PatchNotificationApp{
		PolicyID:            &policy.ID,
		SoftwareTitleID:     titleID,
		SoftwareInstallerID: &installerID,
	}
	require.NoError(t, ds.AddPatchNotificationApp(ctx, notificationUUID, app))

	// adding the same app again does nothing rather than failing
	require.NoError(t, ds.AddPatchNotificationApp(ctx, notificationUUID, app))

	// the host's fleet has no display name or icon for this software title, so display_name falls
	// back to the software title's name
	apps, err := ds.ListPatchNotificationApps(ctx, notificationUUID)
	require.NoError(t, err)
	require.Len(t, apps, 1)
	require.Equal(t, titleID, apps[0].SoftwareTitleID)
	require.NotNil(t, apps[0].PolicyID)
	require.Equal(t, policy.ID, *apps[0].PolicyID)
	require.NotNil(t, apps[0].SoftwareInstallerID)
	require.Equal(t, installerID, *apps[0].SoftwareInstallerID)
	require.Equal(t, "Notified App", apps[0].Name)
	require.Equal(t, "Notified App", apps[0].DisplayName)
	require.Nil(t, apps[0].DisplayNameOverride)
	require.False(t, apps[0].HasIcon)
	// created_at is what tells a later install that the app no longer needs updating
	require.WithinDuration(t, time.Now().UTC(), apps[0].CreatedAt, time.Minute)

	// give the software title a display name and an icon in the host's fleet
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO software_title_display_names (team_id, software_title_id, display_name) VALUES (?, ?, ?)`,
			team.ID, titleID, "Notified App (renamed)")
		return err
	})
	_, err = ds.CreateOrUpdateSoftwareTitleIcon(ctx, &fleet.UploadSoftwareTitleIconPayload{
		TitleID: titleID, TeamID: team.ID, StorageID: uuid.NewString(), Filename: "icon.png",
	})
	require.NoError(t, err)

	apps, err = ds.ListPatchNotificationApps(ctx, notificationUUID)
	require.NoError(t, err)
	require.Len(t, apps, 1)
	require.Equal(t, "Notified App (renamed)", apps[0].DisplayName)
	require.NotNil(t, apps[0].DisplayNameOverride)
	require.Equal(t, "Notified App (renamed)", *apps[0].DisplayNameOverride)
	require.True(t, apps[0].HasIcon)
	require.False(t, apps[0].UpdatedInInventory)

	// An override explicitly equal to the raw title must still be captured as
	// an override; the write site uses DisplayNameOverride (not a DisplayName
	// vs Name comparison) so the admin's pinned value survives the FE's
	// WELL_KNOWN normalization.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE software_title_display_names SET display_name = ? WHERE team_id = ? AND software_title_id = ?`,
			"Notified App", team.ID, titleID)
		return err
	})
	apps, err = ds.ListPatchNotificationApps(ctx, notificationUUID)
	require.NoError(t, err)
	require.Len(t, apps, 1)
	require.Equal(t, "Notified App", apps[0].DisplayName)
	require.NotNil(t, apps[0].DisplayNameOverride)
	require.Equal(t, "Notified App", *apps[0].DisplayNameOverride)

	// Restore the renamed override so later cases below see the expected state.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE software_title_display_names SET display_name = ? WHERE team_id = ? AND software_title_id = ?`,
			"Notified App (renamed)", team.ID, titleID)
		return err
	})

	// set the app as updated in inventory, the listed app should report it
	require.NoError(t, ds.SetPatchNotificationAppsUpdatedInInventory(ctx, notificationUUID, []uint{titleID}))
	apps, err = ds.ListPatchNotificationApps(ctx, notificationUUID)
	require.NoError(t, err)
	require.Len(t, apps, 1)
	require.True(t, apps[0].UpdatedInInventory)

	// the deleted policy is dropped from the app right away, and the app stays listed
	_, err = ds.DeleteTeamPolicies(ctx, team.ID, []uint{policy.ID})
	require.NoError(t, err)
	apps, err = ds.ListPatchNotificationApps(ctx, notificationUUID)
	require.NoError(t, err)
	require.Len(t, apps, 1)
	require.Nil(t, apps[0].PolicyID)

	// deleting the software title cascades and deletes the patch_notification_apps row
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM software_titles WHERE id = ?`, titleID)
		return err
	})
	apps, err = ds.ListPatchNotificationApps(ctx, notificationUUID)
	require.NoError(t, err)
	require.Empty(t, apps)

	// deleting the notification cascades and deletes the patch_notifications row
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM notifications_end_user WHERE uuid = ?`, notificationUUID)
		return err
	})
	var remaining int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &remaining,
			`SELECT COUNT(*) FROM patch_notifications WHERE notification_uuid = ?`, notificationUUID)
	})
	require.Zero(t, remaining)
}

func testPatchNotificationListAppsForNotifications(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	installerHost := test.NewHost(t, ds, "batch-installer-host", "", "batch-installer-key", "batch-installer-uuid", time.Now())
	noInstallerHost := test.NewHost(t, ds, "batch-no-installer-host", "", "batch-no-installer-key", "batch-no-installer-uuid", time.Now())

	user, err := ds.NewUser(ctx, &fleet.User{
		Name: "Admin", Password: []byte("p4ssw0rd.123"), Email: "patch-notification-batch@example.com",
		GlobalRole: new(fleet.RoleAdmin),
	})
	require.NoError(t, err)

	installerID, installerTitleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript: "echo", Filename: "batched.pkg", StorageID: uuid.NewString(),
		Title: "Batched App", Version: "2.0.0", Source: "apps", Platform: "darwin",
		UserID: user.ID, ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	installerNotification := newPatchNotification(t, ds, installerHost.ID, notifications_api.EndUserNotificationDispatched, 1)
	require.NoError(t, ds.AddPatchNotificationApp(ctx, installerNotification, fleet.PatchNotificationApp{
		SoftwareTitleID: installerTitleID, SoftwareInstallerID: &installerID,
	}))

	// Deleting an installer nulls patch_notification_apps.software_installer_id rather than removing
	// the row, so the app still comes back, with no installer id and no installer version.
	noInstallerTitleID := newTestSoftwareTitle(t, ds, "Uninstallable App")
	noInstallerNotification := newPatchNotification(t, ds, noInstallerHost.ID, notifications_api.EndUserNotificationDispatched, 1)
	require.NoError(t, ds.AddPatchNotificationApp(ctx, noInstallerNotification, fleet.PatchNotificationApp{
		SoftwareTitleID: noInstallerTitleID,
	}))

	// a notification listed with no apps of its own is left out of the map rather than keyed to nothing
	emptyNotification := newPatchNotification(t, ds, installerHost.ID, notifications_api.EndUserNotificationDispatched, 1)

	byNotification, err := ds.ListPatchNotificationAppsForNotifications(ctx,
		[]string{installerNotification, noInstallerNotification, emptyNotification})
	require.NoError(t, err)
	require.Len(t, byNotification, 2)
	require.NotContains(t, byNotification, emptyNotification)

	require.Len(t, byNotification[installerNotification], 1)
	installerApp := byNotification[installerNotification][0]
	require.Equal(t, installerNotification, installerApp.NotificationUUID)
	require.Equal(t, installerTitleID, installerApp.SoftwareTitleID)
	require.NotNil(t, installerApp.SoftwareInstallerID)
	require.Equal(t, installerID, *installerApp.SoftwareInstallerID)
	require.Equal(t, "2.0.0", installerApp.InstallerVersion)
	require.False(t, installerApp.InstallQueued)
	// when the app was added, which is what an install has to be newer than to count as an update
	require.WithinDuration(t, time.Now(), installerApp.CreatedAt, time.Minute)

	require.Len(t, byNotification[noInstallerNotification], 1)
	noInstallerApp := byNotification[noInstallerNotification][0]
	require.Equal(t, noInstallerNotification, noInstallerApp.NotificationUUID)
	require.Equal(t, noInstallerTitleID, noInstallerApp.SoftwareTitleID)
	require.Nil(t, noInstallerApp.SoftwareInstallerID)
	require.Empty(t, noInstallerApp.InstallerVersion)

	// install_queued, which stops a second attempt queueing the same install request
	require.NoError(t, ds.SetPatchNotificationAppsQueued(ctx, installerNotification, []uint{installerTitleID}))
	byNotification, err = ds.ListPatchNotificationAppsForNotifications(ctx, []string{installerNotification})
	require.NoError(t, err)
	require.Len(t, byNotification[installerNotification], 1)
	require.True(t, byNotification[installerNotification][0].InstallQueued)

	byNotification, err = ds.ListPatchNotificationAppsForNotifications(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, byNotification)
}

func testPatchNotificationDeleteApps(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	// a host with no fleet, since ListPatchNotificationApps joins display names on COALESCE(h.team_id, 0)
	host := test.NewHost(t, ds, "delete-apps-host", "", "delete-apps-key", "delete-apps-uuid", time.Now())
	require.Nil(t, host.TeamID)

	notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationDispatched, 1)
	updated := newTestSoftwareTitle(t, ds, "Updated App")
	stillOpen := newTestSoftwareTitle(t, ds, "Still Open App")
	for _, titleID := range []uint{updated, stillOpen} {
		require.NoError(t, ds.AddPatchNotificationApp(ctx, notificationUUID,
			fleet.PatchNotificationApp{SoftwareTitleID: titleID}))
	}

	// deleting nothing leaves the notification's apps alone
	require.NoError(t, ds.DeletePatchNotificationApps(ctx, notificationUUID, nil))
	apps, err := ds.ListPatchNotificationApps(ctx, notificationUUID)
	require.NoError(t, err)
	require.Len(t, apps, 2)

	// a software title that no longer needs updating stops being returned, so the reminder omits it
	require.NoError(t, ds.DeletePatchNotificationApps(ctx, notificationUUID, []uint{updated}))
	apps, err = ds.ListPatchNotificationApps(ctx, notificationUUID)
	require.NoError(t, err)
	require.Len(t, apps, 1)
	require.Equal(t, stillOpen, apps[0].SoftwareTitleID)

	// another notification's row for the same software title is untouched
	otherUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationDispatched, 1)
	require.NoError(t, ds.AddPatchNotificationApp(ctx, otherUUID,
		fleet.PatchNotificationApp{SoftwareTitleID: stillOpen}))
	require.NoError(t, ds.DeletePatchNotificationApps(ctx, notificationUUID, []uint{stillOpen}))
	apps, err = ds.ListPatchNotificationApps(ctx, notificationUUID)
	require.NoError(t, err)
	require.Empty(t, apps)
	apps, err = ds.ListPatchNotificationApps(ctx, otherUUID)
	require.NoError(t, err)
	require.Len(t, apps, 1)
}

func testPatchNotificationFailWithNoApps(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "fail-no-apps-host", "", "fail-no-apps-key", "fail-no-apps-uuid", time.Now())
	titleID := newTestSoftwareTitle(t, ds, "Fail No Apps App")

	newNotification := func(status string, reason *string) string {
		notificationUUID := newPatchNotification(t, ds, host.ID, status, 1)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE notifications_end_user SET last_reason = ? WHERE uuid = ?`, reason, notificationUUID)
			return err
		})
		return notificationUUID
	}
	statusAndReason := func(notificationUUID string) (string, *string) {
		var row struct {
			Status string  `db:"status"`
			Reason *string `db:"last_reason"`
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &row, `SELECT status, last_reason FROM notifications_end_user WHERE uuid = ?`, notificationUUID)
		})
		return row.Status, row.Reason
	}

	cases := []struct {
		name       string
		status     string
		reason     *string
		withApp    bool
		wantStatus string
		wantReason *string
	}{
		{"a dispatched notification with no apps fails", notifications_api.EndUserNotificationDispatched, nil, false,
			notifications_api.EndUserNotificationFailed, new(notifications_api.EndUserNotificationReasonNothingToShow)},
		{"a notification the stand-in result rescheduled fails", notifications_api.EndUserNotificationPending,
			new(notifications_api.EndUserNotificationReasonURLUnresolved), false,
			notifications_api.EndUserNotificationFailed, new(notifications_api.EndUserNotificationReasonNothingToShow)},
		{"an app that joined keeps it open", notifications_api.EndUserNotificationDispatched, nil, true,
			notifications_api.EndUserNotificationDispatched, nil},
		{"a duplicate stand-in result's reason is replaced", notifications_api.EndUserNotificationFailed,
			new(notifications_api.EndUserNotificationReasonURLUnresolved), false,
			notifications_api.EndUserNotificationFailed, new(notifications_api.EndUserNotificationReasonNothingToShow)},
		{"a notification failed for another reason keeps it", notifications_api.EndUserNotificationFailed,
			new(notifications_api.EndUserNotificationReasonCanceled), false,
			notifications_api.EndUserNotificationFailed, new(notifications_api.EndUserNotificationReasonCanceled)},
		{"an expired notification is left alone", notifications_api.EndUserNotificationExpired, nil, false,
			notifications_api.EndUserNotificationExpired, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			notificationUUID := newNotification(c.status, c.reason)
			if c.withApp {
				require.NoError(t, ds.AddPatchNotificationApp(ctx, notificationUUID, fleet.PatchNotificationApp{SoftwareTitleID: titleID}))
			}

			require.NoError(t, ds.FailPatchNotificationWithNoApps(ctx, notificationUUID))
			status, reason := statusAndReason(notificationUUID)
			require.Equal(t, c.wantStatus, status)
			require.Equal(t, c.wantReason, reason)
		})
	}
}

func testPatchNotificationInstallAt(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "install-at-host", "", "install-at-key", "install-at-uuid", time.Now())
	notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationDispatched, 1)

	// a notification nobody has seen has no deadline, which is what makes its next toast the 1 hour one
	read, err := ds.GetPatchNotification(ctx, notificationUUID)
	require.NoError(t, err)
	require.NotNil(t, read)
	require.Nil(t, read.InstallAt)

	// the first displayed_at sets install_at
	deadline := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	stored, err := ds.SetPatchNotificationInstallAt(ctx, notificationUUID, deadline)
	require.NoError(t, err)
	require.WithinDuration(t, deadline, stored, time.Second)

	read, err = ds.GetPatchNotification(ctx, notificationUUID)
	require.NoError(t, err)
	require.NotNil(t, read)
	require.NotNil(t, read.InstallAt)
	require.WithinDuration(t, deadline, *read.InstallAt, time.Second)

	// a uuid with no patch_notifications row reads as nothing rather than an error
	read, err = ds.GetPatchNotification(ctx, "no-such-notification")
	require.NoError(t, err)
	require.Nil(t, read)

	// an earlier install_at is ignored, so a duplicate script result or a retry cannot shorten the
	// lead time
	stored, err = ds.SetPatchNotificationInstallAt(ctx, notificationUUID, deadline.Add(-time.Minute))
	require.NoError(t, err)
	require.WithinDuration(t, deadline, stored, time.Second)

	// a later install_at is stored, which is how a reminder displayed late keeps its full 5 minutes
	pushedOut := deadline.Add(time.Minute)
	stored, err = ds.SetPatchNotificationInstallAt(ctx, notificationUUID, pushedOut)
	require.NoError(t, err)
	require.WithinDuration(t, pushedOut, stored, time.Second)

	// a notification with no patch_notifications row gets one inserted, so it still records an
	// install_at
	rowless := uuid.NewString()
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO notifications_end_user (uuid, host_id, status, kind, payload, expires_at)
			VALUES (?, ?, ?, ?, '{}', NOW(6) + INTERVAL 1 DAY)`,
			rowless, host.ID, notifications_api.EndUserNotificationDispatched, fleet.PatchNotificationKind)
		return err
	})
	stored, err = ds.SetPatchNotificationInstallAt(ctx, rowless, deadline)
	require.NoError(t, err)
	require.WithinDuration(t, deadline, stored, time.Second)

	// a uuid with no notification row fails the foreign key
	_, err = ds.SetPatchNotificationInstallAt(ctx, "no-such-notification", deadline)
	require.Error(t, err)
}

func testPatchNotificationListDue(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	now := time.Now().UTC()

	setInstallAt := func(notificationUUID string, installAt time.Time) {
		t.Helper()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE patch_notifications SET install_at = ? WHERE notification_uuid = ?`,
				installAt, notificationUUID)
			return err
		})
	}

	markDisplayed := func(notificationUUID string) {
		t.Helper()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`UPDATE notifications_end_user SET displayed_at = NOW(6) WHERE uuid = ?`, notificationUUID)
			return err
		})
	}

	host := test.NewHost(t, ds, "due-host", "", "due-key", "due-uuid", now)

	// a host last seen an hour ago is past its check-in window, so the batch reports it offline
	awayHost := test.NewHost(t, ds, "away-host", "", "away-key", "away-uuid", now.Add(-time.Hour))
	hostAway := newPatchNotification(t, ds, awayHost.ID, notifications_api.EndUserNotificationDispatched, 1)
	setInstallAt(hostAway, now.Add(-time.Minute))
	markDisplayed(hostAway)

	// A deadline 6 minutes out is outside the reminder window, one exactly 5 minutes out sits on its
	// edge and is included, and one already past is due to install.
	tooEarly := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationDispatched, 1)
	setInstallAt(tooEarly, now.Add(6*time.Minute))
	markDisplayed(tooEarly)
	inReminderWindow := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationDispatched, 1)
	setInstallAt(inReminderWindow, now.Add(5*time.Minute))
	markDisplayed(inReminderWindow)
	pastDeadline := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationDispatched, 1)
	setInstallAt(pastDeadline, now.Add(-time.Minute))
	markDisplayed(pastDeadline)

	// a notification that was never displayed has no deadline to count down
	noDeadline := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 0)

	// terminal notifications can no longer be patched, so they stay out of the batch
	terminal := make([]string, 0, 3)
	for _, status := range []string{
		notifications_api.EndUserNotificationActed,
		notifications_api.EndUserNotificationFailed,
		notifications_api.EndUserNotificationExpired,
	} {
		notificationUUID := newPatchNotification(t, ds, host.ID, status, 1)
		setInstallAt(notificationUUID, now.Add(-time.Minute))
		terminal = append(terminal, notificationUUID)
	}

	// a delayed reminder has a null displayed_at until it is displayed, so it stays out of the
	// batch either side of install_at
	notDisplayed := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 1)
	setInstallAt(notDisplayed, now.Add(-time.Minute))
	reminderQueued := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 1)
	setInstallAt(reminderQueued, now.Add(time.Minute))

	// an app left unhandled on an acted notification is what a pass stopping between acting and
	// queueing leaves behind, so this notification comes back to be finished
	actedUnhandled := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationActed, 1)
	setInstallAt(actedUnhandled, now.Add(-time.Minute))
	markDisplayed(actedUnhandled)
	require.NoError(t, ds.AddPatchNotificationApp(ctx, actedUnhandled, fleet.PatchNotificationApp{
		SoftwareTitleID: newTestSoftwareTitle(t, ds, "Unhandled App"),
	}))

	// every app handled, so the acted notification has nothing left to queue
	actedHandled := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationActed, 1)
	setInstallAt(actedHandled, now.Add(-time.Minute))
	markDisplayed(actedHandled)
	handledTitleID := newTestSoftwareTitle(t, ds, "Handled App")
	require.NoError(t, ds.AddPatchNotificationApp(ctx, actedHandled, fleet.PatchNotificationApp{
		SoftwareTitleID: handledTitleID,
	}))
	require.NoError(t, ds.SetPatchNotificationAppsQueued(ctx, actedHandled, []uint{handledTitleID}))

	// add an acted notification whose only unqueued app the inventory showed as updated, the notification should not be listed
	actedUpdatedInInventory := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationActed, 1)
	setInstallAt(actedUpdatedInInventory, now.Add(-time.Minute))
	markDisplayed(actedUpdatedInInventory)
	updatedInInventoryTitleID := newTestSoftwareTitle(t, ds, "Updated In Inventory App")
	require.NoError(t, ds.AddPatchNotificationApp(ctx, actedUpdatedInInventory, fleet.PatchNotificationApp{
		SoftwareTitleID: updatedInInventoryTitleID,
	}))
	require.NoError(t, ds.SetPatchNotificationAppsUpdatedInInventory(ctx, actedUpdatedInInventory, []uint{updatedInInventoryTitleID}))

	due, err := ds.ListPatchNotificationsDue(ctx, now.Add(5*time.Minute), 500)
	require.NoError(t, err)

	byUUID := make(map[string]fleet.PatchNotificationDue, len(due))
	for _, notification := range due {
		byUUID[notification.NotificationUUID] = notification
	}
	require.Len(t, byUUID, 4)
	require.NotContains(t, byUUID, tooEarly)
	require.NotContains(t, byUUID, noDeadline)
	require.NotContains(t, byUUID, reminderQueued)
	require.NotContains(t, byUUID, notDisplayed)
	require.NotContains(t, byUUID, actedHandled)
	require.NotContains(t, byUUID, actedUpdatedInInventory)
	require.Contains(t, byUUID, actedUnhandled)
	for _, notificationUUID := range terminal {
		require.NotContains(t, byUUID, notificationUUID)
	}

	require.Contains(t, byUUID, inReminderWindow)
	require.Equal(t, host.ID, byUUID[inReminderWindow].HostID)
	require.Equal(t, notifications_api.EndUserNotificationDispatched, byUUID[inReminderWindow].Status)
	require.NotNil(t, byUUID[inReminderWindow].DisplayedAt)

	require.Contains(t, byUUID, pastDeadline)
	require.NotNil(t, byUUID[pastDeadline].DisplayedAt)
	require.True(t, byUUID[pastDeadline].HostOnline, "a host seen just now is inside its check-in window")

	require.Contains(t, byUUID, hostAway)
	require.False(t, byUUID[hostAway].HostOnline)

	// the batch is ordered by deadline, so the oldest deadline is handled first
	require.Len(t, due, 4)
	require.True(t, due[0].InstallAt.Before(due[len(due)-1].InstallAt))

	// the limit caps the batch
	limited, err := ds.ListPatchNotificationsDue(ctx, now.Add(5*time.Minute), 1)
	require.NoError(t, err)
	require.Len(t, limited, 1)
}

func testPatchNotificationAppInstallStatuses(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "statuses-host", "", "statuses-key", "statuses-uuid", time.Now())
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "patch-notification-statuses-team"})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))

	user, err := ds.NewUser(ctx, &fleet.User{
		Name: "Admin", Password: []byte("p4ssw0rd.123"), Email: "patch-notification-statuses@example.com",
		GlobalRole: new(fleet.RoleAdmin),
	})
	require.NoError(t, err)

	newInstaller := func(filename string) (uint, uint) {
		installerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			InstallScript: "echo", Filename: filename, StorageID: uuid.NewString(),
			Title: "Statuses App", Version: "1.0.0", Source: "apps", Platform: "darwin",
			UserID: user.ID, TeamID: &team.ID, ValidatedLabels: &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)
		var titleID uint
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &titleID,
				`SELECT title_id FROM software_installers WHERE id = ?`, installerID)
		})
		return installerID, titleID
	}

	// A second upload adds another installer for the same title rather than overwriting the first.
	firstInstallerID, titleID := newInstaller("app.pkg")
	secondInstallerID, secondTitleID := newInstaller("app-v2.pkg")
	require.Equal(t, titleID, secondTitleID, "both uploads are the same software title")

	// status is a generated column, so the exit code that produces it is what gets written
	addInstall := func(installerID uint, installScriptExitCode *int, updatedAt time.Time, canceled bool) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
				INSERT INTO host_software_installs
					(execution_id, host_id, software_installer_id, install_script_exit_code, canceled, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)`,
				uuid.NewString(), host.ID, installerID, installScriptExitCode, canceled, updatedAt, updatedAt)
			return err
		})
	}
	installed, failed := new(0), new(1)

	notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationActed, 1)
	require.NoError(t, ds.AddPatchNotificationApp(ctx, notificationUUID, fleet.PatchNotificationApp{
		SoftwareTitleID: titleID, SoftwareInstallerID: &firstInstallerID,
	}))

	var appJoinedAt time.Time
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &appJoinedAt,
			`SELECT created_at FROM patch_notification_apps WHERE notification_uuid = ?`, notificationUUID)
	})

	// an app Fleet has not recorded an install for reports nothing
	statuses, err := ds.ListPatchNotificationAppInstallStatuses(ctx, notificationUUID)
	require.NoError(t, err)
	require.Empty(t, statuses)

	// an install that finished before the app joined belongs to an earlier patch
	addInstall(firstInstallerID, installed, appJoinedAt.Add(-time.Minute), false)
	statuses, err = ds.ListPatchNotificationAppInstallStatuses(ctx, notificationUUID)
	require.NoError(t, err)
	require.Empty(t, statuses)

	// the install this notification queued reports its status
	addInstall(firstInstallerID, failed, appJoinedAt.Add(time.Minute), false)
	statuses, err = ds.ListPatchNotificationAppInstallStatuses(ctx, notificationUUID)
	require.NoError(t, err)
	require.Equal(t, map[uint]fleet.SoftwareInstallerStatus{titleID: fleet.SoftwareInstallFailed}, statuses)

	// an install against a different installer id for the title still patched the same app
	addInstall(secondInstallerID, installed, appJoinedAt.Add(2*time.Minute), false)
	statuses, err = ds.ListPatchNotificationAppInstallStatuses(ctx, notificationUUID)
	require.NoError(t, err)
	require.Equal(t, map[uint]fleet.SoftwareInstallerStatus{titleID: fleet.SoftwareInstalled}, statuses)

	// a cancelled install is reported so the app stops waiting on it
	addInstall(secondInstallerID, nil, appJoinedAt.Add(3*time.Minute), true)
	statuses, err = ds.ListPatchNotificationAppInstallStatuses(ctx, notificationUUID)
	require.NoError(t, err)
	require.Equal(t, map[uint]fleet.SoftwareInstallerStatus{titleID: "canceled_install"}, statuses)

	// a skip reads as a failed install, but it belongs to a policy run rather than this notification
	skippedAt := appJoinedAt.Add(4 * time.Minute)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO host_software_installs
				(execution_id, host_id, software_installer_id, pre_install_query_output,
				override_pre_install_query, created_at, updated_at)
			VALUES (?, ?, ?, '', 1, ?, ?)`,
			uuid.NewString(), host.ID, secondInstallerID, skippedAt, skippedAt)
		return err
	})
	statuses, err = ds.ListPatchNotificationAppInstallStatuses(ctx, notificationUUID)
	require.NoError(t, err)
	require.Equal(t, map[uint]fleet.SoftwareInstallerStatus{titleID: "canceled_install"}, statuses)

	// uninstalling the app marks its installs removed, which nulls host_software_installs.status,
	// so the patch's own outcome has to keep reporting from execution_status
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_software_installs SET removed = 1 WHERE host_id = ?`, host.ID)
		return err
	})
	statuses, err = ds.ListPatchNotificationAppInstallStatuses(ctx, notificationUUID)
	require.NoError(t, err)
	require.Equal(t, map[uint]fleet.SoftwareInstallerStatus{titleID: "canceled_install"}, statuses)

	// add an install carrying the app open query that ran with the app closed, the app should report installed
	installedWithAppOpenQueryAt := appJoinedAt.Add(5 * time.Minute)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO host_software_installs
				(execution_id, host_id, software_installer_id, pre_install_query_output, install_script_exit_code,
				override_pre_install_query, created_at, updated_at)
			VALUES (?, ?, ?, '1', 0, 1, ?, ?)`,
			uuid.NewString(), host.ID, secondInstallerID, installedWithAppOpenQueryAt, installedWithAppOpenQueryAt)
		return err
	})
	statuses, err = ds.ListPatchNotificationAppInstallStatuses(ctx, notificationUUID)
	require.NoError(t, err)
	require.Equal(t, map[uint]fleet.SoftwareInstallerStatus{titleID: fleet.SoftwareInstalled}, statuses)
}

func testPatchNotificationHostPatchDeadlineAt(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "deadline-host", "", "deadline-key", "deadline-uuid", time.Now())
	otherHost := test.NewHost(t, ds, "deadline-other-host", "", "deadline-other-key", "deadline-other-uuid", time.Now())
	policyID := newPatchDeadlinePolicy(t, ds, "deadline-at-policy", true)

	newRow := func(hostID uint, kind, status string, nextAttemptAt time.Time) string {
		notificationUUID := uuid.NewString()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx, `
				INSERT INTO notifications_end_user (uuid, host_id, status, kind, payload, next_attempt_at, expires_at)
				VALUES (?, ?, ?, ?, '{}', ?, NOW(6) + INTERVAL 7 DAY)`,
				notificationUUID, hostID, status, kind, nextAttemptAt); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `INSERT INTO patch_notifications (notification_uuid) VALUES (?)`, notificationUUID)
			return err
		})
		require.NoError(t, ds.AddPatchNotificationApp(ctx, notificationUUID, fleet.PatchNotificationApp{
			PolicyID: &policyID, SoftwareTitleID: newTestSoftwareTitle(t, ds, notificationUUID),
		}))
		return notificationUUID
	}

	at, err := ds.GetHostPatchDeadlineAt(ctx, host.ID)
	require.NoError(t, err)
	require.Nil(t, at)

	// rows that don't count: a notify patch row, rows that are no longer open, and another host's row
	soon := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	newRow(host.ID, fleet.PatchNotificationKind, notifications_api.EndUserNotificationPending, soon)
	for _, status := range []string{
		notifications_api.EndUserNotificationActed,
		notifications_api.EndUserNotificationFailed,
		notifications_api.EndUserNotificationExpired,
	} {
		newRow(host.ID, fleet.PatchDeadlineNotificationKind, status, soon)
	}
	newRow(otherHost.ID, fleet.PatchDeadlineNotificationKind, notifications_api.EndUserNotificationPending, soon)
	at, err = ds.GetHostPatchDeadlineAt(ctx, host.ID)
	require.NoError(t, err)
	require.Nil(t, at)

	// a pending row's deadline is 1 hour after its first attempt
	later := soon.Add(48 * time.Hour)
	laterUUID := newRow(host.ID, fleet.PatchDeadlineNotificationKind, notifications_api.EndUserNotificationPending, later)
	at, err = ds.GetHostPatchDeadlineAt(ctx, host.ID)
	require.NoError(t, err)
	require.NotNil(t, at)
	require.WithinDuration(t, later.Add(time.Hour), *at, time.Second)

	// the earliest of two open rows wins
	earlierUUID := newRow(host.ID, fleet.PatchDeadlineNotificationKind, notifications_api.EndUserNotificationDispatched, soon)
	at, err = ds.GetHostPatchDeadlineAt(ctx, host.ID)
	require.NoError(t, err)
	require.NotNil(t, at)
	require.WithinDuration(t, soon.Add(time.Hour), *at, time.Second)

	// install_at takes over once the toast has displayed, even when it is later than the other row
	installAt := later.Add(24 * time.Hour)
	_, err = ds.SetPatchNotificationInstallAt(ctx, earlierUUID, installAt)
	require.NoError(t, err)
	at, err = ds.GetHostPatchDeadlineAt(ctx, host.ID)
	require.NoError(t, err)
	require.NotNil(t, at)
	require.WithinDuration(t, later.Add(time.Hour), *at, time.Second)

	_, err = ds.SetPatchNotificationInstallAt(ctx, laterUUID, installAt.Add(time.Hour))
	require.NoError(t, err)
	at, err = ds.GetHostPatchDeadlineAt(ctx, host.ID)
	require.NoError(t, err)
	require.NotNil(t, at)
	require.WithinDuration(t, installAt, *at, time.Second)

	// a row with no app left to patch has no deadline
	earlierApps, err := ds.ListPatchNotificationApps(ctx, earlierUUID)
	require.NoError(t, err)
	require.Len(t, earlierApps, 1)
	require.NoError(t, ds.DeletePatchNotificationApps(ctx, earlierUUID, []uint{earlierApps[0].SoftwareTitleID}))
	at, err = ds.GetHostPatchDeadlineAt(ctx, host.ID)
	require.NoError(t, err)
	require.NotNil(t, at)
	require.WithinDuration(t, installAt.Add(time.Hour), *at, time.Second)

	// nor does one whose app's policy turned Deadline off
	setPolicyPatchDeadline(t, ds, policyID, false)
	at, err = ds.GetHostPatchDeadlineAt(ctx, host.ID)
	require.NoError(t, err)
	require.Nil(t, at)
}

func testPatchNotificationPolicyOptionChanged(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "option-host", "", "option-key", "option-uuid", time.Now())

	// A notification only patches an app while the app's policy still uses its patch option. A deleted
	// policy leaves policy_id null, which a notify notification keeps patching and a deadline one doesn't.
	cases := []struct {
		name        string
		kind        string
		deadline    bool
		change      func(policyID uint)
		wantChanged bool
	}{
		{"deadline unchanged", fleet.PatchDeadlineNotificationKind, true, nil, false},
		{"deadline turned off", fleet.PatchDeadlineNotificationKind, true, func(id uint) { setPolicyPatchDeadline(t, ds, id, false) }, true},
		{"deadline policy deleted", fleet.PatchDeadlineNotificationKind, true, func(id uint) {
			_, err := ds.DeleteGlobalPolicies(ctx, []uint{id})
			require.NoError(t, err)
		}, true},
		{"notify unchanged", fleet.PatchNotificationKind, false, nil, false},
		{"notify turned to deadline", fleet.PatchNotificationKind, false, func(id uint) { setPolicyPatchDeadline(t, ds, id, true) }, true},
		{"notify turned to patch when closed", fleet.PatchNotificationKind, false, func(id uint) {
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `UPDATE policies SET notify_before_patching = 0, patch_when_closed = 1 WHERE id = ?`, id)
				return err
			})
		}, true},
		{"notify policy deleted", fleet.PatchNotificationKind, false, func(id uint) {
			_, err := ds.DeleteGlobalPolicies(ctx, []uint{id})
			require.NoError(t, err)
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			titleID := newTestSoftwareTitle(t, ds, c.name)
			policyID := newPatchDeadlinePolicy(t, ds, c.name, c.deadline)
			notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 0)
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `UPDATE notifications_end_user SET kind = ? WHERE uuid = ?`, c.kind, notificationUUID)
				return err
			})
			require.NoError(t, ds.AddPatchNotificationApp(ctx, notificationUUID,
				fleet.PatchNotificationApp{PolicyID: &policyID, SoftwareTitleID: titleID}))
			if c.change != nil {
				c.change(policyID)
			}

			apps, err := ds.ListPatchNotificationApps(ctx, notificationUUID)
			require.NoError(t, err)
			require.Len(t, apps, 1)
			require.Equal(t, c.wantChanged, apps[0].PolicyOptionChanged)

			byNotification, err := ds.ListPatchNotificationAppsForNotifications(ctx, []string{notificationUUID})
			require.NoError(t, err)
			require.Len(t, byNotification[notificationUUID], 1)
			require.Equal(t, c.wantChanged, byNotification[notificationUUID][0].PolicyOptionChanged)

			// a skip for the app starts a notification of its policy's new kind rather than stopping at this one
			exists, err := ds.PatchNotificationExistsForApp(ctx, host.ID, titleID)
			require.NoError(t, err)
			require.Equal(t, !c.wantChanged, exists)

			// once displayed, it holds back the policy automation install only while it still patches the app
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `UPDATE notifications_end_user SET status = ?, displayed_at = NOW(6) WHERE uuid = ?`,
					notifications_api.EndUserNotificationDispatched, notificationUUID)
				return err
			})
			exists, err = ds.DisplayedPatchNotificationExistsForApp(ctx, host.ID, titleID)
			require.NoError(t, err)
			require.Equal(t, !c.wantChanged, exists)
		})
	}
}

func testPatchNotificationHostTransfer(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	user, err := ds.NewUser(ctx, &fleet.User{
		Name: "Admin", Password: []byte("p4ssw0rd.123"), Email: "patch-notification-transfer@example.com",
		GlobalRole: new(fleet.RoleAdmin),
	})
	require.NoError(t, err)
	oldFleet, err := ds.NewTeam(ctx, &fleet.Team{Name: "transfer old fleet"})
	require.NoError(t, err)
	newFleet, err := ds.NewTeam(ctx, &fleet.Team{Name: "transfer new fleet"})
	require.NoError(t, err)

	newInstaller := func(title string, teamID uint) (installerID, titleID uint) {
		installerID, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			InstallScript: "echo", Filename: title + ".pkg", StorageID: uuid.NewString(),
			Title: title, Version: "2.0.0", Source: "apps", Platform: "darwin",
			UserID: user.ID, TeamID: &teamID, ValidatedLabels: &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)
		return installerID, titleID
	}
	oldInstallerID, sharedTitleID := newInstaller("Shared App", oldFleet.ID)
	secondInstallerID, secondTitleID := newInstaller("Old Fleet Only App", oldFleet.ID)
	thirdInstallerID, thirdTitleID := newInstaller("New Fleet Only App", newFleet.ID)

	var hostCount int
	newHostInOldFleet := func() *fleet.Host {
		hostCount++
		name := fmt.Sprintf("transfer-%d", hostCount)
		host := test.NewHost(t, ds, name, "", name+"-key", name+"-uuid", time.Now())
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&oldFleet.ID, []uint{host.ID})))
		return host
	}
	addApp := func(notificationUUID string, titleID, installerID uint) {
		meta, err := ds.GetSoftwareInstallerMetadataByID(ctx, installerID)
		require.NoError(t, err)
		policy, err := ds.NewTeamPolicy(ctx, *meta.TeamID, nil, fleet.PolicyPayload{
			Name: uuid.NewString(), Query: "SELECT 1;",
		})
		require.NoError(t, err)
		setPolicyPatchDeadline(t, ds, policy.ID, false)
		require.NoError(t, ds.AddPatchNotificationApp(ctx, notificationUUID, fleet.PatchNotificationApp{
			PolicyID: &policy.ID, SoftwareTitleID: titleID, SoftwareInstallerID: &installerID,
		}))
	}
	setDueAndDisplayed := func(notificationUUID string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx,
				`UPDATE notifications_end_user SET displayed_at = NOW(6) WHERE uuid = ?`, notificationUUID); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx,
				`UPDATE patch_notifications SET install_at = NOW(6) - INTERVAL 1 MINUTE WHERE notification_uuid = ?`, notificationUUID)
			return err
		})
	}
	statusAndReason := func(notificationUUID string) (string, *string) {
		var row struct {
			Status string  `db:"status"`
			Reason *string `db:"last_reason"`
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &row, `SELECT status, last_reason FROM notifications_end_user WHERE uuid = ?`, notificationUUID)
		})
		return row.Status, row.Reason
	}
	listedTitles := func(notificationUUID string) []uint {
		apps, err := ds.ListPatchNotificationApps(ctx, notificationUUID)
		require.NoError(t, err)
		titleIDs := make([]uint, 0, len(apps))
		for _, app := range apps {
			titleIDs = append(titleIDs, app.SoftwareTitleID)
		}
		return titleIDs
	}
	requireNotDue := func(notificationUUID string) {
		t.Helper()
		due, err := ds.ListPatchNotificationsDue(ctx, time.Now().Add(time.Hour), 100)
		require.NoError(t, err)
		for _, row := range due {
			require.NotEqual(t, notificationUUID, row.NotificationUUID)
		}
	}
	moveTo := func(teamID *uint, hostIDs ...uint) {
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(teamID, hostIDs)))
	}

	for _, status := range []string{notifications_api.EndUserNotificationPending, notifications_api.EndUserNotificationDispatched} {
		t.Run("a "+status+" notification closes with none of the old fleet's apps", func(t *testing.T) {
			host := newHostInOldFleet()
			notificationUUID := newPatchNotification(t, ds, host.ID, status, 0)
			addApp(notificationUUID, sharedTitleID, oldInstallerID)
			addApp(notificationUUID, secondTitleID, secondInstallerID)
			exists, err := ds.PatchNotificationExistsForApp(ctx, host.ID, sharedTitleID)
			require.NoError(t, err)
			require.True(t, exists)

			moveTo(&newFleet.ID, host.ID)

			require.Empty(t, listedTitles(notificationUUID))
			gotStatus, reason := statusAndReason(notificationUUID)
			require.Equal(t, notifications_api.EndUserNotificationFailed, gotStatus)
			require.NotNil(t, reason)
			require.Equal(t, notifications_api.EndUserNotificationReasonNothingToShow, *reason)
			exists, err = ds.PatchNotificationExistsForApp(ctx, host.ID, sharedTitleID)
			require.NoError(t, err)
			require.False(t, exists)
		})
	}

	t.Run("a toast on screen past its deadline is no longer due", func(t *testing.T) {
		host := newHostInOldFleet()
		notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationDispatched, 1)
		addApp(notificationUUID, sharedTitleID, oldInstallerID)
		setDueAndDisplayed(notificationUUID)

		due, err := ds.ListPatchNotificationsDue(ctx, time.Now().Add(time.Hour), 100)
		require.NoError(t, err)
		require.Len(t, due, 1)

		moveTo(&newFleet.ID, host.ID)

		require.Empty(t, listedTitles(notificationUUID))
		requireNotDue(notificationUUID)
	})

	t.Run("an acted notification keeps the install already out and drops the one not queued", func(t *testing.T) {
		host := newHostInOldFleet()
		notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationActed, 1)
		addApp(notificationUUID, sharedTitleID, oldInstallerID)
		addApp(notificationUUID, secondTitleID, secondInstallerID)
		require.NoError(t, ds.SetPatchNotificationAppsQueued(ctx, notificationUUID, []uint{sharedTitleID}))
		setDueAndDisplayed(notificationUUID)

		moveTo(&newFleet.ID, host.ID)

		require.Equal(t, []uint{sharedTitleID}, listedTitles(notificationUUID))
		gotStatus, _ := statusAndReason(notificationUUID)
		require.Equal(t, notifications_api.EndUserNotificationActed, gotStatus)
		requireNotDue(notificationUUID)
	})

	t.Run("an acted notification keeps an app the inventory shows as updated", func(t *testing.T) {
		host := newHostInOldFleet()
		notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationActed, 1)
		addApp(notificationUUID, sharedTitleID, oldInstallerID)
		require.NoError(t, ds.SetPatchNotificationAppsUpdatedInInventory(ctx, notificationUUID, []uint{sharedTitleID}))

		moveTo(&newFleet.ID, host.ID)

		require.Equal(t, []uint{sharedTitleID}, listedTitles(notificationUUID))
	})

	t.Run("an app of the destination fleet stays and keeps the notification open", func(t *testing.T) {
		host := newHostInOldFleet()
		notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 0)
		addApp(notificationUUID, sharedTitleID, oldInstallerID)
		addApp(notificationUUID, thirdTitleID, thirdInstallerID)

		moveTo(&newFleet.ID, host.ID)

		require.Equal(t, []uint{thirdTitleID}, listedTitles(notificationUUID))
		gotStatus, _ := statusAndReason(notificationUUID)
		require.Equal(t, notifications_api.EndUserNotificationPending, gotStatus)
	})

	t.Run("a move to the fleet the host is already in keeps an app with an installer", func(t *testing.T) {
		host := newHostInOldFleet()
		notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 0)
		addApp(notificationUUID, sharedTitleID, oldInstallerID)

		moveTo(&oldFleet.ID, host.ID)

		require.Equal(t, []uint{sharedTitleID}, listedTitles(notificationUUID))
		gotStatus, _ := statusAndReason(notificationUUID)
		require.Equal(t, notifications_api.EndUserNotificationPending, gotStatus)
	})

	t.Run("a notification the move removed nothing from stays open", func(t *testing.T) {
		host := newHostInOldFleet()
		notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 0)

		moveTo(&newFleet.ID, host.ID)

		gotStatus, _ := statusAndReason(notificationUUID)
		require.Equal(t, notifications_api.EndUserNotificationPending, gotStatus)
	})

	t.Run("a move to no fleet drops the old fleet's apps and an installer that was deleted", func(t *testing.T) {
		host := newHostInOldFleet()
		notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 0)
		addApp(notificationUUID, sharedTitleID, oldInstallerID)
		require.NoError(t, ds.AddPatchNotificationApp(ctx, notificationUUID, fleet.PatchNotificationApp{SoftwareTitleID: secondTitleID}))

		moveTo(nil, host.ID)

		require.Empty(t, listedTitles(notificationUUID))
	})

	t.Run("a host not moved keeps its notification and a notification of another kind is left alone", func(t *testing.T) {
		moved := newHostInOldFleet()
		stayed := newHostInOldFleet()
		movedNotification := newPatchNotification(t, ds, moved.ID, notifications_api.EndUserNotificationPending, 0)
		addApp(movedNotification, sharedTitleID, oldInstallerID)
		stayedNotification := newPatchNotification(t, ds, stayed.ID, notifications_api.EndUserNotificationPending, 0)
		addApp(stayedNotification, sharedTitleID, oldInstallerID)

		otherKind := uuid.NewString()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
				INSERT INTO notifications_end_user (uuid, host_id, status, kind, payload, expires_at)
				VALUES (?, ?, ?, 'other', '{}', NOW(6) + INTERVAL 1 DAY)`,
				otherKind, moved.ID, notifications_api.EndUserNotificationPending)
			return err
		})

		moveTo(&newFleet.ID, moved.ID)

		require.Equal(t, []uint{sharedTitleID}, listedTitles(stayedNotification))
		gotStatus, _ := statusAndReason(stayedNotification)
		require.Equal(t, notifications_api.EndUserNotificationPending, gotStatus)
		gotStatus, _ = statusAndReason(otherKind)
		require.Equal(t, notifications_api.EndUserNotificationPending, gotStatus)
	})

	t.Run("more notifications than one write batch all close", func(t *testing.T) {
		host := newHostInOldFleet()
		notificationUUIDs := make([]string, 0, 1001)
		for range 1001 {
			notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 0)
			require.NoError(t, ds.AddPatchNotificationApp(ctx, notificationUUID, fleet.PatchNotificationApp{
				SoftwareTitleID: sharedTitleID, SoftwareInstallerID: &oldInstallerID,
			}))
			notificationUUIDs = append(notificationUUIDs, notificationUUID)
		}

		moveTo(&newFleet.ID, host.ID)

		var open int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &open, `SELECT COUNT(*) FROM notifications_end_user WHERE host_id = ? AND status <> ?`,
				host.ID, notifications_api.EndUserNotificationFailed)
		})
		require.Zero(t, open)
		require.Empty(t, listedTitles(notificationUUIDs[0]))
		require.Empty(t, listedTitles(notificationUUIDs[1000]))
	})

	t.Run("every host in a batch is cleaned up", func(t *testing.T) {
		first, second := newHostInOldFleet(), newHostInOldFleet()
		firstNotification := newPatchNotification(t, ds, first.ID, notifications_api.EndUserNotificationPending, 0)
		addApp(firstNotification, sharedTitleID, oldInstallerID)
		secondNotification := newPatchNotification(t, ds, second.ID, notifications_api.EndUserNotificationPending, 0)
		addApp(secondNotification, sharedTitleID, oldInstallerID)

		moveTo(&newFleet.ID, first.ID, second.ID)

		require.Empty(t, listedTitles(firstNotification))
		require.Empty(t, listedTitles(secondNotification))
	})

	t.Run("a move leaves another host's notification rows unlocked", func(t *testing.T) {
		host, otherHost := newHostInOldFleet(), newHostInOldFleet()
		hostNotification := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 0)
		addApp(hostNotification, secondTitleID, secondInstallerID)
		otherNotification := newPatchNotification(t, ds, otherHost.ID, notifications_api.EndUserNotificationPending, 0)
		addApp(otherNotification, sharedTitleID, oldInstallerID)

		tx, err := ds.primary.BeginTxx(ctx, nil)
		require.NoError(t, err)
		defer tx.Rollback() //nolint:errcheck
		var locked []string
		require.NoError(t, sqlx.SelectContext(ctx, tx, &locked, `SELECT neu.uuid FROM notifications_end_user neu
			JOIN patch_notification_apps pna ON pna.notification_uuid = neu.uuid WHERE neu.uuid = ? FOR UPDATE`, otherNotification))
		require.Len(t, locked, 1)

		moveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		require.NoError(t, ds.AddHostsToTeam(moveCtx, fleet.NewAddHostsToTeamParams(&newFleet.ID, []uint{host.ID})))
		require.Empty(t, listedTitles(hostNotification))
	})

	// Another server's move, because one in this process waits for the host lock before it opens its transaction.
	otherServer, err := New(ds.config, clock.C)
	require.NoError(t, err)
	t.Cleanup(func() { otherServer.Close() })
	// Runs fn under the host lock once the other server's move waits on the host row, then waits for the move.
	whileMoveWaits := func(host *fleet.Host, fn func(lockCtx context.Context) error) {
		moveDone := make(chan error, 1)
		require.NoError(t, ds.WithHostLock(ctx, host.ID, func(lockCtx context.Context) error {
			go func() {
				moveDone <- otherServer.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&newFleet.ID, []uint{host.ID}))
			}()
			// No require in here: a FailNow inside the callback leaves the host lock transaction open.
			deadline := time.Now().Add(10 * time.Second)
			for waiting := 0; waiting == 0; {
				if time.Now().After(deadline) {
					return errors.New("the move never waited for the host row")
				}
				if err := sqlx.GetContext(lockCtx, ds.primary, &waiting, `SELECT COUNT(*) FROM performance_schema.data_locks
					WHERE OBJECT_SCHEMA = DATABASE() AND OBJECT_NAME = 'hosts' AND LOCK_STATUS = 'WAITING'`); err != nil {
					return err
				}
				time.Sleep(50 * time.Millisecond)
			}
			return fn(lockCtx)
		}))
		require.NoError(t, <-moveDone)
	}

	t.Run("a move waits for the host lock before it locks the host's notifications", func(t *testing.T) {
		host := newHostInOldFleet()
		notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 0)
		addApp(notificationUUID, sharedTitleID, oldInstallerID)

		whileMoveWaits(host, func(lockCtx context.Context) error {
			// A host lock callback writes notification rows on another connection, as a re-skip does.
			conn, err := ds.primary.Connx(lockCtx)
			if err != nil {
				return err
			}
			defer conn.Close() //nolint:errcheck
			if _, err := conn.ExecContext(lockCtx, `SET SESSION innodb_lock_wait_timeout = 2`); err != nil {
				return err
			}
			defer conn.ExecContext(ctx, `SET SESSION innodb_lock_wait_timeout = DEFAULT`) //nolint:errcheck
			_, err = conn.ExecContext(lockCtx,
				`UPDATE notifications_end_user SET next_attempt_at = NOW(6) + INTERVAL 1 HOUR WHERE host_id = ?`, host.ID)
			return err
		})
		require.Empty(t, listedTitles(notificationUUID))
	})

	t.Run("an app committed while a move waits for the host lock is cleaned up", func(t *testing.T) {
		host := newHostInOldFleet()
		notificationUUID := newPatchNotification(t, ds, host.ID, notifications_api.EndUserNotificationPending, 0)
		addApp(notificationUUID, sharedTitleID, oldInstallerID)
		policy, err := ds.NewTeamPolicy(ctx, oldFleet.ID, nil, fleet.PolicyPayload{Name: uuid.NewString(), Query: "SELECT 1;"})
		require.NoError(t, err)

		// The move's snapshot predates this app, as when a re-skip joins it.
		whileMoveWaits(host, func(lockCtx context.Context) error {
			return ds.AddPatchNotificationApp(lockCtx, notificationUUID, fleet.PatchNotificationApp{
				PolicyID: &policy.ID, SoftwareTitleID: secondTitleID, SoftwareInstallerID: &secondInstallerID,
			})
		})
		require.Empty(t, listedTitles(notificationUUID))
	})
}
