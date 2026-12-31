//go:build darwin || windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
	"github.com/fleetdm/fleet/v4/pkg/file"
	"github.com/fleetdm/fleet/v4/pkg/patch_policy"
	"github.com/fleetdm/fleet/v4/server/fleet"
	mdm_maintained_apps "github.com/fleetdm/fleet/v4/server/mdm/maintainedapps"
)

type Config struct {
	tmpDir                      string
	env                         []string
	installationSearchDirectory string
	operatingSystem             string
	logger                      *slog.Logger
	logLevel                    string
	inputsPath                  string
	outputsPath                 string
}

func detachAllDMGs(ctx context.Context, logger *slog.Logger, tmpDir string) {
	if runtime.GOOS != "darwin" {
		return
	}
	output, err := exec.CommandContext(ctx, "hdiutil", "info").CombinedOutput()
	if err != nil {
		return
	}
	var currentImage string
	for line := range strings.SplitSeq(string(output), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "image-path") {
			if parts := strings.SplitN(line, ":", 2); len(parts) == 2 {
				currentImage = strings.TrimSpace(parts[1])
			}
		}
		if strings.HasPrefix(line, "/dev/") {
			var mountPoint string
			for part := range strings.SplitSeq(line, "\t") {
				part = strings.TrimSpace(part)
				if strings.HasPrefix(part, "/") && !strings.HasPrefix(part, "/dev/") {
					mountPoint = part
				}
			}
			if mountPoint == "" {
				continue
			}
			if tmpDir == "" || !strings.HasPrefix(currentImage, tmpDir+string(os.PathSeparator)) {
				continue
			}
			logger.InfoContext(ctx, fmt.Sprintf("Force-detaching DMG: %s (image: %s)", mountPoint, currentImage))
			if out, err := exec.CommandContext(ctx, "hdiutil", "detach", mountPoint, "-force").CombinedOutput(); err != nil {
				logger.WarnContext(ctx, fmt.Sprintf("Failed to detach %s: %v (%s)", mountPoint, err, strings.TrimSpace(string(out))))
			}
		}
	}
}

