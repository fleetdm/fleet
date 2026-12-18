package main

import (
	cryptorand "crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"text/template"
	"time"

	fleetclient "github.com/fleetdm/fleet/v4/client"
	"github.com/fleetdm/fleet/v4/cmd/osquery-perf/osquery_perf"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/msstore"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/smallstep/pkcs7"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mobileconfigPayload(identifier, displayName string) []byte {
	return fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>PayloadIdentifier</key>
	<string>%s</string>
	<key>PayloadDisplayName</key>
	<string>%s</string>
	<key>PayloadType</key>
	<string>Configuration</string>
</dict>
</plist>`, identifier, displayName)
}

func installProfileCommandWithPayload(payload []byte) *mdm.Command {
	raw := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>CommandUUID</key>
	<string>cmd-uuid</string>
	<key>Command</key>
	<dict>
		<key>RequestType</key>
		<string>InstallProfile</string>
		<key>Payload</key>
		<data>%s</data>
	</dict>
</dict>
</plist>`, base64.StdEncoding.EncodeToString(payload))
	return &mdm.Command{Raw: []byte(raw)}
}

func installProfileCommand(t *testing.T, identifier, displayName string) *mdm.Command {
	t.Helper()
	return installProfileCommandWithPayload(mobileconfigPayload(identifier, displayName))
}

