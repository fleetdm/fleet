package cryptohealth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// notFoundErr satisfies fleet.IsNotFound.
type notFoundErr struct{}

func (e *notFoundErr) Error() string    { return "not found" }
func (e *notFoundErr) IsNotFound() bool { return true }

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

func makeResultRow(hostID uint, cols map[string]string) *fleet.ScheduledQueryResultRow {
	data, _ := json.Marshal(cols)
	raw := json.RawMessage(data)
	return &fleet.ScheduledQueryResultRow{
		HostID:   hostID,
		Hostname: sql.NullString{String: "host", Valid: true},
		Data:     &raw,
	}
}

func TestScan_QueryExists_ResultsExist(t *testing.T) {
	ds := new(mock.Store)
	logger := discardLogger()

	ds.QueryByNameFunc = func(_ context.Context, _ *uint, name string) (*fleet.Query, error) {
		assert.Equal(t, queryName, name)
		return &fleet.Query{ID: 42}, nil
	}

	ds.QueryResultRowsFunc = func(_ context.Context, queryID uint, _ fleet.TeamFilter, _ fleet.ListOptions) ([]*fleet.ScheduledQueryResultRow, int, *fleet.PaginationMetadata, error) {
		assert.Equal(t, uint(42), queryID)
		return []*fleet.ScheduledQueryResultRow{
			makeResultRow(1, map[string]string{
				"not_valid_after":   "2099-01-01T00:00:00Z",
				"signing_algorithm": "sha256WithRSAEncryption",
				"key_algorithm":     "rsaEncryption",
				"key_strength":      "4096",
				"self_signed":       "0",
			}),
		}, 1, nil, nil
	}

	var savedScan *fleet.CryptoHealthScan
	ds.SaveCryptoHealthScanFunc = func(_ context.Context, scan *fleet.CryptoHealthScan) error {
		savedScan = scan
		return nil
	}

	err := Scan(t.Context(), ds, logger)
	require.NoError(t, err)

	require.NotNil(t, savedScan)
	assert.Equal(t, 1, savedScan.TotalHosts)
	assert.Equal(t, 1, savedScan.TotalCerts)
	assert.Equal(t, "A", savedScan.Grade)
	assert.True(t, ds.QueryByNameFuncInvoked)
	assert.True(t, ds.QueryResultRowsFuncInvoked)
	assert.True(t, ds.SaveCryptoHealthScanFuncInvoked)
}

func TestScan_QueryNotFound_CreatesQuery_NoResults(t *testing.T) {
	ds := new(mock.Store)
	logger := discardLogger()

	ds.QueryByNameFunc = func(_ context.Context, _ *uint, _ string) (*fleet.Query, error) {
		return nil, &notFoundErr{}
	}

	ds.NewQueryFunc = func(_ context.Context, q *fleet.Query, _ ...fleet.OptionalArg) (*fleet.Query, error) {
		assert.Equal(t, queryName, q.Name)
		assert.Equal(t, querySQL, q.Query)
		assert.Equal(t, uint(queryInterval), q.Interval)
		q.ID = 99
		return q, nil
	}

	ds.QueryResultRowsFunc = func(_ context.Context, queryID uint, _ fleet.TeamFilter, _ fleet.ListOptions) ([]*fleet.ScheduledQueryResultRow, int, *fleet.PaginationMetadata, error) {
		assert.Equal(t, uint(99), queryID)
		return nil, 0, nil, nil
	}

	err := Scan(t.Context(), ds, logger)
	require.NoError(t, err)

	assert.True(t, ds.NewQueryFuncInvoked)
	assert.False(t, ds.SaveCryptoHealthScanFuncInvoked)
}

