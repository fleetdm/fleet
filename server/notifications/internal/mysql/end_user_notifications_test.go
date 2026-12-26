package mysql

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/notifications/api"
	platform_errors "github.com/fleetdm/fleet/v4/server/platform/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEndUserNotifications(t *testing.T) {
	env := newTestEnv(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, env *testEnv)
	}{
		{"NewAndGet", testNewAndGetEndUserNotification},
		{"AwaitingDisplay", testGetNotificationAwaitingDisplay},
		{"AwaitingDisplayScope", testGetNotificationAwaitingDisplayScope},
		{"ExpiryClamp", testNewEndUserNotificationExpiryClamp},
		{"RescheduleAwaitingDispatch", testRescheduleEndUserNotificationsAwaitingDispatch},
		{"ListToDispatch", testListEndUserNotificationsToDispatch},
		{"ListHostNotifications", testListHostEndUserNotifications},
		{"SetDispatched", testSetEndUserNotificationsDispatched},
		{"DeferForHosts", testDeferEndUserNotificationsForHosts},
		{"Expire", testExpireEndUserNotifications},
		{"DeleteExpired", testDeleteExpiredEndUserNotifications},
		{"DeleteExpiredLimit", testDeleteExpiredEndUserNotificationsLimit},
		{"Verify", testVerifyEndUserNotification},
		{"Delay", testDelayEndUserNotification},
		{"ActOn", testActOnEndUserNotification},
		{"SetStatus", testSetEndUserNotificationStatus},
		{"SetPayload", testSetEndUserNotificationPayload},
		{"FailForHost", testFailEndUserNotificationsForHost},
		{"Outcome", testSetEndUserNotificationOutcome},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer env.TruncateTables(t)
			c.fn(t, env)
		})
	}
}

// newDarwinHost creates a darwin host with orbit info, so it's eligible for dispatch.
func newDarwinHost(t *testing.T, env *testEnv, name string, withOrbitInfo bool) uint {
	hostID := env.InsertHost(t, name, "darwin")
	if withOrbitInfo {
		env.InsertHostOrbitInfo(t, hostID)
	}
	return hostID
}

// newHostNotification gives the host a notification, then moves that
// notification to the state the test needs, since every notification starts out
// pending, unsent and never displayed. A displayed notification gets a
// displayed_at, and attempts is how many times Fleet has tried to send it.
func newHostNotification(t *testing.T, env *testEnv, hostID uint, kind string, status string, attempts uint, displayed bool) string {
	t.Helper()
	ctx := t.Context()
	expiresAt := time.Now().UTC().Add(time.Hour)

	created, err := env.ds.NewEndUserNotification(ctx, &api.EndUserNotification{
		HostID: hostID, Kind: kind, Payload: []byte(`{}`), ExpiresAt: &expiresAt,
	})
	require.NoError(t, err)

	var displayedAt *time.Time
	if displayed {
		displayedAt = new(time.Now().UTC())
	}
	_, err = env.db.ExecContext(ctx,
		`UPDATE notifications_end_user SET status = ?, attempt_count = ?, displayed_at = ? WHERE uuid = ?`,
		status, attempts, displayedAt, created.UUID)
	require.NoError(t, err)
	return created.UUID
}

// When an app on a host needs patching, Fleet either adds that app to a
// notification the host already has, or creates a new notification for the app.
// GetNotificationAwaitingDisplay is what decides, and it only returns a
// notification the end user has not seen. So an app that needs patching after a
// notification is already on the end user's screen gets a new notification, and
// still gets a full hour of notice, rather than appearing in a notification the
// end user is part way through reading.
func testGetNotificationAwaitingDisplay(t *testing.T, env *testEnv) {
	ctx := t.Context()

	cases := []struct {
		name string
		// the notification the host already has, none if the status is empty
		hostNotificationStatus    string
		hostNotificationAttempts  uint
		hostNotificationDisplayed bool
		// past its expiry but not yet swept, so its status is still pending
		hostNotificationPastExpiry bool

		wantNewNotificationForTheApp bool
	}{
		{
			name:                         "an app on a host with no notification gets a new notification",
			wantNewNotificationForTheApp: true,
		},
		{
			name:                   "an app is added to a notification Fleet has not sent to the host yet",
			hostNotificationStatus: api.EndUserNotificationPending,
		},
		{
			// Fleet marks a notification dispatched when it queues the script,
			// up to a minute before Fleet Desktop puts the notification on screen
			name:                     "an app is added to a notification Fleet sent but the end user has not seen",
			hostNotificationStatus:   api.EndUserNotificationDispatched,
			hostNotificationAttempts: 1,
		},
		{
			// the attempt failed, so Fleet will send the notification again and
			// the end user still has not seen anything
			name:                     "an app is added to a notification waiting on another send attempt",
			hostNotificationStatus:   api.EndUserNotificationPending,
			hostNotificationAttempts: 1,
		},
		{
			name:                         "an app is not added to a notification the end user is already reading",
			hostNotificationStatus:       api.EndUserNotificationDispatched,
			hostNotificationAttempts:     1,
			hostNotificationDisplayed:    true,
			wantNewNotificationForTheApp: true,
		},
		{
			// Remind me later puts a notification the end user has already seen
			// back to pending
			name:                         "an app is not added to a notification the end user asked to see later",
			hostNotificationStatus:       api.EndUserNotificationPending,
			hostNotificationAttempts:     1,
			hostNotificationDisplayed:    true,
			wantNewNotificationForTheApp: true,
		},
		{
			name:                         "an app is not added to a notification that failed every send attempt",
			hostNotificationStatus:       api.EndUserNotificationFailed,
			wantNewNotificationForTheApp: true,
		},
		{
			name:                         "an app is not added to a notification that expired unsent",
			hostNotificationStatus:       api.EndUserNotificationExpired,
			wantNewNotificationForTheApp: true,
		},
		{
			// the sweep that sets the expired status runs on a schedule, so a
			// notification can be past its expiry while still pending
			name:                         "an app is not added to a pending notification that is past its expiry",
			hostNotificationStatus:       api.EndUserNotificationPending,
			hostNotificationPastExpiry:   true,
			wantNewNotificationForTheApp: true,
		},
	}

	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// the host the app that needs patching is on
			hostID := newDarwinHost(t, env, fmt.Sprintf("awaiting-%d", i), true)

			var hostNotificationUUID string
			if c.hostNotificationStatus != "" {
				hostNotificationUUID = newHostNotification(t, env, hostID, "test_kind",
					c.hostNotificationStatus, c.hostNotificationAttempts, c.hostNotificationDisplayed)
			}
			if c.hostNotificationPastExpiry {
				_, err := env.db.ExecContext(ctx,
					`UPDATE notifications_end_user SET expires_at = NOW(6) - INTERVAL 1 HOUR WHERE uuid = ?`,
					hostNotificationUUID)
				require.NoError(t, err)
			}

			// an app on this host now needs patching, so Fleet looks for a
			// test_kind notification to add that app to
			awaiting, err := env.ds.GetNotificationAwaitingDisplay(ctx, hostID, "test_kind")
			require.NoError(t, err)

			if c.wantNewNotificationForTheApp {
				assert.Nil(t, awaiting, "the app needs a new notification")
				return
			}
			require.NotNil(t, awaiting, "the app should be added to the host's notification")
			assert.Equal(t, hostNotificationUUID, awaiting.UUID)
		})
	}
}

