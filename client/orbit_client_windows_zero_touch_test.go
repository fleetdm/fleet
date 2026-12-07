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

func TestWindowsZeroTouchReports(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		path     string
		report   func(*OrbitClient) error
		wantBody map[string]string
	}{
		{
			name: "enrollment account", path: "/api/fleet/orbit/windows_mdm/enrollment_account",
			report: func(oc *OrbitClient) error {
				return oc.ReportWindowsMDMEnrollmentAccount(fleet.WindowsSystemAccountSID)
			},
			wantBody: map[string]string{"orbit_node_key": "node-key", "account_sid": "S-1-5-18"},
		},
		{
			name: "setup completed", path: "/api/fleet/orbit/windows_zero_touch/result",
			report: func(oc *OrbitClient) error {
				return oc.ReportWindowsZeroTouchResult(fleet.WindowsZeroTouchCompleted)
			},
			wantBody: map[string]string{"orbit_node_key": "node-key", "status": "completed"},
		},
	} {
		for _, response := range []struct {
			name    string
			status  int
			wantErr bool
		}{
			{name: "recorded", status: http.StatusNoContent},
			{name: "refused", status: http.StatusBadRequest, wantErr: true},
		} {
			t.Run(tc.name+" "+response.name, func(t *testing.T) {
				var got map[string]string
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, http.MethodPost, r.Method)
					assert.Equal(t, tc.path, r.URL.Path)
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&got))
					w.WriteHeader(response.status)
				}))
				defer srv.Close()

				_, nodeKeyPath := newNodeKeyFile(t, "node-key")
				err := tc.report(newReenrollTestClient(t, srv.URL, nodeKeyPath))
				require.Equal(t, response.wantErr, err != nil)
				require.Equal(t, tc.wantBody, got)
			})
		}
	}
}

// TestEnrollSendsWindowsZeroTouch also checks that the field is left out on every other host, so that their enroll request stays
// the same for servers that don't know it.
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
