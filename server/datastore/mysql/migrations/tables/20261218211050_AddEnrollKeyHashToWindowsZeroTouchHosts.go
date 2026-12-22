package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add an enroll key hash to Windows zero-touch hosts", Up_20261218211050)
}

func Up_20261218211050(tx *sql.Tx) error {
	// enroll_key_hash is the SHA-384 of the key the fleetd install that enrolled last sent, so that install can enroll again.
	if columnExists(tx, "windows_zero_touch_hosts", "enroll_key_hash") {
		return nil
	}
	if _, err := tx.Exec(`ALTER TABLE windows_zero_touch_hosts ADD COLUMN enroll_key_hash binary(48) DEFAULT NULL AFTER sign_in_token`); err != nil {
		return fmt.Errorf("adding enroll_key_hash to windows_zero_touch_hosts: %w", err)
	}
	return nil
}
