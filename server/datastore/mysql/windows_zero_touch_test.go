package mysql

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestWindowsZeroTouch(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"HoldAtEnrollment", testWindowsZeroTouchHoldAtEnrollment},
		{"SignInNeedsTheToken", testWindowsZeroTouchSignInNeedsTheToken},
		{"StatusTransitions", testWindowsZeroTouchStatusTransitions},
		{"HoldsUpcomingActivities", testWindowsZeroTouchHoldsUpcomingActivities},
		{"HeldHostCanBeLockedAndUnlocked", testWindowsZeroTouchHeldHostCanBeLockedAndUnlocked},
		{"HoldsNotificationScripts", testWindowsZeroTouchHoldsNotificationScripts},
		{"HoldsProfileReconcile", testWindowsZeroTouchHoldsProfileReconcile},
		{"ReimagedToAnotherPlatform", testWindowsZeroTouchReimagedToAnotherPlatform},
		{"ByHostUUIDPrefersTheHeldHost", testWindowsZeroTouchByHostUUIDPrefersTheHeldHost},
		{"SetupStartsWhenTheHoldEnds", testWindowsZeroTouchSetupStartsWhenTheHoldEnds},
		{"HoldAllowed", testWindowsZeroTouchHoldAllowed},
		{"SharedSecretRefusedOnceEnrolled", testWindowsZeroTouchSharedSecretRefusedOnceEnrolled},
		{"DeletedDuringSetup", testWindowsZeroTouchDeletedDuringSetup},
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

func holdZeroTouchTestHost(t *testing.T, ds *Datastore, hostID uint) string {
	require.NoError(t, holdWindowsZeroTouchHostDB(t.Context(), ds.writer(t.Context()), hostID, fleet.WindowsZeroTouchEnrollHoldNew))
	zt, err := ds.GetWindowsZeroTouchHost(t.Context(), hostID)
	require.NoError(t, err)
	require.NotNil(t, zt.SignInToken)
	return *zt.SignInToken
}

func newZeroTouchTestIdPAccount(t *testing.T, ds *Datastore, email string) *fleet.MDMIdPAccount {
	require.NoError(t, ds.InsertMDMIdPAccount(t.Context(), &fleet.MDMIdPAccount{Username: "user", Fullname: "End User", Email: email}))
	acct, err := ds.GetMDMIdPAccountByEmail(t.Context(), email)
	require.NoError(t, err)
	return acct
}

func testWindowsZeroTouchHoldAtEnrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	hardwareUUID := uuid.NewString()
	enroll := func(hold fleet.WindowsZeroTouchEnrollHold, extra ...fleet.DatastoreEnrollOrbitOption) *fleet.Host {
		opts := []fleet.DatastoreEnrollOrbitOption{
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareUUID: hardwareUUID, HardwareSerial: "zt-serial", Platform: "windows"}),
			fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
			fleet.WithEnrollOrbitWindowsZeroTouchHold(hold),
		}
		h, err := ds.EnrollOrbit(ctx, append(opts, extra...)...)
		require.NoError(t, err)
		return h
	}
	tokenOf := func(hostID uint) string {
		zt, err := ds.GetWindowsZeroTouchHost(ctx, hostID)
		require.NoError(t, err)
		require.True(t, zt.Held())
		require.Nil(t, zt.HoldEndedAt)
		require.NotNil(t, zt.SignInToken)
		return *zt.SignInToken
	}

	host := enroll(fleet.WindowsZeroTouchEnrollHoldNone)
	_, err := ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.True(t, fleet.IsNotFound(err), "fleetd that doesn't ask isn't held")

	host = enroll(fleet.WindowsZeroTouchEnrollHoldNew)
	token := tokenOf(host.ID)
	require.Len(t, token, 44)

	t.Run("enrolling again during setup keeps the hold and the token", func(t *testing.T) {
		// The shared secret is refused once fleetd enrolled, so the device comes back with a one-time secret.
		secret := mintOneTimeSecret(t, ds, hardwareUUID)
		again := enroll(fleet.WindowsZeroTouchEnrollHoldNew, fleet.WithEnrollOrbitOneTimeEnrollSecret(secret.ID))
		require.Equal(t, host.ID, again.ID)
		require.Equal(t, token, tokenOf(host.ID))
	})

	acct := newZeroTouchTestIdPAccount(t, ds, "zt-enroll@example.com")
	signedIn, _, err := ds.SignInWindowsZeroTouchHost(ctx, host.ID, token, acct.UUID)
	require.NoError(t, err)
	require.True(t, signedIn)

	t.Run("a host that's setting up keeps its status unless it was reset", func(t *testing.T) {
		enroll(fleet.WindowsZeroTouchEnrollHoldNew)
		zt, err := ds.GetWindowsZeroTouchHost(ctx, host.ID)
		require.NoError(t, err)
		require.Equal(t, fleet.WindowsZeroTouchSettingUp, zt.Status)

		enroll(fleet.WindowsZeroTouchEnrollHoldAfterReset)
		require.NotEqual(t, token, tokenOf(host.ID), "a new hold gets a new token")
	})

	t.Run("a second host with the UUID isn't held", func(t *testing.T) {
		sharedUUID := uuid.NewString()
		enrollAs := func(osqueryID string, hold fleet.WindowsZeroTouchEnrollHold, extra ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host,
			error,
		) {
			return ds.EnrollOrbit(ctx, append([]fleet.DatastoreEnrollOrbitOption{
				fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareUUID: sharedUUID, OsqueryIdentifier: osqueryID, Platform: "windows"}),
				fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
				fleet.WithEnrollOrbitWindowsZeroTouchHold(hold),
			}, extra...)...)
		}
		first, err := enrollAs("zt-first", fleet.WindowsZeroTouchEnrollHoldNew)
		require.NoError(t, err)
		// As if its hold check ran before the first host was added. fleetd enrolls again, and that check refuses the hold.
		_, err = enrollAs("zt-second", fleet.WindowsZeroTouchEnrollHoldNew)
		require.Error(t, err)
		firstToken := tokenOf(first.ID)
		var hosts int
		require.NoError(t, ds.writer(ctx).GetContext(ctx, &hosts, `SELECT COUNT(*) FROM hosts WHERE uuid = ?`, sharedUUID))
		require.Equal(t, 1, hosts)

		// A host that has the UUID by now doesn't end the first host's hold, but the first host isn't held again.
		test.NewHost(t, ds, "zt-uuid-later", "", "zt-uuid-later-key", sharedUUID, time.Now(), test.WithPlatform("windows"))
		enrollAgain := func(hold fleet.WindowsZeroTouchEnrollHold) error {
			_, err := enrollAs("zt-first", hold, fleet.WithEnrollOrbitOneTimeEnrollSecret(mintOneTimeSecret(t, ds, sharedUUID).ID))
			return err
		}
		require.NoError(t, enrollAgain(fleet.WindowsZeroTouchEnrollHoldNew))
		require.Equal(t, firstToken, tokenOf(first.ID))
		acct := newZeroTouchTestIdPAccount(t, ds, "zt-uuid-later@example.com")
		signedIn, _, err := ds.SignInWindowsZeroTouchHost(ctx, first.ID, firstToken, acct.UUID)
		require.NoError(t, err)
		require.True(t, signedIn)
		require.Error(t, enrollAgain(fleet.WindowsZeroTouchEnrollHoldAfterReset))
		zt, err := ds.GetWindowsZeroTouchHost(ctx, first.ID)
		require.NoError(t, err)
		require.Equal(t, fleet.WindowsZeroTouchSettingUp, zt.Status)
	})

	t.Run("a host whose setup ended is held again", func(t *testing.T) {
		for _, status := range []fleet.WindowsZeroTouchStatus{fleet.WindowsZeroTouchCompleted, fleet.WindowsZeroTouchFailed} {
			_, err := ds.writer(ctx).ExecContext(ctx, `UPDATE windows_zero_touch_hosts SET status = ?, sign_in_token = NULL WHERE host_id = ?`,
				status, host.ID)
			require.NoError(t, err)
			enroll(fleet.WindowsZeroTouchEnrollHoldNew)
			tokenOf(host.ID)
		}
	})
}

