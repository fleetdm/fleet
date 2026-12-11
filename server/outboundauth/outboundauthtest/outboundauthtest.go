/*
Package outboundauthtest fakes what outbound identity talks to, for tests and dev mocks: a platform that issues subject tokens (a token file, as the kubelet writes it), Google's Security Token Service (including its AWS provider's signed GetCallerIdentity requests), IAM Credentials API and OAuth 2.0 token endpoint, and the Google Cloud metadata server that gives application default credentials.

The fakes check the shape of each request and that each step carries the token the previous one issued, but sign nothing: their JWTs have an empty or dummy signature, which outboundauth doesn't check either (the real targets do).
*/
package outboundauthtest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/outboundauth/google"
)

// Defaults the fakes and the documents they write use.
const (
	// Issuer is the subject tokens' issuer, shaped like an EKS cluster's.
	Issuer = "https://oidc.eks.us-east-1.amazonaws.com/id/EXAMPLE"
	// Subject is the subject tokens' sub, a Kubernetes ServiceAccount.
	Subject = "system:serviceaccount:fleet:fleet"
	// Provider is the workload identity pool provider the Google fake accepts, as STS takes it.
	Provider = "//iam.googleapis.com/projects/123456789/locations/global/workloadIdentityPools/fleet/providers/eks"
	// Audience is the subject tokens' aud: the provider's default allowed audience.
	Audience = "https:" + Provider
	// ServiceAccount is a service account to impersonate.
	ServiceAccount = "fleet@example-project.iam.gserviceaccount.com"
	// DefaultServiceAccount is the metadata server's service account, as attached to a Cloud Run service.
	DefaultServiceAccount = "fleet-run@example-project.iam.gserviceaccount.com"
)

// JWT returns an unsigned JWT with the claims, base64url-encoded as a real one is.
func JWT(claims map[string]any) string {
	enc := base64.RawURLEncoding
	b, err := json.Marshal(claims)
	if err != nil {
		panic(err)
	}
	return enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT","kid":"fake"}`)) + "." + enc.EncodeToString(b) + ".c2lnbmF0dXJl"
}

// SubjectClaims are claims shaped like a projected Kubernetes ServiceAccount token, issued now for an hour.
func SubjectClaims() map[string]any {
	now := time.Now()
	return map[string]any{
		"iss": Issuer, "sub": Subject, "aud": []string{Audience},
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		"kubernetes.io": map[string]any{"namespace": "fleet", "serviceaccount": map[string]any{"name": "fleet"}},
	}
}

// TokenDir is a directory with a token file in it, which WriteToken replaces the way the kubelet rotates a projected token (a new ..data directory, swapped in by renaming a symlink).
type TokenDir struct {
	t   testing.TB
	dir string
	n   int
}

// NewTokenDir makes a token directory in the test's temporary directory and writes a token with SubjectClaims to it.
func NewTokenDir(t testing.TB) *TokenDir {
	t.Helper()
	d := &TokenDir{t: t, dir: t.TempDir()}
	d.WriteToken(JWT(SubjectClaims()))
	return d
}

// Path is the token file's path, as a profile's credential_source.file names it.
func (d *TokenDir) Path() string {
	return filepath.Join(d.dir, "token")
}

// WriteToken replaces the token file's contents, atomically.
func (d *TokenDir) WriteToken(token string) {
	d.t.Helper()
	d.n++
	data := fmt.Sprintf("..%d", d.n)
	if err := os.Mkdir(filepath.Join(d.dir, data), 0o700); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.dir, data, "token"), []byte(token+"\n"), 0o600); err != nil {
		d.t.Fatal(err)
	}
	tmp := filepath.Join(d.dir, "..data_tmp")
	if err := os.Symlink(data, tmp); err != nil {
		d.t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(d.dir, "..data")); err != nil {
		d.t.Fatal(err)
	}
	if d.n == 1 {
		if err := os.Symlink(filepath.Join("..data", "token"), d.Path()); err != nil {
			d.t.Fatal(err)
		}
	}
}

// GoogleDocument returns an outbound_identity document with one google profile, google, that reads its subject token from tokenFile, and binds it to bindings.
func GoogleDocument(tokenFile string, bindings ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `version: 1
profiles:
  google:
    type: google
    credential_source:
      type: file
      file: %s
    google:
      workload_identity_provider: %s
      service_account: %s
`, tokenFile, Provider, ServiceAccount)
	if len(bindings) > 0 {
		b.WriteString("bindings:\n")
		for _, binding := range bindings {
			fmt.Fprintf(&b, "  %s: google\n", binding)
		}
	}
	return b.String()
}

