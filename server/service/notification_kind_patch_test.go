package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	notifications_api "github.com/fleetdm/fleet/v4/server/notifications/api"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/stretchr/testify/require"
)

// capturingActivityWriter is a patchNotificationActivityWriter that records the
// one activity it was given, so a test can inspect its fields.
type capturingActivityWriter struct {
	invoked  bool
	activity activity_api.ActivityDetails
}

func (w *capturingActivityWriter) NewActivity(_ context.Context, _ *fleet.User, activity activity_api.ActivityDetails) error {
	w.invoked = true
	w.activity = activity
	return nil
}

// stubNotificationService stands in for the notifications context. acts is what ActOnNotification reports, so a test can say another press got there first.
type stubNotificationService struct {
	acts              bool
	actInvoked        bool
	actNotification   func() (bool, error)
	setStatus         string
	failedReason      string
	delayInvoked      bool
	delayPayload      json.RawMessage
	getNotification   func(context.Context, string) (*notifications_api.EndUserNotification, error)
	listNotifications func(context.Context, uint, string) ([]*notifications_api.EndUserNotification, error)
}

func (s *stubNotificationService) GetNotification(ctx context.Context, uuid string) (*notifications_api.EndUserNotification, error) {
	return s.getNotification(ctx, uuid)
}

func (s *stubNotificationService) ListHostNotifications(ctx context.Context, hostID uint, kind string) ([]*notifications_api.EndUserNotification, error) {
	if s.listNotifications == nil {
		return nil, nil
	}
	return s.listNotifications(ctx, hostID, kind)
}

func (s *stubNotificationService) ActOnNotification(_ context.Context, _ string) (bool, error) {
	s.actInvoked = true
	if s.actNotification != nil {
		return s.actNotification()
	}
	return s.acts, nil
}

func (s *stubNotificationService) SetNotificationStatus(_ context.Context, _ string, status string, reason *string, _ []string) error {
	s.setStatus = status
	if reason != nil {
		s.failedReason = *reason
	}
	return nil
}

func (s *stubNotificationService) DelayNotification(_ context.Context, _ string, _ time.Time, payload json.RawMessage) error {
	s.delayInvoked = true
	s.delayPayload = payload
	return nil
}

// Which notification an app-open skip is recorded on. The datastore is mocked,
// so only that decision is tested here. TestSaveHostSoftwareInstallResultAppOpenSkip
// tests that a real skip reaches this code.
func TestCreatePatchNotificationForEndUser(t *testing.T) {
	const (
		hostID          = uint(1)
		titleID         = uint(10)
		installerID     = uint(20)
		policyID        = uint(30)
		awaitingUUID    = "awaiting-uuid"
		createdUUID     = "created-uuid"
		unusableTitleID = uint(0)
	)

	cases := []struct {
		name string
		// PatchNotificationExistsForApp: a pending or dispatched notification
		// already lists this app and has not queued its installs
		exists bool
		// ListLastTitleInstallDataForHosts: another install for this app's title, which is what a stale skip from a policy re-fire finds
		otherInstall *fleet.HostLastInstallData
		// NotificationAwaitingDisplay: this host has a notification the end user
		// has not seen yet
		awaiting            bool
		awaitingRemindsNext bool
		// the skipped install carries no software title, so there is no app to name
		noTitle bool
		// NewPatchNotification: the patch_notifications row can't be written
		newPatchFails bool

		wantErr     bool
		wantCreated bool
		wantAppOn   string // "" means no app was recorded
	}{
		{
			name:        "a host with no patch notification gets a new one listing the app",
			wantCreated: true,
			wantAppOn:   createdUUID,
		},
		{
			name:        "the app is added to the notification the end user has not seen yet",
			awaiting:    true,
			wantCreated: false,
			wantAppOn:   awaitingUUID,
		},
		{
			name:                "the app gets its own notification when the one awaiting display is the 5 minute reminder",
			awaiting:            true,
			awaitingRemindsNext: true,
			wantCreated:         true,
			wantAppOn:           createdUUID,
		},
		{
			name:      "an app already listed on a pending or dispatched notification is not listed twice",
			exists:    true,
			wantAppOn: "",
		},
		{
			name:         "an app that already has an install queued is not notified about again",
			otherInstall: &fleet.HostLastInstallData{Status: new(fleet.SoftwareInstallPending)},
			wantAppOn:    "",
		},
		{
			// the queued install runs the app open query, so it skips too and patches nothing
			name:         "an app whose queued install would skip while it is open is still notified about",
			otherInstall: &fleet.HostLastInstallData{Status: new(fleet.SoftwareInstallPending), OverridePreInstallQuery: true},
			wantCreated:  true,
			wantAppOn:    createdUUID,
		},
		{
			// the notification that queued that install is acted, so it no longer lists the app
			name:         "an app whose last install failed gets a new notification",
			otherInstall: &fleet.HostLastInstallData{Status: new(fleet.SoftwareInstallFailed)},
			wantCreated:  true,
			wantAppOn:    createdUUID,
		},
		{
			name:      "an install with no software title records no notification",
			noTitle:   true,
			wantAppOn: "",
		},
		{
			// Leaving the app unlisted is what lets the next skip start over, since
			// PatchNotificationExistsForApp is what makes this function return early.
			name:          "a failure recording the patch notification leaves the app unlisted so it can be retried",
			newPatchFails: true,
			wantErr:       true,
			wantCreated:   true,
			wantAppOn:     "",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
			notificationsSvc := &mock.MockNotificationsService{}
			svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler), notificationsSvc: notificationsSvc}
			notificationsSvc.GetNotificationFunc = func(context.Context, string) (*notifications_api.EndUserNotification, error) {
				return &notifications_api.EndUserNotification{Kind: fleet.PatchNotificationKind}, nil
			}

			ds.PatchNotificationExistsForAppFunc = func(_ context.Context, _ uint, _ uint) (bool, error) {
				return c.exists, nil
			}
			ds.ListLastTitleInstallDataForHostsFunc = func(_ context.Context, _ []uint, _ []uint) (map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData, error) {
				if c.otherInstall == nil {
					return nil, nil
				}
				return map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData{
					{HostID: hostID, SoftwareTitleID: titleID}: {c.otherInstall},
				}, nil
			}
			notificationsSvc.NotificationAwaitingDisplayFunc = func(_ context.Context, _ uint, _ string) (*notifications_api.EndUserNotification, error) {
				if !c.awaiting {
					return nil, nil
				}
				return &notifications_api.EndUserNotification{UUID: awaitingUUID, Payload: patchNotificationFirstNoticePayload}, nil
			}
			ds.GetPatchNotificationFunc = func(_ context.Context, _ string) (*fleet.PatchNotification, error) {
				if !c.awaitingRemindsNext {
					return nil, nil
				}
				return &fleet.PatchNotification{InstallAt: new(time.Now().UTC().Add(2 * time.Minute))}, nil
			}
			notificationsSvc.CreateNotificationFunc = func(_ context.Context, notification *notifications_api.EndUserNotification) (*notifications_api.EndUserNotification, error) {
				require.Equal(t, hostID, notification.HostID)
				require.Equal(t, fleet.PatchNotificationKind, notification.Kind)
				require.JSONEq(t, `{"reminder":false}`, string(notification.Payload))
				require.NotNil(t, notification.ExpiresAt, "a notification with no expiry never gives up")
				return &notifications_api.EndUserNotification{UUID: createdUUID}, nil
			}
			ds.NewPatchNotificationFunc = func(_ context.Context, _ string) error {
				if c.newPatchFails {
					return errors.New("insert failed")
				}
				return nil
			}

			var addedTo string
			var addedApp fleet.PatchNotificationApp
			ds.AddPatchNotificationAppFunc = func(_ context.Context, notificationUUID string, app fleet.PatchNotificationApp) error {
				addedTo = notificationUUID
				addedApp = app
				return nil
			}

			// the install orbit skipped because the app was open
			install := &fleet.HostSoftwareInstallerResult{
				InstallUUID:         "install-uuid",
				SoftwareTitleID:     new(titleID),
				SoftwareInstallerID: new(installerID),
				PolicyID:            new(policyID),
			}
			if c.noTitle {
				install.SoftwareTitleID = nil
			}

			err := svc.createPatchNotificationForEndUser(context.Background(), &fleet.Host{ID: hostID}, install)
			if c.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			require.Equal(t, c.wantCreated, notificationsSvc.CreateNotificationFuncInvoked)
			require.Equal(t, c.wantCreated, ds.NewPatchNotificationFuncInvoked)
			require.Equal(t, c.wantAppOn, addedTo)

			if c.wantAppOn != "" {
				require.Equal(t, titleID, addedApp.SoftwareTitleID)
				require.NotNil(t, addedApp.SoftwareInstallerID)
				require.Equal(t, installerID, *addedApp.SoftwareInstallerID)
				require.NotNil(t, addedApp.PolicyID)
				require.Equal(t, policyID, *addedApp.PolicyID)
			}
		})
	}
}

func TestCreatePatchNotificationForSkipFromAnotherFleet(t *testing.T) {
	const (
		hostID       = uint(1)
		titleID      = uint(10)
		hostFleetID  = uint(5)
		otherFleetID = uint(6)
	)
	newSkip := func(readFleetID, installerFleetID *uint, deadline bool) *fleet.HostSoftwareInstallerResult {
		skip := &fleet.HostSoftwareInstallerResult{
			InstallUUID:             "install-uuid",
			SoftwareTitleID:         new(titleID),
			HostTeamID:              readFleetID,
			InstallerGlobalOrTeamID: installerFleetID,
			PolicyID:                new(uint(30)),
			PatchDeadline:           deadline,
		}
		if installerFleetID != nil {
			skip.SoftwareInstallerID = new(uint(20))
		}
		return skip
	}

	cases := []struct {
		name               string
		hostFleetID        *uint
		installerTeam      *uint
		authedHostFleetID  *uint
		wantPastFleetGuard bool
	}{
		{"an installer of the fleet the host left", new(hostFleetID), new(otherFleetID), new(hostFleetID), false},
		{"an installer of a fleet, the host moved to no fleet", nil, new(otherFleetID), nil, false},
		{"an installer of no fleet, the host moved to a fleet", new(hostFleetID), new(uint(0)), new(hostFleetID), false},
		{"an installer of the host's fleet", new(hostFleetID), new(hostFleetID), new(hostFleetID), true},
		{"an installer of no fleet on a host in no fleet", nil, new(uint(0)), nil, true},
		{"a deleted installer has no fleet to compare", new(hostFleetID), nil, new(hostFleetID), true},
		// orbit authenticates from a replica or the host cache, which can lag the transfer
		{"an installer of the fleet the host left, authenticated as still in it", new(hostFleetID), new(otherFleetID), new(otherFleetID), false},
		{"an installer of the host's new fleet, authenticated as still in the old one", new(hostFleetID), new(hostFleetID), new(otherFleetID), true},
	}
	for _, c := range cases {
		for _, deadline := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, deadline %t", c.name, deadline), func(t *testing.T) {
				ds := new(mock.Store)
				ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
				notificationsSvc := &mock.MockNotificationsService{}
				svc := &Service{ds: ds, notificationsSvc: notificationsSvc, logger: slog.New(slog.DiscardHandler)}

				ds.GetPatchDeadlineSettingsFunc = func(_ context.Context, teamID uint) (*fleet.PatchDeadlineSettings, error) {
					require.Equal(t, ptr.ValOrZero(c.hostFleetID), teamID)
					return &fleet.PatchDeadlineSettings{Days: []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}, Time: "17:00"}, nil
				}
				notificationsSvc.RescheduleNotificationsAwaitingDispatchFunc = func(context.Context, uint, string, time.Time, time.Time) error {
					return nil
				}
				ds.PatchNotificationExistsForAppFunc = func(context.Context, uint, uint) (bool, error) { return true, nil }

				host := &fleet.Host{ID: hostID, TeamID: c.authedHostFleetID, TimeZone: new("UTC")}
				require.NoError(t, svc.createPatchNotificationForEndUser(t.Context(), host, newSkip(c.hostFleetID, c.installerTeam, deadline)))

				require.Equal(t, c.wantPastFleetGuard, ds.PatchNotificationExistsForAppFuncInvoked)
				require.Equal(t, c.wantPastFleetGuard && deadline, notificationsSvc.RescheduleNotificationsAwaitingDispatchFuncInvoked)
				require.False(t, notificationsSvc.CreateNotificationFuncInvoked)
				require.False(t, ds.AddPatchNotificationAppFuncInvoked)
			})
		}
	}
}

