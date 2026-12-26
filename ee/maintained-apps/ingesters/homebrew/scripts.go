package homebrew

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/micromdm/plist"
)

func installScriptForApp(app inputApp, cask *brewCask) (string, error) {
	sb := newScriptBuilder()

	sb.AddVariable("TMPDIR", `$(dirname "$(realpath "$INSTALLER_PATH")")`)
	// A command-line tool's pkg installs no app to copy, quit or relaunch.
	cli := app.isCLI()
	if !cli {
		sb.AddVariable("APPDIR", `"/Applications/"`)
	}

	sb.Extract(app.InstallerFormat)

	// Add quit/relaunch functions if we have App or Pkg artifacts
	var needsQuitRelaunch bool
	for _, artifact := range cask.Artifacts {
		if !cli && (len(artifact.App) > 0 || len(artifact.Pkg) > 0) {
			needsQuitRelaunch = true
			break
		}
	}

	if needsQuitRelaunch {
		sb.AddFunction("app_process_running", appProcessRunningFunc)
		sb.AddFunction("force_quit_application", forceQuitApplicationFunc)
		sb.AddFunction("quit_and_track_application", quitAndTrackApplicationFunc)
		sb.AddFunction("relaunch_application", relaunchApplicationFunc)
	}

	// A cask can install apps from more than one artifact, and the relaunch only
	// knows which bundle carries app.UniqueIdentifier when there is exactly one.
	// Count across every artifact, not just the one being written.
	totalApps := 0
	for _, artifact := range cask.Artifacts {
		for _, appItem := range artifact.App {
			if appItem.String != "" {
				totalApps++
			}
		}
	}

	for _, artifact := range cask.Artifacts {
		switch {
		case len(artifact.App) > 0:
			sb.Write("# copy to the applications folder")
			// The app is installed under the bundle's basename, so a nested
			// artifact path is not where the app ends up.
			var appBases []string
			for _, appItem := range artifact.App {
				// Only process string values (skip objects with target, those are handled by custom scripts)
				if appItem.String == "" {
					continue
				}
				// appPath is cask-controlled and interpolated inside double-quoted
				// strings alongside "$APPDIR"/"$TMPDIR"; escape it so a payload like
				// $(...) can't reach the root-privileged mv/cp/rm below.
				appPath := shellDoubleQuoteEscape(appItem.String)
				appBase := shellDoubleQuoteEscape(path.Base(appItem.String))
				appBases = append(appBases, appBase)
				// Copy beside the installed app, then swap the two with renames. The
				// Dock unpins an app that's missing for more than a few seconds, and
				// large bundles take longer than that to copy. Copying rather than
				// renaming the extracted bundle into place keeps root's cp -R
				// ownership and umask instead of whatever the extraction left.
				// A leftover staging dir that can't be removed would make cp -R
				// nest the new bundle inside it, so stop there.
				// It's staged under its final name inside a folder, so the swap can
				// rename it into $APPDIR instead of onto the app's path.
				sb.Writef(`rm -rf "$APPDIR/.%[2]s.fleet-new" || exit 1
if ! mkdir "$APPDIR/.%[2]s.fleet-new" || ! cp -R "$TMPDIR/%[1]s" "$APPDIR/.%[2]s.fleet-new/%[2]s"; then
	rm -rf "$APPDIR/.%[2]s.fleet-new"
	exit 1
fi`, appPath, appBase)
			}
			staged := make([]string, 0, len(appBases))
			for _, appBase := range appBases {
				staged = append(staged, `"$APPDIR/.`+appBase+`.fleet-new"`)
			}
			removeStaged := "rm -rf " + strings.Join(staged, " ")
			// Quit only once the copy is done, so the old app can't be reopened
			// during a long copy, and track state for relaunch. Stop if it won't
			// quit: fleetd deletes $TMPDIR after the install, which would take the
			// moved-aside bundle the app is still running from.
			if len(appBases) > 0 {
				sb.Writef("quit_and_track_application '%s' || { %s; exit 1; }", app.UniqueIdentifier, removeStaged)
			} else {
				sb.Writef("quit_and_track_application '%s' || exit 1", app.UniqueIdentifier)
			}
			// An updater that runs when the app quits (ShipIt, Sparkle) can put the
			// app back before the swap. mv onto an existing bundle nests the copy
			// inside it and exits 0; renaming into $APPDIR fails instead, and the
			// app that's there is left in place.
			for _, appBase := range appBases {
				sb.Writef(`if [ -d "$APPDIR/%[1]s" ] && ! mv "$APPDIR/%[1]s" "$TMPDIR/%[1]s.bkp"; then
	%[2]s
	exit 1
fi
if ! mv "$APPDIR/.%[1]s.fleet-new/%[1]s" "$APPDIR"; then
	%[2]s
	if [ -e "$APPDIR/%[1]s" ]; then
		echo "%[1]s was put back while it was being replaced, likely by its own updater. Leaving it in place."
	elif [ -d "$TMPDIR/%[1]s.bkp" ]; then
		mv "$TMPDIR/%[1]s.bkp" "$APPDIR/%[1]s"
	fi
	exit 1
fi
rmdir "$APPDIR/.%[1]s.fleet-new"`, appBase, removeStaged)
			}
			// Relaunch the app if it was running before installation. Open it by
			// path when the cask installs a single app; with several, which one has
			// the bundle ID isn't known, so open it by bundle ID.
			if totalApps == 1 && len(appBases) == 1 {
				sb.Writef(`relaunch_application '%s' "$APPDIR/%s"`, app.UniqueIdentifier, appBases[0])
			} else {
				sb.Writef("relaunch_application '%s'", app.UniqueIdentifier)
			}

		case len(artifact.Pkg) > 0:
			sb.Write("# install pkg files")
			// Quit the app before installing if it's running, and track state for relaunch
			if !cli {
				sb.Writef("quit_and_track_application '%s' || exit 1", app.UniqueIdentifier)
			}
			switch len(artifact.Pkg) {
			case 1:
				if err := sb.InstallPkg(artifact.Pkg[0].String); err != nil {
					return "", fmt.Errorf("building statement to install pkg: %w", err)
				}
			case 2:
				if err := sb.InstallPkg(artifact.Pkg[0].String, artifact.Pkg[1].Other.Choices); err != nil {
					return "", fmt.Errorf("building statement to install pkg with choices: %w", err)
				}
			default:
				return "", fmt.Errorf("application %s has unknown directive format for pkg", app.Token)
			}
			// Relaunch the app if it was running before installation
			if !cli {
				sb.Writef("relaunch_application '%s'", app.UniqueIdentifier)
			}

		case len(artifact.Binary) > 0:
			if len(artifact.Binary) == 2 {
				source := artifact.Binary[0].String
				target := artifact.Binary[1].Other.Target

				if binaryTargetOnHost(target) &&
					!strings.Contains(source, "$HOMEBREW_PREFIX") {
					sb.Symlink(source, target)
				}
			}
		}
	}

	return sb.String(), nil
}

