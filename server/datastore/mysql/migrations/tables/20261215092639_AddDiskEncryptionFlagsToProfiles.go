package tables

import (
	"database/sql"
	"fmt"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
)

func init() {
	MigrationClient.AddMigration("Add disk encryption flags to configuration profiles", Up_20261215092639, Down_20261215092639)
}

// Var so tests can lower it to exercise the batching.
var profileBatchSize20261215092639 = 1000

// Up_20261215092639 flags custom disk encryption profiles so the conflict checks don't have to parse every profile of a
// fleet. It classifies with the same functions profile uploads use, so stored flags and upload validation agree. Fleet's
// own profiles (e.g. its FileVault profile) are never flagged, and a profile that can't be parsed is left unflagged.
func Up_20261215092639(tx *sql.Tx) error {
	// One ALTER per table adds all its columns, so checking one column covers both on retry.
	if !columnExists(tx, "mdm_apple_configuration_profiles", "has_filevault_payload") {
		if _, err := tx.Exec(`
ALTER TABLE mdm_apple_configuration_profiles
	ADD COLUMN has_filevault_payload TINYINT(1) NOT NULL DEFAULT 0,
	ADD COLUMN has_fde_recovery_key_escrow_payload TINYINT(1) NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("adding apple disk encryption flags: %w", err)
		}
	}
	if !columnExists(tx, "mdm_windows_configuration_profiles", "targets_bitlocker_csp") {
		if _, err := tx.Exec(`
ALTER TABLE mdm_windows_configuration_profiles
	ADD COLUMN targets_bitlocker_csp TINYINT(1) NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("adding windows disk encryption flag: %w", err)
		}
	}

	if err := forEachCustomProfile20261215092639(tx, "mdm_apple_configuration_profiles", "profile_id", "mobileconfig",
		func(id uint64, content []byte) error {
			diskEncryption, escrow, err := mobileconfig.Mobileconfig(content).DiskEncryptionPayloads()
			if err != nil || !diskEncryption {
				return nil //nolint:nilerr // unparseable profiles stay unflagged
			}
			_, err = tx.Exec(`UPDATE mdm_apple_configuration_profiles
				SET has_filevault_payload = 1, has_fde_recovery_key_escrow_payload = ? WHERE profile_id = ?`, escrow, id)
			return err
		}); err != nil {
		return fmt.Errorf("flagging apple profiles: %w", err)
	}

	if err := forEachCustomProfile20261215092639(tx, "mdm_windows_configuration_profiles", "auto_increment", "syncml",
		func(id uint64, content []byte) error {
			if !fleet.ProfileTargetsReservedLocURI(content, syncml.FleetBitLockerTargetLocURI) {
				return nil
			}
			_, err := tx.Exec(`UPDATE mdm_windows_configuration_profiles SET targets_bitlocker_csp = 1 WHERE auto_increment = ?`, id)
			return err
		}); err != nil {
		return fmt.Errorf("flagging windows profiles: %w", err)
	}
	return nil
}

// forEachCustomProfile20261215092639 calls fn for every profile in table that Fleet doesn't own, reading
// profileBatchSize20261215092639 rows at a time because profile contents can be large.
func forEachCustomProfile20261215092639(tx *sql.Tx, table, idCol, contentCol string, fn func(id uint64, content []byte) error) error {
	reserved := mdm.FleetReservedProfileNames()
	stmt := fmt.Sprintf(`SELECT %s, name, %s FROM %s WHERE %s > ? ORDER BY %s LIMIT ?`, idCol, contentCol, table, idCol, idCol)

	type profile struct {
		id      uint64
		name    string
		content []byte
	}
	var lastID uint64
	for {
		rows, err := tx.Query(stmt, lastID, profileBatchSize20261215092639)
		if err != nil {
			return err
		}
		var batch []profile
		for rows.Next() {
			var p profile
			if err := rows.Scan(&p.id, &p.name, &p.content); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		for _, p := range batch {
			lastID = p.id
			if _, ok := reserved[p.name]; ok {
				continue
			}
			if err := fn(p.id, p.content); err != nil {
				return err
			}
		}
		if len(batch) < profileBatchSize20261215092639 {
			return nil
		}
	}
}

func Down_20261215092639(tx *sql.Tx) error {
	return nil
}
