package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261130155938(t *testing.T) {
	db := applyUpToPrev(t)

	l1 := execNoErrLastID(t, db, `INSERT INTO labels (name, query) VALUES ('l1', 'SELECT 1')`)
	l2 := execNoErrLastID(t, db, `INSERT INTO labels (name, query) VALUES ('l2', 'SELECT 1')`)

	execNoErr(t, db, `INSERT INTO mdm_apple_configuration_profiles (profile_uuid, identifier, name, mobileconfig, checksum)
		VALUES ('a1', 'i1', 'n1', '<plist></plist>', UNHEX(MD5('a1')))`)
	execNoErr(t, db, `INSERT INTO mdm_apple_declarations (declaration_uuid, identifier, name, raw_json)
		VALUES ('d1', 'i1', 'n1', '{}')`)

	execNoErr(t, db, `INSERT INTO mdm_configuration_profile_labels (apple_profile_uuid, label_id, label_name, exclude)
		VALUES ('a1', ?, 'l1', 0), ('a1', ?, 'l2', 1), ('a1', NULL, 'gone1', 0), ('a1', NULL, 'gone2', 0)`, l1, l2)

	// A stale-name row and the row added after the label was renamed, both for l1.
	execNoErr(t, db, `INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_id, label_name, exclude)
		VALUES ('d1', ?, 'old-l1', 0)`, l1)
	newerID := execNoErrLastID(t, db, `INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_id, label_name, exclude)
		VALUES ('d1', ?, 'l1', 1)`, l1)
	execNoErr(t, db, `INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_id, label_name)
		VALUES ('d1', ?, 'l2')`, l2)

	// Label renamed and back: the older row carries the current name, so it holds the latest apply.
	execNoErr(t, db, `INSERT INTO mdm_apple_declarations (declaration_uuid, identifier, name, raw_json)
		VALUES ('d2', 'i2', 'n2', '{}')`)
	currentNameID := execNoErrLastID(t, db, `INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_id, label_name, exclude)
		VALUES ('d2', ?, 'l1', 1)`, l1)
	execNoErr(t, db, `INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_id, label_name, exclude)
		VALUES ('d2', ?, 'other-l1', 0)`, l1)

	// Label renamed after the last apply: no row has the current name, so the newest row is kept.
	execNoErr(t, db, `INSERT INTO mdm_apple_declarations (declaration_uuid, identifier, name, raw_json)
		VALUES ('d3', 'i3', 'n3', '{}')`)
	execNoErr(t, db, `INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_id, label_name, exclude)
		VALUES ('d3', ?, 'old-l2', 1)`, l2)
	newestStaleID := execNoErrLastID(t, db, `INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_id, label_name, exclude)
		VALUES ('d3', ?, 'older-l2', 0)`, l2)

	applyNext(t, db)

	for _, tbl := range []string{"mdm_configuration_profile_labels", "mdm_declaration_labels"} {
		var n int
		require.NoError(t, db.Get(&n, `SELECT COUNT(*) FROM information_schema.columns
			WHERE table_schema = DATABASE() AND table_name = ? AND column_name = 'label_name'`, tbl))
		require.Zero(t, n, tbl)
	}

	type row struct {
		ID      int64  `db:"id"`
		LabelID *int64 `db:"label_id"`
		Exclude bool   `db:"exclude"`
	}
	var profRows []row
	require.NoError(t, db.Select(&profRows,
		`SELECT id, label_id, exclude FROM mdm_configuration_profile_labels WHERE apple_profile_uuid = 'a1' ORDER BY id`))
	require.Len(t, profRows, 4) // multiple broken (NULL label_id) rows are still allowed

	var declRows []row
	require.NoError(t, db.Select(&declRows,
		`SELECT id, label_id, exclude FROM mdm_declaration_labels WHERE apple_declaration_uuid = 'd1' ORDER BY id`))
	require.Len(t, declRows, 2)
	require.Equal(t, newerID, declRows[0].ID)
	require.True(t, declRows[0].Exclude)
	require.Equal(t, l2, *declRows[1].LabelID)

	require.NoError(t, db.Select(&declRows,
		`SELECT id, label_id, exclude FROM mdm_declaration_labels WHERE apple_declaration_uuid = 'd2'`))
	require.Len(t, declRows, 1)
	require.Equal(t, currentNameID, declRows[0].ID)
	require.True(t, declRows[0].Exclude)

	require.NoError(t, db.Select(&declRows,
		`SELECT id, label_id, exclude FROM mdm_declaration_labels WHERE apple_declaration_uuid = 'd3'`))
	require.Len(t, declRows, 1)
	require.Equal(t, newestStaleID, declRows[0].ID)

	_, err := db.Exec(`INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_id) VALUES ('d1', ?)`, l2)
	require.ErrorContains(t, err, "Duplicate entry")
	_, err = db.Exec(`INSERT INTO mdm_configuration_profile_labels (apple_profile_uuid, label_id) VALUES ('a1', ?)`, l1)
	require.ErrorContains(t, err, "Duplicate entry")
}
