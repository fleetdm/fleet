package conditional_access_google

import (
	"crypto/rsa"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/cryptoutil"
	"github.com/fleetdm/fleet/v4/server/outboundauth"
	"github.com/fleetdm/fleet/v4/server/outboundauth/outboundauthtest"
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

// TestSignDevicesProofWithIdentity checks that a bound profile's proof has the claims a key's proof has, with the profile's service account as iss, and no sub without an admin email, and that the profile signs it.
func TestSignDevicesProofWithIdentity(t *testing.T) {
	key := testKey(t)
	keyProof, err := SignDevicesProof(marshalKey(t, key), "admin@example.com", "n0nce")
	require.NoError(t, err)
	_, keyClaims := verifyProof(t, key, keyProof)

	profile := &staticProfile{}
	before := time.Now().Unix()
	proof, err := SignDevicesProofWithIdentity(t.Context(), profile, "admin@example.com", "n0nce")
	require.NoError(t, err)
	require.Len(t, profile.signed, 1)
	require.Empty(t, profile.requests, "signing needs no token")
	claims := profile.signed[0]
	require.Equal(t, profile.Principal(), claims["iss"])
	require.Equal(t, "admin@example.com", claims["sub"])
	for _, name := range []string{"scope", "aud", "jti"} {
		require.Equal(t, keyClaims[name], claims[name], name)
	}
	iat, exp := claims["iat"].(int64), claims["exp"].(int64)
	require.GreaterOrEqual(t, iat, before-10)
	require.LessOrEqual(t, iat, time.Now().Unix()-10)
	require.Equal(t, int64(120), exp-iat)
	require.Len(t, claims, len(keyClaims))
	payload, err := base64.RawURLEncoding.DecodeString(strings.Split(proof, ".")[1])
	require.NoError(t, err)
	require.Contains(t, string(payload), `"sub":"admin@example.com"`)

	// Without an admin email, the service account asks for a token as itself.
	_, err = SignDevicesProofWithIdentity(t.Context(), profile, "", "n0nce")
	require.NoError(t, err)
	require.Len(t, profile.signed, 2)
	require.NotContains(t, profile.signed[1], "sub")
	require.Len(t, profile.signed[1], len(keyClaims)-1)

	_, err = SignDevicesProofWithIdentity(t.Context(), profile, "admin@example.com", "")
	require.ErrorContains(t, err, "missing nonce")
	require.Len(t, profile.signed, 2)
}

// TestSignDevicesProofWithOutboundIdentity checks that a bound profile has Google sign the proof with signJwt as its service account, the impersonated one with impersonate_service_account.
func TestSignDevicesProofWithOutboundIdentity(t *testing.T) {
	const shared = "fleet-shared@example-project.iam.gserviceaccount.com"
	google := outboundauthtest.NewGoogleServer(t)
	google.Grant(outboundauthtest.ServiceAccount, shared)
	doc := strings.Replace(outboundauthtest.GoogleDocument(outboundauthtest.NewTokenDir(t).Path(), fleet.OutboundIdentityGoogleConditionalAccess),
		"      service_account: "+outboundauthtest.ServiceAccount+"\n",
		"      service_account: "+outboundauthtest.ServiceAccount+"\n      impersonate_service_account: "+shared+"\n", 1)
	r, err := outboundauth.Load(t.Context(), "", doc, outboundauth.Options{HTTPClient: google.HTTPClient()})
	require.NoError(t, err)
	identity := r.Binding(fleet.OutboundIdentityGoogleConditionalAccess)
	require.NotNil(t, identity)

	proof, err := SignDevicesProofWithIdentity(t.Context(), identity, "admin@example.com", "n0nce")
	require.NoError(t, err)
	require.Len(t, strings.Split(proof, "."), 3)
	require.Equal(t, []string{"sts", "generateAccessToken " + outboundauthtest.ServiceAccount, "signJwt " + shared + " as " + outboundauthtest.ServiceAccount}, google.Calls())
	signed := google.Signed()
	require.Len(t, signed, 1)
	require.Equal(t, shared, signed[0].Iss)
	require.Equal(t, "admin@example.com", signed[0].Sub)
	require.Equal(t, DevicesReadOnlyScope, signed[0].Scope)
	require.Equal(t, "n0nce", signed[0].Jti)

	google.Fail("signJwt", 403, `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"Permission 'iam.serviceAccounts.signJwt' denied"}}`)
	_, err = SignDevicesProofWithIdentity(t.Context(), identity, "", "n0nce")
	require.ErrorContains(t, err, "sign proof: outbound identity profile google: sign a JWT as the profile's service account")
}
