package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Store the MDM bootstrap token as a binary column", Up_20261215211151, Down_20261215211151)
}

func Up_20261215211151(tx *sql.Tx) error {
	// MODIFY COLUMN is idempotent, so the migration is safe to retry.
	if _, err := tx.Exec(`ALTER TABLE nano_devices MODIFY COLUMN bootstrap_token_b64 mediumblob`); err != nil {
		return fmt.Errorf("alter bootstrap_token_b64 to mediumblob: %w", err)
	}
	return nil
}

func Down_20261215211151(tx *sql.Tx) error {
	return nil
}
