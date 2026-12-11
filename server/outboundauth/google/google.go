/*
Package google is the google provider type of outbound identity: it turns the identity this Fleet server's platform gives it into Google access tokens, with no service account key, through Google's own client library (cloud.google.com/go/auth) and each credential source's standard chain.

- With a subject token (such as a projected Kubernetes ServiceAccount token read from a file) or AWS credentials (which sign an AWS STS GetCallerIdentity request that Google STS replays to AWS), the library's workload identity federation, the code behind an external_account credential configuration, exchanges it at Google's Security Token Service through a workload identity pool provider, then calls the IAM Credentials API generateAccessToken method as the configured service account.

- With Google application default credentials (credentials.DetectDefault, which on Cloud Run, GKE or Compute Engine is the attached service account through the metadata server), there's no exchange: the Provider acts as the default credentials' own identity, or impersonates the configured service account with them.

- With a second service account to impersonate, the configured service account impersonates it, and the Provider acts as the second one. Several Fleet servers, each with its own service account, can share one account that holds the Workspace admin role.

- A token request with a subject is domain-wide delegation: the library calls signJwt to have Google sign a JWT assertion as the service account the Provider acts as, with sub set to the user, and exchanges the assertion at Google's OAuth 2.0 token endpoint. No private key leaves Google. Fleet doesn't gate it, Google does: the service account's client ID must be authorized for the scopes under domain-wide delegation in the Google Admin console, and the credentials before it need iam.serviceAccounts.signJwt on it. A request without a subject gets a token as the service account.

- SignJWT has Google sign a JWT as the service account the Provider acts as, through signJwt in the same way, for an integration that has to hand a JWT signed by its service account to someone else.

Every request to Google goes to Google's endpoints, which the server configuration can't change, through the configured HTTP client (tests redirect them with its transport). Only the metadata server is called with the library's own client. Google's refusals are *oauth2.RetrieveError with their HTTP status, and failures on this server (an unreadable token file, AWS or default credentials that can't be loaded or that the platform's credential endpoint refuses) are *LocalError. A network failure on the way to the platform's credential endpoint (the EKS Pod Identity agent, IMDS or the metadata server) isn't: it's returned as the libraries report it, as a failure on the way to Google is, since retrying can succeed with the same configuration.
*/
package google

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/auth"
	"cloud.google.com/go/auth/credentials"
	"cloud.google.com/go/auth/credentials/externalaccount"
	"cloud.google.com/go/auth/credentials/impersonate"
	"cloud.google.com/go/auth/httptransport"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"golang.org/x/oauth2"
)

const (
	// SubjectTokenTypeJWT is the subject token type of an OIDC token such as a projected Kubernetes ServiceAccount token.
	SubjectTokenTypeJWT = "urn:ietf:params:oauth:token-type:jwt" //nolint:gosec // G101 false positive, this is a token type URN
	// SubjectTokenTypeAWS is the subject token type of a signed AWS STS GetCallerIdentity request, which a workload identity pool AWS provider takes.
	SubjectTokenTypeAWS = "urn:ietf:params:aws:token-type:aws4_request" //nolint:gosec // G101 false positive, this is a token type URN

	// TokenTimeout bounds each request of the default HTTP client, well under fleethttp's default, so a slow Google fails a token fetch rather than every caller waiting on it.
	TokenTimeout = 15 * time.Second

	cloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"
	iamCredentialsURL  = "https://iamcredentials.googleapis.com" //nolint:gosec // G101 false positive, this is a URL
	maxResponseBytes   = 1 << 20
	maxErrorBodyBytes  = 512
)

// discardLogger is the library's logger everywhere, so GOOGLE_SDK_GO_LOGGING_LEVEL can't make it log requests with their bearer tokens.
var discardLogger = slog.New(slog.DiscardHandler)

