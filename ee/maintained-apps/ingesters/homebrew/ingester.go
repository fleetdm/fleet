package homebrew

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
	external_refs "github.com/fleetdm/fleet/v4/ee/maintained-apps/ingesters/homebrew/external_refs"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/pkg/patch_policy"
	"github.com/fleetdm/fleet/v4/pkg/retry"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
)

func IngestApps(ctx context.Context, logger *slog.Logger, inputsPath, slugFilter string) ([]*maintained_apps.FMAManifestApp, error) {
	logger.InfoContext(ctx, "starting homebrew app data ingestion")
	// Read from our list of apps we should be ingesting
	files, err := os.ReadDir(inputsPath)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "reading homebrew input data directory")
	}

	i := &brewIngester{
		baseURL:          baseBrewAPIURL,
		buildhubURL:      buildhubAPIURL,
		logger:           logger,
		client:           fleethttp.NewClient(fleethttp.WithTimeout(10 * time.Second)),
		retryInterval:    2 * time.Second,
		retryMaxAttempts: 5,
	}

	var manifestApps []*maintained_apps.FMAManifestApp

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
			return nil, ctxerr.WrapWithData(ctx, err, "reading app input file", map[string]any{"fileName": f.Name()})
		}

		var input inputApp
		if err := json.Unmarshal(fileBytes, &input); err != nil {
			return nil, ctxerr.WrapWithData(ctx, err, "unmarshal app input file", map[string]any{"fileName": f.Name()})
		}

		if input.Token == "" && input.Formula == "" {
			return nil, ctxerr.NewWithData(ctx, "missing token for app", map[string]any{"fileName": f.Name()})
		}

		if input.UniqueIdentifier == "" {
			return nil, ctxerr.NewWithData(ctx, "missing unique identifier for app", map[string]any{"fileName": f.Name()})
		}

		if input.Name == "" {
			return nil, ctxerr.NewWithData(ctx, "missing name for app", map[string]any{"fileName": f.Name()})
		}

		if slugFilter != "" && !strings.Contains(input.Slug, slugFilter) {
			continue
		}

		i.logger.InfoContext(ctx, "ingesting homebrew app", "name", input.Name)

		outApp, err := i.ingestOne(ctx, input)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "ingesting homebrew app")
		}

		manifestApps = append(manifestApps, outApp)

	}

	return manifestApps, nil
}

const (
	baseBrewAPIURL = "https://formulae.brew.sh/api/"
	// buildhubAPIURL is Mozilla's build metadata search API.
	buildhubAPIURL = "https://buildhub.moz.tools/api/search"
)

type brewIngester struct {
	baseURL     string
	buildhubURL string
	logger      *slog.Logger
	client      *http.Client

	// retryInterval and retryMaxAttempts control retries of transient brew API
	// failures (network errors and 5xx/429 responses). formulae.brew.sh is
	// served by GitHub Pages, which intermittently returns 503s; without
	// retries a single blip aborts the whole ingestion run. Defaults are set in
	// IngestApps; tests override them to keep runs fast.
	retryInterval    time.Duration
	retryMaxAttempts int
}

// transientErr wraps a brew API failure that is worth retrying (a network error
// or a 5xx/429 server response). Non-transient failures (404, other 4xx) are
// returned unwrapped so the retry loop gives up immediately.
type transientErr struct{ err error }

func (e *transientErr) Error() string { return e.err.Error() }
func (e *transientErr) Unwrap() error { return e.err }

