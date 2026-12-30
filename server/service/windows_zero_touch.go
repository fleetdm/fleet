package service

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service/osquery_utils"
	"github.com/fleetdm/fleet/v4/server/sso"
)

// windowsZeroTouchEnrollmentMoveTimeLimit is how long after an enrollment Fleet waits for fleetd to move it to SYSTEM. Host details
// don't call an enrollment unfinished before that.
const windowsZeroTouchEnrollmentMoveTimeLimit = osquery_utils.WindowsEnrollmentInProgressTimeLimit

// windowsZeroTouchUnmovedEnrollmentRefetchInterval is how often Fleet starts reading the MDM status of a host whose enrollment stays
// unmoved, and windowsZeroTouchUnmovedEnrollmentRefetchWindow for how long it keeps reading it. fleetd removes an enrollment that
// Windows left dead 5 minutes after the device starts again, so one read could come too early to show it.
const (
	windowsZeroTouchUnmovedEnrollmentRefetchInterval = time.Hour
	windowsZeroTouchUnmovedEnrollmentRefetchWindow   = 10 * time.Minute
)

// refetchWindowsZeroTouchHostWithUnmovedEnrollment asks for the MDM status of a host whose enrollment fleetd didn't move to SYSTEM in
// time. A device that lost power while Windows made the enrollment has none to move, and only that status shows it.
func (svc *Service) refetchWindowsZeroTouchHostWithUnmovedEnrollment(ctx context.Context, host *fleet.Host,
	state *fleet.MDMWindowsHostConfigState,
) {
	if state.EnrollmentID == 0 || state.AccountSID != "" || time.Since(state.EnrolledAt) < windowsZeroTouchEnrollmentMoveTimeLimit {
		return
	}
	key := fleet.WindowsZeroTouchUnmovedEnrollmentRefetchPrefix + strconv.FormatUint(uint64(state.EnrollmentID), 10)
	// Reserved before the refetch, so a failure waits for the next interval instead of retrying on every config.
	reserved, err := reserveKey(ctx, svc.keyValueStore, key, windowsZeroTouchUnmovedEnrollmentRefetchInterval)
	if err == nil && reserved {
		until := svc.clock.Now().Add(windowsZeroTouchUnmovedEnrollmentRefetchWindow)
		err = svc.ds.UpdateHostRefetchCriticalQueriesUntil(ctx, host.ID, &until)
	}
	if err != nil {
		svc.logger.WarnContext(ctx, "windows zero-touch: asking for the mdm status of a host with an unmoved mdm enrollment failed", "err", err,
			"host_id", host.ID)
	}
}