// An app is only ever added to a notification for that app's own host and its
// own kind of notification.
func testGetNotificationAwaitingDisplayScope(t *testing.T, env *testEnv) {
	ctx := t.Context()
	hostID := newDarwinHost(t, env, "awaiting-scope", true)
	unsent := api.EndUserNotificationPending

	// an unsent notification on this host, but for another kind of notification
	newHostNotification(t, env, hostID, "other_kind", unsent, 0, false)
	awaiting, err := env.ds.GetNotificationAwaitingDisplay(ctx, hostID, "test_kind")
	require.NoError(t, err)
	assert.Nil(t, awaiting, "the app needs a new notification")

	// an unsent test_kind notification, but on another host
	otherHostID := newDarwinHost(t, env, "awaiting-scope-other-host", true)
	newHostNotification(t, env, otherHostID, "test_kind", unsent, 0, false)
	awaiting, err = env.ds.GetNotificationAwaitingDisplay(ctx, hostID, "test_kind")
	require.NoError(t, err)
	assert.Nil(t, awaiting, "the app needs a new notification")

	// this host's own unsent test_kind notification
	ownNotificationUUID := newHostNotification(t, env, hostID, "test_kind", unsent, 0, false)
	awaiting, err = env.ds.GetNotificationAwaitingDisplay(ctx, hostID, "test_kind")
	require.NoError(t, err)
	require.NotNil(t, awaiting, "the app should be added to the host's notification")
	assert.Equal(t, ownNotificationUUID, awaiting.UUID)
}

// A notification first attempted days from now has its lifetime counted from that attempt, or it
// would expire before it was ever sent.
func testNewEndUserNotificationExpiryClamp(t *testing.T, env *testEnv) {
	ctx := t.Context()
	hostID := newDarwinHost(t, env, "expiry-clamp", true)
	now := time.Now().UTC()

	create := func(nextAttemptAt, expiresAt time.Time) *api.EndUserNotification {
		t.Helper()
		created, err := env.ds.NewEndUserNotification(ctx, &api.EndUserNotification{
			HostID: hostID, Kind: "k", Payload: []byte(`{}`), NextAttemptAt: &nextAttemptAt, ExpiresAt: &expiresAt,
		})
		require.NoError(t, err)
		require.NotNil(t, created.ExpiresAt)
		return created
	}

	weekOut := now.Add(7 * 24 * time.Hour)
	created := create(weekOut, now.Add(30*24*time.Hour))
	assert.WithinDuration(t, weekOut.Add(api.EndUserNotificationMaxLifetime), *created.ExpiresAt, time.Second)

	// a shorter lifetime than the cap is kept
	created = create(weekOut, weekOut.Add(time.Hour))
	assert.WithinDuration(t, weekOut.Add(time.Hour), *created.ExpiresAt, time.Second)

	// a first attempt already past counts from now
	created = create(now.Add(-time.Hour), now.Add(30*24*time.Hour))
	assert.WithinDuration(t, now.Add(api.EndUserNotificationMaxLifetime), *created.ExpiresAt, time.Minute)

	// a notification with no first attempt counts from now
	tooLate := now.Add(30 * 24 * time.Hour)
	noAttempt, err := env.ds.NewEndUserNotification(ctx, &api.EndUserNotification{
		HostID: hostID, Kind: "k", Payload: []byte(`{}`), ExpiresAt: &tooLate,
	})
	require.NoError(t, err)
	assert.WithinDuration(t, now.Add(api.EndUserNotificationMaxLifetime), *noAttempt.ExpiresAt, time.Minute)
}

func testRescheduleEndUserNotificationsAwaitingDispatch(t *testing.T, env *testEnv) {
	ctx := t.Context()
	hostID := newDarwinHost(t, env, "reschedule", true)
	otherHostID := newDarwinHost(t, env, "reschedule-other-host", true)
	now := time.Now().UTC()
	future := now.Add(48 * time.Hour)

	// set puts a notification in the state a case needs, whatever the helper's defaults are
	set := func(notificationUUID, assignments string, args ...any) {
		t.Helper()
		_, err := env.db.ExecContext(ctx, `UPDATE notifications_end_user SET `+assignments+` WHERE uuid = ?`,
			append(args, notificationUUID)...)
		require.NoError(t, err)
	}
	insert := func(hostID uint, kind string) string {
		t.Helper()
		return env.InsertNotification(t, hostID, kind, &future, new(future.Add(24*time.Hour)))
	}

	// two, so an UPDATE that moves only one row fails
	movable := insert(hostID, "k")
	alsoMovable := insert(hostID, "k")
	otherKind := insert(hostID, "other")
	otherHost := insert(otherHostID, "k")
	attempted := insert(hostID, "k")
	set(attempted, "attempt_count = 1")
	due := insert(hostID, "k")
	set(due, "next_attempt_at = ?", now.Add(-time.Minute))
	noNextAttempt := insert(hostID, "k")
	set(noNextAttempt, "next_attempt_at = NULL")
	expired := insert(hostID, "k")
	set(expired, "expires_at = ?", now.Add(-time.Minute))
	dispatched := insert(hostID, "k")
	set(dispatched, "status = ?", api.EndUserNotificationDispatched)

	snapshot := func() map[string]*api.EndUserNotification {
		t.Helper()
		out := make(map[string]*api.EndUserNotification)
		for _, notificationUUID := range []string{movable, alsoMovable, otherKind, otherHost, attempted, due, noNextAttempt, expired, dispatched} {
			n, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
			require.NoError(t, err)
			out[notificationUUID] = n
		}
		return out
	}
	before := snapshot()

	nextAttemptAt := now.Add(72 * time.Hour)
	expiresAt := nextAttemptAt.Add(api.EndUserNotificationMaxLifetime)
	require.NoError(t, env.ds.RescheduleEndUserNotificationsAwaitingDispatch(ctx, hostID, "k", nextAttemptAt, expiresAt))
	after := snapshot()

	for _, notificationUUID := range []string{movable, alsoMovable} {
		moved := after[notificationUUID]
		require.NotNil(t, moved)
		require.NotNil(t, moved.NextAttemptAt)
		require.NotNil(t, moved.ExpiresAt)
		assert.WithinDuration(t, nextAttemptAt, *moved.NextAttemptAt, time.Second)
		assert.WithinDuration(t, expiresAt, *moved.ExpiresAt, time.Second)
	}

	for name, notificationUUID := range map[string]string{
		"another kind":                         otherKind,
		"another host":                         otherHost,
		"a notification already tried":         attempted,
		"a notification already due":           due,
		"a notification with no first attempt": noNextAttempt,
		"an expired notification":              expired,
		"a dispatched notification":            dispatched,
	} {
		assert.Equal(t, before[notificationUUID], after[notificationUUID], name+" is left alone")
	}
}

