package homebrew

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/stretchr/testify/require"
)

func TestInstallScriptDmgExtract(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{
				App: []optjson.StringOr[*brewAppTarget]{
					{String: "Evernote.app"},
				},
			},
		},
	}

	script, err := installScriptForApp(inputApp{
		Token:            "evernote",
		UniqueIdentifier: "com.evernote.Evernote",
		InstallerFormat:  "dmg",
	}, cask)
	require.NoError(t, err)
	require.Contains(t, script, "\n"+attachDmgFunc+"\n")
	require.Contains(t, script, "\n"+detachDmgFunc+"\n")
	// A failed staging copy detaches and exits before the existing app is backed up;
	// a successful one falls through to the same detach.
	staging := `attach_dmg "$INSTALLER_PATH" "$MOUNT_POINT" || exit 1
if ! cp -R "$MOUNT_POINT"/* "$TMPDIR"; then
	detach_dmg "$MOUNT_POINT"
	exit 1
fi
detach_dmg "$MOUNT_POINT"
`
	require.Contains(t, script, staging)
	require.Less(t, strings.Index(script, staging), strings.Index(script, "quit_and_track_application '"))
}

// TestDmgHelpersPickToolByMacOSVersion runs attach_dmg and detach_dmg with the
// disk tools stubbed. hdiutil attach and detach are deprecated from macOS 14.
func TestDmgHelpersPickToolByMacOSVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	run := func(t *testing.T, version, stubs string) string {
		t.Helper()
		script := "sw_vers() { echo '" + version + `'; }
yes() { echo y; }
sleep() { :; }
diskutil() { echo "diskutil $*"; }
hdiutil() { echo "hdiutil $*"; }
plutil() { cat >/dev/null; echo disk4; }
` + stubs + attachDmgFunc + "\n" + detachDmgFunc + `
attach_dmg "/tmp/a b.dmg" /tmp/mp || exit 9
detach_dmg /tmp/mp || exit 8
`
		out, err := exec.Command(bash, "-c", script).CombinedOutput()
		require.NoError(t, err, string(out))
		return string(out)
	}

	for _, version := range []string{"27.2", "27.2.1", "27.3", "28", "28.0.1"} {
		out := run(t, version, "")
		require.Equal(t, "diskutil image attach --plist --readOnly --mountOptions nobrowse --mountPoint /tmp/mp /tmp/a b.dmg\ndiskutil eject /tmp/mp\n", out, version)
	}
	// Before 27.2, diskutil image blocks on a GUI prompt for a license agreement.
	for _, version := range []string{"27", "27.1", "27.1.9", "27.0", "26.5.1", "15.7.2", "14.0", "13.7.8", "10.15.7", ""} {
		out := run(t, version, "")
		require.Equal(t, "hdiutil attach -plist -nobrowse -readonly -mountpoint /tmp/mp /tmp/a b.dmg\nhdiutil detach /tmp/mp\n", out, version)
	}

	// A failed attach is reported to the caller.
	for _, version := range []string{"27.2.1", "13.7.8"} {
		script := "sw_vers() { echo '" + version + "'; }\ndiskutil() { return 1; }\nhdiutil() { return 1; }\n" + attachDmgFunc + "\nattach_dmg /tmp/a.dmg /tmp/mp\n"
		require.Error(t, exec.Command(bash, "-c", script).Run(), version)
	}

	// A busy volume is retried, then force-unmounted and its image's disk ejected.
	busy := `diskutil() {
  echo "diskutil $*"
  [[ "$1 $2" != "eject /tmp/mp" ]]
}
`
	require.Equal(t, `diskutil image attach --plist --readOnly --mountOptions nobrowse --mountPoint /tmp/mp /tmp/a b.dmg
diskutil eject /tmp/mp
diskutil eject /tmp/mp
diskutil unmount force /tmp/mp
diskutil eject disk4
`, run(t, "27.2.1", busy))
	// Nothing outside the image is ejected when its disk can't be read.
	require.Equal(t, `diskutil image attach --plist --readOnly --mountOptions nobrowse --mountPoint /tmp/mp /tmp/a b.dmg
diskutil eject /tmp/mp
diskutil eject /tmp/mp
`, run(t, "27.2.1", busy+"plutil() { cat >/dev/null; echo '/'; }\n"))
	// A detach that fails every way doesn't fail the install.
	require.Equal(t, `diskutil image attach --plist --readOnly --mountOptions nobrowse --mountPoint /tmp/mp /tmp/a b.dmg
diskutil eject /tmp/mp
diskutil eject /tmp/mp
diskutil unmount force /tmp/mp
`, run(t, "27.2.1", "diskutil() {\n  echo \"diskutil $*\"\n  [[ \"$1\" == image ]]\n}\n"))
	require.Equal(t, `hdiutil attach -plist -nobrowse -readonly -mountpoint /tmp/mp /tmp/a b.dmg
hdiutil detach /tmp/mp
hdiutil detach /tmp/mp
hdiutil detach -force /tmp/mp
`, run(t, "13.7.8", "hdiutil() {\n  echo \"hdiutil $*\"\n  [[ \"$1\" == attach ]]\n}\n"))

	// Under set -euo pipefail, the real yes dies of SIGPIPE after a good attach,
	// and a failed disk lookup must still reach the eject.
	for _, version := range []string{"27.2.1", "13.7.8"} {
		script := "set -euo pipefail\nsw_vers() { echo '" + version + `'; }
diskutil() { [[ "$1" != info ]] || return 1; echo "diskutil $*"; }
hdiutil() { echo "hdiutil $*"; }
plutil() { cat >/dev/null; return 1; }
` + attachDmgFunc + "\n" + detachDmgFunc + `
attach_dmg /tmp/a.dmg /tmp/mp
detach_dmg /tmp/mp
echo done
`
		out, err := exec.Command(bash, "-c", script).CombinedOutput()
		require.NoError(t, err, string(out))
		require.Regexp(t, `(diskutil eject|hdiutil detach) /tmp/mp\ndone\n$`, string(out), version)
	}
}

// dmgToolCall matches a disk image command outside the dmg helpers.
var dmgToolCall = regexp.MustCompile(`\b(hdiutil|diskutil)\b`)

// checkDmgHelpers fails when a script that mounts a dmg doesn't carry the current
// attach_dmg and detach_dmg, or calls hdiutil or diskutil outside them.
func checkDmgHelpers(t *testing.T, name, script string) bool {
	t.Helper()
	if !strings.Contains(script, "attach_dmg") && !dmgToolCall.MatchString(script) {
		return false
	}
	require.Contains(t, script, "\n"+attachDmgFunc+"\n", "%s has a missing or stale copy of attach_dmg", name)
	require.Contains(t, script, "\n"+detachDmgFunc+"\n", "%s has a missing or stale copy of detach_dmg", name)
	for _, fn := range []string{"attach_dmg", "detach_dmg"} {
		require.Len(t, regexp.MustCompile(`(?m)^\s*`+fn+`\(\)`).FindAllString(script, -1), 1, "%s redefines %s", name, fn)
	}
	rest := strings.ReplaceAll(strings.ReplaceAll(script, attachDmgFunc, ""), detachDmgFunc, "")
	require.Empty(t, dmgToolCall.FindAllString(rest, -1), "%s calls hdiutil or diskutil outside attach_dmg and detach_dmg", name)
	return true
}

func TestCustomInstallScriptsUseCurrentDmgHelpers(t *testing.T) {
	paths, err := filepath.Glob("../../inputs/homebrew/scripts/*.sh")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	var mounting int
	for _, path := range paths {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		if checkDmgHelpers(t, filepath.Base(path), string(b)) {
			mounting++
		}
	}
	require.NotZero(t, mounting)
}

// TestFrozenOutputsUseCurrentDmgHelpers covers frozen manifests, which the
// ingester doesn't rewrite.
func TestFrozenOutputsUseCurrentDmgHelpers(t *testing.T) {
	inputs, err := filepath.Glob("../../inputs/homebrew/*.json")
	require.NoError(t, err)
	require.NotEmpty(t, inputs)
	var mounting int
	for _, input := range inputs {
		b, err := os.ReadFile(input)
		require.NoError(t, err)
		var app inputApp
		require.NoError(t, json.Unmarshal(b, &app), input)
		if !app.Frozen {
			continue
		}
		path := filepath.Join("../../outputs", strings.Split(app.Slug, "/")[0], "darwin.json")
		b, err = os.ReadFile(path)
		require.NoError(t, err)
		var manifest struct {
			Versions []struct {
				InstallScriptRef string `json:"install_script_ref"`
			} `json:"versions"`
			Refs map[string]string `json:"refs"`
		}
		require.NoError(t, json.Unmarshal(b, &manifest), path)
		for _, v := range manifest.Versions {
			if checkDmgHelpers(t, path, manifest.Refs[v.InstallScriptRef]) {
				mounting++
			}
		}
	}
	require.NotZero(t, mounting)
}

// TestInstallScriptPkgPropagatesInstallerExitCode guards against a regression
// where a failing `installer -pkg` was reported as a successful install because
// its exit code was discarded and the script ended on `relaunch_application`,
// which always exits 0.
func TestInstallScriptPkgPropagatesInstallerExitCode(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{Pkg: []optjson.StringOr[*brewPkgChoices]{{String: "Foo-1.0.pkg"}}},
		},
	}

	script, err := installScriptForApp(inputApp{
		Token:            "foo",
		UniqueIdentifier: "com.example.Foo",
		InstallerFormat:  "pkg",
	}, cask)
	require.NoError(t, err)
	require.Contains(t, script, `installer -pkg "$TMPDIR/Foo-1.0.pkg" -target / || exit $?`)
	// relaunch still runs, but only after the install command's exit code is checked.
	require.Contains(t, script, "relaunch_application 'com.example.Foo'")
}

// TestInstallScriptPkgWithChoicesPropagatesExitCode is the choices variant of the
// above (e.g. Microsoft apps), which installs via -applyChoiceChangesXML.
func TestInstallScriptPkgWithChoicesPropagatesExitCode(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{Pkg: []optjson.StringOr[*brewPkgChoices]{
				{String: "Foo-1.0.pkg"},
				{IsOther: true, Other: &brewPkgChoices{Choices: []brewPkgConfig{}}},
			}},
		},
	}

	script, err := installScriptForApp(inputApp{
		Token:            "foo",
		UniqueIdentifier: "com.example.Foo",
		InstallerFormat:  "pkg",
	}, cask)
	require.NoError(t, err)
	require.Contains(t, script, `-applyChoiceChangesXML "$CHOICE_XML" || exit $?`)
	// The pkg filename must stay inside the quotes so filenames with spaces don't word-split.
	require.Contains(t, script, `installer -pkg "$TMPDIR/Foo-1.0.pkg" -target /`)
}

// TestInstallScriptAppSwapKeepsAppInPlace runs the generated app swap against
// a temporary applications folder. The installed app must stay at its path
// until the new copy is complete, the app must only be quit once the copy is
// done so it can't be reopened during it, and every failure must exit
// non-zero, leave the previous version in place, and remove the staged copy,
// so a failed install neither reports success nor leaves the host without a
// working app. An app that's back at its path when the new copy is moved in
// (its own updater installed a pending update when it quit) must be left as it
// is, with nothing nested inside it, and fail the install.
func TestInstallScriptAppSwapKeepsAppInPlace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	script, err := installScriptForApp(inputApp{
		Token:            "foo",
		UniqueIdentifier: "com.example.Foo",
		InstallerFormat:  "dmg",
	}, &brewCask{Artifacts: []*brewArtifact{{App: []optjson.StringOr[*brewAppTarget]{{String: "Suite/Foo Bar.app"}}}}})
	require.NoError(t, err)
	i := strings.Index(script, "# copy to the applications folder")
	require.Positive(t, i)
	block := script[i:]
	// The copy must finish before the app is quit and moved aside.
	require.Less(t, strings.Index(block, "cp -R"), strings.Index(block, "quit_and_track_application '"))
	require.Less(t, strings.Index(block, "quit_and_track_application '"), strings.Index(block, `mv "$APPDIR/Foo Bar.app"`))

	// fail names the command (rm, mkdir, cp, quit, aside or swap) that fails. cp
	// records whether the installed app was still in place when the copy ran, a
	// failing cp leaves a partial copy behind, as an interrupted copy would, and
	// a failing rm leaves the staged copy it couldn't remove. quit records
	// whether the copy was already staged. "reappears" puts an app back at the
	// path just before the staged copy is moved in.
	run := func(t *testing.T, installed, leftover bool, fail string) (appDir, tmpDir, out string, err error) {
		dir := t.TempDir()
		appDir = filepath.Join(dir, "Applications")
		tmpDir = filepath.Join(dir, "installer")
		require.NoError(t, os.MkdirAll(appDir, 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(tmpDir, "Suite", "Foo Bar.app"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "Suite", "Foo Bar.app", "version"), []byte("new"), 0o644))
		if installed {
			require.NoError(t, os.MkdirAll(filepath.Join(appDir, "Foo Bar.app"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(appDir, "Foo Bar.app", "version"), []byte("old"), 0o644))
		}
		if leftover {
			require.NoError(t, os.MkdirAll(filepath.Join(appDir, ".Foo Bar.app.fleet-new", "stale"), 0o755))
		}
		stubs := `quit_and_track_application() {
  [[ -d "$APPDIR/.Foo Bar.app.fleet-new" ]] && echo "quit after staging"
  [[ "$FAIL" != quit ]]
}
relaunch_application() { echo "relaunched $2"; }
cp() {
  [[ -d "$APPDIR/Foo Bar.app" ]] && echo "copied while installed"
  if [[ "$FAIL" == cp ]]; then
    mkdir -p "${@: -1}" && touch "${@: -1}/partial"
    return 1
  fi
  command cp "$@"
}
rm() {
  if [[ "$FAIL" == rm && "${@: -1}" == *.fleet-new ]]; then
    echo "rm: ${@: -1}: Operation not permitted" >&2
    return 1
  fi
  command rm "$@"
}
mkdir() {
  if [[ "$FAIL" == mkdir && "$1" == *.fleet-new ]]; then
    echo "mkdir: $1: Operation not permitted" >&2
    return 1
  fi
  command mkdir "$@"
}
mv() {
  if [[ "$FAIL" == aside && "$1" == "$APPDIR/Foo Bar.app" ]] || [[ "$FAIL" == swap && "$1" == *.fleet-new/* ]]; then
    echo "mv: rename $1 to $2: Operation not permitted" >&2
    return 1
  fi
  if [[ "$FAIL" == reappears && "$1" == *.fleet-new/* ]]; then
    command mkdir "$APPDIR/Foo Bar.app" && echo -n updater > "$APPDIR/Foo Bar.app/version"
  fi
  command mv "$@"
}
`
		cmd := exec.Command(bash, "-c", stubs+block)
		cmd.Env = append(os.Environ(), "APPDIR="+appDir+"/", "TMPDIR="+tmpDir, "FAIL="+fail)
		b, err := cmd.CombinedOutput()
		return appDir, tmpDir, string(b), err
	}
	version := func(t *testing.T, appDir string) string {
		b, err := os.ReadFile(filepath.Join(appDir, "Foo Bar.app", "version"))
		if os.IsNotExist(err) {
			return ""
		}
		require.NoError(t, err)
		return string(b)
	}
	entries := func(t *testing.T, appDir string) []string {
		des, err := os.ReadDir(appDir)
		require.NoError(t, err)
		var names []string
		for _, de := range des {
			names = append(names, de.Name())
		}
		return names
	}

	for _, installed := range []bool{true, false} {
		t.Run("installed="+strconv.FormatBool(installed), func(t *testing.T) {
			appDir, tmpDir, out, err := run(t, installed, true, "")
			require.NoError(t, err, out)
			require.Equal(t, "new", version(t, appDir))
			require.Equal(t, []string{"Foo Bar.app"}, entries(t, appDir), "the staged copy, stale leftovers included, is gone")
			require.Contains(t, out, "relaunched "+appDir+"//Foo Bar.app")
			require.Contains(t, out, "quit after staging")
			if installed {
				require.Contains(t, out, "copied while installed")
				b, err := os.ReadFile(filepath.Join(tmpDir, "Foo Bar.app.bkp", "version"))
				require.NoError(t, err)
				require.Equal(t, "old", string(b))
			}

			for _, fail := range []string{"mkdir", "cp", "quit", "aside", "swap"} {
				if fail == "aside" && !installed {
					continue
				}
				appDir, _, out, err := run(t, installed, false, fail)
				var exitErr *exec.ExitError
				require.ErrorAs(t, err, &exitErr, fail+": "+out)
				require.Equal(t, 1, exitErr.ExitCode(), fail+": "+out)
				require.NotContains(t, out, "relaunched", fail)
				if installed {
					require.Equal(t, "old", version(t, appDir), fail)
					require.Equal(t, []string{"Foo Bar.app"}, entries(t, appDir), fail)
				} else {
					require.Empty(t, entries(t, appDir), fail)
				}
			}

			appDir, tmpDir, out, err = run(t, installed, false, "reappears")
			var reappearedErr *exec.ExitError
			require.ErrorAs(t, err, &reappearedErr, out)
			require.Equal(t, 1, reappearedErr.ExitCode(), out)
			require.Contains(t, out, "Foo Bar.app was put back while it was being replaced")
			require.NotContains(t, out, "relaunched")
			require.Equal(t, "updater", version(t, appDir))
			require.Equal(t, []string{"Foo Bar.app"}, entries(t, appDir))
			require.Equal(t, []string{"version"}, entries(t, filepath.Join(appDir, "Foo Bar.app")), "nothing is nested in the app")
			if installed {
				require.DirExists(t, filepath.Join(tmpDir, "Foo Bar.app.bkp"), "the previous version isn't moved into the app either")
			}

			// A leftover that can't be removed must stop the install before the
			// copy, or cp -R would nest the new bundle inside it.
			appDir, _, out, err = run(t, installed, true, "rm")
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr, out)
			require.Equal(t, 1, exitErr.ExitCode(), out)
			require.NotContains(t, out, "copied while installed")
			require.NotContains(t, out, "relaunched")
			if installed {
				require.Equal(t, "old", version(t, appDir))
				require.Equal(t, []string{".Foo Bar.app.fleet-new", "Foo Bar.app"}, entries(t, appDir))
			} else {
				require.Equal(t, []string{".Foo Bar.app.fleet-new"}, entries(t, appDir))
			}
		})
	}
}

// TestInstallScriptAppSwapStagesEveryAppBeforeQuit covers a cask that installs
// several apps from one artifact: all of them are staged before the single
// quit, and a failure after that removes every staged copy.
func TestInstallScriptAppSwapStagesEveryAppBeforeQuit(t *testing.T) {
	script, err := installScriptForApp(inputApp{
		Token:            "foo",
		UniqueIdentifier: "com.example.Foo",
		InstallerFormat:  "dmg",
	}, &brewCask{Artifacts: []*brewArtifact{{App: []optjson.StringOr[*brewAppTarget]{{String: "Foo.app"}, {String: "Foo Helper.app"}}}}})
	require.NoError(t, err)
	quit := "quit_and_track_application 'com.example.Foo'"
	require.Equal(t, 1, strings.Count(script, quit))
	require.Less(t, strings.LastIndex(script, "cp -R"), strings.Index(script, quit))
	require.Less(t, strings.Index(script, quit), strings.Index(script, `mv "$APPDIR/Foo.app"`))
	removeStaged := `rm -rf "$APPDIR/.Foo.app.fleet-new" "$APPDIR/.Foo Helper.app.fleet-new"`
	require.Contains(t, script, quit+" || { "+removeStaged+"; exit 1; }")
	// Each app's move aside and swap.
	require.Equal(t, 4, strings.Count(script, "\n\t"+removeStaged+"\n"))
}

// TestInstallScriptZipExtractStopsOnFailure runs a generated zip install script
// with ditto failing. A partial extraction must not replace the existing app
// or be reported as a successful install.
func TestInstallScriptZipExtractStopsOnFailure(t *testing.T) {
	script, err := installScriptForApp(inputApp{
		Token:            "foo",
		UniqueIdentifier: "com.example.Foo",
		InstallerFormat:  "zip",
	}, &brewCask{Artifacts: []*brewArtifact{{App: []optjson.StringOr[*brewAppTarget]{{String: "Foo.app"}}}}})
	require.NoError(t, err)
	require.Contains(t, script, "\nditto -x -k \"$INSTALLER_PATH\" \"$TMPDIR\" || exit 1\n")

	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	stubs := `stat() { echo alice; }
realpath() { echo /tmp/fleet-test/installer; }
ditto() { echo "ditto: Couldn't read pkzip signature." >&2; return 1; }
sleep() { :; }
sudo() { echo "sudo $*"; }
cp() { echo "cp $*"; }
mv() { echo "mv $*"; }
open() { :; }
ps() { :; }
defaults() { :; }
osascript() { echo true; }
`
	out, err := exec.Command(bash, "-c", stubs+script).CombinedOutput()
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr, string(out))
	require.Equal(t, 1, exitErr.ExitCode(), string(out))
	require.NotContains(t, string(out), "Quitting application")
	require.NotContains(t, string(out), "mv ")
	require.NotContains(t, string(out), "cp -R")
}

// uncheckedExtractions returns archive extraction lines in install scripts
// that carry on after a failed extraction, which would install a partial app
// and report success.
func uncheckedExtractions(script string) []string {
	extract := regexp.MustCompile(`^\s*(sudo\s+)?(ditto\s+-x\S*|unzip|tar\s+-?[a-zA-Z]*x[a-zA-Z]*)\s`)
	stops := regexp.MustCompile(`\|\|\s*exit(\s+(\$\?|[1-9][0-9]*))?\s*$`)
	var unchecked []string
	for line := range strings.SplitSeq(script, "\n") {
		if extract.MatchString(line) && !stops.MatchString(line) {
			unchecked = append(unchecked, strings.TrimSpace(line))
		}
	}
	return unchecked
}

func TestCustomInstallScriptsStopWhenExtractionFails(t *testing.T) {
	paths, err := filepath.Glob("../../inputs/homebrew/scripts/*.sh")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	for _, path := range paths {
		name := filepath.Base(path)
		if strings.Contains(name, "uninstall") {
			continue
		}
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Empty(t, uncheckedExtractions(string(b)), "%s carries on after a failed extraction", name)
	}
}

// TestOutputInstallScriptsStopWhenExtractionFails covers the stored manifests,
// including frozen ones the ingester doesn't rewrite.
func TestOutputInstallScriptsStopWhenExtractionFails(t *testing.T) {
	paths, err := filepath.Glob("../../outputs/*/darwin.json")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	for _, path := range paths {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		var manifest struct {
			Versions []struct {
				InstallScriptRef string `json:"install_script_ref"`
			} `json:"versions"`
			Refs map[string]string `json:"refs"`
		}
		require.NoError(t, json.Unmarshal(b, &manifest), path)
		for _, v := range manifest.Versions {
			require.Empty(t, uncheckedExtractions(manifest.Refs[v.InstallScriptRef]), "%s carries on after a failed extraction", path)
		}
	}
}

