package conditional_access_google

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/outboundauth"
	"github.com/golang-jwt/jwt/v4"
	"google.golang.org/api/cloudidentity/v1"
)

// DevicesReadOnlyScope is the only scope a proof asks for, so the token fleetdm.com
// redeems can't change devices.
const DevicesReadOnlyScope = cloudidentity.CloudIdentityDevicesReadonlyScope

// proofLifetime is short because, until it expires, the signed request can be redeemed
// for a token that reads the Workspace's device list.
const proofLifetime = 120 * time.Second

// proofBackdate sets iat back, as the oauth2 library does for the delegated client's
// token requests, in case this server's clock is ahead of Google's.
const proofBackdate = 10 * time.Second

// SignDevicesProof signs a Google token request for adminEmail with the read-only devices
// scope and the relay's nonce. The result is a credential: never log or store it.
func SignDevicesProof(serviceAccountKey []byte, adminEmail, nonce string) (string, error) {
	if adminEmail == "" || nonce == "" {
		return "", errors.New("sign proof: missing admin email or nonce")
	}
	key, err := parseServiceAccountKey(serviceAccountKey)
	if err != nil {
		return "", fmt.Errorf("sign proof: %w", err)
	}
	if key.ClientEmail == "" {
		return "", errors.New("sign proof: the service account key has no client_email")
	}

	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, devicesProofClaims(key.ClientEmail, adminEmail, nonce))
	if key.PrivateKeyID != "" {
		tok.Header["kid"] = key.PrivateKeyID
	}
	signed, err := tok.SignedString(key.rsaKey)
	if err != nil {
		return "", fmt.Errorf("sign proof: %w", err)
	}
	return signed, nil
}

// SignDevicesProofWithIdentity signs the proof SignDevicesProof signs, as the service account of identity, the outbound_identity profile the integration is bound to, which has Google sign it, so no key is needed. Without adminEmail the proof has no sub: it asks for a token as the service account itself, without domain-wide delegation. The result is a credential: never log or store it.
func SignDevicesProofWithIdentity(ctx context.Context, identity outboundauth.Profile, adminEmail, nonce string) (string, error) {
	if nonce == "" {
		return "", errors.New("sign proof: missing nonce")
	}
	signed, err := identity.SignJWT(ctx, devicesProofClaims(identity.Principal(), adminEmail, nonce))
	if err != nil {
		return "", fmt.Errorf("sign proof: %w", err)
	}
	return signed, nil
}

// devicesProofClaims are a proof's claims: a token request by the service account iss, for sub when it's set, with the read-only devices scope, which lives proofLifetime and carries the relay's nonce.
func devicesProofClaims(iss, sub, nonce string) jwt.MapClaims {
	issued := time.Now().Add(-proofBackdate)
	// MapClaims keeps aud a single string: RegisteredClaims writes an array, which Google's
	// token endpoint doesn't take.
	claims := jwt.MapClaims{
		"iss":   iss,
		"scope": DevicesReadOnlyScope,
		"aud":   tokenURL(dev_mode.Env(EndpointOverrideEnv)),
		"iat":   issued.Unix(),
		"exp":   issued.Add(proofLifetime).Unix(),
		"jti":   nonce,
	}
	if sub != "" {
		claims["sub"] = sub
	}
	return claims
}
