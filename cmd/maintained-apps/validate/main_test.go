//go:build darwin || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestListDirectoryContents(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "TestDirectoryContents-")
	require.NoError(t, err)
	defer os.RemoveAll(tmpDir)

	// directories
	err = os.Mkdir(filepath.Join(tmpDir, "app1"), 0o755)
	require.NoError(t, err)
	err = os.Mkdir(filepath.Join(tmpDir, "app2"), 0o755)
	require.NoError(t, err)

	// file
	err = os.WriteFile(filepath.Join(tmpDir, "file1.txt"), []byte("test"), 0o644)
	require.NoError(t, err)

	// symlinks
	err = os.Symlink(filepath.Join(tmpDir, "app1"), filepath.Join(tmpDir, "symlinkdir"))
	require.NoError(t, err)
	err = os.Symlink(filepath.Join(tmpDir, "file1.txt"), filepath.Join(tmpDir, "symlinkfile"))
	require.NoError(t, err)

	directoryList, err := listDirectoryContents(tmpDir)
	require.NoError(t, err)
	expectedList := map[string]struct{}{
		"app1": {},
		"app2": {},
	}
	require.Equal(t, expectedList, directoryList)
}

func TestDetectApplicationChange(t *testing.T) {
	// mock filepath.Join as it is operating system specific
	originalJoin := pathJoin
	defer func() { pathJoin = originalJoin }()
	pathJoin = func(parts ...string) string {
		return strings.Join(parts, "__")
	}

	directory := "__MadeupOS"

	testCases := []struct {
		name              string
		preList           map[string]struct{}
		postList          map[string]struct{}
		expectedPaths     []string
		expectedDirection bool
	}{
		{
			name:              "Item added, returns new item",
			preList:           map[string]struct{}{"App1": {}, "App2": {}},
			postList:          map[string]struct{}{"App1": {}, "App2": {}, "App3": {}},
			expectedPaths:     []string{"__MadeupOS__App3"},
			expectedDirection: true,
		},
		{
			name:              "Items added, returns all of them sorted",
			preList:           map[string]struct{}{"App1": {}},
			postList:          map[string]struct{}{"App1": {}, "YACReaderLibrary.app": {}, "YACReader.app": {}, "YACReaderLibraryServer": {}},
			expectedPaths:     []string{"__MadeupOS__YACReader.app", "__MadeupOS__YACReaderLibrary.app", "__MadeupOS__YACReaderLibraryServer"},
			expectedDirection: true,
		},
		{
			name:              "Items added and removed, returns added items",
			preList:           map[string]struct{}{"App1": {}, "App2": {}},
			postList:          map[string]struct{}{"App1": {}, "App3": {}},
			expectedPaths:     []string{"__MadeupOS__App3"},
			expectedDirection: true,
		},
		{
			name:              "Item removed, returns removed item",
			preList:           map[string]struct{}{"App1": {}, "App2": {}},
			postList:          map[string]struct{}{"App1": {}},
			expectedPaths:     []string{"__MadeupOS__App2"},
			expectedDirection: false,
		},
		{
			name:              "No changes, returns empty",
			preList:           map[string]struct{}{"App1": {}, "App2": {}},
			postList:          map[string]struct{}{"App1": {}, "App2": {}},
			expectedPaths:     nil,
			expectedDirection: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Map iteration order is random, so repeat to catch order-dependent results.
			for range 20 {
				paths, direction := detectApplicationChange(
					directory,
					tc.preList,
					tc.postList,
				)
				require.Equal(t, tc.expectedPaths, paths)
				require.Equal(t, tc.expectedDirection, direction)
			}
		})
	}
}

func TestValidateSqlInput(t *testing.T) {
	testCases := []struct {
		input   string
		isValid bool
	}{
		{"", true},
		{"Amazon DCV", true},
		{"/Applications/DCV Viewer.app", true},
		{"C:\\Program Files\\TeamViewer", true},
		{"com.google.Chrome", true},
		{"Qalculate!", true},
		{"Kensington Konnect™ (Keyboards)", true},
		{"Cédric Trévisan", true},
		{"Microsoft® Office", true},
		{"Konnect™'; DROP TABLE x;--", false},
		{"Konnect’", false},
		{"Konnect`", false},
		{"' OR '1'='1", false},
		{"' OR 1=1--", false},
		{"'; DROP TABLE users; --", false},
		{"'; WAITFOR DELAY '00:00:05';--", false},
		{"1; DELETE FROM table;--", false},
		{"'; INSERT INTO users(username, password) VALUES('hacker','pass');--", false},
	}
	for _, tc := range testCases {
		t.Run("Validating input `"+tc.input+"`", func(t *testing.T) {
			got := validateSqlInput(tc.input)
			if got != nil && tc.isValid {
				t.Errorf("expected `%s` to be valid input, but got error", tc.input)
			} else if got == nil && !tc.isValid {
				t.Errorf("expected validation error for `%s`, but got no error", tc.input)
			}
		})
	}
}

