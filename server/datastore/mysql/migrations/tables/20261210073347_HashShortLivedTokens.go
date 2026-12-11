package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Store short-lived tokens as SHA-256 hashes", Up_20261210073347, Down_20261210073347)
}

type hashedTokenTable20261210073347 struct {
	table, column, hashColumn string
	// dropIndex and addIndex are ALTER TABLE clauses that move the unique key from the column to
	// the hash column.
	dropIndex, addIndex string
}

var hashedTokenTables20261210073347 = []hashedTokenTable20261210073347{
	{
		table: "verification_tokens", column: "token", hashColumn: "token_hash",
		dropIndex: "DROP INDEX `token`",
		addIndex:  "ADD UNIQUE KEY idx_verification_tokens_token_hash (token_hash)",
	},
	{
		table: "challenges", column: "challenge", hashColumn: "challenge_hash",
		dropIndex: "DROP PRIMARY KEY",
		// Rows are now matched to a certificate template by scope rather than by challenge value.
		addIndex: "ADD PRIMARY KEY (challenge_hash), ADD INDEX idx_challenges_scope (host_uuid, profile_uuid)",
	},
	{
		table: "mdm_adue_enrollment_challenges", column: "challenge", hashColumn: "challenge_hash",
		dropIndex: "DROP INDEX idx_mdm_adue_challenge",
		addIndex:  "ADD UNIQUE KEY idx_mdm_adue_challenge_hash (challenge_hash)",
	},
	{
		table: "mdm_apple_dep_enrollment_challenges", column: "challenge", hashColumn: "challenge_hash",
		dropIndex: "DROP INDEX idx_mdm_apple_dep_enrollment_challenges_challenge",
		addIndex:  "ADD UNIQUE KEY idx_mdm_apple_dep_enrollment_challenges_challenge_hash (challenge_hash)",
	},
}

// Up_20261210073347 replaces each table's cleartext token with its SHA-256. ALTER TABLE commits
// implicitly, so a failed run can leave a table partly converted; every step checks the table's
// state first, so running the migration again only does what is missing. A table is done once its
// cleartext column is gone.
func Up_20261210073347(tx *sql.Tx) error {
	steps := make([]migrationStep, 0, len(hashedTokenTables20261210073347))
	for _, t := range hashedTokenTables20261210073347 {
		steps = append(steps, func(tx *sql.Tx) error { return hashTokenColumn20261210073347(tx, t) })
	}
	return withSteps(steps, tx)
}

func hashTokenColumn20261210073347(tx *sql.Tx, t hashedTokenTable20261210073347) error {
	if !columnExists(tx, t.table, t.column) {
		return nil
	}
	if !columnExists(tx, t.table, t.hashColumn) {
		if _, err := tx.Exec(fmt.Sprintf("ALTER TABLE `%s` ADD COLUMN %s BINARY(32) NULL", t.table, t.hashColumn)); err != nil {
			return fmt.Errorf("adding %s.%s: %w", t.table, t.hashColumn, err)
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("UPDATE `%s` SET %s = UNHEX(SHA2(%s, 256)) WHERE %s IS NULL",
		t.table, t.hashColumn, t.column, t.hashColumn)); err != nil {
		return fmt.Errorf("hashing %s.%s: %w", t.table, t.column, err)
	}
	if _, err := tx.Exec(fmt.Sprintf("ALTER TABLE `%s` MODIFY %s BINARY(32) NOT NULL, %s, %s, DROP COLUMN %s",
		t.table, t.hashColumn, t.dropIndex, t.addIndex, t.column)); err != nil {
		return fmt.Errorf("dropping %s.%s: %w", t.table, t.column, err)
	}
	return nil
}

func Down_20261210073347(tx *sql.Tx) error {
	return nil
}
