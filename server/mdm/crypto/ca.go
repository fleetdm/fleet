package mdmcrypto

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/assets"
)

// CA is a certificate authority used by Apple MDM: the CA that issues device identity certificates (over ACME and SCEP), or the one that signs configuration profiles. The private key is only used through a crypto.Signer, so it can be an RSA or ECDSA key and doesn't have to be held by Fleet.
type CA interface {
	// KeyPair returns the CA certificate and a signer for its private key.
	KeyPair(ctx context.Context) (*x509.Certificate, crypto.Signer, error)
}

// DatastoreCA is the Apple MDM CA stored in the database (the ca_cert and ca_key MDM config assets), which Fleet generates when Apple MDM is turned on. This is the default.
type DatastoreCA struct {
	ds fleet.MDMAssetRetriever
}

var _ CA = (*DatastoreCA)(nil)

// NewDatastoreCA returns the Apple MDM CA stored in the database. The key pair is loaded on every call, so a CA replaced by turning Apple MDM off and on again is used without a restart.
func NewDatastoreCA(ds fleet.MDMAssetRetriever) *DatastoreCA {
	return &DatastoreCA{ds: ds}
}

// KeyPair implements CA.
func (c *DatastoreCA) KeyPair(ctx context.Context) (*x509.Certificate, crypto.Signer, error) {
	keyPair, err := assets.CAKeyPair(ctx, c.ds)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "loading Apple MDM CA from the database")
	}
	signer, ok := keyPair.PrivateKey.(crypto.Signer)
	if !ok {
		return nil, nil, ctxerr.New(ctx, "apple mdm ca private key is not a crypto.Signer")
	}
	return keyPair.Leaf, signer, nil
}

// StaticCA is a CA whose certificate and signer are set once, at server startup, for a CA whose private key Fleet doesn't hold, such as an AWS KMS key.
type StaticCA struct {
	cert   *x509.Certificate
	signer crypto.Signer
}

var _ CA = (*StaticCA)(nil)

// NewStaticCA returns a CA with the given certificate and signer. It returns an error if the certificate's public key isn't the signer's public key.
func NewStaticCA(cert *x509.Certificate, signer crypto.Signer) (*StaticCA, error) {
	if cert == nil || signer == nil {
		return nil, errors.New("a CA certificate and signer are required")
	}
	pub, ok := cert.PublicKey.(interface{ Equal(crypto.PublicKey) bool })
	if !ok || !pub.Equal(signer.Public()) {
		return nil, fmt.Errorf("the public key of CA certificate %q does not match the public key of its signer", cert.Subject.CommonName)
	}
	return &StaticCA{cert: cert, signer: signer}, nil
}

// KeyPair implements CA.
func (c *StaticCA) KeyPair(context.Context) (*x509.Certificate, crypto.Signer, error) {
	return c.cert, c.signer, nil
}

// Certificate returns the CA certificate.
func (c *StaticCA) Certificate() *x509.Certificate {
	return c.cert
}

// CheckSignature signs a random digest with the scheme crypto/x509 uses for the key (RSA PKCS #1 v1.5 with SHA-256, or ECDSA with the hash that matches the curve) and verifies it with the certificate's public key. It catches a signer that can describe its key but can't sign with it, such as a missing kms:Sign permission, before the first certificate or profile needs it.
func (c *StaticCA) CheckSignature() error {
	var hash crypto.Hash
	switch pub := c.cert.PublicKey.(type) {
	case *rsa.PublicKey:
		hash = crypto.SHA256
	case *ecdsa.PublicKey:
		switch pub.Curve {
		case elliptic.P256():
			hash = crypto.SHA256
		case elliptic.P384():
			hash = crypto.SHA384
		case elliptic.P521():
			hash = crypto.SHA512
		default:
			return fmt.Errorf("certificate %q: unsupported elliptic curve %s", c.cert.Subject.CommonName, pub.Curve.Params().Name)
		}
	default:
		return fmt.Errorf("certificate %q: unsupported %T key", c.cert.Subject.CommonName, pub)
	}

	digest := make([]byte, hash.Size())
	if _, err := rand.Read(digest); err != nil {
		return fmt.Errorf("generating test digest: %w", err)
	}
	sig, err := c.signer.Sign(rand.Reader, digest, hash)
	if err != nil {
		return fmt.Errorf("test signature with the key of certificate %q: %w", c.cert.Subject.CommonName, err)
	}
	switch pub := c.cert.PublicKey.(type) {
	case *rsa.PublicKey:
		err = rsa.VerifyPKCS1v15(pub, hash, digest, sig)
	case *ecdsa.PublicKey:
		if !ecdsa.VerifyASN1(pub, digest, sig) {
			err = errors.New("invalid ECDSA signature")
		}
	}
	if err != nil {
		return fmt.Errorf("test signature doesn't verify with certificate %q: %w", c.cert.Subject.CommonName, err)
	}
	return nil
}

// SupportsSCEP reports whether a CA with this signer can serve SCEP enrollment of Apple MDM identities. SCEP requests are encrypted to the CA certificate, so the CA has to decrypt them, which needs an RSA private key that Fleet holds. A key that can only sign, like an ECDSA key or a KMS signing key, can't.
func SupportsSCEP(signer crypto.Signer) bool {
	_, ok := signer.(*rsa.PrivateKey)
	return ok
}

// SCEPUnsupportedCAError is returned for SCEP enrollment of an Apple MDM identity when the Apple MDM CA can't serve SCEP (see SupportsSCEP). Devices have to enroll with ACME instead.
type SCEPUnsupportedCAError struct{}

func (e *SCEPUnsupportedCAError) Error() string {
	return "SCEP enrollment is not available because the Apple MDM CA is not an RSA key held by Fleet, which SCEP requires to decrypt requests. Devices must enroll with ACME."
}

// StatusCode implements the kithttp StatusCoder interface.
func (e *SCEPUnsupportedCAError) StatusCode() int { return http.StatusForbidden }
