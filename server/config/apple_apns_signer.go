package config

import (
	"crypto/x509"
	"fmt"

	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/cryptoutil"
)

// IsAppleAPNsSignerInDatabase reports whether the Apple MDM push (APNs) certificate and private key are the ones stored in the database, which is the default.
func (m *MDMConfig) IsAppleAPNsSignerInDatabase() bool {
	return m.AppleAPNsSigner == "" || m.AppleAPNsSigner == AppleCASignerDatabase
}

// AppleAPNsKMSSigner returns the AWS KMS configuration of the Apple MDM push (APNs) identity, or nil if the push certificate and key are the ones stored in the database. The certificate is the push certificate issued by Apple, and its topic is checked.
func (m *MDMConfig) AppleAPNsKMSSigner() (*AppleKMSSigner, error) {
	if m.IsAppleAPNsSignerInDatabase() {
		return nil, nil
	}
	if m.AppleAPNsSigner != AppleCASignerAWSKMS {
		return nil, fmt.Errorf("mdm.apple_apns_signer must be %s or %s, got %q", AppleCASignerDatabase, AppleCASignerAWSKMS, m.AppleAPNsSigner)
	}

	const prefix = "mdm.apple_apns_signer"
	if err := validateKMSKeyARN(prefix, m.AppleAPNsSignerKMSKeyARN); err != nil {
		return nil, err
	}
	cert, err := parseLeafCertificate(prefix+"_cert", m.AppleAPNsSignerCert, m.AppleAPNsSignerCertBytes)
	if err != nil {
		return nil, err
	}
	if _, err := cryptoutil.TopicFromCert(cert); err != nil {
		return nil, fmt.Errorf("%s_cert is not an Apple push certificate: %w", prefix, err)
	}
	return &AppleKMSSigner{
		KeyARN:           m.AppleAPNsSignerKMSKeyARN,
		Certificate:      cert,
		STSAssumeRoleARN: m.AppleKMSSTSAssumeRoleARN,
		STSExternalID:    m.AppleKMSSTSExternalID,
	}, nil
}

// ValidateAppleAPNsSigner checks the Apple MDM push (APNs) signer settings, and that the configured push certificate parses and has a topic. It doesn't contact AWS KMS, the key is checked when the push identity is created at startup.
func (m *MDMConfig) ValidateAppleAPNsSigner(initFatal func(err error, msg string)) {
	if err := m.validateAppleAPNsSigner(); err != nil {
		initFatal(err, "Apple MDM APNs configuration")
	}
}

func (m *MDMConfig) validateAppleAPNsSigner() error {
	switch m.AppleAPNsSigner {
	case "", AppleCASignerDatabase:
		if m.AppleAPNsSignerKMSKeyARN != "" || m.AppleAPNsSignerCert != "" || m.AppleAPNsSignerCertBytes != "" {
			return fmt.Errorf("mdm.apple_apns_signer_kms_key_arn, mdm.apple_apns_signer_cert and mdm.apple_apns_signer_cert_bytes can only be set when mdm.apple_apns_signer is %s", AppleCASignerAWSKMS)
		}
		return nil
	case AppleCASignerAWSKMS:
		if m.IsAppleAPNsSet() {
			return fmt.Errorf("mdm.apple_apns_cert, mdm.apple_apns_cert_bytes, mdm.apple_apns_key and mdm.apple_apns_key_bytes can't be set when mdm.apple_apns_signer is %s, set the push certificate with mdm.apple_apns_signer_cert or mdm.apple_apns_signer_cert_bytes", AppleCASignerAWSKMS)
		}
	}
	_, err := m.AppleAPNsKMSSigner()
	return err
}

// parseLeafCertificate parses exactly one PEM-encoded certificate that is not a CA certificate, from the file at path or from pemBytes, exactly one of which must be set.
func parseLeafCertificate(setting, path, pemBytes string) (*x509.Certificate, error) {
	certs, err := parseCertificates(setting, path, pemBytes)
	if err != nil {
		return nil, err
	}
	if len(certs) != 1 {
		return nil, fmt.Errorf("%s must contain exactly one certificate, found %d", setting, len(certs))
	}
	cert := certs[0]
	if cert.BasicConstraintsValid && cert.IsCA {
		return nil, fmt.Errorf("%s: certificate %q is a CA certificate, the push certificate issued by Apple is required", setting, cert.Subject.CommonName)
	}
	return cert, nil
}
