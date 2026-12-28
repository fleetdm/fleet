package tables

import (
	"database/sql"
	"fmt"
	"time"
)

func init() {
	MigrationClient.AddMigration("Add SCIM user custom attributes table and fleet variable", Up_20261228080145)
}

func Up_20261228080145(tx *sql.Tx) error {
	// schema_urn is empty for attributes of the core User schema.
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS scim_user_custom_attributes (
		scim_user_id INT UNSIGNED NOT NULL,
		schema_urn VARCHAR(255) COLLATE utf8mb4_unicode_ci NOT NULL DEFAULT '',
		name VARCHAR(255) COLLATE utf8mb4_unicode_ci NOT NULL,
		value VARCHAR(255) COLLATE utf8mb4_unicode_ci NOT NULL,
		created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
		updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
		PRIMARY KEY (scim_user_id, name),
		KEY idx_scim_user_custom_attributes_name_value (name, value),
		CONSTRAINT fk_scim_user_custom_attributes_scim_user_id FOREIGN KEY (scim_user_id) REFERENCES scim_users (id) ON DELETE CASCADE
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`); err != nil {
		return fmt.Errorf("creating scim_user_custom_attributes table: %w", err)
	}

	// A fixed created_at keeps schema.sql stable across dumps.
	if _, err := tx.Exec(`INSERT IGNORE INTO fleet_variables (name, is_prefix, created_at)
		VALUES ('FLEET_VAR_HOST_END_USER_IDP_CUSTOM_', 1, ?)`, time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)); err != nil {
		return fmt.Errorf("inserting fleet variable HOST_END_USER_IDP_CUSTOM_: %w", err)
	}
	return nil
}
