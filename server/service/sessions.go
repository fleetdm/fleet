package service

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	shared_mdm "github.com/fleetdm/fleet/v4/pkg/mdm"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/contexts/publicip"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mail"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/fleetdm/fleet/v4/server/sso"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

////////////////////////////////////////////////////////////////////////////////
// Get Info About Session
////////////////////////////////////////////////////////////////////////////////

type getInfoAboutSessionRequest struct {
	ID uint `url:"id"`
}

type getInfoAboutSessionResponse struct {
	SessionID uint      `json:"session_id"`
	UserID    uint      `json:"user_id"`
	CreatedAt time.Time `json:"created_at"`
	Err       error     `json:"error,omitempty"`
}

func (r getInfoAboutSessionResponse) Error() error { return r.Err }

func getInfoAboutSessionEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*getInfoAboutSessionRequest)
	session, err := svc.GetInfoAboutSession(ctx, req.ID)
	if err != nil {
		return getInfoAboutSessionResponse{Err: err}, nil
	}

	return getInfoAboutSessionResponse{
		SessionID: session.ID,
		UserID:    session.UserID,
		CreatedAt: session.CreatedAt,
	}, nil
}

func (svc *Service) GetInfoAboutSession(ctx context.Context, id uint) (*fleet.Session, error) {
	session, err := svc.ds.SessionByID(ctx, id)
	if err != nil {
		svc.authz.SkipAuthorization(ctx)
		return nil, err
	}

	if err := svc.authz.Authorize(ctx, session, fleet.ActionRead); err != nil {
		return nil, err
	}

	err = svc.validateSession(ctx, session)
	if err != nil {
		return nil, err
	}

	return session, nil
}

////////////////////////////////////////////////////////////////////////////////
// Delete Session
////////////////////////////////////////////////////////////////////////////////

type deleteSessionRequest struct {
	ID uint `url:"id"`
}

type deleteSessionResponse struct {
	Err error `json:"error,omitempty"`
}

func (r deleteSessionResponse) Error() error { return r.Err }

func deleteSessionEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*deleteSessionRequest)
	err := svc.DeleteSession(ctx, req.ID)
	if err != nil {
		return deleteSessionResponse{Err: err}, nil
	}
	return deleteSessionResponse{}, nil
}

func (svc *Service) DeleteSession(ctx context.Context, id uint) error {
	session, err := svc.ds.SessionByID(ctx, id)
	if err != nil {
		svc.authz.SkipAuthorization(ctx)
		return err
	}

	if err := svc.authz.Authorize(ctx, session, fleet.ActionWrite); err != nil {
		return err
	}

	return svc.ds.DestroySession(ctx, session)
}

////////////////////////////////////////////////////////////////////////////////
// Login
////////////////////////////////////////////////////////////////////////////////

type loginMfaResponse struct {
	Message string `json:"message"`
	Err     error  `json:"error,omitempty"`
}

func (r loginMfaResponse) Status() int { return http.StatusAccepted }

func (r loginMfaResponse) Error() error { return r.Err }

type emailCollator struct {
	collator *collate.Collator
	buf      collate.Buffer
}

// A Collator isn't safe for concurrent use.
var emailCollators = sync.Pool{New: func() any {
	return &emailCollator{collator: collate.New(language.Und, collate.Loose)}
}}

// emailRateLimitKey follows the case- and accent-insensitive collation of users.email, so every spelling that matches
// an account shares its rate-limit bucket.
func emailRateLimitKey(email string) string {
	email = strings.TrimSpace(email)
	if email == "" {
		return ""
	}
	c := emailCollators.Get().(*emailCollator)
	defer emailCollators.Put(c)
	c.buf.Reset()
	return string(c.collator.KeyFromString(&c.buf, email))
}

func loginRequestEmail(request any) string {
	req, ok := request.(*fleet.LoginRequest)
	if !ok {
		return ""
	}
	return emailRateLimitKey(req.Email)
}

func loginEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.LoginRequest)
	req.Email = strings.ToLower(req.Email)

	user, session, err := svc.Login(ctx, req.Email, req.Password, req.SupportsEmailVerification)
	if err != nil {
		if errors.Is(err, sendingMFAEmail) {
			return loginMfaResponse{Message: "We sent an email to you. Please click the magic link in the email to sign in."}, nil
		}

		return fleet.LoginResponse{Err: err}, nil
	}
	// Add viewer to context to allow access to service teams for list of available teams.
	ctx = viewer.NewContext(ctx, viewer.Viewer{
		User:    user,
		Session: session,
	})
	availableTeams, err := svc.ListAvailableTeamsForUser(ctx, user)
	if err != nil {
		if errors.Is(err, fleet.ErrMissingLicense) {
			availableTeams = []*fleet.TeamSummary{}
		} else {
			return fleet.LoginResponse{Err: err}, nil
		}
	}

	// Calculate token expiration time if session duration is configured
	var tokenExpiresAt *time.Time
	if sessionDuration := svc.GetSessionDuration(ctx); sessionDuration > 0 {
		expiresAt := time.Now().Add(sessionDuration).UTC()
		tokenExpiresAt = &expiresAt
	}

	return fleet.LoginResponse{
		User:           user,
		AvailableTeams: availableTeams,
		Token:          session.Key,
		TokenExpiresAt: tokenExpiresAt,
	}, nil
}

//goland:noinspection GoErrorStringFormat
var sendingMFAEmail = errors.New("sending MFA email")

func (svc *Service) Login(ctx context.Context, email, password string, supportsEmailVerification bool) (*fleet.User, *fleet.Session, error) {
	// skipauth: No user context available yet to authorize against.
	svc.authz.SkipAuthorization(ctx)

	logging.WithLevel(logging.WithExtras(logging.WithNoUser(ctx),
		"op", "login",
		"email", email,
		"public_ip", publicip.FromContext(ctx),
	), slog.LevelInfo)

	// If there is an error, sleep until the request has taken at least 1
	// second. This means that generally a login failure for any reason will
	// take ~1s and frustrate a timing attack.
	var err error
	defer func(start time.Time) {
		if err != nil && !errors.Is(err, sendingMFAEmail) {
			if err := svc.NewActivity(
				ctx, nil, fleet.ActivityTypeUserFailedLogin{
					Email:    email,
					PublicIP: publicip.FromContext(ctx),
				}); err != nil {
				logging.WithExtras(logging.WithNoUser(ctx),
					"msg", "failed to generate failed login activity",
				)
			}
			time.Sleep(time.Until(start.Add(1 * time.Second)))
		}
	}(time.Now())

	user, err := svc.ds.UserByEmail(ctx, email)
	var nfe fleet.NotFoundError
	if errors.As(err, &nfe) {
		return nil, nil, fleet.NewAuthFailedError("user not found")
	}
	if err != nil {
		return nil, nil, loginDatastoreError(ctx, err, "get user by email")
	}

	if err = user.ValidatePassword(password); err != nil {
		return nil, nil, fleet.NewAuthFailedError("invalid password")
	}

	if user.SSOEnabled {
		err = fleet.NewAuthFailedError("password login disabled for sso users")
		return nil, nil, err
	} else if user.MFAEnabled {
		if !supportsEmailVerification {
			err = fleet.NewAuthFailedError("client with no MFA email support")
			return nil, nil, err
		}

		if err = svc.makeMFAEmail(ctx, *user); err != nil {
			return nil, nil, fleet.NewAuthFailedError(err.Error())
		}

		// A correct password on an MFA-enabled account triggers a verification
		// email. Record it so this event is visible in the activity feed and
		// audit stream, since it is otherwise the only observable signal that a
		// valid password was submitted.
		if actErr := svc.NewActivity(
			ctx, nil, fleet.ActivityTypeUserMFARequested{
				Email:    email,
				PublicIP: publicip.FromContext(ctx),
			}); actErr != nil {
			logging.WithExtras(logging.WithNoUser(ctx),
				"msg", "failed to generate MFA requested activity",
			)
		}

		err = sendingMFAEmail
		return nil, nil, err
	}

	// Do not allow login if on Fleet Free and the user has a Premium-only role.
	if !license.IsPremium(ctx) {
		if fleet.PremiumRolesPresent(user.GlobalRole, user.Teams) {
			err = fleet.ErrMissingLicense
			return nil, nil, err
		}
	}

	session, err := svc.ds.NewSession(ctx, user.ID, svc.config.Session.KeySize)
	if err != nil {
		return nil, nil, loginDatastoreError(ctx, err, "make session")
	}

	if err := svc.NewActivity(
		ctx, user, fleet.ActivityTypeUserLoggedIn{
			PublicIP: publicip.FromContext(ctx),
		}); err != nil {
		return nil, nil, err
	}
	return user, session, nil
}

