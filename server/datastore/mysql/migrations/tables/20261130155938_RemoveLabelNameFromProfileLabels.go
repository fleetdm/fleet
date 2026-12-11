package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Read label names from labels instead of copies in profile label tables", Up_20261130155938, Down_20261130155938)
}

// Up_20261130155938 drops the label_name copy from the profile/declaration label tables, the name is read from labels
// instead. Uniqueness moves from (entity, label_name) to (entity, label_id).
func Up_20261130155938(tx *sql.Tx) error {
	type uniqueKey struct {
		column   string
		oldIndex string
		newIndex string
	}
	tables := []struct {
		name string
		keys []uniqueKey
	}{
		{
			name: "mdm_configuration_profile_labels",
			keys: []uniqueKey{
				{"apple_profile_uuid", "idx_mdm_configuration_profile_labels_apple_label_name", "idx_mdm_configuration_profile_labels_apple_label_id"},
				{"windows_profile_uuid", "idx_mdm_configuration_profile_labels_windows_label_name", "idx_mdm_configuration_profile_labels_windows_label_id"},
				{"android_profile_uuid", "idx_mdm_configuration_profile_labels_android_label_name", "idx_mdm_configuration_profile_labels_android_label_id"},
			},
		},
		{
			name: "mdm_declaration_labels",
			keys: []uniqueKey{
				{"apple_declaration_uuid", "idx_mdm_declaration_labels_label_name", "idx_mdm_declaration_labels_label_id"},
			},
		},
	}

	for _, tbl := range tables {
		for _, k := range tbl.keys {
			if !indexExistsTx(tx, tbl.name, k.newIndex) {
				// Declaration label names weren't updated on label rename, so re-applying a declaration could add a second
				// row for the same label under its new name. Applies match rows by the label's name at apply time, so the row
				// named after the label's current name holds the latest targeting even when it has the lower id (e.g. the label
				// was renamed back). If no row matches the current name, keep the most recently inserted one.
				if _, err := tx.Exec(fmt.Sprintf(`
					DELETE older FROM %[1]s older
					JOIN %[1]s newer ON newer.%[2]s = older.%[2]s AND newer.label_id = older.label_id AND newer.id <> older.id
					JOIN labels l ON l.id = older.label_id
					WHERE (newer.label_name = l.name) > (older.label_name = l.name)
						OR ((newer.label_name = l.name) = (older.label_name = l.name) AND newer.id > older.id)`,
					tbl.name, k.column)); err != nil {
					return fmt.Errorf("deleting duplicate %s rows by %s: %w", tbl.name, k.column, err)
				}
				// Added before dropping the old index so the entity foreign key always has an index to use.
				if _, err := tx.Exec(fmt.Sprintf(`ALTER TABLE %s ADD UNIQUE KEY %s (%s, label_id)`,
					tbl.name, k.newIndex, k.column)); err != nil {
					return fmt.Errorf("adding %s to %s: %w", k.newIndex, tbl.name, err)
				}
			}
			// Dropped explicitly: dropping the column alone would shrink it to a UNIQUE key on the entity column.
			if indexExistsTx(tx, tbl.name, k.oldIndex) {
				if _, err := tx.Exec(fmt.Sprintf(`ALTER TABLE %s DROP INDEX %s`, tbl.name, k.oldIndex)); err != nil {
					return fmt.Errorf("dropping %s from %s: %w", k.oldIndex, tbl.name, err)
				}
			}
		}
		if columnExists(tx, tbl.name, "label_name") {
			if _, err := tx.Exec(fmt.Sprintf(`ALTER TABLE %s DROP COLUMN label_name`, tbl.name)); err != nil {
				return fmt.Errorf("dropping label_name from %s: %w", tbl.name, err)
			}
		}
	}
	return nil
}

func Down_20261130155938(tx *sql.Tx) error {
	return nil
}
