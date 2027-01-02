//go:build darwin

package apps

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"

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

// System-wide app directories, all under the first; a variable so a test can
// scan a home in isolation.
var systemAppDirs = []string{"/Applications", "/Applications/Utilities"}

func scanApps(homesList []homes.Home) []App {
	seen := map[string]struct{}{}
	var out []App

	// root is the directory the bundle's files must stay inside: a bundle, or
	// a directory in it, can be a link, and the scan runs as root.
	scanDir := func(root, dir, scope string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		// Bundles with a known file name have their own budget, so bundles
		// with other names can't use it up and hide them.
		named, other := 0, 0
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".app") {
				continue
			}
			n := &other
			if _, ok := matchKnown(e.Name()); ok {
				n = &named
			}
			if *n++; *n > maxAppsPerDir {
				continue
			}
			appPath := filepath.Join(dir, e.Name())
			info := readInfoPlist(root, appPath)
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
				execRoot:       root,
			})
		}
	}

	for _, d := range systemAppDirs {
		scanDir(systemAppDirs[0], d, "system")
	}
	for _, h := range homesList {
		scanDir(h.Dir, filepath.Join(h.Dir, "Applications"), "user")
	}
	return out
}

// A user can fill ~/Applications with bundles, each with a large Info.plist.
// The bundle limit applies twice per directory: to bundles with a known file
// name, and to the others, which are matched by their Info.plist only.
const (
	maxAppsPerDir    = 1024
	maxInfoPlistSize = 1 << 20
)

func readInfoPlist(root, appPath string) infoPlist {
	var info infoPlist
	b, err := fsutil.ReadFileWithin(root, filepath.Join(appPath, "Contents", "Info.plist"), maxInfoPlistSize)
	if err != nil {
		return info
	}
	_, _ = plist.Unmarshal(b, &info)
	return info
}
