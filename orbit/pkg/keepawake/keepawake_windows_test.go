//go:build windows

package keepawake

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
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
	// Whether a service's session (0) may ask for the display is the open question this log helps answer.
	var session uint32
	require.NoError(t, windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session))
	t.Logf("running in session %d", session)
	for _, display := range []bool{false, true} {
		t.Run(fmt.Sprintf("display %t", display), func(t *testing.T) {
			release, err := acquire(reason, display)
			require.NoError(t, err)
			held, err := powerRequests()
			release()
			if err != nil {
				t.Skipf("powercfg /requests needs an elevated process: %v: %s", err, held)
			}
			require.Contains(t, section(held, "SYSTEM"), reason)
			require.Equal(t, display, strings.Contains(section(held, "DISPLAY"), reason), held)
			afterRelease, err := powerRequests()
			require.NoError(t, err)
			require.NotContains(t, afterRelease, reason)
		})
	}
}