func testNewAndGetEndUserNotification(t *testing.T, env *testEnv) {
	ctx := t.Context()
	hostID := newDarwinHost(t, env, "new-and-get", true)

	// a kind that doesn't say how long its notification is worth showing is a bug,
	// not a request for the maximum
	_, err := env.ds.NewEndUserNotification(ctx, &api.EndUserNotification{
		HostID: hostID, Kind: "test_kind", Payload: []byte(`{}`),
	})
	require.ErrorContains(t, err, "needs an expiry")

	// and the column has no default, so a row inserted around that check can't
	// end up immortal either
	_, err = env.db.ExecContext(ctx,
		`INSERT INTO notifications_end_user (uuid, host_id, status, kind, payload) VALUES (?, ?, ?, ?, '{}')`,
		"no-expiry-uuid", hostID, api.EndUserNotificationPending, "test_kind")
	require.ErrorContains(t, err, "doesn't have a default value")

	expiresAt := time.Now().UTC().Add(time.Hour)
	created, err := env.ds.NewEndUserNotification(ctx, &api.EndUserNotification{
		HostID:    hostID,
		Kind:      "test_kind",
		Payload:   []byte(`{"title": "hello world"}`),
		ExpiresAt: &expiresAt,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, created.UUID)
	assert.Equal(t, api.EndUserNotificationPending, created.Status)
	assert.Equal(t, hostID, created.HostID)
	assert.Equal(t, "test_kind", created.Kind)
	assert.JSONEq(t, `{"title": "hello world"}`, string(created.Payload))
	assert.Nil(t, created.ExecutionID)
	assert.Nil(t, created.DisplayedAt)

	// what the kind asked for is what it gets, up to the maximum
	require.NotNil(t, created.ExpiresAt)
	assert.WithinDuration(t, expiresAt, *created.ExpiresAt, time.Second)

	// asking for longer than the platform keeps retrying gets the maximum
	tooLate := time.Now().UTC().Add(30 * 24 * time.Hour)
	clamped, err := env.ds.NewEndUserNotification(ctx, &api.EndUserNotification{
		HostID: hostID, Kind: "test_kind", Payload: []byte(`{}`), ExpiresAt: &tooLate,
	})
	require.NoError(t, err)
	require.NotNil(t, clamped.ExpiresAt)
	assert.WithinDuration(t, time.Now().UTC().Add(api.EndUserNotificationMaxLifetime), *clamped.ExpiresAt, time.Minute)

	got, err := env.ds.GetEndUserNotificationByUUID(ctx, created.UUID)
	require.NoError(t, err)
	assert.Equal(t, created.UUID, got.UUID)

	_, err = env.ds.GetEndUserNotificationByUUID(ctx, "no-such-uuid")
	assert.True(t, platform_errors.IsNotFound(err))

	_, err = env.ds.GetEndUserNotificationByExecutionID(ctx, "no-such-execution-id")
	assert.True(t, platform_errors.IsNotFound(err))
}

func testListEndUserNotificationsToDispatch(t *testing.T, env *testEnv) {
	ctx := t.Context()

	t.Run("early notice waits behind a pending patch even when it is older", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "early-pending-patch", true)
		env.InsertNotification(t, hostID, api.EndUserNotificationKindPatchDeadlineEarly, nil, nil)
		patchUUID := env.InsertNotification(t, hostID, api.EndUserNotificationKindPatch, nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		require.Len(t, due, 1)
		assert.Equal(t, patchUUID, due[0].UUID)
	})

	for _, status := range []string{api.EndUserNotificationDispatched, api.EndUserNotificationActed} {
		for _, minutesAgo := range []int{5, 11} {
			t.Run(fmt.Sprintf("early notice after %s patch displayed %d minutes ago", status, minutesAgo), func(t *testing.T) {
				defer env.TruncateTables(t)
				hostID := newDarwinHost(t, env, "early-displayed-patch", true)
				patchUUID := env.InsertNotification(t, hostID, api.EndUserNotificationKindPatch, nil, nil)
				require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, patchUUID, hostID)))
				require.NoError(t, env.ds.VerifyEndUserNotification(ctx, patchUUID, time.Now().Add(-time.Duration(minutesAgo)*time.Minute)))
				if status == api.EndUserNotificationActed {
					acted, err := env.ds.ActOnEndUserNotification(ctx, patchUUID)
					require.NoError(t, err)
					require.True(t, acted)
				}
				earlyUUID := env.InsertNotification(t, hostID, api.EndUserNotificationKindPatchDeadlineEarly, nil, nil)

				due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
				require.NoError(t, err)
				if minutesAgo < 10 {
					assert.Empty(t, due)
				} else {
					require.Len(t, due, 1)
					assert.Equal(t, earlyUUID, due[0].UUID)
				}
			})
		}
	}

	t.Run("older deadline notice precedes newer patch", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "deadline-before-patch", true)
		deadlineUUID := env.InsertNotification(t, hostID, "patch_deadline", nil, nil)
		env.InsertNotification(t, hostID, api.EndUserNotificationKindPatch, nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		require.Len(t, due, 1)
		assert.Equal(t, deadlineUUID, due[0].UUID)
	})

	t.Run("waiting early notice does not hold back other kinds", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "early-other-kind", true)
		env.InsertNotification(t, hostID, api.EndUserNotificationKindPatchDeadlineEarly, nil, nil)
		otherUUID := env.InsertNotification(t, hostID, "other", nil, nil)
		env.InsertNotification(t, hostID, api.EndUserNotificationKindPatch, nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		require.Len(t, due, 1)
		assert.Equal(t, otherUUID, due[0].UUID)
	})

	t.Run("early notice waits behind an undelivered other kind", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "early-undelivered", true)
		otherUUID := env.InsertNotification(t, hostID, "other", nil, nil)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, otherUUID, hostID)))
		env.InsertNotification(t, hostID, api.EndUserNotificationKindPatchDeadlineEarly, nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		assert.Empty(t, due)
	})

	t.Run("early notice keeps oldest order with other kinds", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "early-oldest", true)
		earlyUUID := env.InsertNotification(t, hostID, api.EndUserNotificationKindPatchDeadlineEarly, nil, nil)
		env.InsertNotification(t, hostID, "other", nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		require.Len(t, due, 1)
		assert.Equal(t, earlyUUID, due[0].UUID)
	})

	t.Run("another host's pending patch does not block an early notice", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "early-host", true)
		otherHostID := newDarwinHost(t, env, "patch-host", true)
		earlyUUID := env.InsertNotification(t, hostID, api.EndUserNotificationKindPatchDeadlineEarly, nil, nil)
		patchUUID := env.InsertNotification(t, otherHostID, api.EndUserNotificationKindPatch, nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		require.Len(t, due, 2)
		assert.Equal(t, []string{earlyUUID, patchUUID}, []string{due[0].UUID, due[1].UUID})
	})

	t.Run("one per host, oldest first", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "dispatch-one-per-host", true)
		olderUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		env.InsertNotification(t, hostID, "k", nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		require.Len(t, due, 1)
		assert.Equal(t, olderUUID, due[0].UUID)
	})

	t.Run("non-darwin host excluded", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := env.InsertHost(t, "dispatch-linux", "linux")
		env.InsertHostOrbitInfo(t, hostID)
		env.InsertNotification(t, hostID, "k", nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		assert.Empty(t, due)
	})

	t.Run("host without orbit info excluded", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "dispatch-no-orbit-info", false)
		env.InsertNotification(t, hostID, "k", nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		assert.Empty(t, due)
	})

	t.Run("future next_attempt_at excluded", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "dispatch-future", true)
		future := time.Now().Add(time.Hour)
		env.InsertNotification(t, hostID, "k", &future, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		assert.Empty(t, due)
	})

	t.Run("expired excluded even before the sweep runs", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "dispatch-expired", true)
		past := time.Now().Add(-time.Hour)
		env.InsertNotification(t, hostID, "k", nil, &past)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		assert.Empty(t, due)
	})

	t.Run("host with an undelivered dispatch is skipped entirely", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "dispatch-in-flight", true)
		inFlightUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, inFlightUUID, hostID)))
		env.InsertNotification(t, hostID, "k", nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		assert.Empty(t, due)
	})

	t.Run("host with a dispatch notification displayed over ten minutes ago gets its next notification", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "dispatch-already-displayed", true)
		displayedUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, displayedUUID, hostID)))
		require.NoError(t, env.ds.VerifyEndUserNotification(ctx, displayedUUID, time.Now().Add(-11*time.Minute)))
		nextUUID := env.InsertNotification(t, hostID, "k", nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		require.Len(t, due, 1)
		assert.Equal(t, nextUUID, due[0].UUID)
	})

	t.Run("host with a dispatch notification displayed in the last ten minutes gets its next notification", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "dispatch-on-screen", true)
		displayedUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, displayedUUID, hostID)))
		require.NoError(t, env.ds.VerifyEndUserNotification(ctx, displayedUUID, time.Now().Add(-9*time.Minute)))
		env.InsertNotification(t, hostID, "k", nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		assert.Len(t, due, 1)
	})

	t.Run("host with an acted notification displayed over ten minutes ago gets its next notification", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "dispatch-acted-off-screen", true)
		actedUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, actedUUID, hostID)))
		require.NoError(t, env.ds.VerifyEndUserNotification(ctx, actedUUID, time.Now().Add(-11*time.Minute)))
		acted, err := env.ds.ActOnEndUserNotification(ctx, actedUUID)
		require.NoError(t, err)
		require.True(t, acted)
		nextUUID := env.InsertNotification(t, hostID, "k", nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		require.Len(t, due, 1)
		assert.Equal(t, nextUUID, due[0].UUID)
	})

	// an acted notification's toast stays on screen showing install progress
	t.Run("host with an acted notification on screen gets its next notification", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostID := newDarwinHost(t, env, "dispatch-acted-on-screen", true)
		actedUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, actedUUID, hostID)))
		require.NoError(t, env.ds.VerifyEndUserNotification(ctx, actedUUID, time.Now().Add(-1*time.Minute)))
		// Update now moves the status to acted and leaves displayed_at alone, so the toast is still on screen
		acted, err := env.ds.ActOnEndUserNotification(ctx, actedUUID)
		require.NoError(t, err)
		require.True(t, acted)
		env.InsertNotification(t, hostID, "k", nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		assert.Len(t, due, 1)
	})

	t.Run("different hosts go out together, and limit caps rows read", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostA := newDarwinHost(t, env, "dispatch-two-hosts-a", true)
		hostB := newDarwinHost(t, env, "dispatch-two-hosts-b", true)
		firstUUID := env.InsertNotification(t, hostA, "k", nil, nil)
		secondUUID := env.InsertNotification(t, hostB, "k", nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		require.Len(t, due, 2, "one host in flight doesn't hold up another")
		assert.ElementsMatch(t, []string{firstUUID, secondUUID}, []string{due[0].UUID, due[1].UUID})

		due, err = env.ds.ListEndUserNotificationsToDispatch(ctx, 1)
		require.NoError(t, err)
		require.Len(t, due, 1)
	})

	t.Run("a toast on one host's screen does not stop another host's notification", func(t *testing.T) {
		defer env.TruncateTables(t)
		hostOnScreen := newDarwinHost(t, env, "dispatch-on-screen-host", true)
		otherHost := newDarwinHost(t, env, "dispatch-other-host", true)

		displayedUUID := env.InsertNotification(t, hostOnScreen, "k", nil, nil)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, displayedUUID, hostOnScreen)))
		require.NoError(t, env.ds.VerifyEndUserNotification(ctx, displayedUUID, time.Now().Add(-1*time.Minute)))
		env.InsertNotification(t, hostOnScreen, "k", nil, nil)

		env.InsertNotification(t, otherHost, "k", nil, nil)

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		require.Len(t, due, 2)
	})
}

