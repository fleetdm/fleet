package service

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/WatchBeam/clock"
	"github.com/fleetdm/fleet/v4/pkg/mdm"
	shared_mdm "github.com/fleetdm/fleet/v4/pkg/mdm"
	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	"github.com/fleetdm/fleet/v4/server/mdm/android/service/androidmgmt"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/google/uuid"
	"google.golang.org/api/androidmanagement/v1"
	"google.golang.org/api/googleapi"
)

// Used for overriding the private key validation in testing
var testSetEmptyPrivateKey bool

const (
	DefaultSignupSSEInterval = 3 * time.Second
	// SignupSSESuccess is the SSE event sent on the wire when the Android
	// enterprise signup completes. Spec-compliant SSE framing ("data: " field + blank-line terminator).
	SignupSSESuccess = "data: Android Enterprise successfully connected\n\n"
)

type Service struct {
	logger           *slog.Logger
	authz            *authz.Authorizer
	ds               fleet.AndroidDatastore
	fleetDS          fleet.Datastore
	androidAPIClient androidmgmt.Client
	newActivity      fleet.NewActivityFunc
	serverPrivateKey string

	// Android agent configuration
	androidAgentConfig config.AndroidAgentConfig

	// SignupSSEInterval can be overwritten in tests.
	SignupSSEInterval time.Duration
	// AllowLocalhostServerURL is set during tests.
	AllowLocalhostServerURL bool
	keyValueStore           fleet.KeyValueStore
	clock                   clock.Clock
	installReapTimeout      time.Duration
	// oneTimeEnrollSecrets puts a one-time, host-bound enroll secret in the Fleet agent's managed configuration instead of the
	// host's fleet enroll secret.
	oneTimeEnrollSecrets bool
}

func NewService(
	ctx context.Context,
	logger *slog.Logger,
	ds fleet.AndroidDatastore,
	licenseKey string,
	serverPrivateKey string,
	fleetDS fleet.Datastore,
	newActivity fleet.NewActivityFunc,
	androidAgentConfig config.AndroidAgentConfig,
	keyValueStore fleet.KeyValueStore,
	opts ...ServiceOption,
) (android.Service, error) {
	client := NewAMAPIClient(ctx, logger, licenseKey)
	opts = append([]ServiceOption{WithKeyValueStore(keyValueStore)}, opts...)
	return NewServiceWithClient(logger, ds, client, serverPrivateKey, fleetDS, newActivity, androidAgentConfig, opts...)
}

// ServiceOption configures optional dependencies of the android service.
type ServiceOption func(*Service)

// WithKeyValueStore provides the store backing BYOD IdP sessions.
func WithKeyValueStore(kv fleet.KeyValueStore) ServiceOption {
	return func(s *Service) { s.keyValueStore = kv }
}

// WithClock replaces the clock, for tests.
func WithClock(clk clock.Clock) ServiceOption {
	return func(s *Service) { s.clock = clk }
}

// WithInstallReapTimeout sets how long a setup experience app install can go unreported
// by the device before it is marked failed. Zero or less keeps it pending indefinitely.
func WithInstallReapTimeout(d time.Duration) ServiceOption {
	return func(s *Service) { s.installReapTimeout = d }
}

// WithOneTimeEnrollSecrets mirrors the mdm.android_one_time_enroll_secrets server configuration.
func WithOneTimeEnrollSecrets(enabled bool) ServiceOption {
	return func(s *Service) { s.oneTimeEnrollSecrets = enabled }
}

func NewServiceWithClient(
	logger *slog.Logger,
	ds fleet.AndroidDatastore,
	client androidmgmt.Client,
	serverPrivateKey string,
	fleetDS fleet.Datastore,
	newActivity fleet.NewActivityFunc,
	androidAgentConfig config.AndroidAgentConfig,
	opts ...ServiceOption,
) (android.Service, error) {
	authorizer, err := authz.NewAuthorizer()
	if err != nil {
		return nil, fmt.Errorf("new authorizer: %w", err)
	}

	svc := &Service{
		clock:              clock.C,
		logger:             logger,
		authz:              authorizer,
		ds:                 ds,
		androidAPIClient:   client,
		serverPrivateKey:   serverPrivateKey,
		SignupSSEInterval:  DefaultSignupSSEInterval,
		fleetDS:            fleetDS,
		newActivity:        newActivity,
		androidAgentConfig: androidAgentConfig,
	}
	for _, opt := range opts {
		opt(svc)
	}

	// OK to use background context here because this function is only called during server bootstrap
	// Setting the secret here ensures that we don't have to configure it in lots of different places
	// when using the proxy client.
	ctx := context.Background()
	secret, err := svc.getClientAuthenticationSecret(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting client authentication secret")
	}
	_ = svc.androidAPIClient.SetAuthenticationSecret(secret)

	return svc, nil
}

// NewAMAPIClient creates the appropriate AMAPI client based on environment configuration.
func NewAMAPIClient(ctx context.Context, logger *slog.Logger, licenseKey string) androidmgmt.Client {
	var client androidmgmt.Client
	getEnv := dev_mode.Env
	if getEnv("FLEET_DEV_ANDROID_GOOGLE_CLIENT") == "1" || strings.ToUpper(getEnv("FLEET_DEV_ANDROID_GOOGLE_CLIENT")) == "ON" {
		client = androidmgmt.NewGoogleClient(ctx, logger, getEnv)
	} else {
		client = androidmgmt.NewProxyClient(ctx, logger, licenseKey, getEnv)
	}
	return androidmgmt.NewRetryClient(client, logger)
}

func newErrResponse(err error) android.DefaultResponse {
	return android.DefaultResponse{Err: err}
}

func enterpriseSignupEndpoint(ctx context.Context, _ interface{}, svc android.Service) fleet.Errorer {
	result, err := svc.EnterpriseSignup(ctx)
	if err != nil {
		return newErrResponse(err)
	}
	return android.EnterpriseSignupResponse{Url: result.Url}
}

func (svc *Service) EnterpriseSignup(ctx context.Context) (*android.SignupDetails, error) {
	if err := svc.authz.Authorize(ctx, &android.Enterprise{}, fleet.ActionWrite); err != nil {
		return nil, err
	}

	// Check if server private key is configured (required for Android MDM)
	if err := svc.checkServerPrivateKey(ctx); err != nil {
		return nil, err
	}

	// Before checking if Android is already configured, verify if existing enterprise still exists
	// This ensures we detect enterprise deletion even if user goes directly to signup page
	if err := svc.VerifyExistingEnterpriseIfAny(ctx); err != nil {
		// If verification returns NotFound (enterprise was deleted), continue with signup
		// Other errors should be returned as-is
		if !fleet.IsNotFound(err) {
			return nil, err
		}
	}

	appConfig, err := svc.checkIfAndroidAlreadyConfigured(ctx)
	if err != nil {
		return nil, err
	}

	serverURL := appConfig.ServerSettings.ServerURL
	u, err := url.Parse(serverURL)
	if err != nil {
		return nil, &fleet.BadRequestError{Message: "parsing Fleet server URL: " + err.Error(), InternalErr: err}
	}
	if !svc.AllowLocalhostServerURL {
		host := u.Hostname()
		if host == "localhost" || host == "127.0.0.1" || host == "::1" {
			return nil, &fleet.BadRequestError{Message: fmt.Sprintf("Android Enterprise cannot be enabled with localhost server URL: %s", serverURL)}
		}
	}

	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return nil, fleet.ErrNoContext
	}
	id, err := svc.ds.CreateEnterprise(ctx, vc.User.ID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating enterprise")
	}

	// signupToken is used to authenticate the signup callback URL -- to ensure that the callback came from our Android enterprise signup flow
	signupToken, err := server.GenerateRandomURLSafeText(32)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "generating Android enterprise signup token")
	}

	callbackURL := fmt.Sprintf("%s/api/v1/fleet/android_enterprise/connect/%s", appConfig.ServerSettings.ServerURL, signupToken)
	signupDetails, err := svc.androidAPIClient.SignupURLsCreate(ctx, appConfig.ServerSettings.ServerURL, callbackURL)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating signup url")
	}

	err = svc.ds.UpdateEnterprise(ctx, &android.EnterpriseDetails{
		Enterprise: android.Enterprise{
			ID: id,
		},
		SignupName:  signupDetails.Name,
		SignupToken: signupToken,
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "updating enterprise")
	}

	return signupDetails, nil
}

func (svc *Service) checkServerPrivateKey(ctx context.Context) error {
	if testSetEmptyPrivateKey {
		return &fleet.BadRequestError{
			Message: "missing required private key. Learn how to configure the private key here: https://fleetdm.com/learn-more-about/fleet-server-private-key",
		}
	}

	if svc.serverPrivateKey == "" {
		return &fleet.BadRequestError{
			Message: "missing required private key. Learn how to configure the private key here: https://fleetdm.com/learn-more-about/fleet-server-private-key",
		}
	}

	return nil
}

func (svc *Service) checkIfAndroidAlreadyConfigured(ctx context.Context) (*fleet.AppConfig, error) {
	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting app config")
	}
	if appConfig.MDM.AndroidEnabledAndConfigured {
		return nil, fleet.NewInvalidArgumentError("android",
			"Android is already enabled and configured").WithStatus(http.StatusConflict)
	}
	return appConfig, nil
}

type enterpriseSignupCallbackRequest struct {
	SignupToken     string `url:"token"`
	EnterpriseToken string `query:"enterpriseToken"`
}

type enterpriseSignupCallbackResponse struct {
	Err error `json:"error,omitempty"`
}

func (res enterpriseSignupCallbackResponse) Error() error { return res.Err }

//go:embed enterpriseCallback.html
var enterpriseCallbackHTML []byte

func (res enterpriseSignupCallbackResponse) HijackRender(_ context.Context, w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_, _ = w.Write(enterpriseCallbackHTML)
}

func enterpriseSignupCallbackEndpoint(ctx context.Context, request interface{}, svc android.Service) fleet.Errorer {
	req := request.(*enterpriseSignupCallbackRequest)
	err := svc.EnterpriseSignupCallback(ctx, req.SignupToken, req.EnterpriseToken)
	return enterpriseSignupCallbackResponse{Err: err}
}

