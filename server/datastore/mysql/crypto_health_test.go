package mysql

import (
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCryptoHealth(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"GetLatestNoRows", testCryptoHealthGetLatestNoRows},
		{"SaveAndGetLatest", testCryptoHealthSaveAndGetLatest},
		{"MultipleScansReturnsLatest", testCryptoHealthMultipleScansReturnsLatest},
		{"FieldsRoundTrip", testCryptoHealthFieldsRoundTrip},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(t.Context(), "DELETE FROM crypto_health_scans")
				return err
			})
			c.fn(t, ds)
		})
	}
}

func testCryptoHealthGetLatestNoRows(t *testing.T, ds *Datastore) {
	scan, err := ds.GetLatestCryptoHealthScan(t.Context())
	require.Error(t, err)
	assert.True(t, fleet.IsNotFound(err))
	assert.Nil(t, scan)
}

func testCryptoHealthSaveAndGetLatest(t *testing.T, ds *Datastore) {
	scan := &fleet.CryptoHealthScan{
		Grade:          "B",
		TotalHosts:     50,
		TotalCerts:     200,
		Expired:        0,
		ExpiringSoon30: 3,
		ExpiringSoon90: 10,
		WeakAlgorithm:  1,
		WeakKey:        0,
		SelfSigned:     5,
	}

	err := ds.SaveCryptoHealthScan(t.Context(), scan)
	require.NoError(t, err)

	got, err := ds.GetLatestCryptoHealthScan(t.Context())
	require.NoError(t, err)
	require.NotNil(t, got)

	assert.Equal(t, "B", got.Grade)
	assert.Equal(t, 50, got.TotalHosts)
	assert.Equal(t, 200, got.TotalCerts)
	assert.NotZero(t, got.ID)
	assert.False(t, got.CreatedAt.IsZero())
}

func testCryptoHealthMultipleScansReturnsLatest(t *testing.T, ds *Datastore) {
	first := &fleet.CryptoHealthScan{
		Grade:      "D",
		TotalHosts: 10,
		TotalCerts: 40,
		Expired:    4,
	}
	err := ds.SaveCryptoHealthScan(t.Context(), first)
	require.NoError(t, err)

	time.Sleep(1100 * time.Millisecond) // ensure different created_at timestamp

	second := &fleet.CryptoHealthScan{
		Grade:      "A",
		TotalHosts: 10,
		TotalCerts: 40,
		Expired:    0,
	}
	err = ds.SaveCryptoHealthScan(t.Context(), second)
	require.NoError(t, err)

	got, err := ds.GetLatestCryptoHealthScan(t.Context())
	require.NoError(t, err)

	assert.Equal(t, "A", got.Grade)
	assert.Equal(t, 0, got.Expired)
}

func testCryptoHealthFieldsRoundTrip(t *testing.T, ds *Datastore) {
	scan := &fleet.CryptoHealthScan{
		Grade:          "C",
		TotalHosts:     1234,
		TotalCerts:     5678,
		Expired:        11,
		ExpiringSoon30: 22,
		ExpiringSoon90: 33,
		WeakAlgorithm:  44,
		WeakKey:        55,
		SelfSigned:     66,
	}

	err := ds.SaveCryptoHealthScan(t.Context(), scan)
	require.NoError(t, err)

	got, err := ds.GetLatestCryptoHealthScan(t.Context())
	require.NoError(t, err)

	assert.Equal(t, scan.Grade, got.Grade)
	assert.Equal(t, scan.TotalHosts, got.TotalHosts)
	assert.Equal(t, scan.TotalCerts, got.TotalCerts)
	assert.Equal(t, scan.Expired, got.Expired)
	assert.Equal(t, scan.ExpiringSoon30, got.ExpiringSoon30)
	assert.Equal(t, scan.ExpiringSoon90, got.ExpiringSoon90)
	assert.Equal(t, scan.WeakAlgorithm, got.WeakAlgorithm)
	assert.Equal(t, scan.WeakKey, got.WeakKey)
	assert.Equal(t, scan.SelfSigned, got.SelfSigned)
	assert.NotZero(t, got.ID)
	assert.False(t, got.CreatedAt.IsZero())
}