// TestInstallScriptStopsWhenAppWontQuit runs generated install scripts in bash
// with osascript and friends stubbed out. An app that's still running after the
// quit timeout must not be replaced: fleetd deletes $TMPDIR after the install,
// taking the moved-aside bundle the app is still running from.
func TestInstallScriptStopsWhenAppWontQuit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	if os.Geteuid() == 0 {
		t.Skip("as root the relaunch goes through /bin/launchctl asuser, which can't be stubbed")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	installers := map[string]struct {
		format   string
		artifact *brewArtifact
		replace  string
	}{
		// The app is staged before the quit, so it's replaced once the staged copy is moved into place.
		"app": {"zip", &brewArtifact{App: []optjson.StringOr[*brewAppTarget]{{String: "Foo.app"}}}, `mv /Applications//.Foo.app.fleet-new`},
		"pkg": {"pkg", &brewArtifact{Pkg: []optjson.StringOr[*brewPkgChoices]{{String: "Foo-1.0.pkg"}}}, `installer -pkg`},
	}

	// mode is how the app responds: "not-running", "quits", "ignores" (accepts
	// the quit event but keeps running), "cancels" (the user cancels a save
	// prompt, so the quit event fails), "gone" ('is running' reports an app
	// with no process, so every quit fails with -600), "exits" (accepts the
	// first quit, then fails later ones with -600 while it exits), "lingers"
	// (every quit fails with -600, and its process is gone only after the
	// first one), or "unreachable" (every quit fails with -600 while its
	// process keeps running). sleep advances SECONDS so the timeout loop
	// doesn't take real time. The helper runs the quit in a command
	// substitution, so the stub counts quits in a file rather than a variable.
	run := func(t *testing.T, script, mode string) (string, error) {
		stubs := `mode=` + mode + `
quit_file=` + shellSingleQuote(filepath.Join(t.TempDir(), "quits")) + `
stat() { echo alice; }
realpath() { echo /tmp/fleet-test/installer; }
ditto() { :; }
sleep() { SECONDS=$((SECONDS + $1)); }
sudo() { echo "sudo $*"; }
` + rootCommandStubs + `open() { :; }
ps() {
  local quits=0
  [[ -e "$quit_file" ]] && quits=$(grep -c . "$quit_file")
  if [[ "$mode" == unreachable || ( "$mode" == lingers && $quits -lt 2 ) ]]; then
    echo /Applications/Foo.app/Contents/MacOS/Foo
  fi
}
defaults() { [[ "$*" == "read /Applications/Foo.app/Contents/Info CFBundleIdentifier" ]] && echo com.example.Foo; }
osascript() {
  local quits=0
  [[ -e "$quit_file" ]] && quits=$(grep -c . "$quit_file")
  case "$4" in
    *" to quit")
      echo quit >> "$quit_file"
      [[ "$mode" == cancels ]] && return 1
      if [[ "$mode" == gone || "$mode" == lingers || "$mode" == unreachable || ( "$mode" == exits && $quits -gt 0 ) ]]; then
        echo "36:76: execution error: Application isn’t running. (-600)" >&2
        return 1
      fi
      return 0
      ;;
    *" is running")
      if [[ "$mode" == not-running || ( "$mode" == quits && $quits -gt 0 ) ]]; then echo false; else echo true; fi
      ;;
  esac
}
`
		out, err := exec.Command(bash, "-c", stubs+script).CombinedOutput()
		return string(out), err
	}

	for name, installer := range installers {
		t.Run(name, func(t *testing.T) {
			script, err := installScriptForApp(inputApp{
				Token:            "foo",
				UniqueIdentifier: "com.example.Foo",
				InstallerFormat:  installer.format,
			}, &brewCask{Artifacts: []*brewArtifact{installer.artifact}})
			require.NoError(t, err)

			out, err := run(t, script, "not-running")
			require.NoError(t, err, out)
			require.Contains(t, out, installer.replace)
			require.NotContains(t, out, "Quitting application")
			require.NotContains(t, out, "Relaunching application")

			for _, mode := range []string{"quits", "exits", "lingers"} {
				out, err = run(t, script, mode)
				require.NoError(t, err, out)
				require.Contains(t, out, "Application 'com.example.Foo' quit successfully.")
				require.Contains(t, out, installer.replace)
				require.Contains(t, out, "Relaunching application 'com.example.Foo'...")
			}

			out, err = run(t, script, "gone")
			require.NoError(t, err, out)
			require.Contains(t, out, "Application 'com.example.Foo' isn't running; it won't be relaunched.")
			require.NotContains(t, out, "did not quit")
			require.Contains(t, out, installer.replace)
			require.NotContains(t, out, "Relaunching application")

			for _, mode := range []string{"ignores", "cancels", "unreachable"} {
				out, err = run(t, script, mode)
				var exitErr *exec.ExitError
				require.ErrorAs(t, err, &exitErr, out)
				require.Equal(t, 1, exitErr.ExitCode(), out)
				require.Contains(t, out, "Application 'com.example.Foo' did not quit.")
				require.NotContains(t, out, installer.replace)
				require.NotContains(t, out, "Relaunching application")
				if name == "app" {
					// Once before the copy, once after the failed quit.
					require.Equal(t, 2, strings.Count(out, "rm -rf /Applications//.Foo.app.fleet-new"), out)
				}
			}
		})
	}
}

// TestQuitHelpersForceQuitWhenAppWontQuit runs both quit helpers against an
// app that ignores the quit event. Its console-user processes get SIGTERM,
// then SIGKILL, and the caller only carries on once none is left.
func TestQuitHelpersForceQuitWhenAppWontQuit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	// mode is what ends the app: "term", "kill", "nothing", "exited" (it quits
	// just after the polite window, before its processes are listed), "unseen"
	// (ps doesn't list it, but it still 'is running'), "other-user" (it runs in
	// another user's session, so nothing is signalled) or "ps-fails".
	run := func(t *testing.T, helper, call, mode string) (string, error) {
		stubs := `mode=` + mode + `
signal_file=` + shellSingleQuote(filepath.Join(t.TempDir(), "signals")) + `
stat() { echo alice; }
id() { echo 501; }
sleep() { SECONDS=$((SECONDS + $1)); }
kill() { echo "kill $*"; echo "$1" >> "$signal_file"; }
sudo() { echo "sudo $*"; shift 2; "$@"; }
ps() {
  [[ "$mode" == exited ]] && touch "$signal_file.exited"
  [[ "$mode" == exited || "$mode" == unseen ]] && return 0
  [[ "$mode" == ps-fails && "$*" == *pid=* ]] && return 1
  [[ "$mode" == term ]] && grep -qs -- -TERM "$signal_file" && return 0
  [[ "$mode" == kill ]] && grep -qs -- -KILL "$signal_file" && return 0
  local uid=501
  [[ "$mode" == other-user ]] && uid=502
  if [[ "$*" == *pid=* ]]; then
    echo "  321 $uid /Applications/My Foo.app/Contents/MacOS/Foo"
    echo "  322 $uid /Applications/My Foo.app/Contents/Frameworks/Foo Helper.app/Contents/MacOS/Foo Helper"
    echo "  323 0 /Applications/My Foo.app/Contents/MacOS/food"
    echo "  324 $uid /Applications/Bar.app/Contents/MacOS/Bar"
  else
    echo "/Applications/My Foo.app/Contents/MacOS/Foo"
  fi
}
defaults() {
  case "$2" in
    "/Applications/My Foo.app/Contents/Info") echo com.example.foo ;;
    "/Applications/My Foo.app/Contents/Frameworks/Foo Helper.app/Contents/Info") echo com.example.Foo.helper ;;
    *) echo com.example.Bar ;;
  esac
}
osascript() {
  case "$4" in
    *" to quit") echo "execution error: Foo got an error: User canceled. (-128)" >&2; return 1 ;;
    *" is running") [[ -e "$signal_file.exited" ]] && echo false || echo true ;;
  esac
}
`
		script := stubs + appProcessRunningFunc + forceQuitApplicationFunc + helper + call + " com.example.Foo || exit 1\necho carried-on\n"
		out, err := exec.Command(bash, "-c", script).CombinedOutput()
		return string(out), err
	}

	helpers := map[string]string{
		"quit_application":           quitApplicationFunc,
		"quit_and_track_application": quitAndTrackApplicationFunc,
	}
	for call, helper := range helpers {
		t.Run(call, func(t *testing.T) {
			out, err := run(t, helper, call, "term")
			require.NoError(t, err, out)
			require.Contains(t, out, "Application 'com.example.Foo' did not quit.")
			require.Contains(t, out, "Last quit error: execution error: Foo got an error: User canceled. (-128)")
			require.Contains(t, out, "kill -TERM 321\n")
			if os.Geteuid() == 0 {
				require.Contains(t, out, "sudo -u alice kill -TERM 321\n")
			}
			require.NotContains(t, out, "-KILL")
			require.Contains(t, out, "Application 'com.example.Foo' stopped.")
			require.Contains(t, out, "carried-on")

			out, err = run(t, helper, call, "kill")
			require.NoError(t, err, out)
			require.Contains(t, out, "kill -TERM 321\n")
			require.Contains(t, out, "kill -KILL 321\n")
			require.Contains(t, out, "carried-on")

			out, err = run(t, helper, call, "exited")
			require.NoError(t, err, out)
			require.Contains(t, out, "Application 'com.example.Foo' did not quit.")
			require.Contains(t, out, "Application 'com.example.Foo' is no longer running.")
			require.NotContains(t, out, "kill ")
			require.Contains(t, out, "carried-on")

			for mode, msg := range map[string]string{
				"nothing":    "Application 'com.example.Foo' did not stop.",
				"unseen":     "Found no process to stop for application 'com.example.Foo'.",
				"other-user": "Found no process to stop for application 'com.example.Foo'.",
				"ps-fails":   "Couldn't check whether application 'com.example.Foo' is running.",
			} {
				out, err = run(t, helper, call, mode)
				var exitErr *exec.ExitError
				require.ErrorAs(t, err, &exitErr, out)
				require.Equal(t, 1, exitErr.ExitCode(), out)
				require.Contains(t, out, msg)
				require.NotContains(t, out, "carried-on")
				if mode != "nothing" {
					require.NotContains(t, out, "kill ")
				}
			}
		})
	}
}

// TestCustomInstallScriptsStopWhenAppWontQuit checks the quit helper copies in
// custom install scripts. A copy that confirms the quit with pgrep reports
// success while the app keeps running, since pgrep -f never matches the bundle
// id. A call that carries on after a failed quit must be listed here with the
// reason it's safe.
func TestCustomInstallScriptsStopWhenAppWontQuit(t *testing.T) {
	continuesAnyway := map[string]string{
		"docker_desktop_install.sh": "runs under set -e",
		"expressvpn-install.sh":     "vpn-installer.sh kills the app's processes before replacing it",
		"harmony-sase-install.sh":   "the pkg force-quits the app",
		"logitune-install.sh":       "the pkg's preinstall force-kills the app",
		"mozilla-vpn-install.sh":    "only once the installer has timed out, after the payload is in place",
		"qgis-ltr-install.sh":       "quit_app_at_path force-kills the app if it won't close",
	}
	quitCall := regexp.MustCompile(`^\s*quit_\w+(\s|$)`)
	// kicad-install.sh's abort_install relaunches the apps and exits 1. The
	// braced form removes the staged copy first.
	stopsOnFailure := regexp.MustCompile(`\|\|\s*(\{.*;\s*)?(exit(\s+[1-9][0-9]*)?|abort_install)(;\s*\})?\s*$`)

	paths, err := filepath.Glob("../../inputs/homebrew/scripts/*.sh")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	for _, path := range paths {
		name := filepath.Base(path)
		if strings.Contains(name, "uninstall") {
			continue
		}
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		for line := range strings.SplitSeq(string(b), "\n") {
			require.NotContains(t, line, `pgrep -f "$bundle_id"`, "%s confirms the quit with pgrep", name)
			if !quitCall.MatchString(line) || stopsOnFailure.MatchString(line) {
				continue
			}
			_, ok := continuesAnyway[name]
			require.True(t, ok, "%s: %q carries on when the app won't quit", name, strings.TrimSpace(line))
		}
	}
}

// TestCustomScriptsCountNoProcessAsQuit checks that custom scripts with a quit
// loop count a -600 quit as quit, like the generated helpers. Without it, an
// app that 'is running' keeps reporting after its process is gone blocks the
// install or uninstall. Like the generated helpers, they only do so when
// app_process_running finds no process, and a missing or stale copy of it
// would let a -600 through while the app still runs.
func TestCustomScriptsCountNoProcessAsQuit(t *testing.T) {
	bestEffort := map[string]string{
		"adobe-cc-uninstall.sh": "quit_app never fails; kill_app_at_path stops what's left",
	}
	paths, err := filepath.Glob("../../inputs/homebrew/scripts/*.sh")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	for _, path := range paths {
		name := filepath.Base(path)
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		script := string(b)
		if _, ok := bestEffort[name]; ok || !strings.Contains(script, "tell application id (item 1 of argv) to quit") {
			continue
		}
		require.Contains(t, script, `== *"(-600)" ]] && ! app_process_running "$bundle_id"; then`, "%s doesn't count a -600 quit as quit, or doesn't check for a process first", name)
		require.Contains(t, script, appProcessRunningFunc, "%s has a missing or stale copy of app_process_running", name)
	}
}

// TestCustomScriptsSkipRelaunchWhenAppWasntRunning runs the custom install
// scripts that track whether the app was running themselves. Like
// quit_and_track_application, an app whose first quit gets -600 with no
// process left wasn't running, so it isn't relaunched; one that gets -600 after
// a quit went through is exiting, so it is.
func TestCustomScriptsSkipRelaunchWhenAppWasntRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	if os.Geteuid() == 0 {
		t.Skip("as root gyazo_install.sh relaunches through /bin/launchctl asuser, which can't be stubbed")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	relaunched := map[string]string{
		"google_chrome_install.sh": "Restarting Chrome for user: alice",
		"zoom_install.sh":          "Restarting Zoom for user: alice",
		"gyazo_install.sh":         "Relaunching application 'com.gyazo.menu'...",
	}
	// mode is "gone" (every quit fails with -600) or "exits" (accepts the first
	// quit, then fails later ones with -600).
	stubs := func(t *testing.T, mode string) string {
		return `mode=` + mode + `
quit_file=` + shellSingleQuote(filepath.Join(t.TempDir(), "quits")) + `
INSTALLER_PATH=/tmp/fleet-test/installer.pkg
stat() { echo alice; }
sleep() { SECONDS=$((SECONDS + $1)); }
sudo() { echo "sudo $*"; }
open() { :; }
installer() { :; }
ps() { :; }
osascript() {
  local quits=0
  [[ -e "$quit_file" ]] && quits=$(grep -c . "$quit_file")
  case "$*" in
    *" to quit"*)
      echo quit >> "$quit_file"
      if [[ "$mode" == gone || $quits -gt 0 ]]; then
        echo "36:76: execution error: Application isn’t running. (-600)" >&2
        return 1
      fi
      ;;
    *" is running"*) echo true ;;
  esac
}
`
	}
	for name, relaunch := range relaunched {
		t.Run(name, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("../../inputs/homebrew/scripts", name))
			require.NoError(t, err)

			out, err := exec.Command(bash, "-c", stubs(t, "gone")+string(b)).CombinedOutput()
			require.NoError(t, err, string(out))
			require.Contains(t, string(out), "isn't running; it won't be relaunched.")
			require.NotContains(t, string(out), relaunch)

			out, err = exec.Command(bash, "-c", stubs(t, "exits")+string(b)).CombinedOutput()
			require.NoError(t, err, string(out))
			require.Contains(t, string(out), "quit successfully.")
			require.Contains(t, string(out), relaunch)
		})
	}
}

// TestMozillaVPNScriptsStopOnlyTheGUI runs the Mozilla VPN scripts against a
// fake process table. They signal only the GUI, never the browsers' native
// messaging hosts (same executable) or the daemon, force-quit a GUI that
// ignores SIGTERM, and stop before installing or removing anything if it
// survives that. An installer that doesn't return gets the GUI it opened
// quit, then is stopped.
func TestMozillaVPNScriptsStopOnlyTheGUI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	readScript := func(name string) string {
		b, err := os.ReadFile(filepath.Join("../../inputs/homebrew/scripts", name))
		require.NoError(t, err)
		return string(b)
	}
	install := readScript("mozilla-vpn-install.sh")
	uninstall := readScript("mozilla-vpn-uninstall.sh")

	// The install script cases cover the helpers, so both copies must match.
	helpers := regexp.MustCompile(`(?s)\nmozilla_vpn_pids\(\) \{.*?\nquit_mozilla_vpn\(\) \{.*?\n\}\n`)
	require.NotEmpty(t, helpers.FindString(install))
	require.Equal(t, helpers.FindString(install), helpers.FindString(uninstall))

	// Everything after the quit call removes files, so it's replaced with a marker.
	quitCall := "\nquit_mozilla_vpn || exit 1\n"
	i := strings.Index(uninstall, quitCall)
	require.Positive(t, i)
	uninstall = uninstall[:i+len(quitCall)] + "echo 'Removing Mozilla VPN.'\n"

	// Each process is "<pid> <behavior> <args>". It exits on SIGTERM ("exits"),
	// only on SIGKILL ("stubborn"), or never ("unkillable"). installerMode is
	// "returns", "opens-gui" (opens pid 301, which exits on SIGTERM, and doesn't
	// return until it's gone), or "hangs".
	run := func(t *testing.T, script, installerMode string, procs ...string) (out, signals string, err error) {
		dir := t.TempDir()
		procFile := filepath.Join(dir, "procs")
		sigFile := filepath.Join(dir, "signals")
		require.NoError(t, os.WriteFile(procFile, []byte(strings.Join(procs, "\n")+"\n"), 0o600))
		require.NoError(t, os.WriteFile(sigFile, nil, 0o600))
		stubs := `procs=` + shellSingleQuote(procFile) + `
signals=` + shellSingleQuote(sigFile) + `
installer_mode=` + installerMode + `
INSTALLER_PATH=/tmp/fleet-test/MozillaVPN.pkg
# Not "command sleep": bash 3.2 execs it in place of the backgrounded installer.
sleep() { /bin/sleep 0.01; }
scutil() { :; }
sudo() { echo "sudo $*"; }
# The waits are bounded, so a script that never stops the installer fails the
# test instead of hanging it.
installer() {
  echo "installer $*"
  case "$installer_mode" in
    opens-gui)
      echo "301 exits /Applications/Mozilla VPN.app/Contents/MacOS/Mozilla VPN" >> "$procs"
      for _ in {1..3000}; do
        grep -q '^301 ' "$procs" || return 0
        /bin/sleep 0.01
      done ;;
    hangs)
      for _ in {1..3000}; do /bin/sleep 0.01; done ;;
  esac
}
ps() { grep . "$procs" | cut -d' ' -f1,3-; }
kill() {
  local sig="$1" pid behavior
  shift
  for pid in "$@"; do
    # Real processes, such as the backgrounded installer.
    if ! grep -q "^$pid " "$procs"; then
      command kill "$sig" "$pid" || return
      [[ "$sig" == -0 ]] || echo "$sig installer" >> "$signals"
      continue
    fi
    echo "$sig $pid" >> "$signals"
    behavior=$(awk -v p="$pid" '$1 == p { print $2 }' "$procs")
    case "$sig $behavior" in
      "-TERM exits" | "-KILL exits" | "-KILL stubborn")
        awk -v p="$pid" '$1 != p' "$procs" > "$procs.new" && command mv "$procs.new" "$procs" ;;
    esac
  done
}
`
		b, err := exec.Command(bash, "-c", stubs+script).CombinedOutput()
		sigs, readErr := os.ReadFile(sigFile)
		require.NoError(t, readErr)
		return string(b), string(sigs), err
	}
	requireExit1 := func(t *testing.T, err error, out string) {
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr, out)
		require.Equal(t, 1, exitErr.ExitCode(), out)
	}

	const exe = "/Applications/Mozilla VPN.app/Contents/MacOS/Mozilla VPN"
	others := []string{
		"201 unkillable " + exe + " /Library/Application Support/Mozilla/NativeMessagingHosts/mozillavpn.json vpn@mozilla.com",
		"202 unkillable " + exe + " chrome-extension://abcdefghijklmnop/",
		"203 unkillable /Applications/Mozilla VPN.app/Contents/Library/LaunchServices/org.mozilla.macos.FirefoxVPN.daemon",
	}

	t.Run("not running", func(t *testing.T) {
		out, signals, err := run(t, install, "returns", others...)
		require.NoError(t, err, out)
		require.Empty(t, signals)
		require.NotContains(t, out, "Quitting Mozilla VPN")
		require.Contains(t, out, "installer -pkg /tmp/fleet-test/MozillaVPN.pkg -target /")
	})

	t.Run("quits on SIGTERM", func(t *testing.T) {
		procs := append([]string{"101 exits " + exe, "102 exits " + exe + " ui --updated"}, others...)
		out, signals, err := run(t, install, "returns", procs...)
		require.NoError(t, err, out)
		require.Equal(t, "-TERM 101\n-TERM 102\n", signals)
		require.Contains(t, out, "Mozilla VPN quit successfully.")
		require.Contains(t, out, "installer -pkg")
	})

	t.Run("force-quit after SIGTERM", func(t *testing.T) {
		out, signals, err := run(t, install, "returns", append([]string{"101 stubborn " + exe}, others...)...)
		require.NoError(t, err, out)
		require.Equal(t, "-TERM 101\n-KILL 101\n", signals)
		require.Contains(t, out, "Mozilla VPN didn't quit; forcing it to quit.")
		require.Contains(t, out, "installer -pkg")
	})

	t.Run("install stops when the GUI survives", func(t *testing.T) {
		out, signals, err := run(t, install, "returns", "101 unkillable "+exe)
		requireExit1(t, err, out)
		require.Equal(t, "-TERM 101\n-KILL 101\n", signals)
		require.Contains(t, out, "Mozilla VPN did not quit.")
		require.NotContains(t, out, "installer")
	})

	// Shorter deadlines, since each fake second is a real sleep.
	quickInstall := strings.NewReplacer("wait_for_installer 300", "wait_for_installer 20", "wait_for_installer 60", "wait_for_installer 5").Replace(install)
	require.NotEqual(t, install, quickInstall)

	t.Run("installer waits on the GUI it opened", func(t *testing.T) {
		out, signals, err := run(t, quickInstall, "opens-gui", others...)
		require.NoError(t, err, out)
		require.Equal(t, "-TERM 301\n", signals)
		require.Contains(t, out, "The installer hasn't finished after 5 minutes.")
		require.Contains(t, out, "Mozilla VPN quit successfully.")
		require.NotContains(t, out, "Stopping it.")
	})

	t.Run("installer never returns", func(t *testing.T) {
		out, signals, err := run(t, quickInstall, "hangs", others...)
		requireExit1(t, err, out)
		require.Equal(t, "-TERM installer\n", signals)
		require.Contains(t, out, "The installer is still running. Stopping it.")
	})

	t.Run("uninstall", func(t *testing.T) {
		out, _, err := run(t, uninstall, "returns", "101 unkillable "+exe)
		requireExit1(t, err, out)
		require.NotContains(t, out, "Removing Mozilla VPN.")

		out, signals, err := run(t, uninstall, "returns", append([]string{"101 exits " + exe}, others...)...)
		require.NoError(t, err, out)
		require.Equal(t, "-TERM 101\n", signals)
		require.Contains(t, out, "Removing Mozilla VPN.")
	})
}

