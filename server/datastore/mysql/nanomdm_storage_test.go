package mysql

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	mdmtesting "github.com/fleetdm/fleet/v4/server/mdm/testing_utils"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNanoMDMStorage(t *testing.T) {
	ds := CreateMySQLDS(t)
	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"TestEnqueueDeviceLockCommand", testEnqueueDeviceLockCommand},
		{"TestGetPendingLockCommand", testGetPendingLockCommand},
		{"TestEnqueueDeviceLockReplacesOrphanRef", testEnqueueDeviceLockReplacesOrphanRef},
		{"TestEnqueueDeviceLockCommandRaceCondition", testEnqueueDeviceLockCommandRaceCondition},
		{"TestEnqueueDeviceUnlockCommand", testEnqueueDeviceUnlockCommand},
		{"TestStoreAuthenticateKeepsBootstrapToken", testStoreAuthenticateKeepsBootstrapToken},
		{"TestRetrievePushCert", testRetrievePushCert},
		{"TestIsPushCertStale", testIsPushCertStale},
		{"TestStorePushCert", testStorePushCert},
		{"TestDisable", testNanoDisable},
		{"TestRetrieveNextCommand", testRetrieveNextCommand},
		{"AppleMDMSetBatchAsyncLastSeenAt", testAppleMDMSetBatchAsyncLastSeenAt},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func testEnqueueDeviceLockCommand(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	ns, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	listOpts := &fleet.MDMCommandListOptions{PerPage: 10, Filters: fleet.MDMCommandFilters{HostIdentifier: host.UUID}}

	// no commands yet
	res, _, _, err := ds.ListMDMCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, listOpts)
	require.NoError(t, err)
	require.Empty(t, res)

	cmd := &mdm.Command{}
	cmd.CommandUUID = "cmd-uuid"
	cmd.Command.RequestType = "DeviceLock"
	cmd.Raw = []byte("<?xml")

	err = ns.EnqueueDeviceLockCommand(ctx, host, cmd, "123456")
	require.NoError(t, err)

	// command has no results yet, so the status is empty
	res, _, _, err = ds.ListMDMCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, listOpts)
	require.NoError(t, err)
	require.Len(t, res, 1)

	require.NotZero(t, res[0].UpdatedAt)
	require.Equal(t, host.UUID, res[0].HostUUID)
	require.Equal(t, "cmd-uuid", res[0].CommandUUID)
	require.Equal(t, "Pending", res[0].Status)
	require.Equal(t, "DeviceLock", res[0].RequestType)
	require.Equal(t, host.Hostname, res[0].Hostname)
	require.Nil(t, res[0].TeamID)

	status, err := ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	require.Equal(t, "cmd-uuid", status.LockMDMCommand.CommandUUID)
	require.Equal(t, "123456", status.UnlockPIN)
}

func testEnqueueDeviceUnlockCommand(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	ns, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "ios",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	listOpts := &fleet.MDMCommandListOptions{PerPage: 10, Filters: fleet.MDMCommandFilters{HostIdentifier: host.UUID}}

	// no commands yet
	res, _, _, err := ds.ListMDMCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, listOpts)
	require.NoError(t, err)
	require.Empty(t, res)

	cmd := &mdm.Command{}
	cmd.CommandUUID = "cmd-uuid"
	cmd.Command.RequestType = "DisableLostMode"
	cmd.Raw = []byte("<?xml")

	err = ns.EnqueueDeviceUnlockCommand(ctx, host, cmd)
	require.NoError(t, err)

	// command has no results yet, so the status is empty
	res, _, _, err = ds.ListMDMCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, listOpts)
	require.NoError(t, err)
	require.Len(t, res, 1)

	require.NotZero(t, res[0].UpdatedAt)
	require.Equal(t, host.UUID, res[0].HostUUID)
	require.Equal(t, "cmd-uuid", res[0].CommandUUID)
	require.Equal(t, "Pending", res[0].Status)
	require.Equal(t, "DisableLostMode", res[0].RequestType)
	require.Equal(t, host.Hostname, res[0].Hostname)
	require.Nil(t, res[0].TeamID)

	status, err := ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	require.Equal(t, "cmd-uuid", status.UnlockMDMCommand.CommandUUID)
}

