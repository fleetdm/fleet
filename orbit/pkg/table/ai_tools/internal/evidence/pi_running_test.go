package evidence

import (
	"path/filepath"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/ai_tools/internal/proc"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
	"github.com/stretchr/testify/require"
)

// "pi" also names unrelated programs: only a process that runs from Pi's own
// home makes the candidate running.
func TestPiRunningNeedsItsOwnProcess(t *testing.T) {
	home := t.TempDir()
	h := homes.Home{Dir: home, Username: "u", UID: "501"}
	write(t, filepath.Join(home, ".pi", "agent", "settings.json"), `{}`)
	launcher := filepath.Join(home, ".pi", "agent", "bin", "pi")

	pi := func(snap *proc.Snapshot) *AgentCandidate {
		b := Gather(t.Context(), []homes.Home{h}, snap, map[string]struct{}{"agents": {}}, walks(h))
		for _, c := range AgentCandidates(h, snap, b) {
			if c.Name == "pi" {
				return &c
			}
		}
		return nil
	}

	// A leftover home and an unrelated /usr/bin/pi: no row.
	other := &proc.Snapshot{Procs: map[int]proc.Process{7: {PID: 7, Name: "pi", Exe: "/usr/bin/pi", Cmdline: "pi 100"}}}
	require.Nil(t, pi(other))

	// An installed Pi does not take the unrelated process's PID.
	writeExec(t, launcher)
	got := pi(other)
	require.NotNil(t, got)
	require.Zero(t, got.Running)
	require.Zero(t, got.PID)

	// A sibling directory whose name starts the same is not Pi's home.
	sibling := filepath.Join(home, ".pi", "agent-old", "bin", "pi")
	got = pi(&proc.Snapshot{Procs: map[int]proc.Process{8: {PID: 8, Name: "pi", Exe: sibling, Cmdline: sibling}}})
	require.NotNil(t, got)
	require.Zero(t, got.Running)

	// Pi's own launcher is credited.
	got = pi(&proc.Snapshot{Procs: map[int]proc.Process{9: {PID: 9, Name: "pi", Cmdline: launcher + " chat"}}})
	require.NotNil(t, got)
	require.Equal(t, 1, got.Running)
	require.Equal(t, 9, got.PID)
}
