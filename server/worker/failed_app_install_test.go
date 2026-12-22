package worker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/mock"
	platform_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/stretchr/testify/require"
)

func TestFailedAppInstall(t *testing.T) {
	const reason = "Couldn't populate the custom host vital Asset tag."
	user := &fleet.User{ID: 1, Name: "Alice", Email: "alice@example.com"}
	args := fleet.FailedAppInstallJobArgs{HostUUID: "host-uuid", CommandUUID: "cmd-uuid", FailureReason: reason, FromSetupExperience: true}
	appStoreArgs := args
	appStoreArgs.FromAutoUpdate = true
	appStoreArgs.FromConfigurationResend = true
	inHouseArgs := args
	inHouseArgs.InHouse = true

	appStoreActivity := fleet.ActivityInstalledAppStoreApp{HostID: 1, CommandUUID: "cmd-uuid", Status: string(fleet.SoftwareInstallFailed)}
	recordedAppStoreActivity := appStoreActivity
	recordedAppStoreActivity.FailureReason = reason
	recordedAppStoreActivity.FromSetupExperience = true
	recordedAppStoreActivity.FromAutoUpdate = true
	recordedAppStoreActivity.FromConfigurationResend = true
	inHouseActivity := fleet.ActivityTypeInstalledSoftware{HostID: 1, CommandUUID: "cmd-uuid", Status: string(fleet.SoftwareInstallFailed)}
	recordedInHouseActivity := inHouseActivity
	recordedInHouseActivity.FailureReason = reason
	recordedInHouseActivity.FromSetupExperience = true

	cases := []struct {
		name     string
		args     fleet.FailedAppInstallJobArgs
		stepErr  error
		dataErr  error
		expected []activity_api.ActivityDetails
	}{
		{name: "App Store app", args: appStoreArgs, expected: []activity_api.ActivityDetails{&recordedAppStoreActivity}},
		{name: "in-house app", args: inHouseArgs, expected: []activity_api.ActivityDetails{&recordedInHouseActivity}},
		{name: "deleted install", args: args, dataErr: platform_mysql.NotFound("HostVPPSoftwareInstall")},
		{name: "setup experience error", args: args, stepErr: errors.New("db error")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.MaybeUpdateSetupExperienceVPPStatusFunc = func(_ context.Context, hostUUID, commandUUID string,
				status fleet.SetupExperienceStatusResultStatus,
			) (bool, error) {
				require.Equal(t, "host-uuid", hostUUID)
				require.Equal(t, "cmd-uuid", commandUUID)
				require.Equal(t, fleet.SetupExperienceStatusFailure, status)
				// False, as when an earlier run of the job already updated it.
				return false, c.stepErr
			}
			ds.GetPastActivityDataForVPPAppInstallFunc = func(_ context.Context, result *mdm.CommandResults) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
				require.Equal(t, &mdm.CommandResults{CommandUUID: "cmd-uuid", Status: fleet.MDMAppleStatusError}, result)
				if c.dataErr != nil {
					return nil, nil, c.dataErr
				}
				act := appStoreActivity
				return user, &act, nil
			}
			ds.GetPastActivityDataForInHouseAppInstallFunc = func(_ context.Context, result *mdm.CommandResults) (*fleet.User, *fleet.ActivityTypeInstalledSoftware, error) {
				require.Equal(t, &mdm.CommandResults{CommandUUID: "cmd-uuid", Status: fleet.MDMAppleStatusError}, result)
				act := inHouseActivity
				return user, &act, nil
			}

			var recorded []activity_api.ActivityDetails
			job := &FailedAppInstall{
				Datastore: ds,
				Log:       slog.New(slog.DiscardHandler),
				NewActivitySvc: &mock.MockActivityService{
					NewActivityFunc: func(_ context.Context, actor *activity_api.User, act activity_api.ActivityDetails) error {
						require.Equal(t, &activity_api.User{ID: 1, Name: "Alice", Email: "alice@example.com"}, actor)
						recorded = append(recorded, act)
						return nil
					},
				},
			}
			argsJSON, err := json.Marshal(c.args)
			require.NoError(t, err)
			require.ErrorIs(t, job.Run(t.Context(), argsJSON), c.stepErr)
			require.Equal(t, c.expected, recorded)
			require.True(t, ds.MaybeUpdateSetupExperienceVPPStatusFuncInvoked)
		})
	}
}
