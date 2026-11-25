package mdmcrypto

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/crypto/awskms"
	"github.com/fleetdm/fleet/v4/server/mdm/crypto/awskms/awskmstest"
	"github.com/fleetdm/fleet/v4/server/mdm/scep/depot"
	"github.com/fleetdm/fleet/v4/server/mock"
	scepmock "github.com/fleetdm/fleet/v4/server/mock/scep"
	"github.com/jmoiron/sqlx"
	"github.com/smallstep/pkcs7"
	"github.com/stretchr/testify/require"
)

const testKMSKeyARN = "arn:aws:kms:us-east-1:111122223333:key/1234abcd-12ab-34cd-56ef-1234567890ab"

// newKMSCA returns a CA whose key is behind a fake AWS KMS client backed by key, with a self-signed CA certificate made through KMS.
func newKMSCA(t *testing.T, cn string, key crypto.Signer) *StaticCA {
	signer, err := awskms.New(context.Background(), awskmstest.NewClient(testKMSKeyARN, key), testKMSKeyARN)
	require.NoError(t, err)

	ca, err := NewStaticCA(selfSignedCACert(t, cn, signer), signer)
	require.NoError(t, err)
	return ca
}

// selfSignedCACert returns a self-signed CA certificate made with signer.
func selfSignedCACert(t *testing.T, cn string, signer crypto.Signer) *x509.Certificate {
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, signer.Public(), signer)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert
}

func testKeys(t *testing.T) map[string]crypto.Signer {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	p256Key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	p384Key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	return map[string]crypto.Signer{"RSA_2048": rsaKey, "ECC_NIST_P256": p256Key, "ECC_NIST_P384": p384Key}
}

func TestNewStaticCA(t *testing.T) {
	keys := testKeys(t)
	ca := newKMSCA(t, "KMS CA", keys["ECC_NIST_P384"])

	cert, signer, err := ca.KeyPair(context.Background())
	require.NoError(t, err)
	require.Same(t, ca.Certificate(), cert)
	require.False(t, SupportsSCEP(signer))

	_, err = NewStaticCA(cert, keys["ECC_NIST_P256"])
	require.ErrorContains(t, err, `the public key of CA certificate "KMS CA" does not match the public key of its signer`)
	_, err = NewStaticCA(nil, signer)
	require.Error(t, err)
}

type deniedSignClient struct{ *awskmstest.Client }

func (c deniedSignClient) Sign(context.Context, *kms.SignInput, ...func(*kms.Options)) (*kms.SignOutput, error) {
	return nil, errors.New("AccessDeniedException: not authorized to perform kms:Sign")
}

// otherKeySigner reports pub as its public key but signs with another key.
type otherKeySigner struct {
	crypto.Signer
	pub crypto.PublicKey
}

func (s otherKeySigner) Public() crypto.PublicKey { return s.pub }

func TestStaticCACheckSignature(t *testing.T) {
	keys := testKeys(t)
	p521Key, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	require.NoError(t, err)
	keys["ECC_NIST_P521"] = p521Key

	for name, key := range keys {
		t.Run(name, func(t *testing.T) {
			client := awskmstest.NewClient(testKMSKeyARN, key)
			signer, err := awskms.New(context.Background(), client, testKMSKeyARN)
			require.NoError(t, err)
			ca, err := NewStaticCA(selfSignedCACert(t, "KMS CA "+name, key), signer)
			require.NoError(t, err)

			require.NoError(t, ca.CheckSignature())
			require.Equal(t, 1, client.SignCalls, "one test signature")
		})
	}

	t.Run("kms:Sign denied", func(t *testing.T) {
		key := keys["ECC_NIST_P384"]
		signer, err := awskms.New(context.Background(), deniedSignClient{awskmstest.NewClient(testKMSKeyARN, key)}, testKMSKeyARN)
		require.NoError(t, err)
		ca, err := NewStaticCA(selfSignedCACert(t, "KMS CA", key), signer)
		require.NoError(t, err)
		require.ErrorContains(t, ca.CheckSignature(), "kms:Sign")
	})

	t.Run("signer signs with another key", func(t *testing.T) {
		otherRSA, err := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, err)
		otherP256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		for name, other := range map[string]crypto.Signer{"RSA_2048": otherRSA, "ECC_NIST_P256": otherP256} {
			key := keys[name]
			ca, err := NewStaticCA(selfSignedCACert(t, "CA "+name, key), otherKeySigner{Signer: other, pub: key.Public()})
			require.NoError(t, err)
			require.ErrorContains(t, ca.CheckSignature(), `test signature doesn't verify with certificate "CA `+name+`"`)
		}
	})
}

