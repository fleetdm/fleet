package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add a table that holds Windows zero-touch hosts until the IdP sign-in", Up_20261205143112, Down_20261205143112)
}

func Up_20261205143112(tx *sql.Tx) error {
	// sign_in_token is set only while the host awaits its sign-in. hold_ended_at is when the hold ended, by the sign-in or because
	// zero-touch couldn't work anymore.
	if _, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS windows_zero_touch_hosts (
	host_id int unsigned NOT NULL,
	status enum('awaiting_sign_in','setting_up','completed','failed','canceled') COLLATE utf8mb4_unicode_ci NOT NULL,
	sign_in_token varchar(64) COLLATE utf8mb4_unicode_ci DEFAULT NULL,
	hold_ended_at datetime(6) DEFAULT NULL,
	created_at datetime(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
	updated_at datetime(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
	PRIMARY KEY (host_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`); err != nil {
		return fmt.Errorf("creating windows_zero_touch_hosts: %w", err)
	}
	return nil
}

func Down_20261205143112(_ *sql.Tx) error {
	return nil
}
