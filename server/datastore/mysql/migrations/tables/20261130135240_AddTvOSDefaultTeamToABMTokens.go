package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add the tvOS default fleet to Apple Business tokens", Up_20261130135240, Down_20261130135240)
}

// Apple TVs synced from Apple Business get their own default team, mirroring the existing
// macOS/iOS/iPadOS columns. NULL means "Unassigned", which is the default: before
// this column existed Apple TVs fell through to the macOS default team.
func Up_20261130135240(tx *sql.Tx) error {
	if columnExists(tx, "abm_tokens", "tvos_default_team_id") {
		return nil
	}

	_, err := tx.Exec(`ALTER TABLE abm_tokens
		ADD COLUMN tvos_default_team_id INT UNSIGNED NULL,
		ADD CONSTRAINT fk_abm_tokens_tvos_default_team_id
			FOREIGN KEY (tvos_default_team_id) REFERENCES teams(id) ON DELETE SET NULL`)
	if err != nil {
		return fmt.Errorf("adding tvos_default_team_id to abm_tokens: %w", err)
	}

	return nil
}

func Down_20261130135240(_ *sql.Tx) error {
	return nil
}
