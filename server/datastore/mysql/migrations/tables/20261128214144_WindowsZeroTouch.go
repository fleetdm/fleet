package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration(Up_20261128214144, Down_20261128214144)
}

func Up_20261128214144(tx *sql.Tx) error {
	// One row per host that fleetd enrolled during Windows setup into a fleet with zero-touch on. The host is held (no
	// profiles, scripts or installs) while status is awaiting_sign_in.
	if _, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS windows_zero_touch_hosts (
	host_id int unsigned NOT NULL,
	status varchar(20) COLLATE utf8mb4_unicode_ci NOT NULL,
	released_at datetime(6) DEFAULT NULL,
	created_at datetime(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
	updated_at datetime(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
	PRIMARY KEY (host_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`); err != nil {
		return fmt.Errorf("create windows_zero_touch_hosts: %w", err)
	}

	// Set once fleetd moves the enrollment's account binding to SYSTEM: Windows then reports LoginStatus "user" for
	// SYSTEM, which isn't a person.
	if !columnExists(tx, "mdm_windows_enrollments", "bound_to_system") {
		if _, err := tx.Exec(`ALTER TABLE mdm_windows_enrollments ADD COLUMN bound_to_system tinyint(1) NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add mdm_windows_enrollments.bound_to_system: %w", err)
		}
	}
	return nil
}

func Down_20261128214144(tx *sql.Tx) error {
	return nil
}
