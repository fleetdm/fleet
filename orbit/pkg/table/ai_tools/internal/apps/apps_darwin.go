//go:build darwin

package apps

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/ai_tools/internal/proc"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/fsutil"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
	"howett.net/plist"
)

type infoPlist struct {
	BundleName    string `plist:"CFBundleName"`
	BundleID      string `plist:"CFBundleIdentifier"`
	ShortVersion  string `plist:"CFBundleShortVersionString"`
	BundleVersion string `plist:"CFBundleVersion"`
	Executable    string `plist:"CFBundleExecutable"`
}

func scanApps(homesList []homes.Home, snap *proc.Snapshot) []App {
	return scanAppDirs(homesList, snap, []string{"/Applications", "/Applications/Utilities"})
}

func scanAppDirs(homesList []homes.Home, snap *proc.Snapshot, systemDirs []string) []App {
	seen := map[string]struct{}{}
	var out []App
	var skydive *App
	addSkydive := func(path, scope string) {
		a, ok := readSkydive(path, scope, snap)
		if ok && (skydive == nil || a.Running > skydive.Running) {
			skydive = &a
		}
	}
	// Prefer the runtime copy when idle; a running copy takes precedence.
	for _, h := range homesList {
		addSkydive(filepath.Join(h.Dir, ".codex", "skydive", "Skydive.app"), "user")
	}

	scanDir := func(dir, scope string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".app") {
				continue
			}
			appPath := filepath.Join(dir, e.Name())
			info := readInfoPlist(appPath)
			if info.BundleID == "com.openai.sky.dive" {
				addSkydive(appPath, scope)
				continue
			}
			if info.BundleID == "com.openai.codex" || info.BundleID == "com.openai.chat" {
				addSkydive(filepath.Join(appPath, "Contents", "Resources", "Skydive.app"), scope)
			}
			k, ok := matchKnown(e.Name(), info.BundleName, info.BundleID)
			if _, dup := seen[k.name]; !ok || dup {
				continue
			}
			seen[k.name] = struct{}{}
			// info.Executable comes from the bundle's user-writable Info.plist; a
			// value with a path separator or ".." would escape the bundle when
			// joined (and later be hashed as root). Only accept a bare filename.
			exec := ""
			if info.Executable != "" && !strings.ContainsAny(info.Executable, `/\`) && !strings.Contains(info.Executable, "..") {
				exec = filepath.Join(appPath, "Contents", "MacOS", info.Executable)
			}
			out = append(out, App{
				Name:           k.name,
				DisplayName:    cmp.Or(info.BundleName, strings.TrimSuffix(e.Name(), ".app")),
				BundleID:       info.BundleID,
				Version:        cmp.Or(info.ShortVersion, info.BundleVersion),
				Path:           appPath,
				PlatformSource: "applications",
				Scope:          scope,
				execPath:       exec,
			})
		}
	}

	for _, dir := range systemDirs {
		scanDir(dir, "system")
	}
	for _, h := range homesList {
		scanDir(filepath.Join(h.Dir, "Applications"), "user")
	}
	if skydive != nil {
		out = append(out, *skydive)
	}
	return out
}

func readInfoPlist(appPath string) infoPlist {
	var info infoPlist
	b, err := fsutil.ReadFileBounded(filepath.Join(appPath, "Contents", "Info.plist"))
	if err != nil {
		return info
	}
	_, _ = plist.Unmarshal(b, &info)
	return info
}

// readSkydive detects the macOS companion by its exact bundle identity, not
// the generic ChatGPT name or the presence of the shared .codex tool home.
func readSkydive(path, scope string, snap *proc.Snapshot) (App, bool) {
	info := readInfoPlist(path)
	if info.BundleID != "com.openai.sky.dive" || info.Executable != "Skydive" {
		return App{}, false
	}
	a := App{
		Name:           "skydive",
		DisplayName:    cmp.Or(info.BundleName, "Skydive"),
		BundleID:       info.BundleID,
		Version:        cmp.Or(info.ShortVersion, info.BundleVersion),
		Path:           path,
		PlatformSource: "applications",
		Scope:          scope,
		execPath:       filepath.Join(path, "Contents", "MacOS", info.Executable),
	}
	if snap != nil {
		for pid, p := range snap.Procs {
			// Match the primary executable of this copy. Helpers or unrelated
			// processes containing "Skydive" must not supply its running/PID.
			if p.Name == "Skydive" && p.ExePath() == a.execPath && (a.PID == 0 || pid < a.PID) {
				a.Running, a.PID = 1, pid
			}
		}
	}
	return a, true
}
