package tables

import (
	"testing"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/stretchr/testify/require"
)

func TestUp_20261210082846(t *testing.T) {
	db := applyUpToPrev(t)

	// The five challenges span two full batches and a partial one.
	originalBatchSize := scepChallengeBackfillBatchSize20261210082846
	scepChallengeBackfillBatchSize20261210082846 = 2
	t.Cleanup(func() { scepChallengeBackfillBatchSize20261210082846 = originalBatchSize })

	execNoErr(t, db, `INSERT INTO mdm_apple_scep_challenges (challenge, purpose, host_uuid, expires_at) VALUES
		('challenge-1', 'scep_renewal', 'h1', NOW() + INTERVAL 1 DAY), ('challenge-2', 'conditional_access', 'h1', NOW() + INTERVAL 1 DAY),
		('challenge-3', 'scep_renewal', 'h2', NOW() + INTERVAL 1 DAY), ('challenge-4', 'conditional_access', 'h2', NOW() + INTERVAL 1 DAY),
		('challenge-5', 'scep_renewal', 'h3', NOW() + INTERVAL 1 DAY)`)

	// Simulate an earlier run that failed after adding the columns.
	execNoErr(t, db, `ALTER TABLE mdm_apple_scep_challenges ADD COLUMN challenge_hash BINARY(32) NULL`)

	applyNext(t, db)

	var rows []struct {
		Purpose   string `db:"purpose"`
		Hash      []byte `db:"challenge_hash"`
		Encrypted []byte `db:"challenge_encrypted"`
	}
	require.NoError(t, db.Select(&rows, `SELECT purpose, challenge_hash, challenge_encrypted FROM mdm_apple_scep_challenges ORDER BY id`))
	require.Len(t, rows, 5)
	for i, want := range []string{"challenge-1", "challenge-2", "challenge-3", "challenge-4", "challenge-5"} {
		require.Equal(t, fleetcrypto.HashToken(want), rows[i].Hash)
		decrypted, err := fleetcrypto.Decrypt(rows[i].Encrypted, testMigrationServerPrivateKey)
		require.NoError(t, err)
		require.Equal(t, want, string(decrypted))
	}

	var cleartextColumns int
	require.NoError(t, db.Get(&cleartextColumns, `SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = 'mdm_apple_scep_challenges' AND column_name = 'challenge'`))
	require.Zero(t, cleartextColumns)

	// A second run finds the table converted and does nothing.
	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, Up_20261210082846(tx))
	require.NoError(t, tx.Commit())
}

func TestUp_20261210082846_partlyBackfilled(t *testing.T) {
	db := applyUpToPrev(t)

	execNoErr(t, db, `INSERT INTO mdm_apple_scep_challenges (challenge, purpose, host_uuid, expires_at) VALUES
		('challenge-1', 'scep_renewal', 'h1', NOW() + INTERVAL 1 DAY), ('challenge-2', 'scep_renewal', 'h2', NOW() + INTERVAL 1 DAY)`)

	// Simulate an earlier run that failed after converting the first challenge.
	execNoErr(t, db, `ALTER TABLE mdm_apple_scep_challenges ADD COLUMN challenge_hash BINARY(32) NULL, ADD COLUMN challenge_encrypted VARBINARY(128) NULL`)
	converted, err := fleetcrypto.Encrypt([]byte("challenge-1"), testMigrationServerPrivateKey)
	require.NoError(t, err)
	execNoErr(t, db, `UPDATE mdm_apple_scep_challenges SET challenge_hash = ?, challenge_encrypted = ? WHERE challenge = 'challenge-1'`,
		fleetcrypto.HashToken("challenge-1"), converted)

	applyNext(t, db)

	var rows []struct {
		Hash      []byte `db:"challenge_hash"`
		Encrypted []byte `db:"challenge_encrypted"`
	}
	require.NoError(t, db.Select(&rows, `SELECT challenge_hash, challenge_encrypted FROM mdm_apple_scep_challenges ORDER BY id`))
	require.Len(t, rows, 2)
	require.Equal(t, fleetcrypto.HashToken("challenge-1"), rows[0].Hash)
	require.Equal(t, converted, rows[0].Encrypted)
	require.Equal(t, fleetcrypto.HashToken("challenge-2"), rows[1].Hash)
	decrypted, err := fleetcrypto.Decrypt(rows[1].Encrypted, testMigrationServerPrivateKey)
	require.NoError(t, err)
	require.Equal(t, "challenge-2", string(decrypted))
}