// Which installs Update now queues for a notification's apps, and what the view
// returned to the end user says. The integration test covers that those installs
// then run with the app open, which only the unified queue's own SQL can show.
func TestPatchNotificationUpdateNow(t *testing.T) {
	const (
		hostID      = uint(1)
		titleID     = uint(10)
		installerID = uint(20)
		policyID    = uint(30)
	)
	appJoinedAt := time.Now().UTC().Add(-time.Hour)

	cases := []struct {
		name   string
		status string
		// GetHostLastInstallData: the app is already on the host's queue, which is
		// what a second press of Update now finds
		alreadyPending bool
		// ListLastTitleInstallDataForHosts: when Fleet last installed this app, nil when it never did
		lastInstalledAt *time.Time
		noInstaller     bool
		installFails    bool
		// ActOnNotification: another press marked the notification acted first
		alreadyActed bool

		wantErr       bool
		wantInstalls  int
		wantActionTry bool
		// the status shown against the app in the returned view, "Updating..." when empty
		wantItemStatus string
	}{
		{
			name:          "Update now queues an install per app and acts on the notification",
			status:        notifications_api.EndUserNotificationDispatched,
			wantInstalls:  1,
			wantActionTry: true,
		},
		{
			name:          "a second press arriving at the same time queues nothing",
			status:        notifications_api.EndUserNotificationDispatched,
			alreadyActed:  true,
			wantInstalls:  0,
			wantActionTry: true,
		},
		{
			name:           "an app already on the host's queue is not queued a second time",
			status:         notifications_api.EndUserNotificationDispatched,
			alreadyPending: true,
			wantActionTry:  true,
		},
		{
			name:            "an app updated after it joined the notification is not installed again",
			status:          notifications_api.EndUserNotificationDispatched,
			lastInstalledAt: new(appJoinedAt.Add(time.Minute)),
			wantInstalls:    0,
			wantActionTry:   true,
			wantItemStatus:  "Updated",
		},
		{
			name:            "an app last updated before it joined the notification is still installed",
			status:          notifications_api.EndUserNotificationDispatched,
			lastInstalledAt: new(appJoinedAt.Add(-time.Minute)),
			wantInstalls:    1,
			wantActionTry:   true,
		},
		{
			name:   "Update now on a failed or expired notification queues nothing",
			status: notifications_api.EndUserNotificationFailed,
		},
		{
			// the installer was deleted, so software_installer_id is null
			name:           "an app whose installer was deleted is skipped and the action still succeeds",
			status:         notifications_api.EndUserNotificationDispatched,
			noInstaller:    true,
			wantInstalls:   0,
			wantActionTry:  true,
			wantItemStatus: "Failed",
		},
		{
			name:          "a queueing failure puts the notification back to dispatched",
			status:        notifications_api.EndUserNotificationDispatched,
			installFails:  true,
			wantErr:       true,
			wantActionTry: true,
		},
		{
			// pending is where "Remind me 5 minutes before" leaves a notification
			name:          "a queueing failure on a pending notification puts it back to pending",
			status:        notifications_api.EndUserNotificationPending,
			installFails:  true,
			wantErr:       true,
			wantActionTry: true,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
			notificationSvc := &stubNotificationService{acts: !c.alreadyActed}
			kind := &patchNotificationKind{
				ds: ds, notificationSvc: notificationSvc, logger: slog.New(slog.DiscardHandler),
			}
			ds.ListLastTitleInstallDataForHostsFunc = func(_ context.Context, _ []uint, titleIDs []uint) (map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData, error) {
				var lastInstall *fleet.HostLastInstallData
				switch {
				case c.alreadyPending:
					lastInstall = &fleet.HostLastInstallData{Status: new(fleet.SoftwareInstallPending)}
				case c.lastInstalledAt != nil:
					lastInstall = &fleet.HostLastInstallData{Status: new(fleet.SoftwareInstalled), UpdatedAt: *c.lastInstalledAt}
				default:
					return nil, nil
				}
				byTitle := make(map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData, len(titleIDs))
				for _, id := range titleIDs {
					byTitle[fleet.HostSoftwareTitleKey{HostID: hostID, SoftwareTitleID: id}] =
						[]*fleet.HostLastInstallData{lastInstall}
				}
				return byTitle, nil
			}
			// the view update now returns reports the app's own install, which is already
			// installed when Fleet found a newer install than the app's row
			ds.ListPatchNotificationAppInstallStatusesFunc = func(_ context.Context, _ string) (map[uint]fleet.SoftwareInstallerStatus, error) {
				if c.lastInstalledAt == nil || !c.lastInstalledAt.After(appJoinedAt) {
					return nil, nil
				}
				return map[uint]fleet.SoftwareInstallerStatus{titleID: fleet.SoftwareInstalled}, nil
			}
			ds.SetPatchNotificationAppsQueuedFunc = func(_ context.Context, _ string, _ []uint) error { return nil }
			ds.ListPatchNotificationAppsFunc = func(_ context.Context, _ string) ([]fleet.PatchNotificationAppDetail, error) {
				app := fleet.PatchNotificationAppDetail{
					SoftwareTitleID:     titleID,
					SoftwareInstallerID: new(installerID),
					PolicyID:            new(policyID),
					CreatedAt:           appJoinedAt,
				}
				if c.noInstaller {
					app.SoftwareInstallerID = nil
				}
				return []fleet.PatchNotificationAppDetail{app}, nil
			}

			var installs []fleet.HostSoftwareInstallOptions
			ds.InsertSoftwareInstallRequestFunc = func(_ context.Context, gotHostID uint, gotInstallerID uint, opts fleet.HostSoftwareInstallOptions) (string, error) {
				require.Equal(t, hostID, gotHostID)
				require.Equal(t, installerID, gotInstallerID)
				if c.installFails {
					return "", errors.New("insert failed")
				}
				installs = append(installs, opts)
				return "", nil
			}

			// the view update now returns is built without reading anything back
			ds.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) { return &fleet.AppConfig{}, nil }
			ds.GetDeviceAuthTokenIfFreshFunc = func(_ context.Context, _ uint, _ time.Duration) (string, error) {
				return "device-token", nil
			}
			ds.GetPatchNotificationFunc = func(_ context.Context, _ string) (*fleet.PatchNotification, error) {
				return nil, nil
			}
			// the end user pressed Update now on this notification
			view, err := kind.updateNow(context.Background(), &notifications_api.EndUserNotification{
				UUID: "notification-uuid", HostID: hostID, Status: c.status,
				Payload: patchNotificationFirstNoticePayload,
			})
			if c.wantErr {
				require.Error(t, err)
				require.Equal(t, c.status, notificationSvc.setStatus,
					"the notification goes back to the status it had so the next press can finish queueing")
				return
			}
			require.Empty(t, notificationSvc.setStatus)
			require.NoError(t, err)

			require.Len(t, installs, c.wantInstalls)
			for _, opts := range installs {
				require.False(t, opts.OverridePreInstallQuery, "the end user asked for this, so the app being open must not stop it")
				require.NotNil(t, opts.PolicyID, "the install keeps its policy so it shows in Automation runs")
				require.Equal(t, policyID, *opts.PolicyID)
			}
			require.Equal(t, c.wantActionTry, notificationSvc.actInvoked)

			if !c.wantActionTry {
				require.Nil(t, view, "nothing changed, so the notification renders as it was")
				return
			}

			// the returned view is what the end user sees without a second request
			require.NotNil(t, view)
			require.Len(t, view.Items, 1)
			wantItemStatus := c.wantItemStatus
			if wantItemStatus == "" {
				wantItemStatus = "Updating..."
			}
			require.Equal(t, wantItemStatus, view.Items[0].Status)
			require.Equal(t, []notifications_api.NotificationAction{
				{ID: patchNotificationActionDismiss, Label: "Hide"},
			}, view.Actions, "the apps are already installing, so only Hide is offered")
		})
	}
}

func TestPatchNotificationUpdateNowResumesAfterFailure(t *testing.T) {
	const (
		hostID          = uint(1)
		firstTitleID    = uint(10)
		secondTitleID   = uint(11)
		firstInstaller  = uint(20)
		secondInstaller = uint(21)
	)

	ds := new(mock.Store)
	ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
	notificationSvc := &stubNotificationService{acts: true}
	kind := &patchNotificationKind{
		ds: ds, notificationSvc: notificationSvc, logger: slog.New(slog.DiscardHandler),
	}

	ds.ListPatchNotificationAppInstallStatusesFunc = func(_ context.Context, _ string) (map[uint]fleet.SoftwareInstallerStatus, error) {
		return nil, nil
	}
	queued := map[uint]struct{}{}
	ds.ListPatchNotificationAppsFunc = func(_ context.Context, _ string) ([]fleet.PatchNotificationAppDetail, error) {
		apps := []fleet.PatchNotificationAppDetail{
			{SoftwareTitleID: firstTitleID, SoftwareInstallerID: new(firstInstaller)},
			{SoftwareTitleID: secondTitleID, SoftwareInstallerID: new(secondInstaller)},
		}
		for i, app := range apps {
			if _, ok := queued[app.SoftwareTitleID]; ok {
				apps[i].InstallQueued = true
			}
		}
		return apps, nil
	}
	ds.SetPatchNotificationAppsQueuedFunc = func(_ context.Context, _ string, softwareTitleIDs []uint) error {
		for _, softwareTitleID := range softwareTitleIDs {
			queued[softwareTitleID] = struct{}{}
		}
		return nil
	}

	// the first app's install finishes between the two presses, so it is no
	// longer pending by the time the second press runs
	ds.ListLastTitleInstallDataForHostsFunc = func(_ context.Context, hostIDs []uint, _ []uint) (map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData, error) {
		if _, firstAppQueued := queued[firstTitleID]; !firstAppQueued {
			return nil, nil
		}
		return map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData{
			{HostID: hostIDs[0], SoftwareTitleID: firstTitleID}: {{Status: new(fleet.SoftwareInstalled)}},
		}, nil
	}

	var installed []uint
	secondInstallerFails := true
	ds.InsertSoftwareInstallRequestFunc = func(_ context.Context, _ uint, installerID uint, _ fleet.HostSoftwareInstallOptions) (string, error) {
		if installerID == secondInstaller && secondInstallerFails {
			return "", errors.New("insert failed")
		}
		installed = append(installed, installerID)
		return "", nil
	}

	ds.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) { return &fleet.AppConfig{}, nil }
	ds.GetDeviceAuthTokenIfFreshFunc = func(_ context.Context, _ uint, _ time.Duration) (string, error) {
		return "device-token", nil
	}
	ds.GetPatchNotificationFunc = func(_ context.Context, _ string) (*fleet.PatchNotification, error) {
		return nil, nil
	}
	notification := &notifications_api.EndUserNotification{
		UUID: "notification-uuid", HostID: hostID,
		Status:  notifications_api.EndUserNotificationDispatched,
		Payload: patchNotificationFirstNoticePayload,
	}

	_, err := kind.updateNow(context.Background(), notification)
	require.Error(t, err)
	require.Equal(t, []uint{firstInstaller}, installed)
	require.Equal(t, notifications_api.EndUserNotificationDispatched, notificationSvc.setStatus)

	// the end user presses again, and this time the second app's install works
	secondInstallerFails = false
	notificationSvc.setStatus = ""
	_, err = kind.updateNow(context.Background(), notification)
	require.NoError(t, err)
	require.Equal(t, []uint{firstInstaller, secondInstaller}, installed,
		"the first app is not queued a second time")
	require.True(t, notificationSvc.actInvoked)
	require.Empty(t, notificationSvc.setStatus)
}

// Once the installs are out the toast polls Render, so each app reports where its own install got
// to rather than every app reading "Updating..." until the toast is closed.
func TestPatchNotificationRenderInstallStatuses(t *testing.T) {
	const (
		hostID  = uint(1)
		titleID = uint(10)
	)
	appJoinedAt := time.Now().UTC().Add(-time.Hour)

	cases := []struct {
		name string
		// the notification's status, which is what says the end user pressed Update now
		notificationStatus string
		// the status the datastore reports for the app's install, nil when it has none to report
		installStatus *fleet.SoftwareInstallerStatus
		// software_installers row is gone, so the app can never be queued
		noInstaller bool
		// the app's policy changed patch option, so Update now skipped it
		policyOptionChanged bool

		wantStatus        string
		wantInstallStatus string
	}{
		{
			name:               "an app on a notification the end user has not acted on shows no status",
			notificationStatus: notifications_api.EndUserNotificationDispatched,
			wantStatus:         "",
			wantInstallStatus:  "",
		},
		{
			name:               "an app whose install is still queued shows updating",
			notificationStatus: notifications_api.EndUserNotificationActed,
			installStatus:      new(fleet.SoftwareInstallPending),
			wantStatus:         "Updating...",
			wantInstallStatus:  "pending_install",
		},
		{
			name:               "an app Fleet has no install record for yet shows updating",
			notificationStatus: notifications_api.EndUserNotificationActed,
			wantStatus:         "Updating...",
			wantInstallStatus:  "pending_install",
		},
		{
			name:               "an app whose install finished shows updated",
			notificationStatus: notifications_api.EndUserNotificationActed,
			installStatus:      new(fleet.SoftwareInstalled),
			wantStatus:         "Updated",
			wantInstallStatus:  "installed",
		},
		{
			name:               "an app whose install failed shows failed",
			notificationStatus: notifications_api.EndUserNotificationActed,
			installStatus:      new(fleet.SoftwareInstallFailed),
			wantStatus:         "Failed",
			wantInstallStatus:  "failed_install",
		},
		{
			name:               "an app whose install was cancelled shows no status",
			notificationStatus: notifications_api.EndUserNotificationActed,
			installStatus:      new(fleet.SoftwareInstallerStatus("canceled_install")),
			wantStatus:         "",
			wantInstallStatus:  "",
		},
		{
			name:               "an app whose install reports a status other than installed or failed shows updating",
			notificationStatus: notifications_api.EndUserNotificationActed,
			installStatus:      new(fleet.SoftwareInstallerStatus("pending_uninstall")),
			wantStatus:         "Updating...",
			wantInstallStatus:  "pending_install",
		},
		{
			name:               "an app whose installer was deleted shows failed rather than updating forever",
			notificationStatus: notifications_api.EndUserNotificationActed,
			noInstaller:        true,
			wantStatus:         "Failed",
			wantInstallStatus:  "failed_install",
		},
		{
			name:                "an app skipped because its policy changed patch option shows no status",
			notificationStatus:  notifications_api.EndUserNotificationActed,
			policyOptionChanged: true,
			wantStatus:          "",
			wantInstallStatus:   "",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
			kind := &patchNotificationKind{
				ds: ds, notificationSvc: &stubNotificationService{acts: true}, logger: slog.New(slog.DiscardHandler),
			}
			ds.ListPatchNotificationAppsFunc = func(_ context.Context, _ string) ([]fleet.PatchNotificationAppDetail, error) {
				app := fleet.PatchNotificationAppDetail{
					SoftwareTitleID:     titleID,
					SoftwareInstallerID: new(uint(20)),
					Name:                "1Password",
					CreatedAt:           appJoinedAt,
					PolicyOptionChanged: c.policyOptionChanged,
				}
				if c.noInstaller {
					app.SoftwareInstallerID = nil
				}
				return []fleet.PatchNotificationAppDetail{app}, nil
			}
			ds.ListPatchNotificationAppInstallStatusesFunc = func(_ context.Context, _ string) (map[uint]fleet.SoftwareInstallerStatus, error) {
				if c.installStatus == nil {
					return nil, nil
				}
				return map[uint]fleet.SoftwareInstallerStatus{titleID: *c.installStatus}, nil
			}
			ds.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) { return &fleet.AppConfig{}, nil }
			ds.GetDeviceAuthTokenIfFreshFunc = func(_ context.Context, _ uint, _ time.Duration) (string, error) {
				return "device-token", nil
			}
			ds.GetPatchNotificationFunc = func(_ context.Context, _ string) (*fleet.PatchNotification, error) {
				return nil, nil
			}
			view, err := kind.Render(context.Background(), &notifications_api.EndUserNotification{
				UUID: "notification-uuid", HostID: hostID,
				Status:  c.notificationStatus,
				Payload: patchNotificationFirstNoticePayload,
			})
			require.NoError(t, err)
			require.Len(t, view.Items, 1)
			require.Equal(t, c.wantStatus, view.Items[0].Status)
			require.Equal(t, c.wantInstallStatus, view.Items[0].InstallStatus)
		})
	}
}

func TestPatchNotificationRenderUpdatedInInventory(t *testing.T) {
	ds := new(mock.Store)
	ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
	kind := &patchNotificationKind{
		ds: ds, notificationSvc: &stubNotificationService{acts: true}, logger: slog.New(slog.DiscardHandler),
	}
	ds.ListPatchNotificationAppsFunc = func(_ context.Context, _ string) ([]fleet.PatchNotificationAppDetail, error) {
		return []fleet.PatchNotificationAppDetail{{
			SoftwareTitleID: 10, SoftwareInstallerID: new(uint(20)), Name: "1Password", UpdatedInInventory: true,
		}}, nil
	}
	ds.ListPatchNotificationAppInstallStatusesFunc = func(_ context.Context, _ string) (map[uint]fleet.SoftwareInstallerStatus, error) {
		return nil, nil
	}
	ds.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) { return &fleet.AppConfig{}, nil }
	ds.GetDeviceAuthTokenIfFreshFunc = func(_ context.Context, _ uint, _ time.Duration) (string, error) {
		return "device-token", nil
	}
	ds.GetPatchNotificationFunc = func(_ context.Context, _ string) (*fleet.PatchNotification, error) {
		return nil, nil
	}

	// render an acted notification whose app the deadline found updated in inventory with no Fleet install, the app should show updated
	view, err := kind.Render(t.Context(), &notifications_api.EndUserNotification{
		UUID: "notification-uuid", HostID: 1,
		Status:  notifications_api.EndUserNotificationActed,
		Payload: patchNotificationReminderPayload,
	})
	require.NoError(t, err)
	require.Len(t, view.Items, 1)
	require.Equal(t, "Updated", view.Items[0].Status)
	require.Equal(t, "installed", view.Items[0].InstallStatus)
}

// A notification whose apps are gone, after an admin deletes the title, fails rather than retrying.
func TestPatchNotificationRenderWithNoApps(t *testing.T) {
	ds := new(mock.Store)
	ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
	notificationSvc := &stubNotificationService{acts: true}
	kind := &patchNotificationKind{
		ds: ds, notificationSvc: notificationSvc, logger: slog.New(slog.DiscardHandler),
	}
	ds.ListPatchNotificationAppsFunc = func(_ context.Context, _ string) ([]fleet.PatchNotificationAppDetail, error) {
		return nil, nil
	}

	view, err := kind.Render(context.Background(), &notifications_api.EndUserNotification{
		UUID: "notification-uuid", HostID: 1,
		Status:  notifications_api.EndUserNotificationDispatched,
		Payload: patchNotificationFirstNoticePayload,
	})
	require.Error(t, err)
	require.Nil(t, view)
	require.Equal(t, notifications_api.EndUserNotificationReasonNothingToShow, notificationSvc.failedReason)
}

func TestShouldNotificationBeReminder(t *testing.T) {
	now := time.Now().UTC()

	cases := []struct {
		name      string
		installAt *time.Time
		want      bool
	}{
		{"a notification with no install_at is not the reminder", nil, false},
		{"a notification with install_at more than 5 minutes ahead is not the reminder", new(now.Add(6 * time.Minute)), false},
		{"a notification with install_at within 5 minutes is the reminder", new(now.Add(4 * time.Minute)), true},
		{"a notification past install_at is not the reminder", new(now.Add(-time.Minute)), false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := shouldNotificationBeReminder(&fleet.PatchNotification{InstallAt: c.installAt}, now)
			require.Equal(t, c.want, got)
		})
	}
}

