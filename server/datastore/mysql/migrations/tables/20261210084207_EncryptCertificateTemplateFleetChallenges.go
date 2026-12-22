package tables

import (
	"database/sql"
	"fmt"
	"strings"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/jmoiron/sqlx"
	"github.com/jmoiron/sqlx/reflectx"
)

func init() {
	MigrationClient.AddMigration("Encrypt the challenges stored for host certificate templates", Up_20261210084207, Down_20261210084207)
}

// A var so tests can lower it to exercise the batching.
var fleetChallengeBackfillBatchSize20261210084207 = 1000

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
		ID        uint   `db:"id"`
		Challenge string `db:"fleet_challenge"`
	}
	txx := sqlx.Tx{Tx: tx, Mapper: reflectx.NewMapperFunc("db", sqlx.NameMapper)}
	var lastID uint
	for {
		// Starting after the last row keeps each batch from scanning all the rows already encrypted.
		var batch []row
		if err := txx.Select(&batch, `SELECT id, fleet_challenge FROM host_certificate_templates WHERE id > ? AND `+
			unencryptedFleetChallengesWhere20261210084207+` ORDER BY id LIMIT ?`,
			lastID, fleetChallengeBackfillBatchSize20261210084207); err != nil {
			return fmt.Errorf("selecting host certificate template challenges: %w", err)
		}
		if len(batch) == 0 {
			return nil
		}
		lastID = batch[len(batch)-1].ID

		caseArgs := make([]any, 0, len(batch)*3)
		ids := make([]any, 0, len(batch))
		for _, r := range batch {
			encrypted, err := fleetcrypto.Encrypt([]byte(r.Challenge), key)
			if err != nil {
				return fmt.Errorf("encrypting challenge for host certificate template %d: %w", r.ID, err)
			}
			caseArgs = append(caseArgs, r.ID, encrypted)
			ids = append(ids, r.ID)
		}

		// One statement per batch, because each is its own commit once an ALTER TABLE has ended the
		// transaction.
		// Setting updated_at to itself stops ON UPDATE from changing it; the row's state hasn't changed.
		//nolint:gosec // only placeholders are formatted in, no input
		stmt := `UPDATE host_certificate_templates SET
			fleet_challenge_encrypted = CASE id` + strings.Repeat(" WHEN ? THEN ?", len(batch)) + ` END,
			updated_at = updated_at
			WHERE id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",") + `)`
		if _, err := tx.Exec(stmt, append(caseArgs, ids...)...); err != nil {
			return fmt.Errorf("updating challenges for host certificate templates %d to %d: %w", batch[0].ID, lastID, err)
		}
		for range batch {
			increment()
		}
	}
}

func Down_20261210084207(tx *sql.Tx) error {
	return nil
}
