package assets

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/crypto/awskms"
	"github.com/fleetdm/fleet/v4/server/mdm/crypto/awskms/awskmstest"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push/nanopush"
	nanomdm_pushsvc "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push/service"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/jmoiron/sqlx"
	nanolog "github.com/micromdm/nanolib/log"
	"github.com/stretchr/testify/require"
)

const (
	testAPNSTopic  = "com.apple.mgmt.External.e3b8ceac-1f18-2c8e-8a63-dd17d99435d9"
	testAPNSKeyARN = "arn:aws:kms:us-east-1:111122223333:key/1234abcd-12ab-34cd-56ef-1234567890ab"
)

// testPushCert returns a push certificate for key's public key with the given UID (the APNs topic), signed by a throwaway issuer.
func testPushCert(t *testing.T, pub crypto.PublicKey, uid string) *x509.Certificate {
	issuerKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	issuer := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Apple Application Integration 2 Certification Authority"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	subject := pkix.Name{CommonName: "APSP:" + uid}
	if uid != "" {
		subject.ExtraNames = []pkix.AttributeTypeAndValue{{Type: asn1.ObjectIdentifier{0, 9, 2342, 19200300, 100, 1, 1}, Value: uid}}
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(42),
		Subject:               subject,
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, issuer, pub, issuerKey)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert
}

// testKMSSigner returns an awskms.Signer backed by the fake KMS client for a new RSA 2048 key, and the fake client.
func testKMSSigner(t *testing.T) (*awskms.Signer, *awskmstest.Client) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	client := awskmstest.NewClient(testAPNSKeyARN, key)
	signer, err := awskms.New(context.Background(), client, testAPNSKeyARN)
	require.NoError(t, err)
	return signer, client
}

// testLogger discards the logs of push identities whose logs a test doesn't check.
var testLogger = slog.New(slog.DiscardHandler)

// requireTLSSignerOf checks that the TLS certificate's private key is the apnsTLSSigner wrapping signer.
func requireTLSSignerOf(t *testing.T, signer crypto.Signer, cert *tls.Certificate) {
	t.Helper()
	wrapped, ok := cert.PrivateKey.(apnsTLSSigner)
	require.True(t, ok, "the TLS private key is %T", cert.PrivateKey)
	require.Equal(t, signer, wrapped.Signer)
}

// recordingKMSClient is the fake KMS client, recording the signing algorithm of each kms:Sign call.
type recordingKMSClient struct {
	*awskmstest.Client
	mu         sync.Mutex
	algorithms []types.SigningAlgorithmSpec
}

func (c *recordingKMSClient) Sign(ctx context.Context, params *kms.SignInput, optFns ...func(*kms.Options)) (*kms.SignOutput, error) {
	c.mu.Lock()
	c.algorithms = append(c.algorithms, params.SigningAlgorithm)
	c.mu.Unlock()
	return c.Client.Sign(ctx, params, optFns...)
}

func (c *recordingKMSClient) lastAlgorithm() types.SigningAlgorithmSpec {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.algorithms) == 0 {
		return ""
	}
	return c.algorithms[len(c.algorithms)-1]
}

// deniedKMSClient is the fake KMS client without kms:Sign, returning the error text AWS returns, which names the role.
type deniedKMSClient struct{ *awskmstest.Client }

const testDeniedRoleARN = "arn:aws:sts::111122223333:assumed-role/fleet-apns/session"

func (deniedKMSClient) Sign(context.Context, *kms.SignInput, ...func(*kms.Options)) (*kms.SignOutput, error) {
	return nil, errors.New("operation error KMS: Sign, AccessDeniedException: User: " + testDeniedRoleARN + " is not authorized to perform: kms:Sign on resource: " + testAPNSKeyARN)
}

// failingSigner is a crypto.Signer that knows its public key but can't sign, like a KMS key without kms:Sign.
type failingSigner struct{ pub crypto.PublicKey }

func (s failingSigner) Public() crypto.PublicKey { return s.pub }
func (s failingSigner) Sign(io.Reader, []byte, crypto.SignerOpts) ([]byte, error) {
	return nil, errors.New("AccessDeniedException: not authorized to perform kms:Sign")
}

