//go:build darwin

package apps

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/ai_tools/internal/proc"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
	"github.com/stretchr/testify/require"
)

const testPlist = `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.example.outside</string>
<key>CFBundleExecutable</key><string>run</string></dict></plist>`

func writeBundle(t *testing.T, app string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(testPlist), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "MacOS", "run"), []byte("x"), 0o600))
}

// A bundle in ~/Applications, or a directory in it, can be a link out of the
// home. Nothing is read or hashed through it.
func TestScanAppsStaysInsideHome(t *testing.T) {
	// The same app installed on the test host would win the name.
	old := systemAppDirs
	systemAppDirs = nil
	t.Cleanup(func() { systemAppDirs = old })

	home, outside := t.TempDir(), t.TempDir()
	apps := filepath.Join(home, "Applications")
	writeBundle(t, filepath.Join(apps, "ChatGPT.app"))
	writeBundle(t, filepath.Join(outside, "Bundle.app"))
	require.NoError(t, os.Symlink(filepath.Join(outside, "Bundle.app"), filepath.Join(apps, "Perplexity.app")))
	require.NoError(t, os.MkdirAll(filepath.Join(apps, "Windsurf.app"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(outside, "Bundle.app", "Contents"), filepath.Join(apps, "Windsurf.app", "Contents")))

	byName := map[string]App{}
	for _, a := range Scan([]homes.Home{{Dir: home}}, &proc.Snapshot{Procs: map[int]proc.Process{}}) {
		if filepath.Dir(a.Path) == apps {
			byName[a.Name] = a
		}
	}
	require.Equal(t, "com.example.outside", byName["chatgpt"].BundleID)
	require.NotEmpty(t, byName["chatgpt"].SHA256)
	for _, name := range []string{"perplexity", "windsurf"} {
		require.Contains(t, byName, name, "still reported by its file name")
		require.Empty(t, byName[name].BundleID, name)
		require.Empty(t, byName[name].SHA256, name)
	}
}

func TestScanAppsLimitsBundlesPerDirectory(t *testing.T) {
	old := systemAppDirs
	systemAppDirs = nil
	t.Cleanup(func() { systemAppDirs = old })

	home := t.TempDir()
	dir := filepath.Join(home, "Applications")
	bundle := func(name, bundleID string) {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, name, "Contents"), 0o755))
		if bundleID != "" {
			body := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>` + bundleID + `</string></dict></plist>`
			require.NoError(t, os.WriteFile(filepath.Join(dir, name, "Contents", "Info.plist"), []byte(body), 0o644))
		}
	}
	for i := range maxAppsPerDir {
		bundle(fmt.Sprintf("a%04d.app", i), "")
	}
	// Both sort after every filler bundle.
	bundle("zz Trae.app", "")
	bundle("zz other.app", "com.example.perplexity")
	// Sorts first: shows that the bundle id alone matches inside the limit.
	bundle("0 first.app", "com.example.chatgpt")

	paths := map[string]struct{}{}
	for _, a := range scanApps([]homes.Home{{Dir: home}}) {
		paths[a.Path] = struct{}{}
	}
	require.Contains(t, paths, filepath.Join(dir, "zz Trae.app"), "a known file name has its own budget")
	require.Contains(t, paths, filepath.Join(dir, "0 first.app"))
	require.NotContains(t, paths, filepath.Join(dir, "zz other.app"), "matched by Info.plist only: past the limit")
}