func testListHostEndUserNotifications(t *testing.T, env *testEnv) {
	ctx := t.Context()
	hostID := env.InsertHost(t, "list-notifications", "darwin")
	otherHostID := env.InsertHost(t, "list-other-host", "darwin")
	statuses := []string{
		api.EndUserNotificationPending, api.EndUserNotificationDispatched,
		api.EndUserNotificationActed, api.EndUserNotificationFailed, api.EndUserNotificationExpired,
	}
	wantUUIDs := make([]string, len(statuses))
	for i, status := range statuses {
		wantUUIDs[i] = newHostNotification(t, env, hostID, api.EndUserNotificationKindPatchDeadlineEarly, status, 0, false)
		env.InsertNotification(t, hostID, api.EndUserNotificationKindPatch, nil, nil)
		env.InsertNotification(t, otherHostID, api.EndUserNotificationKindPatchDeadlineEarly, nil, nil)
	}

	got, err := env.ds.ListHostEndUserNotifications(ctx, hostID, api.EndUserNotificationKindPatchDeadlineEarly)
	require.NoError(t, err)
	require.Len(t, got, len(wantUUIDs))
	for i, notification := range got {
		assert.Equal(t, wantUUIDs[i], notification.UUID)
		assert.Equal(t, statuses[i], notification.Status)
		assert.Equal(t, hostID, notification.HostID)
		assert.Equal(t, api.EndUserNotificationKindPatchDeadlineEarly, notification.Kind)
	}

	got, err = env.ds.ListHostEndUserNotifications(ctx, hostID, "missing-kind")
	require.NoError(t, err)
	assert.Empty(t, got)
}

