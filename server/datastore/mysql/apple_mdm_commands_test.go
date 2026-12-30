package mysql

// Tests for apple_mdm_commands.go. See that file for what belongs here.

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/VividCortex/mysqlerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/platform/logging"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMDMAppleCommands(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"TestGetMDMAppleCommandResults", testGetMDMAppleCommandResults},
		{"LockUnlockWipeMacOS", testLockUnlockWipeMacOS},
		{"ListIOSAndIPadOSToRefetch", testListIOSAndIPadOSToRefetch},
		{"ListIOSAndIPadOSToRefetchBatching", testListIOSAndIPadOSToRefetchBatching},
		{"ListAppleMDMOnlyDevicesToRefetchIncludesTvOS", testListAppleMDMOnlyDevicesToRefetchIncludesTvOS},
		{"GetEnrollmentIDsWithPendingMDMAppleCommands", testGetEnrollmentIDsWithPendingMDMAppleCommands},
		{"HostMDMCommands", testHostMDMCommands},
		{"HostMDMCommandsUUID", testHostMDMCommandsUUID},
		{"CleanupHostMDMCommandsQueueAware", testCleanupHostMDMCommandsQueueAware},
		{"IsMDMAppleCommandQueuedForEnrollment", testIsMDMAppleCommandQueuedForEnrollment},
		{"TestLockUnlockWipeIphone", testLockUnlockWipeIphone},
		{"CancelHostMDMCommand", testCancelHostMDMCommand},
		{"RestoreCanceledLockWipeOnAck", testRestoreCanceledLockWipeOnAck},
		{"TestOrphanMDMCommandRef", testOrphanMDMCommandRef},
		{"TestGetLatestAppleMDMCommandOfType", testGetLatestAppleMDMCommandOfType},
		{"TestSetLockCommandForLostModeCheckin", testSetLockCommandForLostModeCheckin},
		{"DeviceLocation", testDeviceLocation},
		{"CleanupStaleNanoRefetchCommands", testCleanupStaleNanoRefetchCommands},
	}

	for _, c := range cases {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func testGetMDMAppleCommandResults(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// no enrolled host, unknown command
	res, err := ds.GetMDMAppleCommandResults(ctx, uuid.New().String(), "")
	require.NoError(t, err)
	require.Empty(t, res)

	p, err := ds.GetMDMCommandPlatform(ctx, uuid.New().String())
	require.True(t, fleet.IsNotFound(err))
	require.Empty(t, p)

	// create some hosts, all enrolled
	enrolledHosts := make([]*fleet.Host, 3)
	for i := range 3 {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      fmt.Sprintf("test-host%d-name", i),
			OsqueryHostID: new(fmt.Sprintf("osquery-%d", i)),
			NodeKey:       new(fmt.Sprintf("nodekey-%d", i)),
			UUID:          fmt.Sprintf("test-uuid-%d", i),
			Platform:      "darwin",
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, h, false)
		enrolledHosts[i] = h
		t.Logf("enrolled host [%d]: %s", i, h.UUID)
	}

	// create a non-enrolled host
	i := 3
	unenrolledHost, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      fmt.Sprintf("test-host%d-name", i),
		OsqueryHostID: new(fmt.Sprintf("osquery-%d", i)),
		NodeKey:       new(fmt.Sprintf("nodekey-%d", i)),
		UUID:          fmt.Sprintf("test-uuid-%d", i),
		Platform:      "darwin",
	})
	require.NoError(t, err)

	commander, storage := createMDMAppleCommanderAndStorage(t, ds)

	// enqueue a command for an unenrolled host fails with a foreign key error (no enrollment)
	uuid1 := uuid.New().String()
	err = commander.EnqueueCommand(ctx, []string{unenrolledHost.UUID}, createRawAppleCmd("ProfileList", uuid1))
	require.Error(t, err)
	var mysqlErr *mysql.MySQLError
	require.ErrorAs(t, err, &mysqlErr)
	require.NotNil(t, mysqlErr)
	require.Equal(t, uint16(mysqlerr.ER_NO_REFERENCED_ROW_2), mysqlErr.Number)

	// command has no results
	res, err = ds.GetMDMAppleCommandResults(ctx, uuid1, "")
	require.NoError(t, err)
	require.Empty(t, res)

	p, err = ds.GetMDMCommandPlatform(ctx, uuid1)
	require.True(t, fleet.IsNotFound(err))
	require.Empty(t, p)

	// enqueue a command for a couple of enrolled hosts
	uuid2 := uuid.New().String()
	rawCmd2 := createRawAppleCmd("ProfileList", uuid2)
	err = commander.EnqueueCommand(ctx, []string{enrolledHosts[0].UUID, enrolledHosts[1].UUID}, rawCmd2)
	require.NoError(t, err)

	// command has no results yet
	res, err = ds.GetMDMAppleCommandResults(ctx, uuid2, "")
	require.NoError(t, err)
	require.Len(t, res, 2)
	for _, r := range res {
		require.Equal(t, r.CommandUUID, uuid2)
		require.Equal(t, "Pending", r.Status)
		require.Equal(t, "ProfileList", r.RequestType)
		require.Empty(t, r.Result)
		require.Equal(t, []byte(rawCmd2), r.Payload)
	}
	p, err = ds.GetMDMCommandPlatform(ctx, uuid2)
	require.NoError(t, err)
	require.Equal(t, "darwin", p)

	// simulate a result for enrolledHosts[0]
	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[0].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid2,
		Status:      "Acknowledged",
		Raw:         []byte(rawCmd2),
	})
	require.NoError(t, err)

	// command has a result for [0]
	res, err = ds.GetMDMAppleCommandResults(ctx, uuid2, "")
	require.NoError(t, err)
	require.Len(t, res, 2)
	for _, r := range res {
		require.Equal(t, r.CommandUUID, uuid2)
		require.Equal(t, "ProfileList", r.RequestType)
		require.Equal(t, []byte(rawCmd2), r.Payload)
		if r.HostUUID == enrolledHosts[0].UUID {
			require.Equal(t, "Acknowledged", r.Status)
			require.Equal(t, r.Result, []byte(rawCmd2))
		} else {
			require.Equal(t, r.HostUUID, enrolledHosts[1].UUID)
			require.Equal(t, "Pending", r.Status)
			require.Empty(t, r.Result)
		}
	}
	p, err = ds.GetMDMCommandPlatform(ctx, uuid2)
	require.NoError(t, err)
	require.Equal(t, "darwin", p)

	// simulate a result for enrolledHosts[1]
	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[1].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid2,
		Status:      "Error",
		Raw:         []byte(rawCmd2),
	})
	require.NoError(t, err)

	// command has both results
	res, err = ds.GetMDMAppleCommandResults(ctx, uuid2, "")
	require.NoError(t, err)
	require.Len(t, res, 2)

	require.NotZero(t, res[0].UpdatedAt)
	res[0].UpdatedAt = time.Time{}
	require.NotZero(t, res[1].UpdatedAt)
	res[1].UpdatedAt = time.Time{}

	require.ElementsMatch(t, res, []*fleet.MDMCommandResult{
		{
			HostUUID:    enrolledHosts[0].UUID,
			CommandUUID: uuid2,
			Status:      "Acknowledged",
			RequestType: "ProfileList",
			Result:      []byte(rawCmd2),
			Payload:     []byte(rawCmd2),
		},
		{
			HostUUID:    enrolledHosts[1].UUID,
			CommandUUID: uuid2,
			Status:      "Error",
			RequestType: "ProfileList",
			Result:      []byte(rawCmd2),
			Payload:     []byte(rawCmd2),
		},
	})

	p, err = ds.GetMDMCommandPlatform(ctx, uuid2)
	require.NoError(t, err)
	require.Equal(t, "darwin", p)

	// delete host [0] and verify that it didn't delete its command results
	err = ds.DeleteHost(ctx, enrolledHosts[0].ID)
	require.NoError(t, err)

	res, err = ds.GetMDMAppleCommandResults(ctx, uuid2, "")
	require.NoError(t, err)
	require.Len(t, res, 2)

	require.NotZero(t, res[0].UpdatedAt)
	res[0].UpdatedAt = time.Time{}
	require.NotZero(t, res[1].UpdatedAt)
	res[1].UpdatedAt = time.Time{}
	require.ElementsMatch(t, res, []*fleet.MDMCommandResult{
		{
			HostUUID:    enrolledHosts[0].UUID,
			CommandUUID: uuid2,
			Status:      "Acknowledged",
			RequestType: "ProfileList",
			Result:      []byte(rawCmd2),
			Payload:     []byte(rawCmd2),
		},
		{
			HostUUID:    enrolledHosts[1].UUID,
			CommandUUID: uuid2,
			Status:      "Error",
			RequestType: "ProfileList",
			Result:      []byte(rawCmd2),
			Payload:     []byte(rawCmd2),
		},
	})

	p, err = ds.GetMDMCommandPlatform(ctx, uuid2)
	require.NoError(t, err)
	require.Equal(t, "darwin", p)
}

