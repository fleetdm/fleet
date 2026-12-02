package main

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"log/slog"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/fleetdm/fleet/v4/pkg/certificate"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/assets"
	"github.com/fleetdm/fleet/v4/server/mdm/crypto/awskms"
	"github.com/fleetdm/fleet/v4/server/mdm/crypto/awskms/awskmstest"
	"github.com/fleetdm/fleet/v4/server/mock"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

const (
	testAPNsKeyARN = "arn:aws:kms:us-east-1:111122223333:key/5678abcd-12ab-34cd-56ef-1234567890ab"
	testAPNsTopic  = "com.apple.mgmt.External.e3b8ceac-1f18-2c8e-8a63-dd17d99435d9"
)

// testAPNsPushCertPEM returns a PEM-encoded push certificate for pub with the APNs topic uid, valid from notBefore to notAfter.
func testAPNsPushCertPEM(t *testing.T, pub crypto.PublicKey, uid string, notBefore, notAfter time.Time) string {
	issuerKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	issuer := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test push CA"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		Subject: pkix.Name{
			CommonName: "APSP:" + uid,
			ExtraNames: []pkix.AttributeTypeAndValue{{Type: asn1.ObjectIdentifier{0, 9, 2342, 19200300, 100, 1, 1}, Value: uid}},
		},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, issuer, pub, issuerKey)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// useFakeAPNsKMS makes initAppleMDMAPNsIdentity use the fake KMS client for the duration of the test, and clears the push identity afterwards.
func useFakeAPNsKMS(t *testing.T, client *awskmstest.Client) {
	prev := newAppleAPNsKMSSigner
	newAppleAPNsKMSSigner = func(ctx context.Context, cfg *config.AppleKMSSigner) (crypto.Signer, error) {
		require.Equal(t, testAPNsKeyARN, cfg.KeyARN)
		return awskms.New(ctx, client, cfg.KeyARN)
	}
	t.Cleanup(func() { newAppleAPNsKMSSigner = prev })
	assets.SetAPNSIdentityForTest(t, nil)
}

type cantSignClient struct{ *awskmstest.Client }

func (c cantSignClient) Sign(context.Context, *kms.SignInput, ...func(*kms.Options)) (*kms.SignOutput, error) {
	return nil, errors.New("AccessDeniedException: not authorized to perform kms:Sign")
}

// apnsFatalRecorder records initFatal calls instead of exiting.
type apnsFatalRecorder struct {
	err error
	msg string
}

func (f *apnsFatalRecorder) fatal(err error, msg string) {
	if f.err == nil {
		f.err, f.msg = err, msg
	}
}

func kmsAPNsConfig(certPEM string) *config.MDMConfig {
	return &config.MDMConfig{
		AppleAPNsSigner:          config.AppleCASignerAWSKMS,
		AppleAPNsSignerKMSKeyARN: testAPNsKeyARN,
		AppleAPNsSignerCertBytes: certPEM,
	}
}

func apnsCertNotFoundStore() *mock.Store {
	ds := new(mock.Store)
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return nil, notFoundErr{}
	}
	return ds
}

