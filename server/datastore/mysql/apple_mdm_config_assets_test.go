package mysql

// Tests for apple_mdm_config_assets.go. See that file for what belongs here.

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMDMAppleConfigAssets(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"TestMDMConfigAsset", testMDMConfigAsset},
		{"TestMDMConfigAssetAIProviderKey", testMDMConfigAssetAIProviderKey},
	}

	for _, c := range cases {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func testMDMConfigAsset(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	assets := []fleet.MDMConfigAsset{
		{
			Name:  fleet.MDMAssetCACert,
			Value: []byte("a"),
		},
		{
			Name:  fleet.MDMAssetCAKey,
			Value: []byte("b"),
		},
	}
	wantAssets := map[fleet.MDMAssetName]fleet.MDMConfigAsset{}
	for _, a := range assets {
		wantAssets[a.Name] = a
	}
	err := ds.InsertMDMConfigAssets(ctx, assets, nil)
	require.NoError(t, err)

	a, err := ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey}, nil)
	require.NoError(t, err)
	for key, asset := range a {
		asset.MD5Checksum = ""
		a[key] = asset
	}
	require.Equal(t, wantAssets, a)

	h, err := ds.GetAllMDMConfigAssetsHashes(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey})
	require.NoError(t, err)
	require.Len(t, h, 2)
	require.NotEmpty(t, h[fleet.MDMAssetCACert])
	require.NotEmpty(t, h[fleet.MDMAssetCAKey])

	// try to fetch an asset that doesn't exist
	var nfe fleet.NotFoundError
	a, err = ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetABMCert}, ds.writer(ctx))
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, a)

	h, err = ds.GetAllMDMConfigAssetsHashes(ctx, []fleet.MDMAssetName{fleet.MDMAssetABMCert})
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, h)

	// try to fetch a mix of assets that exist and doesn't exist
	a, err = ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetABMCert}, nil)
	require.ErrorIs(t, err, ErrPartialResult)
	require.Len(t, a, 1)

	h, err = ds.GetAllMDMConfigAssetsHashes(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetABMCert})
	require.ErrorIs(t, err, ErrPartialResult)
	require.Len(t, h, 1)
	require.NotEmpty(t, h[fleet.MDMAssetCACert])

	// Replace the assets

	newAssets := []fleet.MDMConfigAsset{
		{
			Name:  fleet.MDMAssetCACert,
			Value: []byte("c"),
		},
		{
			Name:  fleet.MDMAssetCAKey,
			Value: []byte("d"),
		},
	}

	wantNewAssets := map[fleet.MDMAssetName]fleet.MDMConfigAsset{}
	for _, a := range newAssets {
		wantNewAssets[a.Name] = a
	}

	err = ds.ReplaceMDMConfigAssets(ctx, newAssets, nil)
	require.NoError(t, err)

	a, err = ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey}, ds.reader(ctx))
	require.NoError(t, err)
	for key, asset := range a {
		asset.MD5Checksum = ""
		a[key] = asset
	}
	require.Equal(t, wantNewAssets, a)

	h, err = ds.GetAllMDMConfigAssetsHashes(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey})
	require.NoError(t, err)
	require.Len(t, h, 2)
	require.NotEmpty(t, h[fleet.MDMAssetCACert])
	require.NotEmpty(t, h[fleet.MDMAssetCAKey])

	// Soft delete the assets

	err = ds.DeleteMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey})
	require.NoError(t, err)

	a, err = ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey}, nil)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, a)

	h, err = ds.GetAllMDMConfigAssetsHashes(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey})
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, h)

	// GetAllMDMConfigAssetsByNameIncludingDeleted returns soft-deleted rows,
	// newest first, with decrypted values. Both ca_cert rows ("a", then its
	// replacement "c") are now soft-deleted.
	deleted, err := ds.GetAllMDMConfigAssetsByNameIncludingDeleted(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert})
	require.NoError(t, err)
	require.Len(t, deleted, 2)
	require.Equal(t, fleet.MDMAssetCACert, deleted[0].Name)
	require.Equal(t, []byte("c"), deleted[0].Value)
	require.Equal(t, []byte("a"), deleted[1].Value)

	// Verify that they're still in the DB. Values should be encrypted.

	type assetRow struct {
		Name         string    `db:"name"`
		Value        []byte    `db:"value"`
		DeletionUUID string    `db:"deletion_uuid"`
		DeletedAt    time.Time `db:"deleted_at"`
	}

	var ar []assetRow

	err = sqlx.SelectContext(ctx, ds.reader(ctx), &ar, "SELECT name, value, deletion_uuid, deleted_at FROM mdm_config_assets")
	require.NoError(t, err)

	require.Len(t, ar, 4)

	expected := make(map[string]fleet.MDMConfigAsset)

	for _, a := range append(assets, newAssets...) {
		expected[string(a.Value)] = a
	}

	for _, got := range ar {
		d, err := decrypt(got.Value, ds.serverPrivateKey)
		require.NoError(t, err)
		require.Equal(t, expected[string(d)].Name, fleet.MDMAssetName(got.Name))
		require.NotEmpty(t, got.Value)
		require.Equal(t, expected[string(d)].Value, d)
		require.NotEmpty(t, got.DeletionUUID)
		require.NotEmpty(t, got.DeletedAt)
	}

	// Hard delete
	err = ds.HardDeleteMDMConfigAsset(ctx, fleet.MDMAssetCACert)
	require.NoError(t, err)
	a, err = ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey}, nil)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, a)

	var result bool
	err = sqlx.GetContext(ctx, ds.reader(ctx), &result, "SELECT 1 FROM mdm_config_assets WHERE name = ?", fleet.MDMAssetCACert)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// other (non-hard deleted asset still present)
	err = sqlx.GetContext(ctx, ds.reader(ctx), &result, "SELECT 1 FROM mdm_config_assets WHERE name = ?", fleet.MDMAssetCAKey)
	require.NoError(t, err)
	assert.True(t, result)
}