// EnterpriseSignupCallback handles the callback from Google UI during signup flow.
// signupToken is for authentication with Fleet server
// enterpriseToken is for authentication with Google
func (svc *Service) EnterpriseSignupCallback(ctx context.Context, signupToken string, enterpriseToken string) error {
	// Authorization is done by GetEnterpriseBySignupToken below.
	// We call SkipAuthorization here to avoid explicitly calling it when errors occur.
	// Also, this method call will fail if ProxyClient (Google Project) is not configured.
	svc.authz.SkipAuthorization(ctx)

	appConfig, err := svc.checkIfAndroidAlreadyConfigured(ctx)
	if err != nil {
		return err
	}

	enterprise, err := svc.ds.GetEnterpriseBySignupToken(ctx, signupToken)
	switch {
	case fleet.IsNotFound(err):
		return authz.ForbiddenWithInternal("invalid signup token", nil, nil, nil)
	case err != nil:
		return ctxerr.Wrap(ctx, err, "getting enterprise")
	}

	// pubSubToken is used to authenticate the pubsub push endpoint -- to ensure that the push came from our Android enterprise
	pubSubToken, err := server.GenerateRandomURLSafeText(64)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "generating pubsub token")
	}
	err = svc.ds.InsertOrReplaceMDMConfigAsset(ctx, fleet.MDMConfigAsset{
		Name:  fleet.MDMAssetAndroidPubSubToken,
		Value: []byte(pubSubToken),
	})
	if err != nil {
		return ctxerr.Wrap(ctx, err, "inserting pubsub authentication token")
	}

	createRsp, err := svc.androidAPIClient.EnterprisesCreate(
		ctx,
		androidmgmt.EnterprisesCreateRequest{
			Enterprise: androidmanagement.Enterprise{
				EnabledNotificationTypes: []string{
					string(android.PubSubEnrollment),
					string(android.PubSubStatusReport),
					string(android.PubSubCommand),
					string(android.PubSubUsageLogs),
				},
			},
			EnterpriseToken: enterpriseToken,
			SignupURLName:   enterprise.SignupName,
			PubSubPushURL:   appConfig.ServerSettings.ServerURL + pubSubPushPath + "?token=" + pubSubToken,
			ServerURL:       appConfig.ServerSettings.ServerURL,
		},
	)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "creating enterprise")
	}

	if createRsp.FleetServerSecret != "" {
		err = svc.ds.InsertOrReplaceMDMConfigAsset(ctx, fleet.MDMConfigAsset{
			Name:  fleet.MDMAssetAndroidFleetServerSecret,
			Value: []byte(createRsp.FleetServerSecret),
		})
		if err != nil {
			return ctxerr.Wrap(ctx, err, "inserting pubsub authentication token")
		}
		_ = svc.androidAPIClient.SetAuthenticationSecret(createRsp.FleetServerSecret)
	}

	enterpriseID := strings.TrimPrefix(createRsp.EnterpriseName, "enterprises/")
	enterprise.EnterpriseID = enterpriseID
	if createRsp.TopicName != "" {
		topicID, err := topicIDFromName(createRsp.TopicName)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "parsing topic name")
		}
		enterprise.TopicID = topicID
	}
	err = svc.ds.UpdateEnterprise(ctx, enterprise)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "updating enterprise")
	}

	policyName := fmt.Sprintf("%s/policies/%s", enterprise.Name(), fmt.Sprintf("%d", android.DefaultAndroidPolicyID))
	_, err = svc.androidAPIClient.EnterprisesPoliciesPatch(ctx, policyName, &androidmanagement.Policy{
		StatusReportingSettings: &androidmanagement.StatusReportingSettings{
			DeviceSettingsEnabled:        true,
			MemoryInfoEnabled:            true,
			NetworkInfoEnabled:           true,
			DisplayInfoEnabled:           true,
			PowerManagementEventsEnabled: true,
			HardwareStatusEnabled:        true,
			SystemPropertiesEnabled:      true,
			SoftwareInfoEnabled:          true, // Android OS version, etc.
			CommonCriteriaModeEnabled:    true,
			// applicationReports take a lot of space in device status reports. They are not free -- our current cost is $40 per TiB (2025-02-20).
			ApplicationReportsEnabled:    true,
			ApplicationReportingSettings: nil,
		},
	}, androidmgmt.PoliciesPatchOpts{ExcludeApps: true})
	if err != nil && !androidmgmt.IsNotModifiedError(err) {
		return ctxerr.Wrapf(ctx, err, "patching %d policy", android.DefaultAndroidPolicyID)
	}

	err = svc.ds.DeleteOtherEnterprises(ctx, enterprise.ID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "deleting temp enterprises")
	}

	err = svc.ds.SetAndroidEnabledAndConfigured(ctx, true)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "setting android enabled and configured")
	}

	user, err := svc.ds.UserOrDeletedUserByID(ctx, enterprise.UserID)
	switch {
	case fleet.IsNotFound(err):
		// This should never happen.
		svc.logger.ErrorContext(ctx, "User that created the Android enterprise was not found", "user_id", enterprise.UserID)
	case err != nil:
		return ctxerr.Wrap(ctx, err, "getting user")
	}

	if err = svc.newActivity(ctx, user, fleet.ActivityTypeEnabledAndroidMDM{}); err != nil {
		return ctxerr.Wrap(ctx, err, "create activity for enabled Android MDM")
	}

	return nil
}

func topicIDFromName(name string) (string, error) {
	lastSlash := strings.LastIndex(name, "/")
	if lastSlash == -1 || lastSlash == len(name)-1 {
		return "", fmt.Errorf("topic name %s is not a fully-qualified name", name)
	}
	return name[lastSlash+1:], nil
}

func getEnterpriseEndpoint(ctx context.Context, _ interface{}, svc android.Service) fleet.Errorer {
	enterprise, err := svc.GetEnterprise(ctx)
	if err != nil {
		return android.DefaultResponse{Err: err}
	}
	return android.GetEnterpriseResponse{EnterpriseID: enterprise.EnterpriseID}
}

func (svc *Service) GetEnterprise(ctx context.Context) (*android.Enterprise, error) {
	if err := svc.authz.Authorize(ctx, &android.Enterprise{}, fleet.ActionRead); err != nil {
		return nil, err
	}
	enterprise, err := svc.ds.GetEnterprise(ctx)
	switch {
	case fleet.IsNotFound(err):
		return nil, fleet.NewInvalidArgumentError("enterprise", "No enterprise found").WithStatus(http.StatusNotFound)
	case err != nil:
		return nil, ctxerr.Wrap(ctx, err, "getting enterprise")
	}

	return enterprise, nil
}

func deleteEnterpriseEndpoint(ctx context.Context, _ interface{}, svc android.Service) fleet.Errorer {
	err := svc.DeleteEnterprise(ctx)
	return android.DefaultResponse{Err: err}
}

func (svc *Service) DeleteEnterprise(ctx context.Context) error {
	if err := svc.authz.Authorize(ctx, &android.Enterprise{}, fleet.ActionWrite); err != nil {
		return err
	}

	// Get enterprise
	enterprise, err := svc.ds.GetEnterprise(ctx)
	switch {
	case fleet.IsNotFound(err):
		// No enterprise to delete
	case err != nil:
		return ctxerr.Wrap(ctx, err, "getting enterprise")
	default:
		secret, err := svc.getClientAuthenticationSecret(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "getting client authentication secret")
		}
		_ = svc.androidAPIClient.SetAuthenticationSecret(secret)
		err = svc.androidAPIClient.EnterpriseDelete(ctx, enterprise.Name())
		if err != nil {
			return ctxerr.Wrap(ctx, err, "deleting enterprise via Google API")
		}
	}

	err = svc.ds.DeleteZeroTouchEnrollmentTokens(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "deleting zero-touch enrollment tokens")
	}

	err = svc.ds.DeleteAllEnterprises(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "deleting enterprises")
	}

	err = svc.ds.SetAndroidEnabledAndConfigured(ctx, false)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "clearing android enabled and configured")
	}

	err = svc.ds.BulkSetAndroidHostsUnenrolled(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "bulk set android hosts as unenrolled")
	}

	err = svc.ds.MarkAllPendingAndroidVPPInstallsAsFailed(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "marking pending android vpp installs as failed")
	}

	if err = svc.newActivity(ctx, authz.UserFromContext(ctx), fleet.ActivityTypeDisabledAndroidMDM{}); err != nil {
		return ctxerr.Wrap(ctx, err, "create activity for disabled Android MDM")
	}

	err = svc.ds.DeleteMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetAndroidPubSubToken, fleet.MDMAssetAndroidFleetServerSecret})
	if err != nil {
		return ctxerr.Wrap(ctx, err, "deleting MDM Android encrypted config assets")
	}

	return nil
}

type enrollmentTokenRequest struct {
	EnrollSecret string `query:"enroll_secret"`
	FullyManaged bool   `query:"fully_managed"`
	IdpUUID      string // resolved from the session; carried in the token, never read from the request
	IdpSessionID string // from the BYOD IdP cookie, if any
}

func (enrollmentTokenRequest) DecodeRequest(ctx context.Context, r *http.Request) (interface{}, error) {
	enrollSecret := r.URL.Query().Get("enroll_secret")
	if enrollSecret == "" {
		return nil, &fleet.BadRequestError{
			Message: "enroll_secret is required",
		}
	}

	fullyManaged := false
	fullyManagedParam := r.URL.Query().Get("fully_managed")
	if fullyManagedParam == "true" || fullyManagedParam == "1" {
		fullyManaged = true
	}

	byodIdpCookie, err := r.Cookie(mdm.BYODIdpCookieName)

	if err == http.ErrNoCookie {
		// We do not fail here if no cookie is found, we validate later down the line if it's required
		return &enrollmentTokenRequest{
			EnrollSecret: enrollSecret,
			FullyManaged: fullyManaged,
		}, nil
	}

	if err != nil {
		return nil, &fleet.BadRequestError{
			Message:     "something went wrong parsing the boyd idp cookie",
			InternalErr: err,
		}
	}

	if err = byodIdpCookie.Valid(); err != nil {
		return nil, &fleet.BadRequestError{
			Message:     "boyd idp cookie is not valid",
			InternalErr: err,
		}
	}

	return &enrollmentTokenRequest{
		EnrollSecret: enrollSecret,
		IdpSessionID: byodIdpCookie.Value,
		FullyManaged: fullyManaged,
	}, nil
}

type enrollmentTokenResponse struct {
	*android.EnrollmentToken
	android.DefaultResponse
	// clearIdPCookie ends the IdP session for a fully managed enrollment so the
	// next device enrolled from the same browser authenticates again.
	clearIdPCookie bool
}

