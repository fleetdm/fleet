//go:build windows

package entratoken

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// TestRunAsUserChild is the child process of TestRunAsUser, which starts this test binary with a
// mode after "--". Run normally, it does nothing.
func TestRunAsUserChild(t *testing.T) {
	args := flag.Args()
	if len(args) == 0 {
		return
	}
	switch args[0] {
	case "print":
		fmt.Println("a log line")
		fmt.Println("h.p.s")
		fmt.Fprintln(os.Stderr, "stderr line")
		os.Exit(0)
	case "fail":
		fmt.Fprintln(os.Stderr, "why it failed")
		os.Exit(3)
	case "flood":
		fmt.Print(strings.Repeat("x", 4*maxChildOutput))
		os.Exit(0)
	case "hang":
		time.Sleep(time.Hour)
	case "close-and-hang":
		os.Stdout.Close()
		os.Stderr.Close()
		time.Sleep(time.Hour)
	}
}

func TestRunAsUser(t *testing.T) {
	// The test can't get another user's token, so it runs the child as its own user.
	var self windows.Token
	require.NoError(t, windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &self))
	var token windows.Token
	err := windows.DuplicateTokenEx(self, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &token)
	self.Close()
	require.NoError(t, err)
	t.Cleanup(func() { token.Close() })
	exe, err := os.Executable()
	require.NoError(t, err)
	run := func(ctx context.Context, mode string) ([]byte, []byte, error) {
		return runAsUser(ctx, token, exe, []string{"-test.run=^TestRunAsUserChild$", "--", mode})
	}

	t.Run("returns stdout and stderr", func(t *testing.T) {
		stdout, stderr, err := run(t.Context(), "print")
		require.NoError(t, err)
		require.Equal(t, "a log line\nh.p.s\n", string(stdout))
		require.Equal(t, "stderr line\n", string(stderr))
	})

	t.Run("fails with the exit code and keeps stderr", func(t *testing.T) {
		_, stderr, err := run(t.Context(), "fail")
		require.ErrorContains(t, err, "exit code 3")
		require.Equal(t, "why it failed\n", string(stderr))
	})

	t.Run("keeps at most maxChildOutput without blocking the child", func(t *testing.T) {
		stdout, _, err := run(t.Context(), "flood")
		require.NoError(t, err)
		require.Len(t, stdout, maxChildOutput)
	})

	t.Run("stops the child when the context ends", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		start := time.Now()
		_, _, err := run(ctx, "hang")
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Less(t, time.Since(start), 30*time.Second)
	})

	t.Run("stops a child that closed its output when the context ends", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		errc := make(chan error, 1)
		go func() {
			_, _, err := run(ctx, "close-and-hang")
			errc <- err
		}()
		select {
		case err := <-errc:
			require.ErrorIs(t, err, context.DeadlineExceeded)
		case <-time.After(30 * time.Second):
			t.Fatal("runAsUser kept waiting for the child after the context ended")
		}
	})
}
