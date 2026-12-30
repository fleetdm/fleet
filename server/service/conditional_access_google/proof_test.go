package conditional_access_google

import (
	"crypto/rsa"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/mdm/cryptoutil"
	"github.com/golang-jwt/jwt/v4"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2/google"
)

// verifyProof checks the signed request with the public half of key and returns its
// header and claims.
func verifyProof(t *testing.T, key map[string]string, proof string) (map[string]any, jwt.MapClaims) {
	priv, err := cryptoutil.ParsePrivateKey([]byte(key["private_key"]), "private_key")
	require.NoError(t, err)
	claims := jwt.MapClaims{}
	tok, err := jwt.ParseWithClaims(proof, claims, func(*jwt.Token) (any, error) {
		return &priv.(*rsa.PrivateKey).PublicKey, nil
	}, jwt.WithValidMethods([]string{"RS256"}))
	require.NoError(t, err)
	require.True(t, tok.Valid)
	return tok.Header, claims
}

func TestSignDevicesProof(t *testing.T) {
	key := testKey(t)
	before := time.Now().Unix()
	proof, err := SignDevicesProof(marshalKey(t, key), "admin@example.com", "n0nce")
	require.NoError(t, err)

	header, claims := verifyProof(t, key, proof)
	require.Equal(t, "RS256", header["alg"])
	require.Equal(t, "key-id-1", header["kid"])
	require.Equal(t, "sa@project.iam.gserviceaccount.com", claims["iss"])
	require.Equal(t, "admin@example.com", claims["sub"])
	require.Equal(t, "https://www.googleapis.com/auth/cloud-identity.devices.readonly", claims["scope"])
	// A single string, which is how Google's token endpoint expects it.
	require.Equal(t, google.JWTTokenURL, claims["aud"])
	require.Equal(t, "n0nce", claims["jti"])
	iat, exp := int64(claims["iat"].(float64)), int64(claims["exp"].(float64))
	// Issued 10 seconds back, so a clock ahead of Google's doesn't sign for the future.
	require.GreaterOrEqual(t, iat, before-10)
	require.LessOrEqual(t, iat, time.Now().Unix()-10)
	require.Equal(t, int64(120), exp-iat)
	require.Len(t, claims, 7)

	// The key's token_uri is ignored, as for the delegated client.
	key["token_uri"] = "https://elsewhere.example.com/token"
	proof, err = SignDevicesProof(marshalKey(t, key), "admin@example.com", "n0nce")
	require.NoError(t, err)
	_, claims = verifyProof(t, key, proof)
	require.Equal(t, google.JWTTokenURL, claims["aud"])
}

func TestSignDevicesProofAudienceOverride(t *testing.T) {
	dev_mode.SetOverride(EndpointOverrideEnv, "http://mock.example.com/", t)
	key := testKey(t)
	proof, err := SignDevicesProof(marshalKey(t, key), "admin@example.com", "n0nce")
	require.NoError(t, err)
	_, claims := verifyProof(t, key, proof)
	require.Equal(t, "http://mock.example.com/token", claims["aud"])
}

func TestSignDevicesProofRefusesUnusableInput(t *testing.T) {
	key := testKey(t)
	// A PEM block that decodes but holds only the first line of the key.
	pemLines := strings.Split(strings.TrimSpace(key["private_key"]), "\n")
	keyLine := pemLines[1]
	cutKey := strings.Join([]string{pemLines[0], keyLine, pemLines[len(pemLines)-1]}, "\n") + "\n"
	for name, c := range map[string]struct {
		key               []byte
		adminEmail, nonce string
	}{
		"not JSON":   {[]byte("nope"), "admin@example.com", "n0nce"},
		"no RSA key": {marshalKey(t, map[string]string{"client_email": "sa@example.com", "private_key": "pk"}), "admin@example.com", "n0nce"},
		"cut key":    {marshalKey(t, map[string]string{"client_email": "sa@example.com", "private_key": cutKey}), "admin@example.com", "n0nce"},
		"no subject": {marshalKey(t, key), "", "n0nce"},
		"no nonce":   {marshalKey(t, key), "admin@example.com", ""},
		"no issuer":  {marshalKey(t, map[string]string{"private_key": key["private_key"]}), "admin@example.com", "n0nce"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := SignDevicesProof(c.key, c.adminEmail, c.nonce)
			require.Error(t, err)
			require.NotContains(t, err.Error(), keyLine)
		})
	}
}