// deviceLockPlist builds a realistic DeviceLock command payload so tests
// exercise the PIN recovery parse in restoreCanceledLockWipeRef.
func deviceLockPlist(cmdUUID, pin string) []byte {
	return fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Command</key>
	<dict>
		<key>PIN</key>
		<string>%s</string>
		<key>RequestType</key>
		<string>DeviceLock</string>
	</dict>
	<key>CommandUUID</key>
	<string>%s</string>
</dict>
</plist>`, pin, cmdUUID)
}

func testCancelHostMDMCommand(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newEnrolledHost := func(t *testing.T, id, platform string) *fleet.Host {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "host-" + id,
			OsqueryHostID: new("osq-" + id),
			NodeKey:       new("nk-" + id),
			UUID:          "uuid-" + id,
			Platform:      platform,
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, host, false)
		return host
	}

	appleStore, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	queueActive := func(t *testing.T, hostUUID, cmdUUID string) bool {
		var active bool
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &active,
				`SELECT active FROM nano_enrollment_queue WHERE id = ? AND command_uuid = ?`, hostUUID, cmdUUID)
		})
		return active
	}
	hostMDMActions := func(t *testing.T, hostID uint) (lockRef, wipeRef, unlockPin *string) {
		var row struct {
			LockRef   *string `db:"lock_ref"`
			WipeRef   *string `db:"wipe_ref"`
			UnlockPin *string `db:"unlock_pin"`
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &row,
				`SELECT lock_ref, wipe_ref, unlock_pin FROM host_mdm_actions WHERE host_id = ?`, hostID)
		})
		return row.LockRef, row.WipeRef, row.UnlockPin
	}

	t.Run("pending DeviceLock", func(t *testing.T) {
		host := newEnrolledHost(t, "lock", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "123456"))

		reqType, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)
		require.Equal(t, "DeviceLock", reqType)

		require.False(t, queueActive(t, host.UUID, cmd.CommandUUID))
		lockRef, _, pin := hostMDMActions(t, host.ID)
		require.Nil(t, lockRef)
		require.Nil(t, pin)

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)

		// second cancel of the same command is a not-found
		_, err = ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err))

		// a fresh lock can be issued with a new PIN
		relock := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		relock.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, relock, "654321"))
		status, err = ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, true, false)
	})

	t.Run("pending EnableLostMode", func(t *testing.T) {
		host := newEnrolledHost(t, "lostmode", "ios")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "EnableLostMode"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, ""))

		reqType, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)
		require.Equal(t, "EnableLostMode", reqType)

		require.False(t, queueActive(t, host.UUID, cmd.CommandUUID))
		lockRef, _, _ := hostMDMActions(t, host.ID)
		require.Nil(t, lockRef)
	})

	t.Run("pending EraseDevice", func(t *testing.T) {
		host := newEnrolledHost(t, "wipe", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "EraseDevice"
		require.NoError(t, appleStore.EnqueueDeviceWipeCommand(ctx, host, cmd))

		reqType, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)
		require.Equal(t, "EraseDevice", reqType)

		require.False(t, queueActive(t, host.UUID, cmd.CommandUUID))
		_, wipeRef, _ := hostMDMActions(t, host.ID)
		require.Nil(t, wipeRef)

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)
	})

	t.Run("pending ClearPasscode leaves host_mdm_actions untouched", func(t *testing.T) {
		host := newEnrolledHost(t, "clearpass", "ios")
		lostMode := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		lostMode.Command.RequestType = "EnableLostMode"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, lostMode, ""))

		clearCmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		clearCmd.Command.RequestType = "ClearPasscode"
		_, err := appleStore.EnqueueCommand(ctx, []string{host.UUID}, &mdm.CommandWithSubtype{Command: *clearCmd, Subtype: mdm.CommandSubtypeNone})
		require.NoError(t, err)

		reqType, err := ds.CancelHostMDMCommand(ctx, host, clearCmd.CommandUUID)
		require.NoError(t, err)
		require.Equal(t, "ClearPasscode", reqType)

		require.False(t, queueActive(t, host.UUID, clearCmd.CommandUUID))
		require.True(t, queueActive(t, host.UUID, lostMode.CommandUUID))
		lockRef, _, _ := hostMDMActions(t, host.ID)
		require.NotNil(t, lockRef)
		require.Equal(t, lostMode.CommandUUID, *lockRef)
	})

	t.Run("not found", func(t *testing.T) {
		host := newEnrolledHost(t, "notfound", "darwin")
		other := newEnrolledHost(t, "notfound-other", "darwin")

		_, err := ds.CancelHostMDMCommand(ctx, host, "no-such-command")
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err))

		// a command enqueued for another host is a not-found too
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, other, cmd, "123456"))
		_, err = ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err))
		require.True(t, queueActive(t, other.UUID, cmd.CommandUUID))
	})

	t.Run("non-cancelable request type", func(t *testing.T) {
		host := newEnrolledHost(t, "profile", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "InstallProfile"
		_, err := appleStore.EnqueueCommand(ctx, []string{host.UUID}, &mdm.CommandWithSubtype{Command: *cmd, Subtype: mdm.CommandSubtypeNone})
		require.NoError(t, err)

		_, err = ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.Error(t, err)
		require.ErrorContains(t, err, "Only lock, wipe, and clear passcode commands can be canceled")
		require.True(t, queueActive(t, host.UUID, cmd.CommandUUID))
	})

	t.Run("already ran", func(t *testing.T) {
		host := newEnrolledHost(t, "ran", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "123456"))
		require.NoError(t, appleStore.StoreCommandReport(&mdm.Request{
			EnrollID: &mdm.EnrollID{ID: host.UUID},
			Context:  ctx,
		}, &mdm.CommandResults{CommandUUID: cmd.CommandUUID, Status: "Acknowledged", Raw: cmd.Raw}))

		_, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.Error(t, err)
		require.ErrorContains(t, err, "The command has already run on the host")

		// nothing was touched
		require.True(t, queueActive(t, host.UUID, cmd.CommandUUID))
		lockRef, _, pin := hostMDMActions(t, host.ID)
		require.NotNil(t, lockRef)
		require.Equal(t, cmd.CommandUUID, *lockRef)
		require.NotNil(t, pin)
		require.Equal(t, "123456", *pin)
	})

	t.Run("NotNow result does not block the cancel", func(t *testing.T) {
		host := newEnrolledHost(t, "notnow", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "123456"))
		require.NoError(t, appleStore.StoreCommandReport(&mdm.Request{
			EnrollID: &mdm.EnrollID{ID: host.UUID},
			Context:  ctx,
		}, &mdm.CommandResults{CommandUUID: cmd.CommandUUID, Status: "NotNow", Raw: cmd.Raw}))

		reqType, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)
		require.Equal(t, "DeviceLock", reqType)
		require.False(t, queueActive(t, host.UUID, cmd.CommandUUID))
	})

	t.Run("raw command without host_mdm_actions bookkeeping", func(t *testing.T) {
		host := newEnrolledHost(t, "raw", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "DeviceLock"
		_, err := appleStore.EnqueueCommand(ctx, []string{host.UUID}, &mdm.CommandWithSubtype{Command: *cmd, Subtype: mdm.CommandSubtypeNone})
		require.NoError(t, err)

		reqType, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)
		require.Equal(t, "DeviceLock", reqType)
		require.False(t, queueActive(t, host.UUID, cmd.CommandUUID))

		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM host_mdm_actions WHERE host_id = ?`, host.ID)
		})
		require.Zero(t, count)
	})
}