func run(cfg *Config) error {
	ctx := context.Background()
	cleanupTmpDir := func() {
		detachAllDMGs(ctx, cfg.logger, cfg.tmpDir)

		entries, err := os.ReadDir(cfg.tmpDir)
		if err != nil {
			cfg.logger.WarnContext(ctx, fmt.Sprintf("failed to read tmpDir for cleanup: %v", err))
			return
		}
		for _, e := range entries {
			if err := os.RemoveAll(filepath.Join(cfg.tmpDir, e.Name())); err != nil {
				cfg.logger.WarnContext(ctx, fmt.Sprintf("failed to remove %s: %v", e.Name(), err))
			}
		}
	}

	apps, err := getListOfApps(cfg.outputsPath)
	if err != nil {
		cfg.logger.ErrorContext(ctx, fmt.Sprintf("Error getting list of apps: %v", err))
		return err
	}

	cfg.tmpDir, err = os.MkdirTemp("", "fma-validate-")
	if err != nil {
		cfg.logger.ErrorContext(ctx, fmt.Sprintf("Error creating temporary directory: %v", err))
		return err
	}
	origTmpDir := cfg.tmpDir
	cfg.tmpDir, err = filepath.EvalSymlinks(cfg.tmpDir)
	if err != nil {
		cfg.logger.ErrorContext(ctx, fmt.Sprintf("Error resolving temporary directory path: %v", err))
		os.RemoveAll(origTmpDir)
		return err
	}
	defer func() {
		detachAllDMGs(ctx, cfg.logger, cfg.tmpDir)
		if err := os.RemoveAll(cfg.tmpDir); err != nil {
			cfg.logger.ErrorContext(ctx, fmt.Sprintf("warning failed to remove temporary directory: %v", err))
		}
	}()

	totalApps := 0
	successfulApps := 0
	appWithError := []string{}
	appWithWarning := []string{}
	frozenApps := []string{}
	for _, app := range apps {
		if app.Platform != cfg.operatingSystem {
			continue
		}

		totalApps++

		cfg.logger.InfoContext(ctx, fmt.Sprintf("Validating app: %s (%s)", app.Name, app.Slug))
		appLogger := cfg.logger.With("app", app.Name)
		ac := &AppCommander{cfg: cfg, appLogger: appLogger}

		appJson, err := getAppJson(cfg.outputsPath, app.Slug)
		if err != nil {
			appLogger.ErrorContext(ctx, fmt.Sprintf("Error getting app json manifest: %v", err))
			appWithError = append(appWithError, app.Name)
			continue
		}

		maintainedApp, err := appFromJson(appJson)
		if err != nil {
			appLogger.ErrorContext(ctx, fmt.Sprintf("Error parsing app manifest: %v", err))
			appWithError = append(appWithError, app.Name)
			continue
		}
		ac.Name = app.Name
		ac.Slug = app.Slug
		ac.UniqueIdentifier = app.UniqueIdentifier
		ac.ExistsQuery = maintainedApp.AutomaticInstallQuery
		ac.PatchedQuery = maintainedApp.PatchQuery
		ac.OpenQuery = appJson.Versions[0].Queries.Open
		// default version to maintained app version
		ac.Version = maintainedApp.Version
		ac.InstallScript = maintainedApp.InstallScript
		ac.UninstallScript = maintainedApp.UninstallScript

		isFrozen, err := ac.isFrozen()
		if err != nil {
			appLogger.ErrorContext(ctx, fmt.Sprintf("Error checking if app is frozen: %v", err))
			appWithError = append(appWithError, ac.Name)
			continue
		}
		if isFrozen {
			appLogger.InfoContext(ctx, "App is frozen, skipping validation...")
			frozenApps = append(frozenApps, ac.Name)
			continue
		}

		installerTFR, installerPath, err := DownloadMaintainedApp(cfg, maintainedApp)
		if err != nil {
			appLogger.ErrorContext(ctx, fmt.Sprintf("Error downloading maintained app: %v", err))
			appWithError = append(appWithError, ac.Name)
			cleanupTmpDir()
			continue
		}

		hadWarning := false
		warnApp := func() {
			if !hadWarning {
				appWithWarning = append(appWithWarning, ac.Name)
				hadWarning = true
			}
		}

		err = ac.extractAppVersion(installerTFR)
		if err != nil {
			appLogger.WarnContext(ctx, fmt.Sprintf("Error extracting installer version: %v. Using '%s'", err, ac.Version))
			warnApp()
		}

		hash, err := file.SHA256FromTempFileReader(installerTFR)
		installerTFR.Close()
		if err != nil {
			appLogger.ErrorContext(ctx, fmt.Sprintf("Error checking if sha256 hash matches: %v", err))
			appWithError = append(appWithError, ac.Name)
			cleanupTmpDir()
			continue
		}
		if hash != maintainedApp.SHA256 && maintainedApp.SHA256 != "no_check" {
			appLogger.ErrorContext(ctx, "SHA256 hash in manifest does not match installer file hash")
			appWithError = append(appWithError, ac.Name)
			cleanupTmpDir()
			continue
		}

		// Like a Gatekeeper rejection, a bad signature fails the app, but the
		// remaining checks and the uninstall still run.
		signatureWarn, signatureErr := verifyInstallerSignature(ctx, appLogger, installerPath)
		if signatureErr != nil {
			appLogger.ErrorContext(ctx, signatureErr.Error())
		}
		if signatureWarn {
			warnApp()
		}

		// If application is already installed, attempt to uninstall it
		if slices.Contains(preInstalled, ac.Slug) {
			ac.uninstallPreInstalled(ctx)
		}

		programsBefore := listPrograms(ctx, appLogger)

		appPaths, changerError, listError := ac.expectToChangeFileSystem(ctx,
			func() error {
				appLogger.InfoContext(ctx, "Executing install script...")
				output, err := executeScript(cfg, ac.InstallScript)
				if err != nil {
					appLogger.ErrorContext(ctx, fmt.Sprintf("Error executing install script: %v", err))
					appLogger.ErrorContext(ctx, fmt.Sprintf("Output: %s", output))
					return err
				}
				appLogger.DebugContext(ctx, fmt.Sprintf("Output: %s", output))
				return nil
			},
		)
		if listError != nil {
			appLogger.ErrorContext(ctx, fmt.Sprintf("Error listing directory contents: %v", listError))
		}
		if changerError != nil {
			appWithError = append(appWithError, ac.Name)
			cleanupTmpDir()
			continue
		}
		if len(appPaths) == 0 {
			warnApp()
		} else {
			ac.AppPath = appPaths[0]
		}

		err = postApplicationInstall(ctx, appLogger, appPaths)
		if err != nil {
			appLogger.WarnContext(ctx, fmt.Sprintf("Error detected in post-installation steps: %v", err))
			warnApp()
		}

		existance, existsQueryNoRowsReason, err := appExists(ctx, appLogger, ac.Name, ac.UniqueIdentifier, ac.Version, ac.PatchedQuery, ac.AppPath, ac.ExistsQuery)
		if err != nil {
			appLogger.ErrorContext(ctx, fmt.Sprintf("Error checking if app exists: %v", err))
			appWithError = append(appWithError, ac.Name)
			cleanupTmpDir()
			continue
		}
		if !existance {
			appLogger.ErrorContext(ctx, fmt.Sprintf("App version '%s' was not found by osquery", ac.Version))
			appWithError = append(appWithError, ac.Name)
			cleanupTmpDir()
			continue
		}

		// A Gatekeeper rejection fails the app, but the remaining checks still run
		// so the app is uninstalled and its other problems are reported too.
		gatekeeperErr := assessGatekeeper(ctx, appLogger, ac.UniqueIdentifier, ac.ExistsQuery)
		if gatekeeperErr != nil {
			appLogger.ErrorContext(ctx, gatekeeperErr.Error())
		}

		// A failure here still runs the uninstall below so the next app starts
		// from a clean runner. When appExists found the app outside programs, no
		// rows is expected, but the query still runs to catch errors.
		existsQueryFailed := false
		if err := checkExistsQuery(ctx, ac.ExistsQuery); err != nil {
			if existsQueryNoRowsReason != "" && errors.Is(err, errExistsQueryNoRows) {
				appLogger.WarnContext(ctx, fmt.Sprintf("Exists query returned no rows: app was %s", existsQueryNoRowsReason))
				warnApp()
			} else {
				appLogger.ErrorContext(ctx, fmt.Sprintf("Exists query check failed: %v", err))
				existsQueryFailed = true
			}
		}

		patchedQueryFailed := false
		if err := checkPatchedQuery(ctx, ac.PatchedQuery); err != nil {
			appLogger.ErrorContext(ctx, fmt.Sprintf("Patched query check failed: %v", err))
			if errors.Is(err, errPatchedQueryNoRows) {
				appLogger.ErrorContext(ctx, patchedQueryFixHint)
			}
			patchedQueryFailed = true
		} else {
			appLogger.InfoContext(ctx, "Patched query check passed")
		}

		openQueryFailed, openQueryWarned := reportOpenQuery(ctx, appLogger, ac.Slug,
			checkOpenProcesses(ctx, appLogger, ac.OpenQuery, programsBefore))
		if openQueryWarned {
			warnApp()
		}

		// Uninstall
		uninstalled := ac.uninstallApp(ctx)
		if !uninstalled || existsQueryFailed || patchedQueryFailed || openQueryFailed || gatekeeperErr != nil || signatureErr != nil {
			appWithError = append(appWithError, ac.Name)
			cleanupTmpDir()
			continue
		}

		cleanupTmpDir()
		cfg.logger.InfoContext(ctx, fmt.Sprintf("All checks passed for app: %s (%s)", ac.Name, ac.Slug))
		successfulApps++
	}

	if len(frozenApps) > 0 {
		cfg.logger.InfoContext(ctx, fmt.Sprintf("Some apps were skipped: %v", frozenApps))
	}
	errorSet := make(map[string]bool, len(appWithError))
	for _, name := range appWithError {
		errorSet[name] = true
	}
	warningsOnly := appWithWarning[:0]
	for _, name := range appWithWarning {
		if !errorSet[name] {
			warningsOnly = append(warningsOnly, name)
		}
	}
	if len(warningsOnly) > 0 {
		cfg.logger.WarnContext(ctx, fmt.Sprintf("Some apps were validated with warnings: %v", warningsOnly))
	}

	if successfulApps == totalApps-len(frozenApps) {
		// All apps were successfully validated!
		cfg.logger.InfoContext(ctx, fmt.Sprintf("All %d apps were successfully validated.", totalApps))
		return nil
	}

	cfg.logger.InfoContext(ctx, fmt.Sprintf("Validated %d out of %d apps successfully.", successfulApps, totalApps))
	cfg.logger.InfoContext(ctx, fmt.Sprintf("Apps with errors: %v", appWithError))
	return errors.New("Some maintained apps failed validation")
}

