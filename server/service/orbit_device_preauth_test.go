package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingBody struct {
	io.Reader
	n int
}

func (c *countingBody) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.n += n
	return n, err
}

func (c *countingBody) Close() error { return nil }

func TestReadLeadingOrbitNodeKey(t *testing.T) {
	cases := []struct {
		body    string
		wantKey string
		wantOK  bool
	}{
		{`{"orbit_node_key":"k","install_uuid":"u"}`, "k", true},
		{` { "orbit_node_key" : "k" }`, "k", true},
		{`{"orbit_node_key":"kA"}`, "kA", true},
		{`{"orbot_node_key":"k","install_uuid":"u"}`, "k", true},
		{`{"Alt":"","orbit_node_key":"k","installer_id":1}`, "k", true},
		{`{"orbit_node_key":""}`, "", false},
		{`{"orbit_node_key":1}`, "", false},
		{`{"Alt":"x","orbit_node_key":"k"}`, "", false},
		{`{"Alt":"","Alt":"","orbit_node_key":"k"}`, "", false},
		{`{"install_uuid":"u","orbit_node_key":"k"}`, "", false},
		{`{"Orbit_Node_Key":"k"}`, "", false},
		{`["orbit_node_key","k"]`, "", false},
		{`{}`, "", false},
		{``, "", false},
		{`not json`, "", false},
	}
	for _, c := range cases {
		t.Run(c.body, func(t *testing.T) {
			key, ok := readLeadingOrbitNodeKey(strings.NewReader(c.body))
			assert.Equal(t, c.wantOK, ok)
			if ok {
				assert.Equal(t, c.wantKey, key)
			}
		})
	}
}

func TestOrbitNodeKeyPreAuth(t *testing.T) {
	const goodKey = "good-orbit-node-key"
	host := &fleet.Host{ID: 7, HasHostIdentityCert: new(false)}
	bigOutput := strings.Repeat("A", 5<<20)

	cases := []struct {
		name        string
		body        string
		gzip        bool
		wantPassed  bool   // the original body reaches the endpoint
		wantBody    string // the body the endpoint sees, when not passed through
		wantLookups int
	}{
		{name: "valid key first", body: `{"orbit_node_key":"` + goodKey + `","install_script_output":"` + bigOutput + `"}`, wantPassed: true, wantLookups: 1},
		{name: "legacy orbot key", body: `{"orbot_node_key":"` + goodKey + `","install_uuid":"u"}`, wantPassed: true, wantLookups: 1},
		{name: "empty Alt then key", body: `{"Alt":"","orbit_node_key":"` + goodKey + `","installer_id":1}`, wantPassed: true, wantLookups: 1},
		{name: "invalid key", body: `{"orbit_node_key":"bogus","install_script_output":"` + bigOutput + `"}`, wantBody: `{"orbit_node_key":"bogus"}`, wantLookups: 1},
		{name: "key not first", body: `{"install_script_output":"` + bigOutput + `","orbit_node_key":"` + goodKey + `"}`, wantBody: `{"orbit_node_key":""}`},
		{name: "large Alt", body: `{"Alt":"` + bigOutput + `","orbit_node_key":"` + goodKey + `"}`, wantBody: `{"orbit_node_key":""}`},
		{name: "gzip", body: `{"orbit_node_key":"` + goodKey + `"}`, gzip: true, wantBody: `{"orbit_node_key":""}`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			svc, _ := newTestService(t, ds, nil, nil)
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return &fleet.AppConfig{}, nil }
			var lookups int
			ds.LoadHostByOrbitNodeKeyFunc = func(ctx context.Context, nodeKey string) (*fleet.Host, error) {
				lookups++
				if nodeKey == goodKey {
					return host, nil
				}
				return nil, newNotFoundError()
			}

			var gotBody string
			var gotRes *orbitPreAuthResult
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				gotBody = string(b)
				gotRes, _ = orbitPreAuthFromContext(r.Context())
				assert.Empty(t, r.Header.Get("Content-Encoding"))
			})

			body := &countingBody{Reader: strings.NewReader(c.body)}
			req := httptest.NewRequest(http.MethodPost, "/api/fleet/orbit/software_install/result", nil)
			req.Body = body
			if c.gzip {
				req.Header.Set("Content-Encoding", "gzip")
			}
			orbitNodeKeyPreAuth(svc)(next).ServeHTTP(httptest.NewRecorder(), req)

			assert.Equal(t, c.wantLookups, lookups)
			if c.wantPassed {
				assert.Equal(t, c.body, gotBody)
				require.NotNil(t, gotRes)
				require.NoError(t, gotRes.err)
				assert.Equal(t, host.ID, gotRes.host.ID)
				return
			}
			assert.JSONEq(t, c.wantBody, gotBody)
			assert.LessOrEqual(t, body.n, orbitPreAuthMaxPrefix)
			if gotRes != nil {
				assert.Error(t, gotRes.err)
			}
		})
	}
}

