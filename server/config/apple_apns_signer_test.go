package config

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	testAPNsKeyARN = "arn:aws:kms:us-east-1:111122223333:key/5678abcd-12ab-34cd-56ef-1234567890ab"
	testAPNsTopic  = "com.apple.mgmt.External.e3b8ceac-1f18-2c8e-8a63-dd17d99435d9"
)

// testPushCertPEM returns a PEM-encoded self-signed push certificate with the given UID (the APNs topic), or none if uid is empty, and a CA certificate if isCA is set.
func testPushCertPEM(t *testing.T, uid string, isCA bool) string {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	subject := pkix.Name{CommonName: "APSP:" + uid}
	if uid != "" {
		subject.ExtraNames = []pkix.AttributeTypeAndValue{{Type: asn1.ObjectIdentifier{0, 9, 2342, 19200300, 100, 1, 1}, Value: uid}}
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               subject,
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  isCA,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestAppleAPNsSignerConfig(t *testing.T) {
	pushPEM := testPushCertPEM(t, testAPNsTopic, false)
	pushPath := filepath.Join(t.TempDir(), "push.pem")
	require.NoError(t, os.WriteFile(pushPath, []byte(pushPEM), 0o600))

	t.Run("defaults", func(t *testing.T) {
		mdm := loadConfigWithOverrides(t, "", nil).MDM
		require.True(t, mdm.IsAppleAPNsSignerInDatabase())
		require.NoError(t, mdm.validateAppleAPNsSigner())
		signer, err := mdm.AppleAPNsKMSSigner()
		require.NoError(t, err)
		require.Nil(t, signer)
	})

	t.Run("database, explicitly, with the deprecated APNs settings", func(t *testing.T) {
		mdm := loadConfigWithOverrides(t, "", []string{
			"FLEET_MDM_APPLE_APNS_SIGNER=database",
			"FLEET_MDM_APPLE_APNS_CERT=/path/to/apns.crt",
			"FLEET_MDM_APPLE_APNS_KEY=/path/to/apns.key",
		}).MDM
		require.True(t, mdm.IsAppleAPNsSignerInDatabase())
		require.NoError(t, mdm.validateAppleAPNsSigner())
	})

	t.Run("aws_kms from env, certificate bytes", func(t *testing.T) {
		mdm := loadConfigWithOverrides(t, "", []string{
			"FLEET_MDM_APPLE_APNS_SIGNER=aws_kms",
			"FLEET_MDM_APPLE_APNS_SIGNER_KMS_KEY_ARN=" + testAPNsKeyARN,
			"FLEET_MDM_APPLE_APNS_SIGNER_CERT_BYTES=" + pushPEM,
			"FLEET_MDM_APPLE_KMS_STS_ASSUME_ROLE_ARN=arn:aws:iam::111122223333:role/fleet-kms",
			"FLEET_MDM_APPLE_KMS_STS_EXTERNAL_ID=fleet",
		}).MDM
		require.False(t, mdm.IsAppleAPNsSignerInDatabase())
		require.NoError(t, mdm.validateAppleAPNsSigner())

		signer, err := mdm.AppleAPNsKMSSigner()
		require.NoError(t, err)
		require.Equal(t, testAPNsKeyARN, signer.KeyARN)
		require.Equal(t, "APSP:"+testAPNsTopic, signer.Certificate.Subject.CommonName)
		require.Equal(t, "arn:aws:iam::111122223333:role/fleet-kms", signer.STSAssumeRoleARN)
		require.Equal(t, "fleet", signer.STSExternalID)

		// the pair rule of the deprecated settings doesn't apply, so SCEP can be imported on its own
		mdm.AppleSCEPCertBytes = "scep"
		called := false
		mdm.ValidateAppleAPNSAndSCEPPair(func(error, string) { called = true })
		require.False(t, called)
	})

	t.Run("aws_kms from yaml, certificate file", func(t *testing.T) {
		mdm := loadConfigWithOverrides(t, `
mdm:
  apple_apns_signer: aws_kms
  apple_apns_signer_kms_key_arn: `+testAPNsKeyARN+`
  apple_apns_signer_cert: `+pushPath+`
`, nil).MDM
		require.NoError(t, mdm.validateAppleAPNsSigner())
		signer, err := mdm.AppleAPNsKMSSigner()
		require.NoError(t, err)
		require.Equal(t, testAPNsKeyARN, signer.KeyARN)
		require.Empty(t, signer.STSAssumeRoleARN)
	})

	t.Run("database mode keeps the pair rule", func(t *testing.T) {
		mdm := MDMConfig{AppleSCEPCertBytes: "scep"}
		called := false
		mdm.ValidateAppleAPNSAndSCEPPair(func(error, string) { called = true })
		require.True(t, called)
	})

	t.Run("invalid", func(t *testing.T) {
		kms := func(m MDMConfig) MDMConfig {
			m.AppleAPNsSigner = AppleCASignerAWSKMS
			if m.AppleAPNsSignerKMSKeyARN == "" {
				m.AppleAPNsSignerKMSKeyARN = testAPNsKeyARN
			}
			return m
		}
		for _, tc := range []struct {
			name string
			mdm  MDMConfig
			err  string
		}{
			{"unknown signer", MDMConfig{AppleAPNsSigner: "vault"}, `mdm.apple_apns_signer must be database or aws_kms, got "vault"`},
			{"database with a key ARN", MDMConfig{AppleAPNsSignerKMSKeyARN: testAPNsKeyARN}, "can only be set when mdm.apple_apns_signer is aws_kms"},
			{"database with a certificate", MDMConfig{AppleAPNsSigner: AppleCASignerDatabase, AppleAPNsSignerCertBytes: pushPEM}, "can only be set when mdm.apple_apns_signer is aws_kms"},
			{"database with a certificate path", MDMConfig{AppleAPNsSignerCert: pushPath}, "can only be set when mdm.apple_apns_signer is aws_kms"},
			{"aws_kms without a key ARN", MDMConfig{AppleAPNsSigner: AppleCASignerAWSKMS, AppleAPNsSignerCertBytes: pushPEM}, "mdm.apple_apns_signer_kms_key_arn is required with aws_kms"},
			{"aws_kms with an invalid key ARN", kms(MDMConfig{AppleAPNsSignerKMSKeyARN: "arn:aws:s3:::bucket", AppleAPNsSignerCertBytes: pushPEM}), "is not the ARN of an AWS KMS key"},
			{"aws_kms with a key ID instead of an ARN", kms(MDMConfig{AppleAPNsSignerKMSKeyARN: "1234abcd-12ab-34cd-56ef-1234567890ab", AppleAPNsSignerCertBytes: pushPEM}), "is not the ARN of an AWS KMS key"},
			{"aws_kms without a certificate", kms(MDMConfig{}), "mdm.apple_apns_signer_cert or mdm.apple_apns_signer_cert_bytes is required"},
			{"aws_kms with both certificate settings", kms(MDMConfig{AppleAPNsSignerCert: pushPath, AppleAPNsSignerCertBytes: pushPEM}), "only one of mdm.apple_apns_signer_cert or mdm.apple_apns_signer_cert_bytes must be provided"},
			{"aws_kms with a missing certificate file", kms(MDMConfig{AppleAPNsSignerCert: filepath.Join(t.TempDir(), "missing.pem")}), "reading mdm.apple_apns_signer_cert"},
			{"aws_kms with two certificates", kms(MDMConfig{AppleAPNsSignerCertBytes: pushPEM + testPushCertPEM(t, testAPNsTopic, false)}), "must contain exactly one certificate, found 2"},
			{"aws_kms with a CA certificate", kms(MDMConfig{AppleAPNsSignerCertBytes: testPushCertPEM(t, testAPNsTopic, true)}), "is a CA certificate"},
			{"aws_kms with a private key", kms(MDMConfig{AppleAPNsSignerCertBytes: "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"}), `unexpected PEM block of type "PRIVATE KEY"`},
			{"aws_kms with no PEM", kms(MDMConfig{AppleAPNsSignerCertBytes: "not a certificate"}), "no PEM-encoded certificate found"},
			{"aws_kms with a certificate without a topic", kms(MDMConfig{AppleAPNsSignerCertBytes: testPushCertPEM(t, "", false)}), "is not an Apple push certificate: no APNs Topic found"},
			{"aws_kms with a certificate with an invalid topic", kms(MDMConfig{AppleAPNsSignerCertBytes: testPushCertPEM(t, "com.example.push", false)}), "invalid APNs Topic"},
			{"aws_kms with the deprecated APNs certificate", kms(MDMConfig{AppleAPNsSignerCertBytes: pushPEM, AppleAPNsCert: "/path/to/apns.crt"}), "can't be set when mdm.apple_apns_signer is aws_kms"},
			{"aws_kms with the deprecated APNs key bytes", kms(MDMConfig{AppleAPNsSignerCertBytes: pushPEM, AppleAPNsKeyBytes: "key"}), "can't be set when mdm.apple_apns_signer is aws_kms"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				err := tc.mdm.validateAppleAPNsSigner()
				require.ErrorContains(t, err, tc.err)

				var fatalErr error
				tc.mdm.ValidateAppleAPNsSigner(func(err error, msg string) {
					fatalErr = err
					require.Equal(t, "Apple MDM APNs configuration", msg)
				})
				require.Error(t, fatalErr)
			})
		}
	})
}
