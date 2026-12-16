//go:build windows

package zerotouch

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// The sign-in screen check reads both lists to their end, so an error at the end of a list must mean a real failure.
func TestProcessAndModuleLists(t *testing.T) {
	pid := uint32(os.Getpid()) //nolint:gosec // process IDs fit in 32 bits on Windows
	var session uint32
	require.NoError(t, windows.ProcessIdToSessionId(pid, &session))
	exe, err := os.Executable()
	require.NoError(t, err)

	pids, err := processesInSession(filepath.Base(exe), session)
	require.NoError(t, err)
	require.Contains(t, pids, pid)
	pids, err = processesInSession("not-a-running-process.exe", session)
	require.NoError(t, err)
	require.Empty(t, pids)

	loaded, err := moduleLoaded(pid, "KERNEL32")
	require.NoError(t, err)
	require.True(t, loaded)
	loaded, err = moduleLoaded(pid, "not-a-loaded-module")
	require.NoError(t, err)
	require.False(t, loaded)
}
