//go:build linux

package apps

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
	"github.com/stretchr/testify/require"
)

func TestScanAppsFindsAppImages(t *testing.T) {
	// A system-wide Cursor on the test host would win the name over the fixture.
	desktopDirs, appImageDirs := systemDesktopDirs, systemAppImageDirs
	systemDesktopDirs, systemAppImageDirs = nil, nil
	t.Cleanup(func() { systemDesktopDirs, systemAppImageDirs = desktopDirs, appImageDirs })

	home := t.TempDir()
	write := func(rel string) string {
		p := filepath.Join(home, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o644))
		return p
	}
	cursor := write("Applications/Cursor-1.7.52-x86_64.AppImage")
	write("Downloads/Windsurf-linux-x64-1.12.0.appimage")
	write("Downloads/Krita-5.2.AppImage") // not an AI app
	write("Downloads/cursor-notes.txt")   // not an AppImage
	// Not regular files: a directory and a link, each named after an app that
	// no other fixture provides.
	require.NoError(t, os.MkdirAll(filepath.Join(home, "AppImages", "ChatGPT.AppImage"), 0o755))
	require.NoError(t, os.Symlink(cursor, filepath.Join(home, "Downloads", "Perplexity.AppImage")))

	byName := map[string]App{}
	for _, a := range scanApps([]homes.Home{{Dir: home}}) {
		if filepath.Dir(filepath.Dir(a.Path)) == home {
			byName[a.Name] = a
		}
	}
	require.Len(t, byName, 2)
	require.Equal(t, cursor, byName["cursor"].Path)
	require.Equal(t, cursor, byName["cursor"].execPath)
	require.Equal(t, "user", byName["cursor"].Scope)
	require.Contains(t, byName, "windsurf")
}