// Config configures a Provider. Exactly one of SubjectToken, AWSCredentials and DefaultCredentials is set.
type Config struct {
	// Audience is the workload identity pool provider, as Google STS takes it: //iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>. It's required with SubjectToken or AWSCredentials, and unused with DefaultCredentials.
	Audience string
	// ServiceAccount is the email of the service account to impersonate. It's required with SubjectToken or AWSCredentials. With DefaultCredentials, empty means acting as the default credentials' own identity.
	ServiceAccount string
	// ImpersonateServiceAccount, if set, is a second service account that ServiceAccount impersonates, which the Provider then acts as.
	ImpersonateServiceAccount string
	// SubjectToken returns the token to exchange at Google STS. It's called before every exchange.
	SubjectToken func(ctx context.Context) (string, error)
	// AWSCredentials, for a workload identity pool AWS provider, sign the AWS STS GetCallerIdentity request that Google STS takes instead of a token. They're retrieved before every exchange.
	AWSCredentials AWSCredentials
	// DefaultCredentials uses Google application default credentials (credentials.DetectDefault), found when the first token source needs them.
	DefaultCredentials bool
	// HTTPClient makes every request to Google. It defaults to a fleethttp client with a timeout of TokenTimeout.
	HTTPClient *http.Client
}

// AWSCredentials are the AWS credentials of the IAM principal Fleet runs as.
type AWSCredentials interface {
	// AWSRegion is the region of the STS endpoint the signed request names, which Google calls.
	AWSRegion() string
	// AWSCredentials retrieves the credentials to sign with. Its errors never include them.
	AWSCredentials(ctx context.Context) (aws.Credentials, error)
}

// LocalError is a failure on this Fleet server rather than at Google: the subject token or the AWS or default credentials couldn't be loaded, or the platform's credential endpoint refused them. A network failure reaching that endpoint isn't one.
type LocalError struct {
	Err error
}

func (e *LocalError) Error() string { return e.Err.Error() }

func (e *LocalError) Unwrap() error { return e.Err }

// local makes err a *LocalError, unless ctx ended, which is the caller's deadline rather than this server's configuration, or err is a network failure, which retrying can fix.
func local(ctx context.Context, err error) error {
	if ctx.Err() != nil || isNetworkError(err) {
		return err
	}
	return &LocalError{Err: err}
}

/*
isNetworkError reports whether err is a request that got no answer: a timeout, a refused or reset connection, or a failed DNS lookup, on the way to the EKS Pod Identity agent, IMDS or the metadata server.

The HTTP client reports each as a *url.Error, and the libraries keep it in the chain: the AWS SDK's credential providers wrap it with %w, in smithy's RequestSendError and OperationError and the retryer's MaxAttemptsError, and Google's metadata client returns it as is, which the library's compute token provider wraps with %w. *net.OpError, *net.DNSError and context.DeadlineExceeded catch a dial, lookup or deadline reported without one. (Not any net.Error: a syscall.Errno is one, so a missing token file would be too.) An answer, such as the agent refusing a pod with no association or the metadata server's 404 for no attached service account, is configuration, and stays local.
*/
func isNetworkError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return true
	}
	if _, ok := errors.AsType[*net.OpError](err); ok {
		return true
	}
	_, ok := errors.AsType[*net.DNSError](err)
	return ok
}

// Provider gets Google access tokens for one service account. The library caches each token until shortly before it expires, and the Provider is safe for concurrent use.
type Provider struct {
	cfg    Config
	client *http.Client

	mu  sync.Mutex
	hop *auth.Credentials
	// sources are the subject-less token providers, one per scope set.
	sources map[string]auth.TokenProvider
}

