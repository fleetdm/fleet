package tables

import (
	"testing"
	"time"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/stretchr/testify/require"
)

func TestUp_20261210084207(t *testing.T) {
	db := applyUpToPrev(t)

	// Hosts h4 to h8 span two full batches and a partial one.
	originalBatchSize := fleetChallengeBackfillBatchSize20261210084207
	fleetChallengeBackfillBatchSize20261210084207 = 2
	t.Cleanup(func() { fleetChallengeBackfillBatchSize20261210084207 = originalBatchSize })

	updatedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	execNoErr(t, db, `INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge, name, updated_at) VALUES
		('h1', 1, 'challenge-1', 'n', ?), ('h2', 1, '', 'n', ?), ('h3', 1, NULL, 'n', ?),
		('h4', 1, 'challenge-4', 'n', ?), ('h5', 1, 'challenge-5', 'n', ?), ('h6', 1, 'challenge-6', 'n', ?), ('h7', 1, 'challenge-7', 'n', ?),
		('h8', 1, 'challenge-8', 'n', ?)`,
		updatedAt, updatedAt, updatedAt, updatedAt, updatedAt, updatedAt, updatedAt, updatedAt)

	// Simulate an earlier run that failed after adding the column and encrypting h1's challenge.
	execNoErr(t, db, `ALTER TABLE host_certificate_templates ADD COLUMN fleet_challenge_encrypted VARBINARY(128) NULL`)
	converted, err := fleetcrypto.Encrypt([]byte("challenge-1"), testMigrationServerPrivateKey)
	require.NoError(t, err)
	execNoErr(t, db, `UPDATE host_certificate_templates SET fleet_challenge_encrypted = ?, updated_at = updated_at WHERE host_uuid = 'h1'`, converted)

	applyNext(t, db)

	var rows []struct {
		HostUUID  string    `db:"host_uuid"`
		Encrypted []byte    `db:"fleet_challenge_encrypted"`
		UpdatedAt time.Time `db:"updated_at"`
	}
	require.NoError(t, db.Select(&rows, `SELECT host_uuid, fleet_challenge_encrypted, updated_at FROM host_certificate_templates ORDER BY host_uuid`))
	require.Len(t, rows, 8)
	require.Equal(t, converted, rows[0].Encrypted)

	// An empty challenge meant "none".
	for i, want := range []string{"challenge-1", "", "", "challenge-4", "challenge-5", "challenge-6", "challenge-7", "challenge-8"} {
		require.Equal(t, updatedAt, rows[i].UpdatedAt, rows[i].HostUUID)
		if want == "" {
			require.Nil(t, rows[i].Encrypted, rows[i].HostUUID)
			continue
		}
		decrypted, err := fleetcrypto.Decrypt(rows[i].Encrypted, testMigrationServerPrivateKey)
		require.NoError(t, err)
		require.Equal(t, want, string(decrypted))
	}

	var cleartextColumns int
	require.NoError(t, db.Get(&cleartextColumns, `SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = 'host_certificate_templates' AND column_name = 'fleet_challenge'`))
	require.Zero(t, cleartextColumns)

	// A second run finds the table converted and does nothing.
	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, Up_20261210084207(tx))
	require.NoError(t, tx.Commit())
}