// Claims are the claims of a JWT the Google fake signed with signJwt.
type Claims struct {
	Iss   string `json:"iss"`
	Sub   string `json:"sub"`
	Scope string `json:"scope"`
	Aud   string `json:"aud"`
	Iat   int64  `json:"iat"`
	Exp   int64  `json:"exp"`
	Jti   string `json:"jti"`
	// HasSub is whether the claims have a sub at all.
	HasSub bool `json:"-"`
}

/*
Google fakes sts.googleapis.com/v1/token, iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/<email>:generateAccessToken and :signJwt, and oauth2.googleapis.com/token, telling them apart by the request's Host, so GoogleServer.HTTPClient can send Google's requests to it unchanged.

Its STS accepts a subject token for Provider whose claims have Issuer and Audience, or a signed AWS GetCallerIdentity request shaped as Google's AWS provider takes it, unless AnySubjectToken is set. Its access tokens name what they're for ("sa:<email>:<scopes>-<n>" and "delegated:<user>:<scopes>-<n>"), so a fake API behind it can check them.
*/
type Google struct {
	// AnySubjectToken makes the STS accept any subject token, as a dev mock does.
	AnySubjectToken bool
	// TokenLifetime is how long the tokens it issues last. Zero means an hour. Google's library refreshes a token in the background in its last 225 seconds and in the foreground once it has expired.
	TokenLifetime time.Duration

	mu            sync.Mutex
	calls         []string
	signed        []Claims
	subjectTokens []string
	awsCallers    []AWSCaller
	failures      map[string]failure
	delays        map[string]time.Duration
	grants        map[string]bool
	n             int
}

type failure struct {
	status int
	body   string
}

// GoogleServer is a Google fake served by an httptest.Server.
type GoogleServer struct {
	*Google
	*httptest.Server
}

// NewGoogleServer starts a Google fake and stops it when the test ends.
func NewGoogleServer(t testing.TB) *GoogleServer {
	t.Helper()
	f := &Google{}
	s := &GoogleServer{Google: f, Server: httptest.NewServer(f)}
	t.Cleanup(s.Close)
	return s
}

// HTTPClient returns a client that sends requests for Google's hosts to the server, keeping their Host, and refuses any other host.
func (s *GoogleServer) HTTPClient() *http.Client {
	target, err := url.Parse(s.URL)
	if err != nil {
		panic(err)
	}
	client := fleethttp.NewClient(fleethttp.WithNoTimeout())
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(req.URL.Hostname(), ".googleapis.com") {
			return nil, fmt.Errorf("outboundauthtest: request to %s, not Google", req.URL.Host)
		}
		req = req.Clone(req.Context())
		req.Host = req.URL.Host
		req.URL.Scheme, req.URL.Host = target.Scheme, target.Host
		return s.Client().Transport.RoundTrip(req)
	})
	return client
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// Fail makes requests to the step ("sts", "generateAccessToken", "signJwt" or "token") fail with status and body. A status of 0 clears it.
func (f *Google) Fail(step string, status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if status == 0 {
		delete(f.failures, step)
		return
	}
	if f.failures == nil {
		f.failures = make(map[string]failure)
	}
	f.failures[step] = failure{status: status, body: body}
}

// Delay makes requests to the step wait d before they're answered, or until the client gives up. Zero clears it.
func (f *Google) Delay(step string, d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.delays == nil {
		f.delays = make(map[string]time.Duration)
	}
	f.delays[step] = d
}

// Calls returns the steps requested so far, such as "sts" or "generateAccessToken fleet@example.iam.gserviceaccount.com".
func (f *Google) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// SubjectTokens returns the subject token of every exchange the STS was asked for, in order.
func (f *Google) SubjectTokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.subjectTokens...)
}

// AWSCaller is what the STS saw in a signed AWS GetCallerIdentity request. It can't check the signature, which only AWS can.
type AWSCaller struct {
	// Region is the region of the STS endpoint the request names, which its signature's scope names too.
	Region string
	// AccessKeyID is the access key the request is signed with.
	AccessKeyID string
	// SessionToken is whether the request carried a session token, as temporary credentials need.
	SessionToken bool
}

// AWSCallers returns the AWS requests of every AWS exchange the STS accepted, in order.
func (f *Google) AWSCallers() []AWSCaller {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]AWSCaller(nil), f.awsCallers...)
}

// Signed returns the claims of every JWT signJwt signed.
func (f *Google) Signed() []Claims {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Claims(nil), f.signed...)
}

func (f *Google) lifetime() time.Duration {
	if f.TokenLifetime == 0 {
		return time.Hour
	}
	return f.TokenLifetime
}

