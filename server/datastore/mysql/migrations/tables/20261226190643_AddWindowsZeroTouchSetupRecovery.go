package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add what Fleet records to recover a Windows zero-touch setup", Up_20261226190643)
}

func Up_20261226190643(tx *sql.Tx) error {
	// A row keeps osquery from creating the host again before fleetd enrolls, so Fleet holds the device again.
	if _, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS windows_zero_touch_deleted_hosts (
	host_uuid varchar(255) COLLATE utf8mb4_unicode_ci NOT NULL,
	deleted_at datetime(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
	PRIMARY KEY (host_uuid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`); err != nil {
		return fmt.Errorf("creating windows_zero_touch_deleted_hosts: %w", err)
	}
	// A device that enrolls again keeps its row and created_at, and updated_at moves on any write.
	if columnExists(tx, "mdm_windows_enrollments", "last_enrolled_at") {
		return nil
	}
	if _, err := tx.Exec(`ALTER TABLE mdm_windows_enrollments ADD COLUMN last_enrolled_at datetime(6) DEFAULT NULL`); err != nil {
		return fmt.Errorf("adding last_enrolled_at to mdm_windows_enrollments: %w", err)
	}
	return nil
}
