package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add the Microsoft conditional access registrations table", Up_20261224025638)
}

func Up_20261224025638(tx *sql.Tx) error {
	// One row per iOS or iPadOS host that started a Microsoft sign-in from the web clip,
	// holding its one-time token and the retry counters. The token can't live in
	// microsoft_compliance_partner_host_statuses, which requires a device ID.
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS microsoft_conditional_access_registrations (
			host_uuid                     VARCHAR(255) COLLATE utf8mb4_unicode_ci NOT NULL,
			tenant_id                     VARCHAR(64) COLLATE utf8mb4_unicode_ci NOT NULL,
			registration_token_hash       BINARY(32) NULL,
			registration_token_expires_at DATETIME(6) NULL,
			registration_attempts         INT UNSIGNED NOT NULL DEFAULT 0,
			first_registration_attempt_at DATETIME(6) NULL,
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
