package service

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"uuid"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/gdmf"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_microsoft_proxy"
	"golang.org/x/sync/errgroup"
)

// Desktop policy reports and mobile sync require a current Premium license
// and a fully provisioned Microsoft connection.
func (svc *Service) configuredMicrosoftConditionalAccess(ctx context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
	if !license.IsPremium(ctx) {
		return nil, nil
	}
	integration, err := svc.ds.ConditionalAccessMicrosoftGet(ctx)
	if err != nil {
		if fleet.IsNotFound(err) {
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "failed to load the integration")
	}
	if integration == nil || !integration.SetupDone {
		return nil, nil
	}
	return integration, nil
}

func appleMobileOSVersion(version string) string {
	return strings.TrimPrefix(strings.TrimPrefix(version, "iOS "), "iPadOS ")
}

// Enrolled devices pass by default. With additional checks enabled, missing
// evidence for any of the three requirements fails compliance, except for Lost
// Mode on account-driven enrollments, which can't report it. The OS version
// check is skipped when the fleet sets no minimum version.
func appleMobileCompliant(h *fleet.AppleMobileConditionalAccessHost, additionalChecks bool, mdm *fleet.TeamMDM, now time.Time) bool {
	if !h.ConnectedToFleet || !additionalChecks {
		return h.ConnectedToFleet
	}
	if h.LastMDMCheckIn == nil || h.LastMDMCheckIn.After(now) || now.Sub(*h.LastMDMCheckIn) > 24*time.Hour {
		return false
	}
	if h.LostModeEnabled == nil && !h.AccountDriven {
		return false
	}
	if (h.LostModeEnabled != nil && *h.LostModeEnabled) || mdm == nil {
		return false
	}
	updates := appleMobileOSUpdates(h.Platform, mdm)
	minimum := updates.MinimumVersion.Value
	if minimum == "" {
		return true
	}
	if updates.EnforcesLatestVersion() {
		// The latest eligible version is hardware-specific.
		minimum = h.LatestOSVersion
	}
	if _, err := fleet.VersionToSemverVersion(minimum); err != nil {
		return false
	}
	return fleet.IsAtLeastVersion(appleMobileOSVersion(h.OSVersion), minimum)
}

func appleMobileOSUpdates(platform string, mdm *fleet.TeamMDM) fleet.AppleOSUpdateSettings {
	if platform == "ipados" {
		return mdm.IPadOSUpdates
	}
	return mdm.IOSUpdates
}

const maxConcurrentAppleMobileUploads = 10

// Only the OS update target varies by fleet. Unassigned uses the global targets.
func (svc *Service) appleMobileOSSettings(ctx context.Context, ac *fleet.AppConfig, hosts []fleet.AppleMobileConditionalAccessHost) (map[uint]*fleet.TeamMDM, error) {
	if !ac.Integrations.EntraConditionalAccess.RequireAdditionalChecks {
		return nil, nil
	}
	settings := map[uint]*fleet.TeamMDM{
		0: {IOSUpdates: ac.MDM.IOSUpdates, IPadOSUpdates: ac.MDM.IPadOSUpdates},
	}
	var ids []uint
	for i := range hosts {
		if id := hosts[i].TeamID; id != nil {
			if _, ok := settings[*id]; !ok {
				settings[*id] = nil
				ids = append(ids, *id)
			}
		}
	}
	if len(ids) > 0 {
		teams, err := svc.ds.TeamLitesByIDs(ctx, ids)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "load fleet OS update settings")
		}
		for _, team := range teams {
			settings[team.ID] = &team.Config.MDM
		}
	}
	return settings, nil
}

