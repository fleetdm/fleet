package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add a table of Windows zero-touch hosts deleted during setup", Up_20261226190643, Down_20261226190643)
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
	return nil
}

func Down_20261226190643(_ *sql.Tx) error {
	return nil
}