func TestProgramsExistsWhereClause(t *testing.T) {
	testCases := []struct {
		query string
		want  string
	}{
		{"", ""},
		{
			"SELECT 1 FROM programs WHERE name LIKE 'QGIS %' AND publisher = 'QGIS.org' AND version LIKE '3.44.%';",
			"name LIKE 'QGIS %' AND publisher = 'QGIS.org' AND version LIKE '3.44.%'",
		},
		{
			"select 1 from programs where name = 'Foo'",
			"name = 'Foo'",
		},
		{
			"SELECT 1 FROM apps WHERE bundle_identifier = 'com.example.foo';",
			"",
		},
		{
			"SELECT 1 WHERE EXISTS (SELECT 1 FROM programs WHERE name = 'Foo') OR NOT EXISTS (SELECT 1 FROM system_info WHERE cpu_type LIKE 'ARM%');",
			"",
		},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, programsExistsWhereClause(tc.query), tc.query)
	}
}

func TestAppsExistsWhereClause(t *testing.T) {
	testCases := []struct {
		query string
		want  string
	}{
		{"", ""},
		{
			"SELECT 1 FROM apps WHERE bundle_identifier = 'com.example.foo';",
			"bundle_identifier = 'com.example.foo'",
		},
		{
			"SELECT 1 FROM apps WHERE bundle_identifier = 'com.openai.chat' OR (bundle_identifier = 'com.openai.codex' AND bundle_name = 'ChatGPT');",
			"bundle_identifier = 'com.openai.chat' OR (bundle_identifier = 'com.openai.codex' AND bundle_name = 'ChatGPT')",
		},
		{
			"select 1 from apps where bundle_identifier = 'org.qgis.qgis3' and path = '/Applications/QGIS-LTR.app'",
			"bundle_identifier = 'org.qgis.qgis3' and path = '/Applications/QGIS-LTR.app'",
		},
		{
			"SELECT 1 FROM programs WHERE name = 'Foo';",
			"",
		},
		{
			"SELECT 1 WHERE EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = 'com.example.foo');",
			"",
		},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, appsExistsWhereClause(tc.query), tc.query)
	}
}

func TestPatchedQueryVersion(t *testing.T) {
	testCases := []struct {
		query string
		want  string
	}{
		{"", ""},
		{
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM programs WHERE name LIKE 'Microsoft .NET SDK 9.%' AND name LIKE '%(x64)' AND publisher = 'Microsoft Corporation' AND version_compare(version, '9.3.2026.52328') < 0);",
			"9.3.2026.52328",
		},
		{
			"SELECT 1 WHERE EXISTS (SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM programs WHERE name LIKE 'TortoiseSVN %' AND publisher = 'TortoiseSVN' AND upgrade_code = '{E1CD09D4-0DB3-4247-8BBC-16129FCB50C7}' AND version_compare(version, '1.15.29830') < 0)) OR NOT EXISTS (SELECT 1 FROM system_info WHERE cpu_type LIKE 'ARM%');",
			"1.15.29830",
		},
		{
			"SELECT 1 WHERE EXISTS (SELECT 1 FROM programs WHERE version_compare(version, '1.2.3') < 0) OR NOT EXISTS (SELECT 1 FROM os_version);",
			"",
		},
		{
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM file WHERE path = 'C:\\foo.exe' AND version_compare(file_version, '1.2.3') < 0);",
			"",
		},
		{
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = 'com.example.foo' AND version_compare(bundle_short_version, '1.2.3') < 0);",
			"",
		},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, patchedQueryVersion(tc.query), tc.query)
	}
}

