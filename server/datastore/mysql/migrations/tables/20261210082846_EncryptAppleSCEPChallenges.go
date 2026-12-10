package tables

import (
	"database/sql"
	"fmt"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
)

func init() {
	MigrationClient.AddMigration("Store Apple SCEP challenges as a SHA-256 hash and an encrypted copy", Up_20261210082846, Down_20261210082846)
}

const scepChallengeBackfillBatchSize20261210082846 = 1000

// Up_20261210082846 replaces mdm_apple_scep_challenges' cleartext challenges with lookup hashes, and
// keeps each challenge encrypted with the server private key so an unconsumed one can be handed out
// again. ALTER TABLE commits implicitly, so every step checks the table's state first and a rerun
// only does what is missing. The table is done once the challenge column is gone.
func Up_20261210082846(tx *sql.Tx) error {
	if !columnExists(tx, "mdm_apple_scep_challenges", "challenge") {
		return nil
	}
	key, err := migrationServerPrivateKey()
	if err != nil {
		return err
	}
	return withSteps([]migrationStep{
		addSCEPChallengeHashColumns20261210082846,
		incrementalMigrationStep(countUnhashedSCEPChallenges20261210082846, func(tx *sql.Tx, increment incrementCountFn) error {
			return backfillSCEPChallenges20261210082846(tx, key, increment)
		}),
		basicMigrationStep(`ALTER TABLE mdm_apple_scep_challenges
			MODIFY challenge_hash BINARY(32) NOT NULL,
			MODIFY challenge_encrypted VARBINARY(128) NOT NULL,
			DROP INDEX idx_mdm_apple_scep_challenges_challenge,
			ADD UNIQUE KEY idx_mdm_apple_scep_challenges_challenge_hash (challenge_hash),
			DROP COLUMN challenge`, "dropping cleartext Apple SCEP challenges"),
	}, tx)
}

func addSCEPChallengeHashColumns20261210082846(tx *sql.Tx) error {
	for _, col := range []struct{ name, def string }{
		{"challenge_hash", "BINARY(32) NULL"},
		{"challenge_encrypted", "VARBINARY(128) NULL"},
	} {
		if columnExists(tx, "mdm_apple_scep_challenges", col.name) {
			continue
		}
		if _, err := tx.Exec(fmt.Sprintf(`ALTER TABLE mdm_apple_scep_challenges ADD COLUMN %s %s`, col.name, col.def)); err != nil {
			return fmt.Errorf("adding mdm_apple_scep_challenges.%s: %w", col.name, err)
		}
	}
	return nil
}

func countUnhashedSCEPChallenges20261210082846(tx *sql.Tx) (uint64, error) {
	var count uint64
	if err := tx.QueryRow(`SELECT COUNT(*) FROM mdm_apple_scep_challenges WHERE challenge_hash IS NULL`).Scan(&count); err != nil {
		return 0, fmt.Errorf("counting unhashed Apple SCEP challenges: %w", err)
	}
	return count, nil
}

func backfillSCEPChallenges20261210082846(tx *sql.Tx, key string, increment incrementCountFn) error {
	type row struct {
		id        uint64
		challenge string
	}
	for {
		// Read the whole batch before updating: the transaction can't run statements while rows are open.
		rows, err := tx.Query(`SELECT id, challenge FROM mdm_apple_scep_challenges
			WHERE challenge_hash IS NULL ORDER BY id LIMIT ?`, scepChallengeBackfillBatchSize20261210082846)
		if err != nil {
			return fmt.Errorf("selecting Apple SCEP challenges: %w", err)
		}
		var batch []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.challenge); err != nil {
				rows.Close()
				return fmt.Errorf("scanning Apple SCEP challenge: %w", err)
			}
			batch = append(batch, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("reading Apple SCEP challenges: %w", err)
		}
		if len(batch) == 0 {
			return nil
		}

		for _, r := range batch {
			encrypted, err := fleetcrypto.Encrypt([]byte(r.challenge), key)
			if err != nil {
				return fmt.Errorf("encrypting Apple SCEP challenge %d: %w", r.id, err)
			}
			if _, err := tx.Exec(`UPDATE mdm_apple_scep_challenges SET challenge_hash = ?, challenge_encrypted = ? WHERE id = ?`,
				fleetcrypto.HashToken(r.challenge), encrypted, r.id); err != nil {
				return fmt.Errorf("updating Apple SCEP challenge %d: %w", r.id, err)
			}
			increment()
		}
	}
}

func Down_20261210082846(tx *sql.Tx) error {
	return nil
}
