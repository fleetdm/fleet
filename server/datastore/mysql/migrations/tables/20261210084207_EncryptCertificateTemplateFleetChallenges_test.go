package tables

import (
	"testing"
	"time"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/stretchr/testify/require"
)

func TestUp_20261210084207(t *testing.T) {
	db := applyUpToPrev(t)

	updatedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	execNoErr(t, db, `INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge, name, updated_at) VALUES
		('h1', 1, 'challenge-1', 'n', ?), ('h2', 1, '', 'n', ?), ('h3', 1, NULL, 'n', ?)`, updatedAt, updatedAt, updatedAt)

	// Simulate an earlier run that failed after adding the column.
	execNoErr(t, db, `ALTER TABLE host_certificate_templates ADD COLUMN fleet_challenge_encrypted VARBINARY(128) NULL`)

	applyNext(t, db)

	var rows []struct {
		HostUUID  string    `db:"host_uuid"`
		Encrypted []byte    `db:"fleet_challenge_encrypted"`
		UpdatedAt time.Time `db:"updated_at"`
	}
	require.NoError(t, db.Select(&rows, `SELECT host_uuid, fleet_challenge_encrypted, updated_at FROM host_certificate_templates ORDER BY host_uuid`))
	require.Len(t, rows, 3)

	decrypted, err := fleetcrypto.Decrypt(rows[0].Encrypted, testMigrationServerPrivateKey)
	require.NoError(t, err)
	require.Equal(t, "challenge-1", string(decrypted))
	// An empty challenge meant "none".
	require.Nil(t, rows[1].Encrypted)
	require.Nil(t, rows[2].Encrypted)
	for _, r := range rows {
		require.Equal(t, updatedAt, r.UpdatedAt, r.HostUUID)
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