// setAppleMobileLatestOSVersions sets LatestOSVersion on the hosts whose fleet enforces the latest
// version. It uses the model each host reports, not the target in host_mdm_apple_os_updates, which
// account-driven hosts and hosts enrolled before Fleet tracked targets don't have. It returns
// updateAssets, loaded if it was nil and a host needed it, to reuse for the next batch.
func (svc *Service) setAppleMobileLatestOSVersions(
	ctx context.Context, hosts []fleet.AppleMobileConditionalAccessHost, settings map[uint]*fleet.TeamMDM,
	updateAssets map[string][]fleet.AppleSoftwareUpdateAsset,
) (map[string][]fleet.AppleSoftwareUpdateAsset, error) {
	for i := range hosts {
		h := &hosts[i]
		mdm := settings[ptr.ValOrZero(h.TeamID)]
		if mdm == nil || !appleMobileOSUpdates(h.Platform, mdm).EnforcesLatestVersion() {
			continue
		}
		if updateAssets == nil {
			var err error
			if updateAssets, err = svc.ds.ListAppleOSUpdateAssets(ctx); err != nil {
				return nil, ctxerr.Wrap(ctx, err, "list Apple OS update assets")
			}
		}
		latest, err := gdmf.GetLatestOSVersion(fleet.MDMAppleMachineInfo{Product: h.HardwareModel}, updateAssets)
		if err != nil {
			// The model is unknown or Apple doesn't list it, so the host fails the OS version check.
			svc.logger.DebugContext(ctx, "no latest OS version for conditional access", "host_id", h.HostID, "err", err)
			continue
		}
		h.LatestOSVersion = latest.ProductVersion
	}
	return updateAssets, nil
}

// SyncAppleMobileConditionalAccess evaluates every verified registration.
// A fleet setting or the age of a check-in can change without a device event.
func (svc *Service) SyncAppleMobileConditionalAccess(ctx context.Context) error {
	ctx = ctxdb.RequirePrimary(ctx, true)
	const batchSize = 100
	var after uint
	var firstErr error
	var updateAssets map[string][]fleet.AppleSoftwareUpdateAsset
	for {
		integration, err := svc.configuredMicrosoftConditionalAccess(ctx)
		if err != nil || integration == nil {
			return err
		}
		ac, err := svc.ds.AppConfig(ctx)
		if err != nil {
			return err
		}
		entra := ac.Integrations.EntraConditionalAccess
		if !entra.EnableIOSIPadOS {
			return firstErr
		}
		hosts, err := svc.ds.ListAppleMobileConditionalAccessHosts(ctx, after, batchSize)
		if err != nil {
			return err
		}
		settings, err := svc.appleMobileOSSettings(ctx, ac, hosts)
		if err != nil {
			return err
		}
		updateAssets, err = svc.setAppleMobileLatestOSVersions(ctx, hosts, settings, updateAssets)
		if err != nil {
			return err
		}
		// Wait for Microsoft receipts before releasing the schedule lock.
		var uploads errgroup.Group
		uploads.SetLimit(maxConcurrentAppleMobileUploads)
		now := time.Now()
		for i := range hosts {
			h := &hosts[i]
			var teamID uint
			if h.TeamID != nil {
				teamID = *h.TeamID
			}
			managed := h.ConnectedToFleet
			compliant := appleMobileCompliant(h, entra.RequireAdditionalChecks, settings[teamID], now)
			if h.Managed != nil && *h.Managed == managed && h.Compliant != nil && *h.Compliant == compliant {
				continue
			}
			uploads.Go(func() error {
				ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
				defer cancel()
				// Microsoft can apply a report that Fleet never sees confirmed.
				current, err := svc.ds.ClearAppleMobileConditionalAccessReport(ctx, &h.HostConditionalAccessStatus)
				if err != nil || !current {
					return err
				}
				err = svc.setHostConditionalAccess(ctx, integration, h.Platform, &h.HostConditionalAccessStatus, managed, compliant, h.LastCheckInTime, nil)
				if se, ok := errors.AsType[*conditional_access_microsoft_proxy.StatusError](err); ok && se.Code == http.StatusNotFound && h.HostDeleted {
					// Without its Entra user, a deleted host has no access left to withdraw.
					return svc.ds.ConfirmAppleMobileConditionalAccess(ctx, &h.HostConditionalAccessStatus, managed, compliant)
				}
				if err != nil {
					svc.logger.ErrorContext(ctx, "sync Microsoft conditional access", "host_id", h.HostID, "err", err)
				}
				return err
			})
		}
		if err := uploads.Wait(); err != nil && firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if len(hosts) < batchSize {
			return firstErr
		}
		after = hosts[len(hosts)-1].HostID
	}
}

