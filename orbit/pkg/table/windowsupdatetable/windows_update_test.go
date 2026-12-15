//go:build windows
// +build windows

// based on github.com/kolide/launcher/pkg/osquery/tables
package windowsupdatetable

import (
	"errors"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/tablehelpers"
	"github.com/fleetdm/fleet/v4/orbit/pkg/windows/windowsupdate"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type windowsUpdatesSearcherMock struct {
	searchCriteria string
	SearchResult   *windowsupdate.ISearchResult
	History        []*windowsupdate.IUpdateHistoryEntry
	Err            error
}

func (wus *windowsUpdatesSearcherMock) Search(criteria string) (*windowsupdate.ISearchResult, error) {
	wus.searchCriteria = criteria
	return wus.SearchResult, wus.Err
}

func (wus *windowsUpdatesSearcherMock) QueryHistoryAll() ([]*windowsupdate.IUpdateHistoryEntry, error) {
	return wus.History, wus.Err
}

func TestQueryUpdates(t *testing.T) {
	t.Run("the right criteria is used", func(t *testing.T) {
		searcher := &windowsUpdatesSearcherMock{}
		_, err := queryUpdates(searcher)
		require.NoError(t, err)

		criteriaParts := strings.Split(searcher.searchCriteria, " AND ")
		require.Contains(t, criteriaParts, "Type='Software'")
		require.Contains(t, criteriaParts, "IsInstalled=0")
	})

	t.Run("only return results iff any updates", func(t *testing.T) {
		testCases := []struct {
			updates []*windowsupdate.IUpdate
			isNil   bool
		}{
			{updates: nil, isNil: true},
			{updates: []*windowsupdate.IUpdate{}, isNil: true},
			{updates: []*windowsupdate.IUpdate{{}}, isNil: false},
		}

		for _, tt := range testCases {
			searcher := &windowsUpdatesSearcherMock{
				SearchResult: &windowsupdate.ISearchResult{
					Updates: tt.updates,
				},
			}
			r, err := queryUpdates(searcher)
			require.NoError(t, err)
			require.Equal(t, r == nil, tt.isNil)
		}
	})
}

func TestTable(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name        string
		queryFunc   queryFuncType
		searcher    *windowsUpdatesSearcherMock
		searcherErr error
		wantValues  map[string]string
	}{
		{
			name:      "pending update",
			queryFunc: queryUpdates,
			searcher: &windowsUpdatesSearcherMock{SearchResult: &windowsupdate.ISearchResult{
				Updates: []*windowsupdate.IUpdate{{Title: "2026-12 Cumulative Update"}},
			}},
			wantValues: map[string]string{"Updates/0/Title": "2026-12 Cumulative Update"},
		},
		{
			name:      "no pending updates",
			queryFunc: queryUpdates,
			searcher:  &windowsUpdatesSearcherMock{SearchResult: &windowsupdate.ISearchResult{}},
		},
		{
			name:      "history",
			queryFunc: queryHistory,
			searcher: &windowsUpdatesSearcherMock{History: []*windowsupdate.IUpdateHistoryEntry{
				{Title: "2026-11 Cumulative Update"},
			}},
			wantValues: map[string]string{"0/Title": "2026-11 Cumulative Update"},
		},
		{
			name:      "search error",
			queryFunc: queryUpdates,
			searcher:  &windowsUpdatesSearcherMock{Err: errors.New("search failed")},
		},
		{
			name:        "searcher error",
			queryFunc:   queryHistory,
			searcherErr: errors.New("no update session"),
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			table := Table{
				logger:    zerolog.Nop(),
				queryFunc: tt.queryFunc,
				searcherFunc: func(locale string) (windowsUpdatesSearcher, string, int, error) {
					if tt.searcherErr != nil {
						return nil, locale, 0, tt.searcherErr
					}
					return tt.searcher, "1033", 1, nil
				},
			}

			rows, err := table.generate(t.Context(), tablehelpers.MockQueryContext(nil))
			require.NoError(t, err)

			if len(tt.wantValues) == 0 {
				assert.Empty(t, rows)
				return
			}
			values := make(map[string]string, len(rows))
			for _, row := range rows {
				assert.Equal(t, "1033", row["locale"])
				assert.Equal(t, "1", row["is_default"])
				values[row["fullkey"]] = row["value"]
			}
			for key, want := range tt.wantValues {
				assert.Equal(t, want, values[key], key)
			}
		})
	}
}