func uninstallScriptForApp(app inputApp, cask *brewCask) string {
	sb := newScriptBuilder()
	// A command-line tool has no app bundle to quit.
	bundleID := app.UniqueIdentifier
	if app.isCLI() {
		bundleID = ""
	}
	if len(app.Binaries) > 0 {
		// The install script installed the executables as a package named by the
		// unique identifier. Remove it the way a cask's own pkgutil directive would.
		withPkg := *cask
		withPkg.Artifacts = append([]*brewArtifact{{Uninstall: []*brewUninstall{{
			PkgUtil: optjson.StringOr[[]string]{String: app.UniqueIdentifier},
		}}}}, cask.Artifacts...)
		cask = &withPkg
	}
	// Most casks don't name the app in uninstall quit, so quit it at the stanza's
	// quit step, or else before the app artifact, which brew lists after it.
	appQuit := uninstallQuitsApp(cask, bundleID)
	appSignaled := uninstallSignalsApp(cask, bundleID)
	appStopped := bundleID == "" || appQuit || appSignaled

	// The input's pre/post-uninstall scripts wrap the cask's uninstall stanzas,
	// once around all of them. A cask without one still gets them, around the
	// whole removal.
	isUninstall := func(a *brewArtifact) bool { return len(a.Uninstall) > 0 }
	firstUninstall := slices.IndexFunc(cask.Artifacts, isUninstall)
	lastUninstall := firstUninstall
	for i, a := range cask.Artifacts {
		if isUninstall(a) {
			lastUninstall = i
		}
	}
	hasUninstallStanza := firstUninstall >= 0
	if !hasUninstallStanza && len(cask.PreUninstallScripts) > 0 {
		sb.Write(strings.Join(cask.PreUninstallScripts, "\n"))
	}

	var rmDirs []string
	for i, artifact := range cask.Artifacts {
		switch {
		case len(artifact.App) > 0:
			sb.AddVariable("APPDIR", `"/Applications/"`)
			// Collect app paths to remove, prioritizing target names (what actually gets installed)
			var appPathsToRemove []string
			var hasTarget bool
			for _, appItem := range artifact.App {
				if appItem.Other != nil {
					appPathsToRemove = append(appPathsToRemove, appItem.Other.Target)
					hasTarget = true
				}
			}
			// Only use string values if no target was found (target takes precedence)
			if !hasTarget {
				for _, appItem := range artifact.App {
					if appItem.String != "" {
						appPathsToRemove = append(appPathsToRemove, appItem.String)
					}
				}
			}
			quitAppBeforeRemoval(sb, bundleID, &appStopped)
			// Remove all collected app paths. appPath is cask-controlled and lands
			// inside a double-quoted `rm -rf` argument, so escape it to stop
			// $(...)/backtick command substitution. The later steps usually exit 0,
			// so a bundle that couldn't be removed would otherwise be reported as
			// uninstalled; a bundle that's already gone is still a success.
			for _, appPath := range appPathsToRemove {
				sb.Writef(`rm -rf "$APPDIR/%s" || exit 1`, shellDoubleQuoteEscape(appPath))
			}
		case len(artifact.Binary) > 0:
			if len(artifact.Binary) == 2 {
				target := artifact.Binary[1].Other.Target
				if binaryTargetOnHost(target) {
					sb.RemoveFile(caskShellWord(target))
				}
			}
		case len(artifact.Uninstall) > 0:
			sortUninstall(artifact.Uninstall)
			if i == firstUninstall && len(cask.PreUninstallScripts) > 0 {
				sb.Write(strings.Join(cask.PreUninstallScripts, "\n"))
			}
			for _, u := range artifact.Uninstall {
				processUninstallArtifact(u, sb, bundleID, &appStopped, appSignaled)
				rmDirs = append(rmDirs, stanzaNames(u.RmDir)...)
			}
			if i == lastUninstall && len(cask.PostUninstallScripts) > 0 {
				sb.Write(strings.Join(cask.PostUninstallScripts, "\n"))
			}
		case len(artifact.Zap) > 0 && !app.isCLI():
			sortUninstall(artifact.Zap)
			for _, z := range artifact.Zap {
				processUninstallArtifact(z, sb, bundleID, nil, appSignaled)
				rmDirs = append(rmDirs, stanzaNames(z.RmDir)...)
			}
		}
	}
	if !hasUninstallStanza && len(cask.PostUninstallScripts) > 0 {
		sb.Write(strings.Join(cask.PostUninstallScripts, "\n"))
	}
	removeEmptyDirs(sb, rmDirs)

	if len(app.Binaries) > 0 {
		// The receipt is what Fleet detects, so the tool is uninstalled once it's gone.
		sb.Writef(`if pkgutil --pkg-info %[1]s > /dev/null 2>&1; then
	echo %[1]s" is still installed."
	exit 1
fi`, shellSingleQuote(app.UniqueIdentifier))
	}

	return sb.String()
}

// removeEmptyDirs writes the cask rmdir directives. brew defers rmdir until
// everything else, including every stanza's trash, has run, so a folder emptied
// along the way can be removed. Deeper paths go first so that a listed parent is
// tried after its listed children.
func removeEmptyDirs(sb *scriptBuilder, dirs []string) {
	if len(dirs) == 0 {
		return
	}
	sb.AddVariable("LOGGED_IN_USER", loggedInUserVar)
	sb.AddFunction("remove_empty_dir", removeEmptyDirFunc)
	slices.SortStableFunc(dirs, func(a, b string) int {
		return strings.Count(path.Clean(b), "/") - strings.Count(path.Clean(a), "/")
	})
	for _, dir := range dirs {
		sb.Writef(`remove_empty_dir "$LOGGED_IN_USER" %s`, shellSingleQuote(dir))
	}
}

// priority of uninstall directives is defined by homebrew here:
// https://github.com/Homebrew/brew/blob/e1ff668957dd8a66304c0290dfa66083e6c7444e/Library/Homebrew/cask/artifact/abstract_uninstall.rb#L18-L30
const (
	PriorityEarlyScript = iota
	PriorityLaunchctl
	PriorityQuit
	PrioritySignal
	PriorityLoginItem
	PriorityKext
	PriorityScript
	PriorityPkgutil
	PriorityDelete
	PriorityTrash
	PriorityRmdir
)

// uninstallArtifactOrder returns an integer representing the priority of the
// artifact based on the uninstall directives it contains. Lower number means
// higher priority
func uninstallArtifactOrder(artifact *brewUninstall) int {
	switch {
	case len(artifact.EarlyScript.String)+len(artifact.EarlyScript.Other) > 0:
		return PriorityEarlyScript
	case len(artifact.LaunchCtl.String)+len(artifact.LaunchCtl.Other) > 0:
		return PriorityLaunchctl
	case len(artifact.Quit.String)+len(artifact.Quit.Other) > 0:
		return PriorityQuit
	case len(artifact.Signal) > 0:
		return PrioritySignal
	case len(artifact.LoginItem.String)+len(artifact.LoginItem.Other) > 0:
		return PriorityLoginItem
	case len(artifact.Kext.String)+len(artifact.Kext.Other) > 0:
		return PriorityKext
	case len(artifact.Script.String)+len(artifact.Script.Other) > 0:
		return PriorityScript
	case len(artifact.PkgUtil.String)+len(artifact.PkgUtil.Other) > 0:
		return PriorityPkgutil
	case len(artifact.Delete.String)+len(artifact.Delete.Other) > 0:
		return PriorityDelete
	case len(artifact.Trash.String)+len(artifact.Trash.Other) > 0:
		return PriorityTrash
	case len(artifact.RmDir.String)+len(artifact.RmDir.Other) > 0:
		return PriorityRmdir
	default:
		return 999
	}
}

func sortUninstall(artifacts []*brewUninstall) {
	slices.SortFunc(artifacts, func(a, b *brewUninstall) int {
		return uninstallArtifactOrder(a) - uninstallArtifactOrder(b)
	})
}

// shellSingleQuote wraps s in single quotes for safe use as a single shell
// token, escaping any embedded single quote by closing the quote, emitting an
// escaped quote, and reopening (the standard POSIX idiom). Cask-supplied paths
// can contain apostrophes (e.g. "Cycling '74"), which would otherwise
// prematurely close the quote and produce a syntax error.
func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// dqEscaper backslash-escapes the only four characters that keep a special
// meaning inside a double-quoted shell string: backslash, dollar, backtick, and
// double quote. strings.Replacer makes a single pass and never rescans the
// replacement text it inserts, so the escapes it introduces are not themselves
// re-escaped (regardless of pair order).
var dqEscaper = strings.NewReplacer(
	`\`, `\\`,
	`$`, `\$`,
	"`", "\\`",
	`"`, `\"`,
)

// shellDoubleQuoteEscape escapes s for safe interpolation inside an existing
// double-quoted shell string. Cask metadata is attacker-influenced (it flows
// verbatim from formulae.brew.sh into root-privileged generated scripts), so a
// value like `$(...)` or a backtick must not be treated as command
// substitution. Unlike shellSingleQuote this preserves a surrounding "$VAR"
// (e.g. "$APPDIR"/"$TMPDIR") that legitimately needs to expand, and it leaves
// values without shell metacharacters — the common case — byte-for-byte
// unchanged, so the generated scripts (and their downstream comparisons in the
// auto-update path) don't churn.
func shellDoubleQuoteEscape(s string) string {
	return dqEscaper.Replace(s)
}

// escapeCaskPath escapes a cask-supplied path for use inside a double-quoted
// shell string while preserving a leading "$APPDIR" — the one cask variable the
// generated scripts define and legitimately expand at runtime (every real
// binary-artifact source is "$APPDIR/Foo.app/..."). Everything after the prefix
// is data and gets escaped; paths without metacharacters come back unchanged.
func escapeCaskPath(s string) string {
	if s == "$APPDIR" {
		return s
	}
	if rest, ok := strings.CutPrefix(s, "$APPDIR/"); ok {
		return "$APPDIR/" + shellDoubleQuoteEscape(rest)
	}
	return shellDoubleQuoteEscape(s)
}

// caskShellWord quotes a cask-supplied path or argument as one shell word.
// Single quotes would stop a leading $APPDIR from expanding, so those paths are
// double-quoted with everything after the prefix escaped.
func caskShellWord(s string) string {
	if strings.HasPrefix(s, "$APPDIR/") {
		return `"` + escapeCaskPath(s) + `"`
	}
	return shellSingleQuote(s)
}

// binaryTargetOnHost reports whether a cask binary target is a path the
// generated scripts can manage. brew resolves a bare name (no leading "/") to
// $HOMEBREW_PREFIX/bin, and $HOMEBREW_PREFIX paths only exist where Homebrew is
// installed; written as-is, either would land in fleetd's working directory.
func binaryTargetOnHost(target string) bool {
	if strings.Contains(target, "$HOMEBREW_PREFIX") {
		return false
	}
	return strings.HasPrefix(target, "/") || strings.HasPrefix(target, "$APPDIR/")
}

var inertBareword = regexp.MustCompile(`^[A-Za-z0-9_./+][A-Za-z0-9_./+-]*$`)

