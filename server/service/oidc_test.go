package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/redis/redistest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

func TestConsoleOIDC(t *testing.T) {
	for _, ssoURL := range []string{"", "https://login.example.com"} {
		t.Run(ssoURL, func(t *testing.T) { testConsoleOIDC(t, redistest.NopRedis(), nil, ssoURL) })
	}
}

func TestConsoleOIDCStartFailure(t *testing.T) {
	var discoveries, failures atomic.Int32
	var configUnavailable atomic.Bool
	issuer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		discoveries.Add(1)
		http.Error(w, "provider-private-detail", http.StatusServiceUnavailable)
	}))
	defer issuer.Close()
	cfg := config.TestConfig()
	cfg.Auth.OIDCIssuer = issuer.URL
	cfg.Auth.OIDCClientID = "fleet"
	ds := new(mock.Store)
	ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) {
		if configUnavailable.Load() {
			return nil, errors.New("datastore-private-detail")
		}
		return &fleet.AppConfig{ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.test"}}, nil
	}
	opts := &TestServerOpts{FleetConfig: &cfg, SkipCreateTestUsers: true}
	svc, ctx := NewTestService(t, ds, cfg, opts)
	svc.(validationMiddleware).Service.(*Service).oidcHTTPClient = issuer.Client()
	opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, activity activity_api.ActivityDetails) error {
		if _, ok := activity.(fleet.ActivityTypeUserFailedLogin); ok {
			failures.Add(1)
		}
		return nil
	}
	_, server := RunServerForTestsWithServiceWithDS(t, ctx, ds, svc, opts)
	defer server.Close()
	secure := httptest.NewTLSServer(server.Config.Handler)
	defer secure.Close()

	start := func(server *httptest.Server, method, path, host string) *http.Response {
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader("{}"))
		require.NoError(t, err)
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		resp, err := server.Client().Do(req)
		require.NoError(t, err)
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}
	plain := start(server, http.MethodPost, "/api/v1/fleet/sso", "fleet.example.test")
	require.Equal(t, http.StatusBadRequest, plain.StatusCode)
	require.Zero(t, discoveries.Load())
	require.Zero(t, failures.Load())

	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/fleet/sso"},
		{http.MethodGet, oidcStartPath},
	} {
		resp := start(secure, route.method, route.path, "fleet.example.test")
		require.GreaterOrEqual(t, resp.StatusCode, 400)
		require.Empty(t, resp.Cookies())
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NotContains(t, string(body), "provider-private-detail")
	}
	require.EqualValues(t, 2, discoveries.Load())
	require.EqualValues(t, 2, failures.Load())

	mismatch := start(secure, http.MethodGet, oidcStartPath, "base.example.test")
	require.Equal(t, http.StatusUnauthorized, mismatch.StatusCode)
	require.Empty(t, mismatch.Cookies())
	require.EqualValues(t, 3, failures.Load())

	configUnavailable.Store(true)
	failed := start(secure, http.MethodPost, "/api/v1/fleet/sso", "fleet.example.test")
	require.GreaterOrEqual(t, failed.StatusCode, 400)
	body, err := io.ReadAll(failed.Body)
	require.NoError(t, err)
	require.NotContains(t, string(body), "datastore-private-detail")
	require.EqualValues(t, 4, failures.Load())
	require.EqualValues(t, 2, discoveries.Load())
}