func TestDatastoreCA(t *testing.T) {
	ds := new(mock.Store)
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
		_ sqlx.QueryerContext,
	) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
			fleet.MDMAssetCACert: {Value: testCert},
			fleet.MDMAssetCAKey:  {Value: testKey},
		}, nil
	}

	cert, signer, err := NewDatastoreCA(ds).KeyPair(context.Background())
	require.NoError(t, err)
	require.Equal(t, "Generic-cert", cert.Subject.CommonName)
	require.True(t, SupportsSCEP(signer))

	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
		_ sqlx.QueryerContext,
	) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return nil, errors.New("test error")
	}
	_, _, err = NewDatastoreCA(ds).KeyPair(context.Background())
	require.ErrorContains(t, err, "loading Apple MDM CA from the database")
}

// TestACMEIssuanceWithKMSCA signs a CSR the way ACME finalization does (through the SCEP depot signer with the CA's signer), and checks that the issued certificate verifies against the CA on check-in, while the CA stored in the database is a different one.
func TestACMEIssuanceWithKMSCA(t *testing.T) {
	dbCAPEM, _, _ := generateRootCertificate(t, nil)
	ds := new(mock.Store)
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
		_ sqlx.QueryerContext,
	) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
			fleet.MDMAssetCACert: {Value: dbCAPEM},
		}, nil
	}

	for name, key := range testKeys(t) {
		t.Run(name, func(t *testing.T) {
			ca := newKMSCA(t, "KMS CA "+name, key)

			var stored []*x509.Certificate
			signer := depot.NewSigner(&scepmock.Depot{
				CAFunc: func([]byte) ([]*x509.Certificate, *rsa.PrivateKey, error) {
					return nil, nil, errors.New("the depot CA must not be used")
				},
				SerialFunc: func() (*big.Int, error) { return big.NewInt(42), nil },
				PutFunc: func(_ string, crt *x509.Certificate) error {
					stored = append(stored, crt)
					return nil
				},
			}, depot.WithValidityDays(30), depot.WithCASigner(ca))

			deviceKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
			require.NoError(t, err)
			csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "device"}}, deviceKey)
			require.NoError(t, err)
			csr, err := x509.ParseCertificateRequest(csrDER)
			require.NoError(t, err)

			cert, err := signer.SignX509CSRWithCallback(csr, pkix.Name{CommonName: "Fleet Identity"}, nil)
			require.NoError(t, err)
			require.Equal(t, int64(42), cert.SerialNumber.Int64())
			require.Equal(t, ca.Certificate().RawSubject, cert.RawIssuer)
			require.NoError(t, cert.CheckSignatureFrom(ca.Certificate()))
			require.Equal(t, []*x509.Certificate{cert}, stored)

			// Only trusted on check-in when the CA is configured.
			require.ErrorContains(t, NewSCEPVerifier(ds).Verify(context.Background(), cert), "certificate signed by unknown authority")
			require.NoError(t, NewSCEPVerifier(ds, ca.Certificate()).Verify(context.Background(), cert))
		})
	}
}

func TestSCEPVerifierAdditionalCAs(t *testing.T) {
	dbCAPEM, dbCA, dbKey := generateRootCertificate(t, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	_, fromDB := generateClientCertificate(t, dbCA, dbKey)
	_, oldCA, oldKey := generateRootCertificate(t, nil)
	_, fromOld := generateClientCertificate(t, oldCA, oldKey)
	// A CA restricted to server auth only issues client certificates thanks to the key usage relaxation, which must not leak to the other CAs.
	_, serverOnlyCA, serverOnlyKey := generateRootCertificate(t, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})
	_, fromServerOnly := generateClientCertificate(t, serverOnlyCA, serverOnlyKey)
	_, untrustedCA, untrustedKey := generateRootCertificate(t, nil)
	_, fromUntrusted := generateClientCertificate(t, untrustedCA, untrustedKey)

	ds := new(mock.Store)
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
		_ sqlx.QueryerContext,
	) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
			fleet.MDMAssetCACert: {Value: dbCAPEM},
		}, nil
	}
	verifier := NewSCEPVerifier(ds, oldCA, serverOnlyCA)

	for name, c := range map[string]struct {
		cert    *x509.Certificate
		wantErr string
	}{
		"issued by the database CA":                        {cert: fromDB},
		"issued by an additional CA":                       {cert: fromOld},
		"issued by an additional CA with other key usages": {cert: fromServerOnly},
		"issued by an untrusted CA":                        {cert: fromUntrusted, wantErr: "certificate signed by unknown authority"},
	} {
		t.Run(name, func(t *testing.T) {
			err := verifier.Verify(context.Background(), c.cert)
			if c.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, c.wantErr)
			}
		})
	}
}