func main() {
	cfg := &Config{}

	// logger
	cfg.logLevel = os.Getenv("LOG_LEVEL")
	if cfg.logLevel == "" {
		cfg.logLevel = "info"
	}

	var slogLevel slog.Level
	switch strings.ToLower(cfg.logLevel) {
	case "debug":
		slogLevel = slog.LevelDebug
	case "error":
		slogLevel = slog.LevelError
	default:
		slogLevel = slog.LevelInfo
	}
	cfg.logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slogLevel}))

	ctx := context.Background()

	// os detection
	cfg.operatingSystem = strings.ToLower(os.Getenv("GOOS"))
	if cfg.operatingSystem == "" {
		cfg.operatingSystem = runtime.GOOS
		cfg.logger.InfoContext(ctx, fmt.Sprintf("GOOS environment variable is not set. Using system detected: '%s'", cfg.operatingSystem))
	}
	if cfg.operatingSystem != "darwin" && cfg.operatingSystem != "windows" {
		cfg.logger.ErrorContext(ctx, fmt.Sprintf("Unsupported operating system: %s", cfg.operatingSystem))
		os.Exit(1)
	}

	// installation directory detection
	cfg.installationSearchDirectory = os.Getenv("INSTALLATION_SEARCH_DIRECTORY")
	if cfg.installationSearchDirectory == "" {
		switch cfg.operatingSystem {
		case "darwin":
			cfg.installationSearchDirectory = "/Applications"
		case "windows":
			cfg.installationSearchDirectory = "C:\\Program Files"
		}
		cfg.logger.InfoContext(ctx, fmt.Sprintf("INSTALLATION_SEARCH_DIRECTORY environment variable is not set. Using default: '%s'", cfg.installationSearchDirectory))
	}

	// paths
	switch cfg.operatingSystem {
	case "darwin":
		cfg.inputsPath = "ee/maintained-apps/inputs/homebrew"
	case "windows":
		cfg.inputsPath = "ee\\maintained-apps\\inputs\\winget"
	}
	cfg.outputsPath = maintained_apps.OutputPath

	err := run(cfg)
	if err != nil {
		os.Exit(1)
	}
}

