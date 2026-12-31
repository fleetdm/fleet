//go:build windows

package keepawake

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestAcquire holds a real power request and reads it back from Windows.
func TestAcquire(t *testing.T) {
	const reason = "fleetd keepawake test request"
	// powerRequests returns Windows' list of power requests, which only an elevated process may read.
	powerRequests := func() (string, error) {
		out, err := exec.Command("powercfg", "/requests").CombinedOutput()
		return strings.ReplaceAll(string(out), "\r\n", "\n"), err
	}
	first, err := acquire(reason)
	require.NoError(t, err)
	// As when fleetd takes the request anew: the second one alone keeps the computer awake.
	release, err := acquire(reason)
	require.NoError(t, err)
	first()
	held, err := powerRequests()
	release()
	if err != nil {
		t.Skipf("powercfg /requests needs an elevated process: %v: %s", err, held)
	}
	// The reason is listed under the SYSTEM heading, before the next heading.
	_, system, found := strings.Cut(held, "SYSTEM:\n")
	require.True(t, found, held)
	system, _, _ = strings.Cut(system, ":\n")
	require.Contains(t, system, reason)
	afterRelease, err := powerRequests()
	require.NoError(t, err)
	require.NotContains(t, afterRelease, reason)
}