// loginDatastoreError keeps the cause out of the error chain because the error
// encoder answers a *net.OpError with its text, which includes the database
// address.
func loginDatastoreError(ctx context.Context, err error, msg string) error {
	if errors.Is(err, context.Canceled) {
		return ctxerr.Wrap(ctx, err, msg)
	}
	return ctxerr.Wrap(ctx, fleet.NewAuthUnavailableError(err.Error()), msg)
}

func (svc *Service) GetSessionDuration(ctx context.Context) time.Duration {
	return svc.config.Session.Duration
}

////////////////////////////////////////////////////////////////////////////////
// Session create (second step of MFA)
////////////////////////////////////////////////////////////////////////////////

type sessionCreateRequest struct {
	Token string `json:"token,omitempty"`
}

func sessionCreateEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*sessionCreateRequest)
	session, user, err := svc.CompleteMFA(ctx, req.Token)
	if err != nil {
		return fleet.LoginResponse{Err: err}, nil
	}
	// Add viewer to context to allow access to service teams for list of available teams.
	ctx = viewer.NewContext(ctx, viewer.Viewer{
		User:    user,
		Session: session,
	})
	availableTeams, err := svc.ListAvailableTeamsForUser(ctx, user)
	if err != nil {
		if errors.Is(err, fleet.ErrMissingLicense) {
			availableTeams = []*fleet.TeamSummary{}
		} else {
			return fleet.LoginResponse{Err: err}, nil
		}
	}

	// Calculate token expiration time if session duration is configured
	var tokenExpiresAt *time.Time
	if sessionDuration := svc.GetSessionDuration(ctx); sessionDuration > 0 {
		expiresAt := time.Now().Add(sessionDuration).UTC()
		tokenExpiresAt = &expiresAt
	}

	return fleet.LoginResponse{
		User:           user,
		AvailableTeams: availableTeams,
		Token:          session.Key,
		TokenExpiresAt: tokenExpiresAt,
	}, nil
}

func (svc *Service) CompleteMFA(ctx context.Context, token string) (*fleet.Session, *fleet.User, error) {
	// skipauth: No user context available yet to authorize against.
	svc.authz.SkipAuthorization(ctx)

	var err error
	defer func(start time.Time) { // force MFA failures to take at least a second for brute force/timing attack resistance
		if err != nil {
			time.Sleep(time.Until(start.Add(1 * time.Second)))
		}
	}(time.Now())

	session, user, err := svc.ds.SessionByMFAToken(ctx, token, svc.config.Session.KeySize)
	if err != nil {
		return nil, nil, fleet.NewAuthFailedError(err.Error())
	}

	if err := svc.NewActivity(
		ctx, user, fleet.ActivityTypeUserLoggedIn{
			PublicIP: publicip.FromContext(ctx),
		}); err != nil {
		return nil, nil, err
	}
	return session, user, nil
}

////////////////////////////////////////////////////////////////////////////////
// Logout
////////////////////////////////////////////////////////////////////////////////

func logoutEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	err := svc.Logout(ctx)
	if err != nil {
		return fleet.LogoutResponse{Err: err}, nil
	}
	return fleet.LogoutResponse{}, nil
}

func (svc *Service) Logout(ctx context.Context) error {
	// skipauth: Any user can always log out of their own session.
	svc.authz.SkipAuthorization(ctx)

	logging.WithLevel(ctx, slog.LevelInfo)

	return svc.DestroySession(ctx)
}

func (svc *Service) DestroySession(ctx context.Context) error {
	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return fleet.NewAuthRequiredError(fleet.ErrNoContext.Error())
	}

	session, err := svc.ds.SessionByID(ctx, vc.SessionID())
	if err != nil {
		return err
	}

	if err := svc.authz.Authorize(ctx, session, fleet.ActionWrite); err != nil {
		return err
	}

	return svc.ds.DestroySession(ctx, session)
}

////////////////////////////////////////////////////////////////////////////////
// Initiate SSO
////////////////////////////////////////////////////////////////////////////////

type initiateSSORequest struct {
	// RelayURL is the URL path that the IdP will redirect to once authenticated
	// (e.g. "/dashboard").
	RelayURL string `json:"relay_url"`
}

type initiateSSOResponse struct {
	URL string `json:"url,omitempty"`
	Err error  `json:"error,omitempty"`

	sessionID              string
	sessionDurationSeconds int
}

const cookieNameSSOSession = "__Host-FLEETSSOSESSIONID"