func testRestoreCanceledLockWipeOnAck(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newEnrolledHost := func(t *testing.T, id, platform string) *fleet.Host {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "host-" + id,
			OsqueryHostID: new("osq-" + id),
			NodeKey:       new("nk-" + id),
			UUID:          "uuid-" + id,
			Platform:      platform,
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, host, false)
		return host
	}

	appleStore, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	ack := func(t *testing.T, host *fleet.Host, cmd *mdm.Command, status string) {
		require.NoError(t, appleStore.StoreCommandReport(&mdm.Request{
			EnrollID: &mdm.EnrollID{ID: host.UUID},
			Context:  ctx,
		}, &mdm.CommandResults{CommandUUID: cmd.CommandUUID, Status: status, Raw: []byte("<?xml")}))
	}
	queueActive := func(t *testing.T, hostUUID, cmdUUID string) bool {
		var active bool
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &active,
				`SELECT active FROM nano_enrollment_queue WHERE id = ? AND command_uuid = ?`, hostUUID, cmdUUID)
		})
		return active
	}

	t.Run("canceled DeviceLock acked by the device restores the lock and PIN", func(t *testing.T) {
		host := newEnrolledHost(t, "heal-lock", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString()}
		cmd.Command.RequestType = "DeviceLock"
		cmd.Raw = deviceLockPlist(cmd.CommandUUID, "123456")
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "123456"))

		_, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)

		// the device had already fetched the command and executes it anyway
		ack(t, host, cmd, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "DeviceLock", true))

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, false, true, false, false, false, false)
		require.Equal(t, "123456", status.UnlockPIN)
		require.True(t, queueActive(t, host.UUID, cmd.CommandUUID))
	})

	t.Run("canceled EraseDevice acked by the device restores the wiped state", func(t *testing.T) {
		host := newEnrolledHost(t, "heal-wipe", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "EraseDevice"
		require.NoError(t, appleStore.EnqueueDeviceWipeCommand(ctx, host, cmd))

		_, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)

		ack(t, host, cmd, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "EraseDevice", true))

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, false, false, true, false, false, false)
	})

	t.Run("canceled EnableLostMode acked by the device restores the lock", func(t *testing.T) {
		host := newEnrolledHost(t, "heal-lostmode", "ios")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "EnableLostMode"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, ""))

		_, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)

		ack(t, host, cmd, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "EnableLostMode", true))
		require.NoError(t, ds.InsertHostLocationData(ctx, fleet.HostLocationData{HostID: host.ID, Latitude: 42.42, Longitude: -42.42}))

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, false, true, false, false, false, false)
	})

	t.Run("Error result does not restore anything", func(t *testing.T) {
		host := newEnrolledHost(t, "heal-error", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString()}
		cmd.Command.RequestType = "DeviceLock"
		cmd.Raw = deviceLockPlist(cmd.CommandUUID, "123456")
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "123456"))

		_, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)

		ack(t, host, cmd, "Error")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "DeviceLock", false))

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)
		require.False(t, queueActive(t, host.UUID, cmd.CommandUUID))
	})

	t.Run("never-canceled raw command ack stays a no-op", func(t *testing.T) {
		host := newEnrolledHost(t, "heal-raw", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString()}
		cmd.Command.RequestType = "DeviceLock"
		cmd.Raw = deviceLockPlist(cmd.CommandUUID, "123456")
		_, err := appleStore.EnqueueCommand(ctx, []string{host.UUID}, &mdm.CommandWithSubtype{Command: *cmd, Subtype: mdm.CommandSubtypeNone})
		require.NoError(t, err)

		ack(t, host, cmd, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "DeviceLock", true))

		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM host_mdm_actions WHERE host_id = ?`, host.ID)
		})
		require.Zero(t, count)
	})

	t.Run("canceled PIN-less raw lock ack skips the restore without failing", func(t *testing.T) {
		// A raw DeviceLock via POST /commands/run carries no PIN; failing here
		// would poison every re-delivery of the device's report.
		host := newEnrolledHost(t, "heal-raw-nopin", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "DeviceLock"
		_, err := appleStore.EnqueueCommand(ctx, []string{host.UUID}, &mdm.CommandWithSubtype{Command: *cmd, Subtype: mdm.CommandSubtypeNone})
		require.NoError(t, err)

		_, err = ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)

		ack(t, host, cmd, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "DeviceLock", true))

		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM host_mdm_actions WHERE host_id = ?`, host.ID)
		})
		require.Zero(t, count)
	})

	t.Run("late wipe ack wins over a newer pending lock", func(t *testing.T) {
		// Mirrors the normal wipe-ack semantics: a successful wipe always
		// clears any lock state, restored or not — the device is gone.
		host := newEnrolledHost(t, "heal-wipe-wins", "darwin")
		wipeCmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		wipeCmd.Command.RequestType = "EraseDevice"
		require.NoError(t, appleStore.EnqueueDeviceWipeCommand(ctx, host, wipeCmd))

		_, err := ds.CancelHostMDMCommand(ctx, host, wipeCmd.CommandUUID)
		require.NoError(t, err)

		lockCmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		lockCmd.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, lockCmd, "222222"))

		ack(t, host, wipeCmd, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, wipeCmd.CommandUUID, "EraseDevice", true))

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, false, false, true, false, false, false)
		require.Empty(t, status.UnlockPIN)
	})

	t.Run("late ack never clobbers a newer lock's ref and PIN", func(t *testing.T) {
		host := newEnrolledHost(t, "heal-noclobber", "darwin")
		cmdA := &mdm.Command{CommandUUID: uuid.NewString()}
		cmdA.Command.RequestType = "DeviceLock"
		cmdA.Raw = deviceLockPlist(cmdA.CommandUUID, "111111")
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmdA, "111111"))

		_, err := ds.CancelHostMDMCommand(ctx, host, cmdA.CommandUUID)
		require.NoError(t, err)

		cmdB := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmdB.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmdB, "222222"))

		ack(t, host, cmdA, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmdA.CommandUUID, "DeviceLock", true))

		// B's pending lock is untouched; A's lifecycle resolves via B's
		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, true, false)
		require.Equal(t, "222222", status.UnlockPIN)
	})
}

func testLockUnlockWipeMacOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: new("1337"),
		NodeKey:       new("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	status, err := ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)

	// default state
	checkLockWipeState(t, status, true, false, false, false, false, false)

	appleStore, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	// record a request to lock the host
	cmd := &mdm.Command{
		CommandUUID: "command-uuid",
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "DeviceLock"
	err = appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "123456")
	require.NoError(t, err)

	// it is now pending lock
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, true, false)

	// record a command result to simulate locked state
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Acknowledged",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "DeviceLock", true)
	require.NoError(t, err)

	// it is now locked
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, true, false, false, false, false)

	// request an unlock. This is a NOOP for Apple MDM.
	err = ds.UnlockHostManually(ctx, host.ID, host.FleetPlatform(), time.Now().UTC())
	require.NoError(t, err)

	// it is still locked
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, true, false, false, false, false)

	err = ds.CleanAppleMDMLock(ctx, host.UUID)
	require.NoError(t, err)
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, true, false, false, false, false)

	// backdate unlock_ref to simulate the device having been locked for more than the MDMLockCleanupMinutes
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			fmt.Sprintf(`UPDATE host_mdm_actions hma JOIN hosts h ON hma.host_id = h.id
			SET hma.unlock_ref = DATE_FORMAT(UTC_TIMESTAMP() - INTERVAL %d MINUTE, '%%Y-%%m-%%d %%H:%%i:%%s')
			WHERE h.uuid = ?`, MDMLockCleanupMinutes+1), host.UUID)
		return err
	})

	// execute CleanAppleMDMLock to simulate successful unlock
	err = ds.CleanAppleMDMLock(ctx, host.UUID)
	require.NoError(t, err)

	// it is back to unlocked state
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, false)
	require.Empty(t, status.UnlockPIN)

	// record a request to wipe the host
	cmd = &mdm.Command{
		CommandUUID: uuid.NewString(),
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "EraseDevice"
	err = appleStore.EnqueueDeviceWipeCommand(ctx, host, cmd)
	require.NoError(t, err)

	// it is now pending wipe
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, true)

	// record a command result failure to simulate failed wipe (back to unlocked)
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Error",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, cmd.Command.RequestType, false)
	require.NoError(t, err)

	// it is back to unlocked
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, false)

	// record a new request to wipe the host
	cmd = &mdm.Command{
		CommandUUID: uuid.NewString(),
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "EraseDevice"
	err = appleStore.EnqueueDeviceWipeCommand(ctx, host, cmd)
	require.NoError(t, err)

	// it is back to pending wipe
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, true)

	// record a command result success to simulate wipe
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Acknowledged",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, cmd.Command.RequestType, true)
	require.NoError(t, err)

	// it is wiped
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, false, true, false, false, false)
}