func TestNewAPNSIdentity(t *testing.T) {
	signer, client := testKMSSigner(t)
	leaf := testPushCert(t, signer.Public(), testAPNSTopic)

	t.Run("valid", func(t *testing.T) {
		id, err := NewAPNSIdentity(leaf, signer, testLogger)
		require.NoError(t, err)
		require.Equal(t, testAPNSTopic, id.Topic())
		require.Same(t, leaf, id.Certificate())

		sum := sha256.Sum256(leaf.Raw)
		require.Equal(t, hex.EncodeToString(sum[:]), id.StaleToken())

		cert := id.TLSCertificate()
		require.Equal(t, [][]byte{leaf.Raw}, cert.Certificate)
		require.Same(t, leaf, cert.Leaf)
		requireTLSSignerOf(t, signer, cert)
		require.ElementsMatch(t, []tls.SignatureScheme{
			tls.PSSWithSHA256, tls.PSSWithSHA384, tls.PSSWithSHA512,
			tls.PKCS1WithSHA256, tls.PKCS1WithSHA384, tls.PKCS1WithSHA512,
		}, cert.SupportedSignatureAlgorithms)

		// each call returns a copy, so callers can't change the identity
		cert.Certificate = nil
		require.NotNil(t, id.TLSCertificate().Certificate)

		// the token is stable for the same certificate
		id2, err := NewAPNSIdentity(leaf, signer, testLogger)
		require.NoError(t, err)
		require.Equal(t, id.StaleToken(), id2.StaleToken())

		calls := client.SignCalls
		require.NoError(t, id.CheckSignature())
		require.Equal(t, calls+1, client.SignCalls)
	})

	t.Run("missing certificate, signer or logger", func(t *testing.T) {
		_, err := NewAPNSIdentity(nil, signer, testLogger)
		require.ErrorContains(t, err, "required")
		_, err = NewAPNSIdentity(leaf, nil, testLogger)
		require.ErrorContains(t, err, "required")
		_, err = NewAPNSIdentity(leaf, signer, nil)
		require.ErrorContains(t, err, "required")
	})

	t.Run("key mismatch", func(t *testing.T) {
		other, _ := testKMSSigner(t)
		_, err := NewAPNSIdentity(leaf, other, testLogger)
		require.ErrorContains(t, err, "does not match the signer's public key")
	})

	t.Run("no topic", func(t *testing.T) {
		_, err := NewAPNSIdentity(testPushCert(t, signer.Public(), ""), signer, testLogger)
		require.ErrorContains(t, err, "no APNs Topic found")
	})

	t.Run("invalid topic", func(t *testing.T) {
		_, err := NewAPNSIdentity(testPushCert(t, signer.Public(), "com.example.not-apns"), signer, testLogger)
		require.ErrorContains(t, err, "invalid APNs Topic")
	})

	t.Run("ECDSA key is refused", func(t *testing.T) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		_, err = NewAPNSIdentity(testPushCert(t, key.Public(), testAPNSTopic), key, testLogger)
		require.ErrorContains(t, err, "Apple push certificates have RSA keys")
	})

	t.Run("signer that can't sign", func(t *testing.T) {
		id, err := NewAPNSIdentity(leaf, failingSigner{pub: signer.Public()}, testLogger)
		require.NoError(t, err)
		require.ErrorContains(t, id.CheckSignature(), "kms:Sign")
	})
}