func TestScan_QueryNotFound_CreatesQuery_WithResults(t *testing.T) {
	ds := new(mock.Store)
	logger := discardLogger()

	ds.QueryByNameFunc = func(_ context.Context, _ *uint, _ string) (*fleet.Query, error) {
		return nil, &notFoundErr{}
	}

	ds.NewQueryFunc = func(_ context.Context, q *fleet.Query, _ ...fleet.OptionalArg) (*fleet.Query, error) {
		q.ID = 7
		return q, nil
	}

	ds.QueryResultRowsFunc = func(_ context.Context, _ uint, _ fleet.TeamFilter, _ fleet.ListOptions) ([]*fleet.ScheduledQueryResultRow, int, *fleet.PaginationMetadata, error) {
		return []*fleet.ScheduledQueryResultRow{
			makeResultRow(1, map[string]string{
				"not_valid_after":   "2020-01-01T00:00:00Z", // expired
				"signing_algorithm": "sha1WithRSAEncryption",
				"key_algorithm":     "rsaEncryption",
				"key_strength":      "1024",
				"self_signed":       "1",
			}),
		}, 1, nil, nil
	}

	var savedScan *fleet.CryptoHealthScan
	ds.SaveCryptoHealthScanFunc = func(_ context.Context, scan *fleet.CryptoHealthScan) error {
		savedScan = scan
		return nil
	}

	err := Scan(t.Context(), ds, logger)
	require.NoError(t, err)

	require.NotNil(t, savedScan)
	assert.Equal(t, 1, savedScan.Expired)
	assert.Equal(t, 1, savedScan.WeakAlgorithm)
	assert.Equal(t, 1, savedScan.WeakKey)
	assert.Equal(t, 1, savedScan.SelfSigned)
	assert.Equal(t, "F", savedScan.Grade)
}

func TestScan_QueryByNameUnexpectedError(t *testing.T) {
	ds := new(mock.Store)
	logger := discardLogger()

	ds.QueryByNameFunc = func(_ context.Context, _ *uint, _ string) (*fleet.Query, error) {
		return nil, errors.New("database connection lost")
	}

	err := Scan(t.Context(), ds, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "lookup certificate query")
}