func (r enrollmentTokenResponse) SetCookies(_ context.Context, w http.ResponseWriter) {
	if !r.clearIdPCookie {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     mdm.BYODIdpCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func enrollmentTokenEndpoint(ctx context.Context, request interface{}, svc android.Service) fleet.Errorer {
	// This endpoint is unauthenticated (gated only by the enroll secret), so don't let requests hold
	// connections open for minutes while the AMAPI quota is exhausted; the device can request again.
	ctx = androidmgmt.WithoutRetry(ctx)
	req := request.(*enrollmentTokenRequest)
	token, err := svc.CreateEnrollmentToken(ctx, req.EnrollSecret, req.IdpSessionID, req.FullyManaged)
	if err != nil {
		return android.DefaultResponse{Err: err}
	}
	return enrollmentTokenResponse{
		EnrollmentToken: token,
		clearIdPCookie:  req.FullyManaged && req.IdpSessionID != "",
	}
}

func (svc *Service) CreateEnrollmentToken(ctx context.Context, enrollSecret, idpSessionID string, fullyManaged bool) (*android.EnrollmentToken, error) {
	// Authorization is done by VerifyEnrollSecret below.
	// We call SkipAuthorization here to avoid explicitly calling it when errors occur.
	svc.authz.SkipAuthorization(ctx)

	// Verify the enroll secret before anything that could reveal server
	// configuration state, so callers without a valid secret always get the
	// same response.
	verifiedSecret, err := svc.ds.VerifyEnrollSecret(ctx, enrollSecret)
	switch {
	case fleet.IsNotFound(err):
		return nil, fleet.NewAuthFailedError("invalid secret")
	case err != nil:
		return nil, ctxerr.Wrap(ctx, err, "verifying enroll secret")
	}

	var idpUUID string
	if idpSessionID != "" {
		uuid, err := shared_mdm.ValidateBYODIdPSession(ctx, svc.keyValueStore, svc.clock, idpSessionID)
		var noSession *fleet.AuthRequiredError
		switch {
		case errors.As(err, &noSession):
		case err != nil:
			return nil, ctxerr.Wrap(ctx, err, "resolving byod idp session")
		default:
			idpUUID = uuid
		}
	}

	appCfg, err := svc.checkIfAndroidNotConfigured(ctx, http.StatusConflict)
	if err != nil {
		return nil, err
	}
	if appCfg.MDM.OnlyAllowAndroidZeroTouchEnrollment {
		return nil, &fleet.ZeroTouchOnlyEnrollmentForbiddenError{}
	}

	requiresIdPUUID, err := shared_mdm.RequiresEnrollOTAAuthentication(ctx, svc.ds, enrollSecret, appCfg.MDM.MacOSSetup.EnableEndUserAuthentication)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "checking requirement of ota enrollment authentication")
	}

	if requiresIdPUUID && idpUUID == "" {
		return nil, fleet.NewAuthFailedError("required idp uuid to be set, but none found")
	}

	if idpUUID != "" {
		_, err := svc.ds.GetMDMIdPAccountByUUID(ctx, idpUUID)
		if err != nil {
			iae := &fleet.InvalidArgumentError{}
			iae.Append("IDP UUID", "Failed validating IDP account existence")
			return nil, ctxerr.Wrap(ctx, iae)
		}
	}

	enterprise, err := svc.ds.GetEnterprise(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting enterprise")
	}

	secret, err := svc.getClientAuthenticationSecret(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting client authentication secret")
	}
	_ = svc.androidAPIClient.SetAuthenticationSecret(secret)

	enrollmentTokenRequest, err := json.Marshal(enrollmentTokenRequest{
		EnrollSecret: enrollSecret,
		IdpUUID:      idpUUID,
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "marshalling enrollment token request")
	}

	personalUsageSetting := "PERSONAL_USAGE_ALLOWED"
	if fullyManaged {
		personalUsageSetting = "PERSONAL_USAGE_DISALLOWED"
	}

	var teamID uint
	if id := verifiedSecret.GetTeamID(); id != nil {
		teamID = *id
	}
	policyName, err := svc.EnsureFleetDefaultPolicy(ctx, enterprise.Name(), teamID)
	if err != nil {
		// Enrolling without the setup passcode beats not enrolling; the host still gets it once it's
		// moved to its own policy.
		svc.logger.ErrorContext(ctx, "failed to ensure the fleet's android default policy, enrolling with the global one",
			"fleet_id", teamID, "err", err)
		policyName = fmt.Sprintf("%s/policies/%d", enterprise.Name(), android.DefaultAndroidPolicyID)
	}

	token := &androidmanagement.EnrollmentToken{
		// Default duration is 1 hour

		AdditionalData:     string(enrollmentTokenRequest),
		AllowPersonalUsage: personalUsageSetting,
		PolicyName:         policyName,
		OneTimeOnly:        true,
	}
	token, err = svc.androidAPIClient.EnterprisesEnrollmentTokensCreate(ctx, enterprise.Name(), token)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating Android enrollment token")
	}

	// the token carries the account now; the session has done its job
	if idpUUID != "" {
		if err := shared_mdm.ConsumeBYODIdPSession(ctx, svc.keyValueStore, svc.clock, idpSessionID); err != nil {
			logging.WithErr(ctx, err)
		}
	}

	return &android.EnrollmentToken{
		EnrollmentToken:  token.Value,
		EnrollmentURL:    "https://enterprise.google.com/android/enroll?et=" + token.Value,
		EnrollmentQRCode: token.QrCode,
	}, nil
}

func (svc *Service) checkIfAndroidNotConfigured(ctx context.Context, statusOfError int) (*fleet.AppConfig, error) {
	// This call uses cached_mysql implementation, so it's safe to call it multiple times
	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting app config")
	}
	if !appConfig.MDM.AndroidEnabledAndConfigured {
		return nil, fleet.NewInvalidArgumentError("android",
			"Android MDM is NOT configured").WithStatus(statusOfError)
	}
	return appConfig, nil
}

type enterpriseSSEResponse struct {
	android.DefaultResponse
	done chan string
}

func (r enterpriseSSEResponse) HijackRender(ctx context.Context, w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Transfer-Encoding", "chunked")
	if r.done == nil {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprint(w, "Error: No SSE data available")
		return
	}
	w.WriteHeader(http.StatusOK)
	w.(http.Flusher).Flush()

	for {
		select {
		case <-ctx.Done():
			// Client disconnected; stop holding the response open.
			return
		case data, ok := <-r.done:
			if ok {
				_, _ = fmt.Fprint(w, data)
				w.(http.Flusher).Flush()
			}
			return
		case <-time.After(5 * time.Second):
			// Heartbeat as an SSE comment (line starting with ":"). Comments are
			// ignored by SSE consumers but keep the connection alive for proxies.
			// Blank line (\n\n) terminates the event per spec.
			// https://developer.mozilla.org/en-US/docs/Web/API/Server-sent_events/Using_server-sent_events
			_, _ = fmt.Fprint(w, ":heartbeat\n\n")
			w.(http.Flusher).Flush()
		}
	}
}

func enterpriseSSE(ctx context.Context, _ interface{}, svc android.Service) fleet.Errorer {
	done, err := svc.EnterpriseSignupSSE(ctx)
	if err != nil {
		return android.DefaultResponse{Err: err}
	}
	return enterpriseSSEResponse{done: done}
}

func (svc *Service) EnterpriseSignupSSE(ctx context.Context) (chan string, error) {
	if err := svc.authz.Authorize(ctx, &android.Enterprise{}, fleet.ActionRead); err != nil {
		return nil, err
	}

	// Buffered so the poller's single send can always complete, even if the
	// HTTP handler (HijackRender) has already exited due to client disconnect.
	// Without this, the producer goroutine would leak on an unbuffered channel.
	done := make(chan string, 1)
	go func() {
		if svc.signupSSECheck(ctx, done) {
			return
		}
		for {
			select {
			case <-ctx.Done():
				svc.logger.DebugContext(ctx, "Context cancelled during Android signup SSE")
				return
			case <-time.After(svc.SignupSSEInterval):
				if svc.signupSSECheck(ctx, done) {
					return
				}
			}
		}
	}()

	return done, nil
}

func (svc *Service) signupSSECheck(ctx context.Context, done chan string) bool {
	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		// SSE error event: distinct event type so a client can branch on it.
		// Strip newlines from err so embedded line breaks don't break SSE framing.
		msg := strings.ReplaceAll(err.Error(), "\n", " ")
		done <- fmt.Sprintf("event: error\ndata: Error getting app config: %s\n\n", msg)
		return true
	}
	if appConfig.MDM.AndroidEnabledAndConfigured {
		done <- SignupSSESuccess
		return true
	}
	return false
}

// verifyEnterpriseExistsWithGoogle verifies if the given enterprise still exists in Google API.
// Uses LIST-first approach for efficiency and better error handling.
// Returns fleet.IsNotFound error if enterprise was deleted, nil if verification passed.
func (svc *Service) verifyEnterpriseExistsWithGoogle(ctx context.Context, enterprise *android.Enterprise) error {
	secret, err := svc.getClientAuthenticationSecret(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting client authentication secret")
	}
	_ = svc.androidAPIClient.SetAuthenticationSecret(secret)

	// Get server URL from app config
	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting app config")
	}

	// Use LIST API as primary verification method
	enterprises, err := svc.androidAPIClient.EnterprisesList(ctx, appConfig.ServerSettings.ServerURL)
	if err != nil {
		var gerr *googleapi.Error
		if errors.As(err, &gerr) {
			switch gerr.Code {
			case http.StatusNotFound:
				// Special case: 404 from proxy with deletion confirmation
				if strings.Contains(gerr.Message, "PROXY_VERIFIED_DELETED:") {
					svc.logger.InfoContext(ctx, "enterprise confirmed deleted by proxy", "enterpriseID", enterprise.EnterpriseID)
					svc.cleanupDeletedEnterprise(ctx, enterprise, enterprise.EnterpriseID)
					return fleet.NewInvalidArgumentError("enterprise", "Android Enterprise has been deleted").WithStatus(http.StatusNotFound)
				}
			case http.StatusBadRequest:
				// Bad request might indicate missing headers or invalid request format
				// Don't delete the enterprise in this case
				svc.logger.ErrorContext(ctx, "bad request when verifying enterprise", "error", err)
				return fmt.Errorf("verifying enterprise with Google: %s (check request headers and format)", err.Error())
			case http.StatusUnauthorized, http.StatusForbidden:
				// Authentication/authorization issues - don't delete the enterprise
				svc.logger.ErrorContext(ctx, "authentication/authorization error when verifying enterprise", "error", err)
				return fmt.Errorf("verifying enterprise with Google: authentication error: %w", err)
			}
		}
		// LIST failed - this is likely a technical issue, not deletion
		// Log the error but don't delete the enterprise
		svc.logger.ErrorContext(ctx, "failed to list enterprises", "error", err)
		return fmt.Errorf("verifying enterprise with Google: %s", err.Error())
	}

	// Check if our enterprise is in the list
	enterpriseID := strings.TrimPrefix(enterprise.EnterpriseID, "enterprises/")
	for _, ent := range enterprises {
		if strings.HasSuffix(ent.Name, enterpriseID) {
			// Enterprise exists - verification passed
			return nil
		}
	}

	// Enterprise NOT in list - it's deleted - perform cleanup
	svc.logger.InfoContext(ctx, "enterprise confirmed deleted via LIST API", "enterpriseID", enterpriseID)
	svc.cleanupDeletedEnterprise(ctx, enterprise, enterpriseID)
	return fleet.NewInvalidArgumentError("enterprise", "Android Enterprise has been deleted").WithStatus(http.StatusNotFound)
}

func (svc *Service) VerifyExistingEnterpriseIfAny(ctx context.Context) error {
	// Check if there's an existing enterprise
	enterprise, err := svc.ds.GetEnterprise(ctx)
	switch {
	case fleet.IsNotFound(err):
		// No enterprise exists - this is fine
		return nil
	case err != nil:
		return ctxerr.Wrap(ctx, err, "checking for existing enterprise")
	}

	// Enterprise exists - verify it using the shared method
	return svc.verifyEnterpriseExistsWithGoogle(ctx, enterprise)
}

func (svc *Service) IsEnterpriseAlive(ctx context.Context) (bool, error) {
	enterprise, err := svc.ds.GetEnterprise(ctx)
	switch {
	case fleet.IsNotFound(err):
		return false, nil
	case err != nil:
		return false, ctxerr.Wrap(ctx, err, "checking for existing enterprise")
	case !enterprise.IsValid():
		// Blank enterprise row (no bound ID) is semantically the same as not-found;
		// skip the Google call rather than compare against "enterprises/".
		return false, nil
	}

	secret, err := svc.getClientAuthenticationSecret(ctx)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "getting client authentication secret")
	}
	_ = svc.androidAPIClient.SetAuthenticationSecret(secret)

	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "getting app config")
	}

	enterprises, err := svc.androidAPIClient.EnterprisesList(ctx, appConfig.ServerSettings.ServerURL)
	if err != nil {
		// Fleet's proxy returns 404 when it has no enterprises registered for the caller's
		// Fleet server URL; treat that as a confirmed-missing enterprise, not a probe failure.
		var gerr *googleapi.Error
		if errors.As(err, &gerr) && gerr.Code == http.StatusNotFound {
			return false, nil
		}
		return false, ctxerr.Wrap(ctx, err, "listing enterprises")
	}

	// The direct Google client lists every enterprise in the GCP project without filtering
	// by server URL, so a suffix match can misidentify an unrelated enterprise whose ID
	// ends in ours. Match the full resource name instead.
	wantName := enterprise.Name()
	for _, ent := range enterprises {
		if ent.Name == wantName {
			return true, nil
		}
	}
	return false, nil
}