func testWindowsZeroTouchSignInNeedsTheToken(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := newZeroTouchTestHost(t, ds, "zt-sign-in")
	token := holdZeroTouchTestHost(t, ds, host.ID)
	acct := newZeroTouchTestIdPAccount(t, ds, "zt-sign-in@example.com")

	for _, wrong := range []string{"", token + "x", token[1:]} {
		signedIn, _, err := ds.SignInWindowsZeroTouchHost(ctx, host.ID, wrong, acct.UUID)
		require.NoError(t, err)
		require.False(t, signedIn)
	}
	notZeroTouch := newZeroTouchTestHost(t, ds, "zt-sign-in-other")
	signedIn, _, err := ds.SignInWindowsZeroTouchHost(ctx, notZeroTouch.ID, token, acct.UUID)
	require.NoError(t, err)
	require.False(t, signedIn, "the token is checked against the host's own")
	linked, err := ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
	require.NoError(t, err)
	require.Nil(t, linked, "no end user is recorded without the token")

	signedIn, previous, err := ds.SignInWindowsZeroTouchHost(ctx, host.ID, token, acct.UUID)
	require.NoError(t, err)
	require.True(t, signedIn)
	require.Empty(t, previous)
	linked, err = ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, linked)
	require.Equal(t, acct.UUID, linked.UUID)
	zt, err := ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsZeroTouchSettingUp, zt.Status)
	require.NotNil(t, zt.HoldEndedAt)
	require.Nil(t, zt.SignInToken)

	other := newZeroTouchTestIdPAccount(t, ds, "zt-sign-in-again@example.com")
	signedIn, _, err = ds.SignInWindowsZeroTouchHost(ctx, host.ID, token, other.UUID)
	require.NoError(t, err)
	require.False(t, signedIn, "the token is single-use")
	linked, err = ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, linked)
	require.Equal(t, acct.UUID, linked.UUID)
}

func testWindowsZeroTouchStatusTransitions(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := newZeroTouchTestHost(t, ds, "zt-status")
	token := holdZeroTouchTestHost(t, ds, host.ID)

	_, err := ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchSettingUp)
	require.Error(t, err, "only the sign-in ends a hold")
	_, err = ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchAwaitingSignIn)
	require.Error(t, err, "a host is held only at enrollment")
	_, err = ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchCanceled)
	require.Error(t, err, "canceled is only ever sent to fleetd")
	changed, err := ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchCompleted)
	require.NoError(t, err)
	require.False(t, changed, "a held host can't complete")

	acct := newZeroTouchTestIdPAccount(t, ds, "zt-status@example.com")
	signedIn, _, err := ds.SignInWindowsZeroTouchHost(ctx, host.ID, token, acct.UUID)
	require.NoError(t, err)
	require.True(t, signedIn)
	zt, err := ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.NoError(t, err)
	holdEndedAt := *zt.HoldEndedAt

	changed, err = ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchCompleted)
	require.NoError(t, err)
	require.True(t, changed)
	for _, status := range []fleet.WindowsZeroTouchStatus{fleet.WindowsZeroTouchCompleted, fleet.WindowsZeroTouchFailed} {
		changed, err = ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, status)
		require.NoError(t, err)
		require.False(t, changed, "setup that ended can't end again: %s", status)
	}
	zt, err = ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsZeroTouchCompleted, zt.Status)
	require.Equal(t, holdEndedAt, *zt.HoldEndedAt, "the time the hold ended is kept")

	require.NoError(t, ds.DeleteHost(ctx, host.ID))
	_, err = ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.True(t, fleet.IsNotFound(err), "the row goes with the host")
}

func testWindowsZeroTouchHoldsUpcomingActivities(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := newZeroTouchTestHost(t, ds, "zt-activities")
	token := holdZeroTouchTestHost(t, ds, host.ID)

	// Run by a policy, so it's fleet-initiated work that the release cron would otherwise start.
	policy, err := ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{Name: "zt-activities", Query: "SELECT 1"})
	require.NoError(t, err)
	script, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{
		HostID: host.ID, ScriptContents: "echo held", PolicyID: &policy.ID,
	})
	require.NoError(t, err)

	ready, err := ds.ListReadyToExecuteScriptsForHost(ctx, host.ID)
	require.NoError(t, err)
	require.Empty(t, ready, "queued, but not sent while the host is held")
	pending, err := ds.ListPendingHostScriptExecutions(ctx, host.ID)
	require.NoError(t, err)
	require.Len(t, pending, 1)

	// The queue crons skip held hosts, so they don't take a place in every batch.
	unblocked, err := ds.UnblockHostsUpcomingActivityQueue(ctx, 10, false)
	require.NoError(t, err)
	require.Zero(t, unblocked)
	releasedCount, err := ds.ReleaseFleetInitiatedUpcomingActivities(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, releasedCount)
	ready, err = ds.ListReadyToExecuteScriptsForHost(ctx, host.ID)
	require.NoError(t, err)
	require.Empty(t, ready)

	acct := newZeroTouchTestIdPAccount(t, ds, "zt-activities@example.com")
	signedIn, _, err := ds.SignInWindowsZeroTouchHost(ctx, host.ID, token, acct.UUID)
	require.NoError(t, err)
	require.True(t, signedIn)

	ready, err = ds.ListReadyToExecuteScriptsForHost(ctx, host.ID)
	require.NoError(t, err)
	require.Len(t, ready, 1, "the sign-in starts the queue")
	require.Equal(t, script.ExecutionID, ready[0].ExecutionID)

	// Software waits the same way.
	swHost := newZeroTouchTestHost(t, ds, "zt-activities-software")
	swToken := holdZeroTouchTestHost(t, ds, swHost.ID)
	user := test.NewUser(t, ds, "Admin", "zt-activities-admin@example.com", true)
	installerID := newSetupExperienceInstaller(t, ds, user.ID, "zt-held-app", "windows", "msi", "programs", nil)
	installUUID, err := ds.InsertSoftwareInstallRequest(ctx, swHost.ID, installerID, fleet.HostSoftwareInstallOptions{})
	require.NoError(t, err)
	readyInstalls, err := ds.ListReadyToExecuteSoftwareInstalls(ctx, swHost.ID)
	require.NoError(t, err)
	require.Empty(t, readyInstalls, "queued, but not sent while the host is held")
	signedIn, _, err = ds.SignInWindowsZeroTouchHost(ctx, swHost.ID, swToken, acct.UUID)
	require.NoError(t, err)
	require.True(t, signedIn)
	readyInstalls, err = ds.ListReadyToExecuteSoftwareInstalls(ctx, swHost.ID)
	require.NoError(t, err)
	require.Equal(t, []string{installUUID}, readyInstalls)
}

