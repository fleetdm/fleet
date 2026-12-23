// Package tables holds fleet table migrations.
//
// Migrations can be tested with tests following the following format:
//
//	$ cat 20220208144831_AddSoftwareReleaseArchVendorColumns_test.go
//
//	[...]
//	func TestUp_20220208144831(t *testing.T) {
//		// Apply all migrations up to 20220208144831 (name of test), not included.
//		db := applyUpToPrev(t)
//
//		// insert testing data, etc.
//
//		// The following will apply migration 20220208144831.
//		applyNext(t, db)
//
//		// insert testing data, verify migration.
//	}
package tables

import (
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/goose"
	_ "github.com/go-sql-driver/mysql"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// TODO(lucas): I'm copy pasting some of the mysql functionality methods here
// otherwise we have import cycle errors.
//
// We need to decouple the server/datastore/mysql package,
// it contains both the implementation of the fleet.Datastore and
// MySQL functionality, and MySQL test functionality.
const (
	testUsername = "root"
	testPassword = "toor"
)

var testAddress = getTestAddress()

// Test helpers for migrations added after the Fleet 5 baseline.
var _ = []any{applyUpToPrev, indexColumns}

func getTestAddress() string {
	if port := os.Getenv("FLEET_MYSQL_TEST_PORT"); port != "" {
		return "localhost:" + port
	}
	return "localhost:3307"
}

func newDBConnForTests(t *testing.T) *sqlx.DB {
	// Fleet requires a private key to run migrations; some of them encrypt with it.
	SetServerPrivateKey(testMigrationServerPrivateKey)

	db, err := sqlx.Open(
		"mysql",
		fmt.Sprintf("%s:%s@tcp(%s)/?charset=utf8mb4&parseTime=true&loc=UTC&multiStatements=true", testUsername, testPassword, testAddress),
	)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	name := strings.ReplaceAll(strings.ReplaceAll(t.Name(), "/", "_"), " ", "_")
	_, err = db.Exec(fmt.Sprintf("DROP DATABASE IF EXISTS %s; CREATE DATABASE %s; USE %s;", name, name, name))
	require.NoError(t, err)
	return db
}

func getMigrationVersion(t *testing.T) int64 {
	// Migration test functions look like this:
	//   func TestUp_20231109115838(t *testing.T)
	//
	// and multiple unit tests for the same migration version can be done by
	// following this naming pattern:
	//   func TestUp_20231109115838_scenario1(t *testing.T)
	//   func TestUp_20231109115838_scenario2(t *testing.T)
	//
	// Note that sub-tests can also be used, so:
	//   func TestUp_20231109115838(t *testing.T) {
	//     t.Run("scenario1", func(t *testing.T) {...}
	//   }
	// also works (calling applyUpToPrev in each sub-test to create a new test
	// database).
	//
	// This extracts the migration version (timestamp) from the test name.

	baseName, _, _ := strings.Cut(t.Name(), "/")
	withoutPrefix := strings.TrimPrefix(baseName, "TestUp_")
	timestampPart, _, _ := strings.Cut(withoutPrefix, "_")
	v, err := strconv.Atoi(timestampPart)
	require.NoError(t, err)
	return int64(v)
}

const testMigrationServerPrivateKey = "0123456789abcdef0123456789abcdef"

// applyUpToPrev will allocate a testing DB connection and apply
// migrations up to, not including, the migration specified in the test name.
//
// It returns the database connection to perform additional queries and migrations.
func applyUpToPrev(t *testing.T) *sqlx.DB {
	// Run migration tests up to 2 months old. Our releases are on a 3-week
	// cadence so this safely catches every migration in the release with a bit
	// of buffer in case of delayed releases.
	const maxMigrationTestAge = 60 * 24 * time.Hour

	v := getMigrationVersion(t)
	testDateTime, err := time.Parse("20060102150405", strconv.FormatInt(v, 10))
	if err == nil && time.Since(testDateTime) > maxMigrationTestAge {
		t.Skip("Skipping migration test for old migration, DB migrations are immutable so once tested for a release they don't need to be tested again.")
	}

	db := newDBConnForTests(t)
	for {
		current, err := MigrationClient.GetDBVersion(db.DB)
		require.NoError(t, err)
		next, err := MigrationClient.Migrations.Next(current)
		require.NoError(t, err)
		if next.Version == v {
			return db
		}
		applyNext(t, db)
	}
}

func execNoErrLastID(t *testing.T, db *sqlx.DB, query string, args ...any) int64 {
	res, err := db.Exec(query, args...)
	require.NoError(t, err)
	id, _ := res.LastInsertId()
	return id
}

func execNoErr(t *testing.T, db *sqlx.DB, query string, args ...any) {
	execNoErrLastID(t, db, query, args...)
}

// applyNext performs the next migration in the chain.
func applyNext(t *testing.T, db *sqlx.DB) {
	// gooseNoDir is the value to not parse local files and instead use
	// the migrations that were added manually via Add().
	const gooseNoDir = ""
	err := MigrationClient.UpByOne(db.DB, gooseNoDir)
	require.NoError(t, err)
}

func checkCollation(t *testing.T, db *sqlx.DB) {
	type collationData struct {
		CollationName    string `db:"COLLATION_NAME"`
		TableName        string `db:"TABLE_NAME"`
		ColumnName       string `db:"COLUMN_NAME"`
		CharacterSetName string `db:"CHARACTER_SET_NAME"`
	}

	stmt := `
SELECT
	TABLE_NAME, COLLATION_NAME, COLUMN_NAME, CHARACTER_SET_NAME 
FROM information_schema.columns
WHERE
	TABLE_SCHEMA = (SELECT DATABASE()) 
	AND (CHARACTER_SET_NAME != ? OR COLLATION_NAME != ?)`

	var nonStandardCollations []collationData
	err := db.Select(&nonStandardCollations, stmt, "utf8mb4", "utf8mb4_unicode_ci")
	require.NoError(t, err)

	exceptions := []collationData{
		{"utf8mb4_bin", "acme_challenges", "token", "utf8mb4"},
		{"utf8mb4_bin", "android_enterprises", "signup_token", "utf8mb4"},
		{"utf8mb4_bin", "email_changes", "token", "utf8mb4"},
		{"utf8mb4_bin", "enroll_secrets", "secret", "utf8mb4"},
		{"utf8mb4_bin", "eulas", "token", "utf8mb4"},
		{"utf8mb4_bin", "host_one_time_enroll_secrets", "secret", "utf8mb4"},
		{"utf8mb4_bin", "hosts", "node_key", "utf8mb4"},
		{"utf8mb4_bin", "hosts", "orbit_node_key", "utf8mb4"},
		{"utf8mb4_bin", "in_house_app_install_tokens", "token", "utf8mb4"},
		{"utf8mb4_bin", "mdm_apple_bootstrap_packages", "token", "utf8mb4"},
		{"utf8mb4_bin", "mdm_apple_enrollment_profiles", "previous_token", "utf8mb4"},
		{"utf8mb4_bin", "mdm_apple_enrollment_profiles", "token", "utf8mb4"},
		{"utf8mb4_bin", "sessions", "key", "utf8mb4"},
		{"utf8mb4_bin", "teams", "name_bin", "utf8mb4"},
		{"utf8mb4_bin", "google_conditional_access_device_users", "device_user_name", "utf8mb4"},
		// Session IDs come from the host and compare exactly, trailing spaces included (NO PAD).
		{"utf8mb4_0900_bin", "host_ai_sessions", "agent", "utf8mb4"},
		{"utf8mb4_0900_bin", "host_ai_sessions", "agent_session_id", "utf8mb4"},
	}

	require.ElementsMatch(t, exceptions, nonStandardCollations)
}

// indexColumns returns the columns of index on table, in key order.
func indexColumns(t *testing.T, db *sqlx.DB, table, index string) []string {
	var cols []string
	err := db.Select(&cols, `
SELECT column_name
FROM information_schema.statistics
WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?
ORDER BY seq_in_index`, table, index)
	require.NoError(t, err)
	return cols
}

// A server that is still running, or the last statement of one that was just stopped, can hold locks a migration needs.
func TestMigrationSurvivesDeadlock(t *testing.T) {
	for _, tc := range []struct {
		name           string
		serverAlsoHas  string // one more lock the server takes before the migration starts
		migrationRows  []int  // the totals the migration adds to, in order
		expectedTotals []int  // totals of rows 1 and 2 at the end
	}{
		{name: "in the migration", migrationRows: []int{1, 2}, expectedTotals: []int{11, 11}},
		{
			name:           "while recording the version",
			serverAlsoHas:  `SELECT version_id FROM migration_status_tables FOR UPDATE`,
			migrationRows:  []int{1},
			expectedTotals: []int{11, 1},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newDBConnForTests(t)
			var dbName string
			require.NoError(t, db.Get(&dbName, `SELECT DATABASE()`))
			open := func() *sqlx.DB {
				pool, err := sqlx.Open("mysql", fmt.Sprintf("%s:%s@tcp(%s)/%s", testUsername, testPassword, testAddress, dbName))
				require.NoError(t, err)
				t.Cleanup(func() { pool.Close() })
				return pool
			}
			serverDB := open()
			// One connection, so the checks after the migration run in the session the migration used.
			migrationDB := open()
			migrationDB.SetMaxOpenConns(1)

			var lockWaits []int
			client := goose.New("migration_status_tables", goose.MySqlDialect{})
			const version = 20200101000000
			client.Migrations = goose.Migrations{{
				Version: version, Title: "Add to totals", Source: "20200101000000_AddToTotals.go", Next: -1, Previous: -1,
				UpFn: func(tx *sql.Tx) error {
					var lockWait int
					if err := tx.QueryRow(`SELECT @@SESSION.innodb_lock_wait_timeout`).Scan(&lockWait); err != nil {
						return err
					}
					lockWaits = append(lockWaits, lockWait)
					for _, id := range tc.migrationRows {
						if _, err := tx.Exec(`UPDATE totals SET total = total + 10 WHERE id = ?`, id); err != nil {
							return err
						}
					}
					return nil
				},
			}}
			_, err := client.GetDBVersion(migrationDB.DB) // creates the version table
			require.NoError(t, err)
			execNoErr(t, serverDB, `CREATE TABLE totals (id INT PRIMARY KEY, total INT NOT NULL DEFAULT 0)`)
			execNoErr(t, serverDB, `INSERT INTO totals (id)
				WITH RECURSIVE ids (id) AS (SELECT 1 UNION ALL SELECT id + 1 FROM ids WHERE id < 100) SELECT id FROM ids`)

			// The server changes many rows, so MySQL ends the deadlock by rolling back the migration.
			server, err := serverDB.Beginx()
			require.NoError(t, err)
			t.Cleanup(func() { server.Rollback() }) //nolint:errcheck
			_, err = server.Exec(`UPDATE totals SET total = total + 1 WHERE id > 1`)
			require.NoError(t, err)
			if tc.serverAlsoHas != "" {
				_, err = server.Exec(tc.serverAlsoHas)
				require.NoError(t, err)
			}

			migrated := make(chan error, 1)
			go func() { migrated <- client.Up(migrationDB.DB, "") }()

			require.Eventually(t, func() bool {
				var waiting int
				err := serverDB.Get(&waiting,
					`SELECT COUNT(*) FROM performance_schema.data_locks WHERE object_schema = DATABASE() AND lock_status = 'WAITING'`)
				return err == nil && waiting > 0
			}, 30*time.Second, 50*time.Millisecond)
			// The migration holds the first row and waits for a lock of the server, so this is a deadlock.
			_, err = server.Exec(`UPDATE totals SET total = total + 1 WHERE id = 1`)
			require.NoError(t, err)
			require.NoError(t, server.Commit())

			select {
			case err := <-migrated:
				require.NoError(t, err)
			case <-time.After(time.Minute):
				t.Fatal("the migration did not finish")
			}

			var defaultLockWait int
			require.NoError(t, serverDB.Get(&defaultLockWait, `SELECT @@GLOBAL.innodb_lock_wait_timeout`))
			require.Len(t, lockWaits, 2, "the migration runs again after the deadlock")
			for _, lockWait := range lockWaits {
				require.Greater(t, lockWait, defaultLockWait)
			}
			var totals []int
			require.NoError(t, serverDB.Select(&totals, `SELECT total FROM totals WHERE id IN (1, 2) ORDER BY id`))
			require.Equal(t, tc.expectedTotals, totals, "the attempt that was rolled back leaves nothing behind")
			var applied int
			require.NoError(t, serverDB.Get(&applied,
				`SELECT COUNT(*) FROM migration_status_tables WHERE version_id = ? AND is_applied`, version))
			require.Equal(t, 1, applied)
			var sessionLockWait int
			require.NoError(t, migrationDB.Get(&sessionLockWait, `SELECT @@SESSION.innodb_lock_wait_timeout`))
			require.Equal(t, defaultLockWait, sessionLockWait, "the connection goes back to the pool with the default lock wait")
		})
	}
}
