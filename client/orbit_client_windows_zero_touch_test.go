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
// flag is how Fleet learns to hold a host installed from a zero-touch package. Every other host leaves the field out.
func TestEnrollSendsWindowsZeroTouch(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		zeroTouch bool
	}{
		{name: "zero-touch package", zeroTouch: true},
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

			_, err := oc.enroll()
			require.NoError(t, err)
			value, sent := got["windows_zero_touch"]
			require.Equal(t, tc.zeroTouch, sent)
			if tc.zeroTouch {
				require.Equal(t, true, value)
			}
		})
	}
}
