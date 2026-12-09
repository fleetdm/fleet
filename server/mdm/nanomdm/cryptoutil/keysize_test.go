package cryptoutil

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/smallstep/pkcs7"
	"github.com/stretchr/testify/require"
)

func TestValidatePKCS7CertPublicKeys(t *testing.T) {
	signer, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	// Generating real 8k+ RSA keys takes seconds; the check only reads N, so a crafted odd modulus is enough.
	rsaOfBits := func(bits int) *rsa.PublicKey {
		n := new(big.Int).Lsh(big.NewInt(1), uint(bits-1))
		return &rsa.PublicKey{N: n.Add(n, big.NewInt(1)), E: 65537}
	}
	certDER := func(pub crypto.PublicKey) []byte {
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(1),
			Subject:      pkix.Name{CommonName: "test"},
			NotBefore:    time.Now(),
			NotAfter:     time.Now().Add(time.Hour),
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, signer)
		require.NoError(t, err)
		return der
	}
	p7Of := func(certs ...[]byte) []byte {
		data, err := pkcs7.DegenerateCertificate(slices.Concat(certs...))
		require.NoError(t, err)
		return data
	}
	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	cases := []struct {
		name    string
		data    []byte
		wantErr string
	}{
		{"no certificates", p7Of(), ""},
		{"ecdsa", p7Of(certDER(&signer.PublicKey)), ""},
		{"rsa 2048", p7Of(certDER(rsaOfBits(2048))), ""},
		{"rsa at limit", p7Of(certDER(rsaOfBits(8192))), ""},
		{"rsa over limit", p7Of(certDER(rsaOfBits(8193))), "RSA public key size is larger than supported: 8193"},
		{"rsa way over limit", p7Of(certDER(rsaOfBits(65536))), "RSA public key size is larger than supported: 65536"},
		{"ed25519", p7Of(certDER(edPub)), "unsupported public key type: ed25519.PublicKey"},
		{"oversized key after a valid one", p7Of(certDER(&signer.PublicKey), certDER(rsaOfBits(8193))), "larger than supported"},
		{"not pkcs7", []byte("not pkcs7"), "parsing pkcs7"},
		{"empty", nil, "parsing pkcs7"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidatePKCS7CertPublicKeys(c.data)
			if c.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, c.wantErr)
		})
	}
}
