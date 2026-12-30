package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Record the MDM hardware ID of each Windows MDM host", Up_20261223201218)
}

// Up_20261223201218 records on each Windows MDM owner the hardware ID of the enrollment linked to its UUID. It is left blank for a
// UUID with enrollments from more than one hardware ID, since none of them is known to be the host's device.
func Up_20261223201218(tx *sql.Tx) error {
	if !columnExists(tx, "host_mdm_uuid_owners", "mdm_hardware_id") {
		// Same type and collation as mdm_windows_enrollments.mdm_hardware_id, which it is compared to.
		if _, err := tx.Exec(`ALTER TABLE host_mdm_uuid_owners
			ADD COLUMN mdm_hardware_id VARCHAR(255) COLLATE utf8mb4_unicode_ci NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("adding mdm_hardware_id to host_mdm_uuid_owners: %w", err)
		}
	}
	// Driven from the enrollments, as the owners' own backfill is. Only blank values are set, so a retry doesn't redo them.
	res, err := tx.Exec(`
		UPDATE host_mdm_uuid_owners hmuo
		JOIN (
			SELECT host_uuid, MIN(mdm_hardware_id) AS mdm_hardware_id
			FROM mdm_windows_enrollments
			WHERE host_uuid <> ''
			GROUP BY host_uuid
			HAVING COUNT(*) = 1
		) e ON e.host_uuid = hmuo.host_uuid
		SET hmuo.mdm_hardware_id = e.mdm_hardware_id
		WHERE hmuo.mdm_platform = 'windows' AND hmuo.mdm_hardware_id = ''`)
	if err != nil {
		return fmt.Errorf("backfilling mdm_hardware_id in host_mdm_uuid_owners: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		logger.Info.Printf("Recorded the MDM hardware ID of %d Windows MDM hosts.\n", n)
	}
	return nil
}