// withExecutionID is the argument the dispatcher builds after queueing a script
// for each notification.
func withExecutionID(t *testing.T, env *testEnv, notificationUUID string, hostID uint) []*api.EndUserNotification {
	executionID := notificationUUID + "-exec"
	return []*api.EndUserNotification{{UUID: notificationUUID, HostID: hostID, ExecutionID: &executionID}}
}

func testSetEndUserNotificationsDispatched(t *testing.T, env *testEnv) {
	ctx := t.Context()

	t.Run("empty is a no-op", func(t *testing.T) {
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, nil))
	})

	t.Run("without an execution id is an error", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "dispatched-no-exec-id", true)
		notificationUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		err := env.ds.SetEndUserNotificationsDispatched(ctx, []*api.EndUserNotification{{UUID: notificationUUID, HostID: hostID}})
		assert.Error(t, err)
	})

	t.Run("records the execution and bumps attempt count", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "dispatched-ok", true)
		notificationUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		notifications := withExecutionID(t, env, notificationUUID, hostID)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, notifications))

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationDispatched, got.Status)
		require.NotNil(t, got.ExecutionID)
		assert.Equal(t, *notifications[0].ExecutionID, *got.ExecutionID)
		assert.EqualValues(t, 1, got.AttemptCount)
	})

}

func testExpireEndUserNotifications(t *testing.T, env *testEnv) {
	ctx := t.Context()
	hostID := newDarwinHost(t, env, "expire", true)
	past := time.Now().Add(-time.Hour)
	future := time.Now().Add(time.Hour)

	pastNoExpiryUUID := env.InsertNotification(t, hostID, "k", nil, nil)
	pastExpiredUUID := env.InsertNotification(t, hostID, "k", nil, &past)
	pastButDisplayedUUID := env.InsertNotification(t, hostID, "k", nil, &past)
	require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, pastButDisplayedUUID, hostID)))
	require.NoError(t, env.ds.VerifyEndUserNotification(ctx, pastButDisplayedUUID, time.Now()))
	futureExpiryUUID := env.InsertNotification(t, hostID, "k", nil, &future)

	// dispatched, no expires_at, untouched for longer than the timeout: the
	// host never came back with a result
	stuckDispatchedUUID := env.InsertNotification(t, hostID, "k", nil, nil)
	require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, stuckDispatchedUUID, hostID)))
	longAgo := time.Now().Add(-api.EndUserNotificationStuckDispatchTimeout - time.Hour)
	_, err := env.db.ExecContext(ctx, "UPDATE notifications_end_user SET updated_at = ? WHERE uuid = ?", longAgo, stuckDispatchedUUID)
	require.NoError(t, err)

	// dispatched just now, no expires_at: still in flight, must be left alone
	recentlyDispatchedUUID := env.InsertNotification(t, hostID, "k", nil, nil)
	require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, recentlyDispatchedUUID, hostID)))

	count, err := env.ds.ExpireEndUserNotifications(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 2, count)

	assertStatus := func(uuid, want string) {
		got, err := env.ds.GetEndUserNotificationByUUID(ctx, uuid)
		require.NoError(t, err)
		assert.Equal(t, want, got.Status)
	}
	assertStatus(pastExpiredUUID, api.EndUserNotificationExpired)
	assertStatus(pastButDisplayedUUID, api.EndUserNotificationDispatched)
	assertStatus(futureExpiryUUID, api.EndUserNotificationPending)
	assertStatus(pastNoExpiryUUID, api.EndUserNotificationPending)
	assertStatus(stuckDispatchedUUID, api.EndUserNotificationExpired)
	assertStatus(recentlyDispatchedUUID, api.EndUserNotificationDispatched)
}

func testDeleteExpiredEndUserNotifications(t *testing.T, env *testEnv) {
	ctx := t.Context()
	hostID := newDarwinHost(t, env, "delete-expired", true)

	olderThan := time.Now().UTC().Add(-30 * 24 * time.Hour)
	pastRetention := olderThan.Add(-time.Hour)
	withinRetention := olderThan.Add(time.Hour)
	notYetExpired := time.Now().UTC().Add(time.Hour)

	// expired long enough ago to need deleting, and a patch notification, so it also has rows in the two patch tables
	expiredPatchUUID := env.InsertNotification(t, hostID, "notify_before_patching", nil, &pastRetention)
	env.InsertPatchNotification(t, expiredPatchUUID, "Old patch app")

	// expired, but still within retention
	recentlyExpiredUUID := env.InsertNotification(t, hostID, "k", nil, &withinRetention)

	// not expired yet
	unexpiredUUID := env.InsertNotification(t, hostID, "k", nil, &notYetExpired)

	// past retention and displayed, which no sweep moves off dispatched
	displayedUUID := env.InsertNotification(t, hostID, "k", nil, &pastRetention)
	require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, displayedUUID, hostID)))
	require.NoError(t, env.ds.VerifyEndUserNotification(ctx, displayedUUID, time.Now()))

	deleted, err := env.ds.DeleteExpiredEndUserNotifications(ctx, olderThan, 100)
	require.NoError(t, err)
	assert.EqualValues(t, 2, deleted)

	_, err = env.ds.GetEndUserNotificationByUUID(ctx, expiredPatchUUID)
	assert.True(t, platform_errors.IsNotFound(err), "a notification past retention is deleted")

	_, err = env.ds.GetEndUserNotificationByUUID(ctx, displayedUUID)
	assert.True(t, platform_errors.IsNotFound(err), "a notification the end user displayed and never acted on is deleted")

	patchNotifications, patchApps := env.CountPatchNotificationRows(t, expiredPatchUUID)
	assert.Zero(t, patchNotifications, "the patch notification row is deleted with its notification")
	assert.Zero(t, patchApps, "the patch notification app row is deleted with its notification")

	_, err = env.ds.GetEndUserNotificationByUUID(ctx, recentlyExpiredUUID)
	require.NoError(t, err, "a notification still within retention is kept")

	_, err = env.ds.GetEndUserNotificationByUUID(ctx, unexpiredUUID)
	require.NoError(t, err, "a notification that has not expired is kept")
}