func getListOfApps(outputPath string) ([]maintained_apps.FMAListFileApp, error) {
	appListFilePath := path.Join(outputPath, "apps.json")
	inputJson, err := os.ReadFile(appListFilePath)
	if err != nil {
		return nil, fmt.Errorf("reading output apps list file: %w", err)
	}
	var outputAppsFile maintained_apps.FMAListFile
	if err := json.Unmarshal(inputJson, &outputAppsFile); err != nil {
		return nil, fmt.Errorf("unmarshaling output apps list file: %w", err)
	}
	return outputAppsFile.Apps, nil
}

func getAppJson(outputPath string, slug string) (*maintained_apps.FMAManifestFile, error) {
	appJsonFilePath := path.Join(outputPath, fmt.Sprintf("%s.json", slug))
	inputJson, err := os.ReadFile(appJsonFilePath)
	if err != nil {
		return nil, fmt.Errorf("reading app '%s' json manifest: %w", slug, err)
	}

	var manifest maintained_apps.FMAManifestFile
	if err := json.Unmarshal(inputJson, &manifest); err != nil {
		return nil, fmt.Errorf("unmarshaling app '%s' json manifest: %w", slug, err)
	}

	return &manifest, nil
}

func appFromJson(manifest *maintained_apps.FMAManifestFile) (fleet.MaintainedApp, error) {
	if len(manifest.Versions) == 0 {
		return fleet.MaintainedApp{}, errors.New("manifest has no versions")
	}

	v := manifest.Versions[0]
	app := fleet.MaintainedApp{
		Version:               v.Version,
		Platform:              v.Platform(),
		InstallerURL:          v.InstallerURL,
		SHA256:                v.SHA256,
		InstallScript:         manifest.Refs[v.InstallScriptRef],
		UninstallScript:       manifest.Refs[v.UninstallScriptRef],
		AutomaticInstallQuery: v.Queries.Exists,
		PatchQuery:            v.Queries.Patched,
		Categories:            v.DefaultCategories,
	}
	return app, nil
}

