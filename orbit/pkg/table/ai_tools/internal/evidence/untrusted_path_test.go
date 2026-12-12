package evidence

import (
	"os"
	"os/user"
	"path/filepath"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/ai_tools/internal/proc"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/fsutil"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
	"github.com/stretchr/testify/require"
)

// A marker directory in a project can be a link out of the home.
func TestMarkerReadStaysInsideHome(t *testing.T) {
	home, outside := t.TempDir(), t.TempDir()
	write(t, filepath.Join(outside, "settings.json"), `{"mcpServers":{}}`)
	write(t, filepath.Join(home, "real", ".claude", "settings.json"), `{"mcpServers":{}}`)
	rel := filepath.Join(".claude", "settings.json")
	require.True(t, markerMentionsMCP(fsutil.WalkedDir{Path: filepath.Join(home, "real"), Home: home}, rel))

	require.NoError(t, os.MkdirAll(filepath.Join(home, "project"), 0o755))
	if err := os.Symlink(outside, filepath.Join(home, "project", ".claude")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.False(t, markerMentionsMCP(fsutil.WalkedDir{Path: filepath.Join(home, "project"), Home: home}, rel))
}

// A process counts for a home's candidate only when that home's account runs
// it. Accounts are compared by id, so two accounts with the same name differ.
func TestAgentCandidateIgnoresOtherUsersProcess(t *testing.T) {
	ids := map[string]string{"root": "0", "alice": "501", `CORP\alice`: "S-1-5-21-1", `MACHINE\alice`: "S-1-5-21-2"}
	old := accountID
	accountID = func(name string) string { return ids[name] }
	t.Cleanup(func() { accountID = old })

	home := t.TempDir()
	write(t, filepath.Join(home, ".grok", "config.json"), `{}`)
	writeExec(t, filepath.Join(home, ".grok", "bin", "grok"))

	pid := func(homeUID, owner string) int {
		h := homes.Home{Dir: home, Username: "alice", UID: homeUID}
		snap := &proc.Snapshot{Procs: map[int]proc.Process{99: {PID: 99, Name: "grok", Username: owner}}}
		b := Gather(t.Context(), []homes.Home{h}, snap, map[string]struct{}{"agents": {}}, walks(h))
		for _, c := range AgentCandidates(h, snap, b) {
			if c.Name == "grok" {
				return c.PID
			}
		}
		t.Fatal("grok candidate missing")
		return 0
	}
	require.Zero(t, pid("501", "root"))
	require.Equal(t, 99, pid("501", "alice"))
	require.Equal(t, 99, pid("S-1-5-21-1", `CORP\alice`))
	require.Zero(t, pid("S-1-5-21-1", `MACHINE\alice`), "same name, different account")
	require.Equal(t, 99, pid("501", "nobody-knows"), "owner not resolved")
	require.Equal(t, 99, pid("501", ""), "owner unknown")
}

func TestAccountIDResolvesCurrentUser(t *testing.T) {
	cur, err := user.Current()
	require.NoError(t, err)
	require.Equal(t, cur.Uid, accountID(cur.Username))
	require.Empty(t, accountID(""))
	require.Empty(t, accountID("no-such-account-ai-tools-test"))
}
