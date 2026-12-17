//go:build darwin && cgo

package entratoken

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v4"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Exercise the native URL loader with and without a device-aware SSO session.
func TestEnterpriseSSODeviceToken(t *testing.T) {
	req := Request{TenantID: testTenantID, ClientID: testClientID, RedirectURI: DefaultRedirectURI, Nonce: testHostUUID + ".mac"}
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

	token, err := getIDToken(t.Context(), req, native("/signed-out"))
	require.ErrorContains(t, err, "login_required")
	require.Empty(t, token)
	require.Zero(t, redeemed)

	token, err = getIDToken(t.Context(), req, native("/interaction"))
	require.ErrorContains(t, err, "interaction_required")
	require.Empty(t, token)
	require.Zero(t, redeemed)

	// A user-only token must not be forwarded. A later silent attempt can
	// succeed when the existing SSO session supplies the device claim.
	idToken, err = jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": "user"}).SignedString([]byte("fixture"))
	require.NoError(t, err)
	token, err = getIDToken(t.Context(), req, native("/signed-in"))
	require.ErrorContains(t, err, "missing deviceid")
	require.Empty(t, token)
	require.Equal(t, 1, redeemed)

	idToken, err = jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"deviceid": "11111111-2222-3333-4444-555555555555"}).SignedString([]byte("fixture"))
	require.NoError(t, err)
	token, err = getIDToken(t.Context(), req, native("/signed-in"))
	require.NoError(t, err)
	require.Equal(t, idToken, token)
	require.Equal(t, 2, redeemed)
}
