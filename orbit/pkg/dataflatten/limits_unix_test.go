//go:build !windows

package dataflatten

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestReadFileLimitedFIFODoesNotBlock(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "fifo")
	require.NoError(t, syscall.Mkfifo(path, 0o600))

	errc := make(chan error, 1)
	go func() {
		_, err := ReadFileLimited(path, MaxFileSize)
		errc <- err
	}()
	select {
	case err := <-errc:
		require.ErrorContains(t, err, "is not a regular file")
	case <-time.After(5 * time.Second):
		t.Fatal("ReadFileLimited blocked on a FIFO with no writer")
	}
}
