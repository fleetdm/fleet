package tables

import (
	"database/sql"
)

func init() {
	MigrationClient.AddMigration("Replace activity_past streamed index with streamed and host_only index", Up_20261209195715, Down_20261209195715)
}

func Up_20261209195715(tx *sql.Tx) error {
	// The composite index is added first so the old index stays usable if the drop never runs.
	if err := addIndexesTx(tx, "activity_past",
		indexDef{"idx_activity_past_streamed_host_only", "streamed, host_only"}); err != nil {
		return err
	}

	if indexExistsTx(tx, "activity_past", "activities_streamed_idx") {
		if _, err := tx.Exec(`ALTER TABLE activity_past DROP INDEX activities_streamed_idx`); err != nil {
			return err
		}
	}

	return nil
}

func Down_20261209195715(tx *sql.Tx) error {
	return nil
}