// What the activity OnOutcome records: which apps and policies it names, which
// of the two notices it was for, and whether the outcome was a success or a
// failure. TestSaveHostSoftwareInstallResultAppOpenSkip and the integration
// suite exercise real script outcomes; this is the decision on its own.
func TestPatchNotificationOnOutcome(t *testing.T) {
	const hostID = uint(1)

	twoAppsTwoPolicies := []fleet.PatchNotificationAppDetail{
		{SoftwareTitleID: 10, Name: "AppOne", PolicyID: new(uint(30))},
		{SoftwareTitleID: 11, Name: "AppTwo", PolicyID: new(uint(31))},
	}

	cases := []struct {
		name string
		// notification.Payload: the reminder flag the view's copy already keys off
		reminder bool
		// the previous attempt's outcome, nil if this is the first attempt
		lastExitCode *int64

		outcome notifications_api.NotificationOutcome
		apps    []fleet.PatchNotificationAppDetail

		wantNoActivity bool
		wantStatus     string
		wantTimeBefore int
		wantTitles     []string
		wantSoftware   []fleet.NotifySoftwareTitle
		wantPolicyIDs  []uint
	}{
		{
			name:           "a displayed first notice records an activity naming every app and policy",
			outcome:        notifications_api.NotificationOutcome{Displayed: true, ExitCode: 0, ExecutionID: "exec-1"},
			apps:           twoAppsTwoPolicies,
			wantStatus:     "success",
			wantTimeBefore: 3600,
			wantTitles:     []string{"AppOne", "AppTwo"},
			wantSoftware: []fleet.NotifySoftwareTitle{
				{Title: "AppOne", TitleID: 10},
				{Title: "AppTwo", TitleID: 11},
			},
			wantPolicyIDs: []uint{30, 31},
		},
		{
			name:           "a displayed reminder records five minutes as its time before",
			reminder:       true,
			outcome:        notifications_api.NotificationOutcome{Displayed: true, ExitCode: 0, ExecutionID: "exec-2"},
			apps:           twoAppsTwoPolicies,
			wantStatus:     "success",
			wantTimeBefore: 300,
			wantTitles:     []string{"AppOne", "AppTwo"},
			wantSoftware: []fleet.NotifySoftwareTitle{
				{Title: "AppOne", TitleID: 10},
				{Title: "AppTwo", TitleID: 11},
			},
			wantPolicyIDs: []uint{30, 31},
		},
		{
			name:           "a screen locked failure is recorded the first time it happens",
			outcome:        notifications_api.NotificationOutcome{Displayed: false, ExitCode: 41, ExecutionID: "exec-3"},
			apps:           twoAppsTwoPolicies,
			wantStatus:     "failed",
			wantTimeBefore: 3600,
			wantTitles:     []string{"AppOne", "AppTwo"},
			wantSoftware: []fleet.NotifySoftwareTitle{
				{Title: "AppOne", TitleID: 10},
				{Title: "AppTwo", TitleID: 11},
			},
			wantPolicyIDs: []uint{30, 31},
		},
		{
			name:           "a repeat of the same failure is not recorded again",
			lastExitCode:   new(int64(41)),
			outcome:        notifications_api.NotificationOutcome{Displayed: false, ExitCode: 41, ExecutionID: "exec-4"},
			apps:           twoAppsTwoPolicies,
			wantNoActivity: true,
		},
		{
			name:           "a different failure after an earlier one is still recorded",
			lastExitCode:   new(int64(41)),
			outcome:        notifications_api.NotificationOutcome{Displayed: false, ExitCode: 42, ExecutionID: "exec-5"},
			apps:           twoAppsTwoPolicies,
			wantStatus:     "failed",
			wantTimeBefore: 3600,
			wantTitles:     []string{"AppOne", "AppTwo"},
			wantSoftware: []fleet.NotifySoftwareTitle{
				{Title: "AppOne", TitleID: 10},
				{Title: "AppTwo", TitleID: 11},
			},
			wantPolicyIDs: []uint{30, 31},
		},
		{
			name:           "a failure on a notification with no apps left is not recorded",
			outcome:        notifications_api.NotificationOutcome{Displayed: false, ExitCode: -2, ExecutionID: "exec-8"},
			apps:           nil,
			wantNoActivity: true,
		},
		{
			// a policy deleted after the notification was created leaves
			// patch_notification_apps.policy_id null, but its app is still named
			name:    "an app whose policy was deleted is still listed, without a policy id",
			outcome: notifications_api.NotificationOutcome{Displayed: true, ExitCode: 0, ExecutionID: "exec-6"},
			apps: []fleet.PatchNotificationAppDetail{
				{SoftwareTitleID: 10, Name: "AppOne", PolicyID: new(uint(30))},
				{SoftwareTitleID: 12, Name: "AppThree", PolicyID: nil},
			},
			wantStatus:     "success",
			wantTimeBefore: 3600,
			wantTitles:     []string{"AppOne", "AppThree"},
			wantSoftware: []fleet.NotifySoftwareTitle{
				{Title: "AppOne", TitleID: 10},
				{Title: "AppThree", TitleID: 12},
			},
			wantPolicyIDs: []uint{30},
		},
		{
			// Three cases colliding at app.DisplayName == app.Name:
			//   - AppOne has an override that differs from the raw name
			//   - AppTwo has no override (DisplayNameOverride nil, DisplayName=COALESCE
			//     fallback to Name)
			//   - Microsoft.CompanyPortal has an override explicitly EQUAL to the raw name
			//     (admin pinning the dotted form against the FE's WELL_KNOWN normalization).
			// Only the no-override case must leave DisplayName nil on the activity.
			name:    "an admin display name override is snapshotted into software",
			outcome: notifications_api.NotificationOutcome{Displayed: true, ExitCode: 0, ExecutionID: "exec-7"},
			apps: []fleet.PatchNotificationAppDetail{
				{SoftwareTitleID: 10, Name: "AppOne", DisplayName: "Custom AppOne", DisplayNameOverride: new("Custom AppOne"), PolicyID: new(uint(30))},
				{SoftwareTitleID: 11, Name: "AppTwo", DisplayName: "AppTwo", DisplayNameOverride: nil, PolicyID: new(uint(31))},
				{SoftwareTitleID: 12, Name: "Microsoft.CompanyPortal", DisplayName: "Microsoft.CompanyPortal", DisplayNameOverride: new("Microsoft.CompanyPortal"), PolicyID: new(uint(32))},
			},
			wantStatus:     "success",
			wantTimeBefore: 3600,
			wantTitles:     []string{"AppOne", "AppTwo", "Microsoft.CompanyPortal"},
			wantSoftware: []fleet.NotifySoftwareTitle{
				{Title: "AppOne", TitleID: 10, DisplayName: new("Custom AppOne")},
				{Title: "AppTwo", TitleID: 11},
				{Title: "Microsoft.CompanyPortal", TitleID: 12, DisplayName: new("Microsoft.CompanyPortal")},
			},
			wantPolicyIDs: []uint{30, 31, 32},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
			ds.ListPatchNotificationAppsFunc = func(_ context.Context, _ string) ([]fleet.PatchNotificationAppDetail, error) {
				return c.apps, nil
			}
			ds.HostLiteByIDFunc = func(_ context.Context, _ uint) (*fleet.HostLite, error) {
				return &fleet.HostLite{ID: hostID, ComputerName: "Test Host"}, nil
			}
			// the deadline the display lands on, which the activity reports back
			var gotLeadTime time.Duration
			deadline := time.Now().UTC().Add(time.Hour)
			ds.SetPatchNotificationInstallAtFunc = func(_ context.Context, _ string, installAt time.Time) (time.Time, error) {
				gotLeadTime = time.Until(installAt).Round(time.Minute)
				return deadline, nil
			}

			writer := &capturingActivityWriter{}
			kind := &patchNotificationKind{ds: ds, activities: writer, logger: slog.New(slog.DiscardHandler)}

			payload := patchNotificationFirstNoticePayload
			if c.reminder {
				payload = patchNotificationReminderPayload
			}
			notification := &notifications_api.EndUserNotification{
				UUID: "notification-uuid", HostID: hostID, Payload: payload, LastExitCode: c.lastExitCode,
				Status: notifications_api.EndUserNotificationDispatched,
			}

			err := kind.OnOutcome(context.Background(), notification, c.outcome)
			require.NoError(t, err)

			if c.wantNoActivity {
				require.False(t, writer.invoked)
				return
			}

			require.True(t, writer.invoked)
			activity, ok := writer.activity.(fleet.ActivityTypeNotifiedEndUserBeforePatching)
			require.True(t, ok)

			require.Equal(t, hostID, activity.HostID)
			require.Equal(t, "Test Host", activity.HostDisplayName)
			require.Equal(t, notification.UUID, activity.PatchNotificationUUID)
			require.Equal(t, c.wantStatus, activity.Status)
			require.Equal(t, new(c.wantTimeBefore), activity.TimeBefore)

			// Only a displayed outcome sets install_at, and it is set from the lead time of the
			// notification that was displayed, so a reminder sets it 5 minutes out, not an hour.
			if c.wantStatus != "success" {
				require.False(t, ds.SetPatchNotificationInstallAtFuncInvoked)
				require.Nil(t, activity.InstallAt)
			} else {
				require.True(t, ds.SetPatchNotificationInstallAtFuncInvoked)
				require.Equal(t, time.Duration(c.wantTimeBefore)*time.Second, gotLeadTime)
				require.NotNil(t, activity.InstallAt)
				require.Equal(t, deadline, *activity.InstallAt)
			}
			require.Equal(t, c.outcome.ExecutionID, activity.ScriptExecutionID)
			require.NotNil(t, activity.ExitCode)
			require.Equal(t, c.outcome.ExitCode, *activity.ExitCode)

			require.Equal(t, c.wantTitles, activity.SoftwareTitles)
			require.Equal(t, c.wantSoftware, activity.Software)
			require.Equal(t, c.wantPolicyIDs, activity.PolicyIDs)
		})
	}
}

