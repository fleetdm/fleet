package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261222025620(t *testing.T) {
	db := applyUpToPrev(t)
	execNoErr(t, db, `INSERT INTO mdm_apple_declaration_assets
		(asset_uuid, team_id, identifier, name, raw_json, secrets_updated_at, uploaded_at) VALUES
		('a', 0, 'a', 'a', '{"test":"café"}', NULL, NOW(6)),
		('b', 0, 'b', 'b', '{}', NOW(6), NOW(6))`)
	tokens := func() []string {
		var values []string
		require.NoError(t, db.Select(&values, "SELECT HEX(token) FROM mdm_apple_declaration_assets ORDER BY asset_uuid"))
		return values
	}
	before := tokens()
	applyNext(t, db)
	require.Equal(t, before, tokens())

	// A retry after the column was added must also preserve the original tokens.
	tx := db.MustBegin()
	require.NoError(t, Up_20261222025620(tx.Tx))
	require.NoError(t, tx.Commit())
	require.Equal(t, before, tokens())
	execNoErr(t, db, "UPDATE mdm_apple_declaration_assets SET data = '{}' WHERE asset_uuid = 'a'")
	after := tokens()
	require.NotEqual(t, before[0], after[0])
	require.Equal(t, before[1], after[1])
	execNoErr(t, db, "UPDATE mdm_apple_declaration_assets SET data = NULL")
	require.Equal(t, before, tokens())
}
