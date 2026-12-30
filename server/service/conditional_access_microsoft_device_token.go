package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/MicahParks/jwkset"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
)

// entraDeviceTokenMaxAge bounds how old a reported token can be, regardless of the
// lifetime the tenant configures for ID tokens.
const entraDeviceTokenMaxAge = time.Hour

var hostUUIDRe = regexp.MustCompile(`^[0-9A-Fa-f-]{1,64}$`)

// entraDeviceNonce binds an Entra device token to a host. The host sees its own nonce, so it
// isn't secret from it; the HMAC keeps other parties from deriving it, and the hardware UUID
// prefix lets fleetd refuse to request a token for another host's nonce.
func entraDeviceNonce(secret, hostUUID string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("entra-device-nonce|" + hostUUID))
	return hostUUID + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// entraEUANonce is entraDeviceNonce for end user authentication at enrollment. The label
// differs so a token for one purpose can't be replayed for the other.
func entraEUANonce(secret, hostUUID string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("entra-eua-nonce|" + hostUUID))
	return hostUUID + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// entraEUATokenRequest returns the token request to send with END_USER_AUTH_REQUIRED, or nil.
// It only needs Fleet to be connected to Entra: Linux has no conditional access to turn on.
func (svc *Service) entraEUATokenRequest(ctx context.Context, platform, hardwareUUID string) *fleet.OrbitEntraDeviceTokenRequest {
	clientID := svc.config.MicrosoftCompliancePartner.ClientID
	if platform != "linux" || clientID == "" || !hostUUIDRe.MatchString(hardwareUUID) || !license.IsPremium(ctx) {
		return nil
	}
	integration, err := svc.ds.ConditionalAccessMicrosoftGet(ctx)
	if err != nil {
		if !fleet.IsNotFound(err) {
			// The token request is optional: without it the end user signs in with the browser.
			svc.logger.ErrorContext(ctx, "get conditional access integration, skipping Entra token request for end user authentication",
				"host_uuid", hardwareUUID, "err", err)
		}
		return nil
	}
	if integration == nil || !integration.SetupDone {
		return nil
	}
	return &fleet.OrbitEntraDeviceTokenRequest{
		TenantID: integration.TenantID,
		ClientID: clientID,
		Nonce:    entraEUANonce(integration.ProxyServerSecret, hardwareUUID),
	}
}

// entraEUATokenMaxSize is well above the ~1.5 KB of an Entra ID token.
const entraEUATokenMaxSize = 8 << 10

// entraTokenLooksValid is a cheap check that a token could be an Entra ID token. Orbit enroll
// only needs the enroll secret, so a bad token mustn't cost a signing key fetch.
func entraTokenLooksValid(rawToken string) bool {
	if len(rawToken) > entraEUATokenMaxSize {
		return false
	}
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 {
		return false
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return false
	}
	return header.Alg == jwt.SigningMethodRS256.Alg() && header.Kid != ""
}

// processLinuxEntraIDToken authenticates the end user of a Linux host from an Entra-signed ID
// token fleetd got for the logged-in user, and returns the UUID of the user's IdP account. Any
// account of the connected tenant passes, whatever IdP end user authentication uses. A token
// Fleet can't accept gets the same response as no token, so fleetd falls back to the browser.
func (svc *Service) processLinuxEntraIDToken(ctx context.Context, hostUUID, idToken string) (string, error) {
	req := svc.entraEUATokenRequest(ctx, "linux", hostUUID)
	if req == nil {
		return "", fleet.NewOrbitIDPAuthRequiredError()
	}
	reject := func(reason string) (string, error) {
		svc.logger.WarnContext(ctx, "Entra ID token rejected, falling back to end user auth prompt",
			"host_uuid", hostUUID, "reason", reason)
		authErr := fleet.NewOrbitIDPAuthRequiredError()
		authErr.EntraTokenRequest = req
		return "", authErr
	}
	if !entraTokenLooksValid(idToken) {
		return reject("malformed token")
	}
	claims, err := verifyEntraDeviceToken(ctx, idToken, req.TenantID, req.ClientID, svc.clock.Now())
	if err != nil {
		return reject(err.Error())
	}
	if !hmac.Equal([]byte(claims.Nonce), []byte(req.Nonce)) {
		return reject("nonce mismatch")
	}
	upn := claims.PreferredUsername
	if !microsoft_mdm.IsValidUPN(upn) {
		return reject("invalid preferred_username")
	}
	idpAcctUUID, err := svc.ensureMDMIdPAccountForUPN(ctx, upn)
	if err != nil {
		return "", err
	}
	// The object ID stays the same when the user's UPN is renamed.
	svc.logger.InfoContext(ctx, "end user authenticated with Entra ID token at orbit enroll",
		"host_uuid", hostUUID, "entra_oid", claims.ObjectID, "entra_tid", claims.TenantID)
	return idpAcctUUID, nil
}

