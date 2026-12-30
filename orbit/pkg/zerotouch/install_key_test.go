package zerotouch

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/stretchr/testify/require"
)

func TestInstallKey(t *testing.T) {
	dir := t.TempDir()
	none, err := InstallKey(dir, false)
	require.NoError(t, err)
	require.Empty(t, none, "only zero-touch creates a key")

	key, err := InstallKey(dir, true)
	require.NoError(t, err)
	require.Len(t, key, 43, "32 random bytes, base64url without padding")

	for _, create := range []bool{true, false} {
		again, err := InstallKey(dir, create)
		require.NoError(t, err)
		require.Equal(t, key, again, "the install keeps its key across restarts, zero-touch or not")
	}

	other, err := InstallKey(t.TempDir(), true)
	require.NoError(t, err)
	require.NotEqual(t, key, other)

	path := filepath.Join(dir, InstallKeyFileName)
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
	replaced, err := InstallKey(dir, true)
	require.NoError(t, err)
	require.Len(t, replaced, 43)
	require.NotEqual(t, key, replaced)
}

func TestInstallKeyWhenSaved(t *testing.T) {
	// A folder that doesn't exist yet stands in for one that can't be written.
	dir := filepath.Join(t.TempDir(), "orbit")
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = os.Mkdir(dir, 0o700)
	}()
	key, err := InstallKeyWhenSaved(dir, 5*time.Millisecond, time.Minute, nil)
	require.NoError(t, err)
	saved, err := InstallKey(dir, false)
	require.NoError(t, err)
	require.Equal(t, key, saved, "it waits until the key is on disk")

	missing := filepath.Join(t.TempDir(), "missing")
	key, err = InstallKeyWhenSaved(missing, 5*time.Millisecond, 50*time.Millisecond, nil)
	require.Error(t, err, "a failure that doesn't clear ends the wait")
	require.NotErrorIs(t, err, ErrStopped)
	require.Empty(t, key)

	stop := make(chan struct{})
	close(stop)
	enrolled := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(enrolled, constant.OrbitNodeKeyFileName), []byte("node key"), 0o600))
	for _, dir := range []string{missing, t.TempDir(), enrolled} {
		_, err = InstallKeyWhenSaved(dir, time.Minute, time.Hour, stop)
		require.ErrorIs(t, err, ErrStopped, "a stopped service doesn't go on, even with its keys saved: %s", dir)
	}
	for range 20 {
		_, err = InstallKeyWhenSaved(missing, time.Minute, 0, stop)
		require.ErrorIs(t, err, ErrStopped, "a stopped service doesn't go on when its wait ended at the same time")
	}

	// An install that has enrolled doesn't wait: it needs the key only if it has to enroll again. orbit enrolls again over an empty
	// node key file.
	for nodeKey, waits := range map[string]bool{"node key": false, "": true, " \n": true} {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, constant.OrbitNodeKeyFileName), []byte(nodeKey), 0o600))
		require.NoError(t, os.Mkdir(filepath.Join(dir, InstallKeyFileName), 0o700))
		start := time.Now()
		_, err = InstallKeyWhenSaved(dir, 5*time.Millisecond, time.Second, nil)
		require.Error(t, err)
		require.NotErrorIs(t, err, ErrStopped)
		require.Equal(t, waits, time.Since(start) >= time.Second, "node key %q", nodeKey)
	}
}
