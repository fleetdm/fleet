package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"encoding/pem"
	"log/slog"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	mdmcrypto "github.com/fleetdm/fleet/v4/server/mdm/crypto"

	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// validPrivateKey is a 32-byte string used to satisfy the server private-key
// length requirement in reconciliation tests.
var validPrivateKey = strings.Repeat("x", 32)

// assetsPresentFunc returns a GetAllMDMConfigAssetsByNameFunc that reports the
// requested assets as already stored.
func assetsPresentFunc() mock.GetAllMDMConfigAssetsByNameFunc {
	return func(ctx context.Context, n []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{}, nil
	}
}

// notFoundErr is a minimal error that satisfies fleet.IsNotFound.
type notFoundErr struct{}

func (notFoundErr) Error() string    { return "not found" }
func (notFoundErr) IsNotFound() bool { return true }

func discardLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

func TestInitAppleMDMPushService_DevModeReturnsNopPusher(t *testing.T) {
	// SetOverride enables dev mode and registers cleanup via t.
	dev_mode.SetOverride("FLEET_DEV_MDM_APPLE_DISABLE_PUSH", "1", t)

	pusher := initAppleMDMPushService(nil, 30*24*time.Hour, discardLogger())
	require.IsType(t, nopPusher{}, pusher)
}

func TestInitAppleMDMPushService_DevModeCustomPushServerURL(t *testing.T) {
	// SetOverride enables dev mode and registers cleanup via t.
	dev_mode.SetOverride("FLEET_DEV_MDM_APPLE_PUSH_SERVER_URL", "http://localhost:8378", t)

	pusher := initAppleMDMPushService(nil, 30*24*time.Hour, discardLogger())
	require.IsType(t, &apple_mdm.RetryingPusher{}, pusher)
	t.Cleanup(pusher.(*apple_mdm.RetryingPusher).Stop)
}

func TestInitAppleMDMPushService_ZeroExpirationWarnsAndDegrades(t *testing.T) {
	var buf strings.Builder
	logger := slog.New(slog.NewTextHandler(&buf, nil))

	pusher := initAppleMDMPushService(nil, 0, logger)
	require.IsType(t, &apple_mdm.RetryingPusher{}, pusher)
	t.Cleanup(pusher.(*apple_mdm.RetryingPusher).Stop)
	require.Contains(t, buf.String(), "apple_apns_push_expiration")
	require.Contains(t, buf.String(), "level=WARN")
}

func TestCheckMDMAssetsExist(t *testing.T) {
	names := []fleet.MDMAssetName{fleet.MDMAssetAPNSCert, fleet.MDMAssetAPNSKey}

	t.Run("assets present returns true", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, n []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			return map[fleet.MDMAssetName]fleet.MDMConfigAsset{}, nil
		}
		found, err := checkMDMAssetsExist(context.Background(), ds, names)
		require.NoError(t, err)
		require.True(t, found)
	})

	t.Run("not found returns false without error", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, n []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			return nil, notFoundErr{}
		}
		found, err := checkMDMAssetsExist(context.Background(), ds, names)
		require.NoError(t, err)
		require.False(t, found)
	})

	t.Run("partial result returns false without error", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, n []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			return nil, mysql.ErrPartialResult
		}
		found, err := checkMDMAssetsExist(context.Background(), ds, names)
		require.NoError(t, err)
		require.False(t, found)
	})

	t.Run("other error is surfaced", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, n []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			return nil, sql.ErrConnDone
		}
		found, err := checkMDMAssetsExist(context.Background(), ds, names)
		require.Error(t, err)
		require.False(t, found)
	})
}

func TestReconcileAppleMDMAPNsAndSCEPAssets(t *testing.T) {
	t.Run("neither APNs nor SCEP set is a no-op", func(t *testing.T) {
		ds := new(mock.Store)
		called := false
		reconcileAppleMDMAPNsAndSCEPAssets(context.Background(), config.FleetConfig{}, ds, discardLogger(),
			func(err error, msg string) { called = true })
		require.False(t, called, "initFatal must not be called when neither is configured")
		require.False(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked, "datastore must not be touched")
	})

	t.Run("configured without server private key fails fast", func(t *testing.T) {
		ds := new(mock.Store)
		cfg := config.FleetConfig{
			MDM: config.MDMConfig{AppleAPNsCert: "apns.cert"},
		}
		called := false
		reconcileAppleMDMAPNsAndSCEPAssets(context.Background(), cfg, ds, discardLogger(),
			func(err error, msg string) { called = true })
		require.True(t, called, "initFatal must be called when private key is missing")
		require.False(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked, "must fail before touching datastore")
	})

	t.Run("assets already present skips insert", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetAllMDMConfigAssetsByNameFunc = assetsPresentFunc()
		cfg := config.FleetConfig{
			Server: config.ServerConfig{PrivateKey: validPrivateKey},
			MDM:    config.MDMConfig{AppleAPNsCert: "apns.cert", AppleSCEPCert: "scep.cert"},
		}
		called := false
		reconcileAppleMDMAPNsAndSCEPAssets(context.Background(), cfg, ds, discardLogger(),
			func(err error, msg string) { called = true })
		require.False(t, called)
		require.True(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked, "datastore is checked")
		require.False(t, ds.InsertMDMConfigAssetsFuncInvoked, "insert is skipped when assets exist")
	})
}