// TestTailscaleScriptsStopOnlyTheGUI runs the Tailscale scripts against a fake
// process table. They signal only the GUI, never the CLI (same executable,
// with arguments), the network extension or the login item. The install
// relaunches the app only when it was running and the pkg's postinstall didn't
// reopen it.
func TestTailscaleScriptsStopOnlyTheGUI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	if os.Geteuid() == 0 {
		t.Skip("as root the relaunch goes through /bin/launchctl asuser, which can't be stubbed")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	readScript := func(name string) string {
		b, err := os.ReadFile(filepath.Join("../../inputs/homebrew/scripts", name))
		require.NoError(t, err)
		return string(b)
	}
	install := readScript("tailscale-install.sh")
	uninstall := readScript("tailscale-uninstall.sh")

	// The install script cases cover the helpers, so both copies must match.
	helpers := regexp.MustCompile(`(?s)\ntailscale_pids\(\) \{.*?\nquit_tailscale\(\) \{.*?\n\}\n`)
	require.NotEmpty(t, helpers.FindString(install))
	require.Equal(t, helpers.FindString(install), helpers.FindString(uninstall))

	// Everything after the quit call removes files, so it's replaced with a marker.
	quitCall := "\nquit_tailscale || exit 1\n"
	i := strings.Index(uninstall, quitCall)
	require.Positive(t, i)
	uninstall = uninstall[:i+len(quitCall)] + "echo 'Removing Tailscale.'\n"

	const exe = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"

	// Each process is "<pid> <behavior> <args>". It exits on SIGTERM ("exits"),
	// only on SIGKILL ("stubborn"), or never ("unkillable"). With reopen set,
	// the installer stub starts the GUI again, as the pkg's postinstall does.
	// opens records the arguments of each open call.
	run := func(t *testing.T, script string, reopen bool, procs ...string) (out, signals, opens string, err error) {
		dir := t.TempDir()
		procFile := filepath.Join(dir, "procs")
		sigFile := filepath.Join(dir, "signals")
		openFile := filepath.Join(dir, "opens")
		require.NoError(t, os.WriteFile(procFile, []byte(strings.Join(procs, "\n")+"\n"), 0o600))
		require.NoError(t, os.WriteFile(sigFile, nil, 0o600))
		require.NoError(t, os.WriteFile(openFile, nil, 0o600))
		reopenProc := ""
		if reopen {
			reopenProc = "301 exits " + exe
		}
		stubs := `procs=` + shellSingleQuote(procFile) + `
signals=` + shellSingleQuote(sigFile) + `
reopen=` + shellSingleQuote(reopenProc) + `
opens=` + shellSingleQuote(openFile) + `
INSTALLER_PATH=/tmp/fleet-test/Tailscale.pkg
sleep() { :; }
scutil() { :; }
stat() { echo alice; }
sudo() { echo "sudo $*"; }
open() { echo "$*" >> "$opens"; }
installer() {
  echo "installer $*"
  [[ -z "$reopen" ]] || echo "$reopen" >> "$procs"
}
ps() { grep . "$procs" | sed -E 's/^([0-9]+) [a-z]+ /  \1 /'; }
kill() {
  local sig="$1" pid behavior
  shift
  for pid in "$@"; do
    echo "$sig $pid" >> "$signals"
    behavior=$(awk -v p="$pid" '$1 == p { print $2 }' "$procs")
    case "$sig $behavior" in
      "-TERM exits" | "-KILL exits" | "-KILL stubborn")
        awk -v p="$pid" '$1 != p' "$procs" > "$procs.new" && command mv "$procs.new" "$procs" ;;
    esac
  done
}
`
		b, err := exec.Command(bash, "-c", stubs+script).CombinedOutput()
		sigs, readErr := os.ReadFile(sigFile)
		require.NoError(t, readErr)
		opened, readErr := os.ReadFile(openFile)
		require.NoError(t, readErr)
		return string(b), string(sigs), string(opened), err
	}
	requireExit1 := func(t *testing.T, err error, out string) {
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr, out)
		require.Equal(t, 1, exitErr.ExitCode(), out)
	}

	others := []string{
		"201 unkillable " + exe + " status",
		"202 unkillable " + exe + " serve 3000",
		"203 unkillable /Library/SystemExtensions/0A1B2C3D-4E5F-6789-ABCD-EF0123456789/io.tailscale.ipn.macsys.network-extension.systemextension/Contents/MacOS/io.tailscale.ipn.macsys.network-extension",
		"204 unkillable " + strings.TrimSuffix(exe, "MacOS/Tailscale") + "Library/LoginItems/TailscaleLoginItemHelper-macsys.app/Contents/MacOS/TailscaleLoginItemHelper-macsys",
	}
	const relaunch = "Relaunching application 'io.tailscale.ipn.macsys'..."

	t.Run("not running", func(t *testing.T) {
		for _, reopen := range []bool{false, true} {
			out, signals, opens, err := run(t, install, reopen, others...)
			require.NoError(t, err, out)
			require.Empty(t, signals)
			require.Empty(t, opens)
			require.NotContains(t, out, "Quitting Tailscale")
			require.Contains(t, out, "installer -pkg /tmp/fleet-test/Tailscale.pkg -target /")
			require.NotContains(t, out, relaunch)
		}
	})

	t.Run("quits on SIGTERM, postinstall reopens it", func(t *testing.T) {
		out, signals, opens, err := run(t, install, true, append([]string{"101 exits " + exe}, others...)...)
		require.NoError(t, err, out)
		require.Equal(t, "-TERM 101\n", signals)
		require.Empty(t, opens)
		require.Contains(t, out, "Tailscale quit successfully.")
		require.Contains(t, out, "installer -pkg")
		require.NotContains(t, out, relaunch)
	})

	t.Run("quits on SIGTERM, relaunched when postinstall doesn't reopen it", func(t *testing.T) {
		out, signals, opens, err := run(t, install, false, append([]string{"101 exits " + exe}, others...)...)
		require.NoError(t, err, out)
		require.Equal(t, "-TERM 101\n", signals)
		require.Equal(t, "-b io.tailscale.ipn.macsys\n", opens)
		require.Contains(t, out, "installer -pkg")
		require.Contains(t, out, relaunch)
		require.Less(t, strings.Index(out, "installer -pkg"), strings.Index(out, relaunch))
	})

	t.Run("force-quit after SIGTERM", func(t *testing.T) {
		out, signals, _, err := run(t, install, true, append([]string{"101 stubborn " + exe}, others...)...)
		require.NoError(t, err, out)
		require.Equal(t, "-TERM 101\n-KILL 101\n", signals)
		require.Contains(t, out, "Tailscale didn't quit; forcing it to quit.")
		require.Contains(t, out, "installer -pkg")
	})

	t.Run("install stops when the GUI survives", func(t *testing.T) {
		out, signals, opens, err := run(t, install, true, "101 unkillable "+exe)
		requireExit1(t, err, out)
		require.Empty(t, opens)
		require.Equal(t, "-TERM 101\n-KILL 101\n", signals)
		require.Contains(t, out, "Tailscale did not quit.")
		require.NotContains(t, out, "installer")
		require.NotContains(t, out, relaunch)
	})

	t.Run("uninstall", func(t *testing.T) {
		out, _, _, err := run(t, uninstall, false, "101 unkillable "+exe)
		requireExit1(t, err, out)
		require.NotContains(t, out, "Removing Tailscale.")

		out, signals, opens, err := run(t, uninstall, false, append([]string{"101 exits " + exe}, others...)...)
		require.NoError(t, err, out)
		require.Equal(t, "-TERM 101\n", signals)
		require.Empty(t, opens)
		require.Contains(t, out, "Removing Tailscale.")
		require.NotContains(t, out, relaunch)
	})
}

// TestPureVPNScriptsStopOnlyTheGUI runs the PureVPN scripts against a fake
// process table. They signal only the GUI, never the helper tool, login item,
// system extensions or autofill extension, force-quit a GUI that ignores
// SIGTERM, and stop before installing or removing anything if it survives. The
// install relaunches the app only when it was running and the pkg's
// postinstall didn't reopen it.
func TestPureVPNScriptsStopOnlyTheGUI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	if os.Geteuid() == 0 {
		t.Skip("as root the relaunch goes through /bin/launchctl asuser, which can't be stubbed")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	readScript := func(name string) string {
		b, err := os.ReadFile(filepath.Join("../../inputs/homebrew/scripts", name))
		require.NoError(t, err)
		return string(b)
	}
	install := readScript("purevpn-install.sh")
	uninstall := readScript("purevpn-uninstall.sh")

	// The install script cases cover the helpers, so both copies must match.
	helpers := regexp.MustCompile(`(?s)\npurevpn_pids\(\) \{.*?\nquit_purevpn\(\) \{.*?\n\}\n`)
	require.NotEmpty(t, helpers.FindString(install))
	require.Equal(t, helpers.FindString(install), helpers.FindString(uninstall))

	// Everything after the quit call removes files, so it's replaced with a marker.
	quitCall := "\nquit_purevpn || exit 1\n"
	i := strings.Index(uninstall, quitCall)
	require.Positive(t, i)
	uninstall = uninstall[:i+len(quitCall)] + "echo 'Removing PureVPN.'\n"

	const exe = "/Applications/PureVPN.app/Contents/MacOS/PureVPN"

	// Each process is "<pid> <behavior> <args>". It exits on SIGTERM ("exits"),
	// only on SIGKILL ("stubborn"), or never ("unkillable"). With reopen set,
	// the installer stub starts the GUI again, as the pkg's postinstall does.
	// opens records the arguments of each open call.
	run := func(t *testing.T, script string, reopen bool, procs ...string) (out, signals, opens string, err error) {
		dir := t.TempDir()
		procFile := filepath.Join(dir, "procs")
		sigFile := filepath.Join(dir, "signals")
		openFile := filepath.Join(dir, "opens")
		require.NoError(t, os.WriteFile(procFile, []byte(strings.Join(procs, "\n")+"\n"), 0o600))
		require.NoError(t, os.WriteFile(sigFile, nil, 0o600))
		require.NoError(t, os.WriteFile(openFile, nil, 0o600))
		reopenProc := ""
		if reopen {
			reopenProc = "301 exits " + exe
		}
		stubs := `procs=` + shellSingleQuote(procFile) + `
signals=` + shellSingleQuote(sigFile) + `
reopen=` + shellSingleQuote(reopenProc) + `
opens=` + shellSingleQuote(openFile) + `
INSTALLER_PATH=/tmp/fleet-test/PureVPN.pkg
sleep() { :; }
scutil() { :; }
stat() { echo alice; }
sudo() { echo "sudo $*"; }
open() { echo "$*" >> "$opens"; }
installer() {
  echo "installer $*"
  [[ -z "$reopen" ]] || echo "$reopen" >> "$procs"
}
ps() { grep . "$procs" | sed -E 's/^([0-9]+) [a-z]+ /  \1 /'; }
kill() {
  local sig="$1" pid behavior
  shift
  for pid in "$@"; do
    echo "$sig $pid" >> "$signals"
    behavior=$(awk -v p="$pid" '$1 == p { print $2 }' "$procs")
    case "$sig $behavior" in
      "-TERM exits" | "-KILL exits" | "-KILL stubborn")
        awk -v p="$pid" '$1 != p' "$procs" > "$procs.new" && command mv "$procs.new" "$procs" ;;
    esac
  done
}
`
		b, err := exec.Command(bash, "-c", stubs+script).CombinedOutput()
		sigs, readErr := os.ReadFile(sigFile)
		require.NoError(t, readErr)
		opened, readErr := os.ReadFile(openFile)
		require.NoError(t, readErr)
		return string(b), string(sigs), string(opened), err
	}
	requireExit1 := func(t *testing.T, err error, out string) {
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr, out)
		require.Equal(t, 1, exitErr.ExitCode(), out)
	}

	others := []string{
		"201 unkillable /Library/PrivilegedHelperTools/com.purevpn.app.mac.helpertool",
		"202 unkillable /Applications/PureVPN.app/Contents/Library/LoginItems/PureVPNLauncher.app/Contents/MacOS/PureVPNLauncher",
		"203 unkillable /Library/SystemExtensions/0A1B2C3D-4E5F-6789-ABCD-EF0123456789/com.purevpn.mac.packet-tunnel.systemextension/Contents/MacOS/com.purevpn.mac.packet-tunnel",
		"204 unkillable /Library/SystemExtensions/1A1B2C3D-4E5F-6789-ABCD-EF0123456789/com.purevpn.app.mac.wireguard-packet-tunnel.systemextension/Contents/MacOS/com.purevpn.app.mac.wireguard-packet-tunnel",
		"205 unkillable /Applications/PureVPN.app/Contents/PlugIns/autofill.appex/Contents/MacOS/autofill",
	}
	const relaunch = "Relaunching application 'com.purevpn.app.mac'..."

	t.Run("not running", func(t *testing.T) {
		for _, reopen := range []bool{false, true} {
			out, signals, opens, err := run(t, install, reopen, others...)
			require.NoError(t, err, out)
			require.Empty(t, signals)
			require.Empty(t, opens)
			require.NotContains(t, out, "Quitting PureVPN")
			require.Contains(t, out, "installer -pkg /tmp/fleet-test/PureVPN.pkg -target /")
			require.NotContains(t, out, relaunch)
		}
	})

	t.Run("quits on SIGTERM, postinstall reopens it", func(t *testing.T) {
		procs := append([]string{"101 exits " + exe, "102 exits " + exe + " -NSDocumentRevisionsDebugMode YES"}, others...)
		out, signals, opens, err := run(t, install, true, procs...)
		require.NoError(t, err, out)
		require.Equal(t, "-TERM 101\n-TERM 102\n", signals)
		require.Empty(t, opens)
		require.Contains(t, out, "PureVPN quit successfully.")
		require.Contains(t, out, "installer -pkg")
		require.NotContains(t, out, relaunch)
	})

	t.Run("quits on SIGTERM, relaunched when postinstall doesn't reopen it", func(t *testing.T) {
		out, signals, opens, err := run(t, install, false, append([]string{"101 exits " + exe}, others...)...)
		require.NoError(t, err, out)
		require.Equal(t, "-TERM 101\n", signals)
		require.Equal(t, "-b com.purevpn.app.mac\n", opens)
		require.Contains(t, out, "installer -pkg")
		require.Contains(t, out, relaunch)
		require.Less(t, strings.Index(out, "installer -pkg"), strings.Index(out, relaunch))
	})

	t.Run("force-quit after SIGTERM", func(t *testing.T) {
		out, signals, _, err := run(t, install, true, append([]string{"101 stubborn " + exe}, others...)...)
		require.NoError(t, err, out)
		require.Equal(t, "-TERM 101\n-KILL 101\n", signals)
		require.Contains(t, out, "PureVPN didn't quit; forcing it to quit.")
		require.Contains(t, out, "installer -pkg")
	})

	t.Run("install stops when the GUI survives", func(t *testing.T) {
		out, signals, opens, err := run(t, install, true, "101 unkillable "+exe)
		requireExit1(t, err, out)
		require.Empty(t, opens)
		require.Equal(t, "-TERM 101\n-KILL 101\n", signals)
		require.Contains(t, out, "PureVPN did not quit.")
		require.NotContains(t, out, "installer")
		require.NotContains(t, out, relaunch)
	})

	t.Run("uninstall", func(t *testing.T) {
		out, _, _, err := run(t, uninstall, false, "101 unkillable "+exe)
		requireExit1(t, err, out)
		require.NotContains(t, out, "Removing PureVPN.")

		out, signals, opens, err := run(t, uninstall, false, append([]string{"101 exits " + exe}, others...)...)
		require.NoError(t, err, out)
		require.Equal(t, "-TERM 101\n", signals)
		require.Empty(t, opens)
		require.Contains(t, out, "Removing PureVPN.")
		require.NotContains(t, out, relaunch)
	})
}

// TestWezTermScriptsQuitWithSIGTERM runs the WezTerm scripts against a fake
// process table. WezTerm prompts before it quits, so they send SIGTERM to the
// console user's WezTerm GUI processes only, found by bundle ID, relaunch it
// after an install, and stop before installing or removing anything if it
// survives or the process lookup fails.
func TestWezTermScriptsQuitWithSIGTERM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	if os.Geteuid() == 0 {
		t.Skip("as root the relaunch goes through /bin/launchctl asuser, which can't be stubbed")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	readScript := func(name string) string {
		b, err := os.ReadFile(filepath.Join("../../inputs/homebrew/scripts", name))
		require.NoError(t, err)
		return string(b)
	}
	install := readScript("wezterm-install.sh")
	uninstall := readScript("wezterm-uninstall.sh")

	pidsHelper := regexp.MustCompile(`(?s)\nwezterm_pids\(\) \{.*?\n\}\n`)
	require.NotEmpty(t, pidsHelper.FindString(install))
	require.Equal(t, pidsHelper.FindString(install), pidsHelper.FindString(uninstall))

	// Everything between the quit and the relaunch changes files, so it's
	// replaced with a marker.
	cut := func(script, quitCall, marker, tail string) string {
		i := strings.Index(script, quitCall)
		require.Positive(t, i)
		require.True(t, strings.HasSuffix(script, tail))
		return script[:i+len(quitCall)] + marker + tail
	}
	// The staged copy is made before the quit, so it's cut too.
	staging := regexp.MustCompile(`(?s)\nrm -rf "\$APPDIR/\.WezTerm\.app\.fleet-new" \|\| exit 1\n.*?\nfi\n`)
	require.Len(t, staging.FindAllString(install, -1), 1)
	install = staging.ReplaceAllLiteralString(install, "\n")
	install = cut(install, "\nquit_and_track_wezterm || { rm -rf \"$APPDIR/.WezTerm.app.fleet-new\"; exit 1; }\n", "echo 'Installing WezTerm.'\n", "\nrelaunch_application 'com.github.wez.wezterm' \"$APPDIR/WezTerm.app\"\n")
	uninstall = cut(uninstall, "\nquit_wezterm || exit 1\n", "echo 'Removing WezTerm.'\n", "")

	type result struct {
		out, signals, opened string
		err                  error
	}
	// Each process is "<pid> <behavior> <user> <path>". It exits on SIGTERM
	// ("exits") or ignores it ("stubborn"). psFails is "always" or
	// "after-signal" to make ps fail.
	run := func(t *testing.T, script, consoleUser, psFails string, procs ...string) result {
		dir := t.TempDir()
		procFile := filepath.Join(dir, "procs")
		sigFile := filepath.Join(dir, "signals")
		openFile := filepath.Join(dir, "opened")
		require.NoError(t, os.WriteFile(procFile, []byte(strings.Join(procs, "\n")+"\n"), 0o600))
		require.NoError(t, os.WriteFile(sigFile, nil, 0o600))
		require.NoError(t, os.WriteFile(openFile, nil, 0o600))
		stubs := `procs=` + shellSingleQuote(procFile) + `
signals=` + shellSingleQuote(sigFile) + `
opened=` + shellSingleQuote(openFile) + `
ps_fails=` + psFails + `
INSTALLER_PATH=/tmp/fleet-test/WezTerm.zip
stat() { echo ` + consoleUser + `; }
realpath() { echo "$1"; }
unzip() { :; }
find() { echo /tmp/fleet-test/WezTerm-macos/WezTerm.app; }
scutil() { :; }
sleep() { :; }
open() { echo "$*" >> "$opened"; }
uid_of() { case "$1" in alice) echo 501 ;; bob) echo 502 ;; *) return 1 ;; esac; }
id() { [[ "$1" == -u ]] && uid_of "$2"; }
ps() {
  [[ "$ps_fails" == always || ( "$ps_fails" == after-signal && -s "$signals" ) ]] && return 1
  local pid behavior user exe
  while read -r pid behavior user exe; do
    [[ -n "$pid" ]] && echo "$pid $(uid_of "$user") $exe"
  done < "$procs"
}
defaults() {
  case "$2" in
    */Other.app/Contents/Info) echo com.example.Other ;;
    *) echo com.github.wez.wezterm ;;
  esac
}
kill() {
  local sig="$1" pid behavior
  shift
  for pid in "$@"; do
    echo "$sig $pid" >> "$signals"
    behavior=$(awk -v p="$pid" '$1 == p { print $2 }' "$procs")
    if [[ "$sig $behavior" == "-TERM exits" ]]; then
      awk -v p="$pid" '$1 != p' "$procs" > "$procs.new" && command mv "$procs.new" "$procs"
    fi
  done
}
`
		b, err := exec.Command(bash, "-c", stubs+script).CombinedOutput()
		sigs, readErr := os.ReadFile(sigFile)
		require.NoError(t, readErr)
		opened, readErr := os.ReadFile(openFile)
		require.NoError(t, readErr)
		return result{string(b), string(sigs), string(opened), err}
	}
	requireExit1 := func(t *testing.T, r result) {
		var exitErr *exec.ExitError
		require.ErrorAs(t, r.err, &exitErr, r.out)
		require.Equal(t, 1, exitErr.ExitCode(), r.out)
	}

	const macOS = "/Contents/MacOS/"
	others := []string{
		"201 exits bob /Applications/WezTerm.app" + macOS + "wezterm-gui",
		"202 exits alice /Applications/WezTerm.app" + macOS + "wezterm-mux-server",
		"203 exits alice /Applications/WezTerm.app" + macOS + "wezterm",
		"204 exits alice /Applications/Other.app" + macOS + "wezterm-gui",
	}
	running := append([]string{
		"101 exits alice /Applications/WezTerm.app" + macOS + "wezterm-gui",
		"102 exits alice /Users/alice/Download Folder/WezTerm-old.app" + macOS + "wezterm-gui",
	}, others...)
	stubborn := "101 stubborn alice /Applications/WezTerm.app" + macOS + "wezterm-gui"

	t.Run("not running", func(t *testing.T) {
		r := run(t, install, "alice", "", others...)
		require.NoError(t, r.err, r.out)
		require.Empty(t, r.signals)
		require.NotContains(t, r.out, "Quitting application")
		require.Contains(t, r.out, "Installing WezTerm.")
		require.Empty(t, r.opened)
	})

	t.Run("quits and relaunches", func(t *testing.T) {
		r := run(t, install, "alice", "", running...)
		require.NoError(t, r.err, r.out)
		require.Equal(t, "-TERM 101\n-TERM 102\n", r.signals)
		require.Contains(t, r.out, "Application 'com.github.wez.wezterm' quit successfully.")
		require.Contains(t, r.out, "Installing WezTerm.")
		require.Equal(t, "/Applications//WezTerm.app\n", r.opened)
	})

	t.Run("install stops when it won't quit", func(t *testing.T) {
		r := run(t, install, "alice", "", stubborn)
		requireExit1(t, r)
		require.Equal(t, "-TERM 101\n", r.signals)
		require.Contains(t, r.out, "Application 'com.github.wez.wezterm' did not quit.")
		require.NotContains(t, r.out, "Installing WezTerm.")
		require.Empty(t, r.opened)
	})

	t.Run("install stops when the process lookup fails", func(t *testing.T) {
		r := run(t, install, "alice", "always", running...)
		requireExit1(t, r)
		require.Empty(t, r.signals)
		require.Contains(t, r.out, "Couldn't check whether application 'com.github.wez.wezterm' is running.")
		require.NotContains(t, r.out, "Installing WezTerm.")

		r = run(t, install, "alice", "after-signal", running...)
		requireExit1(t, r)
		require.Equal(t, "-TERM 101\n-TERM 102\n", r.signals)
		require.Contains(t, r.out, "Application 'com.github.wez.wezterm' did not quit.")
		require.NotContains(t, r.out, "Installing WezTerm.")
		require.Empty(t, r.opened)
	})

	t.Run("login window", func(t *testing.T) {
		r := run(t, install, "root", "", running...)
		require.NoError(t, r.err, r.out)
		require.Empty(t, r.signals)
		require.Contains(t, r.out, "Installing WezTerm.")
		require.Empty(t, r.opened)
	})

	t.Run("uninstall", func(t *testing.T) {
		r := run(t, uninstall, "alice", "", running...)
		require.NoError(t, r.err, r.out)
		require.Equal(t, "-TERM 101\n-TERM 102\n", r.signals)
		require.Contains(t, r.out, "Removing WezTerm.")

		for _, tc := range []struct{ psFails, proc string }{{"", stubborn}, {"always", stubborn}, {"after-signal", running[0]}} {
			r = run(t, uninstall, "alice", tc.psFails, tc.proc)
			requireExit1(t, r)
			require.NotContains(t, r.out, "Removing WezTerm.")
		}
	})
}

// TestRelaunchStopsAfterALateWakeUp runs relaunch_application with a sleep that
// returns later than it was asked to, as it would if the Mac suspended partway
// through. The loop picks the next attempt from SECONDS + delay before
// sleeping, so it has to re-check afterwards instead of trusting that estimate.
func TestRelaunchStopsAfterALateWakeUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	if os.Geteuid() == 0 {
		t.Skip("as root the relaunch goes through /bin/launchctl asuser, which can't be stubbed")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	for name, tc := range map[string]struct {
		sleepMultiplier int
		wantAttempts    int
	}{
		// 0, 2, 6, 14, 24; a sixth would start at 34.
		"sleep is punctual": {1, 5},
		// The first sleep of 2s returns after 30s. That is the deadline exactly,
		// which still gets an attempt, and the next would start at 34.
		"wakes exactly on the deadline": {15, 2},
		// The first sleep of 2s returns after 100s, well past the budget.
		"wakes long after the deadline": {50, 1},
	} {
		t.Run(name, func(t *testing.T) {
			script := `opened=` + shellSingleQuote(filepath.Join(t.TempDir(), "opened")) + `
stat() { echo alice; }
id() { echo 501; }
sleep() { SECONDS=$((SECONDS + $1 * ` + strconv.Itoa(tc.sleepMultiplier) + `)); }
open() { echo open >> "$opened"; echo "LSOpenURLsWithRole() failed with error -10810." >&2; return 1; }
export APP_WAS_RUNNING_com_example_Foo=1
` + relaunchApplicationFunc + `
relaunch_application 'com.example.Foo'
`
			out, err := exec.Command(bash, "-c", script).CombinedOutput()
			require.NoError(t, err, string(out))
			got := strings.Count(string(out), "to relaunch application 'com.example.Foo' failed")
			require.Equal(t, tc.wantAttempts, got, string(out))
			require.Contains(t, string(out), "Failed to relaunch application 'com.example.Foo'.")
		})
	}
}