func (r initiateSSOResponse) Error() error { return r.Err }

// cookieSecure is defined as a variable for testing purposes.
var cookieSecure = true

func setSSOCookie(w http.ResponseWriter, sessionID string, cookieDurationSeconds int) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieNameSSOSession,
		Value:    sessionID,
		Path:     "/",
		MaxAge:   cookieDurationSeconds,
		Secure:   cookieSecure,
		HttpOnly: true,
		// Must ride the IdP's cross-site POST to the callback. Strict or Lax block it, and
		// unset lets Chrome drop it once the IdP step takes over ~2 minutes.
		SameSite: http.SameSiteNoneMode,
	})
}

func deleteSSOCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieNameSSOSession,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Secure:   cookieSecure,
		HttpOnly: true,
		SameSite: http.SameSiteNoneMode,
	})
}

const cookieNameDeviceSSOSession = "__Host-FLEET_DESKTOP_SESSION"

// setHostPrefixedCookie sets a __Host- session cookie: pinned to this host,
// SameSite=Lax. Lax is safe here, because none of these has to ride the cross-site POST
// from the IdP -- only the safe-method navigation the SSO callback redirects to,
// and the page's own requests afterwards.
func setHostPrefixedCookie(w http.ResponseWriter, name, value string, cookieDurationSeconds int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   cookieDurationSeconds,
		Secure:   cookieSecure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func setDeviceSSOSessionCookie(w http.ResponseWriter, sessionID string, cookieDurationSeconds int) {
	setHostPrefixedCookie(w, cookieNameDeviceSSOSession, sessionID, cookieDurationSeconds)
}

func setBYODCookie(w http.ResponseWriter, value string, cookieDurationSeconds int) {
	setHostPrefixedCookie(w, shared_mdm.BYODIdpCookieName, value, cookieDurationSeconds)
}

func (r initiateSSOResponse) SetCookies(_ context.Context, w http.ResponseWriter) {
	setSSOCookie(w, r.sessionID, r.sessionDurationSeconds)
}

func initiateSSOEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*initiateSSORequest)
	sessionID, sessionDurationSeconds, idProviderURL, err := svc.InitiateSSO(ctx, req.RelayURL)
	if err != nil {
		return initiateSSOResponse{Err: err}, nil
	}
	return initiateSSOResponse{
		URL:                    idProviderURL,
		sessionID:              sessionID,
		sessionDurationSeconds: sessionDurationSeconds,
	}, nil
}

