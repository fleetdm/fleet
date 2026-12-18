package evidence

import (
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"testing"
)

// On Windows the binary carries an extension; without it a tool home known
// only by its directory scores below the emit floor and is never reported.
func TestToolHomeWindowsBinaryExtension(t *testing.T) {
	orig := binaryExts
	binaryExts = platformBinaryExts("windows")
	t.Cleanup(func() { binaryExts = orig })

	for _, bin := range []string{"hermes.exe", "hermes.cmd"} {
		t.Run(bin, func(t *testing.T) {
			home := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(home, ".hermes", "bin"), 0o755))
			write(t, filepath.Join(home, ".hermes", "config.yaml"), "model: x")
			writeExec(t, filepath.Join(home, ".hermes", "bin", bin))

			h := homes.Home{Dir: home, Username: "u", UID: "S-1-5-21-1"}
			b := &Bundle{ToolHomes: scanToolHomes(h)}
			cands := AgentCandidates(h, nil, b)
			require.Len(t, cands, 1)
			require.Equal(t, "hermes", cands[0].Name)
			require.Equal(t, filepath.Join(home, ".hermes", "bin", bin), cands[0].BinaryPath)
			require.True(t, cands[0].Signals.Has("binary"))
		})
	}
}
