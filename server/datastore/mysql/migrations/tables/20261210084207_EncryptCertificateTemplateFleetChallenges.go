package tables

import (
	"database/sql"
	"fmt"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
)

func init() {
	MigrationClient.AddMigration("Encrypt the challenges stored for host certificate templates", Up_20261210084207, Down_20261210084207)
}

const fleetChallengeBackfillBatchSize20261210084207 = 1000

// Up_20261210084207 replaces host_certificate_templates.fleet_challenge with a copy encrypted with the
// server private key. Empty challenges meant "none" and become NULL. ALTER TABLE commits implicitly,
// so every step checks the table's state first and a rerun only does what is missing. The table is
// done once the fleet_challenge column is gone.
func Up_20261210084207(tx *sql.Tx) error {
	if !columnExists(tx, "host_certificate_templates", "fleet_challenge") {
		return nil
	}
	key, err := migrationServerPrivateKey()
	if err != nil {
		return err
	}
	return withSteps([]migrationStep{
		func(tx *sql.Tx) error {
			if columnExists(tx, "host_certificate_templates", "fleet_challenge_encrypted") {
				return nil
			}
			_, err := tx.Exec(`ALTER TABLE host_certificate_templates ADD COLUMN fleet_challenge_encrypted VARBINARY(128) NULL`)
			return err
		},
		incrementalMigrationStep(countUnencryptedFleetChallenges20261210084207, func(tx *sql.Tx, increment incrementCountFn) error {
			return backfillFleetChallenges20261210084207(tx, key, increment)
		}),
		basicMigrationStep(`ALTER TABLE host_certificate_templates DROP COLUMN fleet_challenge`,
			"dropping cleartext host certificate template challenges"),
	}, tx)
}

const unencryptedFleetChallengesWhere20261210084207 = `fleet_challenge IS NOT NULL AND fleet_challenge <> '' AND fleet_challenge_encrypted IS NULL`

func countUnencryptedFleetChallenges20261210084207(tx *sql.Tx) (uint64, error) {
	var count uint64
	if err := tx.QueryRow(`SELECT COUNT(*) FROM host_certificate_templates WHERE ` + unencryptedFleetChallengesWhere20261210084207).Scan(&count); err != nil {
		return 0, fmt.Errorf("counting unencrypted host certificate template challenges: %w", err)
	}
	return count, nil
}

func backfillFleetChallenges20261210084207(tx *sql.Tx, key string, increment incrementCountFn) error {
	type row struct {
		id        uint
		challenge string
	}
	for {
		// Read the whole batch before updating: the transaction can't run statements while rows are open.
		rows, err := tx.Query(`SELECT id, fleet_challenge FROM host_certificate_templates WHERE `+
			unencryptedFleetChallengesWhere20261210084207+` ORDER BY id LIMIT ?`, fleetChallengeBackfillBatchSize20261210084207)
		if err != nil {
			return fmt.Errorf("selecting host certificate template challenges: %w", err)
		}
		var batch []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.challenge); err != nil {
				rows.Close()
				return fmt.Errorf("scanning host certificate template challenge: %w", err)
			}
			batch = append(batch, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("reading host certificate template challenges: %w", err)
		}
		if len(batch) == 0 {
			return nil
		}

		for _, r := range batch {
			encrypted, err := fleetcrypto.Encrypt([]byte(r.challenge), key)
			if err != nil {
				return fmt.Errorf("encrypting challenge for host certificate template %d: %w", r.id, err)
			}
			// Setting updated_at to itself stops ON UPDATE from changing it; the row's state hasn't changed.
			if _, err := tx.Exec(`UPDATE host_certificate_templates SET fleet_challenge_encrypted = ?, updated_at = updated_at WHERE id = ?`,
				encrypted, r.id); err != nil {
				return fmt.Errorf("updating challenge for host certificate template %d: %w", r.id, err)
			}
			increment()
		}
	}
}

func Down_20261210084207(tx *sql.Tx) error {
	return nil
}