// cleanupDeletedEnterprise performs the complete cleanup when an enterprise deletion is detected
func (svc *Service) cleanupDeletedEnterprise(ctx context.Context, enterprise *android.Enterprise, enterpriseID string) {
	// Clean up proxy database records by calling proxy DELETE endpoint
	// This ensures the proxy won't return conflicts when creating new signup URLs
	if deleteErr := svc.androidAPIClient.EnterpriseDelete(ctx, enterprise.Name()); deleteErr != nil {
		svc.logger.WarnContext(ctx, "failed to delete proxy records after enterprise deletion (may not exist)", "err", deleteErr)
	}

	// Delete zero-touch enrollment tokens (they reference the enterprise being deleted)
	if deleteErr := svc.ds.DeleteZeroTouchEnrollmentTokens(ctx); deleteErr != nil {
		svc.logger.ErrorContext(ctx, "failed to delete zero-touch enrollment tokens after enterprise deletion", "err", deleteErr)
	}

	// Delete local enterprise records
	if deleteErr := svc.ds.DeleteAllEnterprises(ctx); deleteErr != nil {
		svc.logger.ErrorContext(ctx, "failed to delete local enterprise records after deletion", "err", deleteErr)
	}

	// Turn off Android MDM
	if setErr := svc.ds.SetAndroidEnabledAndConfigured(ctx, false); setErr != nil {
		svc.logger.ErrorContext(ctx, "failed to turn off Android MDM after enterprise deletion", "err", setErr)
	}

	// Unenroll Android hosts
	if unenrollErr := svc.ds.BulkSetAndroidHostsUnenrolled(ctx); unenrollErr != nil {
		svc.logger.ErrorContext(ctx, "failed to unenroll Android hosts after enterprise deletion", "err", unenrollErr)
	}

	if err := svc.ds.MarkAllPendingAndroidVPPInstallsAsFailed(ctx); err != nil {
		svc.logger.ErrorContext(ctx, "failed to mark pending Android VPP installs as failed after enterprise deletion", "err", err)
	}
}

// UnenrollAndroidHost calls AMAPI to delete the device (work profile).
// The actual MDM status flip to Off is performed when Pub/Sub sends DELETED for the device.
func (svc *Service) UnenrollAndroidHost(ctx context.Context, hostID uint) error {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return err
	}

	host, err := svc.fleetDS.HostLite(ctx, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting host for android unenrollment")
	}

	// Check authorization again based on host info for team-based permissions.
	// Runs before the platform check below, which would otherwise answer for
	// hosts the caller has no access to.
	notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(hostID), "unenroll android host")
	if err := svc.authz.AuthorizeOrNotFound(ctx, fleet.MDMCommandAuthz{
		TeamID: host.TeamID,
	}, fleet.ActionWrite, notFoundErr); err != nil {
		return err
	}

	if !fleet.IsAndroidPlatform(host.Platform) {
		svc.logger.DebugContext(ctx, "Skipping Android unenrollment for non-Android host", "host_id", host.ID, "platform", host.Platform)
		return nil // no-op for non-Android hosts
	}

	// BYO unenroll runs an AMAPI WIPE command (which on a BYO/personal device only wipes the work profile, leaving the personal side
	// intact) instead of the EnterprisesDevicesDelete call. host_mdm_actions.wipe_ref is written to drive the work-profile wipe, and
	// the resulting transient "wiping" status is reported as a pending unenroll for BYO Android (see suppressAndroidBYODWipeStatus).
	// The mdm_unenrolled activity is emitted later, when the device removes its work profile and AMAPI sends the resulting
	// STATUS_REPORT (or ENROLLMENT) notification with state=DELETED
	hostMDM, err := svc.fleetDS.GetHostMDM(ctx, host.ID)
	if err != nil && !fleet.IsNotFound(err) {
		return ctxerr.Wrap(ctx, err, "getting host_mdm for android unenrollment")
	}
	isBYO := hostMDM != nil && hostMDM.IsPersonalEnrollment

	if isBYO {
		// A work-profile wipe already in flight (from an earlier Unenroll or Wipe) will unenroll the host when it comes online,
		// so another one would only leave an extra WIPE pending on AMAPI. Read from the primary so a quick second request
		// sees the first one's wipe_ref.
		lockWipe, err := svc.fleetDS.GetHostLockWipeStatus(ctxdb.RequirePrimary(ctx, true), host)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "getting host lock/wipe status for android unenrollment")
		}
		if lockWipe.IsPendingWipe() {
			return ctxerr.Wrap(ctx, &fleet.ConflictError{Message: fleet.CantUnenrollPendingUnenrollMessage}, "unenroll android host")
		}
	}

	// Resolve Android device and enterprise
	ah, err := svc.ds.AndroidHostLiteByHostUUID(ctx, host.UUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting android host by uuid")
	}
	enterprise, err := svc.ds.GetEnterprise(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting android enterprise")
	}
	if ah.Device == nil || ah.Device.DeviceID == "" || enterprise.EnterpriseID == "" {
		return &fleet.BadRequestError{Message: "missing android device or enterprise id"}
	}

	// Authenticate client.
	secret, err := svc.getClientAuthenticationSecret(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting Android authentication secret")
	}
	_ = svc.androidAPIClient.SetAuthenticationSecret(secret)
	deviceName := fmt.Sprintf("enterprises/%s/devices/%s", enterprise.EnterpriseID, ah.Device.DeviceID)

	if isBYO {
		op, err := svc.androidAPIClient.EnterprisesDevicesIssueCommand(ctx, deviceName, &androidmanagement.Command{
			Type:       string(android.MDMAndroidCommandTypeWipe),
			WipeParams: &androidmanagement.WipeParams{},
			Duration:   longCommandDuration,
		})
		if err != nil {
			// If the device no longer exists in Google, treat as already unenrolled.
			//
			// Fleet deliberately does not flip host_mdm.enrolled here, and neither do the
			// other command paths when they map a 404. A single AMAPI 404 is one data point
			// and can be transient, so acting on it would risk unenrolling a live host.
			// reconcile_android_devices settles local state from the full device list Google
			// reports, which is the evidence this decision needs.
			if androidmgmt.IsNotFoundError(err) {
				svc.logger.InfoContext(ctx, "android BYO device already deleted, skipping unenroll wipe",
					"host_id", host.ID, "device_name", deviceName)
				return nil
			}
			if fleetErr := androidmgmt.FleetErrFromAMAPI(err); fleetErr != nil {
				return fleetErr
			}
			return ctxerr.Wrap(ctx, err, "amapi issue byo-unenroll wipe command")
		}

		// Write wipe_ref so device_status flips to "wiping" while the work-profile wipe is in flight.
		cmd := &android.MDMAndroidCommand{
			CommandUUID:   uuid.NewString(),
			HostUUID:      host.UUID,
			OperationName: op.Name,
			CommandType:   string(android.MDMAndroidCommandTypeWipe),
			RawCommand:    marshalRawCommand(&androidmanagement.Command{Type: string(android.MDMAndroidCommandTypeWipe), WipeParams: &androidmanagement.WipeParams{}, Duration: longCommandDuration}),
			Status:        string(android.MDMAndroidCommandStatusPending),
		}
		if err := svc.fleetDS.WipeHostViaAndroidMDM(ctx, host, cmd); err != nil {
			svc.logger.ErrorContext(ctx, "amapi byo-unenroll wipe issued but local persist failed",
				"host_id", host.ID, "operation_name", op.Name, "err", err)
			return ctxerr.Wrap(ctx, err, "persist android byo-unenroll wipe command")
		}

		svc.logger.InfoContext(ctx, "android BYO unenroll wipe issued",
			"host_id", host.ID, "command_uuid", cmd.CommandUUID, "operation_name", op.Name)
		return nil
	}

	if err := svc.androidAPIClient.EnterprisesDevicesDelete(ctx, deviceName); err != nil {
		return ctxerr.Wrap(ctx, err, "amapi delete device")
	}

	return nil
}

// longCommandDuration is the AMAPI Command.duration we set on every command Fleet issues. To match Apple/Windows MDM
// semantics where commands stay queued at the MDM server until delivered, we set this to 10 years — effectively
// "pending forever" for any realistic device lifecycle. AMAPI docs explicitly state "There is no maximum duration."
const longCommandDuration = "315360000s" // 10 * 365 * 24 * 3600

// marshalRawCommand serializes an AMAPI Command to JSON for storage in mdm_android_commands.raw_command.
// Returns a valid sql.Null[string] on success, or an invalid (NULL) value if marshaling fails.
func marshalRawCommand(cmd *androidmanagement.Command) sql.Null[string] {
	b, err := json.Marshal(cmd)
	if err != nil {
		return sql.Null[string]{}
	}
	return sql.Null[string]{V: string(b), Valid: true}
}

var sensitiveMetadataKeyRe = regexp.MustCompile(`"(?:\\u[0-9a-fA-F]{4}|n)ewPassword"\s*:\s*"[^"]*"\s*,?\s*`)

func redactAndroidCommandJSON(rawJSON []byte) []byte {
	var m map[string]any
	if err := json.Unmarshal(rawJSON, &m); err != nil {
		return sensitiveMetadataKeyRe.ReplaceAll(rawJSON, nil)
	}
	if _, ok := m["newPassword"]; !ok {
		return rawJSON
	}
	delete(m, "newPassword")
	if b, err := json.Marshal(m); err == nil {
		return b
	}
	return sensitiveMetadataKeyRe.ReplaceAll(rawJSON, nil)
}

// redactOperationSensitiveFields strips sensitive fields (e.g. newPassword) from
// the AMAPI Operation metadata before the Operation is persisted as raw_result.
func redactOperationSensitiveFields(op *androidmanagement.Operation) {
	if len(op.Metadata) == 0 {
		return
	}
	var m map[string]any
	if err := json.Unmarshal(op.Metadata, &m); err != nil {
		op.Metadata = sensitiveMetadataKeyRe.ReplaceAll(op.Metadata, nil)
		return
	}
	if _, ok := m["newPassword"]; ok {
		delete(m, "newPassword")
		if b, err := json.Marshal(m); err == nil {
			op.Metadata = b
		}
	}
}

