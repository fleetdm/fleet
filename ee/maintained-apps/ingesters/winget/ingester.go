package winget

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
	external_refs "github.com/fleetdm/fleet/v4/ee/maintained-apps/ingesters/winget/external_refs"
	"github.com/fleetdm/fleet/v4/pkg/file"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/pkg/patch_policy"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	feednvd "github.com/fleetdm/fleet/v4/server/vulnerabilities/nvd/tools/cvefeed/nvd"
	"github.com/google/go-github/v93/github"
	"gopkg.in/yaml.v2"
)

func IngestApps(ctx context.Context, logger *slog.Logger, inputsPath string, slugFilter string) ([]*maintained_apps.FMAManifestApp, error) {
	logger.InfoContext(ctx, "starting winget app data ingestion")
	// Read from our list of apps we should be ingesting
	files, err := os.ReadDir(inputsPath)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "reading winget input data directory")
	}

	var manifestApps []*maintained_apps.FMAManifestApp
	var skippedApps int

	githubHTTPClient := fleethttp.NewGithubClient()
	githubClient, err := github.NewClient(github.WithHTTPClient(githubHTTPClient))
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating github client")
	}
	opts := &github.RepositoryContentGetOptions{
		Ref: "master",
	}

	i := &wingetIngester{
		githubClient: githubClient,
		ghClientOpts: opts,
		logger:       logger,
		// Vendor installers can be over 1 GB, so there's no whole-response timeout.
		vendorClient: fleethttp.NewClient(fleethttp.WithNoTimeout(), fleethttp.WithResponseHeaderTimeout(time.Minute)),
		outputPath:   maintained_apps.OutputPath,
	}

	for _, f := range files {
		if f.IsDir() {
			continue
		}

		// Skip non-JSON files (e.g., .DS_Store on macOS)
		if !strings.HasSuffix(f.Name(), ".json") {
			continue
		}

		fileBytes, err := os.ReadFile(path.Join(inputsPath, f.Name()))
		if err != nil {
			return nil, ctxerr.WrapWithData(ctx, err, "reading app input file", map[string]any{"file_name": f.Name()})
		}

		var input inputApp
		if err := json.Unmarshal(fileBytes, &input); err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "unmarshal app input file: %s", f.Name())
		}

		if input.Slug == "" {
			return nil, ctxerr.NewWithData(ctx, "missing slug for app", map[string]any{"file_name": f.Name()})
		}

		if input.UniqueIdentifier == "" {
			return nil, ctxerr.NewWithData(ctx, "missing unique identifier for app", map[string]any{"file_name": f.Name()})
		}

		if input.Name == "" {
			return nil, ctxerr.NewWithData(ctx, "missing name for app", map[string]any{"file_name": f.Name()})
		}

		if err := validateSource(input); err != nil {
			return nil, ctxerr.WrapWithData(ctx, err, "invalid app input", map[string]any{"file_name": f.Name()})
		}

		if slugFilter != "" && !strings.Contains(input.Slug, slugFilter) {
			continue
		}

		logger.InfoContext(ctx, "ingesting winget app", "name", input.Name)

		outApp, err := i.ingestOne(ctx, input)
		if err != nil {
			// skip throttled apps; they'll be retried on the next scheduled run
			if isTransientGitHubError(err) || isTransientVendorError(err) {
				skippedApps++
				logger.WarnContext(ctx, "skipping app: its upstream source rate-limited or failed transiently; it will be retried on the next scheduled run",
					"name", input.Name, "err", err)
				continue
			}
			return nil, ctxerr.Wrap(ctx, err, "ingesting winget app")
		}

		manifestApps = append(manifestApps, outApp)
	}

	if skippedApps > 0 {
		logger.WarnContext(ctx, "some winget apps were skipped due to upstream rate limiting or transient errors", "count", skippedApps)
	}

	return manifestApps, nil
}

// isTransientGitHubError reports whether err is GitHub load-shedding (rate limits, 429s, 5xx).
func isTransientGitHubError(err error) bool {
	if _, ok := errors.AsType[*github.RateLimitError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*github.AbuseRateLimitError](err); ok {
		return true
	}
	if ghErr, ok := errors.AsType[*github.ErrorResponse](err); ok && ghErr.Response != nil {
		return ghErr.Response.StatusCode == http.StatusTooManyRequests || ghErr.Response.StatusCode >= 500
	}
	return false
}

type wingetIngester struct {
	githubClient *github.Client
	ghClientOpts *github.RepositoryContentGetOptions
	logger       *slog.Logger
	vendorClient *http.Client
	// outputPath holds the current outputs, so an unchanged vendor installer isn't downloaded again.
	outputPath string
}

