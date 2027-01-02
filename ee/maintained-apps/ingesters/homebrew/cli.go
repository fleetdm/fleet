package homebrew

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
)

// Command-line tools have no .app bundle, so osquery's apps table, which every
// other macOS app is detected with, never lists them. They're detected by package
// receipt instead: the one the vendor's pkg writes (ReceiptID), or, for a bare
// executable or a Homebrew bottle, the one written when the install script wraps
// the tool in a package (Binaries).

// cliBinDir is where the install script puts a tool's executables. It's on the
// default PATH (/etc/paths) and is where vendors' own pkgs install theirs.
const cliBinDir = "/usr/local/bin"

const (
	installerFormatBinary = "binary"
	installerFormatPkg    = "pkg"
)

// These values are written into SQL and into scripts that run as root, so each
// one is limited to characters that can't end the quoted string it's placed in.
var (
	receiptIDPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	receiptLikePattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._%-]*$`)
	cliBinaryPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	cliProcessPathPattern = regexp.MustCompile(`^(/[A-Za-z0-9._+-][A-Za-z0-9._+ -]*)+$`)
	cliVersionPattern     = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]*$`)
	formulaNamePattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9@._+-]*$`)
)

// isCLI reports whether the app is detected by package receipt, not app bundle.
func (a inputApp) isCLI() bool {
	return len(a.Binaries) > 0 || a.ReceiptID != ""
}

func validateCLIInput(input inputApp) error {
	if input.Formula != "" {
		if input.Token != "" || input.CaskPath != "" {
			return errors.New("formula can't be combined with token or cask_path")
		}
		if !formulaNamePattern.MatchString(input.Formula) {
			return fmt.Errorf("formula %q isn't a formula name", input.Formula)
		}
		if len(input.Binaries) == 0 {
			return errors.New("a formula needs binaries: the executables to install")
		}
		if input.InstallerFormat != "" {
			return errors.New("installer_format doesn't apply to a formula: its bottle is the installer")
		}
	}
	if !input.isCLI() {
		if input.SideBySideVersions || len(input.OpenProcessPaths) > 0 {
			return errors.New("side_by_side_versions and open_process_paths need receipt_id")
		}
		if input.InstallerFormat == installerFormatBinary {
			return fmt.Errorf("installer_format %q needs binaries: the name to install the executable as", installerFormatBinary)
		}
		return nil
	}

	if len(input.Binaries) > 0 {
		if input.ReceiptID != "" || input.SideBySideVersions || len(input.OpenProcessPaths) > 0 {
			return errors.New("binaries can't be combined with receipt_id, side_by_side_versions or open_process_paths")
		}
		// The unique identifier is the identifier of the package the install script builds.
		if !receiptIDPattern.MatchString(input.UniqueIdentifier) {
			return fmt.Errorf("unique_identifier %q can't be used as a package identifier", input.UniqueIdentifier)
		}
		if input.Formula == "" {
			if input.InstallerFormat != installerFormatBinary {
				return fmt.Errorf("binaries needs installer_format %q or a formula, got %q", installerFormatBinary, input.InstallerFormat)
			}
			if len(input.Binaries) != 1 {
				return errors.New("a bare executable is one binary")
			}
		}
		seen := make(map[string]struct{}, len(input.Binaries))
		for _, name := range input.Binaries {
			if !cliBinaryPattern.MatchString(name) {
				return fmt.Errorf("binary %q isn't a file name", name)
			}
			if _, dup := seen[name]; dup {
				return fmt.Errorf("binary %q is listed twice", name)
			}
			seen[name] = struct{}{}
		}
		return nil
	}

	if !receiptLikePattern.MatchString(input.ReceiptID) {
		return fmt.Errorf("receipt_id %q isn't a package identifier", input.ReceiptID)
	}
	if input.InstallerFormat != installerFormatPkg {
		return fmt.Errorf("receipt_id needs installer_format %q, got %q", installerFormatPkg, input.InstallerFormat)
	}
	if len(input.OpenProcessPaths) == 0 {
		return errors.New("receipt_id needs open_process_paths: the executables that show the app is running")
	}
	for _, p := range input.OpenProcessPaths {
		if !cliProcessPathPattern.MatchString(p) {
			return fmt.Errorf("open_process_paths entry %q isn't an absolute path", p)
		}
	}
	return nil
}

// brewFormula is the part of https://formulae.brew.sh/api/formula/<name>.json
// that the ingester reads.
type brewFormula struct {
	Name     string `json:"name"`
	Tap      string `json:"tap"`
	Versions struct {
		Stable string `json:"stable"`
	} `json:"versions"`
	Revision     int      `json:"revision"`
	Dependencies []string `json:"dependencies"`
	Executables  []string `json:"executables"`
	Bottle       struct {
		Stable struct {
			Files map[string]brewBottle `json:"files"`
		} `json:"stable"`
	} `json:"bottle"`
}

type brewBottle struct {
	Cellar string `json:"cellar"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

