package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add expires at to email changes", Up_20261202175624, Down_20261202175624)
}

func Up_20261202175624(tx *sql.Tx) error {
	if columnExists(tx, "email_changes", "expires_at") {
		return nil
	}

	// Pending changes made before this column existed have no known age, so they're dropped instead of
	// getting a fresh expiry that would keep them confirmable. Users can request the change again.
	if _, err := tx.Exec(`DELETE FROM email_changes`); err != nil {
		return fmt.Errorf("deleting pending email changes: %w", err)
	}

	if _, err := tx.Exec(`ALTER TABLE email_changes ADD COLUMN expires_at TIMESTAMP(6) NOT NULL`); err != nil {
		return fmt.Errorf("adding expires_at to email_changes: %w", err)
	}

	return nil
}

func Down_20261202175624(_ *sql.Tx) error {
	return nil
}