func testLockUnlockWipeIphone(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: new("1337"),
		NodeKey:       new("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "ios",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	status, err := ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)

	// default state
	checkLockWipeState(t, status, true, false, false, false, false, false)

	appleStore, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	require.NoError(t, ds.SetOrUpdateHostMDMAppleDeviceVitals(ctx, host.UUID, fleet.MDMAppleDeviceVitals{IsMDMLostModeEnabled: new(false)}))
	// A command that fails doesn't change whether Lost Mode is on.
	checkLostModeAfterFailure := func(requestType string, want bool) {
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, uuid.NewString(), requestType, false))
		require.NoError(t, ds.LoadHostMDMAppleDeviceVitals(ctx, host))
		require.Equal(t, &want, host.IsMDMLostModeEnabled)
	}
	checkLostModeAfterFailure("EnableLostMode", false)

	// record a request to enable lost mode on the host
	cmd := &mdm.Command{
		CommandUUID: uuid.NewString(),
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "EnableLostMode"
	err = appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "")
	require.NoError(t, err)

	// it is now pending lock
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, true, false)

	// record a command result to simulate locked state
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Acknowledged",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "EnableLostMode", true)
	require.NoError(t, err)
	checkLostModeAfterFailure("DisableLostMode", true)

	// Record a location from the DeviceLocation command
	err = ds.InsertHostLocationData(ctx, fleet.HostLocationData{HostID: host.ID, Latitude: 42.42, Longitude: -42.42})
	require.NoError(t, err)

	// it is now locked
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, true, false, false, false, false)

	// record a request to disable lost mode on the host
	cmd = &mdm.Command{
		CommandUUID: uuid.NewString(),
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "DisableLostMode"
	err = appleStore.EnqueueDeviceUnlockCommand(ctx, host, cmd)
	require.NoError(t, err)

	// it is now pending unlock
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, true, false, true, false, false)

	// record a command result to simulate unlocked state
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Acknowledged",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "DisableLostMode", true)
	require.NoError(t, err)
	checkLostModeAfterFailure("DisableLostMode", false)

	// it is now unlocked
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, false)

	// record a request to wipe the host
	cmd = &mdm.Command{
		CommandUUID: uuid.NewString(),
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "EraseDevice"
	err = appleStore.EnqueueDeviceWipeCommand(ctx, host, cmd)
	require.NoError(t, err)

	// it is now pending wipe
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, true)

	// record a command result failure to simulate failed wipe (back to unlocked)
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Error",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, cmd.Command.RequestType, false)
	require.NoError(t, err)

	// it is back to unlocked
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, false)

	// record a new request to wipe the host
	cmd = &mdm.Command{
		CommandUUID: uuid.NewString(),
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "EraseDevice"
	err = appleStore.EnqueueDeviceWipeCommand(ctx, host, cmd)
	require.NoError(t, err)

	// it is back to pending wipe
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, true)

	// record a command result success to simulate wipe
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Acknowledged",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, cmd.Command.RequestType, true)
	require.NoError(t, err)

	// it is wiped
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, false, true, false, false, false)
}

func testOrphanMDMCommandRef(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const orphanUUID = "orphan-command-uuid"

	oldLogger := ds.logger
	t.Cleanup(func() { ds.logger = oldLogger })
	buf := &bytes.Buffer{}
	ds.logger = logging.NewSlogLogger(logging.Options{Output: buf, Debug: true})

	t.Run("darwin orphan lock_ref", func(t *testing.T) {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "orphan-lock-darwin",
			OsqueryHostID: new("orphan-lock-darwin"),
			NodeKey:       new("orphan-lock-darwin"),
			UUID:          "orphan-lock-darwin-uuid",
			Platform:      "darwin",
		})
		require.NoError(t, err)

		// insert a lock_ref pointing to a non-existent MDM command (orphan reference)
		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO host_mdm_actions (host_id, lock_ref, fleet_platform) VALUES (?, ?, ?)`,
			host.ID, orphanUUID, "darwin")
		require.NoError(t, err)

		buf.Reset()
		// should return no error and appear unlocked (not pending lock, not locked)
		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)
		require.Nil(t, status.LockMDMCommand)
		require.Contains(t, buf.String(), "orphan lock MDM command reference")
	})

	t.Run("darwin orphan wipe_ref", func(t *testing.T) {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "orphan-wipe-darwin",
			OsqueryHostID: new("orphan-wipe-darwin"),
			NodeKey:       new("orphan-wipe-darwin"),
			UUID:          "orphan-wipe-darwin-uuid",
			Platform:      "darwin",
		})
		require.NoError(t, err)

		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO host_mdm_actions (host_id, wipe_ref, fleet_platform) VALUES (?, ?, ?)`,
			host.ID, orphanUUID, "darwin")
		require.NoError(t, err)

		buf.Reset()
		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)
		require.Nil(t, status.WipeMDMCommand)
		require.Contains(t, buf.String(), "orphan wipe MDM command reference")
	})

	t.Run("ios orphan lock_ref", func(t *testing.T) {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "orphan-lock-ios",
			OsqueryHostID: new("orphan-lock-ios"),
			NodeKey:       new("orphan-lock-ios"),
			UUID:          "orphan-lock-ios-uuid",
			Platform:      "ios",
		})
		require.NoError(t, err)

		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO host_mdm_actions (host_id, lock_ref, fleet_platform) VALUES (?, ?, ?)`,
			host.ID, orphanUUID, "ios")
		require.NoError(t, err)

		buf.Reset()
		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)
		require.Nil(t, status.LockMDMCommand)
		require.Contains(t, buf.String(), "orphan lock MDM command reference")
	})

	t.Run("ios orphan unlock_ref", func(t *testing.T) {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "orphan-unlock-ios",
			OsqueryHostID: new("orphan-unlock-ios"),
			NodeKey:       new("orphan-unlock-ios"),
			UUID:          "orphan-unlock-ios-uuid",
			Platform:      "ios",
		})
		require.NoError(t, err)

		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO host_mdm_actions (host_id, unlock_ref, fleet_platform) VALUES (?, ?, ?)`,
			host.ID, orphanUUID, "ios")
		require.NoError(t, err)

		buf.Reset()
		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)
		require.Nil(t, status.UnlockMDMCommand)
		require.Contains(t, buf.String(), "orphan unlock MDM command reference")
	})
}

func testListIOSAndIPadOSToRefetch(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	refetchInterval := 1 * time.Hour
	hostCount := 0
	newHost := func(platform string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       fmt.Sprintf("foobar%d", hostCount),
			OsqueryHostID:  new(fmt.Sprintf("foobar-%d", hostCount)),
			NodeKey:        new(fmt.Sprintf("foobar-%d", hostCount)),
			UUID:           fmt.Sprintf("foobar-%d", hostCount),
			Platform:       platform,
			HardwareSerial: fmt.Sprintf("foobar-%d", hostCount),
		})
		require.NoError(t, err)
		hostCount++
		return h
	}

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	// Test with no hosts.
	devices, err := ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Empty(t, devices)

	// Create a placeholder macOS host.
	_ = newHost("darwin")

	// Mock results incoming from depsync.Syncer
	depDevices := []godep.Device{
		{SerialNumber: "iOS0_SERIAL", DeviceFamily: "iPhone", OpType: "added"},
		{SerialNumber: "iPadOS0_SERIAL", DeviceFamily: "iPad", OpType: "added"},
		{SerialNumber: "iPod_SERIAL", DeviceFamily: "iPod", OpType: "added"},
	}
	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.Equal(t, int64(3), n)

	// Hosts are not enrolled yet (e.g. DEP enrolled)
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Empty(t, devices)

	// Now simulate the initial MDM checkin of the devices.
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "iOS0_UUID",
		HardwareSerial: "iOS0_SERIAL",
		HardwareModel:  "iPhone14,6",
		Platform:       "ios",
		OsqueryHostID:  new("iOS0_OSQUERY_HOST_ID"),
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	iOS0, err := ds.HostByIdentifier(ctx, "iOS0_SERIAL")
	require.NoError(t, err)
	nanoEnroll(t, ds, iOS0, false)
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "iPadOS0_UUID",
		HardwareSerial: "iPadOS0_SERIAL",
		HardwareModel:  "iPad13,18",
		Platform:       "ipados",
		OsqueryHostID:  new("iPadOS0_OSQUERY_HOST_ID"),
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	iPadOS0, err := ds.HostByIdentifier(ctx, "iPadOS0_SERIAL")
	require.NoError(t, err)
	nanoEnroll(t, ds, iPadOS0, false)

	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "iPod_UUID",
		HardwareSerial: "iPod_SERIAL",
		HardwareModel:  "iPod 7",
		Platform:       "ios",
		OsqueryHostID:  new("iPod_OSQUERY_HOST_ID"),
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	iPod, err := ds.HostByIdentifier(ctx, "iPod_SERIAL")
	require.NoError(t, err)
	nanoEnroll(t, ds, iPod, false)

	// Test with hosts but empty state in nanomdm command tables.
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Len(t, devices, 3)
	uuids := []string{devices[0].UUID, devices[1].UUID, devices[2].UUID}
	slices.Sort(uuids)
	assert.Equal(t, []string{"iOS0_UUID", "iPadOS0_UUID", "iPod_UUID"}, uuids)
	assert.Empty(t, devices[0].CommandsAlreadySent)
	assert.Empty(t, devices[1].CommandsAlreadySent)
	assert.Empty(t, devices[2].CommandsAlreadySent)

	// Simulate the DeviceInformation ack handler clearing refetch_requested on
	// all three devices: from now on, only the staleness check (or a new
	// manual refetch) drives them back into the list.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET refetch_requested = 0 WHERE id IN (?, ?, ?)`,
			iOS0.ID, iPadOS0.ID, iPod.ID)
		return err
	})

	// Set iOS detail_updated_at as 30 minutes in the past.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET detail_updated_at = DATE_SUB(NOW(), INTERVAL 30 MINUTE) WHERE id = ?`, iOS0.ID)
		return err
	})

	// iOS device should not be returned because it was refetched recently
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Len(t, devices, 2)
	require.Equal(t, "iPadOS0_UUID", devices[0].UUID)
	require.Equal(t, "iPod_UUID", devices[1].UUID)

	// Set iPadOS detail_updated_at as 30 minutes in the past.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET detail_updated_at = DATE_SUB(NOW(), INTERVAL 30 MINUTE) WHERE id = ?`, iPadOS0.ID)
		return err
	})

	// two devices are up to date now, only iPod should be returned
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.Equal(t, "iPod_UUID", devices[0].UUID)

	// set iPod device detail_updated_at as 30 minutes in the past.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET detail_updated_at = DATE_SUB(NOW(), INTERVAL 30 MINUTE) WHERE id = ?`, iPod.ID)
		return err
	})

	// all devices are up to date now, none should be returned
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Empty(t, devices)

	// Set iOS detail_updated_at as 2 hours in the past.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET detail_updated_at = DATE_SUB(NOW(), INTERVAL 2 HOUR) WHERE id = ?`, iOS0.ID)
		return err
	})

	// iOS device be returned because it is out of date.
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.Equal(t, "iOS0_UUID", devices[0].UUID)
	assert.Empty(t, devices[0].CommandsAlreadySent)

	// Update commands already sent to the devices and check that they are returned.
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{{
		HostID:      iOS0.ID,
		CommandType: fleet.RefetchAppsCommandUUIDPrefix,
	}}))
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.Equal(t, "iOS0_UUID", devices[0].UUID)
	require.Len(t, devices[0].CommandsAlreadySent, 1)
	assert.Equal(t, fleet.RefetchAppsCommandUUIDPrefix, devices[0].CommandsAlreadySent[0])

	// set iOS device to not be enabled in fleet MDM. No devices should be returned.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE nano_enrollments SET enabled = 0 WHERE id = ?`, iOS0.UUID)
		return err
	})
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Empty(t, devices)
}