func TestAPNSAssetsWithIdentity(t *testing.T) {
	ctx := context.Background()

	// the push certificate and key stored in the database
	dbCertPEM, dbKeyPEM, err := generateTestCert()
	require.NoError(t, err)
	ds := new(mock.Store)
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
			fleet.MDMAssetAPNSCert: {Name: fleet.MDMAssetAPNSCert, Value: dbCertPEM, MD5Checksum: "dbchecksum"},
			fleet.MDMAssetAPNSKey:  {Name: fleet.MDMAssetAPNSKey, Value: dbKeyPEM},
		}, nil
	}

	t.Run("without an identity the database is used", func(t *testing.T) {
		require.Nil(t, ConfiguredAPNSIdentity())

		ds.GetAllMDMConfigAssetsByNameFuncInvoked = false
		cert, token, err := APNSKeyPair(ctx, ds)
		require.NoError(t, err)
		require.Equal(t, "dbchecksum", token)
		require.NotNil(t, cert.Leaf)
		require.True(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked)

		x509Cert, err := APNSCert(ctx, ds)
		require.NoError(t, err)
		require.Equal(t, cert.Leaf.Raw, x509Cert.Raw)

		topic, err := APNSTopic(ctx, ds)
		require.NoError(t, err)
		require.Equal(t, "com.apple.mgmt.Example", topic)
	})

	t.Run("with an identity the database isn't read", func(t *testing.T) {
		signer, _ := testKMSSigner(t)
		id, err := NewAPNSIdentity(testPushCert(t, signer.Public(), testAPNSTopic), signer, testLogger)
		require.NoError(t, err)
		SetAPNSIdentityForTest(t, id)
		require.Same(t, id, ConfiguredAPNSIdentity())

		ds.GetAllMDMConfigAssetsByNameFuncInvoked = false
		cert, token, err := APNSKeyPair(ctx, ds)
		require.NoError(t, err)
		require.Equal(t, id.StaleToken(), token)
		requireTLSSignerOf(t, signer, cert)

		x509Cert, err := APNSCert(ctx, ds)
		require.NoError(t, err)
		require.Same(t, id.Certificate(), x509Cert)

		topic, err := APNSTopic(ctx, ds)
		require.NoError(t, err)
		require.Equal(t, testAPNSTopic, topic)
		require.False(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked)
	})

	require.Nil(t, ConfiguredAPNSIdentity(), "the test identity is cleared")
}

// newAPNsTestServer starts an HTTP/2 TLS server that requires a client certificate, like APNs, limited to TLS version maxVersion. It records the client certificates and topics it sees.
func newAPNsTestServer(t *testing.T, maxVersion uint16) (*httptest.Server, *apnsTestRecorder) {
	rec := &apnsTestRecorder{}
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		if r.TLS != nil {
			rec.versions = append(rec.versions, r.TLS.Version)
			if len(r.TLS.PeerCertificates) > 0 {
				rec.peers = append(rec.peers, r.TLS.PeerCertificates[0])
			}
		}
		rec.topics = append(rec.topics, r.Header.Get("apns-topic"))
		rec.protos = append(rec.protos, r.Proto)
		w.Header().Set("apns-id", "test-apns-id")
		w.WriteHeader(http.StatusOK)
	}))
	ts.EnableHTTP2 = true
	ts.TLS = &tls.Config{
		ClientAuth: tls.RequireAnyClientCert,
		MinVersion: tls.VersionTLS12,
		MaxVersion: maxVersion,
	}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	return ts, rec
}

type apnsTestRecorder struct {
	mu       sync.Mutex
	peers    []*x509.Certificate
	versions []uint16
	topics   []string
	protos   []string
}

// apnsTestClient returns the push HTTP client Fleet builds (cmd/fleet initAppleMDMPushService), trusting the test server.
func apnsTestClient(ts *httptest.Server) nanopush.NewClient {
	return func(cert *tls.Certificate) (*http.Client, error) {
		return fleethttp.NewClient(fleethttp.WithTLSClientConfig(&tls.Config{
			Certificates: []tls.Certificate{*cert},
			MinVersion:   tls.VersionTLS12,
			RootCAs:      ts.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
		})), nil
	}
}

