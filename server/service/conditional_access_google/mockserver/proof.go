package mockserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"golang.org/x/oauth2/google"
)

const (
	readOnlyDevicesScope = "https://www.googleapis.com/auth/cloud-identity.devices.readonly"
	devicesScope         = "https://www.googleapis.com/auth/cloud-identity.devices"
	jwtBearerGrant       = "urn:ietf:params:oauth:grant-type:jwt-bearer" //nolint:gosec // a grant type, not a credential
	maxProofLifetime     = 120                                           // what Fleet signs: a later Fleet may only shorten it
	maxClockSkew         = 60
	maxGoogleBody        = 1 << 20
)

var allDigits = regexp.MustCompile(`^[0-9]+$`)

// proofGoogle is the Google the relay redeems proofs at: the mock's own Google surface,
// another mock's, or real Google.
type proofGoogle struct {
	client       *http.Client
	tokenURL     string
	tokenInfoURL string
	revokeURL    string
	apiBase      string
}

func newProofGoogle(cfg Config, self http.Handler) proofGoogle {
	client := fleethttp.NewClient(fleethttp.WithFollowRedir(false), fleethttp.WithTimeout(30*time.Second))
	base := cfg.ProofGoogleURL
	if cfg.Google {
		// Served in process, so the relay doesn't depend on reaching its own public URL.
		base = cfg.PublicURL
		client.Transport = handlerTransport{self}
	}
	if base == "" {
		return proofGoogle{ //nolint:gosec // URLs, not credentials
			client:       client,
			tokenURL:     google.JWTTokenURL,
			tokenInfoURL: "https://oauth2.googleapis.com/tokeninfo",
			revokeURL:    "https://oauth2.googleapis.com/revoke",
			apiBase:      "https://cloudidentity.googleapis.com",
		}
	}
	base = strings.TrimRight(base, "/")
	return proofGoogle{
		client: client, tokenURL: base + "/token", tokenInfoURL: base + "/tokeninfo", revokeURL: base + "/revoke", apiBase: base,
	}
}

type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body == nil {
		r.Body = http.NoBody
	}
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

