package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"text/template"
	"time"

	fleetclient "github.com/fleetdm/fleet/v4/client"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNextTokenCheck(t *testing.T) {
	for _, tc := range []struct {
		age        time.Duration
		wantRotate bool
		wantNext   time.Duration
	}{
		{0, false, deviceTokenLocalCheckInterval},
		{59 * time.Minute, false, deviceTokenLocalCheckInterval},
		{deviceTokenTTL - 20*time.Second, false, 20 * time.Second},
		{deviceTokenTTL - 500*time.Millisecond, true, deviceTokenLocalCheckInterval},
		{deviceTokenTTL, true, deviceTokenLocalCheckInterval},
		{3 * time.Hour, true, deviceTokenLocalCheckInterval},
		// tokenSetAt is zero until the token is first registered.
		{time.Since(time.Time{}), true, deviceTokenLocalCheckInterval},
	} {
		rotate, next := nextTokenCheck(tc.age)
		assert.Equal(t, tc.wantRotate, rotate, tc.age)
		assert.Equal(t, tc.wantNext, next, tc.age)
	}

	// Whatever the first check's phase, the token rotates within a second of its TTL, never after it.
	for first := time.Second; first <= deviceTokenLocalCheckInterval; first += 7 * time.Second {
		age := first
		for {
			rotate, next := nextTokenCheck(age)
			if rotate {
				break
			}
			age += next
		}
		assert.GreaterOrEqual(t, age, deviceTokenTTL-time.Second, first)
		assert.LessOrEqual(t, age, deviceTokenTTL, first)
	}
}

// A failed startup config request leaves the orbit client without server capabilities; the device token is
// registered anyway.
func TestRegisterDeviceTokenWithoutCapabilities(t *testing.T) {
	var registered atomic.Value
	var checks atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/fleet/orbit/config":
			w.WriteHeader(http.StatusTooManyRequests)
		case r.URL.Path == "/api/fleet/orbit/device_token":
			var req fleet.SetOrUpdateDeviceTokenRequest
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			registered.Store(req.DeviceAuthToken)
			_, _ = w.Write([]byte(`{}`))
		case r.URL.Path == "/api/latest/fleet/device/device-token/ping":
			checks.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	orbitClient, err := fleetclient.NewOrbitClient("", srv.URL, "", true, "secret", nil,
		fleet.OrbitHostInfo{HardwareUUID: "uuid"}, nil, nil, "", false)
	require.NoError(t, err)
	orbitClient.TestNodeKey = "orbit-key"
	deviceClient, err := fleetclient.NewDeviceClient(srv.URL, true, "", nil, "")
	require.NoError(t, err)

	_, err = orbitClient.GetConfig()
	require.Error(t, err)
	require.Empty(t, orbitClient.GetServerCapabilities())

	a := newTestAgent(false)
	a.deviceAuthToken = new("device-token")
	require.False(t, a.registerDeviceToken(orbitClient, deviceClient).IsZero())
	require.Equal(t, "device-token", registered.Load())
	require.EqualValues(t, 1, checks.Load())
}

const testEnrollTemplate = `{{ define "enroll" }}{"enroll_secret": "{{ .EnrollSecret }}"}{{ end }}`

