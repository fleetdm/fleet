package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261130231114(t *testing.T) {
	db := applyUpToPrev(t)

	applyNext(t, db)

	checkSchema := func(t *testing.T) {
		var cols []struct {
			Table    string `db:"table_name"`
			Type     string `db:"column_type"`
			Nullable string `db:"is_nullable"`
		}
		require.NoError(t, db.Select(&cols, `
			SELECT TABLE_NAME AS table_name, COLUMN_TYPE AS column_type, IS_NULLABLE AS is_nullable
			FROM information_schema.columns
			WHERE TABLE_SCHEMA = DATABASE() AND COLUMN_NAME = 'vpp_app_team_id'
			AND TABLE_NAME IN ('software_install_upcoming_activities', 'host_software_installs')
			ORDER BY TABLE_NAME`))
		require.Len(t, cols, 2)
		require.Equal(t, "host_software_installs", cols[0].Table)
		require.Equal(t, "software_install_upcoming_activities", cols[1].Table)
		for _, c := range cols {
			require.Equal(t, "int unsigned", c.Type)
			require.Equal(t, "YES", c.Nullable)
		}

		var idx []struct {
			Table  string `db:"table_name"`
			Name   string `db:"index_name"`
			Column string `db:"column_name"`
		}
		require.NoError(t, db.Select(&idx, `
			SELECT TABLE_NAME AS table_name, INDEX_NAME AS index_name, COLUMN_NAME AS column_name
			FROM information_schema.statistics
			WHERE TABLE_SCHEMA = DATABASE()
			AND INDEX_NAME IN ('idx_siua_vpp_app_team_id', 'idx_host_software_installs_vpp_app_team_host')
			ORDER BY TABLE_NAME, SEQ_IN_INDEX`))
		require.Len(t, idx, 3)
		require.Equal(t, "host_software_installs", idx[0].Table)
		require.Equal(t, "idx_host_software_installs_vpp_app_team_host", idx[0].Name)
		require.Equal(t, "vpp_app_team_id", idx[0].Column)
		require.Equal(t, "host_id", idx[1].Column)
		require.Equal(t, "software_install_upcoming_activities", idx[2].Table)
		require.Equal(t, "idx_siua_vpp_app_team_id", idx[2].Name)
		require.Equal(t, "vpp_app_team_id", idx[2].Column)

		var fks int
		require.NoError(t, db.Get(&fks, `
			SELECT COUNT(*) FROM information_schema.key_column_usage
			WHERE TABLE_SCHEMA = DATABASE() AND COLUMN_NAME = 'vpp_app_team_id' AND REFERENCED_TABLE_NAME IS NOT NULL
			AND TABLE_NAME IN ('software_install_upcoming_activities', 'host_software_installs')`))
		require.Zero(t, fks)
	}
	checkSchema(t)

	rerun := func(t *testing.T) {
		tx, err := db.Begin()
		require.NoError(t, err)
		require.NoError(t, Up_20261130231114(tx))
		require.NoError(t, tx.Commit())
	}

	t.Run("a second run changes nothing", func(t *testing.T) {
		rerun(t)
		checkSchema(t)
	})

	t.Run("a retry adds only what's missing", func(t *testing.T) {
		_, err := db.Exec(`ALTER TABLE host_software_installs DROP INDEX idx_host_software_installs_vpp_app_team_host`)
		require.NoError(t, err)
		_, err = db.Exec(`ALTER TABLE software_install_upcoming_activities DROP INDEX idx_siua_vpp_app_team_id`)
		require.NoError(t, err)
		_, err = db.Exec(`ALTER TABLE software_install_upcoming_activities DROP COLUMN vpp_app_team_id`)
		require.NoError(t, err)
		rerun(t)
		checkSchema(t)
	})
}