// inertShellWord reports whether s is safe to emit as a single unquoted shell
// word: an optional "$APPDIR" prefix followed only by filename-safe bytes, with
// no leading dash that a command would parse as an option. Inert values keep
// the generator's historical unquoted form: the auto-update job treats any byte
// difference between a stored script and the manifest script as an admin
// customization and pins the stored script (which names the old installer
// file), so format churn would break auto-updates for every affected app.
func inertShellWord(s string) bool {
	if s == "$APPDIR" {
		return true
	}
	if rest, ok := strings.CutPrefix(s, "$APPDIR/"); ok {
		return inertBareword.MatchString(rest)
	}
	return inertBareword.MatchString(s)
}

// heredocInert reports whether s is pure data in an unquoted << EOF heredoc
// body: nothing the shell expands there ($, backtick, backslash) and no line
// equal to the delimiter, which would terminate the heredoc early and run the
// remainder as commands.
func heredocInert(s string) bool {
	if strings.ContainsAny(s, "$`\\") {
		return false
	}
	return !slices.Contains(strings.Split(s, "\n"), "EOF")
}

// processScript writes a cask "script"/"early_script" uninstall directive. Both
// take the same shape, so they share this; the caller decides the order.
func processScript(script optjson.StringOr[map[string]any], sb *scriptBuilder, addUserVar func()) {
	if script.IsOther {
		// for supported FMAs, this is a map with "executable" as the script path,
		// optional "args" array, optional "sudo" boolean, and optional "must_succeed" boolean
		executable, ok := script.Other["executable"].(string)
		if !ok {
			panic("executable not found or not a string in script")
		}

		inAppBundle := strings.HasPrefix(executable, "$APPDIR/")
		if inAppBundle {
			sb.AddVariable("APPDIR", `"/Applications/"`)
		}
		var cmdParts []string
		cmdParts = append(cmdParts, caskShellWord(executable))

		// Handle args if present
		if argsVal, hasArgs := script.Other["args"]; hasArgs {
			args, ok := argsVal.([]interface{})
			if !ok {
				panic("args must be an array in script")
			}
			for _, arg := range args {
				argStr, ok := arg.(string)
				if !ok {
					panic("all args must be strings")
				}
				cmdParts = append(cmdParts, caskShellWord(argStr))
			}
		}

		// Paths under the Caskroom only exist where Homebrew installed the app, so
		// the directive can't do anything on a Fleet-managed host (same reason the
		// binary artifact skips them).
		if strings.Contains(executable, "$HOMEBREW_PREFIX") ||
			slices.ContainsFunc(cmdParts, func(p string) bool { return strings.Contains(p, "$HOMEBREW_PREFIX") }) {
			return
		}

		addUserVar()
		if slices.ContainsFunc(cmdParts, func(p string) bool { return strings.HasPrefix(p, `"$APPDIR/`) }) {
			sb.AddVariable("APPDIR", `"/Applications/"`)
		}

		cmd := strings.Join(cmdParts, " ")

		// Handle must_succeed - if false, we can ignore errors
		mustSucceed := true
		if mustSucceedVal, hasMustSucceed := script.Other["must_succeed"]; hasMustSucceed {
			if ms, ok := mustSucceedVal.(bool); ok {
				mustSucceed = ms
			}
		}

		// Handle sudo - check if sudo is required (defaults to false if not specified)
		needsSudo := false
		if sudoVal, hasSudo := script.Other["sudo"]; hasSudo {
			if sudo, ok := sudoVal.(bool); ok && sudo {
				needsSudo = true
			}
		}

		// fleetd runs the script as root, so this runs as root with or without
		// sudo and doesn't depend on anyone being logged in. sudo stays because
		// this is the vendor's own tool, which Homebrew runs under sudo and may
		// read sudo's environment (SUDO_USER and friends).
		if needsSudo {
			cmd = "sudo " + cmd
		}
		var orTrue string
		if !mustSucceed {
			orTrue = " || true"
		}
		// Homebrew runs a script without sudo as the user, and an app's own CLI
		// acts on that user's state (e.g. a daemon under their home), so run it as
		// the console user with their HOME rather than as root.
		if inAppBundle && !needsSudo {
			sb.Writef(`if [[ -n "$LOGGED_IN_USER" && "$LOGGED_IN_USER" != "root" && "$LOGGED_IN_USER" != "loginwindow" ]]; then
  (%s; sudo -u "$LOGGED_IN_USER" -H %s)%s
else
  printf 'Not logged into a non-root GUI; skipping %%s.\n' %s
fi`, cdConsoleUserHome, cmd, orTrue, shellSingleQuote(executable))
			return
		}
		sb.Writef(`(%s; %s)%s`, cdConsoleUserHome, cmd, orTrue)
	} else if len(script.String) > 0 {
		if strings.Contains(script.String, "$HOMEBREW_PREFIX") {
			return
		}
		addUserVar()
		// Quote via shellSingleQuote rather than a bare '%s': the cask-controlled
		// value could otherwise close the quote with an embedded apostrophe and
		// inject commands. Like brew, this runs as the user, so it's skipped when
		// no one is logged in.
		quoted := shellSingleQuote(script.String)
		sb.Writef(`if [[ -n "$LOGGED_IN_USER" && "$LOGGED_IN_USER" != "root" && "$LOGGED_IN_USER" != "loginwindow" ]]; then
  (%s; sudo -u "$LOGGED_IN_USER" %s)
else
  printf 'Not logged into a non-root GUI; skipping %%s.\n' %s
fi`, cdConsoleUserHome, quoted, quoted)
	}
}

const loggedInUserVar = `$(scutil <<< "show State:/Users/ConsoleUser" | awk '/Name :/ { print $3 }')`

// cdConsoleUserHome starts script directives in the console user's home, falling
// back to / when there's none (e.g. at the login window, where the console user
// is "loginwindow") so the directive still runs.
const cdConsoleUserHome = `cd "/Users/$LOGGED_IN_USER" 2>/dev/null || cd /`

// processUninstallArtifact writes an uninstall or zap directive. appStopped is
// nil for zap, which runs after the app is removed.
func processUninstallArtifact(u *brewUninstall, sb *scriptBuilder, bundleID string, appStopped *bool, appSignaled bool) {
	process := func(target optjson.StringOr[[]string], f func(path string)) {
		if target.IsOther {
			for _, path := range target.Other {
				f(path)
			}
		} else if len(target.String) > 0 {
			f(target.String)
		}
	}

	addUserVar := func() {
		sb.AddVariable("LOGGED_IN_USER", loggedInUserVar)
	}

	process(u.LaunchCtl, func(lc string) {
		sb.AddFunction("remove_launchctl_service", removeLaunchctlServiceFunc)
		sb.Writef("remove_launchctl_service %s", shellSingleQuote(lc))
	})

	quitIDs := map[string]struct{}{}
	process(u.Quit, func(appName string) {
		appName = caskQuitID(appName, bundleID)
		if appName == "" {
			return
		}
		if _, ok := quitIDs[appName]; ok {
			return
		}
		quitIDs[appName] = struct{}{}
		sb.AddFunction("app_process_running", appProcessRunningFunc)
		sb.AddFunction("force_quit_application", forceQuitApplicationFunc)
		sb.AddFunction("quit_application", quitApplicationFunc)
		// Stop before the app's bundle is removed if the app itself won't quit.
		// Other IDs (helpers, shared updaters like Microsoft AutoUpdate, other
		// vendors' apps) keep Homebrew's warn-and-continue: most of them aren't
		// in the bundle being removed, and a helper that launchd relaunches would
		// block the uninstall for good. A cask that also signals the app counts
		// on the signal when the quit fails, so the app is checked after the
		// signal and the stanza's scripts instead.
		var stop string
		if quitTargetsApp(appName, bundleID) && !appSignaled {
			stop = " || exit 1"
		}
		// osascript can't resolve a wildcard application id, so the pattern is
		// expanded against the running applications first. As in Homebrew, only
		// '*' is a wildcard.
		if strings.Contains(appName, "*") {
			sb.AddFunction("quit_matching_applications", quitMatchingApplicationsFunc)
			sb.Writef("quit_matching_applications %s%s", shellSingleQuote(appName), stop)
			return
		}
		sb.Writef("quit_application %s%s", shellSingleQuote(appName), stop)
		if appName == "com.docker.docker" {
			sb.Writef("quit_application 'com.electron.dockerdesktop'")
		}
	})

	quitAppBeforeRemoval(sb, bundleID, appStopped)

	// per the spec, signals can't have a different format. In the homebrew
	// source code an error is raised when the format is different.
	var signalsApp bool
	for _, pair := range u.Signal {
		if len(pair) != 2 {
			continue
		}
		addUserVar()
		sb.AddFunction("send_signal", sendSignalFunc)
		sb.Writef(`send_signal %s %s "$LOGGED_IN_USER"`, shellSingleQuote(pair[0]), shellSingleQuote(pair[1]))
		signalsApp = signalsApp || quitTargetsApp(pair[1], bundleID)
	}

	// brew runs early_script ahead of every other directive; keep that order so
	// the commands that make removal possible run before anything is removed.
	processScript(u.EarlyScript, sb, addUserVar)
	processScript(u.Script, sb, addUserVar)

	// send_signal doesn't report whether the app stopped: it may find no
	// process to signal, or the app may ignore the signal. The check waits for
	// the stanza's scripts, which can stop the app by process name when the
	// signal finds no PID (Parallels' pkill), and still runs before the stanza
	// removes anything.
	if signalsApp {
		sb.AddFunction("app_process_running", appProcessRunningFunc)
		sb.AddFunction("force_quit_application", forceQuitApplicationFunc)
		sb.AddFunction("quit_application", quitApplicationFunc)
		sb.Writef("quit_application %s || exit 1", shellSingleQuote(bundleID))
	}

	process(u.PkgUtil, func(pkgID string) {
		sb.AddFunction("expand_pkgid_and_map", expandWildcardPkgs)
		sb.AddFunction("remove_pkg_files", removePkgFiles)
		sb.AddFunction("forget_pkg", forgetPkgFunc)
		if pkgIDGlob.MatchString(pkgID) && strings.Contains(strings.TrimSuffix(pkgID, "*"), "*") {
			// expand_pkgid_and_map only expands a trailing "*" and takes anything
			// else literally, so a "*" earlier in the ID would match no receipt.
			sb.AddFunction("expand_pkgid_glob_and_map", expandGlobPkgs)
			sb.Writef("expand_pkgid_glob_and_map %s remove_receipt_files", shellSingleQuote(pkgID))
			sb.Writef("expand_pkgid_glob_and_map %s forget_receipt", shellSingleQuote(pkgID))
			return
		}
		sb.Writef("remove_pkg_files %s", shellSingleQuote(pkgID))
		sb.Writef("forget_pkg %s", shellSingleQuote(pkgID))
	})

	process(u.Delete, func(path string) {
		if strings.HasPrefix(path, "~") {
			if !isHomeSubpath(path) {
				return
			}
			addUserVar()
			sb.AddFunction("delete_user_path", deleteUserPathFunc)
			sb.Writef(`delete_user_path "$LOGGED_IN_USER" %s`, shellSingleQuote(path))
			return
		}
		sb.RemoveFile(shellSingleQuote(path))
	})

	process(u.Trash, func(path string) {
		addUserVar()
		sb.AddFunction("trash", trashFunc)
		sb.AddFunction("remove_system_path", removeSystemPathFunc)
		sb.Writef(`trash "$LOGGED_IN_USER" %s`, shellSingleQuote(path))
	})
}

