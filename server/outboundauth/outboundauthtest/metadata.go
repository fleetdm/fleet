package outboundauthtest

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// Metadata fakes the Google Cloud metadata server's access tokens for its attached service account, DefaultServiceAccount, as Google application default credentials get them on Cloud Run, GKE or Compute Engine. Its tokens are "sa:<email>:<scopes>-<n>", as the Google fake's generateAccessToken issues them, so the Google fake takes them as that service account.
type Metadata struct {
	*httptest.Server

	mu     sync.Mutex
	scopes []string
	status int
	drop   bool
	n      int
}

// UseMetadata starts a metadata fake and points Google application default credentials at it for the rest of the test, through GCE_METADATA_HOST, with no credentials file to find first.
func UseMetadata(t *testing.T) *Metadata {
	t.Helper()
	m := &Metadata{}
	m.Server = httptest.NewServer(m)
	t.Cleanup(m.Close)
	useMetadataHost(t, strings.TrimPrefix(m.URL, "http://"))
	return m
}

// UseUnreachableMetadata points Google application default credentials at a metadata server that refuses connections, with no credentials file to find first.
func UseUnreachableMetadata(t *testing.T) {
	t.Helper()
	useMetadataHost(t, ClosedAddress(t))
}

// ClosedAddress is a local host:port that nothing listens on, so connections to it are refused.
func ClosedAddress(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

func useMetadataHost(t *testing.T, host string) {
	t.Setenv("GCE_METADATA_HOST", host)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	// No gcloud application_default_credentials.json in the home directory.
	t.Setenv("HOME", t.TempDir())
}

// Fail makes token requests fail with status. Zero clears it.
func (m *Metadata) Fail(status int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status = status
}

// Drop makes token requests end with the connection closed and no answer, as a reset connection does. False clears it.
func (m *Metadata) Drop(drop bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.drop = drop
}

// Scopes returns the scopes of every token request, in order.
func (m *Metadata) Scopes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.scopes...)
}

func (m *Metadata) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Metadata-Flavor") != "Google" {
		http.Error(w, "missing Metadata-Flavor", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet || r.URL.Path != "/computeMetadata/v1/instance/service-accounts/default/token" {
		http.NotFound(w, r)
		return
	}
	q, _ := url.ParseQuery(r.URL.RawQuery)
	m.mu.Lock()
	m.scopes = append(m.scopes, q.Get("scopes"))
	status, drop := m.status, m.drop
	m.n++
	n := m.n
	m.mu.Unlock()
	if drop {
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			conn.Close()
		}
		return
	}
	if status != 0 {
		http.Error(w, http.StatusText(status), status)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": fmt.Sprintf("sa:%s:%s-m%d", DefaultServiceAccount, q.Get("scopes"), n),
		"expires_in":   int(time.Hour / time.Second), "token_type": "Bearer",
	})
}
