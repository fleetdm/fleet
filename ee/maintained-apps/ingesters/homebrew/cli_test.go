package homebrew

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/stretchr/testify/require"
)

// The fixtures keep the shape of the brew API's responses, including the
// artifacts the ingester doesn't read.
const (
	claudeCodeCaskJSON = `{
  "token": "claude-code",
  "name": ["Claude Code"],
  "url": "https://downloads.example.com/claude-code-releases/2.1.345/darwin-arm64/claude",
  "version": "2.1.345",
  "sha256": "5aa4a299fe6fc9d03003c1e98684b2f27ccb9ebf0f29fd0467e98eacd5ab737c",
  "artifacts": [
    {"binary": ["claude"], "target": "$HOMEBREW_PREFIX/bin/claude"},
    {"zap": [{"trash": ["~/.cache/claude", "~/.claude.json*"], "rmdir": "~/.claude"}]}
  ]
}`

	dotnetSDKCaskJSON = `{
  "token": "dotnet-sdk",
  "name": [".NET SDK"],
  "url": "https://builds.example.com/dotnet/Sdk/11.0.101/dotnet-sdk-11.0.101-osx-arm64.pkg",
  "version": "11.0.101",
  "sha256": "62fb0bbd124526b0cf0310ca91cf0a6654ad7bc35e21a7a94060e28a12b56ca7",
  "artifacts": [
    {"uninstall": [{"pkgutil": ["com.microsoft.dotnet.*11.0*arm64", "com.microsoft.dotnet.sharedhost*arm64"]}]},
    {"pkg": ["dotnet-sdk-11.0.101-osx-arm64.pkg"]},
    {"binary": ["/usr/local/share/dotnet/dotnet"], "target": "$HOMEBREW_PREFIX/bin/dotnet"},
    {"zap": [{"pkgutil": "com.microsoft.dotnet.*", "delete": ["/etc/paths.d/dotnet"], "trash": ["~/.dotnet"]}]}
  ]
}`

	// %s: revision, dependencies, the oldest arm64 bottle's cellar.
	ghFormulaJSONFormat = `{
  "name": "gh",
  "tap": "homebrew/core",
  "versions": {"stable": "2.107.0", "head": "HEAD", "bottle": true},
  "revision": %s,
  "dependencies": %s,
  "build_dependencies": ["go"],
  "executables": ["gh"],
  "bottle": {"stable": {"rebuild": 0, "root_url": "https://ghcr.io/v2/homebrew/core", "files": {
    "arm64_golden_gate": {"cellar": ":any_skip_relocation", "url": "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:aaaa", "sha256": "aaaa"},
    "arm64_tahoe": {"cellar": ":any_skip_relocation", "url": "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:bbbb", "sha256": "bbbb"},
    "arm64_sequoia": {"cellar": "%s", "url": "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:cccc", "sha256": "cccc"},
    "arm64_linux": {"cellar": ":any_skip_relocation", "url": "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:dddd", "sha256": "dddd"},
    "x86_64_linux": {"cellar": ":any", "url": "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:eeee", "sha256": "eeee"}
  }}}
}`
)

func ghFormulaJSON(revision, dependencies, cellar string) string {
	return fmt.Sprintf(ghFormulaJSONFormat, revision, dependencies, cellar)
}

