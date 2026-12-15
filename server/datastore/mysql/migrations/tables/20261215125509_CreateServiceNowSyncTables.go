package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Create ServiceNow sync state tables", Up_20261215125509, Down_20261215125509)
}

func Up_20261215125509(tx *sql.Tx) error {
	if _, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS servicenow_integrations (
	id                INT UNSIGNED NOT NULL DEFAULT 1,
	api_key           BLOB NOT NULL,
	url               VARCHAR(2048) COLLATE utf8mb4_unicode_ci NOT NULL DEFAULT '',
	state             VARCHAR(32) COLLATE utf8mb4_unicode_ci NOT NULL DEFAULT 'syncing',
	error_message     TEXT COLLATE utf8mb4_unicode_ci,
	last_synced_at    DATETIME(6) NULL,
	created_at        DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
	updated_at        DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
	PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`); err != nil {
		return fmt.Errorf("create servicenow_integrations table: %w", err)
	}

	if _, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS servicenow_hosts (
	host_id               INT UNSIGNED NOT NULL,
	external_id           VARCHAR(32) COLLATE utf8mb4_unicode_ci NOT NULL DEFAULT '',
	checksum              BINARY(32) NULL,
	software_checksum     BINARY(32) NULL,
	synced_at             DATETIME(6) NULL,
	software_reported_at  DATETIME(6) NULL,
	created_at            DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
	updated_at            DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
	PRIMARY KEY (host_id),
	KEY idx_servicenow_hosts_external_id (external_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`); err != nil {
		return fmt.Errorf("create servicenow_hosts table: %w", err)
	}
	return nil
}

func Down_20261215125509(tx *sql.Tx) error {
	return nil
}
