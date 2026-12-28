package service

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/contexts/publicip"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/sso"
	"github.com/go-kit/kit/endpoint"
	kithttp "github.com/go-kit/kit/transport/http"
	"github.com/realclientip/realclientip-go"
	"golang.org/x/oauth2"
)

const (
	oidcStartPath    = "/api/v1/fleet/sso/oidc/start"
	oidcCallbackPath = "/api/v1/fleet/sso/oidc/callback"
	oidcCookiePrefix = "__Host-FLEETOIDC-"
	oidcLifetime     = 300
)

var errOIDC = errors.New("OpenID Connect sign-in failed")

// Provider and datastore errors can contain credentials, request URLs, or
// response bodies. Record the stage and a safe classification only.
func oidcFailure(ctx context.Context, stage string, err error) error {
	reason := "unexpected error"
	var certErr *tls.CertificateVerificationError
	var netErr net.Error
	var exchangeErr *oauth2.RetrieveError
	switch {
	case errors.As(err, &certErr):
		reason = "TLS certificate verification failed"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		reason = "timeout"
	case errors.As(err, &exchangeErr) && exchangeErr.Response != nil:
		reason = http.StatusText(exchangeErr.Response.StatusCode)
	}
	logging.WithLevel(logging.WithExtras(logging.WithNoUser(ctx), "msg", errOIDC.Error(),
		"oidc_stage", stage, "oidc_reason", reason), slog.LevelInfo)
	return errOIDC
}

func recordOIDCFailedLogin(ctx context.Context, svc fleet.Service, email string) {
	if err := svc.NewActivity(ctx, nil, fleet.ActivityTypeUserFailedLogin{
		Email:    email,
		PublicIP: publicip.FromContext(ctx),
	}); err != nil {
		_ = oidcFailure(ctx, "record failed login activity", err)
	}
}

func sameOIDCHost(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, ":443"), strings.TrimSuffix(b, ":443"))
}

func oidcKey(state, binding string) string {
	sum := sha256.Sum256([]byte(state + "." + binding))
	return hex.EncodeToString(sum[:])
}

func oidcHTTPS(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u != nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func (svc *Service) oidcContext(ctx context.Context) context.Context {
	client := svc.oidcHTTPClient
	if client == nil {
		client = fleethttp.NewClient(fleethttp.WithTimeout(10*time.Second),
			fleethttp.WithFollowRedir(false), fleethttp.WithMaxResponseSize(1<<20))
	}
	return oidc.ClientContext(ctx, client)
}

func (svc *Service) oidcProvider(ctx context.Context) (*oidc.Provider, error) {
	issuer := svc.config.Auth.OIDCIssuer
	if !oidcHTTPS(issuer) || strings.ContainsAny(issuer, "?#") || svc.config.Auth.OIDCClientID == "" {
		return nil, errOIDC
	}
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, oidcFailure(ctx, "discover provider", err)
	}
	var metadata struct {
		Issuer  string   `json:"issuer"`
		JWKS    string   `json:"jwks_uri"`
		Methods []string `json:"code_challenge_methods_supported"`
	}
	endpoint := provider.Endpoint()
	if provider.Claims(&metadata) != nil || metadata.Issuer != issuer ||
		!oidcHTTPS(metadata.JWKS) || !oidcHTTPS(endpoint.AuthURL) || !oidcHTTPS(endpoint.TokenURL) {
		return nil, errOIDC
	}
	if !slices.Contains(metadata.Methods, "S256") {
		return nil, errOIDC
	}
	return provider, nil
}

func (svc *Service) oidcBaseURL(app *fleet.AppConfig) *url.URL {
	base := app.ServerSettings.ServerURL
	if app.SSOSettings != nil && app.SSOSettings.SSOServerURL != "" {
		base = app.SSOSettings.SSOServerURL
	}
	if !oidcHTTPS(base) || strings.ContainsAny(base, "?#") {
		return nil
	}
	u, _ := url.Parse(base) // oidcHTTPS already validated the URL.
	return u
}

type oidcPOSTDiscoveryLimitKey struct{}