func TestInitAppleMDMAPNsIdentity(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	validPEM := testAPNsPushCertPEM(t, key.Public(), testAPNsTopic, now.Add(-time.Hour), now.Add(300*24*time.Hour))

	t.Run("database signer does nothing", func(t *testing.T) {
		prev := newAppleAPNsKMSSigner
		newAppleAPNsKMSSigner = func(context.Context, *config.AppleKMSSigner) (crypto.Signer, error) {
			t.Fatal("KMS must not be used with the database signer")
			return nil, nil
		}
		t.Cleanup(func() { newAppleAPNsKMSSigner = prev })
		assets.SetAPNSIdentityForTest(t, nil)

		ds := new(mock.Store)
		var f apnsFatalRecorder
		initAppleMDMAPNsIdentity(ctx, &config.MDMConfig{}, ds, discardLogger(), f.fatal)
		require.NoError(t, f.err)
		require.Nil(t, assets.ConfiguredAPNSIdentity())
		require.False(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked)
	})

	t.Run("aws_kms sets the identity after a test signature", func(t *testing.T) {
		client := awskmstest.NewClient(testAPNsKeyARN, key)
		useFakeAPNsKMS(t, client)

		var logs strings.Builder
		var f apnsFatalRecorder
		initAppleMDMAPNsIdentity(ctx, kmsAPNsConfig(validPEM), apnsCertNotFoundStore(), slog.New(slog.NewTextHandler(&logs, nil)), f.fatal)
		require.NoError(t, f.err)
		id := assets.ConfiguredAPNSIdentity()
		require.NotNil(t, id)
		require.Equal(t, testAPNsTopic, id.Topic())
		require.Equal(t, 1, client.SignCalls, "one test signature at startup")
		require.NotContains(t, logs.String(), "level=WARN")
		require.NotContains(t, logs.String(), "level=ERROR")

		topic, err := apple_mdm.MDMPushCertTopic(ctx, new(mock.Store))
		require.NoError(t, err)
		require.Equal(t, testAPNsTopic, topic)
	})

	fatalCases := []struct {
		name   string
		client func() awskms.Client
		cert   string
		err    string
	}{
		{
			name:   "certificate for another key",
			client: func() awskms.Client { return awskmstest.NewClient(testAPNsKeyARN, mustRSAKey(t)) },
			cert:   validPEM,
			err:    "does not match the signer's public key",
		},
		{
			name: "KMS key that isn't a signing key",
			client: func() awskms.Client {
				c := awskmstest.NewClient(testAPNsKeyARN, key)
				c.KeyUsage = "ENCRYPT_DECRYPT"
				return c
			},
			cert: validPEM,
			err:  "SIGN_VERIFY is required",
		},
		{
			name:   "ECDSA key",
			client: func() awskms.Client { return awskmstest.NewClient(testAPNsKeyARN, mustP256Key(t)) },
			err:    "Apple push certificates have RSA keys",
		},
		{
			name:   "no kms:Sign permission",
			client: func() awskms.Client { return cantSignClient{awskmstest.NewClient(testAPNsKeyARN, key)} },
			cert:   validPEM,
			err:    "kms:Sign",
		},
	}
	for _, tc := range fatalCases {
		t.Run(tc.name, func(t *testing.T) {
			client := tc.client()
			prev := newAppleAPNsKMSSigner
			newAppleAPNsKMSSigner = func(ctx context.Context, cfg *config.AppleKMSSigner) (crypto.Signer, error) {
				return awskms.New(ctx, client, cfg.KeyARN)
			}
			t.Cleanup(func() { newAppleAPNsKMSSigner = prev })
			assets.SetAPNSIdentityForTest(t, nil)

			cert := tc.cert
			if cert == "" {
				// a certificate for the KMS key itself
				out, err := client.GetPublicKey(ctx, &kms.GetPublicKeyInput{KeyId: aws.String(testAPNsKeyARN)})
				require.NoError(t, err)
				pub, err := x509.ParsePKIXPublicKey(out.PublicKey)
				require.NoError(t, err)
				cert = testAPNsPushCertPEM(t, pub, testAPNsTopic, now.Add(-time.Hour), now.Add(300*24*time.Hour))
			}

			var f apnsFatalRecorder
			initAppleMDMAPNsIdentity(ctx, kmsAPNsConfig(cert), apnsCertNotFoundStore(), discardLogger(), f.fatal)
			require.ErrorContains(t, f.err, tc.err)
			require.Equal(t, "initialize Apple MDM APNs identity in AWS KMS", f.msg)
			require.Nil(t, assets.ConfiguredAPNSIdentity())
		})
	}

	t.Run("bad topic", func(t *testing.T) {
		useFakeAPNsKMS(t, awskmstest.NewClient(testAPNsKeyARN, key))
		var f apnsFatalRecorder
		cert := testAPNsPushCertPEM(t, key.Public(), "com.example.push", now.Add(-time.Hour), now.Add(300*24*time.Hour))
		initAppleMDMAPNsIdentity(ctx, kmsAPNsConfig(cert), apnsCertNotFoundStore(), discardLogger(), f.fatal)
		require.ErrorContains(t, f.err, "invalid APNs Topic")
		require.Equal(t, "Apple MDM APNs configuration", f.msg)
		require.Nil(t, assets.ConfiguredAPNSIdentity())
	})

	t.Run("expired certificate only logs an error", func(t *testing.T) {
		useFakeAPNsKMS(t, awskmstest.NewClient(testAPNsKeyARN, key))
		cert := testAPNsPushCertPEM(t, key.Public(), testAPNsTopic, now.Add(-400*24*time.Hour), now.Add(-24*time.Hour))
		var logs strings.Builder
		var f apnsFatalRecorder
		initAppleMDMAPNsIdentity(ctx, kmsAPNsConfig(cert), apnsCertNotFoundStore(), slog.New(slog.NewTextHandler(&logs, nil)), f.fatal)
		require.NoError(t, f.err)
		require.NotNil(t, assets.ConfiguredAPNSIdentity())
		require.Contains(t, logs.String(), "level=ERROR")
		require.Contains(t, logs.String(), "has expired")
	})

	t.Run("certificate that expires soon logs a warning", func(t *testing.T) {
		useFakeAPNsKMS(t, awskmstest.NewClient(testAPNsKeyARN, key))
		cert := testAPNsPushCertPEM(t, key.Public(), testAPNsTopic, now.Add(-300*24*time.Hour), now.Add(10*24*time.Hour))
		var logs strings.Builder
		var f apnsFatalRecorder
		initAppleMDMAPNsIdentity(ctx, kmsAPNsConfig(cert), apnsCertNotFoundStore(), slog.New(slog.NewTextHandler(&logs, nil)), f.fatal)
		require.NoError(t, f.err)
		require.Contains(t, logs.String(), "level=WARN")
		require.Contains(t, logs.String(), "expires soon")
	})

	for _, tc := range []struct {
		name, storedTopic, level, msg string
	}{
		{"stored certificate with the same topic warns to delete it", testAPNsTopic, "level=WARN", "second, exportable copy of the push identity: delete the apns_cert and apns_key rows"},
		{"stored certificate with another topic logs an error", "com.apple.mgmt.External.00000000-0000-0000-0000-000000000000", "level=ERROR", "different topic"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useFakeAPNsKMS(t, awskmstest.NewClient(testAPNsKeyARN, key))
			stored := testAPNsPushCertPEM(t, mustRSAKey(t).Public(), tc.storedTopic, now.Add(-time.Hour), now.Add(time.Hour))
			ds := new(mock.Store)
			ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
				require.Equal(t, []fleet.MDMAssetName{fleet.MDMAssetAPNSCert}, names)
				return map[fleet.MDMAssetName]fleet.MDMConfigAsset{fleet.MDMAssetAPNSCert: {Value: []byte(stored)}}, nil
			}
			var logs strings.Builder
			var f apnsFatalRecorder
			initAppleMDMAPNsIdentity(ctx, kmsAPNsConfig(validPEM), ds, slog.New(slog.NewTextHandler(&logs, nil)), f.fatal)
			require.NoError(t, f.err)
			require.Contains(t, logs.String(), tc.level+` msg="the APNs certificate stored in the database`)
			require.Contains(t, logs.String(), tc.msg)
		})
	}
}

