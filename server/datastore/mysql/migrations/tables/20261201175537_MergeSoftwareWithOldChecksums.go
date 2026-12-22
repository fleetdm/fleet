package tables

import (
	"bytes"
	"crypto/md5" //nolint:gosec // software checksums are a lookup key, not a security control
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/VividCortex/mysqlerr"
	"github.com/go-sql-driver/mysql"
)

func init() {
	MigrationClient.AddMigration("Merge duplicate software that kept an old checksum", Up_20261201175537)
}

// Vars so tests can lower them to exercise the batching.
var (
	oldChecksumScanBatchSize20261201175537   = 10000
	oldChecksumLookupBatchSize20261201175537 = 1000
	oldChecksumMergeBatchSize20261201175537  = 1000
	oldChecksumUpdateBatchSize20261201175537 = 1000
)

const (
	// A vulnerabilities run of a server that is still running locks software_cve for minutes at a time.
	lockWait20261201175537        = time.Hour
	deadlockMessage20261201175537 = "Deadlock with another connection, starting over"
)

// Up_20261201175537 repairs the software rows that still have the checksum of releases that
// hashed the name first. Hosts report the same software with the current checksum, so those rows
// are never matched again: a second row is inserted and the hosts are split between the two.
//
// A row is only repaired when its stored checksum is exactly the old one for its stored columns.
// Comparing with the current checksum instead would also catch rows renamed after ingestion, whose
// checksum rightly stays that of the name hosts report.
func Up_20261201175537(tx *sql.Tx) error {
	// MySQL only waits 50 seconds for a lock by default.
	if _, err := tx.Exec("SET SESSION innodb_lock_wait_timeout = ?", int(lockWait20261201175537.Seconds())); err != nil {
		return fmt.Errorf("set lock wait timeout: %w", err)
	}
	defer tx.Exec("SET SESSION innodb_lock_wait_timeout = DEFAULT") //nolint:errcheck // the connection goes back to the pool

	deadline := time.Now().Add(lockWait20261201175537)
	for {
		err := repairOldChecksums20261201175537(tx)
		var mysqlErr *mysql.MySQLError
		if !errors.As(err, &mysqlErr) || mysqlErr.Number != mysqlerr.ER_LOCK_DEADLOCK || time.Now().After(deadline) {
			return err
		}
		// MySQL ended the deadlock by rolling back the whole transaction, so the migration starts over in a new one.
		logger.Info.Println(deadlockMessage20261201175537)
		if _, err := tx.Exec("START TRANSACTION"); err != nil {
			return fmt.Errorf("start transaction after deadlock: %w", err)
		}
	}
}

func repairOldChecksums20261201175537(tx *sql.Tx) error {
	oldRows, err := selectSoftwareWithOldChecksum20261201175537(tx)
	if err != nil {
		return err
	}
	if len(oldRows) == 0 {
		return nil
	}

	merges, err := pairSoftwareWithOldChecksum20261201175537(tx, oldRows)
	if err != nil {
		return err
	}
	logger.Info.Printf("Found %d software rows with an old checksum, %d of them duplicated", len(oldRows), len(merges))

	// A row deleted by the merge needs no new checksum.
	deleted := make(map[uint64]struct{}, len(merges))
	for _, m := range merges {
		deleted[m.deleteID] = struct{}{}
	}
	updates := oldRows[:0]
	for _, r := range oldRows {
		if _, ok := deleted[r.id]; !ok {
			updates = append(updates, r)
		}
	}

	return withSteps([]migrationStep{
		incrementalMigrationStep(
			func(*sql.Tx) (uint64, error) { return uint64(len(merges)), nil },
			func(tx *sql.Tx, increment incrementCountFn) error {
				return mergeSoftware20261201175537(tx, merges, increment)
			},
		),
		// After the merge, which deleted the rows that held these checksums.
		incrementalMigrationStep(
			func(*sql.Tx) (uint64, error) { return uint64(len(updates)), nil },
			func(tx *sql.Tx, increment incrementCountFn) error {
				return updateSoftwareChecksums20261201175537(tx, updates, increment)
			},
		),
	}, tx)
}

