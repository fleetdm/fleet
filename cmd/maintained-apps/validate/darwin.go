//go:build darwin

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
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/orbit/pkg/scripts"
	pkgscripts "github.com/fleetdm/fleet/v4/pkg/scripts"
	"github.com/fleetdm/fleet/v4/server/fleet"
	queries "github.com/fleetdm/fleet/v4/server/service/osquery_utils"
)

var preInstalled = []string{
	"firefox/darwin",
}

// Every new entry is registered, not only the app's own: osquery's apps table
// lists only bundles LaunchServices knows, and a bundle copied into place isn't
// registered right away. When a cask installs several apps (YACReader.app and
// YACReaderLibrary.app), the one the exists query looks for can be any of them.
func postApplicationInstall(ctx context.Context, appLogger *slog.Logger, appPaths []string) error {
	var errs []error
	for _, appPath := range appPaths {
		appLogger.InfoContext(ctx, fmt.Sprintf("Forcing LaunchServices refresh for: '%s'", appPath))
		if err := forceLaunchServicesRefresh(appPath); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", appPath, err))
			continue
		}

		removed, err := removeAppQuarantine(appPath)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", appPath, err))
			continue
		}
		if removed {
			appLogger.InfoContext(ctx, fmt.Sprintf("Removed quarantine attribute from: '%s'", appPath))
		}
	}
	return errors.Join(errs...)
}