func testListIOSAndIPadOSToRefetchBatching(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newMobileHost := func(name, platform string, detailAge time.Duration, refetchRequested bool) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:         name,
			UUID:             name + "-uuid",
			HardwareSerial:   name + "-serial",
			Platform:         platform,
			DetailUpdatedAt:  time.Now().Add(-detailAge),
			RefetchRequested: refetchRequested,
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, h, false)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_mdm (host_id, enrolled, server_url) VALUES (?, 1, '')`, h.ID)
			return err
		})
		return h
	}
	trackAll := func(h *fleet.Host) {
		require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{
			{HostID: h.ID, CommandType: fleet.RefetchAppsCommandUUIDPrefix},
			{HostID: h.ID, CommandType: fleet.RefetchCertsCommandUUIDPrefix},
			{HostID: h.ID, CommandType: fleet.RefetchDeviceCommandUUIDPrefix},
		}))
	}
	uuids := func(devices []fleet.AppleDevicesToRefetch) []string {
		var out []string
		for _, d := range devices {
			out = append(out, d.UUID)
		}
		return out
	}

	// Offline hosts: stalest of all, every refetch command still outstanding.
	for i := range 3 {
		trackAll(newMobileHost(fmt.Sprintf("offline%d", i), "ios", 48*time.Hour, false))
	}
	stale5h := newMobileHost("stale5h", "ipados", 5*time.Hour, false)
	newMobileHost("stale3h", "ios", 3*time.Hour, false)
	newMobileHost("stale2h", "ipados", 2*time.Hour, false)
	newMobileHost("fresh", "ios", 10*time.Minute, false)
	newMobileHost("requested", "ipados", 10*time.Minute, true)
	newMobileHost("mac", "darwin", 5*time.Hour, false)

	// Requested hosts come first, then stalest; offline hosts don't take slots.
	devices, err := ds.ListIOSAndIPadOSToRefetch(ctx, time.Hour, 3)
	require.NoError(t, err)
	require.Equal(t, []string{"requested-uuid", "stale5h-uuid", "stale3h-uuid"}, uuids(devices))

	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, time.Hour, 10)
	require.NoError(t, err)
	require.Equal(t, []string{"requested-uuid", "stale5h-uuid", "stale3h-uuid", "stale2h-uuid"}, uuids(devices))

	// A host with only some commands outstanding still needs the rest.
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{
		{HostID: stale5h.ID, CommandType: fleet.RefetchCertsCommandUUIDPrefix},
	}))
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, time.Hour, 2)
	require.NoError(t, err)
	require.Len(t, devices, 2)
	require.Equal(t, []string{"requested-uuid", "stale5h-uuid"}, uuids(devices))
	require.Equal(t, fleet.MDMCommandsAlreadySent{fleet.RefetchCertsCommandUUIDPrefix}, devices[1].CommandsAlreadySent)
	require.Empty(t, devices[0].CommandsAlreadySent)
}

func testListAppleMDMOnlyDevicesToRefetchIncludesTvOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	// Apple TVs must be picked up by the same refetcher as iPhones/iPads: they
	// have no osquery, so this cron is the only source of their inventory.
	err := ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "tvOS0_UUID",
		HardwareSerial: "tvOS0_SERIAL",
		HardwareModel:  "AppleTV14,1",
		Platform:       "tvos",
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	tvOS0, err := ds.HostByIdentifier(ctx, "tvOS0_SERIAL")
	require.NoError(t, err)
	nanoEnroll(t, ds, tvOS0, false)

	// Freshly enrolled: refetch_requested carries it into the very next tick
	// rather than waiting out the staleness window.
	require.True(t, tvOS0.RefetchRequested)

	devices, err := ds.ListIOSAndIPadOSToRefetch(ctx, 1*time.Hour, 10)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.Equal(t, "tvOS0_UUID", devices[0].UUID)
	// The refetcher buckets by platform to pick the right DeviceInformation
	// query keys, so the platform has to come back with the row.
	require.Equal(t, "tvos", devices[0].Platform)

	// Once the DeviceInformation ack clears the flag, only staleness brings it back.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE hosts SET refetch_requested = 0, detail_updated_at = DATE_SUB(NOW(), INTERVAL 30 MINUTE) WHERE id = ?`, tvOS0.ID)
		return err
	})
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, 1*time.Hour, 10)
	require.NoError(t, err)
	require.Empty(t, devices)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE hosts SET detail_updated_at = DATE_SUB(NOW(), INTERVAL 2 HOUR) WHERE id = ?`, tvOS0.ID)
		return err
	})
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, 1*time.Hour, 10)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.Equal(t, "tvOS0_UUID", devices[0].UUID)

	// The reviver re-creates Apple TVs that check in after being deleted from
	// Fleet, same as iPhones/iPads.
	ids, err := ds.ListMDMAppleEnrolledIPhoneIpadDeletedFromFleet(ctx, 10)
	require.NoError(t, err)
	require.Empty(t, ids)

	require.NoError(t, ds.DeleteHost(ctx, tvOS0.ID))

	ids, err = ds.ListMDMAppleEnrolledIPhoneIpadDeletedFromFleet(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, []string{"tvOS0_UUID"}, ids)
}

func testGetEnrollmentIDsWithPendingMDMAppleCommands(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	ids, err := ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.Empty(t, ids)

	var hosts []*fleet.Host
	hostUUIDToUserEnrollmentID := make(map[string]string)
	for i := range 10 {
		h := test.NewHost(t, ds, fmt.Sprintf("foo.local.%d", i), "1.1.1.1",
			fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now())
		hosts = append(hosts, h)
		nanoEnroll(t, ds, h, true)
		userEnrollment, err := ds.GetNanoMDMUserEnrollment(ctx, h.UUID)
		require.NoError(t, err)
		require.NotNil(t, userEnrollment)
		require.Equal(t, h.UUID, userEnrollment.DeviceID)
		hostUUIDToUserEnrollmentID[h.UUID] = userEnrollment.ID
	}

	ids, err = ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.Empty(t, ids)

	commander, storage := createMDMAppleCommanderAndStorage(t, ds)
	require.Len(t, hosts, 10)
	// insert a command for three hosts
	uuid1 := uuid.New().String()
	rawCmd1 := createRawAppleCmd("ListApps", uuid1)
	err = commander.EnqueueCommand(ctx, []string{hosts[0].UUID, hosts[1].UUID, hosts[2].UUID}, rawCmd1)
	require.NoError(t, err)

	ids, err = ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hosts[0].UUID, hosts[1].UUID, hosts[2].UUID}, ids)

	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: hosts[0].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid1,
		Status:      "Acknowledged",
		Raw:         []byte(rawCmd1),
	})
	require.NoError(t, err)

	// only hosts[1] and hosts[2] are returned now
	ids, err = ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hosts[1].UUID, hosts[2].UUID}, ids)

	// Enqueue some user channel commands
	// insert a command for three hosts
	uuid2 := uuid.New().String()
	rawCmd2 := createRawAppleCmd("InstallProfile", uuid2)
	err = commander.EnqueueCommand(ctx, []string{hostUUIDToUserEnrollmentID[hosts[3].UUID], hostUUIDToUserEnrollmentID[hosts[4].UUID], hostUUIDToUserEnrollmentID[hosts[5].UUID]}, rawCmd2)
	require.NoError(t, err)

	firstIds, err := ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hosts[1].UUID, hosts[2].UUID, hostUUIDToUserEnrollmentID[hosts[3].UUID], hostUUIDToUserEnrollmentID[hosts[4].UUID], hostUUIDToUserEnrollmentID[hosts[5].UUID]}, firstIds)

	// Get a list of pending ID's 3 times and match against the first list, to avoid test flakiness.
	// In a real world scenario it's okay for it to be the same as we will fetch it again later.
	allAttemptsWereEqual := true
	for range 3 {
		secondIds, err := ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
		require.NoError(t, err)
		isIdsEqual := assert.ObjectsAreEqualValues(firstIds, secondIds)
		if !isIdsEqual {
			allAttemptsWereEqual = false
			break
		}
	}
	require.False(t, allAttemptsWereEqual, "GetEnrollmentIDsWithPendingMDMAppleCommands returned the same result 3 times in a row")

	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: hostUUIDToUserEnrollmentID[hosts[3].UUID]},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid2,
		Status:      "Acknowledged",
		Raw:         []byte(rawCmd2),
	})
	require.NoError(t, err)

	ids, err = ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hosts[1].UUID, hosts[2].UUID, hostUUIDToUserEnrollmentID[hosts[4].UUID], hostUUIDToUserEnrollmentID[hosts[5].UUID]}, ids)
}

func testCleanupHostMDMCommandsQueueAware(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// small batches so the stale rows below span more than one delete
	hostMDMCommandsBatchSizeOrig := hostMDMCommandsBatchSize
	hostMDMCommandsBatchSize = 2
	t.Cleanup(func() {
		hostMDMCommandsBatchSize = hostMDMCommandsBatchSizeOrig
	})
	host := test.NewHost(t, ds, "cleanup-queue-aware.local", "1.1.1.1", "cqa-osquery-id", "cqa-node-key", time.Now())
	nanoEnroll(t, ds, host, true)
	userEnrollment, err := ds.GetNanoMDMUserEnrollment(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, userEnrollment)
	commander, _ := createMDMAppleCommanderAndStorage(t, ds)

	track := func(commandType, commandUUID string, age time.Duration) {
		require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{
			{HostID: host.ID, CommandType: commandType, CommandUUID: commandUUID},
		}))
		// updated_at auto-updates on write, so set the age explicitly after
		_, err := ds.writer(ctx).ExecContext(ctx,
			`UPDATE host_mdm_commands SET updated_at = NOW() - INTERVAL ? SECOND WHERE host_id = ? AND command_type = ?`,
			int(age.Seconds()), host.ID, commandType)
		require.NoError(t, err)
	}
	enqueue := func(enrollmentID string) string {
		cmdUUID := uuid.NewString()
		require.NoError(t, commander.EnqueueCommand(ctx, []string{enrollmentID}, createRawAppleCmd("DeviceInformation", cmdUUID)))
		return cmdUUID
	}
	report := func(enrollmentID, cmdUUID, status string) {
		// the table requires a plist-looking result body
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_command_results (id, command_uuid, status, result) VALUES (?, ?, ?, '<?xml version="1.0"?><plist/>')`,
			enrollmentID, cmdUUID, status)
		require.NoError(t, err)
	}

	const day = 24 * time.Hour

	// the command still waits in the queue: the row survives well past the
	// old 24h wipe, which is what stops the daily duplicate enqueues
	track("live", enqueue(host.UUID), 2*day)
	// a NotNow is not an answer, the command is still outstanding
	notNow := enqueue(host.UUID)
	report(host.UUID, notNow, "NotNow")
	track("not-now", notNow, 2*day)
	// a command queued on the user channel is found through the device
	track("user-channel", enqueue(userEnrollment.ID), 2*day)
	// answered: the ack handler normally clears this, the cleanup is the backstop
	acked := enqueue(host.UUID)
	report(host.UUID, acked, "Acknowledged")
	track("acked", acked, 2*time.Hour)
	// cleared from the queue (re-enrollment, SCEP renewal, wipe)
	cleared := enqueue(host.UUID)
	_, err = ds.writer(ctx).ExecContext(ctx, `UPDATE nano_enrollment_queue SET active = 0 WHERE command_uuid = ?`, cleared)
	require.NoError(t, err)
	track("cleared", cleared, 2*time.Hour)
	// never made it into the queue: orphaned only once past the grace window
	track("orphan-fresh", "REFETCH-never-queued-1", 0)
	track("orphan-old", "REFETCH-never-queued-2", 2*time.Hour)
	// pre-UUID rows keep the day-based rule
	track("legacy-fresh", "", 0)
	track("legacy-old", "", 2*day)

	require.NoError(t, ds.CleanupHostMDMCommands(ctx))

	commands, err := ds.GetHostMDMCommands(ctx, host.ID)
	require.NoError(t, err)
	remaining := make([]string, 0, len(commands))
	for _, c := range commands {
		remaining = append(remaining, c.CommandType)
	}
	require.ElementsMatch(t, []string{"live", "not-now", "user-channel", "orphan-fresh", "legacy-fresh"}, remaining)
}