/*
TestAPNSIdentityTLSHandshake pushes through the TLS client Fleet builds to a test server that requires a client certificate, and checks the signature scheme the handshake signed with through KMS.

Go's TLS client signs with the first scheme in the server's preference order that the certificate supports, and a Go server always lists RSA-PSS first, with no setting to change that. So the PKCS #1 v1.5 case limits the client certificate's schemes to the PKCS #1 v1.5 ones the identity advertises, which is what a TLS 1.2 server that prefers PKCS #1 v1.5 (or offers only that) makes the client use. The test server still verifies the signature.
*/
func TestAPNSIdentityTLSHandshake(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	client := &recordingKMSClient{Client: awskmstest.NewClient(testAPNSKeyARN, key)}
	signer, err := awskms.New(context.Background(), client, testAPNSKeyARN)
	require.NoError(t, err)
	leaf := testPushCert(t, signer.Public(), testAPNSTopic)
	id, err := NewAPNSIdentity(leaf, signer, testLogger)
	require.NoError(t, err)

	for _, tc := range []struct {
		name      string
		version   uint16
		schemes   []tls.SignatureScheme
		algorithm types.SigningAlgorithmSpec
	}{
		{"TLS 1.2 RSA-PSS", tls.VersionTLS12, nil, types.SigningAlgorithmSpecRsassaPssSha256},
		{"TLS 1.2 PKCS #1 v1.5", tls.VersionTLS12, []tls.SignatureScheme{tls.PKCS1WithSHA256, tls.PKCS1WithSHA384, tls.PKCS1WithSHA512}, types.SigningAlgorithmSpecRsassaPkcs1V15Sha256},
		{"TLS 1.3 RSA-PSS", tls.VersionTLS13, nil, types.SigningAlgorithmSpecRsassaPssSha256},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cert := id.TLSCertificate()
			if tc.schemes != nil {
				for _, scheme := range tc.schemes {
					require.Contains(t, cert.SupportedSignatureAlgorithms, scheme)
				}
				cert.SupportedSignatureAlgorithms = tc.schemes
			}
			ts, rec := newAPNsTestServer(t, tc.version)
			factory := nanopush.NewFactory(nanopush.WithPushServerURL(ts.URL), nanopush.WithNewClient(apnsTestClient(ts)))
			provider, err := factory.NewPushProvider(cert)
			require.NoError(t, err)

			p := &mdm.Push{PushMagic: "magic", Topic: id.Topic()}
			require.NoError(t, p.SetTokenString("0000000000000000000000000000000000000000000000000000000000000000"))
			calls := client.SignCalls
			resps, err := provider.Push(context.Background(), []*mdm.Push{p})
			require.NoError(t, err)
			require.Len(t, resps, 1)
			for _, resp := range resps {
				require.NoError(t, resp.Err)
				require.Equal(t, "test-apns-id", resp.Id)
			}

			require.Len(t, rec.peers, 1)
			require.Equal(t, leaf.Raw, rec.peers[0].Raw, "the server sees the configured push certificate")
			require.Equal(t, []uint16{tc.version}, rec.versions)
			require.Equal(t, []string{testAPNSTopic}, rec.topics)
			require.Equal(t, []string{"HTTP/2.0"}, rec.protos)
			require.Equal(t, calls+1, client.SignCalls, "one kms:Sign per handshake")
			require.Equal(t, tc.algorithm, client.lastAlgorithm())
		})
	}

	t.Run("signer that can't sign fails the handshake without its error", func(t *testing.T) {
		denied, err := awskms.New(context.Background(), deniedKMSClient{awskmstest.NewClient(testAPNSKeyARN, key)}, testAPNSKeyARN)
		require.NoError(t, err)
		var logs strings.Builder
		bad, err := NewAPNSIdentity(leaf, denied, slog.New(slog.NewTextHandler(&logs, nil)))
		require.NoError(t, err)
		ts, rec := newAPNsTestServer(t, tls.VersionTLS13)
		factory := nanopush.NewFactory(nanopush.WithPushServerURL(ts.URL), nanopush.WithNewClient(apnsTestClient(ts)))
		provider, err := factory.NewPushProvider(bad.TLSCertificate())
		require.NoError(t, err)
		p := &mdm.Push{PushMagic: "magic", Topic: bad.Topic()}
		require.NoError(t, p.SetTokenString("00"))
		resps, err := provider.Push(context.Background(), []*mdm.Push{p})
		require.NoError(t, err)
		require.Len(t, resps, 1)
		for _, resp := range resps {
			require.Error(t, resp.Err)
			require.ErrorContains(t, resp.Err, ErrAPNSSign.Error())
			require.NotContains(t, resp.Err.Error(), testAPNSKeyARN)
			require.NotContains(t, resp.Err.Error(), testDeniedRoleARN)
			require.NotContains(t, resp.Err.Error(), "AccessDenied")
		}
		require.Empty(t, rec.peers)

		// the detail is in the server log
		require.Contains(t, logs.String(), "level=ERROR")
		require.Contains(t, logs.String(), testAPNSKeyARN)
		require.Contains(t, logs.String(), testDeniedRoleARN)
	})

	t.Run("the startup check keeps the signer's error", func(t *testing.T) {
		bad, err := NewAPNSIdentity(leaf, failingSigner{pub: signer.Public()}, testLogger)
		require.NoError(t, err)
		require.ErrorContains(t, bad.CheckSignature(), "kms:Sign")
	})
}