// windowsZeroTouchOrbitConfig returns the zero-touch part of a Windows host's orbit config, or nil for a host that isn't set up with
// zero-touch. held reports whether Fleet still holds profiles, scripts and software for the host.
func (svc *Service) windowsZeroTouchOrbitConfig(ctx context.Context, host *fleet.Host, appConfig *fleet.AppConfig) (
	cfg *fleet.OrbitWindowsZeroTouch, held bool, err error,
) {
	if host.Platform != "windows" {
		return nil, false, nil
	}
	zt, err := svc.ds.GetWindowsZeroTouchHost(ctx, host.ID)
	switch {
	case fleet.IsNotFound(err):
		return nil, false, nil
	case err != nil:
		return nil, false, ctxerr.Wrap(ctx, err, "get windows zero-touch host")
	}

	// Nobody can sign in without Windows MDM or Premium, so fleetd waits at the sign-in screen. The host stays held, so the sign-in
	// comes back when both return: fleetd's setup account is already gone, so ending the hold would leave the device with no way in.
	if zt.Held() && (!appConfig.MDM.WindowsEnabledAndConfigured || !license.IsPremium(ctx)) {
		return &fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchCanceled}, true, nil
	}

	cfg = &fleet.OrbitWindowsZeroTouch{Status: zt.Status}
	switch zt.Status {
	case fleet.WindowsZeroTouchAwaitingSignIn:
		serverURL, err := url.Parse(appConfig.ServerSettings.ServerURL)
		if err != nil {
			return nil, false, ctxerr.Wrap(ctx, err, "parse server url")
		}
		// On the MDM URL, like macOS's: the IdP posts to the callback there, which needs the SSO session cookie that the page's own
		// request set, so the page must be on the same origin. The retry's sessionStorage is per origin too.
		mdmURL, err := url.Parse(appConfig.MDMUrl())
		if err != nil {
			return nil, false, ctxerr.Wrap(ctx, err, "parse mdm url")
		}
		idpOrigins, signInErr := svc.idpOrigins(ctx, &appConfig.MDM.EndUserAuthentication.SSOProviderSettings)
		signIn := sso.URLWithPrefix(mdmURL, svc.config.Server.URLPrefix, "/mdm/sso")
		query := url.Values{
			"initiator":     {fleet.SSOInitiatorOrbitSetupExperience},
			"host_uuid":     {host.UUID},
			"sign_in_token": {ptr.ValOrZero(zt.SignInToken)},
		}
		// The page shows the error before the end user tries, and Sign in checks again. fleetd doesn't reload the page for a
		// change in this alone, since the end user may be signing in at the IdP.
		if signInErr != "" {
			query.Set(fleet.WindowsZeroTouchSignInErrorParam, string(signInErr))
		}
		signIn.RawQuery = query.Encode()
		cfg.SignInURL = signIn.String()
		cfg.AllowedOrigins = []string{originOf(serverURL)}
		if mdmURL.Host != "" && !slices.Contains(cfg.AllowedOrigins, originOf(mdmURL)) {
			cfg.AllowedOrigins = append(cfg.AllowedOrigins, originOf(mdmURL))
		}
		cfg.AllowedOrigins = append(cfg.AllowedOrigins, idpOrigins...)
		cfg.SignInError = signInErr
	case fleet.WindowsZeroTouchSettingUp:
		account, err := svc.ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
		if err != nil {
			return nil, false, ctxerr.Wrap(ctx, err, "get idp account of windows zero-touch host")
		}
		if account != nil {
			cfg.EndUser = &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: account.Username, FullName: account.Fullname}
		}
	}
	return cfg, zt.Held(), nil
}

func originOf(u *url.URL) string {
	return u.Scheme + "://" + u.Host
}

// idpOriginsCache keeps the IdP's sign-in origins for a few minutes, because held hosts poll their orbit config often and the
// metadata may have to be downloaded.
var idpOriginsCache struct {
	sync.Mutex
	settings  fleet.SSOProviderSettings
	origins   []string
	signInErr fleet.WindowsZeroTouchSignInError
	expires   time.Time
	// goodUntil is how long a good result outlives failed downloads.
	goodUntil time.Time
}

const (
	idpOriginsCacheTTL = 10 * time.Minute
	// idpOriginsFailureTTL keeps a failed metadata download for a short while, so an IdP that's down or slow doesn't make every held
	// host's config request wait on its own download, and a fix shows up on the sign-in screen soon.
	idpOriginsFailureTTL = time.Minute
	// idpOriginsGoodGrace is how long past its TTL a good result is kept while downloads fail. A changed answer moves a sign-in
	// screen that's mid-sign-in at the IdP back to Fleet's page, so one slow download shouldn't change it. Sign in itself
	// still reports an IdP that's down, since it downloads the metadata on its own.
	idpOriginsGoodGrace = 10 * time.Minute
)

