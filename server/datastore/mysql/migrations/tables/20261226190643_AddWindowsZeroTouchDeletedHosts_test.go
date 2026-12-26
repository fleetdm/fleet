package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261226190643(t *testing.T) {
	db := applyUpToPrev(t)
	applyNext(t, db)

	const insertStmt = `INSERT INTO windows_zero_touch_deleted_hosts (host_uuid) VALUES (?)`
	_, err := db.Exec(insertStmt, "uuid-one")
	require.NoError(t, err)
	// The UUID compares as the hosts table compares it.
	_, err = db.Exec(insertStmt, "UUID-ONE")
	require.Error(t, err)

	var count int
	require.NoError(t, db.Get(&count, `SELECT COUNT(*) FROM windows_zero_touch_deleted_hosts WHERE deleted_at <= NOW(6)`))
	require.Equal(t, 1, count)
}
