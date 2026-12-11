package conditional_access_google

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/outboundauth"
	"github.com/fleetdm/fleet/v4/server/outboundauth/outboundauthtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// staticProfile is an outbound_identity profile that hands out a fixed token and records the requests it gets.
type staticProfile struct {
	requests []outboundauth.Request
}

func (p *staticProfile) Name() string      { return "google" }
func (p *staticProfile) Type() string      { return "google" }
func (p *staticProfile) Principal() string { return "fleet@example.iam.gserviceaccount.com" }

func (p *staticProfile) TokenSource(_ context.Context, req outboundauth.Request) (oauth2.TokenSource, error) {
	p.requests = append(p.requests, req)
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "profile-token", TokenType: "Bearer"}), nil
}

// TestCloudIdentityWithIdentity checks that credentials with an identity (an outbound_identity profile) authenticate the Cloud Identity calls with its token, with no key and no token exchange of their own, and ask it for the scope ReadOnly selects.
func TestCloudIdentityWithIdentity(t *testing.T) {
	var auth string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/devices", func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		assert.Equal(t, "customers/01234abc", r.URL.Query().Get("customer"))
		_ = json.NewEncoder(w).Encode(map[string]any{})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("no key exchange expected")
		w.WriteHeader(http.StatusInternalServerError)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	dev_mode.SetOverride(EndpointOverrideEnv, srv.URL, t)

	for _, c := range []struct {
		readOnly bool
		scope    string
	}{
		{false, "https://www.googleapis.com/auth/cloud-identity.devices"},
		{true, "https://www.googleapis.com/auth/cloud-identity.devices.readonly"},
	} {
		t.Run(fmt.Sprintf("read-only %t", c.readOnly), func(t *testing.T) {
			auth = ""
			profile := &staticProfile{}
			ci, err := NewCloudIdentityFactory(slog.New(slog.DiscardHandler))(t.Context(), Credentials{
				CustomerID: "C01234abc",
				AdminEmail: "admin@example.com",
				ReadOnly:   c.readOnly,
				Identity:   profile,
			})
			require.NoError(t, err)
			require.NoError(t, ci.CheckDelegation(t.Context()))
			assert.Equal(t, "Bearer profile-token", auth)
			assert.Equal(t, []outboundauth.Request{{Scopes: []string{c.scope}}}, profile.requests)
		})
	}
}

// TestCloudIdentityOutboundIdentityReadOnly checks that a bound profile's token is for the read-only devices scope when the credentials ask for it.
func TestCloudIdentityOutboundIdentityReadOnly(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}))
	defer srv.Close()
	dev_mode.SetOverride(EndpointOverrideEnv, srv.URL, t)

	google := outboundauthtest.NewGoogleServer(t)
	r, err := outboundauth.Load(t.Context(), "", outboundauthtest.GoogleDocument(outboundauthtest.NewTokenDir(t).Path(), fleet.OutboundIdentityGoogleConditionalAccess), outboundauth.Options{HTTPClient: google.HTTPClient()})
	require.NoError(t, err)
	ci, err := NewCloudIdentityFactory(slog.New(slog.DiscardHandler))(t.Context(), Credentials{CustomerID: "C01234abc", ReadOnly: true, Identity: r.Binding(fleet.OutboundIdentityGoogleConditionalAccess)})
	require.NoError(t, err)
	require.NotNil(t, ci)
	require.NoError(t, ci.CheckDelegation(t.Context()))
	assert.True(t, strings.HasPrefix(auth, "Bearer sa:"+outboundauthtest.ServiceAccount+":"+DevicesReadOnlyScope), auth)
}

// TestCloudIdentityOutboundIdentityErrors checks how the delegation check classifies the bound profile's failures: one on this server is an auth error (the integration shows it) rather than an outage to retry, a network failure reaching the platform's credential endpoint is an outage, and Google's refusals keep their status.
func TestCloudIdentityOutboundIdentityErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}))
	defer srv.Close()
	dev_mode.SetOverride(EndpointOverrideEnv, srv.URL, t)

	check := func(t *testing.T, tokenFile string, google *outboundauthtest.GoogleServer) error {
		t.Helper()
		r, err := outboundauth.Load(t.Context(), "", outboundauthtest.GoogleDocument(tokenFile, fleet.OutboundIdentityGoogleConditionalAccess), outboundauth.Options{HTTPClient: google.HTTPClient()})
		require.NoError(t, err)
		ci, err := NewCloudIdentityFactory(slog.New(slog.DiscardHandler))(t.Context(), Credentials{CustomerID: "C01234abc", Identity: r.Binding(fleet.OutboundIdentityGoogleConditionalAccess)})
		require.NoError(t, err)
		return ci.CheckDelegation(t.Context())
	}

	t.Run("token file missing", func(t *testing.T) {
		google := outboundauthtest.NewGoogleServer(t)
		err := check(t, filepath.Join(t.TempDir(), "token"), google)
		require.Error(t, err)
		assert.True(t, IsAuthError(err))
		assert.False(t, IsUnavailable(err))
		assert.True(t, strings.HasPrefix(err.Error(), "outbound identity profile google: read the subject token file"), err.Error())
		assert.Empty(t, google.Calls())
	})

	t.Run("metadata server unreachable", func(t *testing.T) {
		// A network failure on the way to the platform's credential endpoint is an outage to retry, not a configuration error.
		outboundauthtest.UseUnreachableMetadata(t)
		google := outboundauthtest.NewGoogleServer(t)
		doc := "version: 1\nprofiles:\n  google:\n    type: google\n    credential_source:\n      type: google_default\n    google: {}\nbindings:\n  " + fleet.OutboundIdentityGoogleConditionalAccess + ": google\n"
		r, err := outboundauth.Load(t.Context(), "", doc, outboundauth.Options{HTTPClient: google.HTTPClient()})
		require.NoError(t, err)
		ci, err := NewCloudIdentityFactory(slog.New(slog.DiscardHandler))(t.Context(), Credentials{CustomerID: "C01234abc", Identity: r.Binding(fleet.OutboundIdentityGoogleConditionalAccess)})
		require.NoError(t, err)
		err = ci.CheckDelegation(t.Context())
		require.Error(t, err)
		assert.True(t, IsUnavailable(err))
		assert.False(t, IsAuthError(err))
		_, isConfig := errors.AsType[*outboundauth.ConfigError](err)
		assert.False(t, isConfig)
		assert.Contains(t, err.Error(), "credentials: cannot fetch token")
		assert.Empty(t, google.Calls())
	})

	for _, c := range []struct {
		status       int
		auth, outage bool
	}{
		{http.StatusBadRequest, true, false},
		{http.StatusServiceUnavailable, false, true},
	} {
		t.Run(fmt.Sprintf("STS %d", c.status), func(t *testing.T) {
			google := outboundauthtest.NewGoogleServer(t)
			google.Fail("sts", c.status, `{"error":"invalid_grant","error_description":"refused"}`)
			err := check(t, outboundauthtest.NewTokenDir(t).Path(), google)
			require.Error(t, err)
			retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
			require.True(t, ok)
			assert.Equal(t, c.status, retrieveErr.Response.StatusCode)
			assert.Equal(t, c.auth, IsAuthError(err))
			assert.Equal(t, c.outage, IsUnavailable(err))
			_, isConfig := errors.AsType[*outboundauth.ConfigError](err)
			assert.False(t, isConfig)
		})
	}
}
