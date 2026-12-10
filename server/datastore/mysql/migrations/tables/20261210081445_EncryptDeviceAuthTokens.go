package tables

import (
	"database/sql"
	"fmt"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
)

func init() {
	MigrationClient.AddMigration("Store device auth tokens as a SHA-256 hash and an encrypted copy", Up_20261210081445, Down_20261210081445)
}

const deviceAuthBackfillBatchSize20261210081445 = 1000

// Up_20261210081445 replaces host_device_auth's cleartext tokens with lookup hashes, and keeps the
// current token encrypted with the server private key so the server can hand it out again. ALTER
// TABLE commits implicitly, so every step checks the table's state first and a rerun only does what
// is missing. The table is done once the token column is gone.
func Up_20261210081445(tx *sql.Tx) error {
	if !columnExists(tx, "host_device_auth", "token") {
		return nil
	}
	key, err := migrationServerPrivateKey()
	if err != nil {
		return err
	}
	return withSteps([]migrationStep{
		addDeviceAuthHashColumns20261210081445,
		incrementalMigrationStep(countUnhashedDeviceAuth20261210081445, func(tx *sql.Tx, increment incrementCountFn) error {
			return backfillDeviceAuth20261210081445(tx, key, increment)
		}),
		basicMigrationStep(`ALTER TABLE host_device_auth
			MODIFY token_hash BINARY(32) NOT NULL,
			MODIFY token_encrypted VARBINARY(512) NOT NULL,
			DROP INDEX idx_host_device_auth_token,
			DROP INDEX idx_host_device_auth_previous_token,
			ADD UNIQUE KEY idx_host_device_auth_token_hash (token_hash),
			ADD KEY idx_host_device_auth_previous_token_hash (previous_token_hash),
			DROP COLUMN token,
			DROP COLUMN previous_token`, "dropping cleartext device auth tokens"),
	}, tx)
}

func addDeviceAuthHashColumns20261210081445(tx *sql.Tx) error {
	for _, col := range []struct{ name, def string }{
		{"token_hash", "BINARY(32) NULL"},
		{"token_encrypted", "VARBINARY(512) NULL"},
		{"previous_token_hash", "BINARY(32) NULL"},
	} {
		if columnExists(tx, "host_device_auth", col.name) {
			continue
		}
		if _, err := tx.Exec(fmt.Sprintf(`ALTER TABLE host_device_auth ADD COLUMN %s %s`, col.name, col.def)); err != nil {
			return fmt.Errorf("adding host_device_auth.%s: %w", col.name, err)
		}
	}
	return nil
}

func countUnhashedDeviceAuth20261210081445(tx *sql.Tx) (uint64, error) {
	var count uint64
	if err := tx.QueryRow(`SELECT COUNT(*) FROM host_device_auth WHERE token_hash IS NULL`).Scan(&count); err != nil {
		return 0, fmt.Errorf("counting unhashed device auth tokens: %w", err)
	}
	return count, nil
}

func backfillDeviceAuth20261210081445(tx *sql.Tx, key string, increment incrementCountFn) error {
	type row struct {
		hostID        uint
		token         string
		previousToken sql.NullString
	}
	for {
		// Read the whole batch before updating: the transaction can't run statements while rows are open.
		rows, err := tx.Query(`SELECT host_id, token, previous_token FROM host_device_auth
			WHERE token_hash IS NULL ORDER BY host_id LIMIT ?`, deviceAuthBackfillBatchSize20261210081445)
		if err != nil {
			return fmt.Errorf("selecting device auth tokens: %w", err)
		}
		var batch []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.hostID, &r.token, &r.previousToken); err != nil {
				rows.Close()
				return fmt.Errorf("scanning device auth token: %w", err)
			}
			batch = append(batch, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("reading device auth tokens: %w", err)
		}
		if len(batch) == 0 {
			return nil
		}

		for _, r := range batch {
			encrypted, err := fleetcrypto.Encrypt([]byte(r.token), key)
			if err != nil {
				return fmt.Errorf("encrypting device auth token for host %d: %w", r.hostID, err)
			}
			var previousHash []byte
			if r.previousToken.Valid {
				previousHash = fleetcrypto.HashToken(r.previousToken.String)
			}
			// Setting updated_at to itself stops ON UPDATE from refreshing it, which would extend the token's TTL.
			if _, err := tx.Exec(`UPDATE host_device_auth
				SET token_hash = ?, token_encrypted = ?, previous_token_hash = ?, updated_at = updated_at
				WHERE host_id = ?`, fleetcrypto.HashToken(r.token), encrypted, previousHash, r.hostID); err != nil {
				return fmt.Errorf("updating device auth token for host %d: %w", r.hostID, err)
			}
			increment()
		}
	}
}

func Down_20261210081445(tx *sql.Tx) error {
	return nil
}