// wingetVersionManifestDirs keeps only subdirectory entries whose names look like winget
// package version folders (semver-style). The upstream repo may add other top-level
// folders (e.g. "Portable") that sort after numeric versions but are not manifest roots.
// It also skips single-segment "year" folders such as "2010"/"2013"/"2019" that some
// packages (e.g. Microsoft.Office) keep alongside their current multi-segment versions;
// those legacy folders would otherwise outrank a real version like "16.0.19929.20062"
// because a bare 2010 is numerically greater than 16.
func wingetVersionManifestDirs(contents []*github.RepositoryContent) []*github.RepositoryContent {
	var out []*github.RepositoryContent
	for _, c := range contents {
		if c.GetType() != "dir" {
			continue
		}
		name := c.GetName()
		if len(name) == 0 {
			continue
		}
		if name[0] < '0' || name[0] > '9' {
			continue
		}
		if !strings.Contains(name, ".") {
			continue
		}
		out = append(out, c)
	}
	return out
}

// wingetManifests reads the newest installer and en-US locale manifests for the app's winget package.
func (i *wingetIngester) wingetManifests(ctx context.Context, input inputApp) (installerManifest, localeManifest, error) {
	// this is the path within the winget GitHub repo where the manifests are located
	dirPath := path.Join(
		"manifests",
		strings.ToLower(input.PackageIdentifier[:1]),
		strings.ReplaceAll(input.PackageIdentifier, ".", "/"),
	)

	_, repoContents, _, err := i.githubClient.Repositories.GetContents(ctx,
		"microsoft",
		"winget-pkgs",
		dirPath,
		i.ghClientOpts,
	)
	if err != nil {
		return installerManifest{}, localeManifest{}, fmt.Errorf("get data from winget repo: %w", err)
	}

	versionDirs := wingetVersionManifestDirs(repoContents)
	if len(versionDirs) == 0 {
		return installerManifest{}, localeManifest{}, ctxerr.NewWithData(ctx, "no version manifest directories found under package path", map[string]any{
			"path": dirPath,
		})
	}

	// sort the list of directories in descending order
	slices.SortFunc(versionDirs, func(a, b *github.RepositoryContent) int { return feednvd.SmartVerCmp(b.GetName(), a.GetName()) })

	// Try version directories in descending order. Some packages have nested
	// grouping directories (e.g. "2020/20.001.30002") that look like version
	// dirs but don't contain manifest files at the expected depth. Skip those
	// and fall through to the next candidate.
	var m installerManifest
	var l localeManifest
	var versionFound bool
	for _, versionDir := range versionDirs {
		vName := versionDir.GetName()
		if vName == "" {
			continue
		}

		installerManifestPath := path.Join(
			dirPath,
			vName,
			fmt.Sprintf("%s.installer.yaml", input.PackageIdentifier),
		)

		fileContents, _, _, err := i.githubClient.Repositories.GetContents(ctx,
			"microsoft",
			"winget-pkgs",
			installerManifestPath,
			i.ghClientOpts,
		)
		if err != nil {
			// only a genuine 404 may fall through to an older version dir
			if ghErr, ok := errors.AsType[*github.ErrorResponse](err); ok &&
				ghErr.Response != nil && ghErr.Response.StatusCode == http.StatusNotFound {
				i.logger.DebugContext(ctx, "installer manifest not found, trying next version", "version", vName, "err", err)
				continue
			}
			return installerManifest{}, localeManifest{}, ctxerr.Wrap(ctx, err, "getting winget installer manifest file contents")
		}

		contents, err := fileContents.GetContent()
		if err != nil {
			return installerManifest{}, localeManifest{}, ctxerr.Wrap(ctx, err, "extracting installer manifest file contents")
		}

		if err := yaml.Unmarshal([]byte(contents), &m); err != nil {
			return installerManifest{}, localeManifest{}, ctxerr.Wrap(ctx, err, "unmarshaling winget manifest")
		}

		// Most packages ship an en-US locale; a few (Microsoft.365Copilot) ship only "en".
		for _, locale := range []string{"en-US", "en"} {
			localeManifestPath := path.Join(dirPath, vName, fmt.Sprintf("%s.locale.%s.yaml", input.PackageIdentifier, locale))
			fileContents, _, _, err = i.githubClient.Repositories.GetContents(ctx,
				"microsoft",
				"winget-pkgs",
				localeManifestPath,
				i.ghClientOpts,
			)
			if ghErr, ok := errors.AsType[*github.ErrorResponse](err); ok && locale != "en" &&
				ghErr.Response != nil && ghErr.Response.StatusCode == http.StatusNotFound {
				continue
			}
			break
		}
		if err != nil {
			return installerManifest{}, localeManifest{}, ctxerr.Wrap(ctx, err, "getting winget manifest locale file contents")
		}

		contents, err = fileContents.GetContent()
		if err != nil {
			return installerManifest{}, localeManifest{}, ctxerr.Wrap(ctx, err, "getting locale manifest contents")
		}

		if err := yaml.Unmarshal([]byte(contents), &l); err != nil {
			return installerManifest{}, localeManifest{}, ctxerr.Wrap(ctx, err, "unmarshaling winget locale manifest")
		}

		versionFound = true
		break
	}

	if !versionFound {
		return installerManifest{}, localeManifest{}, ctxerr.NewWithData(ctx, "no valid version manifest found for app", map[string]any{
			"path": dirPath,
		})
	}

	return m, l, nil
}