func (i *brewIngester) ingestOne(ctx context.Context, input inputApp) (*maintained_apps.FMAManifestApp, error) {
	if err := validateCLIInput(input); err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "invalid input for %s", input.Slug)
	}

	fetch := i.fetchCask
	if input.Formula != "" {
		fetch = i.fetchFormula
	}
	cask, err := fetch(ctx, input)
	if err != nil {
		return nil, err
	}
	source := cmp.Or(input.Token, input.Formula)
	if input.isCLI() {
		// The scripts for an app detected by receipt don't copy, quit or relaunch a bundle.
		for _, artifact := range cask.Artifacts {
			if len(artifact.App) > 0 {
				return nil, ctxerr.Errorf(ctx, "cask %s installs an app bundle, so it can't be detected by package receipt", source)
			}
		}
	}

	out := &maintained_apps.FMAManifestApp{}

	// validate required fields
	if len(cask.Name) == 0 || cask.Name[0] == "" {
		return nil, ctxerr.Errorf(ctx, "missing name for cask %s", source)
	}
	if cask.Token == "" {
		return nil, ctxerr.Errorf(ctx, "missing token for cask %s", source)
	}
	if cask.Version == "" {
		return nil, ctxerr.Errorf(ctx, "missing version for cask %s", source)
	}
	if cask.URL == "" {
		return nil, ctxerr.Errorf(ctx, "missing URL for cask %s", source)
	}
	_, err = url.Parse(cask.URL)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "parse URL for cask %s", source)
	}

	out.Name = input.Name
	out.Version = strings.Split(cask.Version, ",")[0]
	if input.Token == "lm-studio" {
		// App reports "0.4.26+4"; the cask says "0.4.26,4".
		out.Version = strings.ReplaceAll(cask.Version, ",", "+")
	}
	if input.Token == "desktoppr" {
		// The pkg's receipt says "0.5-218"; the cask says "0.5,218".
		out.Version = strings.ReplaceAll(cask.Version, ",", "-")
	}
	out.InstallerURL = cask.URL
	out.UniqueIdentifier = input.UniqueIdentifier
	out.SHA256 = cask.SHA256
	out.Queries = maintained_apps.FMAQueries{Exists: fmt.Sprintf("SELECT 1 FROM apps WHERE bundle_identifier = '%s';", out.UniqueIdentifier)}
	if input.Token == "swiftdialog" {
		// Orbit installs swiftDialog v2.5.6 for setup experience, MDM migration, or enrollment
		// profile renewal; don't treat orbit's copy as the installed app for install or patch status.
		// The patch policy generated below inherits this exclusion.
		out.Queries.Exists = fmt.Sprintf(
			"SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND path != '/opt/orbit/bin/swiftDialog/macos/stable/Dialog.app';",
			out.UniqueIdentifier,
		)
	}
	if pathFilter, ok := qgisPathFilters[input.Token]; ok {
		out.Queries.Exists = fmt.Sprintf("SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND %s;", out.UniqueIdentifier, pathFilter)
	}
	if input.Token == "chatgpt" {
		// The patch policy generated below inherits this match.
		out.Queries.Exists = fmt.Sprintf("SELECT 1 FROM apps WHERE %s;", chatGPTBundleMatch(""))
	}
	if input.Token == "adobe-acrobat-reader" {
		// Adobe's updater can replace Reader with its single Acrobat app
		// (com.adobe.Acrobat.Pro). Reader's installer refuses to run while that
		// app is present, so count it as installed or the install policy retries
		// forever. A separately installed Acrobat doesn't set the flag and
		// coexists with Reader.
		out.Queries.Exists = fmt.Sprintf(
			"SELECT 1 FROM apps WHERE bundle_identifier = '%s' OR (bundle_identifier = 'com.adobe.Acrobat.Pro' AND EXISTS (SELECT 1 FROM plist WHERE path = '%s' AND key = 'bIsSingleClientApp' AND value IN ('1', 'true')));",
			out.UniqueIdentifier, adobeSingleAppInstallerPlist,
		)
	}
	out.Slug = input.Slug
	out.DefaultCategories = input.DefaultCategories

	var installScript, uninstallScript string

	switch input.InstallScriptPath {
	case "":
		if len(input.Binaries) > 0 {
			installScript, err = cliInstallScript(input, &cask, out.Version)
		} else {
			installScript, err = installScriptForApp(input, &cask)
		}
		if err != nil {
			return nil, ctxerr.WrapWithData(ctx, err, "generating install script for maintained app", map[string]any{"unique_identifier": input.UniqueIdentifier})
		}
	default:
		scriptBytes, err := os.ReadFile(input.InstallScriptPath)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "reading provided install script file")
		}

		installScript = string(scriptBytes)
	}

	switch input.UninstallScriptPath {
	case "":
		if err := validateQuitIDs(&cask); err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "invalid uninstall quit for cask %s", input.Token)
		}

		if len(input.PreUninstallScripts) != 0 {
			cask.PreUninstallScripts = input.PreUninstallScripts
		}

		if len(input.PostUninstallScripts) != 0 {
			cask.PostUninstallScripts = input.PostUninstallScripts
		}

		uninstallScript = uninstallScriptForApp(input, &cask)
	default:
		if len(input.PreUninstallScripts) != 0 {
			return nil, ctxerr.New(ctx, "cannot provide pre-uninstall scripts if uninstall script is provided")
		}

		if len(input.PostUninstallScripts) != 0 {
			return nil, ctxerr.New(ctx, "cannot provide post-uninstall scripts if uninstall script is provided")
		}

		scriptBytes, err := os.ReadFile(input.UninstallScriptPath)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "reading provided uninstall script file")
		}

		uninstallScript = string(scriptBytes)
	}

	out.InstallScript = installScript
	out.UninstallScript = uninstallScript

	out.UninstallScriptRef = maintained_apps.GetScriptRef(out.UninstallScript)
	out.InstallScriptRef = maintained_apps.GetScriptRef(out.InstallScript)
	out.Frozen = input.Frozen

	caskVersion := out.Version
	external_refs.EnrichManifest(out)

	if input.Token == "parsec" {
		// The cask version ("150-105c") names the parsecd dylib that Parsec.app
		// downloads and updates by itself; the app bundle (what the apps table
		// reports) only changes when Parsec republishes the pkg. Version by the
		// bundle inside the installer so the patch policy can pass.
		version, err := external_refs.ParsecPackageAppVersion(ctx, out.InstallerURL)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "reading Parsec app version from installer")
		}
		out.Version = version
	}

	if input.Token == "cisco-jabber" {
		version, err := external_refs.CiscoJabberPackageVersion(ctx, out.InstallerURL)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "reading Cisco Jabber version from installer")
		}
		out.Version = version
	}

	patchedScope := out.Queries.Exists
	switch input.Token {
	case "qgis":
		// QGIS LTR is a separate FMA that installs the same bundle identifier at
		// this path. It's always an older release series than QGIS, and its own
		// patch policy checks it.
		patchedScope = fmt.Sprintf("SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND path != '%s';", out.UniqueIdentifier, qgisLTRAppPath)
	case "qgis@ltr":
		// Every QGIS release series is at or above LTR's, so any older copy is stale.
		patchedScope = fmt.Sprintf("SELECT 1 FROM apps WHERE bundle_identifier = '%s';", out.UniqueIdentifier)
	}

	// create patch policy
	out.Queries.Patched, err = patch_policy.GenerateQueryForManifest(patch_policy.PolicyData{
		Platform:           "darwin",
		Version:            out.Version,
		ExistsQuery:        patchedScope,
		ParenthesizedBuild: input.ParenthesizedBuildVersion,
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating patch policy")
	}
	if input.Token == "docker-desktop" {
		// Docker's updater renames Docker.app to Docker.app.back while it applies an
		// update, and moves a backup it can't delete to Docker.app.back.orphaned-<ns>.
		// Both carry the old version; exclude them (and anything nested in them) from
		// patch status. The install and uninstall scripts delete them.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND path NOT LIKE '/Applications/Docker.app.back' AND path NOT LIKE '/Applications/Docker.app.back/%%' AND path NOT LIKE '/Applications/Docker.app.back.orphaned-%%' AND version_compare(bundle_short_version, '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "microsoft-edge" {
		// Edge's auto-updater keeps a Microsoft Edge.app per version under
		// "<root>/Library/Application Support/Microsoft/EdgeUpdater/apps/msedge-*/"
		// (system-wide and per-user), older ones included. That's the vendor's own
		// update folder, so it's skipped here; the install and uninstall scripts
		// delete the copies in it.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND path NOT LIKE '%%/Library/Application Support/Microsoft/EdgeUpdater/%%' AND version_compare(bundle_short_version, '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "microsoft-copilot" {
		// EdgeUpdater keeps a Copilot.app for each version it applies under
		// "/Library/Application Support/Microsoft/EdgeUpdater/apps/mscopilot-<channel>/<version>/"
		// and never removes older ones. That's EdgeUpdater's own update folder, so
		// exclude it; the install and uninstall scripts delete the old versions there.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND path NOT LIKE '/Library/Application Support/Microsoft/EdgeUpdater/apps/mscopilot-%%' AND version_compare(bundle_short_version, '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "webex" {
		// Webex's auto-updater stages full Webex.app bundles under
		// "~/Library/Application Support/Cisco Spark/Webexteams_upgrades_*" and can
		// leave older ones behind. That's the vendor's own update folder, so it's
		// skipped here; the install and uninstall scripts delete the copies in it.
		// Match from /Library so any home directory location works; ESCAPE keeps the
		// underscores literal (they are single-character wildcards in LIKE).
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND path NOT LIKE '%%/Library/Application Support/Cisco Spark/Webexteams\\_upgrades\\_%%' ESCAPE '\\' AND version_compare(bundle_short_version, '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "teleport-suite" {
		// Teleport's client-tools auto-updater caches tsh.app bundles under
		// ~/.tsh/bin/<uuid>-update-pkg-v2/*.pkg/Payload/; they report the same bundle
		// identifier as /Applications/tsh.app. tsh downloads whatever version the
		// cluster's tools_version names, even an older one, and runs it, so the
		// install script's cleanup can't keep it away: counting it would reinstall
		// Teleport after every tsh run on such clusters. Only raising tools_version
		// fixes it. Only the default tools dir is excluded; TELEPORT_HOME and
		// TELEPORT_TOOLS_DIR overrides are not.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND path NOT LIKE '%%/.tsh/bin/%%' AND version_compare(bundle_short_version, '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "fluidvoice" {
		// FluidVoice's updater keeps copies of the versions it replaced under
		// "~/Library/Application Support/Fluid/RollbackBackups/". That's the vendor's
		// own rollback folder, so it's skipped here; the install and uninstall
		// scripts delete the copies in it.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND path NOT LIKE '%%/Library/Application Support/Fluid/RollbackBackups/%%' AND version_compare(bundle_short_version, '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "sonos" {
		// Sonos versions its cask by build number (matching CFBundleVersion, e.g.
		// "90.0.77070" after SonosVersionTransformer), while bundle_short_version is
		// the unrelated marketing version (e.g. "17.2.3"). Compare bundle_version so
		// patch status reflects the actual installed build.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(bundle_version, '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "i1profiler" {
		// X-Rite versions the cask by CFBundleVersion (e.g. "3.8.7.19247"), while
		// i1Profiler.app's CFBundleShortVersionString is only the marketing version
		// ("3.8.7"), so version_compare(bundle_short_version, <cask version>) < 0 is
		// always true and the default patch policy can never pass. Compare
		// bundle_version so patch status tracks the installed build; software
		// inventory still reports the short version.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(bundle_version, '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "steam" {
		// Steam.app ships without a CFBundleShortVersionString, so osquery's
		// bundle_short_version is empty and version_compare('', '<version>') < 0 is
		// always true — the default patch policy can never pass on a host that has
		// Steam installed. Compare bundle_version (CFBundleVersion, "6.0", which the
		// cask version tracks); that's also the value software inventory falls back
		// to, so patch status and inventory agree.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(bundle_version, '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "wezterm" {
		// WezTerm.app ships a placeholder CFBundleShortVersionString ("0.1.0") and
		// CFBundleVersion ("1") in every release, so no version comparison can work.
		// The input is frozen, so identify the release by its code-directory hashes
		// (arm64, x86_64) for 20240203-110809-5046fc22 instead; any other build
		// counts as outdated.
		out.Queries.Patched = "SELECT 1 FROM signature WHERE path = '/Applications/WezTerm.app' AND cdhash IN ('7e667fe9270e8f3dad1f069eb2516e0c1909ed29', '08b4bb671055310999a7ad18df389cdcffda5c3a');"
	}
	if input.Token == "logitech-g-hub" {
		// lghub.app ships without a CFBundleShortVersionString, so bundle_short_version
		// is empty and the default patch policy can never pass. The cask version
		// matches CFBundleVersion.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(bundle_version, '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "enpass" || input.Token == "gog-galaxy" {
		// The cask version ("6.12.8.2837", GOG Galaxy's "2.1.10.56") is
		// CFBundleShortVersionString ("6.12.8") plus CFBundleVersion ("2837"), so
		// neither column alone compares correctly.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(bundle_short_version || '.' || bundle_version, '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "wechat" {
		// WeChat's CFBundleShortVersionString is three parts ("4.2.0" for cask
		// "4.2.0.16,270352"), so it always sorts below the cask version. Compare
		// CFBundleVersion against the build after the comma instead.
		if m := weChatCaskBuildPattern.FindStringSubmatch(cask.Version); m != nil {
			out.Queries.Patched = fmt.Sprintf(
				"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(bundle_version, '%s') < 0);",
				out.UniqueIdentifier, m[1],
			)
		}
	}
	if input.Token == "munki" {
		// Managed Software Center.app isn't rebuilt on every munkitools release
		// (7.4.0 and 7.4.1 both ship it as 7.4.0.5891), so its version usually lags
		// the cask's. The version must be the app's: Fleet flags "Update available"
		// when inventory reports less than the installer version, which would stick
		// on up-to-date hosts. The patched query compares the core receipt instead,
		// which changes every release. Both come from the installer itself. An
		// installed app with no core receipt counts as outdated, while hosts
		// without Munki still pass.
		versions, err := external_refs.MunkiPackageVersions(ctx, out.InstallerURL)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "reading Munki versions from installer")
		}
		out.Version = versions.App
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM package_receipts WHERE package_id = 'com.googlecode.munki.core' AND version_compare(version, '%s') < 0) AND (EXISTS (SELECT 1 FROM package_receipts WHERE package_id = 'com.googlecode.munki.core') OR NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s'));",
			versions.Core, out.UniqueIdentifier,
		)
	}
	if input.Token == "parsec" {
		// ParsecPackageAppVersion falls back to CFBundleVersion when the bundle has
		// no short version; compare the installed bundle the same way.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(COALESCE(NULLIF(bundle_short_version, ''), bundle_version), '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	switch input.Token {
	case "4k-slideshow-maker", "4k-stogram", "4k-video-downloader", "4k-video-to-mp3", "4k-youtube-to-mp3", "jasp",
		"bitrix24", "chrome-remote-desktop-host", "crossover", "kdenlive", "malwarebytes", "plex-media-server", "sigmaos",
		"axure-rp", "gotomeeting", "macvim-app", "syncmate", "google-earth-pro", "disk-drill", "redcine-x-pro",
		"zoom-for-it-admins", "zoom@government", "zoom-rooms", "cycling74-max", "cursorsense", "steermouse", "royal-tsx":
		// CFBundleVersion carries the full cask version, but CFBundleShortVersionString
		// drops part of it ("26.3" for cask "26.3.5", "0.99" for JASP's "0.99.0.0",
		// "5.28.4" for Malwarebytes' "5.28.4.4244", "6.3" for Disk Drill's "6.3.2326",
		// "65.2" for REDCINE-X PRO's "65.2.1"),
		// which version_compare sorts below the cask version even for x.y.0 releases.
		// Axure RP has no short version, and GoToMeeting's and MacVim's is a marketing
		// version the cask doesn't track. Zoom, Zoom Rooms, Max, CursorSense, and
		// SteerMouse add a build in parentheses ("7.2.5 (90525)", "5.8.2(095C)").
		// Royal TSX reports "26.0.1" for "26.0.1001.0".
		// Compare against caskVersion: a shortener in external_refs may have cut
		// out.Version down to the short version inventory reports, which would let
		// builds within the same short version pass.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(bundle_version, '%s') < 0);",
			out.UniqueIdentifier, caskVersion,
		)
	case "tableau", "tableau-prep":
		// Each Tableau release installs as its own versioned .app (e.g. "Tableau
		// Desktop (Apple silicon) 2026.3.app") and the pkg never removes earlier
		// ones, which users keep to match their Tableau Server version. Treat the
		// host as patched when any installed copy is current, so an upgrade passes
		// without deleting those older releases.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%[1]s') OR EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%[1]s' AND version_compare(bundle_short_version, '%[2]s') >= 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "adobe-acrobat-reader" {
		// Adobe's updater keeps its single Acrobat app current, and installing
		// Reader can't update it, so only Reader's version is checked.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(bundle_short_version, '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "r-app" {
		// R.app's bundle_short_version is a descriptive string rather than a bare
		// version ("R" is duplicated in some builds and not others, e.g.
		// "R 4.5.1 GUI 1.82 High Sierra build" or "R R 4.6.1 GUI 1.83 High Sierra
		// build"), so version_compare can't order it against the cask version
		// directly. Extract the version with REGEX_MATCH before comparing
		// (mirrors the software-inventory fix in MutateSoftwareOnIngestion, which
		// only applies to ingested software rows, not this policy SQL run
		// directly on the host).
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(REGEX_MATCH(bundle_short_version, 'R (?:R )?([0-9]+(?:\\.[0-9]+)+) GUI', 1), '%s') < 0);",
			out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "zen" {
		// Zen ends every version with a channel letter ("1.24b", "1.24.1b"), and
		// version_compare sorts "1.24b" after "1.24.1b", so hosts on the previous
		// release would pass. Strip the letters from both sides before comparing.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(rtrim(bundle_short_version, '%s'), '%s') < 0);",
			out.UniqueIdentifier, zenChannelLetters, strings.TrimRight(out.Version, zenChannelLetters),
		)
	}
	if input.Token == "mindmanager" {
		// MindManager's bundle ID carries the major version (com.mindjet.mindmanager.25,
		// .26, ...), so hosts still on an older major never match the current ID. Flag
		// any major's bundle that's older than the cask version.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier GLOB 'com.mindjet.mindmanager.[0-9][0-9]' AND version_compare(bundle_short_version, '%s') < 0);",
			out.Version,
		)
	}
	if input.Token == "elgato-wave-link" {
		// Wave Link 2 (com.elgato.WaveLink) installs to the same path, so the install
		// replaces it. Flag it as outdated only there, and only on macOS 15+, which
		// Wave Link 3 requires; a copy anywhere else would keep failing the policy.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE (bundle_identifier = '%s' AND version_compare(bundle_short_version, '%s') < 0) OR (bundle_identifier = '%s' AND path = '%s' AND (SELECT major FROM os_version) >= 15));",
			out.UniqueIdentifier, out.Version, waveLink2BundleID, waveLinkAppPath,
		)
	}
	if input.Token == "xquartz" {
		// XQuartz 2.7.x reports org.macosforge.xquartz.X11 from the same path, and the
		// current pkg overwrites it in place, so a legacy install there is outdated.
		// Copies elsewhere aren't flagged because installing can't replace them.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE (bundle_identifier = '%s' AND path = '/Applications/Utilities/XQuartz.app') OR (bundle_identifier = '%s' AND version_compare(bundle_short_version, '%s') < 0));",
			xquartzLegacyBundleID, out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "roboform" {
		// RoboForm 9 reports com.SiberSystems.RoboForm from the same path, as does the
		// installer that RoboForm 10's disk image ships as RoboForm.app. Installing
		// replaces either in place, so both are outdated.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE (bundle_identifier = '%s' AND path = '/Applications/RoboForm.app') OR (bundle_identifier = '%s' AND version_compare(bundle_short_version, '%s') < 0));",
			roboformLegacyBundleID, out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "beaver-notes" {
		// Beaver Notes 4.x reports com.danielerolli.beaver-notes from the same path,
		// and installing replaces it in place, so it's outdated.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE (bundle_identifier = '%s' AND path = '/Applications/Beaver Notes.app') OR (bundle_identifier = '%s' AND version_compare(bundle_short_version, '%s') < 0));",
			beaverNotesLegacyBundleID, out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "loom" {
		// Loom 0.x reports com.loom.desktop from the same path, and installing replaces
		// it in place. Flag it only on macOS 15+, which Loom 2 requires.
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE (bundle_identifier = '%s' AND path = '/Applications/Loom.app' AND (SELECT major FROM os_version) >= 15) OR (bundle_identifier = '%s' AND version_compare(bundle_short_version, '%s') < 0));",
			loomLegacyBundleID, out.UniqueIdentifier, out.Version,
		)
	}
	if input.Token == "firefox@developer-edition" {
		// The bundle reports only the base version ("153.0") for cask version
		// "153.0b13", so compare CFBundleVersion (encodes the build date, resolved
		// via buildhub) to distinguish betas; fall back to a cycle-granular
		// base-version comparison if buildhub is unavailable.
		column := "bundle_version"
		patchVersion, err := i.firefoxDevEditionMacBundleVersion(ctx, out.Version)
		if err != nil {
			i.logger.WarnContext(ctx, "resolving Firefox Developer Edition bundle version failed; patch policy falls back to base-version comparison", "err", err.Error())
			column, patchVersion = "bundle_short_version", firefoxBetaBaseVersion(out.Version)
		}
		out.Queries.Patched = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(%s, '%s') < 0);",
			out.UniqueIdentifier, column, patchVersion,
		)
	}
	if input.Token == "firefox@nightly" {
		// Nightly's CFBundleShortVersionString ("154.0a1") is constant all cycle;
		// derive CFBundleVersion from the cask version's build timestamp for
		// day-level patch status.
		bundleVersion, err := firefoxNightlyMacBundleVersion(cask.Version)
		if err != nil {
			i.logger.WarnContext(ctx, "deriving Firefox Nightly bundle version failed; patch policy falls back to short-version comparison", "err", err.Error())
		} else {
			out.Queries.Patched = fmt.Sprintf(
				"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = '%s' AND version_compare(bundle_version, '%s') < 0);",
				out.UniqueIdentifier, bundleVersion,
			)
		}
	}

	out.Queries.Open = patch_policy.GenerateOpenQuery("darwin", out.UniqueIdentifier, "")
	switch input.Token {
	case "google-chrome", "microsoft-edge", "brave-browser", "vivaldi", "opera", "arc", "comet":
		// Also match the executable in the browser's code sign clone, macOS reports a running Chromium browser there after the browser updates itself while open.
		out.Queries.Open = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps a JOIN processes p ON (p.path = concat(a.path, '/Contents/MacOS/', a.bundle_executable) OR p.path LIKE concat('%%/', a.bundle_identifier, '.code_sign_clone/%%/Contents/MacOS/', a.bundle_executable)) WHERE a.bundle_identifier = '%s' AND a.bundle_executable != '');",
			out.UniqueIdentifier,
		)
	case "kicad":
		// KiCad's editors (PCB Editor, Schematic Editor, ...) can also run as their own apps nested in KiCad.app/Contents/Applications.
		out.Queries.Open = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps a JOIN processes p ON (p.path = concat(a.path, '/Contents/MacOS/', a.bundle_executable) OR p.path LIKE concat(a.path, '/Contents/Applications/%%.app/Contents/MacOS/%%')) WHERE a.bundle_identifier = '%s' AND a.bundle_executable != '');",
			out.UniqueIdentifier,
		)
	case "mindmanager":
		// Match every major's bundle ID, like the patched query, so a running older major
		// defers patching too.
		out.Queries.Open = "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps a JOIN processes p ON p.path = concat(a.path, '/Contents/MacOS/', a.bundle_executable) WHERE a.bundle_identifier GLOB 'com.mindjet.mindmanager.[0-9][0-9]' AND a.bundle_executable != '');"
	case "elgato-wave-link":
		// A running Wave Link 2 defers patching too, since the patched query flags it.
		out.Queries.Open = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps a JOIN processes p ON p.path = concat(a.path, '/Contents/MacOS/', a.bundle_executable) WHERE a.bundle_identifier IN ('%s', '%s') AND a.bundle_executable != '');",
			out.UniqueIdentifier, waveLink2BundleID,
		)
	case "xquartz":
		// The X11 launcher execs X11.sh, which execs the X server, X11.bin.
		out.Queries.Open = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps a JOIN processes p ON p.path IN (concat(a.path, '/Contents/MacOS/', a.bundle_executable), concat(a.path, '/Contents/MacOS/X11.bin')) WHERE a.bundle_identifier IN ('%s', '%s') AND a.bundle_executable != '');",
			out.UniqueIdentifier, xquartzLegacyBundleID,
		)
	case "roboform":
		out.Queries.Open = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps a JOIN processes p ON p.path = concat(a.path, '/Contents/MacOS/', a.bundle_executable) WHERE a.bundle_identifier IN ('%s', '%s') AND a.bundle_executable != '');",
			out.UniqueIdentifier, roboformLegacyBundleID,
		)
	case "beaver-notes":
		out.Queries.Open = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps a JOIN processes p ON p.path = concat(a.path, '/Contents/MacOS/', a.bundle_executable) WHERE a.bundle_identifier IN ('%s', '%s') AND a.bundle_executable != '');",
			out.UniqueIdentifier, beaverNotesLegacyBundleID,
		)
	case "loom":
		out.Queries.Open = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps a JOIN processes p ON p.path = concat(a.path, '/Contents/MacOS/', a.bundle_executable) WHERE a.bundle_identifier IN ('%s', '%s') AND a.bundle_executable != '');",
			out.UniqueIdentifier, loomLegacyBundleID,
		)
	case "karabiner-elements":
		// The pkg's postinstall kills the bundled EventViewer app too.
		out.Queries.Open = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps a JOIN processes p ON p.path = concat(a.path, '/Contents/MacOS/', a.bundle_executable) WHERE a.bundle_identifier IN ('%s', '%s') AND a.bundle_executable != '');",
			out.UniqueIdentifier, karabinerEventViewerBundleID,
		)
	case "druva-insync", "druva-insync@govcloud":
		// The app itself is a launch agent that's always running, so only the
		// client window nested inside it counts as open.
		out.Queries.Open = patch_policy.GenerateOpenQuery("darwin", druvaInSyncClientBundleID, "")
	case "chatgpt":
		out.Queries.Open = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps a JOIN processes p ON p.path = concat(a.path, '/Contents/MacOS/', a.bundle_executable) WHERE (%s) AND a.bundle_executable != '');",
			chatGPTBundleMatch("a."),
		)
	}
	if pathFilter, ok := qgisPathFilters[input.Token]; ok {
		// Only this channel's copy counts as open; the other channel doesn't block its install.
		out.Queries.Open = fmt.Sprintf(
			"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps a JOIN processes p ON p.path = concat(a.path, '/Contents/MacOS/', a.bundle_executable) WHERE a.bundle_identifier = '%s' AND a.%s AND a.bundle_executable != '');",
			out.UniqueIdentifier, pathFilter,
		)
	}

	if input.isCLI() {
		// The install script registers the version it was generated with.
		if out.Version != caskVersion {
			return nil, ctxerr.Errorf(ctx, "version transformers aren't supported for command-line tools (%s)", input.Slug)
		}
		out.Queries, err = cliQueries(input, out.Version)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "creating queries for command-line tool")
		}
	}

	return out, nil
}