// resolveAndroidCommandTarget centralizes the host/enterprise/secret lookup shared by all three command-issuing methods
// (Lock, Wipe, ClearPasscode). Returns the host (for host_mdm_actions writes and audit fields) and the AMAPI deviceName
// ready to pass to IssueCommand. Authorization is applied here so the per-command methods stay thin.
func (svc *Service) resolveAndroidCommandTarget(ctx context.Context, hostID uint, opLabel string) (*fleet.Host, string, error) {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, "", err
	}

	host, err := svc.fleetDS.HostLite(ctx, hostID)
	if err != nil {
		return nil, "", ctxerr.Wrap(ctx, err, "getting host for android "+opLabel)
	}

	// Runs before the platform check below, which would otherwise answer for
	// hosts the caller has no access to.
	notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(hostID), "resolve android command target")
	if err := svc.authz.AuthorizeOrNotFound(ctx, fleet.MDMCommandAuthz{
		TeamID: host.TeamID,
	}, fleet.ActionWrite, notFoundErr); err != nil {
		return nil, "", err
	}

	if !fleet.IsAndroidPlatform(host.Platform) {
		return nil, "", &fleet.BadRequestError{Message: "host is not an Android host"}
	}

	ah, err := svc.ds.AndroidHostLiteByHostUUID(ctx, host.UUID)
	if err != nil {
		return nil, "", ctxerr.Wrap(ctx, err, "getting android host by uuid")
	}
	enterprise, err := svc.ds.GetEnterprise(ctx)
	if err != nil {
		return nil, "", ctxerr.Wrap(ctx, err, "getting android enterprise")
	}
	if ah.Device == nil || ah.Device.DeviceID == "" || enterprise.EnterpriseID == "" {
		return nil, "", &fleet.BadRequestError{Message: "missing android device or enterprise id"}
	}

	secret, err := svc.getClientAuthenticationSecret(ctx)
	if err != nil {
		return nil, "", ctxerr.Wrap(ctx, err, "getting Android authentication secret")
	}
	_ = svc.androidAPIClient.SetAuthenticationSecret(secret)

	deviceName := fmt.Sprintf("enterprises/%s/devices/%s", enterprise.EnterpriseID, ah.Device.DeviceID)
	return host, deviceName, nil
}

// LockAndroidHost issues an AMAPI RESET_PASSWORD command with a Fleet-generated password and the LOCK_NOW flag, and
// persists state. The Pub/Sub COMMAND notification (see ProcessPubSubPush) transitions the row from pending to
// acknowledged/error.
func (svc *Service) LockAndroidHost(ctx context.Context, hostID uint) (string, error) {
	host, deviceName, err := svc.resolveAndroidCommandTarget(ctx, hostID, "lock")
	if err != nil {
		return "", err
	}

	// appliedPasswordPolicies is what the device actually enforces, including Google's mapping of device-scoped
	// policies onto personally-owned work profiles, so it's read from AMAPI rather than rebuilt from Fleet's profiles.
	var policies []*androidmanagement.PasswordRequirements
	device, err := svc.androidAPIClient.EnterprisesDevicesGet(ctx, deviceName)
	if err != nil {
		svc.logger.WarnContext(ctx, "android lock: couldn't read applied password policies, using default PIN",
			"host_id", host.ID, "err", err)
	} else if device != nil {
		policies = device.AppliedPasswordPolicies
	}
	unlockPIN, err := generateUnlockPassword(policies)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "generate android unlock password")
	}

	cmdType := string(android.MDMAndroidCommandTypeResetPassword)
	// No REQUIRE_ENTRY: it would block Clear passcode and a re-lock with a new PIN until the user enters this one.
	flags := []string{"LOCK_NOW"}
	op, err := svc.androidAPIClient.EnterprisesDevicesIssueCommand(ctx, deviceName, &androidmanagement.Command{
		Type:               cmdType,
		NewPassword:        unlockPIN,
		ResetPasswordFlags: flags,
		Duration:           longCommandDuration,
	})
	if err != nil {
		if fleetErr := androidmgmt.FleetErrFromAMAPI(err); fleetErr != nil {
			return "", fleetErr
		}
		return "", ctxerr.Wrap(ctx, err, "amapi issue lock command")
	}

	cmd := &android.MDMAndroidCommand{
		CommandUUID:   uuid.NewString(),
		HostUUID:      host.UUID,
		OperationName: op.Name,
		CommandType:   cmdType,
		// newPassword is left out because raw_command is served by the MDM commands API.
		RawCommand: marshalRawCommand(&androidmanagement.Command{Type: cmdType, ResetPasswordFlags: flags, Duration: longCommandDuration}),
		Status:     string(android.MDMAndroidCommandStatusPending),
	}
	if err := svc.fleetDS.LockHostViaAndroidMDM(ctx, host, cmd, unlockPIN); err != nil {
		// AMAPI already accepted the command at this point; log the orphan but surface the error
		// so the caller knows the local state is out of sync.
		svc.logger.ErrorContext(ctx, "amapi lock issued but local state write failed",
			"host_id", host.ID, "operation_name", op.Name, "err", err)
		return "", ctxerr.Wrap(ctx, err, "persist android lock command")
	}

	svc.logger.InfoContext(ctx, "android lock command issued",
		"host_id", host.ID, "command_uuid", cmd.CommandUUID, "operation_name", op.Name)
	return unlockPIN, nil
}

// ClearAndroidPasscode issues an AMAPI RESET_PASSWORD with newPassword="" and persists the row plus host_mdm_actions.clear_passcode_ref.
func (svc *Service) ClearAndroidPasscode(ctx context.Context, hostID uint) (string, error) {
	host, deviceName, err := svc.resolveAndroidCommandTarget(ctx, hostID, "clear-passcode")
	if err != nil {
		return "", err
	}

	op, err := svc.androidAPIClient.EnterprisesDevicesIssueCommand(ctx, deviceName, &androidmanagement.Command{
		Type:        string(android.MDMAndroidCommandTypeResetPassword),
		NewPassword: "", // explicit empty: clears the passcode
		Duration:    longCommandDuration,
	})
	if err != nil {
		if fleetErr := androidmgmt.FleetErrFromAMAPI(err); fleetErr != nil {
			return "", fleetErr
		}
		return "", ctxerr.Wrap(ctx, err, "amapi issue reset-password command")
	}

	cmd := &android.MDMAndroidCommand{
		CommandUUID:   uuid.NewString(),
		HostUUID:      host.UUID,
		OperationName: op.Name,
		CommandType:   string(android.MDMAndroidCommandTypeResetPassword),
		RawCommand:    marshalRawCommand(&androidmanagement.Command{Type: string(android.MDMAndroidCommandTypeResetPassword), Duration: longCommandDuration}),
		Status:        string(android.MDMAndroidCommandStatusPending),
	}
	if err := svc.fleetDS.ClearPasscodeHostViaAndroidMDM(ctx, host, cmd); err != nil {
		svc.logger.ErrorContext(ctx, "amapi clear-passcode issued but local state write failed",
			"host_id", host.ID, "operation_name", op.Name, "err", err)
		return "", ctxerr.Wrap(ctx, err, "persist android clear-passcode command")
	}

	svc.logger.InfoContext(ctx, "android clear-passcode command issued",
		"host_id", host.ID, "command_uuid", cmd.CommandUUID, "operation_name", op.Name)
	return cmd.CommandUUID, nil
}

// WipeAndroidHost issues an AMAPI WIPE command and persists state. AMAPI requires WipeParams to be set (even if empty).
func (svc *Service) WipeAndroidHost(ctx context.Context, hostID uint) error {
	host, deviceName, err := svc.resolveAndroidCommandTarget(ctx, hostID, "wipe")
	if err != nil {
		return err
	}

	op, err := svc.androidAPIClient.EnterprisesDevicesIssueCommand(ctx, deviceName, &androidmanagement.Command{
		Type:       string(android.MDMAndroidCommandTypeWipe),
		WipeParams: &androidmanagement.WipeParams{}, // empty struct required by AMAPI
		Duration:   longCommandDuration,
	})
	if err != nil {
		if fleetErr := androidmgmt.FleetErrFromAMAPI(err); fleetErr != nil {
			return fleetErr
		}
		return ctxerr.Wrap(ctx, err, "amapi issue wipe command")
	}

	cmd := &android.MDMAndroidCommand{
		CommandUUID:   uuid.NewString(),
		HostUUID:      host.UUID,
		OperationName: op.Name,
		CommandType:   string(android.MDMAndroidCommandTypeWipe),
		RawCommand:    marshalRawCommand(&androidmanagement.Command{Type: string(android.MDMAndroidCommandTypeWipe), WipeParams: &androidmanagement.WipeParams{}, Duration: longCommandDuration}),
		Status:        string(android.MDMAndroidCommandStatusPending),
	}
	if err := svc.fleetDS.WipeHostViaAndroidMDM(ctx, host, cmd); err != nil {
		svc.logger.ErrorContext(ctx, "amapi wipe issued but local state write failed",
			"host_id", host.ID, "operation_name", op.Name, "err", err)
		return ctxerr.Wrap(ctx, err, "persist android wipe command")
	}

	svc.logger.InfoContext(ctx, "android wipe command issued",
		"host_id", host.ID, "command_uuid", cmd.CommandUUID, "operation_name", op.Name)
	return nil
}

// companyOwnedOnlyCommandTypes are the AMAPI command types Google documents as unsupported on a personally-owned work
// profile. On such a host AMAPI still accepts REBOOT and reports the operation as done with no error while the device
// silently ignores it, so refusing before issuing is the only place Fleet can catch it.
//
// Google gates these on management mode, not ownership, and Fleet only records ownership
// (host_mdm.is_personal_enrollment). The two agree for the enrollment types Fleet supports today, fully managed and
// BYOD work profile. They diverge for a company-owned device with a work profile (COPE), where REBOOT is still
// unsupported but the host is not personally owned, so this check lets it through; catching that needs AMAPI's
// Device.managementMode, which Fleet does not store.
var companyOwnedOnlyCommandTypes = map[android.MDMAndroidCommandType]struct{}{
	android.MDMAndroidCommandTypeReboot:              {},
	android.MDMAndroidCommandTypeRelinquishOwnership: {},
	android.MDMAndroidCommandTypeStartLostMode:       {},
	android.MDMAndroidCommandTypeStopLostMode:        {},
}

// companyOwnedOnlyCommandType returns the normalized command type if cmd is one of companyOwnedOnlyCommandTypes, and
// "" otherwise. AMAPI infers the type from the params when type is omitted, so the lost mode params are checked too -
// a payload of just {"startLostModeParams":{}} is a START_LOST_MODE. The normalization is only used to decide whether
// to reject; the type persisted on the command row is still the one AMAPI accepted.
func companyOwnedOnlyCommandType(cmd *androidmanagement.Command) android.MDMAndroidCommandType {
	cmdType := android.MDMAndroidCommandType(strings.ToUpper(strings.TrimSpace(cmd.Type)))
	if cmdType == "" {
		switch {
		case cmd.StartLostModeParams != nil:
			cmdType = android.MDMAndroidCommandTypeStartLostMode
		case cmd.StopLostModeParams != nil:
			cmdType = android.MDMAndroidCommandTypeStopLostMode
		}
	}
	if _, ok := companyOwnedOnlyCommandTypes[cmdType]; ok {
		return cmdType
	}
	return ""
}