func testHostMDMCommandsUUID(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	h, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("host-mdm-cmd-uuid-osquery-id"),
		NodeKey:         new("host-mdm-cmd-uuid-node-key"),
		UUID:            "host-mdm-cmd-uuid",
		Hostname:        "host-mdm-cmd-uuid",
	})
	require.NoError(t, err)

	get := func() []fleet.HostMDMCommand {
		commands, err := ds.GetHostMDMCommands(ctx, h.ID)
		require.NoError(t, err)
		return commands
	}

	tracked := fleet.HostMDMCommand{HostID: h.ID, CommandType: "refetch-t", CommandUUID: "refetch-t-uuid-new"}
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{tracked}))
	require.ElementsMatch(t, []fleet.HostMDMCommand{tracked}, get())

	// an ack of a stale duplicate must not clear the tracking row
	stale := tracked
	stale.CommandUUID = "refetch-t-uuid-old"
	require.NoError(t, ds.RemoveHostMDMCommand(ctx, stale))
	require.ElementsMatch(t, []fleet.HostMDMCommand{tracked}, get())

	// the ack of the tracked command clears it
	require.NoError(t, ds.RemoveHostMDMCommand(ctx, tracked))
	require.Empty(t, get())

	// a pre-UUID row (no recorded UUID) is cleared by any ack of its type
	legacy := fleet.HostMDMCommand{HostID: h.ID, CommandType: "refetch-t"}
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{legacy}))
	require.NoError(t, ds.RemoveHostMDMCommand(ctx, fleet.HostMDMCommand{
		HostID: h.ID, CommandType: "refetch-t", CommandUUID: "any-uuid",
	}))
	require.Empty(t, get())

	// a UUID-less remove keeps the pre-UUID semantics: the row goes regardless
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{tracked}))
	require.NoError(t, ds.RemoveHostMDMCommand(ctx, fleet.HostMDMCommand{HostID: h.ID, CommandType: "refetch-t"}))
	require.Empty(t, get())

	// re-tracking an existing row updates its UUID to the newest command
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{legacy}))
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{tracked}))
	require.ElementsMatch(t, []fleet.HostMDMCommand{tracked}, get())

	// a UUID-less re-track must not downgrade a recorded UUID: that would
	// strip the row of its ack-matching protection
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{legacy}))
	require.ElementsMatch(t, []fleet.HostMDMCommand{tracked}, get())

	// batch remove with a UUID only clears rows tracking that command...
	require.NoError(t, ds.RemoveHostMDMCommands(ctx, []uint{h.ID}, "refetch-t", "some-other-uuid"))
	require.ElementsMatch(t, []fleet.HostMDMCommand{tracked}, get())
	require.NoError(t, ds.RemoveHostMDMCommands(ctx, []uint{h.ID}, "refetch-t", tracked.CommandUUID))
	require.Empty(t, get())

	// ...and pre-UUID rows, which any batch remove clears
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{legacy}))
	require.NoError(t, ds.RemoveHostMDMCommands(ctx, []uint{h.ID}, "refetch-t", "any-uuid"))
	require.Empty(t, get())
}

