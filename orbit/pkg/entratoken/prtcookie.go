package entratoken

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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
	reqURL := authorizeURL
	for range maxSSONonceRedirects + 1 {
		cookie, err := getCookies(ctx, reqURL)
		if err != nil {
			return nil, fmt.Errorf("get PRT SSO cookie: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
		if err != nil {
			return nil, fmt.Errorf("create authorize request: %w", err)
		}
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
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
		if strings.HasPrefix(location, redirectURI+"?") {
			return &authorizeResponse{redirectURL: location}, nil
		}
		next, err := req.URL.Parse(location)
		if err != nil || next.User != nil || next.Scheme != req.URL.Scheme || next.Host != req.URL.Host || next.Path != req.URL.Path {
			return nil, errors.New("authorize: unexpected redirect")
		}
		reqURL = next.String()
	}
	return nil, errors.New("authorize: too many redirects")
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
