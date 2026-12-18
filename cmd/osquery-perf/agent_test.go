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
	"sync/atomic"
	"testing"
	"text/template"
	"time"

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
// same -node_key_file, even though newAgent picks a new host UUID.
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

	// start models one process start: load the key file, build agent i, enroll.
	start := func(i int) *agent {
		nkm := &nodeKeyManager{filepath: keyFile}
		nkm.LoadKeys()
		a := newAgent(i+1, 1, 1, 0, srv.URL, "secret", tmpl,
			time.Minute, time.Minute, time.Minute, time.Minute,
			0, 0, 0, 0, 0,
			softwareInstaller{},
			softwareEntityCount{}, softwareExtraEntityCount{}, softwareExtraEntityCount{}, entityCount{}, softwareAIToolsCount{},
			aiSessionsConfig{}, entityCount{},
			0, 0, 0, 0, 0, 0, 0, 0, 0, "", "", 0, 0, true, true, 0, 0, false, false, "", 0, 0, 0, 0, false, pssoParams{}, "", 0)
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
	first := start(0)
	other := start(1)
	firstOmitted := omitted(first)
	require.NotEmpty(t, firstOmitted)

	reportWindowsPackageFamilyNames = true
	restarted := start(0)
	require.Equal(t, int32(2), enrolls.Load(), "restart must reuse the saved node key")
	require.Equal(t, first.nodeKey, restarted.nodeKey)
	require.NotEqual(t, first.UUID, restarted.UUID)
	require.Equal(t, firstOmitted, omitted(restarted))
	require.NotEqual(t, firstOmitted, omitted(other))
}

func TestWithAuthorVendors(t *testing.T) {
	t.Cleanup(func() { reportSoftwareAuthorVendors = true })
	kernel := map[string]string{"name": "linux-image-6.8.0-51-generic", "source": "deb_packages"}
	rows := func() []map[string]string {
		return []map[string]string{
			kernel,
			{"name": "express", "source": "npm_packages"},
			{"name": "Google Chrome", "source": "programs", "vendor": "Google LLC"},
			{"name": "Safari", "source": "apps"},
			{"name": "git", "source": "chocolatey_packages", "vendor": "Reported"},
			{"name": "Bitwarden", "source": "safari_extensions"},
		}
	}

	got := withAuthorVendors(rows())
	require.Equal(t, "Ubuntu Developers <ubuntu-devel-discuss@lists.ubuntu.com>", got[0]["vendor"])
	require.NotContains(t, kernel, "vendor", "shared rows are copied, not changed")
	require.Equal(t, got[1]["vendor"], withAuthorVendors(rows())[1]["vendor"], "every agent reports the same vendor")
	require.Contains(t, authorVendors, got[1]["vendor"])
	require.Equal(t, "Google LLC", got[2]["vendor"])
	require.NotContains(t, got[3], "vendor")
	require.Equal(t, "Reported", got[4]["vendor"])
	require.NotContains(t, got[5], "vendor")

	reportSoftwareAuthorVendors = false
	for _, r := range withAuthorVendors(rows())[:2] {
		require.NotContains(t, r, "vendor")
	}
}

func TestCodesignAuthority(t *testing.T) {
	seen := map[string]bool{}
	for i := range 200 {
		name := fmt.Sprintf("App %d", i)
		authority := codesignAuthority(name, "TEAM")
		require.Equal(t, authority, codesignAuthority(name, "TEAM"), "every agent reports the same authority")
		switch {
		case strings.HasPrefix(authority, "Developer ID Application: "):
			require.Equal(t, fmt.Sprintf("Developer ID Application: %s Developer (TEAM)", name), authority)
			seen["developer_id"] = true
		default:
			seen[authority] = true
		}
	}
	require.Equal(t, map[string]bool{
		"developer_id":                     true,
		"Apple Mac OS Application Signing": true,
		"macOS Software Signing":           true,
		"":                                 true,
	}, seen)
}
