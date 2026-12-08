package evidence

import (
	"fmt"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A harness the catalog doesn't list is found by the shape of its home.
func TestUnknownToolHomeByShape(t *testing.T) {
	home := t.TempDir()
	h := homes.Home{Dir: home, Username: "u", UID: "501"}
	// ~/.acme: skills + sessions. ~/.zed/agent: nested, MCP config + instructions.
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".acme", "skills", "review"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".acme", "sessions"), 0o755))
	write(t, filepath.Join(home, ".zeta", "agent", "mcp.json"), `{"mcpServers":{}}`)
	write(t, filepath.Join(home, ".zeta", "agent", "AGENTS.md"), "x")
	// ~/.config/omega: XDG layout.
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".config", "omega", "skills", "a"), 0o755))
	write(t, filepath.Join(home, ".config", "omega", "agent.yaml"), "x")

	// Not agent homes: one marker only, a cache, and a link out of the home.
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".mozilla", "sessions"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".cache", "x", "skills", "a"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".cache", "x", "sessions"), 0o755))
	outside := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(outside, "skills", "a"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(outside, "sessions"), 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(home, ".linked")))

	b := Gather(t.Context(), []homes.Home{h}, nil, map[string]struct{}{"agents": {}}, walks(h))
	var names []string
	for _, c := range AgentCandidates(h, nil, b) {
		names = append(names, c.Name)
		require.True(t, c.Signals.Has("workspace_shape"), "%+v", c)
	}
	slices.Sort(names)
	require.Equal(t, []string{"acme", "omega", "zeta"}, names)
}

func TestUnknownToolHomesBounded(t *testing.T) {
	home := t.TempDir()
	for i := range maxToolHomeCandidates + 50 {
		require.NoError(t, os.MkdirAll(filepath.Join(home, fmt.Sprintf(".d%03d", i), "sub"), 0o755))
	}
	require.LessOrEqual(t, len(unknownToolHomes(home)), maxToolHomeCandidates)
}