// ensureIOSCompliancePolicy creates the iOS partner compliance policy, if it's missing, when iOS/iPadOS
// is turned on. Setup creates it for new connections; this covers connections made before it did.
// Microsoft may not evaluate iOS compliance reports without it.
func (svc *Service) ensureIOSCompliancePolicy(ctx context.Context, oldEntra, newEntra fleet.EntraConditionalAccessSettings) error {
	if !newEntra.EnableIOSIPadOS || oldEntra.EnableIOSIPadOS {
		return nil
	}
	integration, err := svc.configuredMicrosoftConditionalAccess(ctx)
	if err != nil || integration == nil {
		return err
	}
	// The proxy client has no timeout of its own.
	callCtx, cancel := context.WithTimeout(ctx, fleethttp.DefaultTimeout)
	defer cancel()
	err = svc.conditionalAccessMicrosoftProxy.CreateCompliancePolicy(callCtx, integration.TenantID, integration.ProxyServerSecret, "iOS")
	if err == nil {
		return nil
	}
	if se, ok := errors.AsType[*conditional_access_microsoft_proxy.StatusError](err); ok && se.Code == http.StatusNotFound {
		return fleet.NewInvalidArgumentError("integrations.entra_conditional_access",
			`No "Fleet conditional access" group was found in Microsoft Entra. Create the group and try again.`)
	}
	// A 502 hides the proxy's status: a 401 from fleetdm.com would read as an expired Fleet session.
	return ctxerr.Wrap(ctx,
		fleet.NewBadGatewayError("Couldn't create the iOS compliance policy in Microsoft Intune", err),
		"create iOS compliance policy")
}

type conditionalAccessMicrosoftCreateRequest struct {
	// MicrosoftTenantID holds the Entra tenant ID.
	MicrosoftTenantID string `json:"microsoft_tenant_id"`
}

type conditionalAccessMicrosoftCreateResponse struct {
	// MicrosoftAuthenticationURL holds the URL to redirect the admin to consent access
	// to the tenant to Fleet's multi-tenant application.
	MicrosoftAuthenticationURL string `json:"microsoft_authentication_url"`
	Err                        error  `json:"error,omitempty"`
}

func (r conditionalAccessMicrosoftCreateResponse) Error() error { return r.Err }

func conditionalAccessMicrosoftCreateEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*conditionalAccessMicrosoftCreateRequest)
	adminConsentURL, err := svc.ConditionalAccessMicrosoftCreateIntegration(ctx, req.MicrosoftTenantID)
	if err != nil {
		return conditionalAccessMicrosoftCreateResponse{Err: err}, nil
	}
	return conditionalAccessMicrosoftCreateResponse{
		MicrosoftAuthenticationURL: adminConsentURL,
	}, nil
}