// androidCustomCommandType returns the command type to persist for a custom AMAPI command.
// AMAPI derives the type from a params field when type is omitted (e.g. clearAppsDataParams →
// CLEAR_APP_DATA), and that derived type is reflected back in the Operation metadata but is not
// trivially accessible here, so unrecognized shapes fall back to "CUSTOM".
//
// wipeParams is mapped explicitly because the acknowledged-wipe handling in ProcessPubSubPush keys
// on the stored type: storing "CUSTOM" for a command AMAPI treats as a WIPE means a device that
// really was wiped is never marked unenrolled. The other inferable types carry no such side effect
// in Fleet, so they stay "CUSTOM" until one of them needs the same treatment.
//
// companyOwnedOnlyCommandType above infers types from params too, for the pre-issue rejection check
// rather than for storage; a type that needs both has to be added in both places.
func androidCustomCommandType(cmd *androidmanagement.Command) string {
	switch {
	case cmd.Type != "":
		return cmd.Type
	case cmd.WipeParams != nil:
		return string(android.MDMAndroidCommandTypeWipe)
	default:
		return "CUSTOM"
	}
}

// IssueCustomCommand issues an arbitrary AMAPI command from raw JSON. It reuses resolveAndroidCommandTarget
// for auth/device resolution, unmarshals the JSON into an AMAPI Command, calls IssueCommand, and persists the
// row in mdm_android_commands with raw_command populated. No host_mdm_actions ref is written. Command types
// AMAPI does not support on a personally-owned work profile (see companyOwnedOnlyCommandTypes) are refused with
// a BadRequestError before anything is sent or persisted.
func (svc *Service) IssueCustomCommand(ctx context.Context, hostID uint, rawJSON []byte) (*android.MDMAndroidCommand, error) {
	host, deviceName, err := svc.resolveAndroidCommandTarget(ctx, hostID, "custom-command")
	if err != nil {
		return nil, err
	}

	var amapiCmd androidmanagement.Command
	if err := json.Unmarshal(rawJSON, &amapiCmd); err != nil {
		return nil, &fleet.BadRequestError{Message: "invalid Android command JSON: " + err.Error()}
	}

	// Set a long duration so the command stays queued until the device comes online,
	// matching the behavior of Lock/Wipe/ClearPasscode.
	if amapiCmd.Duration == "" {
		amapiCmd.Duration = longCommandDuration
	}

	if cmdType := companyOwnedOnlyCommandType(&amapiCmd); cmdType != "" {
		// Read the primary: is_personal_enrollment is written during enrollment, and a replica that has not
		// caught up yet would report a freshly enrolled BYOD host as company-owned, letting the command through
		// on exactly the hosts this check exists to protect.
		hostMDM, err := svc.fleetDS.GetHostMDM(ctxdb.RequirePrimary(ctx, true), host.ID)
		switch {
		case err != nil && !fleet.IsNotFound(err):
			return nil, ctxerr.Wrap(ctx, err, "getting host_mdm for android custom command")

		case err != nil || hostMDM == nil:
			// Every enrolled Android host gets its host_mdm row in the same transaction as the host, so a
			// missing row means the host stopped being enrolled between the caller's MDM check and here.
			// Ownership is then unknowable, and issuing anyway is how the silent success this check prevents
			// would come back.
			return nil, &fleet.BadRequestError{
				Message: "Can't run the MDM command because the host doesn't have MDM turned on.",
			}

		case hostMDM.IsPersonalEnrollment:
			// Logged because the rejection hinges on Fleet's ownership classification, which is derived from an
			// AMAPI Ownership field that some payloads omit. If an admin reports a wrongly refused command, this
			// is the record that says Fleet considered the host personally owned.
			svc.logger.InfoContext(ctx, "rejecting android command unsupported on personally-owned host",
				"host_id", host.ID, "command_type", cmdType)
			return nil, &fleet.BadRequestError{
				Message: string(cmdType) + " is not supported for personally-owned Android hosts.",
			}
		}
	}

	op, err := svc.androidAPIClient.EnterprisesDevicesIssueCommand(ctx, deviceName, &amapiCmd)
	if err != nil {
		if fleetErr := androidmgmt.FleetErrFromAMAPI(err); fleetErr != nil {
			return nil, fleetErr
		}
		if ae, ok := errors.AsType[*googleapi.Error](err); ok && ae.Code == http.StatusInternalServerError {
			msg := ae.Message
			if msg == "" {
				msg = ae.Body
			}
			if msg == "" {
				msg = http.StatusText(ae.Code)
			}
			return nil, &fleet.BadRequestError{
				Message:     fmt.Sprintf("Android Management API rejected the command: %s", msg),
				InternalErr: err,
			}
		}
		return nil, ctxerr.Wrap(ctx, err, "amapi issue custom command")
	}

	cmdType := strings.ToUpper(androidCustomCommandType(&amapiCmd))

	storedPayload := redactAndroidCommandJSON(rawJSON)

	cmd := &android.MDMAndroidCommand{
		CommandUUID:   uuid.NewString(),
		HostUUID:      host.UUID,
		OperationName: op.Name,
		CommandType:   cmdType,
		RawCommand:    sql.Null[string]{V: string(storedPayload), Valid: true},
		Status:        string(android.MDMAndroidCommandStatusPending),
	}
	if err := svc.fleetDS.InsertMDMAndroidCommand(ctx, cmd); err != nil {
		svc.logger.ErrorContext(ctx, "amapi custom command issued but local state write failed",
			"host_id", host.ID, "operation_name", op.Name, "err", err)
		return nil, ctxerr.Wrap(ctx, err, "persist android custom command")
	}

	svc.logger.InfoContext(ctx, "android custom command issued",
		"host_id", host.ID, "command_uuid", cmd.CommandUUID, "command_type", cmdType, "operation_name", op.Name)
	return cmd, nil
}

func (svc *Service) EnterprisesApplications(ctx context.Context, enterpriseName, applicationID string) (*androidmanagement.Application, error) {
	if err := svc.setAMAPIClientSecret(ctx); err != nil {
		return nil, err
	}
	return svc.androidAPIClient.EnterprisesApplications(ctx, enterpriseName, applicationID)
}

// Adds the specified apps to the host-specific Android policy of the provided hosts, and
// returns a map of host UUID to the policy request object of their updated policy on success.
func (svc *Service) AddAppsToAndroidPolicy(ctx context.Context, enterpriseName string, appPolicies []*androidmanagement.ApplicationPolicy, hostUUIDs map[string]string) (map[string]*android.MDMAndroidPolicyRequest, error) {
	if err := svc.setAMAPIClientSecret(ctx); err != nil {
		return nil, err
	}
	var errs []error
	hostToPolicyRequest := make(map[string]*android.MDMAndroidPolicyRequest, len(hostUUIDs))
	for uuid, policyID := range hostUUIDs {
		policyName := fmt.Sprintf("%s/policies/%s", enterpriseName, policyID)
		policyRequest, err := newAndroidPolicyApplicationsRequest(policyID, policyName, appPolicies)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "prepare policy request %s", policyName)
		}

		policy, apiErr := svc.androidAPIClient.EnterprisesPoliciesModifyPolicyApplications(ctx, policyName, appPolicies)
		if _, err := recordAndroidRequestResult(ctx, svc.fleetDS, policyRequest, policy, nil, apiErr); err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "save android policy request for host %s", uuid)
		}

		if apiErr != nil {
			errs = append(errs, ctxerr.Wrapf(ctx, apiErr, "google api: modify policy applications for host %s", uuid))
		}
		hostToPolicyRequest[uuid] = policyRequest
	}

	return hostToPolicyRequest, errors.Join(errs...)
}

func (svc *Service) RemoveAppsFromAndroidPolicy(ctx context.Context, enterpriseName string, packageNames []string, hostUUIDs map[string]string) (map[string]*android.MDMAndroidPolicyRequest, error) {
	if err := svc.setAMAPIClientSecret(ctx); err != nil {
		return nil, err
	}
	var errs []error
	hostToPolicyRequest := make(map[string]*android.MDMAndroidPolicyRequest, len(hostUUIDs))
	for uuid, policyID := range hostUUIDs {
		policyName := fmt.Sprintf("%s/policies/%s", enterpriseName, policyID)
		policyRequest, err := newAndroidPolicyRemoveApplicationsRequest(policyID, policyName, packageNames)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "prepare policy request %s", policyName)
		}

		policy, apiErr := svc.androidAPIClient.EnterprisesPoliciesRemovePolicyApplications(ctx, policyName, packageNames)
		if _, err := recordAndroidRequestResult(ctx, svc.fleetDS, policyRequest, policy, nil, apiErr); err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "save android policy request for host %s", uuid)
		}

		if apiErr != nil {
			errs = append(errs, ctxerr.Wrapf(ctx, apiErr, "google api: remove policy applications for host %s", uuid))
		}
		hostToPolicyRequest[uuid] = policyRequest
	}

	return hostToPolicyRequest, errors.Join(errs...)
}

// getFleetAgentPackageInfo returns the Fleet agent package name and SHA256 fingerprint.
// Returns empty strings if the package is not configured.
func (svc *Service) getFleetAgentPackageInfo() (packageName, sha256Fingerprint string) {
	return svc.androidAgentConfig.Package, svc.androidAgentConfig.SigningSHA256
}

// buildFleetAgentAppPolicy builds an ApplicationPolicy for the Fleet agent from the given managed configuration.
func buildFleetAgentAppPolicy(packageName, sha256Fingerprint string, managedConfig android.AgentManagedConfiguration) (*androidmanagement.ApplicationPolicy, error) {
	managedConfigJSON, err := json.Marshal(managedConfig)
	if err != nil {
		return nil, err
	}

	return &androidmanagement.ApplicationPolicy{
		PackageName:             packageName,
		InstallType:             "FORCE_INSTALLED",
		DefaultPermissionPolicy: "GRANT",
		DelegatedScopes:         []string{"CERT_INSTALL"},
		ManagedConfiguration:    managedConfigJSON,
		SigningKeyCerts: []*androidmanagement.ApplicationSigningKeyCert{
			{
				SigningKeyCertFingerprintSha256: sha256Fingerprint,
			},
		},
		Roles: []*androidmanagement.Role{
			{
				RoleType: "COMPANION_APP",
			},
		},
		AutoUpdateMode: "AUTO_UPDATE_HIGH_PRIORITY",
	}, nil
}

// AddFleetAgentToAndroidPolicy adds the Fleet agent to the Android policy for the given enterprise.
// hostConfigs maps host UUIDs to managed configurations for the Fleet Agent.
// The UUID is BOTH the hostUUID and the policyID. We assume that the host UUID is the same as the policy ID.
func (svc *Service) AddFleetAgentToAndroidPolicy(ctx context.Context, enterpriseName string,
	hostConfigs map[string]android.AgentManagedConfiguration,
) error {
	if err := svc.setAMAPIClientSecret(ctx); err != nil {
		return err
	}
	return svc.addFleetAgentToAndroidPolicy(ctx, enterpriseName, hostConfigs)
}

