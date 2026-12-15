package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add a partial membership cleanup generation to policies", Up_20261210144502, Down_20261210144502)
}

func Up_20261210144502(tx *sql.Tx) error {
	// Bumped only by partial cleanup requests, so a partial request made during a full cleanup doesn't restart it.
	if columnExists(tx, "policies", "partial_membership_cleanup_generation") {
		return nil
	}
	if _, err := tx.Exec(`
		ALTER TABLE policies
			ADD COLUMN partial_membership_cleanup_generation INT UNSIGNED NOT NULL DEFAULT 0 AFTER membership_cleanup_generation
	`); err != nil {
		return fmt.Errorf("add partial_membership_cleanup_generation to policies: %w", err)
	}
	return nil
}

func Down_20261210144502(tx *sql.Tx) error {
	return nil
}
