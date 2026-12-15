package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261211120000(t *testing.T) {
	db := applyUpToPrev(t)

	existing := execNoErrLastID(t, db, `INSERT INTO acme_enrollments (path_identifier, host_identifier, purpose) VALUES ('path-existing', 'serial', 'acme')`)

	applyNext(t, db)

	// Existing and new enrollments default to attested.
	id := execNoErrLastID(t, db, `INSERT INTO acme_enrollments (path_identifier, host_identifier) VALUES ('path-new', 'serial')`)
	for _, id := range []int64{existing, id} {
		var allow bool
		require.NoError(t, db.Get(&allow, `SELECT allow_unattested FROM acme_enrollments WHERE id = ?`, id))
		require.False(t, allow)
	}
}