func TestRemindAndInstallDuePatches(t *testing.T) {
	const (
		hostID           = uint(1)
		oneTitleID       = uint(10)
		twoTitleID       = uint(11)
		oneInstallerID   = uint(20)
		twoInstallerID   = uint(21)
		policyID         = uint(30)
		installerVersion = "2.0.0"
	)

	// Both apps are a version behind what their installer would put on the host.
	behind := map[uint]string{oneTitleID: "1.0.0", twoTitleID: "1.0.0"}

	displayedAt := time.Now().UTC().Add(-55 * time.Minute)
	appAddedAt := time.Now().UTC().Add(-50 * time.Minute)

	cases := []struct {
		name string
		// how far the deadline is from now, negative once it has passed
		untilDeadline time.Duration
		displayed     bool
		reminder      bool
		// software inventory by software title id
		installedVersions map[uint]string
		// when Fleet last finished installing the first app, if it did
		lastInstalled *time.Time
		// the first app's install request fails, which must not stop the second being queued
		firstInstallFails bool
		// an install for the first app is already on the host's queue
		pendingInstall bool
		// that pending install runs the app open query, so it skips while the app is open
		pendingInstallSkipsWhenOpen bool
		// ActOnNotification: an Update now got there first
		alreadyActed bool
		// the notification is already acted, which an earlier pass stopping part way through leaves behind
		statusActed bool
		hostOffline bool
		// an earlier deadline pass recorded the first app as updated in inventory
		firstAppUpdatedInInventory bool
		// the first app's policy turned the notification's patch option off, or was deleted
		firstAppPolicyOptionChanged bool

		wantReminder bool
		wantInstalls []uint
		// the pass tried to take the notification, whether or not it got it
		wantActed       bool
		wantAppsDropped []uint
		// apps set as queued without an install, checked as a subset because the pass also marks the apps it queues
		wantMarkedQueued []uint
		// apps recorded as updated in the host's software inventory
		wantUpdatedInInventory []uint
	}{
		{
			name:              "an app updated during the hour is dropped from the reminder",
			untilDeadline:     4 * time.Minute,
			displayed:         true,
			installedVersions: map[uint]string{oneTitleID: installerVersion, twoTitleID: "1.0.0"},
			wantReminder:      true,
			wantAppsDropped:   []uint{oneTitleID},
		},
		{
			name:              "every app updated during the hour means no reminder and nothing to install",
			untilDeadline:     4 * time.Minute,
			displayed:         true,
			installedVersions: map[uint]string{oneTitleID: installerVersion, twoTitleID: installerVersion},
			wantActed:         true,
			wantAppsDropped:   []uint{oneTitleID, twoTitleID},
		},
		{
			// Version strings are not compared, only matched, so a host carrying something other than
			// what the installer would put down is treated as still needing the update.
			name:              "an app the host is on a different version of is still updated at the deadline",
			untilDeadline:     -time.Minute,
			displayed:         true,
			reminder:          true,
			installedVersions: map[uint]string{oneTitleID: "9.0.0", twoTitleID: "1.0.0"},
			wantActed:         true,
			wantInstalls:      []uint{oneInstallerID, twoInstallerID},
		},
		{
			name:                   "an app the host's software inventory shows on the installer's version is recorded as updated in inventory without an install at the deadline",
			untilDeadline:          -time.Minute,
			displayed:              true,
			reminder:               true,
			installedVersions:      map[uint]string{oneTitleID: installerVersion, twoTitleID: "1.0.0"},
			wantActed:              true,
			wantInstalls:           []uint{twoInstallerID},
			wantUpdatedInInventory: []uint{oneTitleID},
		},
		{
			// Fleet's own install record catches a My device self-service update before the host's
			// software inventory has refreshed to show it
			name:              "an app Fleet installed since it was added to the notification is not installed again",
			untilDeadline:     -time.Minute,
			displayed:         true,
			reminder:          true,
			installedVersions: behind,
			lastInstalled:     new(appAddedAt.Add(time.Minute)),
			wantActed:         true,
			wantInstalls:      []uint{twoInstallerID},
			wantMarkedQueued:  []uint{oneTitleID},
		},
		{
			// the app was added after Fleet's install finished, because its policy failed anyway, so
			// that install is no evidence the app is up to date
			name:              "an app Fleet installed before it was added to the notification is still installed",
			untilDeadline:     -time.Minute,
			displayed:         true,
			reminder:          true,
			installedVersions: behind,
			lastInstalled:     new(appAddedAt.Add(-time.Minute)),
			wantActed:         true,
			wantInstalls:      []uint{oneInstallerID, twoInstallerID},
		},
		{
			// a pass that misses the reminder window leaves the first notice as the last one
			// displayed with install_at already past, and the reminder is sent late rather than
			// skipped so the apps never close without their 5 minute warning
			name:              "a deadline reached with the first notice still displayed sends the reminder",
			untilDeadline:     -time.Minute,
			displayed:         true,
			installedVersions: behind,
			wantReminder:      true,
		},
		{
			name:              "an app whose install request fails does not stop the others being queued",
			untilDeadline:     -time.Minute,
			displayed:         true,
			reminder:          true,
			installedVersions: behind,
			firstInstallFails: true,
			wantActed:         true,
			wantInstalls:      []uint{twoInstallerID},
		},
		{
			name:              "an app with an install already pending is not queued again",
			untilDeadline:     -time.Minute,
			displayed:         true,
			reminder:          true,
			installedVersions: behind,
			pendingInstall:    true,
			wantActed:         true,
			wantInstalls:      []uint{twoInstallerID},
		},
		{
			// The policy queues its installs with the app open query attached, so a pending one of
			// those skips for the same reason the deadline exists.
			name:                        "an app whose pending install skips while the app is open is queued anyway",
			untilDeadline:               -time.Minute,
			displayed:                   true,
			reminder:                    true,
			installedVersions:           behind,
			pendingInstall:              true,
			pendingInstallSkipsWhenOpen: true,
			wantActed:                   true,
			wantInstalls:                []uint{oneInstallerID, twoInstallerID},
		},
		{
			// if an earlier pass set the status to acted and then stopped before queueing, the apps
			// are still unhandled. ActOnNotification returns false against that status, and
			// the acted status read with the notification is what lets this pass carry on and queue them.
			name:              "an acted notification with an app still unhandled has its installs queued",
			untilDeadline:     -time.Minute,
			displayed:         true,
			reminder:          true,
			statusActed:       true,
			alreadyActed:      true,
			installedVersions: behind,
			wantActed:         true,
			wantInstalls:      []uint{oneInstallerID, twoInstallerID},
		},
		{
			name:              "a notification acted on from the 1 hour notice with an app still unhandled has its installs queued",
			untilDeadline:     -time.Minute,
			displayed:         true,
			statusActed:       true,
			alreadyActed:      true,
			installedVersions: behind,
			wantActed:         true,
			wantInstalls:      []uint{oneInstallerID, twoInstallerID},
		},
		{
			// the inventory reports the old version again by the time a later pass finishes the installs
			name:                       "an acted notification with an app an earlier pass recorded as updated in inventory does not install that app",
			untilDeadline:              -time.Minute,
			displayed:                  true,
			reminder:                   true,
			statusActed:                true,
			alreadyActed:               true,
			firstAppUpdatedInInventory: true,
			installedVersions:          behind,
			wantActed:                  true,
			wantInstalls:               []uint{twoInstallerID},
		},
		{
			name:              "an Update now that got there first stops the deadline installing the same apps again",
			untilDeadline:     -time.Minute,
			displayed:         true,
			reminder:          true,
			installedVersions: behind,
			alreadyActed:      true,
			wantActed:         true,
		},
		{
			name:              "a deadline reached on an offline host sends the notification again instead of installing",
			untilDeadline:     -time.Minute,
			displayed:         true,
			reminder:          true,
			installedVersions: behind,
			hostOffline:       true,
			wantReminder:      true,
		},
		{
			// the installs are partly queued already, so the rest go out even with the host offline
			name:              "an acted notification with an app still unhandled on an offline host has its installs queued",
			untilDeadline:     -time.Minute,
			displayed:         true,
			reminder:          true,
			statusActed:       true,
			alreadyActed:      true,
			hostOffline:       true,
			installedVersions: behind,
			wantActed:         true,
			wantInstalls:      []uint{oneInstallerID, twoInstallerID},
		},
		{
			name:                        "an app whose policy changed patch option is dropped from the reminder",
			untilDeadline:               4 * time.Minute,
			displayed:                   true,
			installedVersions:           behind,
			firstAppPolicyOptionChanged: true,
			wantReminder:                true,
			wantAppsDropped:             []uint{oneTitleID},
		},
		{
			name:                        "an app whose policy changed patch option is not installed at the deadline",
			untilDeadline:               -time.Minute,
			displayed:                   true,
			reminder:                    true,
			installedVersions:           behind,
			firstAppPolicyOptionChanged: true,
			wantActed:                   true,
			wantInstalls:                []uint{twoInstallerID},
			wantMarkedQueued:            []uint{oneTitleID},
		},
		{
			// an offline host and a reminder still on its way both leave displayed_at null, and
			// neither has been seen, so the pass waits for the reminder to reach the screen
			name:              "a notification past install_at with no displayed_at does nothing",
			untilDeadline:     -time.Minute,
			reminder:          true,
			installedVersions: behind,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
			notificationSvc := &stubNotificationService{acts: !c.alreadyActed}
			kind := &patchNotificationKind{
				ds: ds, notificationSvc: notificationSvc, logger: slog.New(slog.DiscardHandler),
			}

			payload := patchNotificationFirstNoticePayload
			if c.reminder {
				payload = patchNotificationReminderPayload
			}
			var displayed *time.Time
			if c.displayed {
				displayed = &displayedAt
			}
			status := notifications_api.EndUserNotificationDispatched
			if c.statusActed {
				status = notifications_api.EndUserNotificationActed
			}
			var gotCutoff time.Time
			ds.ListPatchNotificationsDueFunc = func(_ context.Context, cutoff time.Time, limit int) ([]fleet.PatchNotificationDue, error) {
				gotCutoff = cutoff
				require.Equal(t, duePatchNotificationBatchSize, limit)
				return []fleet.PatchNotificationDue{{
					NotificationUUID: "notification-uuid",
					HostID:           hostID,
					Status:           status,
					Payload:          payload,
					DisplayedAt:      displayed,
					InstallAt:        time.Now().UTC().Add(c.untilDeadline),
					HostOnline:       !c.hostOffline,
				}}, nil
			}

			// dropped software titles stop being returned, as deleting their rows would do
			dropped := make(map[uint]struct{})
			var appReads int
			ds.ListPatchNotificationAppsForNotificationsFunc = func(_ context.Context, uuids []string) (map[string][]fleet.PatchNotificationAppDetail, error) {
				appReads++
				all := []fleet.PatchNotificationAppDetail{
					{SoftwareTitleID: oneTitleID, SoftwareInstallerID: new(oneInstallerID), PolicyID: new(policyID), InstallerVersion: installerVersion, CreatedAt: appAddedAt, UpdatedInInventory: c.firstAppUpdatedInInventory, PolicyOptionChanged: c.firstAppPolicyOptionChanged},
					{SoftwareTitleID: twoTitleID, SoftwareInstallerID: new(twoInstallerID), PolicyID: new(policyID), InstallerVersion: installerVersion, CreatedAt: appAddedAt},
				}
				listed := make([]fleet.PatchNotificationAppDetail, 0, len(all))
				for _, app := range all {
					if _, gone := dropped[app.SoftwareTitleID]; !gone {
						listed = append(listed, app)
					}
				}
				return map[string][]fleet.PatchNotificationAppDetail{uuids[0]: listed}, nil
			}
			var gotDropped []uint
			ds.DeletePatchNotificationAppsFunc = func(_ context.Context, _ string, softwareTitleIDs []uint) error {
				for _, titleID := range softwareTitleIDs {
					dropped[titleID] = struct{}{}
				}
				gotDropped = append(gotDropped, softwareTitleIDs...)
				return nil
			}

			var versionReads int
			ds.ListSoftwareTitleVersionsForHostsFunc = func(_ context.Context, hostIDs []uint, titleIDs []uint) ([]fleet.HostSoftwareTitleVersion, error) {
				versionReads++
				versions := make([]fleet.HostSoftwareTitleVersion, 0, len(titleIDs))
				for _, titleID := range titleIDs {
					if installed, ok := c.installedVersions[titleID]; ok {
						versions = append(versions, fleet.HostSoftwareTitleVersion{
							HostID: hostID, SoftwareTitleID: titleID, Version: installed,
						})
					}
				}
				return versions, nil
			}
			var installDataReads int
			ds.ListLastTitleInstallDataForHostsFunc = func(_ context.Context, hostIDs []uint, _ []uint) (map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData, error) {
				installDataReads++
				firstAppInstalls := make([]*fleet.HostLastInstallData, 0, 2)
				if c.lastInstalled != nil {
					firstAppInstalls = append(firstAppInstalls, &fleet.HostLastInstallData{
						Status: new(fleet.SoftwareInstalled), UpdatedAt: *c.lastInstalled,
					})
				}
				if c.pendingInstall {
					firstAppInstalls = append(firstAppInstalls, &fleet.HostLastInstallData{
						Status:                  new(fleet.SoftwareInstallPending),
						OverridePreInstallQuery: c.pendingInstallSkipsWhenOpen,
					})
				}
				if len(firstAppInstalls) == 0 {
					return nil, nil
				}
				return map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData{
					{HostID: hostID, SoftwareTitleID: oneTitleID}: firstAppInstalls,
				}, nil
			}

			var installs []uint
			ds.InsertSoftwareInstallRequestFunc = func(_ context.Context, gotHostID uint, installerID uint, opts fleet.HostSoftwareInstallOptions) (string, error) {
				require.Equal(t, hostID, gotHostID)
				require.False(t, opts.OverridePreInstallQuery, "the deadline forces the install, so the app being open must not stop it")
				require.NotNil(t, opts.PolicyID)
				require.Equal(t, policyID, *opts.PolicyID)
				if c.firstInstallFails && installerID == oneInstallerID {
					return "", errors.New("insert failed")
				}
				installs = append(installs, installerID)
				return "", nil
			}
			var markedQueued []uint
			ds.SetPatchNotificationAppsQueuedFunc = func(_ context.Context, _ string, softwareTitleIDs []uint) error {
				markedQueued = append(markedQueued, softwareTitleIDs...)
				return nil
			}
			var updatedInInventory []uint
			ds.SetPatchNotificationAppsUpdatedInInventoryFunc = func(_ context.Context, _ string, softwareTitleIDs []uint) error {
				updatedInInventory = append(updatedInInventory, softwareTitleIDs...)
				return nil
			}

			passErr := kind.RemindAndInstallDuePatches(context.Background())
			if c.firstInstallFails {
				require.Error(t, passErr)
				require.NotContains(t, markedQueued, oneTitleID, "the app that failed stays unmarked so a later pass retries it")
			} else {
				require.NoError(t, passErr)
			}

			require.WithinDuration(t, time.Now().UTC().Add(patchNotificationReminderBefore), gotCutoff, time.Minute,
				"the cutoff is install_at plus the reminder lead time")

			// one read each per batch, not one per notification
			require.Equal(t, 1, appReads)
			require.Equal(t, 1, versionReads)
			require.Equal(t, 1, installDataReads)

			require.ElementsMatch(t, c.wantInstalls, installs)
			require.ElementsMatch(t, c.wantAppsDropped, gotDropped)
			require.Subset(t, markedQueued, c.wantMarkedQueued)
			require.ElementsMatch(t, c.wantUpdatedInInventory, updatedInInventory)
			require.Equal(t, c.wantActed, notificationSvc.actInvoked)

			if !c.wantReminder {
				require.False(t, notificationSvc.delayInvoked)
				return
			}
			require.True(t, notificationSvc.delayInvoked)
			if c.hostOffline {
				require.JSONEq(t, string(patchNotificationFirstNoticePayload), string(notificationSvc.delayPayload),
					"a reminder toast still open switches to the 1 hour copy")
				return
			}
			require.Nil(t, notificationSvc.delayPayload, "the notice is set when orbit fetches the script")
		})
	}
}

func TestNextPatchDeadline(t *testing.T) {
	mustLoad := func(name string) *time.Location {
		loc, err := time.LoadLocation(name)
		require.NoError(t, err)
		return loc
	}
	utc := time.UTC
	tokyo := mustLoad("Asia/Tokyo")
	newYork := mustLoad("America/New_York")
	berlin := mustLoad("Europe/Berlin")
	havana := mustLoad("America/Havana")
	at := func(year int, month time.Month, day, hour, minute int) time.Time {
		return time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
	}

	cases := []struct {
		name   string
		now    time.Time
		loc    *time.Location
		days   []string
		hour   int
		minute int
		want   time.Time // zero means no deadline
		// wall time the host sees at the deadline
		wantLocalHour, wantLocalMinute int
	}{
		{
			name: "same day before the notice", now: at(2026, 10, 27, 10, 0), loc: utc,
			days: []string{"tuesday"}, hour: 17, want: at(2026, 10, 27, 17, 0), wantLocalHour: 17,
		},
		{
			name: "same day one minute before the notice", now: at(2026, 10, 27, 15, 59), loc: utc,
			days: []string{"tuesday"}, hour: 17, want: at(2026, 10, 27, 17, 0), wantLocalHour: 17,
		},
		{
			name: "same day at the notice goes to the following week", now: at(2026, 10, 27, 16, 0), loc: utc,
			days: []string{"tuesday"}, hour: 17, want: at(2026, 11, 3, 17, 0), wantLocalHour: 17,
		},
		{
			name: "same day inside the final hour goes to the following week", now: at(2026, 10, 27, 16, 30), loc: utc,
			days: []string{"tuesday"}, hour: 17, want: at(2026, 11, 3, 17, 0), wantLocalHour: 17,
		},
		{
			name: "after the deadline goes to the following week", now: at(2026, 10, 27, 18, 0), loc: utc,
			days: []string{"tuesday"}, hour: 17, want: at(2026, 11, 3, 17, 0), wantLocalHour: 17,
		},
		{
			name: "tomorrow just after midnight with the notice already passed goes to the following week", now: at(2026, 10, 26, 23, 30), loc: utc,
			days: []string{"tuesday"}, minute: 15, want: at(2026, 11, 3, 0, 15), wantLocalMinute: 15,
		},
		{
			name: "several days ahead", now: at(2026, 10, 21, 12, 0), loc: utc,
			days: []string{"tuesday"}, hour: 17, want: at(2026, 10, 27, 17, 0), wantLocalHour: 17,
		},
		{
			name: "the nearest of several days", now: at(2026, 10, 21, 12, 0), loc: utc,
			days: []string{"monday", "friday"}, hour: 9, minute: 30, want: at(2026, 10, 23, 9, 30), wantLocalHour: 9, wantLocalMinute: 30,
		},
		{
			name: "a full week wrap", now: at(2026, 10, 28, 12, 0), loc: utc,
			days: []string{"wednesday"}, hour: 11, want: at(2026, 11, 4, 11, 0), wantLocalHour: 11,
		},
		{
			name: "empty days", now: at(2026, 10, 21, 12, 0), loc: utc,
			days: nil, hour: 17,
		},
		{
			name: "the host's local day decides, not UTC", now: at(2026, 10, 27, 8, 30), loc: tokyo,
			days: []string{"tuesday"}, hour: 17, want: at(2026, 11, 3, 8, 0), wantLocalHour: 17,
		},
		{
			name: "New York falls back before the deadline", now: at(2026, 10, 28, 12, 0), loc: newYork,
			days: []string{"tuesday"}, hour: 17, want: at(2026, 11, 3, 22, 0), wantLocalHour: 17,
		},
		{
			name: "New York springs forward before the deadline", now: at(2027, 3, 10, 12, 0), loc: newYork,
			days: []string{"monday"}, hour: 17, want: at(2027, 3, 15, 21, 0), wantLocalHour: 17,
		},
		{
			name: "Berlin falls back before the deadline", now: at(2026, 10, 21, 12, 0), loc: berlin,
			days: []string{"tuesday"}, hour: 17, want: at(2026, 10, 27, 16, 0), wantLocalHour: 17,
		},
		{
			name: "Berlin springs forward before the deadline", now: at(2027, 3, 24, 12, 0), loc: berlin,
			days: []string{"monday"}, hour: 17, want: at(2027, 3, 29, 15, 0), wantLocalHour: 17,
		},
		{
			name: "Havana springs forward at midnight on the deadline day", now: at(2026, 3, 2, 5, 30), loc: havana,
			days: []string{"sunday"}, hour: 17, want: at(2026, 3, 8, 21, 0), wantLocalHour: 17,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := nextPatchDeadline(c.now, c.loc, c.days, c.hour, c.minute)
			if c.want.IsZero() {
				require.False(t, ok)
				return
			}
			require.True(t, ok)
			require.Equal(t, time.UTC, got.Location())
			require.True(t, c.want.Equal(got), "want %s, got %s", c.want, got)
			local := got.In(c.loc)
			require.Equal(t, c.wantLocalHour, local.Hour())
			require.Equal(t, c.wantLocalMinute, local.Minute())
		})
	}
}

var allWeekdays = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