// A POST on another hostname only hands the browser to the configured host.
// Defer its charge to the point where Fleet will actually contact the issuer.
func deferOIDCPOSTDiscoveryLimit(limit endpoint.Middleware) endpoint.Middleware {
	check := limit(func(context.Context, any) (any, error) { return nil, nil })
	return func(next endpoint.Endpoint) endpoint.Endpoint {
		return func(ctx context.Context, req any) (any, error) {
			return next(context.WithValue(ctx, oidcPOSTDiscoveryLimitKey{}, check), req)
		}
	}
}

func (svc *Service) initiateOIDC(ctx context.Context, app *fleet.AppConfig, relay string) (sessionID string, validity int, providerURL string, err error) {
	if err := validateSSORelayURL(relay); err != nil {
		recordOIDCFailedLogin(ctx, svc, "")
		return "", 0, "", err
	}
	base := svc.oidcBaseURL(app)
	if base == nil {
		recordOIDCFailedLogin(ctx, svc, "")
		return "", 0, "", errOIDC
	}
	host, _ := ctx.Value(kithttp.ContextKeyRequestHost).(string)
	if !sameOIDCHost(host, base.Host) {
		target := sso.URLWithPrefix(base, svc.config.Server.URLPrefix, oidcStartPath)
		if relay != "" {
			target.RawQuery = url.Values{"relay_url": {relay}}.Encode()
		}
		return "", 0, target.String(), nil
	}
	if check, ok := ctx.Value(oidcPOSTDiscoveryLimitKey{}).(endpoint.Endpoint); ok {
		if _, err := check(ctx, nil); err != nil {
			return "", 0, "", err
		}
	}
	defer func() {
		if err != nil {
			recordOIDCFailedLogin(ctx, svc, "")
		}
	}()
	redirect := sso.CallbackURL(base, svc.config.Server.URLPrefix, oidcCallbackPath).String()
	providerCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	provider, err := svc.oidcProvider(svc.oidcContext(providerCtx))
	if err != nil {
		return "", 0, "", err
	}
	state, binding := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	attempt := sso.OIDCAttempt{
		Issuer: svc.config.Auth.OIDCIssuer, ClientID: svc.config.Auth.OIDCClientID,
		RedirectURI: redirect, RelayURL: relay,
		Nonce: oauth2.GenerateVerifier(), Verifier: oauth2.GenerateVerifier(),
	}
	ttl := min(oidcLifetime, int(svc.config.Auth.SsoSessionValidityPeriod.Seconds()))
	if ttl <= 0 {
		return "", 0, "", errOIDC
	}
	if err := svc.ssoSessionStore.SaveOIDC(oidcKey(state, binding), attempt, ttl); err != nil {
		return "", 0, "", oidcFailure(ctx, "store attempt", err)
	}
	client := oauth2.Config{ClientID: attempt.ClientID, Endpoint: provider.Endpoint(),
		RedirectURL: redirect, Scopes: []string{oidc.ScopeOpenID}}
	target := client.AuthCodeURL(state, oidc.Nonce(attempt.Nonce), oauth2.S256ChallengeOption(attempt.Verifier))
	return state + "." + binding, ttl, target, nil
}

// Check the immediate peer before the client IP middleware rewrites RemoteAddr.
func requireOIDCTransport(next http.Handler, trustedProxies string) http.Handler {
	ranges := strings.Split(trustedProxies, ",")
	for i := range ranges {
		ranges[i] = strings.TrimSpace(ranges[i])
	}
	// Empty settings and hop counts cannot identify a trusted TLS terminator.
	proxies, err := realclientip.AddressesAndRangesToIPNets(ranges...)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isOIDCPost := r.Method == http.MethodPost && r.URL.Path == "/api/v1/fleet/sso"
		if (!isOIDCPost && r.URL.Path != oidcCallbackPath && r.URL.Path != oidcStartPath) || r.TLS != nil {
			next.ServeHTTP(w, r)
			return
		}
		proto := r.Header.Values("X-Forwarded-Proto")
		host, _, splitErr := net.SplitHostPort(r.RemoteAddr)
		if err == nil && splitErr == nil && len(proto) == 1 && proto[0] == "https" {
			ip := net.ParseIP(host)
			for _, proxy := range proxies {
				if proxy.Contains(ip) {
					next.ServeHTTP(w, r)
					return
				}
			}
		}
		http.Error(w, "OpenID Connect requires HTTPS", http.StatusBadRequest)
	})
}

type oidcStartRequest struct {
	RelayURL string `query:"relay_url,optional"`
}

