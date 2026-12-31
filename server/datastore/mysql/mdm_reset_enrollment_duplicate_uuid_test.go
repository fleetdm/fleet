package mysql

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	mdmlifecycle "github.com/fleetdm/fleet/v4/server/mdm/lifecycle"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestMDMResetEnrollmentDuplicateUUID(t *testing.T) {
	ds := CreateMySQLDS(t)
	defer TruncateTables(t, ds)
	ctx := t.Context()

	newHost := func(hostUUID, platform string) *fleet.Host {
		name := platform + "-" + uuid.NewString()
		return test.NewHost(t, ds, name, "", name, hostUUID, time.Now(), test.WithPlatform(platform))
	}
	addDiskEncryptionKey := func(h *fleet.Host) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_disk_encryption_keys (host_id, base64_encrypted) VALUES (?, 'enc')`, h.ID)
			return err
		})
	}
	hasDiskEncryptionKey := func(h *fleet.Host) bool {
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, `SELECT COUNT(*) FROM host_disk_encryption_keys WHERE host_id = ?`, h.ID)
		})
		return n > 0
	}
	windowsTurnOn := func(hostUUID string) error {
		lc := mdmlifecycle.New(ds, slog.New(slog.DiscardHandler), func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			return nil
		})
		return lc.Do(ctx, mdmlifecycle.HostOptions{
			Action:   mdmlifecycle.HostActionTurnOn,
			Platform: "windows",
			UUID:     hostUUID,
		})
	}

	t.Run("windows MDM turns on when the Linux host with the same UUID enrolled first", func(t *testing.T) {
		sharedUUID := uuid.NewString()
		linux := newHost(sharedUUID, "ubuntu")
		windows := newHost(sharedUUID, "windows")
		require.Less(t, linux.ID, windows.ID)
		addDiskEncryptionKey(linux)
		addDiskEncryptionKey(windows)

		require.NoError(t, windowsTurnOn(sharedUUID))

		require.False(t, hasDiskEncryptionKey(windows), "the Windows host's enrollment state should be reset")
		require.True(t, hasDiskEncryptionKey(linux), "the Linux host sharing the UUID must not be touched")
	})

	t.Run("windows MDM turns on when the Windows host enrolled first", func(t *testing.T) {
		sharedUUID := uuid.NewString()
		windows := newHost(sharedUUID, "windows")
		linux := newHost(sharedUUID, "ubuntu")
		addDiskEncryptionKey(linux)
		addDiskEncryptionKey(windows)

		require.NoError(t, windowsTurnOn(sharedUUID))

		require.False(t, hasDiskEncryptionKey(windows))
		require.True(t, hasDiskEncryptionKey(linux))
	})

	t.Run("windows reset picks the Windows host among Linux, macOS and Windows hosts", func(t *testing.T) {
		sharedUUID := uuid.NewString()
		linux := newHost(sharedUUID, "ubuntu")
		mac := newHost(sharedUUID, "darwin")
		windows := newHost(sharedUUID, "windows")
		for _, h := range []*fleet.Host{linux, mac, windows} {
			addDiskEncryptionKey(h)
		}

		require.NoError(t, ds.MDMResetEnrollment(ctx, sharedUUID, false, "windows"))

		require.False(t, hasDiskEncryptionKey(windows))
		require.True(t, hasDiskEncryptionKey(mac))
		require.True(t, hasDiskEncryptionKey(linux))
	})

	t.Run("windows reset leaves a dual-boot Mac's Apple enrollment and opt-ins alone", func(t *testing.T) {
		sharedUUID := uuid.NewString()
		newHost(sharedUUID, "ubuntu")
		mac := newHost(sharedUUID, "darwin")
		newHost(sharedUUID, "windows")
		seedAppleEnrollment := func() {
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				if _, err := q.ExecContext(ctx, `INSERT INTO nano_devices (id, serial_number, authenticate, platform) VALUES (?, NULLIF(?, ''), 'test', 'darwin')`,
					sharedUUID, mac.HardwareSerial); err != nil {
					return err
				}
				if _, err := q.ExecContext(ctx, `INSERT INTO nano_enrollments (id, device_id, type, topic, push_magic, token_hex, enrolled_from_migration)
					VALUES (?, ?, 'Device', 'topic', 'magic', 'token', 1)`, sharedUUID, sharedUUID); err != nil {
					return err
				}
				_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_profile_opt_ins (host_uuid, profile_uuid) VALUES (?, ?)`, sharedUUID, uuid.NewString())
				return err
			})
		}
		appleState := func() (string, bool, int) {
			var platform string
			var migrated bool
			var optIns int
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				if err := sqlx.GetContext(ctx, q, &platform, `SELECT platform FROM nano_devices WHERE id = ?`, sharedUUID); err != nil {
					return err
				}
				if err := sqlx.GetContext(ctx, q, &migrated, `SELECT enrolled_from_migration FROM nano_enrollments WHERE id = ?`, sharedUUID); err != nil {
					return err
				}
				return sqlx.GetContext(ctx, q, &optIns, `SELECT COUNT(*) FROM host_mdm_profile_opt_ins WHERE host_uuid = ?`, sharedUUID)
			})
			return platform, migrated, optIns
		}
		seedAppleEnrollment()

		require.NoError(t, ds.MDMResetEnrollment(ctx, sharedUUID, false, "windows"))

		platform, migrated, optIns := appleState()
		require.Equal(t, "darwin", platform, "the Mac's nano_devices row must keep its platform")
		require.True(t, migrated, "the Mac's migration flag must not be cleared by a Windows reset")
		require.Equal(t, 1, optIns, "the Mac's self-service opt-ins must survive a Windows reset")

		// The Mac enrolling again still resets its own Apple state.
		require.NoError(t, ds.MDMResetEnrollment(ctx, sharedUUID, false, "darwin"))

		_, migrated, optIns = appleState()
		require.False(t, migrated)
		require.Equal(t, 0, optIns)
	})

	t.Run("apple reset picks the Apple host when a Linux host with the same UUID enrolled first", func(t *testing.T) {
		sharedUUID := uuid.NewString()
		linux := newHost(sharedUUID, "ubuntu")
		mac := newHost(sharedUUID, "darwin")
		addDiskEncryptionKey(linux)
		addDiskEncryptionKey(mac)

		require.NoError(t, ds.MDMResetEnrollment(ctx, sharedUUID, false, "darwin"))

		require.False(t, hasDiskEncryptionKey(mac))
		require.True(t, hasDiskEncryptionKey(linux))
	})

	t.Run("windows reset prefers the Windows MDM owner among several Windows hosts", func(t *testing.T) {
		sharedUUID := uuid.NewString()
		linux := newHost(sharedUUID, "ubuntu")
		owner := newHost(sharedUUID, "windows")
		newer := newHost(sharedUUID, "windows")
		for _, h := range []*fleet.Host{linux, owner, newer} {
			addDiskEncryptionKey(h)
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_uuid_owners (host_uuid, mdm_platform, host_id, claimed_by) VALUES (?, 'windows', ?, 'windows_enrollment')`, sharedUUID, owner.ID)
			return err
		})

		require.NoError(t, ds.MDMResetEnrollment(ctx, sharedUUID, false, "windows"))

		require.False(t, hasDiskEncryptionKey(owner))
		require.True(t, hasDiskEncryptionKey(newer))
		require.True(t, hasDiskEncryptionKey(linux))
	})

	t.Run("windows reset picks the newest Windows host when no owner is recorded", func(t *testing.T) {
		sharedUUID := uuid.NewString()
		older := newHost(sharedUUID, "windows")
		newer := newHost(sharedUUID, "windows")
		addDiskEncryptionKey(older)
		addDiskEncryptionKey(newer)

		require.NoError(t, ds.MDMResetEnrollment(ctx, sharedUUID, false, "windows"))

		require.False(t, hasDiskEncryptionKey(newer))
		require.True(t, hasDiskEncryptionKey(older))
	})

	t.Run("a single unsupported host still fails", func(t *testing.T) {
		linux := newHost(uuid.NewString(), "ubuntu")
		err := ds.MDMResetEnrollment(ctx, linux.UUID, false, "windows")
		require.ErrorContains(t, err, `unsupported host platform: "ubuntu"`)
	})

	t.Run("duplicates without a host on the MDM platform still fail", func(t *testing.T) {
		sharedUUID := uuid.NewString()
		newHost(sharedUUID, "ubuntu")
		newHost(sharedUUID, "debian")
		err := ds.MDMResetEnrollment(ctx, sharedUUID, false, "windows")
		require.ErrorContains(t, err, "unsupported host platform")
	})

	t.Run("unknown UUID is not found", func(t *testing.T) {
		err := ds.MDMResetEnrollment(ctx, uuid.NewString(), false, "windows")
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err))
	})

	t.Run("duplicate UUID log lists only the host IDs", func(t *testing.T) {
		sharedUUID := uuid.NewString()
		linux := newHost(sharedUUID, "ubuntu")
		windows := newHost(sharedUUID, "windows")

		var buf bytes.Buffer
		orig := ds.logger
		ds.logger = slog.New(slog.NewTextHandler(&buf, nil))
		defer func() { ds.logger = orig }()

		require.NoError(t, ds.MDMResetEnrollment(ctx, sharedUUID, false, "windows"))

		require.Contains(t, buf.String(), "multiple hosts found with the same uuid")
		require.Contains(t, buf.String(), fmt.Sprintf(`host_ids="[%d %d]"`, linux.ID, windows.ID))
	})
}