func testDeleteExpiredEndUserNotificationsLimit(t *testing.T, env *testEnv) {
	ctx := t.Context()
	hostID := newDarwinHost(t, env, "delete-expired-limit", true)

	olderThan := time.Now().UTC().Add(-30 * 24 * time.Hour)
	pastRetention := olderThan.Add(-time.Hour)
	for range 5 {
		env.InsertNotification(t, hostID, "k", nil, &pastRetention)
	}

	deleted, err := env.ds.DeleteExpiredEndUserNotifications(ctx, olderThan, 2)
	require.NoError(t, err)
	assert.EqualValues(t, 2, deleted, "one delete takes no more expired notifications than the limit")

	deleted, err = env.ds.DeleteExpiredEndUserNotifications(ctx, olderThan, 100)
	require.NoError(t, err)
	assert.EqualValues(t, 3, deleted, "the next delete takes the remaining expired notifications")
}

func testVerifyEndUserNotification(t *testing.T, env *testEnv) {
	ctx := t.Context()
	hostID := newDarwinHost(t, env, "verify", true)
	notificationUUID := env.InsertNotification(t, hostID, "k", nil, nil)
	require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, notificationUUID, hostID)))

	first := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	require.NoError(t, env.ds.VerifyEndUserNotification(ctx, notificationUUID, first))

	got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
	require.NoError(t, err)
	require.NotNil(t, got.DisplayedAt)
	assert.WithinDuration(t, first, *got.DisplayedAt, time.Second)

	later := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, env.ds.VerifyEndUserNotification(ctx, notificationUUID, later))

	got, err = env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
	require.NoError(t, err)
	assert.WithinDuration(t, first, *got.DisplayedAt, time.Second)

	// a result that lands after the end user delayed it belongs to a send that is
	// over, so it can't mark the next one as displayed
	delayedUUID := env.InsertNotification(t, hostID, "k", nil, nil)
	require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, delayedUUID, hostID)))
	require.NoError(t, env.ds.DelayEndUserNotification(ctx, delayedUUID, time.Now().Add(time.Hour), nil))
	require.NoError(t, env.ds.VerifyEndUserNotification(ctx, delayedUUID, time.Now()))

	got, err = env.ds.GetEndUserNotificationByUUID(ctx, delayedUUID)
	require.NoError(t, err)
	assert.Nil(t, got.DisplayedAt)
}

// Acting on a notification is terminal, and only the first caller gets true.
// That is what makes a second Update now queue nothing.
func testActOnEndUserNotification(t *testing.T, env *testEnv) {
	ctx := t.Context()

	t.Run("the first call marks the notification acted and a second call does not", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "act-on", true)
		notificationUUID := newHostNotification(t, env, hostID, "test_kind",
			api.EndUserNotificationDispatched, 1, true)

		acted, err := env.ds.ActOnEndUserNotification(ctx, notificationUUID)
		require.NoError(t, err)
		assert.True(t, acted)

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationActed, got.Status)

		acted, err = env.ds.ActOnEndUserNotification(ctx, notificationUUID)
		require.NoError(t, err)
		assert.False(t, acted, "the notification was already acted on")
	})

	t.Run("a notification that already failed cannot be acted on", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "act-on-failed", true)
		notificationUUID := newHostNotification(t, env, hostID, "test_kind",
			api.EndUserNotificationFailed, 1, false)

		acted, err := env.ds.ActOnEndUserNotification(ctx, notificationUUID)
		require.NoError(t, err)
		assert.False(t, acted)
	})
}

func testSetEndUserNotificationStatus(t *testing.T, env *testEnv) {
	ctx := t.Context()
	fromActed := []string{api.EndUserNotificationActed}
	fromOnItsWay := []string{api.EndUserNotificationPending, api.EndUserNotificationDispatched}

	t.Run("an acted notification goes back to dispatched and keeps its displayed_at", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "set-dispatched", true)
		notificationUUID := newHostNotification(t, env, hostID, "test_kind",
			api.EndUserNotificationDispatched, 1, true)

		acted, err := env.ds.ActOnEndUserNotification(ctx, notificationUUID)
		require.NoError(t, err)
		require.True(t, acted)

		require.NoError(t, env.ds.SetEndUserNotificationStatus(ctx, notificationUUID,
			api.EndUserNotificationDispatched, nil, fromActed))

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationDispatched, got.Status)
		assert.NotNil(t, got.DisplayedAt, "clearing it would put the notification back in the dispatch queue")

		acted, err = env.ds.ActOnEndUserNotification(ctx, notificationUUID)
		require.NoError(t, err)
		assert.True(t, acted, "the next press can act on it")
	})

	t.Run("a dispatched notification fails and records the reason", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "fail", true)
		notificationUUID := newHostNotification(t, env, hostID, "test_kind",
			api.EndUserNotificationDispatched, 1, false)

		require.NoError(t, env.ds.SetEndUserNotificationStatus(ctx, notificationUUID,
			api.EndUserNotificationFailed, new(api.EndUserNotificationReasonNothingToShow), fromOnItsWay))

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationFailed, got.Status)
		require.NotNil(t, got.LastReason)
		assert.Equal(t, api.EndUserNotificationReasonNothingToShow, *got.LastReason)
	})

	t.Run("a notification in none of the given statuses is left alone", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "set-status-expired", true)
		notificationUUID := newHostNotification(t, env, hostID, "test_kind",
			api.EndUserNotificationExpired, 1, false)

		require.NoError(t, env.ds.SetEndUserNotificationStatus(ctx, notificationUUID,
			api.EndUserNotificationDispatched, nil, fromActed))
		require.NoError(t, env.ds.SetEndUserNotificationStatus(ctx, notificationUUID,
			api.EndUserNotificationFailed, new(api.EndUserNotificationReasonNothingToShow), fromOnItsWay))

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationExpired, got.Status)
		assert.Nil(t, got.LastReason)
	})
}