func DownloadMaintainedApp(cfg *Config, app fleet.MaintainedApp) (*fleet.TempFileReader, string, error) {
	// Match Fleet's own limit: large installers from slow CDNs (WeChat's ~550 MB
	// DMG) can take longer than a few minutes on a runner.
	ctx, cancel := context.WithTimeout(context.Background(), mdm_maintained_apps.InstallerTimeout)
	defer cancel()

	cfg.logger.InfoContext(ctx, "Downloading...")
	installerTFR, filename, err := mdm_maintained_apps.DownloadInstaller(ctx, app.InstallerURL, http.DefaultClient)
	if err != nil {
		return nil, "", fmt.Errorf("downloading installer: %w", err)
	}

	cleanFilename := filepath.Base(filename)
	if cleanFilename == "." || cleanFilename == ".." {
		cleanFilename = fmt.Sprintf("installer_%d", time.Now().UnixNano())
	}
	filePath := filepath.Join(cfg.tmpDir, cleanFilename)
	out, err := os.Create(filePath)
	if err != nil {
		installerTFR.Close()
		return nil, "", fmt.Errorf("creating file: %w", err)
	}
	defer out.Close()

	_, err = io.Copy(out, installerTFR)
	if err != nil {
		installerTFR.Close()
		out.Close()
		os.Remove(filePath)
		return nil, "", fmt.Errorf("failed to save file: %w", err)
	}

	err = installerTFR.Rewind()
	if err != nil {
		installerTFR.Close()
		out.Close()
		os.Remove(filePath)
		return nil, "", fmt.Errorf("rewinding temp file: %w", err)
	}

	cfg.env = os.Environ()
	installerPathEnv := fmt.Sprintf("INSTALLER_PATH=%s", filePath)
	cfg.env = append(cfg.env, installerPathEnv)

	return installerTFR, filePath, nil
}

func listDirectoryContents(dir string) (map[string]struct{}, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading directory %s: %w", dir, err)
	}
	contents := make(map[string]struct{})
	for _, entry := range entries {
		if entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			contents[entry.Name()] = struct{}{}
		}
	}
	return contents, nil
}

var pathJoin = filepath.Join

func filepathJoin(parts ...string) string {
	return pathJoin(parts...)
}

// detectApplicationChange returns the added entries, or if none were added, the
// removed ones, sorted by name. The bool is true for added entries.
func detectApplicationChange(installationSearchDirectory string, appListPre, appListPost map[string]struct{}) ([]string, bool) {
	changedEntries := func(from, to map[string]struct{}) []string {
		var paths []string
		for app := range from {
			if _, exists := to[app]; !exists {
				paths = append(paths, filepathJoin(installationSearchDirectory, app))
			}
		}
		slices.Sort(paths)
		return paths
	}

	if added := changedEntries(appListPost, appListPre); len(added) > 0 {
		return added, true
	}
	return changedEntries(appListPre, appListPost), false
}

