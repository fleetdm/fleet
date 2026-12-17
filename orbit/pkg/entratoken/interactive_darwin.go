//go:build darwin && cgo

package entratoken

import (
	"context"
	"crypto/rand"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"golang.org/x/oauth2"
)

// TokenTimeout leaves room for the silent request, the two-minute sign-in
// window and authorization code redemption. Individual network timeouts still apply.
const TokenTimeout = 4 * time.Minute

func getPlatformIDToken(ctx context.Context, r Request) (string, error) {
	return getMacIDToken(ctx, r, authorize, offerSignIn, webAuthenticationSession)
}

// A Mac registered without Platform SSO may not have initialized Enterprise SSO.
// Keep normal refreshes silent. Only offer sign-in when the user can fix the
// failure, and only on Macs whose MDM administrator opted in.
func getMacIDToken(ctx context.Context, r Request, silent authorizeFunc, offer func() bool, signIn func(context.Context, string) (string, error)) (string, error) {
	token, err := getIDToken(ctx, r, silent)
	if err == nil && missingDeviceID(token) {
		err = errors.New("Entra ID token missing deviceid")
	} else if !errors.Is(err, errInteractionRequired) {
		return token, err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if r.RedirectURI != DefaultRedirectURI || !offer() {
		return "", err
	}

	// Use a new state and PKCE for each browser session. The Fleet nonce is
	// host-bound and stable across requests, so it can't serve as OAuth state.
	state, verifier := rand.Text(), oauth2.GenerateVerifier()
	q := r.authorizeParams()
	q.Set("state", state)
	q.Set("code_challenge", oauth2.S256ChallengeFromVerifier(verifier))
	q.Set("code_challenge_method", "S256")
	authCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	callback, err := signIn(authCtx, r.authorizeURL(q))
	if err != nil {
		return "", err
	}
	if authCtx.Err() != nil {
		return "", authCtx.Err()
	}
	code, err := callbackCode(callback, state)
	if err != nil {
		return "", err
	}
	return redeemCode(ctx, r, code, verifier)
}

// This is only a retry hint. Fleet verifies the original token, including the
// signature, tenant, audience, device ID and host nonce, before using any claims.
func missingDeviceID(raw string) bool {
	claims := jwt.MapClaims{}
	_, _, err := jwt.NewParser().ParseUnverified(raw, claims)
	return err == nil && (claims["deviceid"] == nil || claims["deviceid"] == "")
}

func callbackCode(raw, state string) (string, error) {
	// The session filters by scheme only. Reject other targets, ambiguous
	// parameters and unsolicited responses. Never include the URL in errors.
	target, query, ok := strings.Cut(raw, "?")
	if !ok || (target != DefaultRedirectURI && target != DefaultRedirectURI+"/") || strings.Contains(query, "#") {
		return "", errors.New("unexpected Entra callback URL")
	}
	q, err := url.ParseQuery(query)
	if err != nil || len(q["state"]) != 1 || q.Get("state") != state {
		return "", errors.New("invalid Entra callback state")
	}
	if q.Has("error") || len(q["code"]) != 1 || q.Get("code") == "" {
		return "", errors.New("Entra sign-in did not return an authorization code")
	}
	return q.Get("code"), nil
}