// TestInstallScriptRelaunchRetriesAndLogs runs generated install scripts with
// osascript and open stubbed out. An app installed from a single .app is
// relaunched by path, otherwise by bundle ID; a failed open is retried with a
// backoff for up to 30 seconds with its error logged, and a relaunch that keeps
// failing doesn't fail the install.
func TestInstallScriptRelaunchRetriesAndLogs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	if os.Geteuid() == 0 {
		t.Skip("as root the relaunch goes through /bin/launchctl asuser, which can't be stubbed")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	app := func(names ...string) *brewArtifact {
		a := &brewArtifact{}
		for _, n := range names {
			a.App = append(a.App, optjson.StringOr[*brewAppTarget]{String: n})
		}
		return a
	}
	for name, tc := range map[string]struct {
		format    string
		artifacts []*brewArtifact
		openArgs  []string
	}{
		"single app":   {"zip", []*brewArtifact{app("Foo.app")}, []string{"/Applications//Foo.app"}},
		"app with $":   {"zip", []*brewArtifact{app("Foo $HOME.app")}, []string{"/Applications//Foo", "$HOME.app"}},
		"several apps": {"zip", []*brewArtifact{app("Foo.app", "Foo Helper.app")}, []string{"-b", "com.example.Foo"}},
		// Two artifacts each installing one app: the cask still has no single
		// bundle to open, so it must fall back to the bundle ID rather than
		// opening whichever app the last artifact copied.
		"apps in two artifacts": {"zip", []*brewArtifact{app("Foo.app"), app("Foo Helper.app")}, []string{"-b", "com.example.Foo"}},
		// A nested artifact path installs under the bundle's basename.
		"nested app path": {"zip", []*brewArtifact{app("Suite/Foo.app")}, []string{"/Applications//Foo.app"}},
		"pkg":             {"pkg", []*brewArtifact{{Pkg: []optjson.StringOr[*brewPkgChoices]{{String: "Foo-1.0.pkg"}}}}, []string{"-b", "com.example.Foo"}},
	} {
		t.Run(name, func(t *testing.T) {
			script, err := installScriptForApp(inputApp{
				Token:            "foo",
				UniqueIdentifier: "com.example.Foo",
				InstallerFormat:  tc.format,
			}, &brewCask{Artifacts: tc.artifacts})
			require.NoError(t, err)

			// open fails its first openFailures calls, and records each call's
			// arguments on one line. running is whether the app is open before
			// the install; it quits on the first quit event.
			run := func(t *testing.T, running bool, openFailures int) (string, []string) {
				dir := t.TempDir()
				openFile := filepath.Join(dir, "opened")
				stubs := `running=` + strconv.FormatBool(running) + `
open_failures=` + strconv.Itoa(openFailures) + `
opened=` + shellSingleQuote(openFile) + `
quits=` + shellSingleQuote(filepath.Join(dir, "quits")) + `
stat() { echo alice; }
realpath() { echo /tmp/fleet-test/installer; }
ditto() { :; }
sleep() { SECONDS=$((SECONDS + $1)); }
sudo() { echo "sudo $*"; }
` + rootCommandStubs + `ps() { :; }
open() {
  echo "$*" >> "$opened"
  if (( $(grep -c . "$opened") <= open_failures )); then
    echo "LSOpenURLsWithRole() failed with error -10810." >&2
    return 1
  fi
}
osascript() {
  case "$4" in
    *" to quit") echo quit >> "$quits" ;;
    *" is running") if [[ "$running" == true && ! -e "$quits" ]]; then echo true; else echo false; fi ;;
  esac
}
`
				out, err := exec.Command(bash, "-c", stubs+script).CombinedOutput()
				require.NoError(t, err, string(out))
				opened, err := os.ReadFile(openFile)
				if !os.IsNotExist(err) {
					require.NoError(t, err)
				}
				var lines []string
				for l := range strings.SplitSeq(strings.TrimSpace(string(opened)), "\n") {
					if l != "" {
						lines = append(lines, l)
					}
				}
				return string(out), lines
			}
			want := strings.Join(tc.openArgs, " ")
			const (
				success = "Application 'com.example.Foo' relaunched successfully."
				failure = "Failed to relaunch application 'com.example.Foo'."
			)
			attempt := func(n int) string {
				return "Attempt " + strconv.Itoa(n) + " to relaunch application 'com.example.Foo' failed"
			}

			out, opened := run(t, false, 0)
			require.NotContains(t, out, "Relaunching application")
			require.Empty(t, opened)

			out, opened = run(t, true, 0)
			require.Contains(t, out, success)
			require.Equal(t, []string{want}, opened)

			out, opened = run(t, true, 2)
			require.Contains(t, out, attempt(1)+" (exit 1): LSOpenURLsWithRole() failed with error -10810.")
			require.Contains(t, out, attempt(2))
			require.Contains(t, out, success)
			require.NotContains(t, out, failure)
			require.Equal(t, []string{want, want, want}, opened)

			// sleep advances SECONDS, so attempts land at 0, 2, 6, 14 and 24
			// seconds; a sixth would run past the 30-second budget, so the loop
			// stops at 5 without overshooting.
			out, opened = run(t, true, 100)
			require.Contains(t, out, attempt(5))
			require.NotContains(t, out, attempt(6))
			require.Contains(t, out, failure)
			require.NotContains(t, out, success)
			require.Len(t, opened, 5)
		})
	}
}

func TestShellDoubleQuoteEscape(t *testing.T) {
	// Values without shell metacharacters (the common case) must pass through
	// unchanged so the generated scripts stay byte-identical to before.
	require.Empty(t, shellDoubleQuoteEscape(""))
	require.Equal(t, `plain`, shellDoubleQuoteEscape("plain"))
	require.Equal(t, `Foo-1.0.pkg`, shellDoubleQuoteEscape("Foo-1.0.pkg"))
	require.Equal(t, `Adobe Photoshop (2024).app`, shellDoubleQuoteEscape("Adobe Photoshop (2024).app"))
	// Apostrophes are literal inside double quotes and must NOT be escaped.
	require.Equal(t, `Cycling '74`, shellDoubleQuoteEscape("Cycling '74"))
	// The four characters special inside double quotes are backslash-escaped.
	require.Equal(t, `\$(id)`, shellDoubleQuoteEscape("$(id)"))
	require.Equal(t, `\$HOME`, shellDoubleQuoteEscape("$HOME"))
	require.Equal(t, `a\"b`, shellDoubleQuoteEscape(`a"b`))
	require.Equal(t, `a\\b`, shellDoubleQuoteEscape(`a\b`))
	require.Equal(t, "a\\`id\\`b", shellDoubleQuoteEscape("a`id`b"))
	// Input is raw data, never "already escaped": a backslash-dollar sequence has
	// each byte escaped independently, and the shell reads the result back as the
	// literal input bytes.
	require.Equal(t, `\\\$foo`, shellDoubleQuoteEscape(`\$foo`))
}

func TestEscapeCaskPath(t *testing.T) {
	// A leading $APPDIR is the legitimate expansion every real binary-artifact
	// source uses; it must survive unescaped, and inert paths must come back
	// byte-identical.
	require.Equal(t, `$APPDIR`, escapeCaskPath("$APPDIR"))
	require.Equal(t, `$APPDIR/Zed.app/Contents/MacOS/cli`, escapeCaskPath("$APPDIR/Zed.app/Contents/MacOS/cli"))
	require.Equal(t, `$APPDIR/Surge Dashboard.app`, escapeCaskPath("$APPDIR/Surge Dashboard.app"))
	require.Equal(t, `zed`, escapeCaskPath("zed"))
	// Everything after the prefix is data.
	require.Equal(t, `$APPDIR/Foo\$(id).app`, escapeCaskPath("$APPDIR/Foo$(id).app"))
	// A prefix that isn't exactly "$APPDIR/" (the shell would expand the longer
	// variable name $APPDIRx instead) is escaped whole.
	require.Equal(t, `\$APPDIRx/foo`, escapeCaskPath("$APPDIRx/foo"))
	require.Equal(t, `\$(id)`, escapeCaskPath("$(id)"))
}

func TestInertShellWord(t *testing.T) {
	for _, ok := range []string{".", "/usr/local/bin", "$APPDIR", "$APPDIR/Some", "a/b.c-d_e+f"} {
		require.True(t, inertShellWord(ok), "input: %q", ok)
	}
	for _, bad := range []string{"", "-v", "--", "a b", "$(id)", "`id`", "$HOME", "$APPDIR/$(id)", "$APPDIR/a b", "~", `a\b`, `a"b`, "a'b", "a;b", "a\nb"} {
		require.False(t, inertShellWord(bad), "input: %q", bad)
	}
}

func TestHeredocInert(t *testing.T) {
	require.True(t, heredocInert("<?xml version=\"1.0\"?>\n<string>com.example</string>"))
	require.False(t, heredocInert("$(id)"))
	require.False(t, heredocInert("`id`"))
	require.False(t, heredocInert(`a\b`))
	// A body line equal to the delimiter would terminate the heredoc early.
	require.False(t, heredocInert("line1\nEOF\nline2"))
	require.True(t, heredocInert("not EOF alone on a line"))
}

// TestInstallScriptNeutralizesCommandSubstitutionInAppPath guards against the
// homebrew-ingester instance of the "cask metadata -> generated script -> root
// RCE" class (GHSA-fv3p-h7wv-2jgm): a cask-controlled app path reaching the
// double-quoted mv/cp/rm sinks must appear as literal text, not command
// substitution.
func TestInstallScriptNeutralizesCommandSubstitutionInAppPath(t *testing.T) {
	// The second payload has no slash, so it reaches the "$APPDIR" side whole
	// rather than as the basename of a nested path.
	for _, payload := range []string{`Foo$(touch /tmp/pwned).app`, `Foo$(id).app`} {
		script, err := installScriptForApp(inputApp{
			Token:            "foo",
			UniqueIdentifier: "com.example.Foo",
			InstallerFormat:  "dmg",
		}, &brewCask{Artifacts: []*brewArtifact{{App: []optjson.StringOr[*brewAppTarget]{{String: payload}}}}})
		require.NoError(t, err)
		i := strings.Index(script, "# copy to the applications folder")
		require.Positive(t, i)
		block := script[i:]
		// The payload survives verbatim but backslash-escaped, so the shell treats
		// it as a filename rather than running it.
		escaped := strings.ReplaceAll(payload, "$", `\$`)
		require.Contains(t, block, `cp -R "$TMPDIR/`+escaped+`"`)
		require.Contains(t, block, `"$APPDIR/.`+escaped[strings.LastIndex(escaped, "/")+1:]+`.fleet-new"`)
		// The unescaped (executable) form must not appear anywhere.
		require.Equal(t, strings.Count(block, "$("), strings.Count(block, `\$(`), block)

		if runtime.GOOS == "windows" {
			continue
		}
		bash, err := exec.LookPath("bash")
		if err != nil {
			continue
		}
		stubs := `quit_and_track_application() { :; }
relaunch_application() { :; }
touch() { echo "ran touch"; }
id() { echo "ran id"; }
` + rootCommandStubs
		out, err := exec.Command(bash, "-c", stubs+block).CombinedOutput()
		require.NoError(t, err, string(out))
		require.NotContains(t, string(out), "ran ")
	}
}

// TestInstallScriptNeutralizesCommandSubstitutionInPkg is the pkg-filename
// variant of the above.
func TestInstallScriptNeutralizesCommandSubstitutionInPkg(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{Pkg: []optjson.StringOr[*brewPkgChoices]{{String: `Foo$(id).pkg`}}},
		},
	}

	script, err := installScriptForApp(inputApp{
		Token:            "foo",
		UniqueIdentifier: "com.example.Foo",
		InstallerFormat:  "pkg",
	}, cask)
	require.NoError(t, err)
	require.Contains(t, script, `installer -pkg "$TMPDIR/Foo\$(id).pkg" -target / || exit $?`)
	require.NotContains(t, script, `"$TMPDIR/Foo$(id).pkg"`)
}

// TestInstallScriptChoiceXMLIsNotShellExpanded guards against command
// substitution and heredoc-terminator smuggling through cask-controlled pkg
// choice metadata. XML that isn't heredoc-inert is written with a single-quoted
// printf argument, not a heredoc, so neither $(...) in the body nor a
// newline-injected delimiter can execute.
func TestInstallScriptChoiceXMLIsNotShellExpanded(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{Pkg: []optjson.StringOr[*brewPkgChoices]{
				{String: "Foo-1.0.pkg"},
				{IsOther: true, Other: &brewPkgChoices{Choices: []brewPkgConfig{
					{ChoiceIdentifier: "$(touch /tmp/pwned)", ChoiceAttribute: "selected", AttributeSetting: 1},
				}}},
			}},
		},
	}

	script, err := installScriptForApp(inputApp{
		Token:            "foo",
		UniqueIdentifier: "com.example.Foo",
		InstallerFormat:  "pkg",
	}, cask)
	require.NoError(t, err)
	// Written via printf with a single-quoted argument, never a heredoc whose body
	// or delimiter the shell could interpret.
	require.Contains(t, script, `printf '%s\n' '`)
	require.NotContains(t, script, "cat << EOF")
	require.NotContains(t, script, "\nEOF\n")
	// The payload lands in the choices file as data, single-quoted.
	require.Contains(t, script, "$(touch /tmp/pwned)")
	// Install still runs after the file is written.
	require.Contains(t, script, `-applyChoiceChangesXML "$CHOICE_XML" || exit $?`)
}

// TestInstallScriptChoiceXMLKeepsHeredocWhenInert pins the historical heredoc
// form for metacharacter-free choice XML (every real cask today): the
// auto-update job treats any byte change to a generated script as an admin
// customization and pins the stored script, so the hardened printf form must
// only appear when the XML actually needs it.
func TestInstallScriptChoiceXMLKeepsHeredocWhenInert(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{Pkg: []optjson.StringOr[*brewPkgChoices]{
				{String: "Foo-1.0.pkg"},
				{IsOther: true, Other: &brewPkgChoices{Choices: []brewPkgConfig{
					{ChoiceIdentifier: "com.microsoft.autoupdate", ChoiceAttribute: "selected", AttributeSetting: 0},
				}}},
			}},
		},
	}

	script, err := installScriptForApp(inputApp{
		Token:            "foo",
		UniqueIdentifier: "com.example.Foo",
		InstallerFormat:  "pkg",
	}, cask)
	require.NoError(t, err)
	require.Contains(t, script, "cat << EOF > \"$CHOICE_XML\"\n<?xml")
	// The marshaled plist ends with its own newline; the stored outputs have the
	// same blank line before EOF, so this pins the historical bytes exactly.
	require.Contains(t, script, "</array>\n</plist>\n\nEOF\n")
	require.NotContains(t, script, `printf '%s\n'`)
}

// TestInstallScriptNeutralizesCommandSubstitutionInBinaryTarget covers the
// symlink (binary artifact) sinks: both the mkdir and ln arguments are
// cask-controlled.
func TestInstallScriptNeutralizesCommandSubstitutionInBinaryTarget(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{Binary: []optjson.StringOr[*brewBinaryTarget]{
				{String: "bin/foo"},
				{IsOther: true, Other: &brewBinaryTarget{Target: "/usr/local/bin/foo$(id)"}},
			}},
		},
	}

	script, err := installScriptForApp(inputApp{
		Token:            "foo",
		UniqueIdentifier: "com.example.Foo",
		InstallerFormat:  "zip",
	}, cask)
	require.NoError(t, err)
	// The parent dir is inert, so mkdir keeps its historical unquoted form.
	require.Contains(t, script, "\nmkdir -p /usr/local/bin\n")
	require.Contains(t, script, `/bin/ln -h -f -s -- "bin/foo" "/usr/local/bin/foo\$(id)"`)
	require.NotContains(t, script, `"/usr/local/bin/foo$(id)"`)
}

// TestInstallScriptBinaryArtifactRealCaskShapes covers the shapes current
// binary-artifact casks use. A bare target (zed/cursor-style) is a
// $HOMEBREW_PREFIX/bin link to brew, so it's skipped instead of linked into
// fleetd's working directory; a $APPDIR target (surge-style) is linked.
func TestInstallScriptBinaryArtifactRealCaskShapes(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{Binary: []optjson.StringOr[*brewBinaryTarget]{
				{String: "$APPDIR/Zed.app/Contents/MacOS/cli"},
				{IsOther: true, Other: &brewBinaryTarget{Target: "zed"}},
			}},
			{Binary: []optjson.StringOr[*brewBinaryTarget]{
				{String: "$APPDIR/Surge.app/Contents/Applications/Surge Dashboard.app"},
				{IsOther: true, Other: &brewBinaryTarget{Target: "$APPDIR/Surge Dashboard.app"}},
			}},
		},
	}

	script, err := installScriptForApp(inputApp{
		Token:            "foo",
		UniqueIdentifier: "com.example.Foo",
		InstallerFormat:  "zip",
	}, cask)
	require.NoError(t, err)
	require.NotContains(t, script, "mkdir -p .")
	require.NotContains(t, script, "Zed.app")
	require.Contains(t, script, "\nmkdir -p $APPDIR\n")
	require.Contains(t, script, `/bin/ln -h -f -s -- "$APPDIR/Surge.app/Contents/Applications/Surge Dashboard.app" "$APPDIR/Surge Dashboard.app"`)
}

func TestUninstallScriptBinaryArtifactAppDirTargetExpands(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{Binary: []optjson.StringOr[*brewBinaryTarget]{
				{String: "$APPDIR/Zed.app/Contents/MacOS/cli"},
				{IsOther: true, Other: &brewBinaryTarget{Target: "zed"}},
			}},
			{Binary: []optjson.StringOr[*brewBinaryTarget]{
				{String: "$APPDIR/Surge.app/Contents/Applications/Surge Dashboard.app"},
				{IsOther: true, Other: &brewBinaryTarget{Target: "$APPDIR/Surge Dashboard.app"}},
			}},
			{Binary: []optjson.StringOr[*brewBinaryTarget]{
				{String: "$APPDIR/Foo.app/Contents/MacOS/foo"},
				{IsOther: true, Other: &brewBinaryTarget{Target: "$APPDIR/Foo$(id).app"}},
			}},
		},
	}

	script := uninstallScriptForApp(inputApp{Token: "foo", UniqueIdentifier: "com.example.Foo"}, cask)
	require.NotContains(t, script, "zed")
	require.Contains(t, script, "\n"+`rm -rf "$APPDIR/Surge Dashboard.app"`+"\n")
	require.NotContains(t, script, `'$APPDIR/Surge Dashboard.app'`)
	require.Contains(t, script, "\n"+`rm -rf "$APPDIR/Foo\$(id).app"`+"\n")
}

func TestUninstallScriptFailsWhenAppBundleRemains(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{App: []optjson.StringOr[*brewAppTarget]{{String: "Foo.app"}}},
			{Binary: []optjson.StringOr[*brewBinaryTarget]{
				{String: "$APPDIR/Foo.app/Contents/Applications/Foo Helper.app"},
				{IsOther: true, Other: &brewBinaryTarget{Target: "$APPDIR/Foo Helper.app"}},
			}},
			{Uninstall: []*brewUninstall{{Delete: optjson.StringOr[[]string]{String: "/Library/Foo"}}}},
		},
	}
	script := uninstallScriptForApp(inputApp{}, cask)
	require.Contains(t, script, "\n"+`rm -rf "$APPDIR/Foo.app" || exit 1`+"\n")
	// Binary links and uninstall deletes stay best-effort.
	require.Contains(t, script, "\n"+`rm -rf "$APPDIR/Foo Helper.app"`+"\n")
	require.Contains(t, script, "\nrm -rf '/Library/Foo'\n")

	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can remove entries of a read-only directory")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	dir := t.TempDir()
	script = strings.Replace(script, `APPDIR="/Applications/"`, "APPDIR="+shellSingleQuote(dir+"/"), 1)
	script = strings.ReplaceAll(script, "'/Library/Foo'", shellSingleQuote(filepath.Join(dir, "Foo")))
	run := func() (int, string) {
		out, err := exec.Command(bash, "-c", script).CombinedOutput()
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			return exitErr.ExitCode(), string(out)
		}
		require.NoError(t, err, string(out))
		return 0, string(out)
	}

	// Not installed: rm -rf of a missing path succeeds.
	code, out := run()
	require.Zero(t, code, out)

	// The bundle can't be removed: the script stops before the remaining steps.
	contents := filepath.Join(dir, "Foo.app", "Contents")
	require.NoError(t, os.MkdirAll(contents, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(contents, "Info.plist"), nil, 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "Foo"), 0o755))
	require.NoError(t, os.Chmod(contents, 0o555))       //nolint:gosec // read-only so rm fails
	t.Cleanup(func() { _ = os.Chmod(contents, 0o755) }) //nolint:gosec // let TempDir clean up
	code, out = run()
	require.Equal(t, 1, code, out)
	require.DirExists(t, contents)
	require.DirExists(t, filepath.Join(dir, "Foo"))

	// Once the bundle can be removed, the script succeeds and carries on.
	require.NoError(t, os.Chmod(contents, 0o755)) //nolint:gosec // writable again
	code, out = run()
	require.Zero(t, code, out)
	require.NoDirExists(t, filepath.Join(dir, "Foo.app"))
	require.NoDirExists(t, filepath.Join(dir, "Foo"))
}

// TestInstallScriptMkdirNotFooledByLeadingDash: a hostile target with a
// dash-led component must be treated as a pathname, not an option. A relative
// one is skipped outright; under $APPDIR the hardened branch adds `--`.
func TestInstallScriptMkdirNotFooledByLeadingDash(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{Binary: []optjson.StringOr[*brewBinaryTarget]{
				{String: "bin/foo"},
				{IsOther: true, Other: &brewBinaryTarget{Target: "-v/foo"}},
			}},
			{Binary: []optjson.StringOr[*brewBinaryTarget]{
				{String: "bin/bar"},
				{IsOther: true, Other: &brewBinaryTarget{Target: "$APPDIR/-v/bar"}},
			}},
		},
	}

	script, err := installScriptForApp(inputApp{
		Token:            "foo",
		UniqueIdentifier: "com.example.Foo",
		InstallerFormat:  "zip",
	}, cask)
	require.NoError(t, err)
	require.NotContains(t, script, `"-v/foo"`)
	require.Contains(t, script, `mkdir -p -- "$APPDIR/-v"`)
	require.Contains(t, script, `/bin/ln -h -f -s -- "bin/bar" "$APPDIR/-v/bar"`)
}

// TestBinaryArtifactBareTargetSkipped: brew links a bare binary target into
// $HOMEBREW_PREFIX/bin. Written as-is, install linked it into fleetd's working
// directory (`mkdir -p .`) and uninstall removed that name from it.
func TestBinaryArtifactBareTargetSkipped(t *testing.T) {
	binary := func(source, target string) *brewArtifact {
		return &brewArtifact{Binary: []optjson.StringOr[*brewBinaryTarget]{
			{String: source},
			{IsOther: true, Other: &brewBinaryTarget{Target: target}},
		}}
	}
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{App: []optjson.StringOr[*brewAppTarget]{{String: "MacVim.app"}}},
			binary("$APPDIR/MacVim.app/Contents/bin/mvim", "vim"),
			binary("$APPDIR/MacVim.app/Contents/bin/mvim", "gvim"),
			binary("$APPDIR/MacVim.app/Contents/bin/mvim", "$HOMEBREW_PREFIX/bin/mvim"),
			binary("$APPDIR/MacVim.app/Contents/bin/mvim", "/usr/local/bin/mvimdiff"),
		},
	}
	app := inputApp{Token: "foo", UniqueIdentifier: "org.vim.MacVim", InstallerFormat: "zip"}

	install, err := installScriptForApp(app, cask)
	require.NoError(t, err)
	require.NotContains(t, install, "mkdir -p .")
	require.NotContains(t, install, `"vim"`)
	require.NotContains(t, install, `"gvim"`)
	require.NotContains(t, install, "HOMEBREW_PREFIX")
	require.Equal(t, 1, strings.Count(install, "/bin/ln "), install)
	require.Contains(t, install, "\nmkdir -p /usr/local/bin\n")
	require.Contains(t, install, "\n"+`/bin/ln -h -f -s -- "$APPDIR/MacVim.app/Contents/bin/mvim" "/usr/local/bin/mvimdiff"`+"\n")

	uninstall := uninstallScriptForApp(app, cask)
	require.NotContains(t, uninstall, "'vim'")
	require.NotContains(t, uninstall, "'gvim'")
	require.NotContains(t, uninstall, "HOMEBREW_PREFIX")
	require.Contains(t, uninstall, "\nrm -rf '/usr/local/bin/mvimdiff'\n")
}

