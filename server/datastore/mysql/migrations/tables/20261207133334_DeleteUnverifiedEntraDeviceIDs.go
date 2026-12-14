package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Delete unverified Entra device IDs", Up_20261207133334, Down_20261207133334)
}

// Up_20261207133334 deletes the Entra device IDs Windows hosts reported from their certificate stores,
// now that Windows hosts prove theirs with an Entra-signed token. Hosts report a verified
// one on their next orbit config fetch.
func Up_20261207133334(tx *sql.Tx) error {
	// The statuses table has at most one row per host.
	if _, err := tx.Exec(`DELETE FROM microsoft_compliance_partner_host_statuses WHERE verified = 0`); err != nil {
		return fmt.Errorf("delete unverified host conditional access statuses: %w", err)
	}
	return nil
}

func Down_20261207133334(tx *sql.Tx) error {
	return nil
}