// isHomeSubpath reports whether p is a path under "~/" that's safe to delete
// once "~" is resolved. Like brew, it rejects the home folder itself and paths
// with "." or ".." segments, which could resolve outside the home folder.
func isHomeSubpath(p string) bool {
	segments := strings.Split(p, "/")
	if segments[0] != "~" || slices.Contains(segments, ".") || slices.Contains(segments, "..") {
		return false
	}
	return slices.ContainsFunc(segments[1:], func(s string) bool { return s != "" })
}

// caskQuitID returns the ID to quit for a cask uninstall quit entry. Some casks
// list app names (e.g. "DeskTime") instead of bundle IDs. osascript's
// application id can't resolve a name, so the quit would silently do nothing;
// quit the app being uninstalled instead. A dotless wildcard is still a
// pattern, so it's left for the wildcard handler.
func caskQuitID(quitID, bundleID string) string {
	if !strings.Contains(quitID, ".") && !strings.Contains(quitID, "*") {
		return bundleID
	}
	return quitID
}

// quitIDPattern matches the bundle IDs, and '*' patterns, that cask quit
// directives name. Some real IDs contain a space.
var quitIDPattern = regexp.MustCompile(`^[A-Za-z0-9 ._*-]+$`)

// validateQuitIDs rejects a cask whose uninstall or zap quit entries aren't
// bundle IDs. The quit helpers pass the ID to osascript as data, but a value
// like `x" & (do shell script ...)` means the cask metadata was tampered with,
// so the ingest stops instead of shipping it in a root script.
func validateQuitIDs(cask *brewCask) error {
	for _, artifact := range cask.Artifacts {
		for _, u := range slices.Concat(artifact.Uninstall, artifact.Zap) {
			for _, id := range stanzaNames(u.Quit) {
				if !quitIDPattern.MatchString(id) {
					return fmt.Errorf("quit ID %q isn't a bundle ID", id)
				}
			}
		}
	}
	return nil
}

// quitTargetsApp reports whether a cask quit ID, which may contain '*'
// wildcards, names the app being uninstalled. Like LaunchServices and
// Homebrew's wildcard expansion, the match is case-insensitive.
func quitTargetsApp(quitID, bundleID string) bool {
	if bundleID == "" {
		return false
	}
	pattern := strings.ReplaceAll(regexp.QuoteMeta(quitID), `\*`, `.*`)
	return regexp.MustCompile(`(?i)^` + pattern + `$`).MatchString(bundleID)
}

// uninstallQuitsApp reports whether a cask's uninstall stanza quits the app.
func uninstallQuitsApp(cask *brewCask, bundleID string) bool {
	quitsApp := func(id string) bool { return quitTargetsApp(caskQuitID(id, bundleID), bundleID) }
	for _, artifact := range cask.Artifacts {
		for _, u := range artifact.Uninstall {
			if slices.ContainsFunc(stanzaNames(u.Quit), quitsApp) {
				return true
			}
		}
	}
	return false
}

// uninstallSignalsApp reports whether a cask's uninstall stanza signals the
// app. Casks signal apps that don't quit cleanly, so a quit that stops the
// script mustn't run ahead of the signal.
func uninstallSignalsApp(cask *brewCask, bundleID string) bool {
	for _, artifact := range cask.Artifacts {
		for _, u := range artifact.Uninstall {
			for _, pair := range u.Signal {
				if len(pair) == 2 && quitTargetsApp(pair[1], bundleID) {
					return true
				}
			}
		}
	}
	return false
}

func stanzaNames(target optjson.StringOr[[]string]) []string {
	if target.IsOther {
		return target.Other
	}
	if target.String == "" {
		return nil
	}
	return []string{target.String}
}

// quitAppBeforeRemoval quits the app being uninstalled, as the install script's
// quit_and_track_application does, and stops the script if it won't quit.
func quitAppBeforeRemoval(sb *scriptBuilder, bundleID string, appStopped *bool) {
	if appStopped == nil || *appStopped {
		return
	}
	*appStopped = true
	sb.AddFunction("app_process_running", appProcessRunningFunc)
	sb.AddFunction("force_quit_application", forceQuitApplicationFunc)
	sb.AddFunction("quit_application", quitApplicationFunc)
	sb.Writef("quit_application %s || exit 1", shellSingleQuote(bundleID))
}

type scriptBuilder struct {
	statements   []string
	variables    map[string]string
	functions    map[string]string
	pathsCreated map[string]struct{}
}

func newScriptBuilder() *scriptBuilder {
	return &scriptBuilder{
		statements:   []string{},
		variables:    map[string]string{},
		functions:    map[string]string{},
		pathsCreated: map[string]struct{}{},
	}
}

// AddVariable adds a variable definition to the script
func (s *scriptBuilder) AddVariable(name, definition string) {
	s.variables[name] = definition
}

// AddFunction adds a shell function to the script.
func (s *scriptBuilder) AddFunction(name, definition string) {
	s.functions[name] = definition
}

// Write appends a raw shell command or statement to the script.
func (s *scriptBuilder) Write(in string) {
	s.statements = append(s.statements, in)
}

// Writef formats a string according to the specified format and arguments,
// then appends it to the script.
func (s *scriptBuilder) Writef(format string, args ...any) {
	s.statements = append(s.statements, fmt.Sprintf(format, args...))
}

// Extract writes shell commands to extract the contents of an installer based
// on the given format.
//
// Supported formats are "dmg" and "zip". It adds the necessary extraction
// commands to the script.
func (s *scriptBuilder) Extract(format string) {
	switch format {
	case "dmg":
		s.Write("# extract contents")
		s.AddFunction("attach_dmg", attachDmgFunc)
		s.AddFunction("detach_dmg", detachDmgFunc)
		// A partial copy would otherwise be installed over the working app, so stop
		// before the existing app is backed up or replaced.
		s.Write(`MOUNT_POINT=$(mktemp -d /tmp/dmg_mount_XXXXXX)
attach_dmg "$INSTALLER_PATH" "$MOUNT_POINT" || exit 1
if ! cp -R "$MOUNT_POINT"/* "$TMPDIR"; then
	detach_dmg "$MOUNT_POINT"
	exit 1
fi
detach_dmg "$MOUNT_POINT"`)

	case "zip":
		s.Write("# extract contents")
		// Zips built with `ditto -c -k` (no --sequesterRsrc) carry xattrs as inline
		// ._ AppleDouble files. unzip writes those into the .app, which breaks its
		// code signature; ditto merges them back into xattrs, as Homebrew does.
		// A partial extraction would otherwise be installed over the working app.
		s.Write(`ditto -x -k "$INSTALLER_PATH" "$TMPDIR" || exit 1`)
	}
}