func mustRSAKey(t *testing.T) *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return key
}

func mustP256Key(t *testing.T) *ecdsa.PrivateKey {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return key
}

var errDuplicateCA = &mysqldriver.MySQLError{Number: 1062, Message: "Duplicate entry 'ca_cert-' for key 'idx_mdm_config_assets_name_deletion_uuid'"}

func TestEnsureAppleMDMDatabaseCA(t *testing.T) {
	ctx := context.Background()
	kmsCfg := config.FleetConfig{
		Server: config.ServerConfig{PrivateKey: validPrivateKey},
		MDM:    *kmsAPNsConfig("unused"),
	}

	t.Run("database signer does nothing", func(t *testing.T) {
		ds := new(mock.Store)
		var f apnsFatalRecorder
		ensureAppleMDMDatabaseCA(ctx, config.FleetConfig{Server: config.ServerConfig{PrivateKey: validPrivateKey}}, ds, discardLogger(), f.fatal)
		require.NoError(t, f.err)
		require.False(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked)
		require.False(t, ds.InsertMDMConfigAssetsFuncInvoked)
	})

	t.Run("creates the CA when it's missing", func(t *testing.T) {
		ds := apnsCertNotFoundStore()
		var inserted []fleet.MDMConfigAsset
		ds.InsertMDMConfigAssetsFunc = func(ctx context.Context, a []fleet.MDMConfigAsset, tx sqlx.ExtContext) error {
			inserted = a
			return nil
		}
		var f apnsFatalRecorder
		ensureAppleMDMDatabaseCA(ctx, kmsCfg, ds, discardLogger(), f.fatal)
		require.NoError(t, f.err)
		require.Len(t, inserted, 2)
		byName := map[fleet.MDMAssetName][]byte{}
		for _, a := range inserted {
			byName[a.Name] = a.Value
		}
		require.Contains(t, byName, fleet.MDMAssetCACert)
		require.Contains(t, byName, fleet.MDMAssetCAKey)

		// the same kind of CA as the CSR flow creates: an RSA CA whose key matches
		ca, err := certificate.FirstCertificateFromPEM(byName[fleet.MDMAssetCACert])
		require.NoError(t, err)
		require.True(t, ca.IsCA)
		block, _ := pem.Decode(byName[fleet.MDMAssetCAKey])
		require.NotNil(t, block)
		caKey, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		require.NoError(t, err)
		require.True(t, caKey.PublicKey.Equal(ca.PublicKey))
	})

	t.Run("existing CA is kept", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetAllMDMConfigAssetsByNameFunc = assetsPresentFunc()
		var f apnsFatalRecorder
		ensureAppleMDMDatabaseCA(ctx, kmsCfg, ds, discardLogger(), f.fatal)
		require.NoError(t, f.err)
		require.True(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked)
		require.False(t, ds.InsertMDMConfigAssetsFuncInvoked)
	})

	t.Run("another instance creating it first is fine", func(t *testing.T) {
		ds := apnsCertNotFoundStore()
		ds.InsertMDMConfigAssetsFunc = func(ctx context.Context, a []fleet.MDMConfigAsset, tx sqlx.ExtContext) error {
			return errDuplicateCA
		}
		var f apnsFatalRecorder
		ensureAppleMDMDatabaseCA(ctx, kmsCfg, ds, discardLogger(), f.fatal)
		require.NoError(t, f.err)
		require.True(t, ds.InsertMDMConfigAssetsFuncInvoked)
	})

	t.Run("half a CA is fatal", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			return nil, mysql.ErrPartialResult
		}
		var f apnsFatalRecorder
		ensureAppleMDMDatabaseCA(ctx, kmsCfg, ds, discardLogger(), f.fatal)
		require.ErrorIs(t, f.err, mysql.ErrPartialResult)
		require.False(t, ds.InsertMDMConfigAssetsFuncInvoked)
	})

	t.Run("insert errors are fatal", func(t *testing.T) {
		ds := apnsCertNotFoundStore()
		ds.InsertMDMConfigAssetsFunc = func(ctx context.Context, a []fleet.MDMConfigAsset, tx sqlx.ExtContext) error {
			return errors.New("connection refused")
		}
		var f apnsFatalRecorder
		ensureAppleMDMDatabaseCA(ctx, kmsCfg, ds, discardLogger(), f.fatal)
		require.ErrorContains(t, f.err, "connection refused")
	})
}