// xquartzLegacyBundleID is the bundle identifier XQuartz used before 2.8.0.
const xquartzLegacyBundleID = "org.macosforge.xquartz.X11"

// roboformLegacyBundleID is the bundle identifier RoboForm used before 10.0.
const roboformLegacyBundleID = "com.SiberSystems.RoboForm"

// beaverNotesLegacyBundleID is the bundle identifier Beaver Notes used before 5.0.
const beaverNotesLegacyBundleID = "com.danielerolli.beaver-notes"

// loomLegacyBundleID is the bundle identifier Loom used before 2.0.
const loomLegacyBundleID = "com.loom.desktop"

const karabinerEventViewerBundleID = "org.pqrs.Karabiner-EventViewer"

// druvaInSyncClientBundleID is the client app nested in Druva inSync.app.
const druvaInSyncClientBundleID = "com.druva.inSyncClient"

// zenChannelLetters are trimmed from the end of Zen versions ("1.24.1b" → "1.24.1").
const zenChannelLetters = "abcdefghijklmnopqrstuvwxyz"

// adobeSingleAppInstallerPlist is where Adobe's single-app installer records
// (bIsSingleClientApp) that Acrobat replaced Reader. Reader's preinstall reads it.
const adobeSingleAppInstallerPlist = "/Library/Application Support/Adobe/Acrobat/DC/SupportFiles/Preferences/com.adobe.acrobat.scainstaller.plist"

