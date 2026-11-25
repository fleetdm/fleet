package awskms_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/fleetdm/fleet/v4/server/mdm/crypto/awskms"
	"github.com/fleetdm/fleet/v4/server/mdm/crypto/awskms/awskmstest"
	"github.com/stretchr/testify/require"
)

const testKeyARN = "arn:aws:kms:us-east-1:111122223333:key/1234abcd-12ab-34cd-56ef-1234567890ab"

func TestSigner(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	p256Key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	p384Key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)

	cases := []struct {
		name string
		key  crypto.Signer
		// wantSigAlg is the certificate signature algorithm crypto/x509 picks for the key.
		wantSigAlg x509.SignatureAlgorithm
	}{
		{"RSA_2048", rsaKey, x509.SHA256WithRSA},
		{"ECC_NIST_P256", p256Key, x509.ECDSAWithSHA256},
		{"ECC_NIST_P384", p384Key, x509.ECDSAWithSHA384},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client := awskmstest.NewClient(testKeyARN, c.key)
			signer, err := awskms.New(context.Background(), client, testKeyARN)
			require.NoError(t, err)
			require.True(t, c.key.Public().(interface{ Equal(crypto.PublicKey) bool }).Equal(signer.Public()))

			// A self-signed CA certificate made with the KMS signer verifies with the local public key, which shows the signature (ASN.1 DER for ECDSA) is in the form crypto/x509 expects.
			tmpl := &x509.Certificate{
				SerialNumber:          big.NewInt(1),
				Subject:               pkix.Name{CommonName: "KMS test CA"},
				NotBefore:             time.Now().Add(-time.Minute),
				NotAfter:              time.Now().Add(time.Hour),
				KeyUsage:              x509.KeyUsageCertSign,
				BasicConstraintsValid: true,
				IsCA:                  true,
			}
			der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, signer.Public(), signer)
			require.NoError(t, err)
			cert, err := x509.ParseCertificate(der)
			require.NoError(t, err)
			require.Equal(t, c.wantSigAlg, cert.SignatureAlgorithm)
			require.NoError(t, cert.CheckSignatureFrom(cert))
			require.Equal(t, 1, client.SignCalls)
		})
	}

	t.Run("RSA-PSS", func(t *testing.T) {
		signer, err := awskms.New(context.Background(), awskmstest.NewClient(testKeyARN, rsaKey), testKeyARN)
		require.NoError(t, err)
		digest := sha512.Sum384([]byte("hello"))
		opts := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA384}
		sig, err := signer.Sign(rand.Reader, digest[:], opts)
		require.NoError(t, err)
		require.NoError(t, rsa.VerifyPSS(&rsaKey.PublicKey, crypto.SHA384, digest[:], sig, opts))

		_, err = signer.Sign(rand.Reader, digest[:], &rsa.PSSOptions{SaltLength: 20, Hash: crypto.SHA384})
		require.ErrorContains(t, err, "salt length")
	})

	t.Run("hash does not match curve", func(t *testing.T) {
		client := awskmstest.NewClient(testKeyARN, p384Key)
		signer, err := awskms.New(context.Background(), client, testKeyARN)
		require.NoError(t, err)
		digest := sha256.Sum256([]byte("hello"))
		_, err = signer.Sign(rand.Reader, digest[:], crypto.SHA256)
		require.ErrorContains(t, err, "not supported with key spec ECC_NIST_P384")
		require.Zero(t, client.SignCalls)
	})

	t.Run("digest length does not match hash", func(t *testing.T) {
		signer, err := awskms.New(context.Background(), awskmstest.NewClient(testKeyARN, p256Key), testKeyARN)
		require.NoError(t, err)
		_, err = signer.Sign(rand.Reader, []byte("short"), crypto.SHA256)
		require.ErrorContains(t, err, "digest is 5 bytes")
	})

	t.Run("key cannot sign", func(t *testing.T) {
		client := awskmstest.NewClient(testKeyARN, rsaKey)
		client.KeyUsage = types.KeyUsageTypeEncryptDecrypt
		_, err := awskms.New(context.Background(), client, testKeyARN)
		require.ErrorContains(t, err, "SIGN_VERIFY is required")
	})

	t.Run("alias is resolved once", func(t *testing.T) {
		const aliasARN = "arn:aws:kms:us-east-1:111122223333:alias/fleet-ca"
		client := awskmstest.NewClient(testKeyARN, p256Key)
		client.Aliases = []string{aliasARN}
		signer, err := awskms.New(context.Background(), client, aliasARN)
		require.NoError(t, err)

		// Sign names the key the alias pointed to at startup, not the alias, so moving the alias doesn't change the key.
		digest := sha256.Sum256([]byte("hello"))
		sig, err := signer.Sign(rand.Reader, digest[:], crypto.SHA256)
		require.NoError(t, err)
		require.True(t, ecdsa.VerifyASN1(&p256Key.PublicKey, digest[:], sig))
		require.Equal(t, []string{testKeyARN}, client.SignKeyIDs)
	})

	t.Run("unknown key", func(t *testing.T) {
		_, err := awskms.New(context.Background(), awskmstest.NewClient(testKeyARN, rsaKey), "arn:aws:kms:us-east-1:111122223333:key/other")
		require.ErrorContains(t, err, "getting public key")
	})
}

func TestParseKeyARN(t *testing.T) {
	parsed, err := awskms.ParseKeyARN(testKeyARN)
	require.NoError(t, err)
	require.Equal(t, "us-east-1", parsed.Region)

	for _, bad := range []string{
		"",
		"1234abcd-12ab-34cd-56ef-1234567890ab",
		"alias/fleet-ca",
		"arn:aws:secretsmanager:us-east-1:111122223333:secret:fleet",
	} {
		_, err := awskms.ParseKeyARN(bad)
		require.Error(t, err, bad)
	}
}
