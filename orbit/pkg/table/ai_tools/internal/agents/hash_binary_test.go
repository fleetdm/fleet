//go:build !windows

package agents

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A package manager's tree that a user owns (Homebrew) is followed only to
// that user's files inside the same tree.
func TestHashBinaryStaysInsideUserOwnedPrefix(t *testing.T) {
	prefix, outside := t.TempDir(), t.TempDir()
	old := systemBinPrefixes
	systemBinPrefixes = []string{prefix + string(filepath.Separator)}
	t.Cleanup(func() { systemBinPrefixes = old })

	writeExec(t, filepath.Join(prefix, "Cellar", "claude", "1.0", "claude"))
	writeExec(t, filepath.Join(outside, "secret"))
	bin := filepath.Join(prefix, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	require.NoError(t, os.Symlink("../Cellar/claude/1.0/claude", filepath.Join(bin, "claude")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret"), filepath.Join(bin, "codex")))
	require.NoError(t, os.Symlink(outside, filepath.Join(prefix, "Cellar", "out")))
	require.NoError(t, os.Symlink("../Cellar/out/secret", filepath.Join(bin, "gemini")))

	require.NotEmpty(t, hashBinary(filepath.Join(bin, "claude")), "the manager's own link")
	require.Empty(t, hashBinary(filepath.Join(bin, "codex")), "link to a file outside the prefix")
	require.Empty(t, hashBinary(filepath.Join(bin, "gemini")), "link that leaves the prefix through a directory link")
	require.Empty(t, hashBinary(filepath.Join(bin, "missing")))

	// Outside any system prefix nothing is followed.
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret"), filepath.Join(outside, "link")))
	require.Empty(t, hashBinary(filepath.Join(outside, "link")))
	require.NotEmpty(t, hashBinary(filepath.Join(outside, "secret")))
}

// A binary that root alone controls is hashed as before.
func TestHashBinaryRootControlled(t *testing.T) {
	require.NotEmpty(t, hashBinary("/usr/bin/env"))
}