func TestReconcileAppleMDMABMAssets(t *testing.T) {
	t.Run("ABM not set is a no-op", func(t *testing.T) {
		ds := new(mock.Store)
		called := false
		reconcileAppleMDMABMAssets(context.Background(), config.FleetConfig{}, ds, discardLogger(),
			func(err error, msg string) { called = true })
		require.False(t, called)
		require.False(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked)
	})

	t.Run("ABM set without server private key fails fast", func(t *testing.T) {
		ds := new(mock.Store)
		cfg := config.FleetConfig{
			MDM: config.MDMConfig{AppleBMCert: "abm.cert"},
		}
		called := false
		reconcileAppleMDMABMAssets(context.Background(), cfg, ds, discardLogger(),
			func(err error, msg string) { called = true })
		require.True(t, called)
		require.False(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked)
	})
}

func TestCheckSilentMigrationEnrollmentProfile(t *testing.T) {
	const static = "static-challenge"
	ds := new(mock.Store)
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{fleet.MDMAssetSCEPChallenge: {Value: []byte(static)}}, nil
	}
	check := func(t *testing.T, profile *string) string {
		if profile != nil {
			t.Setenv("FLEET_SILENT_MIGRATION_ENROLLMENT_PROFILE", base64.StdEncoding.EncodeToString([]byte(*profile)))
		}
		var logs strings.Builder
		checkSilentMigrationEnrollmentProfile(t.Context(), ds, slog.New(slog.NewTextHandler(&logs, nil)))
		return logs.String()
	}

	profileWith := func(challenge string) *string {
		return new(`<plist version="1.0"><dict><key>PayloadContent</key><array><dict>
<key>PayloadType</key><string>com.apple.security.scep</string>
<key>PayloadContent</key><dict><key>Challenge</key><string>` + challenge + `</string></dict>
</dict></array></dict></plist>`)
	}

	require.Empty(t, check(t, nil))
	require.Empty(t, check(t, profileWith(fleet.FleetVarSilentMigrationSCEPChallenge.WithPrefix())))
	require.Empty(t, check(t, profileWith(static)))
	require.Contains(t, check(t, profileWith("other")), "level=ERROR")
}

// testECDSACA returns a self-signed CA certificate with an ECDSA key, PEM-encoded, with its PKCS #8 key, and the parsed certificate and key.
func testECDSACA(t *testing.T) (certPEM, keyPEM []byte, cert *x509.Certificate, key *ecdsa.PrivateKey) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ECDSA CA"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	require.NoError(t, err)
	cert, err = x509.ParseCertificate(der)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), cert, key
}

