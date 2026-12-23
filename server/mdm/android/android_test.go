package android

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFleetDefaultPolicyID(t *testing.T) {
	require.Equal(t, "fleet0", FleetDefaultPolicyID(0))
	require.Equal(t, "fleet42", FleetDefaultPolicyID(42))
}

func TestIsDefaultPolicyID(t *testing.T) {
	tests := []struct {
		policyID string
		want     bool
	}{
		{policyID: "1", want: true},
		{policyID: FleetDefaultPolicyID(0), want: true},
		{policyID: FleetDefaultPolicyID(42), want: true},
		{policyID: "fleet", want: false},
		{policyID: "fleet-1", want: false},
		{policyID: "fleetabc", want: false},
		{policyID: "fleet007", want: false},
		{policyID: "2", want: false},
		{policyID: "", want: false},
		{policyID: "a1b2c3d4e5f6a7b8", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.policyID, func(t *testing.T) {
			require.Equal(t, tt.want, IsDefaultPolicyID(tt.policyID))
		})
	}
}

func TestOperationWithoutCommandInputs(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "failed command",
			in: `{"name":"enterprises/e/devices/d/operations/1","done":true,"error":{"code":3},"metadata":{
				"@type":"type.googleapis.com/google.android.devicemanagement.v1.Command","type":"CLEAR_APP_DATA",
				"createTime":"2026-12-11T14:36:16.455Z","duration":"315360000s","errorCode":"INVALID_VALUE",
				"userName":"enterprises/e/users/u","clearAppsDataParams":{"packageNames":["com.example.app"]}}}`,
			want: `{"name":"enterprises/e/devices/d/operations/1","done":true,"error":{"code":3},"metadata":{
				"@type":"type.googleapis.com/google.android.devicemanagement.v1.Command","type":"CLEAR_APP_DATA",
				"createTime":"2026-12-11T14:36:16.455Z","errorCode":"INVALID_VALUE","userName":"enterprises/e/users/u"}}`,
		},
		{
			name: "successful command",
			in: `{"name":"op","done":true,"metadata":{"type":"START_LOST_MODE",
				"startLostModeParams":{"lostMessage":{"defaultMessage":"m"},"lostPhoneNumber":{"defaultMessage":"p"}},
				"startLostModeStatus":{"status":"SUCCESS"}}}`,
			want: `{"name":"op","done":true,"metadata":{"type":"START_LOST_MODE","startLostModeStatus":{"status":"SUCCESS"}}}`,
		},
		{
			name: "command field AMAPI may add later",
			in:   `{"name":"op","metadata":{"type":"NEW_COMMAND","newCommandParams":{"a":"b"},"newCommandSetting":"x"}}`,
			want: `{"name":"op","metadata":{"type":"NEW_COMMAND"}}`,
		},
		{
			name: "no metadata",
			in:   `{"name":"op","done":true}`,
			want: `{"name":"op","done":true}`,
		},
		{
			name: "metadata that isn't an object",
			in:   `{"name":"op","metadata":"opaque"}`,
			want: `{"name":"op"}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.JSONEq(t, c.want, string(OperationWithoutCommandInputs([]byte(c.in))))
		})
	}

	t.Run("empty", func(t *testing.T) {
		require.Empty(t, OperationWithoutCommandInputs(nil))
	})
	t.Run("not a JSON object", func(t *testing.T) {
		require.Nil(t, OperationWithoutCommandInputs([]byte(`not json`)))
		require.Nil(t, OperationWithoutCommandInputs([]byte(`["op"]`)))
		require.Nil(t, OperationWithoutCommandInputs([]byte(`null`)))
	})
}
