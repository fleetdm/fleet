package service

import (
	"context"
	"log/slog"
	"testing"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	svcmock "github.com/fleetdm/fleet/v4/server/mock/service"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecordCanceledSetupExperienceSoftwareActivities(t *testing.T) {
	ctx := context.Background()
	ds := new(mock.Store)
	baseSvc := new(svcmock.Service)

	svc := &Service{
		Service: baseSvc,
		ds:      ds,
		logger:  slog.Default(),
	}

	// No display-name override in these tests; the activity should carry
	// an empty SoftwareDisplayName so the raw software_title is what renders.
	ds.GetSoftwareTitleDisplayNameFunc = func(ctx context.Context, teamID *uint, titleID uint) (*string, error) {
		return nil, nil
	}

	hostID := uint(42)
	hostUUID := "host-uuid-1"
	hostDisplayName := "Test Host"
	hostPlatform := "darwin"

	t.Run("skips non-cancelled results", func(t *testing.T) {
		var activityCreated bool
		baseSvc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			activityCreated = true
			return nil
		}
		ds.UpdateSetupExperienceStatusResultFunc = func(ctx context.Context, status *fleet.SetupExperienceStatusResult) error {
			return nil
		}

		results := []*fleet.SetupExperienceStatusResult{
			{
				HostUUID:            hostUUID,
				Status:              fleet.SetupExperienceStatusPending,
				SoftwareInstallerID: ptr.Uint(1),
			},
			{
				HostUUID:     hostUUID,
				Status:       fleet.SetupExperienceStatusSuccess,
				VPPAppTeamID: ptr.Uint(2),
			},
			{
				HostUUID:     hostUUID,
				Status:       fleet.SetupExperienceStatusRunning,
				VPPAppTeamID: ptr.Uint(3),
			},
			{
				HostUUID:                hostUUID,
				Status:                  fleet.SetupExperienceStatusFailure,
				SetupExperienceScriptID: ptr.Uint(4),
			},
		}

		err := svc.recordCanceledSetupExperienceSoftwareActivities(ctx, hostID, hostUUID, hostDisplayName, hostPlatform, nil, results)
		require.NoError(t, err)
		assert.False(t, activityCreated, "no activity should be created for non-cancelled results")
		assert.False(t, ds.UpdateSetupExperienceStatusResultFuncInvoked, "no update should be called for non-cancelled results")
	})

	t.Run("software package cancelled emits canceled_install_software activity with FromSetupExperience", func(t *testing.T) {
		ds.UpdateSetupExperienceStatusResultFuncInvoked = false

		installerID := uint(10)
		titleID := uint(100)

		ds.UpdateSetupExperienceStatusResultFunc = func(ctx context.Context, status *fleet.SetupExperienceStatusResult) error {
			return nil
		}

		var createdActivities []fleet.ActivityDetails
		var createdUser *fleet.User
		baseSvc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			createdUser = user
			createdActivities = append(createdActivities, activity)
			return nil
		}

		// The failed item that caused the cancellation
		failedTitleID := uint(999)
		results := []*fleet.SetupExperienceStatusResult{
			{
				HostUUID:            hostUUID,
				Name:                "FailedApp",
				Status:              fleet.SetupExperienceStatusFailure,
				SoftwareInstallerID: ptr.Uint(99),
				SoftwareTitleID:     &failedTitleID,
			},
			{
				HostUUID:                        hostUUID,
				Name:                            "DummyApp",
				Status:                          fleet.SetupExperienceStatusCancelled,
				SoftwareInstallerID:             &installerID,
				SoftwareTitleID:                 &titleID,
				HostSoftwareInstallsExecutionID: ptr.String("exec-uuid-1"),
			},
		}

		err := svc.recordCanceledSetupExperienceSoftwareActivities(ctx, hostID, hostUUID, hostDisplayName, hostPlatform, nil, results)
		require.NoError(t, err)

		// Status should have been changed to failure
		assert.Equal(t, fleet.SetupExperienceStatusFailure, results[1].Status)

		// Update should have been called
		assert.True(t, ds.UpdateSetupExperienceStatusResultFuncInvoked)

		// Should have 1 activity: canceled install (canceled_setup_experience is emitted earlier)
		require.Len(t, createdActivities, 1)

		// Canceled install software
		canceledAct, ok := createdActivities[0].(fleet.ActivityTypeCanceledInstallSoftware)
		require.True(t, ok, "expected ActivityTypeCanceledInstallSoftware, got %T", createdActivities[0])
		assert.Equal(t, hostID, canceledAct.HostID)
		assert.Equal(t, hostDisplayName, canceledAct.HostDisplayName)
		assert.Equal(t, "DummyApp", canceledAct.SoftwareTitle)
		assert.Equal(t, titleID, canceledAct.SoftwareTitleID)
		assert.True(t, canceledAct.FromSetupExperience, "FromSetupExperience should be true")
		assert.True(t, canceledAct.WasFromAutomation(), "WasFromAutomation should be true")

		// Should be created with nil user (Fleet-initiated)
		assert.Nil(t, createdUser)
	})

	t.Run("VPP app cancelled emits canceled_install_app_store_app activity with FromSetupExperience", func(t *testing.T) {
		ds.UpdateSetupExperienceStatusResultFuncInvoked = false

		vppTeamID := uint(20)
		adamID := "12345"
		softwareTitleID := uint(200)

		ds.UpdateSetupExperienceStatusResultFunc = func(ctx context.Context, status *fleet.SetupExperienceStatusResult) error {
			return nil
		}

		var createdActivities []fleet.ActivityDetails
		baseSvc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			createdActivities = append(createdActivities, activity)
			return nil
		}

		failedTitleID := uint(888)
		results := []*fleet.SetupExperienceStatusResult{
			{
				HostUUID:        hostUUID,
				Name:            "FailedVPP",
				Status:          fleet.SetupExperienceStatusFailure,
				VPPAppTeamID:    ptr.Uint(99),
				SoftwareTitleID: &failedTitleID,
			},
			{
				HostUUID:        hostUUID,
				Name:            "VPPApp",
				Status:          fleet.SetupExperienceStatusCancelled,
				VPPAppTeamID:    &vppTeamID,
				VPPAppAdamID:    &adamID,
				SoftwareTitleID: &softwareTitleID,
			},
		}

		err := svc.recordCanceledSetupExperienceSoftwareActivities(ctx, hostID, hostUUID, hostDisplayName, hostPlatform, nil, results)
		require.NoError(t, err)

		// Status should have been changed to failure
		assert.Equal(t, fleet.SetupExperienceStatusFailure, results[1].Status)

		// Should have 1 activity: canceled VPP install (canceled_setup_experience is emitted earlier)
		require.Len(t, createdActivities, 1)

		// Canceled install app store app
		canceledAct, ok := createdActivities[0].(fleet.ActivityTypeCanceledInstallAppStoreApp)
		require.True(t, ok, "expected ActivityTypeCanceledInstallAppStoreApp, got %T", createdActivities[0])
		assert.Equal(t, hostID, canceledAct.HostID)
		assert.Equal(t, hostDisplayName, canceledAct.HostDisplayName)
		assert.Equal(t, "VPPApp", canceledAct.SoftwareTitle)
		assert.Equal(t, hostPlatform, canceledAct.HostPlatform)
		assert.Equal(t, softwareTitleID, canceledAct.SoftwareTitleID)
		assert.True(t, canceledAct.FromSetupExperience)
		assert.True(t, canceledAct.WasFromAutomation())
	})

	t.Run("mixed cancelled and non-cancelled results", func(t *testing.T) {
		ds.UpdateSetupExperienceStatusResultFuncInvoked = false

		installerID := uint(30)
		titleID := uint(300)
		vppTeamID := uint(40)
		adamID := "67890"
		vppTitleID := uint(400)

		ds.UpdateSetupExperienceStatusResultFunc = func(ctx context.Context, status *fleet.SetupExperienceStatusResult) error {
			return nil
		}

		var activities []fleet.ActivityDetails
		baseSvc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			activities = append(activities, activity)
			return nil
		}

		failedTitleID := uint(777)
		results := []*fleet.SetupExperienceStatusResult{
			{
				HostUUID:            hostUUID,
				Name:                "FailedApp",
				Status:              fleet.SetupExperienceStatusFailure,
				SoftwareInstallerID: ptr.Uint(50),
				SoftwareTitleID:     &failedTitleID,
			},
			{
				HostUUID:            hostUUID,
				Name:                "SuccessApp",
				Status:              fleet.SetupExperienceStatusSuccess,
				SoftwareInstallerID: ptr.Uint(51),
			},
			{
				HostUUID:                        hostUUID,
				Name:                            "CancelledSW",
				Status:                          fleet.SetupExperienceStatusCancelled,
				SoftwareInstallerID:             &installerID,
				SoftwareTitleID:                 &titleID,
				HostSoftwareInstallsExecutionID: ptr.String("exec-uuid-3"),
			},
			{
				HostUUID:     hostUUID,
				Name:         "PendingVPP",
				Status:       fleet.SetupExperienceStatusPending,
				VPPAppTeamID: ptr.Uint(60),
			},
			{
				HostUUID:        hostUUID,
				Name:            "CancelledVPP",
				Status:          fleet.SetupExperienceStatusCancelled,
				VPPAppTeamID:    &vppTeamID,
				VPPAppAdamID:    &adamID,
				SoftwareTitleID: &vppTitleID,
			},
		}

		err := svc.recordCanceledSetupExperienceSoftwareActivities(ctx, hostID, hostUUID, hostDisplayName, hostPlatform, nil, results)
		require.NoError(t, err)

		// Only the two cancelled results should have their status changed
		assert.Equal(t, fleet.SetupExperienceStatusFailure, results[0].Status) // was already failed
		assert.Equal(t, fleet.SetupExperienceStatusSuccess, results[1].Status) // unchanged
		assert.Equal(t, fleet.SetupExperienceStatusFailure, results[2].Status) // cancelled -> failed
		assert.Equal(t, fleet.SetupExperienceStatusPending, results[3].Status) // unchanged
		assert.Equal(t, fleet.SetupExperienceStatusFailure, results[4].Status) // cancelled -> failed

		// Two activities: canceled sw install + canceled vpp install (canceled_setup_experience emitted earlier)
		require.Len(t, activities, 2)

		swAct, ok := activities[0].(fleet.ActivityTypeCanceledInstallSoftware)
		require.True(t, ok)
		assert.Equal(t, "CancelledSW", swAct.SoftwareTitle)
		assert.True(t, swAct.FromSetupExperience)

		vppAct, ok := activities[1].(fleet.ActivityTypeCanceledInstallAppStoreApp)
		require.True(t, ok)
		assert.Equal(t, "CancelledVPP", vppAct.SoftwareTitle)
		assert.True(t, vppAct.FromSetupExperience)
	})

	t.Run("script cancellation does not trigger activity", func(t *testing.T) {
		ds.UpdateSetupExperienceStatusResultFuncInvoked = false

		ds.UpdateSetupExperienceStatusResultFunc = func(ctx context.Context, status *fleet.SetupExperienceStatusResult) error {
			return nil
		}

		var activityCreated bool
		baseSvc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			activityCreated = true
			return nil
		}

		scriptID := uint(70)
		results := []*fleet.SetupExperienceStatusResult{
			{
				HostUUID:                hostUUID,
				Name:                    "setup.sh",
				Status:                  fleet.SetupExperienceStatusCancelled,
				SetupExperienceScriptID: &scriptID,
			},
		}

		err := svc.recordCanceledSetupExperienceSoftwareActivities(ctx, hostID, hostUUID, hostDisplayName, hostPlatform, nil, results)
		require.NoError(t, err)

		// Status should still be changed to failure
		assert.Equal(t, fleet.SetupExperienceStatusFailure, results[0].Status)
		// But no activity should be created for script cancellations
		assert.False(t, activityCreated)
	})

	t.Run("empty results returns nil", func(t *testing.T) {
		err := svc.recordCanceledSetupExperienceSoftwareActivities(ctx, hostID, hostUUID, hostDisplayName, hostPlatform, nil, nil)
		require.NoError(t, err)

		err = svc.recordCanceledSetupExperienceSoftwareActivities(ctx, hostID, hostUUID, hostDisplayName, hostPlatform, nil, []*fleet.SetupExperienceStatusResult{})
		require.NoError(t, err)
	})

	t.Run("cancelled items without failed item still emit individual cancel activities", func(t *testing.T) {
		ds.UpdateSetupExperienceStatusResultFuncInvoked = false

		installerID := uint(10)
		titleID := uint(100)

		ds.UpdateSetupExperienceStatusResultFunc = func(ctx context.Context, status *fleet.SetupExperienceStatusResult) error {
			return nil
		}

		var createdActivities []fleet.ActivityDetails
		baseSvc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			createdActivities = append(createdActivities, activity)
			return nil
		}

		// Only cancelled items, no failed item that triggered them
		results := []*fleet.SetupExperienceStatusResult{
			{
				HostUUID:                        hostUUID,
				Name:                            "DummyApp",
				Status:                          fleet.SetupExperienceStatusCancelled,
				SoftwareInstallerID:             &installerID,
				SoftwareTitleID:                 &titleID,
				HostSoftwareInstallsExecutionID: ptr.String("exec-uuid-1"),
			},
		}

		err := svc.recordCanceledSetupExperienceSoftwareActivities(ctx, hostID, hostUUID, hostDisplayName, hostPlatform, nil, results)
		require.NoError(t, err)

		// Should only have the canceled install activity
		require.Len(t, createdActivities, 1)
		_, ok := createdActivities[0].(fleet.ActivityTypeCanceledInstallSoftware)
		require.True(t, ok)
	})

	t.Run("stamps software display name override onto canceled install activities", func(t *testing.T) {
		ds.UpdateSetupExperienceStatusResultFunc = func(ctx context.Context, status *fleet.SetupExperienceStatusResult) error {
			return nil
		}
		override := "Firefox (renamed)"
		var lookedUpTeamID *uint
		var lookedUpTitleID uint
		// Override the default nil-returning mock for this subtest.
		ds.GetSoftwareTitleDisplayNameFunc = func(ctx context.Context, teamID *uint, titleID uint) (*string, error) {
			lookedUpTeamID = teamID
			lookedUpTitleID = titleID
			return &override, nil
		}
		t.Cleanup(func() {
			ds.GetSoftwareTitleDisplayNameFunc = func(ctx context.Context, teamID *uint, titleID uint) (*string, error) {
				return nil, nil
			}
		})

		var createdActivities []fleet.ActivityDetails
		baseSvc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			createdActivities = append(createdActivities, activity)
			return nil
		}

		installerID := uint(50)
		titleID := uint(500)
		teamID := new(uint(9))
		results := []*fleet.SetupExperienceStatusResult{
			{
				HostUUID:                        hostUUID,
				Name:                            "Firefox",
				Status:                          fleet.SetupExperienceStatusCancelled,
				SoftwareInstallerID:             &installerID,
				SoftwareTitleID:                 &titleID,
				HostSoftwareInstallsExecutionID: new("exec-uuid-display"),
			},
		}

		err := svc.recordCanceledSetupExperienceSoftwareActivities(ctx, hostID, hostUUID, hostDisplayName, hostPlatform, teamID, results)
		require.NoError(t, err)

		require.Equal(t, teamID, lookedUpTeamID, "should look up display name using the passed team id")
		require.Equal(t, titleID, lookedUpTitleID)
		require.Len(t, createdActivities, 1)
		act, ok := createdActivities[0].(fleet.ActivityTypeCanceledInstallSoftware)
		require.True(t, ok)
		require.Equal(t, override, act.SoftwareDisplayName)
	})
}

