// Package testutils provides shared test utilities for the chart bounded context.
package testutils

import (
	"crypto/sha256"
	"log/slog"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/chart"
	"github.com/fleetdm/fleet/v4/server/chart/internal/types"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	mysql_testing_utils "github.com/fleetdm/fleet/v4/server/platform/mysql/testing_utils"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// TestDB holds the database connection for tests.
type TestDB struct {
	DB     *sqlx.DB
	Logger *slog.Logger
}

// SetupTestDB creates a test database with the Fleet schema loaded. Tests are
// skipped automatically when MYSQL_TEST is not set.
func SetupTestDB(t *testing.T, testNamePrefix string) *TestDB {
	t.Helper()

	testName, opts := mysql_testing_utils.ProcessOptions(t, &mysql_testing_utils.DatastoreTestOptions{
		UniqueTestName: testNamePrefix + "_" + t.Name(),
	})

	mysql_testing_utils.LoadDefaultSchema(t, testName, opts)
	config := mysql_testing_utils.MysqlTestConfig(testName)
	db, err := common_mysql.NewDB(config, &common_mysql.DBOptions{}, "")
	require.NoError(t, err)

	t.Cleanup(func() { db.Close() })

	return &TestDB{
		DB:     db,
		Logger: slog.New(slog.DiscardHandler),
	}
}

// Conns returns DBConnections for creating a datastore.
func (tdb *TestDB) Conns() *common_mysql.DBConnections {
	return &common_mysql.DBConnections{Primary: tdb.DB, Replica: tdb.DB}
}

// TruncateTables clears the tables used by the chart bounded context.
func (tdb *TestDB) TruncateTables(t *testing.T) {
	t.Helper()
	mysql_testing_utils.TruncateTables(t, tdb.DB, tdb.Logger, nil,
		"host_scd_data", "host_scd_sets", "host_scd_refs", "hosts", "host_seen_times", "nano_devices", "nano_enrollments", "nano_seen_times", "teams",
		"software", "software_cve", "cve_meta", "operating_system_vulnerabilities")
}

// InsertSCDRow inserts a single host_scd_data row for tests. host_bitmap is
// stored as an empty blob since cleanup tests don't care about its contents.
func (tdb *TestDB) InsertSCDRow(t *testing.T, dataset, entityID string, validFrom, validTo time.Time) {
	t.Helper()
	ctx := t.Context()

	_, err := tdb.DB.ExecContext(ctx, `
		INSERT INTO host_scd_data (dataset, entity_id, host_bitmap, valid_from, valid_to)
		VALUES (?, ?, ?, ?, ?)
	`, dataset, entityID, []byte{}, validFrom, validTo)
	require.NoError(t, err)
}

// InsertSCDRowWithBlob inserts a host_scd_data row with a caller-supplied
// chart.Blob (bytes + encoding) and returns the auto-assigned id.
func (tdb *TestDB) InsertSCDRowWithBlob(t *testing.T, dataset, entityID string, blob chart.Blob, validFrom, validTo time.Time) uint {
	t.Helper()
	ctx := t.Context()

	res, err := tdb.DB.ExecContext(ctx, `
		INSERT INTO host_scd_data (dataset, entity_id, host_bitmap, encoding_type, valid_from, valid_to)
		VALUES (?, ?, ?, ?, ?, ?)
	`, dataset, entityID, blob.Bytes, blob.Encoding, validFrom, validTo)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	require.GreaterOrEqual(t, id, int64(0), "AUTO_INCREMENT should never produce a negative id")
	return uint(id) //nolint:gosec // G115: id is a positive AUTO_INCREMENT primary key
}

// InsertSCDRowWithHostIDs is a convenience wrapper for tests that just want to
// store a set of host IDs — produces a roaring-encoded row.
func (tdb *TestDB) InsertSCDRowWithHostIDs(t *testing.T, dataset, entityID string, hostIDs []uint, validFrom, validTo time.Time) uint {
	t.Helper()
	return tdb.InsertSCDRowWithBlob(t, dataset, entityID, chart.HostIDsToBlob(hostIDs), validFrom, validTo)
}

// DenseBlob builds a legacy dense-encoded chart.Blob for the given host IDs.
// Used to seed pre-migration fixtures that exercise the dense decode path.
// Production writes always go through chart.HostIDsToBlob (roaring).
func DenseBlob(ids []uint) chart.Blob {
	if len(ids) == 0 {
		return chart.Blob{Encoding: chart.EncodingDense}
	}
	var maxID uint
	for _, id := range ids {
		if id > maxID {
			maxID = id
		}
	}
	bytes := make([]byte, maxID/8+1)
	for _, id := range ids {
		bytes[id/8] |= 1 << (id % 8)
	}
	return chart.Blob{Bytes: bytes, Encoding: chart.EncodingDense}
}

// SCDBlob returns the host_bitmap + encoding_type for the given row id.
func (tdb *TestDB) SCDBlob(t *testing.T, id uint) chart.Blob {
	t.Helper()
	ctx := t.Context()

	type row struct {
		HostBitmap   []byte `db:"host_bitmap"`
		EncodingType uint8  `db:"encoding_type"`
	}
	var r row
	err := tdb.DB.GetContext(ctx, &r, `SELECT host_bitmap, encoding_type FROM host_scd_data WHERE id = ?`, id)
	require.NoError(t, err)
	return chart.Blob{Bytes: r.HostBitmap, Encoding: r.EncodingType}
}

// SCDHostIDs returns the decoded host IDs for the given row id.
func (tdb *TestDB) SCDHostIDs(t *testing.T, id uint) []uint {
	t.Helper()
	rb, err := chart.DecodeBitmap(tdb.SCDBlob(t, id))
	require.NoError(t, err)
	return chart.BitmapToHostIDs(rb)
}

// CountSCDRows returns the total number of rows in host_scd_data.
func (tdb *TestDB) CountSCDRows(t *testing.T) int {
	t.Helper()
	ctx := t.Context()

	var n int
	err := tdb.DB.GetContext(ctx, &n, `SELECT COUNT(*) FROM host_scd_data`)
	require.NoError(t, err)
	return n
}

// InsertSCDRef stores the set of hostIDs for dataset, last referenced at referencedAt, and a reference row naming it
// for entityID over [validFrom, validTo). It returns the set's key.
func (tdb *TestDB) InsertSCDRef(t *testing.T, dataset, entityID string, hostIDs []uint, validFrom, validTo, referencedAt time.Time) types.SetKey {
	t.Helper()
	key := tdb.InsertSCDSet(t, dataset, hostIDs, referencedAt)
	_, err := tdb.DB.ExecContext(t.Context(), `
		INSERT INTO host_scd_refs (dataset, entity_id, valid_from, valid_to, set_key)
		VALUES (?, ?, ?, ?, ?)
	`, dataset, entityID, validFrom, validTo, key[:])
	require.NoError(t, err)
	return key
}

// InsertSCDSet stores the set of hostIDs for dataset, last referenced at referencedAt, and returns its key.
func (tdb *TestDB) InsertSCDSet(t *testing.T, dataset string, hostIDs []uint, referencedAt time.Time) types.SetKey {
	t.Helper()
	blob := chart.HostIDsToBlob(hostIDs)
	if blob.Bytes == nil {
		blob.Bytes = []byte{}
	}
	key := types.SetKey(sha256.Sum256(blob.Bytes))
	_, err := tdb.DB.ExecContext(t.Context(), `
		INSERT INTO host_scd_sets (dataset, set_key, host_bitmap, encoding_type, referenced_at)
		VALUES (?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE referenced_at = VALUES(referenced_at)
	`, dataset, key[:], blob.Bytes, blob.Encoding, referencedAt)
	require.NoError(t, err)
	return key
}

// SCDHistoryRow is one reference row of a snapshot dataset with the hosts of the set it names.
type SCDHistoryRow struct {
	EntityID  string
	ValidFrom time.Time
	ValidTo   time.Time
	HostIDs   []uint
}

// SCDHistory returns the reference rows of dataset, by entity then start, each with the hosts of its set. It fails
// the test if a row names a set that is not stored.
func (tdb *TestDB) SCDHistory(t *testing.T, dataset string) []SCDHistoryRow {
	t.Helper()
	var rows []struct {
		EntityID     string    `db:"entity_id"`
		ValidFrom    time.Time `db:"valid_from"`
		ValidTo      time.Time `db:"valid_to"`
		HostBitmap   []byte    `db:"host_bitmap"`
		EncodingType *uint8    `db:"encoding_type"`
	}
	require.NoError(t, tdb.DB.SelectContext(t.Context(), &rows, `
		SELECT r.entity_id, r.valid_from, r.valid_to, s.host_bitmap, s.encoding_type
		FROM host_scd_refs r
		LEFT JOIN host_scd_sets s ON s.dataset = r.dataset AND s.set_key = r.set_key
		WHERE r.dataset = ?
		ORDER BY r.entity_id, r.valid_from
	`, dataset))
	history := make([]SCDHistoryRow, 0, len(rows))
	for _, r := range rows {
		require.NotNil(t, r.EncodingType, "reference row of %q from %s names a set that is not stored", r.EntityID, r.ValidFrom)
		rb, err := chart.DecodeBitmap(chart.Blob{Bytes: r.HostBitmap, Encoding: *r.EncodingType})
		require.NoError(t, err)
		history = append(history, SCDHistoryRow{
			EntityID:  r.EntityID,
			ValidFrom: r.ValidFrom,
			ValidTo:   r.ValidTo,
			HostIDs:   chart.BitmapToHostIDs(rb),
		})
	}
	return history
}

// CountSCDSets returns how many host sets are stored for dataset.
func (tdb *TestDB) CountSCDSets(t *testing.T, dataset string) int {
	t.Helper()
	var n int
	require.NoError(t, tdb.DB.GetContext(t.Context(), &n, `SELECT COUNT(*) FROM host_scd_sets WHERE dataset = ?`, dataset))
	return n
}