func testGetPendingLockCommand(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	ns, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host2-name",
		OsqueryHostID: ptr.String("1338"),
		NodeKey:       ptr.String("1338"),
		UUID:          "test-uuid-2",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	// Test 1: No pending commands should return nil
	cmd, pin, err := ns.GetPendingLockCommand(ctx, host.UUID)
	require.NoError(t, err)
	require.Nil(t, cmd)
	require.Empty(t, pin)

	// Test 2: Enqueue a lock command
	lockCmd := &mdm.Command{}
	lockCmd.CommandUUID = "lock-cmd-uuid"
	lockCmd.Command.RequestType = "DeviceLock"
	lockCmd.Raw = []byte("<?xml")

	err = ns.EnqueueDeviceLockCommand(ctx, host, lockCmd, "654321")
	require.NoError(t, err)

	// Test 3: Should find the pending command
	cmd, pin, err = ns.GetPendingLockCommand(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.Equal(t, "lock-cmd-uuid", cmd.CommandUUID)
	require.Equal(t, "DeviceLock", cmd.Command.RequestType)
	require.Equal(t, "654321", pin)

	// Test 4: Multiple commands should fail due to conflict
	lockCmd2 := &mdm.Command{}
	lockCmd2.CommandUUID = "lock-cmd-uuid-2"
	lockCmd2.Command.RequestType = "DeviceLock"
	lockCmd2.Raw = []byte("<?xml2")

	// This should fail with conflict error since a lock is already pending
	err = ns.EnqueueDeviceLockCommand(ctx, host, lockCmd2, "111111")
	require.Error(t, err)
	require.True(t, isConflict(err), "Should get conflict error for duplicate lock")

	// The pending command should still be the original one
	cmd, pin, err = ns.GetPendingLockCommand(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.Equal(t, "lock-cmd-uuid", cmd.CommandUUID)
	require.Equal(t, "654321", pin)

	// Test 5: After acknowledgment, should not find the command
	// First acknowledge the existing command
	_, err = ds.writer(ctx).ExecContext(ctx, `
		INSERT INTO nano_command_results (id, command_uuid, status, result)
		VALUES (?, ?, 'Acknowledged', '<?xml version="1.0"?><plist></plist>')`,
		host.UUID, "lock-cmd-uuid")
	require.NoError(t, err)

	// Now no pending command should exist
	cmd, pin, err = ns.GetPendingLockCommand(ctx, host.UUID)
	require.NoError(t, err)
	require.Nil(t, cmd)
	require.Empty(t, pin)

	// Test 6: After acknowledgment, the lock_ref still exists in host_mdm_actions
	// This is expected behavior - the device remains locked until manually unlocked
	// Therefore, attempting to create a new lock command should still fail
	lockCmd3 := &mdm.Command{}
	lockCmd3.CommandUUID = "lock-cmd-uuid-3"
	lockCmd3.Command.RequestType = "DeviceLock"
	lockCmd3.Raw = []byte("<?xml3")

	err = ns.EnqueueDeviceLockCommand(ctx, host, lockCmd3, "222222")
	require.Error(t, err)
	require.True(t, isConflict(err), "Should still get conflict error since device is locked")

	// No pending command should exist since the previous was acknowledged
	cmd, pin, err = ns.GetPendingLockCommand(ctx, host.UUID)
	require.NoError(t, err)
	require.Nil(t, cmd)
	require.Empty(t, pin)
}

// testEnqueueDeviceLockReplacesOrphanRef verifies that a lock_ref pointing to a
// command that is no longer deliverable (nano_enrollment_queue.active = 0, e.g.
// after re-enrollment, SCEP renewal, or wipe) is treated as an orphan: it does
// not count as a pending lock and does not block a fresh lock command.
// See https://github.com/fleetdm/fleet/issues/45931
func testEnqueueDeviceLockReplacesOrphanRef(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	ns, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "orphan-relock-name",
		OsqueryHostID: new("4242"),
		NodeKey:       new("4242"),
		UUID:          "orphan-relock-uuid",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	// Enqueue an initial lock command: active=1, no result yet -> genuinely pending.
	lockCmd := &mdm.Command{}
	lockCmd.CommandUUID = "orphan-lock-cmd-1"
	lockCmd.Command.RequestType = "DeviceLock"
	lockCmd.Raw = []byte("<?xml")
	require.NoError(t, ns.EnqueueDeviceLockCommand(ctx, host, lockCmd, "654321"))

	pending, pin, err := ns.GetPendingLockCommand(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, pending)
	require.Equal(t, "orphan-lock-cmd-1", pending.CommandUUID)
	require.Equal(t, "654321", pin)

	// Simulate re-enrollment/SCEP renewal/wipe deactivating the queued command
	// without a result (what nanomdm ClearQueue does on Authenticate).
	_, err = ds.writer(ctx).ExecContext(ctx,
		`UPDATE nano_enrollment_queue SET active = 0 WHERE id = ? AND command_uuid = ?`,
		host.UUID, "orphan-lock-cmd-1")
	require.NoError(t, err)

	// Gate 1: the deactivated command is no longer deliverable, so it must not
	// count as a pending lock.
	pending, _, err = ns.GetPendingLockCommand(ctx, host.UUID)
	require.NoError(t, err)
	require.Nil(t, pending)

	// Gate 2: the stale lock_ref must not block a fresh lock command.
	lockCmd2 := &mdm.Command{}
	lockCmd2.CommandUUID = "orphan-lock-cmd-2"
	lockCmd2.Command.RequestType = "DeviceLock"
	lockCmd2.Raw = []byte("<?xml2")
	require.NoError(t, ns.EnqueueDeviceLockCommand(ctx, host, lockCmd2, "222222"))

	// The new (active) command is now the pending lock, and lock_ref was overwritten.
	pending, pin, err = ns.GetPendingLockCommand(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, pending)
	require.Equal(t, "orphan-lock-cmd-2", pending.CommandUUID)
	require.Equal(t, "222222", pin)

	var lockRef string
	require.NoError(t, ds.writer(ctx).QueryRowContext(ctx,
		`SELECT lock_ref FROM host_mdm_actions WHERE host_id = ?`, host.ID).Scan(&lockRef))
	require.Equal(t, "orphan-lock-cmd-2", lockRef)
}

// testStoreAuthenticateKeepsBootstrapToken verifies that StoreAuthenticate never updates the bootstrap token.
// it only gets set or updated by the SetBootstrapToken command, to avoid false clears.
// https://github.com/fleetdm/fleet/issues/57441
func testStoreAuthenticateKeepsBootstrapToken(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	ns, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	deviceUUID := uuid.NewString()

	// --- Set up device with a bootstrap token ---

	// Insert into nano_devices with a bootstrap token.
	bootstrapToken := base64.StdEncoding.EncodeToString([]byte("my-secret-bootstrap-token"))
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO nano_devices (id, serial_number, authenticate, authenticate_at, bootstrap_token_b64, bootstrap_token_at)
		 VALUES (?, 'SERIAL1', 'auth-raw', CURRENT_TIMESTAMP, ?, CURRENT_TIMESTAMP)`,
		deviceUUID, bootstrapToken)
	require.NoError(t, err)

	// Insert a nano_enrollment so cert auth association can reference it.
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO nano_enrollments (id, device_id, type, topic, push_magic, token_hex, token_update_tally)
		 VALUES (?, ?, 'Device', 'topic', 'magic', 'deadbeef', 1)`,
		deviceUUID, deviceUUID)
	require.NoError(t, err)

	// Insert cert auth association (no SCEP renewal yet).
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO nano_cert_auth_associations (id, sha256) VALUES (?, '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef')`,
		deviceUUID)
	require.NoError(t, err)

	// Helper to read bootstrap_token_b64 from nano_devices.
	getBootstrapToken := func() sql.NullString {
		var token sql.NullString
		err := ds.writer(ctx).QueryRowContext(
			ctx,
			`SELECT bootstrap_token_b64 FROM nano_devices WHERE id = ?`, deviceUUID,
		).Scan(&token)
		require.NoError(t, err)
		return token
	}

	// Verify token is set.
	token := getBootstrapToken()
	require.True(t, token.Valid)
	require.Equal(t, bootstrapToken, token.String)

	// --- Case 1: Normal re-enrollment (no SCEP renewal) should not clear the bootstrap token ---

	authMsg := &mdm.Authenticate{
		Enrollment: mdm.Enrollment{UDID: deviceUUID},
		Raw:        []byte("auth-raw-reenroll"),
	}
	authMsg.SerialNumber = "SERIAL1"
	req := &mdm.Request{
		EnrollID: &mdm.EnrollID{ID: deviceUUID, Type: mdm.Device},
		Context:  ctx,
	}

	err = ns.StoreAuthenticate(req, authMsg)
	require.NoError(t, err)

	token = getBootstrapToken()
	require.True(t, token.Valid, "bootstrap token should not be cleared on normal re-enrollment")

	// --- Case 2: SCEP renewal in progress should not clear the bootstrap token ---

	// Simulate SCEP renewal by inserting a nano_command and setting renew_command_uuid.
	renewCmdUUID := uuid.NewString()
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO nano_commands (command_uuid, request_type, command) VALUES (?, 'InstallProfile', '<?xml version="1.0"?>')`,
		renewCmdUUID)
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx,
		`UPDATE nano_cert_auth_associations SET renew_command_uuid = ? WHERE id = ?`,
		renewCmdUUID, deviceUUID)
	require.NoError(t, err)

	// Now call StoreAuthenticate again — this simulates the device checking in during SCEP renewal.
	authMsg2 := &mdm.Authenticate{
		Enrollment: mdm.Enrollment{UDID: deviceUUID},
		Raw:        []byte("auth-raw-scep-renewal"),
	}
	authMsg2.SerialNumber = "SERIAL1"

	err = ns.StoreAuthenticate(req, authMsg2)
	require.NoError(t, err)

	token = getBootstrapToken()
	require.True(t, token.Valid, "bootstrap token should be preserved during SCEP renewal")
	require.Equal(t, bootstrapToken, token.String)

	// --- Case 3: After SCEP renewal completes (renew_command_uuid cleared), token should still not be cleared ---

	_, err = ds.writer(ctx).ExecContext(ctx,
		`UPDATE nano_cert_auth_associations SET renew_command_uuid = NULL WHERE id = ?`,
		deviceUUID)
	require.NoError(t, err)

	authMsg3 := &mdm.Authenticate{
		Enrollment: mdm.Enrollment{UDID: deviceUUID},
		Raw:        []byte("auth-raw-post-renewal"),
	}
	authMsg3.SerialNumber = "SERIAL1"

	err = ns.StoreAuthenticate(req, authMsg3)
	require.NoError(t, err)

	token = getBootstrapToken()
	require.True(t, token.Valid, "bootstrap token should still not be cleared after SCEP renewal completes")
}

