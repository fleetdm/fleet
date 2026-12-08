package service

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"testing"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	android_mock "github.com/fleetdm/fleet/v4/server/mdm/android/mock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/androidmanagement/v1"
)

func TestClearAndroidPasscodeAppliedPasswordPolicies(t *testing.T) {
	const hostID = uint(42)

	cases := []struct {
		name        string
		device      *androidmanagement.Device
		getErr      error
		wantRefused bool
	}{
		{
			name: "refused when an applied policy requires a passcode",
			device: &androidmanagement.Device{AppliedPasswordPolicies: []*androidmanagement.PasswordRequirements{
				{PasswordQuality: "ALPHANUMERIC", PasswordMinimumLength: 8, PasswordScope: "SCOPE_PROFILE"},
			}},
			wantRefused: true,
		},
		{
			name: "refused when one of several applied policies requires a passcode",
			device: &androidmanagement.Device{AppliedPasswordPolicies: []*androidmanagement.PasswordRequirements{
				{PasswordQuality: "PASSWORD_QUALITY_UNSPECIFIED", PasswordScope: "SCOPE_DEVICE"},
				{PasswordQuality: "COMPLEXITY_LOW", PasswordScope: "SCOPE_PROFILE"},
			}},
			wantRefused: true,
		},
		{
			name:   "sent when no policies are applied",
			device: &androidmanagement.Device{},
		},
		{
			name: "sent when the applied policy has no quality",
			device: &androidmanagement.Device{AppliedPasswordPolicies: []*androidmanagement.PasswordRequirements{
				{PasswordQuality: "PASSWORD_QUALITY_UNSPECIFIED"}, nil,
			}},
		},
		{
			name:   "sent when the device can't be read",
			getErr: errors.New("amapi unavailable"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apiClient := &android_mock.Client{}
			apiClient.InitCommonMocks()
			apiClient.EnterprisesDevicesGetFunc = func(_ context.Context, deviceName string) (*androidmanagement.Device, error) {
				assert.Equal(t, "enterprises/LC01/devices/dev1", deviceName)
				return tc.device, tc.getErr
			}
			var issued []*androidmanagement.Command
			apiClient.EnterprisesDevicesIssueCommandFunc = func(_ context.Context, _ string, cmd *androidmanagement.Command) (*androidmanagement.Operation, error) {
				issued = append(issued, cmd)
				return &androidmanagement.Operation{Name: "enterprises/LC01/devices/dev1/operations/1"}, nil
			}

			fleetDS := InitCommonDSMocks()
			fleetDS.Store.GetEnterpriseFunc = func(_ context.Context) (*android.Enterprise, error) {
				return &android.Enterprise{ID: 1, EnterpriseID: "LC01"}, nil
			}
			fleetDS.Store.HostLiteFunc = func(_ context.Context, id uint) (*fleet.Host, error) {
				return &fleet.Host{ID: id, UUID: "host-uuid", Platform: "android"}, nil
			}
			fleetDS.Store.AndroidHostLiteByHostUUIDFunc = func(_ context.Context, uuid string) (*fleet.AndroidHost, error) {
				return &fleet.AndroidHost{
					Host:   &fleet.Host{ID: hostID, UUID: uuid, Platform: "android"},
					Device: &android.Device{HostID: hostID, DeviceID: "dev1"},
				}, nil
			}
			var stored []*android.MDMAndroidCommand
			fleetDS.Store.ClearPasscodeHostViaAndroidMDMFunc = func(_ context.Context, _ *fleet.Host, cmd *android.MDMAndroidCommand) error {
				stored = append(stored, cmd)
				return nil
			}

			logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
			svc, err := NewServiceWithClient(logger, fleetDS, apiClient, "test-private-key", &fleetDS.DataStore,
				noopNewActivity, config.AndroidAgentConfig{})
			require.NoError(t, err)

			ctx := viewer.NewContext(t.Context(), viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})
			commandUUID, err := svc.(*Service).ClearAndroidPasscode(ctx, hostID)

			if tc.wantRefused {
				var invalidArgErr *fleet.InvalidArgumentError
				require.ErrorAs(t, err, &invalidArgErr)
				require.ErrorContains(t, err, fleet.CantClearPasscodeRequiredByProfileMessage)
				assert.Empty(t, issued, "nothing should be sent to AMAPI")
				assert.Empty(t, stored)
				return
			}
			require.NoError(t, err)
			require.Len(t, issued, 1)
			assert.Equal(t, string(android.MDMAndroidCommandTypeResetPassword), issued[0].Type)
			assert.Empty(t, issued[0].NewPassword)
			require.Len(t, stored, 1)
			assert.Equal(t, stored[0].CommandUUID, commandUUID)
		})
	}
}
