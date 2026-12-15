package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add App Store app version to software install queue and results", Up_20261130231114, Down_20261130231114)
}

func Up_20261130231114(tx *sql.Tx) error {
	// No FK: ON DELETE SET NULL would orphan a queued row, and every version delete cancels these rows itself.
	// Column and index are separate ALTERs so the column add stays INSTANT.
	for _, table := range []string{"software_install_upcoming_activities", "host_software_installs"} {
		if columnExists(tx, table, "vpp_app_team_id") {
			continue
		}
		if _, err := tx.Exec(`ALTER TABLE ` + table + ` ADD COLUMN vpp_app_team_id INT UNSIGNED NULL, ALGORITHM=INSTANT`); err != nil {
			return fmt.Errorf("add %s.vpp_app_team_id: %w", table, err)
		}
	}
	if err := addIndexesTx(tx, "software_install_upcoming_activities",
		indexDef{name: "idx_siua_vpp_app_team_id", columns: "vpp_app_team_id"}); err != nil {
		return err
	}
	return addIndexesTx(tx, "host_software_installs",
		indexDef{name: "idx_host_software_installs_vpp_app_team_host", columns: "vpp_app_team_id, host_id"})
}

func Down_20261130231114(tx *sql.Tx) error {
	return nil
}
