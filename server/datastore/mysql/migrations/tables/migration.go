package tables

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/VividCortex/mysqlerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/goose"
	"github.com/go-sql-driver/mysql"
	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"
)

var MigrationClient = newMigrationClient()

func newMigrationClient() *goose.Client {
	c := goose.New("migration_status_tables", goose.MySqlDialect{})
	// NOTE FOR MIGRATION AUTHORS: because of out-of-order application (below),
	// a migration cannot assume that later-numbered migrations haven't run yet
	// — e.g. one shipped in a patch release runs after newer migrations on
	// databases already upgraded past it. Migrations must be order-independent
	// of concurrently in-flight migrations, and the guard helpers in this file
	// (columnExists, indexExistsTx, ...) protect against reordering as well as
	// retries.
	// Migrations newer than the ones shipped in fleet v4.94.0 may be applied
	// out of order, so a migration shipped in a patch release with a timestamp
	// older than already-applied migrations is picked up on the next
	// `fleet prepare db` instead of requiring renumbering. The floor is the
	// first migration after the v4.94.0 RC was cut: migrations at or below the
	// RC's newest (20261014074522) predate the order-independence rule and had
	// their relative order guaranteed by releases, so gaps there are
	// historical and are left alone. Bump this to the first post-RC migration
	// when a release introduces a new ordering guarantee worth anchoring to.
	c.MinOutOfOrderVersion = 20261014132040
	return c
}

// can override in tests
var (
	outputTo         io.Writer = os.Stderr
	progressInterval           = time.Second * 5
)

type migrationStep func(tx *sql.Tx) error

func basicMigrationStep(statement string, errorMessage string) migrationStep {
	return func(tx *sql.Tx) error {
		_, err := tx.Exec(statement)
		return errors.Wrap(err, errorMessage)
	}
}

func basicMigrationStepWithArgs(statement string, args []any, errorMessage string) migrationStep {
	return func(tx *sql.Tx) error {
		_, err := tx.Exec(statement, args...)
		return errors.Wrap(err, errorMessage)
	}
}

type (
	getTotalCountFn       func(tx *sql.Tx) (uint64, error)
	incrementCountFn      func()
	executeWithProgressFn func(tx *sql.Tx, increment incrementCountFn) error
)

func incrementalMigrationStep(count getTotalCountFn, execute executeWithProgressFn) migrationStep {
	return func(tx *sql.Tx) error {
		total, err := count(tx)
		if err != nil {
			return err
		}
		if total == 0 { // skip no-ops to avoid divide by zero
			return nil
		}

		atomicCurrent := atomic.Uint64{}

		// Every five seconds, echo the % progress of the executor
		// Since we output once the migration step is complete, we need an extra channel to indicate when both the step
		// and the "step complete" output are com0plete
		stepComplete := make(chan struct{})
		outputComplete := make(chan struct{})
		go func() {
			ticker := time.NewTicker(progressInterval)
			defer ticker.Stop()
			defer close(outputComplete)
			for {
				select {
				case <-stepComplete:
					_, _ = fmt.Fprint(outputTo, "    100% complete\n")
					return
				case <-ticker.C:
					current := atomicCurrent.Load()
					if current == total {
						_, _ = fmt.Fprint(outputTo, "    Almost done...\n")
					} else {
						_, _ = fmt.Fprintf(outputTo, "    %d%% complete\n", (100*current)/total)
					}
				}
			}
		}()

		err = execute(tx, func() {
			atomicCurrent.Add(1)
		})
		close(stepComplete)
		<-outputComplete // Wait for the goroutine to complete
		return err
	}
}

func withSteps(steps []migrationStep, tx *sql.Tx) error {
	stepCount := len(steps)
	for i, step := range steps {
		if stepCount > 1 {
			_, _ = fmt.Fprintf(outputTo, "  Step %d of %d\n", i+1, stepCount)
		}
		if err := step(tx); err != nil {
			return err
		}
	}
	return nil
}

func fkExists(tx *sql.Tx, table, name string) bool {
	var count int
	err := tx.QueryRow(`
SELECT COUNT(1)
FROM information_schema.REFERENTIAL_CONSTRAINTS
WHERE CONSTRAINT_SCHEMA = DATABASE()
AND TABLE_NAME = ?
AND CONSTRAINT_NAME = ?
	`, table, name).Scan(&count)
	if err != nil {
		return false
	}

	return count > 0
}

func constraintExists(tx *sql.Tx, table, name string) bool {
	var count int
	err := tx.QueryRow(`
SELECT COUNT(1)
FROM information_schema.TABLE_CONSTRAINTS
WHERE CONSTRAINT_SCHEMA = DATABASE()
AND TABLE_NAME = ?
AND CONSTRAINT_NAME = ?
	`, table, name).Scan(&count)
	if err != nil {
		return false
	}

	return count > 0
}

func columnExists(tx *sql.Tx, table, column string) bool {
	return columnsExists(tx, table, column)
}