// conditionalAccessMicrosoftForHost returns the integration if the host must report its Entra
// device ID, or nil.
func (svc *Service) conditionalAccessMicrosoftForHost(ctx context.Context, host *fleet.Host) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
	if host.Platform != "darwin" && host.Platform != "windows" {
		return nil, nil
	}
	integration, enabledForTeam, err := svc.conditionalAccessConfiguredAndEnabledForTeam(ctx, host.TeamID)
	if err != nil || !enabledForTeam {
		return nil, err
	}
	return integration, nil
}

// entraDeviceTokenRequest returns the Entra device token request to send to the host in its
// orbit config, or nil if the host doesn't need to report one.
func (svc *Service) entraDeviceTokenRequest(ctx context.Context, host *fleet.Host) (*fleet.OrbitEntraDeviceTokenRequest, error) {
	clientID := svc.config.MicrosoftCompliancePartner.ClientID
	if clientID == "" || !hostUUIDRe.MatchString(host.UUID) {
		return nil, nil
	}
	integration, err := svc.conditionalAccessMicrosoftForHost(ctx, host)
	if err != nil {
		// The token request is optional, so a failed lookup mustn't keep the rest of the config
		// from the host.
		svc.logger.ErrorContext(ctx, "get conditional access integration, skipping Entra device token request",
			"host_id", host.ID, "err", err)
		return nil, nil
	}
	if integration == nil {
		return nil, nil
	}
	return &fleet.OrbitEntraDeviceTokenRequest{
		TenantID: integration.TenantID,
		ClientID: clientID,
		Nonce:    entraDeviceNonce(integration.ProxyServerSecret, host.UUID),
	}, nil
}

func postOrbitEntraDeviceTokenEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitPostEntraDeviceTokenRequest)
	if err := svc.SetHostEntraDeviceToken(ctx, req.IDToken); err != nil {
		return fleet.OrbitPostEntraDeviceTokenResponse{Err: err}, nil
	}
	return fleet.OrbitPostEntraDeviceTokenResponse{}, nil
}

func (svc *Service) SetHostEntraDeviceToken(ctx context.Context, idToken string) error {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return newOsqueryError("internal error: missing host from request context")
	}
	clientID := svc.config.MicrosoftCompliancePartner.ClientID
	if clientID == "" {
		return badRequest("conditional access is not enabled for this host")
	}
	integration, err := svc.conditionalAccessMicrosoftForHost(ctx, host)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get conditional access integration")
	}
	if integration == nil {
		return badRequest("conditional access is not enabled for this host")
	}

	claims, err := verifyEntraDeviceToken(ctx, idToken, integration.TenantID, clientID, svc.clock.Now())
	if err != nil {
		if _, ok := errors.AsType[entraSigningKeysError](err); ok {
			return ctxerr.Wrap(ctx, err, "verify Entra device token")
		}
		return badRequestf("invalid Entra device token: %s", err)
	}
	if !hmac.Equal([]byte(claims.Nonce), []byte(entraDeviceNonce(integration.ProxyServerSecret, host.UUID))) {
		return badRequest("invalid Entra device token: nonce mismatch")
	}

	// Fleet has never sent Entra a user for Windows hosts; sending the token's would reset the
	// host's status whenever a different user signs in.
	userPrincipalName := claims.PreferredUsername
	if host.Platform == "windows" {
		userPrincipalName = ""
	}
	changed, err := svc.ds.CreateHostConditionalAccessStatus(ctx, host.ID, claims.DeviceID, userPrincipalName, true)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "create host conditional access status")
	}
	if changed {
		// Compliance is only sent to Intune with policy results; a refetch sends them now instead
		// of at the next policy interval, so the user doesn't have to refetch from Fleet Desktop.
		if err := svc.ds.UpdateHostRefetchRequested(ctx, host.ID, true); err != nil {
			return ctxerr.Wrap(ctx, err, "request host refetch")
		}
	}
	return nil
}

