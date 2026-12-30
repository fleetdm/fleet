package entratoken

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// On Windows, the authorize request carries the PRT SSO cookies Windows issues for the URL to the
// logged-in user, the way Microsoft's browser extensions sign users in.

// maxSSONonceRedirects bounds the redirects that make Entra add a server nonce (sso_nonce) to
// the authorize URL before it accepts the cookies.
const maxSSONonceRedirects = 3

type cookieInfo struct{ name, data string }

// cookieHeader builds a Cookie header from the cookies Windows returns, whose data carries
// Set-Cookie attributes after the value.
func cookieHeader(cookies []cookieInfo) string {
	parts := make([]string, 0, len(cookies))
	for _, c := range cookies {
		value, _, _ := strings.Cut(c.data, ";")
		parts = append(parts, c.name+"="+strings.TrimSpace(value))
	}
	return strings.Join(parts, "; ")
}

// authorizeWithCookies sends the authorize request with the cookies getCookies returns for each
// URL. The cookies are only sent to the authorize endpoint, and the request stops at the redirect
// to redirectURI. Errors never include the URLs or the cookies, which carry the host's nonce, the
// authorization code and credentials.
func authorizeWithCookies(
	ctx context.Context, transport http.RoundTripper, authorizeURL, redirectURI string,
	getCookies func(ctx context.Context, uri string) (string, error),
) (*authorizeResponse, error) {
	app, err := url.Parse(redirectURI)
	if err != nil {
		return nil, errors.New("invalid redirect URI")
	}
	reqURL := authorizeURL
	for range maxSSONonceRedirects + 1 {
		cookie, err := getCookies(ctx, reqURL)
		if err != nil {
			return nil, fmt.Errorf("get PRT SSO cookie: %w", err)
		}
		if err := checkPRTCookie(cookie); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
		if err != nil {
			return nil, fmt.Errorf("create authorize request: %w", err)
		}
		req.Header.Set("Cookie", cookie)
		// The transport, unlike http.Client, doesn't follow redirects or quote the URL or the
		// Location header in its errors.
		resp, err := transport.RoundTrip(req)
		if err != nil {
			return nil, fmt.Errorf("authorize request: %w", err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read authorize response: %w", err)
		}
		location := resp.Header.Get("Location")
		if location == "" {
			return &authorizeResponse{body: body}, nil
		}
		next, err := req.URL.Parse(location)
		if err != nil {
			return nil, errors.New("authorize: unexpected redirect")
		}
		// Entra adds a trailing slash to the redirect URI.
		if next.User == nil && next.Scheme == app.Scheme && next.Host == app.Host &&
			strings.TrimSuffix(next.Path, "/") == strings.TrimSuffix(app.Path, "/") {
			return &authorizeResponse{redirectURL: location}, nil
		}
		if next.User != nil || next.Scheme != req.URL.Scheme || next.Host != req.URL.Host || next.Path != req.URL.Path {
			// Only the destination: the query and fragment can carry the nonce or the code.
			return nil, fmt.Errorf("authorize: unexpected redirect to %s://%s%s", next.Scheme, next.Host, next.Path)
		}
		reqURL = next.String()
	}
	return nil, errors.New("authorize: too many redirects")
}

// checkPRTCookie fails if the Cookie header has no user PRT cookie. Without one, Entra only
// answers login_required, which hides the cause. A joined device can still get its device
// cookie, and a user without a PRT can get the PRT cookie with a placeholder value instead of
// the JWT. The error lists the cookies' names and lengths but never their values, which are
// credentials.
func checkPRTCookie(header string) error {
	var got []string
	placeholder := false
	for part := range strings.SplitSeq(header, ";") {
		name, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		if strings.HasPrefix(name, "x-ms-RefreshTokenCredential") {
			if strings.Count(value, ".") == 2 {
				return nil
			}
			placeholder = true
		}
		if name != "" {
			got = append(got, fmt.Sprintf("%s: %d chars", name, len(value)))
		}
	}
	switch {
	case placeholder:
		return fmt.Errorf("the logged-in user's PRT SSO cookie is a placeholder: the user has no PRT (got %s)", strings.Join(got, ", "))
	case len(got) == 0:
		return errors.New("no PRT SSO cookie for the logged-in user")
	default:
		return fmt.Errorf("no PRT SSO cookie for the logged-in user (got %s)", strings.Join(got, ", "))
	}
}

type aadJoinInfo struct{ deviceID, tenantID string }

// checkJoinedDeviceID refuses a token whose device ID isn't the one the device is joined to the
// token's tenant with. On a joined device that is the only device ID Windows should sign tokens
// for, so a mismatch means the cookie came from somewhere else. Registered devices have no join to
// compare with.
func checkJoinedDeviceID(idToken string, join aadJoinInfo) error {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return errors.New("malformed ID token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return fmt.Errorf("decode ID token: %w", err)
	}
	var claims struct {
		DeviceID string `json:"deviceid"`
		TenantID string `json:"tid"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return fmt.Errorf("decode ID token claims: %w", err)
	}
	if claims.DeviceID == "" {
		return errors.New("ID token without device ID")
	}
	if join.deviceID == "" || !strings.EqualFold(join.tenantID, claims.TenantID) {
		return nil
	}
	if !strings.EqualFold(join.deviceID, claims.DeviceID) {
		return errors.New("ID token's device ID is not the device ID this device is joined with")
	}
	return nil
}
