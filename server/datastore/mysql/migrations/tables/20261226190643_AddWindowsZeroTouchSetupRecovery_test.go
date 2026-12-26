package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261226190643(t *testing.T) {
	db := applyUpToPrev(t)
	_, err := db.Exec(`INSERT INTO mdm_windows_enrollments (mdm_device_id, mdm_hardware_id, device_state, device_type, device_name,
		enroll_type, enroll_user_id, enroll_proto_version, enroll_client_version) VALUES ('device', 'hardware', '', '', '', '', '', '', '')`)
	require.NoError(t, err)
	applyNext(t, db)

	// A retry after a partly applied run finds the table and the column there.
	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, Up_20261226190643(tx))
	require.NoError(t, tx.Commit())

	var enrolledBeforeTheColumn int
	require.NoError(t, db.Get(&enrolledBeforeTheColumn, `SELECT COUNT(*) FROM mdm_windows_enrollments WHERE last_enrolled_at IS NULL`))
	require.Equal(t, 1, enrolledBeforeTheColumn)

	const insertStmt = `INSERT INTO windows_zero_touch_deleted_hosts (host_uuid) VALUES (?)`
	_, err = db.Exec(insertStmt, "uuid-one")
	require.NoError(t, err)
	// The UUID compares as the hosts table compares it.
	_, err = db.Exec(insertStmt, "UUID-ONE")
	require.Error(t, err)

	var count int
	require.NoError(t, db.Get(&count, `SELECT COUNT(*) FROM windows_zero_touch_deleted_hosts WHERE deleted_at <= NOW(6)`))
	require.Equal(t, 1, count)
}
