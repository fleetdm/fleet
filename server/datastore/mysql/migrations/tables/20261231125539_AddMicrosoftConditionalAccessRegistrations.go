package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add the Microsoft conditional access registrations table", Up_20261231125539)
}

func Up_20261231125539(tx *sql.Tx) error {
	// One row per iOS or iPadOS host, holding its web clip's secret, its one-time sign-in token
	// and the retry counters. These can't live in microsoft_compliance_partner_host_statuses,
	// which requires a device ID. The secret is created when the web clip's profile is delivered,
	// which can be before Entra is connected, so the row may not have a tenant yet.
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS microsoft_conditional_access_registrations (
			host_uuid                     VARCHAR(255) COLLATE utf8mb4_unicode_ci NOT NULL,
			tenant_id                     VARCHAR(64) COLLATE utf8mb4_unicode_ci NULL,
			registration_token_hash       BINARY(32) NULL,
			registration_token_expires_at DATETIME(6) NULL,
			registration_attempts         INT UNSIGNED NOT NULL DEFAULT 0,
			first_registration_attempt_at DATETIME(6) NULL,
			web_clip_secret_hash          BINARY(32) NULL,
			web_clip_secret_encrypted     VARBINARY(255) NULL,
			created_at                    DATETIME(6) DEFAULT CURRENT_TIMESTAMP(6),
			updated_at                    DATETIME(6) DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
			PRIMARY KEY (host_uuid),
			UNIQUE KEY idx_microsoft_ca_registrations_token_hash (registration_token_hash)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
	`); err != nil {
		return fmt.Errorf("create microsoft_conditional_access_registrations: %w", err)
	}
	return nil
}