// addFleetAgentToAndroidPolicy is AddFleetAgentToAndroidPolicy for callers that already set the client's secret.
func (svc *Service) addFleetAgentToAndroidPolicy(ctx context.Context, enterpriseName string,
	hostConfigs map[string]android.AgentManagedConfiguration,
) error {
	packageName, sha256Fingerprint := svc.getFleetAgentPackageInfo()
	if packageName == "" {
		return nil
	}

	var errs []error
	for uuid, managedConfig := range hostConfigs {
		policyName := fmt.Sprintf("%s/policies/%s", enterpriseName, uuid)

		fleetAgentApp, err := buildFleetAgentAppPolicy(packageName, sha256Fingerprint, managedConfig)
		if err != nil {
			errs = append(errs, ctxerr.Wrapf(ctx, err, "build fleet agent app policy for host %s", uuid))
			continue
		}

		policyBuiltAt := time.Now()
		policy, err := svc.androidAPIClient.EnterprisesPoliciesModifyPolicyApplications(ctx, policyName,
			[]*androidmanagement.ApplicationPolicy{fleetAgentApp})
		if err != nil {
			errs = append(errs, ctxerr.Wrapf(ctx, err, "google api: modify fleet agent application for host %s", uuid))
			continue
		}
		androidHost, err := svc.ds.AndroidHostLiteByHostUUID(ctx, uuid)
		if err != nil {
			errs = append(errs, ctxerr.Wrapf(ctx, err, "get android host %s", uuid))
			continue
		}
		var inPolicyVersion *int64
		if policy != nil && policy.Version > 0 {
			inPolicyVersion = &policy.Version
		}
		// Save the sent Fleet agent like the Android app reconciler does, so the next status report will verify it
		err = svc.fleetDS.BulkUpsertHostAndroidSoftwareInstalls(ctx, []fleet.HostAndroidSoftwareInstall{{
			HostID:          androidHost.Host.ID,
			AdamID:          packageName,
			InstallType:     android.AppStatusForceInstalled,
			Status:          fleet.AndroidSoftwareInstallStatusPending,
			InPolicyVersion: inPolicyVersion,
			PolicyBuiltAt:   policyBuiltAt,
		}}, nil)
		if err != nil {
			errs = append(errs, ctxerr.Wrapf(ctx, err, "save fleet agent install for host %s", uuid))
		}
	}
	return errors.Join(errs...)
}

// BuildFleetAgentApplicationPolicy builds the ApplicationPolicy for the Fleet agent for the given host.
func (svc *Service) BuildFleetAgentApplicationPolicy(ctx context.Context, hostUUID string) (*androidmanagement.ApplicationPolicy, error) {
	packageName, sha256Fingerprint := svc.getFleetAgentPackageInfo()
	if packageName == "" {
		return nil, nil
	}

	// Build the managed configuration for this host
	managedConfig, err := svc.buildAgentManagedConfig(ctx, hostUUID)
	if err != nil {
		return nil, err
	}

	return buildFleetAgentAppPolicy(packageName, sha256Fingerprint, *managedConfig)
}

// buildAgentManagedConfig builds the AgentManagedConfiguration for the given host.
// This includes the server URL, enroll secret, and certificate template IDs.
func (svc *Service) buildAgentManagedConfig(ctx context.Context, hostUUID string) (*android.AgentManagedConfiguration, error) {
	appConfig, err := svc.fleetDS.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app config")
	}

	androidHost, err := svc.ds.AndroidHostLiteByHostUUID(ctx, hostUUID)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "get android host %s", hostUUID)
	}

	enrollSecret, err := svc.agentEnrollSecret(ctx, androidHost, func(teamID *uint) ([]*fleet.EnrollSecret, error) {
		return svc.fleetDS.GetEnrollSecrets(ctx, teamID)
	})
	if err != nil {
		return nil, err
	}

	// Get certificate templates for the host (all templates, regardless of status)
	certTemplates, err := svc.fleetDS.ListCertificateTemplatesForHosts(ctx, []string{hostUUID})
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "get certificate templates for host %s", hostUUID)
	}

	var certificateTemplateIDs []android.AgentCertificateTemplate
	for _, ct := range certTemplates {
		template := android.AgentCertificateTemplate{
			ID: ct.CertificateTemplateID,
		}
		if ct.Status != nil {
			template.Status = string(*ct.Status)
		}
		if ct.OperationType != nil {
			template.Operation = string(*ct.OperationType)
		}
		if ct.UUID != nil {
			template.UUID = *ct.UUID
		}
		certificateTemplateIDs = append(certificateTemplateIDs, template)
	}

	return &android.AgentManagedConfiguration{
		ServerURL:              appConfig.ServerSettings.ServerURL,
		HostUUID:               hostUUID,
		EnrollSecret:           enrollSecret,
		CertificateTemplateIDs: certificateTemplateIDs,
	}, nil
}

// agentEnrollSecret returns the enroll secret for the Fleet agent's managed configuration: the host's one-time secret when
// one-time enroll secrets are on, otherwise the first enroll secret of the host's fleet.
func (svc *Service) agentEnrollSecret(
	ctx context.Context, androidHost *fleet.AndroidHost, getEnrollSecrets func(teamID *uint) ([]*fleet.EnrollSecret, error),
) (string, error) {
	if svc.oneTimeEnrollSecrets {
		secret, err := svc.fleetDS.MintAndroidOneTimeEnrollSecret(ctx, androidHost.Host.ID)
		if err != nil {
			return "", ctxerr.Wrapf(ctx, err, "mint one-time enroll secret for android host %d", androidHost.Host.ID)
		}
		return secret, nil
	}
	enrollSecrets, err := getEnrollSecrets(androidHost.Host.TeamID)
	if err != nil {
		return "", ctxerr.Wrapf(ctx, err, "get enroll secrets for team %v", androidHost.Host.TeamID)
	}
	if len(enrollSecrets) == 0 {
		return "", ctxerr.Errorf(ctx, "no enroll secrets found for fleet %v", androidHost.Host.TeamID)
	}
	return enrollSecrets[0].Secret, nil
}

func (svc *Service) EnableAppReportsOnDefaultPolicy(ctx context.Context) error {
	enterprise, err := svc.ds.GetEnterprise(ctx)
	if err != nil {
		if fleet.IsNotFound(err) {
			// Then Android MDM isn't setup yet, so no-op
			svc.logger.InfoContext(ctx, "skipping android default policy migration, Android MDM is not turned on")
			return nil
		}
		return ctxerr.Wrap(ctx, err, "getting android enterprise")
	}

	secret, err := svc.getClientAuthenticationSecret(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting client authentication secret")
	}
	_ = svc.androidAPIClient.SetAuthenticationSecret(secret)

	policyName := fmt.Sprintf("%s/policies/%d", enterprise.Name(), android.DefaultAndroidPolicyID)
	_, err = svc.androidAPIClient.EnterprisesPoliciesPatch(ctx, policyName, &androidmanagement.Policy{
		StatusReportingSettings: &androidmanagement.StatusReportingSettings{
			DeviceSettingsEnabled:        true,
			MemoryInfoEnabled:            true,
			NetworkInfoEnabled:           true,
			DisplayInfoEnabled:           true,
			PowerManagementEventsEnabled: true,
			HardwareStatusEnabled:        true,
			SystemPropertiesEnabled:      true,
			SoftwareInfoEnabled:          true, // Android OS version, etc.
			CommonCriteriaModeEnabled:    true,
			ApplicationReportsEnabled:    true,
			ApplicationReportingSettings: nil,
		},
	}, androidmgmt.PoliciesPatchOpts{ExcludeApps: true})
	if err != nil && !androidmgmt.IsNotModifiedError(err) {
		return ctxerr.Wrapf(ctx, err, "enabling app reports on %d default policy", android.DefaultAndroidPolicyID)
	}
	return nil
}

func (svc *Service) PatchDevice(ctx context.Context, policyID, deviceName string, device *androidmanagement.Device) (skip bool, apiErr error) {
	if err := svc.setAMAPIClientSecret(ctx); err != nil {
		return false, err
	}
	deviceRequest, err := newAndroidDeviceRequest(policyID, deviceName, device)
	if err != nil {
		return false, ctxerr.Wrapf(ctx, err, "prepare device request %s", deviceName)
	}

	applied, apiErr := svc.androidAPIClient.EnterprisesDevicesPatch(ctx, deviceName, device)
	if apiErr != nil {
		var gerr *googleapi.Error
		if errors.As(apiErr, &gerr) {
			deviceRequest.StatusCode = gerr.Code
		}
		deviceRequest.ErrorDetails.V = apiErr.Error()
		deviceRequest.ErrorDetails.Valid = true

		if skip = androidmgmt.IsNotModifiedError(apiErr); skip {
			apiErr = nil
		}
	} else {
		deviceRequest.StatusCode = http.StatusOK
		deviceRequest.AppliedPolicyVersion.V = applied.AppliedPolicyVersion
		deviceRequest.AppliedPolicyVersion.Valid = true
	}

	if err := svc.fleetDS.NewAndroidPolicyRequest(ctx, deviceRequest); err != nil {
		return false, ctxerr.Wrap(ctx, err, "save android device request")
	}
	return skip, nil
}

func (svc *Service) PatchPolicy(ctx context.Context, policyID, policyName string,
	policy *androidmanagement.Policy, metadata map[string]string,
) (skip bool, err error) {
	if err := svc.setAMAPIClientSecret(ctx); err != nil {
		return false, err
	}
	skip, _, err = svc.patchPolicy(ctx, policyID, policyName, policy, metadata)
	return skip, err
}

// patchPolicy is PatchPolicy that also returns the AMAPI error, which is otherwise only recorded in the
// policy request.
func (svc *Service) patchPolicy(ctx context.Context, policyID, policyName string,
	policy *androidmanagement.Policy, metadata map[string]string,
) (skip bool, apiErr error, err error) {
	policyRequest, err := newAndroidPolicyRequest(policyID, policyName, policy, metadata)
	if err != nil {
		return false, nil, ctxerr.Wrapf(ctx, err, "prepare policy request %s", policyName)
	}

	applied, apiErr := svc.androidAPIClient.EnterprisesPoliciesPatch(ctx, policyName, policy, androidmgmt.PoliciesPatchOpts{ExcludeApps: true})
	if apiErr != nil {
		var gerr *googleapi.Error
		if errors.As(apiErr, &gerr) {
			policyRequest.StatusCode = gerr.Code
		}
		policyRequest.ErrorDetails.V = apiErr.Error()
		policyRequest.ErrorDetails.Valid = true

		// Note that from my tests, the "not modified" error is not reliable, the
		// AMAPI happily returned 200 even if the policy was the same (as
		// confirmed by the same version number being returned), so we do check
		// for this error, but do not build critical logic on top of it.
		//
		// Tests do show that the version number is properly incremented when the
		// policy changes, though.
		if skip = androidmgmt.IsNotModifiedError(apiErr); skip {
			apiErr = nil
		}
	} else {
		policyRequest.StatusCode = http.StatusOK
		policyRequest.PolicyVersion.V = applied.Version
		policyRequest.PolicyVersion.Valid = true
	}

	if err := svc.fleetDS.NewAndroidPolicyRequest(ctx, policyRequest); err != nil {
		return false, apiErr, ctxerr.Wrap(ctx, err, "save android policy request")
	}
	return skip, apiErr, nil
}

