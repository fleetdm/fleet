//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/server/fleet"
	queries "github.com/fleetdm/fleet/v4/server/service/osquery_utils"
	"golang.org/x/sys/windows/registry"
)

var preInstalled = []string{
	// The runner image installs Edge from the same enterprise MSI the FMA ships.
	// When both are the same version, msiexec /i runs in maintenance mode and
	// fails with 1603, so remove the image's copy first.
	"microsoft-edge/windows",
}

// After an install that needs a restart (e.g. one that replaced the in-use
// VC++ runtime), Burn writes a volatile "<bundle key>.RebootRequired" key and
// refuses to touch that bundle again (exit 3010, nothing changed) until the
// restart clears it. The runner can't restart before the uninstall check, so
// clear the markers in its place.
func postApplicationInstall(ctx context.Context, appLogger *slog.Logger, _ []string) error {
	for _, uninstallKey := range []string{
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`,
		`SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`,
	} {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, uninstallKey, registry.ENUMERATE_SUB_KEYS)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("opening %s: %w", uninstallKey, err)
		}
		names, err := k.ReadSubKeyNames(-1)
		k.Close()
		if err != nil {
			return fmt.Errorf("listing %s: %w", uninstallKey, err)
		}
		for _, name := range names {
			if !strings.HasSuffix(name, ".RebootRequired") {
				continue
			}
			if err := registry.DeleteKey(registry.LOCAL_MACHINE, uninstallKey+`\`+name); err != nil {
				return fmt.Errorf("deleting Burn restart marker %s: %w", name, err)
			}
			appLogger.InfoContext(ctx, fmt.Sprintf("Cleared Burn restart marker %s to stand in for a restart", name))
		}
	}
	return nil
}

func assessGatekeeper(_ context.Context, _ *slog.Logger, _, _ string) error {
	return nil
}

// getAuthenticodeSignatureCommand prints the signature of the file at
// $env:FMA_INSTALLER_PATH as JSON. For UnknownError, it adds the signer chain's
// status flags to tell an untrusted root or an expired certificate from other
// failures. The chain skips revocation so a CRL outage can't flip the verdict;
// a revoked certificate whose chain is otherwise valid still fails, because its
// chain status is then empty.
// Non-ASCII is escaped so the console's code page doesn't mangle a signer.
const getAuthenticodeSignatureCommand = `$ErrorActionPreference = 'Stop'
$s = Get-AuthenticodeSignature -LiteralPath $env:FMA_INSTALLER_PATH
$chainStatus = ''
if ($s.Status -eq 'UnknownError' -and $s.SignerCertificate) {
	$chain = New-Object System.Security.Cryptography.X509Certificates.X509Chain
	$chain.ChainPolicy.RevocationMode = 'NoCheck'
	[void]$chain.Build($s.SignerCertificate)
	$chainStatus = ($chain.ChainStatus | ForEach-Object { [string]$_.Status }) -join ','
}
$json = [pscustomobject]@{
	status         = [string]$s.Status
	status_message = $s.StatusMessage
	signer         = $s.SignerCertificate.Subject
	issuer         = $s.SignerCertificate.Issuer
	chain_status   = $chainStatus
} | ConvertTo-Json -Compress
[regex]::Replace($json, '[^\x00-\x7f]', { '\u{0:x4}' -f [int][char]$args[0].Value })`

// Hashing a multi-GB installer takes a while on a runner.
const authenticodeTimeout = 2 * time.Minute

// verifyInstallerSignature checks the downloaded installer's Authenticode
// signature. It runs on the runner because Windows has Microsoft's code signing
// roots, such as Azure Trusted Signing's, which the CA bundles osslsigncode uses
// elsewhere don't. It returns true when the app only gets a warning.
func verifyInstallerSignature(ctx context.Context, appLogger *slog.Logger, installerPath string) (bool, error) {
	if strings.EqualFold(filepath.Ext(installerPath), ".zip") {
		appLogger.InfoContext(ctx, "Skipping the Authenticode check: a zip archive isn't signed, and the install script picks the installer inside it")
		return false, nil
	}

	execTimeout, cancel := context.WithTimeout(ctx, authenticodeTimeout)
	defer cancel()
	cmd := exec.CommandContext(execTimeout, "powershell", "-NoProfile", "-NonInteractive", "-Command", getAuthenticodeSignatureCommand)
	// Passed in the environment so the path is never parsed as PowerShell.
	cmd.Env = append(os.Environ(), "FMA_INSTALLER_PATH="+installerPath)
	output, err := cmd.Output()
	if err != nil {
		if ctxErr := execTimeout.Err(); ctxErr != nil {
			err = fmt.Errorf("no result after %s: %w", authenticodeTimeout, ctxErr)
		} else if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && len(exitErr.Stderr) > 0 {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return false, fmt.Errorf("checking the installer's Authenticode signature: %w", err)
	}

	sig, err := parseAuthenticodeSignature(output)
	if err != nil {
		return false, err
	}
	warning, err := authenticodeVerdict(sig)
	switch {
	case err != nil:
		return false, err
	case warning != "":
		appLogger.WarnContext(ctx, "Installer Authenticode signature: "+warning)
		return true, nil
	}
	appLogger.InfoContext(ctx, "Installer Authenticode signature: "+sig.String())
	return false, nil
}

// normalizeVersion normalizes version strings for comparison
// Handles cases like "11.2.1495.0" vs "11.2.1495" by padding with zeros
func normalizeVersion(version string) string {
	parts := strings.Split(version, ".")
	// Ensure we have at least 4 parts (Major.Minor.Build.Revision)
	for len(parts) < 4 {
		parts = append(parts, "0")
	}
	// Trim to 4 parts max
	if len(parts) > 4 {
		parts = parts[:4]
	}
	return strings.Join(parts, ".")
}

const patchedQueryFixHint = "Compare the Found app lines above with the version. The patched query compares osquery's raw version, shown as \"osquery:\" when ingestion rewrites it. A DisplayVersion that's a shorter form of the version, or in another format, needs an enricher in ee/maintained-apps/ingesters/winget/external_refs, or use_display_version_for_patch if the winget manifest has a DisplayVersion. Another programs entry at an older version that the patched query also matches (a leftover from an earlier major, a bundled component) needs the query narrowed."

// appExists reports whether the app is installed at the expected version. It
// logs every programs row it finds, so a failing patched query can be traced to
// the entry that fails it. When it's only found somewhere the manifest's exists
// query doesn't read, the second value says why the exists query can't be
// checked on this runner.
func appExists(ctx context.Context, logger *slog.Logger, appName, uniqueIdentifier, appVersion, patchedQuery, appPath, existsQuery string) (bool, string, error) {
	patchVersion := patchedQueryVersion(patchedQuery)
	execTimeout, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if err := validateSqlInput(appName); err != nil {
		return false, "", fmt.Errorf("Invalid character found in appName: '%w'. Not executing query...", err)
	}
	if err := validateSqlInput(appPath); err != nil {
		return false, "", fmt.Errorf("Invalid character found in appPath: '%w'. Not executing query...", err)
	}

	logger.InfoContext(ctx, fmt.Sprintf("Looking for app: %s, version: %s", appName, appVersion))
	query := `
		SELECT name, install_location, version, publisher
		FROM programs
		WHERE
		LOWER(name) LIKE LOWER('%` + appName + `%')
	`
	// The catalog name can differ from the registry DisplayName (e.g. catalog
	// "Amazon Corretto 25" vs DisplayName "Amazon Corretto (x64)"). The
	// unique_identifier is the value that should match programs.name, so search
	// on it as well.
	if uniqueIdentifier != "" && uniqueIdentifier != appName {
		if err := validateSqlInput(uniqueIdentifier); err != nil {
			return false, "", fmt.Errorf("Invalid character found in uniqueIdentifier: '%w'. Not executing query...", err)
		}
		query += `	OR LOWER(name) LIKE LOWER('%` + uniqueIdentifier + `%')`
	}
	if appPath != "" {
		query += fmt.Sprintf(" OR install_location LIKE '%%%s%%'", appPath)
	}
	// Some DisplayNames contain neither the catalog name nor the
	// unique_identifier (e.g. QGIS LTR installs as "QGIS 3.44.14 'Solothurn'"),
	// so also match the manifest's exists query, which is how Fleet detects the
	// app. It comes from the manifest, so it isn't run through validateSqlInput.
	if clause := programsExistsWhereClause(existsQuery); clause != "" {
		query += ` OR (` + clause + `)`
	}
	cmd := exec.CommandContext(execTimeout, "osqueryi", "--json", query)
	output, err := cmd.CombinedOutput()
	if err != nil {
		logger.ErrorContext(ctx, fmt.Sprintf("osquery output: %s", string(output)))
		return false, "", fmt.Errorf("executing osquery command: %w", err)
	}

	type AppResult struct {
		Name            string `json:"name"`
		InstallLocation string `json:"install_location"`
		Version         string `json:"version"`
		Publisher       string `json:"publisher"`
	}
	var results []AppResult
	if err := json.Unmarshal(output, &results); err != nil {
		logger.ErrorContext(ctx, fmt.Sprintf("osquery output: %s", string(output)))
		return false, "", fmt.Errorf("parsing osquery JSON output: %w", err)
	}

	// An ARM64 build gets the same per-app exceptions as its x64 sibling.
	catalogName := strings.TrimSuffix(appName, " (ARM64)")

	found := false
	if len(results) > 0 {
		for _, result := range results {
			rawVersion := result.Version
			// Vendor is populated so name/version sanitizers that key off the
			// publisher (e.g. JetBrains build-number normalization in
			// MutateSoftwareOnIngestion) behave as they do in production.
			software := &fleet.Software{
				Name:    result.Name,
				Version: result.Version,
				Source:  "programs",
				Vendor:  result.Publisher,
			}
			queries.MutateSoftwareOnIngestion(ctx, software, logger)
			result.Version = software.Version
			result.Name = software.Name

			logger.InfoContext(ctx, fmt.Sprintf("Found app: '%s' at %s, Version: %s", result.Name, result.InstallLocation, foundVersion(result.Version, rawVersion)))

			// Sublime Text's Inno Setup installer may not write version to registry properly
			// If app is found but version is empty, check if it's Sublime Text and skip version check
			if catalogName == "Sublime Text" && result.Version == "" {
				logger.InfoContext(ctx, "Sublime Text detected with empty version - skipping version check (installer may not write version to registry)")
				found = true
				continue
			}

			// Check exact match first
			if result.Version == appVersion {
				found = true
				continue
			}
			// Check if found version starts with expected version (handles suffixes like ".0")
			// This handles cases where the app version is "3.5.4.0" but expected is "3.5.4"
			if strings.HasPrefix(result.Version, appVersion+".") {
				found = true
				continue
			}
			// Some installers register a DisplayVersion in a different format
			// from the package version (.NET SDK 9.0.320 registers 9.3.2026.52328).
			// The patch policy compares against that DisplayVersion, so accept it.
			if patchVersion != "" && result.Version == patchVersion {
				found = true
				continue
			}
			// A shorter version ("6.4" for "6.4.0") is not a match: version_compare
			// sorts it lower, so the patch policy would fail on up-to-date hosts.
			if strings.HasPrefix(appVersion, result.Version+".") {
				logger.ErrorContext(ctx, fmt.Sprintf("osquery reports version '%s', a shorter form of '%s', so the patch policy would fail on hosts that have this version. Shorten the version with an enricher in ee/maintained-apps/ingesters/winget/external_refs, or set use_display_version_for_patch if the winget manifest has a DisplayVersion.", result.Version, appVersion))
			}

			// Google Chrome auto-updates immediately after installation, so the
			// installed version may be newer than the installer version. If
			// version didn't match above, fall back to existence-only check.
			if catalogName == "Google Chrome" {
				logger.InfoContext(ctx, "Google Chrome detected - version mismatch but app is installed, skipping version check due to auto-update behavior")
				found = true
				continue
			}
			// Microsoft Office is a Click-to-Run product: the bootstrap setup.exe
			// always pulls the latest channel build from Microsoft's CDN, so the
			// installed version will typically be newer than the manifest version.
			// Only exempt genuine Office products (e.g. "Microsoft 365 Apps for
			// enterprise" or the older "Microsoft Office 365 ProPlus") — the broad
			// LIKE '%Microsoft Office%' search query also matches unrelated
			// Office-branded dependencies like "Open XML SDK 2.5 for Microsoft
			// Office" that must not prevent the post-uninstall check from reporting
			// the app as removed. The "Microsoft 365 Apps" prefix is used (not bare
			// "Microsoft 365") so Store apps such as "Microsoft 365 Copilot" aren't
			// treated as the Office suite. The publisher guard mirrors the
			// manifest's exists/patched queries (publisher = 'Microsoft
			// Corporation'), so a third-party app that happens to match a name
			// prefix can't bypass the version check.
			if catalogName == "Microsoft Office" &&
				result.Publisher == "Microsoft Corporation" &&
				(strings.HasPrefix(result.Name, "Microsoft 365 Apps") ||
					strings.HasPrefix(result.Name, "Microsoft Office")) {
				logger.InfoContext(ctx, "Microsoft Office detected - version mismatch but app is installed, skipping version check due to Click-to-Run always installing the latest build")
				found = true
				continue
			}
			// The Microsoft 365 Copilot installer is a bootstrapper that provisions the
			// latest published MSIX, which is usually newer than the winget manifest.
			if catalogName == "Microsoft 365 Copilot" &&
				result.Name == "Microsoft 365 Copilot" &&
				result.Publisher == "Microsoft Corporation" &&
				strings.Contains(result.InstallLocation, `\WindowsApps\Microsoft.MicrosoftOfficeHub_`) {
				logger.InfoContext(ctx, "Microsoft 365 Copilot detected - version mismatch but app is installed, skipping version check because the bootstrapper installs the latest build")
				found = true
				continue
			}
		}
	}

	if found {
		return true, "", nil
	}

	// For AppX packages, check if the package is provisioned
	// Provisioned packages don't show up in the programs table until a user logs in
	// Since unique_identifier should match DisplayName, use it for exact match
	if uniqueIdentifier == "" {
		return false, "", nil
	}

	// Search by DisplayName using exact match (unique_identifier should match DisplayName)
	provisionedQuery := fmt.Sprintf(`Get-AppxProvisionedPackage -Online | Where-Object { $_.DisplayName -eq '%s' } | Select-Object -First 1 | ConvertTo-Json -Depth 5`, uniqueIdentifier)
	cmd = exec.CommandContext(execTimeout, "powershell", "-NoProfile", "-NonInteractive", "-Command", provisionedQuery)
	output, err = cmd.CombinedOutput()
	if err != nil {
		return false, "", nil
	}

	if len(output) > 0 {
		outputStr := strings.TrimSpace(string(output))
		// Handle case where PowerShell returns an empty array []
		if outputStr == "[]" || outputStr == "null" {
			return false, "", nil
		}

		var provisioned struct {
			DisplayName string `json:"DisplayName"`
			PackageName string `json:"PackageName"`
			Version     string `json:"Version"` // Version is a string like "11.2.1495.0"
		}
		if err := json.Unmarshal([]byte(outputStr), &provisioned); err != nil {
			return false, "", nil
		}

		if provisioned.DisplayName != "" || provisioned.PackageName != "" {
			provisionedVersion := provisioned.Version
			logger.InfoContext(ctx, fmt.Sprintf("Found provisioned AppX package: '%s', Version: %s", provisioned.DisplayName, provisionedVersion))

			// Normalize both versions for comparison
			normalizedProvisioned := normalizeVersion(provisionedVersion)
			normalizedExpected := normalizeVersion(appVersion)

			// Check if version matches (exact or prefix match)
			if normalizedProvisioned == normalizedExpected ||
				strings.HasPrefix(normalizedProvisioned, normalizedExpected+".") ||
				strings.HasPrefix(normalizedExpected, normalizedProvisioned+".") ||
				provisionedVersion == appVersion ||
				strings.HasPrefix(provisionedVersion, appVersion+".") ||
				strings.HasPrefix(appVersion, provisionedVersion+".") {
				return true, "found only as a provisioned AppX package, which isn't in programs until a user signs in", nil
			}
		}
	}

	// OpenAI Codex CLI is a portable zip: it does not register in programs. Detect the binary via osquery file + PE version.
	if uniqueIdentifier == "Codex CLI" {
		ok, err := codexCLIExistsFromFile(execTimeout, logger, appVersion, appPath)
		if err != nil {
			return false, "", err
		}
		if ok {
			return true, "found only as a portable binary, which isn't in programs", nil
		}
	}

	return false, "", nil
}

func codexCLIExistsFromFile(ctx context.Context, logger *slog.Logger, appVersion, appPath string) (bool, error) {
	candidates := make([]string, 0, 3)
	if appPath != "" {
		candidates = append(candidates, filepath.Join(appPath, "codex.exe"))
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		candidates = append(candidates, filepath.Join(pf, "Codex CLI", "codex.exe"))
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		candidates = append(candidates, filepath.Join(la, "Programs", "Codex CLI", "codex.exe"))
	}

	seen := make(map[string]struct{})
	for _, exePath := range candidates {
		if _, dup := seen[exePath]; dup {
			continue
		}
		seen[exePath] = struct{}{}

		if err := validateSqlInput(exePath); err != nil {
			continue
		}

		escaped := strings.ReplaceAll(exePath, "'", "''")
		query := `SELECT file_version FROM file WHERE path = '` + escaped + `'`
		cmd := exec.CommandContext(ctx, "osqueryi", "--json", query)
		output, err := cmd.CombinedOutput()
		if err != nil {
			logger.ErrorContext(ctx, fmt.Sprintf("osquery output: %s", string(output)))
			return false, fmt.Errorf("executing osquery file lookup: %w", err)
		}

		type fileResult struct {
			FileVersion string `json:"file_version"`
		}
		var results []fileResult
		if err := json.Unmarshal(output, &results); err != nil {
			logger.ErrorContext(ctx, fmt.Sprintf("osquery output: %s", string(output)))
			return false, fmt.Errorf("parsing osquery JSON output: %w", err)
		}
		if len(results) == 0 || results[0].FileVersion == "" {
			continue
		}

		fileVer := results[0].FileVersion
		logger.InfoContext(ctx, fmt.Sprintf("Found Codex CLI binary at %s, file version: %s", exePath, fileVer))

		if fileVer == appVersion ||
			strings.HasPrefix(fileVer, appVersion+".") ||
			strings.HasPrefix(appVersion, fileVer+".") {
			return true, nil
		}
	}

	return false, nil
}

func executeScript(cfg *Config, scriptContents string) (string, error) {
	scriptExtension := ".ps1"
	scriptPath := filepath.Join(cfg.tmpDir, "script"+scriptExtension)
	if err := os.WriteFile(scriptPath, []byte(scriptContents), constant.DefaultFileMode); err != nil {
		return "", fmt.Errorf("writing script: %w", err)
	}

	// Some installers (e.g. Visual Studio bootstrappers like vs_SSMS.exe)
	// download a large payload at install time and legitimately take longer
	// than a few minutes. Production allows up to 1 hour
	// (pkgscripts.MaxHostSoftwareInstallExecutionTime); 10 minutes is a
	// reasonable validator cap that covers large-payload installers without
	// letting a hung script run indefinitely.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	// Use custom execution with non-interactive flags for Windows
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath)
	cmd.WaitDelay = 1 * time.Minute
	cmd.Env = cfg.env
	cmd.Dir = filepath.Dir(scriptPath)

	output, err := cmd.CombinedOutput()

	exitCode := -1

	// Only set exitCode if process completed and context wasn't cancelled
	if cmd.ProcessState != nil {
		// see orbit/pkg/scripts/exec_windows.go
		// https://en.wikipedia.org/wiki/Exit_status#Windows
		exitCode = int(int32(cmd.ProcessState.ExitCode())) // nolint:gosec
	}

	result := fmt.Sprintf(`
--------------------
%s
--------------------`, string(output))

	if err != nil {
		return result, err
	}
	if exitCode != 0 {
		return result, fmt.Errorf("script execution failed with exit code %d: %s", exitCode, string(output))
	}
	return result, nil
}
