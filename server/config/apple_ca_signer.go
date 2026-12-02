package config

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws/arn"
)

// Values of mdm.apple_ca_signer and mdm.apple_profile_signer.
const (
	AppleCASignerDatabase = "database"
	AppleCASignerAWSKMS   = "aws_kms"
)

// AppleKMSSigner is the configuration of an Apple MDM signer whose private key is an AWS KMS asymmetric key.
type AppleKMSSigner struct {
	// KeyARN is the ARN of the KMS key.
	KeyARN string
	// Certificate is the certificate of the KMS key.
	Certificate *x509.Certificate
	// STSAssumeRoleARN and STSExternalID are the optional role to assume to use the key.
	STSAssumeRoleARN string
	STSExternalID    string
}

// IsAppleCAInDatabase reports whether the CA that issues Apple MDM identity certificates is the one stored in the database, which is the default.
func (m *MDMConfig) IsAppleCAInDatabase() bool {
	return m.AppleCASigner == "" || m.AppleCASigner == AppleCASignerDatabase
}

// AppleCAKMSSigner returns the AWS KMS configuration of the CA that issues Apple MDM identity certificates, or nil if that CA is the one stored in the database.
func (m *MDMConfig) AppleCAKMSSigner() (*AppleKMSSigner, error) {
	if m.IsAppleCAInDatabase() {
		return nil, nil
	}
	return m.appleKMSSigner("mdm.apple_ca", m.AppleCAKMSKeyARN, m.AppleCACert, m.AppleCACertBytes, parseCACertificate)
}

// AppleProfileKMSSigner returns the AWS KMS configuration of the key that signs Apple configuration profiles, or nil if profiles are signed by the CA stored in the database. When mdm.apple_profile_signer is unset, profiles are signed by the mdm.apple_ca_signer CA.
func (m *MDMConfig) AppleProfileKMSSigner() (*AppleKMSSigner, error) {
	switch m.AppleProfileSigner {
	case "":
		return m.AppleCAKMSSigner()
	case AppleCASignerDatabase:
		return nil, nil
	default:
		return m.appleKMSSigner("mdm.apple_profile_signer", m.AppleProfileSignerKMSKeyARN, m.AppleProfileSignerCert, m.AppleProfileSignerCertBytes, parseProfileSignerCertificate)
	}
}

// appleKMSSigner returns the AWS KMS configuration of the <prefix> signer, whose certificate parseCert parses from <prefix>_cert or <prefix>_cert_bytes.
func (m *MDMConfig) appleKMSSigner(prefix, keyARN, certPath, certBytes string, parseCert func(setting, path, pemBytes string) (*x509.Certificate, error)) (*AppleKMSSigner, error) {
	if err := validateKMSKeyARN(prefix, keyARN); err != nil {
		return nil, err
	}
	cert, err := parseCert(prefix+"_cert", certPath, certBytes)
	if err != nil {
		return nil, err
	}
	return &AppleKMSSigner{
		KeyARN:           keyARN,
		Certificate:      cert,
		STSAssumeRoleARN: m.AppleKMSSTSAssumeRoleARN,
		STSExternalID:    m.AppleKMSSTSExternalID,
	}, nil
}

// validateKMSKeyARN checks that the <prefix>_kms_key_arn setting is set to the ARN of an AWS KMS key in a region.
func validateKMSKeyARN(prefix, keyARN string) error {
	if keyARN == "" {
		return fmt.Errorf("%s_kms_key_arn is required with aws_kms", prefix)
	}
	parsed, err := arn.Parse(keyARN)
	if err != nil || parsed.Service != "kms" || parsed.Region == "" {
		return fmt.Errorf("%s_kms_key_arn %q is not the ARN of an AWS KMS key", prefix, keyARN)
	}
	return nil
}

// AppleTrustedCACertificates returns the CA certificates, other than the CA stored in the database, that are trusted to have issued the identity certificates of Apple MDM devices checking in: the mdm.apple_ca_signer CA certificate (when it's not the CA stored in the database) followed by mdm.apple_additional_trusted_ca_certs. A device certificate must be issued directly by one of these CAs.
func (m *MDMConfig) AppleTrustedCACertificates() ([]*x509.Certificate, error) {
	var trusted []*x509.Certificate
	kmsSigner, err := m.AppleCAKMSSigner()
	if err != nil {
		return nil, err
	}
	if kmsSigner != nil {
		trusted = append(trusted, kmsSigner.Certificate)
	}

	if m.AppleAdditionalTrustedCACerts != "" || m.AppleAdditionalTrustedCACertsBytes != "" {
		additional, err := parseCACertificates("mdm.apple_additional_trusted_ca_certs", m.AppleAdditionalTrustedCACerts, m.AppleAdditionalTrustedCACertsBytes)
		if err != nil {
			return nil, err
		}
		trusted = append(trusted, additional...)
	}
	return trusted, nil
}

// ValidateAppleCASigners checks the Apple MDM CA and profile signer settings, and that the configured certificates parse. It doesn't contact AWS KMS, the keys are checked when the signers are created at startup.
func (m *MDMConfig) ValidateAppleCASigners(initFatal func(err error, msg string)) {
	if err := m.validateAppleCASigners(); err != nil {
		initFatal(err, "Apple MDM CA configuration")
	}
}

