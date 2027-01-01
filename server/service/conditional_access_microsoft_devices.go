package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/contexts/token"
	"github.com/fleetdm/fleet/v4/server/fleet"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
)

// microsoftRegistrationTokenTTL bounds the Microsoft sign-in started from the web clip.
const microsoftRegistrationTokenTTL = 15 * time.Minute

const microsoftDeviceSignInPath = "/api/v1/microsoft-compliance-partner/device-sign-in"

// appleMobileMicrosoftConditionalAccess returns the integration and the host's state when Entra
// conditional access covers the iOS or iPadOS host, or a nil integration. It only reads.
func (svc *Service) appleMobileMicrosoftConditionalAccess(
	ctx context.Context, host *fleet.Host,
) (*fleet.ConditionalAccessMicrosoftIntegration, fleet.AppleMobileConditionalAccessState, error) {
	var none fleet.AppleMobileConditionalAccessState
	if !fleet.IsAppleMobilePlatform(host.Platform) {
		return nil, none, nil
	}
	integration, err := svc.configuredMicrosoftConditionalAccess(ctx)
	if err != nil || integration == nil {
		return nil, none, err
	}
	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return nil, none, ctxerr.Wrap(ctx, err, "load app config")
	}
	if !appConfig.Integrations.EntraConditionalAccess.EnableIOSIPadOS {
		return nil, none, nil
	}
	state, err := svc.ds.GetAppleMobileConditionalAccessState(ctx, host.ID)
	switch {
	case fleet.IsNotFound(err):
		return nil, none, nil
	case err != nil:
		return nil, none, ctxerr.Wrap(ctx, err, "get Apple mobile conditional access state")
	}
	return integration, *state, nil
}

// microsoftConditionalAccessSignInRequired returns the integration when an iOS or iPadOS
// host should sign in to Microsoft from the web clip, or nil. Every check made before a
// one-time token is created belongs here or in microsoftSignInRequired. It only reads.
func (svc *Service) microsoftConditionalAccessSignInRequired(ctx context.Context, host *fleet.Host) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
	integration, state, err := svc.appleMobileMicrosoftConditionalAccess(ctx, host)
	if err != nil || integration == nil || !microsoftSignInRequired(state) {
		return nil, err
	}
	return integration, nil
}

func microsoftSignInRequired(state fleet.AppleMobileConditionalAccessState) bool {
	return state.Enrolled && !state.Registered
}

func (svc *Service) GetMicrosoftConditionalAccessWebClipState(ctx context.Context, host *fleet.Host) (fleet.MicrosoftConditionalAccessWebClipState, error) {
	// skipauth: The host is authenticated by its device token or UUID.
	svc.authz.SkipAuthorization(ctx)

	integration, state, err := svc.appleMobileMicrosoftConditionalAccess(ctx, host)
	if err != nil || integration == nil {
		return fleet.MicrosoftConditionalAccessWebClipState{}, err
	}
	return fleet.MicrosoftConditionalAccessWebClipState{
		SignInRequired: microsoftSignInRequired(state),
		NonCompliant:   state.NonCompliant,
	}, nil
}

////////////////////////////////////////////////////////////////////////////////
// POST /api/_version_/fleet/device/{token}/conditional_access/microsoft
////////////////////////////////////////////////////////////////////////////////

type startDeviceMicrosoftConditionalAccessSignInRequest struct {
	Token string `url:"token"`
	// Secret is the one in the web clip's link.
	Secret string `json:"secret"`
}

func (r *startDeviceMicrosoftConditionalAccessSignInRequest) deviceAuthToken() string {
	return r.Token
}

type startDeviceMicrosoftConditionalAccessSignInResponse struct {
	*fleet.MicrosoftConditionalAccessDeviceStatus
	Err error `json:"error,omitempty"`
}

func (r startDeviceMicrosoftConditionalAccessSignInResponse) Error() error { return r.Err }

func startDeviceMicrosoftConditionalAccessSignInEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	host, ok := hostctx.FromContext(ctx)
	if !ok {
		err := ctxerr.Wrap(ctx, fleet.NewAuthRequiredError("internal error: missing host from request context"))
		return startDeviceMicrosoftConditionalAccessSignInResponse{Err: err}, nil
	}
	req := request.(*startDeviceMicrosoftConditionalAccessSignInRequest)
	status, err := svc.StartMicrosoftConditionalAccessSignIn(ctx, host, req.Secret)
	if err != nil {
		return startDeviceMicrosoftConditionalAccessSignInResponse{Err: err}, nil
	}
	return startDeviceMicrosoftConditionalAccessSignInResponse{MicrosoftConditionalAccessDeviceStatus: status}, nil
}

func (svc *Service) StartMicrosoftConditionalAccessSignIn(ctx context.Context, host *fleet.Host, secret string) (*fleet.MicrosoftConditionalAccessDeviceStatus, error) {
	// skipauth: The host is authenticated by its device token or UUID.
	svc.authz.SkipAuthorization(ctx)

	// Counting an attempt is a read-then-write.
	ctx = ctxdb.RequirePrimary(ctx, true)
	status := &fleet.MicrosoftConditionalAccessDeviceStatus{}
	integration, err := svc.microsoftConditionalAccessSignInRequired(ctx, host)
	if err != nil || integration == nil {
		return status, err
	}
	// Checked before the attempt is counted, so that someone who only knows the host's UUID
	// can't use up its attempts.
	validSecret, err := svc.ds.VerifyEntraSignInSecret(ctx, host.UUID, secret)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "verify entra sign-in secret")
	}
	if !validSecret {
		// Nothing else tells an admin that the web clip's profile has to be fixed or resent.
		svc.logger.WarnContext(ctx, "microsoft conditional access sign-in refused: web clip link has a missing or old secret", "host_id", host.ID)
		return status, nil
	}

	regToken, tokenHash, err := newMicrosoftRegistrationToken()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "create microsoft registration token")
	}
	// Built before the attempt is counted: it only fails on a relay URL no sign-in can use.
	signInURL, err := microsoftDeviceSignInURL(svc.config.MicrosoftCompliancePartner.ProxyURI, integration.TenantID, regToken)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build microsoft sign-in url")
	}
	started, err := svc.ds.StartMicrosoftConditionalAccessRegistration(ctx, host.UUID, integration.TenantID, tokenHash, microsoftRegistrationTokenTTL)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "start microsoft conditional access registration")
	}
	if !started {
		// Nothing else tells an admin why the host can't sign in.
		svc.logger.WarnContext(ctx, "microsoft conditional access sign-in blocked by the retry cap", "host_id", host.ID)
		return status, nil
	}
	status.SignInURL = signInURL
	return status, nil
}

func newMicrosoftRegistrationToken() (string, []byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	regToken := base64.RawURLEncoding.EncodeToString(b)
	return regToken, hashMicrosoftRegistrationToken(regToken), nil
}

// hashMicrosoftRegistrationToken is both what is stored and, in hex, the nonce fleetdm.com
// asks Microsoft to put in the ID token.
func hashMicrosoftRegistrationToken(regToken string) []byte {
	h := sha256.Sum256([]byte(regToken))
	return h[:]
}

func microsoftDeviceSignInURL(proxyURI, tenantID, regToken string) (string, error) {
	u, err := url.Parse(strings.TrimRight(proxyURI, "/"))
	if err != nil {
		return "", fmt.Errorf("parse microsoft_compliance_partner.proxy_uri: %w", err)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("microsoft_compliance_partner.proxy_uri must be an absolute http(s) URL")
	}
	q := url.Values{}
	q.Set("entraTenantId", tenantID)
	q.Set("token", regToken)
	return u.String() + microsoftDeviceSignInPath + "?" + q.Encode(), nil
}

////////////////////////////////////////////////////////////////////////////////
// POST /api/_version_/fleet/microsoft_conditional_access/register
////////////////////////////////////////////////////////////////////////////////

type registerMicrosoftConditionalAccessDeviceRequest struct {
	fleet.MicrosoftConditionalAccessRegistration
	secret string
}

