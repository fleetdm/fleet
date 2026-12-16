package main

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	fleetclient "github.com/fleetdm/fleet/v4/client"
	"github.com/fleetdm/fleet/v4/server/fleet"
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

type pollingReceiver struct{ frequent bool }

func (pollingReceiver) Run(*fleet.OrbitConfig) error { return nil }

func (p pollingReceiver) NeedsFrequentPolling() bool { return p.frequent }

func (pollingReceiver) QuietNotifications(n *fleet.OrbitConfigNotifications) {
	n.WindowsMDMSyncRequest = false
}

func TestGatedReceiver(t *testing.T) {
	t.Run("runs once ready", func(t *testing.T) {
		var ready atomic.Bool
		var got []*fleet.OrbitConfig
		inner := fleet.OrbitConfigReceiverFunc(func(cfg *fleet.OrbitConfig) error {
			got = append(got, cfg)
			return errors.New("inner failed")
		})
		g := &gatedReceiver{name: "scripts receiver", r: inner, ready: ready.Load}

		cfg := &fleet.OrbitConfig{}
		require.NoError(t, g.Run(cfg))
		require.NoError(t, g.Run(cfg))
		require.Empty(t, got, "nothing runs while Fleet doesn't hold the host")

		ready.Store(true)
		require.EqualError(t, g.Run(cfg), "inner failed")
		require.Equal(t, []*fleet.OrbitConfig{cfg}, got)
	})

	t.Run("passes the poll interval questions through", func(t *testing.T) {
		// The orbit client asks every receiver, gate open or not.
		closed := func() bool { return false }
		for _, frequent := range []bool{true, false} {
			var g fleet.OrbitConfigReceiver = &gatedReceiver{r: pollingReceiver{frequent: frequent}, ready: closed}
			p, ok := g.(fleetclient.FrequentPoller)
			require.True(t, ok)
			require.Equal(t, frequent, p.NeedsFrequentPolling())
			q, ok := g.(fleetclient.NotificationQuieter)
			require.True(t, ok)
			n := fleet.OrbitConfigNotifications{WindowsMDMSyncRequest: true}
			q.QuietNotifications(&n)
			require.False(t, n.WindowsMDMSyncRequest)
		}

		plain := &gatedReceiver{r: fleet.OrbitConfigReceiverFunc(func(*fleet.OrbitConfig) error { return nil }), ready: closed}
		require.False(t, plain.NeedsFrequentPolling())
		n := fleet.OrbitConfigNotifications{WindowsMDMSyncRequest: true}
		plain.QuietNotifications(&n)
		require.True(t, n.WindowsMDMSyncRequest)
	})
}

func TestZeroTouchHoldsSignInScreen(t *testing.T) {
	no := func() bool { return false }
	yes := func() bool { return true }

	require.False(t, zeroTouchHoldsSignInScreen(false, no), "not a zero-touch device")
	require.False(t, zeroTouchHoldsSignInScreen(true, nil), "zero-touch didn't start")
	require.True(t, zeroTouchHoldsSignInScreen(true, no))
	require.False(t, zeroTouchHoldsSignInScreen(true, yes), "zero-touch released the sign-in screen")
}

type receiverList []fleet.OrbitConfigReceiver

func (l *receiverList) RegisterConfigReceiver(cr fleet.OrbitConfigReceiver) { *l = append(*l, cr) }

func TestHostManagementGate(t *testing.T) {
	holding := func() bool { return false }
	cases := []struct {
		name  string
		gate  *hostManagementGate
		scope workScope
		gated bool
	}{
		{"host management waits while the gate is closed", &hostManagementGate{ready: holding}, hostManagement, true},
		{"agent self-management runs while the gate is closed", &hostManagementGate{ready: holding}, agentSelfManagement, false},
		{"gate not set", &hostManagementGate{}, hostManagement, false},
		{"no gate", nil, hostManagement, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var receivers receiverList
			inner := fleet.OrbitConfigReceiverFunc(func(*fleet.OrbitConfig) error { return nil })
			registerConfigReceiver(&receivers, tc.gate, "test receiver", inner, tc.scope)
			require.Len(t, receivers, 1)
			_, gated := receivers[0].(*gatedReceiver)
			require.Equal(t, tc.gated, gated)
		})
	}
}