func removeProfileCommand(identifier string) *mdm.Command {
	raw := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>CommandUUID</key>
	<string>cmd-uuid</string>
	<key>Command</key>
	<dict>
		<key>RequestType</key>
		<string>RemoveProfile</string>
		<key>Identifier</key>
		<string>%s</string>
	</dict>
</dict>
</plist>`, identifier)
	return &mdm.Command{Raw: []byte(raw)}
}

func TestParseInstallProfileCommand(t *testing.T) {
	identifier, displayName, ok := parseInstallProfileCommand(installProfileCommand(t, "com.example.test", "Test Profile"))
	require.True(t, ok)
	assert.Equal(t, "com.example.test", identifier)
	assert.Equal(t, "Test Profile", displayName)

	// display name falls back to the identifier when absent
	identifier, displayName, ok = parseInstallProfileCommand(installProfileCommand(t, "com.example.noname", ""))
	require.True(t, ok)
	assert.Equal(t, "com.example.noname", identifier)
	assert.Equal(t, "com.example.noname", displayName)

	// not an InstallProfile command
	_, _, ok = parseInstallProfileCommand(removeProfileCommand("com.example.test"))
	assert.False(t, ok)

	// garbage payload
	_, _, ok = parseInstallProfileCommand(&mdm.Command{Raw: []byte("not a plist")})
	assert.False(t, ok)
}

// TestParseInstallProfileCommandSigned covers the PKCS7 branch of
// installProfilePayload. Fleet always signs profiles before sending them (see
// MDMAppleCommander.SignAndEncodeInstallProfile), so this is the path every
// real InstallProfile command takes.
func TestParseInstallProfileCommandSigned(t *testing.T) {
	key, err := rsa.GenerateKey(cryptorand.Reader, 2048)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "osquery-perf test signer"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(cryptorand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	signedData, err := pkcs7.NewSignedData(mobileconfigPayload("com.example.signed", "Signed Profile"))
	require.NoError(t, err)
	require.NoError(t, signedData.AddSigner(cert, key, pkcs7.SignerInfoConfig{}))
	signed, err := signedData.Finish()
	require.NoError(t, err)

	identifier, displayName, ok := parseInstallProfileCommand(installProfileCommandWithPayload(signed))
	require.True(t, ok)
	assert.Equal(t, "com.example.signed", identifier)
	assert.Equal(t, "Signed Profile", displayName)
}

func TestRemoveProfileIdentifier(t *testing.T) {
	assert.Equal(t, "com.example.test", removeProfileIdentifier(removeProfileCommand("com.example.test")))
	assert.Empty(t, removeProfileIdentifier(installProfileCommand(t, "com.example.test", "Test Profile")))
	assert.Empty(t, removeProfileIdentifier(&mdm.Command{Raw: []byte("not a plist")}))
}

func TestInstalledProfileTracking(t *testing.T) {
	a := &agent{}

	// nothing installed yet
	assert.Empty(t, a.mdmConfigProfilesMac())
	assert.False(t, a.removeInstalledProfile("device", "com.example.test"))

	a.seedEnrollmentProfile()
	a.recordInstalledProfile("device", installProfileCommand(t, "com.example.device", "Device Profile"))
	a.recordInstalledProfile("user", installProfileCommand(t, "com.example.user", "User Profile"))

	results := a.mdmConfigProfilesMac()
	require.Len(t, results, 3)
	byIdentifier := make(map[string]map[string]string, len(results))
	for _, row := range results {
		byIdentifier[row["identifier"]] = row
	}
	require.Contains(t, byIdentifier, apple_mdm.FleetPayloadIdentifier)
	require.Contains(t, byIdentifier, "com.example.device")
	require.Contains(t, byIdentifier, "com.example.user")
	assert.Equal(t, "Device Profile", byIdentifier["com.example.device"]["display_name"])

	// install_date must be in the format the server's
	// parseMacOSProfileInstallDate expects, and recent
	installDate, err := time.Parse("2006-01-02 15:04:05 -0700", byIdentifier["com.example.device"]["install_date"])
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), installDate, time.Minute)

	// removal is channel-scoped
	assert.False(t, a.removeInstalledProfile("user", "com.example.device"))
	assert.True(t, a.removeInstalledProfile("device", "com.example.device"))
	assert.False(t, a.removeInstalledProfile("device", "com.example.device"))
	assert.True(t, a.removeInstalledProfile("user", "com.example.user"))
	assert.True(t, a.removeInstalledProfile("device", apple_mdm.FleetPayloadIdentifier))
	assert.Empty(t, a.mdmConfigProfilesMac())
}

func TestProcessQueryMDMConfigProfiles(t *testing.T) {
	a := &agent{}
	a.seedEnrollmentProfile()
	var cached cachedResults

	// The legacy device-only query simulates a failed osquery discovery:
	// handled, but nothing submitted for it.
	handled, results, status, message, stats := a.processQuery("fleet_detail_query_mdm_config_profiles_darwin", "SELECT 1;", &cached)
	assert.True(t, handled)
	assert.Nil(t, results)
	assert.Nil(t, status)
	assert.Nil(t, message)
	assert.Nil(t, stats)

	// The with-user query reports the tracked profiles. It simulates a failed
	// query ~10% of the time, so retry until a success is observed.
	sawSuccess := false
	for i := 0; i < 100 && !sawSuccess; i++ {
		handled, results, status, _, _ := a.processQuery("fleet_detail_query_mdm_config_profiles_darwin_with_user", "SELECT 1;", &cached)
		require.True(t, handled)
		require.NotNil(t, status)
		if *status == fleet.StatusOK {
			require.Len(t, results, 1)
			assert.Equal(t, apple_mdm.FleetPayloadIdentifier, results[0]["identifier"])
			sawSuccess = true
		} else {
			assert.Empty(t, results)
		}
	}
	assert.True(t, sawSuccess)
}

func TestDelayCancelableMDMAck(t *testing.T) {
	mkCmd := func(requestType string) *mdm.Command {
		cmd := &mdm.Command{CommandUUID: "test-uuid"}
		cmd.Command.RequestType = requestType
		return cmd
	}
	elapsed := func(delay time.Duration, cmd *mdm.Command) time.Duration {
		start := time.Now()
		delayCancelableMDMAck(delay, "test device", cmd)
		return time.Since(start)
	}

	// non-cancelable commands never wait, whatever the delay
	assert.Less(t, elapsed(time.Hour, mkCmd("InstallProfile")), time.Second)
	assert.Less(t, elapsed(time.Hour, nil), time.Second)

	// a zero delay never waits, even for cancelable commands
	for requestType := range fleet.CancelableAppleMDMRequestTypes {
		assert.Less(t, elapsed(0, mkCmd(requestType)), time.Second)
	}

	// cancelable commands wait out the delay
	assert.GreaterOrEqual(t, elapsed(20*time.Millisecond, mkCmd("DeviceLock")), 20*time.Millisecond)
}

func TestHomebrewExecutableHashes(t *testing.T) {
	software := []map[string]string{
		// A cask reports no keg path, and an app is not a Homebrew package at all.
		{"name": "figma", "version": "1.2.3", "source": "homebrew_packages"},
		{"name": "Slack", "version": "4.0", "source": "apps", "installed_path": "/Applications/Slack.app"},
	}
	for i := range 200 {
		name := fmt.Sprintf("formula-%d", i)
		software = append(software, map[string]string{
			"name": name, "version": "1.0", "source": "homebrew_packages",
			"installed_path": "/opt/homebrew/Cellar/" + name,
		})
	}

	newAgentWithPercents := func(keg, large int) *agent {
		return &agent{softwareCount: softwareEntityCount{
			homebrewKegPercent:      keg,
			homebrewLargeKegPercent: large,
		}}
	}

	kegCounts := func(results []map[string]string) map[string]int {
		byKeg := make(map[string]int)
		for _, r := range results {
			byKeg[r["keg_path"]]++
		}
		return byKeg
	}

	t.Run("one row per executable, only for formulae with a keg", func(t *testing.T) {
		a := newAgentWithPercents(100, 0)
		results := a.homebrewExecutableHashes(software)

		hashes := make(map[string]string)
		for _, r := range results {
			require.Equal(t, "1.0", r["version"])
			require.Equal(t, "hashed", r["hash_state"])
			require.True(t, strings.HasPrefix(r["executable_path"], r["keg_path"]+"/"))
			hashes[r["executable_path"]] = r["executable_sha256"]
		}
		require.Len(t, hashes, len(results))
		require.Len(t, kegCounts(results), 200)

		// A keg reports the same set on every run, like a real host does.
		require.Equal(t, results, a.homebrewExecutableHashes(software))
	})

	t.Run("keg percent selects how many packages report hashes", func(t *testing.T) {
		require.Empty(t, newAgentWithPercents(0, 0).homebrewExecutableHashes(software))

		half := kegCounts(newAgentWithPercents(50, 0).homebrewExecutableHashes(software))
		require.InDelta(t, 100, len(half), 20)
	})

	t.Run("large keg percent selects how many kegs install hundreds", func(t *testing.T) {
		for kegPath, count := range kegCounts(newAgentWithPercents(100, 0).homebrewExecutableHashes(software)) {
			require.LessOrEqual(t, count, 3, kegPath)
		}

		large := kegCounts(newAgentWithPercents(100, 100).homebrewExecutableHashes(software))
		require.Len(t, large, 200)
		for kegPath, count := range large {
			require.GreaterOrEqual(t, count, minLargeKegExecutables, kegPath)
			require.Less(t, count, maxLargeKegExecutables, kegPath)
		}
	})
}

func TestSoftwareAITools(t *testing.T) {
	// a.os is the OS from the template name ("macos"), not the osquery platform ("darwin").
	newAgent := func(os string, c softwareAIToolsCount) *agent {
		return &agent{os: os, softwareAIToolsCount: c, strings: map[string]string{}, softwareVersionMap: map[rune]int{}}
	}

	require.Nil(t, newAgent("macos", softwareAIToolsCount{}).softwareAITools())

	rows := newAgent("macos", softwareAIToolsCount{common: 2, unique: 1, markedApps: 2}).softwareAITools()
	bySource := make(map[string][]map[string]string)
	for _, r := range rows {
		// The rows have the shape of the software_ai_tools detail query.
		require.ElementsMatch(t, []string{
			"name", "version", "bundle_identifier", "extension_id", "extension_for", "source", "vendor",
			"last_opened_at", "installed_path", "ai_type", "ai_install_method",
		}, slices.Collect(maps.Keys(r)))
		bySource[r["source"]] = append(bySource[r["source"]], r)
	}
	// 2 common servers, one also declared in a second client, and 1 unique.
	require.Len(t, bySource["mcp_servers"], 4)
	// 2 common CLIs and Claude Code.
	require.Len(t, bySource["ai_clis"], 3)
	require.Len(t, bySource["ai_skills"], 3)
	for _, r := range bySource["ai_skills"] {
		require.Equal(t, "CLAUDE.md", r["name"])
		require.True(t, strings.HasPrefix(r["installed_path"], "/Users/fleet/"), r["installed_path"])
	}

	// Marker rows point at template apps the host reports.
	require.Len(t, bySource["ai_tools"], 2)
	templatePaths := make(map[string]struct{})
	for _, app := range macOSSoftware {
		templatePaths[app["installed_path"]] = struct{}{}
	}
	for _, r := range bySource["ai_tools"] {
		require.Contains(t, templatePaths, r["installed_path"])
	}

	// Only Macs report template apps.
	for _, r := range newAgent("windows", softwareAIToolsCount{markedApps: 2}).softwareAITools() {
		require.NotEqual(t, "ai_tools", r["source"])
	}
}

func TestWindowsMSIXRows(t *testing.T) {
	on := windowsMSIXRows("host-a", true)
	off := windowsMSIXRows("host-a", false)
	require.Len(t, off, len(on))
	require.InDelta(t, 79, len(on), 10)

	var spotify bool
	for i := range on {
		require.True(t, msstore.IsPackageFamilyName(on[i]["application_id"]), on[i]["name"])
		require.Empty(t, off[i]["application_id"])
		require.Equal(t, "programs", on[i]["source"])
		spotify = spotify || on[i]["application_id"] == "SpotifyAB.SpotifyMusic_zpdnekdrzrea0"
	}
	require.True(t, spotify)
	require.Equal(t, on, windowsMSIXRows("host-a", true))
	require.NotEqual(t, on, windowsMSIXRows("host-b", true))
}

// The MSIX omission set must not change when osquery-perf restarts with the
// same -node_key_file and a new --seed (so a new host UUID), or with the same
// --seed and no node key file (so a new node key).
func TestWindowsMSIXOmissionsSurviveRestart(t *testing.T) {
	var enrolls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/osquery/enroll" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"node_key": fmt.Sprintf("nk-%d", enrolls.Add(1)-1)})
	}))
	defer srv.Close()

	tmpl, err := template.ParseFS(templatesFS, "windows_11.tmpl")
	require.NoError(t, err)
	keyFile := filepath.Join(t.TempDir(), "nodekeys")
	t.Cleanup(func() { reportWindowsPackageFamilyNames = true })

	// start models one process start with --seed seed: load the key file, build agent i, enroll.
	start := func(i int, seed int64) *agent {
		nkm := &nodeKeyManager{filepath: keyFile}
		nkm.LoadKeys()
		a := newAgent(i+1, 1, 1, 0, srv.URL, "secret", tmpl,
			time.Minute, time.Minute, time.Minute, time.Minute,
			0, 0, 0, 0, 0,
			softwareInstaller{},
			softwareEntityCount{}, softwareExtraEntityCount{}, softwareExtraEntityCount{}, entityCount{}, softwareAIToolsCount{},
			aiSessionsConfig{}, entityCount{},
			0, 0, 0, 0, 0, 0, 0, 0, 0, "", "", 0, 0, true, true, 0, 0, false, false, "", 0, 0, 0, 0, false, pssoParams{}, "", 0,
			false, 0, 0, 0, 1, 0, -1, false, 0, 0, 0, 0, hostSeed{seed: seed, index: i + 1})
		a.stats = &osquery_perf.Stats{StartTime: time.Now()}
		a.nodeKeyManager = nkm
		require.NoError(t, a.enroll(i, false))
		return a
	}
	omitted := func(a *agent) []string {
		_, rows, _, _, _ := a.processQuery("fleet_detail_query_software_windows", "", &cachedResults{})
		present := map[string]struct{}{}
		for _, r := range rows {
			if _, ok := r["application_id"]; ok {
				present[r["name"]] = struct{}{}
			}
		}
		var out []string
		for _, app := range windowsMSIXSoftware {
			if _, ok := present[app.Name]; !app.Core && !ok {
				out = append(out, app.Name)
			}
		}
		return out
	}

	reportWindowsPackageFamilyNames = false
	first := start(0, 1)
	other := start(1, 1)
	firstOmitted := omitted(first)
	require.NotEmpty(t, firstOmitted)

	reportWindowsPackageFamilyNames = true
	restarted := start(0, 2)
	require.Equal(t, int32(2), enrolls.Load(), "restart must reuse the saved node key")
	require.Equal(t, first.nodeKey, restarted.nodeKey)
	require.NotEqual(t, first.UUID, restarted.UUID)
	require.Equal(t, firstOmitted, omitted(restarted))
	require.NotEqual(t, firstOmitted, omitted(other))

	keyFile = ""
	seeded, seededRestarted := start(0, 3), start(0, 3)
	require.NotEqual(t, seeded.nodeKey, seededRestarted.nodeKey)
	require.Equal(t, seeded.UUID, seededRestarted.UUID)
	require.Equal(t, omitted(seeded), omitted(seededRestarted))
	require.NotEqual(t, omitted(seeded), omitted(start(1, 3)))
}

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