func TestCheckAppleMDMCASCEP(t *testing.T) {
	certPEM, keyPEM, cert, key := testECDSACA(t)
	// A CA whose signer isn't an RSA key held by Fleet, like the aws_kms CA.
	kmsCA, err := mdmcrypto.NewStaticCA(cert, key)
	require.NoError(t, err)

	ecdsaDBStore := new(mock.Store)
	ecdsaDBStore.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
			fleet.MDMAssetCACert: {Value: certPEM},
			fleet.MDMAssetCAKey:  {Value: keyPEM},
		}, nil
	}
	missingDBStore := new(mock.Store)
	missingDBStore.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return nil, notFoundErr{}
	}

	scepOff := fleet.MDM{AppleRequireHardwareAttestation: true, OnlyAllowAppleBusinessEnrollment: true}
	scepOffRequireACME := fleet.MDM{AppleRequireHardwareAttestation: true, AppleRequireACME: true}
	const settings = "Turn on mdm.apple_require_hardware_attestation and either mdm.apple_require_acme or mdm.only_allow_apple_business_enrollment"
	const acmeOnly = "Hosts that can't attest (such as Intel Macs) can then enroll and renew only if mdm.apple_allow_unattested_acme is also on"

	for _, c := range []struct {
		desc     string
		ca       mdmcrypto.CA
		appMDM   fleet.MDM
		wantWarn string
		wantInfo string
	}{
		{desc: "aws_kms CA with SCEP on", ca: kmsCA, wantWarn: "the Apple MDM CA is in AWS KMS"},
		{desc: "aws_kms CA with only hardware attestation", ca: kmsCA, appMDM: fleet.MDM{AppleRequireHardwareAttestation: true}, wantWarn: "the Apple MDM CA is in AWS KMS"},
		{desc: "aws_kms CA with only Apple Business enrollment", ca: kmsCA, appMDM: fleet.MDM{OnlyAllowAppleBusinessEnrollment: true}, wantWarn: "the Apple MDM CA is in AWS KMS"},
		{desc: "aws_kms CA with only apple_require_acme", ca: kmsCA, appMDM: fleet.MDM{AppleRequireACME: true}, wantWarn: "the Apple MDM CA is in AWS KMS"},
		{desc: "aws_kms CA with SCEP off", ca: kmsCA, appMDM: scepOff, wantInfo: "SCEP enrollment is disabled because the Apple MDM CA is in AWS KMS"},
		{desc: "aws_kms CA with SCEP off by apple_require_acme", ca: kmsCA, appMDM: scepOffRequireACME, wantInfo: "SCEP enrollment is disabled because the Apple MDM CA is in AWS KMS"},
		{desc: "ECDSA database CA with SCEP on", ca: mdmcrypto.NewDatastoreCA(ecdsaDBStore), wantWarn: "the Apple MDM CA stored in the database does not have an RSA key"},
		{desc: "ECDSA database CA with SCEP off", ca: mdmcrypto.NewDatastoreCA(ecdsaDBStore), appMDM: scepOff, wantInfo: "does not have an RSA key"},
		{desc: "database CA not created yet", ca: mdmcrypto.NewDatastoreCA(missingDBStore)},
	} {
		t.Run(c.desc, func(t *testing.T) {
			var logs strings.Builder
			checkAppleMDMCASCEP(t.Context(), c.ca, &fleet.AppConfig{MDM: c.appMDM}, slog.New(slog.NewTextHandler(&logs, nil)))
			switch {
			case c.wantWarn != "":
				require.Contains(t, logs.String(), "level=WARN")
				require.Contains(t, logs.String(), c.wantWarn)
				require.Contains(t, logs.String(), settings)
				require.Contains(t, logs.String(), acmeOnly)
			case c.wantInfo != "":
				require.Contains(t, logs.String(), "level=INFO")
				require.Contains(t, logs.String(), c.wantInfo)
				require.NotContains(t, logs.String(), "level=WARN")
			default:
				require.Empty(t, logs.String())
			}
		})
	}
}

func TestCheckAppleMDMKMSCertExpiry(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		desc      string
		notBefore time.Time
		notAfter  time.Time
		wantLevel string
		wantMsg   string
	}{
		{desc: "valid", notBefore: now.Add(-time.Hour), notAfter: now.Add(365 * 24 * time.Hour)},
		{desc: "expired", notBefore: now.Add(-48 * time.Hour), notAfter: now.Add(-time.Hour), wantLevel: "level=ERROR", wantMsg: "has expired, impact until Fleet is restarted with a renewed certificate"},
		{desc: "expires soon", notBefore: now.Add(-time.Hour), notAfter: now.Add(7 * 24 * time.Hour), wantLevel: "level=WARN", wantMsg: "expires soon"},
		{desc: "not valid yet", notBefore: now.Add(time.Hour), notAfter: now.Add(365 * 24 * time.Hour), wantLevel: "level=ERROR", wantMsg: "is not valid yet, impact until it is"},
	} {
		t.Run(c.desc, func(t *testing.T) {
			var logs strings.Builder
			cert := &x509.Certificate{NotBefore: c.notBefore, NotAfter: c.notAfter}
			checkAppleMDMKMSCertExpiry(t.Context(), cert, now, slog.New(slog.NewTextHandler(&logs, nil)), "Apple MDM CA", "mdm.apple_ca_cert", "impact")
			if c.wantLevel == "" {
				require.Empty(t, logs.String())
				return
			}
			require.Contains(t, logs.String(), c.wantLevel)
			require.Contains(t, logs.String(), "Apple MDM CA certificate (mdm.apple_ca_cert) "+c.wantMsg)
		})
	}
}
