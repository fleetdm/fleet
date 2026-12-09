//go:build darwin

package tcc_access

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/osquery/osquery-go/plugin/table"
	"github.com/stretchr/testify/require"
)

type fakeTCCUtil struct {
	calls []string
	out   map[string]string
	code  map[string]int
	err   error
}

func (f *fakeTCCUtil) run(_ context.Context, uid, username string, args ...string) (string, int, error) {
	key := strings.Join(args, " ")
	f.calls = append(f.calls, uid+":"+username+":"+key)
	if f.err != nil {
		return "", -1, f.err
	}
	out, ok := f.out[key]
	if !ok {
		// tccutil exits 1 with no output when there are no records.
		return "", 1, nil
	}
	return out, f.code[key], nil
}

func newFakeTCCUtil() *fakeTCCUtil {
	return &fakeTCCUtil{
		out: map[string]string{
			"list":                                                 "Camera\nAppleEvents\nSystemPolicyAllFiles\nPhotos\nMicrophone\n",
			"list -s Camera":                                       "com.google.Chrome\nus.zoom.xos\n",
			"list -s AppleEvents":                                  "com.googlecode.iterm2\ncom.googlecode.iterm2\n",
			"list -s SystemPolicyAllFiles":                         "/opt/orbit/bin/orbit\ncom.system.only\n/opt/mdm/managed\n",
			"list -s Photos":                                       "com.example.photos\n",
			"list -s Camera -b com.google.Chrome":                  "granted\n",
			"list -s Camera -b us.zoom.xos":                        "denied\n",
			"list -s AppleEvents -b com.googlecode.iterm2":         "granted\n",
			"list -s Photos -b com.example.photos":                 "limited\n",
			"list -s SystemPolicyAllFiles -b /opt/orbit/bin/orbit": "granted\n",
		},
		code: map[string]int{
			"list -s Camera -b us.zoom.xos":        1,
			"list -s Photos -b com.example.photos": 2,
		},
	}
}

// setupTCCUtilTest uses a copy of the test TCC.db files plus a system row that tccutil also
// reports (tccutil merges user and system records). testUser1 has a user TCC.db file, testUser3
// doesn't (macOS 27 layout).
func setupTCCUtilTest(t *testing.T, major int, console string, fake *fakeTCCUtil) {
	origPrefix, origSuffix, origOverrides := tccPathPrefix, tccPathSuffix, mdmOverridesPath
	origVersion, origConsole, origRun := macOSMajorVersion, consoleUser, runTCCUtil
	t.Cleanup(func() {
		tccPathPrefix, tccPathSuffix, mdmOverridesPath = origPrefix, origSuffix, origOverrides
		macOSMajorVersion, consoleUser, runTCCUtil = origVersion, origConsole, origRun
	})

	dir := t.TempDir()
	copyFile(t, "testdata/test-TCC.db", filepath.Join(dir, "test-TCC.db"))
	copyFile(t, "testdata/Users/testUser1/test-TCC.db", filepath.Join(dir, "Users/testUser1/test-TCC.db"))
	out, err := exec.Command(sqlite3Path, filepath.Join(dir, "test-TCC.db"), //nolint:gosec
		`INSERT INTO access (service, client, client_type, auth_value, auth_reason, auth_version)
		 VALUES ('kTCCServiceSystemPolicyAllFiles', 'com.system.only', 0, 2, 4, 1);`).CombinedOutput()
	require.NoError(t, err, string(out))

	mdmOverridesPath = filepath.Join(dir, "MDMOverrides.plist")
	require.NoError(t, os.WriteFile(mdmOverridesPath, []byte(mdmOverridesFixture), 0o600))

	tccPathPrefix = dir
	tccPathSuffix = "/test-TCC.db"
	macOSMajorVersion = func() (int, error) { return major, nil }
	consoleUser = func() (string, error) { return console, nil }
	runTCCUtil = fake.run
}

// mdmOverridesFixture mirrors the layout of MDMOverrides.plist: client identifier -> service -> policy.
const mdmOverridesFixture = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>/opt/mdm/managed</key>
	<dict>
		<key>kTCCServiceSystemPolicyAllFiles</key>
		<dict>
			<key>Allowed</key>
			<true/>
			<key>IdentifierType</key>
			<string>path</string>
			<key>CodeRequirementData</key>
			<data>+t4MAA==</data>
		</dict>
	</dict>