// idpOrigins returns the origins of the IdP's single sign-on endpoints, where the end user signs in, or why the end user can't sign
// in there. The error's detail is only logged: it can carry the metadata URL, which held hosts shouldn't get.
func (svc *Service) idpOrigins(ctx context.Context, settings *fleet.SSOProviderSettings) ([]string, fleet.WindowsZeroTouchSignInError) {
	// The same check as the sign-in's, so the screen and the sign-in agree on whether an IdP is connected.
	if settings.IsEmpty() {
		return nil, fleet.WindowsZeroTouchIdPNotConfigured
	}
	idpOriginsCache.Lock()
	defer idpOriginsCache.Unlock()
	if idpOriginsCache.settings == *settings && time.Now().Before(idpOriginsCache.expires) {
		return idpOriginsCache.origins, idpOriginsCache.signInErr
	}
	cache := func(origins []string, signInErr fleet.WindowsZeroTouchSignInError, ttl time.Duration) {
		idpOriginsCache.settings, idpOriginsCache.origins, idpOriginsCache.signInErr = *settings, origins, signInErr
		idpOriginsCache.expires = time.Now().Add(ttl)
		idpOriginsCache.goodUntil = time.Time{}
		if signInErr == "" {
			idpOriginsCache.goodUntil = idpOriginsCache.expires.Add(idpOriginsGoodGrace)
		}
	}
	metadata, err := sso.GetMetadata(settings)
	if err != nil {
		svc.logger.ErrorContext(ctx, "get idp metadata for windows zero-touch", "err", err)
		if idpOriginsCache.settings == *settings && idpOriginsCache.signInErr == "" && time.Now().Before(idpOriginsCache.goodUntil) {
			// Tried again after the failure TTL, and never kept past the grace.
			idpOriginsCache.expires = time.Now().Add(idpOriginsFailureTTL)
			if idpOriginsCache.expires.After(idpOriginsCache.goodUntil) {
				idpOriginsCache.expires = idpOriginsCache.goodUntil
			}
			return idpOriginsCache.origins, ""
		}
		cache(nil, fleet.WindowsZeroTouchIdPUnavailable, idpOriginsFailureTTL)
		return nil, fleet.WindowsZeroTouchIdPUnavailable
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
	// The screen may load any of the IdP's endpoints, but the sign-in starts at this one.
	if _, err := sso.SignInDestinationURL(metadata); err != nil {
		svc.logger.ErrorContext(ctx, "idp metadata for windows zero-touch has no usable sign-in endpoint",
			"idp_name", settings.IDPName, "err", err)
		cache(nil, fleet.WindowsZeroTouchIdPUnavailable, idpOriginsFailureTTL)
		return nil, fleet.WindowsZeroTouchIdPUnavailable
	}
	cache(origins, "", idpOriginsCacheTTL)
	return origins, ""
}

func postOrbitWindowsZeroTouchResultEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitPostWindowsZeroTouchResultRequest)
	if err := svc.SetOrbitWindowsZeroTouchResult(ctx, req.Status); err != nil {
		return fleet.OrbitPostWindowsZeroTouchResultResponse{Err: err}, nil
	}
	return fleet.OrbitPostWindowsZeroTouchResultResponse{}, nil
}

func (svc *Service) SetOrbitWindowsZeroTouchResult(ctx context.Context, status fleet.WindowsZeroTouchStatus) error {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return newOsqueryError("internal error: missing host from request context")
	}
	switch status {
	case fleet.WindowsZeroTouchCompleted:
	case fleet.WindowsZeroTouchFailed:
		if err := svc.cancelFailedWindowsZeroTouchSetup(ctx, host); err != nil {
			return err
		}
	default:
		return &fleet.BadRequestError{Message: fmt.Sprintf("unsupported windows zero-touch result status %q", status)}
	}
	// Only a host that's setting up completes or fails. For any other host the request does nothing, so fleetd can repeat it.
	if _, err := svc.ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, status); err != nil {
		return ctxerr.Wrap(ctx, err, "set windows zero-touch host status")
	}
	return nil
}

// cancelFailedWindowsZeroTouchSetup cancels the setup steps still pending on a host whose setup failed, and records
// canceled_setup_experience, as Autopilot's ESP does at its time limit. It runs before the status change, so a request that fails
// halfway is finished when fleetd repeats it.
func (svc *Service) cancelFailedWindowsZeroTouchSetup(ctx context.Context, host *fleet.Host) error {
	zt, err := svc.ds.GetWindowsZeroTouchHost(ctx, host.ID)
	if err != nil {
		if fleet.IsNotFound(err) {
			return nil
		}
		return ctxerr.Wrap(ctx, err, "get windows zero-touch host")
	}
	if zt.Status != fleet.WindowsZeroTouchSettingUp {
		return nil
	}
	seHostUUID, err := fleet.HostUUIDForSetupExperience(host)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get setup experience host uuid")
	}
	// When a required install failed, Fleet already canceled the rest and recorded the activity for it.
	_, err = svc.cancelWindowsSetupExperience(ctx, host.ID, host.TeamID, host.DisplayName(), seHostUUID,
		func(canceled bool, steps []*fleet.SetupExperienceStatusResult) bool {
			return canceled || !slices.ContainsFunc(steps, func(s *fleet.SetupExperienceStatusResult) bool {
				return s.Status == fleet.SetupExperienceStatusFailure
			})
		})
	return err
}

