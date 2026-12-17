//go:build darwin && cgo

package entratoken

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/golang-jwt/jwt/v4"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Exercise the native URL loader with and without a device-aware SSO session.
func TestEnterpriseSSODeviceToken(t *testing.T) {
	req := fleet.OrbitEntraDeviceTokenRequest{TenantID: testTenantID, ClientID: testClientID, Nonce: testHostUUID + ".mac"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		location := DefaultRedirectURI + "/?error=login_required&error_description=AADSTS50058"
		switch r.URL.Path {
		case "/interaction":
			location = DefaultRedirectURI + "/?error=interaction_required"
		case "/signed-in":
			location = DefaultRedirectURI + "/?code=test-code"
		}
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	native := func(path string) func(context.Context, string) (*authorizeResponse, error) {
		return func(ctx context.Context, rawURL string) (*authorizeResponse, error) {
			u, err := url.Parse(rawURL)
			require.NoError(t, err)
			require.Equal(t, "login.microsoftonline.com", u.Host)
			require.Equal(t, "/"+testTenantID+"/oauth2/v2.0/authorize", u.Path)
			q := u.Query()
			require.Equal(t, testClientID, q.Get("client_id"))
			require.Equal(t, DefaultRedirectURI, q.Get("redirect_uri"))
			require.Equal(t, "openid profile", q.Get("scope"))
			require.Equal(t, req.Nonce, q.Get("nonce"))
			require.Equal(t, "none", q.Get("prompt"))
			require.JSONEq(t, `{"id_token":{"deviceid":{"essential":true}}}`, q.Get("claims"))
			return authorize(ctx, srv.URL+path+"?"+u.RawQuery)
		}
	}

	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	var redeemed int
	var idToken string
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		redeemed++
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, authority+"/"+testTenantID+"/oauth2/v2.0/token", r.URL.String())
		require.Equal(t, "test-code", r.PostFormValue("code"))
		require.Equal(t, DefaultRedirectURI, r.PostFormValue("redirect_uri"))
		require.Equal(t, claims, r.PostFormValue("claims"))
		body := fmt.Sprintf(`{"id_token":%q}`, idToken)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	sender := &fakeSender{}
	path := "/signed-out"
	runner := newTestRunner(sender, func(ctx context.Context, r Request) (string, error) {
		return getIDToken(ctx, r, native(path))
	})
	require.ErrorContains(t, runner.reportOnce(req), "login_required")
	path = "/interaction"
	require.ErrorContains(t, runner.reportOnce(req), "interaction_required")
	require.Zero(t, redeemed)
	require.Empty(t, sender.sent())

	path = "/signed-in"
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	sign := func(c jwt.MapClaims) string {
		signed, err := jwt.NewWithClaims(jwt.SigningMethodRS256, c).SignedString(key)
		require.NoError(t, err)
		return signed
	}
	const deviceID = "11111111-2222-3333-4444-555555555555"
	valid := sign(jwt.MapClaims{"deviceid": deviceID, "nonce": req.Nonce})
	otherAlg, err := jwt.NewWithClaims(jwt.SigningMethodRS512, jwt.MapClaims{"deviceid": deviceID, "nonce": req.Nonce}).SignedString(key)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, token, wantErr string
	}{
		{"no token", "", "without id_token"},
		{"malformed", "bad-token", "invalid Entra ID token"},
		{"no signature", valid[:strings.LastIndexByte(valid, '.')+1], "invalid Entra ID token"},
		{"unexpected algorithm", otherAlg, "invalid Entra ID token"},
		{"user only", sign(jwt.MapClaims{"sub": "user", "nonce": req.Nonce}), "missing deviceid"},
		{"invalid ID", sign(jwt.MapClaims{"deviceid": "unknown", "nonce": req.Nonce}), "invalid deviceid"},
		{"zero ID", sign(jwt.MapClaims{"deviceid": "00000000-0000-0000-0000-000000000000", "nonce": req.Nonce}), "invalid deviceid"},
		{"no nonce", sign(jwt.MapClaims{"deviceid": deviceID}), "nonce mismatch"},
		{"different request", sign(jwt.MapClaims{"deviceid": deviceID, "nonce": "other"}), "nonce mismatch"},
	} {
		idToken = tc.token
		require.ErrorContains(t, runner.reportOnce(req), tc.wantErr, tc.name)
		require.Empty(t, sender.sent(), tc.name)
	}

	// A later attempt with a device-aware SSO session forwards the original
	// token so Fleet can verify it. No local device ID is substituted.
	idToken = valid
	require.NoError(t, runner.reportOnce(req))
	require.Equal(t, []string{valid}, sender.sent())
}