// The skip path of a deadline policy. The datastore and the notifications context are mocked, so
// only which notification the skip lands on and when it is scheduled is tested.
func TestCreatePatchDeadlineNotificationForEndUser(t *testing.T) {
	const (
		hostID      = uint(1)
		titleID     = uint(10)
		createdUUID = "created-uuid"
		awaitingID  = "awaiting-uuid"
	)

	type fixture struct {
		svc              *Service
		ds               *mock.Store
		notificationsSvc *mock.MockNotificationsService
		calls            []string
		settingsTeamID   *uint
		created          *notifications_api.EndUserNotification
		addedTo          string
		rescheduled      *struct {
			hostID        uint
			kind          string
			nextAttemptAt time.Time
			expiresAt     time.Time
		}
	}

	newFixture := func(t *testing.T, settings *fleet.PatchDeadlineSettings) *fixture {
		f := &fixture{ds: new(mock.Store), notificationsSvc: &mock.MockNotificationsService{}}
		f.svc = &Service{ds: f.ds, logger: slog.New(slog.DiscardHandler), notificationsSvc: f.notificationsSvc}
		f.ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
		f.ds.ListPatchNotificationAppsFunc = func(context.Context, string) ([]fleet.PatchNotificationAppDetail, error) { return nil, nil }
		f.notificationsSvc.ListHostNotificationsFunc = func(context.Context, uint, string) ([]*notifications_api.EndUserNotification, error) { return nil, nil }

		f.ds.GetPatchDeadlineSettingsFunc = func(_ context.Context, teamID uint) (*fleet.PatchDeadlineSettings, error) {
			f.settingsTeamID = &teamID
			return settings, nil
		}
		f.notificationsSvc.RescheduleNotificationsAwaitingDispatchFunc = func(_ context.Context, hostID uint, kind string, nextAttemptAt, expiresAt time.Time) error {
			f.calls = append(f.calls, "reschedule")
			f.rescheduled = &struct {
				hostID        uint
				kind          string
				nextAttemptAt time.Time
				expiresAt     time.Time
			}{hostID, kind, nextAttemptAt, expiresAt}
			return nil
		}
		f.ds.PatchNotificationExistsForAppFunc = func(context.Context, uint, uint) (bool, error) {
			f.calls = append(f.calls, "exists")
			return false, nil
		}
		f.ds.ListLastTitleInstallDataForHostsFunc = func(context.Context, []uint, []uint) (map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData, error) {
			return nil, nil
		}
		f.ds.GetPatchNotificationFunc = func(context.Context, string) (*fleet.PatchNotification, error) {
			return nil, nil
		}
		f.notificationsSvc.CreateNotificationFunc = func(_ context.Context, n *notifications_api.EndUserNotification) (*notifications_api.EndUserNotification, error) {
			f.created = n
			return &notifications_api.EndUserNotification{UUID: createdUUID}, nil
		}
		f.ds.NewPatchNotificationFunc = func(context.Context, string) error { return nil }
		f.ds.AddPatchNotificationAppFunc = func(_ context.Context, notificationUUID string, _ fleet.PatchNotificationApp) error {
			f.addedTo = notificationUUID
			return nil
		}
		return f
	}

	skip := func(f *fixture, host *fleet.Host, deadline bool) error {
		return f.svc.createPatchNotificationForEndUser(t.Context(), host, &fleet.HostSoftwareInstallerResult{
			InstallUUID:         "install-uuid",
			SoftwareTitleID:     new(titleID),
			SoftwareInstallerID: new(uint(20)),
			HostTeamID:          host.TeamID,
			PolicyID:            new(uint(30)),
			PatchDeadline:       deadline,
		})
	}

	// the first 16:00 UTC after now, which is the notice for a 17:00 deadline every day of the week
	nextNotice := func() time.Time {
		notice := time.Now().UTC().Truncate(24 * time.Hour).Add(16 * time.Hour)
		if !notice.After(time.Now().UTC()) {
			notice = notice.Add(24 * time.Hour)
		}
		return notice
	}
	dailyAt17 := &fleet.PatchDeadlineSettings{Days: allWeekdays, Time: "17:00"}

	t.Run("a skip creates a deadline notification an hour before the next deadline", func(t *testing.T) {
		f := newFixture(t, dailyAt17)
		notice := nextNotice()
		require.NoError(t, skip(f, &fleet.Host{ID: hostID, TimeZone: new("UTC")}, true))
		if !notice.Equal(nextNotice()) {
			t.Skip("the run crossed the notice time")
		}

		require.NotNil(t, f.created)
		require.Equal(t, fleet.PatchDeadlineNotificationKind, f.created.Kind)
		require.NotNil(t, f.created.NextAttemptAt)
		require.True(t, notice.Equal(*f.created.NextAttemptAt), "want %s, got %s", notice, *f.created.NextAttemptAt)
		require.NotNil(t, f.created.ExpiresAt)
		require.True(t, notice.Add(24*time.Hour).Equal(*f.created.ExpiresAt))
		require.Equal(t, createdUUID, f.addedTo)
	})

	t.Run("a notify skip is unchanged", func(t *testing.T) {
		f := newFixture(t, dailyAt17)
		require.NoError(t, skip(f, &fleet.Host{ID: hostID, TimeZone: new("UTC")}, false))

		require.NotNil(t, f.created)
		require.Equal(t, fleet.PatchNotificationKind, f.created.Kind)
		require.Nil(t, f.created.NextAttemptAt)
		require.WithinDuration(t, time.Now().UTC().Add(24*time.Hour), *f.created.ExpiresAt, time.Minute)
		require.False(t, f.ds.GetPatchDeadlineSettingsFuncInvoked)
		require.False(t, f.notificationsSvc.RescheduleNotificationsAwaitingDispatchFuncInvoked)
	})

	for _, tz := range []*string{nil, new("")} {
		t.Run("an unknown host timezone schedules nothing: "+ptrString(tz), func(t *testing.T) {
			f := newFixture(t, dailyAt17)
			require.NoError(t, skip(f, &fleet.Host{ID: hostID, TimeZone: tz}, true))

			require.False(t, f.notificationsSvc.CreateNotificationFuncInvoked)
			require.False(t, f.notificationsSvc.RescheduleNotificationsAwaitingDispatchFuncInvoked)
			require.False(t, f.ds.GetPatchDeadlineSettingsFuncInvoked)
			require.Empty(t, f.addedTo)
		})
	}

	t.Run("a timezone Go can't load is an error", func(t *testing.T) {
		f := newFixture(t, dailyAt17)
		require.Error(t, skip(f, &fleet.Host{ID: hostID, TimeZone: new("Not/AZone")}, true))
		require.False(t, f.notificationsSvc.CreateNotificationFuncInvoked)
	})

	t.Run("a fleet with no deadline days schedules nothing", func(t *testing.T) {
		f := newFixture(t, &fleet.PatchDeadlineSettings{Time: "17:00"})
		require.NoError(t, skip(f, &fleet.Host{ID: hostID, TimeZone: new("UTC")}, true))
		require.False(t, f.notificationsSvc.CreateNotificationFuncInvoked)
		require.False(t, f.notificationsSvc.RescheduleNotificationsAwaitingDispatchFuncInvoked)
	})

	t.Run("a host in a fleet uses that fleet's settings and an unassigned host uses fleet 0's", func(t *testing.T) {
		f := newFixture(t, dailyAt17)
		require.NoError(t, skip(f, &fleet.Host{ID: hostID, TeamID: new(uint(5)), TimeZone: new("UTC")}, true))
		require.NotNil(t, f.settingsTeamID)
		require.Equal(t, uint(5), *f.settingsTeamID)

		f = newFixture(t, dailyAt17)
		require.NoError(t, skip(f, &fleet.Host{ID: hostID, TimeZone: new("UTC")}, true))
		require.NotNil(t, f.settingsTeamID)
		require.Equal(t, uint(0), *f.settingsTeamID)
	})

	t.Run("a skip inside the final hour creates an early notice for the following week", func(t *testing.T) {
		deadline := time.Now().UTC().Add(30 * time.Minute).Truncate(time.Minute)
		f := newFixture(t, &fleet.PatchDeadlineSettings{
			Days: []string{strings.ToLower(deadline.Weekday().String())}, Time: deadline.Format("15:04"),
		})
		var target *notifications_api.EndUserNotification
		f.notificationsSvc.NotificationAwaitingDisplayFunc = func(context.Context, uint, string) (*notifications_api.EndUserNotification, error) {
			return target, nil
		}
		f.notificationsSvc.CreateNotificationFunc = func(_ context.Context, n *notifications_api.EndUserNotification) (*notifications_api.EndUserNotification, error) {
			f.created = n
			if n.Kind == fleet.PatchDeadlineNotificationKind {
				n.UUID = createdUUID
				target = n
			}
			return &notifications_api.EndUserNotification{UUID: createdUUID}, nil
		}
		f.ds.ListPatchNotificationAppsFunc = func(_ context.Context, id string) ([]fleet.PatchNotificationAppDetail, error) {
			require.Equal(t, createdUUID, id)
			return []fleet.PatchNotificationAppDetail{{SoftwareTitleID: titleID}}, nil
		}
		require.NoError(t, skip(f, &fleet.Host{ID: hostID, TimeZone: new("UTC")}, true))

		want := deadline.Add(7 * 24 * time.Hour)
		require.NotNil(t, target)
		require.True(t, want.Add(-time.Hour).Equal(*target.NextAttemptAt))
		require.NotNil(t, f.created)
		require.Equal(t, fleet.PatchDeadlineEarlyNotificationKind, f.created.Kind)
		var payload patchDeadlineEarlyPayload
		require.NoError(t, json.Unmarshal(f.created.Payload, &payload))
		require.Equal(t, createdUUID, payload.TargetUUID)
		require.True(t, want.Equal(payload.Deadline), "want %s, got %s", want, payload.Deadline)
	})

	t.Run("the reschedule runs before the early return for an app already on a notification", func(t *testing.T) {
		f := newFixture(t, dailyAt17)
		f.ds.PatchNotificationExistsForAppFunc = func(context.Context, uint, uint) (bool, error) {
			f.calls = append(f.calls, "exists")
			return true, nil
		}
		notice := nextNotice()
		require.NoError(t, skip(f, &fleet.Host{ID: hostID, TimeZone: new("UTC")}, true))
		if !notice.Equal(nextNotice()) {
			t.Skip("the run crossed the notice time")
		}

		require.Equal(t, []string{"reschedule", "exists"}, f.calls)
		require.NotNil(t, f.rescheduled)
		require.Equal(t, hostID, f.rescheduled.hostID)
		require.Equal(t, fleet.PatchDeadlineNotificationKind, f.rescheduled.kind)
		require.True(t, notice.Equal(f.rescheduled.nextAttemptAt))
		require.True(t, notice.Add(24*time.Hour).Equal(f.rescheduled.expiresAt))
		require.False(t, f.notificationsSvc.CreateNotificationFuncInvoked)
	})

	t.Run("a deadline skip joins only a notification at the same notice time", func(t *testing.T) {
		notice := nextNotice()
		cases := []struct {
			name     string
			awaiting *notifications_api.EndUserNotification
			wantJoin bool
		}{
			{"the same notice time", &notifications_api.EndUserNotification{UUID: awaitingID, NextAttemptAt: &notice}, true},
			{"a different notice time", &notifications_api.EndUserNotification{UUID: awaitingID, NextAttemptAt: new(notice.Add(24 * time.Hour))}, false},
			{"no notice time", &notifications_api.EndUserNotification{UUID: awaitingID}, false},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				f := newFixture(t, dailyAt17)
				var askedKinds []string
				f.notificationsSvc.NotificationAwaitingDisplayFunc = func(_ context.Context, _ uint, kind string) (*notifications_api.EndUserNotification, error) {
					askedKinds = append(askedKinds, kind)
					return c.awaiting, nil
				}
				require.NoError(t, skip(f, &fleet.Host{ID: hostID, TimeZone: new("UTC")}, true))
				if !notice.Equal(nextNotice()) {
					t.Skip("the run crossed the notice time")
				}

				wantKinds := []string{fleet.PatchDeadlineNotificationKind}
				if notice.Add(time.Hour).Sub(time.Now().UTC()) >= 2*time.Hour {
					wantKinds = append(wantKinds, fleet.PatchDeadlineNotificationKind)
				}
				require.Equal(t, wantKinds, askedKinds)
				require.Equal(t, !c.wantJoin, f.notificationsSvc.CreateNotificationFuncInvoked)
				if c.wantJoin {
					require.Equal(t, awaitingID, f.addedTo)
				} else {
					require.Equal(t, createdUUID, f.addedTo)
				}
			})
		}
	})

	t.Run("an existing app replaces an expired unseen early notice on re-skip", func(t *testing.T) {
		deadline := time.Now().UTC().Add(72 * time.Hour).Truncate(time.Minute)
		settings := &fleet.PatchDeadlineSettings{Days: []string{strings.ToLower(deadline.Weekday().String())}, Time: deadline.Format("15:04")}
		f := newFixture(t, settings)
		f.ds.PatchNotificationExistsForAppFunc = func(context.Context, uint, uint) (bool, error) { return true, nil }
		target := &notifications_api.EndUserNotification{UUID: awaitingID, NextAttemptAt: new(deadline.Add(-time.Hour))}
		f.notificationsSvc.NotificationAwaitingDisplayFunc = func(context.Context, uint, string) (*notifications_api.EndUserNotification, error) {
			return target, nil
		}
		f.ds.ListPatchNotificationAppsFunc = func(context.Context, string) ([]fleet.PatchNotificationAppDetail, error) {
			return []fleet.PatchNotificationAppDetail{{SoftwareTitleID: titleID}}, nil
		}
		payload, err := json.Marshal(patchDeadlineEarlyPayload{TargetUUID: awaitingID, Deadline: deadline})
		require.NoError(t, err)
		f.notificationsSvc.ListHostNotificationsFunc = func(context.Context, uint, string) ([]*notifications_api.EndUserNotification, error) {
			return []*notifications_api.EndUserNotification{{Payload: payload, Status: notifications_api.EndUserNotificationExpired, ExpiresAt: new(time.Now().Add(-time.Minute))}}, nil
		}
		require.NoError(t, skip(f, &fleet.Host{ID: hostID, TimeZone: new("UTC")}, true))
		require.NotNil(t, f.created)
		require.Equal(t, fleet.PatchDeadlineEarlyNotificationKind, f.created.Kind)
		require.True(t, f.ds.WithHostLockFuncInvoked)
		require.False(t, f.ds.NewPatchNotificationFuncInvoked)
		require.False(t, f.ds.AddPatchNotificationAppFuncInvoked)
	})

	t.Run("a notify skip looks only at notify notifications and a deadline skip only at deadline ones", func(t *testing.T) {
		for _, deadline := range []bool{false, true} {
			f := newFixture(t, dailyAt17)
			wantKind := fleet.PatchNotificationKind
			if deadline {
				wantKind = fleet.PatchDeadlineNotificationKind
			}
			// only a row of the other kind is awaiting display
			f.notificationsSvc.NotificationAwaitingDisplayFunc = func(_ context.Context, _ uint, kind string) (*notifications_api.EndUserNotification, error) {
				if kind == wantKind {
					return nil, nil
				}
				return &notifications_api.EndUserNotification{UUID: awaitingID}, nil
			}
			require.NoError(t, skip(f, &fleet.Host{ID: hostID, TimeZone: new("UTC")}, deadline))

			require.True(t, f.notificationsSvc.CreateNotificationFuncInvoked)
			require.Equal(t, wantKind, f.created.Kind)
			require.Equal(t, createdUUID, f.addedTo)
		}
	})
}

func ptrString(s *string) string {
	if s == nil {
		return "nil"
	}
	return `"` + *s + `"`
}