// RemoveFile writes a command to remove a file or directory.
func (s *scriptBuilder) RemoveFile(file string) {
	s.Writef(`rm -rf %s`, file)
}

// InstallPkg writes a command to install a package using the macOS `installer` utility.
// 'pkg' is the package file to install. Optionally, 'choices' can be provided to specify
// installation options.
//
// If no choices are provided, a simple install command is written.
//
// Returns an error if generating the XML for choices fails.
func (s *scriptBuilder) InstallPkg(pkg string, choices ...[]brewPkgConfig) error {
	// pkg is cask-controlled and interpolated inside a double-quoted "$TMPDIR/..."
	// argument; escape it so command substitution can't survive.
	pkg = shellDoubleQuoteEscape(pkg)
	if len(choices) == 0 {
		s.Writef(`installer -pkg "$TMPDIR/%s" -target / || exit $?`, pkg)
		return nil
	}

	choiceXML, err := plist.MarshalIndent(choices[0], "  ")
	if err != nil {
		return err
	}

	// The choice XML embeds cask-controlled strings (choiceIdentifier /
	// choiceAttribute). An unquoted heredoc shell-expands $/backtick/backslash in
	// its body, and a body line equal to the delimiter ends it early, running the
	// remainder as commands. Keep the historical heredoc when the XML is inert on
	// all those counts — every real cask today, so stored scripts don't churn (see
	// inertShellWord) — and otherwise write the XML as a single-quoted printf
	// literal, which the shell can't interpret.
	if xml := string(choiceXML); heredocInert(xml) {
		s.Writef(`
CHOICE_XML=$(mktemp /tmp/choice_xml_XXX)

cat << EOF > "$CHOICE_XML"
%s
EOF

installer -pkg "$TMPDIR/%s" -target / -applyChoiceChangesXML "$CHOICE_XML" || exit $?
`, xml, pkg)
	} else {
		s.Writef(`
CHOICE_XML=$(mktemp /tmp/choice_xml_XXX)

printf '%%s\n' %s > "$CHOICE_XML"

installer -pkg "$TMPDIR/%s" -target / -applyChoiceChangesXML "$CHOICE_XML" || exit $?
`, shellSingleQuote(xml), pkg)
	}

	return nil
}

// Symlink writes a command to create a symbolic link from 'source' to 'target'.
func (s *scriptBuilder) Symlink(source, target string) {
	// source/target are cask-controlled: the ln arguments, though double-quoted,
	// allowed $(...) command substitution, and the mkdir argument was unquoted.
	// Inert paths keep the historical unquoted mkdir form so stored scripts don't
	// churn (see inertShellWord); `--` stops a leading dash in a hostile path from
	// being parsed as an option.
	pathname := filepath.Dir(target)
	if _, ok := s.pathsCreated[pathname]; !ok {
		if inertShellWord(pathname) {
			s.Writef("mkdir -p %s", pathname)
		} else {
			s.Writef(`mkdir -p -- "%s"`, escapeCaskPath(pathname))
		}
		s.pathsCreated[pathname] = struct{}{}
	}
	s.Writef(`/bin/ln -h -f -s -- "%s" "%s"`, escapeCaskPath(source), escapeCaskPath(target))
}

// String generates the final script as a string.
//
// It includes the shebang, any variables, functions, and statements in the
// correct order.
func (s *scriptBuilder) String() string {
	var script strings.Builder
	script.WriteString("#!/bin/bash\n\n")

	if len(s.variables) > 0 {
		// write variables, order them alphabetically to produce deterministic
		// scripts.
		script.WriteString("# variables\n")
		keys := make([]string, 0, len(s.variables))
		for name := range s.variables {
			keys = append(keys, name)
		}
		sort.Strings(keys)
		for _, name := range keys {
			script.WriteString(fmt.Sprintf("%s=%s\n", name, s.variables[name]))
		}
	}

	if len(s.functions) > 0 {
		// write functions, order them alphabetically to produce deterministic
		// scripts.
		script.WriteString("# functions\n")
		keys := make([]string, 0, len(s.functions))
		for name := range s.functions {
			keys = append(keys, name)
		}
		sort.Strings(keys)
		for _, name := range keys {
			script.WriteString("\n")
			script.WriteString(s.functions[name])
			script.WriteString("\n")
		}
	}

	// write any statements
	if len(s.statements) > 0 {
		script.WriteString("\n")
		script.WriteString(strings.Join(s.statements, "\n"))
		script.WriteString("\n")
	}

	return script.String()
}

// removeLaunchctlServiceFunc removes a launchctl service, it's a direct port
// of the homebrew implementation
// https://github.com/Homebrew/brew/blob/e1ff668957dd8a66304c0290dfa66083e6c7444e/Library/Homebrew/cask/artifact/abstract_uninstall.rb#L92
//
// Homebrew's user pass runs as the user, but Fleet runs uninstall scripts as
// root, where launchctl list and remove only see the system domain. As root,
// the user pass targets the console user's GUI domain and home folder instead.
const removeLaunchctlServiceFunc = `remove_launchctl_service() {
  local service="$1"
  local booleans=("true" "false")
  local plist_status
  local paths
  local system_pass

  echo "Removing launchctl service ${service}"

  local console_user
  local console_uid=""
  if [[ $EUID -eq 0 ]]; then
    console_user=$(stat -f "%Su" /dev/console)
    if [[ -n "$console_user" && "$console_user" != "root" && "$console_user" != "loginwindow" ]]; then
      console_uid=$(id -u "$console_user")
    fi
  fi

  # A wildcard label can't be used with launchctl or as a plist name, so expand
  # it to the labels of currently loaded services that match the pattern.
  local services=("$service")
  if [[ "$service" == *"*"* ]]; then
    local regex
    # Escape regex metacharacters, turn '*' into '.*', and anchor the pattern so
    # it matches a full label rather than a substring.
    regex=$(printf '%s' "$service" | sed -e 's/[][(){}.^$+?|\\]/\\&/g' -e 's/\*/.*/g')
    regex="^${regex}$"
    services=()
    local id
    # Match every loaded job by label regardless of PID; launchctl list reports
    # loaded-but-not-running jobs with a "-" in the PID column.
    while read -r _ _ id; do
      [[ "$id" =~ $regex ]] && services+=("$id")
    done < <(
      launchctl list 2>/dev/null | tail -n +2
      if [[ -n "$console_uid" ]]; then
        launchctl print "gui/${console_uid}" 2>/dev/null | awk '/^\tservices = [{]$/ { f = 1; next } f && /^\t[}]$/ { f = 0 } f'
      fi
    )
    if [[ ${#services[@]} -eq 0 ]]; then
      echo "No loaded launchctl service matches ${service}"
      return
    fi
  fi

  local service_label
  for service_label in "${services[@]}"; do
    for system_pass in "${booleans[@]}"; do
      if [[ $system_pass == "false" && -n "$console_uid" ]]; then
        if launchctl print "gui/${console_uid}/${service_label}" &>/dev/null; then
          launchctl bootout "gui/${console_uid}/${service_label}"
          sleep 1
        fi
      else
        plist_status=$(launchctl list "${service_label}" 2>/dev/null)

        if [[ $plist_status == \{* ]]; then
          launchctl remove "${service_label}"
          sleep 1
        fi
      fi

      paths=(
        "/Library/LaunchAgents/${service_label}.plist"
        "/Library/LaunchDaemons/${service_label}.plist"
      )

      # the user pass looks under the home directory
      if [[ $system_pass == "false" ]]; then
        local user_home="${HOME}"
        if [[ -n "$console_uid" ]]; then
          user_home="/Users/${console_user}"
        fi
        for i in "${!paths[@]}"; do
          paths[i]="${user_home}${paths[i]}"
        done
      fi

      for path in "${paths[@]}"; do
        if [[ -e "$path" ]]; then
          rm -f -- "$path"
        fi
      done
    done
  done
}`

// attachDmgFunc mounts a dmg read-only, hidden from Finder, at the given mount
// point. hdiutil attach prints a deprecation warning on macOS 27, so 27.2 and
// later use diskutil image. Earlier releases keep hdiutil, as in Homebrew:
// before 27.2, diskutil image ignores standard input and blocks on a GUI prompt
// for an image with a software license agreement. yes accepts that agreement,
// which otherwise cancels the attach. yes dies of SIGPIPE once the attach
// exits, so its status is dropped: under pipefail it would fail a good attach.
// Both mount-point options need a single-volume image.
const attachDmgFunc = `attach_dmg() {
  local major minor
  IFS=. read -r major minor _ <<< "$(sw_vers -productVersion)"
  if [[ "$major" -gt 27 || ( "$major" -eq 27 && "$minor" -ge 2 ) ]]; then
    { yes || true; } | diskutil image attach --plist --readOnly --mountOptions nobrowse --mountPoint "$2" "$1"
  else
    { yes || true; } | hdiutil attach -plist -nobrowse -readonly -mountpoint "$2" "$1"
  fi
}`