func testHostMDMCommands(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	hostMDMCommandsBatchSizeOrig := hostMDMCommandsBatchSize
	hostMDMCommandsBatchSize = 2
	t.Cleanup(func() {
		hostMDMCommandsBatchSize = hostMDMCommandsBatchSizeOrig
	})

	// create a host
	h, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("host0-osquery-id"),
		NodeKey:         new("host0-node-key"),
		UUID:            "host0-test-mdm-profiles",
		Hostname:        "hostname0",
	})
	require.NoError(t, err)

	hostCommands := []fleet.HostMDMCommand{
		{
			HostID:      h.ID,
			CommandType: "command-1",
		},
		{
			HostID:      h.ID,
			CommandType: "command-2",
		},
		{
			HostID:      h.ID,
			CommandType: "command-3",
		},
	}

	badHostID := h.ID + 1
	allCommands := hostCommands
	allCommands = append(allCommands, fleet.HostMDMCommand{
		HostID:      badHostID,
		CommandType: "command-1",
	})
	err = ds.AddHostMDMCommands(ctx, allCommands)
	require.NoError(t, err)

	commands, err := ds.GetHostMDMCommands(ctx, h.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, hostCommands, commands)

	// Remove a command
	require.NoError(t, ds.RemoveHostMDMCommand(ctx, hostCommands[0]))

	commands, err = ds.GetHostMDMCommands(ctx, h.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, hostCommands[1:], commands)

	// Clean up commands, and make sure badHost commands have been removed, but others remain.
	commands, err = ds.GetHostMDMCommands(ctx, badHostID)
	require.NoError(t, err)
	assert.Len(t, commands, 1)

	require.NoError(t, ds.CleanupHostMDMCommands(ctx))
	commands, err = ds.GetHostMDMCommands(ctx, badHostID)
	require.NoError(t, err)
	assert.Empty(t, commands)

	commands, err = ds.GetHostMDMCommands(ctx, h.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, hostCommands[1:], commands)

	// Batch-remove one command type across multiple hosts.
	h2, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("host1-osquery-id"),
		NodeKey:         new("host1-node-key"),
		UUID:            "host1-test-mdm-profiles",
		Hostname:        "hostname1",
	})
	require.NoError(t, err)
	err = ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{
		{HostID: h2.ID, CommandType: "command-2"},
		{HostID: h2.ID, CommandType: "command-3"},
	})
	require.NoError(t, err)

	// No-op on an empty host list.
	require.NoError(t, ds.RemoveHostMDMCommands(ctx, nil, "command-2", ""))
	commands, err = ds.GetHostMDMCommands(ctx, h.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, hostCommands[1:], commands)

	require.NoError(t, ds.RemoveHostMDMCommands(ctx, []uint{h.ID, h2.ID, badHostID}, "command-2", ""))

	commands, err = ds.GetHostMDMCommands(ctx, h.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []fleet.HostMDMCommand{{HostID: h.ID, CommandType: "command-3"}}, commands)

	commands, err = ds.GetHostMDMCommands(ctx, h2.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []fleet.HostMDMCommand{{HostID: h2.ID, CommandType: "command-3"}}, commands)

	// RemoveHostMDMCommandByHostUUID has to tolerate two hosts sharing a UUID, which hosts.uuid
	// permits: it carries only a non-unique index, and cloned VMs and double-enrolled devices do
	// collide. Resolving the host with a scalar subselect would fail with ER_SUBQUERY_NO_1_ROW on
	// exactly those hosts, and its caller propagates that error rather than swallowing it.
	const sharedUUID = "shared-uuid-across-two-hosts"
	twinA, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(), LabelUpdatedAt: time.Now(), PolicyUpdatedAt: time.Now(), SeenTime: time.Now(),
		OsqueryHostID: new("twin-a-osquery-id"), NodeKey: new("twin-a-node-key"),
		UUID: sharedUUID, Hostname: "twin-a.local",
	})
	require.NoError(t, err)
	twinB, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(), LabelUpdatedAt: time.Now(), PolicyUpdatedAt: time.Now(), SeenTime: time.Now(),
		OsqueryHostID: new("twin-b-osquery-id"), NodeKey: new("twin-b-node-key"),
		UUID: sharedUUID, Hostname: "twin-b.local",
	})
	require.NoError(t, err)

	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{
		{HostID: twinA.ID, CommandType: fleet.VerifySoftwareInstallVPPPrefix},
		{HostID: twinB.ID, CommandType: fleet.VerifySoftwareInstallVPPPrefix},
	}))

	require.NoError(t, ds.RemoveHostMDMCommandByHostUUID(ctx, sharedUUID, fleet.VerifySoftwareInstallVPPPrefix))

	for _, twin := range []*fleet.Host{twinA, twinB} {
		commands, err = ds.GetHostMDMCommands(ctx, twin.ID)
		require.NoError(t, err)
		assert.Empty(t, commands, "host %d", twin.ID)
	}

	// an unknown UUID is a no-op rather than an error
	require.NoError(t, ds.RemoveHostMDMCommandByHostUUID(ctx, "no-such-uuid", fleet.VerifySoftwareInstallVPPPrefix))
}

func testIsMDMAppleCommandQueuedForEnrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	h1 := test.NewHost(t, ds, "h1", "1", "h1key", "h1uuid", time.Now())
	h2 := test.NewHost(t, ds, "h2", "2", "h2key", "h2uuid", time.Now())
	nanoEnroll(t, ds, h1, false)
	nanoEnroll(t, ds, h2, false)

	commander, _ := createMDMAppleCommanderAndStorage(t, ds)
	cmdUUID := uuid.NewString()
	require.NoError(t, commander.EnqueueCommand(ctx, []string{h1.UUID}, createRawAppleCmd("ProfileList", cmdUUID)))

	queued, err := ds.IsMDMAppleCommandQueuedForEnrollment(ctx, h1.UUID, cmdUUID)
	require.NoError(t, err)
	require.True(t, queued)

	queued, err = ds.IsMDMAppleCommandQueuedForEnrollment(ctx, h2.UUID, cmdUUID)
	require.NoError(t, err)
	require.False(t, queued)

	queued, err = ds.IsMDMAppleCommandQueuedForEnrollment(ctx, h1.UUID, uuid.NewString())
	require.NoError(t, err)
	require.False(t, queued)
}

func testGetLatestAppleMDMCommandOfType(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Fails if host does not have a record
	_, err := ds.GetLatestAppleMDMCommandOfType(ctx, "non-existing-uuid", "DeviceLock")
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// Nano enroll a single device
	realHostUUID := uuid.NewString()
	host := &fleet.Host{
		UUID:           realHostUUID,
		HardwareSerial: "serial",
		Platform:       "darwin",
		TeamID:         nil,
	}
	nanoEnroll(t, ds, host, false)

	// Insert one record
	deviceLockCommandUUID := uuid.NewString()
	requestType := "DeviceLock"
	insertIntoNanoViewQueue(t, ds, host.UUID, deviceLockCommandUUID, requestType)

	// Fails if host does exist but not request type
	_, err = ds.GetLatestAppleMDMCommandOfType(ctx, host.UUID, "EnableLostMode")
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// Succeeds if host and request type exist
	cmd, err := ds.GetLatestAppleMDMCommandOfType(ctx, host.UUID, requestType)
	require.NoError(t, err)
	require.Equal(t, deviceLockCommandUUID, cmd.CommandUUID)
	require.Equal(t, requestType, cmd.RequestType)
}

// insertIntoNanoViewQueue is a helper function that populates the entries that nano_view_queue is made up of.
func insertIntoNanoViewQueue(t *testing.T, ds *Datastore, hostUUID, commandUUID, requestType string) {
	ctx := t.Context()
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		// Insert into nano_commands
		_, err := q.ExecContext(ctx, `INSERT INTO nano_commands (command_uuid, request_type, command, subtype) VALUES (?, ?, '<?xml', 'None')`, commandUUID, requestType)
		require.NoError(t, err)

		// Insert into nano_enrollment_queue
		_, err = q.ExecContext(ctx, `INSERT INTO nano_enrollment_queue (id, command_uuid, active, priority) VALUES (?, ?, 1, 0)`, hostUUID, commandUUID)
		require.NoError(t, err)

		// Insert into nano_command_results
		_, err = q.ExecContext(ctx, `INSERT INTO nano_command_results (id, command_uuid, status, result, not_now_tally) VALUES (?, ?, 'Acknowledged', '<?xml', 0)`, hostUUID, commandUUID)
		return err
	})
}

