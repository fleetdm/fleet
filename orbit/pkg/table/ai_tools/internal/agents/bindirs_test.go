package agents

import (
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/ai_tools/internal/proc"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"testing"
)

func TestAgentBinDirsCoverPackageManagers(t *testing.T) {
	home := filepath.Join("h", "u")
	t.Setenv("ProgramFiles", filepath.Join("X:", "Program Files"))
	cases := map[string][]string{
		"windows": {
			filepath.Join(home, "AppData", "Roaming", "npm"),
			filepath.Join(home, "scoop", "shims"),
			filepath.Join(home, "AppData", "Local", "Microsoft", "WinGet", "Links"),
			filepath.Join(home, "AppData", "Local", "Volta", "bin"),
			filepath.Join(home, "AppData", "Local", "pnpm"),
			filepath.Join(home, "AppData", "Local", "pnpm", "bin"),
			filepath.Join(home, "AppData", "Local", "mise", "shims"),
			filepath.Join("X:", "Program Files", "nodejs"),
		},
		"linux": {
			"/usr/bin", "/snap/bin",
			filepath.Join(home, ".volta", "bin"),
			filepath.Join(home, ".local", "share", "pnpm"),
			filepath.Join(home, ".local", "share", "pnpm", "bin"),
			filepath.Join(home, ".asdf", "shims"),
		},
		"darwin": {
			"/opt/homebrew/bin",
			filepath.Join(home, ".volta", "bin"),
			filepath.Join(home, "Library", "pnpm"),
			filepath.Join(home, "Library", "pnpm", "bin"),
		},
	}
	for goos, want := range cases {
		got := agentBinDirsFor(goos, home)
		for _, d := range want {
			require.Contains(t, got, d, goos)
		}
		for _, d := range got {
			require.NotContains(t, d, "chocolatey", "user-creatable machine dir")
			require.NotContains(t, d, "linuxbrew", "owned by the installing user")
		}
		// Every platform keeps the per-user dirs native installers share.
		require.Contains(t, got, filepath.Join(home, ".local", "bin"), goos)
	}
}

// An agent installed by a package manager the scan didn't know is found by its
// shim, on any platform.
func TestDetectAgentFromPackageManagerShim(t *testing.T) {
	home := t.TempDir()
	writeExec(t, filepath.Join(home, ".volta", "bin", "codex"))
	got := byName(Scan(homes.Home{Dir: home, Username: "tester"}, &proc.Snapshot{Procs: map[int]proc.Process{}}, nil), "codex")
	require.Len(t, got, 1)
	require.Equal(t, filepath.Join(home, ".volta", "bin", "codex"), got[0].BinaryPath)
}

// A mise shim links to mise itself; the row keeps the shim, not the dispatcher.
func TestShimLinkIsNotResolvedToDispatcher(t *testing.T) {
	home := t.TempDir()
	mise := filepath.Join(home, ".local", "bin", "mise")
	writeExec(t, mise)
	shim := filepath.Join(home, ".local", "share", "mise", "shims", "codex")
	require.NoError(t, os.MkdirAll(filepath.Dir(shim), 0o755))
	if err := os.Symlink(mise, shim); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	got := byName(Scan(homes.Home{Dir: home, Username: "tester"}, &proc.Snapshot{Procs: map[int]proc.Process{}}, nil), "codex")
	require.Len(t, got, 1)
	require.Equal(t, shim, got[0].Path)
}