func TestReconcileAppleMDMAPNsAndSCEPAssetsAPNsSigner(t *testing.T) {
	ctx := context.Background()
	caCert, caKey, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)
	scep := config.MDMConfig{
		AppleSCEPCertBytes: string(certificate.EncodeCertPEM(caCert)),
		AppleSCEPKeyBytes:  string(certificate.EncodePrivateKeyPEM(caKey)),
	}

	t.Run("aws_kms imports SCEP on its own and never touches APNs assets", func(t *testing.T) {
		mdmCfg := scep
		mdmCfg.AppleAPNsSigner = config.AppleCASignerAWSKMS
		ds := new(mock.Store)
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			require.NotContains(t, names, fleet.MDMAssetAPNSCert)
			require.NotContains(t, names, fleet.MDMAssetAPNSKey)
			return nil, notFoundErr{}
		}
		var inserted []fleet.MDMAssetName
		ds.InsertMDMConfigAssetsFunc = func(ctx context.Context, a []fleet.MDMConfigAsset, tx sqlx.ExtContext) error {
			for _, asset := range a {
				inserted = append(inserted, asset.Name)
			}
			return nil
		}
		var f apnsFatalRecorder
		reconcileAppleMDMAPNsAndSCEPAssets(ctx, config.FleetConfig{Server: config.ServerConfig{PrivateKey: validPrivateKey}, MDM: mdmCfg}, ds, discardLogger(), f.fatal)
		require.NoError(t, f.err)
		require.ElementsMatch(t, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey}, inserted)
	})

	t.Run("database signer still requires APNs with SCEP", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			return nil, notFoundErr{}
		}
		var f apnsFatalRecorder
		reconcileAppleMDMAPNsAndSCEPAssets(ctx, config.FleetConfig{Server: config.ServerConfig{PrivateKey: validPrivateKey}, MDM: scep}, ds, discardLogger(), f.fatal)
		require.ErrorContains(t, f.err, "Apple APNs MDM configuration must be provided when Apple SCEP is provided")
	})
}

