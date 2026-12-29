package tokenpki

import (
	"testing"

	"github.com/stretchr/testify/require"
)

var noPEMInputs = map[string][]byte{
	"nil":       nil,
	"empty":     {},
	"garbage":   []byte("not pem"),
	"empty pem": []byte("-----BEGIN RSA PRIVATE KEY-----\n"),
}

func TestRSAKeyFromPEMNoBlock(t *testing.T) {
	for name, in := range noPEMInputs {
		t.Run(name, func(t *testing.T) {
			key, err := RSAKeyFromPEM(in)
			require.ErrorContains(t, err, "no PEM block found")
			require.Nil(t, key)
		})
	}
}

func TestCertificateFromPEMNoBlock(t *testing.T) {
	for name, in := range noPEMInputs {
		t.Run(name, func(t *testing.T) {
			cert, err := CertificateFromPEM(in)
			require.ErrorContains(t, err, "no PEM block found")
			require.Nil(t, cert)
		})
	}
}