func (registerMicrosoftConditionalAccessDeviceRequest) DecodeRequest(ctx context.Context, r *http.Request) (any, error) {
	var req registerMicrosoftConditionalAccessDeviceRequest
	if err := json.NewDecoder(r.Body).Decode(&req.MicrosoftConditionalAccessRegistration); err != nil {
		return nil, ctxerr.Wrap(ctx, &fleet.BadRequestError{Message: "invalid request body", InternalErr: err})
	}
	req.secret = string(token.FromHTTPRequest(r))
	return &req, nil
}

type registerMicrosoftConditionalAccessDeviceResponse struct {
	Result fleet.MicrosoftConditionalAccessRegisterResult `json:"result,omitempty"`
	Err    error                                          `json:"error,omitempty"`
}

func (r registerMicrosoftConditionalAccessDeviceResponse) Error() error { return r.Err }

func registerMicrosoftConditionalAccessDeviceEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*registerMicrosoftConditionalAccessDeviceRequest)
	result, err := svc.RegisterMicrosoftConditionalAccessDevice(ctx, req.secret, req.MicrosoftConditionalAccessRegistration)
	if err != nil {
		return registerMicrosoftConditionalAccessDeviceResponse{Err: err}, nil
	}
	return registerMicrosoftConditionalAccessDeviceResponse{Result: result}, nil
}

func (svc *Service) RegisterMicrosoftConditionalAccessDevice(
	ctx context.Context, secret string, reg fleet.MicrosoftConditionalAccessRegistration,
) (fleet.MicrosoftConditionalAccessRegisterResult, error) {
	// skipauth: fleetdm.com authenticates with this server's secret, checked below.
	svc.authz.SkipAuthorization(ctx)

	ctx = ctxdb.RequirePrimary(ctx, true)
	integration, err := svc.configuredMicrosoftConditionalAccess(ctx)
	if err != nil {
		return "", err
	}
	if integration == nil || secret == "" || integration.ProxyServerSecret == "" ||
		subtle.ConstantTimeCompare([]byte(secret), []byte(integration.ProxyServerSecret)) != 1 {
		return "", fleet.NewAuthFailedError("invalid microsoft conditional access secret")
	}
	result, err := svc.registerMicrosoftConditionalAccessDevice(ctx, integration, reg)
	if err != nil {
		// fleetdm.com shows the result page, so the failure is recorded here.
		svc.logger.ErrorContext(ctx, "register microsoft conditional access device", "err", err)
		ctxerr.Handle(ctx, err)
		return fleet.MicrosoftConditionalAccessRegisterError, nil
	}
	return result, nil
}

