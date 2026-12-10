package tables

import (
	"testing"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/stretchr/testify/require"
)

func TestUp_20261210073347(t *testing.T) {
	db := applyUpToPrev(t)

	userID := execNoErrLastID(t, db, `INSERT INTO users (password, salt, email) VALUES ('p', 's', 'u@example.com')`)
	execNoErr(t, db, `INSERT INTO mdm_idp_accounts (uuid, username, email) VALUES ('idp-1', 'u', 'u@example.com')`)

	execNoErr(t, db, `INSERT INTO verification_tokens (user_id, token) VALUES (?, 'mfa-token')`, userID)
	execNoErr(t, db, `INSERT INTO challenges (challenge, host_uuid, profile_uuid, ca_name) VALUES ('host-cert-challenge', 'h1', 'g1', '')`)
	execNoErr(t, db, `INSERT INTO mdm_adue_enrollment_challenges (challenge, idp_account_uuid, expires_at) VALUES ('adue-challenge', 'idp-1', NOW())`)
	execNoErr(t, db, `INSERT INTO mdm_apple_dep_enrollment_challenges (challenge, idp_account_uuid, hardware_serial, host_uuid, expires_at)
		VALUES ('dep-challenge', 'idp-1', 'serial', 'h1', NOW())`)

	// Simulate an earlier run that failed after adding and filling the hash column but before
	// dropping the cleartext column.
	execNoErr(t, db, `ALTER TABLE challenges ADD COLUMN challenge_hash BINARY(32) NULL`)
	execNoErr(t, db, `UPDATE challenges SET challenge_hash = UNHEX(SHA2(challenge, 256))`)

	applyNext(t, db)

	for _, tc := range []struct{ table, column, token string }{
		{"verification_tokens", "token", "mfa-token"},
		{"challenges", "challenge", "host-cert-challenge"},
		{"mdm_adue_enrollment_challenges", "challenge", "adue-challenge"},
		{"mdm_apple_dep_enrollment_challenges", "challenge", "dep-challenge"},
	} {
		var hashes [][]byte
		require.NoError(t, db.Select(&hashes, `SELECT `+tc.column+`_hash FROM `+tc.table)) //nolint:gosec // constants
		require.Equal(t, [][]byte{fleetcrypto.HashToken(tc.token)}, hashes, tc.table)

		var cleartextColumns int
		require.NoError(t, db.Get(&cleartextColumns, `SELECT COUNT(*) FROM information_schema.columns
			WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`, tc.table, tc.column))
		require.Zero(t, cleartextColumns, tc.table)
	}

	// A second run finds every table converted and does nothing.
	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, Up_20261210073347(tx))
	require.NoError(t, tx.Commit())
}
