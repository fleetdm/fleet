//go:build linux

package apps

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/fsutil"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
)

// System-wide app locations; variables so a test can scan a home in isolation.
var (
	systemDesktopDirs  = []string{"/usr/share/applications", "/usr/local/share/applications"}
	systemAppImageDirs = []string{"/opt"}
)

func scanApps(homesList []homes.Home) []App {
	seen := map[string]struct{}{}
	var out []App

	scanDir := func(dir, scope string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".desktop") {
				continue
			}
			name, exec := parseDesktop(filepath.Join(dir, e.Name()))
			ka, ok := matchKnown(e.Name(), name, exec)
			if _, dup := seen[ka.name]; !ok || dup {
				continue
			}
			seen[ka.name] = struct{}{}
			out = append(out, App{
				Name:           ka.name,
				DisplayName:    name,
				Path:           cmp.Or(exec, e.Name()),
				PlatformSource: "desktop-file",
				Scope:          scope,
				execPath:       execBinary(exec),
			})
		}
	}

	for _, d := range systemDesktopDirs {
		scanDir(d, "system")
	}
	for _, h := range homesList {
		scanDir(filepath.Join(h.Dir, ".local", "share", "applications"), "user")
	}

	// An AppImage is one self-contained file the user downloads and runs; it
	// registers no .desktop entry unless a separate launcher integrates it.
	// Cursor ships this way.
	scanAppImages := func(dir, scope string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || !strings.HasSuffix(strings.ToLower(e.Name()), ".appimage") {
				continue
			}
			ka, ok := matchKnown(e.Name())
			if _, dup := seen[ka.name]; !ok || dup {
				continue
			}
			seen[ka.name] = struct{}{}
			p := filepath.Join(dir, e.Name())
			out = append(out, App{
				Name:           ka.name,
				DisplayName:    strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())),
				Path:           p,
				PlatformSource: "desktop-file",
				Scope:          scope,
				execPath:       p,
			})
		}
	}
	for _, d := range systemAppImageDirs {
		scanAppImages(d, "system")
	}
	for _, h := range homesList {
		for _, d := range appImageDirs {
			scanAppImages(filepath.Join(h.Dir, d), "user")
		}
	}

	// Ollama commonly installs as a service binary with no .desktop entry.
	for _, b := range []string{"/usr/local/bin/ollama", "/usr/bin/ollama"} {
		_, dup := seen["ollama"]
		if fi, err := os.Stat(b); err == nil && !fi.IsDir() && !dup {
			seen["ollama"] = struct{}{}
			out = append(out, App{Name: "ollama", Path: b, PlatformSource: "desktop-file", Scope: "system", execPath: b})
		}
	}
	return out
}

// appImageDirs are where a user keeps downloaded AppImages, relative to home.
var appImageDirs = []string{"Applications", "AppImages", ".local/bin", "Desktop", "Downloads"}

func parseDesktop(path string) (name, exec string) {
	b, err := fsutil.ReadFileBounded(path)
	if err != nil {
		return "", ""
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case name == "" && strings.HasPrefix(line, "Name="):
			name = strings.TrimPrefix(line, "Name=")
		case exec == "" && strings.HasPrefix(line, "Exec="):
			exec = strings.TrimPrefix(line, "Exec=")
		}
	}
	return name, exec
}

// execBinary extracts the binary path from a .desktop Exec= line (the first
// whitespace-separated token), returning it only when it is an absolute path to
// an existing file — desktop field codes like %U are discarded.
func execBinary(exec string) string {
	fields := strings.Fields(exec)
	if len(fields) == 0 {
		return ""
	}
	bin := fields[0]
	if !strings.HasPrefix(bin, "/") {
		return ""
	}
	if fi, err := os.Stat(bin); err != nil || fi.IsDir() {
		return ""
	}
	return bin
}
