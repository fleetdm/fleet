package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Keep the details of deleted hosts for Microsoft conditional access", Up_20261230131019)
}

func Up_20261230131019(tx *sql.Tx) error {
	// host_details is what a report to Entra needs once the host is deleted. It is only
	// set when an iOS or iPadOS host is deleted, so existing rows have nothing to backfill.
	if columnExists(tx, "microsoft_compliance_partner_host_statuses", "host_details") {
		return nil
	}
	if _, err := tx.Exec(`ALTER TABLE microsoft_compliance_partner_host_statuses ADD COLUMN host_details JSON DEFAULT NULL`); err != nil {
		return fmt.Errorf("adding host_details to microsoft_compliance_partner_host_statuses: %w", err)
	}
	return nil
}
