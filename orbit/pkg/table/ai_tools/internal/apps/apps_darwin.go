//go:build darwin

package apps

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/ai_tools/internal/proc"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/fsutil"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
	"github.com/fleetdm/fleet/v4/pkg/plist"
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
	if err := plist.Unmarshal(b, &info, plist.DefaultLimits); err != nil {
		return infoPlist{}
	}
	return info
}

// readSkydive detects the macOS companion by its exact bundle identity, not
// the generic ChatGPT name or the presence of the shared .codex tool home.
func readSkydive(path, scope string, snap *proc.Snapshot) (App, bool) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return App{}, false
	}
	defer func() { _ = root.Close() }()
	metadata, err := openBundleFile(root, "Contents/Info.plist")
	if err != nil {
		return App{}, false
	}
	data, err := io.ReadAll(io.LimitReader(metadata, (1<<20)+1))
	_ = metadata.Close()
	var info infoPlist
	if err != nil || len(data) > 1<<20 {
		return App{}, false
	}
	if err := plist.Unmarshal(data, &info, plist.DefaultLimits); err != nil {
		return App{}, false
	}
	if info.BundleID != "com.openai.sky.dive" || info.Executable != "Skydive" {
		return App{}, false
	}
	executable, err := openBundleFile(root, "Contents/MacOS/Skydive")
	if err != nil {
		return App{}, false
	}
	defer func() { _ = executable.Close() }()
	fi, err := executable.Stat()
	if err != nil || fi.Mode().Perm()&0o111 == 0 {
		return App{}, false
	}
	a := App{
		hashHandled:    true,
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
			if p.Name == "Skydive" && sameExecutable(p.ExePath(), a.execPath) && (a.PID == 0 || pid < a.PID) {
				a.Running, a.PID = 1, pid
			}
		}
	}
	// Hash only the confined, already-opened executable; never reopen its path.
	const maxHashBytes = 256 << 20
	if fi.Size() <= maxHashBytes {
		h := sha256.New()
		if n, err := io.Copy(h, io.LimitReader(executable, maxHashBytes+1)); err == nil && n <= maxHashBytes {
			a.SHA256 = hex.EncodeToString(h.Sum(nil))
		}
	}
	return a, true
}

// OpenRoot confines intermediate links as well as the final component. The
// nonblocking open and post-open stat also reject FIFOs and devices.
func openBundleFile(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, os.ErrInvalid
	}
	return f, nil
}
