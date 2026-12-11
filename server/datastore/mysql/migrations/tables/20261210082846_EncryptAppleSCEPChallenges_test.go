package tables

import (
	"testing"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/stretchr/testify/require"
)

func TestUp_20261210082846(t *testing.T) {
	db := applyUpToPrev(t)

	execNoErr(t, db, `INSERT INTO mdm_apple_scep_challenges (challenge, purpose, host_uuid, expires_at)
		VALUES ('challenge-1', 'scep_renewal', 'h1', NOW() + INTERVAL 1 DAY), ('challenge-2', 'conditional_access', 'h1', NOW() + INTERVAL 1 DAY)`)

	// Simulate an earlier run that failed after adding the columns.
	execNoErr(t, db, `ALTER TABLE mdm_apple_scep_challenges ADD COLUMN challenge_hash BINARY(32) NULL`)

	applyNext(t, db)

	var rows []struct {
		Purpose   string `db:"purpose"`
		Hash      []byte `db:"challenge_hash"`
		Encrypted []byte `db:"challenge_encrypted"`
	}
	require.NoError(t, db.Select(&rows, `SELECT purpose, challenge_hash, challenge_encrypted FROM mdm_apple_scep_challenges ORDER BY id`))
	require.Len(t, rows, 2)
	for i, want := range []string{"challenge-1", "challenge-2"} {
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
