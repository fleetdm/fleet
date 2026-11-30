package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261130091028(t *testing.T) {
	db := applyUpToPrev(t)

	renamedID := execNoErrLastID(t, db, `INSERT INTO labels (name, query) VALUES ('renamed', 'SELECT 1')`)
	unchangedID := execNoErrLastID(t, db, `INSERT INTO labels (name, query) VALUES ('unchanged', 'SELECT 1')`)
	execNoErr(t, db, `INSERT INTO mdm_apple_declarations (declaration_uuid, identifier, name, raw_json) VALUES ('d1', 'com.example.d1', 'd1', '{}')`)

	execNoErr(t, db, `INSERT INTO mdm_declaration_labels (apple_declaration_uuid, label_name, label_id) VALUES ('d1', 'old name', ?), ('d1', 'unchanged', ?)`, renamedID, unchangedID)

	applyNext(t, db)

	var names []string
	require.NoError(t, db.Select(&names, `SELECT label_name FROM mdm_declaration_labels WHERE apple_declaration_uuid = 'd1' ORDER BY label_id`))
	require.Equal(t, []string{"renamed", "unchanged"}, names)
}
