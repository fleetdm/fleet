package tables

import (
	"testing"
	"time"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestUp_20261218172324(t *testing.T) {
	t.Run("backfill keeps timestamps", func(t *testing.T) {
		db := applyUpToPrev(t)

		// Databases first created on MySQL 5.7 still have this definition.
		execNoErr(t, db, `ALTER TABLE password_reset_requests
			MODIFY expires_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP`)

		userID := execNoErrLastID(t, db, `INSERT INTO users (password, salt, email) VALUES ('p', 's', 'u@example.com')`)
		execNoErr(t, db, `INSERT INTO invites (invited_by, email, token, created_at, updated_at) VALUES
			(?, 'a@example.com', 'invite-token-a', '2026-12-14 10:00:00', '2026-12-14 11:00:00'),
			(?, 'b@example.com', 'invite-token-b', '2026-12-15 10:00:00', '2026-12-15 11:00:00')`, userID, userID)
		execNoErr(t, db, `INSERT INTO password_reset_requests (user_id, token, created_at, updated_at, expires_at) VALUES
			(?, 'cmVzZXQtdG9rZW4tYQ==', '2026-12-17 10:00:00', '2026-12-17 10:00:00', '2026-12-18 10:00:00'),
			(?, 'cmVzZXQtdG9rZW4tYg==', '2026-12-17 12:00:00', '2026-12-17 12:00:00', '2026-12-18 12:00:00')`, userID, userID)

		// An earlier run that failed after hashing one invite.
		execNoErr(t, db, `ALTER TABLE invites ADD COLUMN token_hash BINARY(32) NULL`)
		execNoErr(t, db, `UPDATE invites SET token_hash = UNHEX(SHA2(token, 256)), updated_at = updated_at
			WHERE token = 'invite-token-a'`)

		type row struct {
			ID        uint       `db:"id"`
			TokenHash []byte     `db:"token_hash"`
			CreatedAt time.Time  `db:"created_at"`
			UpdatedAt time.Time  `db:"updated_at"`
			ExpiresAt *time.Time `db:"expires_at"`
		}
		var invitesBefore, resetsBefore []row
		require.NoError(t, db.Select(&invitesBefore, `SELECT id, created_at, updated_at FROM invites ORDER BY id`))
		require.NoError(t, db.Select(&resetsBefore, `SELECT id, created_at, updated_at, expires_at FROM password_reset_requests ORDER BY id`))

		applyNext(t, db)

		var invites, resets []row
		require.NoError(t, db.Select(&invites, `SELECT id, token_hash, created_at, updated_at FROM invites ORDER BY id`))
		require.NoError(t, db.Select(&resets, `SELECT id, token_hash, created_at, updated_at, expires_at FROM password_reset_requests ORDER BY id`))

		for i, token := range []string{"invite-token-a", "invite-token-b"} {
			require.Equal(t, fleetcrypto.HashToken(token), invites[i].TokenHash, token)
			invites[i].TokenHash = nil
		}
		require.Equal(t, invitesBefore, invites)
		for i, token := range []string{"cmVzZXQtdG9rZW4tYQ==", "cmVzZXQtdG9rZW4tYg=="} {
			require.Equal(t, fleetcrypto.HashToken(token), resets[i].TokenHash, token)
			resets[i].TokenHash = nil
		}
		require.Equal(t, resetsBefore, resets)

		for _, table := range []string{"invites", "password_reset_requests"} {
			var columns []string
			require.NoError(t, db.Select(&columns, `SELECT column_name FROM information_schema.columns
				WHERE table_schema = DATABASE() AND table_name = ? AND column_name LIKE 'token%'`, table))
			require.Equal(t, []string{"token_hash"}, columns, table)
		}
		require.False(t, indexExists(db, "invites", "idx_invite_unique_key"))
		require.True(t, indexExists(db, "invites", "idx_invites_token_hash"))
		require.True(t, indexExists(db, "password_reset_requests", "idx_password_reset_requests_token_hash"))

		// Invite hashes are unique; reset hashes are not, so existing rows can never fail the migration.
		_, err := db.Exec(`INSERT INTO invites (invited_by, email, token_hash) VALUES (?, 'c@example.com', ?)`,
			userID, fleetcrypto.HashToken("invite-token-a"))
		require.ErrorContains(t, err, "Duplicate entry")
		execNoErr(t, db, `INSERT INTO password_reset_requests (user_id, token_hash, expires_at) VALUES (?, ?, NOW())`,
			userID, fleetcrypto.HashToken("cmVzZXQtdG9rZW4tYQ=="))

		// A second run finds both tables converted and does nothing.
		before := showCreateTables20261218172324(t, db)
		tx, err := db.Begin()
		require.NoError(t, err)
		require.NoError(t, Up_20261218172324(tx))
		require.NoError(t, tx.Commit())
		require.Equal(t, before, showCreateTables20261218172324(t, db))
	})

	t.Run("unhashed rows block drop", func(t *testing.T) {
		db := applyUpToPrev(t)

		userID := execNoErrLastID(t, db, `INSERT INTO users (password, salt, email) VALUES ('p', 's', 'u@example.com')`)
		// A NULL token hashes to NULL, standing in for a row the backfill missed.
		execNoErr(t, db, `ALTER TABLE password_reset_requests MODIFY token varchar(1024) COLLATE utf8mb4_bin NULL`)
		execNoErr(t, db, `INSERT INTO password_reset_requests (user_id, token, expires_at) VALUES (?, NULL, NOW())`, userID)

		tx, err := db.Begin()
		require.NoError(t, err)
		require.ErrorContains(t, Up_20261218172324(tx), "run the migration again")
		require.NoError(t, tx.Rollback())

		var tokenColumns int
		require.NoError(t, db.Get(&tokenColumns, `SELECT COUNT(*) FROM information_schema.columns
			WHERE table_schema = DATABASE() AND table_name = 'password_reset_requests' AND column_name = 'token'`))
		require.Equal(t, 1, tokenColumns)

		execNoErr(t, db, `UPDATE password_reset_requests SET token = 'late-token'`)
		applyNext(t, db)

		var hashes [][]byte
		require.NoError(t, db.Select(&hashes, `SELECT token_hash FROM password_reset_requests`))
		require.Equal(t, [][]byte{fleetcrypto.HashToken("late-token")}, hashes)
	})
}

func showCreateTables20261218172324(t *testing.T, db *sqlx.DB) []string {
	var out []string
	for _, table := range []string{"invites", "password_reset_requests"} {
		var name, create string
		require.NoError(t, db.QueryRow("SHOW CREATE TABLE "+table).Scan(&name, &create))
		out = append(out, create)
	}
	return out
}
