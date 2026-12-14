package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261130165428(t *testing.T) {
	db := applyUpToPrev(t)

	_, err := db.Exec(`INSERT INTO vpp_apps (adam_id, platform, name) VALUES ('1', 'ios', 'App')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO vpp_apps_teams (adam_id, platform, global_or_team_id, name) VALUES ('1', 'ios', 0, 'Default version')`)
	require.NoError(t, err)

	applyNext(t, db)

	checkSchema := func(t *testing.T) {
		var cols []string
		require.NoError(t, db.Select(&cols, `
			SELECT COLUMN_NAME FROM information_schema.columns
			WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'vpp_apps_teams' AND IS_NULLABLE = 'YES'
			AND COLUMN_NAME IN ('install_script_content_id', 'uninstall_script_content_id', 'post_install_script_content_id', 'pre_install_query')
			ORDER BY COLUMN_NAME`))
		require.Equal(t, []string{"install_script_content_id", "post_install_script_content_id", "pre_install_query", "uninstall_script_content_id"}, cols)

		var fks []struct {
			Name   string `db:"name"`
			Delete string `db:"delete_rule"`
			Update string `db:"update_rule"`
			Ref    string `db:"ref"`
		}
		require.NoError(t, db.Select(&fks, `
			SELECT CONSTRAINT_NAME AS name, DELETE_RULE AS delete_rule, UPDATE_RULE AS update_rule, REFERENCED_TABLE_NAME AS ref
			FROM information_schema.REFERENTIAL_CONSTRAINTS
			WHERE CONSTRAINT_SCHEMA = DATABASE() AND TABLE_NAME = 'vpp_apps_teams' AND CONSTRAINT_NAME LIKE 'fk_vpp_apps_teams_%_script'
			ORDER BY CONSTRAINT_NAME`))
		require.Len(t, fks, 3)
		for i, name := range []string{"fk_vpp_apps_teams_install_script", "fk_vpp_apps_teams_post_install_script", "fk_vpp_apps_teams_uninstall_script"} {
			require.Equal(t, name, fks[i].Name)
			require.Equal(t, "RESTRICT", fks[i].Delete)
			require.Equal(t, "CASCADE", fks[i].Update)
			require.Equal(t, "script_contents", fks[i].Ref)
		}

		var nulls bool
		require.NoError(t, db.Get(&nulls, `
			SELECT install_script_content_id IS NULL AND uninstall_script_content_id IS NULL
				AND post_install_script_content_id IS NULL AND pre_install_query IS NULL
			FROM vpp_apps_teams WHERE adam_id = '1'`))
		require.True(t, nulls)
	}
	checkSchema(t)

	rerun := func(t *testing.T) {
		tx, err := db.Begin()
		require.NoError(t, err)
		require.NoError(t, Up_20261130165428(tx))
		require.NoError(t, tx.Commit())
	}

	t.Run("a second run changes nothing", func(t *testing.T) {
		rerun(t)
		checkSchema(t)
	})

	t.Run("a retry adds only what's missing", func(t *testing.T) {
		_, err := db.Exec(`ALTER TABLE vpp_apps_teams DROP FOREIGN KEY fk_vpp_apps_teams_post_install_script`)
		require.NoError(t, err)
		_, err = db.Exec(`ALTER TABLE vpp_apps_teams DROP COLUMN pre_install_query`)
		require.NoError(t, err)
		rerun(t)
		checkSchema(t)
	})
}
