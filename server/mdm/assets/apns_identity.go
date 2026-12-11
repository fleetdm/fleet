package assets

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"

	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/cryptoutil"
)

/*
APNSIdentity is an Apple MDM push (APNs) identity whose certificate comes from the server configuration and whose private key is a crypto.Signer that Fleet can only sign with, such as an AWS KMS key (mdm.apple_apns_signer aws_kms). It's set once at server startup with SetAPNSIdentity, and is then used instead of the push certificate and key stored in the database.

The push TLS client signs its handshake through the signer: Go's TLS client accepts any crypto.Signer as the private key of a tls.Certificate. The signature schemes the handshake may use are limited to the ones derived from the key type (see apnsSignatureSchemes). The TLS certificate's private key wraps the signer so that a signing error is logged and replaced by a generic one (see apnsTLSSigner).
*/
type APNSIdentity struct {
	leaf   *x509.Certificate
	signer crypto.Signer
	cert   tls.Certificate
	topic  string
	token  string
}

// NewAPNSIdentity returns the push identity of the push certificate leaf and the signer of its private key. The certificate's public key must be the signer's, and the certificate must have an APNs topic. Only RSA keys are supported, the only key type Apple issues push certificates for. Errors from the signer during a push's TLS handshake are logged to logger.
func NewAPNSIdentity(leaf *x509.Certificate, signer crypto.Signer, logger *slog.Logger) (*APNSIdentity, error) {
	if leaf == nil || signer == nil || logger == nil {
		return nil, errors.New("APNs identity: certificate, signer and logger are required")
	}
	pub, ok := leaf.PublicKey.(interface{ Equal(crypto.PublicKey) bool })
	if !ok || !pub.Equal(signer.Public()) {
		return nil, fmt.Errorf("APNs identity: the public key of the push certificate %q does not match the signer's public key", leaf.Subject.CommonName)
	}
	schemes, err := apnsSignatureSchemes(signer.Public())
	if err != nil {
		return nil, err
	}
	topic, err := cryptoutil.TopicFromCert(leaf)
	if err != nil {
		return nil, fmt.Errorf("APNs identity: extracting topic from the push certificate: %w", err)
	}
	sum := sha256.Sum256(leaf.Raw)
	return &APNSIdentity{
		leaf:   leaf,
		signer: signer,
		cert: tls.Certificate{
			Certificate:                  [][]byte{leaf.Raw},
			PrivateKey:                   apnsTLSSigner{Signer: signer, logger: logger},
			Leaf:                         leaf,
			SupportedSignatureAlgorithms: schemes,
		},
		topic: topic,
		token: hex.EncodeToString(sum[:]),
	}, nil
}

// ErrAPNSSign is the error a push's TLS handshake fails with when the push certificate's key can't sign. The signer's own error is only logged.
var ErrAPNSSign = errors.New("signing with the APNs push certificate's key failed, see the Fleet server logs")

/*
apnsTLSSigner is the private key of the push identity's TLS certificate. It signs with the push certificate's key, and when that fails it logs the error and returns ErrAPNSSign instead.

The error of a TLS handshake reaches whoever triggered the push: it's in the per-device errors of the push response, which the API returns when an MDM command can't be delivered. A KMS signer's error names the key ARN and has the AWS error text, which for an access denied error includes the assumed role's ARN, so it stays in the server log.
*/
type apnsTLSSigner struct {
	crypto.Signer
	logger *slog.Logger
}

func (s apnsTLSSigner) Sign(rand io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	sig, err := s.Signer.Sign(rand, digest, opts)
	if err != nil {
		s.logger.ErrorContext(context.Background(), "signing the APNs TLS handshake with the push certificate's key", "err", err)
		return nil, ErrAPNSSign
	}
	return sig, nil
}

