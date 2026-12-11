package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/assets"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestMDMAppleAPNsSignerAWSKMS(t *testing.T) {
	ds := new(mock.Store)
	cfg := config.TestConfig()
	cfg.MDM.AppleAPNsSigner = config.AppleCASignerAWSKMS
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierFree}, SkipCreateTestUsers: true})

	// the push identity set at startup from the configuration, with a local key standing in for the KMS key
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1234),
		Subject: pkix.Name{
			CommonName: "APSP:e3b8ceac-1f18-2c8e-8a63-dd17d99435d9",
			ExtraNames: []pkix.AttributeTypeAndValue{{Type: asn1.ObjectIdentifier{0, 9, 2342, 19200300, 100, 1, 1}, Value: "com.apple.mgmt.External.e3b8ceac-1f18-2c8e-8a63-dd17d99435d9"}},
		},
		NotBefore: time.Now().Add(-time.Hour),
		NotAfter:  time.Now().Add(365 * 24 * time.Hour).Truncate(time.Second),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	id, err := assets.NewAPNSIdentity(leaf, key, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	assets.SetAPNSIdentityForTest(t, id)

	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		t.Fatalf("the MDM assets must not be read, got %v", names)
		return nil, nil
	}
	ds.InsertMDMConfigAssetsFunc = func(ctx context.Context, a []fleet.MDMConfigAsset, tx sqlx.ExtContext) error {
		t.Fatal("no MDM assets must be written")
		return nil
	}
	ds.DeleteMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName) error {
		t.Fatal("no MDM assets must be deleted")
		return nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, info *fleet.AppConfig) error {
		t.Fatal("the app config must not change")
		return nil
	}

	ctx = test.UserContext(ctx, test.UserAdmin)

	t.Run("GET /mdm/apple serves the configured certificate", func(t *testing.T) {
		got, err := svc.GetAppleMDM(ctx)
		require.NoError(t, err)
		require.Equal(t, &fleet.AppleMDM{
			CommonName:            "APSP:e3b8ceac-1f18-2c8e-8a63-dd17d99435d9",
			SerialNumber:          "1234",
			Issuer:                leaf.Issuer.CommonName,
			RenewDate:             leaf.NotAfter,
			ManagedInServerConfig: true,
		}, got)

		b, err := json.Marshal(got)
		require.NoError(t, err)
		require.Contains(t, string(b), `"managed_in_server_config":true`)
	})

	requireRefused := func(t *testing.T, err error) {
		t.Helper()
		var bre *fleet.BadRequestError
		require.ErrorAs(t, err, &bre)
		require.Contains(t, bre.Message, "managed outside Fleet")
		require.Contains(t, bre.Message, "mdm.apple_apns_signer is aws_kms")
	}

	t.Run("GET /mdm/apple/request_csr is refused", func(t *testing.T) {
		_, err := svc.GetMDMAppleCSR(ctx)
		requireRefused(t, err)
	})

	t.Run("POST /mdm/apple/apns_certificate is refused, even with the right certificate", func(t *testing.T) {
		err := svc.UploadMDMAppleAPNSCert(ctx, bytes.NewReader(leaf.Raw))
		requireRefused(t, err)
	})

	t.Run("DELETE /mdm/apple/apns_certificate (Turn off MDM) is refused", func(t *testing.T) {
		err := svc.DeleteMDMAppleAPNSCert(ctx)
		requireRefused(t, err)
	})

	t.Run("authorization is still checked first", func(t *testing.T) {
		ctx := test.UserContext(ctx, test.UserObserver)
		_, err := svc.GetMDMAppleCSR(ctx)
		checkAuthErr(t, true, err)
		err = svc.DeleteMDMAppleAPNSCert(ctx)
		checkAuthErr(t, true, err)
	})
}

func TestMDMAppleAPNsSignerDatabaseUnchanged(t *testing.T) {
	ds := new(mock.Store)
	cfg := config.TestConfig()
	cfg.Server.PrivateKey = "0123456789abcdef0123456789abcdef"
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierFree}, SkipCreateTestUsers: true})
	ctx = test.UserContext(ctx, test.UserAdmin)
	require.Nil(t, assets.ConfiguredAPNSIdentity())

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, info *fleet.AppConfig) error {
		require.False(t, info.MDM.EnabledAndConfigured)
		return nil
	}
	var deleted []fleet.MDMAssetName
	ds.DeleteMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName) error {
		deleted = names
		return nil
	}
	ds.CleanupAllHostMDMProfilesForPlatformFunc = func(ctx context.Context, platform string) error { return nil }
	ds.MarkAllPendingAppleVPPAndInHouseInstallsAsFailedFunc = func(ctx context.Context, jobName string) error { return nil }

	// Turn off MDM still deletes the push certificate and key and the CA stored in the database
	require.NoError(t, svc.DeleteMDMAppleAPNSCert(ctx))
	require.ElementsMatch(t, []fleet.MDMAssetName{fleet.MDMAssetAPNSCert, fleet.MDMAssetAPNSKey, fleet.MDMAssetCACert, fleet.MDMAssetCAKey}, deleted)

	// the CSR request still reads the stored assets, and the upload still needs the stored key
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{}, nil
	}
	ds.InsertMDMConfigAssetsFunc = func(ctx context.Context, a []fleet.MDMConfigAsset, tx sqlx.ExtContext) error {
		names := make([]fleet.MDMAssetName, 0, len(a))
		for _, asset := range a {
			names = append(names, asset.Name)
		}
		// the CSR flow is what creates the CA and the push key in database mode
		require.ElementsMatch(t, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey, fleet.MDMAssetAPNSKey}, names)
		return errors.New("stop before contacting fleetdm.com")
	}
	_, err := svc.GetMDMAppleCSR(ctx)
	require.ErrorContains(t, err, "stop before contacting fleetdm.com")
	require.True(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked)

	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return nil, newNotFoundError()
	}
	err = svc.UploadMDMAppleAPNSCert(ctx, bytes.NewReader([]byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n")))
	require.ErrorContains(t, err, "download the certificate signing request (CSR) first")
}