// arm64BottleTags are Homebrew's arm64 macOS bottle tags, oldest macOS first. A
// bottle runs on the macOS it was built for and anything newer, so the oldest
// usable one covers the most hosts. "all" is a bottle with no compiled code.
var arm64BottleTags = []string{
	"arm64_big_sur", "arm64_monterey", "arm64_ventura", "arm64_sonoma",
	"arm64_sequoia", "arm64_tahoe", "arm64_golden_gate", "all",
}

// bottleSkipsRelocation is the cellar value of a bottle with no Homebrew paths
// built into it. Any other bottle only works after brew rewrites those paths.
const bottleSkipsRelocation = ":any_skip_relocation"

// fetchFormula reads a formula from the brew API and describes its bottle the way
// a cask describes its download, so the rest of the ingester handles both alike.
func (i *brewIngester) fetchFormula(ctx context.Context, input inputApp) (brewCask, error) {
	var cask brewCask

	body, err := i.fetchBrewAPI(ctx, fmt.Sprintf("%sformula/%s.json", i.baseURL, input.Formula), input.Formula)
	if err != nil {
		return cask, err
	}
	var formula brewFormula
	if err := json.Unmarshal(body, &formula); err != nil {
		return cask, ctxerr.Wrapf(ctx, err, "unmarshal brew formula for %s", input.Formula)
	}

	if formula.Name != input.Formula {
		return cask, ctxerr.Errorf(ctx, "brew formula name %q does not match input formula %q", formula.Name, input.Formula)
	}
	if formula.Tap != "homebrew/core" {
		return cask, ctxerr.Errorf(ctx, "formula %s is in tap %q, not homebrew/core", input.Formula, formula.Tap)
	}
	if !cliVersionPattern.MatchString(formula.Versions.Stable) {
		return cask, ctxerr.Errorf(ctx, "formula %s has an unusable version %q", input.Formula, formula.Versions.Stable)
	}
	// A bottle is linked against its dependencies' files in the Homebrew prefix,
	// which aren't there when Fleet installs it on its own.
	if len(formula.Dependencies) > 0 {
		return cask, ctxerr.Errorf(ctx, "formula %s depends on %s, so its bottle doesn't run without Homebrew",
			input.Formula, strings.Join(formula.Dependencies, ", "))
	}
	if len(formula.Executables) > 0 {
		for _, name := range input.Binaries {
			if !slices.Contains(formula.Executables, name) {
				return cask, ctxerr.Errorf(ctx, "formula %s has no executable %q (it has %s)",
					input.Formula, name, strings.Join(formula.Executables, ", "))
			}
		}
	}

	var bottle brewBottle
	var found bool
	var needRelocation []string
	for _, tag := range arm64BottleTags {
		b, ok := formula.Bottle.Stable.Files[tag]
		if !ok {
			continue
		}
		if b.Cellar != bottleSkipsRelocation {
			needRelocation = append(needRelocation, tag)
			continue
		}
		bottle, found = b, true
		break
	}
	if !found && len(needRelocation) > 0 {
		return cask, ctxerr.Errorf(ctx, "formula %s's arm64 bottles (%s) need Homebrew to relocate them",
			input.Formula, strings.Join(needRelocation, ", "))
	}
	if !found {
		return cask, ctxerr.Errorf(ctx, "formula %s has no arm64 macOS bottle", input.Formula)
	}

	kegVersion := formula.Versions.Stable
	if formula.Revision > 0 {
		kegVersion = fmt.Sprintf("%s_%d", kegVersion, formula.Revision)
	}

	cask.Token = formula.Name
	cask.Tap = formula.Tap
	cask.Name = []string{formula.Name}
	// A revision is a rebuild of the same upstream version, so the app's version
	// doesn't change; the new bottle's hash is what tells servers to refresh it.
	cask.Version = formula.Versions.Stable
	cask.URL = bottle.URL
	cask.SHA256 = bottle.SHA256
	cask.KegPath = formula.Name + "/" + kegVersion
	return cask, nil
}