// qgisLTRAppPath is where the QGIS LTR FMA installs. The QGIS LTR disk image
// names the app QGIS.app, so a copy installed by hand isn't at this path.
const qgisLTRAppPath = "/Applications/QGIS-LTR.app"

// qgisPathFilters tells QGIS and QGIS LTR apart in the exists and open queries
// by where their casks install them: both report the org.qgis.qgis3 bundle identifier.
var qgisPathFilters = map[string]string{
	"qgis":     "path LIKE '/Applications/QGIS-final-%.app'",
	"qgis@ltr": "path = '" + qgisLTRAppPath + "'",
}

// Wave Link 2's bundle identifier, and the path both Wave Link 2 and 3 install to.
const (
	waveLink2BundleID = "com.elgato.WaveLink"
	waveLinkAppPath   = "/Applications/Elgato Wave Link.app"
)

// chatGPTBundleMatch matches the ChatGPT app under both of its bundle identifiers.
// OpenAI rebuilt ChatGPT on the Codex app, so current builds report com.openai.codex
// while hosts that haven't updated still report com.openai.chat. The discontinued
// Codex.app also reports com.openai.codex, so that identifier only counts when the
// bundle is named ChatGPT. Callers must parenthesize it before adding conditions.
func chatGPTBundleMatch(alias string) string {
	return fmt.Sprintf(
		"%[1]sbundle_identifier = 'com.openai.chat' OR (%[1]sbundle_identifier = 'com.openai.codex' AND %[1]sbundle_name = 'ChatGPT')",
		alias,
	)
}