func (m *MDMConfig) validateAppleCASigners() error {
	for _, signer := range []struct {
		setting, value, prefix      string
		keyARN, certPath, certBytes string
	}{
		{"mdm.apple_ca_signer", m.AppleCASigner, "mdm.apple_ca", m.AppleCAKMSKeyARN, m.AppleCACert, m.AppleCACertBytes},
		{"mdm.apple_profile_signer", m.AppleProfileSigner, "mdm.apple_profile_signer", m.AppleProfileSignerKMSKeyARN, m.AppleProfileSignerCert, m.AppleProfileSignerCertBytes},
	} {
		switch signer.value {
		case "", AppleCASignerDatabase:
			if signer.keyARN != "" || signer.certPath != "" || signer.certBytes != "" {
				return fmt.Errorf("%[1]s_kms_key_arn, %[1]s_cert and %[1]s_cert_bytes can only be set when %[2]s is %[3]s", signer.prefix, signer.setting, AppleCASignerAWSKMS)
			}
		case AppleCASignerAWSKMS:
		default:
			return fmt.Errorf("%s must be %s or %s, got %q", signer.setting, AppleCASignerDatabase, AppleCASignerAWSKMS, signer.value)
		}
	}

	// AppleTrustedCACertificates parses the mdm.apple_ca_signer and mdm.apple_additional_trusted_ca_certs settings.
	if _, err := m.AppleTrustedCACertificates(); err != nil {
		return err
	}
	if _, err := m.AppleProfileKMSSigner(); err != nil {
		return err
	}
	return nil
}

// parseCACertificate parses exactly one PEM-encoded CA certificate, from the file at path or from pemBytes, exactly one of which must be set.
func parseCACertificate(setting, path, pemBytes string) (*x509.Certificate, error) {
	certs, err := parseCACertificates(setting, path, pemBytes)
	if err != nil {
		return nil, err
	}
	if len(certs) != 1 {
		return nil, fmt.Errorf("%s must contain exactly one certificate, found %d", setting, len(certs))
	}
	return certs[0], nil
}

/*
parseProfileSignerCertificate parses the certificate of the key that signs configuration profiles: exactly one PEM-encoded certificate, from the file at path or from pemBytes, exactly one of which must be set.

Profiles are CMS signed data, so the certificate is normally an end-entity signing certificate, and it doesn't have to be a CA certificate. It must be able to sign: if it has a key usage, it must include digital signature, and if it has an extended key usage, it must include email protection or any.

A CA certificate is accepted as it is, without those checks, the same as the Apple MDM CA that signs profiles when mdm.apple_profile_signer is unset, so a setup that signs profiles with a CA keeps working.
*/
func parseProfileSignerCertificate(setting, path, pemBytes string) (*x509.Certificate, error) {
	certs, err := parseCertificates(setting, path, pemBytes)
	if err != nil {
		return nil, err
	}
	if len(certs) != 1 {
		return nil, fmt.Errorf("%s must contain exactly one certificate, found %d", setting, len(certs))
	}
	cert := certs[0]
	if cert.BasicConstraintsValid && cert.IsCA {
		return cert, nil
	}
	if cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		return nil, fmt.Errorf("%s: certificate %q can't sign profiles, its key usage doesn't include digital signature", setting, cert.Subject.CommonName)
	}
	if len(cert.ExtKeyUsage) > 0 || len(cert.UnknownExtKeyUsage) > 0 {
		if !slices.ContainsFunc(cert.ExtKeyUsage, func(u x509.ExtKeyUsage) bool {
			return u == x509.ExtKeyUsageEmailProtection || u == x509.ExtKeyUsageAny
		}) {
			return nil, fmt.Errorf("%s: certificate %q can't sign profiles, its extended key usage doesn't include email protection", setting, cert.Subject.CommonName)
		}
	}
	return cert, nil
}

// parseCACertificates parses the PEM-encoded CA certificates in the file at path or in pemBytes, exactly one of which must be set. Each must be a CA certificate that can issue certificates: if it has a key usage, it must include certificate signing, since otherwise the device certificates it issues don't verify.
func parseCACertificates(setting, path, pemBytes string) ([]*x509.Certificate, error) {
	certs, err := parseCertificates(setting, path, pemBytes)
	if err != nil {
		return nil, err
	}
	for _, cert := range certs {
		if !cert.BasicConstraintsValid || !cert.IsCA {
			return nil, fmt.Errorf("%s: certificate %q is not a CA certificate", setting, cert.Subject.CommonName)
		}
		if cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageCertSign == 0 {
			return nil, fmt.Errorf("%s: CA certificate %q can't issue certificates, its key usage doesn't include certificate signing", setting, cert.Subject.CommonName)
		}
	}
	return certs, nil
}

// parseCertificates parses the PEM-encoded certificates in the file at path or in pemBytes, exactly one of which must be set.
func parseCertificates(setting, path, pemBytes string) ([]*x509.Certificate, error) {
	if path == "" && pemBytes == "" {
		return nil, fmt.Errorf("%s or %s_bytes is required", setting, setting)
	}
	if path != "" && pemBytes != "" {
		return nil, fmt.Errorf("only one of %s or %s_bytes must be provided", setting, setting)
	}
	data := []byte(pemBytes)
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", setting, err)
		}
		data = b
	}

	var certs []*x509.Certificate
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("%s: unexpected PEM block of type %q, only certificates are allowed", setting, block.Type)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%s: parsing certificate: %w", setting, err)
		}
		certs = append(certs, cert)
	}
	if len(certs) == 0 {
		return nil, fmt.Errorf("%s: no PEM-encoded certificate found", setting)
	}
	return certs, nil
}
