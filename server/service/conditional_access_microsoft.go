package service

import (
	"context"
	"errors"
	"strings"
	"time"
	"uuid"

	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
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

// Enrollment determines management independently of the selected checks.
// A missing value cannot satisfy an enabled check.
func appleMobileCompliant(h *fleet.AppleMobileConditionalAccessHost, cfg *fleet.TeamConfigLite, now time.Time) bool {
	checks := cfg.Integrations.AppleMobileCompliance
	if checks == nil {
		return true
	}
	if checks.RequireLostModeDisabled && (h.LostModeEnabled == nil || *h.LostModeEnabled) {
		return false
	}
	if hours := checks.MaxMDMCheckInHours; hours > 0 {
		if h.LastMDMCheckIn == nil || h.LastMDMCheckIn.After(now) || now.Sub(*h.LastMDMCheckIn) > time.Duration(hours)*time.Hour {
			return false
		}
	}
	if checks.RequireMinimumOSVersion {
		updates := cfg.MDM.IOSUpdates
		if h.Platform == "ipados" {
			updates = cfg.MDM.IPadOSUpdates
		}
		minimum := updates.MinimumVersion.Value
		if updates.EnforcesLatestVersion() {
			// The latest eligible version is hardware-specific.
			minimum = h.TargetOSVersion
		}
		if _, err := fleet.VersionToSemverVersion(minimum); err != nil {
			return false
		}
		return fleet.IsAtLeastVersion(appleMobileOSVersion(h.OSVersion), minimum)
	}
	return true
}

// Load settings once per page. Unassigned stores both its conditional access
// and OS update settings in the global configuration.
func (svc *Service) appleMobileComplianceConfigs(ctx context.Context, hosts []fleet.AppleMobileConditionalAccessHost) (map[uint]*fleet.TeamConfigLite, error) {
	configs := make(map[uint]*fleet.TeamConfigLite)
	var ids []uint
	for i := range hosts {
		id := hosts[i].TeamID
		if id == nil {
			if configs[0] != nil {
				continue
			}
			ac, err := svc.ds.AppConfig(ctx)
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "load Unassigned compliance settings")
			}
			configs[0] = &fleet.TeamConfigLite{
				Integrations: fleet.TeamIntegrations{
					ConditionalAccessEnabled: ac.Integrations.ConditionalAccessEnabled,
					AppleMobileCompliance:    ac.Integrations.AppleMobileCompliance,
				},
				MDM: fleet.TeamMDM{IOSUpdates: ac.MDM.IOSUpdates, IPadOSUpdates: ac.MDM.IPadOSUpdates},
			}
		} else if _, ok := configs[*id]; !ok {
			configs[*id] = nil
			ids = append(ids, *id)
		}
	}
	if len(ids) > 0 {
		teams, err := svc.ds.TeamLitesByIDs(ctx, ids)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "load fleet compliance settings")
		}
		for _, team := range teams {
			configs[team.ID] = &team.Config
		}
	}
	return configs, nil
}

// SyncAppleMobileConditionalAccess evaluates every verified registration.
// A fleet setting or the age of a check-in can change without a device event.
func (svc *Service) SyncAppleMobileConditionalAccess(ctx context.Context) error {
	ctx = ctxdb.RequirePrimary(ctx, true)
	const batchSize = 100
	var after uint
	var firstErr error
	for {
		integration, err := svc.configuredMicrosoftConditionalAccess(ctx)
		if err != nil || integration == nil {
			return err
		}
		hosts, err := svc.ds.ListAppleMobileConditionalAccessHosts(ctx, after, batchSize)
		if err != nil {
			return err
		}
		configs, err := svc.appleMobileComplianceConfigs(ctx, hosts)
		if err != nil {
			return err
		}
		// Wait for Microsoft receipts before releasing the schedule lock.
		var uploads errgroup.Group
		uploads.SetLimit(10)
		now := time.Now()
		for i := range hosts {
			h := &hosts[i]
			var teamID uint
			if h.TeamID != nil {
				teamID = *h.TeamID
			}
			cfg := configs[teamID]
			if cfg == nil || !cfg.Integrations.ConditionalAccessEnabled.Value {
				continue
			}
			managed := h.ConnectedToFleet
			compliant := appleMobileCompliant(h, cfg, now)
			if h.Managed != nil && *h.Managed == managed && h.Compliant != nil && *h.Compliant == compliant {
				continue
			}
			uploads.Go(func() error {
				ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
				defer cancel()
				err := svc.setHostConditionalAccess(ctx, integration, h.Platform, &h.HostConditionalAccessStatus, managed, compliant, h.LastCheckInTime, nil)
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