// The script fetch is when the 1 hour notice is chosen, and the only point before it to drop apps
// the host updated while the notification waited for its deadline.
func TestSetPatchNotificationPayloadForDisplayPrunesUpdatedApps(t *testing.T) {
	const (
		hostID           = uint(1)
		notificationUUID = "notification-uuid"
		updatedTitleID   = uint(10)
		staleTitleID     = uint(11)
	)

	apps := []fleet.PatchNotificationAppDetail{
		{SoftwareTitleID: updatedTitleID, SoftwareInstallerID: new(uint(20)), InstallerVersion: "2.0"},
		{SoftwareTitleID: staleTitleID, SoftwareInstallerID: new(uint(21)), InstallerVersion: "2.0"},
	}

	newService := func(patchNotification *fleet.PatchNotification) (*Service, *mock.Store, *mock.MockNotificationsService, *[]uint, *json.RawMessage) {
		ds := new(mock.Store)
		ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
		notificationsSvc := &mock.MockNotificationsService{}
		svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler), notificationsSvc: notificationsSvc}
		notificationsSvc.GetNotificationFunc = func(context.Context, string) (*notifications_api.EndUserNotification, error) {
			return &notifications_api.EndUserNotification{Kind: fleet.PatchNotificationKind}, nil
		}

		var deleted []uint
		var payload json.RawMessage
		ds.GetPatchNotificationFunc = func(context.Context, string) (*fleet.PatchNotification, error) {
			return patchNotification, nil
		}
		ds.ListPatchNotificationAppsForNotificationsFunc = func(context.Context, []string) (map[string][]fleet.PatchNotificationAppDetail, error) {
			return map[string][]fleet.PatchNotificationAppDetail{notificationUUID: apps}, nil
		}
		ds.ListSoftwareTitleVersionsForHostsFunc = func(context.Context, []uint, []uint) ([]fleet.HostSoftwareTitleVersion, error) {
			return []fleet.HostSoftwareTitleVersion{
				{HostID: hostID, SoftwareTitleID: updatedTitleID, Version: "2.0"},
				{HostID: hostID, SoftwareTitleID: staleTitleID, Version: "1.0"},
			}, nil
		}
		ds.ListLastTitleInstallDataForHostsFunc = func(context.Context, []uint, []uint) (map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData, error) {
			return nil, nil
		}
		ds.DeletePatchNotificationAppsFunc = func(_ context.Context, uuid string, titleIDs []uint) error {
			require.Equal(t, notificationUUID, uuid)
			deleted = append(deleted, titleIDs...)
			return nil
		}
		notificationsSvc.SetNotificationPayloadFunc = func(_ context.Context, _ string, p json.RawMessage) error {
			payload = p
			return nil
		}
		return svc, ds, notificationsSvc, &deleted, &payload
	}

	requireDisplayable := func(t *testing.T, svc *Service) {
		t.Helper()
		failureMessage, nothingToShow := svc.setPatchNotificationPayloadForDisplay(t.Context(), hostID, notificationUUID)
		require.Empty(t, failureMessage)
		require.False(t, nothingToShow)
	}

	t.Run("the 1 hour notice drops the apps updated since the skip", func(t *testing.T) {
		svc, _, _, deleted, payload := newService(&fleet.PatchNotification{})
		requireDisplayable(t, svc)

		require.Equal(t, []uint{updatedTitleID}, *deleted)
		require.JSONEq(t, `{"reminder":false}`, string(*payload))
	})

	t.Run("the 1 hour notice drops an app whose policy changed patch option", func(t *testing.T) {
		svc, ds, _, deleted, _ := newService(&fleet.PatchNotification{})
		ds.ListPatchNotificationAppsForNotificationsFunc = func(context.Context, []string) (map[string][]fleet.PatchNotificationAppDetail, error) {
			changed := apps[1]
			changed.PolicyOptionChanged = true
			return map[string][]fleet.PatchNotificationAppDetail{notificationUUID: {apps[0], changed}}, nil
		}
		ds.ListSoftwareTitleVersionsForHostsFunc = func(context.Context, []uint, []uint) ([]fleet.HostSoftwareTitleVersion, error) {
			return nil, nil
		}
		requireDisplayable(t, svc)

		require.Equal(t, []uint{staleTitleID}, *deleted)
	})

	t.Run("the 1 hour notice leaves the notification alone when nothing was updated", func(t *testing.T) {
		svc, ds, _, deleted, _ := newService(&fleet.PatchNotification{})
		ds.ListSoftwareTitleVersionsForHostsFunc = func(context.Context, []uint, []uint) ([]fleet.HostSoftwareTitleVersion, error) {
			return nil, nil
		}
		requireDisplayable(t, svc)

		require.Empty(t, *deleted)
		require.False(t, ds.DeletePatchNotificationAppsFuncInvoked)
	})

	t.Run("the reminder doesn't prune", func(t *testing.T) {
		svc, ds, _, deleted, payload := newService(&fleet.PatchNotification{InstallAt: new(time.Now().UTC().Add(2 * time.Minute))})
		requireDisplayable(t, svc)

		require.False(t, ds.ListPatchNotificationAppsForNotificationsFuncInvoked)
		require.Empty(t, *deleted)
		require.JSONEq(t, `{"reminder":true}`, string(*payload))
	})

	t.Run("the 1 hour notice reports nothing to show instead of running the script when every app was updated", func(t *testing.T) {
		svc, ds, notificationsSvc, deleted, _ := newService(&fleet.PatchNotification{})
		ds.ListSoftwareTitleVersionsForHostsFunc = func(context.Context, []uint, []uint) ([]fleet.HostSoftwareTitleVersion, error) {
			return []fleet.HostSoftwareTitleVersion{
				{HostID: hostID, SoftwareTitleID: updatedTitleID, Version: "2.0"},
				{HostID: hostID, SoftwareTitleID: staleTitleID, Version: "2.0"},
			}, nil
		}

		failureMessage, nothingToShow := svc.setPatchNotificationPayloadForDisplay(t.Context(), hostID, notificationUUID)
		require.NotEmpty(t, failureMessage)
		require.True(t, nothingToShow)

		require.ElementsMatch(t, []uint{updatedTitleID, staleTitleID}, *deleted)
		// the caller closes it once the script's result is recorded
		require.False(t, notificationsSvc.SetNotificationStatusFuncInvoked)
		require.False(t, notificationsSvc.SetNotificationPayloadFuncInvoked)
	})

	t.Run("the 1 hour notice reports nothing to show for a notification that already had no apps", func(t *testing.T) {
		svc, ds, notificationsSvc, _, _ := newService(&fleet.PatchNotification{})
		ds.ListPatchNotificationAppsForNotificationsFunc = func(context.Context, []string) (map[string][]fleet.PatchNotificationAppDetail, error) {
			return nil, nil
		}

		failureMessage, nothingToShow := svc.setPatchNotificationPayloadForDisplay(t.Context(), hostID, notificationUUID)
		require.NotEmpty(t, failureMessage)
		require.True(t, nothingToShow)

		require.False(t, ds.DeletePatchNotificationAppsFuncInvoked)
		require.False(t, notificationsSvc.SetNotificationPayloadFuncInvoked)
	})

	t.Run("a failed prune fails the script instead of showing a stale notice", func(t *testing.T) {
		svc, ds, notificationsSvc, _, _ := newService(&fleet.PatchNotification{})
		ds.DeletePatchNotificationAppsFunc = func(context.Context, string, []uint) error {
			return errors.New("delete failed")
		}
		failureMessage, nothingToShow := svc.setPatchNotificationPayloadForDisplay(t.Context(), hostID, notificationUUID)
		require.NotEmpty(t, failureMessage)
		require.False(t, nothingToShow)
		require.False(t, notificationsSvc.SetNotificationPayloadFuncInvoked)
	})
}

func TestGetHostScriptPatchNotificationWithNothingToShow(t *testing.T) {
	const notificationUUID = "notification-uuid"
	host := &fleet.Host{ID: 1, Platform: "darwin"}

	newService := func(t *testing.T) (*Service, *mock.Store, *mock.MockNotificationsService) {
		ds := new(mock.Store)
		ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
		notificationsSvc := &mock.MockNotificationsService{}
		svc := &Service{ds: ds, authz: authz.Must(), logger: slog.New(slog.DiscardHandler), notificationsSvc: notificationsSvc}
		notificationsSvc.GetNotificationFunc = func(context.Context, string) (*notifications_api.EndUserNotification, error) {
			return &notifications_api.EndUserNotification{Kind: fleet.PatchNotificationKind}, nil
		}

		ds.GetHostScriptExecutionResultFunc = func(_ context.Context, execID string) (*fleet.HostScriptResult, error) {
			return &fleet.HostScriptResult{HostID: host.ID, ExecutionID: execID, IsInternal: true,
				ScriptContents: `open "$FLEET_VAR_PATCH_NOTIFICATION_URL"`}, nil
		}
		ds.ExpandEmbeddedSecretsFunc = func(_ context.Context, document string) (string, error) { return document, nil }
		ds.GetPatchNotificationFunc = func(context.Context, string) (*fleet.PatchNotification, error) {
			return &fleet.PatchNotification{}, nil
		}
		ds.ListPatchNotificationAppsForNotificationsFunc = func(ctx context.Context, _ []string) (map[string][]fleet.PatchNotificationAppDetail, error) {
			require.True(t, ctxdb.IsPrimaryRequired(ctx), "a replica can miss an app that just joined")
			return nil, nil
		}
		ds.SetHostScriptExecutionResultFunc = func(_ context.Context, result *fleet.HostScriptResultPayload, _ *int) (*fleet.HostScriptResult, string, error) {
			exitCode := int64(result.ExitCode)
			return &fleet.HostScriptResult{HostID: result.HostID, ExecutionID: result.ExecutionID, ExitCode: &exitCode}, "", nil
		}
		ds.FailPatchNotificationWithNoAppsFunc = func(_ context.Context, uuid string) error {
			require.Equal(t, notificationUUID, uuid)
			return nil
		}
		notificationsSvc.NotificationUUIDForExecutionFunc = func(context.Context, string) (string, error) {
			return notificationUUID, nil
		}
		return svc, ds, notificationsSvc
	}

	t.Run("the notification is closed even when recording the stand-in result fails", func(t *testing.T) {
		svc, ds, notificationsSvc := newService(t)
		notificationsSvc.RecordOutcomeFunc = func(ctx context.Context, _ string, _ int64, _ string) error {
			// the outcome reads back the apps that pruning just deleted
			require.True(t, ctxdb.IsPrimaryRequired(ctx))
			return errors.New("record outcome failed")
		}

		_, err := svc.GetHostScript(test.HostContext(t.Context(), host), "exec-1")
		require.ErrorContains(t, err, "record outcome failed")
		require.True(t, ds.FailPatchNotificationWithNoAppsFuncInvoked)
	})

	t.Run("a failure other than nothing to show doesn't close the notification", func(t *testing.T) {
		svc, ds, notificationsSvc := newService(t)
		ds.GetPatchNotificationFunc = func(context.Context, string) (*fleet.PatchNotification, error) {
			return nil, errors.New("get patch notification failed")
		}
		notificationsSvc.RecordOutcomeFunc = func(context.Context, string, int64, string) error {
			return errors.New("record outcome failed")
		}

		_, err := svc.GetHostScript(test.HostContext(t.Context(), host), "exec-1")
		require.ErrorContains(t, err, "record outcome failed")
		require.False(t, ds.FailPatchNotificationWithNoAppsFuncInvoked)
	})
	t.Run("a suppressed early notice closes even when recording its stand-in result fails", func(t *testing.T) {
		svc, ds, notificationsSvc := newService(t)
		row := &notifications_api.EndUserNotification{UUID: notificationUUID, HostID: host.ID, Status: notifications_api.EndUserNotificationDispatched,
			Kind: fleet.PatchDeadlineEarlyNotificationKind, Payload: json.RawMessage(`{"target_uuid":"missing"}`)}
		notificationsSvc.GetNotificationFunc = func(_ context.Context, id string) (*notifications_api.EndUserNotification, error) {
			if id == row.UUID {
				return row, nil
			}
			return nil, &earlyPatchTargetNotFoundError{}
		}
		notificationsSvc.SetNotificationPayloadFunc = func(_ context.Context, _ string, payload json.RawMessage) error {
			row.Payload = payload
			return nil
		}
		notificationsSvc.RecordOutcomeFunc = func(context.Context, string, int64, string) error {
			var payload patchDeadlineEarlyPayload
			require.NoError(t, json.Unmarshal(row.Payload, &payload))
			require.True(t, payload.Suppressed)
			return errors.New("stop after suppressed outcome")
		}
		_, err := svc.GetHostScript(test.HostContext(t.Context(), host), "early-exec")
		require.ErrorContains(t, err, "stop after suppressed outcome")
		require.True(t, ds.FailPatchNotificationWithNoAppsFuncInvoked)
		require.False(t, ds.GetPatchNotificationFuncInvoked)
	})
}

func TestCreatePatchDeadlineEarlyNotice(t *testing.T) {
	for _, hours := range []time.Duration{time.Hour, 8 * time.Hour, 72 * time.Hour} {
		t.Run(hours.String(), func(t *testing.T) {
			now := time.Now().UTC()
			deadline := now.Add(hours)
			target := &notifications_api.EndUserNotification{UUID: "target", NextAttemptAt: new(deadline.Add(-time.Hour))}
			ds := new(mock.Store)
			ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
			ns := new(mock.MockNotificationsService)
			svc := &Service{ds: ds, notificationsSvc: ns}
			apps := []fleet.PatchNotificationAppDetail{{SoftwareTitleID: 1}, {SoftwareTitleID: 2}, {SoftwareTitleID: 3}}
			var rows []*notifications_api.EndUserNotification
			ns.NotificationAwaitingDisplayFunc = func(_ context.Context, id uint, kind string) (*notifications_api.EndUserNotification, error) {
				require.Equal(t, uint(1), id)
				require.Equal(t, fleet.PatchDeadlineNotificationKind, kind)
				return target, nil
			}
			ds.ListPatchNotificationAppsFunc = func(_ context.Context, id string) ([]fleet.PatchNotificationAppDetail, error) {
				require.Equal(t, target.UUID, id)
				return apps, nil
			}
			ns.ListHostNotificationsFunc = func(context.Context, uint, string) ([]*notifications_api.EndUserNotification, error) {
				return rows, nil
			}
			ns.CreateNotificationFunc = func(_ context.Context, row *notifications_api.EndUserNotification) (*notifications_api.EndUserNotification, error) {
				row.Status = notifications_api.EndUserNotificationPending
				rows = append(rows, row)
				return row, nil
			}
			for range 3 {
				require.NoError(t, svc.ensureEarlyNotice(t.Context(), 1, deadline, now))
			}
			if hours < 2*time.Hour {
				require.Empty(t, rows)
				return
			}
			require.Len(t, rows, 1)
			require.Equal(t, fleet.PatchDeadlineEarlyNotificationKind, rows[0].Kind)
			var payload patchDeadlineEarlyPayload
			require.NoError(t, json.Unmarshal(rows[0].Payload, &payload))
			require.Equal(t, target.UUID, payload.TargetUUID)
			require.True(t, deadline.Equal(payload.Deadline))
			expires := now.Add(24 * time.Hour)
			if hours < 26*time.Hour {
				expires = deadline.Add(-2 * time.Hour)
			}
			require.True(t, expires.Equal(*rows[0].ExpiresAt))
			require.False(t, ds.NewPatchNotificationFuncInvoked)
			require.False(t, ds.AddPatchNotificationAppFuncInvoked)

			// Expired, unseen notices can be replaced on the next skip.
			rows[0].Status = notifications_api.EndUserNotificationExpired
			require.NoError(t, svc.ensureEarlyNotice(t.Context(), 1, deadline, now))
			require.Len(t, rows, 2)
			payload.TitleIDs = []uint{1, 2, 3}
			rows[1].Payload, _ = json.Marshal(payload)
			rows[1].DisplayedAt = &now
			require.NoError(t, svc.ensureEarlyNotice(t.Context(), 1, deadline, now))
			require.Len(t, rows, 2)
			// Moving the deadline earns no new notice for apps the last one listed.
			moved := deadline.Add(time.Hour)
			target.NextAttemptAt = new(moved.Add(-time.Hour))
			require.NoError(t, svc.ensureEarlyNotice(t.Context(), 1, moved, now))
			require.Len(t, rows, 2)
			apps = append(apps, fleet.PatchNotificationAppDetail{SoftwareTitleID: 4})
			require.NoError(t, svc.ensureEarlyNotice(t.Context(), 1, moved, now))
			require.Len(t, rows, 3)
		})
	}
}

