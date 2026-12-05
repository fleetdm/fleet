package externalauth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MicahParks/jwkset"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
)

const (
	maxJWKSResponseBytes = 1 << 20
	maxRetryInterval     = 30 * time.Second
	maxKeyFetchRedirects = 5
)

// issuer holds one configured issuer and its cached signing keys. Keys are only ever
// replaced by the timer-driven refresh, never because a request asked for it, so request
// input cannot make Fleet contact the issuer.
type issuer struct {
	cfg    config.JWTIssuerConfig
	algs   map[string]struct{}
	client *http.Client

	mu      sync.RWMutex
	keys    map[string]jwkset.JWK
	onlyKey *jwkset.JWK // set only when the JWKS has exactly one usable key
	jwksURL string
}

func newIssuer(cfg config.JWTIssuerConfig, client *http.Client) *issuer {
	algs := make(map[string]struct{}, len(cfg.AllowedAlgorithms))
	for _, a := range cfg.AllowedAlgorithms {
		algs[a] = struct{}{}
	}
	return &issuer{cfg: cfg, algs: algs, client: client, jwksURL: cfg.JWKSURL}
}

// key returns the key named by kid. kid is optional (RFC 7515 section 4.1.4), so a token
// without one may use the issuer's key only when the issuer publishes a single key.
func (i *issuer) key(kid string) (jwkset.JWK, bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	if kid == "" {
		if i.onlyKey == nil {
			return jwkset.JWK{}, false
		}
		return *i.onlyKey, true
	}
	k, ok := i.keys[kid]
	return k, ok
}

func (i *issuer) hasKeys() bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.keys != nil
}

// refresh fetches the issuer's JWKS. On failure the previously cached keys stay in use.
func (i *issuer) refresh(ctx context.Context) error {
	i.mu.RLock()
	jwksURL := i.jwksURL
	i.mu.RUnlock()
	if jwksURL == "" {
		var err error
		if jwksURL, err = i.discover(ctx); err != nil {
			return err
		}
	}

	var set jwkset.JWKSMarshal
	if err := i.getJSON(ctx, jwksURL, &set); err != nil {
		return err
	}
	keys := make(map[string]jwkset.JWK, len(set.Keys))
	var usable []jwkset.JWK
	for _, m := range set.Keys {
		// An encryption key must never verify a signature (RFC 7517 section 4.2).
		if m.USE != "" && m.USE != jwkset.UseSig {
			continue
		}
		// Without JWKMarshalOptions.Private, symmetric ("oct") keys fail to parse and are skipped.
		k, err := jwkset.NewJWKFromMarshal(m, jwkset.JWKMarshalOptions{}, jwkset.JWKValidateOptions{})
		if err != nil {
			continue
		}
		usable = append(usable, k)
		if m.KID != "" {
			keys[m.KID] = k
		}
	}
	if len(usable) == 0 {
		// Treat this as an outage rather than a key rotation, so cached keys keep serving.
		return ctxerr.Errorf(ctx, "jwks at %s has no usable keys", jwksURL)
	}
	var onlyKey *jwkset.JWK
	if len(usable) == 1 {
		onlyKey = &usable[0]
	}

	i.mu.Lock()
	i.keys, i.onlyKey, i.jwksURL = keys, onlyKey, jwksURL
	i.mu.Unlock()
	return nil
}

func (i *issuer) discover(ctx context.Context) (string, error) {
	var doc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	u := strings.TrimSuffix(i.cfg.Issuer, "/") + "/.well-known/openid-configuration"
	if err := i.getJSON(ctx, u, &doc); err != nil {
		return "", err
	}
	if doc.Issuer != i.cfg.Issuer {
		return "", ctxerr.Errorf(ctx, "discovery document issuer %q does not match configured issuer %q", doc.Issuer, i.cfg.Issuer)
	}
	if doc.JWKSURI == "" {
		return "", ctxerr.Errorf(ctx, "discovery document at %s has no jwks_uri", u)
	}
	if err := config.RequireHTTPSOrLoopback(doc.JWKSURI); err != nil {
		return "", ctxerr.Wrapf(ctx, err, "discovery document at %s: jwks_uri", u)
	}
	return doc.JWKSURI, nil
}

func (i *issuer) getJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "build request for %s", u)
	}
	resp, err := i.client.Do(req)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "fetch %s", u)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ctxerr.Errorf(ctx, "fetch %s: status %d", u, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSResponseBytes+1))
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "read %s", u)
	}
	if len(body) > maxJWKSResponseBytes {
		return ctxerr.Errorf(ctx, "response from %s exceeds size limit", u)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return ctxerr.Wrapf(ctx, err, "decode %s", u)
	}
	return nil
}