// testPushStores implements the NanoMDM push and push certificate stores the way Fleet's NanoMDMStorage does for the certificate: through APNSKeyPair.
type testPushStores struct {
	ds    fleet.MDMAssetRetriever
	topic string
}

func (s *testPushStores) RetrievePushInfo(_ context.Context, ids []string) (map[string]*mdm.Push, error) {
	ret := make(map[string]*mdm.Push, len(ids))
	for _, id := range ids {
		p := &mdm.Push{PushMagic: "magic-" + id, Topic: s.topic}
		if err := p.SetTokenString("abcd"); err != nil {
			return nil, err
		}
		ret[id] = p
	}
	return ret, nil
}

func (s *testPushStores) IsPushCertStale(ctx context.Context, _, staleToken string) (bool, error) {
	_, token, err := APNSKeyPair(ctx, s.ds)
	return token != staleToken, err
}

func (s *testPushStores) RetrievePushCert(ctx context.Context, _ string) (*tls.Certificate, string, error) {
	return APNSKeyPair(ctx, s.ds)
}

func (s *testPushStores) StorePushCert(context.Context, []byte, []byte) error {
	return errors.New("not supported")
}

func TestAPNSIdentityPushService(t *testing.T) {
	signer, client := testKMSSigner(t)
	id, err := NewAPNSIdentity(testPushCert(t, signer.Public(), testAPNSTopic), signer, testLogger)
	require.NoError(t, err)
	SetAPNSIdentityForTest(t, id)

	ts, rec := newAPNsTestServer(t, tls.VersionTLS13)
	stores := &testPushStores{ds: new(mock.Store), topic: testAPNSTopic}
	factory := nanopush.NewFactory(nanopush.WithPushServerURL(ts.URL), nanopush.WithNewClient(apnsTestClient(ts)))
	svc := nanomdm_pushsvc.New(stores, stores, factory, nanolog.NopLogger)

	resps, err := svc.Push(context.Background(), []string{"device-1"})
	require.NoError(t, err)
	resp := resps["device-1"]
	require.NotNil(t, resp)
	require.NoError(t, resp.Err)
	require.Len(t, rec.peers, 1)
	require.Equal(t, id.Certificate().Raw, rec.peers[0].Raw)

	// a new identity (a renewed certificate, after a restart) has a new token, so the push service builds a new provider with it
	renewed, err := NewAPNSIdentity(testPushCert(t, signer.Public(), testAPNSTopic), signer, testLogger)
	require.NoError(t, err)
	require.NotEqual(t, id.StaleToken(), renewed.StaleToken())
	SetAPNSIdentityForTest(t, renewed)

	calls := client.SignCalls
	resps, err = svc.Push(context.Background(), []string{"device-1"})
	require.NoError(t, err)
	resp = resps["device-1"]
	require.NotNil(t, resp)
	require.NoError(t, resp.Err)
	require.Len(t, rec.peers, 2)
	require.Equal(t, renewed.Certificate().Raw, rec.peers[1].Raw)
	require.Equal(t, calls+1, client.SignCalls)
}
