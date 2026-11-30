package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration(Up_20261130091028, Down_20261130091028)
}

// Label renames previously didn't propagate to mdm_declaration_labels, leaving stale names.
func Up_20261130091028(tx *sql.Tx) error {
	if _, err := tx.Exec(`
UPDATE mdm_declaration_labels mdl
JOIN labels l ON l.id = mdl.label_id
SET mdl.label_name = l.name
WHERE mdl.label_name <> l.name`); err != nil {
		return fmt.Errorf("sync mdm_declaration_labels label names: %w", err)
	}
	return nil
}

func Down_20261130091028(tx *sql.Tx) error {
	return nil
}
