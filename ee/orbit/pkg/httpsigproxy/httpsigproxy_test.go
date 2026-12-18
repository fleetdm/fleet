package httpsig

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/certificate"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/pkg/fleethttpsig"
	remitlyhttpsig "github.com/remitly-oss/httpsig-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProxyRequiresClientCertificate(t *testing.T) {
	var signedRequests atomic.Int32
	fleetServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Signature") != "" {
			signedRequests.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(fleetServer.Close)

	signingKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	signer, err := fleethttpsig.Signer("ABC123", signingKey, remitlyhttpsig.Algo_ECDSA_P256_SHA256)
	require.NoError(t, err)

	proxyDir := filepath.Join(t.TempDir(), "proxy")
	staleKeyPath := filepath.Join(proxyDir, "proxy-client.key")
	require.NoError(t, os.MkdirAll(proxyDir, 0o755))
	require.NoError(t, os.WriteFile(staleKeyPath, []byte("stale"), 0o644)) //nolint:gosec // simulates a key left with loose permissions

	firstProxy, err := NewProxy(proxyDir, fleetServer.URL, "", true, signer)
	require.NoError(t, err)
	firstProxyClientCert, err := tls.LoadX509KeyPair(firstProxy.ClientCertificatePath, firstProxy.ClientKeyPath)
	require.NoError(t, err)
	require.NoError(t, firstProxy.listener.Close())

	proxy := startProxy(t, proxyDir, fleetServer.URL, signer, time.Now)
	// Certificates whose validity window excludes the current time must still work, since only the exact certificate is pinned.
	expiredProxy := startProxy(t, filepath.Join(t.TempDir(), "proxy"), fleetServer.URL, signer,
		func() time.Time { return time.Now().AddDate(-11, 0, 0) })
	clockAheadProxy := startProxy(t, filepath.Join(t.TempDir(), "proxy"), fleetServer.URL, signer,
		func() time.Time { return time.Now().AddDate(0, 0, 1) })

	if runtime.GOOS != "windows" {
		keyInfo, err := os.Stat(proxy.ClientKeyPath)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), keyInfo.Mode().Perm())
	}

	proxyRootCAs, err := certificate.LoadPEM(proxy.CertificatePath)
	require.NoError(t, err)
	unknownClientCert := selfSignedClientCertificate(t)

	testCases := []struct {
		name        string
		proxy       *Proxy
		clientCerts []tls.Certificate
		wantSigned  bool
	}{
		{name: "no client certificate", proxy: proxy, clientCerts: nil},
		{name: "unknown client certificate", proxy: proxy, clientCerts: []tls.Certificate{unknownClientCert}},
		{name: "client certificate from previous start", proxy: proxy, clientCerts: []tls.Certificate{firstProxyClientCert}},
		{name: "osquery client certificate", proxy: proxy, clientCerts: []tls.Certificate{loadClientCertificate(t, proxy)}, wantSigned: true},
		{name: "expired osquery client certificate", proxy: expiredProxy,
			clientCerts: []tls.Certificate{loadClientCertificate(t, expiredProxy)}, wantSigned: true},
		{name: "not yet valid osquery client certificate", proxy: clockAheadProxy,
			clientCerts: []tls.Certificate{loadClientCertificate(t, clockAheadProxy)}, wantSigned: true},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			signedRequests.Store(0)
			client := fleethttp.NewClient(fleethttp.WithTLSClientConfig(&tls.Config{
				RootCAs:      proxyRootCAs,
				Certificates: tc.clientCerts,
				MinVersion:   tls.VersionTLS13,
			}))
			resp, err := client.Get(tc.proxy.ParsedURL.String() + "/api/osquery/config")
			if !tc.wantSigned {
				require.Error(t, err)
				assert.Zero(t, signedRequests.Load())
				return
			}
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.EqualValues(t, 1, signedRequests.Load())
		})
	}
}

func startProxy(t *testing.T, proxyDir, fleetURL string, signer *remitlyhttpsig.Signer, now func() time.Time) *Proxy {
	t.Helper()
	timeNow = now
	t.Cleanup(func() { timeNow = time.Now })
	proxy, err := NewProxy(proxyDir, fleetURL, "", true, signer)
	require.NoError(t, err)
	go func() { _ = proxy.Serve() }()
	t.Cleanup(func() { _ = proxy.Close() })
	return proxy
}

func loadClientCertificate(t *testing.T, proxy *Proxy) tls.Certificate {
	t.Helper()
	cert, err := tls.LoadX509KeyPair(proxy.ClientCertificatePath, proxy.ClientKeyPath)
	require.NoError(t, err)
	return cert
}

func selfSignedClientCertificate(t *testing.T) tls.Certificate {
	t.Helper()
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "client.crt"), filepath.Join(dir, "client.key")
	_, err := writeClientCredentials(certPath, keyPath)
	require.NoError(t, err)
	tlsCert, err := tls.LoadX509KeyPair(certPath, keyPath)
	require.NoError(t, err)
	return tlsCert
}