func (svc *Service) WindowsZeroTouchSetupProfiles(ctx context.Context, host *fleet.Host) ([]*fleet.SetupExperienceConfigurationProfileResult, error) {
	if host.Platform != "windows" {
		return nil, nil
	}
	// fleetd asks right after its config shows the sign-in, which a replica may not have yet. Without it, setup would wait for nothing.
	zt, err := svc.ds.GetWindowsZeroTouchHost(ctxdb.RequirePrimary(ctx, true), host.ID)
	if err != nil && !fleet.IsNotFound(err) {
		return nil, ctxerr.Wrap(ctx, err, "get windows zero-touch host")
	}
	if zt == nil || zt.Status != fleet.WindowsZeroTouchSettingUp || zt.HoldEndedAt == nil {
		return nil, nil
	}
	// Without Windows MDM, nothing delivers the profiles.
	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app config")
	}
	if !appConfig.MDM.WindowsEnabledAndConfigured {
		return nil, nil
	}
	// Profiles are keyed by UUID, so a host that shares the UUID with the enrollment's owner must not see the owner's. The profiles
	// come from the primary, so the owner does too.
	owner, err := svc.ds.GetWindowsMDMUUIDOwner(ctxdb.RequirePrimary(ctx, true), host.UUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get owner of windows mdm uuid")
	}
	if owner != 0 && owner != host.ID {
		return nil, nil
	}
	// A device that was offline during Windows setup isn't enrolled in Windows MDM, so no profiles can arrive.
	device, err := svc.ds.MDMWindowsGetEnrolledDeviceWithHostUUID(ctx, host.UUID)
	if err != nil {
		if fleet.IsNotFound(err) {
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "get windows mdm enrollment of zero-touch host")
	}
	// fleetd starts setup once the device is enrolled, which can be long after the sign-in, so the window runs from the later one.
	now := svc.clock.Now()
	if now.Sub(*zt.HoldEndedAt) >= fleet.WindowsZeroTouchSetupWindow && now.Sub(device.CreatedAt) >= fleet.WindowsZeroTouchSetupWindow {
		return nil, nil
	}

	// Queue the profiles the reconciler hasn't yet, so a host whose end user signed in moments ago waits for them too.
	if err := ReconcileWindowsProfilesForEnrollingHost(ctx, svc.ds, svc.logger, host.UUID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "reconcile profiles of windows zero-touch host setting up")
	}
	// The primary has the rows just queued. A replica without them would let fleetd finish setup before they're delivered.
	profiles, err := svc.ds.GetHostMDMWindowsProfiles(ctxdb.RequirePrimary(ctx, true), host.UUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get profiles of windows zero-touch host")
	}
	// Zero-touch moves the enrollment to SYSTEM, which holds user-scoped profiles until a user context exists.
	heldForUserContext := microsoft_mdm.WindowsUserContextStateFromDevice(device).HoldsUserScope()
	installs := make([]fleet.HostMDMWindowsProfile, 0, len(profiles))
	var pendingUUIDs []string
	for _, p := range profiles {
		if p.OperationType != fleet.MDMOperationTypeInstall {
			continue
		}
		if heldForUserContext && fleet.IsWindowsUserScopeHoldDetail(p.Detail) {
			continue
		}
		installs = append(installs, p)
		if p.Status == nil || *p.Status == fleet.MDMDeliveryPending {
			pendingUUIDs = append(pendingUUIDs, p.ProfileUUID)
		}
	}
	// Setup waits only for device profiles. A user-scoped profile can be pending without a hold detail, for example before the
	// reconciler marks it, so its scope comes from its content. Only pending profiles can block setup, so only those are loaded.
	var contents map[string]fleet.MDMWindowsProfileContents
	if len(pendingUUIDs) > 0 {
		contents, err = svc.ds.GetMDMWindowsProfilesContents(ctx, pendingUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get contents of pending profiles of windows zero-touch host")
		}
	}
	results := make([]*fleet.SetupExperienceConfigurationProfileResult, 0, len(installs))
	for _, p := range installs {
		status := fleet.MDMDeliveryPending
		if p.Status != nil {
			status = *p.Status
		}
		if c, ok := contents[p.ProfileUUID]; ok && status == fleet.MDMDeliveryPending &&
			fleet.WindowsProfileScopeFromBytes(c.SyncML) == fleet.WindowsProfileScopeUser {
			continue
		}
		results = append(results, &fleet.SetupExperienceConfigurationProfileResult{
			ProfileUUID: p.ProfileUUID,
			Name:        p.Name,
			Status:      status,
		})
	}
	return results, nil
}
