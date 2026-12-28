package entratoken

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/stretchr/testify/require"
)

func TestCookieHeader(t *testing.T) {
	require.Empty(t, cookieHeader(nil))
	require.Equal(t,
		"x-ms-RefreshTokenCredential=prt; x-ms-DeviceCredential=dev",
		cookieHeader([]cookieInfo{
			{name: "x-ms-RefreshTokenCredential", data: "prt; path=/; domain=login.microsoftonline.com; secure; httponly"},
			{name: "x-ms-DeviceCredential", data: "dev"},
		}),
	)
}

func TestAuthorizeWithCookies(t *testing.T) {
	const redirect = "msauth.com.fleetdm.orbit://auth"
	transport := fleethttp.NewTransport()

	// The server answers the first request with a redirect that adds sso_nonce, then with the code
	// if the request carries the cookie for that URL.
	newServer := func(t *testing.T, final func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("sso_nonce") == "" {
				q := r.URL.Query()
				q.Set("sso_nonce", "n1")
				w.Header().Set("Location", r.URL.Path+"?"+q.Encode())
				w.WriteHeader(http.StatusFound)
				return
			}
			if r.Header.Get("Cookie") != "x-ms-RefreshTokenCredential=h.for-n1.s" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			final(w, r)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	cookiesFor := func(requested *[]string) func(context.Context, string) (string, error) {
		return func(_ context.Context, uri string) (string, error) {
			*requested = append(*requested, uri)
			u, err := url.Parse(uri)
			if err != nil {
				return "", err
			}
			if n := u.Query().Get("sso_nonce"); n != "" {
				return "x-ms-RefreshTokenCredential=h.for-" + n + ".s", nil
			}
			return "x-ms-RefreshTokenCredential=h.first.s", nil
		}
	}

	t.Run("follows sso_nonce and stops at the redirect URI", func(t *testing.T) {
		// Entra adds a trailing slash to the redirect URI.
		for _, location := range []string{redirect + "?code=abc", redirect + "/?code=abc"} {
			srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusFound)
			})
			var requested []string
			resp, err := authorizeWithCookies(t.Context(), transport, srv.URL+"/tenant/oauth2/v2.0/authorize?client_id=x", redirect, cookiesFor(&requested))
			require.NoError(t, err, location)
			require.Equal(t, location, resp.redirectURL)
			require.Len(t, requested, 2)
			require.Contains(t, requested[1], "sso_nonce=n1")
			code, err := extractCode(resp, redirect)
			require.NoError(t, err)
			require.Equal(t, "abc", code)
		}
	})

	t.Run("returns the page when there is no redirect", func(t *testing.T) {
		srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("AADSTS50058: no session"))
		})
		var requested []string
		resp, err := authorizeWithCookies(t.Context(), transport, srv.URL+"/authorize", redirect, cookiesFor(&requested))
		require.NoError(t, err)
		_, err = extractCode(resp, redirect)
		require.ErrorContains(t, err, "AADSTS50058")
	})

	t.Run("doesn't send cookies to another path or host", func(t *testing.T) {
		for _, tc := range []struct{ location, target string }{
			{"/other?sso_nonce=n1", "/other"},
			{"https://example.com/authorize?sso_nonce=n1", "https://example.com/authorize"},
		} {
			srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", tc.location)
				w.WriteHeader(http.StatusFound)
			})
			target := tc.target
			if strings.HasPrefix(target, "/") {
				target = srv.URL + target
			}
			var requested []string
			_, err := authorizeWithCookies(t.Context(), transport, srv.URL+"/authorize", redirect, cookiesFor(&requested))
			// The destination helps diagnose the redirect; the query can carry the nonce or code.
			require.ErrorContains(t, err, "unexpected redirect to "+target)
			require.NotContains(t, err.Error(), "sso_nonce")
			require.Len(t, requested, 2)
		}
	})

	t.Run("no cookie stops the request", func(t *testing.T) {
		var calls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
		t.Cleanup(srv.Close)
		noCookie := func(context.Context, string) (string, error) { return "", nil }
		_, err := authorizeWithCookies(t.Context(), transport, srv.URL+"/authorize", redirect, noCookie)
		require.ErrorContains(t, err, "no PRT SSO cookie")
		require.Zero(t, calls)

		// Only the names: the values are credentials.
		deviceOnly := func(context.Context, string) (string, error) { return "x-ms-DeviceCredential=SECRET", nil }
		_, err = authorizeWithCookies(t.Context(), transport, srv.URL+"/authorize", redirect, deviceOnly)
		require.ErrorContains(t, err, "no PRT SSO cookie for the logged-in user (got x-ms-DeviceCredential: 6 chars)")
		require.NotContains(t, err.Error(), "SECRET")
		require.Zero(t, calls)

		// Without a PRT, Windows can still return the PRT cookie, with a placeholder value.
		for _, tc := range []struct{ header, got string }{
			{"x-ms-RefreshTokenCredential=", "x-ms-RefreshTokenCredential: 0 chars"},
			{
				`x-ms-RefreshTokenCredential=""; x-ms-RefreshTokenCredential1=a.b; x-ms-DeviceCredential=SECRET`,
				"x-ms-RefreshTokenCredential: 2 chars, x-ms-RefreshTokenCredential1: 3 chars, x-ms-DeviceCredential: 6 chars",
			},
		} {
			placeholder := func(context.Context, string) (string, error) { return tc.header, nil }
			_, err = authorizeWithCookies(t.Context(), transport, srv.URL+"/authorize", redirect, placeholder)
			require.ErrorContains(t, err, "the logged-in user's PRT SSO cookie is a placeholder: the user has no PRT (got "+tc.got+")")
			require.NotContains(t, err.Error(), "SECRET")
			require.Zero(t, calls)
		}
	})

	t.Run("gives up after a few sso_nonce redirects", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", r.URL.Path+"?sso_nonce=again")
			w.WriteHeader(http.StatusFound)
		}))
		t.Cleanup(srv.Close)
		var requested []string
		_, err := authorizeWithCookies(t.Context(), transport, srv.URL+"/authorize", redirect, cookiesFor(&requested))
		require.ErrorContains(t, err, "too many redirects")
	})

	t.Run("doesn't send cookies to a redirect with credentials", func(t *testing.T) {
		srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "http://user:pass@"+r.Host+"/authorize?sso_nonce=n2")
			w.WriteHeader(http.StatusFound)
		})
		var requested []string
		_, err := authorizeWithCookies(t.Context(), transport, srv.URL+"/authorize", redirect, cookiesFor(&requested))
		require.ErrorContains(t, err, "unexpected redirect")
		require.Len(t, requested, 2)
	})

	t.Run("malformed redirects don't leak the code or nonce", func(t *testing.T) {
		for _, location := range []string{
			redirect + "?code=SECRET#%zz",
			redirect + "?code=SECRET\tx",
			"/authorize?nonce=host-nonce&sso_nonce=n2#%zz",
		} {
			srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusFound)
			})
			var requested []string
			resp, err := authorizeWithCookies(t.Context(), transport, srv.URL+"/authorize", redirect, cookiesFor(&requested))
			if err == nil {
				_, err = extractCode(resp, redirect)
			}
			require.Error(t, err)
			require.NotContains(t, err.Error(), "SECRET")
			require.NotContains(t, err.Error(), "nonce")
		}
	})

	t.Run("transport errors don't include the URL", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close()
		var requested []string
		_, err := authorizeWithCookies(t.Context(), transport, srv.URL+"/authorize?nonce=host-nonce&sso_nonce=n1", redirect, cookiesFor(&requested))
		require.Error(t, err)
		require.NotContains(t, err.Error(), "nonce")
		require.NotContains(t, err.Error(), srv.URL)
	})
}

