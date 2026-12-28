package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261209195715(t *testing.T) {
	db := applyUpToPrev(t)

	indexColumns := func(name string) []string {
		var cols []string
		require.NoError(t, db.Select(&cols, `
			SELECT column_name FROM information_schema.statistics
			WHERE table_schema = DATABASE() AND table_name = 'activity_past' AND index_name = ?
			ORDER BY seq_in_index`, name))
		return cols
	}

	require.Equal(t, []string{"streamed"}, indexColumns("activities_streamed_idx"))
	require.Empty(t, indexColumns("idx_activity_past_streamed_host_only"))

	applyNext(t, db)

	require.Empty(t, indexColumns("activities_streamed_idx"))
	require.Equal(t, []string{"streamed", "host_only"}, indexColumns("idx_activity_past_streamed_host_only"))
}