func testEnqueueDeviceLockCommandRaceCondition(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Create a test host
	host, err := ds.NewHost(ctx, &fleet.Host{
		UUID:          "test-host-race-" + uuid.NewString(),
		Platform:      "darwin",
		OsqueryHostID: ptr.String("test-osquery-id"),
		NodeKey:       ptr.String("test-node-key"),
		Hostname:      "test-host.local",
	})
	require.NoError(t, err)

	// Enable MDM for the host
	err = ds.SetOrUpdateMDMData(ctx, host.ID, false, true, "https://test.local", false, "test-ref", "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// Create nano_devices record first
	deviceID := "device-" + host.UUID
	_, err = ds.writer(ctx).Exec(`
		INSERT INTO nano_devices (id, authenticate, token_update) VALUES (?, 'Authenticate', 0)`, deviceID)
	require.NoError(t, err)

	// Create nano_enrollments record (required for MDM commands)
	_, err = ds.writer(ctx).Exec(`
		INSERT INTO nano_enrollments (id, device_id, type, topic, push_magic, token_hex)
		VALUES (?, ?, 'Device', 'com.apple.mgmt.test', 'test-magic', 'deadbeef')`,
		host.UUID, deviceID)
	require.NoError(t, err)

	// Create NanoMDMStorage
	storage := &NanoMDMStorage{
		db:     ds.writer(ctx),
		logger: slog.New(slog.DiscardHandler),
		ds:     ds,
	}

	// Number of concurrent lock attempts
	numGoroutines := 20
	var wg sync.WaitGroup
	wg.Add(numGoroutines)

	// Track successful locks
	successCount := 0
	var successMu sync.Mutex

	// Track conflict errors
	conflictCount := 0

	// Collect all PINs that were generated
	var pins []string

	// Barrier to ensure all goroutines start at the same time
	barrier := make(chan struct{})

	for i := 0; i < numGoroutines; i++ {
		go func(idx int) {
			defer wg.Done()

			// Wait for barrier
			<-barrier

			// Create a unique command for this goroutine
			cmdUUID := fmt.Sprintf("test-lock-%03d", idx)
			pin := fmt.Sprintf("%06d", 100000+idx) // Unique PIN for each request

			cmd := &mdm.Command{
				CommandUUID: cmdUUID,
				Command: struct {
					RequestType string
				}{
					RequestType: "DeviceLock",
				},
				Raw: []byte(fmt.Sprintf(`<?xml version="1.0"?><plist><dict><key>PIN</key><string>%s</string></dict></plist>`, pin)),
			}

			// Try to enqueue the lock command
			err := storage.EnqueueDeviceLockCommand(ctx, host, cmd, pin)

			switch {
			case err == nil:
				successMu.Lock()
				successCount++
				pins = append(pins, pin)
				successMu.Unlock()
			case isConflict(err):
				successMu.Lock()
				conflictCount++
				successMu.Unlock()
			default:
				// Unexpected error
				t.Logf("Request %d got unexpected error: %v", idx, err)
			}
		}(i)
	}

	// Release all goroutines at once
	close(barrier)

	// Wait for all to complete
	wg.Wait()

	// Check the database state

	// 1. Count how many DeviceLock commands were created
	var commandCount int
	err = ds.writer(ctx).Get(&commandCount,
		`SELECT COUNT(*) FROM nano_commands WHERE command_uuid LIKE 'test-lock-%'`)
	require.NoError(t, err)

	// 2. Check what's stored in host_mdm_actions
	var storedPIN string
	var lockRef string
	err = ds.writer(ctx).QueryRow(
		`SELECT COALESCE(unlock_pin, ''), COALESCE(lock_ref, '') FROM host_mdm_actions WHERE host_id = ?`,
		host.ID,
	).Scan(&storedPIN, &lockRef)
	require.NoError(t, err)

	// Log the results
	t.Logf("===== RACE CONDITION TEST RESULTS =====")
	t.Logf("Concurrent requests sent: %d", numGoroutines)
	t.Logf("Successful lock commands: %d", successCount)
	t.Logf("Conflict errors: %d", conflictCount)
	t.Logf("Commands in nano_commands table: %d", commandCount)
	t.Logf("Final PIN stored in database: %s", storedPIN)
	t.Logf("Final lock_ref in database: %s", lockRef)

	// Assertions - only one lock should succeed
	require.Equal(t, 1, successCount, "Only one lock command should succeed")
	require.Equal(t, numGoroutines-1, conflictCount, "All other requests should get conflict error")
	require.Equal(t, 1, commandCount, "Only one command should be in nano_commands table")
	require.Len(t, pins, 1, "Only one PIN should be generated")
	require.Equal(t, pins[0], storedPIN, "Stored PIN should match the successful request")
}

func testRetrievePushCert(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	ns, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = ds.HardDeleteMDMConfigAsset(ctx, fleet.MDMAssetAPNSCert)
		_ = ds.HardDeleteMDMConfigAsset(ctx, fleet.MDMAssetAPNSKey)
		pushCertStaleness = nil
	})

	apnsCert, apnsKey, err := GenerateTestCertBytes(mdmtesting.NewTestMDMAppleCertTemplate())
	require.NoError(t, err)

	err = ds.InsertMDMConfigAssets(ctx, []fleet.MDMConfigAsset{
		{Name: fleet.MDMAssetAPNSCert, Value: apnsCert},
		{Name: fleet.MDMAssetAPNSKey, Value: apnsKey},
	}, nil)
	require.NoError(t, err)

	cert, hash, err := ns.RetrievePushCert(ctx, "com.apple.mgmt.test")
	require.NoError(t, err)
	require.NotNil(t, cert)
	require.NotEmpty(t, hash)
	require.NotNil(t, pushCertStaleness)
	require.Equal(t, hash, pushCertStaleness.hash)
	assert.WithinDuration(t, time.Now(), pushCertStaleness.updatedAt, 500*time.Millisecond)
	oldUpdatedAt := pushCertStaleness.updatedAt

	// Retrieve again with same cert - should not update staleness
	cert2, hash2, err := ns.RetrievePushCert(ctx, "com.apple.mgmt.test")
	require.NoError(t, err)
	require.NotNil(t, cert2)
	require.Equal(t, hash, hash2)
	require.Equal(t, oldUpdatedAt, pushCertStaleness.updatedAt)
	stalenessHash := pushCertStaleness.hash

	// Insert a new cert with different content to simulate cert rotation
	newApnsCert, newApnsKey, err := GenerateTestCertBytes(mdmtesting.NewTestMDMAppleCertTemplate())
	require.NoError(t, err)
	require.NoError(t, ds.InsertOrReplaceMDMConfigAsset(ctx, fleet.MDMConfigAsset{Name: fleet.MDMAssetAPNSCert, Value: newApnsCert}))
	require.NoError(t, ds.InsertOrReplaceMDMConfigAsset(ctx, fleet.MDMConfigAsset{Name: fleet.MDMAssetAPNSKey, Value: newApnsKey}))

	cert3, hash3, err := ns.RetrievePushCert(ctx, "com.apple.mgmt.test")
	require.NoError(t, err)
	require.NotNil(t, cert3)
	require.NotEqual(t, hash, hash3)
	require.Equal(t, hash3, pushCertStaleness.hash)
	assert.WithinDuration(t, time.Now(), pushCertStaleness.updatedAt, 500*time.Millisecond)
	require.NotEqual(t, oldUpdatedAt, pushCertStaleness.updatedAt)
	require.NotEqual(t, stalenessHash, pushCertStaleness.hash)
}

