package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add last installed at to host software", Up_20261214171634, Down_20261214171634)
}

func Up_20261214171634(tx *sql.Tx) error {
	if columnExists(tx, "host_software", "last_installed_at") {
		return nil
	}

	// host_software is one of the largest tables, so the column is added without a default or a
	// backfill: INSTANT only changes metadata instead of rebuilding the table. Rows that exist before
	// the upgrade stay NULL, since Fleet can't know when it first saw that software.
	if _, err := tx.Exec(`ALTER TABLE host_software ADD COLUMN last_installed_at TIMESTAMP NULL DEFAULT NULL, ALGORITHM=INSTANT`); err != nil {
		return fmt.Errorf("adding last_installed_at to host_software: %w", err)
	}
	return nil
}

func Down_20261214171634(tx *sql.Tx) error {
	return nil
}