/*
apnsSignatureSchemes returns the TLS signature schemes the push identity may sign its handshake with, from the type of its public key.

For RSA keys these are RSA-PSS (with a salt length equal to the hash length, which is what Go's TLS stack uses) and PKCS #1 v1.5, each with SHA-256, SHA-384 or SHA-512, all of which AWS KMS can sign. SHA-1 is left out because KMS can't sign it.

Other key types are refused. Apple's Push Certificates Portal only accepts RSA 2048 keys, and an ECDSA key would also need the schemes limited to the one hash KMS pairs with each curve, which can't be tested against Apple.
*/
func apnsSignatureSchemes(pub crypto.PublicKey) ([]tls.SignatureScheme, error) {
	switch pub.(type) {
	case *rsa.PublicKey:
		return []tls.SignatureScheme{
			tls.PSSWithSHA256, tls.PSSWithSHA384, tls.PSSWithSHA512,
			tls.PKCS1WithSHA256, tls.PKCS1WithSHA384, tls.PKCS1WithSHA512,
		}, nil
	default:
		return nil, fmt.Errorf("APNs identity: unsupported %T key, Apple push certificates have RSA keys", pub)
	}
}

// Certificate returns the push certificate.
func (id *APNSIdentity) Certificate() *x509.Certificate {
	return id.leaf
}

// Topic returns the APNs topic of the push certificate.
func (id *APNSIdentity) Topic() string {
	return id.topic
}

// TLSCertificate returns the TLS client certificate for connections to APNs, whose private key is the signer.
func (id *APNSIdentity) TLSCertificate() *tls.Certificate {
	cert := id.cert
	return &cert
}

// StaleToken returns the token NanoMDM uses to know whether the push certificate changed: the hex SHA-256 of the certificate. It's constant for an identity.
func (id *APNSIdentity) StaleToken() string {
	return id.token
}

// CheckSignature signs a random digest with the scheme a TLS 1.3 handshake uses (RSA-PSS with SHA-256) and verifies it with the certificate's public key. It catches a signer that can describe its key but can't sign with it, such as a missing kms:Sign permission, before the first push needs it.
func (id *APNSIdentity) CheckSignature() error {
	digest := make([]byte, sha256.Size)
	if _, err := rand.Read(digest); err != nil {
		return fmt.Errorf("APNs identity: generating test digest: %w", err)
	}
	switch pub := id.leaf.PublicKey.(type) {
	case *rsa.PublicKey:
		opts := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}
		sig, err := id.signer.Sign(rand.Reader, digest, opts)
		if err != nil {
			return fmt.Errorf("APNs identity: test signature: %w", err)
		}
		if err := rsa.VerifyPSS(pub, crypto.SHA256, digest, sig, opts); err != nil {
			return fmt.Errorf("APNs identity: test signature doesn't verify with the push certificate: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("APNs identity: unsupported %T key, Apple push certificates have RSA keys", pub)
	}
}

// apnsIdentity, when set, is the push identity used instead of the push certificate and key stored in the database.
var apnsIdentity atomic.Pointer[APNSIdentity]

// SetAPNSIdentity configures the push identity from the server configuration. A nil identity uses the push certificate and key stored in the database, which is the default. Called once at server startup.
func SetAPNSIdentity(id *APNSIdentity) {
	apnsIdentity.Store(id)
}

// ConfiguredAPNSIdentity returns the push identity set with SetAPNSIdentity, or nil if the push certificate and key stored in the database are used.
func ConfiguredAPNSIdentity() *APNSIdentity {
	return apnsIdentity.Load()
}

// tbCleanup is the subset of testing.TB that SetAPNSIdentityForTest needs, kept as a local interface so the testing package stays out of this file's production import graph.
type tbCleanup interface {
	Cleanup(func())
}

// SetAPNSIdentityForTest sets the push identity for the duration of a test, restoring the previous value on cleanup.
func SetAPNSIdentityForTest(t tbCleanup, id *APNSIdentity) {
	prev := apnsIdentity.Swap(id)
	t.Cleanup(func() {
		apnsIdentity.Store(prev)
	})
}