func testIsPushCertStale(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	ns, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = ds.HardDeleteMDMConfigAsset(ctx, fleet.MDMAssetAPNSCert)
		_ = ds.HardDeleteMDMConfigAsset(ctx, fleet.MDMAssetAPNSKey)
		pushCertStaleness = nil
	})

	// Initially there is no cert, so it should be considered stale
	stale, err := ns.IsPushCertStale(ctx, "com.apple.mgmt.test", "nonexistent-token")
	require.NoError(t, err)
	require.True(t, stale)

	// Insert a cert
	apnsCert, apnsKey, err := GenerateTestCertBytes(mdmtesting.NewTestMDMAppleCertTemplate())
	require.NoError(t, err)

	err = ds.InsertMDMConfigAssets(ctx, []fleet.MDMConfigAsset{
		{Name: fleet.MDMAssetAPNSCert, Value: apnsCert},
		{Name: fleet.MDMAssetAPNSKey, Value: apnsKey},
	}, nil)
	require.NoError(t, err)

	// Retrieve the cert to get the current hash
	cert, hash, err := ns.RetrievePushCert(ctx, "com.apple.mgmt.test")
	require.NoError(t, err)
	require.NotNil(t, cert)
	require.NotEmpty(t, hash)

	// Check staleness with correct token - should not be stale
	stale, err = ns.IsPushCertStale(ctx, "com.apple.mgmt.test", hash)
	require.NoError(t, err)
	require.False(t, stale)

	// Check staleness with incorrect token - should be stale
	stale, err = ns.IsPushCertStale(ctx, "com.apple.mgmt.test", "invalid-token")
	require.NoError(t, err)
	require.True(t, stale)

	// Insert a new cert to simulate rotation
	newApnsCert, newApnsKey, err := GenerateTestCertBytes(mdmtesting.NewTestMDMAppleCertTemplate())
	require.NoError(t, err)
	require.NoError(t, ds.InsertOrReplaceMDMConfigAsset(ctx, fleet.MDMConfigAsset{Name: fleet.MDMAssetAPNSCert, Value: newApnsCert}))
	require.NoError(t, ds.InsertOrReplaceMDMConfigAsset(ctx, fleet.MDMConfigAsset{Name: fleet.MDMAssetAPNSKey, Value: newApnsKey}))

	// Check staleness with old token - should not be stale since under 5 minutes
	stale, err = ns.IsPushCertStale(ctx, "com.apple.mgmt.test", hash)
	require.NoError(t, err)
	require.False(t, stale, "We allow the wrong cert for up to 5 minutes after rotation")
	require.WithinDuration(t, time.Now(), pushCertStaleness.updatedAt, 5*time.Minute)

	// Fake 5 minutes passing
	pushCertStaleness.updatedAt = time.Now().Add(-6 * time.Minute)

	// Check staleness with old token - should be stale since cert is now old
	stale, err = ns.IsPushCertStale(ctx, "com.apple.mgmt.test", hash)
	require.NoError(t, err)
	require.True(t, stale)
}