func testSetEndUserNotificationPayload(t *testing.T, env *testEnv) {
	ctx := t.Context()
	firstNotice := json.RawMessage(`{"reminder":false}`)

	t.Run("a dispatched notification the host has not displayed gets the new payload", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "set-payload", true)
		notificationUUID := newHostNotification(t, env, hostID, "test_kind",
			api.EndUserNotificationDispatched, 1, false)

		require.NoError(t, env.ds.SetEndUserNotificationPayload(ctx, notificationUUID, firstNotice))

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.JSONEq(t, string(firstNotice), string(got.Payload))
	})

	// the payload is written after the script result sets displayed_at, so displayed_at cannot block it
	t.Run("a dispatched notification the host has displayed gets the new payload", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "set-payload-displayed", true)
		notificationUUID := newHostNotification(t, env, hostID, "test_kind",
			api.EndUserNotificationDispatched, 1, true)

		require.NoError(t, env.ds.SetEndUserNotificationPayload(ctx, notificationUUID, firstNotice))

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.JSONEq(t, string(firstNotice), string(got.Payload))
	})

	// a script result that arrives after the notification went back to pending must not write the payload
	t.Run("a notification that is not dispatched keeps its payload", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "set-payload-pending", true)
		notificationUUID := newHostNotification(t, env, hostID, "test_kind",
			api.EndUserNotificationPending, 1, false)

		require.NoError(t, env.ds.SetEndUserNotificationPayload(ctx, notificationUUID, firstNotice))

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.JSONEq(t, `{}`, string(got.Payload))
	})
}

func testFailEndUserNotificationsForHost(t *testing.T, env *testEnv) {
	ctx := t.Context()

	t.Run("a wiped host gives up on the notifications it had not delivered", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "wipe", true)
		pendingUUID := newHostNotification(t, env, hostID, "test_kind",
			api.EndUserNotificationPending, 0, false)
		dispatchedUUID := newHostNotification(t, env, hostID, "test_kind",
			api.EndUserNotificationDispatched, 1, false)

		require.NoError(t, env.ds.FailEndUserNotificationsForHost(ctx, hostID, api.EndUserNotificationReasonCanceled))

		gotPending, err := env.ds.GetEndUserNotificationByUUID(ctx, pendingUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationFailed, gotPending.Status)
		require.NotNil(t, gotPending.LastReason)
		assert.Equal(t, api.EndUserNotificationReasonCanceled, *gotPending.LastReason)

		gotDispatched, err := env.ds.GetEndUserNotificationByUUID(ctx, dispatchedUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationFailed, gotDispatched.Status)
		require.NotNil(t, gotDispatched.LastReason)
		assert.Equal(t, api.EndUserNotificationReasonCanceled, *gotDispatched.LastReason)

		// neither failed notification is still in dispatched, so the host is not blocked
		nextUUID := newHostNotification(t, env, hostID, "test_kind",
			api.EndUserNotificationPending, 0, false)
		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		var dueForHost []string
		for _, notification := range due {
			if notification.HostID == hostID {
				dueForHost = append(dueForHost, notification.UUID)
			}
		}
		assert.Equal(t, []string{nextUUID}, dueForHost)
	})

	t.Run("an acted notification is left alone", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "wipe-acted", true)
		actedUUID := newHostNotification(t, env, hostID, "test_kind",
			api.EndUserNotificationActed, 1, true)

		require.NoError(t, env.ds.FailEndUserNotificationsForHost(ctx, hostID, api.EndUserNotificationReasonCanceled))

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, actedUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationActed, got.Status, "a terminal status records what happened")
		assert.Nil(t, got.LastReason)
	})

	t.Run("another host's notifications are not touched", func(t *testing.T) {
		wipedHostID := newDarwinHost(t, env, "wipe-scoped", true)
		otherHostID := newDarwinHost(t, env, "wipe-scoped-other", true)
		wipedUUID := newHostNotification(t, env, wipedHostID, "test_kind",
			api.EndUserNotificationDispatched, 1, false)
		otherUUID := newHostNotification(t, env, otherHostID, "test_kind",
			api.EndUserNotificationDispatched, 1, false)

		require.NoError(t, env.ds.FailEndUserNotificationsForHost(ctx, wipedHostID, api.EndUserNotificationReasonCanceled))

		gotWiped, err := env.ds.GetEndUserNotificationByUUID(ctx, wipedUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationFailed, gotWiped.Status)

		gotOther, err := env.ds.GetEndUserNotificationByUUID(ctx, otherUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationDispatched, gotOther.Status)
		assert.Nil(t, gotOther.LastReason)
	})
}

func testDelayEndUserNotification(t *testing.T, env *testEnv) {
	ctx := t.Context()

	t.Run("delays a dispatched notification", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "delay", true)
		notificationUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		notifications := withExecutionID(t, env, notificationUUID, hostID)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, notifications))

		nextAttempt := time.Now().Add(55 * time.Minute).UTC().Truncate(time.Second)
		require.NoError(t, env.ds.DelayEndUserNotification(ctx, notificationUUID, nextAttempt, nil))

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationPending, got.Status)
		require.NotNil(t, got.ExecutionID, "keeps its execution_id so a late result can still find it")
		assert.Equal(t, *notifications[0].ExecutionID, *got.ExecutionID)
		assert.Nil(t, got.DisplayedAt, "the next send records its own display")
		require.NotNil(t, got.LastReason)
		assert.Equal(t, api.EndUserNotificationReasonDelayed, *got.LastReason)
		require.NotNil(t, got.NextAttemptAt)
		assert.WithinDuration(t, nextAttempt, *got.NextAttemptAt, time.Second)
	})

	t.Run("new content replaces the payload under the same uuid", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "delay-reminder", true)
		notificationUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, notificationUUID, hostID)))

		require.NoError(t, env.ds.DelayEndUserNotification(ctx, notificationUUID, time.Now().Add(time.Minute),
			[]byte(`{"title": "5 minutes left"}`)))

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, notificationUUID, got.UUID, "a reminder stays the same notification")
		assert.JSONEq(t, `{"title": "5 minutes left"}`, string(got.Payload))
	})

	t.Run("a notification dispatched again after a delay still blocks the host", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "delay-inflight", true)
		first := env.InsertNotification(t, hostID, "k", nil, nil)
		second := env.InsertNotification(t, hostID, "k", nil, nil)

		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, first, hostID)))
		require.NoError(t, env.ds.VerifyEndUserNotification(ctx, first, time.Now()))
		require.NoError(t, env.ds.DelayEndUserNotification(ctx, first, time.Now().Add(-time.Minute), nil))

		secondExecutionID := first + "-exec2"
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx,
			[]*api.EndUserNotification{{UUID: first, HostID: hostID, ExecutionID: &secondExecutionID}}))

		due, err := env.ds.ListEndUserNotificationsToDispatch(ctx, 500)
		require.NoError(t, err)
		assert.Empty(t, due, "%s went out while the delayed notification was dispatched again and not yet displayed", second)
	})

	t.Run("does not resurrect an already-expired notification", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "delay-expired", true)
		notificationUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, notificationUUID, hostID)))
		require.NoError(t, env.ds.SetEndUserNotificationOutcome(ctx, notificationUUID, api.NotificationOutcome{
			ExitCode: 2, Reason: api.EndUserNotificationReasonBadInvocation,
		}, nil))
		// the outcome above leaves it failed, so set expired directly
		_, err := env.db.ExecContext(ctx, "UPDATE notifications_end_user SET status = ? WHERE uuid = ?",
			api.EndUserNotificationExpired, notificationUUID)
		require.NoError(t, err)

		require.NoError(t, env.ds.DelayEndUserNotification(ctx, notificationUUID, time.Now().Add(time.Hour), nil))

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationExpired, got.Status, "delay must not revive an expired notification")
	})

	t.Run("does not resurrect an already-failed notification", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "delay-failed", true)
		notificationUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, notificationUUID, hostID)))
		require.NoError(t, env.ds.SetEndUserNotificationOutcome(ctx, notificationUUID, api.NotificationOutcome{
			ExitCode: 2, Reason: api.EndUserNotificationReasonBadInvocation,
		}, nil))

		require.NoError(t, env.ds.DelayEndUserNotification(ctx, notificationUUID, time.Now().Add(time.Hour), nil))

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationFailed, got.Status, "delay must not revive a failed notification")
	})
}