func (svc *Service) MigrateToPerDevicePolicy(ctx context.Context) error {
	hosts, err := svc.fleetDS.ListAndroidEnrolledDevicesForReconcile(ctx)
	if err != nil {
		return err
	}

	enterprise, err := svc.ds.GetEnterprise(ctx)
	if err != nil {
		if fleet.IsNotFound(err) {
			// Android MDM is not on, so no-op
			return nil
		}
		return err
	}

	for _, h := range hosts {
		if h.AppliedPolicyID != nil && *h.AppliedPolicyID == "1" {
			var policy androidmanagement.Policy

			policy.StatusReportingSettings = &androidmanagement.StatusReportingSettings{
				DeviceSettingsEnabled:        true,
				MemoryInfoEnabled:            true,
				NetworkInfoEnabled:           true,
				DisplayInfoEnabled:           true,
				PowerManagementEventsEnabled: true,
				HardwareStatusEnabled:        true,
				SystemPropertiesEnabled:      true,
				SoftwareInfoEnabled:          true,
				CommonCriteriaModeEnabled:    true,
				ApplicationReportsEnabled:    true,
				ApplicationReportingSettings: nil, // only option is "includeRemovedApps", which I opted not to enable (we can diff apps to see removals)
			}

			if h.EnterpriseSpecificID != nil {

				policyName := fmt.Sprintf("%s/policies/%s", enterprise.Name(), *h.EnterpriseSpecificID)
				_, err := svc.PatchPolicy(ctx, *h.EnterpriseSpecificID, policyName, &policy, nil)
				if err != nil {
					return err
				}
				device := &androidmanagement.Device{
					PolicyName: policyName,
					// State must be specified when updating a device, otherwise it fails with
					// "Illegal state transition from ACTIVE to DEVICE_STATE_UNSPECIFIED"
					//
					// > Note that when calling enterprises.devices.patch, ACTIVE and
					// > DISABLED are the only allowable values.

					// TODO(ap): should we send whatever the previous state was? If it was DISABLED,
					// we probably don't want to re-enable it by accident. Those are the only
					// 2 valid states when patching a device.
					State: "ACTIVE",
				}
				androidHost, err := svc.ds.AndroidHostLiteByHostUUID(ctx, *h.EnterpriseSpecificID)
				if err != nil {
					return ctxerr.Wrapf(ctx, err, "get android host by host UUID %s", *h.EnterpriseSpecificID)
				}
				deviceName := fmt.Sprintf("%s/devices/%s", enterprise.Name(), androidHost.DeviceID)
				_, err = svc.PatchDevice(ctx, *h.EnterpriseSpecificID, deviceName, device)
				if err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// BuildAndSendFleetAgentConfig builds the complete AgentManagedConfiguration for the given hosts
// (including certificate templates) and sends it to the Android Management API.
//
// This function uses a state machine approach with the following states:
// - pending: Record exists, waiting for cron to process
// - delivering: Cron is actively sending to AMAPI
// - delivered: AMAPI confirmed receipt
func (svc *Service) BuildAndSendFleetAgentConfig(ctx context.Context, enterpriseName string, hostUUIDs []string, skipHostsWithoutNewCerts bool) error {
	return svc.buildAndSendFleetAgentConfig(ctx, enterpriseName, hostUUIDs, skipHostsWithoutNewCerts, false)
}

// SendFleetAgentConfig builds and sends the host's Fleet agent configuration like BuildAndSendFleetAgentConfig, but returns
// the error when the Android Management API call fails, so the caller can retry.
func (svc *Service) SendFleetAgentConfig(ctx context.Context, enterpriseName string, hostUUID string) error {
	return svc.buildAndSendFleetAgentConfig(ctx, enterpriseName, []string{hostUUID}, false, true)
}

func (svc *Service) buildAndSendFleetAgentConfig(
	ctx context.Context, enterpriseName string, hostUUIDs []string, skipHostsWithoutNewCerts, failOnSendError bool,
) error {
	if len(hostUUIDs) == 0 {
		return nil
	}
	if err := svc.setAMAPIClientSecret(ctx); err != nil {
		return err
	}

	appConfig, err := svc.fleetDS.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get app config")
	}

	// Cache enroll secrets by team ID to avoid repeated lookups
	enrollSecretsCache := make(map[uint][]*fleet.EnrollSecret)

	// Helper function to get enroll secrets with caching
	getEnrollSecretsForTeam := func(teamID *uint) ([]*fleet.EnrollSecret, error) {
		cacheKey := uint(0)
		if teamID != nil {
			cacheKey = *teamID
		}

		if secrets, ok := enrollSecretsCache[cacheKey]; ok {
			return secrets, nil
		}

		secrets, err := svc.fleetDS.GetEnrollSecrets(ctx, teamID)
		if err != nil {
			return nil, err
		}

		enrollSecretsCache[cacheKey] = secrets
		return secrets, nil
	}

	// Helper to build config for a single host using pre-fetched certificate templates
	buildHostConfig := func(hostUUID string, templates []fleet.HostCertificateTemplateForDelivery) (*android.AgentManagedConfiguration, error) {
		androidHost, err := svc.ds.AndroidHostLiteByHostUUID(ctx, hostUUID)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "get android host %s", hostUUID)
		}

		enrollSecret, err := svc.agentEnrollSecret(ctx, androidHost, getEnrollSecretsForTeam)
		if err != nil {
			return nil, err
		}

		var certificateTemplateIDs []android.AgentCertificateTemplate
		for _, ct := range templates {
			certificateTemplateIDs = append(certificateTemplateIDs, android.AgentCertificateTemplate{
				ID:        ct.CertificateTemplateID,
				Status:    string(ct.Status),
				Operation: string(ct.OperationType),
				UUID:      ct.UUID,
			})
		}

		return &android.AgentManagedConfiguration{
			ServerURL:              appConfig.ServerSettings.ServerURL,
			HostUUID:               hostUUID,
			EnrollSecret:           enrollSecret,
			CertificateTemplateIDs: certificateTemplateIDs,
		}, nil
	}

	for _, hostUUID := range hostUUIDs {
		// Step 1: Get all install templates and transition pending → delivering (atomically)
		// This prevents concurrent cron runs from processing the same templates
		certTemplates, err := svc.fleetDS.GetAndTransitionCertificateTemplatesToDelivering(ctx, hostUUID)
		if err != nil {
			svc.logger.ErrorContext(ctx, "failed to get and transition to delivering", "host_uuid", hostUUID, "err", err)
			return ctxerr.Wrapf(ctx, err, "get and transition certificate templates to delivering for host %s", hostUUID)
		}

		if len(certTemplates.DeliveringTemplateIDs) == 0 {
			// No pending templates for this host (another process got them, or none exist)
			if skipHostsWithoutNewCerts {
				continue
			}
			// Send config without new certificates (needed for new host enrollment)
			// There should be no other certificates either, but including them just in case.
			config, err := buildHostConfig(hostUUID, certTemplates.Templates)
			if err != nil {
				svc.logger.ErrorContext(ctx, "failed to build host config without certs", "host_uuid", hostUUID, "err", err)
				return ctxerr.Wrapf(ctx, err, "build host config without certs for host %s", hostUUID)
			}
			hostConfigs := map[string]android.AgentManagedConfiguration{hostUUID: *config}
			if err := svc.addFleetAgentToAndroidPolicy(ctx, enterpriseName, hostConfigs); err != nil {
				svc.logger.ErrorContext(ctx, "failed to send AMAPI config without certs", "host_uuid", hostUUID, "err", err)
				if failOnSendError {
					return ctxerr.Wrapf(ctx, err, "send fleet agent config for host %s", hostUUID)
				}
				// Not a critical failure. We will retry installing Fleet Agent when certificates are added to the host's team
			}
			continue
		}

		// Step 2: Build and send config to AMAPI with ALL certificate templates
		config, err := buildHostConfig(hostUUID, certTemplates.Templates)
		if err != nil {
			svc.logger.ErrorContext(ctx, "failed to build host config", "host_uuid", hostUUID, "err", err)
			// Put the templates back, or they wait in delivering for the stale revert.
			if revertErr := svc.fleetDS.RevertHostCertificateTemplatesToPending(ctx, hostUUID, certTemplates.DeliveringTemplateIDs); revertErr != nil {
				svc.logger.ErrorContext(ctx, "failed to revert to pending after host config failure", "host_uuid", hostUUID, "err", revertErr)
			}
			return ctxerr.Wrapf(ctx, err, "build host config for %s", hostUUID)
		}

		hostConfigs := map[string]android.AgentManagedConfiguration{hostUUID: *config}
		if err := svc.addFleetAgentToAndroidPolicy(ctx, enterpriseName, hostConfigs); err != nil {
			// AMAPI call failed, revert to pending for retry later
			svc.logger.ErrorContext(ctx, "failed to send to AMAPI", "host_uuid", hostUUID, "err", err)
			if revertErr := svc.fleetDS.RevertHostCertificateTemplatesToPending(ctx, hostUUID, certTemplates.DeliveringTemplateIDs); revertErr != nil {
				svc.logger.ErrorContext(ctx, "failed to revert to pending after AMAPI failure", "host_uuid", hostUUID, "err", revertErr)
				return ctxerr.Wrapf(ctx, revertErr, "revert certificate templates to pending after AMAPI failure for host %s", hostUUID)
			}
			if failOnSendError {
				return ctxerr.Wrapf(ctx, err, "send fleet agent config for host %s", hostUUID)
			}
			continue
		}

		// Step 3: Transition delivering → delivered
		if err := svc.fleetDS.TransitionCertificateTemplatesToDelivered(ctx, hostUUID, certTemplates.DeliveringTemplateIDs); err != nil {
			svc.logger.ErrorContext(ctx, "failed to transition to delivered", "host_uuid", hostUUID, "err", err)
			return ctxerr.Wrap(ctx, err, "transition certificate templates to delivered")
		}
	}

	return nil
}

// SetAppsForAndroidPolicy sets the available apps for the given hosts' Android MDM policy to the given list of apps.
// Note that unlike AddAppsToAndroidPolicy, this method replaces the existing app list with the given one, it is
// not additive/PATCH semantics.
func (svc *Service) SetAppsForAndroidPolicy(ctx context.Context, enterpriseName string, appPolicies []*androidmanagement.ApplicationPolicy, hostUUIDs map[string]string) (map[string]*android.MDMAndroidPolicyRequest, error) {
	if err := svc.setAMAPIClientSecret(ctx); err != nil {
		return nil, err
	}
	var errs []error
	hostToPolicyRequest := make(map[string]*android.MDMAndroidPolicyRequest, len(hostUUIDs))
	for uuid, policyID := range hostUUIDs {
		policyName := fmt.Sprintf("%s/policies/%s", enterpriseName, policyID)
		policyRequest, err := newAndroidPolicyApplicationsRequest(policyID, policyName, appPolicies)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "prepare policy request %s", policyName)
		}

		var apiErr error
		policy := &androidmanagement.Policy{Applications: appPolicies}
		policy, apiErr = svc.androidAPIClient.EnterprisesPoliciesPatch(ctx, policyName, policy, androidmgmt.PoliciesPatchOpts{OnlyUpdateApps: true})
		if _, err := recordAndroidRequestResult(ctx, svc.fleetDS, policyRequest, policy, nil, apiErr); err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "save android policy request for host %s", uuid)
		}

		if apiErr != nil {
			errs = append(errs, ctxerr.Wrapf(ctx, apiErr, "google api: modify policy applications for host %s", uuid))
		}
		hostToPolicyRequest[uuid] = policyRequest
	}
	return hostToPolicyRequest, errors.Join(errs...)
}

func (svc *Service) CreateAndroidWebApp(ctx context.Context, enterpriseName string, app *androidmanagement.WebApp) (*androidmanagement.WebApp, error) {
	if err := svc.setAMAPIClientSecret(ctx); err != nil {
		return nil, err
	}
	app, err := svc.androidAPIClient.EnterprisesWebAppsCreate(ctx, enterpriseName, app)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating Android web app")
	}
	return app, nil
}
