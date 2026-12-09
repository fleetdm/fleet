package evidence

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/ai_tools/internal/proc"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
	"github.com/stretchr/testify/require"
)

// A marker directory in a project can be a link out of the home.
func TestFileMentionsMCPStaysInsideHome(t *testing.T) {
	home, outside := t.TempDir(), t.TempDir()
	write(t, filepath.Join(outside, "settings.json"), `{"mcpServers":{}}`)
	write(t, filepath.Join(home, "real", ".claude", "settings.json"), `{"mcpServers":{}}`)
	require.True(t, fileMentionsMCP(home, filepath.Join(home, "real", ".claude", "settings.json")))

	require.NoError(t, os.MkdirAll(filepath.Join(home, "project"), 0o755))
	if err := os.Symlink(outside, filepath.Join(home, "project", ".claude")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.False(t, fileMentionsMCP(home, filepath.Join(home, "project", ".claude", "settings.json")))
}

// A process counts for a home's candidate only when that home's user runs it.
func TestAgentCandidateIgnoresOtherUsersProcess(t *testing.T) {
	home := t.TempDir()
	h := homes.Home{Dir: home, Username: "alice", UID: "501"}
	write(t, filepath.Join(home, ".grok", "config.json"), `{}`)
	writeExec(t, filepath.Join(home, ".grok", "bin", "grok"))

	grok := func(owner string) AgentCandidate {
		snap := &proc.Snapshot{Procs: map[int]proc.Process{99: {PID: 99, Name: "grok", Username: owner}}}
		b := Gather(t.Context(), []homes.Home{h}, snap, map[string]struct{}{"agents": {}}, walks(h))
		for _, c := range AgentCandidates(h, snap, b) {
			if c.Name == "grok" {
				return c
			}
		}
		t.Fatal("grok candidate missing")
		return AgentCandidate{}
	}
	require.Zero(t, grok("root").Running)
	require.Zero(t, grok("root").PID)
	require.Equal(t, 99, grok("alice").PID)
	require.Equal(t, 99, grok(`CORP\Alice`).PID, "Windows reports DOMAIN\\account")
	require.Equal(t, 99, grok("").PID, "owner unknown")
}
