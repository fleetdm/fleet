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
	-- Always 1: Fleet connects to one ServiceNow instance, so the table has one row.
	id                INT UNSIGNED NOT NULL DEFAULT 1,
	api_key           BLOB NOT NULL,
	url               VARCHAR(2048) COLLATE utf8mb4_unicode_ci NOT NULL DEFAULT '',
	-- 'syncing' or 'failing', so a run of failed syncs is recorded as one activity
	-- and not one per sync.
	state             VARCHAR(32) COLLATE utf8mb4_unicode_ci NOT NULL DEFAULT 'syncing',
	-- ServiceNow's error from the last failed sync.
	error_message     TEXT COLLATE utf8mb4_unicode_ci,
	-- When the last successful sync finished.
	last_synced_at    DATETIME(6) NULL,
	created_at        DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
	updated_at        DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
	PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`); err != nil {
		return fmt.Errorf("create servicenow_integrations table: %w", err)
	}

	if _, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS servicenow_hosts (
	-- hosts.id. No foreign key: the row is removed when the host is deleted.
	host_id               INT UNSIGNED NOT NULL,
	-- The sys_id of the host's computer record in ServiceNow. The host's software
	-- records are linked to it.
	external_id           VARCHAR(32) COLLATE utf8mb4_unicode_ci NOT NULL DEFAULT '',
	-- SHA-256 of the host data last sent, so a host that hasn't changed isn't sent again.
	checksum              BINARY(32) NULL,
	-- SHA-256 of the software list last sent, so software that hasn't changed isn't
	-- sent again.
	software_checksum     BINARY(32) NULL,
	-- When the computer record was last sent.
	synced_at             DATETIME(6) NULL,
	-- The time of the host's software report that the sync last looked at, so its
	-- software is only compared again after the host reports.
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