func testSetEndUserNotificationOutcome(t *testing.T, env *testEnv) {
	ctx := t.Context()

	dispatch := func(t *testing.T, hostID uint) string {
		notificationUUID := env.InsertNotification(t, hostID, "k", nil, nil)
		require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, notificationUUID, hostID)))
		return notificationUUID
	}

	t.Run("displayed delegates to VerifyEndUserNotification", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "outcome-displayed", true)
		notificationUUID := dispatch(t, hostID)

		err := env.ds.SetEndUserNotificationOutcome(ctx, notificationUUID, api.NotificationOutcome{
			Displayed: true, ExitCode: 0,
		}, nil)
		require.NoError(t, err)

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationDispatched, got.Status)
		require.NotNil(t, got.DisplayedAt)
		require.NotNil(t, got.LastExitCode)
		assert.EqualValues(t, 0, *got.LastExitCode)
	})

	t.Run("failure with a retry goes back to pending", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "outcome-retry", true)
		notificationUUID := dispatch(t, hostID)
		nextAttempt := time.Now().Add(30 * time.Second)

		err := env.ds.SetEndUserNotificationOutcome(ctx, notificationUUID, api.NotificationOutcome{
			ExitCode: 41, Reason: api.EndUserNotificationReasonScreenLocked,
		}, &nextAttempt)
		require.NoError(t, err)

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationPending, got.Status)
		require.NotNil(t, got.NextAttemptAt)
		assert.WithinDuration(t, nextAttempt, *got.NextAttemptAt, time.Second)
		require.NotNil(t, got.LastReason)
		assert.Equal(t, api.EndUserNotificationReasonScreenLocked, *got.LastReason)
		assert.Nil(t, got.DisplayedAt)
	})

	t.Run("terminal failure with no retry", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "outcome-terminal", true)
		notificationUUID := dispatch(t, hostID)

		err := env.ds.SetEndUserNotificationOutcome(ctx, notificationUUID, api.NotificationOutcome{
			ExitCode: 2, Reason: api.EndUserNotificationReasonBadInvocation,
		}, nil)
		require.NoError(t, err)

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationFailed, got.Status)
		assert.Nil(t, got.NextAttemptAt)
	})

	t.Run("a late result can't revive an expired notification", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "outcome-expired", true)
		notificationUUID := dispatch(t, hostID)
		past := time.Now().Add(-time.Hour)
		_, err := env.db.ExecContext(ctx, "UPDATE notifications_end_user SET expires_at = ? WHERE uuid = ?", past, notificationUUID)
		require.NoError(t, err)

		nextAttempt := time.Now().Add(30 * time.Second)
		err = env.ds.SetEndUserNotificationOutcome(ctx, notificationUUID, api.NotificationOutcome{
			ExitCode: 41, Reason: api.EndUserNotificationReasonScreenLocked,
		}, &nextAttempt)
		require.NoError(t, err)

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.Equal(t, api.EndUserNotificationDispatched, got.Status, "status must not move once past expires_at")
		assert.Nil(t, got.NextAttemptAt)
		require.NotNil(t, got.LastReason, "the reason is still recorded even though the transition is skipped")
		assert.Equal(t, api.EndUserNotificationReasonScreenLocked, *got.LastReason)
	})

	t.Run("a genuine display still counts even past expires_at", func(t *testing.T) {
		hostID := newDarwinHost(t, env, "outcome-expired-displayed", true)
		notificationUUID := dispatch(t, hostID)
		past := time.Now().Add(-time.Hour)
		_, err := env.db.ExecContext(ctx, "UPDATE notifications_end_user SET expires_at = ? WHERE uuid = ?", past, notificationUUID)
		require.NoError(t, err)

		err = env.ds.SetEndUserNotificationOutcome(ctx, notificationUUID, api.NotificationOutcome{
			Displayed: true, ExitCode: 0,
		}, nil)
		require.NoError(t, err)

		got, err := env.ds.GetEndUserNotificationByUUID(ctx, notificationUUID)
		require.NoError(t, err)
		assert.NotNil(t, got.DisplayedAt)
	})
}

func testDeferEndUserNotificationsForHosts(t *testing.T, env *testEnv) {
	ctx := t.Context()

	hostID := newDarwinHost(t, env, "defer", true)
	sentUUID := env.InsertNotification(t, hostID, "k", nil, nil)
	waitingUUID := env.InsertNotification(t, hostID, "k", nil, nil)
	otherHostID := newDarwinHost(t, env, "defer-other-host", true)
	untouchedUUID := env.InsertNotification(t, otherHostID, "k", nil, nil)

	require.NoError(t, env.ds.SetEndUserNotificationsDispatched(ctx, withExecutionID(t, env, sentUUID, hostID)))
	require.NoError(t, env.ds.DeferEndUserNotificationsForHosts(ctx, []uint{hostID}))

	waiting, err := env.ds.GetEndUserNotificationByUUID(ctx, waitingUUID)
	require.NoError(t, err)
	assert.Equal(t, api.EndUserNotificationPending, waiting.Status, "it waits its turn rather than failing")
	require.NotNil(t, waiting.LastReason)
	assert.Equal(t, api.EndUserNotificationReasonDeferred, *waiting.LastReason)

	sent, err := env.ds.GetEndUserNotificationByUUID(ctx, sentUUID)
	require.NoError(t, err)
	assert.Nil(t, sent.LastReason, "the one that went out doesn't defer itself")

	untouched, err := env.ds.GetEndUserNotificationByUUID(ctx, untouchedUUID)
	require.NoError(t, err)
	assert.Nil(t, untouched.LastReason, "another host's queue is unaffected")
}