// ensure we always use our custom MDM config assets impl.
func testStorePushCert(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	ns, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	err = ns.StorePushCert(ctx, nil, nil)
	require.Error(t, err)
	require.Equal(t, "please use fleet.Datastore to manage MDM assets", err.Error())
}

func testNanoDisable(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	ns, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	newEnrolledHost := func(i int, withUser bool) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      fmt.Sprintf("disable-host%d-name", i),
			OsqueryHostID: new(fmt.Sprintf("disable-osquery-%d", i)),
			NodeKey:       new(fmt.Sprintf("disable-nodekey-%d", i)),
			UUID:          fmt.Sprintf("disable-uuid-%d", i),
			Platform:      "darwin",
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, h, withUser)
		return h
	}
	host := newEnrolledHost(1, true)
	otherHost := newEnrolledHost(2, false)
	userID := host.UUID + ":" + nanoenroll_useruuid_prefix + host.UUID

	// Backdate every seen time so the disable-time bump is observable.
	stale := time.Now().Add(-24 * time.Hour).UTC().Truncate(time.Second)
	for _, id := range []string{host.UUID, userID, otherHost.UUID} {
		setNanoSeenTime(t, ds, id, stale)
	}

	type row struct {
		Enabled  bool      `db:"enabled"`
		SeenTime time.Time `db:"seen_time"`
	}
	getRow := func(id string) row {
		var r row
		err := ds.writer(ctx).GetContext(ctx, &r,
			`SELECT ne.enabled, nst.seen_time FROM nano_enrollments ne JOIN nano_seen_times nst ON nst.id = ne.id WHERE ne.id = ?`, id)
		require.NoError(t, err)
		return r
	}

	require.NoError(t, ns.Disable(&mdm.Request{Context: ctx, EnrollID: &mdm.EnrollID{ID: host.UUID}}))

	// Both channels are disabled and their seen times bumped, atomically.
	for _, id := range []string{host.UUID, userID} {
		got := getRow(id)
		assert.False(t, got.Enabled, "enrollment %s should be disabled", id)
		assert.True(t, got.SeenTime.After(stale), "seen time for %s should be bumped, got %s", id, got.SeenTime)
	}

	// The other device's enrollment is untouched.
	other := getRow(otherHost.UUID)
	assert.True(t, other.Enabled)
	assert.True(t, other.SeenTime.Equal(stale), "unrelated seen time should not be bumped, got %s", other.SeenTime)

	// Disabling again is a clean no-op: no error, and no further seen-time bump.
	bumped := getRow(host.UUID).SeenTime
	require.NoError(t, ns.Disable(&mdm.Request{Context: ctx, EnrollID: &mdm.EnrollID{ID: host.UUID}}))
	assert.True(t, getRow(host.UUID).SeenTime.Equal(bumped), "no-op disable must not bump the seen time")

	// A user-channel request is rejected.
	require.Error(t, ns.Disable(&mdm.Request{Context: ctx, EnrollID: &mdm.EnrollID{ID: userID, ParentID: host.UUID}}))
}

