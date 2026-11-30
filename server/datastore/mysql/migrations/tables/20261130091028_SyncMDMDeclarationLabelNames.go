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
	for _, stmt := range []string{
		// Remove duplicate rows for the same label on a declaration: re-applying a declaration after a
		// rename inserted a row under the new name and kept the stale one. Keep the correctly named row,
		// else the newest.
		`DELETE mdl FROM mdm_declaration_labels mdl
		JOIN labels l ON l.id = mdl.label_id
		JOIN mdm_declaration_labels keep ON keep.apple_declaration_uuid = mdl.apple_declaration_uuid
			AND keep.label_id = mdl.label_id AND keep.id <> mdl.id
		WHERE (keep.label_name COLLATE utf8mb4_bin = l.name COLLATE utf8mb4_bin) > (mdl.label_name COLLATE utf8mb4_bin = l.name COLLATE utf8mb4_bin)
		OR ((keep.label_name COLLATE utf8mb4_bin = l.name COLLATE utf8mb4_bin) = (mdl.label_name COLLATE utf8mb4_bin = l.name COLLATE utf8mb4_bin)
			AND keep.id > mdl.id)`,
		// Move stale rows to unique placeholders first: a stale name can equal another row's correct name
		// (e.g. labels renamed A->B and B->C), so renaming in place would trip the
		// (apple_declaration_uuid, label_name) unique key.
		`UPDATE mdm_declaration_labels mdl
		JOIN labels l ON l.id = mdl.label_id
		SET mdl.label_name = UUID()
		WHERE mdl.label_name COLLATE utf8mb4_bin <> l.name COLLATE utf8mb4_bin`,
		// Set the placeholders to the labels' current names. Binary collation so case-only renames count
		// as stale.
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