func (svc *Service) ConditionalAccessMicrosoftCreateIntegration(ctx context.Context, tenantID string) (adminConsentURL string, err error) {
	// 0. Check user is authorized to create an integration.
	if err := svc.authz.Authorize(ctx, &fleet.ConditionalAccessMicrosoftIntegration{}, fleet.ActionWrite); err != nil {
		return "", ctxerr.Wrap(ctx, err, "failed to authorize")
	}

	if lic, _ := license.FromContext(ctx); lic == nil || !lic.IsPremium() {
		return "", fleet.ErrMissingLicense
	}

	// The tenant ID is later sent to the proxy in query strings, so only accept the canonical GUID format Entra uses.
	if _, err := uuid.Parse(tenantID); len(tenantID) != 36 || err != nil {
		return "", fleet.NewInvalidArgumentError("microsoft_tenant_id", "must be a valid Microsoft Entra tenant ID (GUID)")
	}

	// Load current integration, if any.
	existingIntegration, err := svc.ConditionalAccessMicrosoftGet(ctx)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "failed to load the integration")
	}
	switch {
	case existingIntegration != nil && existingIntegration.TenantID == tenantID:
		// Nothing to do, integration with same tenant ID has already been created.
		// Retrieve settings of the integration to get the admin consent URL.
		getResponse, err := svc.conditionalAccessMicrosoftProxy.Get(ctx, existingIntegration.TenantID, existingIntegration.ProxyServerSecret)
		if err != nil {
			return "", ctxerr.Wrap(ctx, err, "failed to get the integration settings")
		}
		return getResponse.AdminConsentURL, nil
	case existingIntegration != nil && existingIntegration.SetupDone:
		return "", &fleet.BadRequestError{Message: "integration already setup"}
	}

	//
	// At this point we have two scenarios:
	//	- There's no integration yet, so we need to create a new one.
	//	- There's an integration already with a different TenantID and has not been setup.
	//

	// Create integration on the proxy.
	proxyCreateResponse, err := svc.conditionalAccessMicrosoftProxy.Create(ctx, tenantID)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "failed to create integration in proxy")
	}

	// Create integration in datastore.
	if err := svc.ds.ConditionalAccessMicrosoftCreateIntegration(ctx, proxyCreateResponse.TenantID, proxyCreateResponse.Secret); err != nil {
		return "", ctxerr.Wrap(ctx, err, "failed to create integration in datastore")
	}

	// Retrieve settings of the integration to get the admin consent URL.
	getResponse, err := svc.conditionalAccessMicrosoftProxy.Get(ctx, proxyCreateResponse.TenantID, proxyCreateResponse.Secret)

	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "failed to get the integration settings")
	}
	return getResponse.AdminConsentURL, nil
}

type conditionalAccessMicrosoftConfirmRequest struct{}

type conditionalAccessMicrosoftConfirmResponse struct {
	ConfigurationCompleted bool   `json:"configuration_completed"`
	SetupError             string `json:"setup_error"`
	Err                    error  `json:"error,omitempty"`
}

func (r conditionalAccessMicrosoftConfirmResponse) Error() error { return r.Err }

func conditionalAccessMicrosoftConfirmEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	_ = request.(*conditionalAccessMicrosoftConfirmRequest)
	configurationCompleted, setupError, err := svc.ConditionalAccessMicrosoftConfirm(ctx)
	if err != nil {
		return conditionalAccessMicrosoftConfirmResponse{Err: err}, nil
	}
	return conditionalAccessMicrosoftConfirmResponse{
		ConfigurationCompleted: configurationCompleted,
		SetupError:             setupError,
	}, nil
}

func (svc *Service) ConditionalAccessMicrosoftConfirm(ctx context.Context) (configurationCompleted bool, setupError string, err error) {
	// Check user is authorized to write integrations.
	if err := svc.authz.Authorize(ctx, &fleet.ConditionalAccessMicrosoftIntegration{}, fleet.ActionWrite); err != nil {
		return false, "", ctxerr.Wrap(ctx, err, "failed to authorize")
	}

	if lic, _ := license.FromContext(ctx); lic == nil || !lic.IsPremium() {
		return false, "", fleet.ErrMissingLicense
	}

	// Load current integration.
	integration, err := svc.ds.ConditionalAccessMicrosoftGet(ctx)
	if err != nil {
		return false, "", ctxerr.Wrap(ctx, err, "failed to load the integration")
	}

	if integration.SetupDone {
		return true, "", nil
	}

	getResponse, err := svc.conditionalAccessMicrosoftProxy.Get(ctx, integration.TenantID, integration.ProxyServerSecret)
	if err != nil {
		svc.logger.ErrorContext(ctx, "failed to get integration settings from proxy", "err", err)
		return false, "", nil
	}

	if !getResponse.SetupDone {
		var setupError string
		if getResponse.SetupError != nil {
			svc.logger.ErrorContext(ctx, "setup is not done", "setup_error", getResponse.SetupError)
			setupError = *getResponse.SetupError
		}
		return false, setupError, nil
	}

	if err := svc.ds.ConditionalAccessMicrosoftMarkSetupDone(ctx); err != nil {
		return false, "", ctxerr.Wrap(ctx, err, "failed to mark setup_done=true")
	}

	if err := svc.NewActivity(
		ctx,
		authz.UserFromContext(ctx),
		fleet.ActivityTypeAddedConditionalAccessIntegrationMicrosoft{},
	); err != nil {
		return false, "", ctxerr.Wrap(ctx, err, "create activity for conditional access integration microsoft")
	}

	return true, "", nil
}