func validateSqlInput(input string) error {
	// Allow letters and digits in any script (DisplayNames such as "Kensington Konnect™ (Keyboards)" or
	// accented publishers), spaces, dots, hyphens, underscores, forward/back slashes, colons, parentheses,
	// pluses, commas, ampersands, exclamation marks (e.g. "Qalculate!"), and ™ ® ©. Quotes and semicolons
	// stay disallowed.
	if matched, _ := regexp.MatchString(`^[\p{L}\p{M}\p{N}\s.\-_/\\:()+,&!™®©]*$`, input); !matched {
		return fmt.Errorf("invalid characters in input: %s", input)
	}

	return nil
}

// runOsqueryi runs a query with osqueryi and returns its JSON output. It's a
// variable so tests can stub it.
var runOsqueryi = func(ctx context.Context, query string) ([]byte, error) {
	output, err := exec.CommandContext(ctx, "osqueryi", "--json", query).Output()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
	}
	return output, err
}

var (
	errExistsQueryNoRows  = errors.New("exists query returned no rows with the app installed")
	errPatchedQueryNoRows = errors.New("patched query returned no rows with the app installed, so the patch policy would fail on every host that installs this version")
)

// checkExistsQuery runs the manifest's exists query, which is how Fleet
// detects the app on hosts, and fails if it returns no rows. appExists finds
// the app with a looser search, so it passes manifests whose exists query
// never matches the installed app, which leaves the app undetected and its
// patch policy always passing.
func checkExistsQuery(ctx context.Context, existsQuery string) error {
	return checkManifestQuery(ctx, "exists", existsQuery, errExistsQueryNoRows)
}

// checkPatchedQuery runs the manifest's patched query, which Fleet runs on
// hosts as the patch policy, and fails if it returns no rows. appExists accepts
// versions the patched query can sort lower (a shorter form, or one only in
// another column), and doesn't see older copies that the query also counts.
func checkPatchedQuery(ctx context.Context, patchedQuery string) error {
	return checkManifestQuery(ctx, "patched", patchedQuery, errPatchedQueryNoRows)
}

// foundVersion formats a version for the Found app log lines. The patched query
// compares the raw osquery value, not the one MutateSoftwareOnIngestion rewrites
// (R, Raspberry Pi Imager, JetBrains on Windows), so show both when they differ.
func foundVersion(sanitized, raw string) string {
	if sanitized == raw {
		return sanitized
	}
	return fmt.Sprintf("%s (osquery: %s)", sanitized, raw)
}