func (f *Google) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	path := r.URL.EscapedPath()
	switch {
	case r.Host == "sts.googleapis.com" && path == "/v1/token":
		f.sts(w, r)
	case r.Host == "iamcredentials.googleapis.com" && strings.HasPrefix(path, "/v1/projects/-/serviceAccounts/"):
		rest, err := url.PathUnescape(strings.TrimPrefix(path, "/v1/projects/-/serviceAccounts/"))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, apiError("INVALID_ARGUMENT", "bad path"))
			return
		}
		email, method, ok := strings.Cut(rest, ":")
		if !ok {
			writeJSON(w, http.StatusNotFound, apiError("NOT_FOUND", "unknown method"))
			return
		}
		switch method {
		case "generateAccessToken":
			f.generateAccessToken(w, r, email)
		case "signJwt":
			f.signJwt(w, r, email)
		default:
			writeJSON(w, http.StatusNotFound, apiError("NOT_FOUND", "unknown method"))
		}
	case r.Host == "oauth2.googleapis.com" && path == "/token":
		f.token(w, r)
	default:
		http.NotFound(w, r)
	}
}

// record notes the call, waits for a delay set for its step, and reports a failure set for it. A request whose client gave up while it waited is reported as failed.
func (f *Google) record(w http.ResponseWriter, r *http.Request, step, call string) bool {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	delay := f.delays[step]
	f.mu.Unlock()
	if delay > 0 {
		// The server only notices that the client gave up once the request's body has been read.
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return true
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if fail, ok := f.failures[step]; ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(fail.status)
		_, _ = w.Write([]byte(fail.body))
		return true
	}
	return false
}

func (f *Google) next(prefix string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	return fmt.Sprintf("%s-%d", prefix, f.n)
}

// subjectTokenRefusal is why Google would refuse a subject token for the fake's pool provider, or "" if it wouldn't: Google checks its issuer, audience and expiry (after its signature, which the fake doesn't check).
func subjectTokenRefusal(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "The subject token is not a JWT."
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "The subject token is not a JWT."
	}
	var claims struct {
		Iss string `json:"iss"`
		Aud any    `json:"aud"`
		Exp int64  `json:"exp"`
	}
	switch {
	case json.Unmarshal(b, &claims) != nil:
		return "The subject token is not a JWT."
	case claims.Exp < time.Now().Unix():
		return "The ID Token has expired."
	case claims.Iss != Issuer:
		return "The issuer in ID Token does not match the expected issuer."
	}
	switch aud := claims.Aud.(type) {
	case string:
		if aud == Audience {
			return ""
		}
	case []any:
		if slices.Contains(aud, any(Audience)) {
			return ""
		}
	}
	return "The audience in ID Token does not match the expected audience."
}

var awsSTSHostRegexp = regexp.MustCompile(`^sts\.([a-z0-9-]+)\.amazonaws\.com$`)

