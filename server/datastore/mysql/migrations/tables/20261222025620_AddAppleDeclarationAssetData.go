package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Store reference data for Apple declaration assets", Up_20261222025620)
}

func Up_20261222025620(tx *sql.Tx) error {
	if !columnExists(tx, "mdm_apple_declaration_assets", "data") {
		if _, err := tx.Exec("ALTER TABLE mdm_apple_declaration_assets ADD COLUMN data MEDIUMBLOB NULL AFTER raw_json"); err != nil {
			return fmt.Errorf("adding Apple asset data: %w", err)
		}
	}

	// Appending zero bytes for existing assets preserves their ServerToken.
	_, err := tx.Exec(`ALTER TABLE mdm_apple_declaration_assets
		MODIFY COLUMN token BINARY(16) GENERATED ALWAYS AS (
			UNHEX(MD5(CONCAT(raw_json, IFNULL(secrets_updated_at, _utf8mb4''), IFNULL(data, _binary''))))
		) STORED`)
	return err
}