func testMDMConfigAssetAIProviderKey(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	names := []fleet.MDMAssetName{fleet.MDMAssetAIProviderAPIKey}
	getKey := func() (string, error) {
		assets, err := ds.GetAllMDMConfigAssetsByName(ctx, names, nil)
		if err != nil {
			return "", err
		}
		return string(assets[fleet.MDMAssetAIProviderAPIKey].Value), nil
	}
	countRows := func(deleted bool) int {
		var n int
		where := "deleted_at IS NULL"
		if deleted {
			where = "deleted_at IS NOT NULL"
		}
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &n, "SELECT COUNT(*) FROM mdm_config_assets WHERE name = ? AND "+where, fleet.MDMAssetAIProviderAPIKey))
		return n
	}

	require.NoError(t, ds.InsertOrReplaceMDMConfigAsset(ctx, fleet.MDMConfigAsset{Name: fleet.MDMAssetAIProviderAPIKey, Value: []byte("key-1")}))
	key, err := getKey()
	require.NoError(t, err)
	require.Equal(t, "key-1", key)

	// Stored encrypted.
	var raw []byte
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &raw, "SELECT value FROM mdm_config_assets WHERE name = ? AND deleted_at IS NULL", fleet.MDMAssetAIProviderAPIKey))
	require.NotContains(t, string(raw), "key-1")

	// Replacing soft-deletes the old key.
	require.NoError(t, ds.InsertOrReplaceMDMConfigAsset(ctx, fleet.MDMConfigAsset{Name: fleet.MDMAssetAIProviderAPIKey, Value: []byte("key-2")}))
	key, err = getKey()
	require.NoError(t, err)
	require.Equal(t, "key-2", key)
	require.Equal(t, 1, countRows(false))
	require.Equal(t, 1, countRows(true))

	// After a private key change, the key can't be decrypted, which is told apart from other failures.
	privateKey := ds.serverPrivateKey
	ds.serverPrivateKey = strings.Repeat("x", len(privateKey))
	_, err = getKey()
	require.ErrorIs(t, err, fleet.ErrMDMConfigAssetUndecryptable)
	ds.serverPrivateKey = privateKey

	// Clearing soft-deletes it.
	require.NoError(t, ds.DeleteMDMConfigAssetsByName(ctx, names))
	_, err = getKey()
	require.True(t, fleet.IsNotFound(err))
	require.Equal(t, 0, countRows(false))
	require.Equal(t, 2, countRows(true))
}