func TestEarlyPatchNoticeActedCountsAsShown(t *testing.T) {
	now := time.Now().UTC()
	deadline := now.Add(8 * time.Hour)
	target := &notifications_api.EndUserNotification{UUID: "target", NextAttemptAt: new(deadline.Add(-time.Hour))}
	ds := new(mock.Store)
	ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
	ns := new(mock.MockNotificationsService)
	svc := &Service{ds: ds, notificationsSvc: ns}
	ns.NotificationAwaitingDisplayFunc = func(context.Context, uint, string) (*notifications_api.EndUserNotification, error) {
		return target, nil
	}
	ds.ListPatchNotificationAppsFunc = func(context.Context, string) ([]fleet.PatchNotificationAppDetail, error) {
		return []fleet.PatchNotificationAppDetail{{SoftwareTitleID: 1}}, nil
	}
	payload, err := json.Marshal(patchDeadlineEarlyPayload{TargetUUID: target.UUID, Deadline: deadline, TitleIDs: []uint{1}})
	require.NoError(t, err)
	// Update now acts on the notice before fleetd reports the display, so displayed_at stays unset.
	acted := &notifications_api.EndUserNotification{UUID: "early", Status: notifications_api.EndUserNotificationActed, Payload: payload}
	ns.ListHostNotificationsFunc = func(context.Context, uint, string) ([]*notifications_api.EndUserNotification, error) {
		return []*notifications_api.EndUserNotification{acted}, nil
	}
	require.NoError(t, svc.ensureEarlyNotice(t.Context(), 1, deadline, now))
	require.False(t, ns.CreateNotificationFuncInvoked)
}

type earlyPatchFixture struct {
	ds         *mock.Store
	ns         *mock.MockNotificationsService
	svc        *Service
	k          *patchNotificationKind
	row        *notifications_api.EndUserNotification
	target     *notifications_api.EndUserNotification
	apps       []fleet.PatchNotificationAppDetail
	activities *capturingActivityWriter
	actions    *stubNotificationService
}

func newEarlyPatchFixture(t *testing.T) *earlyPatchFixture {
	t.Helper()
	now := time.Now().UTC()
	f := &earlyPatchFixture{ds: new(mock.Store), ns: new(mock.MockNotificationsService), activities: new(capturingActivityWriter)}
	f.target = &notifications_api.EndUserNotification{UUID: "target", HostID: 1, Kind: fleet.PatchDeadlineNotificationKind,
		Status: notifications_api.EndUserNotificationPending, NextAttemptAt: new(now.Add(7 * time.Hour)), ExpiresAt: new(now.Add(31 * time.Hour))}
	payload, err := json.Marshal(patchDeadlineEarlyPayload{TargetUUID: f.target.UUID, Deadline: now.Add(8 * time.Hour)})
	require.NoError(t, err)
	f.row = &notifications_api.EndUserNotification{UUID: "early", HostID: 1, Kind: fleet.PatchDeadlineEarlyNotificationKind,
		Status: notifications_api.EndUserNotificationDispatched, Payload: payload}
	f.apps = []fleet.PatchNotificationAppDetail{
		{SoftwareTitleID: 10, SoftwareInstallerID: new(uint(20)), PolicyID: new(uint(30)), Name: "App", InstallerVersion: "2", CreatedAt: now.Add(-time.Hour)},
		{SoftwareTitleID: 11, SoftwareInstallerID: new(uint(21)), PolicyID: new(uint(31)), Name: "Other app", InstallerVersion: "2", CreatedAt: now.Add(-time.Hour)},
	}
	f.ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error { return fn(ctx) }
	f.ds.ListPatchNotificationAppsFunc = func(_ context.Context, id string) ([]fleet.PatchNotificationAppDetail, error) {
		require.Equal(t, f.target.UUID, id)
		return f.apps, nil
	}
	f.ds.ListPatchNotificationAppsForNotificationsFunc = func(context.Context, []string) (map[string][]fleet.PatchNotificationAppDetail, error) {
		return map[string][]fleet.PatchNotificationAppDetail{f.target.UUID: f.apps}, nil
	}
	f.ds.DeletePatchNotificationAppsFunc = func(_ context.Context, _ string, ids []uint) error {
		var remaining []fleet.PatchNotificationAppDetail
		for _, app := range f.apps {
			if !slices.Contains(ids, app.SoftwareTitleID) {
				remaining = append(remaining, app)
			}
		}
		f.apps = remaining
		return nil
	}
	f.ds.ListSoftwareTitleVersionsForHostsFunc = func(context.Context, []uint, []uint) ([]fleet.HostSoftwareTitleVersion, error) { return nil, nil }
	f.ds.ListLastTitleInstallDataForHostsFunc = func(context.Context, []uint, []uint) (map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData, error) {
		return nil, nil
	}
	f.ds.HostLiteByIDFunc = func(context.Context, uint) (*fleet.HostLite, error) {
		return &fleet.HostLite{ID: 1, Hostname: "Mac"}, nil
	}
	f.ds.ListPatchNotificationAppInstallStatusesFunc = func(context.Context, string) (map[uint]fleet.SoftwareInstallerStatus, error) { return nil, nil }
	f.ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) { return &fleet.AppConfig{}, nil }
	f.ds.GetDeviceAuthTokenIfFreshFunc = func(context.Context, uint, time.Duration) (string, error) { return "token", nil }
	f.ns.GetNotificationFunc = func(_ context.Context, id string) (*notifications_api.EndUserNotification, error) {
		if id == f.row.UUID {
			return f.row, nil
		}
		return f.target, nil
	}
	f.ns.ListHostNotificationsFunc = func(context.Context, uint, string) ([]*notifications_api.EndUserNotification, error) { return nil, nil }
	f.ns.SetNotificationPayloadFunc = func(_ context.Context, _ string, payload json.RawMessage) error { f.row.Payload = payload; return nil }
	f.ns.SetNotificationStatusFunc = func(context.Context, string, string, *string, []string) error { return nil }
	f.svc = &Service{ds: f.ds, notificationsSvc: f.ns, logger: slog.New(slog.DiscardHandler)}
	f.actions = &stubNotificationService{getNotification: f.ns.GetNotification}
	f.k = &patchNotificationKind{name: fleet.PatchDeadlineEarlyNotificationKind, ds: f.ds, notificationSvc: f.actions, activities: f.activities, logger: slog.New(slog.DiscardHandler)}
	return f
}

func TestSetEarlyPatchNotificationPayloadForDisplay(t *testing.T) {
	for _, reason := range []string{"host", "kind", "status", "expired", "policy", "cutoff", "updated"} {
		t.Run(reason, func(t *testing.T) {
			f := newEarlyPatchFixture(t)
			switch reason {
			case "host":
				f.target.HostID++
			case "kind":
				f.target.Kind = fleet.PatchNotificationKind
			case "status":
				f.target.Status = notifications_api.EndUserNotificationActed
			case "expired":
				f.target.ExpiresAt = new(time.Now().Add(-time.Minute))
			case "policy":
				for i := range f.apps {
					f.apps[i].PolicyOptionChanged = true
				}
			case "cutoff":
				f.target.NextAttemptAt = new(time.Now().Add(30 * time.Minute))
			case "updated":
				f.ds.ListSoftwareTitleVersionsForHostsFunc = func(context.Context, []uint, []uint) ([]fleet.HostSoftwareTitleVersion, error) {
					return []fleet.HostSoftwareTitleVersion{{HostID: 1, SoftwareTitleID: 10, Version: "2"}, {HostID: 1, SoftwareTitleID: 11, Version: "2"}}, nil
				}
			}
			message, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
			require.NotEmpty(t, message)
			require.True(t, dropped)
			var payload patchDeadlineEarlyPayload
			require.NoError(t, json.Unmarshal(f.row.Payload, &payload))
			require.True(t, payload.Suppressed)
			require.NoError(t, f.k.OnOutcome(t.Context(), f.row, notifications_api.NotificationOutcome{ExitCode: 50}))
			require.False(t, f.activities.invoked)
		})
	}
	t.Run("fetch moves the deadline and refreshes undisplayed apps across retries", func(t *testing.T) {
		f := newEarlyPatchFixture(t)
		f.target.NextAttemptAt = new(time.Now().UTC().Add(48 * time.Hour))
		message, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
		require.Empty(t, message)
		require.False(t, dropped)
		var payload patchDeadlineEarlyPayload
		require.NoError(t, json.Unmarshal(f.row.Payload, &payload))
		require.True(t, payload.Deadline.Equal(f.target.NextAttemptAt.Add(time.Hour)))
		require.Equal(t, []uint{10, 11}, payload.TitleIDs)
		f.apps = append(f.apps, fleet.PatchNotificationAppDetail{SoftwareTitleID: 12})
		message, dropped = f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
		require.Empty(t, message)
		require.False(t, dropped)
		require.NoError(t, json.Unmarshal(f.row.Payload, &payload))
		require.Equal(t, []uint{10, 11, 12}, payload.TitleIDs)
	})
	t.Run("a joining app makes the new notice list every app on the deadline", func(t *testing.T) {
		f := newEarlyPatchFixture(t)
		var shown patchDeadlineEarlyPayload
		require.NoError(t, json.Unmarshal(f.row.Payload, &shown))
		shown.TitleIDs = []uint{10}
		encoded, err := json.Marshal(shown)
		require.NoError(t, err)
		f.ns.ListHostNotificationsFunc = func(context.Context, uint, string) ([]*notifications_api.EndUserNotification, error) {
			return []*notifications_api.EndUserNotification{{Payload: encoded, DisplayedAt: new(time.Now())}}, nil
		}
		message, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
		require.Empty(t, message)
		require.False(t, dropped)
		var payload patchDeadlineEarlyPayload
		require.NoError(t, json.Unmarshal(f.row.Payload, &payload))
		require.Equal(t, []uint{10, 11}, payload.TitleIDs)
	})
}

func TestSuccessfulPolicyInstallAfterEarlyNoticeSuppressesOneHourNotice(t *testing.T) {
	f := newEarlyPatchFixture(t)
	f.apps = f.apps[:1]
	message, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
	require.Empty(t, message)
	require.False(t, dropped)
	view, err := f.k.Render(t.Context(), f.row)
	require.NoError(t, err)
	require.Len(t, view.Items, 1)
	f.row.DisplayedAt = new(time.Now().UTC())
	require.NoError(t, f.k.OnOutcome(t.Context(), f.row, notifications_api.NotificationOutcome{Displayed: true}))
	require.True(t, f.activities.invoked)

	f.ds.ListLastTitleInstallDataForHostsFunc = func(context.Context, []uint, []uint) (map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData, error) {
		return map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData{
			{HostID: 1, SoftwareTitleID: 10}: {{Status: new(fleet.SoftwareInstalled), UpdatedAt: time.Now().UTC()}},
		}, nil
	}
	f.svc.authz = authz.Must()
	f.ds.GetPatchNotificationFunc = func(context.Context, string) (*fleet.PatchNotification, error) {
		return &fleet.PatchNotification{}, nil
	}
	f.ds.GetHostScriptExecutionResultFunc = func(_ context.Context, executionID string) (*fleet.HostScriptResult, error) {
		return &fleet.HostScriptResult{HostID: 1, ExecutionID: executionID, IsInternal: true,
			ScriptContents: `open "$FLEET_VAR_PATCH_NOTIFICATION_URL"`}, nil
	}
	f.ds.ExpandEmbeddedSecretsFunc = func(_ context.Context, document string) (string, error) { return document, nil }
	f.ns.NotificationUUIDForExecutionFunc = func(context.Context, string) (string, error) { return f.target.UUID, nil }
	f.ds.SetHostScriptExecutionResultFunc = func(_ context.Context, result *fleet.HostScriptResultPayload, _ *int) (*fleet.HostScriptResult, string, error) {
		return &fleet.HostScriptResult{HostID: result.HostID, ExecutionID: result.ExecutionID, IsInternal: true,
			ScriptContents: `open "$FLEET_VAR_PATCH_NOTIFICATION_URL"`, ExitCode: new(int64(result.ExitCode))}, "", nil
	}
	f.ds.MaybeUpdateSetupExperienceScriptStatusFunc = func(context.Context, string, string, fleet.SetupExperienceStatusResultStatus) (bool, error) {
		return false, nil
	}
	f.ns.RecordOutcomeFunc = func(context.Context, string, int64, string) error { return nil }
	f.ds.FailPatchNotificationWithNoAppsFunc = func(_ context.Context, id string) error {
		require.Equal(t, f.target.UUID, id)
		require.Empty(t, f.apps)
		return nil
	}

	script, err := f.svc.GetHostScript(test.HostContext(t.Context(), &fleet.Host{ID: 1, Platform: "darwin"}), "deadline-script")
	require.NoError(t, err)
	require.NotNil(t, script.ExitCode)
	require.EqualValues(t, fleet.ExitCodeFleetVarResolutionFailed, *script.ExitCode)
	require.Contains(t, script.Output, "Every app in the notification is already updated")
	require.True(t, f.ds.FailPatchNotificationWithNoAppsFuncInvoked)
	require.False(t, f.ds.SetPatchNotificationInstallAtFuncInvoked)
	require.False(t, f.ds.InsertSoftwareInstallRequestFuncInvoked)
}

func TestEarlyPatchNotificationRender(t *testing.T) {
	f := newEarlyPatchFixture(t)
	_, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
	require.False(t, dropped)
	before := slices.Clone(f.row.Payload)
	f.ns.SetNotificationPayloadFuncInvoked = false
	view, err := f.k.Render(t.Context(), f.row)
	require.NoError(t, err)
	require.Equal(t, "Save your work", view.Title)
	require.Empty(t, view.Description)
	require.True(t, view.InstallAt.Equal(f.target.NextAttemptAt.Add(time.Hour)))
	require.Len(t, view.Items, 2)
	require.Equal(t, []notifications_api.NotificationAction{{ID: "remind", Label: "Remind me later"}, {ID: "update_now", Label: "Update now"}}, view.Actions)
	require.Equal(t, before, f.row.Payload)
	require.False(t, f.ns.SetNotificationPayloadFuncInvoked)
	f.target.HostID++
	_, err = f.k.Render(t.Context(), f.row)
	require.True(t, fleet.IsNotFound(err))
	view, err = f.k.OnAction(t.Context(), f.row, "remind")
	require.NoError(t, err)
	require.NotNil(t, view)
	f.target.HostID--
	f.apps = f.apps[:1]
	f.ds.ListSoftwareTitleVersionsForHostsFunc = func(context.Context, []uint, []uint) ([]fleet.HostSoftwareTitleVersion, error) {
		return []fleet.HostSoftwareTitleVersion{{HostID: 1, SoftwareTitleID: 10, Version: "2"}}, nil
	}
	// an app inventory shows as updated stays listed, as on the 1-hour notice
	view, err = f.k.Render(t.Context(), f.row)
	require.NoError(t, err)
	require.Len(t, view.Items, 1)
	require.Empty(t, f.actions.setStatus)
}

func TestEarlyPatchNotificationUpdateNow(t *testing.T) {
	for _, queueFails := range []bool{false, true} {
		t.Run(fmt.Sprint(queueFails), func(t *testing.T) {
			f := newEarlyPatchFixture(t)
			_, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
			require.False(t, dropped)
			claimed := false
			f.actions.actNotification = func() (bool, error) {
				if claimed {
					return false, nil
				}
				claimed = true
				return true, nil
			}
			locked := false
			f.ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error {
				locked = true
				defer func() { locked = false }()
				return fn(ctx)
			}
			var installs []uint
			f.ds.InsertSoftwareInstallRequestFunc = func(_ context.Context, _ uint, installerID uint, opts fleet.HostSoftwareInstallOptions) (string, error) {
				require.True(t, locked)
				require.False(t, opts.OverridePreInstallQuery)
				if queueFails {
					return "", errors.New("queue failed")
				}
				installs = append(installs, installerID)
				return "install", nil
			}
			_, err := f.k.OnAction(t.Context(), f.row, "update_now")
			if queueFails {
				require.ErrorContains(t, err, "queue failed")
				require.NotEmpty(t, f.actions.setStatus)
			} else {
				require.NoError(t, err)
				require.ElementsMatch(t, []uint{20, 21}, installs)
				_, err = f.k.OnAction(t.Context(), f.row, "update_now")
				require.NoError(t, err)
				require.Len(t, installs, 2)
			}
			require.False(t, f.ds.SetPatchNotificationAppsQueuedFuncInvoked)
			require.False(t, f.ds.SetPatchNotificationInstallAtFuncInvoked)
		})
	}
}

