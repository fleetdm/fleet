package tables

import (
	"database/sql"
	"fmt"
	"strings"
)

func init() {
	MigrationClient.AddMigration("Store invite and password reset tokens as SHA-256 hashes", Up_20261218172324)
}

type hashedTokenTable20261218172324 struct {
	table string
	// preserve lists the timestamp columns the backfill must not change. Databases first created on
	// MySQL 5.7 have password_reset_requests.expires_at ON UPDATE CURRENT_TIMESTAMP, so a plain UPDATE
	// would expire every pending reset link.
	preserve []string
	// addIndex is an ALTER TABLE clause. Dropping the token column also drops any index on it, whatever
	// its name, so the old index is never named.
	addIndex string
}

var hashedTokenTables20261218172324 = []hashedTokenTable20261218172324{
	{
		table:    "invites",
		preserve: []string{"created_at", "updated_at"},
		addIndex: "ADD UNIQUE KEY idx_invites_token_hash (token_hash)",
	},
	{
		table:    "password_reset_requests",
		preserve: []string{"created_at", "updated_at", "expires_at"},
		// Not unique: the cleartext column had no unique constraint, so existing rows must not be
		// able to fail the migration.
		addIndex: "ADD INDEX idx_password_reset_requests_token_hash (token_hash)",
	},
}

// Up_20261218172324 replaces each table's cleartext token with its SHA-256. ALTER TABLE commits
// implicitly, so a failed run can leave a table partly converted; every step checks the table's
// state first, so running the migration again only does what is missing. A table is done once its
// token column is gone.
func Up_20261218172324(tx *sql.Tx) error {
	steps := make([]migrationStep, 0, len(hashedTokenTables20261218172324))
	for _, t := range hashedTokenTables20261218172324 {
		steps = append(steps, func(tx *sql.Tx) error { return hashTokenColumn20261218172324(tx, t) })
	}
	return withSteps(steps, tx)
}

func hashTokenColumn20261218172324(tx *sql.Tx, t hashedTokenTable20261218172324) error {
	if !columnExists(tx, t.table, "token") {
		return nil
	}
	if !columnExists(tx, t.table, "token_hash") {
		if _, err := tx.Exec(fmt.Sprintf("ALTER TABLE `%s` ADD COLUMN token_hash BINARY(32) NULL", t.table)); err != nil {
			return fmt.Errorf("adding %s.token_hash: %w", t.table, err)
		}
	}

	// Setting a timestamp column to itself stops ON UPDATE CURRENT_TIMESTAMP from changing it.
	var keep strings.Builder
	for _, col := range t.preserve {
		fmt.Fprintf(&keep, ", %[1]s = %[1]s", col)
	}
	backfill := fmt.Sprintf("UPDATE `%s` SET token_hash = UNHEX(SHA2(token, 256))%s WHERE token_hash IS NULL",
		t.table, keep.String())
	// The second pass picks up rows an older server inserted during the first one.
	for range 2 {
		if _, err := tx.Exec(backfill); err != nil {
			return fmt.Errorf("hashing %s.token: %w", t.table, err)
		}
	}

	// Without strict sql_mode, MODIFY ... NOT NULL would turn a NULL hash into zero bytes instead of
	// failing.
	var missing int
	if err := tx.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM `%s` WHERE token_hash IS NULL", t.table)).Scan(&missing); err != nil {
		return fmt.Errorf("counting unhashed %s rows: %w", t.table, err)
	}
	if missing > 0 {
		return fmt.Errorf("%d %s rows were added while hashing tokens; run the migration again", missing, t.table)
	}

	if _, err := tx.Exec(fmt.Sprintf("ALTER TABLE `%s` MODIFY token_hash BINARY(32) NOT NULL, %s, DROP COLUMN token",
		t.table, t.addIndex)); err != nil {
		return fmt.Errorf("dropping %s.token: %w", t.table, err)
	}
	return nil
}
