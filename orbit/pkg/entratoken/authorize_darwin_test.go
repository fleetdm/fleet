//go:build darwin && cgo

package entratoken

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Exercise the native URL loader with the two responses a registered Mac can see
// before and after the user signs in to the Enterprise SSO extension.
func TestEnterpriseSSODeviceToken(t *testing.T) {
	req := Request{TenantID: testTenantID, ClientID: testClientID, RedirectURI: DefaultRedirectURI, Nonce: testHostUUID + ".mac"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		location := DefaultRedirectURI + "/?error=login_required&error_description=AADSTS50058"
		if r.URL.Path == "/signed-in" {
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
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		redeemed++
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, authority+"/"+testTenantID+"/oauth2/v2.0/token", r.URL.String())
		require.Equal(t, "test-code", r.PostFormValue("code"))
		require.Equal(t, DefaultRedirectURI, r.PostFormValue("redirect_uri"))
		require.Equal(t, claims, r.PostFormValue("claims"))
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id_token":"test.id.token"}`))}, nil
	})

	token, err := getIDToken(t.Context(), req, native("/signed-out"))
	require.ErrorContains(t, err, "login_required")
	require.Empty(t, token)
	require.Zero(t, redeemed)

	token, err = getIDToken(t.Context(), req, native("/signed-in"))
	require.NoError(t, err)
	require.Equal(t, "test.id.token", token)
	require.Equal(t, 1, redeemed)
}
