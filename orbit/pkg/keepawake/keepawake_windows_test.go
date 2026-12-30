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
	// section returns the part of the list under a heading such as "SYSTEM:", up to the next heading.
	section := func(list, heading string) string {
		_, rest, found := strings.Cut(list, heading+":\n")
		require.True(t, found, list)
		body, _, _ := strings.Cut(rest, ":\n")
		return body
	}
	release, err := acquire(reason)
	require.NoError(t, err)
	held, err := powerRequests()
	release()
	if err != nil {
		t.Skipf("powercfg /requests needs an elevated process: %v: %s", err, held)
	}
	require.Contains(t, section(held, "SYSTEM"), reason)
	require.NotContains(t, section(held, "DISPLAY"), reason)
	afterRelease, err := powerRequests()
	require.NoError(t, err)
	require.NotContains(t, afterRelease, reason)
}