// detachDmgFunc detaches a dmg mounted by attach_dmg, with the same tool. A
// busy volume ("Resource busy") would stay attached after the dmg is deleted,
// holding its disk space until a restart, so it retries once and then forces
// it. diskutil eject has no force option and a forced unmount leaves the image
// attached, so the image's disk is ejected after it. A failed detach doesn't
// fail the install, even under set -e.
const detachDmgFunc = `detach_dmg() {
  local mount_point="$1" disk major minor
  IFS=. read -r major minor _ <<< "$(sw_vers -productVersion)"
  if [[ "$major" -gt 27 || ( "$major" -eq 27 && "$minor" -ge 2 ) ]]; then
    disk=$(diskutil info -plist "$mount_point" 2>/dev/null | plutil -extract ParentWholeDisk raw -o - - 2>/dev/null) || disk=""
    diskutil eject "$mount_point" || { sleep 2; diskutil eject "$mount_point"; } ||
      { [[ "$disk" =~ ^disk[0-9]+$ ]] && diskutil unmount force "$mount_point" && diskutil eject "$disk"; } || true
  else
    hdiutil detach "$mount_point" || { sleep 2; hdiutil detach "$mount_point"; } || hdiutil detach -force "$mount_point" || true
  fi
}`

// appProcessRunningFunc returns 0 if a process runs from an app bundle with the
// given bundle ID, compared case-insensitively. A -600 quit only says the event
// reached no process, so the quit helpers check this before counting it as
// quit, and don't replace or remove a bundle that still has one running. It
// reads ps and each bundle's Info.plist, not AppleScript's view of the app.
const appProcessRunningFunc = `app_process_running() {
  local bundle_id="$1" app
  while IFS= read -r app; do
    grep -qixF -- "$bundle_id" <<< "$(defaults read "$app/Contents/Info" CFBundleIdentifier 2>/dev/null)" && return 0
  done < <(ps -axo comm= | sed -n 's|^ *\(.*\.app\)/Contents/MacOS/.*|\1|p' | sort -u)
  return 1
}
`

// forceQuitApplicationFunc stops an app that didn't quit when asked (a quit
// prompt, a self-update that relaunches it, an app that ignores the event):
// SIGTERM, then SIGKILL, for the console user's processes running from a bundle
// with the given ID. Other users' sessions and root daemons that live in the
// bundle are left alone. As root it signals as the console user, so a PID reused
// since ps listed it can't be another user's or root's. If no process from the
// bundle is left and 'is running' is now false, the app quit just after the
// polite window and it returns 0; 'is running' must agree because ps can't see
// an app whose process doesn't run from Contents/MacOS. Otherwise it returns 1
// if a process is left or ps fails, so the caller doesn't replace or remove the
// bundle under a running app. Needs app_process_running.
const forceQuitApplicationFunc = `app_pids() {
  local bundle_id="$1" uid out pid puid exe
  uid=$(id -u "$2") || return 1
  out=$(ps -axo pid=,uid=,comm=) || return 1
  while read -r pid puid exe; do
    [[ "$puid" == "$uid" && "$exe" == *.app/Contents/MacOS/* ]] || continue
    if grep -qixF -- "$bundle_id" <<< "$(defaults read "${exe%/Contents/MacOS/*}/Contents/Info" CFBundleIdentifier 2>/dev/null)"; then
      echo "$pid"
    fi
  done <<< "$out"
}

force_quit_application() {
  local bundle_id="$1" console_user="$2" pids kill_cmd=(kill)
  [[ $EUID -ne 0 ]] || kill_cmd=(sudo -u "$console_user" kill)
  if ! pids=$(app_pids "$bundle_id" "$console_user"); then
    echo "Couldn't check whether application '$bundle_id' is running."
    return 1
  fi
  if [[ -z "$pids" ]]; then
    if ! app_process_running "$bundle_id" &&
      [[ "$(osascript -e 'on run argv' -e 'return application id (item 1 of argv) is running' -e 'end run' -- "$bundle_id" 2>/dev/null)" == "false" ]]; then
      echo "Application '$bundle_id' is no longer running."
      return 0
    fi
    echo "Found no process to stop for application '$bundle_id'."
    return 1
  fi
  echo "Stopping application '$bundle_id'..."
  "${kill_cmd[@]}" -TERM $pids 2>/dev/null
  for _ in {1..10}; do
    sleep 1
    if pids=$(app_pids "$bundle_id" "$console_user") && [[ -z "$pids" ]]; then
      echo "Application '$bundle_id' stopped."
      return 0
    fi
  done
  if [[ -n "$pids" ]]; then
    echo "Application '$bundle_id' didn't stop; forcing it to quit."
    "${kill_cmd[@]}" -KILL $pids 2>/dev/null
    for _ in {1..5}; do
      sleep 1
      if pids=$(app_pids "$bundle_id" "$console_user") && [[ -z "$pids" ]]; then
        echo "Application '$bundle_id' stopped."
        return 0
      fi
    done
  fi
  echo "Application '$bundle_id' did not stop."
  return 1
}
`

// quitApplicationFunc quits a running application. It's a port of the
// homebrew implementation
// https://github.com/Homebrew/brew/blob/e1ff668957dd8a66304c0290dfa66083e6c7444e/Library/Homebrew/cask/artifact/abstract_uninstall.rb#L192
// An application still running after the timeout is stopped with
// force_quit_application; returns 1 if that fails too. As in
// quitAndTrackApplicationFunc, the quit is confirmed with 'is running' because
// 'pgrep -f <bundle_id>' never matches. Both helpers count a -600 quit as quit
// when app_process_running finds no process left: 'is running' can keep
// reporting an app that has none. Both helpers pass the bundle ID to osascript
// as a run handler argument, never in the AppleScript source, so it can't
// inject AppleScript. The '--' stops osascript from parsing an ID that starts
// with '-' as an option such as -e.
const quitApplicationFunc = `quit_application() {
  local bundle_id="$1"
  local timeout_duration=10

  local app_running
  app_running=$(osascript -e 'on run argv' -e 'return application id (item 1 of argv) is running' -e 'end run' -- "$bundle_id" 2>/dev/null)
  if [[ "$app_running" != "true" ]]; then
    return
  fi

  local console_user
  console_user=$(stat -f "%Su" /dev/console)
  if [[ -z "$console_user" || "$console_user" == "root" || "$console_user" == "loginwindow" ]]; then
    echo "Not logged into a non-root GUI; skipping quitting application ID '$bundle_id'."
    return
  fi

  echo "Quitting application '$bundle_id'..."

  local quit_success=false still_running quit_error
  SECONDS=0
  while (( SECONDS < timeout_duration )); do
    quit_error=$(osascript -e 'on run argv' -e 'tell application id (item 1 of argv) to quit' -e 'end run' -- "$bundle_id" 2>&1 >/dev/null)
    if [[ "$quit_error" == *"(-600)" ]] && ! app_process_running "$bundle_id"; then
      echo "Application '$bundle_id' isn't running."
      quit_success=true
      break
    fi
    sleep 1
    if still_running=$(osascript -e 'on run argv' -e 'return application id (item 1 of argv) is running' -e 'end run' -- "$bundle_id" 2>/dev/null) && [[ "$still_running" == "false" ]]; then
      echo "Application '$bundle_id' quit successfully."
      quit_success=true
      break
    fi
  done

  if [[ "$quit_success" = false ]]; then
    echo "Application '$bundle_id' did not quit."
    [[ -z "$quit_error" ]] || echo "Last quit error: $quit_error"
    force_quit_application "$bundle_id" "$console_user" || return 1
  fi
}
`

// quitMatchingApplicationsFunc quits every running application whose bundle ID
// matches a '*' wildcard, using quitApplicationFunc for each match, and returns
// 1 if any of them didn't quit. It's a port of the homebrew implementation:
// anchored and case-insensitive.
// https://github.com/Homebrew/brew/blob/cc9ff034b1d98cdd4061f68cf715bb967c483a8f/Library/Homebrew/cask/artifact/abstract_uninstall.rb#L371
const quitMatchingApplicationsFunc = `quit_matching_applications() {
  local pattern="$1"

  local console_user
  console_user=$(stat -f "%Su" /dev/console)
  if [[ -z "$console_user" || "$console_user" == "root" || "$console_user" == "loginwindow" ]]; then
    echo "Not logged into a non-root GUI; skipping quitting applications matching '$pattern'."
    return
  fi

  # List the bundle IDs of the running applications from inside the console
  # user's GUI session, the same way relaunch_application opens apps.
  local list_script='ObjC.import("AppKit")
var apps = $.NSWorkspace.sharedWorkspace.runningApplications
var ids = []
for (var i = 0; i < apps.count; i++) {
  var id = apps.objectAtIndex(i).bundleIdentifier
  if (!id.isNil()) { ids.push(ObjC.unwrap(id)) }
}
ids.join("\n")'
  local running_ids
  local list_status
  if [[ $EUID -eq 0 ]]; then
    local console_uid
    console_uid=$(id -u "$console_user")
    running_ids=$(/bin/launchctl asuser "$console_uid" sudo -u "$console_user" osascript -l JavaScript -e "$list_script" 2>/dev/null)
    list_status=$?
  else
    running_ids=$(osascript -l JavaScript -e "$list_script" 2>/dev/null)
    list_status=$?
  fi
  if [[ $list_status -ne 0 ]]; then
    echo "Failed to list running applications; skipping quitting applications matching '$pattern'."
    return
  fi

  local regex
  regex=$(printf '%s' "$pattern" | sed -e 's/[][(){}.^$+?|\\]/\\&/g' -e 's/\*/.*/g')
  regex="^${regex}$"

  # Running apps report their own bundle IDs; only pass well-formed ones on.
  local valid_id='^[A-Za-z0-9._-]+$'
  local matches=()
  local id
  local restore_nocasematch
  restore_nocasematch=$(shopt -p nocasematch)
  shopt -s nocasematch
  while IFS= read -r id; do
    [[ "$id" =~ $valid_id && "$id" =~ $regex ]] && matches+=("$id")
  done < <(printf '%s\n' "$running_ids" | sort -u)
  $restore_nocasematch

  if [[ ${#matches[@]} -eq 0 ]]; then
    echo "No running application matches '$pattern'."
    return
  fi

  local status=0
  for id in "${matches[@]}"; do
    quit_application "$id" || status=1
  done
  return $status
}
`