// validateSSORelayURL accepts only a path on the Fleet origin. The relay URL is
// stored and then sent to the browser after the IdP callback, so a scheme, a
// host, or a protocol-relative prefix (`//` or `/\`) would redirect the
// just-signed-in user off-site.
func validateSSORelayURL(relayURL string) error {
	if relayURL == "" {
		return nil
	}
	u, err := url.Parse(relayURL)
	if err != nil {
		return badRequest("invalid sso redirect url")
	}
	if u.Scheme != "" || u.Host != "" || u.User != nil ||
		!strings.HasPrefix(relayURL, "/") || strings.HasPrefix(relayURL, "//") || strings.HasPrefix(relayURL, `/\`) {
		return badRequest("sso redirect url must be a relative path")
	}
	return nil
}

// InitiateSSO initiates a Single Sign-On flow for a request to visit the
// protected URL identified by redirectURL. It returns the URL of the identity
// provider to make a request to to proceed with the authentication via that
// external service, and stores ephemeral session state to validate the
// callback from the identity provider to finalize the SSO flow.
func (svc *Service) InitiateSSO(ctx context.Context, redirectURL string) (sessionID string, sessionDurationSeconds int, idpURL string, err error) {
	// skipauth: User context does not yet exist. Unauthenticated users may
	// initiate SSO.
	svc.authz.SkipAuthorization(ctx)

	logging.WithLevel(logging.WithNoUser(ctx), slog.LevelInfo)

	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return "", 0, "", ctxerr.Wrap(ctx, err, "InitiateSSO getting app config")
	}

	if appConfig.SSOSettings == nil || !appConfig.SSOSettings.EnableSSO {
		err := &fleet.BadRequestError{Message: "organization not configured to use sso"}
		return "", 0, "", ctxerr.Wrap(ctx, newSSOError(err, ssoOrgDisabled), "initiate sso")
	}

	if err := validateSSORelayURL(redirectURL); err != nil {
		return "", 0, "", ctxerr.Wrap(ctx, err)
	}

	serverURL := appConfig.ServerSettings.ServerURL
	// Use SSO server URL if configured, otherwise use the server URL
	ssoURL := serverURL
	if appConfig.SSOSettings != nil && appConfig.SSOSettings.SSOServerURL != "" {
		ssoURL = appConfig.SSOSettings.SSOServerURL
	}
	// Construct the ACS callback URL. CallbackURL appends the url_prefix only when
	// the server URL doesn't already include it, so the subpath is present exactly
	// once whether or not server_url was configured with the prefix.
	parsedURL, err := url.Parse(ssoURL)
	if err != nil {
		return "", 0, "", ctxerr.Wrap(ctx, badRequest("invalid SSO URL: "+err.Error()))
	}
	acsURL := sso.CallbackURL(parsedURL, svc.config.Server.URLPrefix, "/api/v1/fleet/sso/callback").String()

	// If entityID is not explicitly set, default to host name.
	//
	// NOTE(lucas): This code may be required if SSO was configured with an older version of Fleet
	// where EntityID wasn't required to configure SSO.
	entityID := appConfig.SSOSettings.EntityID
	if entityID == "" {
		u, err := url.Parse(serverURL)
		if err != nil {
			return "", 0, "", ctxerr.Wrap(ctx, err, "parse server url")
		}
		entityID = u.Hostname()
	}

	samlProvider, err := sso.SAMLProviderFromConfiguredMetadata(ctx,
		entityID,
		acsURL,
		&appConfig.SSOSettings.SSOProviderSettings,
	)
	if err != nil {
		return "", 0, "", ctxerr.Wrap(ctx, err, "failed to create provider from configured metadata")
	}

	sessionDurationSeconds = int(svc.config.Auth.SsoSessionValidityPeriod.Seconds())
	sessionID, idpURL, err = sso.CreateAuthorizationRequest(
		ctx, samlProvider, svc.ssoSessionStore, redirectURL,
		uint(sessionDurationSeconds), //nolint:gosec // dismiss G115
		fleet.SSORelayStateNone,
		sso.SSORequestData{},
	)
	if err != nil {
		return "", 0, "", ctxerr.Wrap(ctx, err, "InitiateSSO creating authorization")
	}

	return sessionID, sessionDurationSeconds, idpURL, nil
}

////////////////////////////////////////////////////////////////////////////////
// Callback SSO
////////////////////////////////////////////////////////////////////////////////

type callbackSSORequest struct {
	sessionID    string
	samlResponse []byte
}

func (c callbackSSORequest) DecodeRequest(ctx context.Context, r *http.Request) (interface{}, error) {
	// Admin login SSO doesn't set relay state, so there is none to read back.
	sessionID, samlResponse, _, err := decodeCallbackRequest(ctx, r)
	if err != nil {
		return nil, err
	}
	return &callbackSSORequest{
		sessionID:    sessionID,
		samlResponse: samlResponse,
	}, nil
}

func decodeCallbackRequest(ctx context.Context, r *http.Request) (
	sessionID string,
	decodedSAMLResponse []byte,
	relayState fleet.SSORelayState,
	err error,
) {
	cs, err := r.Cookie(cookieNameSSOSession)
	switch {
	case err == nil:
		sessionID = cs.Value
	case errors.Is(err, http.ErrNoCookie):
		// SessionID cookie will be empty on IdP-initiated logins.
	default:
		return "", nil, fleet.SSORelayStateNone, ctxerr.Wrap(ctx, &fleet.BadRequestError{
			Message: "failed to read SSO cookie session ID",
		}, "cookie session ID in SSO callback")
	}

	if err := r.ParseForm(); err != nil {
		return "", nil, fleet.SSORelayStateNone, ctxerr.Wrap(ctx, &fleet.BadRequestError{
			Message:     "failed to parse form",
			InternalErr: err,
		}, "parse form in SSO callback")
	}

	samlResponseValue := r.FormValue("SAMLResponse")
	if samlResponseValue == "" {
		return "", nil, fleet.SSORelayStateNone, ctxerr.Wrap(ctx, &fleet.BadRequestError{
			Message: "missing SAMLResponse",
		}, "missing SAMLResponse in SSO callback")
	}
	// Cap the SAMLResponse value itself, not just the request body. FormValue
	// reads from both the POST body and the URL query string, and
	// WithRequestBodySizeLimit only bounds the body — so without this check the
	// body cap is trivially bypassed by sending the payload as a
	// ?SAMLResponse= query argument. This guards both the regular and MDM SSO
	// callbacks, which share this decoder.
	if int64(len(samlResponseValue)) > fleet.MaxSSOCallbackSize {
		return "", nil, fleet.SSORelayStateNone, ctxerr.Wrap(ctx, &fleet.BadRequestError{
			Message: "SAMLResponse too large",
		}, "SAMLResponse exceeds maximum size in SSO callback")
	}
	decodedSAMLResponseValue, err := sso.DecodeSAMLResponse(samlResponseValue)
	if err != nil {
		return "", nil, fleet.SSORelayStateNone, ctxerr.Wrap(ctx, &fleet.BadRequestError{
			Message:     "failed to decode SAMLResponse",
			InternalErr: err,
		}, "decode SAMLResponse in SSO callback")
	}
	return sessionID, decodedSAMLResponseValue, fleet.ParseSSORelayState(r.FormValue("RelayState")), nil
}

type callbackSSOResponse struct {
	content string
	token   string
	expires time.Duration
	Err     error `json:"error,omitempty"`
}

func (r callbackSSOResponse) Error() error { return r.Err }

// If html is present we return a web page
func (r callbackSSOResponse) Html() string { return r.content }

func (r callbackSSOResponse) SetCookies(_ context.Context, w http.ResponseWriter) {
	deleteSSOCookie(w)
	if r.token != "" {
		cookie := &http.Cookie{
			Name:     "__Host-token",
			Value:    r.token,
			Path:     "/",
			Secure:   cookieSecure,
			SameSite: http.SameSiteLaxMode,
		}
		if r.expires > 0 {
			cookie.Expires = time.Now().Add(r.expires).UTC()
		}
		http.SetCookie(w, cookie)
	}
}

func makeCallbackSSOEndpoint(urlPrefix string) handlerFunc {
	return func(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
		callbackRequest := request.(*callbackSSORequest)
		session, userID, err := getSSOSession(ctx, svc, callbackRequest)
		var resp callbackSSOResponse
		if err != nil {
			if err := svc.NewActivity(ctx, nil, fleet.ActivityTypeUserFailedLogin{
				Email:    userID,
				PublicIP: publicip.FromContext(ctx),
			}); err != nil {
				logging.WithLevel(logging.WithExtras(logging.WithNoUser(ctx),
					"msg", "failed to generate failed login activity",
				), slog.LevelInfo)
			}

			var ssoErr *ssoError

			status := ssoOtherError
			if errors.As(err, &ssoErr) {
				status = ssoErr.code
			} else if errors.Is(err, sso.ErrSessionNotFound) {
				status = ssoSessionExpired
			}
			// redirect to login page on front end if there was some problem,
			// errors should still be logged
			session = &fleet.SSOSession{
				RedirectURL: urlPrefix + "/login?status=" + string(status),
				Token:       "",
			}
			resp.Err = err
		}
		// Meta refresh rather than an inline script so the redirect isn't blocked when CSP is enabled.
		relayStateLoadPage := ` <html>
     <head>
     <meta http-equiv="refresh" content="0;url={{ .RedirectURL }}">
     </head>
     <body>
     Redirecting to Fleet at {{ .RedirectURL }} ...
     </body>
     </html>
    `
		tmpl, err := template.New("relayStateLoader").Parse(relayStateLoadPage)
		if err != nil {
			return nil, err
		}
		var writer bytes.Buffer
		err = tmpl.Execute(&writer, session)
		if err != nil {
			return nil, err
		}
		resp.content = writer.String()
		resp.token = session.Token
		resp.expires = svc.GetSessionDuration(ctx)
		return resp, nil
	}
}

func getSSOSession(
	ctx context.Context,
	svc fleet.Service,
	callbackRequest *callbackSSORequest,
) (session *fleet.SSOSession, userID string, err error) {
	auth, redirectURL, err := svc.InitSSOCallback(ctx, callbackRequest.sessionID, callbackRequest.samlResponse)
	if err != nil {
		return nil, "", err
	}

	user, err := svc.GetSSOUser(ctx, auth)
	if err != nil {
		return nil, auth.UserID(), err
	}

	session, err = svc.LoginSSOUser(ctx, user, redirectURL)
	if err != nil {
		return nil, auth.UserID(), err
	}

	return session, auth.UserID(), nil
}

func (svc *Service) InitSSOCallback(
	ctx context.Context,
	sessionID string,
	samlResponse []byte,
) (auth fleet.Auth, redirectURL string, err error) {
	// skipauth: User context does not yet exist. Unauthenticated users may
	// hit the SSO callback.
	svc.authz.SkipAuthorization(ctx)

	logging.WithLevel(logging.WithNoUser(ctx), slog.LevelInfo)

	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return nil, "", ctxerr.Wrap(ctx, err, "get config for sso")
	}

	if appConfig.SSOSettings == nil || !appConfig.SSOSettings.EnableSSO {
		err := ctxerr.New(ctx, "organization not configured to use sso")
		return nil, "", ctxerr.Wrap(ctx, newSSOError(err, ssoOrgDisabled), "callback sso")
	}

	serverURL := appConfig.ServerSettings.ServerURL
	// Use SSO server URL if configured, otherwise use the server URL
	ssoURL := serverURL
	if appConfig.SSOSettings != nil && appConfig.SSOSettings.SSOServerURL != "" {
		ssoURL = appConfig.SSOSettings.SSOServerURL
	}
	parsedURL, err := url.Parse(ssoURL)
	if err != nil {
		return nil, "", ctxerr.Wrap(ctx, newSSOError(err, ssoOtherError), "invalid SSO URL")
	}
	baseSSO := parsedURL.String()

	// Now construct the ACS URL. CallbackURL appends the url_prefix only when the
	// server URL doesn't already include it, so the subpath is present exactly once
	// whether or not server_url was configured with the prefix.
	parsedURL = sso.CallbackURL(parsedURL, svc.config.Server.URLPrefix, "/api/v1/fleet/sso/callback")

	expectedAudiences := []string{
		appConfig.SSOSettings.EntityID,
		baseSSO,            // Base SSO URL
		parsedURL.String(), // Use the already-constructed ACS URL
	}
	samlProvider, requestID, redirectURL, err := sso.SAMLProviderFromSessionOrConfiguredMetadata(
		ctx, sessionID, svc.ssoSessionStore, parsedURL, appConfig.SSOSettings, expectedAudiences,
	)
	if err != nil {
		return nil, "", ctxerr.Wrap(ctx, err, "failed to create provider from metadata")
	}

	// Parse and verify SAMLResponse (verifies fields, expected IDs and signature).
	auth, err = sso.ParseAndVerifySAMLResponse(samlProvider, samlResponse, requestID, parsedURL)
	if err != nil {
		// We actually don't return 401 to clients and instead return an HTML page with /login?status=error,
		// but to be consistent we will return fleet.AuthFailedError which is used for unauthorized access.
		return nil, "", ctxerr.Wrap(ctx, fleet.NewAuthFailedError(err.Error()))
	}

	// Only after the signature checked out, so an attacker can't burn assertion
	// IDs with forged responses. This is what stops a captured response from
	// being replayed, in particular on the IdP-initiated path where there is no
	// single-use session to reject it.
	if err := svc.ssoSessionStore.ConsumeAssertion(auth.AssertionID(), auth.AssertionNotOnOrAfter()); err != nil {
		if errors.Is(err, sso.ErrAssertionAlreadyUsed) {
			return nil, "", ctxerr.Wrap(ctx, fleet.NewAuthFailedError(err.Error()))
		}
		return nil, "", ctxerr.Wrap(ctx, err, "consume saml assertion")
	}

	return auth, redirectURL, nil
}

func (svc *Service) GetSSOUser(ctx context.Context, auth fleet.Auth) (*fleet.User, error) {
	user, err := svc.ds.UserByEmail(ctx, auth.UserID())
	if err != nil {
		var nfe endpointer.NotFoundErrorInterface
		if errors.As(err, &nfe) {
			return nil, ctxerr.Wrap(ctx, newSSOError(err, ssoAccountInvalid))
		}
		return nil, ctxerr.Wrap(ctx, err, "find user in sso callback")
	}
	return user, nil
}

func (svc *Service) LoginSSOUser(ctx context.Context, user *fleet.User, redirectURL string) (*fleet.SSOSession, error) {
	logging.WithExtras(ctx, "email", user.Email)

	// if the user is not sso enabled they are not authorized
	if !user.SSOEnabled {
		err := ctxerr.New(ctx, "user not configured to use sso")
		return nil, ctxerr.Wrap(ctx, newSSOError(err, ssoAccountDisabled))
	}

	// Do not allow login if on Fleet Free and the user has a Premium-only role.
	if !license.IsPremium(ctx) {
		if fleet.PremiumRolesPresent(user.GlobalRole, user.Teams) {
			return nil, fleet.ErrMissingLicense
		}
	}

	session, err := svc.ds.NewSession(ctx, user.ID, svc.config.Session.KeySize)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "make session in sso callback")
	}
	result := &fleet.SSOSession{
		Token:       session.Key,
		RedirectURL: redirectURL,
	}
	err = svc.NewActivity(
		ctx,
		user,
		fleet.ActivityTypeUserLoggedIn{
			PublicIP: publicip.FromContext(ctx),
		},
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "create activity in sso callback")
	}
	return result, nil
}

////////////////////////////////////////////////////////////////////////////////
// SSO Settings
////////////////////////////////////////////////////////////////////////////////

type ssoSettingsResponse struct {
	Settings *fleet.SessionSSOSettings `json:"settings,omitempty"`
	Err      error                     `json:"error,omitempty"`
}

func (r ssoSettingsResponse) Error() error { return r.Err }

func settingsSSOEndpoint(ctx context.Context, _ interface{}, svc fleet.Service) (fleet.Errorer, error) {
	settings, err := svc.SSOSettings(ctx)
	if err != nil {
		return ssoSettingsResponse{Err: err}, nil
	}
	return ssoSettingsResponse{Settings: settings}, nil
}

// SSOSettings returns a subset of the Single Sign-On settings as configured in
// the app config. Those can be exposed e.g. via the response to an HTTP request,
// and as such should not contain sensitive information.
func (svc *Service) SSOSettings(ctx context.Context) (*fleet.SessionSSOSettings, error) {
	// skipauth: Basic SSO settings are available to unauthenticated users (so
	// that they have the necessary information to initiate SSO).
	svc.authz.SkipAuthorization(ctx)

	logging.WithLevel(logging.WithNoUser(ctx), slog.LevelInfo)

	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "SessionSSOSettings getting app config")
	}

	var ssoSettings fleet.SSOSettings
	if appConfig.SSOSettings != nil {
		ssoSettings = *appConfig.SSOSettings
	}

	settings := &fleet.SessionSSOSettings{
		IDPName:     ssoSettings.IDPName,
		IDPImageURL: ssoSettings.IDPImageURL,
		SSOEnabled:  ssoSettings.EnableSSO,
	}
	return settings, nil
}

// makeMFAEmail sends an MFA email to the given user
func (svc *Service) makeMFAEmail(ctx context.Context, user fleet.User) error {
	token, err := svc.ds.NewMFAToken(ctx, user.ID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "creating MFA token")
	}

	config, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return err
	}
	var smtpSettings fleet.SMTPSettings
	if config.SMTPSettings != nil {
		smtpSettings = *config.SMTPSettings
	}
	email := fleet.Email{
		Subject:      "Log in to Fleet",
		To:           []string{user.Email},
		ServerURL:    config.ServerSettings.ServerURL,
		SMTPSettings: smtpSettings,
		Mailer: &mail.MFAMailer{
			FullName: user.Name,
			Token:    token,
			BaseURL:  emailLinkBaseURL(config.ServerSettings.ServerURL, svc.config.Server.URLPrefix),
			AssetURL: getAssetURL(),
		},
	}

	return svc.mailService.SendEmail(ctx, email)
}

func (svc *Service) GetSessionByKey(ctx context.Context, key string) (*fleet.Session, error) {
	session, err := svc.ds.SessionByKey(ctx, key)
	if err != nil {
		return nil, err
	}

	err = svc.validateSession(ctx, session)
	if err != nil {
		return nil, err
	}

	if err := svc.ds.MarkSessionAccessed(ctx, session); err != nil {
		return nil, err
	}

	return session, nil
}

func (svc *Service) validateSession(ctx context.Context, session *fleet.Session) error {
	if session == nil {
		return fleet.NewAuthRequiredError("active session not present")
	}

	sessionDuration := svc.config.Session.Duration
	if session.APIOnly != nil && *session.APIOnly {
		sessionDuration = 0 // API-only tokens remain unlimited until manual rotation is implemented
	}

	// duration 0 = unlimited
	if sessionDuration != 0 && time.Since(session.AccessedAt) >= sessionDuration {
		err := svc.ds.DestroySession(ctx, session)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "destroying session")
		}
		return fleet.NewAuthRequiredError("expired session")
	}

	return nil
}
