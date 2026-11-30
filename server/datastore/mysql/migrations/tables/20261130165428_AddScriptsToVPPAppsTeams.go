package tables

import (
	"database/sql"
	"fmt"
	"strings"
)

func init() {
	MigrationClient.AddMigration("Add scripts and a pre-install query to App Store app versions", Up_20261130165428, Down_20261130165428)
}

func Up_20261130165428(tx *sql.Tx) error {
	var clauses []string
	for _, c := range []struct{ name, ddl string }{
		{"install_script_content_id", "ADD COLUMN install_script_content_id INT UNSIGNED NULL"},
		{"uninstall_script_content_id", "ADD COLUMN uninstall_script_content_id INT UNSIGNED NULL"},
		{"post_install_script_content_id", "ADD COLUMN post_install_script_content_id INT UNSIGNED NULL"},
		{"pre_install_query", "ADD COLUMN pre_install_query TEXT COLLATE utf8mb4_unicode_ci NULL"},
	} {
		if !columnExists(tx, "vpp_apps_teams", c.name) {
			clauses = append(clauses, c.ddl)
		}
	}
	for _, fk := range []struct{ name, col string }{
		{"fk_vpp_apps_teams_install_script", "install_script_content_id"},
		{"fk_vpp_apps_teams_uninstall_script", "uninstall_script_content_id"},
		{"fk_vpp_apps_teams_post_install_script", "post_install_script_content_id"},
	} {
		if !fkExists(tx, "vpp_apps_teams", fk.name) {
			clauses = append(clauses, fmt.Sprintf(
				"ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES script_contents (id) ON DELETE RESTRICT ON UPDATE CASCADE", fk.name, fk.col))
		}
	}
	if len(clauses) == 0 {
		return nil
	}

	// One statement, since each FK add copies the table.
	if _, err := tx.Exec("ALTER TABLE vpp_apps_teams " + strings.Join(clauses, ", ")); err != nil {
		return fmt.Errorf("add scripts to vpp_apps_teams: %w", err)
	}
	return nil
}

func Down_20261130165428(tx *sql.Tx) error {
	return nil
}