func TestDeviceTokenPreAuth(t *testing.T) {
	const goodToken = "good-device-token"
	const iPhoneUUID = "iphone-uuid"
	ds := new(mock.Store)
	svc, _ := newTestService(t, ds, nil, nil)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return &fleet.AppConfig{}, nil }
	ds.LoadHostByDeviceAuthTokenFunc = func(ctx context.Context, authToken string, tokenTTL time.Duration) (*fleet.Host, error) {
		if authToken == goodToken {
			return &fleet.Host{ID: 1, Platform: "darwin"}, nil
		}
		return nil, newNotFoundError()
	}
	ds.HostByUUIDFunc = func(ctx context.Context, uuid string) (*fleet.Host, error) {
		if uuid == iPhoneUUID {
			return &fleet.Host{ID: 2, Platform: "ios"}, nil
		}
		return nil, newNotFoundError()
	}

	payload := `{"error_additional_info":{"x":"` + strings.Repeat("A", 1<<20) + `"}}`
	for _, c := range []struct {
		token      string
		wantPassed bool
	}{
		{goodToken, true},
		{iPhoneUUID, true},
		{"bogus", false},
		{"", false},
	} {
		t.Run(c.token, func(t *testing.T) {
			var gotBody string
			var gotRes *deviceAuthResult
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				gotBody = string(b)
				gotRes, _ = devicePreAuthFromContext(r.Context())
			})
			body := &countingBody{Reader: strings.NewReader(payload)}
			req := httptest.NewRequest(http.MethodPost, "/api/latest/fleet/device/x/debug/errors", nil)
			req.Body = body
			req.Header.Set("Content-Encoding", "gzip")
			req.SetPathValue("token", c.token)
			deviceTokenPreAuth(svc)(next).ServeHTTP(httptest.NewRecorder(), req)

			require.NotNil(t, gotRes)
			assert.Equal(t, c.token, gotRes.identifier)
			if c.wantPassed {
				require.NoError(t, gotRes.err)
				assert.Equal(t, payload, gotBody)
				return
			}
			require.Error(t, gotRes.err)
			assert.JSONEq(t, `{}`, gotBody)
			assert.Zero(t, body.n)
		})
	}
}

// fleetd marshals these request structs as-is, so each one must put the node key where orbitNodeKeyPreAuth looks for
// it. Reordering their fields would lock every fleetd host out.
func TestOrbitRequestsLeadWithNodeKey(t *testing.T) {
	reqs := []fleet.SetOrbitNodeKeyer{
		&fleet.OrbitGetConfigRequest{},
		&fleet.SetOrUpdateDeviceTokenRequest{DeviceAuthToken: "t"},
		&fleet.OrbitGetScriptRequest{ExecutionID: "e"},
		&fleet.OrbitPostScriptResultRequest{HostScriptResultPayload: &fleet.HostScriptResultPayload{Output: "o"}},
		&fleet.OrbitPutDeviceMappingRequest{Email: "e"},
		&fleet.OrbitPostEntraDeviceTokenRequest{IDToken: "t"},
		&fleet.OrbitPostDiskEncryptionKeyRequest{EncryptionKey: []byte("k")},
		&fleet.OrbitPostDiskEncryptionProtectionRequest{},
		&fleet.OrbitGetDiskEncryptionPINDetailsRequest{},
		&fleet.OrbitPostDiskEncryptionPINResultRequest{},
		&fleet.OrbitPostLUKSRequest{Passphrase: "p"},
		&fleet.OrbitPostManagedLocalAccountRequest{Password: "p"},
		&fleet.OrbitGetSoftwareInstallRequest{InstallUUID: "u"},
		&fleet.OrbitDownloadSoftwareInstallerRequest{InstallerID: 1},
		&fleet.OrbitPostSoftwareInstallResultRequest{HostSoftwareInstallResultPayload: &fleet.HostSoftwareInstallResultPayload{InstallUUID: "u"}},
		&fleet.GetOrbitSetupExperienceStatusRequest{ForceRelease: true},
		&fleet.OrbitSetupExperienceInitRequest{},
	}
	for _, req := range reqs {
		t.Run(fmt.Sprintf("%T", req), func(t *testing.T) {
			req.SetOrbitNodeKey("node-key")
			b, err := json.Marshal(req)
			require.NoError(t, err)
			key, ok := readLeadingOrbitNodeKey(bytes.NewReader(b))
			assert.True(t, ok, string(b))
			assert.Equal(t, "node-key", key)
		})
	}
	// orbit <= 1.38.0 sent only the misspelled key.
	key, ok := readLeadingOrbitNodeKey(strings.NewReader(`{"orbot_node_key":"node-key","install_uuid":"u"}`))
	assert.True(t, ok)
	assert.Equal(t, "node-key", key)
}