// softwareWithOldChecksum20261201175537 is a software row to repair and the checksum hosts report
// for it now.
type softwareWithOldChecksum20261201175537 struct {
	id       uint64
	checksum []byte
}

type softwareMerge20261201175537 struct {
	deleteID uint64
	keepID   uint64
}

func selectSoftwareWithOldChecksum20261201175537(tx *sql.Tx) ([]softwareWithOldChecksum20261201175537, error) {
	var (
		oldRows []softwareWithOldChecksum20261201175537
		lastID  uint64
	)
	for {
		// Both primary keys are forced: left to itself the optimizer hash joins the two tables
		// and sorts the result for every batch.
		n := 0
		err := queryRows20261201175537(tx,
			"SELECT s.id, s.checksum, s.name, s.version, s.source, COALESCE(s.bundle_identifier, ''), s.`release`, s.arch, "+
				"s.vendor, s.extension_for, s.extension_id, COALESCE(s.application_id, ''), COALESCE(s.upgrade_code, ''), "+
				"COALESCE(sm.epoch, 0) "+
				"FROM software s FORCE INDEX (PRIMARY) "+
				"LEFT JOIN software_metadata sm FORCE INDEX (PRIMARY) ON sm.software_id = s.id "+
				"WHERE s.id > ? ORDER BY s.id LIMIT ?",
			[]any{lastID, oldChecksumScanBatchSize20261201175537},
			func(rows *sql.Rows) error {
				var (
					stored []byte
					f      softwareChecksumFields20261201175537
				)
				if err := rows.Scan(&lastID, &stored, &f.name, &f.version, &f.source, &f.bundleIdentifier, &f.release, &f.arch,
					&f.vendor, &f.extensionFor, &f.extensionID, &f.applicationID, &f.upgradeCode, &f.epoch); err != nil {
					return err
				}
				n++
				// Apps never hashed the name first: their old checksum left the name out, and one
				// such row can stand for apps with different names.
				if f.source == "apps" || !bytes.Equal(stored, f.oldChecksum()) {
					return nil
				}
				current := f.currentChecksum()
				oldRows = append(oldRows, softwareWithOldChecksum20261201175537{id: lastID, checksum: current[:]})
				return nil
			})
		if err != nil {
			return nil, fmt.Errorf("select software: %w", err)
		}
		if n < oldChecksumScanBatchSize20261201175537 {
			return oldRows, nil
		}
	}
}

// softwareChecksumFields20261201175537 are the columns the software checksum is computed from.
type softwareChecksumFields20261201175537 struct {
	name, version, source, bundleIdentifier, release, arch, vendor, extensionFor, extensionID string
	applicationID, upgradeCode                                                                string
	epoch                                                                                     uint32
}

// oldChecksum is the checksum of releases that hashed the name first, for software other than
// apps. A later migration added the epoch to every stored checksum, old ones included.
func (f softwareChecksumFields20261201175537) oldChecksum() []byte {
	sum := f.withEpoch(md5.Sum([]byte(strings.Join([]string{ //nolint:gosec // see import
		f.name, f.version, f.source, f.bundleIdentifier, f.release, f.arch, f.vendor, f.extensionFor, f.extensionID,
	}, "\x00"))))
	return sum[:]
}

// currentChecksum is fleet.Software.ComputeRawChecksum as of this migration.
func (f softwareChecksumFields20261201175537) currentChecksum() [md5.Size]byte {
	cols := []string{f.version, f.source, f.bundleIdentifier, f.release, f.arch, f.vendor, f.extensionFor, f.extensionID, f.name}
	if f.applicationID != "" {
		cols = append(cols, f.applicationID)
	}
	if f.upgradeCode != "" {
		cols = append(cols, f.upgradeCode)
	}
	return f.withEpoch(md5.Sum([]byte(strings.Join(cols, "\x00")))) //nolint:gosec // see import
}