func testWindowsZeroTouchHeldHostCanBeLockedAndUnlocked(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := newZeroTouchTestHost(t, ds, "zt-lock")
	holdZeroTouchTestHost(t, ds, host.ID)
	script, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{HostID: host.ID, ScriptContents: "echo held"})
	require.NoError(t, err)

	runOnlyReadyScript := func(notExecID string) {
		ready, err := ds.ListReadyToExecuteScriptsForHost(ctx, host.ID)
		require.NoError(t, err)
		require.Len(t, ready, 1)
		require.NotEqual(t, notExecID, ready[0].ExecutionID)
		_, _, err = ds.SetHostScriptExecutionResult(ctx, &fleet.HostScriptResultPayload{
			HostID: host.ID, ExecutionID: ready[0].ExecutionID, ExitCode: 0,
		}, nil)
		require.NoError(t, err)
		ready, err = ds.ListReadyToExecuteScriptsForHost(ctx, host.ID)
		require.NoError(t, err)
		require.Empty(t, ready, "the script queued earlier stays held")
	}

	// A device lost before anyone signed in can still be locked, though another script was queued first.
	require.NoError(t, ds.LockHostViaScript(ctx, &fleet.HostScriptRequestPayload{HostID: host.ID, ScriptContents: "lock"}, "windows"))
	runOnlyReadyScript(script.ExecutionID)

	require.NoError(t, ds.UnlockHostViaScript(ctx, &fleet.HostScriptRequestPayload{HostID: host.ID, ScriptContents: "unlock"}, "windows"))
	runOnlyReadyScript(script.ExecutionID)
}

func testWindowsZeroTouchHoldsNotificationScripts(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	held := newZeroTouchTestHost(t, ds, "zt-notify-held")
	other := newZeroTouchTestHost(t, ds, "zt-notify-other")
	holdZeroTouchTestHost(t, ds, held.ID)

	execIDs, err := ds.BatchNewInternalHostScriptExecutionRequests(ctx, []uint{held.ID, other.ID}, "echo notify")
	require.NoError(t, err)
	require.Len(t, execIDs, 2)

	ready, err := ds.ListReadyToExecuteScriptsForHost(ctx, held.ID)
	require.NoError(t, err)
	require.Empty(t, ready)
	ready, err = ds.ListReadyToExecuteScriptsForHost(ctx, other.ID)
	require.NoError(t, err)
	require.Len(t, ready, 1)
}

func testWindowsZeroTouchHoldsProfileReconcile(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	held := newZeroTouchTestHost(t, ds, "zt-reconcile-held")
	other := newZeroTouchTestHost(t, ds, "zt-reconcile-other")
	windowsEnroll(t, ds, held)
	windowsEnroll(t, ds, other)
	token := holdZeroTouchTestHost(t, ds, held.ID)

	info, err := ds.GetWindowsMDMHostForReconcile(ctx, held.UUID)
	require.NoError(t, err)
	require.Nil(t, info, "a held host gets no profiles")
	info, err = ds.GetWindowsMDMHostForReconcile(ctx, other.UUID)
	require.NoError(t, err)
	require.NotNil(t, info)

	acct := newZeroTouchTestIdPAccount(t, ds, "zt-reconcile@example.com")
	signedIn, _, err := ds.SignInWindowsZeroTouchHost(ctx, held.ID, token, acct.UUID)
	require.NoError(t, err)
	require.True(t, signedIn)
	info, err = ds.GetWindowsMDMHostForReconcile(ctx, held.UUID)
	require.NoError(t, err)
	require.NotNil(t, info)
	require.Equal(t, held.ID, info.HostID)
}

func testWindowsZeroTouchReimagedToAnotherPlatform(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	hardwareUUID := uuid.NewString()
	enroll := func(platform string, hold bool) *fleet.Host {
		opts := []fleet.DatastoreEnrollOrbitOption{
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareUUID: hardwareUUID, HardwareSerial: "zt-reimage", Platform: platform}),
			fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
		}
		if hold {
			opts = append(opts, fleet.WithEnrollOrbitWindowsZeroTouchHold(fleet.WindowsZeroTouchEnrollHoldNew))
		}
		h, err := ds.EnrollOrbit(ctx, opts...)
		require.NoError(t, err)
		return h
	}
	host := enroll("windows", true)
	token := holdTokenOf(t, ds, host.ID)

	// Otherwise claiming another platform would end the hold of a device waiting for its sign-in.
	_, err := ds.EnrollOrbit(ctx,
		fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareUUID: hardwareUUID, HardwareSerial: "zt-reimage", Platform: "ubuntu"}),
		fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
	)
	rejected, ok := errors.AsType[*fleet.EnrollmentRejectedError](err)
	require.True(t, ok, err)
	require.Equal(t, fleet.EnrollmentRejectedWindowsZeroTouchHostEnrolled, rejected.Reason)

	acct := newZeroTouchTestIdPAccount(t, ds, "zt-reimage@example.com")
	signedIn, _, err := ds.SignInWindowsZeroTouchHost(ctx, host.ID, token, acct.UUID)
	require.NoError(t, err)
	require.True(t, signedIn)
	// Its work would wait for a Windows setup that no longer exists.
	reimaged := enroll("ubuntu", false)
	require.Equal(t, host.ID, reimaged.ID)
	_, err = ds.GetWindowsZeroTouchHost(ctx, host.ID)
	require.True(t, fleet.IsNotFound(err))
}

func testWindowsZeroTouchByHostUUIDPrefersTheHeldHost(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	_, err := ds.GetWindowsZeroTouchHostByHostUUID(ctx, uuid.NewString())
	require.True(t, fleet.IsNotFound(err))

	sharedUUID := uuid.NewString()
	held := test.NewHost(t, ds, "zt-uuid-held", "", "zt-uuid-held-key", sharedUUID, time.Now(), test.WithPlatform("windows"))
	holdZeroTouchTestHost(t, ds, held.ID)
	// Enrollment doesn't hold a second host with the UUID, so the other host's setup is written directly.
	completed := test.NewHost(t, ds, "zt-uuid-completed", "", "zt-uuid-completed-key", sharedUUID, time.Now(),
		test.WithPlatform("windows"))
	_, err = ds.writer(ctx).ExecContext(ctx, `INSERT INTO windows_zero_touch_hosts (host_id, status) VALUES (?, ?)`,
		completed.ID, fleet.WindowsZeroTouchCompleted)
	require.NoError(t, err)

	zt, err := ds.GetWindowsZeroTouchHostByHostUUID(ctx, sharedUUID)
	require.NoError(t, err)
	require.Equal(t, held.ID, zt.HostID)
}