// Installers are downloaded with Go's HTTP client, which doesn't set
// com.apple.quarantine, so there is usually nothing to remove. spctl --add is
// not used: macOS 15+ no longer supports rule database changes (exit 4).
func removeAppQuarantine(appPath string) (bool, error) {
	// Search the whole tree: in a folder install, the bundles inside can be
	// quarantined when the folder isn't.
	output, _ := exec.Command("find", appPath, "-xattrname", "com.apple.quarantine", "-print", "-quit").Output()
	if strings.TrimSpace(string(output)) == "" {
		return false, nil
	}

	cmd := exec.Command("sudo", "xattr", "-r", "-d", "com.apple.quarantine", appPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		return false, fmt.Errorf("removing quarantine attribute: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return true, nil
}

// assessGatekeeper returns an error when Gatekeeper would refuse to launch the
// installed app, e.g. it's unsigned, unnotarized, or its signature is broken.
// It assesses the bundles the exists query matches, falling back to the bundle
// identifier for other query shapes. The bundle identifier alone can miss: the
// generator never updates it in apps.json, and ChatGPT's exists query also
// matches com.openai.codex. The new /Applications entry can't be used: it can
// be a companion app, or missing when the app installs elsewhere.
func assessGatekeeper(ctx context.Context, appLogger *slog.Logger, bundleIdentifier, existsQuery string) error {
	// Gatekeeper assesses app bundles. spctl rejects a bare executable as "not an
	// app" whatever its signature, and one that Fleet installs isn't quarantined.
	if receiptsExistsWhereClause(existsQuery) != "" {
		appLogger.InfoContext(ctx, "Skipping the Gatekeeper assessment: the app is detected by package receipt and has no app bundle")
		return nil
	}

	// The WHERE clause comes from the manifest, so it isn't run through
	// validateSqlInput.
	var query string
	if clause := appsExistsWhereClause(existsQuery); clause != "" {
		query = "SELECT path FROM apps WHERE " + clause + ";"
	} else {
		if err := validateSqlInput(bundleIdentifier); err != nil {
			return fmt.Errorf("Invalid character found in bundle identifier: '%w'. Not assessing Gatekeeper...", err)
		}
		query = fmt.Sprintf("SELECT path FROM apps WHERE bundle_identifier = '%s';", bundleIdentifier)
	}

	// An app's own updater can replace the bundle right after install (OneDrive's
	// StandaloneUpdater when the cask lags Microsoft's channel), so a bundle that
	// vanished or is half-written is looked up and assessed again instead of
	// failing the app. Until the new bundle is registered, the lookup can also
	// come back empty.
	var err error
	vanished := false
	for attempt := 1; ; attempt++ {
		vanished, err = assessGatekeeperOnce(ctx, appLogger, query, vanished)
		if !vanished || attempt == gatekeeperAttempts {
			return err
		}
		appLogger.InfoContext(ctx, fmt.Sprintf("App bundle was replaced during the Gatekeeper assessment, retrying: %v", err))
		time.Sleep(gatekeeperRetryDelay)
	}
}

var (
	gatekeeperAttempts   = 6
	gatekeeperRetryDelay = 15 * time.Second
	runSpctl             = func(ctx context.Context, path string) ([]byte, error) {
		return exec.CommandContext(ctx, "spctl", "--assess", "--type", "execute", "-v", path).CombinedOutput()
	}
	// spctl's messages for a bundle that was removed, or whose executable isn't
	// written yet.
	bundleReplacedMessages = []string{"No such file or directory", "cannot find code object on disk"}
)

func assessGatekeeperOnce(ctx context.Context, appLogger *slog.Logger, query string, replacing bool) (vanished bool, err error) {
	execTimeout, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	output, err := runOsqueryi(execTimeout, query)
	if err != nil {
		return false, fmt.Errorf("finding app bundles for Gatekeeper assessment: %w", err)
	}
	var bundles []struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(output, &bundles); err != nil {
		return false, fmt.Errorf("parsing app bundles %q: %w", output, err)
	}
	if len(bundles) == 0 {
		return replacing, fmt.Errorf("Gatekeeper assessment found no app: %s", query)
	}

	paths := make([]string, 0, len(bundles))
	for _, bundle := range bundles {
		paths = append(paths, bundle.Path)
	}
	var rejected []string
	for _, path := range paths {
		// A helper that shares the app's bundle identifier (Syncovery's
		// Contents/MacOS/BackgroundScheduler.app) is covered by the app's own seal
		// and never launched through Gatekeeper.
		if slices.ContainsFunc(paths, func(outer string) bool {
			return strings.HasPrefix(path, strings.TrimSuffix(outer, "/")+"/")
		}) {
			continue
		}
		output, err := runSpctl(ctx, path)
		status := strings.ReplaceAll(strings.TrimSpace(string(output)), "\n", ", ")
		if err != nil {
			if slices.ContainsFunc(bundleReplacedMessages, func(msg string) bool { return strings.Contains(status, msg) }) {
				vanished = true
			}
			rejected = append(rejected, fmt.Sprintf("%s (%v)", status, err))
			continue
		}
		appLogger.InfoContext(ctx, fmt.Sprintf("Gatekeeper assessment: %s", status))
	}
	if len(rejected) > 0 {
		return vanished, fmt.Errorf("Gatekeeper rejected: %s", strings.Join(rejected, "; "))
	}
	return false, nil
}

func forceLaunchServicesRefresh(appPath string) error {
	args := []string{"-f", appPath}
	// A folder install (KiCad's /Applications/KiCad, which holds KiCad.app and
	// its siblings) isn't a bundle, and lsregister -f on one fails with
	// kLSNotAnApplicationErr. -R registers the bundles underneath it instead.
	if !isAppBundle(appPath) {
		args = append(args, "-R")
	}
	cmd := exec.Command("/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister", args...)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("forcing LaunchServices refresh: %w", err)
	}
	time.Sleep(2 * time.Second)
	return nil
}

func isAppBundle(path string) bool {
	_, err := os.Stat(filepath.Join(path, "Contents", "Info.plist"))
	return err == nil
}

// normalizeVersion removes common suffixes from version strings
func normalizeVersion(v string) string {
	suffixes := []string{"-latest", "-beta", "-alpha", "-rc", "-pre"}
	normalized := v
	for _, suffix := range suffixes {
		normalized = strings.TrimSuffix(normalized, suffix)
	}
	return normalized
}

// checkVersionMatch checks if the expected version matches any of the found versions
// using various matching strategies: exact match, normalization, concatenation, and prefix matching
func checkVersionMatch(expectedVersion, foundVersion, foundBundledVersion string) bool {
	// Check exact matches first (no normalization needed)
	if expectedVersion == foundVersion || expectedVersion == foundBundledVersion {
		return true
	}

	// Only normalize if exact match failed (lazy normalization)
	normalizedExpected := normalizeVersion(expectedVersion)
	normalizedFound := normalizeVersion(foundVersion)
	normalizedBundled := normalizeVersion(foundBundledVersion)

	// Check normalized exact matches
	if normalizedExpected == normalizedFound || normalizedExpected == normalizedBundled {
		return true
	}

	// Check if expected version is a concatenation of short version + bundled version
	// This handles cases like "1.4.230579" = "1.4.2" + "30579" or "1.4.2.30579" = "1.4.2" + "." + "30579"
	// Only check concatenation if the expected version is longer than the short version alone,
	// which indicates it might be a concatenation (avoids false positives)
	if foundVersion != "" && foundBundledVersion != "" && len(expectedVersion) > len(foundVersion) {
		// Try direct concatenation (no separator)
		concatenated := foundVersion + foundBundledVersion
		if expectedVersion == concatenated {
			return true
		}
		// Check normalized concatenation
		normalizedConcatenated := normalizedFound + normalizedBundled
		if normalizedExpected == normalizedConcatenated {
			return true
		}
		// Try concatenation with dot separator
		concatenatedWithDot := foundVersion + "." + foundBundledVersion
		if expectedVersion == concatenatedWithDot {
			return true
		}
		normalizedConcatenatedWithDot := normalizedFound + "." + normalizedBundled
		if normalizedExpected == normalizedConcatenatedWithDot {
			return true
		}
	}

	// Check if found version starts with expected version (handles suffixes like ".CE")
	// This handles cases where the app version is "8.0.44.CE" but expected is "8.0.44"
	if strings.HasPrefix(foundVersion, expectedVersion+".") ||
		strings.HasPrefix(foundBundledVersion, expectedVersion+".") {
		return true
	}
	if strings.HasPrefix(normalizedFound, normalizedExpected+".") ||
		strings.HasPrefix(normalizedBundled, normalizedExpected+".") {
		return true
	}

	// Check if expected version starts with found version (handles cases where osquery reports shorter version)
	// This handles cases where expected is "2025.2.1.8" but osquery reports "2025.2". The
	// validator's patched query check fails it unless the query compares another column.
	if strings.HasPrefix(expectedVersion, foundVersion+".") {
		return true
	}
	if strings.HasPrefix(normalizedExpected, normalizedFound+".") {
		return true
	}
	// Also check bundled version for prefix matches
	if strings.HasPrefix(expectedVersion, foundBundledVersion+".") {
		return true
	}
	if strings.HasPrefix(normalizedExpected, normalizedBundled+".") {
		return true
	}

	return false
}

const patchedQueryFixHint = "Compare the Found app lines above with the version. The patched query compares osquery's raw bundle_short_version, shown as \"osquery:\" when ingestion rewrites it. Another copy with the same bundle identifier at an older version (a nested helper, an updater's backup) needs its path excluded in a per-token query in ee/maintained-apps/ingesters/homebrew/ingester.go, as Syncovery and Docker Desktop do. A bundle_short_version that's a shorter form of the version, or in another format, needs a transformer in ee/maintained-apps/ingesters/homebrew/external_refs, or a per-token patched query that compares bundle_version if it carries the version."

// appExists reports whether the app is installed at the expected version. It
// logs every row it finds, so a failing patched query can be traced to the copy
// that fails it. The second value is always empty because the app is always
// found in the table the exists query reads.
func appExists(ctx context.Context, logger *slog.Logger, appName, uniqueAppIdentifier, appVersion, _, appPath, existsQuery string) (bool, string, error) {
	execTimeout, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if clause := receiptsExistsWhereClause(existsQuery); clause != "" {
		found, err := receiptExists(execTimeout, logger, appName, appVersion, clause)
		return found, "", err
	}

	if err := validateSqlInput(appName); err != nil {
		return false, "", fmt.Errorf("Invalid character found in appName: '%w'. Not executing query...", err)
	}
	if err := validateSqlInput(uniqueAppIdentifier); err != nil {
		return false, "", fmt.Errorf("Invalid character found in uniqueAppIdentifier: '%w'. Not executing query...", err)
	}
	if err := validateSqlInput(appPath); err != nil {
		return false, "", fmt.Errorf("Invalid character found in appPath: '%w'. Not executing query...", err)
	}

	logger.InfoContext(ctx, fmt.Sprintf("Looking for app: %s, version: %s", appName, appVersion))
	query := `
		SELECT
		  COALESCE(NULLIF(display_name, ''), NULLIF(bundle_name, ''), NULLIF(bundle_executable, ''), TRIM(name, '.app') ) AS name,
		  path,
		  bundle_short_version,
		  bundle_version
		FROM apps
		WHERE 
		bundle_identifier LIKE '%` + uniqueAppIdentifier + `%' OR
		LOWER(COALESCE(NULLIF(display_name, ''), NULLIF(bundle_name, ''), NULLIF(bundle_executable, ''), TRIM(name, '.app'))) LIKE LOWER('%` + appName + `%')
	`
	if appPath != "" {
		query += fmt.Sprintf(" OR path LIKE '%%%s%%'", appPath)
	}
	output, err := runOsqueryi(execTimeout, query)
	if err != nil {
		return false, "", fmt.Errorf("executing osquery command: %w", err)
	}

	type AppResult struct {
		Name           string `json:"name"`
		Path           string `json:"path"`
		Version        string `json:"bundle_short_version"`
		BundledVersion string `json:"bundle_version"`
	}
	var results []AppResult
	if err := json.Unmarshal(output, &results); err != nil {
		return false, "", fmt.Errorf("parsing osquery JSON output: %w", err)
	}

	found := false
	if len(results) > 0 {
		for _, result := range results {
			rawVersion := result.Version
			software := &fleet.Software{
				Name:             result.Name,
				Version:          result.Version,
				BundleIdentifier: uniqueAppIdentifier,
				Source:           "apps",
			}
			queries.MutateSoftwareOnIngestion(ctx, software, logger)
			result.Version = software.Version
			result.Name = software.Name

			logger.InfoContext(ctx, fmt.Sprintf("Found app: '%s' at %s, Version: %s, Bundled Version: %s", result.Name, result.Path, foundVersion(result.Version, rawVersion), result.BundledVersion))

			// OneDrive auto-updates immediately after installation, so the installed version
			// might be newer than the installer version. For OneDrive, we only verify that
			// the app exists rather than checking the version.
			if uniqueAppIdentifier == "com.microsoft.OneDrive" {
				if !checkVersionMatch(appVersion, result.Version, result.BundledVersion) {
					logger.InfoContext(ctx, "OneDrive detected - version mismatch but app is installed, falling back to existence-only validation")
					found = true
					continue
				}
			}

			// GPG Suite's installer version (e.g., "2023.3") doesn't match the app bundle version
			// (e.g., "1.12" with bundled version "1800"). We only verify that the app exists
			// rather than checking the version.
			if uniqueAppIdentifier == "org.gpgtools.gpgkeychain" {
				logger.InfoContext(ctx, "GPG Suite detected - skipping version check due to version mismatch between installer and app bundle")
				found = true
				continue
			}

			// WezTerm's bundle reports a placeholder version ("0.1.0" / "1") in every
			// release, which never matches the cask's date-based version.
			if uniqueAppIdentifier == "com.github.wez.wezterm" && result.Path == "/Applications/WezTerm.app" {
				logger.InfoContext(ctx, "WezTerm detected - skipping version check because the app bundle carries a placeholder version")
				found = true
				continue
			}

			// The name "Dia" also matches Apple Diagnostics, whose bundle version "1"
			// prefix-matches Dia's version, so only count Dia's own bundle.
			if uniqueAppIdentifier == "company.thebrowser.dia" && result.Path != "/Applications/Dia.app" {
				continue
			}

			// Adobe DNG Converter's version format includes build number in parentheses
			// (e.g., "18.0 (2389)") which doesn't match the installer version (e.g., "18.0")
			// Check if the version starts with the expected version to handle this case
			if uniqueAppIdentifier == "com.adobe.DNGConverter" {
				if strings.HasPrefix(result.Version, appVersion+" ") || strings.HasPrefix(result.Version, appVersion+"(") {
					logger.InfoContext(ctx, "Adobe DNG Converter detected - version matches with build number")
					found = true
					continue
				}
			}

			// Ableton Live's version format includes a build identifier in parentheses
			// (e.g., "12.4.1 (2026-05-20_fbe5fe99c9)") which doesn't match the installer
			// version (e.g., "12.4.1"). Check if the version starts with the expected
			// version to handle this case.
			if uniqueAppIdentifier == "com.ableton.live" {
				if strings.HasPrefix(result.Version, appVersion+" ") || strings.HasPrefix(result.Version, appVersion+"(") {
					logger.InfoContext(ctx, "Ableton Live detected - version matches with build identifier")
					found = true
					continue
				}
			}

			// WhatsApp: Homebrew sometimes reports a newer version than what's actually available.
			// If version doesn't match but app is installed, fall back to existence-only validation.
			if uniqueAppIdentifier == "net.whatsapp.WhatsApp" {
				if !checkVersionMatch(appVersion, result.Version, result.BundledVersion) {
					logger.InfoContext(ctx, "WhatsApp detected - version mismatch but app is installed, falling back to existence-only validation")
					found = true
					continue
				}
			}

			// Logi Tune: the installer URL always serves the latest release, while the Homebrew
			// cask version lags behind (its livecheck scrapes a Logitech support article that is
			// updated less often than the download). The installed version is therefore newer
			// than the manifest version. If version doesn't match but app is installed, fall
			// back to existence-only validation.
			if uniqueAppIdentifier == "com.logitech.logitune" {
				if !checkVersionMatch(appVersion, result.Version, result.BundledVersion) {
					logger.InfoContext(ctx, "Logi Tune detected - version mismatch but app is installed, falling back to existence-only validation")
					found = true
					continue
				}
			}

			// The Developer Edition cask version is the full beta ("153.0b13") but
			// the bundle reports only the base version ("153.0"); accept base+"b".
			if uniqueAppIdentifier == "org.mozilla.firefoxdeveloperedition" {
				if result.Version != "" && strings.HasPrefix(appVersion, result.Version+"b") {
					logger.InfoContext(ctx, "Firefox Developer Edition detected - cask version matches bundle base version with beta suffix")
					found = true
					continue
				}
			}

			// Check various version matching strategies
			if checkVersionMatch(appVersion, result.Version, result.BundledVersion) {
				found = true
			}
		}
	}

	return found, "", nil
}

// receiptExists reports whether a package receipt the exists query matches is at
// the expected version. An app with no .app bundle, such as a command-line tool,
// isn't in apps, so its receipt is the only record of what's installed. The WHERE
// clause comes from the manifest, so it isn't run through validateSqlInput.
func receiptExists(ctx context.Context, logger *slog.Logger, appName, appVersion, whereClause string) (bool, error) {
	logger.InfoContext(ctx, fmt.Sprintf("Looking for package receipt of: %s, version: %s", appName, appVersion))
	output, err := runOsqueryi(ctx, "SELECT package_id, version, location FROM package_receipts WHERE "+whereClause+";")
	if err != nil {
		return false, fmt.Errorf("executing osquery command: %w", err)
	}
	var receipts []struct {
		PackageID string `json:"package_id"`
		Version   string `json:"version"`
		Location  string `json:"location"`
	}
	if err := json.Unmarshal(output, &receipts); err != nil {
		return false, fmt.Errorf("parsing osquery JSON output: %w", err)
	}

	found := false
	for _, receipt := range receipts {
		logger.InfoContext(ctx, fmt.Sprintf("Found package receipt: '%s' at /%s, Version: %s", receipt.PackageID, strings.TrimPrefix(receipt.Location, "/"), receipt.Version))
		// The patched query accepts a longer form of the version ("11.0.101.0").
		if receipt.Version == appVersion || strings.HasPrefix(receipt.Version, appVersion+".") {
			found = true
		}
	}
	return found, nil
}

func executeScript(cfg *Config, scriptContents string) (string, error) {
	scriptExtension := ".sh"
	scriptPath := filepath.Join(cfg.tmpDir, "script"+scriptExtension)
	if err := os.WriteFile(scriptPath, []byte(scriptContents), constant.DefaultFileMode); err != nil {
		return "", fmt.Errorf("writing script: %w", err)
	}

	// Match Fleet's own limit for software install/uninstall scripts. Five
	// minutes isn't enough for a large bundle: KNIME's 799 MB DMG expands to an
	// Eclipse tree the script copies twice (staging dir, then /Applications),
	// which a runner doesn't finish in time.
	ctx, cancel := context.WithTimeout(context.Background(), pkgscripts.MaxHostSoftwareInstallExecutionTime)
	defer cancel()

	output, exitCode, err := scripts.ExecCmd(ctx, scriptPath, cfg.env)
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

// The macOS open query finds the app's executable through the apps table, so it has no
// process name to check.
type installedPrograms struct{}

func listPrograms(context.Context, *slog.Logger) installedPrograms { return installedPrograms{} }

func checkOpenProcesses(context.Context, *slog.Logger, string, installedPrograms) error { return nil }