func TestScan_NewQueryError(t *testing.T) {
	ds := new(mock.Store)
	logger := discardLogger()

	ds.QueryByNameFunc = func(_ context.Context, _ *uint, _ string) (*fleet.Query, error) {
		return nil, &notFoundErr{}
	}

	ds.NewQueryFunc = func(_ context.Context, _ *fleet.Query, _ ...fleet.OptionalArg) (*fleet.Query, error) {
		return nil, errors.New("insert failed")
	}

	err := Scan(t.Context(), ds, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create certificate query")
}

func TestScan_QueryResultRowsError(t *testing.T) {
	ds := new(mock.Store)
	logger := discardLogger()

	ds.QueryByNameFunc = func(_ context.Context, _ *uint, _ string) (*fleet.Query, error) {
		return &fleet.Query{ID: 1}, nil
	}

	ds.QueryResultRowsFunc = func(_ context.Context, _ uint, _ fleet.TeamFilter, _ fleet.ListOptions) ([]*fleet.ScheduledQueryResultRow, int, *fleet.PaginationMetadata, error) {
		return nil, 0, nil, errors.New("query timeout")
	}

	err := Scan(t.Context(), ds, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fetch certificate query results")
}

func TestScan_MapResultsError(t *testing.T) {
	ds := new(mock.Store)
	logger := discardLogger()

	ds.QueryByNameFunc = func(_ context.Context, _ *uint, _ string) (*fleet.Query, error) {
		return &fleet.Query{ID: 1}, nil
	}

	// Return a row with invalid JSON in Data to trigger MapQueryReportResultsToRows error
	badJSON := json.RawMessage([]byte(`{invalid`))
	ds.QueryResultRowsFunc = func(_ context.Context, _ uint, _ fleet.TeamFilter, _ fleet.ListOptions) ([]*fleet.ScheduledQueryResultRow, int, *fleet.PaginationMetadata, error) {
		return []*fleet.ScheduledQueryResultRow{
			{HostID: 1, Data: &badJSON},
		}, 1, nil, nil
	}

	err := Scan(t.Context(), ds, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "map query results to rows")
}

func TestScan_SaveCryptoHealthScanError(t *testing.T) {
	ds := new(mock.Store)
	logger := discardLogger()

	ds.QueryByNameFunc = func(_ context.Context, _ *uint, _ string) (*fleet.Query, error) {
		return &fleet.Query{ID: 1}, nil
	}

	ds.QueryResultRowsFunc = func(_ context.Context, _ uint, _ fleet.TeamFilter, _ fleet.ListOptions) ([]*fleet.ScheduledQueryResultRow, int, *fleet.PaginationMetadata, error) {
		return []*fleet.ScheduledQueryResultRow{
			makeResultRow(1, map[string]string{
				"not_valid_after":   "2099-01-01T00:00:00Z",
				"signing_algorithm": "sha256",
				"key_algorithm":     "rsa",
				"key_strength":      "2048",
				"self_signed":       "0",
			}),
		}, 1, nil, nil
	}

	ds.SaveCryptoHealthScanFunc = func(_ context.Context, _ *fleet.CryptoHealthScan) error {
		return errors.New("disk full")
	}

	err := Scan(t.Context(), ds, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "save crypto health scan")
}

func TestScan_MultipleHosts_GradeCalculation(t *testing.T) {
	ds := new(mock.Store)
	logger := discardLogger()

	ds.QueryByNameFunc = func(_ context.Context, _ *uint, _ string) (*fleet.Query, error) {
		return &fleet.Query{ID: 1}, nil
	}

	ds.QueryResultRowsFunc = func(_ context.Context, _ uint, _ fleet.TeamFilter, _ fleet.ListOptions) ([]*fleet.ScheduledQueryResultRow, int, *fleet.PaginationMetadata, error) {
		rows := make([]*fleet.ScheduledQueryResultRow, 0, 100)
		// 95 healthy certs across different hosts
		for i := uint(1); i <= 95; i++ {
			rows = append(rows, makeResultRow(i, map[string]string{
				"not_valid_after":   "2099-01-01T00:00:00Z",
				"signing_algorithm": "sha256WithRSAEncryption",
				"key_algorithm":     "rsaEncryption",
				"key_strength":      "2048",
				"self_signed":       "0",
			}))
		}
		// 5 expired certs
		for i := uint(96); i <= 100; i++ {
			rows = append(rows, makeResultRow(i, map[string]string{
				"not_valid_after":   "2020-01-01T00:00:00Z",
				"signing_algorithm": "sha256WithRSAEncryption",
				"key_algorithm":     "rsaEncryption",
				"key_strength":      "2048",
				"self_signed":       "0",
			}))
		}
		return rows, len(rows), nil, nil
	}

	var savedScan *fleet.CryptoHealthScan
	ds.SaveCryptoHealthScanFunc = func(_ context.Context, scan *fleet.CryptoHealthScan) error {
		savedScan = scan
		return nil
	}

	err := Scan(t.Context(), ds, logger)
	require.NoError(t, err)

	require.NotNil(t, savedScan)
	assert.Equal(t, 100, savedScan.TotalHosts)
	assert.Equal(t, 100, savedScan.TotalCerts)
	assert.Equal(t, 5, savedScan.Expired)
	assert.Equal(t, "F", savedScan.Grade) // 5% expired => F
}

func TestScan_NilDataRows_Skipped(t *testing.T) {
	ds := new(mock.Store)
	logger := discardLogger()

	ds.QueryByNameFunc = func(_ context.Context, _ *uint, _ string) (*fleet.Query, error) {
		return &fleet.Query{ID: 1}, nil
	}

	// MapQueryReportResultsToRows skips rows with nil Data
	ds.QueryResultRowsFunc = func(_ context.Context, _ uint, _ fleet.TeamFilter, _ fleet.ListOptions) ([]*fleet.ScheduledQueryResultRow, int, *fleet.PaginationMetadata, error) {
		return []*fleet.ScheduledQueryResultRow{
			{HostID: 1, Data: nil},
			makeResultRow(2, map[string]string{
				"not_valid_after":   "2099-01-01T00:00:00Z",
				"signing_algorithm": "sha256",
				"key_algorithm":     "rsa",
				"key_strength":      "2048",
				"self_signed":       "0",
			}),
		}, 2, nil, nil
	}

	var savedScan *fleet.CryptoHealthScan
	ds.SaveCryptoHealthScanFunc = func(_ context.Context, scan *fleet.CryptoHealthScan) error {
		savedScan = scan
		return nil
	}

	err := Scan(t.Context(), ds, logger)
	require.NoError(t, err)

	require.NotNil(t, savedScan)
	assert.Equal(t, 1, savedScan.TotalHosts)
	assert.Equal(t, 1, savedScan.TotalCerts)
}

func TestAdminFilter(t *testing.T) {
	f := adminFilter()
	require.NotNil(t, f.User)
	require.NotNil(t, f.User.GlobalRole)
	assert.Equal(t, fleet.RoleAdmin, *f.User.GlobalRole)
}