// quitAndTrackApplicationFunc quits a running application and tracks whether it was running
// so it can be relaunched after installation. Sets APP_WAS_RUNNING_<bundle_id> environment variable.
// An application still running after the timeout is stopped with
// force_quit_application; returns 1 if that fails too. The quit is
// confirmed with 'is running' because a macOS app's command line is its
// executable path, so 'pgrep -f <bundle_id>' never matches. An app whose first
// quit gets -600 with no process left wasn't running, so it isn't relaunched.
const quitAndTrackApplicationFunc = `quit_and_track_application() {
  local bundle_id="$1"
  local var_name="APP_WAS_RUNNING_${bundle_id//[^[:alnum:]_]/_}"
  local timeout_duration=10

  local app_running
  app_running=$(osascript -e 'on run argv' -e 'return application id (item 1 of argv) is running' -e 'end run' -- "$bundle_id" 2>/dev/null)
  if [[ "$app_running" != "true" ]]; then
    eval "export $var_name=0"
    return
  fi

  local console_user
  console_user=$(stat -f "%Su" /dev/console)
  if [[ -z "$console_user" || "$console_user" == "root" || "$console_user" == "loginwindow" ]]; then
    echo "Not logged into a non-root GUI; skipping quitting application ID '$bundle_id'."
    eval "export $var_name=0"
    return
  fi

  eval "export $var_name=1"
  echo "Application '$bundle_id' was running; will relaunch after installation."

  echo "Quitting application '$bundle_id'..."

  local quit_success=false quit_sent=false still_running quit_error
  SECONDS=0
  while (( SECONDS < timeout_duration )); do
    quit_error=$(osascript -e 'on run argv' -e 'tell application id (item 1 of argv) to quit' -e 'end run' -- "$bundle_id" 2>&1 >/dev/null)
    if [[ "$quit_error" == *"(-600)" ]] && ! app_process_running "$bundle_id"; then
      if [[ "$quit_sent" == false ]]; then
        eval "export $var_name=0"
        echo "Application '$bundle_id' isn't running; it won't be relaunched."
      else
        echo "Application '$bundle_id' quit successfully."
      fi
      quit_success=true
      break
    fi
    quit_sent=true
    sleep 1
    if still_running=$(osascript -e 'on run argv' -e 'return application id (item 1 of argv) is running' -e 'end run' -- "$bundle_id" 2>/dev/null) && [[ "$still_running" == "false" ]]; then
      echo "Application '$bundle_id' quit successfully."
      quit_success=true
      break
    fi
  done

  if [[ "$quit_success" = false ]]; then
    echo "Application '$bundle_id' did not quit."
    [[ -z "$quit_error" ]] || echo "Last quit error: $quit_error"
    force_quit_application "$bundle_id" "$console_user" || return 1
  fi
}
`

// relaunchApplicationFunc relaunches an app that quit_and_track_application quit
// before the install. It checks the APP_WAS_RUNNING_<bundle_id> variable that
// helper sets. The install script runs as root, but GUI apps must be launched in
// the logged-in user's session to appear in their Dock, so it uses 'open' as the
// console user rather than 'osascript ... to activate', which fails from a root
// context for an app that isn't already running. With an app path it opens that
// bundle, otherwise (pkg installs, casks with several apps) it opens the bundle
// ID: opening by bundle ID right after the app is replaced has failed for some
// apps (Affinity, Rider, Grammarly) where opening by path worked. Those reports
// all say opening the app by hand straight afterwards works, so the retry budget
// is 30 seconds; a longer one holds up the next queued install for no gain. A
// relaunch that keeps failing doesn't fail the install.
const relaunchApplicationFunc = `relaunch_application() {
  local bundle_id="$1"
  local app_path="${2:-}"
  local var_name="APP_WAS_RUNNING_${bundle_id//[^[:alnum:]_]/_}"
  local was_running

  # Check if the app was running before installation. Default the variable so a
  # script running under 'set -u' doesn't abort when the quit helper never ran.
  eval "was_running=\${$var_name:-0}"
  if [[ "$was_running" != "1" ]]; then
    return
  fi

  local console_user
  console_user=$(stat -f "%Su" /dev/console)
  if [[ -z "$console_user" || "$console_user" == "root" || "$console_user" == "loginwindow" ]]; then
    echo "Not logged into a non-root GUI; skipping relaunching application ID '$bundle_id'."
    return
  fi

  echo "Relaunching application '$bundle_id'..."

  # Launch the app in the logged-in user's GUI session. Apps launched by root
  # won't register with the user's Dock/GUI, so run 'open' as the console user.
  # Use 'launchctl asuser' to bootstrap into the console user's Mach namespace
  # and GUI session — 'sudo -u' alone doesn't do this, which can cause
  # LSOpenURLsWithRole() failures even when 'open' exits 0.
  local open_args=(-b "$bundle_id")
  [[ -z "$app_path" ]] || open_args=("$app_path")
  local timeout_duration=30
  local attempt=0 delay=2 open_status open_output
  SECONDS=0
  while true; do
    attempt=$((attempt + 1))
    open_status=0
    if [[ $EUID -eq 0 ]]; then
      local console_uid
      console_uid=$(id -u "$console_user")
      open_output=$(/bin/launchctl asuser "$console_uid" sudo -u "$console_user" open "${open_args[@]}" 2>&1) || open_status=$?
    else
      open_output=$(open "${open_args[@]}" 2>&1) || open_status=$?
    fi

    if [[ $open_status -eq 0 ]]; then
      echo "Application '$bundle_id' relaunched successfully."
      return
    fi
    echo "Attempt $attempt to relaunch application '$bundle_id' failed (exit $open_status): $open_output"
    # Back off 2, 4, 8, then 10 seconds. The budget bounds when the last
    # attempt may start, not how long one takes: a slow 'open' is usually
    # Gatekeeper checking the newly copied bundle, which is worth waiting out.
    (( SECONDS + delay <= timeout_duration )) || break
    sleep "$delay"
    # sleep only guarantees at least $delay, so a late wake-up — the Mac
    # suspending mid-sleep, say — can land past the budget. Check again rather
    # than trusting the estimate above; landing exactly on it still retries.
    (( SECONDS <= timeout_duration )) || break
    delay=$(( delay * 2 > 10 ? 10 : delay * 2 ))
  done
  echo "Failed to relaunch application '$bundle_id'."
}
`

const trashFunc = `trash() {
  local logged_in_user="$1"
  local target_file="$2"
  local timestamp="$(date +%Y-%m-%d-%s)"
  local rand="$(jot -r 1 0 99999)"
  local trash=""

  # Paths in the user's home are moved to their Trash as the user: the user
  # controls those paths and ~/.Trash, so as root the move could be redirected
  # into a root-only directory. Other paths are deleted as root by
  # remove_system_path. At the login window there's no user Trash, so home
  # paths are skipped. Removal is best-effort and never fails the uninstall.
  if [[ "$target_file" == ~* ]]; then
    if [[ -z "$logged_in_user" || "$logged_in_user" == "root" || "$logged_in_user" == "loginwindow" ]]; then
      echo "Not logged into a non-root GUI; skipping $target_file."
      return
    fi
    # replace ~ with /Users/$logged_in_user
    target_file="/Users/$logged_in_user${target_file:1}"
    trash="/Users/$logged_in_user/.Trash"
  fi

  # If the target contains glob characters, expand it and remove each match.
  if [[ "$target_file" == *[*?[]* ]]; then
    local file file_name
    local matched=false
    local i=0
    # compgen -G expands the (quoted) pattern itself, so paths containing
    # spaces glob correctly; reading line by line keeps each match intact.
    while IFS= read -r file; do
      [[ -n "$file" ]] || continue
      [[ -e "$file" || -L "$file" ]] || continue
      matched=true
      i=$((i + 1))
      file_name="$(basename "$file")"
      echo "removing $file."
      if [[ -z "$trash" ]]; then
        remove_system_path "$file"
      else
        # The per-match counter keeps matches that share a basename from
        # overwriting each other in the trash.
        sudo -u "$logged_in_user" mv -f "$file" "$trash/${file_name}_${timestamp}_${rand}_${i}" || echo "Failed to move $file to the Trash."
      fi
    done < <(compgen -G "$target_file" 2>/dev/null)
    if [[ "$matched" == false ]]; then
      echo "$target_file doesn't exist."
    fi
    return
  fi

  local file_name="$(basename "${target_file}")"

  if [[ -e "$target_file" ]]; then
    echo "removing $target_file."
    if [[ -z "$trash" ]]; then
      remove_system_path "$target_file"
    else
      sudo -u "$logged_in_user" mv -f "$target_file" "$trash/${file_name}_${timestamp}_${rand}" || echo "Failed to move $target_file to the Trash."
    fi
  else
    echo "$target_file doesn't exist."
  fi
}`

