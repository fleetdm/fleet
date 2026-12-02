package profiles

import (
	"context"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKnownCANames(t *testing.T) {
	assert.Empty(t, KnownCANames[int](nil))
	assert.Empty(t, KnownCANames(map[string]int{}))
	assert.Equal(t, "one", KnownCANames(map[string]int{"one": 1}))
	assert.Equal(t, "a,b,c", KnownCANames(map[string]struct{}{"c": {}, "a": {}, "b": {}}))
}

func TestResolveHostEndUserIDPValueDeviceReported(t *testing.T) {
	cases := []struct {
		name      string
		scimUser  *fleet.ScimUser
		mapping   *fleet.HostDeviceMapping
		wantValue string
		wantError string
	}{
		{
			name:      "SCIM user linked from an admin or authenticated mapping",
			scimUser:  &fleet.ScimUser{UserName: "jdoe@example.com"},
			mapping:   &fleet.HostDeviceMapping{Email: "jdoe@example.com", Source: fleet.DeviceMappingMDMIdpAccounts},
			wantValue: "jdoe@example.com",
		},
		{
			name:      "SCIM user linked from the Entra join user",
			scimUser:  &fleet.ScimUser{UserName: "jdoe@example.com", DeviceReportedHostLink: true},
			mapping:   &fleet.HostDeviceMapping{Email: "jdoe@example.com", Source: fleet.DeviceMappingMDMIdpAccounts, DeviceReported: true},
			wantError: "is the Microsoft Entra join user the host reported, which Fleet doesn't verify. Fleet couldn't populate $FLEET_VAR_HOST_END_USER_IDP_USERNAME.",
		},
		{
			name:      "Entra join mapping without a SCIM user",
			mapping:   &fleet.HostDeviceMapping{Email: "jdoe@example.com", Source: fleet.DeviceMappingMDMIdpAccounts, DeviceReported: true},
			wantError: "is the Microsoft Entra join user the host reported, which Fleet doesn't verify. Fleet couldn't populate $FLEET_VAR_HOST_END_USER_IDP_USERNAME.",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.HostIDsByIdentifierFunc = func(ctx context.Context, filter fleet.TeamFilter, identifiers []string) ([]uint, error) {
				return []uint{42}, nil
			}
			ds.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.ScimUser, error) {
				if c.scimUser == nil {
					return nil, common_mysql.NotFound("scim user")
				}
				return c.scimUser, nil
			}
			ds.ListHostDeviceMappingFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostDeviceMapping, error) {
				mapping := *c.mapping
				mapping.HostID = hostID
				return []*fleet.HostDeviceMapping{&mapping}, nil
			}

			var gotError string
			value, _, ok, err := ResolveHostEndUserIDPValue(t.Context(), ds, string(fleet.FleetVarHostEndUserIDPUsername), "host-uuid",
				map[string]uint{}, func(errMsg string) error {
					gotError = errMsg
					return nil
				})
			require.NoError(t, err)
			if c.wantError != "" {
				require.False(t, ok)
				require.Contains(t, gotError, c.wantError)
				return
			}
			require.True(t, ok)
			require.Empty(t, gotError)
			require.Equal(t, c.wantValue, value)
		})
	}
}
