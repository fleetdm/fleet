//go:build !windows

package packaging

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Windows has no Unix file modes, and its links need a privilege.
func TestWriteWindowsZeroTouchFolderReplacesFiles(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "kit")
	require.NoError(t, os.Mkdir(folder, 0o755))
	outside := filepath.Join(dir, "outside")
	require.NoError(t, os.WriteFile(outside, []byte("not ours"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(folder, windowsZeroTouchPackageFile), []byte("old"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(folder, windowsZeroTouchAnswerFile)))
	require.NoError(t, os.WriteFile(filepath.Join(folder, windowsZeroTouchScriptFile), []byte("old"), 0o644))

	require.NoError(t, writeWindowsZeroTouchFolder(folder, []byte("not a real msi"), ArchAmd64))
	for _, name := range []string{windowsZeroTouchPackageFile, windowsZeroTouchAnswerFile, windowsZeroTouchScriptFile} {
		info, err := os.Lstat(filepath.Join(folder, name))
		require.NoError(t, err)
		assert.True(t, info.Mode().IsRegular(), name)
		assert.Equal(t, fs.FileMode(0o600), info.Mode().Perm(), name)
	}
	b, err := os.ReadFile(outside)
	require.NoError(t, err)
	assert.Equal(t, "not ours", string(b), "a link's target is left alone")
}