// removeSystemPathFunc deletes a trash path outside the user's home as root.
// rm -rf doesn't follow a symlink at the end of the path, but it does follow
// one in a parent folder, which a user can plant in a world-writable folder
// like /Users/Shared to redirect the delete. cd -P pins the real parent, and
// the delete runs only if no folder below the top level is a symlink. Users
// can't write to /, so top-level symlinks such as /tmp and /etc are trusted.
const removeSystemPathFunc = `remove_system_path() {
  local target="$1"
  local parent name rel top expected
  parent="$(dirname "$target")"
  name="$(basename "$target")"
  rel="${parent#/}"
  top="/${rel%%/*}"
  expected="$(cd -P "$top" 2>/dev/null && pwd -P)${parent#"$top"}"

  (
    cd -P "$parent" 2>/dev/null || exit 1
    if [[ "$(pwd -P)" != "$expected" ]]; then
      echo "Skipped $target: a folder in its path is a symlink."
      exit 0
    fi
    rm -rf "./$name"
  ) || echo "Failed to remove $target."
}`

// removeEmptyDirFunc keeps rmdir's empty-only semantics: casks use rmdir for
// folders that may hold user data, so a non-empty or missing directory is left
// alone without failing the script. A quoted "~" never expands, so it's
// resolved to the console user's home the same way trash does.
const removeEmptyDirFunc = `remove_empty_dir() {
  local logged_in_user="$1"
  local dir="$2"

  if [[ "$dir" == "~" || "$dir" == "~/"* ]]; then
    [[ -n "$logged_in_user" && "$logged_in_user" != "root" && "$logged_in_user" != "loginwindow" ]] || return 0
    dir="/Users/$logged_in_user${dir:1}"
  fi

  rmdir "$dir" 2>/dev/null || true
}`

// deleteUserPathFunc deletes a cask "delete" path under the console user's
// home. A quoted "~" never expands, so it's resolved the same way trash does
// it, and the path is skipped when there's no GUI user. rm runs as the user:
// they control every folder in the path, so as root it could follow a symlink
// they planted to a file outside their home.
const deleteUserPathFunc = `delete_user_path() {
  local logged_in_user="$1"
  local target="$2"

  [[ -n "$logged_in_user" && "$logged_in_user" != "root" && "$logged_in_user" != "loginwindow" ]] || return 0
  [[ "$target" == "~/"?* ]] || return 0
  target="/Users/$logged_in_user${target:1}"
  sudo -u "$logged_in_user" rm -rf "$target" || echo "Failed to remove $target."
}`

const sendSignalFunc = `send_signal() {
  local signal="$1"
  local bundle_id="$2"
  local logged_in_user="$3"
  local logged_in_uid pids

  if [ -z "$signal" ] || [ -z "$bundle_id" ] || [ -z "$logged_in_user" ]; then
    echo "Usage: uninstall_signal <signal> <bundle_id> <logged_in_user>"
    return 1
  fi

  logged_in_uid=$(id -u "$logged_in_user")
  if [ -z "$logged_in_uid" ]; then
    echo "Could not find UID for user '$logged_in_user'."
    return 1
  fi

  echo "Signalling '$signal' to application ID '$bundle_id' for user '$logged_in_user'"

  pids=$(/bin/launchctl asuser "$logged_in_uid" sudo -iu "$logged_in_user" /bin/launchctl list | awk -v bundle_id="$bundle_id" '
    $3 ~ bundle_id { print $1 }')

  if [ -z "$pids" ]; then
    echo "No processes found for bundle ID '$bundle_id'."
    return 0
  fi

  echo "Unix PIDs are $pids for processes with bundle identifier $bundle_id"
  for pid in $pids; do
    if kill -s "$signal" "$pid" 2>/dev/null; then
      echo "Successfully signaled PID $pid with signal $signal."
    else
      echo "Failed to kill PID $pid with signal $signal. Check permissions."
    fi
  done

  sleep 3
}`

const expandWildcardPkgs = `expand_pkgid_and_map() {
  local PKGID="$1"
  local FUNC="$2"
  if [[ "$PKGID" == *"*" ]]; then
    local prefix="${PKGID%\*}"
    echo "Expanding wildcard for PKGID: $PKGID"
    for receipt in $(pkgutil --pkgs | grep "^${prefix}"); do
      echo "Processing $receipt"
      "$FUNC" "$receipt"
    done
  else
    "$FUNC" "$PKGID"
  fi
}`

// pkgIDGlob is a receipt ID whose only special character is "*". IDs written as
// regular expressions (teleport's "(.*).com...") keep the old handling.
var pkgIDGlob = regexp.MustCompile(`^[A-Za-z0-9._*-]+$`)

const expandGlobPkgs = `expand_pkgid_glob_and_map() {
  local PKGID="$1"
  local FUNC="$2"
  local receipt
  echo "Expanding wildcard for PKGID: $PKGID"
  for receipt in $(pkgutil --pkgs); do
    # The pattern is unquoted so that [[ ]] matches it as a glob.
    if [[ "$receipt" == $PKGID ]]; then
      echo "Processing $receipt"
      "$FUNC" "$receipt"
    fi
  done
}`

const removePkgFiles = `remove_pkg_files() {
  local PKGID="$1"
  expand_pkgid_and_map "$PKGID" remove_receipt_files
}

remove_receipt_files() {
  local PKGID="$1"
  local PKGINFO VOLUME INSTALL_LOCATION FULL_INSTALL_LOCATION

  echo "pkgutil --pkg-info-plist \"$PKGID\""
  PKGINFO=$(pkgutil --pkg-info-plist "$PKGID")
  VOLUME=$(echo "$PKGINFO" | awk '/<key>volume<\/key>/ {getline; gsub(/.*<string>|<\/string>.*/, ""); print}')
  INSTALL_LOCATION=$(echo "$PKGINFO" | awk '/<key>install-location<\/key>/ {getline; gsub(/.*<string>|<\/string>.*/, ""); print}')

  if [ -z "$INSTALL_LOCATION" ] || [ "$INSTALL_LOCATION" = "/" ]; then
    FULL_INSTALL_LOCATION="$VOLUME"
  else
    FULL_INSTALL_LOCATION="$VOLUME/$INSTALL_LOCATION"
    FULL_INSTALL_LOCATION=$(echo "$FULL_INSTALL_LOCATION" | sed 's|//|/|g')
  fi

  echo "pkgutil --only-files --files \"$PKGID\" | sed \"s|^|${FULL_INSTALL_LOCATION}/|\" | tr '\\\\n' '\\\\0' | /usr/bin/xargs -0 -- /bin/rm -rf"
  pkgutil --only-files --files "$PKGID" | sed "s|^|/${INSTALL_LOCATION}/|" | tr '\n' '\0' | /usr/bin/xargs -0 -- /bin/rm -rf

  echo "pkgutil --only-dirs --files \"$PKGID\" | sed \"s|^|${FULL_INSTALL_LOCATION}/|\" | grep '\\.app$' | tr '\\\\n' '\\\\0' | /usr/bin/xargs -0 -- /bin/rm -rf"
  pkgutil --only-dirs --files "$PKGID" | sed "s|^|${FULL_INSTALL_LOCATION}/|" | grep '\.app$' | tr '\n' '\0' | /usr/bin/xargs -0 -- /bin/rm -rf

  root_app_dir=$(
    pkgutil --only-dirs --files "$PKGID" \
      | sed "s|^|${FULL_INSTALL_LOCATION}/|" \
      | grep 'Applications' \
      | awk '{ print length, $0 }' \
      | sort -n \
      | head -n1 \
      | cut -d' ' -f2-
  )
  if [ -n "$root_app_dir" ]; then
    echo "rmdir -p \"$root_app_dir\" 2>/dev/null || :"
    rmdir -p "$root_app_dir" 2>/dev/null || :
  fi
}`

const forgetPkgFunc = `forget_pkg() {
  local PKGID="$1"
  expand_pkgid_and_map "$PKGID" forget_receipt
}

forget_receipt() {
  local PKGID="$1"
  pkgutil --forget "$PKGID"
}`