func testWindowsZeroTouchSetupStartsWhenTheHoldEnds(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "zt-setup"})
	require.NoError(t, err)
	user := test.NewUser(t, ds, "Admin", "zt-setup-admin@example.com", true)
	installer, err := fleet.NewTempFileReader(strings.NewReader("installer"), t.TempDir)
	require.NoError(t, err)
	installerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "install",
		InstallerFile:   installer,
		StorageID:       "zt-setup-storage",
		Filename:        "setup.msi",
		Title:           "Setup app",
		Version:         "1.0",
		Source:          "programs",
		UserID:          user.ID,
		TeamID:          &team.ID,
		Platform:        "windows",
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE software_installers SET install_during_setup = 1 WHERE id = ?`, installerID)
		return err
	})
	acct := newZeroTouchTestIdPAccount(t, ds, "zt-setup@example.com")

	// fleetd enrolled at the start of Windows setup, and the end user signs in days later.
	newHeldHost := func(name string) (*fleet.Host, string) {
		host := newZeroTouchTestHost(t, ds, name)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET last_enrolled_at = ? WHERE id = ?`, time.Now().Add(-72*time.Hour), host.ID)
			return err
		})
		return host, holdZeroTouchTestHost(t, ds, host.ID)
	}
	enqueue := func(host *fleet.Host) bool {
		enqueued, err := ds.EnqueueSetupExperienceItems(ctx, "windows", "windows", host.UUID, team.ID)
		require.NoError(t, err)
		return enqueued
	}

	settingUp, token := newHeldHost("zt-setup-signed-in")
	require.False(t, enqueue(settingUp))
	// A device that enrolls in MDM again while its setup runs keeps the setup's steps: the same install, as when fleetd unenrolls
	// from an enrollment that Windows never finished. Other queued work goes, and so does all of it before the sign-in and for a
	// device back from a wipe.
	stepsAfterEnrollingAgain := func(wiped bool) (steps int) {
		enrolled, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, windowsEnroll(t, ds, settingUp))
		require.NoError(t, err)
		if wiped {
			cmdUUID := uuid.NewString()
			require.NoError(t, ds.WipeHostViaWindowsMDM(ctx, settingUp, &fleet.MDMWindowsCommand{
				CommandUUID: cmdUUID, RawCommand: []byte(`<Exec></Exec>`),
				TargetLocURI: fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipeProtected),
			}))
			_, err = ds.MDMWindowsSaveResponse(ctx, enrolled, buildWipeResponse(t, enrolled, cmdUUID, "200"), []string{})
			require.NoError(t, err)
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			stepExecutionID := uuid.NewString()
			if _, err := q.ExecContext(ctx, `INSERT INTO upcoming_activities (host_id, activity_type, execution_id, payload)
				VALUES (?, 'software_install', ?, '{}'), (?, 'script', ?, '{}'), (?, 'script', ?, '{}')`,
				settingUp.ID, stepExecutionID, settingUp.ID, uuid.NewString(), settingUp.ID, uuid.NewString()); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `UPDATE setup_experience_status_results SET host_software_installs_execution_id = ?
				WHERE host_uuid IN (?, ?)`, stepExecutionID, settingUp.UUID, settingUp.OsqueryHostID)
			return err
		})
		_, err = ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, enrolled.MDMHardwareID)
		require.NoError(t, err)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &steps, `SELECT
				(SELECT COUNT(*) FROM setup_experience_status_results WHERE host_uuid IN (?, ?)) +
				(SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ?)`, settingUp.UUID, settingUp.OsqueryHostID, settingUp.ID)
		})
		return steps
	}
	require.Zero(t, stepsAfterEnrollingAgain(false))
	ok, _, err := ds.SignInWindowsZeroTouchHost(ctx, settingUp.ID, token, acct.UUID)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, enqueue(settingUp))
	require.Equal(t, 2, stepsAfterEnrollingAgain(false))
	require.Zero(t, stepsAfterEnrollingAgain(true))

	signedInLongAgo, signedInLongAgoToken := newHeldHost("zt-setup-signed-in-long-ago")
	ok, _, err = ds.SignInWindowsZeroTouchHost(ctx, signedInLongAgo.ID, signedInLongAgoToken, acct.UUID)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, enqueue(signedInLongAgo))

	// Once setup finished, or a day after the hold ended, the host is an old host like any other, so a fleetd reinstall doesn't run
	// setup again.
	ok, err = ds.SetWindowsZeroTouchHostStatus(ctx, settingUp.ID, fleet.WindowsZeroTouchCompleted)
	require.NoError(t, err)
	require.True(t, ok)
	require.False(t, enqueue(settingUp))
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE windows_zero_touch_hosts SET hold_ended_at = ? WHERE host_id = ?`, time.Now().Add(-25*time.Hour),
			signedInLongAgo.ID)
		return err
	})
	require.False(t, enqueue(signedInLongAgo))
}

func testWindowsZeroTouchHoldAllowed(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := newZeroTouchTestHost(t, ds, "zt-allowed")
	var refusal string
	allowedInfo := func(info fleet.OrbitHostInfo, afterReset bool) bool {
		info.Platform = "windows"
		ok, reason, err := ds.WindowsZeroTouchHoldAllowed(ctx, info, false, afterReset)
		require.NoError(t, err)
		require.Equal(t, ok, reason == "", reason)
		refusal = reason
		return ok
	}
	allowedWithUUID := func(osqueryID, hostUUID string) bool {
		return allowedInfo(fleet.OrbitHostInfo{HardwareUUID: hostUUID, OsqueryIdentifier: osqueryID}, false)
	}
	allowed := func(osqueryID string) bool { return allowedWithUUID(osqueryID, host.UUID) }
	require.True(t, allowedWithUUID(uuid.NewString(), uuid.NewString()), "a new host")
	require.False(t, allowed(uuid.NewString()), "a new host with another host's UUID")
	require.Equal(t, fleet.WindowsZeroTouchRefusedUUID, refusal)
	require.False(t, allowedWithUUID(uuid.NewString(), "   "), "a new host with a blank UUID")
	require.Equal(t, fleet.WindowsZeroTouchRefusedUUID, refusal)

	seedWindowsBuiltinLabels(t, ds)
	require.NoError(t, ds.IngestWindowsAutopilotDevices(ctx, []*fleet.HostAutopilotDevice{autopilotDevice("ZT-AUTOPILOT", "")}))
	require.False(t, allowedInfo(fleet.OrbitHostInfo{HardwareSerial: "ZT-AUTOPILOT", HardwareUUID: uuid.NewString()}, false),
		"a host that Autopilot registered")
	require.Equal(t, fleet.WindowsZeroTouchRefusedAutopilot, refusal)
	// Its first enrollment isn't held, and later ones match the host by its UUID rather than as Autopilot's.
	autopilotInfo := fleet.OrbitHostInfo{HardwareSerial: "ZT-AUTOPILOT", HardwareUUID: uuid.NewString(), Platform: "windows"}
	_, err := ds.EnrollOrbit(ctx, fleet.WithEnrollOrbitHostInfo(autopilotInfo), fleet.WithEnrollOrbitNodeKey(uuid.NewString()))
	require.NoError(t, err)
	require.False(t, allowedInfo(autopilotInfo, false), "a host that Autopilot registered, enrolling again")
	require.False(t, allowedInfo(autopilotInfo, true), "a host that Autopilot registered, back from a reset")

	startedInfo := fleet.OrbitHostInfo{HardwareSerial: uuid.NewString(), HardwareUUID: uuid.NewString(), Platform: "windows"}
	started, err := ds.EnrollOrbit(ctx, fleet.WithEnrollOrbitHostInfo(startedInfo), fleet.WithEnrollOrbitNodeKey(uuid.NewString()))
	require.NoError(t, err)
	require.True(t, allowedInfo(startedInfo, false), "a host that never reported osquery")
	_, err = ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{HostID: started.ID, ScriptContents: "echo started"})
	require.NoError(t, err)
	require.False(t, allowedInfo(startedInfo, false), "a host whose work already started")
	require.Equal(t, fleet.WindowsZeroTouchRefusedWorkStarted, refusal)

	linux := test.NewHost(t, ds, "zt-allowed-linux", "", "zt-allowed-linux-key", uuid.NewString(), time.Now(), test.WithPlatform("ubuntu"))
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET last_enrolled_at = ? WHERE id = ?`, common_mysql.GetDefaultNonZeroTime(), linux.ID)
		return err
	})
	require.False(t, allowedInfo(fleet.OrbitHostInfo{HardwareUUID: linux.UUID, OsqueryIdentifier: *linux.OsqueryHostID}, false),
		"a host stored as another platform")
	require.Equal(t, fleet.WindowsZeroTouchRefusedOtherPlatform, refusal)
	require.False(t, allowedInfo(fleet.OrbitHostInfo{HardwareUUID: linux.UUID, OsqueryIdentifier: *linux.OsqueryHostID}, true),
		"a host stored as another platform, back from a reset")
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET platform = '' WHERE id = ?`, linux.ID)
		return err
	})
	require.False(t, allowedInfo(fleet.OrbitHostInfo{HardwareUUID: linux.UUID, OsqueryIdentifier: *linux.OsqueryHostID}, false),
		"a host whose platform isn't known yet")

	// Enrollment keeps the UUID a host has, so the hold is decided by that one, not the one the device reports.
	storedUUID := uuid.NewString()
	stored := test.NewHost(t, ds, "zt-allowed-stored-uuid", "", "zt-allowed-stored-uuid-key", storedUUID, time.Now(),
		test.WithPlatform("windows"))
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET last_enrolled_at = ? WHERE id = ?`, common_mysql.GetDefaultNonZeroTime(), stored.ID)
		return err
	})
	reportedInfo := fleet.OrbitHostInfo{HardwareUUID: uuid.NewString(), OsqueryIdentifier: *stored.OsqueryHostID}
	require.True(t, allowedInfo(reportedInfo, false), "a host that never reported osquery, reporting another UUID")
	test.NewHost(t, ds, "zt-allowed-stored-uuid-clone", "", "zt-allowed-stored-uuid-clone-key", storedUUID, time.Now(),
		test.WithPlatform("windows"))
	require.False(t, allowedInfo(reportedInfo, false), "a host whose stored UUID another host has, reporting another UUID")

	setLastEnrolledAt := func(at time.Time) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET last_enrolled_at = ? WHERE id = ?`, at, host.ID)
			return err
		})
	}
	setLastEnrolledAt(common_mysql.GetDefaultNonZeroTime())
	require.True(t, allowed(*host.OsqueryHostID), "a host that never reported osquery")
	clone := test.NewHost(t, ds, "zt-allowed-clone", "", "zt-allowed-clone-key", host.UUID, time.Now(), test.WithPlatform("windows"))
	require.False(t, allowed(*host.OsqueryHostID), "a host that never reported osquery, with another host's UUID")

	setLastEnrolledAt(time.Now())
	require.False(t, allowed(*host.OsqueryHostID), "a host that reported osquery")
	require.Equal(t, fleet.WindowsZeroTouchRefusedEnrolledBefore, refusal)

	require.NoError(t, ds.DeleteHost(ctx, clone.ID))
	token := holdZeroTouchTestHost(t, ds, host.ID)
	clone = test.NewHost(t, ds, "zt-allowed-clone-later", "", "zt-allowed-clone-later-key", host.UUID, time.Now(), test.WithPlatform("windows"))
	require.True(t, allowed(*host.OsqueryHostID), "a held host enrolls again during setup, even when another host has its UUID")
	require.True(t, allowedInfo(fleet.OrbitHostInfo{HardwareUUID: host.UUID, OsqueryIdentifier: *host.OsqueryHostID}, true),
		"a held host back from a reset, even when another host has its UUID")
	require.NoError(t, ds.DeleteHost(ctx, clone.ID))
	acct := newZeroTouchTestIdPAccount(t, ds, "zt-allowed@example.com")
	signedIn, _, err := ds.SignInWindowsZeroTouchHost(ctx, host.ID, token, acct.UUID)
	require.NoError(t, err)
	require.True(t, signedIn)
	require.True(t, allowed(*host.OsqueryHostID), "a host that's setting up enrolls again during setup")
	setupClone := test.NewHost(t, ds, "zt-allowed-clone-setup", "", "zt-allowed-clone-setup-key", host.UUID, time.Now(),
		test.WithPlatform("windows"))
	require.False(t, allowedInfo(fleet.OrbitHostInfo{HardwareUUID: host.UUID, OsqueryIdentifier: *host.OsqueryHostID}, true),
		"a host that's setting up, back from a reset, with another host's UUID")
	require.NoError(t, ds.DeleteHost(ctx, setupClone.ID))
	_, err = ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchCompleted)
	require.NoError(t, err)
	require.False(t, allowed(*host.OsqueryHostID), "a host whose setup finished")
	require.True(t, allowedInfo(fleet.OrbitHostInfo{HardwareUUID: host.UUID, OsqueryIdentifier: *host.OsqueryHostID}, true),
		"a host whose setup finished, back from a reset")
	test.NewHost(t, ds, "zt-allowed-clone-reset", "", "zt-allowed-clone-reset-key", host.UUID, time.Now(), test.WithPlatform("windows"))
	require.False(t, allowedInfo(fleet.OrbitHostInfo{HardwareUUID: host.UUID, OsqueryIdentifier: *host.OsqueryHostID}, true),
		"a host whose setup finished, back from a reset, with another host's UUID")
}

func testWindowsZeroTouchSharedSecretRefusedOnceEnrolled(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	hardwareUUID := uuid.NewString()
	var lastNodeKey string
	// installKey is the install key of the fleetd install that enrolls; empty for a fleetd that sends none.
	enroll := func(hold fleet.WindowsZeroTouchEnrollHold, installKey string, opts ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host, error) {
		lastNodeKey = uuid.NewString()
		return ds.EnrollOrbit(ctx, append([]fleet.DatastoreEnrollOrbitOption{
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID: hardwareUUID, HardwareSerial: "zt-shared", Platform: "windows", WindowsZeroTouchInstallKey: installKey,
			}),
			fleet.WithEnrollOrbitNodeKey(lastNodeKey),
			fleet.WithEnrollOrbitWindowsZeroTouchHold(hold),
		}, opts...)...)
	}
	requireRefusedFor := func(t *testing.T, err error, reason string) {
		t.Helper()
		rejected, ok := errors.AsType[*fleet.EnrollmentRejectedError](err)
		require.True(t, ok, err)
		require.Equal(t, reason, rejected.Reason)
	}
	requireRefused := func(t *testing.T, err error) {
		t.Helper()
		requireRefusedFor(t, err, fleet.EnrollmentRejectedWindowsZeroTouchHostEnrolled)
	}

	host, err := enroll(fleet.WindowsZeroTouchEnrollHoldNew, "install-1")
	require.NoError(t, err)
	firstNodeKey := lastNodeKey
	token := holdTokenOf(t, ds, host.ID)
	requireEnrolled := func(t *testing.T, hold fleet.WindowsZeroTouchEnrollHold, installKey string, opts ...fleet.DatastoreEnrollOrbitOption) {
		t.Helper()
		again, err := enroll(hold, installKey, opts...)
		require.NoError(t, err)
		require.Equal(t, host.ID, again.ID)
		loaded, err := ds.LoadHostByOrbitNodeKey(ctx, lastNodeKey)
		require.NoError(t, err)
		require.Equal(t, host.ID, loaded.ID)
	}

	t.Run("another enrollment is refused while the host waits for its sign-in", func(t *testing.T) {
		for _, hold := range []fleet.WindowsZeroTouchEnrollHold{fleet.WindowsZeroTouchEnrollHoldNew, fleet.WindowsZeroTouchEnrollHoldNone} {
			for _, installKey := range []string{"", "install-2"} {
				_, err := enroll(hold, installKey)
				requireRefused(t, err)
			}
		}
		loaded, err := ds.LoadHostByOrbitNodeKey(ctx, firstNodeKey)
		require.NoError(t, err, "the first enrollment keeps the host")
		require.Equal(t, host.ID, loaded.ID)
		require.Equal(t, token, holdTokenOf(t, ds, host.ID))
	})

	t.Run("a hold committed after the enrollment's snapshot keeps the enrolling install's key", func(t *testing.T) {
		other, err := ds.EnrollOrbit(ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareUUID: uuid.NewString(), Platform: "windows"}),
			fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
		)
		require.NoError(t, err)
		tx, err := ds.writer(ctx).BeginTxx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()

		// Fix the REPEATABLE READ snapshot before another enrollment holds the host.
		var count int
		require.NoError(t, sqlx.GetContext(ctx, tx, &count, `SELECT COUNT(*) FROM windows_zero_touch_hosts`))
		require.NoError(t, ds.withTx(ctx, func(otherTx sqlx.ExtContext) error {
			if err := holdWindowsZeroTouchHostDB(ctx, otherTx, other.ID, fleet.WindowsZeroTouchEnrollHoldNew); err != nil {
				return err
			}
			return saveWindowsZeroTouchInstallKeyDB(ctx, otherTx, other.ID, "install-a", true)
		}))

		require.NoError(t, holdWindowsZeroTouchHostDB(ctx, tx, other.ID, fleet.WindowsZeroTouchEnrollHoldNew))
		require.NoError(t, saveWindowsZeroTouchInstallKeyDB(ctx, tx, other.ID, "install-b", true))
		require.NoError(t, tx.Commit())
		held, sameInstall, err := windowsZeroTouchHeldInstallDB(ctx, ds.writer(ctx), other.ID, "install-b")
		require.NoError(t, err)
		require.True(t, held)
		require.True(t, sameInstall)
	})

	t.Run("the install that enrolled enrolls again", func(t *testing.T) {
		// It never got Fleet's response, for example because Windows restarted during setup. That's before Windows MDM is on, so
		// one-time enroll secrets don't refuse the shared secret.
		// A fleetd that stopped running zero-touch still sends its key.
		for _, hold := range []fleet.WindowsZeroTouchEnrollHold{fleet.WindowsZeroTouchEnrollHoldNew, fleet.WindowsZeroTouchEnrollHoldNone} {
			for _, oneTimeSecrets := range []bool{false, true} {
				requireEnrolled(t, hold, "install-1", fleet.WithEnrollOrbitRejectSharedSecretForWindowsMDMHosts(oneTimeSecrets))
				require.Equal(t, token, holdTokenOf(t, ds, host.ID))
			}
		}
		_, err := enroll(fleet.WindowsZeroTouchEnrollHoldNew, "install-2")
		requireRefused(t, err)

		// Only a Windows enrollment can use the key.
		for _, platform := range []string{"ubuntu", ""} {
			_, err := ds.EnrollOrbit(ctx,
				fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
					HardwareUUID: hardwareUUID, HardwareSerial: "zt-shared", Platform: platform, WindowsZeroTouchInstallKey: "install-1",
				}),
				fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
			)
			requireRefused(t, err)
		}
		require.Equal(t, token, holdTokenOf(t, ds, host.ID))
		requireEnrolled(t, fleet.WindowsZeroTouchEnrollHoldNew, "install-1")
	})

	t.Run("a device back from an acknowledged reset or wipe enrolls", func(t *testing.T) {
		enrolled, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, windowsEnroll(t, ds, host))
		require.NoError(t, err)
		var newInstall string
		for _, locURI := range []string{
			fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipePersistProvisionedData),
			fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipeProtected),
		} {
			// The host is still linked to the device's MDM enrollment from before the reset or wipe.
			for _, oneTimeSecrets := range []bool{false, true} {
				oneTime := fleet.WithEnrollOrbitRejectSharedSecretForWindowsMDMHosts(oneTimeSecrets)
				// With one-time enroll secrets, the check for MDM hosts refuses first.
				refusal := fleet.EnrollmentRejectedWindowsZeroTouchHostEnrolled
				if oneTimeSecrets {
					refusal = fleet.EnrollmentRejectedSharedSecretForMDMManagedHost
				}
				cmdUUID := uuid.NewString()
				require.NoError(t, ds.WipeHostViaWindowsMDM(ctx, host, &fleet.MDMWindowsCommand{
					CommandUUID: cmdUUID, RawCommand: []byte(`<Exec></Exec>`), TargetLocURI: locURI,
				}))
				newInstall = fmt.Sprintf("after %s, one-time secrets %t", locURI, oneTimeSecrets)
				_, err = enroll(fleet.WindowsZeroTouchEnrollHoldAfterReset, newInstall, oneTime)
				requireRefusedFor(t, err, refusal)

				ack := buildWipeResponse(t, enrolled, cmdUUID, "200")
				_, err = ds.MDMWindowsSaveResponse(ctx, enrolled, ack, []string{})
				require.NoError(t, err)
				requireEnrolled(t, fleet.WindowsZeroTouchEnrollHoldAfterReset, newInstall, oneTime)
				require.Equal(t, token, holdTokenOf(t, ds, host.ID), "a reset or wipe during setup keeps the hold")

				// The acknowledgment lets in one enrollment; after that only the new install's key does.
				requireEnrolled(t, fleet.WindowsZeroTouchEnrollHoldAfterReset, newInstall, oneTime)
				for _, installKey := range []string{"", "install-1"} {
					_, err = enroll(fleet.WindowsZeroTouchEnrollHoldAfterReset, installKey, oneTime)
					requireRefusedFor(t, err, refusal)
				}
			}
		}

		// The key doesn't let in a Windows Autopilot device, which only enrolls with a one-time secret.
		oneTime := fleet.WithEnrollOrbitRejectSharedSecretForWindowsMDMHosts(true)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_autopilot_devices (host_id) VALUES (?)`, host.ID)
			return err
		})
		_, err = enroll(fleet.WindowsZeroTouchEnrollHoldAfterReset, newInstall, oneTime)
		requireRefusedFor(t, err, fleet.EnrollmentRejectedSharedSecretForMDMManagedHost)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM host_autopilot_devices WHERE host_id = ?`, host.ID)
			return err
		})
		requireEnrolled(t, fleet.WindowsZeroTouchEnrollHoldAfterReset, newInstall, oneTime)

		// The device's MDM enrollment can come back before its new fleetd install. The install the wipe removed doesn't enroll
		// then.
		cmdUUID := uuid.NewString()
		require.NoError(t, ds.WipeHostViaWindowsMDM(ctx, host, &fleet.MDMWindowsCommand{
			CommandUUID: cmdUUID, RawCommand: []byte(`<Exec></Exec>`),
			TargetLocURI: fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipeProtected),
		}))
		_, err = ds.MDMWindowsSaveResponse(ctx, enrolled, buildWipeResponse(t, enrolled, cmdUUID, "200"), []string{})
		require.NoError(t, err)
		_, err = ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, enrolled.MDMHardwareID)
		require.NoError(t, err)
		windowsEnroll(t, ds, host)
		require.Equal(t, token, holdTokenOf(t, ds, host.ID))
		_, err = enroll(fleet.WindowsZeroTouchEnrollHoldAfterReset, newInstall, oneTime)
		requireRefusedFor(t, err, fleet.EnrollmentRejectedSharedSecretForMDMManagedHost)
	})

	t.Run("the install that enrolled keeps a reset the device hasn't answered", func(t *testing.T) {
		enrolled, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, windowsEnroll(t, ds, host))
		require.NoError(t, err)
		reset := func() string {
			cmdUUID := uuid.NewString()
			require.NoError(t, ds.WipeHostViaWindowsMDM(ctx, host, &fleet.MDMWindowsCommand{
				CommandUUID: cmdUUID, RawCommand: []byte(`<Exec></Exec>`),
				TargetLocURI: fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipePersistProvisionedData),
			}))
			return cmdUUID
		}
		ack := func(cmdUUID string) {
			_, err := ds.MDMWindowsSaveResponse(ctx, enrolled, buildWipeResponse(t, enrolled, cmdUUID, "200"), []string{})
			require.NoError(t, err)
		}
		pendingReset := func() bool {
			status, err := ds.GetHostLockWipeStatus(ctx, host)
			require.NoError(t, err)
			return status.IsPendingWipe()
		}
		ack(reset())
		requireEnrolled(t, fleet.WindowsZeroTouchEnrollHoldAfterReset, "install-a")
		require.False(t, pendingReset())

		pending := reset()
		requireEnrolled(t, fleet.WindowsZeroTouchEnrollHoldNew, "install-a")
		require.True(t, pendingReset())
		// Neither osquery enrolling next nor another host's enrollment answering the command ends it.
		_, err = ds.EnrollOsquery(ctx, osqueryEnrollOpts(host, nil)...)
		require.NoError(t, err)
		otherDeviceID := windowsEnroll(t, ds, newZeroTouchTestHost(t, ds, "zt-other-answer"))
		other, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, otherDeviceID)
		require.NoError(t, err)
		_, err = ds.MDMWindowsSaveResponse(ctx, other, buildWipeResponse(t, other, pending, "200"), []string{})
		require.NoError(t, err)
		requireEnrolled(t, fleet.WindowsZeroTouchEnrollHoldNew, "install-a")
		require.True(t, pendingReset())
		// Once the device acknowledges it, the install that comes after the reset enrolls.
		ack(pending)
		requireEnrolled(t, fleet.WindowsZeroTouchEnrollHoldAfterReset, "install-b")

		// An acknowledged reset doesn't outlive the install enrolling again.
		ack(reset())
		requireEnrolled(t, fleet.WindowsZeroTouchEnrollHoldNew, "install-b")
		_, err = enroll(fleet.WindowsZeroTouchEnrollHoldAfterReset, "install-c")
		requireRefused(t, err)
	})

	t.Run("an install without a key can't enroll again", func(t *testing.T) {
		enrolled, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, windowsEnroll(t, ds, host))
		require.NoError(t, err)
		// An install with a key comes in behind an acknowledged reset, then one without a key behind the next.
		for _, installKey := range []string{"install-with-key", ""} {
			cmdUUID := uuid.NewString()
			require.NoError(t, ds.WipeHostViaWindowsMDM(ctx, host, &fleet.MDMWindowsCommand{
				CommandUUID: cmdUUID, RawCommand: []byte(`<Exec></Exec>`),
				TargetLocURI: fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipePersistProvisionedData),
			}))
			_, err = ds.MDMWindowsSaveResponse(ctx, enrolled, buildWipeResponse(t, enrolled, cmdUUID, "200"), []string{})
			require.NoError(t, err)
			// A fleetd without a key doesn't ask for the hold.
			hold := fleet.WindowsZeroTouchEnrollHoldAfterReset
			if installKey == "" {
				hold = fleet.WindowsZeroTouchEnrollHoldNone
			}
			requireEnrolled(t, hold, installKey)
		}
		for _, installKey := range []string{"", "install-with-key"} {
			_, err = enroll(fleet.WindowsZeroTouchEnrollHoldAfterReset, installKey)
			requireRefused(t, err)
		}
	})

	t.Run("enrolling again keeps a held host's pending lock and unanswered wipe, and clears them otherwise", func(t *testing.T) {
		for _, held := range []bool{false, true} {
			otherUUID := uuid.NewString()
			tryEnrollOther := func(hold fleet.WindowsZeroTouchEnrollHold, installKey string) (*fleet.Host, error) {
				return ds.EnrollOrbit(ctx,
					fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
						HardwareUUID: otherUUID, Platform: "windows", WindowsZeroTouchInstallKey: installKey,
					}),
					fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
					fleet.WithEnrollOrbitWindowsZeroTouchHold(hold),
				)
			}
			enrollOther := func(hold fleet.WindowsZeroTouchEnrollHold, installKey string) *fleet.Host {
				h, err := tryEnrollOther(hold, installKey)
				require.NoError(t, err)
				return h
			}
			other := enrollOther(fleet.WindowsZeroTouchEnrollHoldNew, "other")
			if !held {
				acct := newZeroTouchTestIdPAccount(t, ds, "zt-shared@example.com")
				signedIn, _, err := ds.SignInWindowsZeroTouchHost(ctx, other.ID, holdTokenOf(t, ds, other.ID), acct.UUID)
				require.NoError(t, err)
				require.True(t, signedIn)
			}
			enrolled, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, windowsEnroll(t, ds, other))
			require.NoError(t, err)
			reenrolls := []func(){
				func() { require.Equal(t, other.ID, enrollOther(fleet.WindowsZeroTouchEnrollHoldNone, "other").ID) },
				func() {
					_, err := ds.EnrollOsquery(ctx, osqueryEnrollOpts(other, nil)...)
					require.NoError(t, err)
				},
			}
			clearActions := func() {
				ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					_, err := q.ExecContext(ctx, `DELETE FROM host_mdm_actions WHERE host_id = ?`, other.ID)
					return err
				})
			}
			for _, reenroll := range reenrolls {
				clearActions()
				lock := &fleet.HostScriptRequestPayload{HostID: other.ID, ScriptContents: "lock"}
				require.NoError(t, ds.LockHostViaScript(ctx, lock, "windows"))
				reenroll()
				status, err := ds.GetHostLockWipeStatus(ctx, other)
				require.NoError(t, err)
				require.Equal(t, held, status.IsPendingLock())

				clearActions()
				lock = &fleet.HostScriptRequestPayload{HostID: other.ID, ScriptContents: "lock"}
				require.NoError(t, ds.LockHostViaScript(ctx, lock, "windows"))
				cmdUUID := uuid.NewString()
				require.NoError(t, ds.WipeHostViaWindowsMDM(ctx, other, &fleet.MDMWindowsCommand{
					CommandUUID: cmdUUID, RawCommand: []byte(`<Exec></Exec>`),
					TargetLocURI: fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipePersistProvisionedData),
				}))
				reenroll()
				status, err = ds.GetHostLockWipeStatus(ctx, other)
				require.NoError(t, err)
				require.Equal(t, held, status.IsPendingLock())
				require.Equal(t, held, status.IsPendingWipe())
				// The wipe's result arriving after the enrollment counts only while Fleet still tracks the wipe.
				resp := buildWipeResponse(t, enrolled, cmdUUID, "200")
				_, err = ds.MDMWindowsSaveResponse(ctx, enrolled, resp, []string{})
				require.NoError(t, err)
				status, err = ds.GetHostLockWipeStatus(ctx, other)
				require.NoError(t, err)
				require.Equal(t, held, status.IsWiped())
				require.False(t, status.IsPendingLock())
			}
			if !held {
				// A host that's setting up isn't refused.
				_, err = tryEnrollOther(fleet.WindowsZeroTouchEnrollHoldAfterReset, "")
				require.NoError(t, err)
				continue
			}
			// An acknowledged wipe doesn't outlive the held host enrolling again.
			for _, reenroll := range reenrolls {
				clearActions()
				cmdUUID := uuid.NewString()
				require.NoError(t, ds.WipeHostViaWindowsMDM(ctx, other, &fleet.MDMWindowsCommand{
					CommandUUID: cmdUUID, RawCommand: []byte(`<Exec></Exec>`),
					TargetLocURI: fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipePersistProvisionedData),
				}))
				resp := buildWipeResponse(t, enrolled, cmdUUID, "200")
				_, err = ds.MDMWindowsSaveResponse(ctx, enrolled, resp, []string{})
				require.NoError(t, err)
				reenroll()
				_, err = tryEnrollOther(fleet.WindowsZeroTouchEnrollHoldAfterReset, "")
				requireRefused(t, err)
			}
		}
	})
}

func holdTokenOf(t *testing.T, ds *Datastore, hostID uint) string {
	t.Helper()
	zt, err := ds.GetWindowsZeroTouchHost(t.Context(), hostID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, zt.Status)
	require.NotNil(t, zt.SignInToken)
	return *zt.SignInToken
}

func testWindowsZeroTouchDeletedDuringSetup(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	enrollOsquery := func(hostUUID string) (*fleet.Host, error) {
		return ds.EnrollOsquery(ctx, fleet.WithEnrollOsqueryHostID(hostUUID), fleet.WithEnrollOsqueryHardwareUUID(hostUUID),
			fleet.WithEnrollOsqueryNodeKey(uuid.NewString()))
	}
	enrollOrbit := func(hostUUID string, hold fleet.WindowsZeroTouchEnrollHold) *fleet.Host {
		host, err := ds.EnrollOrbit(ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareUUID: hostUUID, OsqueryIdentifier: hostUUID, Platform: "windows"}),
			fleet.WithEnrollOrbitNodeKey(uuid.NewString()), fleet.WithEnrollOrbitWindowsZeroTouchHold(hold))
		require.NoError(t, err)
		return host
	}
	recorded := func(hostUUID string) bool {
		var found bool
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &found,
			`SELECT EXISTS (SELECT 1 FROM windows_zero_touch_deleted_hosts WHERE host_uuid = ?)`, hostUUID))
		return found
	}

	cases := []struct {
		name string
		// status is the host's zero-touch status when it's deleted, empty for a host that fleetd never asked to hold.
		status       fleet.WindowsZeroTouchStatus
		osqueryWaits bool
	}{
		{name: "awaiting the sign-in", status: fleet.WindowsZeroTouchAwaitingSignIn, osqueryWaits: true},
		{name: "setting up", status: fleet.WindowsZeroTouchSettingUp, osqueryWaits: true},
		{name: "setup failed", status: fleet.WindowsZeroTouchFailed, osqueryWaits: true},
		{name: "setup completed", status: fleet.WindowsZeroTouchCompleted},
		{name: "not a zero-touch host"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hostUUID := uuid.NewString()
			hold := fleet.WindowsZeroTouchEnrollHoldNew
			if c.status == "" {
				hold = fleet.WindowsZeroTouchEnrollHoldNone
			}
			host := enrollOrbit(hostUUID, hold)
			if c.status != "" && c.status != fleet.WindowsZeroTouchAwaitingSignIn {
				zt, err := ds.GetWindowsZeroTouchHost(ctx, host.ID)
				require.NoError(t, err)
				acct := newZeroTouchTestIdPAccount(t, ds, hostUUID+"@example.com")
				signedIn, _, err := ds.SignInWindowsZeroTouchHost(ctx, host.ID, *zt.SignInToken, acct.UUID)
				require.NoError(t, err)
				require.True(t, signedIn)
			}
			if c.status == fleet.WindowsZeroTouchFailed || c.status == fleet.WindowsZeroTouchCompleted {
				changed, err := ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, c.status)
				require.NoError(t, err)
				require.True(t, changed)
			}
			require.NoError(t, ds.DeleteHost(ctx, host.ID))
			require.Equal(t, c.osqueryWaits, recorded(hostUUID))

			_, err := enrollOsquery(hostUUID)
			if !c.osqueryWaits {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, fleet.ErrOsqueryEnrollWaitsForWindowsZeroTouchHost)
			_, err = ds.HostLiteByIdentifier(ctx, hostUUID)
			require.True(t, fleet.IsNotFound(err), "osquery didn't create the host")

			// fleetd's enrollment finds no host, so Fleet holds it as a new one, and osquery then enrolls into it.
			allowed, refusal, err := ds.WindowsZeroTouchHoldAllowed(ctx,
				fleet.OrbitHostInfo{HardwareUUID: hostUUID, OsqueryIdentifier: hostUUID, Platform: "windows"}, false, false)
			require.NoError(t, err)
			require.True(t, allowed, refusal)
			heldAgain := enrollOrbit(hostUUID, fleet.WindowsZeroTouchEnrollHoldNew)
			require.NotEqual(t, host.ID, heldAgain.ID)
			zt, err := ds.GetWindowsZeroTouchHost(ctx, heldAgain.ID)
			require.NoError(t, err)
			require.True(t, zt.Held())
			require.False(t, recorded(hostUUID))
			osqueryHost, err := enrollOsquery(hostUUID)
			require.NoError(t, err)
			require.Equal(t, heldAgain.ID, osqueryHost.ID)
		})
	}

	t.Run("a device that stays away past the retention", func(t *testing.T) {
		hostUUID := uuid.NewString()
		require.NoError(t, ds.DeleteHost(ctx, enrollOrbit(hostUUID, fleet.WindowsZeroTouchEnrollHoldNew).ID))
		recent := uuid.NewString()
		require.NoError(t, ds.DeleteHost(ctx, enrollOrbit(recent, fleet.WindowsZeroTouchEnrollHoldNew).ID))
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`UPDATE windows_zero_touch_deleted_hosts SET deleted_at = NOW(6) - INTERVAL ? DAY WHERE host_uuid = ?`,
				windowsZeroTouchDeletedHostRetentionDays, hostUUID)
			return err
		})
		_, err := enrollOsquery(hostUUID)
		require.NoError(t, err)
		require.True(t, recorded(hostUUID))
		require.NoError(t, ds.CleanupWindowsZeroTouchDeletedHosts(ctx))
		require.False(t, recorded(hostUUID))
		require.True(t, recorded(recent))
	})
}