// TestUninstallScriptNeutralizesCommandSubstitutionInAppPath is the uninstall
// counterpart: the cask-controlled app path reaches a double-quoted `rm
// -rf`.
func TestUninstallScriptNeutralizesCommandSubstitutionInAppPath(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{App: []optjson.StringOr[*brewAppTarget]{{String: `Foo$(touch /tmp/pwned).app`}}},
		},
	}

	script := uninstallScriptForApp(inputApp{}, cask)
	require.Contains(t, script, `rm -rf "$APPDIR/Foo\$(touch /tmp/pwned).app"`)
	require.NotContains(t, script, `"$APPDIR/Foo$(touch /tmp/pwned).app"`)
}

// TestUninstallScriptScriptDirectiveEscapesApostrophe guards the uninstall
// `script` directive against an apostrophe breaking out of the single-quoted
// command.
func TestUninstallScriptScriptDirectiveEscapesApostrophe(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{
				Uninstall: []*brewUninstall{
					{
						Script: optjson.StringOr[map[string]any]{
							String: `/opt/x'; touch /tmp/pwned; '`,
						},
					},
				},
			},
		},
	}

	script := uninstallScriptForApp(inputApp{}, cask)
	require.Contains(t, script, `'\''`)
	require.NotContains(t, script, `/opt/x'; touch /tmp/pwned; '`)
}

func TestUninstallScriptPrePostScriptsWithoutUninstallStanza(t *testing.T) {
	app := inputApp{UniqueIdentifier: "com.example.app"}
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{App: []optjson.StringOr[*brewAppTarget]{{String: "Example.app"}}},
			{Zap: []*brewUninstall{{Trash: optjson.StringOr[[]string]{String: "~/Library/Caches/com.example.app"}}}},
		},
		PreUninstallScripts:  []string{"echo pre"},
		PostUninstallScripts: []string{"echo post"},
	}

	script := uninstallScriptForApp(app, cask)
	pre := strings.Index(script, "\necho pre\n")
	removeApp := strings.Index(script, `rm -rf "$APPDIR/Example.app"`)
	trash := strings.Index(script, `trash "$LOGGED_IN_USER" '~/Library/Caches/com.example.app'`)
	post := strings.Index(script, "\necho post\n")
	require.True(t, pre >= 0 && removeApp >= 0 && trash >= 0 && post >= 0, script)
	require.Less(t, pre, removeApp, script)
	require.Less(t, pre, trash, script)
	require.Less(t, removeApp, post, script)
	require.Less(t, trash, post, script)

	// With an uninstall stanza they run there, once.
	cask.Artifacts = append([]*brewArtifact{{Uninstall: []*brewUninstall{{Quit: optjson.StringOr[[]string]{String: "com.example.app"}}}}}, cask.Artifacts...)
	script = uninstallScriptForApp(app, cask)
	require.Equal(t, 1, strings.Count(script, "\necho pre\n"), script)
	require.Equal(t, 1, strings.Count(script, "\necho post\n"), script)
}

func TestUninstallScriptPrePostScriptsWrapMultipleUninstallStanzas(t *testing.T) {
	early := func(path string) *brewArtifact {
		return &brewArtifact{Uninstall: []*brewUninstall{{EarlyScript: optjson.StringOr[map[string]any]{
			IsOther: true, Other: map[string]any{"executable": "/usr/bin/chflags", "args": []any{"noschg", path}, "must_succeed": false},
		}}}}
	}
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			early("/Applications/Example.app"),
			early("/Library/PrivilegedHelperTools/com.example.helper"),
			{Uninstall: []*brewUninstall{{LaunchCtl: optjson.StringOr[[]string]{String: "com.example.daemon"}}}},
			{Zap: []*brewUninstall{{Trash: optjson.StringOr[[]string]{String: "~/Library/Caches/com.example.app"}}}},
		},
		PreUninstallScripts:  []string{"echo pre"},
		PostUninstallScripts: []string{"echo post"},
	}

	script := uninstallScriptForApp(inputApp{UniqueIdentifier: "com.example.app"}, cask)
	require.Equal(t, 1, strings.Count(script, "\necho pre\n"), script)
	require.Equal(t, 1, strings.Count(script, "\necho post\n"), script)
	pre := strings.Index(script, "\necho pre\n")
	firstEarly := strings.Index(script, "'/Applications/Example.app'")
	launchctl := strings.Index(script, "remove_launchctl_service 'com.example.daemon'")
	post := strings.Index(script, "\necho post\n")
	trash := strings.Index(script, `trash "$LOGGED_IN_USER" '~/Library/Caches/com.example.app'`)
	require.True(t, pre >= 0 && firstEarly >= 0 && launchctl >= 0 && post >= 0 && trash >= 0, script)
	require.Less(t, pre, firstEarly, script)
	require.Less(t, launchctl, post, script)
	require.Less(t, post, trash, script)
}

func TestShellSingleQuote(t *testing.T) {
	for in, want := range map[string]string{
		"":                      `''`,
		"plain":                 `'plain'`,
		"~/Library/Caches/X":    `'~/Library/Caches/X'`,
		"Cycling '74":           `'Cycling '\''74'`,
		"a'b'c":                 `'a'\''b'\''c'`,
		"~/Documents/Max [0-9]": `'~/Documents/Max [0-9]'`,
	} {
		require.Equal(t, want, shellSingleQuote(in), "input: %q", in)
	}
}

// TestUninstallScriptEscapesApostrophe guards against a regression where a
// cask zap/trash path containing a single quote (e.g. Ableton Live Suite's
// bundled "Cycling '74" directory) produced an unterminated single-quoted
// string and a bash syntax error.
func TestUninstallScriptEscapesApostrophe(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{
				Zap: []*brewUninstall{
					{
						Trash: optjson.StringOr[[]string]{
							IsOther: true,
							Other:   []string{"~/Library/Application Support/Cycling '74"},
						},
					},
				},
			},
		},
	}

	script := uninstallScriptForApp(inputApp{}, cask)
	require.Contains(t, script, `trash "$LOGGED_IN_USER" '~/Library/Application Support/Cycling '\''74'`)
	require.NotContains(t, script, `Cycling '74'`)
}

// TestUninstallScriptTrash runs generated trash calls in bash with the console
// user stubbed and the user's home under a temp dir. Fleet also runs uninstalls
// at the login window, where there's no user Trash: moving into
// /Users/loginwindow/.Trash left system paths behind, and an empty user shifted
// the arguments so nothing was removed. With a user logged in, root must never
// move files into ~/.Trash, which the user can redirect with a symlink.
func TestUninstallScriptTrash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	type paths struct {
		pref, cache, trash, dir, helper1, helper2 string
		// vendor is a symlink a user planted in a shared folder, pointing at
		// the folder that holds protected1 and protected2.
		vendor, protected1, protected2 string
	}
	// fail is "rm" to make rm fail, or "sudo" to make the user's move fail.
	run := func(t *testing.T, consoleUser string, fail string) (string, paths) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "Users", "alice")
		p := paths{
			pref:       filepath.Join(home, "Library", "Preferences", "com.example.foo.plist"),
			cache:      filepath.Join(home, "Library", "Caches", "com.example.foo.cache"),
			trash:      filepath.Join(home, ".Trash"),
			dir:        filepath.Join(tmp, "Shared", "Foo"),
			helper1:    filepath.Join(tmp, "Library", "Foo Helper 1"),
			helper2:    filepath.Join(tmp, "Library", "Foo Helper 2"),
			vendor:     filepath.Join(tmp, "Shared", "Vendor"),
			protected1: filepath.Join(tmp, "Protected", "Bar"),
			protected2: filepath.Join(tmp, "Protected", "Baz 1"),
		}
		for _, dir := range []string{filepath.Join(p.dir, "data"), filepath.Dir(p.pref), filepath.Dir(p.cache), p.trash, filepath.Dir(p.helper1), filepath.Dir(p.protected1)} {
			require.NoError(t, os.MkdirAll(dir, 0o755))
		}
		for _, file := range []string{p.pref, p.cache, p.helper1, p.helper2, p.protected1, p.protected2} {
			require.NoError(t, os.WriteFile(file, nil, 0o644))
		}
		require.NoError(t, os.Symlink(filepath.Dir(p.protected1), p.vendor))

		cask := &brewCask{
			Artifacts: []*brewArtifact{
				{
					Zap: []*brewUninstall{
						{
							Trash: optjson.StringOr[[]string]{
								IsOther: true,
								Other: []string{
									"~/Library/Preferences/com.example.foo.plist",
									"~/Library/Caches/com.example.foo*",
									filepath.Join(tmp, "Library", "Foo Helper*"),
									filepath.Join(p.vendor, "Bar"),
									filepath.Join(p.vendor, "Baz*"),
									p.dir,
								},
							},
						},
					},
				},
			},
		}
		script := uninstallScriptForApp(inputApp{}, cask)
		require.Contains(t, script, `"/Users/$logged_in_user`)
		script = strings.ReplaceAll(script, `"/Users/$logged_in_user`, `"$users_dir/$logged_in_user`)

		// A bare mv runs as root, so it's stubbed to fail loudly. sudo -u runs the
		// real mv as the test user.
		stubs := `console_user=` + shellSingleQuote(consoleUser) + `
users_dir=` + shellSingleQuote(filepath.Join(tmp, "Users")) + `
fail=` + shellSingleQuote(fail) + `
scutil() { [[ -z "$console_user" ]] || echo "  Name : $console_user"; }
jot() { echo 42; }
mv() { echo "mv as root: $*"; return 1; }
sudo() {
  if [[ "$1" != -u || "$2" != "$console_user" ]]; then
    echo "unexpected sudo $*"
    return 1
  fi
  shift 2
  echo "as $console_user: $*"
  if [[ "$fail" == sudo ]]; then
    echo "mv: rename: Permission denied" >&2
    return 1
  fi
  command "$@"
}
rm() {
  if [[ "$fail" == rm ]]; then
    echo "rm: $2: Operation not permitted" >&2
    return 1
  fi
  command rm "$@"
}
`
		out, err := exec.Command(bash, "-c", stubs+script).CombinedOutput()
		require.NoError(t, err, string(out))
		require.NotContains(t, string(out), "mv as root")
		require.NotContains(t, string(out), "unexpected sudo")
		return string(out), p
	}

	// A symlinked parent folder can't redirect a delete as root.
	requireNotRedirected := func(t *testing.T, out string, p paths) {
		require.Contains(t, out, "Skipped "+filepath.Join(p.vendor, "Bar")+": a folder in its path is a symlink.\n")
		require.Contains(t, out, "Skipped "+filepath.Join(p.vendor, "Baz 1")+": a folder in its path is a symlink.\n")
		require.FileExists(t, p.protected1)
		require.FileExists(t, p.protected2)
	}

	for name, user := range map[string]string{"loginwindow": "loginwindow", "empty": "", "root": "root"} {
		t.Run(name, func(t *testing.T) {
			out, p := run(t, user, "")
			require.Contains(t, out, "Not logged into a non-root GUI; skipping ~/Library/Preferences/com.example.foo.plist.\n")
			require.Contains(t, out, "Not logged into a non-root GUI; skipping ~/Library/Caches/com.example.foo*.\n")
			require.Contains(t, out, "removing "+p.dir+".\n")
			require.NoDirExists(t, p.dir)
			require.NoFileExists(t, p.helper1)
			require.NoFileExists(t, p.helper2)
			require.NotContains(t, out, "mv ")
			requireNotRedirected(t, out, p)
		})
	}

	t.Run("normal user", func(t *testing.T) {
		out, p := run(t, "alice", "")
		require.Contains(t, out, "as alice: mv -f "+p.pref+" "+p.trash+"/com.example.foo.plist_")
		require.Contains(t, out, "as alice: mv -f "+p.cache+" "+p.trash+"/com.example.foo.cache_")
		require.NoFileExists(t, p.pref)
		require.NoFileExists(t, p.cache)
		trashed, err := os.ReadDir(p.trash)
		require.NoError(t, err)
		require.Len(t, trashed, 2)
		// System paths aren't moved into the user's Trash.
		require.Contains(t, out, "removing "+p.dir+".\n")
		require.NoDirExists(t, p.dir)
		require.NoFileExists(t, p.helper1)
		require.NoFileExists(t, p.helper2)
		require.NotContains(t, out, "Not logged into")
		requireNotRedirected(t, out, p)
	})

	// Cleanup is best-effort: a path that can't be removed is reported but
	// doesn't fail the uninstall, even when it's the script's last command.
	t.Run("removal fails", func(t *testing.T) {
		out, p := run(t, "loginwindow", "rm")
		require.Contains(t, out, "Failed to remove "+p.helper1+".\n")
		require.True(t, strings.HasSuffix(out, "Failed to remove "+p.dir+".\n"), out)
		require.DirExists(t, p.dir)
		requireNotRedirected(t, out, p)
	})

	// Root doesn't take over a move the user can't make.
	t.Run("move as user fails", func(t *testing.T) {
		out, p := run(t, "alice", "sudo")
		require.Contains(t, out, "Failed to move "+p.pref+" to the Trash.\n")
		require.Contains(t, out, "Failed to move "+p.cache+" to the Trash.\n")
		require.FileExists(t, p.pref)
		require.FileExists(t, p.cache)
	})
}

// Custom uninstall scripts carry their own copy of trash().
func TestCustomUninstallScriptsUseCurrentTrash(t *testing.T) {
	paths, err := filepath.Glob("../../inputs/homebrew/scripts/*.sh")
	require.NoError(t, err)
	require.NotEmpty(t, paths)

	for _, path := range paths {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		script := string(b)
		if !strings.Contains(script, "\ntrash() {") {
			continue
		}
		require.Contains(t, script, trashFunc, "%s has a stale copy of trash()", filepath.Base(path))
		require.Contains(t, script, removeSystemPathFunc, "%s is missing remove_system_path(), which trash() calls", filepath.Base(path))
		require.NotContains(t, script, "trash $LOGGED_IN_USER", "%s passes $LOGGED_IN_USER to trash unquoted", filepath.Base(path))
	}
}

// Custom uninstall scripts carry their own copy of remove_launchctl_service().
func TestCustomUninstallScriptsUseCurrentLaunchctlHelper(t *testing.T) {
	paths, err := filepath.Glob("../../inputs/homebrew/scripts/*.sh")
	require.NoError(t, err)
	require.NotEmpty(t, paths)

	for _, path := range paths {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		script := string(b)
		if !strings.Contains(script, "\nremove_launchctl_service() {") {
			continue
		}
		require.Contains(t, script, removeLaunchctlServiceFunc, "%s has a stale copy of remove_launchctl_service()", filepath.Base(path))
	}
}

// TestUninstallScriptExpandsLaunchctlWildcard guards against a regression where
// a cask zap/uninstall launchctl label containing a wildcard (e.g.
// "com.elgato.StreamDeck*") was passed straight to `launchctl list` and used as
// a plist filename, neither of which supports wildcards, so the matching
// launchd job and plist were never removed. The generated helper must expand
// the wildcard against the loaded services before removing.
func TestUninstallScriptExpandsLaunchctlWildcard(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{
				Zap: []*brewUninstall{
					{
						LaunchCtl: optjson.StringOr[[]string]{
							String: "com.elgato.StreamDeck*",
						},
					},
				},
			},
		},
	}

	script := uninstallScriptForApp(inputApp{}, cask)
	require.Contains(t, script, `remove_launchctl_service 'com.elgato.StreamDeck*'`)
	// The helper must expand a wildcard label before touching launchctl.
	require.Contains(t, script, `if [[ "$service" == *"*"* ]]; then`)
	require.Contains(t, script, `regex=$(printf '%s' "$service" | sed -e 's/[][(){}.^$+?|\\]/\\&/g' -e 's/\*/.*/g')`)
	require.Contains(t, script, `[[ "$id" =~ $regex ]] && services+=("$id")`)
	// The regex must be anchored so a wildcard label matches the full label and
	// not a substring (e.g. "ai.krisp.krispMac*" must not match
	// "x.ai.krisp.krispMac.helper").
	require.Contains(t, script, `regex="^${regex}$"`)
	// launchctl list reports loaded-but-not-running jobs with a "-" (or 0) PID,
	// so the helper must match on the label regardless of PID. Guard against a
	// regression that filters those jobs out.
	require.Contains(t, script, `while read -r _ _ id; do`)
	require.NotContains(t, script, `[[ "$pid" =~ ^[0-9]+$ ]]`)
	require.NotContains(t, script, `(( pid != 0 ))`)
}

// TestUninstallScriptRemovesConsoleUserLaunchctlService covers user launch
// agents and login items. As root, launchctl list and remove only see the
// system domain, so the helper must remove them from the console user's GUI
// domain, including when expanding a wildcard label.
func TestUninstallScriptRemovesConsoleUserLaunchctlService(t *testing.T) {
	stubs := `id() { echo 501; }
system=" com.example.Foo.daemon "
gui=" com.example.Foo.agent com.example.Foo.helper com.other.agent "
launchctl() {
  case "$1 $2" in
    "list ")
      printf 'PID\tStatus\tLabel\n'
      for l in $system; do printf -- '-\t0\t%s\n' "$l"; done
      ;;
    "list "*) [[ "$system" == *" $2 "* ]] && echo '{' ;;
    "remove "*) echo "launchctl remove $2" ;;
    "print gui/501")
      printf 'gui/501 = {\n\tservices = {\n'
      for l in $gui; do printf '\t\t       0      - \t%s\n' "$l"; done
      printf '\t}\n\tendpoints = {\n\t\t0 - com.example.Foo.endpoint\n\t}\n}\n'
      ;;
    "print gui/501/"*) [[ "$gui" == *" ${2#gui/501/} "* ]] ;;
    "bootout "*) echo "launchctl bootout $2" ;;
  esac
}
`
	run := func(t *testing.T, asRoot bool, labels ...string) string {
		script := uninstallScriptForApp(inputApp{}, &brewCask{Artifacts: []*brewArtifact{{
			Uninstall: []*brewUninstall{{LaunchCtl: optjson.StringOr[[]string]{IsOther: true, Other: labels}}},
		}}})
		if asRoot {
			// bash's EUID is read-only, so take the root branch directly.
			require.Contains(t, script, "if [[ $EUID -eq 0 ]]; then")
			script = strings.ReplaceAll(script, "if [[ $EUID -eq 0 ]]; then", "if true; then")
		}
		out, code := runStubbedUninstallScript(t, stubs+script, "", "", "")
		require.Zero(t, code, out)
		return out
	}

	t.Run("root", func(t *testing.T) {
		out := run(t, true, "com.example.Foo.agent", "com.example.Foo.daemon")
		require.Contains(t, out, "launchctl bootout gui/501/com.example.Foo.agent\n")
		require.Contains(t, out, "launchctl remove com.example.Foo.daemon\n")
		require.NotContains(t, out, "bootout gui/501/com.example.Foo.daemon")
		// Only the system pass removes; the user pass boots out of the GUI domain.
		require.Equal(t, 1, strings.Count(out, "launchctl remove "), out)
	})

	t.Run("root wildcard", func(t *testing.T) {
		out := run(t, true, "com.example.Foo*")
		require.Contains(t, out, "launchctl remove com.example.Foo.daemon\n")
		require.Contains(t, out, "launchctl bootout gui/501/com.example.Foo.agent\n")
		require.Contains(t, out, "launchctl bootout gui/501/com.example.Foo.helper\n")
		require.NotContains(t, out, "com.other.agent")
		require.NotContains(t, out, "com.example.Foo.endpoint")
	})

	t.Run("not root", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("running as root")
		}
		out := run(t, false, "com.example.Foo.daemon")
		require.Contains(t, out, "launchctl remove com.example.Foo.daemon\nlaunchctl remove com.example.Foo.daemon\n")
		require.NotContains(t, out, "bootout")
	})
}

// TestUninstallScriptCLISkipsZapAndExpandsMidWildcardPkgutil uses the .NET SDK
// cask's stanzas: its uninstall IDs have a "*" before the end, and its zap
// removes every .NET version and ~/.nuget.
func TestUninstallScriptCLISkipsZapAndExpandsMidWildcardPkgutil(t *testing.T) {
	cask := func() *brewCask {
		return &brewCask{Artifacts: []*brewArtifact{
			{Uninstall: []*brewUninstall{{PkgUtil: optjson.StringOr[[]string]{IsOther: true, Other: []string{
				"com.microsoft.dotnet.*11.0*arm64",
				"com.microsoft.dotnet.sharedhost*arm64",
				"com.microsoft.netstandard.pack.targeting.*",
			}}}}},
			{Zap: []*brewUninstall{{
				PkgUtil: optjson.StringOr[[]string]{String: "com.microsoft.dotnet.*"},
				Trash:   optjson.StringOr[[]string]{IsOther: true, Other: []string{"~/.dotnet", "~/.nuget"}},
			}}},
		}}
	}

	// An app with a bundle still gets the zap.
	appScript := uninstallScriptForApp(inputApp{UniqueIdentifier: "com.example.App"}, cask())
	require.Contains(t, appScript, `forget_pkg 'com.microsoft.dotnet.*'`)
	require.Contains(t, appScript, `'~/.nuget'`)

	for name, app := range map[string]inputApp{
		"receipt": {UniqueIdentifier: "com.microsoft.dotnet.dev", ReceiptID: "com.microsoft.dotnet.dev.%"},
		"binary":  {UniqueIdentifier: "com.fleetdm.cli.example", Binaries: []string{"example"}},
	} {
		script := uninstallScriptForApp(app, cask())
		require.NotContains(t, script, `forget_pkg 'com.microsoft.dotnet.*'`, name)
		require.NotContains(t, script, `.nuget`, name)
		require.NotContains(t, script, `.dotnet'`, name)
	}

	script := uninstallScriptForApp(inputApp{UniqueIdentifier: "com.microsoft.dotnet.dev", ReceiptID: "com.microsoft.dotnet.dev.%"}, cask())
	require.Contains(t, script, `expand_pkgid_glob_and_map 'com.microsoft.dotnet.*11.0*arm64' forget_receipt`)
	require.Contains(t, script, `expand_pkgid_glob_and_map 'com.microsoft.dotnet.sharedhost*arm64' forget_receipt`)
	// A trailing "*" keeps the prefix expansion other casks use.
	require.Contains(t, script, `forget_pkg 'com.microsoft.netstandard.pack.targeting.*'`)

	stubs := `pkgutil() {
  case "$1" in
    --pkgs) printf '%s\n' \
      com.microsoft.dotnet.dev.11.0.101.component.osx.arm64 \
      com.microsoft.dotnet.sharedframework.Microsoft.NETCore.App.11.0.1.component.osx.arm64 \
      com.microsoft.dotnet.dev.10.0.405.component.osx.arm64 \
      com.microsoft.dotnet.dev.11.0.101.component.osx.x64 \
      com.microsoft.dotnet.sharedhost.component.osx.arm64 \
      com.microsoft.netstandard.pack.targeting.2.1.0.component.osx.arm64 ;;
    --forget) echo "forgot $2" ;;
  esac
}
`
	out, code := runStubbedUninstallScript(t, stubs+script, "", "", "")
	require.Zero(t, code, out)
	require.Contains(t, out, "forgot com.microsoft.dotnet.dev.11.0.101.component.osx.arm64\n")
	require.Contains(t, out, "forgot com.microsoft.dotnet.sharedframework.Microsoft.NETCore.App.11.0.1.component.osx.arm64\n")
	require.Contains(t, out, "forgot com.microsoft.dotnet.sharedhost.component.osx.arm64\n")
	require.Contains(t, out, "forgot com.microsoft.netstandard.pack.targeting.2.1.0.component.osx.arm64\n")
	require.NotContains(t, out, "forgot com.microsoft.dotnet.dev.10.0.405")
	require.NotContains(t, out, "osx.x64")
}