func TestCanceledActivityWasFromAutomation(t *testing.T) {
	t.Run("CanceledInstallSoftware", func(t *testing.T) {
		act := fleet.ActivityTypeCanceledInstallSoftware{
			HostID:              1,
			HostDisplayName:     "host",
			SoftwareTitle:       "title",
			SoftwareTitleID:     1,
			FromSetupExperience: false,
		}
		assert.False(t, act.WasFromAutomation())

		act.FromSetupExperience = true
		assert.True(t, act.WasFromAutomation())
	})

	t.Run("CanceledInstallAppStoreApp", func(t *testing.T) {
		act := fleet.ActivityTypeCanceledInstallAppStoreApp{
			HostID:              1,
			HostDisplayName:     "host",
			SoftwareTitle:       "title",
			SoftwareTitleID:     1,
			FromSetupExperience: false,
		}
		assert.False(t, act.WasFromAutomation())

		act.FromSetupExperience = true
		assert.True(t, act.WasFromAutomation())
	})
}

func TestSetupExperienceInitWindowsReadsPrimary(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      fleet.WindowsZeroTouchStatus
		wantEnqueue bool
	}{
		// The end user's sign-in, which ends the hold, happened just before fleetd asks.
		{name: "signed in", status: fleet.WindowsZeroTouchSettingUp, wantEnqueue: true},
		{name: "held", status: fleet.WindowsZeroTouchAwaitingSignIn},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			svc := &Service{ds: ds, logger: slog.Default()}
			host := &fleet.Host{ID: 1, UUID: "zt-uuid", OsqueryHostID: new("zt-osquery-id"), Platform: "windows"}

			ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
				assert.True(t, ctxdb.IsPrimaryRequired(ctx), "zero-touch status must be read from the primary")
				return &fleet.WindowsZeroTouchHost{HostID: hostID, Status: tc.status}, nil
			}
			ds.EnqueueSetupExperienceItemsFunc = func(ctx context.Context, hostPlatform, hostPlatformLike, hostUUID string, teamID uint) (bool, error) {
				assert.True(t, ctxdb.IsPrimaryRequired(ctx), "the age guard must read the end of the hold from the primary")
				return false, nil
			}

			res, err := svc.SetupExperienceInit(hostctx.NewContext(t.Context(), host))
			require.NoError(t, err)
			assert.False(t, res.Enabled)
			assert.True(t, ds.GetWindowsZeroTouchHostFuncInvoked)
			assert.Equal(t, tc.wantEnqueue, ds.EnqueueSetupExperienceItemsFuncInvoked)
		})
	}
}
