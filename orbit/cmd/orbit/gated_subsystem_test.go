package main

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fakeSubsystem struct {
	executed    atomic.Bool
	interrupted atomic.Bool
	stop        chan struct{}
}

func newFakeSubsystem() *fakeSubsystem { return &fakeSubsystem{stop: make(chan struct{})} }

func (f *fakeSubsystem) Execute() error {
	f.executed.Store(true)
	<-f.stop
	return nil
}

func (f *fakeSubsystem) Interrupt(error) {
	if f.interrupted.CompareAndSwap(false, true) {
		close(f.stop)
	}
}

func TestGatedSubsystem(t *testing.T) {
	execute := func(g *gatedSubsystem) <-chan error {
		done := make(chan error, 1)
		go func() { done <- g.Execute() }()
		return done
	}

	t.Run("starts once ready", func(t *testing.T) {
		var ready atomic.Bool
		s := newFakeSubsystem()
		g := newGatedSubsystem("osqueryd runner", s, ready.Load, time.Millisecond)
		done := execute(g)

		require.Never(t, s.executed.Load, 20*time.Millisecond, time.Millisecond, "waits while orbit isn't enrolled")
		ready.Store(true)
		require.Eventually(t, s.executed.Load, time.Second, time.Millisecond)

		g.Interrupt(errors.New("stop"))
		require.NoError(t, <-done)
		require.True(t, s.interrupted.Load())
	})

	t.Run("interrupted before it's ready", func(t *testing.T) {
		s := newFakeSubsystem()
		g := newGatedSubsystem("osqueryd extension runner", s, func() bool { return false }, time.Millisecond)
		done := execute(g)

		g.Interrupt(errors.New("stop"))
		require.NoError(t, <-done)
		require.False(t, s.executed.Load())
		require.False(t, s.interrupted.Load(), "the extension runner's Interrupt would wait for an Execute that never ran")
	})

	t.Run("interrupted as it becomes ready", func(t *testing.T) {
		s := newFakeSubsystem()
		var g *gatedSubsystem
		ready := func() bool {
			g.Interrupt(errors.New("stop"))
			return true
		}
		g = newGatedSubsystem("osqueryd runner", s, ready, time.Millisecond)

		select {
		case err := <-execute(g):
			require.NoError(t, err)
		case <-time.After(time.Second):
			t.Fatal("Execute didn't return")
		}
		require.False(t, s.executed.Load(), "a subsystem started now would never get the Interrupt")
	})
}

func TestZeroTouchOsqueryReady(t *testing.T) {
	no := func() bool { return false }
	yes := func() bool { return true }
	nodeKey := filepath.Join(t.TempDir(), "secret-orbit-node-key.txt")

	require.False(t, zeroTouchOsqueryReady(nodeKey, no, no)(), "no node key yet")
	require.True(t, zeroTouchOsqueryReady(nodeKey, yes, no)())
	require.True(t, zeroTouchOsqueryReady(nodeKey, no, yes)(), "zero-touch ended without enrolling")

	require.NoError(t, os.WriteFile(nodeKey, []byte(" \n"), 0o600))
	require.False(t, zeroTouchOsqueryReady(nodeKey, no, no)(), "orbit enrolls again over a blank key")
	require.NoError(t, os.WriteFile(nodeKey, []byte("key\n"), 0o600))
	require.True(t, zeroTouchOsqueryReady(nodeKey, no, no)(), "enrolled before a restart")
}