type oidcStartResponse struct {
	initiateSSOResponse
}

func (r oidcStartResponse) HijackRender(_ context.Context, w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", r.URL)
	w.WriteHeader(http.StatusFound)
}

func makeOIDCStartEndpoint(urlPrefix string) handlerFunc {
	return func(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
		req := request.(*oidcStartRequest)
		sessionID, ttl, target, err := svc.InitiateSSO(ctx, req.RelayURL)
		// A navigation only starts a session on the configured host. If the host
		// changed since the POST, let the user restart on Fleet's login page.
		if err == nil && sessionID == "" {
			recordOIDCFailedLogin(ctx, svc, "")
		}
		if err != nil || sessionID == "" {
			return oidcResponse{
				loginURL: urlPrefix + "/login",
				err:      fleet.NewAuthRequiredError(errOIDC.Error()),
			}, nil
		}
		return oidcStartResponse{initiateSSOResponse{
			URL: target, sessionID: sessionID, sessionDurationSeconds: ttl,
		}}, nil
	}
}

type oidcCallbackRequest struct {
	state, binding, code, issuer, host string
}

func (oidcCallbackRequest) DecodeRequest(_ context.Context, r *http.Request) (any, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if r.URL.EscapedPath() != oidcCallbackPath || len(q["state"]) != 1 {
		return nil, badRequest("invalid OpenID Connect response")
	}
	state := q.Get("state")
	if _, err := base64.RawURLEncoding.Strict().DecodeString(state); err != nil || len(state) != 43 {
		return nil, badRequest("invalid OpenID Connect response")
	}
	cookieName := oidcCookiePrefix + state
	var binding string
	// CookiesNamed drops malformed entries, which must not look like a missing binding.
	for _, header := range r.Header.Values("Cookie") {
		for entry := range strings.SplitSeq(header, ";") {
			name, _, _ := strings.Cut(entry, "=")
			if strings.TrimSpace(name) != cookieName {
				continue
			}
			cookies, err := http.ParseCookie(entry)
			if err != nil || len(cookies) != 1 || binding != "" {
				return nil, badRequest("invalid OpenID Connect response")
			}
			binding = cookies[0].Value
			if _, err := base64.RawURLEncoding.Strict().DecodeString(binding); err != nil || len(binding) != 43 {
				return nil, badRequest("invalid OpenID Connect response")
			}
		}
	}
	code := q.Get("code")
	if err != nil || len(q["code"]) != 1 || len(q["iss"]) > 1 || (q.Has("iss") && q.Get("iss") == "") ||
		q.Has("error") || q.Has("error_description") || q.Has("error_uri") {
		code = ""
	}
	return &oidcCallbackRequest{state, binding, code, q.Get("iss"), r.Host}, nil
}

func makeOIDCCallbackEndpoint(urlPrefix string) func(context.Context, any, fleet.Service) (fleet.Errorer, error) {
	return func(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
		req := request.(*oidcCallbackRequest)
		session, err := svc.LoginOIDC(ctx, req.state, req.binding, req.code, req.issuer, req.host)
		if err != nil {
			return oidcResponse{
				state: req.state, loginURL: urlPrefix + "/login",
				err: fleet.NewAuthRequiredError("OpenID Connect sign-in failed"),
			}, nil
		}
		return oidcResponse{session: session, state: req.state, expires: svc.GetSessionDuration(ctx)}, nil
	}
}

type oidcResponse struct {
	session  *fleet.SSOSession
	state    string
	loginURL string
	expires  time.Duration
	err      error
}

func (r oidcResponse) Error() error { return r.err }
func (r oidcResponse) Html() string {
	if r.session == nil {
		return `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Sign-in failed</title></head><body><h1>Sign-in failed</h1><p><a href="` +
			html.EscapeString(r.loginURL) + `">Return to Fleet sign-in</a></p></body></html>`
	}
	return `<html><head><meta http-equiv="refresh" content="0;url=` + html.EscapeString(r.session.RedirectURL) + `"></head></html>`
}
func (r oidcResponse) SetCookies(_ context.Context, w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.state != "" {
		setHostPrefixedCookie(w, oidcCookiePrefix+r.state, "", -1)
	}
	if r.session != nil {
		setSSOSessionToken(w, r.session.Token, r.expires)
	}
}