</dict>
</plist>`

// wrapSQLite3 makes sqlite3 calls log their database path, and returns the log path.
func wrapSQLite3(t *testing.T) string {
	orig := sqlite3Path
	t.Cleanup(func() { sqlite3Path = orig })
	dir := t.TempDir()
	logPath := filepath.Join(dir, "sqlite3.log")
	sqlite3Path = filepath.Join(dir, "sqlite3")
	script := fmt.Sprintf("#!/bin/sh\necho \"$1\" >> %q\nexec %q \"$@\"\n", logPath, orig)
	require.NoError(t, os.WriteFile(sqlite3Path, []byte(script), 0o700)) //nolint:gosec
	return logPath
}

func readFile(t *testing.T, path string) string {
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func copyFile(t *testing.T, src, dst string) {
	b, err := os.ReadFile(src)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(dst), 0o755))
	require.NoError(t, os.WriteFile(dst, b, 0o600))
}

func TestGenerateTCCUtilFallback(t *testing.T) {
	fake := newFakeTCCUtil()
	setupTCCUtilTest(t, 27, "testUser3", fake)
	overrideCommand(t, "dscl", "testUser1 1 \ntestUser3 3\n")
	sqliteLog := wrapSQLite3(t)

	rows, err := Generate(t.Context(), table.QueryContext{})
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(readFile(t, sqliteLog), tccPathPrefix+tccPathSuffix+"\n"), "system TCC.db read once")

	byUID := make(map[string][]map[string]string)
	for _, r := range rows {
		byUID[r["uid"]] = append(byUID[r["uid"]], r)
	}
	require.Len(t, byUID["0"], 32)
	require.Len(t, byUID["1"], 31)
	// Duplicate AppleEvents client is collapsed; system and MDM-managed pairs are excluded.
	require.Len(t, byUID["3"], 5)

	byKey := make(map[string]map[string]string)
	for _, r := range byUID["3"] {
		require.Equal(t, "user", r["source"])
		byKey[r["service"]+"|"+r["client"]] = r
	}
	require.NotContains(t, byKey, "kTCCServiceSystemPolicyAllFiles|com.system.only")
	require.NotContains(t, byKey, "kTCCServiceSystemPolicyAllFiles|/opt/mdm/managed")
	require.Equal(t, "2", byKey["kTCCServiceCamera|com.google.Chrome"]["auth_value"])
	require.Equal(t, "0", byKey["kTCCServiceCamera|us.zoom.xos"]["auth_value"])
	require.Equal(t, "3", byKey["kTCCServicePhotos|com.example.photos"]["auth_value"])
	require.Equal(t, "2", byKey["kTCCServiceAppleEvents|com.googlecode.iterm2"]["auth_value"])
	require.Equal(t, "0", byKey["kTCCServiceCamera|com.google.Chrome"]["client_type"])
	require.Equal(t, "1", byKey["kTCCServiceSystemPolicyAllFiles|/opt/orbit/bin/orbit"]["client_type"])
	require.NotContains(t, byKey["kTCCServiceCamera|com.google.Chrome"], "last_modified")

	for _, c := range fake.calls {
		require.True(t, strings.HasPrefix(c, "3:testUser3:"), c)
	}

	// uid constraint excluding the console user skips tccutil entirely.
	fake.calls = nil
	rows, err = Generate(t.Context(), table.QueryContext{
		Constraints: map[string]table.ConstraintList{
			"uid": {Constraints: []table.Constraint{{Operator: table.OperatorEquals, Expression: "1"}}},
		},
	})
	require.NoError(t, err)
	require.Len(t, rows, 31)
	require.Empty(t, fake.calls)

	// Only the console user's rows: system rows aren't returned but still exclude system pairs.
	rows, err = Generate(t.Context(), table.QueryContext{
		Constraints: map[string]table.ConstraintList{
			"uid": {Constraints: []table.Constraint{{Operator: table.OperatorEquals, Expression: "3"}}},
		},
	})
	require.NoError(t, err)
	require.Len(t, rows, 5)
	for _, r := range rows {
		require.Equal(t, "user", r["source"])
		require.NotEqual(t, "com.system.only", r["client"])
	}
}

func TestGenerateTCCUtilNotUsed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		major   int
		console string
	}{
		{"before macOS 27", 26, "testUser3"},
		{"user not at console", 27, "someoneElse"},
		{"no console user", 27, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeTCCUtil()
			setupTCCUtilTest(t, tc.major, tc.console, fake)
			overrideCommand(t, "dscl", "testUser3 3\n")

			rows, err := Generate(t.Context(), table.QueryContext{})
			require.NoError(t, err)
			require.Len(t, rows, 32)
			for _, r := range rows {
				require.Equal(t, "system", r["source"])
			}
			require.Empty(t, fake.calls)
		})
	}
}

func TestGenerateTCCUtilErrorKeepsSystemRows(t *testing.T) {
	fake := newFakeTCCUtil()
	fake.err = errors.New("boom")
	setupTCCUtilTest(t, 27, "testUser3", fake)
	overrideCommand(t, "dscl", "testUser3 3\n")

	rows, err := Generate(t.Context(), table.QueryContext{})
	require.NoError(t, err)
	require.Len(t, rows, 32)
	for _, r := range rows {
		require.Equal(t, "system", r["source"])
	}
}

func TestTCCUtilList(t *testing.T) {
	fake := newFakeTCCUtil()
	setupTCCUtilTest(t, 27, "testUser3", fake)

	lines, err := tccUtilList(t.Context(), "3", "testUser3", "-s", "Microphone")
	require.NoError(t, err)
	require.Empty(t, lines)

	fake.out["list -s Bad"] = "something\n"
	fake.code = map[string]int{"list -s Bad": 64}
	_, err = tccUtilList(t.Context(), "3", "testUser3", "-s", "Bad")
	require.Error(t, err)
}

func TestAddMDMOverridePairs(t *testing.T) {
	orig := mdmOverridesPath
	t.Cleanup(func() { mdmOverridesPath = orig })
	dir := t.TempDir()

	mdmOverridesPath = filepath.Join(dir, "missing.plist")
	pairs := make(map[[2]string]struct{})
	require.NoError(t, addMDMOverridePairs(pairs))
	require.Empty(t, pairs)

	mdmOverridesPath = filepath.Join(dir, "MDMOverrides.plist")
	require.NoError(t, os.WriteFile(mdmOverridesPath, []byte(mdmOverridesFixture), 0o600))
	require.NoError(t, addMDMOverridePairs(pairs))
	require.Equal(t, map[[2]string]struct{}{{"kTCCServiceSystemPolicyAllFiles", "/opt/mdm/managed"}: {}}, pairs)

	require.NoError(t, os.WriteFile(mdmOverridesPath, []byte("not a plist"), 0o600))
	require.Error(t, addMDMOverridePairs(pairs))
}