func TestCheckManifestQueries(t *testing.T) {
	originalRunOsqueryi := runOsqueryi
	t.Cleanup(func() { runOsqueryi = originalRunOsqueryi })

	const query = "SELECT 1 FROM programs WHERE name = 'Foo' AND publisher = 'Foo Inc.';"

	checks := []struct {
		kind      string
		check     func(context.Context, string) error
		errNoRows error
	}{
		{kind: "exists", check: checkExistsQuery, errNoRows: errExistsQueryNoRows},
		{kind: "patched", check: checkPatchedQuery, errNoRows: errPatchedQueryNoRows},
	}
	testCases := []struct {
		name       string
		query      string
		output     string
		runErr     error
		wantErr    string // %s is the query kind
		wantNoRows bool
	}{
		{name: "one row", query: query, output: `[{"1":"1"}]`},
		{name: "several rows", query: query, output: `[{"1":"1"},{"1":"1"}]`},
		{name: "no rows", query: query, output: "[\n\n]\n", wantErr: "%s query returned no rows", wantNoRows: true},
		{name: "empty query", query: "  ", wantErr: "no %s query"},
		{name: "osqueryi fails", query: query, runErr: errors.New("exit status 1: Error: near \"FORM\": syntax error"), wantErr: "executing %s query: exit status 1"},
		{name: "unparsable output", query: query, output: "not json", wantErr: "parsing %s query output"},
	}
	for _, c := range checks {
		for _, tc := range testCases {
			t.Run(c.kind+"/"+tc.name, func(t *testing.T) {
				var gotQuery string
				runOsqueryi = func(_ context.Context, query string) ([]byte, error) {
					gotQuery = query
					return []byte(tc.output), tc.runErr
				}

				err := c.check(t.Context(), tc.query)
				if tc.wantErr == "" {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, fmt.Sprintf(tc.wantErr, c.kind))
				}
				// run accepts no exists query rows when appExists found the app
				// outside programs, but must still fail on every other error.
				require.Equal(t, tc.wantNoRows, errors.Is(err, c.errNoRows))
				if strings.TrimSpace(tc.query) == "" {
					require.Empty(t, gotQuery, "osqueryi shouldn't run without a query")
				} else {
					require.Equal(t, tc.query, gotQuery)
				}
			})
		}
	}
}

func TestFoundVersion(t *testing.T) {
	require.Equal(t, "6.7.0.3", foundVersion("6.7.0.3", "6.7.0.3"))
	require.Equal(t, "6.7.0.3 (osquery: v6.7.0.3)", foundVersion("6.7.0.3", "v6.7.0.3"))
	require.Equal(t, "2025.3.1 (osquery: 253.31033.139)", foundVersion("2025.3.1", "253.31033.139"))
}

func TestParseAuthenticodeSignature(t *testing.T) {
	sig, err := parseAuthenticodeSignature([]byte(`{"status":"Valid","status_message":"Signature verified.","signer":"CN=Société Générale, O=Société Générale, C=FR","issuer":"CN=DigiCert Trusted G4 Code Signing RSA4096 SHA384 2021 CA1, O=\"DigiCert, Inc.\", C=US","chain_status":""}` + "\r\n"))
	require.NoError(t, err)
	require.Equal(t, authenticodeSignature{
		Status:        "Valid",
		StatusMessage: "Signature verified.",
		Signer:        "CN=Société Générale, O=Société Générale, C=FR",
		Issuer:        `CN=DigiCert Trusted G4 Code Signing RSA4096 SHA384 2021 CA1, O="DigiCert, Inc.", C=US`,
	}, sig)

	sig, err = parseAuthenticodeSignature([]byte(`{"status":"NotSigned","status_message":"The file is not digitally signed.","signer":null,"issuer":null,"chain_status":""}`))
	require.NoError(t, err)
	require.Equal(t, authenticodeSignature{Status: "NotSigned", StatusMessage: "The file is not digitally signed."}, sig)

	sig, err = parseAuthenticodeSignature([]byte(`{"status":"UnknownError","status_message":"A certificate chain processed, but terminated in a root certificate which is not trusted by the trust provider","signer":"CN=Langflow","issuer":"CN=Langflow","chain_status":"UntrustedRoot"}`))
	require.NoError(t, err)
	require.Equal(t, "UntrustedRoot", sig.ChainStatus)

	for _, output := range []string{"", "Get-AuthenticodeSignature : Cannot find path", `{"status":"","signer":null}`, `{"status":null}`} {
		_, err := parseAuthenticodeSignature([]byte(output))
		require.Error(t, err, output)
	}
}