func (svc *Service) LoginOIDC(ctx context.Context, state, binding, code, issuer, host string) (session *fleet.SSOSession, err error) {
	// skipauth: The user is authenticated by the verified ID token below.
	svc.authz.SkipAuthorization(ctx)
	var email string
	auditCtx := ctx
	defer func() {
		if err != nil {
			recordOIDCFailedLogin(auditCtx, svc, email)
		}
	}()
	if binding == "" {
		return nil, errOIDC
	}
	attempt, err := svc.ssoSessionStore.TakeOIDC(oidcKey(state, binding))
	if err != nil && !errors.Is(err, sso.ErrSessionNotFound) {
		return nil, oidcFailure(ctx, "claim attempt", err)
	}
	if err != nil || code == "" || attempt.Issuer != svc.config.Auth.OIDCIssuer || attempt.ClientID != svc.config.Auth.OIDCClientID ||
		(issuer != "" && issuer != attempt.Issuer) {
		return nil, errOIDC
	}
	app, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return nil, oidcFailure(ctx, "read Fleet settings", err)
	}
	base := svc.oidcBaseURL(app)
	if base == nil || !sameOIDCHost(base.Host, host) ||
		sso.CallbackURL(base, svc.config.Server.URLPrefix, oidcCallbackPath).String() != attempt.RedirectURI {
		return nil, errOIDC
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ctx = svc.oidcContext(ctx)
	provider, err := svc.oidcProvider(ctx)
	if err != nil {
		return nil, err
	}
	var metadata struct {
		ResponseIssuer bool `json:"authorization_response_iss_parameter_supported"`
	}
	if provider.Claims(&metadata) != nil || (metadata.ResponseIssuer && issuer == "") {
		return nil, errOIDC
	}
	client := oauth2.Config{ClientID: attempt.ClientID, Endpoint: provider.Endpoint(), RedirectURL: attempt.RedirectURI}
	client.Endpoint.AuthStyle = oauth2.AuthStyleInParams
	token, err := client.Exchange(ctx, code, oauth2.VerifierOption(attempt.Verifier))
	if err != nil {
		return nil, oidcFailure(ctx, "exchange authorization code", err)
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return nil, errOIDC
	}
	verified, err := provider.VerifierContext(ctx, &oidc.Config{
		ClientID: attempt.ClientID, SupportedSigningAlgs: []string{oidc.RS256},
	}).Verify(ctx, raw)
	if err != nil {
		return nil, oidcFailure(ctx, "verify ID token", err)
	}
	if verified.Issuer != attempt.Issuer || !config.ValidOIDCSubject(verified.Subject) || verified.Nonce != attempt.Nonce ||
		verified.IssuedAt.IsZero() || verified.IssuedAt.After(time.Now().Add(time.Minute)) {
		return nil, errOIDC
	}
	// JWT claim names are case-sensitive, unlike JSON struct field matching.
	var claims map[string]json.RawMessage
	if verified.Claims(&claims) != nil || len(verified.Audience) != 1 {
		return nil, errOIDC
	}
	// go-oidc decodes these claims into a Go struct. Reject alternate spellings
	// that encoding/json would fold onto a claim used for authentication.
	for name := range claims {
		for _, standard := range []string{"iss", "sub", "aud", "exp", "iat", "nbf", "nonce"} {
			if name != standard && strings.EqualFold(name, standard) {
				return nil, errOIDC
			}
		}
	}
	if raw, present := claims["azp"]; present {
		var azp string
		if json.Unmarshal(raw, &azp) != nil || azp != attempt.ClientID {
			return nil, errOIDC
		}
	}

	subjects := svc.config.Auth.OIDCUserIDs
	if subjects[verified.Subject] == 0 {
		return nil, errOIDC
	}
	user, err := svc.ds.UserByID(ctx, subjects[verified.Subject])
	if err != nil {
		return nil, oidcFailure(ctx, "load mapped user", err)
	}
	if user.APIOnly || user.Deleted || user.ID != subjects[verified.Subject] {
		return nil, errOIDC
	}
	email = user.Email
	if attempt.RelayURL == "" {
		attempt.RelayURL = svc.config.Server.URLPrefix + "/"
	}
	session, err = svc.LoginSSOUser(ctx, user, attempt.RelayURL)
	if err != nil {
		return nil, oidcFailure(ctx, "create Fleet session", err)
	}
	return session, nil
}
