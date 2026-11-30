package service

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/sso"
)

// windowsZeroTouchOrbitConfig returns the zero-touch part of a Windows host's orbit config, or nil for a host that isn't
// set up with zero-touch.
func (svc *Service) windowsZeroTouchOrbitConfig(ctx context.Context, host *fleet.Host, appConfig *fleet.AppConfig) (*fleet.OrbitWindowsZeroTouch, error) {
	if host.Platform != "windows" {
		return nil, nil
	}
	zt, err := svc.ds.GetWindowsZeroTouchHost(ctx, host.ID)
	switch {
	case fleet.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, ctxerr.Wrap(ctx, err, "get windows zero-touch host")
	}

	if zt.Status == fleet.WindowsZeroTouchAwaitingSignIn {
		enabled, err := svc.windowsZeroTouchEnabledForHost(ctx, host, appConfig)
		if err != nil {
			return nil, err
		}
		if !enabled {
			// Zero-touch was turned off for the host's fleet, or the host moved to a fleet without it: nobody signs in at
			// the sign-in screen for this fleet, so the host is let go as if an admin canceled it.
			canceled, err := svc.ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchCanceled)
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "cancel windows zero-touch host")
			}
			svc.logger.InfoContext(ctx, "windows zero-touch turned off for the host's fleet, canceled the host's setup", "host_id", host.ID)
			if canceled {
				if err := svc.NewActivity(ctx, nil, fleet.ActivityTypeCanceledWindowsZeroTouch{
					HostID:          host.ID,
					HostDisplayName: host.DisplayName(),
				}); err != nil {
					return nil, ctxerr.Wrap(ctx, err, "create activity for automatically canceled windows zero-touch")
				}
			}
			zt.Status = fleet.WindowsZeroTouchCanceled
		}
	}

	cfg := &fleet.OrbitWindowsZeroTouch{Status: zt.Status}
	switch zt.Status {
	case fleet.WindowsZeroTouchAwaitingSignIn:
		serverURL, err := url.Parse(appConfig.ServerSettings.ServerURL)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "parse server url")
		}
		signIn := serverURL.JoinPath("/mdm/sso")
		signIn.RawQuery = url.Values{
			"initiator":     {fleet.SSOInitiatorOrbitSetupExperience},
			"host_uuid":     {host.UUID},
			"sign_in_token": {ptr.ValOrZero(zt.SignInToken)},
		}.Encode()
		cfg.SignInURL = signIn.String()
		cfg.AllowedOrigins = append([]string{originOf(serverURL)}, idpOrigins(ctx, svc, &appConfig.MDM.EndUserAuthentication.SSOProviderSettings)...)
	case fleet.WindowsZeroTouchReleased:
		account, err := svc.ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get idp account for windows zero-touch host")
		}
		if account != nil {
			cfg.EndUser = &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: account.Username, FullName: account.Fullname}
		}
	}
	return cfg, nil
}

// windowsZeroTouchEnabledForHost reports whether the host's current fleet has zero-touch on, with Windows MDM on and
// Premium.
func (svc *Service) windowsZeroTouchEnabledForHost(ctx context.Context, host *fleet.Host, appConfig *fleet.AppConfig) (bool, error) {
	// Without Premium nobody can sign in for a held host or cancel it, so held hosts are let go.
	if !appConfig.MDM.WindowsEnabledAndConfigured || !license.IsPremium(ctx) {
		return false, nil
	}
	if host.TeamID == nil {
		return appConfig.MDM.MacOSSetup.EnableWindowsZeroTouch.Value, nil
	}
	team, err := svc.ds.TeamLite(ctx, *host.TeamID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "get host's fleet for windows zero-touch")
	}
	return team.Config.MDM.MacOSSetup.EnableWindowsZeroTouch.Value, nil
}

func originOf(u *url.URL) string {
	return u.Scheme + "://" + u.Host
}

// idpOriginsCache keeps the IdP's sign-in origins for a few minutes: held hosts poll their orbit config often, and the
// metadata may have to be downloaded.
var idpOriginsCache struct {
	sync.Mutex
	settings fleet.SSOProviderSettings
	origins  []string
	expires  time.Time
}

const (
	idpOriginsCacheTTL = 10 * time.Minute
	// idpOriginsFailureTTL keeps a failed metadata download for a short while, so an IdP that's down or slow doesn't
	// make every held host's config request wait on its own download.
	idpOriginsFailureTTL = time.Minute
)

