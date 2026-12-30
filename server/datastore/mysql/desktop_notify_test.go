package mysql

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/stretchr/testify/require"
)

type captureDesktopNotifier struct {
	fleet.AgentCheckInNotifier
	mu    sync.Mutex
	calls [][]uint
}

func (c *captureDesktopNotifier) NotifyDesktopHosts(ctx context.Context, hostIDs []uint, reason string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if reason != fleet.AgentWSReasonPolicy {
		panic("unexpected reason " + reason)
	}
	c.calls = append(c.calls, slices.Clone(hostIDs))
	return nil
}

// take returns the notifications so far and clears them.
func (c *captureDesktopNotifier) take() [][]uint {
	c.mu.Lock()
	defer c.mu.Unlock()
	calls := c.calls
	c.calls = nil
	return calls
}

func TestDesktopNotifyPolicyResults(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	notifier := &captureDesktopNotifier{}
	ds.WithDesktopNotifier(notifier)
	defer ds.WithDesktopNotifier(nil)

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	host := test.NewHost(t, ds, "desktop-notify", "", "desktop-notify-key", "desktop-notify-uuid", time.Now())
	p1, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{Name: "p1", Query: "select 1;"})
	require.NoError(t, err)
	p2, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{Name: "p2", Query: "select 2;"})
	require.NoError(t, err)
	require.NotNil(t, p1)
	require.NotNil(t, p2)

	record := func(results map[uint]*bool) {
		t.Helper()
		_, err := ds.RecordPolicyQueryExecutions(ctx, host, results, time.Now(), false, nil)
		require.NoError(t, err)
	}
	nudged := [][]uint{{host.ID}}

	for _, step := range []struct {
		name    string
		results map[uint]*bool
		want    [][]uint
	}{
		{"first run passing", map[uint]*bool{p1.ID: new(true), p2.ID: new(true)}, nil},
		{"unchanged", map[uint]*bool{p1.ID: new(true), p2.ID: new(true)}, nil},
		{"pass to fail", map[uint]*bool{p1.ID: new(false), p2.ID: new(true)}, nudged},
		{"still failing", map[uint]*bool{p1.ID: new(false), p2.ID: new(true)}, nil},
		{"fail to didn't run", map[uint]*bool{p1.ID: nil, p2.ID: new(true)}, nudged},
		{"didn't run to pass", map[uint]*bool{p1.ID: new(true), p2.ID: new(true)}, nil},
		{"pass to didn't run", map[uint]*bool{p1.ID: new(true), p2.ID: nil}, nil},
		{"didn't run to fail", map[uint]*bool{p1.ID: new(true), p2.ID: new(false)}, nudged},
		{"fail to pass", map[uint]*bool{p1.ID: new(true), p2.ID: new(true)}, nudged},
		{"fail again", map[uint]*bool{p1.ID: new(true), p2.ID: new(false)}, nudged},
		// p2 no longer reported: its failing row is stale, but the count only
		// drops if the caller deletes it.
		{"failing policy out of scope", map[uint]*bool{p1.ID: new(true)}, nil},
	} {
		record(step.results)
		require.Equal(t, step.want, notifier.take(), step.name)
	}

	// Deleting the failing stale row drops the count; deleting a passing one
	// doesn't.
	require.NoError(t, ds.ClearHostPolicyMembershipForPolicies(ctx, host.ID, []uint{p2.ID}))
	require.Equal(t, nudged, notifier.take())
	require.NoError(t, ds.ClearHostPolicyMembershipForPolicies(ctx, host.ID, []uint{p1.ID}))
	require.Nil(t, notifier.take())

	// A new host's first failing result changes its count from 0.
	host2 := test.NewHost(t, ds, "desktop-notify-2", "", "desktop-notify-key-2", "desktop-notify-uuid-2", time.Now())
	_, err = ds.RecordPolicyQueryExecutions(ctx, host2, map[uint]*bool{p1.ID: new(false)}, time.Now(), false, nil)
	require.NoError(t, err)
	require.Equal(t, [][]uint{{host2.ID}}, notifier.take())
}