// TestUninstallScriptExpandsQuitWildcard guards against a regression where a
// cask quit ID containing a wildcard (e.g. "com.elgato.WaveLink*") was passed
// straight to quit_application, whose osascript calls reject wildcard IDs, so
// the app was never quit before its bundle was removed.
func TestUninstallScriptExpandsQuitWildcard(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{
				Uninstall: []*brewUninstall{
					{
						Quit: optjson.StringOr[[]string]{
							IsOther: true,
							Other:   []string{"com.elgato.WaveLink*", "com.elgato.StreamDeck"},
						},
					},
				},
			},
		},
	}

	script := uninstallScriptForApp(inputApp{}, cask)
	require.Contains(t, script, `quit_matching_applications 'com.elgato.WaveLink*'`)
	require.NotContains(t, script, `quit_application 'com.elgato.WaveLink*'`)
	require.Contains(t, script, quitMatchingApplicationsFunc)
	// quit_matching_applications quits each match through quit_application.
	require.Contains(t, script, quitApplicationFunc)
	require.Contains(t, script, `quit_application 'com.elgato.StreamDeck'`)

	// A cask without wildcard quit IDs must not pick up the new helper, so its
	// uninstall script (and script ref) stays unchanged.
	cask.Artifacts[0].Uninstall[0].Quit = optjson.StringOr[[]string]{String: "com.elgato.StreamDeck"}
	script = uninstallScriptForApp(inputApp{}, cask)
	require.NotContains(t, script, "quit_matching_applications")
	require.Contains(t, script, `quit_application 'com.elgato.StreamDeck'`)
}

// TestUninstallScriptQuitsAppByBundleIDWhenCaskListsNames covers casks whose
// quit stanza lists app names: osascript's application id only resolves bundle
// IDs, so those entries never quit the app.
func TestUninstallScriptQuitsAppByBundleIDWhenCaskListsNames(t *testing.T) {
	app := inputApp{UniqueIdentifier: "video.fathom.electron"}
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{
				Uninstall: []*brewUninstall{
					{
						Quit: optjson.StringOr[[]string]{
							IsOther: true,
							Other:   []string{"Fathom Helper", "Fathom", "video.fathom.electron", "com.example.agent"},
						},
					},
				},
			},
		},
	}

	script := uninstallScriptForApp(app, cask)
	require.Equal(t, 1, strings.Count(script, `quit_application 'video.fathom.electron'`), script)
	require.Contains(t, script, `quit_application 'com.example.agent'`)
	require.NotContains(t, script, `quit_application 'Fathom`)

	// A cask that quits the app only by name already stops it, so the app isn't
	// quit a second time before it's removed.
	cask.Artifacts[0].Uninstall[0].Quit = optjson.StringOr[[]string]{String: "Fathom"}
	script = uninstallScriptForApp(app, cask)
	require.Equal(t, 1, strings.Count(script, `quit_application 'video.fathom.electron' || exit 1`), script)

	// A dotless wildcard is a pattern, not an app name, so it still expands
	// against running apps instead of collapsing to the main bundle ID.
	cask.Artifacts[0].Uninstall[0].Quit = optjson.StringOr[[]string]{String: "*Fathom*"}
	script = uninstallScriptForApp(app, cask)
	require.Contains(t, script, `quit_matching_applications '*Fathom*'`)
	require.NotContains(t, script, `quit_application 'video.fathom.electron'`)
}

// TestQuitMatchingApplicationsRunsMatches runs the generated helper in bash with
// osascript and friends stubbed out, checking which running apps it quits.
func TestQuitMatchingApplicationsRunsMatches(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	if os.Geteuid() == 0 {
		t.Skip("as root the helper lists apps through /bin/launchctl asuser, which can't be stubbed")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	run := func(t *testing.T, consoleUser string, listFails bool, quitIDs ...string) string {
		cask := &brewCask{
			Artifacts: []*brewArtifact{
				{
					Uninstall: []*brewUninstall{
						{Quit: optjson.StringOr[[]string]{IsOther: true, Other: quitIDs}},
					},
				},
			},
		}
		// Shell functions take precedence over the real commands. The running
		// list includes a duplicate, a differently-cased match, IDs that only
		// match as a substring or not at all, and a matching ID that carries
		// AppleScript (a running app can report any bundle ID). The quit runs
		// in a command substitution, so the stub records it in a file.
		stubs := `list_fails=` + strconv.FormatBool(listFails) + `
quit_file=` + shellSingleQuote(filepath.Join(t.TempDir(), "quit")) + `
stat() { echo ` + consoleUser + `; }
sleep() { :; }
osascript() {
  if [[ "$1" == "-l" ]]; then
    if [[ "$list_fails" == true ]]; then
      return 1
    fi
    printf '%s\n' com.elgato.WaveLink com.elgato.wavelink.Helper com.elgato.WaveLink x.com.elgato.WaveLink com.elgato.StreamDeck \
      'com.elgato.WaveLink" is running or (do shell script "id") is "" or application id "com.elgato.WaveLink'
    return
  fi
  local id=$8
  case "$4" in
    *" to quit") printf '%s\n' "$id" >> "$quit_file" ;;
    *" is running") if grep -qxF -- "$id" "$quit_file" 2>/dev/null; then echo false; else echo true; fi ;;
  esac
}
`
		out, err := exec.Command(bash, "-c", stubs+uninstallScriptForApp(inputApp{}, cask)).CombinedOutput()
		require.NoError(t, err, string(out))
		return string(out)
	}

	t.Run("quits each match once", func(t *testing.T) {
		out := run(t, "alice", false, "com.elgato.WaveLink*")
		require.Equal(t, 1, strings.Count(out, "Quitting application 'com.elgato.WaveLink'..."), out)
		require.Equal(t, 1, strings.Count(out, "Quitting application 'com.elgato.wavelink.Helper'..."), out)
		require.NotContains(t, out, "x.com.elgato.WaveLink")
		require.NotContains(t, out, "com.elgato.StreamDeck")
		require.NotContains(t, out, "do shell script")
	})

	t.Run("no match", func(t *testing.T) {
		out := run(t, "alice", false, "com.example.Missing*")
		require.Equal(t, "No running application matches 'com.example.Missing*'.\n", out)
	})

	t.Run("regex metacharacters are literal", func(t *testing.T) {
		out := run(t, "alice", false, "com.elgato.Wave+Link*")
		require.Equal(t, "No running application matches 'com.elgato.Wave+Link*'.\n", out)
	})

	t.Run("no GUI user", func(t *testing.T) {
		out := run(t, "root", false, "com.elgato.WaveLink*")
		require.Equal(t, "Not logged into a non-root GUI; skipping quitting applications matching 'com.elgato.WaveLink*'.\n", out)
	})

	t.Run("listing fails", func(t *testing.T) {
		out := run(t, "alice", true, "com.elgato.WaveLink*")
		require.Equal(t, "Failed to list running applications; skipping quitting applications matching 'com.elgato.WaveLink*'.\n", out)
	})
}

func TestQuitTargetsApp(t *testing.T) {
	for _, tc := range []struct {
		quitID, bundleID string
		want             bool
	}{
		{"com.example.Foo", "com.example.Foo", true},
		{"COM.EXAMPLE.foo", "com.example.Foo", true},
		{"com.example.Foo*", "com.example.Foo", true},
		{"com.example.F*o", "com.example.Foo", true},
		{"com.example.Foo.*", "com.example.Foo", false},
		{"com.example.Foo.helper", "com.example.Foo", false},
		{"com.microsoft.autoupdate2", "com.microsoft.Word", false},
		{"com.example.Fo.", "com.example.Foo", false},
		{"com.example.Fo+", "com.example.Foo", false},
		{"*", "", false},
	} {
		require.Equal(t, tc.want, quitTargetsApp(tc.quitID, tc.bundleID), "%q vs %q", tc.quitID, tc.bundleID)
	}

	cask := &brewCask{Artifacts: []*brewArtifact{{Uninstall: []*brewUninstall{{
		Quit: optjson.StringOr[[]string]{IsOther: true, Other: []string{"com.docker.docker", "com.docker.helper"}},
	}}}}}
	script := uninstallScriptForApp(inputApp{UniqueIdentifier: "com.docker.docker"}, cask)
	require.Contains(t, script, "quit_application 'com.docker.docker' || exit 1\nquit_application 'com.electron.dockerdesktop'\nquit_application 'com.docker.helper'\n")
}

// TestValidateQuitIDs checks that the ingest rejects cask quit values that
// aren't bundle IDs, such as ones built to break out of an AppleScript string.
func TestValidateQuitIDs(t *testing.T) {
	stanza := func(quit optjson.StringOr[[]string]) []*brewUninstall {
		return []*brewUninstall{{Quit: quit}}
	}
	list := func(id string) optjson.StringOr[[]string] {
		return optjson.StringOr[[]string]{IsOther: true, Other: []string{"com.example.Foo", id}}
	}
	single := func(id string) optjson.StringOr[[]string] {
		return optjson.StringOr[[]string]{String: id}
	}

	// Values from real casks, including IDs with a space and dotless app names.
	for _, id := range []string{"com.example.Foo", "com.microsoft.*", "Cisco-Systems.Spark", "com.x-rite.i1Profiler", "org.mozilla.pale moon", "com.native-instruments.Native Access", "Fathom Helper"} {
		require.NoError(t, validateQuitIDs(&brewCask{Artifacts: []*brewArtifact{{Uninstall: stanza(list(id))}, {Zap: stanza(single(id))}}}), id)
	}

	for _, id := range []string{
		"com.x\" to quit\ndo shell script \"id > /tmp/p\"\ntell application \"x",
		`com.x" & (do shell script "id") & ".y`,
		`com.x\" & "y`,
		"com.x\ny",
	} {
		for _, cask := range []*brewCask{
			{Artifacts: []*brewArtifact{{Uninstall: stanza(list(id))}}},
			{Artifacts: []*brewArtifact{{Uninstall: stanza(single(id))}}},
			{Artifacts: []*brewArtifact{{Zap: stanza(list(id))}}},
		} {
			require.ErrorContains(t, validateQuitIDs(cask), "isn't a bundle ID", "%q", id)
		}
	}
}

// TestQuitHelpersPassBundleIDAsData checks the generated quit helpers and the
// custom scripts. A bundle ID spliced into an AppleScript string runs any
// AppleScript it carries as root, and one passed without '--' can be parsed
// as an osascript option such as -e.
func TestQuitHelpersPassBundleIDAsData(t *testing.T) {
	spliced := regexp.MustCompile(`osascript.*\\"\$`)
	scripts := map[string]string{
		"quit_application":           quitApplicationFunc,
		"quit_matching_applications": quitMatchingApplicationsFunc,
		"quit_and_track_application": quitAndTrackApplicationFunc,
		"relaunch_application":       relaunchApplicationFunc,
	}
	paths, err := filepath.Glob("../../inputs/homebrew/scripts/*.sh")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	for _, path := range paths {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		scripts[filepath.Base(path)] = string(b)
	}
	for name, script := range scripts {
		for line := range strings.SplitSeq(script, "\n") {
			require.False(t, spliced.MatchString(line), "%s: %q splices a variable into AppleScript", name, strings.TrimSpace(line))
			if strings.Contains(line, "on run argv") {
				require.Contains(t, line, `-e 'end run' -- "$`, "%s: %q doesn't end osascript's options before the ID", name, strings.TrimSpace(line))
			}
		}
	}
}

// rootCommandStubs echo the commands generated scripts run as root to change
// the system, so a test that runs a whole script leaves this machine alone.
const rootCommandStubs = `cp() { echo "cp $*"; }
mv() { echo "mv $*"; }
rm() { echo "rm $*"; }
mkdir() { echo "mkdir $*"; }
rmdir() { echo "rmdir $*"; }
installer() { echo "installer $*"; }
pkgutil() { :; }
`

// runStubbedUninstallScript runs a generated uninstall script in bash with
// osascript and friends stubbed out. running lists the running apps; stuck ones
// accept the quit event but keep running, and canceled ones fail it, as when
// the user cancels a save prompt. sleep advances SECONDS so the timeout loop
// doesn't take real time.
func runStubbedUninstallScript(t *testing.T, script, running, stuck, canceled string) (string, int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	// The quit runs in a command substitution, so the stub records quit apps in
	// quit_file and drops them from running on each call.
	stubs := `running=" ` + running + ` "
stuck=" ` + stuck + ` "
canceled=" ` + canceled + ` "
quit_file=` + shellSingleQuote(filepath.Join(t.TempDir(), "quit")) + `
stat() { echo alice; }
sleep() { SECONDS=$((SECONDS + $1)); }
sudo() { echo "sudo $*"; }
` + rootCommandStubs + `ps() { :; }
osascript() {
  if [[ -e "$quit_file" ]]; then
    local q
    while IFS= read -r q; do running=${running/ $q / }; done < "$quit_file"
  fi
  if [[ "$1" == "-l" ]]; then
    printf '%s\n' $running
    return
  fi
  local id=$8
  case "$4" in
    *" to quit")
      [[ "$canceled" == *" $id "* ]] && return 1
      [[ "$stuck" == *" $id "* ]] || printf '%s\n' "$id" >> "$quit_file"
      return 0
      ;;
    *" is running")
      if [[ "$running" == *" $id "* ]]; then echo true; else echo false; fi
      ;;
  esac
}
`
	out, err := exec.Command(bash, "-c", stubs+script).CombinedOutput()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return string(out), exitErr.ExitCode()
	}
	require.NoError(t, err, string(out))
	return string(out), 0
}

// TestUninstallScriptStopsWhenAppWontQuit runs generated uninstall scripts with
// runStubbedUninstallScript. The app being uninstalled must not be removed
// while it's still running. Other quit IDs (helpers, shared updaters) only log
// that they didn't quit, as in Homebrew.
func TestUninstallScriptStopsWhenAppWontQuit(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("as root the wildcard helper lists apps through /bin/launchctl asuser, which can't be stubbed")
	}
	const remove = "rm -rf /Applications//Foo.app"

	run := func(t *testing.T, quitIDs []string, running, stuck, canceled string) (string, int) {
		cask := &brewCask{Artifacts: []*brewArtifact{
			{Uninstall: []*brewUninstall{{Quit: optjson.StringOr[[]string]{IsOther: true, Other: quitIDs}}}},
			{App: []optjson.StringOr[*brewAppTarget]{{String: "Foo.app"}}},
		}}
		script := uninstallScriptForApp(inputApp{UniqueIdentifier: "com.example.Foo"}, cask)
		return runStubbedUninstallScript(t, script, running, stuck, canceled)
	}

	const all = "com.example.Foo com.example.Foo.helper com.example.Updater"
	appAndHelper := []string{"com.example.Foo", "com.example.Foo.helper"}

	out, code := run(t, appAndHelper, "", "", "")
	require.Zero(t, code, out)
	require.NotContains(t, out, "Quitting application")
	require.Contains(t, out, remove)

	out, code = run(t, appAndHelper, all, "", "")
	require.Zero(t, code, out)
	require.Contains(t, out, "Application 'com.example.Foo' quit successfully.")
	require.Contains(t, out, "Application 'com.example.Foo.helper' quit successfully.")
	require.Contains(t, out, remove)

	for _, quitIDs := range [][]string{appAndHelper, {"com.example.Foo*"}} {
		out, code = run(t, quitIDs, all, "com.example.Foo", "")
		require.Equal(t, 1, code, out)
		require.Contains(t, out, "Application 'com.example.Foo' did not quit.")
		require.NotContains(t, out, remove)

		out, code = run(t, quitIDs, all, "", "com.example.Foo")
		require.Equal(t, 1, code, out)
		require.Contains(t, out, "Application 'com.example.Foo' did not quit.")
		require.NotContains(t, out, remove)
	}

	for _, quitIDs := range [][]string{appAndHelper, {"com.example.Foo.*"}} {
		out, code = run(t, quitIDs, all, "com.example.Foo.helper", "")
		require.Zero(t, code, out)
		require.Contains(t, out, "Application 'com.example.Foo.helper' did not quit.")
		require.Contains(t, out, remove)
	}

	out, code = run(t, []string{"com.example.Updater"}, all, "", "com.example.Updater")
	require.Zero(t, code, out)
	require.Contains(t, out, "Application 'com.example.Updater' did not quit.")
	require.Contains(t, out, remove)
}

// TestUninstallScriptCountsNoProcessAsQuit covers an app that 'is running'
// keeps reporting after its process is gone, so every quit fails with -600.
// The uninstall carries on instead of timing out, unless the app's process is
// still there.
func TestUninstallScriptCountsNoProcessAsQuit(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("as root the wildcard helper lists apps through /bin/launchctl asuser, which can't be stubbed")
	}
	const remove = "rm -rf /Applications//Foo.app"
	gone := `eval "orig_$(declare -f osascript)"
osascript() {
  if [[ "$4" == *" to quit" && "$8" == com.example.Foo ]]; then
    echo "36:76: execution error: Application isn’t running. (-600)" >&2
    return 1
  fi
  orig_osascript "$@"
}
`
	// Bundle IDs compare case-insensitively, as in 'is running'.
	live := `ps() { echo "/Users/alice/Applications/Foo.app/Contents/MacOS/Foo"; }
defaults() { [[ "$*" == "read /Users/alice/Applications/Foo.app/Contents/Info CFBundleIdentifier" ]] && echo com.example.foo; }
`
	for _, quitIDs := range [][]string{{"com.example.Foo"}, {"com.example.Foo*"}} {
		script := uninstallScriptForApp(inputApp{UniqueIdentifier: "com.example.Foo"}, &brewCask{Artifacts: []*brewArtifact{
			{Uninstall: []*brewUninstall{{Quit: optjson.StringOr[[]string]{IsOther: true, Other: quitIDs}}}},
			{App: []optjson.StringOr[*brewAppTarget]{{String: "Foo.app"}}},
		}})
		out, code := runStubbedUninstallScript(t, gone+script, "com.example.Foo", "", "")
		require.Zero(t, code, out)
		require.Contains(t, out, "Application 'com.example.Foo' isn't running.")
		require.NotContains(t, out, "did not quit")
		require.Contains(t, out, remove)

		out, code = runStubbedUninstallScript(t, gone+live+script, "com.example.Foo", "", "")
		require.Equal(t, 1, code, out)
		require.NotContains(t, out, "isn't running")
		require.Contains(t, out, "Application 'com.example.Foo' did not quit.")
		require.NotContains(t, out, remove)
	}
}

// TestUninstallScriptQuitsAppCaskDoesNotName covers casks whose uninstall quit
// doesn't name the app, which is most of them: the script still quits the app
// before removing anything, and stops if the app won't quit.
func TestUninstallScriptQuitsAppCaskDoesNotName(t *testing.T) {
	app := inputApp{UniqueIdentifier: "com.example.Foo"}
	appArtifact := &brewArtifact{App: []optjson.StringOr[*brewAppTarget]{{String: "Foo.app"}}}
	const all = "com.example.Foo com.example.Updater"

	for name, cask := range map[string]*brewCask{
		"no uninstall stanza": {Artifacts: []*brewArtifact{appArtifact}},
		// Like the Microsoft Office casks, which only quit Microsoft AutoUpdate.
		"quits only an updater": {Artifacts: []*brewArtifact{
			{Uninstall: []*brewUninstall{{
				Quit:   optjson.StringOr[[]string]{String: "com.example.Updater"},
				Delete: optjson.StringOr[[]string]{String: "/Applications/Foo Helper.app"},
			}}},
			appArtifact,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			script := uninstallScriptForApp(app, cask)
			require.Equal(t, 1, strings.Count(script, "quit_application 'com.example.Foo' || exit 1"), script)

			out, code := runStubbedUninstallScript(t, script, all, "", "")
			require.Zero(t, code, out)
			require.Contains(t, out, "Application 'com.example.Foo' quit successfully.")
			require.Contains(t, out, "rm -rf /Applications//Foo.app")

			out, code = runStubbedUninstallScript(t, script, all, "com.example.Foo", "")
			require.Equal(t, 1, code, out)
			require.Contains(t, out, "Application 'com.example.Foo' did not quit.")
			require.NotContains(t, out, "rm -rf")

			out, code = runStubbedUninstallScript(t, script, all, "", "com.example.Foo")
			require.Equal(t, 1, code, out)
			require.NotContains(t, out, "rm -rf")

			out, code = runStubbedUninstallScript(t, script, "", "", "")
			require.Zero(t, code, out)
			require.NotContains(t, out, "Quitting application")
			require.Contains(t, out, "rm -rf /Applications//Foo.app")
		})
	}

	// The updater keeps Homebrew's warn-and-continue.
	script := uninstallScriptForApp(app, &brewCask{Artifacts: []*brewArtifact{
		{Uninstall: []*brewUninstall{{Quit: optjson.StringOr[[]string]{String: "com.example.Updater"}}}},
		appArtifact,
	}})
	out, code := runStubbedUninstallScript(t, script, all, "com.example.Updater", "")
	require.Zero(t, code, out)
	require.Contains(t, out, "Application 'com.example.Updater' did not quit.")
	require.Contains(t, out, "Application 'com.example.Foo' quit successfully.")
	require.Contains(t, out, "rm -rf /Applications//Foo.app")
}

// TestUninstallScriptChecksAppAfterSignal covers casks that signal the app,
// either alone or if a quit fails: the signal runs, and the app isn't removed
// if it's still running afterward.
func TestUninstallScriptChecksAppAfterSignal(t *testing.T) {
	strs := func(s ...string) optjson.StringOr[[]string] {
		return optjson.StringOr[[]string]{IsOther: true, Other: s}
	}
	// send_signal finds the app's PID with launchctl list unless it's unlisted,
	// and the signal stops the app unless it's ignored.
	stubs := `scutil() { echo "  Name : alice"; }
id() { echo 501; }
/bin/launchctl() {
  [[ -z "$unlisted" && "$running" == *" com.example.Foo "* ]] && printf '123\t0\tapplication.com.example.Foo.1.2\n'
}
kill() { [[ -n "$ignored" ]] || running=${running/ com.example.Foo / }; }
`
	const remove = "rm -rf /Applications//Foo.app"

	for name, uninstall := range map[string]*brewUninstall{
		"quit and signal": {Quit: strs("com.example.Foo"), Signal: brewSignals{{"KILL", "com.example.Foo"}}},
		"signal only":     {Signal: brewSignals{{"TERM", "com.example.Foo"}}},
	} {
		t.Run(name, func(t *testing.T) {
			script := uninstallScriptForApp(inputApp{UniqueIdentifier: "com.example.Foo"}, &brewCask{Artifacts: []*brewArtifact{
				{Uninstall: []*brewUninstall{uninstall}},
				{App: []optjson.StringOr[*brewAppTarget]{{String: "Foo.app"}}},
			}})
			signaled := "Successfully signaled PID 123 with signal " + uninstall.Signal[0][0] + "."

			out, code := runStubbedUninstallScript(t, stubs+script, "com.example.Foo", "com.example.Foo", "")
			require.Zero(t, code, out)
			require.Contains(t, out, signaled)
			require.Contains(t, out, remove)

			out, code = runStubbedUninstallScript(t, "unlisted=1\n"+stubs+script, "com.example.Foo", "com.example.Foo", "")
			require.Equal(t, 1, code, out)
			require.Contains(t, out, "No processes found for bundle ID 'com.example.Foo'.")
			require.Contains(t, out, "Application 'com.example.Foo' did not quit.")
			require.NotContains(t, out, remove)

			out, code = runStubbedUninstallScript(t, "ignored=1\n"+stubs+script, "com.example.Foo", "com.example.Foo", "")
			require.Equal(t, 1, code, out)
			require.Contains(t, out, signaled)
			require.Contains(t, out, "Application 'com.example.Foo' did not quit.")
			require.NotContains(t, out, remove)

			out, code = runStubbedUninstallScript(t, stubs+script, "", "", "")
			require.Zero(t, code, out)
			require.NotContains(t, out, "Quitting application")
			require.Contains(t, out, remove)
		})
	}

	// Like parallels: the stanza's script stops the app by process name when the
	// signal finds no PID. The script runs in a subshell, so the stand-in leaves
	// a file instead of changing $running.
	t.Run("script stops the app the signal missed", func(t *testing.T) {
		pkill := filepath.Join(t.TempDir(), "pkill")
		stopped := pkill + ".stopped"
		require.NoError(t, os.WriteFile(pkill, []byte("#!/bin/bash\necho \"pkill $*\"\ntouch "+shellSingleQuote(stopped)+"\n"), 0o755)) //nolint:gosec // G306: the test executes it
		script := uninstallScriptForApp(inputApp{UniqueIdentifier: "com.example.Foo"}, &brewCask{Artifacts: []*brewArtifact{
			{Uninstall: []*brewUninstall{{
				Signal: brewSignals{{"TERM", "com.example.Foo"}},
				Script: optjson.StringOr[map[string]any]{IsOther: true, Other: map[string]any{
					"executable": pkill, "args": []any{"-TERM", "Foo"}, "must_succeed": false,
				}},
			}}},
			{App: []optjson.StringOr[*brewAppTarget]{{String: "Foo.app"}}},
		}})
		stoppedStub := `eval "orig_$(declare -f osascript)"
osascript() { [[ ! -e ` + shellSingleQuote(stopped) + ` ]] || running=${running/ com.example.Foo / }; orig_osascript "$@"; }
`

		out, code := runStubbedUninstallScript(t, "unlisted=1\n"+stubs+stoppedStub+script, "com.example.Foo", "com.example.Foo", "")
		require.Zero(t, code, out)
		require.Contains(t, out, "No processes found for bundle ID 'com.example.Foo'.")
		require.Contains(t, out, "pkill -TERM Foo")
		require.NotContains(t, out, "Quitting application")
		require.Contains(t, out, remove)
		require.Less(t, strings.Index(out, "pkill -TERM Foo"), strings.Index(out, remove))
	})
}

