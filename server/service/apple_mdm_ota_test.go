package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// newOTATestSigner returns a certificate issued by ca, carrying binding unless it's nil.
func newOTATestSigner(t *testing.T, ca *x509.Certificate, caKey *rsa.PrivateKey, binding *apple_mdm.AppleMDMCertificateBindingExtension) *x509.Certificate {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "Fleet Identity"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if binding != nil {
		ext, err := apple_mdm.BuildAppleMDMCertificateBindingExtension(*binding)
		require.NoError(t, err)
		tmpl.ExtraExtensions = []pkix.Extension{ext}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert
}

func TestMDMAppleProcessOTAEnrollmentSCEPChallenges(t *testing.T) {
	const (
		secret = "enroll-secret"
		udid   = "phase1-udid"
		serial = "phase1-serial"
	)
	ca, caKey, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)

	newDS := func() *mock.Store {
		ds := new(mock.Store)
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"}}, nil
		}
		ds.VerifyEnrollSecretFunc = func(ctx context.Context, s string) (*fleet.EnrollSecret, error) {
			return &fleet.EnrollSecret{Secret: s}, nil
		}
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
				fleet.MDMAssetCACert: {Name: fleet.MDMAssetCACert, Value: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw})},
			}, nil
		}
		ds.NewAppleSCEPChallengeFunc = func(ctx context.Context, info fleet.AppleSCEPChallengeInfo, ttl time.Duration) (string, error) {
			return "minted-challenge", nil
		}
		return ds
	}

	t.Run("phase 1 hands out a challenge bound to the MachineInfo identity", func(t *testing.T) {
		// treats the test signer as Apple's device CA, which marks phase 1
		dev_mode.SetOverride("FLEET_DEV_MDM_APPLE_DISABLE_DEVICE_INFO_CERT_VERIFY", "1", t)
		ds := newDS()
		var minted fleet.AppleSCEPChallengeInfo
		var mintedTTL time.Duration
		ds.NewAppleSCEPChallengeFunc = func(ctx context.Context, info fleet.AppleSCEPChallengeInfo, ttl time.Duration) (string, error) {
			minted, mintedTTL = info, ttl
			return "minted-challenge", nil
		}
		svc, ctx := newTestService(t, ds, nil, nil)

		signer := newOTATestSigner(t, ca, caKey, nil)
		resp, err := svc.MDMAppleProcessOTAEnrollment(ctx, []*x509.Certificate{signer}, signer, secret, "", false,
			fleet.MDMAppleMachineInfo{UDID: udid, Serial: serial}, true)
		require.NoError(t, err)
		require.Contains(t, string(resp), "minted-challenge")
		require.Equal(t, fleet.AppleSCEPChallengeInfo{Purpose: fleet.AppleMDMCertPurposeOTAPhaseOne, UUID: new(udid), Serial: new(serial)}, minted)
		require.Equal(t, fleet.AppleSCEPEnrollmentChallengeTTL, mintedTTL)
	})

	phaseOne := &apple_mdm.AppleMDMCertificateBindingExtension{Purpose: fleet.AppleMDMCertPurposeOTAPhaseOne, UDID: new(udid), Serial: new(serial)}
	rejected := []struct {
		name       string
		binding    *apple_mdm.AppleMDMCertificateBindingExtension
		deviceInfo fleet.MDMAppleMachineInfo
	}{
		{"signer without a binding", nil, fleet.MDMAppleMachineInfo{UDID: udid, Serial: serial}},
		{"signer with another purpose", &apple_mdm.AppleMDMCertificateBindingExtension{Purpose: fleet.AppleMDMCertPurposeADE, UDID: new(udid), Serial: new(serial)}, fleet.MDMAppleMachineInfo{UDID: udid, Serial: serial}},
		{"device info claims another UDID", phaseOne, fleet.MDMAppleMachineInfo{UDID: "other-udid", Serial: serial}},
		{"device info claims another serial", phaseOne, fleet.MDMAppleMachineInfo{UDID: udid, Serial: "other-serial"}},
	}
	for _, c := range rejected {
		t.Run("phase 2 rejects "+c.name, func(t *testing.T) {
			ds := newDS()
			svc, ctx := newTestService(t, ds, nil, nil)

			signer := newOTATestSigner(t, ca, caKey, c.binding)
			_, err := svc.MDMAppleProcessOTAEnrollment(ctx, []*x509.Certificate{signer}, signer, secret, "", false, c.deviceInfo, false)
			var statusErr interface{ StatusCode() int }
			require.ErrorAs(t, err, &statusErr)
			require.Equal(t, http.StatusForbidden, statusErr.StatusCode())
			require.False(t, ds.IngestMDMAppleDeviceFromOTAEnrollmentFuncInvoked)
			require.False(t, ds.NewAppleSCEPChallengeFuncInvoked)
		})
	}
}