func TestSignWithProfileSigningCA(t *testing.T) {
	// The CA stored in the database must not be used when a profile signing CA is configured.
	ds := new(mock.Store)
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
		_ sqlx.QueryerContext,
	) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return nil, errors.New("the database CA must not be used")
	}

	profile := []byte("<plist>profile</plist>")
	for name, key := range testKeys(t) {
		t.Run(name, func(t *testing.T) {
			ca := newKMSCA(t, "Profile signer "+name, key)
			SetProfileSigningCAForTest(t, ca)

			signed, err := Sign(context.Background(), profile, ds)
			require.NoError(t, err)

			p7, err := pkcs7.Parse(signed)
			require.NoError(t, err)
			require.Equal(t, profile, p7.Content)
			require.NoError(t, p7.Verify())
			require.Len(t, p7.Signers, 1)
			require.Equal(t, ca.Certificate().Raw, p7.GetOnlySigner().Raw)
		})
	}

	_, err := Sign(context.Background(), profile, ds)
	require.ErrorContains(t, err, "the database CA must not be used")
}

/*
TestSignWithEndEntityProfileSigner signs a profile with an end-entity profile signing certificate rather than a CA: CA:FALSE, key usage digital signature, extended key usage email protection, and an EC P-384 key in KMS, issued by a signing CA under a root.

Only the signer's certificate is included in the signature, not its issuing chain, the same as with a CA as the profile signer.
*/
func TestSignWithEndEntityProfileSigner(t *testing.T) {
	ds := new(mock.Store)
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
		_ sqlx.QueryerContext,
	) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return nil, errors.New("the database CA must not be used")
	}

	newKey := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		require.NoError(t, err)
		return key
	}
	issue := func(tmpl, parent *x509.Certificate, pub crypto.PublicKey, parentKey crypto.Signer) *x509.Certificate {
		tmpl.NotBefore = time.Now().Add(-time.Minute)
		tmpl.NotAfter = time.Now().Add(time.Hour)
		tmpl.BasicConstraintsValid = true
		if parent == nil {
			parent = tmpl
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, parentKey)
		require.NoError(t, err)
		cert, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		return cert
	}

	rootKey := newKey()
	root := issue(&x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "Root CA"},
		KeyUsage:     x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		IsCA:         true,
	}, nil, rootKey.Public(), rootKey)
	signingCAKey := newKey()
	signingCA := issue(&x509.Certificate{
		SerialNumber:   big.NewInt(2),
		Subject:        pkix.Name{CommonName: "Signing CA"},
		KeyUsage:       x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		ExtKeyUsage:    []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection},
		IsCA:           true,
		MaxPathLenZero: true,
	}, root, signingCAKey.Public(), rootKey)

	kmsSigner, err := awskms.New(context.Background(), awskmstest.NewClient(testKMSKeyARN, newKey()), testKMSKeyARN)
	require.NoError(t, err)
	leaf := issue(&x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: "Profile Signer"},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection},
		IsCA:         false,
	}, signingCA, kmsSigner.Public(), signingCAKey)

	ca, err := NewStaticCA(leaf, kmsSigner)
	require.NoError(t, err)
	SetProfileSigningCAForTest(t, ca)

	profile := []byte("<plist>profile</plist>")
	signed, err := Sign(context.Background(), profile, ds)
	require.NoError(t, err)

	p7, err := pkcs7.Parse(signed)
	require.NoError(t, err)
	require.Equal(t, profile, p7.Content)
	require.NoError(t, p7.Verify())
	require.Equal(t, leaf.Raw, p7.GetOnlySigner().Raw)
	require.Len(t, p7.Signers, 1)
	require.True(t, p7.Signers[0].DigestAlgorithm.Algorithm.Equal(pkcs7.OIDDigestAlgorithmSHA384))
	require.Len(t, p7.Certificates, 1)

	// The signer chains to the root through the signing CA, for email protection (CMS signing).
	roots, intermediates := x509.NewCertPool(), x509.NewCertPool()
	roots.AddCert(root)
	intermediates.AddCert(signingCA)
	_, err = p7.GetOnlySigner().Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}})
	require.NoError(t, err)
}

func TestSCEPUnsupportedCAError(t *testing.T) {
	var err error = &SCEPUnsupportedCAError{}
	require.Contains(t, err.Error(), "Devices must enroll with ACME")
	var coder interface{ StatusCode() int }
	require.ErrorAs(t, err, &coder)
	require.NotNil(t, coder)
	require.Equal(t, http.StatusForbidden, coder.StatusCode())
}
