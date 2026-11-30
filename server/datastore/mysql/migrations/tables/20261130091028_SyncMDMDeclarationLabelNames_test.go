package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261130091028(t *testing.T) {
	db := applyUpToPrev(t)

	renamedID := execNoErrLastID(t, db, `INSERT INTO labels (name, query) VALUES ('renamed', 'SELECT 1')`)
	unchangedID := execNoErrLastID(t, db, `INSERT INTO labels (name, query) VALUES ('unchanged', 'SELECT 1')`)
	caseOnlyID := execNoErrLastID(t, db, `INSERT INTO labels (name, query) VALUES ('Case Only', 'SELECT 1')`)
	// Renamed A->B after its sibling was renamed B->C: fixing the first row alone would collide with the second.
	chainBID := execNoErrLastID(t, db, `INSERT INTO labels (name, query) VALUES ('B', 'SELECT 1')`)
	chainCID := execNoErrLastID(t, db, `INSERT INTO labels (name, query) VALUES ('C', 'SELECT 1')`)
	dupID := execNoErrLastID(t, db, `INSERT INTO labels (name, query) VALUES ('dup', 'SELECT 1')`)
	dupStaleID := execNoErrLastID(t, db, `INSERT INTO labels (name, query) VALUES ('dup stale', 'SELECT 1')`)

	execNoErr(t, db, `INSERT INTO mdm_apple_declarations (declaration_uuid, identifier, name, raw_json) VALUES
		('d1', 'com.example.d1', 'd1', '{}'), ('d2', 'com.example.d2', 'd2', '{}'), ('d3', 'com.example.d3', 'd3', '{}')`)
	execNoErr(t, db, `INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_name, label_id) VALUES
		('d1', 'old name', ?), ('d1', 'unchanged', ?), ('d1', 'case only', ?),
		('d2', 'A', ?), ('d2', 'B', ?)`,
		renamedID, unchangedID, caseOnlyID, chainBID, chainCID)
	// Re-applying a declaration after a rename left the stale row next to the correctly named one.
	execNoErr(t, db, `INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_name, label_id, exclude) VALUES
		('d3', 'dup', ?, 1), ('d3', 'dup old', ?, 0)`, dupID, dupID)
	// No correctly named row: the newest stale row is kept.
	execNoErr(t, db, `INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_name, label_id, exclude) VALUES
		('d3', 'older', ?, 0), ('d3', 'old', ?, 1)`, dupStaleID, dupStaleID)

	applyNext(t, db)

	var names []string
	require.NoError(t, db.Select(&names, `SELECT label_name FROM mdm_declaration_labels WHERE apple_declaration_uuid IN ('d1', 'd2') ORDER BY label_id`))
	require.Equal(t, []string{"renamed", "unchanged", "Case Only", "B", "C"}, names)

	type row struct {
		LabelName string `db:"label_name"`
		LabelID   int64  `db:"label_id"`
		Exclude   bool   `db:"exclude"`
	}
	var d3 []row
	require.NoError(t, db.Select(&d3, `SELECT label_name, label_id, exclude FROM mdm_declaration_labels WHERE apple_declaration_uuid = 'd3' ORDER BY label_id`))
	require.Equal(t, []row{{"dup", dupID, true}, {"dup stale", dupStaleID, true}}, d3)
}
