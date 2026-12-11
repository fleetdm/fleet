package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	testCAKeyARN      = "arn:aws:kms:us-east-1:111122223333:key/1234abcd-12ab-34cd-56ef-1234567890ab"
	testProfileKeyARN = "arn:aws:kms:us-east-1:111122223333:key/abcd1234-12ab-34cd-56ef-1234567890ab"
)

// testCertPEM returns a PEM-encoded self-signed certificate, a CA certificate if isCA is set.
func testCertPEM(t *testing.T, cn string, isCA bool) string {
	return testCertWithKeyUsagePEM(t, cn, isCA, x509.KeyUsageCertSign|x509.KeyUsageDigitalSignature)
}

// testCertWithKeyUsagePEM returns a PEM-encoded self-signed certificate with the given key usage (none if 0), a CA certificate if isCA is set.
func testCertWithKeyUsagePEM(t *testing.T, cn string, isCA bool, keyUsage x509.KeyUsage) string {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              keyUsage,
		BasicConstraintsValid: true,
		IsCA:                  isCA,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// testSignerCertPEM returns a PEM-encoded end-entity certificate (CA:FALSE) with an EC P-384 key, issued by a throwaway signing CA, with the given key usage and extended key usages: the shape of a profile signing certificate.
func testSignerCertPEM(t *testing.T, cn string, keyUsage x509.KeyUsage, extKeyUsage []x509.ExtKeyUsage) string {
	caKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Signing CA"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection},
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}

	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              keyUsage,
		ExtKeyUsage:           extKeyUsage,
		BasicConstraintsValid: true,
		IsCA:                  false,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caTmpl, key.Public(), caKey)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestAppleCASignerConfig(t *testing.T) {
	caPEM := testCertPEM(t, "KMS CA", true)
	profilePEM := testCertPEM(t, "Profile signer", true)
	oldCAPEM := testCertPEM(t, "Old CA", true)
	otherCAPEM := testCertPEM(t, "Other CA", true)

	caPath := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caPath, []byte(caPEM), 0o600))

	t.Run("defaults", func(t *testing.T) {
		mdm := loadConfigWithOverrides(t, "", nil).MDM
		require.True(t, mdm.IsAppleCAInDatabase())
		require.NoError(t, mdm.validateAppleCASigners())

		caSigner, err := mdm.AppleCAKMSSigner()
		require.NoError(t, err)
		require.Nil(t, caSigner)
		profileSigner, err := mdm.AppleProfileKMSSigner()
		require.NoError(t, err)
		require.Nil(t, profileSigner)
		trusted, err := mdm.AppleTrustedCACertificates()
		require.NoError(t, err)
		require.Empty(t, trusted)
	})

	t.Run("aws_kms CA from env, profiles signed by the same key", func(t *testing.T) {
		mdm := loadConfigWithOverrides(t, "", []string{
			"FLEET_MDM_APPLE_CA_SIGNER=aws_kms",
			"FLEET_MDM_APPLE_CA_KMS_KEY_ARN=" + testCAKeyARN,
			"FLEET_MDM_APPLE_CA_CERT_BYTES=" + caPEM,
			"FLEET_MDM_APPLE_KMS_STS_ASSUME_ROLE_ARN=arn:aws:iam::111122223333:role/fleet-kms",
			"FLEET_MDM_APPLE_KMS_STS_EXTERNAL_ID=fleet",
		}).MDM
		require.False(t, mdm.IsAppleCAInDatabase())
		require.NoError(t, mdm.validateAppleCASigners())

		caSigner, err := mdm.AppleCAKMSSigner()
		require.NoError(t, err)
		require.Equal(t, testCAKeyARN, caSigner.KeyARN)
		require.Equal(t, "KMS CA", caSigner.Certificate.Subject.CommonName)
		require.Equal(t, "arn:aws:iam::111122223333:role/fleet-kms", caSigner.STSAssumeRoleARN)
		require.Equal(t, "fleet", caSigner.STSExternalID)

		profileSigner, err := mdm.AppleProfileKMSSigner()
		require.NoError(t, err)
		require.Equal(t, caSigner, profileSigner)

		trusted, err := mdm.AppleTrustedCACertificates()
		require.NoError(t, err)
		require.Len(t, trusted, 1)
		require.Equal(t, "KMS CA", trusted[0].Subject.CommonName)
	})

	t.Run("aws_kms CA from yaml, separate profile signer and additional CAs", func(t *testing.T) {
		yaml := `
mdm:
  apple_ca_signer: aws_kms
  apple_ca_kms_key_arn: ` + testCAKeyARN + `
  apple_ca_cert: ` + caPath + `
  apple_profile_signer: aws_kms
  apple_profile_signer_kms_key_arn: ` + testProfileKeyARN + `
  apple_profile_signer_cert_bytes: |
` + indent(profilePEM, "    ") + `
  apple_additional_trusted_ca_certs_bytes: |
` + indent(oldCAPEM+otherCAPEM, "    ")
		mdm := loadConfigWithOverrides(t, yaml, nil).MDM
		require.NoError(t, mdm.validateAppleCASigners())

		profileSigner, err := mdm.AppleProfileKMSSigner()
		require.NoError(t, err)
		require.Equal(t, testProfileKeyARN, profileSigner.KeyARN)
		require.Equal(t, "Profile signer", profileSigner.Certificate.Subject.CommonName)

		trusted, err := mdm.AppleTrustedCACertificates()
		require.NoError(t, err)
		var names []string
		for _, c := range trusted {
			names = append(names, c.Subject.CommonName)
		}
		require.Equal(t, []string{"KMS CA", "Old CA", "Other CA"}, names)
	})

	t.Run("database CA with profiles signed in KMS and additional CAs", func(t *testing.T) {
		mdm := MDMConfig{
			AppleProfileSigner:            AppleCASignerAWSKMS,
			AppleProfileSignerKMSKeyARN:   testProfileKeyARN,
			AppleProfileSignerCertBytes:   profilePEM,
			AppleAdditionalTrustedCACerts: caPath,
		}
		require.NoError(t, mdm.validateAppleCASigners())
		require.True(t, mdm.IsAppleCAInDatabase())
		profileSigner, err := mdm.AppleProfileKMSSigner()
		require.NoError(t, err)
		require.Equal(t, testProfileKeyARN, profileSigner.KeyARN)
		trusted, err := mdm.AppleTrustedCACertificates()
		require.NoError(t, err)
		require.Len(t, trusted, 1)
	})

	t.Run("aws_kms CA with profiles signed by the database CA", func(t *testing.T) {
		mdm := MDMConfig{
			AppleCASigner:      AppleCASignerAWSKMS,
			AppleCAKMSKeyARN:   testCAKeyARN,
			AppleCACertBytes:   caPEM,
			AppleProfileSigner: AppleCASignerDatabase,
		}
		require.NoError(t, mdm.validateAppleCASigners())
		profileSigner, err := mdm.AppleProfileKMSSigner()
		require.NoError(t, err)
		require.Nil(t, profileSigner)
	})

	t.Run("aws_kms profile signer with an end-entity signing certificate", func(t *testing.T) {
		for _, c := range []struct {
			desc        string
			keyUsage    x509.KeyUsage
			extKeyUsage []x509.ExtKeyUsage
		}{
			{"digital signature and email protection", x509.KeyUsageDigitalSignature, []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}},
			{"digital signature and any extended key usage", x509.KeyUsageDigitalSignature, []x509.ExtKeyUsage{x509.ExtKeyUsageAny}},
			{"email protection among others", x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageEmailProtection}},
			{"no key usage extensions", 0, nil},
		} {
			t.Run(c.desc, func(t *testing.T) {
				signerPEM := testSignerCertPEM(t, "Profile signer", c.keyUsage, c.extKeyUsage)
				mdm := MDMConfig{
					AppleCASigner:               AppleCASignerAWSKMS,
					AppleCAKMSKeyARN:            testCAKeyARN,
					AppleCACertBytes:            caPEM,
					AppleProfileSigner:          AppleCASignerAWSKMS,
					AppleProfileSignerKMSKeyARN: testProfileKeyARN,
					AppleProfileSignerCertBytes: signerPEM,
				}
				require.NoError(t, mdm.validateAppleCASigners())

				profileSigner, err := mdm.AppleProfileKMSSigner()
				require.NoError(t, err)
				require.Equal(t, testProfileKeyARN, profileSigner.KeyARN)
				require.Equal(t, "Profile signer", profileSigner.Certificate.Subject.CommonName)
				require.False(t, profileSigner.Certificate.IsCA)

				// The end-entity profile signer is not trusted to have issued device identities.
				trusted, err := mdm.AppleTrustedCACertificates()
				require.NoError(t, err)
				require.Len(t, trusted, 1)
				require.Equal(t, "KMS CA", trusted[0].Subject.CommonName)
			})
		}
	})

	t.Run("aws_kms profile signer with a CA certificate", func(t *testing.T) {
		mdm := MDMConfig{
			AppleProfileSigner:          AppleCASignerAWSKMS,
			AppleProfileSignerKMSKeyARN: testProfileKeyARN,
			AppleProfileSignerCertBytes: profilePEM,
		}
		require.NoError(t, mdm.validateAppleCASigners())
		profileSigner, err := mdm.AppleProfileKMSSigner()
		require.NoError(t, err)
		require.True(t, profileSigner.Certificate.IsCA)
		require.Equal(t, "Profile signer", profileSigner.Certificate.Subject.CommonName)
	})

	t.Run("CA certificates without key usage", func(t *testing.T) {
		noKeyUsagePEM := testCertWithKeyUsagePEM(t, "No key usage CA", true, 0)
		mdm := MDMConfig{
			AppleCASigner:                      AppleCASignerAWSKMS,
			AppleCAKMSKeyARN:                   testCAKeyARN,
			AppleCACertBytes:                   noKeyUsagePEM,
			AppleAdditionalTrustedCACertsBytes: noKeyUsagePEM,
		}
		require.NoError(t, mdm.validateAppleCASigners())
		trusted, err := mdm.AppleTrustedCACertificates()
		require.NoError(t, err)
		require.Len(t, trusted, 2)
	})

	t.Run("aws_kms profile signer with a CA certificate without certificate signing", func(t *testing.T) {
		// The separate profile signer only signs profiles, so it keeps its own checks and doesn't need to issue certificates.
		mdm := MDMConfig{
			AppleProfileSigner:          AppleCASignerAWSKMS,
			AppleProfileSignerKMSKeyARN: testProfileKeyARN,
			AppleProfileSignerCertBytes: testCertWithKeyUsagePEM(t, "Signing only CA", true, x509.KeyUsageDigitalSignature),
		}
		require.NoError(t, mdm.validateAppleCASigners())
		profileSigner, err := mdm.AppleProfileKMSSigner()
		require.NoError(t, err)
		require.Equal(t, "Signing only CA", profileSigner.Certificate.Subject.CommonName)
	})

	signerPEM := testSignerCertPEM(t, "Profile signer leaf", x509.KeyUsageDigitalSignature, []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection})
	signingOnlyCAPEM := testCertWithKeyUsagePEM(t, "Signing only CA", true, x509.KeyUsageDigitalSignature)

	invalid := []struct {
		desc    string
		cfg     MDMConfig
		wantErr string
	}{
		{
			desc:    "unknown CA signer",
			cfg:     MDMConfig{AppleCASigner: "kms"},
			wantErr: `mdm.apple_ca_signer must be database or aws_kms, got "kms"`,
		},
		{
			desc:    "unknown profile signer",
			cfg:     MDMConfig{AppleProfileSigner: "pkcs11"},
			wantErr: `mdm.apple_profile_signer must be database or aws_kms, got "pkcs11"`,
		},
		{
			desc:    "aws_kms without key ARN",
			cfg:     MDMConfig{AppleCASigner: AppleCASignerAWSKMS, AppleCACertBytes: caPEM},
			wantErr: "mdm.apple_ca_kms_key_arn is required with aws_kms",
		},
		{
			desc:    "aws_kms with a key ID instead of an ARN",
			cfg:     MDMConfig{AppleCASigner: AppleCASignerAWSKMS, AppleCAKMSKeyARN: "1234abcd-12ab-34cd-56ef-1234567890ab", AppleCACertBytes: caPEM},
			wantErr: "is not the ARN of an AWS KMS key",
		},
		{
			desc:    "aws_kms with a non-KMS ARN",
			cfg:     MDMConfig{AppleCASigner: AppleCASignerAWSKMS, AppleCAKMSKeyARN: "arn:aws:secretsmanager:us-east-1:111122223333:secret:x", AppleCACertBytes: caPEM},
			wantErr: "is not the ARN of an AWS KMS key",
		},
		{
			desc:    "aws_kms without certificate",
			cfg:     MDMConfig{AppleCASigner: AppleCASignerAWSKMS, AppleCAKMSKeyARN: testCAKeyARN},
			wantErr: "mdm.apple_ca_cert or mdm.apple_ca_cert_bytes is required",
		},
		{
			desc:    "aws_kms with certificate path and bytes",
			cfg:     MDMConfig{AppleCASigner: AppleCASignerAWSKMS, AppleCAKMSKeyARN: testCAKeyARN, AppleCACert: caPath, AppleCACertBytes: caPEM},
			wantErr: "only one of mdm.apple_ca_cert or mdm.apple_ca_cert_bytes must be provided",
		},
		{
			desc:    "aws_kms with missing certificate file",
			cfg:     MDMConfig{AppleCASigner: AppleCASignerAWSKMS, AppleCAKMSKeyARN: testCAKeyARN, AppleCACert: filepath.Join(t.TempDir(), "missing.pem")},
			wantErr: "reading mdm.apple_ca_cert",
		},
		{
			desc:    "aws_kms with two CA certificates",
			cfg:     MDMConfig{AppleCASigner: AppleCASignerAWSKMS, AppleCAKMSKeyARN: testCAKeyARN, AppleCACertBytes: caPEM + oldCAPEM},
			wantErr: "mdm.apple_ca_cert must contain exactly one certificate, found 2",
		},
		{
			desc:    "aws_kms with a certificate that is not a CA",
			cfg:     MDMConfig{AppleCASigner: AppleCASignerAWSKMS, AppleCAKMSKeyARN: testCAKeyARN, AppleCACertBytes: testCertPEM(t, "leaf", false)},
			wantErr: `certificate "leaf" is not a CA certificate`,
		},
		{
			desc:    "aws_kms with a private key instead of a certificate",
			cfg:     MDMConfig{AppleCASigner: AppleCASignerAWSKMS, AppleCAKMSKeyARN: testCAKeyARN, AppleCACertBytes: "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"},
			wantErr: `unexpected PEM block of type "PRIVATE KEY"`,
		},
		{
			desc:    "aws_kms with garbage certificate",
			cfg:     MDMConfig{AppleCASigner: AppleCASignerAWSKMS, AppleCAKMSKeyARN: testCAKeyARN, AppleCACertBytes: "not a certificate"},
			wantErr: "mdm.apple_ca_cert: no PEM-encoded certificate found",
		},
		{
			desc:    "KMS key ARN with the database CA",
			cfg:     MDMConfig{AppleCAKMSKeyARN: testCAKeyARN},
			wantErr: "mdm.apple_ca_kms_key_arn, mdm.apple_ca_cert and mdm.apple_ca_cert_bytes can only be set when mdm.apple_ca_signer is aws_kms",
		},
		{
			desc:    "profile signer certificate with the database profile signer",
			cfg:     MDMConfig{AppleProfileSigner: AppleCASignerDatabase, AppleProfileSignerCertBytes: profilePEM},
			wantErr: "can only be set when mdm.apple_profile_signer is aws_kms",
		},
		{
			desc:    "profile signer aws_kms without key ARN",
			cfg:     MDMConfig{AppleProfileSigner: AppleCASignerAWSKMS, AppleProfileSignerCertBytes: profilePEM},
			wantErr: "mdm.apple_profile_signer_kms_key_arn is required with aws_kms",
		},
		{
			desc: "profile signer end-entity certificate without digital signature",
			cfg: MDMConfig{
				AppleProfileSigner: AppleCASignerAWSKMS, AppleProfileSignerKMSKeyARN: testProfileKeyARN,
				AppleProfileSignerCertBytes: testSignerCertPEM(t, "no signing", x509.KeyUsageKeyEncipherment, []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}),
			},
			wantErr: `mdm.apple_profile_signer_cert: certificate "no signing" can't sign profiles, its key usage doesn't include digital signature`,
		},
		{
			desc: "profile signer end-entity certificate with another extended key usage",
			cfg: MDMConfig{
				AppleProfileSigner: AppleCASignerAWSKMS, AppleProfileSignerKMSKeyARN: testProfileKeyARN,
				AppleProfileSignerCertBytes: testSignerCertPEM(t, "TLS client", x509.KeyUsageDigitalSignature, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}),
			},
			wantErr: `mdm.apple_profile_signer_cert: certificate "TLS client" can't sign profiles, its extended key usage doesn't include email protection`,
		},
		{
			desc: "profile signer with its chain",
			cfg: MDMConfig{
				AppleProfileSigner: AppleCASignerAWSKMS, AppleProfileSignerKMSKeyARN: testProfileKeyARN,
				AppleProfileSignerCertBytes: signerPEM + profilePEM,
			},
			wantErr: "mdm.apple_profile_signer_cert must contain exactly one certificate, found 2",
		},
		{
			desc:    "end-entity profile signing certificate as the Apple MDM CA",
			cfg:     MDMConfig{AppleCASigner: AppleCASignerAWSKMS, AppleCAKMSKeyARN: testCAKeyARN, AppleCACertBytes: signerPEM},
			wantErr: `mdm.apple_ca_cert: certificate "Profile signer leaf" is not a CA certificate`,
		},
		{
			desc:    "end-entity profile signing certificate as an additional trusted CA",
			cfg:     MDMConfig{AppleAdditionalTrustedCACertsBytes: oldCAPEM + signerPEM},
			wantErr: `mdm.apple_additional_trusted_ca_certs: certificate "Profile signer leaf" is not a CA certificate`,
		},
		{
			desc:    "aws_kms with a CA certificate without certificate signing",
			cfg:     MDMConfig{AppleCASigner: AppleCASignerAWSKMS, AppleCAKMSKeyARN: testCAKeyARN, AppleCACertBytes: signingOnlyCAPEM},
			wantErr: `mdm.apple_ca_cert: CA certificate "Signing only CA" can't issue certificates, its key usage doesn't include certificate signing`,
		},
		{
			desc:    "additional trusted CA without certificate signing",
			cfg:     MDMConfig{AppleAdditionalTrustedCACertsBytes: oldCAPEM + signingOnlyCAPEM},
			wantErr: `mdm.apple_additional_trusted_ca_certs: CA certificate "Signing only CA" can't issue certificates, its key usage doesn't include certificate signing`,
		},
		{
			desc:    "additional trusted CAs with path and bytes",
			cfg:     MDMConfig{AppleAdditionalTrustedCACerts: caPath, AppleAdditionalTrustedCACertsBytes: oldCAPEM},
			wantErr: "only one of mdm.apple_additional_trusted_ca_certs or mdm.apple_additional_trusted_ca_certs_bytes must be provided",
		},
		{
			desc:    "additional trusted CAs with a non-CA certificate",
			cfg:     MDMConfig{AppleAdditionalTrustedCACertsBytes: oldCAPEM + testCertPEM(t, "leaf", false)},
			wantErr: `mdm.apple_additional_trusted_ca_certs: certificate "leaf" is not a CA certificate`,
		},
	}
	for _, c := range invalid {
		t.Run(c.desc, func(t *testing.T) {
			require.ErrorContains(t, c.cfg.validateAppleCASigners(), c.wantErr)

			var fatalErr error
			c.cfg.ValidateAppleCASigners(func(err error, msg string) { fatalErr = err })
			require.ErrorContains(t, fatalErr, c.wantErr)
		})
	}
}

func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}
