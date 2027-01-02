package agents

import (
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"testing"
)

// Pi's installer keeps the launcher inside its tool home (~/.pi/agent/bin/pi).
func TestPiManagedInstallIsOneRow(t *testing.T) {
	home := t.TempDir()
	h := homes.Home{Dir: home, Username: "tester"}
	write(t, filepath.Join(home, ".pi", "agent", "settings.json"), `{}`)
	write(t, filepath.Join(home, ".pi", "agent", "install", "managed-install.json"), `{"kind":"pi-managed-install"}`)
	writeExec(t, filepath.Join(home, ".pi", "agent", "bin", "pi"))

	got := scanWithEvidence(t, h)
	require.Len(t, got, 1, "%+v", got)
	require.Equal(t, "pi", got[0].Name)
	require.Equal(t, filepath.Join(home, ".pi", "agent", "bin", "pi"), got[0].BinaryPath)
	require.GreaterOrEqual(t, got[0].Confidence, 40)
}

// An npm install is the catalog row, and Pi's tool home doesn't add a second.
func TestPiNpmInstallIsOneRow(t *testing.T) {
	home := t.TempDir()
	h := homes.Home{Dir: home, Username: "tester"}
	write(t, filepath.Join(home, ".npm-global", "lib", "node_modules", "@earendil-works", "pi-coding-agent", "package.json"),
		`{"name":"@earendil-works/pi-coding-agent","version":"0.70.1"}`)
	write(t, filepath.Join(home, ".pi", "agent", "settings.json"), `{}`)

	got := scanWithEvidence(t, h)
	require.Len(t, got, 1, "%+v", got)
	require.Equal(t, "pi", got[0].Name)
	require.Equal(t, "pi", got[0].Binary)
	require.Equal(t, "0.70.1", got[0].Version)
	require.Equal(t, 100, got[0].Confidence)
}

// "pi" is too common a binary name to be an agent on its own, and a project
// directory called "agent" is not Pi's tool home.
func TestPiNotClaimedFromNameAlone(t *testing.T) {
	home := t.TempDir()
	h := homes.Home{Dir: home, Username: "tester"}
	writeExec(t, filepath.Join(home, ".local", "bin", "pi"))
	write(t, filepath.Join(home, "src", "agent", "AGENTS.md"), "x")
	require.NoError(t, os.MkdirAll(filepath.Join(home, "src", "agent", "skills", "a"), 0o755))

	for _, a := range scanWithEvidence(t, h) {
		require.NotEqual(t, "pi", a.Name, "%+v", a)
	}
}
