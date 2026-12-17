//go:build darwin && cgo

package entratoken

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v4"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

func TestMacEntraSignIn(t *testing.T) {
	req := Request{TenantID: testTenantID, ClientID: testClientID, RedirectURI: DefaultRedirectURI, Nonce: testHostUUID + ".mac"}
	// Only the server can verify the token. These fixtures exercise Orbit's
	// decision to offer sign-in and are never sent to a live service.
	userOnly, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": "user"}).SignedString([]byte("fixture"))
	require.NoError(t, err)
	device, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"deviceid": "11111111-2222-3333-4444-555555555555"}).SignedString([]byte("fixture"))
	require.NoError(t, err)

	for _, tc := range []struct {
		name                     string
		silent                   string
		disabled, cancel, prompt bool
		wantErr                  string
	}{
		{name: "existing session", silent: "device"},
		{name: "no session", silent: "login_required", prompt: true},
		{name: "extension error page", silent: "AADSTS50058", prompt: true},
		{name: "interaction needed", silent: "interaction_required", prompt: true},
		{name: "interaction on redemption", silent: "token-challenge", prompt: true},
		{name: "account selection", silent: "account_selection_required", prompt: true},
		{name: "user token only", silent: "user", prompt: true},
		{name: "decline", silent: "login_required", prompt: true, cancel: true, wantErr: "canceled"},
		{name: "disabled", silent: "login_required", disabled: true, wantErr: "login_required"},
		{name: "disabled and no device ID", silent: "user", disabled: true, wantErr: "missing deviceid"},
		{name: "bad client", silent: "invalid_client", wantErr: "invalid_client"},
		{name: "access denied", silent: "access_denied", wantErr: "access_denied"},
		{name: "unavailable", silent: "offline", wantErr: "offline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var prompts, redeemed int
			var challenge string
			silent := func(ctx context.Context, raw string) (*authorizeResponse, error) {
				u, err := url.Parse(raw)
				require.NoError(t, err)
				require.Equal(t, "none", u.Query().Get("prompt"))
				switch tc.silent {
				case "device", "user", "token-challenge":
					return &authorizeResponse{redirectURL: DefaultRedirectURI + "?code=silent"}, nil
				case "AADSTS50058":
					return &authorizeResponse{body: []byte("AADSTS50058: no user")}, nil
				case "offline":
					return nil, errors.New("offline")
				default:
					return &authorizeResponse{redirectURL: DefaultRedirectURI + "?error=" + tc.silent}, nil
				}
			}
			signIn := func(ctx context.Context, raw string) (string, error) {
				prompts++
				_, bounded := ctx.Deadline()
				require.True(t, bounded)
				u, err := url.Parse(raw)
				require.NoError(t, err)
				q := u.Query()
				require.Equal(t, authority+"/"+testTenantID+"/oauth2/v2.0/authorize", strings.Split(raw, "?")[0])
				require.Equal(t, req.ClientID, q.Get("client_id"))
				require.Equal(t, DefaultRedirectURI, q.Get("redirect_uri"))
				require.Equal(t, req.Nonce, q.Get("nonce"))
				require.Equal(t, "openid profile", q.Get("scope"))
				require.JSONEq(t, claims, q.Get("claims"))
				require.False(t, q.Has("prompt"))
				require.NotEmpty(t, q.Get("state"))
				require.NotEqual(t, req.Nonce, q.Get("state"))
				require.Equal(t, "S256", q.Get("code_challenge_method"))
				require.False(t, q.Has("code_verifier"))
				challenge = q.Get("code_challenge")
				if tc.cancel {
					return "", context.Canceled
				}
				return DefaultRedirectURI + "/?code=interactive&state=" + q.Get("state"), nil
			}

			old := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = old })
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, authority+"/"+testTenantID+"/oauth2/v2.0/token", r.URL.String())
				tok := device
				switch r.PostFormValue("code") {
				case "interactive":
					redeemed++
					v := r.PostFormValue("code_verifier")
					require.NotEmpty(t, v)
					require.Equal(t, oauth2.S256ChallengeFromVerifier(v), challenge)
				case "silent":
					require.Empty(t, r.PostFormValue("code_verifier"))
					if tc.silent == "token-challenge" {
						body := strings.NewReader(`{"error":"interaction_required"}`)
						return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(body)}, nil
					}
					if tc.silent == "user" {
						tok = userOnly
					}
				default:
					t.Fatal("unexpected code")
				}
				body := fmt.Sprintf(`{"id_token":%q}`, tok)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			token, err := getMacIDToken(t.Context(), req, silent, func() bool { return !tc.disabled }, signIn)
			require.Equal(t, tc.prompt, prompts == 1)
			require.LessOrEqual(t, prompts, 1)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.Empty(t, token)
				require.Zero(t, redeemed)
				return
			}
			require.NoError(t, err)
			require.Equal(t, device, token)
			require.Equal(t, prompts, redeemed)
		})
	}
}

func TestEntraCallbackCode(t *testing.T) {
	for _, raw := range []string{
		"https://example.org/?state=right&code=private",
		"msauth.com.fleetdm.orbit://other?state=right&code=private",
		DefaultRedirectURI + "/other?state=right&code=private",
		DefaultRedirectURI + "?code=private",
		DefaultRedirectURI + "?state=wrong&code=private",
		DefaultRedirectURI + "?state=right&state=wrong&code=private",
		DefaultRedirectURI + "?state=right&code=private&code=other",
		DefaultRedirectURI + "?state=right&error=denied&code=private",
		DefaultRedirectURI + "?state=right&error=denied&error_description=private",
		DefaultRedirectURI + "?state=right&code=private#other",
		DefaultRedirectURI + "?state=right&code=private%zz",
	} {
		code, err := callbackCode(raw, "right")
		require.Empty(t, code)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "private")
	}
	code, err := callbackCode(DefaultRedirectURI+"?state=right&code=foo%2Bbar", "right")
	require.NoError(t, err)
	require.Equal(t, "foo+bar", code)
}

func TestMacEntraSignInRequiresActiveFleetRequest(t *testing.T) {
	silent := func(context.Context, string) (*authorizeResponse, error) {
		return nil, errInteractionRequired
	}
	offer := func() bool {
		t.Fatal("unexpected sign-in offer")
		return false
	}
	req := Request{TenantID: testTenantID, ClientID: testClientID, RedirectURI: DefaultRedirectURI, Nonce: testHostUUID + ".mac"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := getMacIDToken(ctx, req, silent, offer, nil)
	require.ErrorIs(t, err, context.Canceled)

	req.RedirectURI = "https://example.org/"
	_, err = getMacIDToken(t.Context(), req, silent, offer, nil)
	require.ErrorIs(t, err, errInteractionRequired)
}