func (i *wingetIngester) ingestOne(ctx context.Context, input inputApp) (*maintained_apps.FMAManifestApp, error) {
	fetchManifests := i.wingetManifests
	if input.LatestInstallerURL != "" {
		fetchManifests = i.vendorManifests
	}
	m, l, err := fetchManifests(ctx, input)
	if err != nil {
		return nil, err
	}

	var out maintained_apps.FMAManifestApp
	var selectedInstaller *installer
	var selectedRank int
	var installScript, uninstallScript string
	productCode := m.ProductCode

	// if we have a provided install script, use that
	if input.InstallScriptPath != "" {
		scriptBytes, err := os.ReadFile(input.InstallScriptPath)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "reading provided install script file")
		}

		installScript = string(scriptBytes)
	}

	if input.UninstallScriptPath != "" {
		scriptBytes, err := os.ReadFile(input.UninstallScriptPath)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "reading provided uninstall script file")
		}

		uninstallScript = string(scriptBytes)
	}

	for _, installer := range m.Installers {
		i.logger.DebugContext(ctx, "checking installer", "arch", installer.Architecture, "type", installer.InstallerType, "locale", installer.InstallerLocale, "scope", installer.Scope)
		installerType := m.InstallerType
		if !isResolvedType(installerType) {
			installerType = installer.InstallerType
		}

		if !isResolvedType(installerType) {
			// try to get it from the URL
			installerType = installerURLExt(installer.InstallerURL)
		}

		// Normalize wix (WiX Toolset) to msi since wix installers are MSI files
		if installerType == installerTypeWix {
			installerType = installerTypeMSI
		}

		// Normalize burn (WiX Burn bootstrapper) to exe since burn produces EXE bundles
		if installerType == installerTypeBurn {
			installerType = installerTypeExe
		}

		nestedType := installer.NestedInstallerType
		if nestedType == "" {
			nestedType = m.NestedInstallerType
		}

		scope := m.Scope
		if scope == "" {
			scope = installer.Scope
			if scope == "" {
				switch {
				case installerType == installerTypeMSI:
					scope = machineScope
				case installerType == installerTypeZip && nestedType == installerTypePortable:
					// No installer picks a scope for a portable zip: the files go wherever
					// the app's install script puts them.
					scope = input.InstallerScope
				case installerType == installerTypeMSIX, installerType == installerTypeZip:
					// AppX/MSIX packages and zip files containing AppX are typically user-scoped
					scope = userScope
				}
			}
		}

		if !isFileType(installerType) && scope == machineScope {
			// assume we're an MSI
			installerType = installerTypeMSI
		}

		if input.InstallerLocale == "" {
			// We only care about the locale if one is specified
			installer.InstallerLocale = ""
		}

		// Winget submitters add and drop Scope on the same installer between edits, so an
		// undeclared scope matches whichever one the input asks for.
		exactScope := scope == input.InstallerScope

		// Check if this installer matches our criteria
		matches := installer.Architecture == input.InstallerArch &&
			(exactScope || scope == "") &&
			installer.InstallerLocale == input.InstallerLocale &&
			installerType == input.InstallerType &&
			(input.NestedInstallerType == "" || nestedType == input.NestedInstallerType)

		if matches {
			// Prefer an exact scope, then a URL extension that matches the desired installer
			// type (this selects the actual MSI installer over burn (EXE) installers).
			rank := 1
			if exactScope {
				rank += 2
			}
			if installerURLExt(installer.InstallerURL) == input.InstallerType {
				rank++
			}
			if rank > selectedRank {
				selectedInstaller = &installer
				selectedRank = rank
			}
		}

	}

	if selectedInstaller == nil {
		return nil, ctxerr.New(ctx, "failed to find installer for app")
	}

	if input.InstallerType == installerTypeMSI && input.InstallerScope == machineScope {
		if installScript == "" {
			installScript = file.GetInstallScript(installerTypeMSI)
		}
	}

	var upgradeCode string
	if (input.InstallerType == installerTypeMSI || input.UninstallType == installerTypeMSI) && input.InstallerScope == machineScope {
		for _, fe := range m.AppsAndFeaturesEntries {
			if fe.UpgradeCode != "" {
				upgradeCode = fe.UpgradeCode
				break
			}
		}
		if upgradeCode == "" {
			for _, fe := range selectedInstaller.AppsAndFeaturesEntries {
				if fe.UpgradeCode != "" {
					upgradeCode = fe.UpgradeCode
					break
				}
			}
		}
		if input.IgnoreUpgradeCode {
			upgradeCode = ""
		}
		if uninstallScript == "" && upgradeCode != "" {
			var err error
			uninstallScript, err = buildUpgradeCodeBasedUninstallScript(upgradeCode)
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "building upgrade code based uninstall script")
			}
		}

		if uninstallScript == "" {
			uninstallScript = file.GetUninstallScript(installerTypeMSI)
		}
	}

	if installScript == "" {
		return nil, ctxerr.New(ctx, "no install script found for app, aborting")
	}

	if uninstallScript == "" {
		return nil, ctxerr.New(ctx, "no uninstall script found for app, aborting")
	}

	if productCode == "" {
		productCode = selectedInstaller.ProductCode
	}
	if input.InstallerType == installerTypeMSIX && productCode == "" {
		productCode = selectedInstaller.PackageFamilyName
	}
	if input.InstallerType == installerTypeMSI && productCode != "" {
		productCode = strings.Split(productCode, ".")[0]
	}

	if upgradeCode != "" {
		out.UpgradeCode = upgradeCode
	}

	out.Name = input.Name
	out.Slug = input.Slug
	out.InstallerURL = normalizeSourceForgeURL(selectedInstaller.InstallerURL)
	out.UniqueIdentifier = input.UniqueIdentifier
	out.DefaultCategories = input.DefaultCategories
	out.SHA256 = "no_check"
	if !input.IgnoreHash {
		out.SHA256 = strings.ToLower(selectedInstaller.InstallerSha256) // maintain consistency with darwin outputs SHAs
	}
	out.Version = m.PackageVersion
	publisher := l.Publisher
	if input.ProgramPublisher != "" {
		publisher = input.ProgramPublisher
	}
	name := l.PackageName
	if input.UniqueIdentifier != "" {
		name = input.UniqueIdentifier
	}

	out.Queries = setUpExistsQuery(input.FuzzyMatchName, name, publisher)
	if input.ExistsQuery != "" {
		out.Queries.Exists = input.ExistsQuery
	}
	processedUninstallScript, err := preProcessUninstallScript(uninstallScript, productCode)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "pre-processing uninstall script")
	}
	out.UninstallScript = processedUninstallScript
	out.UninstallScriptRef = maintained_apps.GetScriptRef(out.UninstallScript)
	out.Frozen = input.Frozen

	if err := external_refs.EnrichManifest(&out); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "enriching manifest")
	}

	// The patch policy normally compares osquery's reported version against the
	// winget PackageVersion. Some installers report a registry DisplayVersion in a
	// different format (e.g. python.org reports "3.14.5150.0" for "3.14.5"), which
	// breaks version_compare ordering. When opted in, compare against the
	// DisplayVersion so the patch policy flags outdated installs correctly.
	patchVersion := out.Version
	if input.UseDisplayVersionForPatch || input.UseDisplayVersionWhenListed {
		displayVersion := firstDisplayVersion(selectedInstaller.AppsAndFeaturesEntries)
		if displayVersion == "" {
			displayVersion = firstDisplayVersion(m.AppsAndFeaturesEntries)
		}
		switch {
		case displayVersion != "":
			patchVersion = displayVersion
		case input.UseDisplayVersionForPatch:
			return nil, ctxerr.New(ctx, "use_display_version_for_patch is set but no DisplayVersion found in winget manifest")
		}
	}

	// A portable app has no installer to register it, so its install script registers
	// the version itself. It has to be the one the patch policy compares against.
	out.InstallScript, err = preProcessInstallScript(installScript, patchVersion)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "pre-processing install script")
	}
	if len(input.CloseAndReopenPaths) > 0 {
		out.InstallScript, err = wrapCloseAndReopen(out.InstallScript, input.CloseAndReopenPaths, input.ReopenArguments)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "wrapping install script to close and reopen the app")
		}
	} else if input.ReopenArguments != "" {
		return nil, ctxerr.New(ctx, "reopen_arguments requires close_and_reopen_paths")
	}
	out.InstallScriptRef = maintained_apps.GetScriptRef(out.InstallScript)

	// create patch policy
	out.Queries.Patched, err = patch_policy.GenerateQueryForManifest(patch_policy.PolicyData{
		Platform:    "windows",
		Version:     patchVersion,
		ExistsQuery: out.Queries.Exists,
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating patch policy")
	}
	// Devin Desktop upgrades the machine-wide Windsurf install in place (same Inno AppId), so a
	// host still registering "Windsurf" is outdated. The exists query stays on "Devin" so that
	// automatic install also targets those hosts.
	if input.Slug == "devin-desktop/windows" {
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM programs WHERE publisher = 'Codeium' AND (name = 'Windsurf' OR (name = 'Devin' AND version_compare(version, '%s') < 0)));",
			escapeSQLParam(patchVersion))
	}
	// New KiCad majors install next to older copies instead of replacing them, so a host is
	// patched once any copy is current.
	if input.Slug == "kicad/windows" {
		installed := strings.TrimSuffix(strings.TrimSpace(out.Queries.Exists), ";")
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (%s) OR EXISTS (%s AND version_compare(version, '%s') >= 0);",
			installed, installed, escapeSQLParam(patchVersion))
	}

	out.Queries.Open, err = windowsOpenQuery(out.Name, input.OpenProcessNames, input.OpenProcessNamePrefix)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating open query")
	}
	// These executables also ship inside other software (every Python build runs python.exe,
	// Adobe Creative Cloud runs its own node.exe, Zoom Workplace runs zoom.exe), so match only
	// this app's install dir: another copy running shouldn't block its updates.
	switch input.Slug {
	// Rockstar Games Launcher also runs as Launcher.exe.
	case "devolutions-launcher/windows":
		out.Queries.Open = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) IN ('launcher.exe','launcher_x64.exe','launcher_arm64.exe') AND LOWER(path) LIKE '%\devolutions\launcher\%');`
	// Everything's indexing service runs the same exe with -svc, so it's always running.
	case "everything/windows":
		out.Queries.Open = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) = 'everything.exe' AND cmdline NOT LIKE '%-svc%');`
	// Greenfoot.exe only launches its bundled javaw.exe and exits.
	case "greenfoot/windows":
		out.Queries.Open = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) IN ('greenfoot.exe','java.exe','javaw.exe') AND LOWER(path) LIKE '%\greenfoot\%');`
	case "nodejs/windows", "nodejs-22/windows", "nodejs-24/windows",
		"nodejs-arm64/windows", "nodejs-22-arm64/windows", "nodejs-24-arm64/windows":
		out.Queries.Open = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) = 'node.exe' AND LOWER(path) LIKE '%\nodejs\node.exe');`
	case "python-3.13/windows":
		out.Queries.Open = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) IN ('python.exe','pythonw.exe') AND LOWER(path) LIKE '%\python313\%');`
	case "python-3.13-arm64/windows":
		out.Queries.Open = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) IN ('python.exe','pythonw.exe') AND LOWER(path) LIKE '%\python313-arm64\%');`
	case "python-3.14/windows":
		out.Queries.Open = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) IN ('python.exe','pythonw.exe') AND LOWER(path) LIKE '%\python314\%');`
	case "zoom-vdi-universal-plugin/windows", "zoom-vdi-universal-plugin-arm64/windows":
		out.Queries.Open = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) IN ('zoom.exe','cpthost.exe','airhost.exe','aomhost64.exe') AND LOWER(path) LIKE '%\zoomvdiuniversalplugin\%');`
	case "zoom-vdi-workplace/windows":
		out.Queries.Open = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) IN ('zoom.exe','cpthost.exe','airhost.exe','aomhost64.exe') AND LOWER(path) LIKE '%\zoomvdi\bin\%');`
	}

	// arm64 builds can't run on x64 hosts, so their policies must pass there. The open
	// query stays as-is: it only runs on a host already queued for the install.
	if input.InstallerArch == "arm64" {
		out.Queries.Exists = patch_policy.ScopeToWindowsARM(out.Queries.Exists)
		out.Queries.Patched = patch_policy.ScopeToWindowsARM(out.Queries.Patched)
	}

	return &out, nil
}

func escapeSQLParam(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

var likeWildcardEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// windowsOpenQuery returns the "app is open" query: a row only when no matching process
// runs. Without an override it matches a process named "<name>.exe".
func windowsOpenQuery(name string, processNames []string, processNamePrefix string) (string, error) {
	if len(processNames) > 0 && processNamePrefix != "" {
		return "", errors.New("open_process_names and open_process_name_prefix can't both be set")
	}
	var predicate string
	switch {
	case processNamePrefix != "":
		prefix := strings.ToLower(strings.TrimSpace(processNamePrefix))
		if prefix == "" {
			return "", errors.New("open_process_name_prefix is blank")
		}
		// % and _ are LIKE wildcards; escape them so the prefix matches literally.
		literal := likeWildcardEscaper.Replace(prefix)
		predicate = fmt.Sprintf("LIKE '%s%%'", escapeSQLParam(literal))
		if literal != prefix {
			predicate += ` ESCAPE '\'`
		}
	case len(processNames) > 0:
		quoted := make([]string, 0, len(processNames))
		for _, n := range processNames {
			n = strings.ToLower(strings.TrimSpace(n))
			if n == "" {
				return "", errors.New("open_process_names contains a blank name")
			}
			quoted = append(quoted, "'"+escapeSQLParam(n)+"'")
		}
		if len(quoted) == 1 {
			predicate = "= " + quoted[0]
		} else {
			predicate = "IN (" + strings.Join(quoted, ",") + ")"
		}
	default:
		return patch_policy.GenerateOpenQuery("windows", "", name), nil
	}
	return fmt.Sprintf("SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) %s);", predicate), nil
}