func (f softwareChecksumFields20261201175537) withEpoch(sum [md5.Size]byte) [md5.Size]byte {
	if f.epoch == 0 {
		return sum
	}
	return md5.Sum([]byte(hex.EncodeToString(sum[:]) + "epoch:" + strconv.FormatUint(uint64(f.epoch), 10))) //nolint:gosec // see import
}

// pairSoftwareWithOldChecksum20261201175537 finds the rows that already hold the checksum an old
// row should have, and decides which row of each pair is deleted: the one with fewer hosts, since
// the cost of a merge is the host links it moves.
func pairSoftwareWithOldChecksum20261201175537(
	tx *sql.Tx, oldRows []softwareWithOldChecksum20261201175537,
) ([]softwareMerge20261201175537, error) {
	var merges []softwareMerge20261201175537 // deleteID is the newer row until the counts are read
	for start := 0; start < len(oldRows); start += oldChecksumLookupBatchSize20261201175537 {
		batch := oldRows[start:min(start+oldChecksumLookupBatchSize20261201175537, len(oldRows))]
		byChecksum := make(map[string]uint64, len(batch))
		args := make([]any, 0, len(batch))
		for _, r := range batch {
			byChecksum[string(r.checksum)] = r.id
			args = append(args, r.checksum)
		}
		//nolint:gosec // only placeholders are formatted in, no input
		stmt := "SELECT id, checksum FROM software WHERE checksum IN (" + placeholders20261201175537(len(args)) + ")"
		err := queryRows20261201175537(tx, stmt, args, func(rows *sql.Rows) error {
			var (
				id       uint64
				checksum []byte
			)
			if err := rows.Scan(&id, &checksum); err != nil {
				return err
			}
			merges = append(merges, softwareMerge20261201175537{deleteID: id, keepID: byChecksum[string(checksum)]})
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("select duplicate software: %w", err)
		}
	}

	// The counts are a cache the server refreshes: a stale one only makes the choice less
	// efficient. A row without a count has no hosts.
	for start := 0; start < len(merges); start += oldChecksumLookupBatchSize20261201175537 {
		batch := merges[start:min(start+oldChecksumLookupBatchSize20261201175537, len(merges))]
		args := make([]any, 0, len(batch)*2)
		for _, m := range batch {
			args = append(args, m.deleteID, m.keepID)
		}
		//nolint:gosec // only placeholders are formatted in, no input
		stmt := "SELECT software_id, hosts_count FROM software_host_counts " +
			"WHERE software_id IN (" + placeholders20261201175537(len(args)) + ") AND team_id = 0 AND global_stats = 1"
		hosts := make(map[uint64]uint64, len(args))
		err := queryRows20261201175537(tx, stmt, args, func(rows *sql.Rows) error {
			var id, count uint64
			if err := rows.Scan(&id, &count); err != nil {
				return err
			}
			hosts[id] = count
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("select software host counts: %w", err)
		}
		for i, m := range batch {
			if hosts[m.keepID] < hosts[m.deleteID] {
				batch[i] = softwareMerge20261201175537{deleteID: m.keepID, keepID: m.deleteID}
			}
		}
	}
	return merges, nil
}

func mergeSoftware20261201175537(tx *sql.Tx, merges []softwareMerge20261201175537, increment incrementCountFn) error {
	for start := 0; start < len(merges); start += oldChecksumMergeBatchSize20261201175537 {
		batch := merges[start:min(start+oldChecksumMergeBatchSize20261201175537, len(merges))]

		// One CASE per batch, so each table is touched once instead of once per pair.
		caseArgs := make([]any, 0, len(batch)*2)
		deleteIDs := make([]any, 0, len(batch))
		for _, m := range batch {
			caseArgs = append(caseArgs, m.deleteID, m.keepID)
			deleteIDs = append(deleteIDs, m.deleteID)
		}
		keepID := func(col string) string {
			return "CASE " + col + strings.Repeat(" WHEN ? THEN ?", len(batch)) + " END"
		}
		in := "(" + placeholders20261201175537(len(deleteIDs)) + ")"
		mapped := append(append(make([]any, 0, len(caseArgs)+len(deleteIDs)), caseArgs...), deleteIDs...)

		// INSERT IGNORE skips the hosts that are already on the row that stays.
		//nolint:gosec // only placeholders are formatted in, no input
		stmt := "INSERT IGNORE INTO host_software (host_id, software_id, last_opened_at) " +
			"SELECT host_id, " + keepID("software_id") + ", last_opened_at FROM host_software WHERE software_id IN " + in
		if _, err := tx.Exec(stmt, mapped...); err != nil {
			return fmt.Errorf("move hosts to the software that stays: %w", err)
		}

		// host_software_installed_paths is left alone: moving its rows is most of the cost of a
		// merge, and each host replaces its own on its next software report.

		// Vulnerabilities only the deleted row has move to the row that stays. For those both rows
		// have, the date it was first detected is the earliest of the two.
		//nolint:gosec // only placeholders are formatted in, no input
		stmt = "INSERT INTO software_cve (software_id, cve, source, resolved_in_version, created_at, updated_at) " +
			"SELECT " + keepID("del.software_id") + ", del.cve, del.source, del.resolved_in_version, del.created_at, del.updated_at " +
			"FROM software_cve del WHERE del.software_id IN " + in + " " +
			"ON DUPLICATE KEY UPDATE " +
			"created_at = IF(VALUES(created_at) < software_cve.created_at, VALUES(created_at), software_cve.created_at), " +
			"updated_at = software_cve.updated_at"
		if _, err := tx.Exec(stmt, mapped...); err != nil {
			return fmt.Errorf("move vulnerabilities to the software that stays: %w", err)
		}

		// The server recomputes the counts, and deleting a software row cascades to software_cpe
		// and software_metadata.
		for _, del := range []struct{ desc, query string }{
			{"host software", "DELETE FROM host_software WHERE software_id IN "},
			{"kernel host counts", "DELETE FROM kernel_host_counts WHERE software_id IN "},
			{"software vulnerabilities", "DELETE FROM software_cve WHERE software_id IN "},
			{"software host counts", "DELETE FROM software_host_counts WHERE software_id IN "},
			{"software", "DELETE FROM software WHERE id IN "},
		} {
			if _, err := tx.Exec(del.query+in, deleteIDs...); err != nil {
				return fmt.Errorf("delete duplicate %s: %w", del.desc, err)
			}
		}
		for range batch {
			increment()
		}
	}
	return nil
}

func updateSoftwareChecksums20261201175537(
	tx *sql.Tx, updates []softwareWithOldChecksum20261201175537, increment incrementCountFn,
) error {
	for start := 0; start < len(updates); start += oldChecksumUpdateBatchSize20261201175537 {
		batch := updates[start:min(start+oldChecksumUpdateBatchSize20261201175537, len(updates))]
		caseArgs := make([]any, 0, len(batch)*2)
		ids := make([]any, 0, len(batch))
		for _, r := range batch {
			caseArgs = append(caseArgs, r.id, r.checksum)
			ids = append(ids, r.id)
		}
		// IGNORE because a server that is still running can insert software with one of these
		// checksums after the duplicates were looked up. That row keeps its old checksum and stays
		// a duplicate, instead of failing the migration.
		//nolint:gosec // only placeholders are formatted in, no input
		stmt := "UPDATE IGNORE software SET checksum = CASE id" + strings.Repeat(" WHEN ? THEN ?", len(batch)) + " END " +
			"WHERE id IN (" + placeholders20261201175537(len(ids)) + ")"
		if _, err := tx.Exec(stmt, append(caseArgs, ids...)...); err != nil {
			return fmt.Errorf("update software checksums: %w", err)
		}
		for range batch {
			increment()
		}
	}
	return nil
}

func queryRows20261201175537(tx *sql.Tx, stmt string, args []any, scan func(rows *sql.Rows) error) error {
	rows, err := tx.Query(stmt, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func placeholders20261201175537(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
