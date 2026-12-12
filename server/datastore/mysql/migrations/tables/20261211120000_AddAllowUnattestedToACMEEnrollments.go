package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add allow_unattested to ACME enrollments", Up_20261211120000, Down_20261211120000)
}

func Up_20261211120000(tx *sql.Tx) error {
	if !columnExists(tx, "acme_enrollments", "allow_unattested") {
		if _, err := tx.Exec(`
			ALTER TABLE acme_enrollments
			ADD COLUMN allow_unattested TINYINT(1) NOT NULL DEFAULT 0,
			ALGORITHM=INSTANT
		`); err != nil {
			return fmt.Errorf("adding allow_unattested to acme_enrollments table: %w", err)
		}
	}
	return nil
}

func Down_20261211120000(tx *sql.Tx) error {
	return nil
}
