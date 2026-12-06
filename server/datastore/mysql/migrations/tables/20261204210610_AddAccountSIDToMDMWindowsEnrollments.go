package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Record which account a Windows MDM enrollment is tied to", Up_20261204210610, Down_20261204210610)
}

func Up_20261204210610(tx *sql.Tx) error {
	if columnExists(tx, "mdm_windows_enrollments", "account_sid") {
		return nil
	}

	// 184 is the longest a SID can be as a string.
	if _, err := tx.Exec(`ALTER TABLE mdm_windows_enrollments ADD COLUMN account_sid VARCHAR(184) NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("adding account_sid to mdm_windows_enrollments: %w", err)
	}
	return nil
}

func Down_20261204210610(_ *sql.Tx) error {
	return nil
}