func TestReenrollOnNodeInvalid(t *testing.T) {
	const threads = 5
	var enrolls, staleRequests atomic.Int32
	allStale := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/osquery/enroll":
			enrolls.Add(1)
			_, _ = w.Write([]byte(`{"node_key": "new-key"}`))
		case "/api/osquery/log":
			var req struct {
				NodeKey string `json:"node_key"`
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			if req.NodeKey == "new-key" {
				_, _ = w.Write([]byte(`{}`))
				return
			}
			// Hold the stale-key requests until every thread has sent one, so all of them are rejected with it.
			if staleRequests.Add(1) == threads {
				close(allStale)
			}
			select {
			case <-allStale:
			case <-time.After(5 * time.Second):
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error": "authentication error: invalid node key", "node_invalid": true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	a := newTestAgent(false)
	a.serverAddress = srv.URL
	a.nodeKey = "stale-key"
	a.templates = template.Must(template.New("").Parse(testEnrollTemplate))

	var wg sync.WaitGroup
	for range threads {
		wg.Go(func() { assert.Error(t, a.submitLogs(nil)) })
	}
	wg.Wait()
	require.EqualValues(t, threads, staleRequests.Load())
	require.EqualValues(t, 1, enrolls.Load())
	require.Equal(t, "new-key", a.osqueryNodeKey())
	require.NoError(t, a.submitLogs(nil))
}

// A re-enrolled host is still the same host: its line in --node_key_file gets the new key and its software doesn't change.
func TestReenrollKeepsHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"node_key": "new-key"}`))
	}))
	defer srv.Close()
	keyFile := filepath.Join(t.TempDir(), "nodekeys")
	require.NoError(t, os.WriteFile(keyFile, []byte("host-0\nstale-key\nhost-2\n"), 0o600))

	a := newTestAgent(false)
	a.serverAddress = srv.URL
	a.templates = template.Must(template.New("").Parse(testEnrollTemplate))
	a.nodeKeyManager = &nodeKeyManager{filepath: keyFile}
	a.nodeKeyManager.LoadKeys()
	a.softwareVersionMap = make(map[rune]int)
	a.strings = make(map[string]string)
	require.NoError(t, a.enroll(1, true))
	require.Contains(t, a.strings, "hostname") // cached before the osquery threads share the map
	software := func() []map[string]string {
		_, rows, _, _, _ := a.processQuery("fleet_detail_query_software_windows", "", &cachedResults{})
		return rows
	}
	before := software()
	require.NotEmpty(t, before)

	rec := httptest.NewRecorder()
	rec.WriteHeader(http.StatusUnauthorized)
	_, _ = rec.WriteString(`{"node_invalid": true}`)
	a.reenrollOnNodeInvalid(rec.Result(), "stale-key")

	require.Equal(t, "new-key", a.osqueryNodeKey())
	keys, err := os.ReadFile(keyFile)
	require.NoError(t, err)
	require.Equal(t, "host-0\nnew-key\nhost-2\n", string(keys))
	files, err := os.ReadDir(filepath.Dir(keyFile))
	require.NoError(t, err)
	require.Len(t, files, 1, "no temporary file left behind")
	info, err := files[0].Info()
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode())
	require.Equal(t, before, software())
}

// Each osquery request re-enrolls when rejected with osquery's node key, and only then.
func TestReenrollOnNodeInvalidCallSites(t *testing.T) {
	for _, tc := range []struct {
		name         string
		viaOrbit     bool
		call         func(a *agent) error
		wantReenroll bool
	}{
		{"config", false, func(a *agent) error { return a.fetchConfig(false) }, true},
		{"config via orbit", true, func(a *agent) error { return a.fetchConfig(false) }, false},
		{"distributed read", false, func(a *agent) error { _, err := a.DistributedRead(); return err }, true},
		{"distributed write", false, func(a *agent) error { return a.DistributedWrite(map[string]string{}) }, true},
		{"result logs", false, func(a *agent) error { return a.submitLogs(nil) }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var enrolls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/osquery/enroll" {
					enrolls.Add(1)
					_, _ = w.Write([]byte(`{"node_key": "new-key"}`))
					return
				}
				// Both of this host's keys are unknown to the server.
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error": "authentication error: invalid node key", "node_invalid": true}`))
			}))
			defer srv.Close()

			a := newTestAgent(false)
			a.serverAddress = srv.URL
			a.nodeKey = "stale-key"
			a.orbitNodeKey = new("orbit-key")
			a.templates = template.Must(template.New("").Parse(testEnrollTemplate))
			if tc.viaOrbit {
				a.osqueryConfigPollInterval.Store(60)
			}

			require.Error(t, tc.call(a))
			if tc.wantReenroll {
				require.EqualValues(t, 1, enrolls.Load())
				require.Equal(t, "new-key", a.osqueryNodeKey())
			} else {
				require.Zero(t, enrolls.Load())
				require.Equal(t, "stale-key", a.osqueryNodeKey())
			}
		})
	}
}

func TestReenrollOnNodeInvalidIgnoresOtherRejections(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		sentKey string
	}{
		{"401 without node_invalid", http.StatusUnauthorized, `{"error": "authentication error: find host: context deadline exceeded"}`, "osquery-key"},
		{"server error", http.StatusInternalServerError, `{"error": "authentication error: Error 1040: Too many connections"}`, "osquery-key"},
		{"orbit key rejected", http.StatusUnauthorized, `{"error": "authentication error: invalid node key", "node_invalid": true}`, "orbit-key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var enrolls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				enrolls.Add(1)
				_, _ = w.Write([]byte(`{"node_key": "new-key"}`))
			}))
			defer srv.Close()

			a := newTestAgent(false)
			a.serverAddress = srv.URL
			a.nodeKey = "osquery-key"
			a.templates = template.Must(template.New("").Parse(testEnrollTemplate))

			rec := httptest.NewRecorder()
			rec.WriteHeader(tc.status)
			_, _ = rec.WriteString(tc.body)
			a.reenrollOnNodeInvalid(rec.Result(), tc.sentKey)
			require.Zero(t, enrolls.Load())
			require.Equal(t, "osquery-key", a.osqueryNodeKey())
		})
	}
}