// New returns a Provider for cfg. It makes no request.
func New(cfg Config) (*Provider, error) {
	sources := 0
	for _, set := range []bool{cfg.SubjectToken != nil, cfg.AWSCredentials != nil, cfg.DefaultCredentials} {
		if set {
			sources++
		}
	}
	switch {
	case sources != 1:
		return nil, errors.New("google: set exactly one of a subject token source, AWS credentials and default credentials")
	case cfg.DefaultCredentials && cfg.Audience != "":
		return nil, errors.New("google: default credentials don't use a workload identity pool provider")
	case !cfg.DefaultCredentials && cfg.Audience == "":
		return nil, errors.New("google: no workload identity pool provider")
	case !cfg.DefaultCredentials && cfg.ServiceAccount == "":
		return nil, errors.New("google: no service account")
	case cfg.ImpersonateServiceAccount != "" && cfg.ServiceAccount == "":
		return nil, errors.New("google: a second service account to impersonate needs a first one")
	}
	base := cfg.HTTPClient
	if base == nil {
		base = fleethttp.NewClient(fleethttp.WithTimeout(TokenTimeout))
	}
	transport := base.Transport
	if transport == nil {
		// What http.Client falls back to, with fleethttp's network checks.
		transport = fleethttp.NewTransport()
	}
	client := *base
	client.Transport = &refusalRecorder{base: transport}
	return &Provider{cfg: cfg, client: &client, sources: map[string]auth.TokenProvider{}}, nil
}

// ServiceAccount is the email of the service account the Provider acts as: the impersonated one, if any. It's empty when the Provider acts as the default credentials' own identity.
func (p *Provider) ServiceAccount() string {
	if p.cfg.ImpersonateServiceAccount != "" {
		return p.cfg.ImpersonateServiceAccount
	}
	return p.cfg.ServiceAccount
}

// TokenSource returns a token source for scopes, as the service account the Provider acts as or, with a subject, as that Workspace user through domain-wide delegation. Without a subject, token sources for the same scopes share their cached token; with one, each token source has its own, so nothing is kept per user. ctx bounds the token source's requests and how long its Token waits, so get a token source for each use and don't keep it past ctx.
func (p *Provider) TokenSource(ctx context.Context, scopes []string, subject string) (oauth2.TokenSource, error) {
	if len(scopes) == 0 {
		return nil, errors.New("google: no scopes")
	}
	scopes = slices.Clone(scopes)
	key := strings.Join(scopes, " ")
	p.mu.Lock()
	defer p.mu.Unlock()
	var tp auth.TokenProvider
	var err error
	if subject != "" {
		tp, err = p.impersonatedTokens(subject, scopes)
	} else if tp = p.sources[key]; tp == nil {
		if tp, err = p.serviceAccountTokens(scopes); err == nil {
			p.sources[key] = tp
		}
	}
	if err != nil {
		return nil, err
	}
	return &source{ctx: ctx, tp: tp, describe: p.describer(subject != "")}, nil
}

/*
SignJWT has Google sign a JWT with claims as the service account the Provider acts as, with the IAM Credentials signJwt method, authenticated by the hop credentials, so no private key leaves Google. The credentials before that service account need iam.serviceAccounts.signJwt on it, as for domain-wide delegation. Google signs with RS256 and one of the service account's Google-managed keys, whose ID is the JWT's kid. ctx bounds the request and how long SignJWT waits for the hop's token, as for a token source.

Google's refusals are *oauth2.RetrieveError with their HTTP status, as for a token.
*/
func (p *Provider) SignJWT(ctx context.Context, claims map[string]any) (string, error) {
	target := p.ServiceAccount()
	if target == "" {
		return "", &LocalError{Err: errors.New("google: a JWT is signed as the profile's service account, so with default credentials it needs service_account")}
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("google: encode the JWT claims: %w", err)
	}
	body, err := json.Marshal(map[string]string{"payload": string(payload)})
	if err != nil {
		return "", fmt.Errorf("google: encode the signJwt request: %w", err)
	}
	p.mu.Lock()
	hop, err := p.hopCredentials()
	p.mu.Unlock()
	if err != nil {
		return "", err
	}
	client, err := httptransport.NewClient(&httptransport.Options{Credentials: hop, BaseRoundTripper: p.client.Transport, Logger: discardLogger})
	if err != nil {
		return "", fmt.Errorf("google: %w", err)
	}
	client.Timeout = p.client.Timeout

	rec := &refusal{}
	ctx = context.WithValue(ctx, refusalKey{}, rec)
	type result struct {
		jwt string
		err error
	}
	done := make(chan result, 1)
	// As in source.Token, the hop's token is refreshed behind the library's lock, so SignJWT returns at ctx's end rather than waiting on another caller's request.
	go func() {
		signed, err := signJWT(ctx, client, target, body)
		done <- result{jwt: signed, err: err}
	}()
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		return "", fmt.Errorf("google: %w", context.Cause(ctx))
	}
	if r.err != nil {
		if refused := rec.describe(p.describer(false)); refused != nil {
			return "", refused
		}
		return "", r.err
	}
	return r.jwt, nil
}