// newCLITestIngester serves the given API paths ("cask/claude-code.json").
func newCLITestIngester(t *testing.T, responses map[string]string) *brewIngester {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := responses[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	return &brewIngester{
		baseURL:          srv.URL + "/",
		logger:           slog.New(slog.DiscardHandler),
		client:           fleethttp.NewClient(fleethttp.WithTimeout(time.Second)),
		retryInterval:    time.Millisecond,
		retryMaxAttempts: 1,
	}
}

var (
	claudeCodeInput = inputApp{
		Name:             "Claude Code",
		UniqueIdentifier: "com.fleetdm.cli.claude-code",
		Token:            "claude-code",
		InstallerFormat:  "binary",
		Slug:             "claude-code/darwin",
		Binaries:         []string{"claude"},
	}
	dotnetSDKInput = inputApp{ //nolint:gosec // G101: cask token, not a credential
		Name:               "Microsoft .NET SDK",
		UniqueIdentifier:   "com.microsoft.dotnet.dev",
		Token:              "dotnet-sdk",
		InstallerFormat:    "pkg",
		Slug:               "microsoft-dotnet-sdk/darwin",
		ReceiptID:          "com.microsoft.dotnet.dev.%",
		SideBySideVersions: true,
		OpenProcessPaths:   []string{"/usr/local/share/dotnet/dotnet"},
	}
	githubCLIInput = inputApp{
		Name:             "GitHub CLI",
		UniqueIdentifier: "com.fleetdm.cli.github-cli",
		Formula:          "gh",
		Slug:             "github-cli/darwin",
		Binaries:         []string{"gh"},
	}
)

func TestIngestCLIBinaryCask(t *testing.T) {
	i := newCLITestIngester(t, map[string]string{"cask/claude-code.json": claudeCodeCaskJSON})

	out, err := i.ingestOne(t.Context(), claudeCodeInput)
	require.NoError(t, err)

	require.Equal(t, "2.1.345", out.Version)
	require.Equal(t, "https://downloads.example.com/claude-code-releases/2.1.345/darwin-arm64/claude", out.InstallerURL)
	require.Equal(t, "SELECT 1 FROM package_receipts WHERE package_id = 'com.fleetdm.cli.claude-code';", out.Queries.Exists)
	require.Equal(t,
		"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM package_receipts WHERE package_id = 'com.fleetdm.cli.claude-code' AND version_compare(version, '2.1.345') < 0);",
		out.Queries.Patched)
	require.Equal(t, "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE path = '/usr/local/bin/claude');", out.Queries.Open)

	require.Contains(t, out.InstallScript, `stage_cli_binary "$INSTALLER_PATH" 'claude' || exit 1`)
	require.Contains(t, out.InstallScript, "install_cli_package 'com.fleetdm.cli.claude-code' '2.1.345'\n")
	require.Contains(t, out.InstallScript, `--install-location "$bin_dir"`)
	// There's no app to copy, quit or relaunch.
	require.NotContains(t, out.InstallScript, "APPDIR")
	require.NotContains(t, out.InstallScript, "quit_and_track_application")

	// Only the package the install script built is removed. The cask's zap would
	// trash the user's settings and their own install in ~/.local.
	statements := out.UninstallScript[strings.LastIndex(out.UninstallScript, "\n}\n")+3:]
	require.Equal(t, `
remove_pkg_files 'com.fleetdm.cli.claude-code'
forget_pkg 'com.fleetdm.cli.claude-code'
if pkgutil --pkg-info 'com.fleetdm.cli.claude-code' > /dev/null 2>&1; then
	echo 'com.fleetdm.cli.claude-code'" is still installed."
	exit 1
fi
`, statements)
	require.NotContains(t, out.UninstallScript, "quit_application")
}

func TestIngestCLIPkgCask(t *testing.T) {
	i := newCLITestIngester(t, map[string]string{"cask/dotnet-sdk.json": dotnetSDKCaskJSON})

	out, err := i.ingestOne(t.Context(), dotnetSDKInput)
	require.NoError(t, err)

	require.Equal(t, "11.0.101", out.Version)
	require.Equal(t, "SELECT 1 FROM package_receipts WHERE package_id LIKE 'com.microsoft.dotnet.dev.%';", out.Queries.Exists)
	// Each SDK version keeps its own receipt, so an older one next to a current one is patched.
	require.Equal(t,
		"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM package_receipts WHERE package_id LIKE 'com.microsoft.dotnet.dev.%') OR EXISTS (SELECT 1 FROM package_receipts WHERE package_id LIKE 'com.microsoft.dotnet.dev.%' AND version_compare(version, '11.0.101') >= 0);",
		out.Queries.Patched)
	require.Equal(t, "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE path = '/usr/local/share/dotnet/dotnet');", out.Queries.Open)

	require.Equal(t, `#!/bin/bash

# variables
TMPDIR=$(dirname "$(realpath "$INSTALLER_PATH")")

# install pkg files
installer -pkg "$TMPDIR/dotnet-sdk-11.0.101-osx-arm64.pkg" -target / || exit $?
`, out.InstallScript)

	require.Contains(t, out.UninstallScript, "expand_pkgid_glob_and_map 'com.microsoft.dotnet.*11.0*arm64' remove_receipt_files\n")
	// The zap's blanket pattern would remove every other .NET version too.
	require.NotContains(t, out.UninstallScript, "'com.microsoft.dotnet.*'")
	require.NotContains(t, out.UninstallScript, "quit_application")
	// Only a package the install script built gets the closing receipt check.
	require.NotContains(t, out.UninstallScript, "is still installed")

	// Without side_by_side_versions, any older receipt fails the policy.
	single := dotnetSDKInput
	single.SideBySideVersions = false
	single.ReceiptID = "com.example.tool"
	out, err = i.ingestOne(t.Context(), single)
	require.NoError(t, err)
	require.Equal(t, "SELECT 1 FROM package_receipts WHERE package_id = 'com.example.tool';", out.Queries.Exists)
	require.Equal(t,
		"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM package_receipts WHERE package_id = 'com.example.tool' AND version_compare(version, '11.0.101') < 0);",
		out.Queries.Patched)

	underscore := dotnetSDKInput
	underscore.ReceiptID = "com.example.my_tool.%"
	out, err = i.ingestOne(t.Context(), underscore)
	require.NoError(t, err)
	require.Equal(t, `SELECT 1 FROM package_receipts WHERE package_id LIKE 'com.example.my\_tool.%' ESCAPE '\';`, out.Queries.Exists)
	require.Contains(t, out.Queries.Patched, `LIKE 'com.example.my\_tool.%' ESCAPE '\' AND version_compare(version, '11.0.101') >= 0`)
	underscore.ReceiptID = "com.example.my_tool"
	underscore.SideBySideVersions = false
	out, err = i.ingestOne(t.Context(), underscore)
	require.NoError(t, err)
	require.Equal(t, "SELECT 1 FROM package_receipts WHERE package_id = 'com.example.my_tool';", out.Queries.Exists)

	multi := dotnetSDKInput
	multi.OpenProcessPaths = []string{"/usr/local/share/dotnet/dotnet", "/usr/local/share/dotnet/dnx"}
	out, err = i.ingestOne(t.Context(), multi)
	require.NoError(t, err)
	require.Equal(t,
		"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE path IN ('/usr/local/share/dotnet/dotnet', '/usr/local/share/dotnet/dnx'));",
		out.Queries.Open)
}

// TestIngestCLIPkgReceiptVersion covers a pkg whose receipt writes the build
// number differently from the cask.
func TestIngestCLIPkgReceiptVersion(t *testing.T) {
	i := newCLITestIngester(t, map[string]string{"cask/desktoppr.json": `{
  "token": "desktoppr",
  "name": ["desktoppr"],
  "url": "https://example.com/desktoppr-0.5-218.pkg",
  "version": "0.5,218",
  "sha256": "1cfb67d7023bc6bc7b1e3c8ccf5c891a1bad22876df77f3fbc77d27877cc7b9d",
  "artifacts": [
    {"uninstall": [{"pkgutil": "com.scriptingosx.desktoppr"}]},
    {"pkg": ["desktoppr-0.5-218.pkg"]},
    {"zap": []}
  ]
}`})

	out, err := i.ingestOne(t.Context(), inputApp{
		Name:             "desktoppr",
		UniqueIdentifier: "com.scriptingosx.desktoppr",
		Token:            "desktoppr",
		InstallerFormat:  "pkg",
		Slug:             "desktoppr/darwin",
		ReceiptID:        "com.scriptingosx.desktoppr",
		OpenProcessPaths: []string{"/usr/local/bin/desktoppr"},
	})
	require.NoError(t, err)
	require.Equal(t, "0.5-218", out.Version)
	require.Equal(t, "SELECT 1 FROM package_receipts WHERE package_id = 'com.scriptingosx.desktoppr';", out.Queries.Exists)
	require.Equal(t,
		"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM package_receipts WHERE package_id = 'com.scriptingosx.desktoppr' AND version_compare(version, '0.5-218') < 0);",
		out.Queries.Patched)
	require.Contains(t, out.UninstallScript, "remove_pkg_files 'com.scriptingosx.desktoppr'\nforget_pkg 'com.scriptingosx.desktoppr'\n")
}

func TestIngestCLIFormula(t *testing.T) {
	const skipsRelocation = ":any_skip_relocation"

	t.Run("bottle", func(t *testing.T) {
		i := newCLITestIngester(t, map[string]string{"formula/gh.json": ghFormulaJSON("0", "[]", skipsRelocation)})

		out, err := i.ingestOne(t.Context(), githubCLIInput)
		require.NoError(t, err)

		require.Equal(t, "2.107.0", out.Version)
		// The oldest arm64 macOS bottle runs on the most hosts.
		require.Equal(t, "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:cccc", out.InstallerURL)
		require.Equal(t, "cccc", out.SHA256)
		require.Equal(t, "SELECT 1 FROM package_receipts WHERE package_id = 'com.fleetdm.cli.github-cli';", out.Queries.Exists)
		require.Equal(t, "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE path = '/usr/local/bin/gh');", out.Queries.Open)

		require.Contains(t, out.InstallScript, `
# stage the command-line tools
PKG_ROOT="$TMPDIR/fleet-cli-root"
rm -rf "$PKG_ROOT"
mkdir -p "$PKG_ROOT" || exit 1
BOTTLE_DIR="$TMPDIR/fleet-cli-bottle"
rm -rf "$BOTTLE_DIR"
mkdir -p "$BOTTLE_DIR" || exit 1
tar -xzf "$INSTALLER_PATH" -C "$BOTTLE_DIR" 'gh/2.107.0/bin/gh' || exit 1
stage_cli_binary "$BOTTLE_DIR"/'gh/2.107.0/bin/gh' 'gh' || exit 1
# install them as a package, so macOS records the files and their version
install_cli_package 'com.fleetdm.cli.github-cli' '2.107.0'
`)

		// A formula has no zap, so the package is all there is to remove.
		statements := out.UninstallScript[strings.LastIndex(out.UninstallScript, "\n}\n")+3:]
		require.Equal(t, `
remove_pkg_files 'com.fleetdm.cli.github-cli'
forget_pkg 'com.fleetdm.cli.github-cli'
if pkgutil --pkg-info 'com.fleetdm.cli.github-cli' > /dev/null 2>&1; then
	echo 'com.fleetdm.cli.github-cli'" is still installed."
	exit 1
fi
`, statements)
	})

	t.Run("oldest bottle needs relocation", func(t *testing.T) {
		// The next macOS up has one that runs without Homebrew, so that one is used.
		i := newCLITestIngester(t, map[string]string{"formula/gh.json": ghFormulaJSON("0", "[]", ":any")})

		out, err := i.ingestOne(t.Context(), githubCLIInput)
		require.NoError(t, err)
		require.Equal(t, "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:bbbb", out.InstallerURL)
		require.Equal(t, "bbbb", out.SHA256)
	})

	t.Run("bottle with no compiled code", func(t *testing.T) {
		response := strings.ReplaceAll(ghFormulaJSON("0", "[]", skipsRelocation), `"arm64_`, `"x86_64_`)
		response = strings.Replace(response, `"x86_64_linux": {"cellar": ":any", "url": "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:eeee", "sha256": "eeee"}`,
			`"all": {"cellar": ":any_skip_relocation", "url": "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:ffff", "sha256": "ffff"}`, 1)
		i := newCLITestIngester(t, map[string]string{"formula/gh.json": response})

		out, err := i.ingestOne(t.Context(), githubCLIInput)
		require.NoError(t, err)
		require.Equal(t, "ffff", out.SHA256)
	})

	t.Run("revision", func(t *testing.T) {
		// A revision rebuilds the same version: the bottle's folder is renamed, the app's version isn't.
		i := newCLITestIngester(t, map[string]string{"formula/gh.json": ghFormulaJSON("2", "[]", skipsRelocation)})

		out, err := i.ingestOne(t.Context(), githubCLIInput)
		require.NoError(t, err)
		require.Equal(t, "2.107.0", out.Version)
		require.Contains(t, out.InstallScript, `tar -xzf "$INSTALLER_PATH" -C "$BOTTLE_DIR" 'gh/2.107.0_2/bin/gh' || exit 1`)
		require.Contains(t, out.InstallScript, "install_cli_package 'com.fleetdm.cli.github-cli' '2.107.0'\n")
	})

	errorCases := []struct {
		name     string
		response string
		input    func(inputApp) inputApp
		wantErr  string
	}{
		{
			name:     "dependencies",
			response: ghFormulaJSON("0", `["oniguruma", "pcre2"]`, skipsRelocation),
			wantErr:  "depends on oniguruma, pcre2, so its bottle doesn't run without Homebrew",
		},
		{
			name:     "every arm64 bottle needs relocation",
			response: strings.ReplaceAll(ghFormulaJSON("0", "[]", ":any"), skipsRelocation, ":any"),
			wantErr:  "arm64 bottles (arm64_sequoia, arm64_tahoe, arm64_golden_gate) need Homebrew to relocate them",
		},
		{
			name:     "formula named differently from the input",
			response: strings.Replace(ghFormulaJSON("0", "[]", skipsRelocation), `"name": "gh"`, `"name": "hub"`, 1),
			wantErr:  `brew formula name "hub" does not match input formula "gh"`,
		},
		{
			name:     "no arm64 macOS bottle",
			response: strings.ReplaceAll(ghFormulaJSON("0", "[]", skipsRelocation), `"arm64_`, `"x86_64_`),
			wantErr:  "has no arm64 macOS bottle",
		},
		{
			name:     "another tap",
			response: strings.Replace(ghFormulaJSON("0", "[]", skipsRelocation), "homebrew/core", "someone/tap", 1),
			wantErr:  `is in tap "someone/tap"`,
		},
		{
			name:     "executable the formula doesn't have",
			response: ghFormulaJSON("0", "[]", skipsRelocation),
			input:    func(in inputApp) inputApp { in.Binaries = []string{"gh", "hub"}; return in },
			wantErr:  `has no executable "hub"`,
		},
		{
			name:     "version that can't be quoted",
			response: strings.Replace(ghFormulaJSON("0", "[]", skipsRelocation), `"stable": "2.107.0"`, `"stable": "2.107.0'; rm -rf / #"`, 1),
			wantErr:  "has an unusable version",
		},
		{
			name:    "missing formula",
			wantErr: "app not found in brew API",
		},
	}
	for _, tt := range errorCases {
		t.Run(tt.name, func(t *testing.T) {
			responses := map[string]string{}
			if tt.response != "" {
				responses["formula/gh.json"] = tt.response
			}
			input := githubCLIInput
			if tt.input != nil {
				input = tt.input(input)
			}
			_, err := newCLITestIngester(t, responses).ingestOne(t.Context(), input)
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestValidateCLIInput(t *testing.T) {
	with := func(base inputApp, change func(*inputApp)) inputApp {
		change(&base)
		return base
	}

	cases := []struct {
		name    string
		input   inputApp
		wantErr string
	}{
		{name: "app bundle", input: inputApp{Token: "box-drive", UniqueIdentifier: "com.box.desktop", InstallerFormat: "pkg"}},
		{name: "bare executable", input: claudeCodeInput},
		{name: "vendor pkg", input: dotnetSDKInput},
		{name: "formula", input: githubCLIInput},
		{
			name:    "formula with a cask token",
			input:   with(githubCLIInput, func(a *inputApp) { a.Token = "gh" }),
			wantErr: "formula can't be combined with token",
		},
		{
			name:    "formula name with shell characters",
			input:   with(githubCLIInput, func(a *inputApp) { a.Formula = "gh; rm -rf /" }),
			wantErr: "isn't a formula name",
		},
		{
			name:    "formula without binaries",
			input:   with(githubCLIInput, func(a *inputApp) { a.Binaries = nil }),
			wantErr: "a formula needs binaries",
		},
		{
			name:    "formula with an installer format",
			input:   with(githubCLIInput, func(a *inputApp) { a.InstallerFormat = "zip" }),
			wantErr: "installer_format doesn't apply to a formula",
		},
		{
			name:    "formula with a local cask file",
			input:   with(githubCLIInput, func(a *inputApp) { a.CaskPath = "custom-tap/api/gh.json" }),
			wantErr: "formula can't be combined with token or cask_path",
		},
		{
			name:    "bare executable without a name",
			input:   inputApp{Token: "claude-code", UniqueIdentifier: "com.fleetdm.cli.claude-code", InstallerFormat: "binary"},
			wantErr: `installer_format "binary" needs binaries`,
		},
		{
			name:    "binaries in a disk image",
			input:   with(claudeCodeInput, func(a *inputApp) { a.InstallerFormat = "dmg" }),
			wantErr: `binaries needs installer_format "binary" or a formula`,
		},
		{
			name:    "two bare executables",
			input:   with(claudeCodeInput, func(a *inputApp) { a.Binaries = []string{"claude", "claude2"} }),
			wantErr: "a bare executable is one binary",
		},
		{
			name:    "binary with a path",
			input:   with(githubCLIInput, func(a *inputApp) { a.Binaries = []string{"../../bin/gh"} }),
			wantErr: "isn't a file name",
		},
		{
			name:    "binary with a quote",
			input:   with(githubCLIInput, func(a *inputApp) { a.Binaries = []string{"gh'x"} }),
			wantErr: "isn't a file name",
		},
		{
			name:    "duplicate binary",
			input:   with(githubCLIInput, func(a *inputApp) { a.Binaries = []string{"gh", "gh"} }),
			wantErr: `binary "gh" is listed twice`,
		},
		{
			name:    "identifier that isn't a package identifier",
			input:   with(claudeCodeInput, func(a *inputApp) { a.UniqueIdentifier = "Claude Code" }),
			wantErr: "can't be used as a package identifier",
		},
		{
			name:    "binaries with a receipt",
			input:   with(claudeCodeInput, func(a *inputApp) { a.ReceiptID = "com.example.tool" }),
			wantErr: "binaries can't be combined with receipt_id",
		},
		{
			name:    "receipt with a quote",
			input:   with(dotnetSDKInput, func(a *inputApp) { a.ReceiptID = "com.example' OR '1'='1" }),
			wantErr: "isn't a package identifier",
		},
		{
			name:    "receipt in a disk image",
			input:   with(dotnetSDKInput, func(a *inputApp) { a.InstallerFormat = "dmg" }),
			wantErr: `receipt_id needs installer_format "pkg"`,
		},
		{
			name:    "receipt without process paths",
			input:   with(dotnetSDKInput, func(a *inputApp) { a.OpenProcessPaths = nil }),
			wantErr: "receipt_id needs open_process_paths",
		},
		{
			name:    "relative process path",
			input:   with(dotnetSDKInput, func(a *inputApp) { a.OpenProcessPaths = []string{"dotnet"} }),
			wantErr: "isn't an absolute path",
		},
		{
			name:    "process path with a quote",
			input:   with(dotnetSDKInput, func(a *inputApp) { a.OpenProcessPaths = []string{"/usr/local/bin/x' OR '1'='1"} }),
			wantErr: "isn't an absolute path",
		},
		{
			name: "side by side without a receipt",
			input: inputApp{
				Token: "box-drive", UniqueIdentifier: "com.box.desktop", InstallerFormat: "pkg", SideBySideVersions: true,
			},
			wantErr: "need receipt_id",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := validateCLIInput(tt.input)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestIngestCLIRejectsAppBundle(t *testing.T) {
	// A cask that installs an app is detected through the apps table, and the scripts
	// for a receipt-detected app don't handle a bundle.
	withApp := strings.Replace(dotnetSDKCaskJSON, `{"pkg": ["dotnet-sdk-11.0.101-osx-arm64.pkg"]},`,
		`{"pkg": ["dotnet-sdk-11.0.101-osx-arm64.pkg"]}, {"app": ["Dotnet.app"]},`, 1)
	i := newCLITestIngester(t, map[string]string{"cask/dotnet-sdk.json": withApp})

	_, err := i.ingestOne(t.Context(), dotnetSDKInput)
	require.ErrorContains(t, err, "cask dotnet-sdk installs an app bundle")
}

func TestCLIUninstallScript(t *testing.T) {
	cask := &brewCask{
		Token: "example",
		Artifacts: []*brewArtifact{
			// A quit entry that names the app, not a bundle ID, has nothing to resolve to.
			{Zap: []*brewUninstall{{Quit: optjson.StringOr[[]string]{String: "Example"}}}},
		},
	}
	app := inputApp{Token: "example", UniqueIdentifier: "com.fleetdm.cli.example", InstallerFormat: "binary", Binaries: []string{"example"}}

	script := uninstallScriptForApp(app, cask)
	require.Contains(t, script, "remove_pkg_files 'com.fleetdm.cli.example'\nforget_pkg 'com.fleetdm.cli.example'\n")
	require.NotContains(t, script, "quit_application")
	// The package removal is added to a copy: the caller's cask is left as it was.
	require.Len(t, cask.Artifacts, 1)
	require.Equal(t, script, uninstallScriptForApp(app, cask))
}

// TestInstallCLIPackageRestoresLinks covers a command another package manager
// linked into /usr/local/bin: a failed install has to leave it working.
func TestInstallCLIPackageRestoresLinks(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	const writesFiles = `for f in "$PKG_ROOT"/*; do cp "$f" "$BIN_DIR/" || return 1; done`
	for _, tc := range []struct {
		name, pkgbuild, installer string
		wantCode                  int
		wantInstalled             bool
	}{
		{name: "installed", pkgbuild: ":", installer: writesFiles, wantInstalled: true},
		{name: "pkgbuild fails", pkgbuild: "return 1", installer: writesFiles, wantCode: 1},
		{name: "installer fails", pkgbuild: ":", installer: "return 3", wantCode: 3},
		{name: "installer fails after writing files", pkgbuild: ":", installer: writesFiles + "; return 3", wantCode: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			binDir, pkgRoot, cellar := filepath.Join(dir, "bin"), filepath.Join(dir, "root"), filepath.Join(dir, "cellar")
			for _, d := range []string{binDir, pkgRoot, cellar} {
				require.NoError(t, os.Mkdir(d, 0o755))
			}
			// "two" isn't linked, so there's nothing to put back for it.
			for _, name := range []string{"one", "two"} {
				require.NoError(t, os.WriteFile(filepath.Join(pkgRoot, name), []byte("fleet"), 0o644))
			}
			require.NoError(t, os.WriteFile(filepath.Join(cellar, "one"), []byte("brew"), 0o644))
			link := filepath.Join(binDir, "one")
			require.NoError(t, os.Symlink("../cellar/one", link))

			script := "TMPDIR=" + shellSingleQuote(dir) + "\nPKG_ROOT=" + shellSingleQuote(pkgRoot) + "\nBIN_DIR=" + shellSingleQuote(binDir) + `
stat() { echo 0; }
chown() { :; }
chmod() { :; }
pkgbuild() { ` + tc.pkgbuild + `; }
installer() { ` + tc.installer + `; }
` + strings.Replace(installCLIPackageFunc, `local bin_dir="`+cliBinDir+`"`, `local bin_dir="$BIN_DIR"`, 1) + `
install_cli_package com.fleetdm.cli.example 1.0
`
			require.NotContains(t, script, cliBinDir)
			cmd := exec.Command(bash, "-c", script)
			out, _ := cmd.CombinedOutput()
			require.Equal(t, tc.wantCode, cmd.ProcessState.ExitCode(), string(out))

			target, err := os.Readlink(link)
			if tc.wantInstalled {
				require.Error(t, err, "the package should replace the link")
				got, err := os.ReadFile(link)
				require.NoError(t, err)
				require.Equal(t, "fleet", string(got))
			} else {
				require.NoError(t, err, string(out))
				require.Equal(t, "../cellar/one", target)
			}
			// The file the link points to is never written to.
			got, err := os.ReadFile(filepath.Join(cellar, "one"))
			require.NoError(t, err)
			require.Equal(t, "brew", string(got))
		})
	}
}