func TestEarlyPatchNotificationUpdateNowPartialQueue(t *testing.T) {
	f := newEarlyPatchFixture(t)
	_, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
	require.False(t, dropped)
	f.actions.acts = true
	var queued []uint
	f.ds.InsertSoftwareInstallRequestFunc = func(_ context.Context, _ uint, installerID uint, _ fleet.HostSoftwareInstallOptions) (string, error) {
		if installerID == 21 {
			return "", errors.New("queue failed")
		}
		queued = append(queued, installerID)
		return "install", nil
	}
	_, err := f.k.OnAction(t.Context(), f.row, "update_now")
	require.ErrorContains(t, err, "queue failed")
	require.Equal(t, f.row.Status, f.actions.setStatus)
	require.Equal(t, []uint{20}, queued)

	// The install history reports app 10's install as pending, so the next press queues only app 11.
	f.ds.ListLastTitleInstallDataForHostsFunc = func(context.Context, []uint, []uint) (map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData, error) {
		return map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData{
			{HostID: 1, SoftwareTitleID: 10}: {{Status: new(fleet.SoftwareInstallPending)}},
		}, nil
	}
	f.ds.InsertSoftwareInstallRequestFunc = func(_ context.Context, _ uint, installerID uint, _ fleet.HostSoftwareInstallOptions) (string, error) {
		queued = append(queued, installerID)
		return "install", nil
	}
	_, err = f.k.OnAction(t.Context(), f.row, "update_now")
	require.NoError(t, err)
	require.Equal(t, []uint{20, 21}, queued)
}

func TestEarlyPatchNotificationUpdateNowSkipAndFailure(t *testing.T) {
	f := newEarlyPatchFixture(t)
	_, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
	require.False(t, dropped)
	f.actions.acts = true
	// app 10 already has an install pending, so nothing goes out for it
	f.ds.ListLastTitleInstallDataForHostsFunc = func(context.Context, []uint, []uint) (map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData, error) {
		return map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData{
			{HostID: 1, SoftwareTitleID: 10}: {{Status: new(fleet.SoftwareInstallPending)}},
		}, nil
	}
	f.ds.InsertSoftwareInstallRequestFunc = func(_ context.Context, _ uint, installerID uint, _ fleet.HostSoftwareInstallOptions) (string, error) {
		require.EqualValues(t, 21, installerID)
		return "", errors.New("queue failed")
	}
	_, err := f.k.OnAction(t.Context(), f.row, "update_now")
	require.ErrorContains(t, err, "queue failed")
	// no install went out, so the notice goes back for another press
	require.Equal(t, f.row.Status, f.actions.setStatus)
}

func TestEarlyPatchNotificationUpdateNowRevalidatesUnderLock(t *testing.T) {
	f := newEarlyPatchFixture(t)
	_, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
	require.False(t, dropped)
	f.actions.acts = true
	f.ds.WithHostLockFunc = func(ctx context.Context, _ uint, fn func(context.Context) error) error {
		// a fleet transfer commits while the press waits for the lock
		f.apps = nil
		return fn(ctx)
	}
	f.ds.InsertSoftwareInstallRequestFunc = func(context.Context, uint, uint, fleet.HostSoftwareInstallOptions) (string, error) {
		t.Fatal("queued an install for an app that left the target")
		return "", nil
	}
	_, err := f.k.OnAction(t.Context(), f.row, "update_now")
	require.Error(t, err)
	require.False(t, f.ds.InsertSoftwareInstallRequestFuncInvoked)
	require.Equal(t, f.row.Status, f.actions.setStatus)
}

func TestEarlyPatchTargetReadsFromPrimary(t *testing.T) {
	f := newEarlyPatchFixture(t)
	f.ds.ListPatchNotificationAppsFunc = func(ctx context.Context, _ string) ([]fleet.PatchNotificationAppDetail, error) {
		require.True(t, ctxdb.IsPrimaryRequired(ctx), "a replica can miss an app that was just displayed")
		return f.apps, nil
	}
	_, apps, err := validEarlyPatchTarget(t.Context(), f.ds, f.actions, f.row)
	require.NoError(t, err)
	require.Len(t, apps, 2)
}

func TestEarlyPatchDisplayReadsFromPrimary(t *testing.T) {
	f := newEarlyPatchFixture(t)
	f.ds.ListPatchNotificationAppsFunc = func(ctx context.Context, _ string) ([]fleet.PatchNotificationAppDetail, error) {
		require.True(t, ctxdb.IsPrimaryRequired(ctx), "a replica can return apps that were just pruned")
		return f.apps, nil
	}
	f.ns.ListHostNotificationsFunc = func(ctx context.Context, _ uint, _ string) ([]*notifications_api.EndUserNotification, error) {
		require.True(t, ctxdb.IsPrimaryRequired(ctx), "a replica can miss a notice displayed moments ago")
		return nil, nil
	}
	_, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
	require.False(t, dropped)
	require.True(t, f.ns.ListHostNotificationsFuncInvoked)
}

func TestEarlyPatchNoticeExpiredWithScriptQueued(t *testing.T) {
	f := newEarlyPatchFixture(t)
	f.row.Status = notifications_api.EndUserNotificationExpired
	msg, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
	require.True(t, dropped, msg)
	require.False(t, f.ns.SetNotificationPayloadFuncInvoked)
	// the stand-in result Fleet records for the skipped script
	require.NoError(t, f.k.OnOutcome(t.Context(), f.row, notifications_api.NotificationOutcome{ExitCode: -5}))
	require.False(t, f.activities.invoked)
}

func TestEarlyPatchNotificationOnOutcome(t *testing.T) {
	for _, exit := range []int64{0, 41, 40, 50} {
		t.Run(fmt.Sprint(exit), func(t *testing.T) {
			f := newEarlyPatchFixture(t)
			outcome := notifications_api.NotificationOutcome{Displayed: exit == 0, ExitCode: exit}
			if outcome.Displayed {
				_, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
				require.False(t, dropped)
			}
			require.NoError(t, f.k.OnOutcome(t.Context(), f.row, outcome))
			require.True(t, f.activities.invoked)
			activity := f.activities.activity.(fleet.ActivityTypeNotifiedEndUserBeforePatching)
			require.Equal(t, f.target.UUID, activity.PatchNotificationUUID)
			require.Equal(t, []string{"App", "Other app"}, activity.SoftwareTitles)
			require.Nil(t, activity.TimeBefore)
			encoded, err := json.Marshal(activity)
			require.NoError(t, err)
			require.Contains(t, string(encoded), `"time_before":null`)
			if outcome.Displayed {
				require.Equal(t, "success", activity.Status)
				require.True(t, activity.InstallAt.Equal(f.target.NextAttemptAt.Add(time.Hour)))
			} else {
				require.Equal(t, "failed", activity.Status)
				require.NotNil(t, activity.InstallAt)
				require.True(t, activity.InstallAt.Equal(f.target.NextAttemptAt.Add(time.Hour)))
				f.activities.invoked = false
				f.row.LastExitCode = &exit
				require.NoError(t, f.k.OnOutcome(t.Context(), f.row, outcome))
				require.False(t, f.activities.invoked)
			}
			require.False(t, f.ds.SetPatchNotificationInstallAtFuncInvoked)
		})
	}
	t.Run("invalid target writes no activity", func(t *testing.T) {
		f := newEarlyPatchFixture(t)
		f.target.HostID++
		require.NoError(t, f.k.OnOutcome(t.Context(), f.row, notifications_api.NotificationOutcome{Displayed: true}))
		require.False(t, f.activities.invoked)
	})
}

type writeOnlyPatchNotificationService struct {
	fleet.NotificationsWriteService
}

func TestPatchNotificationReaderMissing(t *testing.T) {
	f := newEarlyPatchFixture(t)
	f.svc.notificationsSvc = &writeOnlyPatchNotificationService{f.ns}
	var logs bytes.Buffer
	f.svc.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	message, suppressed := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
	require.NotEmpty(t, message)
	require.False(t, suppressed)
	require.Contains(t, logs.String(), "does not support reading notifications")
	f.ns.NotificationAwaitingDisplayFunc = func(context.Context, uint, string) (*notifications_api.EndUserNotification, error) {
		return f.target, nil
	}
	err := f.svc.ensureEarlyNotice(t.Context(), 1, f.target.NextAttemptAt.Add(time.Hour), time.Now())
	require.ErrorContains(t, err, "get early patch notice reader")
	f.svc.notificationsSvc = f.ns
	f.ns.GetNotificationFunc = func(context.Context, string) (*notifications_api.EndUserNotification, error) {
		return nil, errors.New("read failed")
	}
	message, suppressed = f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
	require.NotEmpty(t, message)
	require.False(t, suppressed)
	require.Contains(t, logs.String(), "read failed")
}

func TestEarlyPatchNotificationUpdateNowErrors(t *testing.T) {
	for _, failure := range []string{"target", "payload", "apps", "lock", "versions", "history", "render", "status"} {
		t.Run(failure, func(t *testing.T) {
			f := newEarlyPatchFixture(t)
			_, suppressed := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
			require.False(t, suppressed)
			f.actions.acts = true
			injected := errors.New("injected failure")
			f.ds.InsertSoftwareInstallRequestFunc = func(context.Context, uint, uint, fleet.HostSoftwareInstallOptions) (string, error) {
				return "install", nil
			}
			beforeClaim := false
			switch failure {
			case "target":
				f.target.HostID++
				beforeClaim = true
			case "payload":
				f.row.Payload = json.RawMessage(`{`)
				beforeClaim = true
			case "apps":
				f.ds.ListPatchNotificationAppsFunc = func(context.Context, string) ([]fleet.PatchNotificationAppDetail, error) { return nil, injected }
				beforeClaim = true
			case "lock":
				f.ds.WithHostLockFunc = func(context.Context, uint, func(context.Context) error) error { return injected }
			case "versions":
				f.ds.ListSoftwareTitleVersionsForHostsFunc = func(context.Context, []uint, []uint) ([]fleet.HostSoftwareTitleVersion, error) { return nil, injected }
			case "history":
				f.ds.ListLastTitleInstallDataForHostsFunc = func(context.Context, []uint, []uint) (map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData, error) {
					return nil, injected
				}
			case "render":
				f.ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) { return nil, injected }
			case "status":
				f.ds.ListPatchNotificationAppInstallStatusesFunc = func(context.Context, string) (map[uint]fleet.SoftwareInstallerStatus, error) { return nil, injected }
			}
			_, err := f.k.OnAction(t.Context(), f.row, "update_now")
			require.Error(t, err)
			if beforeClaim {
				require.False(t, f.actions.actInvoked)
			} else {
				require.True(t, f.actions.actInvoked)
			}
			if failure == "render" || failure == "status" {
				// the installs are out, so the notice stays acted
				require.Empty(t, f.actions.setStatus)
			} else if !beforeClaim {
				require.Equal(t, f.row.Status, f.actions.setStatus)
			}
		})
	}
	t.Run("terminal notifications are not claimed", func(t *testing.T) {
		f := newEarlyPatchFixture(t)
		f.row.Status = notifications_api.EndUserNotificationFailed
		_, err := f.k.OnAction(t.Context(), f.row, "update_now")
		require.NoError(t, err)
		require.False(t, f.actions.actInvoked)
		require.False(t, f.ns.GetNotificationFuncInvoked)
	})
}

func TestEarlyPatchNotificationClosingActions(t *testing.T) {
	for _, action := range []string{"remind", "dismiss", "delay"} {
		t.Run(action, func(t *testing.T) {
			f := newEarlyPatchFixture(t)
			f.target.HostID++
			var view *notifications_api.NotificationView
			var err error
			if action == "delay" {
				view, err = f.k.OnDelay(t.Context(), f.row)
			} else {
				view, err = f.k.OnAction(t.Context(), f.row, action)
			}
			require.NoError(t, err)
			require.NotNil(t, view)
			require.Equal(t, f.row.UUID, view.UUID)
			require.False(t, f.ns.GetNotificationFuncInvoked)
			require.False(t, f.actions.actInvoked)
			require.False(t, f.actions.delayInvoked)
		})
	}
}

func TestEarlyPatchNotificationRenderStatus(t *testing.T) {
	for _, status := range []fleet.SoftwareInstallerStatus{fleet.SoftwareInstallPending, fleet.SoftwareInstalled, fleet.SoftwareInstallFailed, "canceled_install"} {
		t.Run(string(status), func(t *testing.T) {
			f := newEarlyPatchFixture(t)
			_, suppressed := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
			require.False(t, suppressed)
			f.ds.ListPatchNotificationAppInstallStatusesFunc = func(ctx context.Context, id string) (map[uint]fleet.SoftwareInstallerStatus, error) {
				require.True(t, ctxdb.IsPrimaryRequired(ctx))
				require.Equal(t, f.target.UUID, id)
				return map[uint]fleet.SoftwareInstallerStatus{10: status, 11: status}, nil
			}
			f.apps[1].UpdatedInInventory = true
			f.row.Status = notifications_api.EndUserNotificationActed
			view, err := f.k.Render(t.Context(), f.row)
			require.NoError(t, err)
			require.True(t, f.ds.ListPatchNotificationAppInstallStatusesFuncInvoked)
			if status == "canceled_install" {
				require.Empty(t, view.Items[0].InstallStatus)
				require.Empty(t, view.Items[0].Status)
			} else {
				require.Equal(t, string(status), view.Items[0].InstallStatus)
			}
			if status == fleet.SoftwareInstallPending {
				require.Equal(t, "Installing...", view.Items[0].Status)
			}
			require.Equal(t, string(fleet.SoftwareInstalled), view.Items[1].InstallStatus)
			require.Equal(t, "Updated", view.Items[1].Status)
		})
	}
}

func TestEarlyPatchNotificationDisplayedAppsStayFrozen(t *testing.T) {
	f := newEarlyPatchFixture(t)
	_, suppressed := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
	require.False(t, suppressed)
	f.row.DisplayedAt = new(time.Now())
	f.apps = append(f.apps, fleet.PatchNotificationAppDetail{SoftwareTitleID: 12, Name: "New app"})
	before := slices.Clone(f.row.Payload)
	view, err := f.k.Render(t.Context(), f.row)
	require.NoError(t, err)
	require.Len(t, view.Items, 2)
	require.Equal(t, before, f.row.Payload)
}

func TestEarlyPatchNoticeKeepsAppsAnOpenNoticeLists(t *testing.T) {
	f := newEarlyPatchFixture(t)
	// The first notice is still open and lists App, which the host then updated. Other app joined after it.
	first := &notifications_api.EndUserNotification{UUID: "first", HostID: 1, Kind: fleet.PatchDeadlineEarlyNotificationKind,
		Status: notifications_api.EndUserNotificationDispatched, DisplayedAt: new(time.Now()), ExpiresAt: new(time.Now().Add(time.Hour))}
	var err error
	first.Payload, err = json.Marshal(patchDeadlineEarlyPayload{TargetUUID: f.target.UUID, Deadline: time.Now().Add(8 * time.Hour), TitleIDs: []uint{10}})
	require.NoError(t, err)
	f.ns.ListHostNotificationsFunc = func(context.Context, uint, string) ([]*notifications_api.EndUserNotification, error) {
		return []*notifications_api.EndUserNotification{first}, nil
	}
	f.ds.ListSoftwareTitleVersionsForHostsFunc = func(context.Context, []uint, []uint) ([]fleet.HostSoftwareTitleVersion, error) {
		return []fleet.HostSoftwareTitleVersion{{HostID: 1, SoftwareTitleID: 10, Version: "2"}}, nil
	}

	message, dropped := f.svc.setPatchNotificationPayloadForDisplay(t.Context(), 1, f.row.UUID)
	require.Empty(t, message)
	require.False(t, dropped)
	var payload patchDeadlineEarlyPayload
	require.NoError(t, json.Unmarshal(f.row.Payload, &payload))
	require.Equal(t, []uint{11}, payload.TitleIDs)

	// Update now on the first notice shows App as updated and installs nothing.
	f.actions.actNotification = func() (bool, error) { return true, nil }
	f.ds.InsertSoftwareInstallRequestFunc = func(context.Context, uint, uint, fleet.HostSoftwareInstallOptions) (string, error) {
		return "", errors.New("an updated app was queued")
	}
	view, err := f.k.OnAction(t.Context(), first, "update_now")
	require.NoError(t, err)
	require.NotNil(t, view)
	require.Len(t, view.Items, 1)
	require.Equal(t, "Updated", view.Items[0].Status)
}