func TestAppleMDMEnabledAssets(t *testing.T) {
	require.Equal(t, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey, fleet.MDMAssetAPNSKey, fleet.MDMAssetAPNSCert},
		appleMDMEnabledAssets(config.MDMConfig{}))
	require.Equal(t, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey, fleet.MDMAssetAPNSKey, fleet.MDMAssetAPNSCert},
		appleMDMEnabledAssets(config.MDMConfig{AppleAPNsSigner: config.AppleCASignerDatabase}))
	require.Equal(t, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey},
		appleMDMEnabledAssets(config.MDMConfig{AppleAPNsSigner: config.AppleCASignerAWSKMS}))
}

/*
TestAppleMDMEnabledAndConfigured checks which database the startup check of mdm.enabled_and_configured reads. The mock plays a read replica that hasn't caught up with the CA that ensureAppleMDMDatabaseCA just created on the primary: the assets are only found when the primary is required.

With aws_kms the check reads the primary, so Apple MDM is on. With the default database signer it reads the way it did before the setting existed.
*/
func TestAppleMDMEnabledAndConfigured(t *testing.T) {
	ctx := context.Background()
	laggingReplicaStore := func(wantNames []fleet.MDMAssetName) *mock.Store {
		ds := new(mock.Store)
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			require.Equal(t, wantNames, names)
			if !ctxdb.IsPrimaryRequired(ctx) {
				return nil, notFoundErr{}
			}
			ret := make(map[fleet.MDMAssetName]fleet.MDMConfigAsset, len(names))
			for _, name := range names {
				ret[name] = fleet.MDMConfigAsset{Name: name, Value: []byte("value")}
			}
			return ret, nil
		}
		return ds
	}

	t.Run("aws_kms reads the primary", func(t *testing.T) {
		ds := laggingReplicaStore([]fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey})
		ok, err := appleMDMEnabledAndConfigured(ctx, ds, config.MDMConfig{AppleAPNsSigner: config.AppleCASignerAWSKMS})
		require.NoError(t, err)
		require.True(t, ok)
		require.True(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked)
	})

	t.Run("database reads as before", func(t *testing.T) {
		ds := laggingReplicaStore([]fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey, fleet.MDMAssetAPNSKey, fleet.MDMAssetAPNSCert})
		ok, err := appleMDMEnabledAndConfigured(ctx, ds, config.MDMConfig{})
		require.NoError(t, err)
		require.False(t, ok)
		require.True(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked)
	})

	t.Run("aws_kms without the CA", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			require.True(t, ctxdb.IsPrimaryRequired(ctx))
			return nil, notFoundErr{}
		}
		ok, err := appleMDMEnabledAndConfigured(ctx, ds, config.MDMConfig{AppleAPNsSigner: config.AppleCASignerAWSKMS})
		require.NoError(t, err)
		require.False(t, ok)
	})
}
