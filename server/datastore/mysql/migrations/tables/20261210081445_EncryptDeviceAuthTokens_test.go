package tables

import (
	"testing"
	"time"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/stretchr/testify/require"
)

func TestUp_20261210081445(t *testing.T) {
	db := applyUpToPrev(t)

	// Hosts 2 to 6 span two full batches and a partial one.
	originalBatchSize := deviceAuthBackfillBatchSize20261210081445
	deviceAuthBackfillBatchSize20261210081445 = 2
	t.Cleanup(func() { deviceAuthBackfillBatchSize20261210081445 = originalBatchSize })

	updatedAt := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Second)
	execNoErr(t, db, `INSERT INTO host_device_auth (host_id, token, previous_token, updated_at) VALUES (1, 'token-1', 'previous-1', ?)`, updatedAt)
	execNoErr(t, db, `INSERT INTO host_device_auth (host_id, token, previous_token, updated_at) VALUES
		(2, 'token-2', NULL, ?), (3, 'token-3', 'previous-3', ?), (4, 'token-4', NULL, ?), (5, 'token-5', 'previous-5', ?), (6, 'token-6', NULL, ?)`,
		updatedAt, updatedAt, updatedAt, updatedAt, updatedAt)

	// Simulate an earlier run that failed after adding the columns and hashing host 1.
	execNoErr(t, db, `ALTER TABLE host_device_auth ADD COLUMN token_hash BINARY(32) NULL`)
	execNoErr(t, db, `ALTER TABLE host_device_auth ADD COLUMN token_encrypted VARBINARY(512) NULL`)
	execNoErr(t, db, `ALTER TABLE host_device_auth ADD COLUMN previous_token_hash BINARY(32) NULL`)
	encrypted, err := fleetcrypto.Encrypt([]byte("token-1"), testMigrationServerPrivateKey)
	require.NoError(t, err)
	execNoErr(t, db, `UPDATE host_device_auth SET token_hash = ?, token_encrypted = ?, previous_token_hash = ?, updated_at = updated_at WHERE host_id = 1`,
		fleetcrypto.HashToken("token-1"), encrypted, fleetcrypto.HashToken("previous-1"))

	applyNext(t, db)

	type row struct {
		HostID            uint      `db:"host_id"`
		TokenHash         []byte    `db:"token_hash"`
		TokenEncrypted    []byte    `db:"token_encrypted"`
		PreviousTokenHash []byte    `db:"previous_token_hash"`
		UpdatedAt         time.Time `db:"updated_at"`
	}
	var rows []row
	require.NoError(t, db.Select(&rows, `SELECT host_id, token_hash, token_encrypted, previous_token_hash, updated_at
		FROM host_device_auth ORDER BY host_id`))
	require.Len(t, rows, 6)
	for i, want := range []struct {
		token        string
		previousHash []byte
	}{
		{"token-1", fleetcrypto.HashToken("previous-1")},
		{"token-2", nil},
		{"token-3", fleetcrypto.HashToken("previous-3")},
		{"token-4", nil},
		{"token-5", fleetcrypto.HashToken("previous-5")},
		{"token-6", nil},
	} {
		require.Equal(t, fleetcrypto.HashToken(want.token), rows[i].TokenHash)
		require.Equal(t, want.previousHash, rows[i].PreviousTokenHash)
		decrypted, err := fleetcrypto.Decrypt(rows[i].TokenEncrypted, testMigrationServerPrivateKey)
		require.NoError(t, err)
		require.Equal(t, want.token, string(decrypted))
		// Refreshing updated_at would extend the token's TTL.
		require.Equal(t, updatedAt, rows[i].UpdatedAt)
	}

	var cleartextColumns int
	require.NoError(t, db.Get(&cleartextColumns, `SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = 'host_device_auth' AND column_name IN ('token', 'previous_token')`))
	require.Zero(t, cleartextColumns)

	// A second run finds the table converted and does nothing.
	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, Up_20261210081445(tx))
	require.NoError(t, tx.Commit())
}

func TestUp_20261210081445_rowAddedBehindPass(t *testing.T) {
	db := applyUpToPrev(t)

	execNoErr(t, db, `INSERT INTO host_device_auth (host_id, token) VALUES (2, 'token-2')`)

	tx, err := db.Begin()
	require.NoError(t, err)
	defer tx.Rollback() //nolint:errcheck
	require.NoError(t, addDeviceAuthHashColumns20261210081445(tx))

	added := false
	require.NoError(t, backfillDeviceAuth20261210081445(tx, testMigrationServerPrivateKey, func() {
		if added {
			return
		}
		added = true
		_, err := tx.Exec(`INSERT INTO host_device_auth (host_id, token) VALUES (1, 'token-1')`)
		require.NoError(t, err)
	}))
	require.True(t, added)

	unhashed, err := countUnhashedDeviceAuth20261210081445(tx)
	require.NoError(t, err)
	require.Zero(t, unhashed)
}