func testSetLockCommandForLostModeCheckin(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	hostID := uint(1)
	commandUUID := uuid.NewString()

	// Insert successfully
	err := ds.SetLockCommandForLostModeCheckin(ctx, hostID, commandUUID)
	require.NoError(t, err)

	// Fails if trying to insert on existing row
	err = ds.SetLockCommandForLostModeCheckin(ctx, hostID, commandUUID)
	require.Error(t, err)
}

func testDeviceLocation(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	iOSHost := newTestHostWithPlatform(t, ds, "iphone_"+t.Name(), string(fleet.IOSPlatform), nil)

	expected := fleet.HostLocationData{HostID: iOSHost.ID, Latitude: 42.42, Longitude: -42.42}
	err := ds.InsertHostLocationData(ctx, expected)
	require.NoError(t, err)

	locData, err := ds.GetHostLocationData(ctx, iOSHost.ID)
	require.NoError(t, err)

	assert.Equal(t, expected, *locData)

	// Update data
	expected = fleet.HostLocationData{HostID: iOSHost.ID, Latitude: 20.25, Longitude: 20.25}
	err = ds.InsertHostLocationData(ctx, expected)
	require.NoError(t, err)

	locData, err = ds.GetHostLocationData(ctx, iOSHost.ID)
	require.NoError(t, err)

	assert.Equal(t, expected, *locData)

	err = ds.DeleteHostLocationData(ctx, iOSHost.ID)
	require.NoError(t, err)

	_, err = ds.GetHostLocationData(ctx, iOSHost.ID)
	require.True(t, fleet.IsNotFound(err))
}

func testCleanupStaleNanoRefetchCommands(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create a host and enroll it in nano MDM.
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:        "test-cleanup-host",
		OsqueryHostID:   new("cleanup-osquery-id"),
		NodeKey:         new("cleanup-node-key"),
		UUID:            "cleanup-test-uuid",
		Platform:        "ios",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	enrollmentID := host.UUID

	// Helper to insert a nano command with a specific created_at.
	insertNanoCmd := func(cmdUUID, reqType string, createdAt time.Time) {
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_commands (command_uuid, request_type, command, created_at) VALUES (?, ?, '<?xml', ?)`,
			cmdUUID, reqType, createdAt)
		require.NoError(t, err)
	}

	// Helper to insert a nano_enrollment_queue entry.
	insertNEQ := func(id, cmdUUID string, createdAt time.Time) {
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_enrollment_queue (id, command_uuid, active, priority, created_at) VALUES (?, ?, 0, 0, ?)`,
			id, cmdUUID, createdAt)
		require.NoError(t, err)
	}

	// Helper to insert a nano_command_results entry.
	insertNCR := func(id, cmdUUID, status string, updatedAt time.Time) {
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_command_results (id, command_uuid, status, result, updated_at) VALUES (?, ?, ?, '<?xml', ?)`,
			id, cmdUUID, status, updatedAt)
		require.NoError(t, err)
	}

	now := time.Now()
	oldTime := now.Add(-31 * 24 * time.Hour)   // 31 days ago
	recentTime := now.Add(-1 * 24 * time.Hour) // 1 day ago

	// Create old REFETCH-APPS- command (should be cleaned up).
	cmdUUID := "REFETCH-APPS-old-acknowledged"
	insertNanoCmd(cmdUUID, "InstalledApplicationList", oldTime)
	insertNEQ(enrollmentID, cmdUUID, oldTime)
	insertNCR(enrollmentID, cmdUUID, "Acknowledged", oldTime)

	// Create an old REFETCH-APPS- command that has Error status (should also be cleaned up).
	insertNanoCmd("REFETCH-APPS-old-error", "InstalledApplicationList", oldTime)
	insertNEQ(enrollmentID, "REFETCH-APPS-old-error", oldTime)
	insertNCR(enrollmentID, "REFETCH-APPS-old-error", "Error", oldTime)

	// Create an old REFETCH-APPS- command with no result (should NOT be cleaned up).
	insertNanoCmd("REFETCH-APPS-old-noresult", "InstalledApplicationList", oldTime)
	insertNEQ(enrollmentID, "REFETCH-APPS-old-noresult", oldTime)

	// Create a recent REFETCH-APPS- command (should NOT be cleaned up).
	insertNanoCmd("REFETCH-APPS-recent", "InstalledApplicationList", recentTime)
	insertNEQ(enrollmentID, "REFETCH-APPS-recent", recentTime)
	insertNCR(enrollmentID, "REFETCH-APPS-recent", "Acknowledged", recentTime)

	// Create old REFETCH-DEVICE- commands (different prefix, should NOT be affected by APPS cleanup).
	insertNanoCmd("REFETCH-DEVICE-old-0", "DeviceInformation", oldTime)
	insertNEQ(enrollmentID, "REFETCH-DEVICE-old-0", oldTime)
	insertNCR(enrollmentID, "REFETCH-DEVICE-old-0", "Acknowledged", oldTime)

	// The "current" command that triggered the cleanup.
	currentCmdUUID := "REFETCH-APPS-current"
	insertNanoCmd(currentCmdUUID, "InstalledApplicationList", now)
	insertNEQ(enrollmentID, currentCmdUUID, now)
	insertNCR(enrollmentID, currentCmdUUID, "Acknowledged", now)

	// Run cleanup for REFETCH-APPS- prefix, scoped to this enrollment.
	err = ds.CleanupStaleNanoRefetchCommands(ctx, enrollmentID, fleet.RefetchAppsCommandUUIDPrefix, currentCmdUUID, 30*24*time.Hour)
	require.NoError(t, err)

	// Verify: old acknowledged/errored REFETCH-APPS- entries should be deleted from neq and ncr.
	var neqCount int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &neqCount,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid LIKE 'REFETCH-APPS-old-%'`)
	require.NoError(t, err)
	// Only the one with no result should remain.
	assert.Equal(t, 1, neqCount, "only the no-result entry should remain in neq")

	var ncrCount int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &ncrCount,
		`SELECT COUNT(*) FROM nano_command_results WHERE command_uuid LIKE 'REFETCH-APPS-old-%'`)
	require.NoError(t, err)
	assert.Equal(t, 0, ncrCount, "all old acknowledged/errored ncr entries should be deleted")

	// Verify: recent command should still exist.
	err = sqlx.GetContext(ctx, ds.reader(ctx), &neqCount,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = 'REFETCH-APPS-recent'`)
	require.NoError(t, err)
	assert.Equal(t, 1, neqCount, "recent command should not be deleted")

	// Verify: current command should still exist.
	err = sqlx.GetContext(ctx, ds.reader(ctx), &neqCount,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = ?`, currentCmdUUID)
	require.NoError(t, err)
	assert.Equal(t, 1, neqCount, "current command should not be deleted")

	// Verify: REFETCH-DEVICE- command should not be affected.
	err = sqlx.GetContext(ctx, ds.reader(ctx), &neqCount,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = 'REFETCH-DEVICE-old-0'`)
	require.NoError(t, err)
	assert.Equal(t, 1, neqCount, "different prefix should not be affected")

	// An old command answered just now: the queue slip is old but the result is fresh, so it is kept.
	insertNanoCmd("REFETCH-APPS-old-late", "InstalledApplicationList", oldTime)
	insertNEQ(enrollmentID, "REFETCH-APPS-old-late", oldTime)
	insertNCR(enrollmentID, "REFETCH-APPS-old-late", "Acknowledged", now)
	err = ds.CleanupStaleNanoRefetchCommands(ctx, enrollmentID, fleet.RefetchAppsCommandUUIDPrefix, currentCmdUUID, 30*24*time.Hour)
	require.NoError(t, err)
	err = sqlx.GetContext(ctx, ds.reader(ctx), &ncrCount,
		`SELECT COUNT(*) FROM nano_command_results WHERE command_uuid = 'REFETCH-APPS-old-late'`)
	require.NoError(t, err)
	assert.Equal(t, 1, ncrCount, "a fresh result on an old command is kept")

	// A shorter window reaches the day-old command too, but still not the fresh late answer.
	err = ds.CleanupStaleNanoRefetchCommands(ctx, enrollmentID, fleet.RefetchAppsCommandUUIDPrefix, currentCmdUUID, 12*time.Hour)
	require.NoError(t, err)
	err = sqlx.GetContext(ctx, ds.reader(ctx), &neqCount,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = 'REFETCH-APPS-recent'`)
	require.NoError(t, err)
	assert.Equal(t, 0, neqCount, "the window is the configured one, not a fixed 30 days")
	err = sqlx.GetContext(ctx, ds.reader(ctx), &neqCount,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = 'REFETCH-APPS-old-late'`)
	require.NoError(t, err)
	assert.Equal(t, 1, neqCount, "a fresh result on an old command is kept")
}