func columnsExists(tx *sql.Tx, table string, columns ...string) bool {
	if len(columns) == 0 {
		return false
	}
	inColumns := strings.TrimRight(strings.Repeat("?,", len(columns)), ",")
	args := make([]interface{}, 0, len(columns)+1)
	args = append(args, table)
	for _, column := range columns {
		args = append(args, column)
	}

	var count int
	err := tx.QueryRow(
		fmt.Sprintf(`
SELECT
    count(*)
FROM
    information_schema.columns
WHERE
    TABLE_SCHEMA = DATABASE()
    AND TABLE_NAME = ?
    AND COLUMN_NAME IN (%s)
`, inColumns), args...,
	).Scan(&count)
	if err != nil {
		return false
	}

	return count == len(columns)
}

func tableExists(tx *sql.Tx, table string) bool {
	var count int
	err := tx.QueryRow(
		`
SELECT
    count(*)
FROM
    information_schema.columns
WHERE
    TABLE_SCHEMA = DATABASE()
    AND TABLE_NAME = ?
`,
		table,
	).Scan(&count)
	if err != nil {
		return false
	}

	return count > 0
}

func indexExists(tx *sqlx.DB, table, index string) bool {
	var count int
	err := tx.QueryRow(`
SELECT COUNT(1)
FROM INFORMATION_SCHEMA.STATISTICS
WHERE table_schema = DATABASE()
AND table_name = ?
AND index_name = ?
`, table, index).Scan(&count)
	if err != nil {
		return false
	}

	return count > 0
}

func indexExistsTx(tx *sql.Tx, table, index string) bool {
	var count int
	err := tx.QueryRow(`
SELECT COUNT(1)
FROM INFORMATION_SCHEMA.STATISTICS
WHERE table_schema = DATABASE()
AND table_name = ?
AND index_name = ?
`, table, index).Scan(&count)
	if err != nil {
		return false
	}

	return count > 0
}

type indexDef struct {
	name    string
	columns string
}

// addIndexesTx adds the given indexes to table in one online ALTER, skipping any
// that already exist so a failed migration can be rerun.
func addIndexesTx(tx *sql.Tx, table string, indexes ...indexDef) error {
	var clauses []string
	for _, idx := range indexes {
		if indexExistsTx(tx, table, idx.name) {
			continue
		}
		clauses = append(clauses, fmt.Sprintf("ADD INDEX %s (%s)", idx.name, idx.columns))
	}
	if len(clauses) == 0 {
		return nil
	}
	stmt := fmt.Sprintf("ALTER TABLE %s %s, ALGORITHM=INPLACE, LOCK=NONE", table, strings.Join(clauses, ", "))
	if err := execOnlineDDL(tx, stmt); err != nil {
		return fmt.Errorf("failed to add indexes to %s: %w", table, err)
	}
	return nil
}

// updateAppConfigJSON updates the `json_value` stored in the `app_config_json` after applying the
// supplied callback to the current config object.
// execOnlineDDL preserves nonblocking DDL on MySQL. Percona XtraDB Cluster
// requires a shared lock for in-place ALTER TABLE to avoid a Galera deadlock.
func execOnlineDDL(tx *sql.Tx, statement string) error {
	_, err := tx.Exec(statement)
	var mysqlErr *mysql.MySQLError
	if !errors.As(err, &mysqlErr) || mysqlErr.Number != mysqlerr.ER_ALTER_OPERATION_NOT_SUPPORTED ||
		!strings.HasPrefix(mysqlErr.Message, "LOCK=NONE is not supported") {
		return err
	}

	var versionComment string
	if versionErr := tx.QueryRow("SELECT @@version_comment").Scan(&versionComment); versionErr != nil ||
		!strings.HasPrefix(versionComment, "Percona XtraDB Cluster") {
		return err
	}

	_, err = tx.Exec(strings.Replace(statement, "LOCK=NONE", "LOCK=SHARED", 1))
	return err
}

func updateAppConfigJSON(tx *sql.Tx, fn func(config *fleet.AppConfig) error) error {
	var raw []byte
	row := tx.QueryRow(`SELECT json_value FROM app_config_json LIMIT 1`)
	if err := row.Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return errors.Wrap(err, "select app_config_json")
	}

	var config fleet.AppConfig
	if err := json.Unmarshal(raw, &config); err != nil {
		return errors.Wrap(err, "unmarshal app_config_json")
	}

	if err := fn(&config); err != nil {
		return errors.Wrap(err, "callback app_config_json")
	}

	b, err := json.Marshal(config)
	if err != nil {
		return errors.Wrap(err, "marshal updated app_config_json")
	}

	const updateStmt = `UPDATE app_config_json SET json_value = ? WHERE id = 1`
	if _, err := tx.Exec(updateStmt, b); err != nil {
		return errors.Wrap(err, "update app_config_json")
	}

	return nil
}
