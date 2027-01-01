package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add the web clip secret to Microsoft conditional access registrations", Up_20270101022420)
}

func Up_20270101022420(tx *sql.Tx) error {
	if columnExists(tx, "microsoft_conditional_access_registrations", "web_clip_secret_hash") {
		return nil
	}
	// The secret is created when the web clip's profile is delivered, which can be before Entra
	// is connected, so the row may not have a tenant yet.
	if _, err := tx.Exec(`
		ALTER TABLE microsoft_conditional_access_registrations
			MODIFY COLUMN tenant_id VARCHAR(64) COLLATE utf8mb4_unicode_ci NULL,
			ADD COLUMN web_clip_secret_hash BINARY(32) NULL,
			ADD COLUMN web_clip_secret_encrypted VARBINARY(255) NULL
	`); err != nil {
		return fmt.Errorf("add web clip secret to microsoft_conditional_access_registrations: %w", err)
	}
	return nil
}