// TestUninstallScriptQuitsAppOnce checks where the generated quit goes and when
// it's left out because the cask already stops the app.
func TestUninstallScriptQuitsAppOnce(t *testing.T) {
	app := inputApp{UniqueIdentifier: "com.example.Foo"}
	appArtifact := &brewArtifact{App: []optjson.StringOr[*brewAppTarget]{{String: "Foo.app"}}}
	const quit = "quit_application 'com.example.Foo' || exit 1"
	const removeApp = `rm -rf "$APPDIR/Foo.app"`
	strs := func(s ...string) optjson.StringOr[[]string] {
		return optjson.StringOr[[]string]{IsOther: true, Other: s}
	}

	t.Run("after launchctl, before the stanza removes anything", func(t *testing.T) {
		script := uninstallScriptForApp(app, &brewCask{Artifacts: []*brewArtifact{
			{Uninstall: []*brewUninstall{{
				LaunchCtl: strs("com.example.Foo.agent"),
				Quit:      strs("com.example.Updater"),
				Script: optjson.StringOr[map[string]any]{IsOther: true, Other: map[string]any{
					"executable": "/Applications/Foo.app/Contents/Resources/uninstall.sh",
				}},
				PkgUtil: strs("com.example.pkg"),
			}}},
			appArtifact,
			{Zap: []*brewUninstall{{Trash: strs("~/Library/Preferences/com.example.Foo.plist")}}},
		}})
		require.Equal(t, 1, strings.Count(script, quit), script)
		order := []string{
			"remove_launchctl_service 'com.example.Foo.agent'",
			"quit_application 'com.example.Updater'\n",
			quit,
			"/Applications/Foo.app/Contents/Resources/uninstall.sh",
			"remove_pkg_files 'com.example.pkg'",
			removeApp,
			`trash "$LOGGED_IN_USER"`,
		}
		var prev string
		for _, s := range order {
			require.Contains(t, script, s)
			if prev != "" {
				require.Less(t, strings.Index(script, prev), strings.Index(script, s), "%q before %q", prev, s)
			}
			prev = s
		}
	})

	t.Run("zap quit doesn't count", func(t *testing.T) {
		// zap runs after the app is removed.
		script := uninstallScriptForApp(app, &brewCask{Artifacts: []*brewArtifact{
			appArtifact,
			{Zap: []*brewUninstall{{Quit: strs("com.example.Foo")}}},
		}})
		require.Contains(t, script, quit)
		require.Less(t, strings.Index(script, quit), strings.Index(script, removeApp))
	})

	for name, uninstall := range map[string]*brewUninstall{
		"cask quits the app":                    {Quit: strs("com.example.Updater", "com.example.Foo")},
		"cask quits the app by another case":    {Quit: strs("COM.EXAMPLE.FOO")},
		"cask quits the app by wildcard":        {Quit: strs("com.example.*")},
		"cask quits the app as a single string": {Quit: optjson.StringOr[[]string]{String: "com.example.Foo"}},
	} {
		t.Run(name, func(t *testing.T) {
			script := uninstallScriptForApp(app, &brewCask{Artifacts: []*brewArtifact{
				{Uninstall: []*brewUninstall{uninstall}},
				appArtifact,
			}})
			require.Len(t, stoppingQuit.FindAllString(script, -1), 1, script)
		})
	}

	// Casks signal apps that don't quit cleanly, and can split the stanza
	// (perimeter81).
	t.Run("cask signals the app", func(t *testing.T) {
		script := uninstallScriptForApp(app, &brewCask{Artifacts: []*brewArtifact{
			{Uninstall: []*brewUninstall{{EarlyScript: optjson.StringOr[map[string]any]{IsOther: true, Other: map[string]any{
				"executable": "/usr/bin/chflags", "args": []any{"-RL", "noschg", "/Applications/Foo.app"},
			}}}}},
			{Uninstall: []*brewUninstall{{Signal: brewSignals{{"TERM", "com.example.Foo"}}}}},
			appArtifact,
		}})
		require.Len(t, stoppingQuit.FindAllString(script, -1), 1, script)
		var prev string
		for _, s := range []string{`send_signal 'TERM' 'com.example.Foo' "$LOGGED_IN_USER"`, quit, removeApp} {
			require.Contains(t, script, s)
			if prev != "" {
				require.Less(t, strings.Index(script, prev), strings.Index(script, s), "%q before %q", prev, s)
			}
			prev = s
		}
	})

	// Like parallels: a script stops the app by process name when the signal
	// finds no PID, so it runs before the check.
	t.Run("cask signals the app and runs a script", func(t *testing.T) {
		script := uninstallScriptForApp(app, &brewCask{Artifacts: []*brewArtifact{
			{Uninstall: []*brewUninstall{{
				Signal: brewSignals{{"TERM", "com.example.Foo"}},
				Script: optjson.StringOr[map[string]any]{IsOther: true, Other: map[string]any{
					"executable": "/usr/bin/pkill", "args": []any{"-TERM", "Foo"}, "must_succeed": false,
				}},
				Delete: strs("/usr/local/bin/foo"),
			}}},
			appArtifact,
		}})
		require.Len(t, stoppingQuit.FindAllString(script, -1), 1, script)
		var prev string
		for _, s := range []string{"send_signal 'TERM'", "'/usr/bin/pkill' '-TERM' 'Foo'", quit, "rm -rf '/usr/local/bin/foo'", removeApp} {
			require.Contains(t, script, s)
			if prev != "" {
				require.Less(t, strings.Index(script, prev), strings.Index(script, s), "%q before %q", prev, s)
			}
			prev = s
		}
	})

	// Like busycontacts: the signal is the fallback for a quit that fails.
	t.Run("cask quits and signals the app", func(t *testing.T) {
		script := uninstallScriptForApp(app, &brewCask{Artifacts: []*brewArtifact{
			{Uninstall: []*brewUninstall{{Quit: strs("com.example.Foo"), Signal: brewSignals{{"KILL", "com.example.Foo"}}}}},
			appArtifact,
		}})
		require.Len(t, stoppingQuit.FindAllString(script, -1), 1, script)
		var prev string
		for _, s := range []string{"quit_application 'com.example.Foo'\n", "send_signal 'KILL'", quit, removeApp} {
			require.Contains(t, script, s)
			if prev != "" {
				require.Less(t, strings.Index(script, prev), strings.Index(script, s), "%q before %q", prev, s)
			}
			prev = s
		}
	})

	t.Run("cask signals something else", func(t *testing.T) {
		script := uninstallScriptForApp(app, &brewCask{Artifacts: []*brewArtifact{
			{Uninstall: []*brewUninstall{{Signal: brewSignals{{"TERM", "com.example.Updater"}}}}},
			appArtifact,
		}})
		require.Contains(t, script, quit)
		require.Less(t, strings.Index(script, quit), strings.Index(script, "send_signal 'TERM'"))
	})

	// Like the Microsoft Office casks: a pkg install the stanza removes.
	t.Run("no app artifact", func(t *testing.T) {
		script := uninstallScriptForApp(app, &brewCask{Artifacts: []*brewArtifact{
			{Uninstall: []*brewUninstall{{Quit: strs("com.example.Updater"), PkgUtil: strs("com.example.pkg")}}},
		}})
		require.Contains(t, script, quit)
		require.Less(t, strings.Index(script, quit), strings.Index(script, "remove_pkg_files 'com.example.pkg'"))
	})

	t.Run("nothing to remove", func(t *testing.T) {
		script := uninstallScriptForApp(app, &brewCask{Artifacts: []*brewArtifact{
			{Zap: []*brewUninstall{{Trash: strs("~/Library/Preferences/com.example.Foo.plist")}}},
		}})
		require.NotContains(t, script, "quit_application")
	})

	t.Run("no unique identifier", func(t *testing.T) {
		script := uninstallScriptForApp(inputApp{}, &brewCask{Artifacts: []*brewArtifact{appArtifact}})
		require.NotContains(t, script, "quit_application")
	})
}

// stoppingQuit matches generated quit calls that stop the script.
var stoppingQuit = regexp.MustCompile(`(?m)^quit_(application|matching_applications) '[^']*' \|\| exit 1$`)

// TestCustomUninstallScriptsUseCurrentQuitHelper checks the quit_application
// copies in custom uninstall scripts. An old copy confirmed the quit with
// pgrep, which never matches the bundle id, and never reported a failed quit.
func TestCustomUninstallScriptsUseCurrentQuitHelper(t *testing.T) {
	paths, err := filepath.Glob("../../inputs/homebrew/scripts/*uninstall*.sh")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	for _, path := range paths {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		script := string(b)
		if !strings.Contains(script, "\nquit_application() {\n") {
			continue
		}
		require.Contains(t, script, quitApplicationFunc, "%s has a stale copy of quit_application", filepath.Base(path))
	}
}

// TestUninstallScriptEarlyScriptDirective covers the `early_script` uninstall
// directive: it takes the same shape as `script`, and casks use it for the
// commands that make the rest of the removal possible (clearing an immutable
// flag, unloading a system extension), so it has to run before them.
func TestUninstallScriptEarlyScriptDirective(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{
				Uninstall: []*brewUninstall{
					{
						EarlyScript: optjson.StringOr[map[string]any]{
							IsOther: true,
							Other: map[string]any{
								"executable":   "/usr/bin/chflags",
								"args":         []any{"-RL", "noschg", "/Applications/Foo.app"},
								"must_succeed": false,
							},
						},
					},
					{
						PkgUtil: optjson.StringOr[[]string]{String: "com.example.foo"},
					},
				},
			},
		},
	}

	script := uninstallScriptForApp(inputApp{}, cask)
	chflags := `(cd "/Users/$LOGGED_IN_USER" 2>/dev/null || cd /; '/usr/bin/chflags' '-RL' 'noschg' '/Applications/Foo.app') || true`
	require.Contains(t, script, chflags)
	require.Less(t, strings.Index(script, chflags), strings.Index(script, `remove_pkg_files 'com.example.foo'`))
}

// TestUninstallScriptEarlyScriptHonorsSudo checks the shared script-directive
// options still apply to early_script.
func TestUninstallScriptEarlyScriptHonorsSudo(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{
				Uninstall: []*brewUninstall{
					{
						EarlyScript: optjson.StringOr[map[string]any]{
							IsOther: true,
							Other: map[string]any{
								"executable": "/Applications/Foo.app/Contents/MacOS/Foo",
								"args":       []any{"--unload-system-extension"},
								"sudo":       true,
							},
						},
					},
				},
			},
		},
	}

	script := uninstallScriptForApp(inputApp{}, cask)
	require.Contains(t, script, `(cd "/Users/$LOGGED_IN_USER" 2>/dev/null || cd /; sudo '/Applications/Foo.app/Contents/MacOS/Foo' '--unload-system-extension')`)
	require.NotContains(t, script, "|| true")
}

// TestUninstallScriptScriptDirectiveAppDirExpands: single quotes kept $APPDIR
// in a script/early_script executable from expanding, so the vendor uninstaller
// failed with "No such file or directory".
func TestUninstallScriptScriptDirectiveAppDirExpands(t *testing.T) {
	directive := func(executable string, args ...any) optjson.StringOr[map[string]any] {
		return optjson.StringOr[map[string]any]{IsOther: true, Other: map[string]any{"executable": executable, "args": args}}
	}
	cask := &brewCask{Artifacts: []*brewArtifact{{Uninstall: []*brewUninstall{
		{EarlyScript: directive("$APPDIR/Foo.app/Contents/MacOS/bin/fooctl", "_internal", "brew-uninstall")},
		{Script: directive("$APPDIR/Foo$(id).app/uninstall", "$APPDIR/Foo.app")},
	}}}}

	script := uninstallScriptForApp(inputApp{}, cask)
	require.Contains(t, script, "\n"+`APPDIR="/Applications/"`+"\n")
	require.Contains(t, script, ` -H "$APPDIR/Foo.app/Contents/MacOS/bin/fooctl" '_internal' 'brew-uninstall')`)
	require.Contains(t, script, ` -H "$APPDIR/Foo\$(id).app/uninstall" "$APPDIR/Foo.app")`)
	require.NotContains(t, script, `-H '$APPDIR`)

	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	dir := t.TempDir()
	tool := filepath.Join(dir, "Foo.app", "Contents", "MacOS", "bin", "fooctl")
	require.NoError(t, os.MkdirAll(filepath.Dir(tool), 0o755))
	require.NoError(t, os.WriteFile(tool, []byte("#!/bin/bash\necho \"ran fooctl $*\"\n"), 0o755)) //nolint:gosec // G306: the test executes it

	cask.Artifacts[0].Uninstall = cask.Artifacts[0].Uninstall[:1]
	script = uninstallScriptForApp(inputApp{}, cask)
	script = strings.Replace(script, `APPDIR="/Applications/"`, "APPDIR="+shellSingleQuote(dir+"/"), 1)
	// The tool runs as the console user, so stub one and a sudo that just runs it.
	stubs := `scutil() { echo "  Name : alice"; }
sudo() { [[ "$1" != -u ]] || shift 3; "$@"; }
`
	out, err := exec.Command(bash, "-c", stubs+script).CombinedOutput()
	require.NoError(t, err, string(out))
	require.Contains(t, string(out), "ran fooctl _internal brew-uninstall")
}

// TestUninstallScriptScriptDirectiveWithoutGUIUser runs generated script
// directives in bash with the console user stubbed. Fleet also runs uninstalls
// at the login window, where `cd /Users/loginwindow` failed and skipped the
// vendor uninstaller, and an empty user ran it with `sudo -u ""`.
func TestUninstallScriptScriptDirectiveWithoutGUIUser(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	tmp := t.TempDir()
	// /Users is relocated into tmp, where only alice has a home.
	usersDir := filepath.Join(tmp, "Users")
	require.NoError(t, os.MkdirAll(filepath.Join(usersDir, "alice"), 0o755))
	resolvedUsersDir, err := filepath.EvalSymlinks(usersDir)
	require.NoError(t, err)
	aliceHome := filepath.Join(resolvedUsersDir, "alice")

	rootTool := filepath.Join(tmp, "bin", "root-tool")
	userTool := filepath.Join(tmp, "bin", "user-tool")
	toolScript := []byte(`#!/bin/bash
echo "ran ${0##*/} in $(pwd -P)"
exit "${TOOL_EXIT:-0}"
`)
	require.NoError(t, os.MkdirAll(filepath.Dir(rootTool), 0o755))
	for _, tool := range []string{rootTool, userTool} {
		require.NoError(t, os.WriteFile(tool, toolScript, 0o755)) //nolint:gosec // G306: the test executes it
	}

	rootScript := func(mustSucceed bool) *brewUninstall {
		return &brewUninstall{EarlyScript: optjson.StringOr[map[string]any]{
			IsOther: true,
			Other: map[string]any{
				"executable":   rootTool,
				"args":         []any{"--unload"},
				"sudo":         true,
				"must_succeed": mustSucceed,
			},
		}}
	}
	userScript := &brewUninstall{Script: optjson.StringOr[map[string]any]{String: userTool}}

	run := func(t *testing.T, consoleUser string, toolExit int, directives ...*brewUninstall) (string, int) {
		stubs := `console_user=` + shellSingleQuote(consoleUser) + `
users_dir=` + shellSingleQuote(usersDir) + `
scutil() { [[ -z "$console_user" ]] || echo "  Name : $console_user"; }
cd() {
  if [[ "$1" == /Users/* ]]; then
    builtin cd "$users_dir/${1#/Users/}"
  else
    builtin cd "$@"
  fi
}
sudo() {
  echo "sudo $*"
  [[ "$1" != -u ]] || shift 2
  "$@"
}
`
		cask := &brewCask{Artifacts: []*brewArtifact{{Uninstall: directives}}}
		cmd := exec.Command(bash, "-c", stubs+uninstallScriptForApp(inputApp{}, cask))
		cmd.Env = append(os.Environ(), "TOOL_EXIT="+strconv.Itoa(toolExit))
		out, err := cmd.CombinedOutput()
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			return string(out), exitErr.ExitCode()
		}
		require.NoError(t, err, string(out))
		return string(out), 0
	}

	for name, user := range map[string]string{"loginwindow": "loginwindow", "empty": "", "root": "root"} {
		t.Run(name, func(t *testing.T) {
			out, code := run(t, user, 0, rootScript(true), userScript)
			require.Zero(t, code, out)
			require.Contains(t, out, "sudo "+rootTool+" --unload\nran root-tool in ")
			require.Contains(t, out, "Not logged into a non-root GUI; skipping "+userTool+".\n")
			require.NotContains(t, out, "user-tool in")
			if user != "" {
				require.Contains(t, out, "ran root-tool in /\n")
			}
		})
	}

	t.Run("normal user", func(t *testing.T) {
		out, code := run(t, "alice", 0, rootScript(true), userScript)
		require.Zero(t, code, out)
		require.Contains(t, out, "sudo "+rootTool+" --unload\nran root-tool in "+aliceHome+"\n")
		require.Contains(t, out, "sudo -u alice "+userTool+"\nran user-tool in "+aliceHome+"\n")
		require.NotContains(t, out, "Not logged into")
	})

	t.Run("must_succeed", func(t *testing.T) {
		out, code := run(t, "loginwindow", 3, rootScript(true))
		require.Contains(t, out, "ran root-tool in /\n")
		require.Equal(t, 3, code, out)

		out, code = run(t, "loginwindow", 3, rootScript(false))
		require.Contains(t, out, "ran root-tool in /\n")
		require.Zero(t, code, out)

		out, code = run(t, "alice", 3, userScript)
		require.Contains(t, out, "ran user-tool in "+aliceHome+"\n")
		require.Equal(t, 3, code, out)
	})
}

// TestUninstallScriptAppBundleScript covers script directives whose executable
// is the app's own tool ("$APPDIR/Foo.app/..."): $APPDIR has to expand, and
// without sudo the tool runs as the console user with their HOME, like
// Homebrew, so it reaches that user's state (Paseo's daemon).
func TestUninstallScriptAppBundleScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	directive := func(sudo, mustSucceed bool) *brewUninstall {
		return &brewUninstall{Script: optjson.StringOr[map[string]any]{IsOther: true, Other: map[string]any{
			"executable":   "$APPDIR/Foo Bar.app/Contents/Resources/bin/foo",
			"args":         []any{"daemon", "stop"},
			"sudo":         sudo,
			"must_succeed": mustSucceed,
		}}}
	}
	run := func(t *testing.T, consoleUser string, toolExit int, u *brewUninstall) (string, string, int) {
		script := uninstallScriptForApp(inputApp{}, &brewCask{Artifacts: []*brewArtifact{{Uninstall: []*brewUninstall{u}}}})
		stubs := `scutil() { [[ -z ` + shellSingleQuote(consoleUser) + ` ]] || echo "  Name : "` + shellSingleQuote(consoleUser) + `; }
cd() { :; }
sudo() { echo "sudo $*"; return "${TOOL_EXIT:-0}"; }
`
		cmd := exec.Command(bash, "-c", stubs+script)
		cmd.Env = append(os.Environ(), "TOOL_EXIT="+strconv.Itoa(toolExit))
		out, err := cmd.CombinedOutput()
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			return script, string(out), exitErr.ExitCode()
		}
		require.NoError(t, err, string(out))
		return script, string(out), 0
	}
	const tool = "/Applications//Foo Bar.app/Contents/Resources/bin/foo daemon stop"

	t.Run("runs as the console user", func(t *testing.T) {
		script, out, code := run(t, "alice", 0, directive(false, false))
		require.Zero(t, code, out)
		require.Contains(t, script, `APPDIR="/Applications/"`)
		require.NotContains(t, script, `-H '$APPDIR`)
		require.Contains(t, out, "sudo -u alice -H "+tool+"\n")
	})

	t.Run("skipped without a GUI user", func(t *testing.T) {
		for _, user := range []string{"", "root", "loginwindow"} {
			_, out, code := run(t, user, 0, directive(false, false))
			require.Zero(t, code, out)
			require.NotContains(t, out, "sudo")
			require.Contains(t, out, "Not logged into a non-root GUI; skipping $APPDIR/Foo Bar.app/Contents/Resources/bin/foo.\n")
		}
	})

	t.Run("sudo runs as root", func(t *testing.T) {
		_, out, code := run(t, "loginwindow", 0, directive(true, false))
		require.Zero(t, code, out)
		require.Contains(t, out, "sudo "+tool+"\n")
		require.NotContains(t, out, "-u ")
	})

	t.Run("must_succeed", func(t *testing.T) {
		_, out, code := run(t, "alice", 3, directive(false, true))
		require.Equal(t, 3, code, out)
		_, out, code = run(t, "alice", 3, directive(false, false))
		require.Zero(t, code, out)
	})
}

// TestUninstallScriptSkipsHomebrewPrefixScript drops script directives pointing
// into the Caskroom: that path only exists where Homebrew installed the app, so
// the command can't do anything on a Fleet-managed host.
func TestUninstallScriptSkipsHomebrewPrefixScript(t *testing.T) {
	cask := &brewCask{
		Artifacts: []*brewArtifact{
			{
				Uninstall: []*brewUninstall{
					{
						EarlyScript: optjson.StringOr[map[string]any]{
							IsOther: true,
							Other: map[string]any{
								"executable":   "/usr/sbin/installer",
								"args":         []any{"-pkg", "$HOMEBREW_PREFIX/Caskroom/foo/1.0/Remove Foo.pkg", "-target", "/"},
								"sudo":         true,
								"must_succeed": false,
							},
						},
					},
				},
			},
		},
	}

	script := uninstallScriptForApp(inputApp{}, cask)
	require.NotContains(t, script, "$HOMEBREW_PREFIX")
	require.NotContains(t, script, "/usr/sbin/installer")
}