// errRefused is a signJwt answer that isn't a success, which the refusal recorder has kept with its status.
var errRefused = errors.New("google: signJwt refused")

// signJWT calls the IAM Credentials signJwt method for target with client.
func signJWT(ctx context.Context, client *http.Client, target string, body []byte) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, iamCredentialsURL+"/v1/projects/-/serviceAccounts/"+url.PathEscape(target)+":signJwt", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("google: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("google: sign a JWT: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", errRefused
	}
	var answer struct {
		SignedJWT string `json:"signedJwt"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&answer); err != nil || answer.SignedJWT == "" {
		return "", errors.New("google: signJwt answered without a signed JWT")
	}
	return answer.SignedJWT, nil
}

// serviceAccountTokens gets tokens as the service account the Provider acts as. A federated Provider with one service account exchanges the subject token at STS and calls generateAccessToken for it, as an external_account credential configuration with service_account_impersonation_url does.
func (p *Provider) serviceAccountTokens(scopes []string) (auth.TokenProvider, error) {
	switch {
	case p.cfg.ImpersonateServiceAccount != "" || (p.cfg.DefaultCredentials && p.cfg.ServiceAccount != ""):
		return p.impersonatedTokens("", scopes)
	case p.cfg.DefaultCredentials:
		creds, err := p.defaultCredentials(scopes)
		if err != nil {
			return nil, err
		}
		return creds.TokenProvider, nil
	}
	creds, err := externalaccount.NewCredentials(p.federated(scopes, p.cfg.ServiceAccount))
	if err != nil {
		return nil, fmt.Errorf("google: %w", err)
	}
	return creds.TokenProvider, nil
}

// impersonatedTokens gets tokens for the service account the Provider acts as, or with a subject for that Workspace user through domain-wide delegation, with the library's impersonation, authenticated by the hop credentials.
func (p *Provider) impersonatedTokens(subject string, scopes []string) (auth.TokenProvider, error) {
	if p.ServiceAccount() == "" {
		return nil, &LocalError{Err: errors.New("google: domain-wide delegation signs as the profile's service account, so with default credentials it needs service_account")}
	}
	hop, err := p.hopCredentials()
	if err != nil {
		return nil, err
	}
	creds, err := p.impersonate(hop, p.ServiceAccount(), subject, scopes)
	if err != nil {
		return nil, err
	}
	return creds.TokenProvider, nil
}

// hopCredentials are what the last hop calls IAM Credentials with, shared by every scope set and subject: a token as ServiceAccount when there's a second service account to impersonate, otherwise the federated token or the default credentials themselves.
func (p *Provider) hopCredentials() (*auth.Credentials, error) {
	if p.hop != nil {
		return p.hop, nil
	}
	scopes := []string{cloudPlatformScope}
	first := ""
	if p.cfg.ImpersonateServiceAccount != "" {
		first = p.cfg.ServiceAccount
	}
	var hop *auth.Credentials
	var err error
	switch {
	case !p.cfg.DefaultCredentials:
		if hop, err = externalaccount.NewCredentials(p.federated(scopes, first)); err != nil {
			return nil, fmt.Errorf("google: %w", err)
		}
	case first != "":
		if hop, err = p.defaultCredentials(scopes); err == nil {
			hop, err = p.impersonate(hop, first, "", scopes)
		}
	default:
		hop, err = p.defaultCredentials(scopes)
	}
	if err != nil {
		return nil, err
	}
	p.hop = hop
	return hop, nil
}

// impersonate gets credentials for target, or with a subject for that Workspace user, with the library's impersonation, authenticated by base.
func (p *Provider) impersonate(base *auth.Credentials, target, subject string, scopes []string) (*auth.Credentials, error) {
	client, err := httptransport.NewClient(&httptransport.Options{Credentials: base, BaseRoundTripper: p.client.Transport, Logger: discardLogger})
	if err != nil {
		return nil, fmt.Errorf("google: %w", err)
	}
	client.Timeout = p.client.Timeout
	creds, err := impersonate.NewCredentials(&impersonate.CredentialsOptions{
		TargetPrincipal: target,
		Scopes:          scopes,
		Subject:         subject,
		Client:          client,
		Logger:          discardLogger,
	})
	if err != nil {
		return nil, fmt.Errorf("google: %w", err)
	}
	return creds, nil
}

// federated returns the library's options for exchanging the subject token or the signed AWS request at STS, then, if serviceAccount is set, calling generateAccessToken for it.
func (p *Provider) federated(scopes []string, serviceAccount string) *externalaccount.Options {
	opts := &externalaccount.Options{
		Audience: p.cfg.Audience,
		Scopes:   scopes,
		Client:   p.client,
		Logger:   discardLogger,
	}
	if serviceAccount != "" {
		opts.ServiceAccountImpersonationURL = iamCredentialsURL + "/v1/projects/-/serviceAccounts/" + serviceAccount + ":generateAccessToken"
	}
	if p.cfg.AWSCredentials != nil {
		opts.SubjectTokenType = SubjectTokenTypeAWS
		opts.AwsSecurityCredentialsProvider = awsCredentials{p.cfg.AWSCredentials}
	} else {
		opts.SubjectTokenType = SubjectTokenTypeJWT
		opts.SubjectTokenProvider = subjectTokens(p.cfg.SubjectToken)
	}
	return opts
}

// defaultCredentials are the Google application default credentials for scopes.
func (p *Provider) defaultCredentials(scopes []string) (*auth.Credentials, error) {
	creds, err := credentials.DetectDefault(&credentials.DetectOptions{Scopes: scopes, Client: p.client, Logger: discardLogger})
	if err != nil {
		return nil, &LocalError{Err: fmt.Errorf("google: find the application default credentials: %w", err)}
	}
	return auth.NewCredentials(&auth.CredentialsOptions{TokenProvider: defaultTokens{creds.TokenProvider}}), nil
}

// defaultTokens are the default credentials' tokens. A failure is local unless the request that failed went to Google: the metadata server is this server's platform, but a credentials file's token endpoint is Google's.
type defaultTokens struct {
	tp auth.TokenProvider
}

func (d defaultTokens) Token(ctx context.Context) (*auth.Token, error) {
	tok, err := d.tp.Token(ctx)
	if err != nil && !reachedGoogle(err) {
		return nil, local(ctx, err)
	}
	return tok, err
}

// reachedGoogle reports whether err is from a request to one of Google's endpoints.
func reachedGoogle(err error) bool {
	urlErr, ok := errors.AsType[*url.Error](err)
	if !ok {
		return false
	}
	u, parseErr := url.Parse(urlErr.URL)
	return parseErr == nil && strings.HasSuffix(u.Hostname(), ".googleapis.com")
}

// subjectTokens is the library's subject token provider: the configured source, read for every exchange. It notes the token's claims for the error if STS refuses it.
type subjectTokens func(ctx context.Context) (string, error)

func (f subjectTokens) SubjectToken(ctx context.Context, _ *externalaccount.RequestOptions) (string, error) {
	token, err := f(ctx)
	if err != nil {
		return "", local(ctx, err)
	}
	if rec, ok := ctx.Value(refusalKey{}).(*refusal); ok {
		rec.mu.Lock()
		rec.claims = tokenClaims(token)
		rec.mu.Unlock()
	}
	return token, nil
}

// tokenClaims describes a JWT's iss, aud, sub and exp, so a token for the wrong audience or from the wrong issuer is obvious when STS refuses it. It never includes the token or its signature.
func tokenClaims(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "the subject token isn't a JWT"
	}
	var claims struct {
		Iss string          `json:"iss"`
		Aud json.RawMessage `json:"aud"`
		Sub string          `json:"sub"`
		Exp *float64        `json:"exp"`
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil || json.Unmarshal(payload, &claims) != nil {
		return "the subject token's claims can't be read"
	}
	aud, exp := "none", "none"
	if len(claims.Aud) > 0 {
		aud = string(claims.Aud)
	}
	if claims.Exp != nil {
		exp = time.Unix(int64(*claims.Exp), 0).UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf("the subject token has iss %q, aud %s, sub %q, exp %s", claims.Iss, aud, claims.Sub, exp)
}

// awsCredentials is the library's AWS security credentials provider: the configured AWS credentials, retrieved for every exchange.
type awsCredentials struct {
	src AWSCredentials
}

func (a awsCredentials) AwsRegion(context.Context, *externalaccount.RequestOptions) (string, error) {
	return a.src.AWSRegion(), nil
}

func (a awsCredentials) AwsSecurityCredentials(ctx context.Context, _ *externalaccount.RequestOptions) (*externalaccount.AwsSecurityCredentials, error) {
	creds, err := a.src.AWSCredentials(ctx)
	if err != nil {
		return nil, local(ctx, err)
	}
	return &externalaccount.AwsSecurityCredentials{AccessKeyID: creds.AccessKeyID, SecretAccessKey: creds.SecretAccessKey, SessionToken: creds.SessionToken}, nil
}

// describer names the step of a refused request, for its error. It names service accounts by their place in the profile rather than by email, and never names the user, since an integration's error can reach users who can't see the server configuration.
func (p *Provider) describer(delegated bool) func(*http.Request) string {
	return func(req *http.Request) string {
		switch {
		case req.URL.Host == "sts.googleapis.com" && p.cfg.AWSCredentials != nil:
			return "exchange the AWS credentials at Google STS"
		case req.URL.Host == "sts.googleapis.com":
			return "exchange the subject token at Google STS"
		case strings.HasSuffix(req.URL.Path, ":generateAccessToken"):
			return "get an access token as " + p.role(req)
		case strings.HasSuffix(req.URL.Path, ":signJwt") && delegated:
			return "sign the delegation assertion as " + p.role(req)
		case strings.HasSuffix(req.URL.Path, ":signJwt"):
			return "sign a JWT as " + p.role(req)
		case req.URL.Host == "oauth2.googleapis.com" && delegated:
			return "get a delegated access token for the user"
		case p.cfg.DefaultCredentials:
			return "get an access token with the application default credentials"
		}
		return "get a Google access token"
	}
}

// role is the profile's name for the service account an IAM Credentials request names in its path, .../serviceAccounts/<email>:<method>.
func (p *Provider) role(req *http.Request) string {
	_, rest, _ := strings.Cut(req.URL.Path, "/serviceAccounts/")
	email, _, _ := strings.Cut(rest, ":")
	if p.cfg.ImpersonateServiceAccount != "" && email == p.cfg.ServiceAccount {
		return "service_account, the first of the two"
	}
	return "the profile's service account"
}

type source struct {
	ctx      context.Context
	tp       auth.TokenProvider
	describe func(*http.Request) string
}

/*
Token gets a token from the library under the token source's context, and returns when that context ends even while the library is still waiting on another caller's request: the library refreshes a token behind a lock, so without this one slow request to Google would hold every caller past its own deadline. The library's call goes on until the request it waits for ends, bounded by that caller's context or the HTTP client's timeout, then fails at once on this context.

The library reports Google's refusals as text, so the refusal is taken from the response itself and returned as an *oauth2.RetrieveError, as the oauth2 package returns, so callers can tell an outage from a misconfiguration by its status. A refused subject token's claims are in the error.
*/
func (s *source) Token() (*oauth2.Token, error) {
	rec := &refusal{}
	ctx := context.WithValue(s.ctx, refusalKey{}, rec)
	type result struct {
		tok *auth.Token
		err error
	}
	done := make(chan result, 1)
	go func() {
		tok, err := s.tp.Token(ctx)
		done <- result{tok: tok, err: err}
	}()
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		return nil, fmt.Errorf("google: %w", context.Cause(ctx))
	}
	if r.err != nil {
		if refused := rec.describe(s.describe); refused != nil {
			return nil, refused
		}
		return nil, r.err
	}
	return &oauth2.Token{AccessToken: r.tok.Value, TokenType: r.tok.Type, Expiry: r.tok.Expiry}, nil
}

type refusalKey struct{}

// refusal holds the last error response to a token request, and the claims of the last subject token sent.
type refusal struct {
	mu     sync.Mutex
	req    *http.Request
	err    *oauth2.RetrieveError
	claims string
}

func (r *refusal) get() (*http.Request, string, *oauth2.RetrieveError) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.req, r.claims, r.err
}

// describe returns the recorded refusal, named by the step describe gives its request, with a refused subject token's claims, or nil when nothing was refused.
func (r *refusal) describe(describe func(*http.Request) string) error {
	req, claims, retrieveErr := r.get()
	if retrieveErr == nil || req == nil {
		return nil
	}
	step := describe(req)
	if req.URL.Host == "sts.googleapis.com" && claims != "" {
		step += " (" + claims + ")"
	}
	return fmt.Errorf("%s: %w", step, retrieveErr)
}

// refusalRecorder notes each error response in the refusal its request's context carries. Its body is cut to a few hundred bytes, so an error message stays readable.
type refusalRecorder struct {
	base http.RoundTripper
}

func (t *refusalRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	rec, ok := req.Context().Value(refusalKey{}).(*refusal)
	if err != nil || !ok || (resp.StatusCode >= 200 && resp.StatusCode <= 299) {
		return resp, err
	}
	body, err := readAndRestore(resp)
	if err != nil {
		return nil, err
	}
	retrieveErr := &oauth2.RetrieveError{Response: resp, Body: body[:min(len(body), maxErrorBodyBytes)]}
	// OAuth endpoints answer {"error": "...", "error_description": "..."}, Google APIs {"error": {"status": "...", "message": "..."}}.
	var oauthErr struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	var apiErr struct {
		Error struct {
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &oauthErr) == nil && oauthErr.Error != "" {
		retrieveErr.ErrorCode, retrieveErr.ErrorDescription = oauthErr.Error, oauthErr.Description
	} else if json.Unmarshal(body, &apiErr) == nil && apiErr.Error.Status != "" {
		retrieveErr.ErrorCode, retrieveErr.ErrorDescription = apiErr.Error.Status, apiErr.Error.Message
	}
	rec.mu.Lock()
	rec.req, rec.err = req, retrieveErr
	rec.mu.Unlock()
	return resp, nil
}

// readAndRestore reads resp's body, at most maxResponseBytes of it, and puts it back for the library to read.
func readAndRestore(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return body, nil
}
