package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add the host web clip secrets table", Up_20270102142834)
}

func Up_20270102142834(tx *sql.Tx) error {
	// The secret in the link of an iOS or iPadOS host's Self-service web clip, created when the web clip's
	// profile is delivered.
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS host_web_clip_secrets (
			host_uuid        VARCHAR(255) COLLATE utf8mb4_unicode_ci NOT NULL,
			secret_encrypted VARBINARY(255) NOT NULL,
			created_at       DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
			PRIMARY KEY (host_uuid)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
	`); err != nil {
		return fmt.Errorf("create host_web_clip_secrets: %w", err)
	}
	return nil
}