type conditionalAccessMicrosoftDeleteRequest struct{}

type conditionalAccessMicrosoftDeleteResponse struct {
	Err error `json:"error,omitempty"`
}

func (r conditionalAccessMicrosoftDeleteResponse) Error() error { return r.Err }

func conditionalAccessMicrosoftDeleteEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	_ = request.(*conditionalAccessMicrosoftDeleteRequest)
	if err := svc.ConditionalAccessMicrosoftDelete(ctx); err != nil {
		return conditionalAccessMicrosoftDeleteResponse{Err: err}, nil
	}
	return conditionalAccessMicrosoftDeleteResponse{}, nil
}

func (svc *Service) ConditionalAccessMicrosoftDelete(ctx context.Context) error {
	// Check user is authorized to delete an integration.
	if err := svc.authz.Authorize(ctx, &fleet.ConditionalAccessMicrosoftIntegration{}, fleet.ActionWrite); err != nil {
		return ctxerr.Wrap(ctx, err, "failed to authorize")
	}

	if lic, _ := license.FromContext(ctx); lic == nil || !lic.IsPremium() {
		return fleet.ErrMissingLicense
	}

	// Load current integration.
	integration, err := svc.ds.ConditionalAccessMicrosoftGet(ctx)
	if err != nil {
		if fleet.IsNotFound(err) {
			return &fleet.BadRequestError{Message: "integration not found"}
		}
		return ctxerr.Wrap(ctx, err, "failed to load the integration")
	}

	// Delete integration on the proxy.
	deleteResponse, err := svc.conditionalAccessMicrosoftProxy.Delete(ctx, integration.TenantID, integration.ProxyServerSecret)
	if err != nil {
		if fleet.IsNotFound(err) {
			// In case there's an issue on the Proxy database we want to make sure to
			// allow deleting the integration in Fleet, so we continue.
			svc.logger.WarnContext(ctx, "delete returned not found, continuing...")
		} else {
			return ctxerr.Wrap(ctx, err, "failed to delete the integration on the proxy")
		}
	} else if deleteResponse.Error != "" {
		return ctxerr.Wrap(ctx, errors.New(deleteResponse.Error), "delete on the proxy failed")
	}

	// Delete integration in datastore.
	if err := svc.ds.ConditionalAccessMicrosoftDelete(ctx); err != nil {
		return ctxerr.Wrap(ctx, err, "failed to delete integration in datastore")
	}

	if err := svc.NewActivity(
		ctx,
		authz.UserFromContext(ctx),
		fleet.ActivityTypeDeletedConditionalAccessIntegrationMicrosoft{},
	); err != nil {
		return ctxerr.Wrap(ctx, err, "create activity for deletion of conditional access integration microsoft")
	}

	return nil
}

func (svc *Service) ConditionalAccessMicrosoftGet(ctx context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
	// Check user is authorized to read app config (which is where expose integration information)
	if err := svc.authz.Authorize(ctx, &fleet.AppConfig{}, fleet.ActionRead); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "failed to authorize")
	}

	if lic, _ := license.FromContext(ctx); lic == nil || !lic.IsPremium() {
		return nil, nil
	}

	// Load current integration.
	integration, err := svc.ds.ConditionalAccessMicrosoftGet(ctx)
	if err != nil {
		if fleet.IsNotFound(err) {
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "failed to load the integration")
	}

	return integration, nil
}
