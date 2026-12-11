package googleworkspace

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/outboundauth"
	"github.com/fleetdm/fleet/v4/server/outboundauth/outboundauthtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDirectoryWithOutboundIdentity checks that a Directory for an integration bound to an outbound_identity profile calls the Directory API with the profile's service account token, and ignores the integration's key and impersonated user.
func TestDirectoryWithOutboundIdentity(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/directory/v1/users", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		assert.Equal(t, "example.com", r.URL.Query().Get("domain"))
		_ = json.NewEncoder(w).Encode(map[string]any{"users": []map[string]any{{"id": "1", "primaryEmail": "a@example.com"}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the key's token endpoint must not be called")
		w.WriteHeader(http.StatusInternalServerError)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv(endpointOverrideEnv, srv.URL)

	google := outboundauthtest.NewGoogleServer(t)
	tokens := outboundauthtest.NewTokenDir(t)
	r, err := outboundauth.Load(t.Context(), "", outboundauthtest.GoogleDocument(tokens.Path(), fleet.OutboundIdentityGoogleWorkspace), outboundauth.Options{HTTPClient: google.HTTPClient()})
	require.NoError(t, err)

	intg := &fleet.GoogleWorkspaceIntegration{
		Domain:                "example.com",
		ImpersonatedUserEmail: "admin@example.com",
		ApiKey:                fleet.GoogleCalendarApiKey{Values: map[string]string{tokenURIKey: srv.URL + "/token"}},
	}
	factory := NewDirectoryFactory(Limits{}, r.Binding(fleet.OutboundIdentityGoogleWorkspace))
	dir, err := factory(t.Context(), intg, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	users, err := dir.ListUsers(t.Context())
	require.NoError(t, err)
	require.Len(t, users, 1)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, auths, 1)
	assert.True(t, strings.HasPrefix(auths[0], "Bearer sa:"+outboundauthtest.ServiceAccount+":"+strings.Join(directoryScopes, ",")), auths[0])
	// As the service account itself: no delegation.
	assert.Equal(t, []string{"sts", "generateAccessToken " + outboundauthtest.ServiceAccount}, google.Calls())
	assert.Empty(t, google.Signed())
}

// TestDirectoryWithOutboundIdentityLocalFailure checks that a failure on this server, such as a missing token file, reaches the sync's last error as the profile's own message, not buried behind the request URL, and is a ConfigError.
func TestDirectoryWithOutboundIdentityLocalFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("no Directory API call expected")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	t.Setenv(endpointOverrideEnv, srv.URL)

	google := outboundauthtest.NewGoogleServer(t)
	r, err := outboundauth.Load(t.Context(), "", outboundauthtest.GoogleDocument(filepath.Join(t.TempDir(), "token"), fleet.OutboundIdentityGoogleWorkspace), outboundauth.Options{HTTPClient: google.HTTPClient()})
	require.NoError(t, err)
	dir, err := NewDirectoryFactory(Limits{}, r.Binding(fleet.OutboundIdentityGoogleWorkspace))(t.Context(), &fleet.GoogleWorkspaceIntegration{Domain: "example.com"}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	require.NotNil(t, dir)
	_, err = dir.ListUsers(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "google workspace users.list: outbound identity profile google: read the subject token file")
	assert.NotContains(t, err.Error(), "https://")
	_, ok := errors.AsType[*outboundauth.ConfigError](err)
	assert.True(t, ok)
	assert.Empty(t, google.Calls())
}
