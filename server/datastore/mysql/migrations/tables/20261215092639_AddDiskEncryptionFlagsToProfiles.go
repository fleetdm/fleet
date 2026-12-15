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

	if err := forEachCustomProfile20261215092639(tx,
		`SELECT profile_id, name, mobileconfig FROM mdm_apple_configuration_profiles WHERE profile_id > ? ORDER BY profile_id LIMIT ?`,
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

	if err := forEachCustomProfile20261215092639(tx,
		`SELECT auto_increment, name, syncml FROM mdm_windows_configuration_profiles WHERE auto_increment > ? ORDER BY auto_increment LIMIT ?`,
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

type profile20261215092639 struct {
	id      uint64
	name    string
	content []byte
}

// forEachCustomProfile20261215092639 calls fn for every profile Fleet doesn't own. selectStmt returns (id, name, content)
// for ids after its first argument, at most its second argument rows, ordered by id. It reads
// profileBatchSize20261215092639 rows at a time because profile contents can be large.
func forEachCustomProfile20261215092639(tx *sql.Tx, selectStmt string, fn func(id uint64, content []byte) error) error {
	reserved := mdm.FleetReservedProfileNames()
	var lastID uint64
	for {
		batch, err := selectProfiles20261215092639(tx, selectStmt, lastID)
		if err != nil {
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

func selectProfiles20261215092639(tx *sql.Tx, selectStmt string, afterID uint64) ([]profile20261215092639, error) {
	rows, err := tx.Query(selectStmt, afterID, profileBatchSize20261215092639)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var batch []profile20261215092639
	for rows.Next() {
		var p profile20261215092639
		if err := rows.Scan(&p.id, &p.name, &p.content); err != nil {
			return nil, err
		}
		batch = append(batch, p)
	}
	return batch, rows.Err()
}

func Down_20261215092639(tx *sql.Tx) error {
	return nil
}
