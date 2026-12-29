package profiles

import (
	"context"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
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
	for _, deviceReported := range []bool{false, true} {
		ds := new(mock.Store)
		ds.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) { return nil, nil }
		ds.ListHostDeviceMappingFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostDeviceMapping, error) {
			return []*fleet.HostDeviceMapping{
				{Email: "jdoe@example.com", Source: fleet.DeviceMappingMDMIdpAccounts, DeviceReported: deviceReported},
			}, nil
		}

		var gotError string
		fleetVar := string(fleet.FleetVarHostEndUserIDPUsername)
		value, _, ok, err := ResolveHostEndUserIDPValue(t.Context(), ds, fleetVar, "host-uuid", map[string]uint{"host-uuid": 42},
			func(errMsg string) error {
				gotError = errMsg
				return nil
			})
		require.NoError(t, err)
		if deviceReported {
			require.False(t, ok)
			require.Equal(t, fleet.DeviceReportedIdPUserDetail(fleetVar), gotError)
		} else {
			require.True(t, ok)
			require.Equal(t, "jdoe@example.com", value)
		}
	}
}
