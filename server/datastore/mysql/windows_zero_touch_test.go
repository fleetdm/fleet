package mysql

import (
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWindowsZeroTouch(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"HoldAndFinish", testWindowsZeroTouchHoldAndFinish},
		{"HoldsUpcomingActivities", testWindowsZeroTouchHoldsUpcomingActivities},
		{"HoldsProfileReconcile", testWindowsZeroTouchHoldsProfileReconcile},
		{"HeldHostCanBeLocked", testWindowsZeroTouchHeldHostCanBeLocked},
		{"BoundToSystem", testWindowsZeroTouchBoundToSystem},
		{"ReimagedToAnotherPlatform", testWindowsZeroTouchReimagedToAnotherPlatform},
		{"TeamIDsWithWindowsZeroTouchEnabled", testTeamIDsWithWindowsZeroTouchEnabled},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func newZeroTouchTestHost(t *testing.T, ds *Datastore, name string) *fleet.Host {
	return test.NewHost(t, ds, name, "", name+"-key", uuid.NewString(), time.Now(), test.WithPlatform("windows"))
}

func testWindowsZeroTouchHoldAndFinish(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := newZeroTouchTestHost(t, ds, "zt-hold")

	_, err := ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.True(t, fleet.IsNotFound(err))
	_, err = ds.GetWindowsZeroTouchHostByHostUUID(ctx, host.UUID)
	require.True(t, fleet.IsNotFound(err))

	require.NoError(t, ds.HoldWindowsZeroTouchHost(ctx, host.ID, true))
	zt, err := ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, zt.Status)
	require.True(t, zt.Held())
	require.Nil(t, zt.ReleasedAt)
	require.NotNil(t, zt.SignInToken)
	token := *zt.SignInToken
	require.True(t, zt.SignInTokenMatches(token))
	require.False(t, zt.SignInTokenMatches(""))
	require.False(t, zt.SignInTokenMatches(token+"x"))

	// A re-enroll while held keeps the token fleetd already shows.
	require.NoError(t, ds.HoldWindowsZeroTouchHost(ctx, host.ID, false))
	zt, err = ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.NoError(t, err)
	require.Equal(t, token, *zt.SignInToken)

	byUUID, err := ds.GetWindowsZeroTouchHostByHostUUID(ctx, host.UUID)
	require.NoError(t, err)
	require.Equal(t, host.ID, byUUID.HostID)

	_, err = ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchAwaitingSignIn)
	require.Error(t, err, "a host is held only at enrollment")
	finished, err := ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchCompleted)
	require.NoError(t, err)
	require.False(t, finished, "a held host can't complete before it's released")

	finished, err = ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchReleased)
	require.NoError(t, err)
	require.True(t, finished)
	zt, err = ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsZeroTouchReleased, zt.Status)
	require.False(t, zt.Held())
	require.NotNil(t, zt.ReleasedAt)
	require.Nil(t, zt.SignInToken, "the token is used up")
	require.False(t, zt.SignInTokenMatches(token))

	releasedAt := *zt.ReleasedAt

	// A released host isn't held anymore, so it can't be released again. It completes when fleetd says so, and after that
	// it can't be canceled.
	finished, err = ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchReleased)
	require.NoError(t, err)
	require.False(t, finished)
	finished, err = ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchCompleted)
	require.NoError(t, err)
	require.True(t, finished)
	finished, err = ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchCanceled)
	require.NoError(t, err)
	require.False(t, finished)
	zt, err = ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsZeroTouchCompleted, zt.Status)
	require.Equal(t, releasedAt, *zt.ReleasedAt, "the release time is kept")

	// A re-enroll mid-setup keeps the status; a reset holds the host again.
	require.NoError(t, ds.HoldWindowsZeroTouchHost(ctx, host.ID, false))
	zt, err = ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsZeroTouchCompleted, zt.Status)
	require.NoError(t, ds.HoldWindowsZeroTouchHost(ctx, host.ID, true))
	zt, err = ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.NoError(t, err)
	require.True(t, zt.Held())
	require.Nil(t, zt.ReleasedAt)
	require.NotNil(t, zt.SignInToken)
	require.NotEqual(t, token, *zt.SignInToken, "a reset gets a new token")

	// An admin can let a held or released host go.
	finished, err = ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchCanceled)
	require.NoError(t, err)
	require.True(t, finished)
	zt, err = ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsZeroTouchCanceled, zt.Status)

	// The row goes with the host.
	require.NoError(t, ds.DeleteHost(ctx, host.ID))
	_, err = ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.True(t, fleet.IsNotFound(err))
}

func testWindowsZeroTouchHoldsUpcomingActivities(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := newZeroTouchTestHost(t, ds, "zt-activities")
	require.NoError(t, ds.HoldWindowsZeroTouchHost(ctx, host.ID, true))

	script, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{
		HostID:         host.ID,
		ScriptContents: "echo held",
	})
	require.NoError(t, err)

	// Queued, but not handed to fleetd while the host is held.
	ready, err := ds.ListReadyToExecuteScriptsForHost(ctx, host.ID)
	require.NoError(t, err)
	require.Empty(t, ready)
	pending, err := ds.ListPendingHostScriptExecutions(ctx, host.ID)
	require.NoError(t, err)
	require.Len(t, pending, 1)

	// The queue crons skip it, so held hosts don't take their batches.
	unblocked, err := ds.UnblockHostsUpcomingActivityQueue(ctx, 10, false)
	require.NoError(t, err)
	require.Zero(t, unblocked)
	released, err := ds.ReleaseFleetInitiatedUpcomingActivities(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, released)
	ready, err = ds.ListReadyToExecuteScriptsForHost(ctx, host.ID)
	require.NoError(t, err)
	require.Empty(t, ready)

	finished, err := ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchReleased)
	require.NoError(t, err)
	require.True(t, finished)

	ready, err = ds.ListReadyToExecuteScriptsForHost(ctx, host.ID)
	require.NoError(t, err)
	require.Len(t, ready, 1)
	require.Equal(t, script.ExecutionID, ready[0].ExecutionID)
}