// cliQueries returns the queries for an app detected by package receipt.
func cliQueries(input inputApp, version string) (maintained_apps.FMAQueries, error) {
	if !cliVersionPattern.MatchString(version) {
		return maintained_apps.FMAQueries{}, fmt.Errorf("version %q can't be used in a query", version)
	}

	match := fmt.Sprintf("package_id = '%s'", input.UniqueIdentifier)
	paths := make([]string, 0, len(input.Binaries))
	for _, name := range input.Binaries {
		paths = append(paths, cliBinDir+"/"+name)
	}
	if input.ReceiptID != "" {
		match = fmt.Sprintf("package_id = '%s'", input.ReceiptID)
		if strings.Contains(input.ReceiptID, "%") {
			// "_" is a LIKE wildcard as well, and only "%" is meant as one.
			pattern := strings.ReplaceAll(input.ReceiptID, "_", `\_`)
			match = fmt.Sprintf("package_id LIKE '%s'", pattern)
			if pattern != input.ReceiptID {
				match += ` ESCAPE '\'`
			}
		}
		paths = input.OpenProcessPaths
	}
	installed := "SELECT 1 FROM package_receipts WHERE " + match

	queries := maintained_apps.FMAQueries{
		Exists: installed + ";",
		Patched: fmt.Sprintf("SELECT 1 WHERE NOT EXISTS (%s AND version_compare(version, '%s') < 0);",
			installed, version),
	}
	if input.SideBySideVersions {
		queries.Patched = fmt.Sprintf("SELECT 1 WHERE NOT EXISTS (%[1]s) OR EXISTS (%[1]s AND version_compare(version, '%[2]s') >= 0);",
			installed, version)
	}

	quoted := make([]string, 0, len(paths))
	for _, p := range paths {
		quoted = append(quoted, "'"+p+"'")
	}
	predicate := "= " + quoted[0]
	if len(quoted) > 1 {
		predicate = "IN (" + strings.Join(quoted, ", ") + ")"
	}
	queries.Open = fmt.Sprintf("SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE path %s);", predicate)

	return queries, nil
}