func checkManifestQuery(ctx context.Context, kind, query string, errNoRows error) error {
	if strings.TrimSpace(query) == "" {
		return fmt.Errorf("manifest has no %s query", kind)
	}

	execTimeout, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	output, err := runOsqueryi(execTimeout, query)
	if err != nil {
		return fmt.Errorf("executing %s query: %w", kind, err)
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(output, &rows); err != nil {
		return fmt.Errorf("parsing %s query output %q: %w", kind, output, err)
	}
	if len(rows) == 0 {
		return fmt.Errorf("%w: %s", errNoRows, query)
	}
	return nil
}

var programsExistsQueryRegex = regexp.MustCompile(`(?is)^\s*SELECT\s+1\s+FROM\s+programs\s+WHERE\s+(.+?);?\s*$`)

// programsExistsWhereClause returns the WHERE clause of an exists query shaped
// "SELECT 1 FROM programs WHERE ...", or "" for any other shape.
func programsExistsWhereClause(existsQuery string) string {
	m := programsExistsQueryRegex.FindStringSubmatch(existsQuery)
	if m == nil {
		return ""
	}
	return m[1]
}

var appsExistsQueryRegex = regexp.MustCompile(`(?is)^\s*SELECT\s+1\s+FROM\s+apps\s+WHERE\s+(.+?);?\s*$`)

// appsExistsWhereClause returns the WHERE clause of an exists query shaped
// "SELECT 1 FROM apps WHERE ...", or "" for any other shape.
func appsExistsWhereClause(existsQuery string) string {
	m := appsExistsQueryRegex.FindStringSubmatch(existsQuery)
	if m == nil {
		return ""
	}
	return m[1]
}

var patchedQueryVersionRegex = regexp.MustCompile(`(?i)\bversion_compare\(\s*version\s*,\s*'([^']+)'\s*\)\s*<\s*0\s*\)\s*;?\s*$`)

// The text patch_policy.ScopeToWindowsARM puts around an ARM64 FMA's patched query.
var windowsARMScopePrefix, windowsARMScopeSuffix, _ = strings.Cut(patch_policy.ScopeToWindowsARM("\x00"), "\x00")

// patchedQueryVersion returns the version a Windows patch policy compares
// programs.version against, or "" if the query has another shape.
func patchedQueryVersion(patchedQuery string) string {
	query := strings.TrimSpace(patchedQuery)
	if rest, ok := strings.CutPrefix(query, windowsARMScopePrefix); ok {
		if inner, ok := strings.CutSuffix(rest, windowsARMScopeSuffix); ok {
			query = inner
		}
	}
	m := patchedQueryVersionRegex.FindStringSubmatch(query)
	if m == nil {
		return ""
	}
	return m[1]
}

// authenticodeSignature is the part of Get-AuthenticodeSignature's result that
// verifyInstallerSignature reads on Windows.
type authenticodeSignature struct {
	Status        string `json:"status"`
	StatusMessage string `json:"status_message"`
	Signer        string `json:"signer"`
	Issuer        string `json:"issuer"`
	// ChainStatus is the signer chain's comma-separated X509ChainStatus flags,
	// set only for UnknownError.
	ChainStatus string `json:"chain_status"`
}

func (s authenticodeSignature) String() string {
	if s.Signer == "" {
		return s.Status
	}
	return fmt.Sprintf("%s, signer %q, issuer %q", s.Status, s.Signer, s.Issuer)
}

func parseAuthenticodeSignature(output []byte) (authenticodeSignature, error) {
	var sig authenticodeSignature
	if err := json.Unmarshal(output, &sig); err != nil {
		return sig, fmt.Errorf("parsing Get-AuthenticodeSignature output %q: %w", output, err)
	}
	if sig.Status == "" {
		return sig, fmt.Errorf("Get-AuthenticodeSignature output has no status: %q", output)
	}
	return sig, nil
}

// authenticodeVerdict returns an error when a signature is present but doesn't
// verify. It only warns for an unsigned installer, or one whose signature fails
// only on an untrusted root or an expired certificate with no timestamp: those
// show no sign of tampering and are trusted no more than an unsigned one.
func authenticodeVerdict(sig authenticodeSignature) (warning string, err error) {
	switch sig.Status {
	case "Valid":
		return "", nil
	case "NotSigned":
		return sig.String(), nil
	case "UnknownError":
		if reason := untrustedChainReason(sig); reason != "" {
			return fmt.Sprintf("%s (%s), signer %q, issuer %q", sig.Status, reason, sig.Signer, sig.Issuer), nil
		}
	}
	err = fmt.Errorf("installer's Authenticode signature is %s: %s", sig, sig.StatusMessage)
	if sig.ChainStatus != "" {
		err = fmt.Errorf("%w (certificate chain: %s)", err, sig.ChainStatus)
	}
	return "", err
}

// untrustedChainReason describes a signer chain whose only problems are an
// untrusted root and an expired certificate, or returns "" for any other chain,
// including one with no problems.
func untrustedChainReason(sig authenticodeSignature) string {
	var untrustedRoot, notTimeValid bool
	for flag := range strings.SplitSeq(sig.ChainStatus, ",") {
		switch strings.TrimSpace(flag) {
		case "UntrustedRoot":
			untrustedRoot = true
		case "NotTimeValid":
			notTimeValid = true
		default:
			return ""
		}
	}
	var reasons []string
	if untrustedRoot {
		if sig.Signer == sig.Issuer {
			reasons = append(reasons, "self-signed: untrusted root")
		} else {
			reasons = append(reasons, "untrusted root")
		}
	}
	if notTimeValid {
		reasons = append(reasons, "expired certificate, no timestamp")
	}
	return strings.Join(reasons, "; ")
}