var firefoxBetaVersionPattern = regexp.MustCompile(`^(\d+(?:\.\d+)*)b\d+$`)

// firefoxBetaBaseVersion strips the beta suffix from a Firefox pre-release
// version ("153.0b13" -> "153.0"); non-matching versions pass through unchanged.
func firefoxBetaBaseVersion(version string) string {
	if m := firefoxBetaVersionPattern.FindStringSubmatch(version); m != nil {
		return m[1]
	}
	return version
}

// firefoxMacBundleVersion computes a Firefox mac build's CFBundleVersion:
// "<major><yy>.<month>.<day>", unpadded ("153.0b13" + "20260715" -> "15326.7.15").
func firefoxMacBundleVersion(version, buildDate string) (string, error) {
	major, _, _ := strings.Cut(version, ".")
	if major == "" || strings.Trim(major, "0123456789") != "" {
		return "", fmt.Errorf("cannot parse major version from %q", version)
	}
	if len(buildDate) < 8 {
		return "", fmt.Errorf("invalid build date %q", buildDate)
	}
	date, err := time.Parse("20060102", buildDate[:8])
	if err != nil {
		return "", fmt.Errorf("invalid build date %q", buildDate)
	}
	yy := buildDate[2:4]
	return fmt.Sprintf("%s%s.%d.%d", major, yy, int(date.Month()), date.Day()), nil
}

