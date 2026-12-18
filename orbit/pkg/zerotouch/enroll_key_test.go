package zerotouch

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/stretchr/testify/require"
)

func TestEnrollKey(t *testing.T) {
	dir := t.TempDir()
	none, err := EnrollKey(dir, false)
	require.NoError(t, err)
	require.Empty(t, none, "only zero-touch creates a key")

	key, err := EnrollKey(dir, true)
	require.NoError(t, err)
	require.Len(t, key, 43, "32 random bytes, base64url without padding")

	for _, create := range []bool{true, false} {
		again, err := EnrollKey(dir, create)
		require.NoError(t, err)
		require.Equal(t, key, again, "the install keeps its key across restarts, zero-touch or not")
	}

	other, err := EnrollKey(t.TempDir(), true)
	require.NoError(t, err)
	require.NotEqual(t, key, other)

	path := filepath.Join(dir, EnrollKeyFileName)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(constant.DefaultFileMode), info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temporary file is left behind")

	// An empty file, for example from a disk that filled up, gets a new key.
	require.NoError(t, os.WriteFile(path, []byte("\n"), 0o600))
	replaced, err := EnrollKey(dir, true)
	require.NoError(t, err)
	require.Len(t, replaced, 43)
	require.NotEqual(t, key, replaced)
}