func testWindowsZeroTouchHeldHostCanBeLocked(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := newZeroTouchTestHost(t, ds, "zt-lock")
	require.NoError(t, ds.HoldWindowsZeroTouchHost(ctx, host.ID, true))
	script, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{HostID: host.ID, ScriptContents: "echo held"})
	require.NoError(t, err)

	// A device lost before anyone signed in can still be locked: only the lock script runs.
	lock := &fleet.HostScriptRequestPayload{HostID: host.ID, ScriptContents: "lock"}
	require.NoError(t, ds.LockHostViaScript(ctx, lock, "windows"))
	ready, err := ds.ListReadyToExecuteScriptsForHost(ctx, host.ID)
	require.NoError(t, err)
	require.Len(t, ready, 1)
	require.NotEqual(t, script.ExecutionID, ready[0].ExecutionID)
	_, _, err = ds.SetHostScriptExecutionResult(ctx, &fleet.HostScriptResultPayload{
		HostID: host.ID, ExecutionID: ready[0].ExecutionID, ExitCode: 0,
	}, nil)
	require.NoError(t, err)
	ready, err = ds.ListReadyToExecuteScriptsForHost(ctx, host.ID)
	require.NoError(t, err)
	require.Empty(t, ready)
}

func testWindowsZeroTouchHoldsProfileReconcile(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	held := newZeroTouchTestHost(t, ds, "zt-reconcile-held")
	other := newZeroTouchTestHost(t, ds, "zt-reconcile-other")
	windowsEnroll(t, ds, held)
	windowsEnroll(t, ds, other)
	require.NoError(t, ds.HoldWindowsZeroTouchHost(ctx, held.ID, true))

	info, err := ds.GetWindowsMDMHostForReconcile(ctx, held.UUID)
	require.NoError(t, err)
	require.Nil(t, info, "a held host gets no profiles")
	info, err = ds.GetWindowsMDMHostForReconcile(ctx, other.UUID)
	require.NoError(t, err)
	require.NotNil(t, info)

	_, err = ds.SetWindowsZeroTouchHostStatus(ctx, held.ID, fleet.WindowsZeroTouchReleased)
	require.NoError(t, err)
	info, err = ds.GetWindowsMDMHostForReconcile(ctx, held.UUID)
	require.NoError(t, err)
	require.NotNil(t, info)
	require.Equal(t, held.ID, info.HostID)
}

func testWindowsZeroTouchBoundToSystem(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := newZeroTouchTestHost(t, ds, "zt-system")
	deviceID := windowsEnroll(t, ds, host)

	uc, err := ds.GetMDMWindowsUserContextByHostUUID(ctx, []string{host.UUID})
	require.NoError(t, err)
	require.False(t, uc[host.UUID].BoundToSystem)

	require.NoError(t, ds.SetMDMWindowsEnrollmentBoundToSystem(ctx, host.UUID))

	uc, err = ds.GetMDMWindowsUserContextByHostUUID(ctx, []string{host.UUID})
	require.NoError(t, err)
	require.True(t, uc[host.UUID].BoundToSystem)
	device, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
	require.NoError(t, err)
	require.True(t, device.BoundToSystem)

	// A new enrollment (the device re-enrolled) is bound to an account again until fleetd moves it.
	windowsEnroll(t, ds, host)
	uc, err = ds.GetMDMWindowsUserContextByHostUUID(ctx, []string{host.UUID})
	require.NoError(t, err)
	require.False(t, uc[host.UUID].BoundToSystem)
}

func testTeamIDsWithWindowsZeroTouchEnabled(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	on, err := ds.NewTeam(ctx, &fleet.Team{Name: "zero-touch on"})
	require.NoError(t, err)
	_, err = ds.NewTeam(ctx, &fleet.Team{Name: "zero-touch off"})
	require.NoError(t, err)

	ids, err := ds.TeamIDsWithWindowsZeroTouchEnabled(ctx)
	require.NoError(t, err)
	require.Empty(t, ids)

	on.Config.MDM.MacOSSetup.EnableWindowsZeroTouch = optjson.SetBool(true)
	_, err = ds.SaveTeam(ctx, on)
	require.NoError(t, err)
	ids, err = ds.TeamIDsWithWindowsZeroTouchEnabled(ctx)
	require.NoError(t, err)
	require.Equal(t, []uint{on.ID}, ids)
}

func testWindowsZeroTouchReimagedToAnotherPlatform(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	hardwareUUID := uuid.NewString()
	enroll := func(platform string) *fleet.Host {
		h, err := ds.EnrollOrbit(ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareUUID: hardwareUUID, HardwareSerial: "zt-reimage", Platform: platform}),
			fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
		)
		require.NoError(t, err)
		return h
	}
	host := enroll("windows")
	require.NoError(t, ds.HoldWindowsZeroTouchHost(ctx, host.ID, true))

	// Its work would stay blocked behind a Windows sign-in that no longer exists.
	reimaged := enroll("ubuntu")
	require.Equal(t, host.ID, reimaged.ID)
	_, err := ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.True(t, fleet.IsNotFound(err))
}