func TestCheckJoinedDeviceID(t *testing.T) {
	token := func(payload string) string {
		return "h." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".s"
	}
	const deviceID = "2cb673e2-b0ec-4500-864d-b5f0a70754e1"
	signed := token(`{"deviceid":"` + deviceID + `","tid":"` + testTenantID + `"}`)

	// Registered (not joined) devices and devices joined to another tenant can't be checked.
	require.NoError(t, checkJoinedDeviceID(signed, aadJoinInfo{}))
	require.NoError(t, checkJoinedDeviceID(signed, aadJoinInfo{deviceID: "other", tenantID: "other-tenant"}))

	require.NoError(t, checkJoinedDeviceID(signed, aadJoinInfo{deviceID: strings.ToUpper(deviceID), tenantID: strings.ToUpper(testTenantID)}))
	err := checkJoinedDeviceID(signed, aadJoinInfo{deviceID: "5080d39e-d146-58c3-bd4f-1acaa9546c59", tenantID: testTenantID})
	require.ErrorContains(t, err, "not the device ID this device is joined with")

	for _, bad := range []string{"", "a.b", "a.!!.c", token(`{"tid":"` + testTenantID + `"}`)} {
		require.Error(t, checkJoinedDeviceID(bad, aadJoinInfo{deviceID: deviceID, tenantID: testTenantID}))
	}
}
