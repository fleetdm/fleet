package main

import (
	"errors"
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

		time.Sleep(20 * time.Millisecond)
		require.False(t, s.executed.Load(), "waits while orbit isn't enrolled")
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
}
