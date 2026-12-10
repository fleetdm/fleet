package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261210144502(t *testing.T) {
	db := applyUpToPrev(t)

	policyID := execNoErrLastID(t, db, `
		INSERT INTO policies (name, query, description, checksum, needs_full_membership_cleanup, membership_cleanup_generation)
		VALUES ('pending full cleanup', 'SELECT 1;', '', UNHEX(MD5('pending full cleanup')), 1, 3)`)

	applyNext(t, db)

	var p struct {
		NeedsFull         bool `db:"needs_full_membership_cleanup"`
		Generation        uint `db:"membership_cleanup_generation"`
		PartialGeneration uint `db:"partial_membership_cleanup_generation"`
	}
	require.NoError(t, db.Get(&p, `
		SELECT needs_full_membership_cleanup, membership_cleanup_generation, partial_membership_cleanup_generation
		FROM policies WHERE id = ?`, policyID))
	require.True(t, p.NeedsFull, "a pending full cleanup survives the migration")
	require.Equal(t, uint(3), p.Generation)
	require.Zero(t, p.PartialGeneration)

	// Retrying the migration is a no-op.
	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, Up_20261210144502(tx))
	require.NoError(t, tx.Commit())
}
