package depot

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"time"

	"github.com/fleetdm/fleet/v4/server/mdm/cryptoutil"
	"github.com/smallstep/scep"
)

// Signer signs x509 certificates and stores them in a Depot
type Signer struct {
	depot         Depot
	ca            CASigner
	caPass        string
	validityDays  int
	serverAttrs   bool
	signatureAlgo x509.SignatureAlgorithm
}

// Option customizes Signer
type Option func(*Signer)

// NewSigner creates a new Signer
func NewSigner(depot Depot, opts ...Option) *Signer {
	s := &Signer{
		depot:         depot,
		validityDays:  365,
		signatureAlgo: 0,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// WithSignatureAlgorithm sets the signature algorithm to be used to sign certificates.
// When set to a non-zero value, this would take preference over the default behaviour of
// matching the signing algorithm from the x509 CSR.
func WithSignatureAlgorithm(a x509.SignatureAlgorithm) Option {
	return func(s *Signer) {
		s.signatureAlgo = a
	}
}

// CASigner provides a CA certificate and a signer for its private key.
type CASigner interface {
	KeyPair(ctx context.Context) (*x509.Certificate, crypto.Signer, error)
}

// WithCASigner makes the Signer sign certificates with ca instead of the Depot's CA, so the CA's private key can be any crypto.Signer (for example an ECDSA key, or a key held in a KMS) rather than an *rsa.PrivateKey. The Depot is still used for serial numbers and to store the certificates it signs.
func WithCASigner(ca CASigner) Option {
	return func(s *Signer) {
		s.ca = ca
	}
}

// WithCAPass specifies the password to use with an encrypted CA key
func WithCAPass(pass string) Option {
	return func(s *Signer) {
		s.caPass = pass
	}
}

// WithValidityDays sets the validity period new certs will use
func WithValidityDays(v int) Option {
	return func(s *Signer) {
		s.validityDays = v
	}
}

func WithSeverAttrs() Option {
	return func(s *Signer) {
		s.serverAttrs = true
	}
}

// SignCSR signs a certificate using Signer's Depot CA
func (s *Signer) SignCSR(m *scep.CSRReqMessage) (*x509.Certificate, error) {
	return s.Signx509CSR(m.CSR)
}

func (s *Signer) Signx509CSR(csr *x509.CertificateRequest) (*x509.Certificate, error) {
	return s.SignX509CSRWithCallback(csr, csr.Subject, func(tmpl *x509.Certificate) {
		tmpl.DNSNames = csr.DNSNames
		tmpl.EmailAddresses = csr.EmailAddresses
		tmpl.IPAddresses = csr.IPAddresses
		tmpl.URIs = csr.URIs
	})
}

// SignX509CSRWithCallback signs a certificate using Signer's Depot CA with a custom callback to modify the certificate template.
func (s *Signer) SignX509CSRWithCallback(csr *x509.CertificateRequest, subject pkix.Name, callback func(tmpl *x509.Certificate)) (*x509.Certificate, error) {
	if err := csr.CheckSignature(); err != nil {
		return nil, fmt.Errorf("checking CSR signature: %w", err)
	}
	id, err := cryptoutil.GenerateSubjectKeyID(csr.PublicKey)
	if err != nil {
		return nil, err
	}
	serial, err := s.depot.Serial()
	if err != nil {
		return nil, err
	}

	var signatureAlgo x509.SignatureAlgorithm
	if s.signatureAlgo != 0 {
		signatureAlgo = s.signatureAlgo
	}

	// create cert template
	tmpl := &x509.Certificate{
		SerialNumber:       serial,
		Subject:            subject,
		NotBefore:          time.Now().Add(time.Second * -600).UTC(),
		NotAfter:           time.Now().AddDate(0, 0, s.validityDays).UTC(),
		SubjectKeyId:       id,
		KeyUsage:           x509.KeyUsageDigitalSignature,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		SignatureAlgorithm: signatureAlgo,
	}
	if callback != nil {
		callback(tmpl)
	}

	if s.serverAttrs {
		tmpl.KeyUsage |= x509.KeyUsageDataEncipherment | x509.KeyUsageKeyEncipherment
		tmpl.ExtKeyUsage = append(tmpl.ExtKeyUsage, x509.ExtKeyUsageServerAuth)
	}

	caCert, caKey, err := s.caKeyPair()
	if err != nil {
		return nil, err
	}

	crtBytes, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, csr.PublicKey, caKey)
	if err != nil {
		return nil, err
	}

	crt, err := x509.ParseCertificate(crtBytes)
	if err != nil {
		return nil, err
	}

	name := certName(crt)

	if err := s.depot.Put(name, crt); err != nil {
		return nil, err
	}

	return crt, nil
}

// caKeyPair returns the CA certificate and private key used to sign certificates.
func (s *Signer) caKeyPair() (*x509.Certificate, crypto.Signer, error) {
	if s.ca != nil {
		// The depot interfaces don't receive a context.
		return s.ca.KeyPair(context.Background())
	}
	caCerts, caKey, err := s.depot.CA([]byte(s.caPass))
	if err != nil {
		return nil, nil, err
	}
	return caCerts[0], caKey, nil
}

func certName(crt *x509.Certificate) string {
	if crt.Subject.CommonName != "" {
		return crt.Subject.CommonName
	}
	return string(crt.Signature)
}