// checkProofClaims returns why the signed request fails the relay's rules, or "". It
// doesn't check the signature: Google does when the relay redeems it.
func checkProofClaims(assertion, tokenURL, nonce string, now time.Time) string {
	parts := strings.Split(assertion, ".")
	if len(parts) != 3 {
		return "not three segments"
	}
	var header struct {
		Alg string `json:"alg"`
	}
	if b, err := base64.RawURLEncoding.DecodeString(parts[0]); err != nil || json.Unmarshal(b, &header) != nil || header.Alg != "RS256" {
		return "header alg isn't RS256"
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "claims aren't base64url"
	}
	if reason := duplicateKey(payload); reason != "" {
		return reason
	}
	var claims struct {
		Iss   string          `json:"iss"`
		Sub   string          `json:"sub"`
		Scope string          `json:"scope"`
		Aud   json.RawMessage `json:"aud"`
		Iat   *int64          `json:"iat"`
		Exp   *int64          `json:"exp"`
		Jti   string          `json:"jti"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "claims aren't a JSON object of the expected types"
	}
	var aud string
	switch {
	case claims.Iss == "" || claims.Sub == "":
		return "iss or sub missing"
	case claims.Scope != readOnlyDevicesScope:
		return "scope isn't exactly the read-only devices scope"
	case json.Unmarshal(claims.Aud, &aud) != nil || aud != tokenURL:
		return "aud isn't the token URL"
	case claims.Iat == nil || claims.Exp == nil:
		return "iat or exp missing"
	case *claims.Exp <= now.Unix():
		return "expired"
	case *claims.Iat > now.Unix()+maxClockSkew:
		return "issued in the future"
	case *claims.Exp-*claims.Iat > maxProofLifetime:
		return "lives too long"
	case claims.Jti != nonce:
		return "jti isn't the connection's nonce"
	}
	return ""
}

// duplicateKey returns a reason when the JSON object has a key twice, which decoders
// resolve differently.
func duplicateKey(payload []byte) string {
	dec := json.NewDecoder(bytes.NewReader(payload))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "claims aren't a JSON object"
	}
	seen := map[string]struct{}{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return "claims aren't a JSON object"
		}
		key, _ := tok.(string)
		if _, ok := seen[key]; ok {
			return "a claim appears twice"
		}
		seen[key] = struct{}{}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return "claims aren't a JSON object"
		}
	}
	return ""
}

// proofFailure is the relay's answer to a proof Google didn't accept.
type proofFailure struct {
	status int
	code   string
	reason string
}

func refused(reason string) *proofFailure {
	return &proofFailure{status: http.StatusForbidden, code: errProofRefused, reason: reason}
}

func unavailable(reason string) *proofFailure {
	return &proofFailure{status: http.StatusBadGateway, code: errGoogleUnavailable, reason: reason}
}

// check redeems the signed request, lists one device of the customer with the token,
// reads the token's info and revokes it, and returns the service account's client ID.
// Neither the request nor the token is logged or kept.
func (g proofGoogle) check(ctx context.Context, customerID, assertion string) (string, *proofFailure) {
	status, body, err := g.do(ctx, http.MethodPost, g.tokenURL, url.Values{"grant_type": {jwtBearerGrant}, "assertion": {assertion}})
	switch {
	case err != nil:
		return "", unavailable("token request: " + err.Error())
	case refusal(status):
		return "", refused("token request refused")
	case status != http.StatusOK:
		return "", unavailable("token request failed")
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(body, &tok) != nil || tok.AccessToken == "" {
		return "", unavailable("token response has no access token")
	}
	defer g.revoke(context.WithoutCancel(ctx), tok.AccessToken)

	// The customer is always the pending connection's own, written out.
	q := url.Values{"customer": {"customers/" + strings.TrimPrefix(customerID, "C")}, "pageSize": {"1"}, "fields": {"nextPageToken"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.apiBase+"/v1/devices?"+q.Encode(), nil)
	if err != nil {
		return "", unavailable("build device listing")
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	status, _, err = g.send(req)
	switch {
	case err != nil:
		return "", unavailable("device listing: " + err.Error())
	case status == http.StatusBadRequest || status == http.StatusForbidden || status == http.StatusNotFound:
		return "", refused("device listing refused")
	case status != http.StatusOK:
		return "", unavailable("device listing failed")
	}

	// In the body, so the token stays out of URLs and their logs.
	status, body, err = g.do(ctx, http.MethodPost, g.tokenInfoURL, url.Values{"access_token": {tok.AccessToken}})
	switch {
	case err != nil:
		return "", unavailable("token info: " + err.Error())
	case refusal(status):
		return "", refused("token info refused")
	case status != http.StatusOK:
		return "", unavailable("token info failed")
	}
	var info struct {
		Scope string `json:"scope"`
		Azp   string `json:"azp"`
	}
	if json.Unmarshal(body, &info) != nil || info.Scope != readOnlyDevicesScope || !allDigits.MatchString(info.Azp) {
		return "", refused("token info isn't a read-only devices token of a service account")
	}
	return info.Azp, nil
}

func (g proofGoogle) revoke(ctx context.Context, token string) {
	_, _, _ = g.do(ctx, http.MethodPost, g.revokeURL, url.Values{"token": {token}})
}

func (g proofGoogle) do(ctx context.Context, method, target string, form url.Values) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, errors.New("build request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return g.send(req)
}

// send returns errors without the URL, which can carry the token.
func (g proofGoogle) send(req *http.Request) (int, []byte, error) {
	res, err := g.client.Do(req) //nolint:gosec // only the configured Google URLs
	if err != nil {
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}
		return 0, nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxGoogleBody))
	if err != nil {
		return 0, nil, errors.New("read response")
	}
	return res.StatusCode, body, nil
}

// refusal is a 4xx other than a 429: Google answered and said no.
func refusal(status int) bool {
	return status >= 400 && status < 500 && status != http.StatusTooManyRequests
}
