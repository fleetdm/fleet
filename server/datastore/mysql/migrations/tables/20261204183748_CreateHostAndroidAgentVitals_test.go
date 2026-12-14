package tables

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUp_20261204183748(t *testing.T) {
	db := applyUpToPrev(t)

	applyNext(t, db)

	execNoErr(t, db, `INSERT INTO host_android_agent_vitals (host_uuid, reported_at) VALUES ('host-without-roaming', NOW(6))`)
	execNoErr(t, db, `INSERT INTO host_android_agent_vitals (host_uuid, is_roaming, reported_at) VALUES ('roaming-host', 1, NOW(6))`)
	execNoErr(t, db, `INSERT INTO host_android_agent_vitals (host_uuid, carrier, reported_at) VALUES ('carrier-host', 'Fleet Mobile', NOW(6))`)

	var row struct {
		IsRoaming  sql.NullBool `db:"is_roaming"`
		ReportedAt time.Time    `db:"reported_at"`
	}
	require.NoError(t, db.Get(&row, `SELECT is_roaming, reported_at FROM host_android_agent_vitals WHERE host_uuid = 'host-without-roaming'`))
	require.False(t, row.IsRoaming.Valid, "a vital the agent didn't report is NULL")
	require.False(t, row.ReportedAt.IsZero())

	require.NoError(t, db.Get(&row, `SELECT is_roaming, reported_at FROM host_android_agent_vitals WHERE host_uuid = 'roaming-host'`))
	require.True(t, row.IsRoaming.Valid)
	require.True(t, row.IsRoaming.Bool)

	var carrier sql.NullString
	require.NoError(t, db.Get(&carrier, `SELECT carrier FROM host_android_agent_vitals WHERE host_uuid = 'carrier-host'`))
	require.Equal(t, "Fleet Mobile", carrier.String)

	// Retrying after a partial run is a no-op.
	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, Up_20261204183748(tx))
	require.NoError(t, tx.Commit())
}
