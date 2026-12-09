//go:build darwin

package apps

import (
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
	home := t.TempDir()
	for i := range maxAppsPerDir {
		require.NoError(t, os.MkdirAll(filepath.Join(home, "Applications", "a"+string(rune('0'+i%10))+string(rune('a'+i/10%26))+string(rune('a'+i/260))+".app"), 0o755))
	}
	// Sorts after every filler bundle, so it is past the limit.
	require.NoError(t, os.MkdirAll(filepath.Join(home, "Applications", "zz Trae.app"), 0o755))
	for _, a := range scanApps([]homes.Home{{Dir: home}}) {
		require.NotEqual(t, filepath.Join(home, "Applications", "zz Trae.app"), a.Path)
	}
}
