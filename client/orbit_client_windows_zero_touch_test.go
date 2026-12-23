package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEnrollSendsWindowsZeroTouch checks that fleetd copies the zero-touch flag from the host info into its enroll request. That
// flag is how Fleet learns to hold a host installed from a zero-touch package. Every other host leaves the field out, and so does a
// zero-touch host once zero-touch no longer asks for a hold. A zero-touch install always sends its install key, which lets it enroll again
// while its host is held.
func TestEnrollSendsWindowsZeroTouch(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		zeroTouch bool
		asks      func() bool
		want      bool
	}{
		{name: "zero-touch package", zeroTouch: true, want: true},
		{name: "zero-touch asks for a hold", zeroTouch: true, asks: func() bool { return true }, want: true},
		{name: "zero-touch ended", zeroTouch: true, asks: func() bool { return false }},
		{name: "any other host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&got))
				writeEnrollResponse(t, w, "new-node-key")
			}))
			defer srv.Close()

			_, nodeKeyPath := newNodeKeyFile(t, "")
			oc := newReenrollTestClient(t, srv.URL, nodeKeyPath)
			oc.hostInfo = fleet.OrbitHostInfo{HardwareUUID: "uuid-1", Platform: "windows", WindowsZeroTouch: tc.zeroTouch}
			if tc.zeroTouch {
				oc.hostInfo.WindowsZeroTouchInstallKey = "key-1"
			}
			oc.SetAsksForWindowsZeroTouchHold(tc.asks)

			_, err := oc.enroll()
			require.NoError(t, err)
			value, sent := got["windows_zero_touch"]
			require.Equal(t, tc.want, sent)
			if tc.want {
				require.Equal(t, true, value)
			}
			key, sent := got["windows_zero_touch_install_key"]
			require.Equal(t, tc.zeroTouch, sent)
			if tc.zeroTouch {
				require.Equal(t, "key-1", key)
			}
		})
	}
}