// firstDisplayVersion returns the first non-empty DisplayVersion from a set of
// AppsAndFeaturesEntries, or "" if none is present.
func firstDisplayVersion(entries []appsAndFeaturesEntries) string {
	for _, fe := range entries {
		if v := strings.TrimSpace(fe.DisplayVersion); v != "" {
			return v
		}
	}
	return ""
}

func setUpExistsQuery(fuzzy fuzzyMatch, name string, publisher string) maintained_apps.FMAQueries {
	// TODO - consider UpgradeCode here?
	return maintained_apps.FMAQueries{
		Exists: fmt.Sprintf("SELECT 1 FROM programs WHERE %s AND publisher = '%s';",
			fuzzy.nameCondition(name), escapeSQLParam(publisher)),
	}
}

func buildUpgradeCodeBasedUninstallScript(upgradeCode string) (string, error) {
	if err := file.ValidatePackageIdentifiers(nil, upgradeCode); err != nil {
		return "", err
	}
	return file.UpgradeCodeRegex.ReplaceAllString(file.UninstallMsiWithUpgradeCodeScript, fmt.Sprintf("'%s'${suffix}", upgradeCode)), nil
}

func preProcessUninstallScript(uninstallScript, productCode string) (string, error) {
	if productCode == "" {
		return uninstallScript, nil
	}
	if err := file.ValidatePackageIdentifiers([]string{productCode}, ""); err != nil {
		return "", err
	}
	code := fmt.Sprintf("'%s'", productCode)
	return file.PackageIDRegex.ReplaceAllString(uninstallScript, fmt.Sprintf("%s${suffix}", code)), nil
}