type entraDeviceTokenClaims struct {
	jwt.RegisteredClaims
	TenantID          string `json:"tid"`
	DeviceID          string `json:"deviceid"`
	Nonce             string `json:"nonce"`
	PreferredUsername string `json:"preferred_username"`
	ObjectID          string `json:"oid"`
}

// entraSigningKeysError is a failure to get Entra's signing keys, a server-side problem
// rather than an invalid token.
type entraSigningKeysError struct{ err error }

func (e entraSigningKeysError) Error() string { return "get Entra signing keys: " + e.err.Error() }
func (e entraSigningKeysError) Unwrap() error { return e.err }

// entraJWKSClients caches one client (with its background refresh) per JWKS URI. Failures
// aren't cached, so a transient error doesn't break verification until restart. The
// client refreshes hourly, so a key Microsoft just rotated in fails until then; fleetd
// retries failed reports.
var (
	entraJWKSMu      sync.Mutex
	entraJWKSClients = map[string]jwkset.Storage{}
)

func entraJWKS() (jwkset.Storage, error) {
	jwksURI := "https://login.microsoftonline.com/common/discovery/v2.0/keys"
	if devURI := dev_mode.Env("FLEET_DEV_ENTRA_DEVICE_TOKEN_JWKS_URI"); devURI != "" {
		jwksURI = devURI
	}
	entraJWKSMu.Lock()
	defer entraJWKSMu.Unlock()
	if c, ok := entraJWKSClients[jwksURI]; ok {
		return c, nil
	}
	c, err := jwkset.NewDefaultHTTPClient([]string{jwksURI})
	if err != nil {
		return nil, err
	}
	entraJWKSClients[jwksURI] = c
	return c, nil
}

func verifyEntraDeviceToken(ctx context.Context, rawToken, tenantID, clientID string, now time.Time) (*entraDeviceTokenClaims, error) {
	if rawToken == "" {
		return nil, errors.New("empty token")
	}
	keys, err := entraJWKS()
	if err != nil {
		return nil, entraSigningKeysError{err}
	}
	var claims entraDeviceTokenClaims
	parser := jwt.NewParser(jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}), jwt.WithoutClaimsValidation())
	if _, err := parser.ParseWithClaims(rawToken, &claims, func(token *jwt.Token) (any, error) {
		kid, _ := token.Header["kid"].(string)
		if kid == "" {
			return nil, errors.New("missing kid header")
		}
		key, err := keys.KeyRead(ctx, kid)
		if errors.Is(err, jwkset.ErrKeyNotFound) {
			return nil, errors.New("unknown signing key")
		}
		if err != nil {
			return nil, entraSigningKeysError{err}
		}
		return key.Key(), nil
	}); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "parse token")
	}

	if !strings.EqualFold(claims.TenantID, tenantID) {
		return nil, errors.New("tenant mismatch")
	}
	if !strings.EqualFold(claims.Issuer, fmt.Sprintf("https://login.microsoftonline.com/%s/v2.0", tenantID)) {
		return nil, errors.New("issuer mismatch")
	}
	if !claims.VerifyAudience(clientID, true) {
		return nil, errors.New("audience mismatch")
	}
	// A small leeway absorbs clock skew between Fleet and Entra.
	const leeway = 5 * time.Minute
	if claims.ExpiresAt == nil || !claims.ExpiresAt.After(now.Add(-leeway)) {
		return nil, errors.New("token expired")
	}
	if claims.IssuedAt == nil || claims.IssuedAt.After(now.Add(leeway)) || now.Sub(claims.IssuedAt.Time) > entraDeviceTokenMaxAge {
		return nil, errors.New("token issued outside of the accepted window")
	}
	if claims.NotBefore != nil && claims.NotBefore.After(now.Add(leeway)) {
		return nil, errors.New("token not valid yet")
	}
	if _, err := uuid.Parse(claims.DeviceID); err != nil {
		return nil, errors.New("invalid device ID")
	}
	return &claims, nil
}