// cliInstallScript returns the install script for an app with Binaries. Nothing
// records a file copied into place, so the script builds a package from the
// executables and installs that: its receipt is what the queries read, and its
// file list is what the uninstall script removes.
func cliInstallScript(app inputApp, cask *brewCask, version string) (string, error) {
	if !cliVersionPattern.MatchString(version) {
		return "", fmt.Errorf("version %q can't be written into the install script", version)
	}

	sb := newScriptBuilder()
	sb.AddVariable("TMPDIR", `$(dirname "$(realpath "$INSTALLER_PATH")")`)
	sb.AddFunction("install_cli_package", installCLIPackageFunc)
	sb.AddFunction("stage_cli_binary", stageCLIBinaryFunc)

	sb.Write("# stage the command-line tools")
	sb.Write(`PKG_ROOT="$TMPDIR/fleet-cli-root"
rm -rf "$PKG_ROOT"
mkdir -p "$PKG_ROOT" || exit 1`)

	switch {
	case app.Formula != "":
		members := make([]string, 0, len(app.Binaries))
		for _, name := range app.Binaries {
			members = append(members, shellSingleQuote(cask.KegPath+"/bin/"+name))
		}
		sb.Write(`BOTTLE_DIR="$TMPDIR/fleet-cli-bottle"
rm -rf "$BOTTLE_DIR"
mkdir -p "$BOTTLE_DIR" || exit 1`)
		sb.Writef(`tar -xzf "$INSTALLER_PATH" -C "$BOTTLE_DIR" %s || exit 1`, strings.Join(members, " "))
		for _, name := range app.Binaries {
			sb.Writef(`stage_cli_binary "$BOTTLE_DIR"/%s %s || exit 1`, shellSingleQuote(cask.KegPath+"/bin/"+name), shellSingleQuote(name))
		}
	case app.InstallerFormat == installerFormatBinary:
		sb.Writef(`stage_cli_binary "$INSTALLER_PATH" %s || exit 1`, shellSingleQuote(app.Binaries[0]))
	default:
		return "", fmt.Errorf("installer_format %q isn't supported for command-line tools", app.InstallerFormat)
	}

	sb.Write("# install them as a package, so macOS records the files and their version")
	sb.Writef("install_cli_package %s %s", shellSingleQuote(app.UniqueIdentifier), shellSingleQuote(version))

	return sb.String(), nil
}

// stageCLIBinaryFunc copies one executable into the folder the package is built
// from, and stops if it can't run on this Mac's processor. It refuses a link:
// cp would copy the file the link points to, which could be one only root can
// read, into a package that installs it for everyone to read.
const stageCLIBinaryFunc = `stage_cli_binary() {
  local source="$1"
  local name="$2"
  local kind

  if [ -L "$source" ] || [ ! -f "$source" ]; then
    echo "$name wasn't found in the installer as a regular file."
    return 1
  fi
  kind=$(/usr/bin/file -b "$source")
  if [[ "$kind" == Mach-O* && "$kind" != *"$(uname -m)"* ]]; then
    echo "$name isn't built for this Mac's processor ($(uname -m))."
    return 1
  fi
  cp "$source" "$PKG_ROOT/$name" && chmod 755 "$PKG_ROOT/$name"
}`

// installCLIPackageFunc builds a package from the staged executables and
// installs it to /usr/local/bin.
const installCLIPackageFunc = `install_cli_package() {
  local identifier="$1"
  local version="$2"
  local bin_dir="` + cliBinDir + `"
  local links_dir="$TMPDIR/fleet-cli-links"
  local staged link name owner mode
  local status=0

  rm -rf "$links_dir"
  mkdir -p "$links_dir" || return 1
  owner=$(stat -f '%u:%g' "$bin_dir" 2>/dev/null)
  mode=$(stat -f '%Lp' "$bin_dir" 2>/dev/null)
  pkgbuild --quiet --root "$PKG_ROOT" --identifier "$identifier" --version "$version" \
    --install-location "$bin_dir" --ownership recommended "$TMPDIR/fleet-cli.pkg" || return 1

  # A link here was made by another package manager. Move it aside, so the
  # package replaces the link and not the file it points to.
  for staged in "$PKG_ROOT"/*; do
    name=$(basename "$staged")
    if [ -L "$bin_dir/$name" ]; then
      mv "$bin_dir/$name" "$links_dir/$name" || status=1
    fi
  done

  if [ $status -eq 0 ]; then
    installer -pkg "$TMPDIR/fleet-cli.pkg" -target /
    status=$?
  fi
  if [ $status -ne 0 ]; then
    for link in "$links_dir"/*; do
      if [ -L "$link" ]; then
        mv -f "$link" "$bin_dir/"
      fi
    done
  fi
  # Installing a package resets the folder's owner and mode; put them back.
  if [ -n "$owner" ]; then
    chown "$owner" "$bin_dir"
    chmod "$mode" "$bin_dir"
  fi
  return $status
}`
