package conditional_access_google

import (
	"errors"
	"fmt"
	"time"

	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/golang-jwt/jwt/v4"
	"google.golang.org/api/cloudidentity/v1"
)

// DevicesReadOnlyScope is the only scope a proof asks for, so the token fleetdm.com
// redeems can't change devices.
const DevicesReadOnlyScope = cloudidentity.CloudIdentityDevicesReadonlyScope

// proofLifetime is short because, until it expires, the signed request can be redeemed
// for a token that reads the Workspace's device list.
const proofLifetime = 120 * time.Second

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

	now := time.Now()
	// MapClaims keeps aud a single string: RegisteredClaims writes an array, which Google's
	// token endpoint doesn't take.
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss":   key.ClientEmail,
		"sub":   adminEmail,
		"scope": DevicesReadOnlyScope,
		"aud":   tokenURL(dev_mode.Env(EndpointOverrideEnv)),
		"iat":   now.Unix(),
		"exp":   now.Add(proofLifetime).Unix(),
		"jti":   nonce,
	})
	if key.PrivateKeyID != "" {
		tok.Header["kid"] = key.PrivateKeyID
	}
	signed, err := tok.SignedString(key.rsaKey)
	if err != nil {
		return "", fmt.Errorf("sign proof: %w", err)
	}
	return signed, nil
}
