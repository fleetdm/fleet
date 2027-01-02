package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add an index on software installers by fleet and storage ID", Up_20261222074556)
}

func Up_20261222074556(tx *sql.Tx) error {
	// Not unique: fleets can already have duplicates.
	if indexExistsTx(tx, "software_installers", "idx_software_installers_team_storage_id") {
		return nil
	}
	if _, err := tx.Exec(`ALTER TABLE software_installers ADD INDEX idx_software_installers_team_storage_id (global_or_team_id, storage_id)`); err != nil {
		return fmt.Errorf("add storage_id index to software_installers: %w", err)
	}
	return nil
}