// A phase 1 identity is issued by the Apple MDM CA: the one stored in the database, or the mdm.apple_ca_signer one with aws_kms. CAs that are only trusted at check-in (mdm.apple_additional_trusted_ca_certs) never issue it, so they aren't trusted here.
func TestMDMAppleProcessOTAEnrollmentPhaseTwoCAs(t *testing.T) {
	const secret, udid, serial = "enroll-secret", "phase1-udid", "phase1-serial"
	otherCA, otherCAKey, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)
	otherCAPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: otherCA.Raw}))
	signer := newOTATestSigner(t, otherCA, otherCAKey, &apple_mdm.AppleMDMCertificateBindingExtension{Purpose: fleet.AppleMDMCertPurposeOTAPhaseOne, UDID: new(udid), Serial: new(serial)})
	info := fleet.MDMAppleMachineInfo{UDID: udid, Serial: serial, Product: "Mac16,12"}

	kms := config.TestConfig()
	kms.MDM.AppleCASigner = config.AppleCASignerAWSKMS
	kms.MDM.AppleCAKMSKeyARN = "arn:aws:kms:us-east-1:111122223333:key/1234abcd-12ab-34cd-56ef-1234567890ab"
	kms.MDM.AppleCACertBytes = otherCAPEM
	additional := config.TestConfig()
	additional.MDM.AppleAdditionalTrustedCACertsBytes = otherCAPEM

	t.Run("a phase 1 certificate from the aws_kms Apple MDM CA is accepted", func(t *testing.T) {
		ds := otaACMETestDS(t, fleet.MDM{})
		svc, ctx := newTestServiceWithConfig(t, ds, kms, nil, nil)
		resp, err := svc.MDMAppleProcessOTAEnrollment(ctx, []*x509.Certificate{signer}, signer, secret, "", false, info, false)
		require.NoError(t, err)
		assertSCEPProfile(t, decodeSignedEnrollmentProfile(t, resp))
		require.True(t, ds.IngestMDMAppleDeviceFromOTAEnrollmentFuncInvoked)
	})

	for name, cfg := range map[string]config.FleetConfig{"an additional trusted CA": additional, "a CA that isn't trusted": config.TestConfig()} {
		t.Run("a phase 1 certificate from "+name+" is refused", func(t *testing.T) {
			ds := otaACMETestDS(t, fleet.MDM{})
			svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil)
			_, err := svc.MDMAppleProcessOTAEnrollment(ctx, []*x509.Certificate{signer}, signer, secret, "", false, info, false)
			var statusErr interface{ StatusCode() int }
			require.ErrorAs(t, err, &statusErr)
			require.Equal(t, http.StatusForbidden, statusErr.StatusCode())
			require.False(t, ds.IngestMDMAppleDeviceFromOTAEnrollmentFuncInvoked)
		})
	}
}

// otaACMETestDS returns a datastore for OTA enrollment with everything a profile needs: the enroll secret, the APNs topic and the CA that signs the profile.
func otaACMETestDS(t *testing.T, mdmCfg fleet.MDM) *mock.Store {
	ds, _, _ := otaACMETestDSWithCA(t, mdmCfg)
	return ds
}
