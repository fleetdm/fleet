package acmeacl

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestGetCACertificatePEM(t *testing.T) {
	ds := new(mock.Store)
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
		_ sqlx.QueryerContext,
	) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
			fleet.MDMAssetCACert: {Value: []byte("database CA")},
		}, nil
	}

	got, err := NewFleetDatastoreAdapter(ds, nil).GetCACertificatePEM(context.Background())
	require.NoError(t, err)
	require.Equal(t, []byte("database CA"), got)

	got, err = NewFleetDatastoreAdapter(ds, nil, WithCACertificate(nil)).GetCACertificatePEM(context.Background())
	require.NoError(t, err)
	require.Equal(t, []byte("database CA"), got)

	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "KMS CA"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	ds.GetAllMDMConfigAssetsByNameFuncInvoked = false
	got, err = NewFleetDatastoreAdapter(ds, nil, WithCACertificate(caCert)).GetCACertificatePEM(context.Background())
	require.NoError(t, err)
	block, rest := pem.Decode(got)
	require.Empty(t, rest)
	require.Equal(t, der, block.Bytes)
	require.False(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked)
}
