package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261228080145(t *testing.T) {
	db := applyUpToPrev(t)

	res, err := db.Exec(`INSERT INTO scim_users (user_name) VALUES ('user@example.com')`)
	require.NoError(t, err)
	userID, err := res.LastInsertId()
	require.NoError(t, err)

	applyNext(t, db)

	var isPrefix []bool
	require.NoError(t, db.Select(&isPrefix, `SELECT is_prefix FROM fleet_variables WHERE name = 'FLEET_VAR_HOST_END_USER_IDP_CUSTOM_'`))
	require.Equal(t, []bool{true}, isPrefix)

	execNoErr(t, db, `INSERT INTO scim_user_custom_attributes (scim_user_id, schema_urn, name, value) VALUES (?, 'urn:example:1.0:User', 'costCenter', '4410')`, userID)
	// Names are case-insensitive for a user.
	_, err = db.Exec(`INSERT INTO scim_user_custom_attributes (scim_user_id, name, value) VALUES (?, 'CostCenter', '1')`, userID)
	require.ErrorContains(t, err, "Duplicate entry")

	execNoErr(t, db, `DELETE FROM scim_users WHERE id = ?`, userID)
	var count int
	require.NoError(t, db.Get(&count, `SELECT COUNT(*) FROM scim_user_custom_attributes`))
	require.Zero(t, count)
}