// registerMicrosoftConditionalAccessDevice stores the Entra device ID and user from the
// ID token on the host the one-time token belongs to. The host comes only from that token.
func (svc *Service) registerMicrosoftConditionalAccessDevice(
	ctx context.Context, integration *fleet.ConditionalAccessMicrosoftIntegration, reg fleet.MicrosoftConditionalAccessRegistration,
) (fleet.MicrosoftConditionalAccessRegisterResult, error) {
	refuse := func(reason string, args ...any) (fleet.MicrosoftConditionalAccessRegisterResult, error) {
		svc.logger.WarnContext(ctx, "microsoft conditional access registration refused", append([]any{"reason", reason}, args...)...)
		return fleet.MicrosoftConditionalAccessRegisterNotAllowed, nil
	}
	if reg.Token == "" {
		return refuse("missing one-time token")
	}
	tokenHash := hashMicrosoftRegistrationToken(reg.Token)
	// Consumed before anything else is checked, so a token is good for one call whatever its result.
	hostUUID, err := svc.ds.ConsumeMicrosoftConditionalAccessRegistrationToken(ctx, integration.TenantID, tokenHash)
	switch {
	case fleet.IsNotFound(err):
		return refuse("unknown, used or expired one-time token")
	case err != nil:
		return "", ctxerr.Wrap(ctx, err, "consume microsoft registration token")
	}
	// The setting can be turned off while the end user is signing in.
	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "load app config")
	}
	if !appConfig.Integrations.EntraConditionalAccess.EnableIOSIPadOS {
		return refuse("iOS and iPadOS are turned off", "host_uuid", hostUUID)
	}
	host, err := svc.ds.HostByUUID(ctx, hostUUID)
	switch {
	case fleet.IsNotFound(err):
		return refuse("host deleted", "host_uuid", hostUUID)
	case err != nil:
		return "", ctxerr.Wrap(ctx, err, "get host by uuid")
	}
	if !fleet.IsAppleMobilePlatform(host.Platform) {
		return refuse("not an iOS or iPadOS host", "host_id", host.ID)
	}
	state, err := svc.ds.GetAppleMobileConditionalAccessState(ctx, host.ID)
	switch {
	case fleet.IsNotFound(err):
		return refuse("host deleted", "host_uuid", hostUUID)
	case err != nil:
		return "", ctxerr.Wrap(ctx, err, "get Apple mobile conditional access state")
	}
	if !state.Enrolled {
		return refuse("host not enrolled", "host_id", host.ID)
	}
	if state.Registered {
		return refuse("host already registered", "host_id", host.ID)
	}

	clientID := svc.config.MicrosoftCompliancePartner.ClientID
	if clientID == "" {
		return "", ctxerr.New(ctx, "microsoft_compliance_partner.client_id is not set")
	}
	claims, err := verifyEntraDeviceToken(ctx, reg.IDToken, integration.TenantID, clientID, svc.clock.Now())
	if err != nil {
		if _, ok := errors.AsType[entraSigningKeysError](err); ok {
			return "", ctxerr.Wrap(ctx, err, "verify Entra ID token")
		}
		return refuse("invalid ID token: "+err.Error(), "host_id", host.ID)
	}
	if !hmac.Equal([]byte(claims.Nonce), []byte(hex.EncodeToString(tokenHash))) {
		return refuse("nonce mismatch", "host_id", host.ID)
	}
	upn := claims.PreferredUsername
	if !microsoft_mdm.IsValidUPN(upn) {
		return refuse("invalid preferred_username", "host_id", host.ID)
	}

	// Read before it's overwritten. A host that enrolled again keeps its old ID until this sign-in.
	var replacedDeviceID string
	previous, err := svc.ds.LoadHostConditionalAccessStatus(ctx, host.ID)
	switch {
	case err == nil:
		if previous.DeviceID != claims.DeviceID {
			replacedDeviceID = previous.DeviceID
		}
	case !fleet.IsNotFound(err):
		return "", ctxerr.Wrap(ctx, err, "load host conditional access status")
	}

	if _, err := svc.ds.CreateHostConditionalAccessStatus(ctx, host.ID, claims.DeviceID, upn, true); err != nil {
		if _, ok := errors.AsType[*fleet.ConflictError](err); ok {
			return refuse("Entra device ID belongs to another host", "host_id", host.ID, "entra_device_id", claims.DeviceID)
		}
		if fleet.IsNotFound(err) {
			return refuse("host deleted", "host_uuid", hostUUID)
		}
		return "", ctxerr.Wrap(ctx, err, "create host conditional access status")
	}
	svc.logger.InfoContext(ctx, "registered Entra device ID from the web clip sign-in",
		"host_id", host.ID, "entra_device_id", claims.DeviceID)

	// The device ID is stored, so the activity is logged even if fleetdm.com disconnects, and a
	// failure doesn't change the result. The error carries the change to keep a trail of it.
	ctx = context.WithoutCancel(ctx)
	if err := svc.NewActivity(ctx, nil, fleet.ActivityTypeSetHostEntraDeviceID{
		HostID:                 host.ID,
		HostDisplayName:        host.DisplayName(),
		EntraDeviceID:          claims.DeviceID,
		EntraUserPrincipalName: upn,
		ReplacedEntraDeviceID:  replacedDeviceID,
	}); err != nil {
		err = ctxerr.Wrapf(ctx, err, "create activity for host %d entra device id %q, replaced %q", host.ID, claims.DeviceID, replacedDeviceID)
		svc.logger.ErrorContext(ctx, "finish microsoft device registration", "host_id", host.ID, "err", err)
		ctxerr.Handle(ctx, err)
	}
	return fleet.MicrosoftConditionalAccessRegisterDone, nil
}
