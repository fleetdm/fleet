package tables

import (
	"database/sql"
	"fmt"
	"strings"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/jmoiron/sqlx"
	"github.com/jmoiron/sqlx/reflectx"
)

func init() {
	MigrationClient.AddMigration("Store device auth tokens as a SHA-256 hash and an encrypted copy", Up_20261210081445, Down_20261210081445)
}

// A var so tests can lower it to exercise the batching.
var deviceAuthBackfillBatchSize20261210081445 = 1000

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
		HostID uint   `db:"host_id"`
		Token  string `db:"token"`
	}
	txx := sqlx.Tx{Tx: tx, Mapper: reflectx.NewMapperFunc("db", sqlx.NameMapper)}
	var lastHostID uint
	for {
		// Starting after the last host keeps each batch from scanning all the rows already hashed.
		var batch []row
		if err := txx.Select(&batch, `SELECT host_id, token FROM host_device_auth
			WHERE host_id > ? AND token_hash IS NULL ORDER BY host_id LIMIT ?`,
			lastHostID, deviceAuthBackfillBatchSize20261210081445); err != nil {
			return fmt.Errorf("selecting device auth tokens: %w", err)
		}
		if len(batch) == 0 {
			if lastHostID == 0 {
				return nil
			}
			// host_id isn't auto-increment, so a server that is still running can add a row behind this pass.
			lastHostID = 0
			continue
		}
		lastHostID = batch[len(batch)-1].HostID

		caseArgs := make([]any, 0, len(batch)*3)
		hostIDs := make([]any, 0, len(batch))
		for _, r := range batch {
			encrypted, err := fleetcrypto.Encrypt([]byte(r.Token), key)
			if err != nil {
				return fmt.Errorf("encrypting device auth token for host %d: %w", r.HostID, err)
			}
			caseArgs = append(caseArgs, r.HostID, encrypted)
			hostIDs = append(hostIDs, r.HostID)
		}

		// One statement per batch, because each is its own commit once an ALTER TABLE has ended the
		// transaction. MySQL can compute the hashes but has no AES-GCM.
		// Setting updated_at to itself stops ON UPDATE from refreshing it, which would extend the token's TTL.
		//nolint:gosec // only placeholders are formatted in, no input
		stmt := `UPDATE host_device_auth SET
			token_hash = UNHEX(SHA2(token, 256)),
			token_encrypted = CASE host_id` + strings.Repeat(" WHEN ? THEN ?", len(batch)) + ` END,
			previous_token_hash = UNHEX(SHA2(previous_token, 256)),
			updated_at = updated_at
			WHERE host_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",") + `)`
		if _, err := tx.Exec(stmt, append(caseArgs, hostIDs...)...); err != nil {
			return fmt.Errorf("updating device auth tokens for hosts %d to %d: %w", batch[0].HostID, lastHostID, err)
		}
		for range batch {
			increment()
		}
	}
}

func Down_20261210081445(tx *sql.Tx) error {
	return nil
}