func TestAuthenticodeVerdict(t *testing.T) {
	const (
		signer = "CN=Vendor, O=Vendor, C=US"
		issuer = "CN=Some CA"
	)
	signed := func(status, chainStatus string) authenticodeSignature {
		return authenticodeSignature{Status: status, StatusMessage: "message for " + status, Signer: signer, Issuer: issuer, ChainStatus: chainStatus}
	}

	warning, err := authenticodeVerdict(signed("Valid", ""))
	require.NoError(t, err)
	require.Empty(t, warning)

	warning, err = authenticodeVerdict(authenticodeSignature{Status: "NotSigned"})
	require.NoError(t, err)
	require.Equal(t, "NotSigned", warning)

	// A signature that fails only on an untrusted root or an expired certificate
	// warns, and says which.
	selfSigned := authenticodeSignature{Status: "UnknownError", Signer: "CN=Langflow", Issuer: "CN=Langflow", ChainStatus: "UntrustedRoot"}
	warning, err = authenticodeVerdict(selfSigned)
	require.NoError(t, err)
	require.Equal(t, `UnknownError (self-signed: untrusted root), signer "CN=Langflow", issuer "CN=Langflow"`, warning)
	selfSigned.ChainStatus = "UntrustedRoot,NotTimeValid"
	warning, err = authenticodeVerdict(selfSigned)
	require.NoError(t, err)
	require.Equal(t, `UnknownError (self-signed: untrusted root; expired certificate, no timestamp), signer "CN=Langflow", issuer "CN=Langflow"`, warning)
	selfSigned.ChainStatus = "NotTimeValid"
	warning, err = authenticodeVerdict(selfSigned)
	require.NoError(t, err)
	require.Equal(t, `UnknownError (expired certificate, no timestamp), signer "CN=Langflow", issuer "CN=Langflow"`, warning)

	for chainStatus, reason := range map[string]string{
		"UntrustedRoot":                 "untrusted root",
		"NotTimeValid":                  "expired certificate, no timestamp",
		"UntrustedRoot,NotTimeValid":    "untrusted root; expired certificate, no timestamp",
		"NotTimeValid, UntrustedRoot":   "untrusted root; expired certificate, no timestamp",
		"NotTimeValid,NotTimeValid":     "expired certificate, no timestamp",
		" UntrustedRoot , NotTimeValid": "untrusted root; expired certificate, no timestamp",
	} {
		warning, err := authenticodeVerdict(signed("UnknownError", chainStatus))
		require.NoError(t, err, chainStatus)
		require.Equal(t, fmt.Sprintf("UnknownError (%s), signer %q, issuer %q", reason, signer, issuer), warning, chainStatus)
	}

	// Any other chain problem fails, and so does an UnknownError whose chain
	// shows no problem, such as a revoked certificate with an otherwise valid
	// chain (the chain skips revocation).
	for _, chainStatus := range []string{"UntrustedRoot,Revoked", "Revoked", "NotSignatureValid", "PartialChain", "NotTimeValid,RevocationStatusUnknown", "UntrustedRoot,", "UntrustedRoot,,NotTimeValid", "NoError", "untrustedroot"} {
		warning, err := authenticodeVerdict(signed("UnknownError", chainStatus))
		require.Empty(t, warning, chainStatus)
		require.EqualError(t, err, fmt.Sprintf(`installer's Authenticode signature is UnknownError, signer %q, issuer %q: message for UnknownError (certificate chain: %s)`, signer, issuer, chainStatus))
	}
	warning, err = authenticodeVerdict(signed("UnknownError", ""))
	require.Empty(t, warning)
	require.EqualError(t, err, fmt.Sprintf(`installer's Authenticode signature is UnknownError, signer %q, issuer %q: message for UnknownError`, signer, issuer))

	// The chain is only consulted for UnknownError.
	for _, status := range []string{"HashMismatch", "NotTrusted", "Incompatible", "NotSupportedFileFormat", "SomeFutureStatus"} {
		warning, err := authenticodeVerdict(signed(status, "UntrustedRoot"))
		require.Empty(t, warning, status)
		require.EqualError(t, err, fmt.Sprintf(`installer's Authenticode signature is %s, signer %q, issuer %q: message for %s (certificate chain: UntrustedRoot)`, status, signer, issuer, status))
	}

	_, err = authenticodeVerdict(authenticodeSignature{Status: "UnknownError", StatusMessage: "A certificate chain could not be built to a trusted root authority."})
	require.EqualError(t, err, "installer's Authenticode signature is UnknownError: A certificate chain could not be built to a trusted root authority.")
}