func TestConsoleOIDCCallback(t *testing.T) {
	pool := redistest.SetupRedis(t, "sso:oidc:", false, false, false)
	// The HTTP test server allows nine requests per burst.
	for _, codes := range [][]string{
		{"wrong-nonce"}, {"wrong-issuer", "wrong-audience"},
		{"extra-audience", "wrong-azp"}, {"expired", "unassigned"},
		{"missing-iat", "future-iat"}, {"wrong-key", "missing-nonce"},
		{"api-only", "sso-disabled"}, {"deleted"}, {"empty-azp", "null-azp"}, {"shadowed-azp"},
		{"token-error", "missing-id-token"},
		{"uppercase-subject", "ambiguous-nonce"},
	} {
		t.Run(codes[0], func(t *testing.T) { testConsoleOIDC(t, pool, codes, "") })
	}
	for _, ssoURL := range []string{
		"https://login.example.com", "https://login.example.com/fleet", "http://login.example.com",
	} {
		t.Run(ssoURL, func(t *testing.T) { testConsoleOIDC(t, pool, []string{"wrong-callback-host"}, ssoURL) })
	}
}

func testConsoleOIDC(t *testing.T, pool fleet.RedisPool, invalidCodes []string, ssoURL string) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
	require.NoError(t, err)
	var discoveries, exchanges, sessions, failures, attributedFailures atomic.Int32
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
			switch r.FormValue("code") {
			case "token-error":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"provider-private-detail"}`)
				return
			case "missing-id-token":
				_, _ = io.WriteString(w, `{"access_token":"access","token_type":"Bearer"}`)
				return
			}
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
				claims["email"] = "unassigned@example.test"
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
		discoveries.Add(1)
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
	host := "fleet.example.com"
	if ssoURL != "" {
		host = "login.example.com"
		cfg.Server.URLPrefix = "/fleet"
	}
	ds := new(mock.Store)
	ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"},
			SSOSettings:    &fleet.SSOSettings{SSOServerURL: ssoURL},
		}, nil
	}
	ds.UserByIDFunc = func(_ context.Context, id uint) (*fleet.User, error) {
		user := &fleet.User{ID: id, SSOEnabled: id != 3, APIOnly: id == 2, Deleted: id == 4}
		if id == 3 {
			user.Email = "sso-disabled@example.test"
		}
		return user, nil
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
	var requestLog bytes.Buffer
	opts := &TestServerOpts{
		FleetConfig: &cfg, SkipCreateTestUsers: true, Pool: pool,
		Logger: slog.New(slog.NewTextHandler(&requestLog, nil)),
	}
	svc, ctx := NewTestService(t, ds, cfg, opts)
	opts.ActivityMock.NewActivityFunc = func(_ context.Context, user *activity_api.User, activity activity_api.ActivityDetails) error {
		if failed, ok := activity.(fleet.ActivityTypeUserFailedLogin); ok {
			switch failed.Email {
			case "sso-disabled@example.test":
				attributedFailures.Add(1)
			case "":
			default:
				t.Error("OIDC failure recorded an unverified identity")
			}
			if user != nil {
				t.Error("OIDC failure recorded an authenticated actor")
			}
			failures.Add(1)
		}
		return nil
	}
	svc.(validationMiddleware).Service.(*Service).oidcHTTPClient = issuer.Client()
	// Use a fresh HTTP rate limiter for each group, while the service keeps
	// its own store for one-time attempts.
	opts.Pool = nil
	_, server := RunServerForTestsWithServiceWithDS(t, ctx, ds, svc, opts)
	defer server.Close()
	handler := server.Config.Handler
	if cfg.Server.URLPrefix != "" {
		handler = http.StripPrefix(cfg.Server.URLPrefix, handler)
	}
	secure := httptest.NewTLSServer(handler)
	defer secure.Close()
	settings, err := server.Client().Get(server.URL + "/api/v1/fleet/sso")
	require.NoError(t, err)
	defer settings.Body.Close()
	var public struct {
		Settings fleet.SessionSSOSettings `json:"settings"`
	}
	require.NoError(t, json.NewDecoder(settings.Body).Decode(&public))
	require.True(t, public.Settings.SSOEnabled)
	initiationBody := "{}"
	landingPath := cfg.Server.URLPrefix + "/"
	if strings.HasSuffix(ssoURL, "/fleet") {
		initiationBody = `{"relay_url":"/fleet/settings/users"}`
		landingPath = "/fleet/settings/users"
	}
	initiate := func(requestHost string) *http.Response {
		req, err := http.NewRequest(http.MethodPost, secure.URL+cfg.Server.URLPrefix+"/api/v1/fleet/sso", strings.NewReader(initiationBody))
		require.NoError(t, err)
		req.Host = requestHost
		req.Header.Set("Content-Type", "application/json")
		resp, err := secure.Client().Do(req)
		require.NoError(t, err)
		return resp
	}
	if strings.HasPrefix(ssoURL, "http://") {
		resp := initiate(host)
		require.NoError(t, resp.Body.Close())
		require.NotEqual(t, http.StatusOK, resp.StatusCode)
		for _, cookie := range resp.Cookies() {
			require.Empty(t, cookie.Value)
		}
		require.Zero(t, exchanges.Load())
		return
	}
	start := func() []*http.Cookie {
		resp := initiate(host)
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
	var cookies []*http.Cookie
	if ssoURL != "" {
		resp := initiate("fleet.example.com")
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Empty(t, resp.Cookies())
		var handoff struct{ URL string }
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&handoff))
		require.NoError(t, resp.Body.Close())
		require.Zero(t, discoveries.Load())
		target, err := url.Parse(handoff.URL)
		require.NoError(t, err)
		require.Equal(t, "https", target.Scheme)
		require.Equal(t, "login.example.com", target.Host)
		require.Equal(t, cfg.Server.URLPrefix+"/api/v1/fleet/sso/oidc/start", target.Path)
		req, err := http.NewRequest(http.MethodGet, secure.URL+target.RequestURI(), nil)
		require.NoError(t, err)
		req.Host = target.Host
		client := secure.Client()
		noRedirect := *client
		noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err = noRedirect.Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, http.StatusFound, resp.StatusCode)
		authorizeURL, err := resp.Location()
		require.NoError(t, err)
		require.Equal(t, issuer.URL+"/authorize", authorizeURL.Scheme+"://"+authorizeURL.Host+authorizeURL.Path)
		authorize = authorizeURL.Query()
		require.Equal(t, "S256", authorize.Get("code_challenge_method"))
		cookies = resp.Cookies()
	} else {
		cookies = start()
	}
	if invalidCodes == nil {
		for range 9 {
			resp := initiate(host)
			require.NoError(t, resp.Body.Close())
			require.Equal(t, http.StatusOK, resp.StatusCode)
		}
		resp := initiate(host)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
		if ssoURL != "" {
			handoff := initiate("fleet.example.com")
			require.NoError(t, handoff.Body.Close())
			require.Equal(t, http.StatusOK, handoff.StatusCode)
			require.Empty(t, handoff.Cookies())
		}
		require.EqualValues(t, 10, discoveries.Load())
		for _, header := range []string{
			cookies[0].Name + `="unclosed`,
			cookies[0].Name + "=" + cookies[0].Value + "; " + cookies[0].Name + `="unclosed`,
		} {
			callbackURL := secure.URL + cfg.Server.URLPrefix + oidcCallbackPath + "?state=" + authorize.Get("state")
			req, err := http.NewRequest(http.MethodGet, callbackURL, nil)
			require.NoError(t, err)
			req.Host = host
			req.Header.Set("Cookie", header)
			resp, err := secure.Client().Do(req)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		}
		require.Zero(t, failures.Load())
		return
	}
	require.Len(t, cookies, 1)
	require.True(t, cookies[0].HttpOnly)
	require.True(t, cookies[0].Secure)
	require.Equal(t, 30, cookies[0].MaxAge)
	callback, err := url.Parse(authorize.Get("redirect_uri"))
	require.NoError(t, err)
	require.Equal(t, "https://"+host+cfg.Server.URLPrefix+oidcCallbackPath, callback.String())
	if ssoURL != "" {
		jar, err := cookiejar.New(nil)
		require.NoError(t, err)
		jar.SetCookies(callback, cookies)
		require.Len(t, jar.Cookies(callback), 1)
		require.Empty(t, jar.Cookies(&url.URL{Scheme: "https", Host: "fleet.example.com"}))
	}
	request := func(state, code string) *http.Request {
		params := url.Values{"state": {state}, "code": {code}, "iss": {issuer.URL}}
		if code == "missing-issuer" {
			params.Del("iss")
		}
		if code == "cancel" {
			params.Del("code")
			params.Set("error", "access_denied")
		}
		req, err := http.NewRequest(http.MethodGet, secure.URL+cfg.Server.URLPrefix+oidcCallbackPath+"?"+params.Encode(), nil)
		require.NoError(t, err)
		if behindProxy {
			req.URL.Scheme = "http"
			req.URL.Host = strings.TrimPrefix(server.URL, "http://")
			req.Header.Set("X-Forwarded-Proto", "https")
		}
		req.Host = host
		if code == "wrong-callback-host" {
			req.Host = "fleet.example.com"
		}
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
	require.Contains(t, string(body), `href="`+cfg.Server.URLPrefix+`/login"`)
	require.Len(t, cancelled.Cookies(), 1)
	require.Equal(t, cookies[0].Name, cancelled.Cookies()[0].Name)
	require.Equal(t, -1, cancelled.Cookies()[0].MaxAge)
	require.EqualValues(t, 2, failures.Load())
	if invalidCodes[0] == "expired" {
		t.Run("expired browser binding", func(t *testing.T) {
			req := request(authorize.Get("state"), "cancel")
			req.Header.Del("Cookie")
			resp, err := secure.Client().Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Contains(t, string(body), `href="`+cfg.Server.URLPrefix+`/login"`)
			for _, cookie := range resp.Cookies() {
				require.NotEqual(t, "__Host-token", cookie.Name)
			}
			require.Zero(t, exchanges.Load())
			require.EqualValues(t, 3, failures.Load())
		})
	}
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
	successPage, err := io.ReadAll(success.Body)
	require.NoError(t, first.Body.Close())
	require.NoError(t, second.Body.Close())
	require.NoError(t, err)
	require.Contains(t, string(successPage), `content="0;url=`+landingPath+`"`)
	require.Len(t, success.Cookies(), 2)
	require.Equal(t, -1, success.Cookies()[0].MaxAge)
	require.Equal(t, "__Host-token", success.Cookies()[1].Name)
	if ssoURL != "" {
		landing := callback.ResolveReference(&url.URL{Path: landingPath})
		jar, err := cookiejar.New(nil)
		require.NoError(t, err)
		jar.SetCookies(callback, success.Cookies())
		require.Equal(t, "https://login.example.com"+landingPath, landing.String())
		require.Len(t, jar.Cookies(landing), 1)
		require.Equal(t, "__Host-token", jar.Cookies(landing)[0].Name)
		require.Empty(t, jar.Cookies(&url.URL{Scheme: "https", Host: "fleet.example.com"}))
	}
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
		require.NotContains(t, requestLog.String(), "code="+code)
		if code == "token-error" {
			require.Contains(t, requestLog.String(), `oidc_stage="exchange authorization code"`)
			require.Contains(t, requestLog.String(), `oidc_reason="Bad Request"`)
			require.NotContains(t, requestLog.String(), "provider-private-detail")
		}
		if code == "wrong-callback-host" {
			require.Equal(t, before, exchanges.Load())
		} else {
			require.Equal(t, before+1, exchanges.Load())
		}
		require.Equal(t, int32(1), sessions.Load())
		if code == "sso-disabled" {
			require.EqualValues(t, 1, attributedFailures.Load())
		} else {
			require.Zero(t, attributedFailures.Load())
		}
		for _, cookie := range failed.Cookies() {
			require.NotEqual(t, "__Host-token", cookie.Name)
		}
	}
}