// packageVersionRegex matches the $PACKAGE_VERSION placeholder in a custom install script,
// along with any quotes around it: the replacement brings its own.
var packageVersionRegex = regexp.MustCompile(`"\$PACKAGE_VERSION"|"\$\{PACKAGE_VERSION\}"|'\$PACKAGE_VERSION'|'\$\{PACKAGE_VERSION\}'|\$\{PACKAGE_VERSION\}|\$PACKAGE_VERSION\b`)

// embeddableVersionRegex is what a version must look like to be written into a script
// that runs as SYSTEM: nothing that could close the quoted string it's placed in.
var embeddableVersionRegex = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]*$`)

// preProcessInstallScript replaces $PACKAGE_VERSION with the single-quoted version.
func preProcessInstallScript(installScript, version string) (string, error) {
	if !packageVersionRegex.MatchString(installScript) {
		return installScript, nil
	}
	if !embeddableVersionRegex.MatchString(version) {
		return "", fmt.Errorf("version %q can't be embedded in the install script", version)
	}
	return packageVersionRegex.ReplaceAllLiteralString(installScript, "'"+version+"'"), nil
}

//go:embed close_and_reopen.ps1
var closeAndReopenScript string

// appPathRegex requires a full path, so that a pattern can't match an unrelated app with the
// same filename. The only wildcard it allows is * in a folder name.
var appPathRegex = regexp.MustCompile(`(?i)^(%[a-z()0-9]+%|[a-z]:)(\\[^\\/:"?<>|\[\]` + "`" + `]+)*\\[^\\/:"?<>|\[\]` + "`" + `*]+\.exe$`)

// wrapCloseAndReopen returns installScript wrapped in a script that closes the app if it's
// open, and reopens it for the same user after the install.
func wrapCloseAndReopen(installScript string, appPaths []string, reopenArguments string) (string, error) {
	quoted := make([]string, 0, len(appPaths))
	for _, p := range appPaths {
		if !appPathRegex.MatchString(p) {
			return "", fmt.Errorf("close_and_reopen_paths: %q must be the full path of an .exe file", p)
		}
		quoted = append(quoted, quotePowerShell(p))
	}
	return strings.NewReplacer(
		"__APP_PATHS__", strings.Join(quoted, ", "),
		"__REOPEN_ARGUMENTS__", quotePowerShell(reopenArguments),
		"__INSTALL_SCRIPT__", strings.TrimSpace(installScript),
	).Replace(closeAndReopenScript), nil
}

// PowerShell also ends a single-quoted string at a curly single quote.
var powerShellQuoteEscaper = strings.NewReplacer(
	"'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019", "\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b",
)

func quotePowerShell(s string) string {
	return "'" + powerShellQuoteEscaper.Replace(s) + "'"
}

// these are installer types that correspond to software vendors, not the actual installer type
// (like exe or msi).
var vendorTypes = map[string]struct{}{
	installerTypeWix:      {},
	installerTypeNullSoft: {},
	installerTypeInno:     {},
}

func isVendorType(installerType string) bool {
	_, ok := vendorTypes[installerType]
	return ok
}

// isResolvedType reports whether a manifest InstallerType says what kind of file the
// installer is. Vendor types and "portable" (which manifests sometimes mislabel an exe
// as) don't, so the caller falls back to the URL extension.
func isResolvedType(installerType string) bool {
	return installerType != "" && !isVendorType(installerType) && installerType != installerTypePortable
}

var fileTypes = map[string]struct{}{
	installerTypeMSI:  {},
	installerTypeMSIX: {},
	installerTypeExe:  {},
	installerTypeZip:  {},
}

func isFileType(installerType string) bool {
	_, ok := fileTypes[installerType]
	return ok
}

// installerURLExt returns the file extension of an installer URL, without the dot.
// SourceForge URLs can end in "/download" after the file name, which would hide it.
func installerURLExt(installerURL string) string {
	return strings.Trim(filepath.Ext(strings.TrimSuffix(installerURL, "/download")), ".")
}

// normalizeSourceForgeURL appends the "/download" segment that SourceForge's
// project file URLs need in order to serve the file itself.
//
// A bare https://sourceforge.net/projects/<p>/files/<path> URL returns a 200
// with an HTML landing page for non-browser clients, so Fleet would download
// that page instead of the installer. Only the ".../download" form redirects to
// a mirror and returns the binary. Some winget manifests already carry the
// suffix (WinSCP) and some don't (CrystalDiskMark), so normalize here rather
// than depending on the manifest author.
func normalizeSourceForgeURL(installerURL string) string {
	u, err := url.Parse(installerURL)
	if err != nil {
		return installerURL
	}

	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if host != "sourceforge.net" {
		// downloads.sourceforge.net serves files directly and takes no suffix.
		return installerURL
	}

	// Only project file paths need this; leave anything else alone.
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 4 || parts[0] != "projects" || parts[2] != "files" {
		return installerURL
	}
	if parts[len(parts)-1] == "download" {
		return installerURL
	}

	u.Path = path.Join(u.Path, "download")
	return u.String()
}

// fuzzyMatch supports three JSON representations:
//   - false (or omitted): exact match on programs.name
//   - true: automatic LIKE pattern  "name LIKE '<unique_identifier> %'"
//   - "<pattern>": a custom LIKE pattern used verbatim, e.g. "Mozilla Firefox % ESR %"
type fuzzyMatch struct {
	Enabled bool   // true when the JSON value is the boolean `true`
	Custom  string // non-empty when the JSON value is a string pattern
}

func (f *fuzzyMatch) UnmarshalJSON(data []byte) error {
	// Try boolean first (handles true, false, and omitted-via-zero-value).
	var b bool
	if err := json.Unmarshal(data, &b); err == nil {
		f.Enabled = b
		f.Custom = ""
		return nil
	}
	// Try string.
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		f.Custom = s
		f.Enabled = s != ""
		return nil
	}
	return fmt.Errorf("fuzzy_match_name must be a boolean or a string, got %s", string(data))
}

func (f *fuzzyMatch) nameCondition(name string) string {
	if f.Custom != "" {
		return fmt.Sprintf("name LIKE '%s'", escapeSQLParam(f.Custom))
	}
	if f.Enabled {
		return fmt.Sprintf("name LIKE '%s %%'", escapeSQLParam(name))
	}
	return fmt.Sprintf("name = '%s'", escapeSQLParam(name))
}

type inputApp struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
	// PackageIdentifier is the identifier used by winget. It's composed of a vendor part (e.g.
	// AgileBits) and an app part (e.g. 1Password), joined by a "."
	PackageIdentifier string `json:"package_identifier"`
	// LatestInstallerURL replaces winget as the source for apps whose winget package
	// stopped updating: a vendor link that redirects to the current versioned msi or exe.
	// The version is the installer's ProductVersion, and a new release is picked up when
	// the redirect target changes. Set it instead of PackageIdentifier.
	LatestInstallerURL string `json:"latest_installer_url"`
	// The value matching programs.name for the primary app package in osquery
	UniqueIdentifier    string     `json:"unique_identifier"`
	InstallScriptPath   string     `json:"install_script_path"`
	UninstallScriptPath string     `json:"uninstall_script_path"`
	InstallerArch       string     `json:"installer_arch"`
	InstallerType       string     `json:"installer_type"`
	InstallerScope      string     `json:"installer_scope"`
	InstallerLocale     string     `json:"installer_locale"`
	ProgramPublisher    string     `json:"program_publisher"`
	UninstallType       string     `json:"uninstall_type"`
	FuzzyMatchName      fuzzyMatch `json:"fuzzy_match_name"`
	// NestedInstallerType picks among zip installers that differ only by what the zip
	// holds (e.g. Paint.NET ships "exe" and "wix" zips for the same arch and scope).
	NestedInstallerType string `json:"nested_installer_type"`
	// ExistsQuery overrides the default programs-table exists query (e.g. portable zip installs).
	ExistsQuery string `json:"exists_query,omitempty"`
	// OpenProcessNames lists the process names the "app is open" query matches (e.g.
	// ["studio64.exe"]) for apps whose process isn't "<name>.exe". OpenProcessNamePrefix
	// instead matches any process whose name starts with it (e.g. "onedrive"). Set at most one.
	OpenProcessNames      []string `json:"open_process_names"`
	OpenProcessNamePrefix string   `json:"open_process_name_prefix"`
	// CloseAndReopenPaths makes the install script close the app if it's open and reopen it
	// for the same user afterward. It lists the full paths of the .exe that the installer
	// replaces.
	CloseAndReopenPaths []string `json:"close_and_reopen_paths"`
	// ReopenArguments are the command-line arguments to reopen the app with. MSIX apps
	// ignore them.
	ReopenArguments string `json:"reopen_arguments"`
	// UseDisplayVersionForPatch makes the patch policy compare against the
	// installer's registry DisplayVersion (from AppsAndFeaturesEntries) instead of
	// the winget PackageVersion. Needed when the registry version format differs
	// from the marketing version in a way that breaks version_compare ordering
	// (e.g. python.org installers report "3.14.5150.0" for version "3.14.5").
	UseDisplayVersionForPatch bool `json:"use_display_version_for_patch"`
	// UseDisplayVersionWhenListed is UseDisplayVersionForPatch for apps whose registry
	// version only sometimes differs: winget lists a DisplayVersion only when it
	// differs from PackageVersion, so a manifest without one keeps PackageVersion.
	// (MySQL Workbench's 26.10.0.1 hotfix registers 26.10.1.)
	UseDisplayVersionWhenListed bool `json:"use_display_version_when_listed"`
	// Whether to use "no_check" instead of the app's hash (e.g. for non-pinned download URLs)
	IgnoreHash bool `json:"ignore_hash"`
	// IgnoreUpgradeCode leaves the MSI UpgradeCode out of the manifest, for apps that mint
	// a new one every build (e.g. QGIS). Fleet resolves a Windows FMA's software title by
	// its upgrade code, so a per-build code would move the app to a new title on each update.
	IgnoreUpgradeCode bool     `json:"ignore_upgrade_code"`
	DefaultCategories []string `json:"default_categories"`
	Frozen            bool     `json:"frozen"`
	PatchPolicyPath   string   `json:"patch_policy_path"`
	// RequiresClientOS marks installers that refuse to run on Windows Server
	// SKUs (e.g. Dell Display and Peripheral Manager). The ingester ignores it;
	// CI (.github/scripts/partition-fma-apps.sh) reads it to route validation to
	// the windows-11-arm runner, the only GitHub-hosted client-OS Windows runner.
	RequiresClientOS bool `json:"requires_client_os"`
}

type installerManifest struct {
	PackageIdentifier      string                   `yaml:"PackageIdentifier"`
	PackageVersion         string                   `yaml:"PackageVersion"`
	Installers             []installer              `yaml:"Installers"`
	InstallerType          string                   `yaml:"InstallerType"`
	NestedInstallerType    string                   `yaml:"NestedInstallerType,omitempty"`
	AppsAndFeaturesEntries []appsAndFeaturesEntries `yaml:"AppsAndFeaturesEntries,omitempty"`
	ProductCode            string                   `yaml:"ProductCode"`
	Scope                  string                   `yaml:"Scope"`
}

type installer struct {
	Architecture string `yaml:"Architecture"`
	// InstallerType is the filetype of the installer. Either "exe" or "msi".
	InstallerType          string                   `yaml:"InstallerType"`
	NestedInstallerType    string                   `yaml:"NestedInstallerType,omitempty"`
	Scope                  string                   `yaml:"Scope"`
	InstallerURL           string                   `yaml:"InstallerUrl"`
	InstallerSha256        string                   `yaml:"InstallerSha256"`
	InstallModes           []string                 `yaml:"InstallModes,omitempty"`
	InstallerSwitches      installerSwitches        `yaml:"InstallerSwitches,omitempty"`
	ProductCode            string                   `yaml:"ProductCode"`
	PackageFamilyName      string                   `yaml:"PackageFamilyName"`
	AppsAndFeaturesEntries []appsAndFeaturesEntries `yaml:"AppsAndFeaturesEntries,omitempty"`
	InstallerLocale        string                   `yaml:"InstallerLocale"`
}
type installerSwitches struct {
	Silent             string `yaml:"Silent"`
	SilentWithProgress string `yaml:"SilentWithProgress"`
}

type appsAndFeaturesEntries struct {
	Publisher      string `yaml:"Publisher"`
	ProductCode    string `yaml:"ProductCode"`
	UpgradeCode    string `yaml:"UpgradeCode"`
	DisplayVersion string `yaml:"DisplayVersion"`
}

type localeManifest struct {
	PackageIdentifier   string   `yaml:"PackageIdentifier"`
	PackageVersion      string   `yaml:"PackageVersion"`
	PackageLocale       string   `yaml:"PackageLocale"`
	Publisher           string   `yaml:"Publisher"`
	PublisherURL        string   `yaml:"PublisherUrl"`
	PublisherSupportURL string   `yaml:"PublisherSupportUrl"`
	PrivacyURL          string   `yaml:"PrivacyUrl"`
	Author              string   `yaml:"Author"`
	PackageName         string   `yaml:"PackageName"`
	PackageURL          string   `yaml:"PackageUrl"`
	License             string   `yaml:"License"`
	LicenseURL          string   `yaml:"LicenseUrl"`
	Copyright           string   `yaml:"Copyright"`
	CopyrightURL        string   `yaml:"CopyrightUrl"`
	ShortDescription    string   `yaml:"ShortDescription"`
	Description         string   `yaml:"Description"`
	Tags                []string `yaml:"Tags"`
	PurchaseURL         string   `yaml:"PurchaseUrl"`
	ManifestType        string   `yaml:"ManifestType"`
	ManifestVersion     string   `yaml:"ManifestVersion"`
}

const (
	machineScope          = "machine"
	userScope             = "user"
	installerTypeMSI      = "msi"
	installerTypeMSIX     = "msix"
	installerTypeExe      = "exe"
	installerTypeZip      = "zip"
	installerTypeWix      = "wix"
	installerTypeNullSoft = "nullsoft"
	installerTypeInno     = "inno"
	installerTypeBurn     = "burn"
	installerTypePortable = "portable"
	arch64Bit             = "x64"
	arch32Bit             = "x86"
)
