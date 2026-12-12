//go:build !windows

package fsutil

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWithinRefusesLinksOutOfDir(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret")
	require.NoError(t, os.WriteFile(secret, []byte("s"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "real"), 0o755))
	inside := filepath.Join(dir, "real", "f")
	require.NoError(t, os.WriteFile(inside, []byte("ok"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "dirlink")))
	require.NoError(t, os.Symlink(secret, filepath.Join(dir, "filelink")))
	require.NoError(t, os.Symlink("real", filepath.Join(dir, "inlink")))
	require.NoError(t, os.Symlink(inside, filepath.Join(dir, "infilelink")))
	require.NoError(t, os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "abslink")))

	b, err := ReadFileWithin(dir, inside, 1)
	require.NoError(t, err)
	require.Equal(t, "o", string(b), "read is limited")
	require.NotEmpty(t, SHA256Within(dir, inside, nil))
	// A link that stays inside dir is followed.
	require.Equal(t, SHA256(inside), SHA256Within(dir, filepath.Join(dir, "inlink", "f"), nil))
	require.Equal(t, SHA256(inside), SHA256Within(dir, filepath.Join(dir, "abslink", "f"), nil), "absolute link inside dir")

	for _, p := range []string{
		filepath.Join(dir, "dirlink", "secret"), // a directory on the way is a link
		filepath.Join(dir, "filelink"),          // the file is a link
		filepath.Join(dir, "infilelink"),        // the file is a link, also when it stays inside
		secret,                                  // not under dir at all
		filepath.Join(dir, "real"),              // not a regular file
	} {
		_, err := ReadFileWithin(dir, p, 10)
		require.Error(t, err, p)
		require.Empty(t, SHA256Within(dir, p, nil), p)
	}

	require.Empty(t, SHA256Within(dir, inside, func(os.FileInfo) bool { return false }))
}

func TestOwnerChecks(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "f")
	require.NoError(t, os.WriteFile(f, nil, 0o600))
	link := filepath.Join(dir, "l")
	require.NoError(t, os.Symlink(f, link))
	fi, err := os.Stat(f)
	require.NoError(t, err)
	require.True(t, SameOwner(link, fi))
	require.False(t, SameOwner(filepath.Join(dir, "missing"), fi))

	if os.Getuid() != 0 {
		require.False(t, RootControlled(f), "a file in a user's directory")
	}
	require.True(t, RootControlled("/usr/bin/env"), "a system binary")
	require.False(t, RootControlled(filepath.Join(dir, "missing")))
	rootFI, err := os.Stat("/")
	require.NoError(t, err)
	if os.Getuid() != 0 {
		require.False(t, SameOwner(link, rootFI))
	}
}
