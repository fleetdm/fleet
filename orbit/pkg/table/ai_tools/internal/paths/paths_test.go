package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNodeModulesDirsCoverVersionManagers(t *testing.T) {
	cases := []struct {
		goos string
		rel  []string // a version manager's global node_modules, relative to home
	}{
		{"linux", []string{".nvm", "versions", "node", "v22.1.0", "lib", "node_modules"}},
		{"linux", []string{".local", "share", "fnm", "node-versions", "v22.1.0", "installation", "lib", "node_modules"}},
		{"darwin", []string{"Library", "Application Support", "fnm", "node-versions", "v22.1.0", "installation", "lib", "node_modules"}},
		{"windows", []string{"AppData", "Roaming", "nvm", "v22.1.0", "node_modules"}},
		{"windows", []string{"AppData", "Local", "nvm", "v22.1.0", "node_modules"}},
		{"windows", []string{"AppData", "Roaming", "fnm", "node-versions", "v22.1.0", "installation", "node_modules"}},
	}
	for _, c := range cases {
		t.Run(c.goos+"/"+c.rel[len(c.rel)-4], func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(append([]string{home}, c.rel...)...)
			require.NoError(t, os.MkdirAll(dir, 0o755))
			require.Contains(t, nodeModulesDirsFor(c.goos, home), dir)
		})
	}
}

func TestNodeModulesDirsSystemPrefixes(t *testing.T) {
	require.Contains(t, nodeModulesDirsFor("linux", "/home/u"), "/usr/lib/node_modules")
	t.Setenv("ProgramFiles", filepath.Join("X:", "Program Files"))
	require.Contains(t, nodeModulesDirsFor("windows", "/home/u"),
		filepath.Join("X:", "Program Files", "nodejs", "node_modules"))
}

func TestNodeModulesDirsBoundedPerManager(t *testing.T) {
	home := t.TempDir()
	for i := range maxNodeVersions + 20 {
		require.NoError(t, os.MkdirAll(filepath.Join(home, ".nvm", "versions", "node", fmt.Sprintf("v%03d", i), "lib", "node_modules"), 0o755))
	}
	n := 0
	for _, d := range nodeModulesDirsFor("linux", home) {
		if strings.Contains(d, ".nvm") {
			n++
		}
	}
	require.Equal(t, maxNodeVersions, n)
}

// nvm-windows makes %ProgramFiles%\nodejs a link into one user's profile.
func TestMachineNodeDirSkipsLink(t *testing.T) {
	pf := t.TempDir()
	t.Setenv("ProgramFiles", pf)
	require.Equal(t, filepath.Join(pf, "nodejs"), MachineNodeDir(), "absent or a real directory")

	if err := os.Symlink(t.TempDir(), filepath.Join(pf, "nodejs")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.Empty(t, MachineNodeDir())
	require.NotContains(t, nodeModulesDirsFor("windows", "h"), filepath.Join(pf, "nodejs", "node_modules"))
}