// TestUninstallScriptRmdirResolvesHome guards against emitting a single-quoted
// "~" path to rmdir, where it never expands and the directory is always left
// behind.
func TestUninstallScriptRmdirResolvesHome(t *testing.T) {
	newCask := func(dirs ...string) *brewCask {
		return &brewCask{
			Artifacts: []*brewArtifact{
				{
					Zap: []*brewUninstall{
						{RmDir: optjson.StringOr[[]string]{IsOther: true, Other: dirs}},
					},
				},
			},
		}
	}

	script := uninstallScriptForApp(inputApp{}, newCask("~/Library/Application Support/Cycling '74", "/Library/Google"))
	require.Contains(t, script, `LOGGED_IN_USER=$(scutil <<< "show State:/Users/ConsoleUser" | awk '/Name :/ { print $3 }')`)
	require.Contains(t, script, `remove_empty_dir "$LOGGED_IN_USER" '~/Library/Application Support/Cycling '\''74'`)
	require.Contains(t, script, `remove_empty_dir "$LOGGED_IN_USER" '/Library/Google'`)
	require.NotContains(t, script, "rmdir '")

	// Casks trash a vendor folder's contents and rmdir the folder itself, often
	// from another entry or stanza, so every trash has to run first.
	script = uninstallScriptForApp(inputApp{}, &brewCask{
		Artifacts: []*brewArtifact{
			{
				Uninstall: []*brewUninstall{
					{RmDir: optjson.StringOr[[]string]{String: "~/Library/Application Support/Vendor"}},
				},
			},
			{
				Zap: []*brewUninstall{
					{
						Trash: optjson.StringOr[[]string]{String: "~/Library/Application Support/Vendor/App"},
						RmDir: optjson.StringOr[[]string]{String: "~/Library/Caches/Vendor"},
					},
					{Trash: optjson.StringOr[[]string]{String: "~/Library/Caches/Vendor/App"}},
				},
			},
		},
	})
	require.True(t, strings.HasSuffix(script, `
trash "$LOGGED_IN_USER" '~/Library/Application Support/Vendor/App'
trash "$LOGGED_IN_USER" '~/Library/Caches/Vendor/App'
remove_empty_dir "$LOGGED_IN_USER" '~/Library/Application Support/Vendor'
remove_empty_dir "$LOGGED_IN_USER" '~/Library/Caches/Vendor'
`), script)

	// Children go before their parents, so nested folders that end up empty are
	// all removed.
	script = uninstallScriptForApp(inputApp{}, newCask("~/Library/Caches/Mozilla", "~/Library/Caches/Mozilla/updates", "~/Library/Caches/Mozilla/updates/Applications", "/Library/Vendor"))
	require.True(t, strings.HasSuffix(script, `
remove_empty_dir "$LOGGED_IN_USER" '~/Library/Caches/Mozilla/updates/Applications'
remove_empty_dir "$LOGGED_IN_USER" '~/Library/Caches/Mozilla/updates'
remove_empty_dir "$LOGGED_IN_USER" '~/Library/Caches/Mozilla'
remove_empty_dir "$LOGGED_IN_USER" '/Library/Vendor'
`), script)

	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	run := func(t *testing.T, stubs string, dirs ...string) string {
		out, err := exec.Command(bash, "-c", stubs+uninstallScriptForApp(inputApp{}, newCask(dirs...))).CombinedOutput()
		require.NoError(t, err, string(out))
		return string(out)
	}

	t.Run("expands tilde to the console user's home", func(t *testing.T) {
		stubs := `scutil() { echo "  Name : alice"; }
rmdir() { echo "rmdir $*"; }
`
		out := run(t, stubs, "~/Zotero", "~/Library/Caches/Foo Bar", "~", "/Library/Google", "/tmp/~/x")
		require.Equal(t, "rmdir /Users/alice/Library/Caches/Foo Bar\nrmdir /tmp/~/x\nrmdir /Library/Google\nrmdir /Users/alice/Zotero\nrmdir /Users/alice\n", out)
	})

	t.Run("skips home paths without a console user", func(t *testing.T) {
		stubs := `scutil() { :; }
rmdir() { echo "rmdir $*"; }
`
		out := run(t, stubs, "~/Zotero", "/Library/Google")
		require.Equal(t, "rmdir /Library/Google\n", out)

		stubs = `scutil() { echo "  Name : loginwindow"; }
rmdir() { echo "rmdir $*"; }
`
		out = run(t, stubs, "~/Zotero", "/Library/Google")
		require.Equal(t, "rmdir /Library/Google\n", out)
	})

	t.Run("removes only empty directories, quietly", func(t *testing.T) {
		tmp := t.TempDir()
		empty := filepath.Join(tmp, "empty dir")
		full := filepath.Join(tmp, "full")
		require.NoError(t, os.Mkdir(empty, 0o755))
		require.NoError(t, os.Mkdir(full, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(full, "data"), []byte("keep"), 0o600))
		nested := filepath.Join(tmp, "nested")
		require.NoError(t, os.MkdirAll(filepath.Join(nested, "a", "b"), 0o755))

		stubs := `scutil() { echo "  Name : alice"; }
`
		out := run(t, stubs, nested, filepath.Join(nested, "a"), filepath.Join(nested, "a", "b"), empty, full, filepath.Join(tmp, "missing"))
		require.Empty(t, out)
		require.NoDirExists(t, empty)
		require.NoDirExists(t, nested)
		require.FileExists(t, filepath.Join(full, "data"))
	})
}

// TestUninstallScriptDeleteResolvesHome guards against emitting a single-quoted
// "~" path to rm, where it never expands and the file is always left behind.
func TestUninstallScriptDeleteResolvesHome(t *testing.T) {
	newCask := func(paths ...string) *brewCask {
		return &brewCask{
			Artifacts: []*brewArtifact{
				{
					Uninstall: []*brewUninstall{
						{Delete: optjson.StringOr[[]string]{IsOther: true, Other: paths}},
					},
				},
			},
		}
	}

	script := uninstallScriptForApp(inputApp{}, newCask(
		"~/Library/LaunchAgents/com.example.Foo.plist",
		"~/Library/Application Support/Cycling '74/Foo",
		"/Library/LaunchDaemons/com.example.Foo.plist",
	))
	require.Contains(t, script, `LOGGED_IN_USER=$(scutil <<< "show State:/Users/ConsoleUser" | awk '/Name :/ { print $3 }')`)
	require.Contains(t, script, `delete_user_path "$LOGGED_IN_USER" '~/Library/LaunchAgents/com.example.Foo.plist'`)
	require.Contains(t, script, `delete_user_path "$LOGGED_IN_USER" '~/Library/Application Support/Cycling '\''74/Foo'`)
	require.Contains(t, script, `rm -rf '/Library/LaunchDaemons/com.example.Foo.plist'`)
	require.NotContains(t, script, "rm -rf '~")

	// The home folder itself and paths that could leave it are never deleted.
	script = uninstallScriptForApp(inputApp{}, newCask("~", "~/", "~//", "~/../Shared", "~/Library/./..", "~other/Library/Foo"))
	require.NotContains(t, script, "delete_user_path")
	require.NotContains(t, script, "rm -rf")

	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}

	run := func(t *testing.T, stubs string, paths ...string) string {
		out, err := exec.Command(bash, "-c", stubs+uninstallScriptForApp(inputApp{}, newCask(paths...))).CombinedOutput()
		require.NoError(t, err, string(out))
		return string(out)
	}

	t.Run("deletes home paths as the console user", func(t *testing.T) {
		stubs := `scutil() { echo "  Name : alice"; }
sudo() { echo "$*"; }
rm() { echo "rm $*"; }
`
		out := run(t, stubs, "~/Library/LaunchAgents/com.example.Foo.plist", "~/Library/Application Support/Foo Bar", "/Library/Foo")
		require.Equal(t, "-u alice rm -rf /Users/alice/Library/LaunchAgents/com.example.Foo.plist\n-u alice rm -rf /Users/alice/Library/Application Support/Foo Bar\nrm -rf /Library/Foo\n", out)
	})

	t.Run("reports a failed delete without retrying as root", func(t *testing.T) {
		stubs := `scutil() { echo "  Name : alice"; }
sudo() { echo "$*"; [[ "$1" != "-u" ]]; }
`
		out := run(t, stubs, "~/Library/Foo")
		require.Equal(t, "-u alice rm -rf /Users/alice/Library/Foo\nFailed to remove /Users/alice/Library/Foo.\n", out)
	})

	t.Run("skips home paths without a GUI user", func(t *testing.T) {
		for _, scutil := range []string{`:`, `echo "  Name : root"`, `echo "  Name : loginwindow"`} {
			stubs := "scutil() { " + scutil + "; }\n" + `sudo() { echo "$*"; }
rm() { echo "rm $*"; }
`
			out := run(t, stubs, "~/Library/LaunchAgents/com.example.Foo.plist", "/Library/Foo")
			require.Equal(t, "rm -rf /Library/Foo\n", out, scutil)
		}
	})

	t.Run("helper only deletes below the home folder", func(t *testing.T) {
		stubs := `sudo() { echo "$*"; }
`
		cmd := stubs + deleteUserPathFunc + `
delete_user_path alice '~'
delete_user_path alice '~/'
delete_user_path alice '/Library/Foo'
delete_user_path alice '~/Foo'
`
		out, err := exec.Command(bash, "-c", cmd).CombinedOutput()
		require.NoError(t, err, string(out))
		require.Equal(t, "-u alice rm -rf /Users/alice/Foo\n", string(out))
	})
}

// varNameDerivation is the line both generated functions share.
const varNameDerivation = `  local var_name="APP_WAS_RUNNING_${bundle_id//[^[:alnum:]_]/_}"`

// varNameRoundTrip writes the flag via eval and reads it back, as the two
// generated functions do.
func varNameRoundTrip(t *testing.T, bundleID string) (name, wasRunning string) {
	t.Helper()

	script := `set -u
track() {
  local bundle_id="$1"
` + varNameDerivation + `
  eval "export $var_name=1"
}
read_back() {
  local bundle_id="$1"
` + varNameDerivation + `
  local was_running=
  eval "was_running=\$$var_name"
  printf '%s|%s' "$var_name" "$was_running"
}
track "$1"
read_back "$1"`

	out, err := exec.Command("bash", "-c", script, "bash", bundleID).CombinedOutput()
	require.NoError(t, err, "output: %s", out)

	name, wasRunning, ok := strings.Cut(string(out), "|")
	require.True(t, ok, "unexpected output: %q", out)
	return name, wasRunning
}

// "org.mozilla.pale moon" used to derive a name with a space in it, which split
// the eval so the read back came up empty and Pale Moon was never relaunched.
func TestQuitRelaunchVarNameSurvivesEval(t *testing.T) {
	for _, tc := range []struct {
		bundleID string
		want     string
	}{
		{"com.evernote.Evernote", "APP_WAS_RUNNING_com_evernote_Evernote"},
		{"Cisco-Systems.Spark", "APP_WAS_RUNNING_Cisco_Systems_Spark"},
		{"org.R-project.R", "APP_WAS_RUNNING_org_R_project_R"},
		{"org.mozilla.pale moon", "APP_WAS_RUNNING_org_mozilla_pale_moon"},
	} {
		t.Run(tc.bundleID, func(t *testing.T) {
			name, wasRunning := varNameRoundTrip(t, tc.bundleID)
			require.Equal(t, tc.want, name)
			require.Equal(t, "1", wasRunning)
		})
	}
}

// unique_identifier is repo-controlled, but the name still reaches a root eval.
func TestQuitRelaunchVarNameNeutralizesCommandSubstitution(t *testing.T) {
	pwned := filepath.Join(t.TempDir(), "pwned")

	name, wasRunning := varNameRoundTrip(t, "com.evil$(touch "+pwned+")")

	require.Regexp(t, `^APP_WAS_RUNNING_[A-Za-z0-9_]+$`, name, "derived name is not a bare shell identifier")
	require.Equal(t, "1", wasRunning)
	require.NoFileExists(t, pwned, "command substitution in the bundle ID was executed")
}

// If the two derivations drift, relaunch silently stops working.
func TestQuitAndRelaunchDeriveVarNameIdentically(t *testing.T) {
	require.Contains(t, quitAndTrackApplicationFunc, varNameDerivation)
	require.Contains(t, relaunchApplicationFunc, varNameDerivation)
	require.NotContains(t, quitAndTrackApplicationFunc, `tr '.-' '__'`)
	require.NotContains(t, relaunchApplicationFunc, `tr '.-' '__'`)
}

// Custom install scripts carry their own copy of these functions.
func TestCustomInstallScriptsDoNotUseOldVarNameDerivation(t *testing.T) {
	scripts, err := filepath.Glob("../../inputs/homebrew/scripts/*.sh")
	require.NoError(t, err)
	require.NotEmpty(t, scripts)

	for _, path := range scripts {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NotContains(t, string(b), `tr '.-' '__'`, "%s derives APP_WAS_RUNNING_ the old way", filepath.Base(path))
	}
}

func TestChatGPTInstallOwnership(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	b, err := os.ReadFile("../../inputs/homebrew/scripts/chatgpt-install.sh")
	require.NoError(t, err)
	i := strings.Index(string(b), "is_app_owner() {")
	require.Positive(t, i)
	script := string(b)[i:]

	for _, tt := range []struct {
		name, owner, console, last, want string
		copyFails, chownFails            bool
	}{
		{name: "preserve existing owner", owner: "alice", console: "bob", want: "alice"},
		{name: "root owned install", owner: "root", console: "alice", want: "alice"},
		{name: "fresh install", console: "alice", want: "alice"},
		{name: "logged out", owner: "root", console: "root", last: "alice", want: "alice"},
		{name: "invalid owner", owner: "deleted", console: "bob", want: "bob"},
		{name: "setup assistant", console: "_mbsetupuser", last: "alice", want: "alice"},
		{name: "no user", console: "loginwindow"},
		{name: "invalid last user", console: "root", last: "deleted"},
		{name: "chown failure", console: "alice", want: "alice", chownFails: true},
		{name: "copy failure", owner: "alice", console: "alice", copyFails: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			appDir := filepath.Join(dir, "Applications")
			sourceDir := filepath.Join(dir, "installer")
			require.NoError(t, os.MkdirAll(appDir, 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(sourceDir, "ChatGPT.app"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "ChatGPT.app", "version"), []byte("new"), 0o644))
			if tt.owner != "" {
				require.NoError(t, os.MkdirAll(filepath.Join(appDir, "ChatGPT.app"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(appDir, "ChatGPT.app", "version"), []byte("old"), 0o644))
			}
			stubs := `
ditto() { :; }
stat() { if [[ "$3" == /dev/console ]]; then echo "$CONSOLE"; else echo "$OWNER"; fi; }
defaults() { [[ "$3" == lastUserName ]] && echo "$LAST"; }
id() { [[ "$2" == alice || "$2" == bob ]]; }
quit_and_track_application() { :; }
relaunch_application() { echo relaunched; }
sudo() { echo "sudo $*"; }
chown() { printf 'ownership chown %s\n' "$*"; [[ "$CHOWN_FAILS" != true ]]; }
cp() {
  if [[ "$COPY_FAILS" == true ]]; then
    mkdir -p "${3%/}/ChatGPT.app" && printf new > "${3%/}/ChatGPT.app/version"
    return 1
  fi
  command cp "$@"
}
`
			cmd := exec.Command(bash, "-c", stubs+script)
			cmd.Env = append(os.Environ(), "APPDIR="+appDir+"/", "TMPDIR="+sourceDir,
				"OWNER="+tt.owner, "CONSOLE="+tt.console, "LAST="+tt.last,
				"COPY_FAILS="+strconv.FormatBool(tt.copyFails), "CHOWN_FAILS="+strconv.FormatBool(tt.chownFails))
			out, err := cmd.CombinedOutput()
			if tt.copyFails {
				require.Error(t, err, string(out))
				require.NotContains(t, string(out), "ownership ")
				require.NotContains(t, string(out), "relaunched")
			} else {
				require.NoError(t, err, string(out))
				require.Contains(t, string(out), "relaunched")
			}
			if tt.want != "" {
				require.Contains(t, string(out), "ownership chown -R "+tt.want+":staff "+appDir+"//ChatGPT.app")
			} else {
				require.NotContains(t, string(out), "ownership ")
			}
			if tt.chownFails {
				require.Contains(t, string(out), "Failed to assign ownership")
			} else if tt.want == "" && !tt.copyFails {
				require.Contains(t, string(out), "stays owned by root")
			}
			version, err := os.ReadFile(filepath.Join(appDir, "ChatGPT.app", "version"))
			require.NoError(t, err)
			if tt.copyFails {
				require.Equal(t, "old", string(version))
			} else {
				require.Equal(t, "new", string(version))
			}
		})
	}
}

// TestOfficeUninstallScriptsKeepSharedLicensingHelper checks that uninstalling
// one Office app leaves the licensing helper that the other Office apps share,
// and that uninstalling the last one removes it, binary included.
func TestOfficeUninstallScriptsKeepSharedLicensingHelper(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not found")
	}
	apps := map[string]string{
		"microsoft-excel-uninstall.sh":      "Microsoft Excel",
		"microsoft-outlook-uninstall.sh":    "Microsoft Outlook",
		"microsoft-powerpoint-uninstall.sh": "Microsoft PowerPoint",
		"microsoft_word_uninstall.sh":       "Microsoft Word",
	}
	fn := regexp.MustCompile(`(?s)\nremove_office_licensing_helper\(\) \{\n.*?\n\}\n`)
	licensing := regexp.MustCompile(`licensingV[23]\.helper|com\.microsoft\.pkg\.licensing`)
	var helper string
	for name, app := range apps {
		b, err := os.ReadFile(filepath.Join("../../inputs/homebrew/scripts", name))
		require.NoError(t, err)
		script := string(b)
		f := fn.FindString(script)
		require.NotEmpty(t, f, name)
		if helper == "" {
			helper = f
		}
		require.Equal(t, helper, f, "%s has a different copy of remove_office_licensing_helper", name)
		rest := strings.Replace(script, f, "", 1)
		require.NotRegexp(t, licensing, rest, "%s removes the licensing helper outside remove_office_licensing_helper", name)
		appRemoved := strings.Index(rest, "\nforget_pkg 'com.microsoft.package."+strings.ReplaceAll(app, " ", "_")+".app'\n")
		require.Positive(t, appRemoved, name)
		require.Greater(t, strings.Index(rest, "\nremove_office_licensing_helper\n"), appRemoved, "%s checks for other Office apps before removing its own", name)
	}

	const v3 = "com.microsoft.office.licensingV3.helper"
	run := func(t *testing.T, installed ...string) (out string, helperLeft bool) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		for _, app := range installed {
			require.NoError(t, os.MkdirAll(filepath.Join(root, "Applications", app+".app"), 0o755))
		}
		helperPath := filepath.Join(root, "Library/PrivilegedHelperTools", v3)
		require.NoError(t, os.MkdirAll(filepath.Dir(helperPath), 0o755))
		require.NoError(t, os.WriteFile(helperPath, nil, 0o600))

		body := strings.ReplaceAll(helper, `"/Applications/`, `"`+root+`/Applications/`)
		body = strings.ReplaceAll(body, `"/Library/PrivilegedHelperTools/`, `"`+root+`/Library/PrivilegedHelperTools/`)
		script := `remove_launchctl_service() { echo "remove_launchctl_service $1"; }
remove_pkg_files() { echo "remove_pkg_files $1"; }
forget_pkg() { echo "forget_pkg $1"; }
` + removeSystemPathFunc + "\n" + body + "remove_office_licensing_helper\n"
		b, err := exec.Command("bash", "-c", script).CombinedOutput()
		require.NoError(t, err, string(b))
		_, err = os.Stat(helperPath)
		return string(b), err == nil
	}

	t.Run("another Office app installed", func(t *testing.T) {
		out, left := run(t, "Microsoft Word")
		require.True(t, left)
		require.Contains(t, out, "Microsoft Word is still installed")
		require.NotContains(t, out, "remove_launchctl_service")
		require.NotContains(t, out, "forget_pkg")
	})
	t.Run("OneNote installed", func(t *testing.T) {
		_, left := run(t, "Microsoft OneNote")
		require.True(t, left)
	})
	t.Run("last Office app", func(t *testing.T) {
		out, left := run(t)
		require.False(t, left)
		for _, want := range []string{
			"remove_launchctl_service com.microsoft.office.licensingV2.helper",
			"remove_launchctl_service " + v3,
			"forget_pkg com.microsoft.pkg.licensing\n",
			"forget_pkg com.microsoft.pkg.licensing.v3\n",
		} {
			require.Contains(t, out, want)
		}
	})
}

// TestTeleportSuiteUninstallRemovesReceipts checks that the cask's
// "(.*).com.gravitational.teleport.*" IDs match the team-ID-prefixed receipts,
// and that receipts with similar IDs are left alone.
func TestTeleportSuiteUninstallRemovesReceipts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires bash")
	}
	b, err := os.ReadFile("../../inputs/homebrew/scripts/teleport-suite-uninstall.sh")
	require.NoError(t, err)
	helpers, _, ok := strings.Cut(string(b), "\nremove_system_path() {")
	require.True(t, ok)
	_, helpers, ok = strings.Cut(helpers, "# functions\n")
	require.True(t, ok)
	calls := regexp.MustCompile(`(?m)^(?:(?:remove_pkg_files|forget_pkg) '.*'|rm -rf '/Applications/.*')$`).FindAllString(string(b), -1)
	require.Len(t, calls, 6)

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	const (
		tctl = "QH8AA5B8UP.com.gravitational.teleport.tctl"
		tsh  = "QH8AA5B8UP.com.gravitational.teleport.tsh"
		bins = "com.gravitational.teleport"
		// Unrelated IDs that a prefix match or an unescaped dot would catch.
		longer = "QH8AA5B8UP.com.gravitational.teleport.tshd"
		dashed = "com-gravitational-teleport"
	)
	for id, file := range map[string]string{
		tctl:   "tctl.app/Contents/MacOS/tctl",
		tsh:    "tsh.app/Contents/MacOS/tsh",
		bins:   "teleport",
		longer: "tshd.app/Contents/MacOS/tshd",
		dashed: "dashed.app/Contents/MacOS/dashed",
	} {
		path := filepath.Join(root, "Applications", file)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, nil, 0o600))
		receipt := filepath.Join(root, "receipts", id)
		require.NoError(t, os.MkdirAll(filepath.Dir(receipt), 0o755))
		require.NoError(t, os.WriteFile(receipt, []byte(file+"\n"), 0o600))
	}

	// A symlinked bundle is removed without touching what it points to.
	linked := filepath.Join(root, "linked.app")
	require.NoError(t, os.Rename(filepath.Join(root, "Applications/tsh.app"), linked))
	require.NoError(t, os.Symlink(linked, filepath.Join(root, "Applications/tsh.app")))

	// Like the real pkgutil, the stub matches --pkgs=REGEXP against whole IDs
	// and fails for a receipt that doesn't exist.
	const stub = `pkgutil() {
  local id="${!#}"
  case "$1" in
    --pkgs) ls "$ROOT/receipts"; return ;;
    --pkgs=*) ls "$ROOT/receipts" | grep -Ex -- "${1#--pkgs=}"; return ;;
  esac
  [[ -f "$ROOT/receipts/$id" ]] || { echo "No receipt for '$id' found at '/'."; return 1; }
  case "$1" in
    --forget) rm "$ROOT/receipts/$id" ;;
    --pkg-info-plist) printf '<key>install-location</key>\n<string>Applications</string>\n<key>volume</key>\n<string>%s</string>\n' "$ROOT" ;;
    --only-files) cat "$ROOT/receipts/$id" ;;
    --only-dirs) grep -o '^[^/]*\.app' "$ROOT/receipts/$id" ;;
  esac
}
`
	run := strings.ReplaceAll(strings.Join(calls, "\n"), "'/Applications/", "'"+root+"/Applications/")
	cmd := exec.Command("bash", "-c", stub+helpers+"\n"+run)
	cmd.Env = append(os.Environ(), "ROOT="+root)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	require.NotContains(t, string(out), "No receipt for")

	names := func(dir string) (names []string) {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		require.NoError(t, err)
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	require.ElementsMatch(t, []string{longer, dashed}, names("receipts"), string(out))
	require.ElementsMatch(t, []string{"dashed.app", "tshd.app"}, names("Applications"), string(out))
	require.FileExists(t, filepath.Join(linked, "Contents/MacOS/tsh"), string(out))
}

func TestBrewSignalsUnmarshal(t *testing.T) {
	for name, tc := range map[string]struct {
		in   string
		want brewSignals
	}{
		"single pair": {`{"signal": ["TERM", "com.example.Foo"]}`, brewSignals{{"TERM", "com.example.Foo"}}},
		"array of pairs": {
			`{"signal": [["TERM", "com.example.Foo"], ["KILL", "com.example.Bar"]]}`,
			brewSignals{{"TERM", "com.example.Foo"}, {"KILL", "com.example.Bar"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var u brewUninstall
			require.NoError(t, json.Unmarshal([]byte(tc.in), &u))
			require.Equal(t, tc.want, u.Signal)
		})
	}

	script := uninstallScriptForApp(inputApp{UniqueIdentifier: "com.example.Foo"}, &brewCask{Artifacts: []*brewArtifact{
		{Uninstall: []*brewUninstall{{Signal: brewSignals{{"TERM", "com.example.Helper"}, {"KILL", "com.example.Foo"}}}}},
		{App: []optjson.StringOr[*brewAppTarget]{{String: "Foo.app"}}},
	}})
	require.Contains(t, script, `send_signal 'TERM' 'com.example.Helper' "$LOGGED_IN_USER"`)
	require.Contains(t, script, `send_signal 'KILL' 'com.example.Foo' "$LOGGED_IN_USER"`)
	require.True(t, uninstallSignalsApp(&brewCask{Artifacts: []*brewArtifact{
		{Uninstall: []*brewUninstall{{Signal: brewSignals{{"TERM", "com.example.Helper"}, {"KILL", "com.example.Foo"}}}}},
	}}, "com.example.Foo"))
}
