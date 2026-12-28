package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/redis/redistest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

func TestConsoleOIDC(t *testing.T) {
	testConsoleOIDC(t, redistest.NopRedis(), nil)
}

func TestConsoleOIDCCallback(t *testing.T) {
	pool := redistest.SetupRedis(t, "sso:oidc:", false, false, false)
	// The HTTP test server allows nine requests per burst.
	for _, codes := range [][]string{
		{"wrong-nonce"}, {"wrong-issuer", "wrong-audience"},
		{"extra-audience", "wrong-azp"}, {"expired", "unassigned"},
		{"missing-iat", "future-iat"}, {"wrong-key", "missing-nonce"},
		{"api-only", "sso-disabled"}, {"deleted"}, {"empty-azp", "null-azp"}, {"shadowed-azp"},
		{"uppercase-subject", "ambiguous-nonce"},
	} {
		t.Run(codes[0], func(t *testing.T) { testConsoleOIDC(t, pool, codes) })
	}
}

func testConsoleOIDC(t *testing.T, pool fleet.RedisPool, invalidCodes []string) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
	require.NoError(t, err)
	var exchanges, sessions atomic.Int32
	var authorize url.Values
	var issuer *httptest.Server
	issuer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/keys":
			if err := json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey}}}); err != nil {
				t.Error(err)
			}
			return
		case "/token":
			exchanges.Add(1)
			if r.FormValue("redirect_uri") != authorize.Get("redirect_uri") ||
				oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != authorize.Get("code_challenge") {
				http.Error(w, "invalid grant", http.StatusBadRequest)
				return
			}
			nonce := authorize.Get("nonce")
			claims := map[string]any{
				"iss": issuer.URL, "aud": "fleet", "sub": "subject", "nonce": nonce,
				"iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
			}
			switch r.FormValue("code") {
			case "uppercase-subject":
				claims["SUB"] = claims["sub"]
				delete(claims, "sub")
			case "ambiguous-nonce":
				claims["NONCE"] = nonce
			case "wrong-nonce":
				claims["nonce"] = "invalid"
			case "wrong-issuer":
				claims["iss"] = "https://other.example.com"
			case "wrong-audience":
				claims["aud"] = "other"
			case "extra-audience":
				claims["aud"] = []string{"fleet", "other"}
				claims["azp"] = "fleet"
			case "empty-azp":
				claims["azp"] = ""
			case "null-azp":
				claims["azp"] = nil
			case "wrong-azp", "shadowed-azp":
				claims["azp"] = "other"
			case "expired":
				claims["exp"] = time.Now().Add(-time.Minute).Unix()
			case "missing-iat":
				delete(claims, "iat")
			case "future-iat":
				claims["iat"] = time.Now().Add(time.Hour).Unix()
			case "missing-nonce":
				delete(claims, "nonce")
			case "api-only", "sso-disabled", "deleted":
				claims["sub"] = r.FormValue("code")
			case "unassigned":
				claims["sub"] = "other"
			}
			tokenSigner := signer
			if r.FormValue("code") == "wrong-key" {
				other, err := rsa.GenerateKey(rand.Reader, 2048)
				if err != nil {
					http.Error(w, "key generation failed", http.StatusInternalServerError)
					return
				}
				tokenSigner, err = jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: other}, nil)
				if err != nil {
					http.Error(w, "signer failed", http.StatusInternalServerError)
					return
				}
			}
			payload, err := json.Marshal(claims)
			if err != nil {
				http.Error(w, "encoding failed", http.StatusInternalServerError)
				return
			}
			// Append the distinct claim last to exercise case-insensitive struct decoding.
			switch r.FormValue("code") {
			case "shadowed-azp":
				payload = append(payload[:len(payload)-1], `,"AZP":"fleet"}`...)
			case "independent-claim":
				payload = append(payload[:len(payload)-1], `,"AZP":"other"}`...)
			}
			signed, err := tokenSigner.Sign(payload)
			if err != nil {
				http.Error(w, "signing failed", http.StatusInternalServerError)
				return
			}
			raw, err := signed.CompactSerialize()
			if err != nil {
				http.Error(w, "signing failed", http.StatusInternalServerError)
				return
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"access_token": "access", "token_type": "Bearer", "id_token": raw}); err != nil {
				t.Error(err)
			}
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]any{
			"issuer": issuer.URL, "authorization_endpoint": issuer.URL + "/authorize",
			"token_endpoint": issuer.URL + "/token", "jwks_uri": issuer.URL + "/keys",
			"code_challenge_methods_supported":               []string{"S256"},
			"authorization_response_iss_parameter_supported": true,
		}); err != nil {
			t.Error(err)
		}
	}))
	defer issuer.Close()
	cfg := config.TestConfig()
	cfg.Auth.SsoSessionValidityPeriod = 30 * time.Second
	cfg.Auth.OIDCIssuer = issuer.URL
	cfg.Auth.OIDCClientID = "fleet"
	cfg.Auth.OIDCUserIDs = map[string]uint{"subject": 1, "api-only": 2, "sso-disabled": 3, "deleted": 4}
	ds := new(mock.Store)
	ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"},
		}, nil
	}
	ds.UserByIDFunc = func(_ context.Context, id uint) (*fleet.User, error) {
		return &fleet.User{ID: id, SSOEnabled: id != 3, APIOnly: id == 2, Deleted: id == 4}, nil
	}
	ds.NewSessionFunc = func(_ context.Context, id uint, _ int) (*fleet.Session, error) {
		sessions.Add(1)
		if id != 1 {
			t.Error("session created for the wrong user")
		}
		return &fleet.Session{Key: "session"}, nil
	}
	behindProxy := len(invalidCodes) > 0 && invalidCodes[0] == "wrong-issuer"
	if behindProxy {
		cfg.Server.TrustedProxies = "127.0.0.1/32"
	}
	opts := &TestServerOpts{
		FleetConfig: &cfg, SkipCreateTestUsers: true, Pool: pool,
	}
	svc, ctx := NewTestService(t, ds, cfg, opts)
	svc.(validationMiddleware).Service.(*Service).oidcHTTPClient = issuer.Client()
	if invalidCodes != nil {
		// Use a fresh HTTP rate limiter for each group, while the service
		// keeps its Redis-backed store for one-time attempts.
		opts.Pool = nil
	}
	_, server := RunServerForTestsWithServiceWithDS(t, ctx, ds, svc, opts)
	defer server.Close()
	secure := httptest.NewTLSServer(server.Config.Handler)
	defer secure.Close()
	settings, err := server.Client().Get(server.URL + "/api/v1/fleet/sso")
	require.NoError(t, err)
	defer settings.Body.Close()
	var public struct {
		Settings fleet.SessionSSOSettings `json:"settings"`
	}
	require.NoError(t, json.NewDecoder(settings.Body).Decode(&public))
	require.True(t, public.Settings.SSOEnabled)
	start := func() []*http.Cookie {
		resp, err := server.Client().Post(server.URL+"/api/v1/fleet/sso", "application/json", strings.NewReader("{}"))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var result struct{ URL string }
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
		target, err := url.Parse(result.URL)
		require.NoError(t, err)
		require.Equal(t, "S256", target.Query().Get("code_challenge_method"))
		authorize = target.Query()
		require.Equal(t, "code", authorize.Get("response_type"))
		require.Equal(t, "openid", authorize.Get("scope"))
		require.NotEmpty(t, authorize.Get("nonce"))
		require.NotEmpty(t, authorize.Get("state"))
		require.NotEmpty(t, authorize.Get("code_challenge"))
		require.Empty(t, authorize.Get("code_verifier"))
		return resp.Cookies()
	}
	cookies := start()
	if invalidCodes == nil {
		return
	}
	require.Len(t, cookies, 1)
	require.True(t, cookies[0].HttpOnly)
	require.True(t, cookies[0].Secure)
	require.Equal(t, 30, cookies[0].MaxAge)
	require.Equal(t, "https://fleet.example.com/api/v1/fleet/sso/oidc/callback", authorize.Get("redirect_uri"))
	request := func(state, code string) *http.Request {
		params := url.Values{"state": {state}, "code": {code}, "iss": {issuer.URL}}
		if code == "missing-issuer" {
			params.Del("iss")
		}
		if code == "cancel" {
			params.Del("code")
			params.Set("error", "access_denied")
		}
		req, err := http.NewRequest(http.MethodGet, secure.URL+oidcCallbackPath+"?"+params.Encode(), nil)
		require.NoError(t, err)
		if behindProxy {
			req.URL.Scheme = "http"
			req.URL.Host = strings.TrimPrefix(server.URL, "http://")
			req.Header.Set("X-Forwarded-Proto", "https")
		}
		req.Host = "fleet.example.com"
		req.AddCookie(cookies[0])
		return req
	}
	call := func(state, code string) *http.Response {
		res, err := secure.Client().Do(request(state, code))
		require.NoError(t, err)
		res.Body.Close()
		return res
	}
	if invalidCodes[0] == "wrong-nonce" {
		insecure := request(authorize.Get("state"), "code")
		insecure.URL.Scheme = "http"
		insecure.URL.Host = strings.TrimPrefix(server.URL, "http://")
		insecure.Header.Set("X-Forwarded-Proto", "https")
		plain, err := server.Client().Do(insecure)
		require.NoError(t, err)
		plain.Body.Close()
		require.NotEqual(t, http.StatusOK, plain.StatusCode)
		require.Zero(t, exchanges.Load())
		escaped := request(authorize.Get("state"), "code")
		escaped.URL.RawPath = "/api/v1/fleet/sso/oidc/%63allback"
		resp, err := secure.Client().Do(escaped)
		require.NoError(t, err)
		resp.Body.Close()
		require.NotEqual(t, http.StatusOK, resp.StatusCode)
		require.Zero(t, exchanges.Load())
	}
	other := oauth2.GenerateVerifier()
	original := cookies[0]
	cookies[0] = &http.Cookie{
		Name: "__Host-FLEETOIDC-" + other, Value: original.Value, Path: "/",
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	}
	require.NotEqual(t, http.StatusOK, call(other, "code").StatusCode)
	cookies[0] = original
	require.Zero(t, exchanges.Load())
	cancelled, err := secure.Client().Do(request(authorize.Get("state"), "cancel"))
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, cancelled.StatusCode)
	body, err := io.ReadAll(cancelled.Body)
	closeErr := cancelled.Body.Close()
	require.NoError(t, err)
	require.NoError(t, closeErr)
	require.Contains(t, string(body), `href="/login"`)
	require.Len(t, cancelled.Cookies(), 1)
	require.Equal(t, cookies[0].Name, cancelled.Cookies()[0].Name)
	require.Equal(t, -1, cancelled.Cookies()[0].MaxAge)
	require.NotEqual(t, http.StatusOK, call(authorize.Get("state"), "code").StatusCode)
	require.Zero(t, exchanges.Load())
	cookies = start()
	require.NotEqual(t, http.StatusOK, call(authorize.Get("state"), "missing-issuer").StatusCode)
	require.Zero(t, exchanges.Load())
	cookies = start()
	// Both requests present the same code and browser binding. Only one
	// may reach the token endpoint, even if they arrive concurrently.
	results := make(chan *http.Response, 2)
	startCallbacks := make(chan struct{})
	successCode := "code"
	if invalidCodes[0] == "wrong-nonce" {
		successCode = "independent-claim"
	}
	for range 2 {
		req := request(authorize.Get("state"), successCode)
		go func() {
			<-startCallbacks
			resp, err := secure.Client().Do(req)
			if err != nil {
				t.Error(err)
			} else {
				resp.Body.Close()
			}
			results <- resp
		}()
	}
	close(startCallbacks)
	first, second := <-results, <-results
	require.NotNil(t, first)
	require.NotNil(t, second)
	require.ElementsMatch(t, []int{http.StatusOK, http.StatusUnauthorized}, []int{first.StatusCode, second.StatusCode})
	success := first
	if second.StatusCode == http.StatusOK {
		success = second
	}
	require.Len(t, success.Cookies(), 2)
	require.Equal(t, -1, success.Cookies()[0].MaxAge)
	require.Equal(t, "__Host-token", success.Cookies()[1].Name)
	require.Equal(t, int32(1), exchanges.Load())
	require.Equal(t, int32(1), sessions.Load())
	require.NotEqual(t, http.StatusOK, call(authorize.Get("state"), "code").StatusCode)
	require.Equal(t, int32(1), exchanges.Load())
	require.Equal(t, int32(1), sessions.Load())
	for _, code := range invalidCodes {
		cookies = start()
		before := exchanges.Load()
		failed := call(authorize.Get("state"), code)
		require.NotEqual(t, http.StatusOK, failed.StatusCode, code)
		require.Equal(t, before+1, exchanges.Load())
		for _, cookie := range failed.Cookies() {
			require.NotEqual(t, "__Host-token", cookie.Name)
		}
	}
}
