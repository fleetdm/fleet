package tables

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUp_20261221131821(t *testing.T) {
	db := applyUpToPrev(t)

	updatedAt := time.Date(2025, 6, 7, 8, 9, 10, 0, time.UTC)
	insert := func(hostUUID, status, operationType string, encrypted []byte, deleted bool, verifyCmd *string) {
		execNoErr(t, db, `
			INSERT INTO host_recovery_key_passwords
				(host_uuid, encrypted_password, status, operation_type, deleted, verify_command_uuid, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			hostUUID, encrypted, status, operationType, deleted, verifyCmd, updatedAt)
	}
	verifyCmd := "verify-cmd"

	// verified before verify commands were tracked
	insert("old-verified", "verified", "install", []byte("ciphertext"), false, nil)
	// verified since, by a tracked verify
	insert("new-verified", "verified", "install", []byte("ciphertext"), false, &verifyCmd)
	// not verified on the current enrollment, or nothing to show
	insert("pending", "pending", "install", []byte("ciphertext"), false, nil)
	insert("failed", "failed", "install", []byte("ciphertext"), false, nil)
	insert("deleted", "verified", "install", []byte("ciphertext"), true, nil)
	insert("removed", "verified", "remove", []byte("ciphertext"), false, nil)
	insert("no-password", "verified", "install", nil, false, nil)

	applyNext(t, db)

	get := func(hostUUID string) (sql.NullString, time.Time) {
		var verify sql.NullString
		var updated time.Time
		require.NoError(t, db.QueryRow(
			`SELECT verify_command_uuid, updated_at FROM host_recovery_key_passwords WHERE host_uuid = ?`, hostUUID,
		).Scan(&verify, &updated))
		return verify, updated
	}

	verify, updated := get("old-verified")
	require.Equal(t, sql.NullString{String: recoveryLockVerifiedBeforeCommandTracking, Valid: true}, verify)
	require.True(t, updatedAt.Equal(updated), "updated_at is shown as when the password was last updated")

	verify, _ = get("new-verified")
	require.Equal(t, sql.NullString{String: verifyCmd, Valid: true}, verify)
	for _, hostUUID := range []string{"pending", "failed", "deleted", "removed", "no-password"} {
		verify, _ = get(hostUUID)
		require.False(t, verify.Valid, hostUUID)
	}

	// a retry after a partial failure is a no-op
	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, Up_20261221131821(tx))
	require.NoError(t, tx.Commit())
	verify, updated = get("old-verified")
	require.Equal(t, sql.NullString{String: recoveryLockVerifiedBeforeCommandTracking, Valid: true}, verify)
	require.True(t, updatedAt.Equal(updated))
}