// awsCaller checks a subject token of type SubjectTokenTypeAWS as Google does before replaying it to AWS: the URL-encoded JSON of a POST to a regional STS GetCallerIdentity URL, SigV4-signed for that region with the provider as its x-goog-cloud-target-resource.
func awsCaller(token string) (AWSCaller, error) {
	decoded, err := url.QueryUnescape(token)
	if err != nil {
		return AWSCaller{}, errors.New("not URL-encoded")
	}
	var req struct {
		URL     string `json:"url"`
		Method  string `json:"method"`
		Headers []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"headers"`
	}
	if err := json.Unmarshal([]byte(decoded), &req); err != nil {
		return AWSCaller{}, errors.New("not a JSON request")
	}
	headers := http.Header{}
	for _, h := range req.Headers {
		headers.Add(h.Key, h.Value)
	}
	u, err := url.Parse(req.URL)
	if err != nil {
		return AWSCaller{}, errors.New("bad url")
	}
	host := awsSTSHostRegexp.FindStringSubmatch(u.Host)
	// The fields of the Authorization header: AWS4-HMAC-SHA256 Credential=<key>/<date>/<region>/sts/aws4_request, SignedHeaders=<a;b>, Signature=<hex>.
	fields := map[string]string{}
	auth, signed := strings.CutPrefix(headers.Get("Authorization"), "AWS4-HMAC-SHA256 ")
	for field := range strings.SplitSeq(auth, ", ") {
		k, v, _ := strings.Cut(field, "=")
		fields[k] = v
	}
	credential := strings.Split(fields["Credential"], "/")
	signedHeaders := strings.Split(fields["SignedHeaders"], ";")
	sessionToken := headers.Get("X-Amz-Security-Token") != ""
	switch {
	case req.Method != http.MethodPost:
		return AWSCaller{}, errors.New("method must be POST")
	case u.Scheme != "https" || host == nil || u.Path != "" || u.RawQuery != "Action=GetCallerIdentity&Version=2011-06-15":
		return AWSCaller{}, fmt.Errorf("url %q isn't a regional STS GetCallerIdentity URL", req.URL)
	case headers.Get("Host") != u.Host:
		return AWSCaller{}, errors.New("host header must be the url's host")
	case !signed || len(credential) != 5 || fields["Signature"] == "":
		return AWSCaller{}, errors.New("not SigV4-signed")
	case credential[2] != host[1] || credential[3] != "sts" || credential[4] != "aws4_request":
		return AWSCaller{}, fmt.Errorf("signed for %s/%s, not %s/sts", credential[2], credential[3], host[1])
	case headers.Get("X-Amz-Date") == "":
		return AWSCaller{}, errors.New("no x-amz-date")
	case headers.Get("X-Goog-Cloud-Target-Resource") != Provider:
		return AWSCaller{}, errors.New("x-goog-cloud-target-resource isn't the provider")
	case !slices.Contains(signedHeaders, "x-goog-cloud-target-resource") || !slices.Contains(signedHeaders, "host"):
		return AWSCaller{}, errors.New("the host and x-goog-cloud-target-resource headers must be signed")
	case sessionToken && !slices.Contains(signedHeaders, "x-amz-security-token"):
		return AWSCaller{}, errors.New("the session token must be signed")
	}
	return AWSCaller{Region: host[1], AccessKeyID: credential[0], SessionToken: sessionToken}, nil
}

func (f *Google) sts(w http.ResponseWriter, r *http.Request) {
	if f.record(w, r, "sts", "sts") {
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_request", err.Error()))
		return
	}
	subjectToken := r.PostForm.Get("subject_token")
	f.mu.Lock()
	f.subjectTokens = append(f.subjectTokens, subjectToken)
	f.mu.Unlock()
	tokenType := r.PostForm.Get("subject_token_type")
	var awsErr error
	if tokenType == google.SubjectTokenTypeAWS && !f.AnySubjectToken {
		var c AWSCaller
		if c, awsErr = awsCaller(subjectToken); awsErr == nil {
			f.mu.Lock()
			f.awsCallers = append(f.awsCallers, c)
			f.mu.Unlock()
		}
	}
	switch {
	case r.PostForm.Get("grant_type") != "urn:ietf:params:oauth:grant-type:token-exchange":
		writeJSON(w, http.StatusBadRequest, oauthError("unsupported_grant_type", "expected a token exchange"))
	case r.PostForm.Get("audience") != Provider:
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_target", "unknown audience"))
	case (tokenType != google.SubjectTokenTypeJWT && tokenType != google.SubjectTokenTypeAWS) || r.PostForm.Get("requested_token_type") != "urn:ietf:params:oauth:token-type:access_token":
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_request", "expected a JWT or AWS subject token and an access token"))
	case subjectToken == "":
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_request", "no subject token"))
	case awsErr != nil:
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_grant", "The AWS request is invalid: "+awsErr.Error()))
	case tokenType == google.SubjectTokenTypeJWT && !f.AnySubjectToken && subjectTokenRefusal(subjectToken) != "":
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_grant", subjectTokenRefusal(subjectToken)))
	default:
		writeJSON(w, http.StatusOK, map[string]any{ //nolint:gosec // G101 false positive, a fake STS response with a generated test token
			"access_token": f.next("federated"), "issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
			"token_type": "Bearer", "expires_in": int(f.lifetime() / time.Second),
		})
	}
}

// caller is who an IAM Credentials request authenticates as: "federated" for a token the STS issued, the service account's email for one generateAccessToken issued, or "" for anything else.
func caller(r *http.Request) string {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if strings.HasPrefix(token, "federated-") {
		return "federated"
	}
	if rest, ok := strings.CutPrefix(token, "sa:"); ok {
		email, _, _ := strings.Cut(rest, ":")
		return email
	}
	return ""
}

// Grant lets the service account caller impersonate target, as iam.serviceAccounts.getAccessToken and signJwt on target would. The federated principal may impersonate any service account.
func (f *Google) Grant(caller, target string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.grants == nil {
		f.grants = make(map[string]bool)
	}
	f.grants[caller+" "+target] = true
}

// allowed reports whether a request may act on the service account target, and the call to record: a service account caller is named in it.
func (f *Google) allowed(r *http.Request, method, target string) (string, int) {
	c := caller(r)
	call := method + " " + target
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case c == "federated":
		return call, 0
	case c == "":
		return call, http.StatusUnauthorized
	case !f.grants[c+" "+target]:
		return call + " as " + c, http.StatusForbidden
	}
	return call + " as " + c, 0
}

func (f *Google) generateAccessToken(w http.ResponseWriter, r *http.Request, email string) {
	call, denied := f.allowed(r, "generateAccessToken", email)
	if f.record(w, r, "generateAccessToken", call) {
		return
	}
	var body struct {
		Scope    []string `json:"scope"`
		Lifetime string   `json:"lifetime"`
	}
	switch {
	case denied == http.StatusUnauthorized:
		writeJSON(w, http.StatusUnauthorized, apiError("UNAUTHENTICATED", "expected a federated or service account token"))
	case denied == http.StatusForbidden:
		writeJSON(w, http.StatusForbidden, apiError("PERMISSION_DENIED", "Permission 'iam.serviceAccounts.getAccessToken' denied on resource (or it may not exist)."))
	case json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Scope) == 0:
		writeJSON(w, http.StatusBadRequest, apiError("INVALID_ARGUMENT", "expected scopes"))
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"accessToken": f.next("sa:" + email + ":" + strings.Join(body.Scope, ",")),
			"expireTime":  time.Now().Add(f.lifetime()).UTC().Format(time.RFC3339),
		})
	}
}

func (f *Google) signJwt(w http.ResponseWriter, r *http.Request, email string) {
	call, denied := f.allowed(r, "signJwt", email)
	if f.record(w, r, "signJwt", call) {
		return
	}
	var body struct {
		Payload string `json:"payload"`
	}
	var claims Claims
	switch {
	case denied == http.StatusUnauthorized:
		writeJSON(w, http.StatusUnauthorized, apiError("UNAUTHENTICATED", "expected a federated or service account token"))
	case denied == http.StatusForbidden:
		writeJSON(w, http.StatusForbidden, apiError("PERMISSION_DENIED", "Permission 'iam.serviceAccounts.getAccessToken' denied on resource (or it may not exist)."))
	case json.NewDecoder(r.Body).Decode(&body) != nil || json.Unmarshal([]byte(body.Payload), &claims) != nil:
		writeJSON(w, http.StatusBadRequest, apiError("INVALID_ARGUMENT", "expected a JSON payload"))
	case claims.Iss != email:
		writeJSON(w, http.StatusBadRequest, apiError("INVALID_ARGUMENT", "iss must be the service account"))
	default:
		var fields map[string]json.RawMessage
		_ = json.Unmarshal([]byte(body.Payload), &fields)
		_, claims.HasSub = fields["sub"]
		f.mu.Lock()
		f.signed = append(f.signed, claims)
		f.mu.Unlock()
		// Signed with RS256 and a Google-managed key, named by kid. The fake's signature is a placeholder nothing checks.
		enc := base64.RawURLEncoding
		jwt := enc.EncodeToString([]byte(`{"alg":"RS256","kid":"fake","typ":"JWT"}`)) + "." + enc.EncodeToString([]byte(body.Payload)) + "." + enc.EncodeToString([]byte("signature"))
		writeJSON(w, http.StatusOK, map[string]string{"keyId": "fake", "signedJwt": jwt})
	}
}

func (f *Google) token(w http.ResponseWriter, r *http.Request) {
	if f.record(w, r, "token", "token") {
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_request", err.Error()))
		return
	}
	var claims Claims
	parts := strings.Split(r.PostForm.Get("assertion"), ".")
	// Google takes the RFC 7523 grant and the older form of it that Google's client library sends.
	jwtBearer := r.PostForm.Get("grant_type") == "urn:ietf:params:oauth:grant-type:jwt-bearer" ||
		(r.PostForm.Get("grant_type") == "assertion" && r.PostForm.Get("assertion_type") == "http://oauth.net/grant_type/jwt/1.0/bearer")
	if !jwtBearer || len(parts) != 3 {
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_grant", "expected a JWT bearer assertion"))
		return
	}
	if b, err := base64.RawURLEncoding.DecodeString(parts[1]); err != nil || json.Unmarshal(b, &claims) != nil {
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_grant", "malformed assertion"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": f.next("delegated:" + claims.Sub + ":" + claims.Scope), "token_type": "Bearer", "expires_in": int(f.lifetime() / time.Second),
	})
}

func oauthError(code, description string) map[string]string {
	return map[string]string{"error": code, "error_description": description}
}

func apiError(status, message string) map[string]any {
	return map[string]any{"error": map[string]any{"status": status, "message": message}}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
