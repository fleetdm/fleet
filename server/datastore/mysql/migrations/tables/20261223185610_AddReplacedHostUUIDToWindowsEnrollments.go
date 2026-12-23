package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add replaced host UUID to Windows MDM enrollments", Up_20261223185610)
}

func Up_20261223185610(tx *sql.Tx) error {
	if columnExists(tx, "mdm_windows_enrollments", "replaced_host_uuid") {
		return nil
	}

	// Same type and collation as host_uuid, which it is compared to.
	if _, err := tx.Exec(`ALTER TABLE mdm_windows_enrollments
		ADD COLUMN replaced_host_uuid VARCHAR(255) COLLATE utf8mb4_unicode_ci NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("adding replaced_host_uuid to mdm_windows_enrollments: %w", err)
	}
	return nil
}