// weChatCaskBuildPattern extracts the numeric build from a WeChat cask version
// ("4.2.0.16,270352").
var weChatCaskBuildPattern = regexp.MustCompile(`^[^,]+,(\d+)$`)

// firefoxNightlyCaskVersionPattern extracts the build timestamp from a Firefox
// Nightly cask version ("154.0a1,2026-07-17-09-27-13").
var firefoxNightlyCaskVersionPattern = regexp.MustCompile(`^[^,]+,(\d{4})-(\d{2})-(\d{2})(?:-|$)`)

// firefoxNightlyMacBundleVersion derives CFBundleVersion from a Nightly cask
// version ("154.0a1,2026-07-17-09-27-13" -> "15426.7.17").
func firefoxNightlyMacBundleVersion(caskVersion string) (string, error) {
	m := firefoxNightlyCaskVersionPattern.FindStringSubmatch(caskVersion)
	if m == nil {
		return "", fmt.Errorf("cask version %q has no build timestamp", caskVersion)
	}
	return firefoxMacBundleVersion(caskVersion, m[1]+m[2]+m[3])
}

// firefoxDevEditionMacBundleVersion resolves a Developer Edition mac build's
// CFBundleVersion ("153.0b13" -> "15326.7.15") by looking up its build id in
// buildhub, where DevEd is indexed as product "firefox", channel "aurora".
func (i *brewIngester) firefoxDevEditionMacBundleVersion(ctx context.Context, version string) (string, error) {
	type term map[string]map[string]string
	reqBody, err := json.Marshal(map[string]any{
		"size": 1,
		"query": map[string]any{
			"bool": map[string]any{
				"must": []term{
					{"term": {"source.product": "firefox"}},
					{"term": {"target.channel": "aurora"}},
					{"term": {"target.platform": "mac"}},
					{"term": {"target.version": version}},
				},
			},
		},
		"sort": []term{{"build.id": {"order": "desc"}}},
	})
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "marshal buildhub query")
	}

	interval := i.retryInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	maxAttempts := i.retryMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 5
	}

	var body []byte
	attempt := 0
	err = retry.Do(func() error {
		attempt++

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, i.buildhubURL, bytes.NewReader(reqBody))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "create buildhub http request")
		}
		req.Header.Set("Content-Type", "application/json")

		res, err := i.client.Do(req)
		if err != nil {
			// Caller cancellation/deadline is not transient; stop retrying.
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			i.logger.WarnContext(ctx, "buildhub request failed, retrying", "attempt", attempt, "err", err.Error())
			return &transientErr{ctxerr.Wrap(ctx, err, "execute buildhub http request")}
		}
		defer res.Body.Close()

		body, err = io.ReadAll(res.Body)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			i.logger.WarnContext(ctx, "reading buildhub response failed, retrying", "attempt", attempt, "err", err.Error())
			return &transientErr{ctxerr.Wrap(ctx, err, "read buildhub response body")}
		}

		switch res.StatusCode {
		case http.StatusOK:
			return nil
		case http.StatusTooManyRequests,
			http.StatusInternalServerError,
			http.StatusBadGateway,
			http.StatusServiceUnavailable,
			http.StatusGatewayTimeout:
			i.logger.WarnContext(ctx, "buildhub returned transient error, retrying", "attempt", attempt, "status", res.StatusCode)
			return &transientErr{ctxerr.Errorf(ctx, "buildhub returned status %d: %s", res.StatusCode, truncateBody(body))}
		default:
			return ctxerr.Errorf(ctx, "buildhub returned status %d: %s", res.StatusCode, truncateBody(body))
		}
	},
		retry.WithInterval(interval),
		retry.WithBackoffMultiplier(2),
		retry.WithMaxAttempts(maxAttempts),
		retry.WithErrorFilter(func(err error) retry.ErrorOutcome {
			if _, ok := errors.AsType[*transientErr](err); ok {
				return retry.ErrorOutcomeNormalRetry
			}
			return retry.ErrorOutcomeDoNotRetry
		}),
	)
	if err != nil {
		return "", err
	}

	var resp struct {
		Hits struct {
			Hits []struct {
				Source struct {
					Build struct {
						ID string `json:"id"`
					} `json:"build"`
				} `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", ctxerr.Wrap(ctx, err, "unmarshal buildhub response")
	}
	if len(resp.Hits.Hits) == 0 {
		return "", ctxerr.Errorf(ctx, "no buildhub build found for version %s", version)
	}

	return firefoxMacBundleVersion(version, resp.Hits.Hits[0].Source.Build.ID)
}

// fetchCask resolves the brew cask JSON for the given input app from
// either a local file (cask_path) or the default brew API.
func (i *brewIngester) fetchCask(ctx context.Context, input inputApp) (brewCask, error) {
	var cask brewCask

	if input.CaskPath != "" {
		body, err := os.ReadFile(input.CaskPath)
		if err != nil {
			return cask, ctxerr.WrapWithData(ctx, err, "reading local cask JSON file", map[string]any{"cask_path": input.CaskPath})
		}
		if err := json.Unmarshal(body, &cask); err != nil {
			return cask, ctxerr.Wrapf(ctx, err, "unmarshal local cask JSON for %s", input.Token)
		}
		// Cross-check the cask file matches the configured input. This catches
		// subtle misconfiguration like pointing cask_path at the wrong JSON file.
		if cask.Token != input.Token {
			return cask, ctxerr.Errorf(ctx, "local cask JSON token %q does not match input token %q (cask_path: %s)", cask.Token, input.Token, input.CaskPath)
		}
		if len(cask.Name) == 0 {
			return cask, ctxerr.Errorf(ctx, "local cask JSON for %s has empty name (cask_path: %s)", input.Token, input.CaskPath)
		}
		return cask, nil
	}

	body, err := i.fetchBrewAPI(ctx, fmt.Sprintf("%scask/%s.json", i.baseURL, input.Token), input.Token)
	if err != nil {
		return cask, err
	}
	if err := json.Unmarshal(body, &cask); err != nil {
		return cask, ctxerr.Wrapf(ctx, err, "unmarshal brew cask for %s", input.Token)
	}
	return cask, nil
}

// fetchBrewAPI gets a cask's or formula's JSON from the brew API, retrying
// transient failures.
func (i *brewIngester) fetchBrewAPI(ctx context.Context, apiURL, token string) ([]byte, error) {
	interval := i.retryInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	maxAttempts := i.retryMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 5
	}

	var body []byte
	attempt := 0
	err := retry.Do(func() error {
		attempt++

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "create http request")
		}

		res, err := i.client.Do(req)
		if err != nil {
			// Caller cancellation/deadline is not transient; stop retrying so
			// we don't sleep through the backoff after the run was canceled.
			// Checking ctx.Err() (rather than the returned error) avoids
			// misclassifying the client's own request timeout, which we do
			// want to retry.
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			// Network-level failures are transient; retry.
			i.logger.WarnContext(ctx, "brew API request failed, retrying", "token", token, "attempt", attempt, "err", err.Error())
			return &transientErr{ctxerr.Wrap(ctx, err, "execute http request")}
		}
		defer res.Body.Close()

		body, err = io.ReadAll(res.Body)
		if err != nil {
			// Caller cancellation/deadline is not transient; stop retrying.
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			// A truncated/interrupted read is transient; retry.
			i.logger.WarnContext(ctx, "reading brew API response failed, retrying", "token", token, "attempt", attempt, "err", err.Error())
			return &transientErr{ctxerr.Wrap(ctx, err, "read http response body")}
		}

		switch res.StatusCode {
		case http.StatusOK:
			return nil
		case http.StatusNotFound:
			return ctxerr.New(ctx, "app not found in brew API")
		case http.StatusTooManyRequests,
			http.StatusInternalServerError,
			http.StatusBadGateway,
			http.StatusServiceUnavailable,
			http.StatusGatewayTimeout:
			// formulae.brew.sh (GitHub Pages) intermittently returns these;
			// retry before giving up.
			i.logger.WarnContext(ctx, "brew API returned transient error, retrying", "token", token, "attempt", attempt, "status", res.StatusCode)
			return &transientErr{ctxerr.Errorf(ctx, "brew API returned status %d: %s", res.StatusCode, truncateBody(body))}
		default:
			return ctxerr.Errorf(ctx, "brew API returned status %d: %s", res.StatusCode, truncateBody(body))
		}
	},
		retry.WithInterval(interval),
		retry.WithBackoffMultiplier(2),
		retry.WithMaxAttempts(maxAttempts),
		retry.WithErrorFilter(func(err error) retry.ErrorOutcome {
			if _, ok := errors.AsType[*transientErr](err); ok {
				return retry.ErrorOutcomeNormalRetry
			}
			return retry.ErrorOutcomeDoNotRetry
		}),
	)
	if err != nil {
		return nil, err
	}
	return body, nil
}

// truncateBody limits an error-response body to a sane length for log/error output.
func truncateBody(body []byte) string {
	if len(body) > 512 {
		body = body[:512]
	}
	return string(body)
}

type inputApp struct {
	// Name is the user-friendly name of the app.
	Name string `json:"name"`
	// Token is the identifier in the source data for the app (e.g. homebrew token).
	Token string `json:"token"`
	// UniqueIdentifier is the app's unique identifier on its platform (e.g. bundle ID on macOS).
	UniqueIdentifier string `json:"unique_identifier"`
	// InstallerFormat is the installer format used for installing this app.
	InstallerFormat string `json:"installer_format"`
	// Slug is an identifier that combines the app's token and the target OS.
	Slug                 string   `json:"slug"`
	PreUninstallScripts  []string `json:"pre_uninstall_scripts"`
	PostUninstallScripts []string `json:"post_uninstall_scripts"`
	DefaultCategories    []string `json:"default_categories"`
	Frozen               bool     `json:"frozen"`
	InstallScriptPath    string   `json:"install_script_path"`
	UninstallScriptPath  string   `json:"uninstall_script_path"`
	PatchPolicyPath      string   `json:"patch_policy_path"`
	// CaskPath optionally points at a local file (relative to the repo
	// root) containing the cask JSON in the same schema as
	// https://formulae.brew.sh/api/cask/<token>.json. Used to commit cask
	// metadata for third-party taps directly into this repo (see
	// inputs/homebrew/custom-tap/). When empty, the ingester fetches from
	// formulae.brew.sh.
	CaskPath string `json:"cask_path"`
	// ParenthesizedBuildVersion marks apps whose CFBundleShortVersionString carries
	// the build in parentheses (e.g. "18.7 (2743)") and whose CFBundleVersion doesn't
	// match the cask version, so the patch policy compares the release before it.
	ParenthesizedBuildVersion bool `json:"parenthesized_build_version"`
	// Formula is a homebrew/core formula to ingest instead of a cask (Token). Its
	// bottle is the installer.
	Formula string `json:"formula"`
	// Binaries are the executables to install to /usr/local/bin, for a formula or
	// installer_format "binary". The install script wraps them in a package, and
	// UniqueIdentifier is that package's identifier. See cli.go.
	Binaries []string `json:"binaries"`
	// ReceiptID is the receipt an app's own pkg writes, for a pkg that installs no
	// .app bundle. A "%" makes it a LIKE pattern.
	ReceiptID string `json:"receipt_id"`
	// SideBySideVersions marks a ReceiptID app whose versions each keep their own
	// receipt, so it's patched once any copy is current.
	SideBySideVersions bool `json:"side_by_side_versions"`
	// OpenProcessPaths are the executables the "app is open" query matches for a
	// ReceiptID app.
	OpenProcessPaths []string `json:"open_process_paths"`
}

type brewCask struct {
	Token                string          `json:"token"`
	FullToken            string          `json:"full_token"`
	Tap                  string          `json:"tap"`
	Name                 []string        `json:"name"`
	Desc                 string          `json:"desc"`
	URL                  string          `json:"url"`
	Version              string          `json:"version"`
	SHA256               string          `json:"sha256"`
	Artifacts            []*brewArtifact `json:"artifacts"`
	PreUninstallScripts  []string        `json:"-"`
	PostUninstallScripts []string        `json:"-"`
	// KegPath is the "<formula>/<version>" folder inside a formula's bottle.
	KegPath string `json:"-"`
}

// brew artifacts are objects that have one and only one of their fields set.
type brewArtifact struct {
	// App is an array that can contain strings or objects with a target field.
	// See grammarly-desktop cask.
	App []optjson.StringOr[*brewAppTarget] `json:"app"`
	// Pkg is a bit like Binary, it is an array with a string and an object as
	// first two elements. The object has a choices field with an array of
	// objects. See Microsoft Edge.
	Pkg []optjson.StringOr[*brewPkgChoices] `json:"pkg"`
	// Zap and Uninstall have the same format, they support the same stanzas.
	// It's just that in homebrew, Zaps are not processed by default (only when
	// --zap is provided on uninstall). For our uninstall scripts, we want to
	// process the zaps.
	Uninstall []*brewUninstall `json:"uninstall"`
	Zap       []*brewUninstall `json:"zap"`
	// Binary is an array with a string and an object as first two elements. See
	// the "docker" and "firefox" casks.
	Binary []optjson.StringOr[*brewBinaryTarget] `json:"binary"`
}

// The choiceChanges file is a property list containing an array of dictionaries. Each dictionary has the following three keys:
//
// Key                     Description
// choiceIdentifier        Identifier for the choice to be modified (string)
// choiceAttribute         One of the attribute names described below (string)
// attributeSetting        A setting that depends on the choiceAttribute, described below (number or string)
//
// The choiceAttribute and attributeSetting values are as follows:
//
// choiceAttribute    attributeSetting   Description
// selected           (number) 1         to select the choice, 0 to deselect it
// enabled            (number) 1         to enable the choice, 0 to disable it
// visible            (number) 1         to show the choice, 0 to hide it
// customLocation     (string)           path at which to install the choice (see below)
type brewPkgConfig struct {
	ChoiceIdentifier string `json:"choiceIdentifier" plist:"choiceIdentifier"`
	ChoiceAttribute  string `json:"choiceAttribute" plist:"choiceAttribute"`
	AttributeSetting int    `json:"attributeSetting" plist:"attributeSetting"`
}

type brewPkgChoices struct {
	Choices []brewPkgConfig `json:"choices"`
}

type brewBinaryTarget struct {
	Target string `json:"target"`
}

type brewAppTarget struct {
	Target string `json:"target"`
}

// brewSignals is a cask's uninstall signal directive: [signal, process name]
// pairs. Casks write a single pair either flat or nested in an array.
type brewSignals [][]string

func (s *brewSignals) UnmarshalJSON(b []byte) error {
	var pair []string
	if err := json.Unmarshal(b, &pair); err == nil {
		*s = brewSignals{pair}
		return nil
	}
	var pairs [][]string
	if err := json.Unmarshal(b, &pairs); err != nil {
		return err
	}
	*s = pairs
	return nil
}

// unlike brewArtifact, a single brewUninstall can have many fields set.
// All fields can have one or multiple strings (string or []string).
type brewUninstall struct {
	LaunchCtl optjson.StringOr[[]string] `json:"launchctl"`
	Quit      optjson.StringOr[[]string] `json:"quit"`
	PkgUtil   optjson.StringOr[[]string] `json:"pkgutil"`
	// brew docs says string or hash, but our only case has a single string.
	Script optjson.StringOr[map[string]any] `json:"script"`
	// same shape as Script, but brew runs it before every other directive, so
	// it's what casks use to make the rest of the removal possible (unloading a
	// system extension, clearing an immutable flag).
	EarlyScript optjson.StringOr[map[string]any] `json:"early_script"`
	// signal is the exception: [signal, process name] pairs.
	Signal    brewSignals                `json:"signal"`
	Delete    optjson.StringOr[[]string] `json:"delete"`
	RmDir     optjson.StringOr[[]string] `json:"rmdir"`
	Trash     optjson.StringOr[[]string] `json:"trash"`
	LoginItem optjson.StringOr[[]string] `json:"login_item"`
	Kext      optjson.StringOr[[]string] `json:"kext"`
}