// idpOrigins returns the origins of the IdP's single sign-on endpoints, where the end user signs in. Errors are logged:
// without them the view still loads Fleet's page, and the IdP page is refused, which the end user and IT can see.
func idpOrigins(ctx context.Context, svc *Service, settings *fleet.SSOProviderSettings) []string {
	idpOriginsCache.Lock()
	defer idpOriginsCache.Unlock()
	if idpOriginsCache.settings == *settings && time.Now().Before(idpOriginsCache.expires) {
		return idpOriginsCache.origins
	}
	if settings.IsEmpty() {
		return nil
	}
	metadata, err := sso.GetMetadata(settings)
	if err != nil {
		svc.logger.ErrorContext(ctx, "get idp metadata for windows zero-touch", "err", err)
		idpOriginsCache.settings, idpOriginsCache.origins, idpOriginsCache.expires = *settings, nil, time.Now().Add(idpOriginsFailureTTL)
		return nil
	}
	var origins []string
	for _, idp := range metadata.IDPSSODescriptors {
		for _, endpoint := range idp.SingleSignOnServices {
			u, err := url.Parse(endpoint.Location)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				continue
			}
			if o := originOf(u); !slices.Contains(origins, o) {
				origins = append(origins, o)
			}
		}
	}
	idpOriginsCache.settings, idpOriginsCache.origins, idpOriginsCache.expires = *settings, origins, time.Now().Add(idpOriginsCacheTTL)
	return origins
}

func postOrbitWindowsMDMBoundToSystemEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	if err := svc.SetOrbitWindowsMDMBoundToSystem(ctx); err != nil {
		return fleet.OrbitPostWindowsMDMBoundToSystemResponse{Err: err}, nil
	}
	return fleet.OrbitPostWindowsMDMBoundToSystemResponse{}, nil
}

func (svc *Service) SetOrbitWindowsMDMBoundToSystem(ctx context.Context) error {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return fleet.OrbitError{Message: "internal error: missing host from request context"}
	}
	if host.Platform != "windows" {
		return &fleet.BadRequestError{Message: "only Windows hosts can report a Windows MDM enrollment binding"}
	}
	// Only zero-touch setup moves the binding; for another host it would hold user-scoped profiles for good.
	if _, err := svc.ds.GetWindowsZeroTouchHost(ctx, host.ID); err != nil {
		if fleet.IsNotFound(err) {
			return &fleet.BadRequestError{Message: "the host isn't set up with Windows zero-touch"}
		}
		return ctxerr.Wrap(ctx, err, "get windows zero-touch host")
	}
	if err := svc.ds.SetMDMWindowsEnrollmentBoundToSystem(ctx, host.UUID); err != nil {
		return ctxerr.Wrap(ctx, err, "set windows mdm enrollment bound to system")
	}
	return nil
}

func postOrbitWindowsZeroTouchCompletedEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	if err := svc.SetOrbitWindowsZeroTouchCompleted(ctx); err != nil {
		return fleet.OrbitPostWindowsZeroTouchCompletedResponse{Err: err}, nil
	}
	return fleet.OrbitPostWindowsZeroTouchCompletedResponse{}, nil
}

func (svc *Service) SetOrbitWindowsZeroTouchCompleted(ctx context.Context) error {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return fleet.OrbitError{Message: "internal error: missing host from request context"}
	}
	// A host that wasn't released (canceled meanwhile, or not a zero-touch host) keeps its status: the request is
	// idempotent and fleetd doesn't need to know.
	if _, err := svc.ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchCompleted); err != nil {
		return ctxerr.Wrap(ctx, err, "set windows zero-touch host completed")
	}
	return nil
}

type cancelWindowsZeroTouchRequest struct {
	HostID uint `url:"id"`
}

type cancelWindowsZeroTouchResponse struct {
	Err error `json:"error,omitempty"`
}

func (r cancelWindowsZeroTouchResponse) Error() error { return r.Err }
func (r cancelWindowsZeroTouchResponse) Status() int  { return http.StatusNoContent }

func cancelWindowsZeroTouchEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*cancelWindowsZeroTouchRequest)
	if err := svc.CancelWindowsZeroTouch(ctx, req.HostID); err != nil {
		return cancelWindowsZeroTouchResponse{Err: err}, nil
	}
	return cancelWindowsZeroTouchResponse{}, nil
}

func (svc *Service) CancelWindowsZeroTouch(ctx context.Context, hostID uint) error {
	// skipauth: No authorization check needed due to implementation returning only license error.
	svc.authz.SkipAuthorization(ctx)
	return fleet.ErrMissingLicense
}