func testRetrieveNextCommand(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	ns, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	newEnrolledHost := func(hostUUID string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "next-cmd-" + hostUUID,
			OsqueryHostID: new("next-cmd-osquery-" + hostUUID),
			NodeKey:       new("next-cmd-nodekey-" + hostUUID),
			UUID:          hostUUID,
			Platform:      "darwin",
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, h, false)
		return h
	}
	otherHost := newEnrolledHost(uuid.NewString())

	enqueue := func(cmdUUID string, subtype mdm.CommandSubtype, ids ...string) {
		cmd := &mdm.CommandWithSubtype{Subtype: subtype}
		cmd.CommandUUID = cmdUUID
		cmd.Command.Command.RequestType = "InstallProfile"
		cmd.Raw = []byte("<?xml " + cmdUUID)
		_, err := ns.EnqueueCommand(ctx, ids, cmd)
		require.NoError(t, err)
	}
	report := func(id, cmdUUID, status string) {
		err := ns.StoreCommandReport(
			&mdm.Request{EnrollID: &mdm.EnrollID{ID: id}, Context: ctx},
			&mdm.CommandResults{CommandUUID: cmdUUID, Status: status, Raw: []byte("<?xml")},
		)
		require.NoError(t, err)
	}
	updateQueued := func(id, cmdUUID, set string, args ...any) {
		args = append(args, id, cmdUUID)
		_, err := ds.writer(ctx).ExecContext(ctx,
			`UPDATE nano_enrollment_queue SET `+set+` WHERE id = ? AND command_uuid = ?`, args...)
		require.NoError(t, err)
	}
	next := func(id string, skipNotNow bool) *mdm.CommandWithSubtype {
		cmd, err := ns.RetrieveNextCommand(&mdm.Request{EnrollID: &mdm.EnrollID{ID: id}, Context: ctx}, skipNotNow)
		require.NoError(t, err)
		return cmd
	}
	requireNext := func(id string, skipNotNow bool, wantCmdUUID string) {
		t.Helper()
		cmd := next(id, skipNotNow)
		require.NotNil(t, cmd)
		require.Equal(t, wantCmdUUID, cmd.CommandUUID)
	}

	// UUID enrollment IDs are inlined in the query, any other ID is passed as an argument.
	for name, id := range map[string]string{
		"uuid id":     uuid.NewString(),
		"non-uuid id": "00008110-0012083A1190201E",
	} {
		t.Run(name, func(t *testing.T) {
			newEnrolledHost(id)
			cmdUUID := func(n int) string { return fmt.Sprintf("%s-cmd-%d", id, n) }
			base := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)

			require.Nil(t, next(id, false))
			require.Nil(t, next(id, true))

			// Enqueued newest first, so the order returned can only come from created_at.
			enqueue(cmdUUID(3), mdm.CommandSubtypeNone, id)
			enqueue(cmdUUID(2), mdm.CommandSubtypeNone, id)
			enqueue(cmdUUID(1), mdm.CommandSubtypeProfileWithSecrets, id, otherHost.UUID)
			for n := 1; n <= 3; n++ {
				updateQueued(id, cmdUUID(n), "created_at = ?", base.Add(time.Duration(n)*time.Minute))
			}

			cmd := next(id, false)
			require.NotNil(t, cmd)
			require.Equal(t, cmdUUID(1), cmd.CommandUUID)
			require.Equal(t, "InstallProfile", cmd.Command.Command.RequestType)
			require.Equal(t, "<?xml "+cmdUUID(1), string(cmd.Raw))
			require.Equal(t, mdm.CommandSubtypeProfileWithSecrets, cmd.Subtype)

			// A result from another enrollment does not complete the command for this one.
			report(otherHost.UUID, cmdUUID(1), "Acknowledged")
			requireNext(id, false, cmdUUID(1))

			report(id, cmdUUID(1), "Acknowledged")
			requireNext(id, false, cmdUUID(2))
			report(id, cmdUUID(2), "Error")
			requireNext(id, false, cmdUUID(3))

			report(id, cmdUUID(3), "NotNow")
			requireNext(id, false, cmdUUID(3))
			require.Nil(t, next(id, true))

			enqueue(cmdUUID(4), mdm.CommandSubtypeNone, id)
			updateQueued(id, cmdUUID(4), "created_at = ?", base.Add(4*time.Minute))
			requireNext(id, false, cmdUUID(3))
			requireNext(id, true, cmdUUID(4))

			updateQueued(id, cmdUUID(4), "priority = 1")
			requireNext(id, false, cmdUUID(4))

			updateQueued(id, cmdUUID(4), "active = 0")
			requireNext(id, false, cmdUUID(3))
			require.Nil(t, next(id, true))

			report(id, cmdUUID(3), "Acknowledged")
			require.Nil(t, next(id, false))
			require.Nil(t, next(id, true))
		})
	}
}

