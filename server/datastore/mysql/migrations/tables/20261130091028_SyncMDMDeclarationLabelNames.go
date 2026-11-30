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
	// Stale rows are first moved to unique placeholders: a stale name can equal another row's correct
	// name (e.g. labels renamed A->B and B->C), which would trip the (declaration, label_name) unique key.
	for _, stmt := range []string{
		`UPDATE mdm_declaration_labels mdl
		JOIN labels l ON l.id = mdl.label_id
		SET mdl.label_name = UUID()
		WHERE mdl.label_name COLLATE utf8mb4_bin <> l.name COLLATE utf8mb4_bin`,
		`UPDATE mdm_declaration_labels mdl
		JOIN labels l ON l.id = mdl.label_id
		SET mdl.label_name = l.name
		WHERE mdl.label_name COLLATE utf8mb4_bin <> l.name COLLATE utf8mb4_bin`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("sync mdm_declaration_labels label names: %w", err)
		}
	}
	return nil
}

func Down_20261130091028(tx *sql.Tx) error {
	return nil
}