func testAppleMDMSetBatchAsyncLastSeenAt(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// create some hosts, all enrolled
	enrolledHosts := make([]*fleet.Host, 2)
	for i := range enrolledHosts {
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

	getHostLastSeenAt := func(h *fleet.Host) time.Time {
		var lastSeenAt time.Time
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &lastSeenAt,
				`SELECT nst.seen_time FROM nano_seen_times nst JOIN nano_enrollments ne ON ne.id = nst.id WHERE ne.device_id = ?`, h.UUID)
		})
		return lastSeenAt
	}

	storage, err := ds.NewTestMDMAppleMDMStorage(2, 5*time.Second)
	require.NoError(t, err)
	commander := apple_mdm.NewMDMAppleCommander(storage, pusherFunc(okPusherFunc))

	// enqueue a command for a couple of enrolled hosts
	uuid1 := uuid.NewString()
	rawCmd1 := createRawAppleCmd("ProfileList", uuid1)
	err = commander.EnqueueCommand(ctx, []string{enrolledHosts[0].UUID, enrolledHosts[1].UUID}, rawCmd1)
	require.NoError(t, err)

	// at this point, the seen time is still the original value
	ts1, ts2 := getHostLastSeenAt(enrolledHosts[0]), getHostLastSeenAt(enrolledHosts[1])

	time.Sleep(time.Second + time.Millisecond) // ensure a distinct mysql timestamp

	// simulate a result for enrolledHosts[0]
	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[0].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid1,
		Status:      "Acknowledged",
		Raw:         []byte(rawCmd1),
	})
	require.NoError(t, err)

	// simulate a result for enrolledHosts[1]
	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[1].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid1,
		Status:      "Error",
		Raw:         []byte(rawCmd1),
	})
	require.NoError(t, err)

	// timestamps should've been updated
	ts1b, ts2b := getHostLastSeenAt(enrolledHosts[0]), getHostLastSeenAt(enrolledHosts[1])
	require.True(t, ts1b.After(ts1))
	require.True(t, ts2b.After(ts2))
}
