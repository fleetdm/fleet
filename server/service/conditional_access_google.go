package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strings"

	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/outboundauth"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_google"
)

const missingServerPrivateKeyMessage = "Missing required private key. Learn how to configure the private key here: https://fleetdm.com/learn-more-about/fleet-server-private-key"

////////////////////////////////////////////////////////////////////////////////
// POST /api/_version_/fleet/conditional_access/google
////////////////////////////////////////////////////////////////////////////////

type connectGoogleConditionalAccessRequest struct {
	CustomerID        string          `json:"customer_id"`
	AdminEmail        string          `json:"admin_email"`
	ServiceAccountKey json.RawMessage `json:"service_account_key"`
}

type googleConditionalAccessResponse struct {
	CustomerID string `json:"customer_id"`
	AdminEmail string `json:"admin_email"`
	fleet.ConditionalAccessGoogleStatus
	Err error `json:"error,omitempty"`
}

func (r googleConditionalAccessResponse) Error() error { return r.Err }

func newGoogleConditionalAccessResponse(
	settings *fleet.GoogleConditionalAccessIntegration, status *fleet.ConditionalAccessGoogleStatus,
) googleConditionalAccessResponse {
	var resp googleConditionalAccessResponse
	if settings != nil {
		resp.CustomerID = settings.CustomerID
		resp.AdminEmail = settings.AdminEmail
	}
	if status != nil {
		resp.ConditionalAccessGoogleStatus = *status
	}
	return resp
}

func connectGoogleConditionalAccessEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*connectGoogleConditionalAccessRequest)
	if err := svc.ConnectGoogleConditionalAccess(ctx, req.CustomerID, req.AdminEmail, req.ServiceAccountKey); err != nil {
		return googleConditionalAccessResponse{Err: err}, nil
	}
	// Read back from the primary so replica lag doesn't show the state from before the connect.
	settings, status, err := svc.GetGoogleConditionalAccess(ctxdb.RequirePrimary(ctx, true))
	if err != nil {
		return googleConditionalAccessResponse{Err: err}, nil
	}
	return newGoogleConditionalAccessResponse(settings, status), nil
}

func (svc *Service) ConnectGoogleConditionalAccess(ctx context.Context, customerID, adminEmail string, serviceAccountKey json.RawMessage) error {
	if err := svc.authz.Authorize(ctx, &fleet.ConditionalAccessGoogleIntegration{}, fleet.ActionWrite); err != nil {
		return ctxerr.Wrap(ctx, err, "failed to authorize")
	}
	if lic, _ := license.FromContext(ctx); lic == nil || !lic.IsPremium() {
		return fleet.ErrMissingLicense
	}
	if svc.googleConditionalAccess == nil {
		return ctxerr.New(ctx, "google conditional access client is not configured")
	}

	settings := fleet.GoogleConditionalAccessIntegration{CustomerID: customerID, AdminEmail: adminEmail}
	invalid := &fleet.InvalidArgumentError{}
	keyGiven := len(serviceAccountKey) > 0 && string(serviceAccountKey) != "null"
	if identity := svc.outboundIdentity(fleet.OutboundIdentityGoogleConditionalAccess); identity != nil {
		settings.ValidateServerManaged(invalid)
		if keyGiven {
			invalid.Append("service_account_key", googleConditionalAccessManagedMessage(identity, "service_account_key"))
		}
		if invalid.HasErrors() {
			return ctxerr.Wrap(ctx, invalid)
		}
		ctx = ctxdb.RequirePrimary(ctx, true)
		appConfig, err := svc.ds.AppConfig(ctxdb.BypassCachedMysql(ctx, true))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "load app config")
		}
		return svc.applyGoogleConditionalAccessSettings(ctx, appConfig, settings, nil, nil)
	}
	settings.Validate(invalid)
	// The delegation check rejects any key Google can't use.
	if !keyGiven {
		invalid.Append("service_account_key", "service_account_key is required")
	}
	if invalid.HasErrors() {
		return ctxerr.Wrap(ctx, invalid)
	}
	if svc.config.Server.PrivateKey == "" || testSetEmptyPrivateKey {
		return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("service_account_key", missingServerPrivateKeyMessage))
	}

	ctx = ctxdb.RequirePrimary(ctx, true)
	appConfig, err := svc.ds.AppConfig(ctxdb.BypassCachedMysql(ctx, true))
	if err != nil {
		return ctxerr.Wrap(ctx, err, "load app config")
	}
	storedKey, err := svc.googleConditionalAccessKey(ctx)
	if err != nil {
		return err
	}
	return svc.applyGoogleConditionalAccessSettings(ctx, appConfig, settings, serviceAccountKey, storedKey)
}

func googleConditionalAccessManagedMessage(identity outboundauth.Profile, field string) string {
	return outboundauth.ManagedMessage(fleet.OutboundIdentityGoogleConditionalAccess, identity, "Google conditional access", field)
}

// applyGoogleConditionalAccessSettings connects the integration with settings and key,
// calling Google and fleetdm.com only for what differs from the config and storedKey.
func (svc *Service) applyGoogleConditionalAccessSettings(
	ctx context.Context, appConfig *fleet.AppConfig, settings fleet.GoogleConditionalAccessIntegration, key, storedKey []byte,
) error {
	existing, err := svc.googleConditionalAccessIntegration(ctx)
	if err != nil {
		return err
	}
	// A registration is always for the customer the config names.
	current := appConfig.Integrations.GoogleConditionalAccess
	// A bound integration uses no key: it's left out of the comparison, and a stored one is kept as it is.
	keyChanged := svc.outboundIdentity(fleet.OutboundIdentityGoogleConditionalAccess) == nil && !sameGoogleServiceAccountKey(storedKey, key)
	changed := keyChanged || current == nil || *current != settings
	if !changed && existing != nil && existing.State == fleet.ConditionalAccessGoogleStateConnected {
		return nil
	}

	registeredCustomerID := googleConditionalAccessCustomerID(current)
	needsProof := !googleConditionalAccessRegisteredFor(existing, registeredCustomerID, settings.CustomerID)
	if err := svc.verifyGoogleConditionalAccess(ctx, settings, key, "service_account_key", needsProof); err != nil {
		return err
	}
	// From here fleetdm.com and the stored state change together, so a client that
	// disconnects must not stop it halfway: a registration whose secret isn't saved can't
	// be removed.
	ctx = context.WithoutCancel(ctx)
	wasRegistered := existing.Registered()
	changedCustomer := registeredCustomerID != settings.CustomerID
	leftCustomer := wasRegistered && changedCustomer
	if changedCustomer {
		if err := svc.leaveGoogleConditionalAccessCustomer(ctx, appConfig.ServerSettings.ServerURL, registeredCustomerID,
			googleConditionalAccessSecret(existing)); err != nil {
			return err
		}
		existing = nil
	}
	// Saved before registering, so a failed registration is retried by the next config
	// update.
	if keyChanged {
		if err := svc.storeGoogleConditionalAccessKey(ctx, key); err != nil {
			return err
		}
	}
	if err := svc.saveGoogleConditionalAccessSettings(ctx, appConfig, settings); err != nil {
		return err
	}
	if err := svc.registerGoogleConditionalAccess(ctx, appConfig.ServerSettings.ServerURL, settings, key, existing); err != nil {
		if leftCustomer {
			svc.newGoogleConditionalAccessLeftActivity(ctx)
		}
		return err
	}
	return svc.newGoogleConditionalAccessConnectedActivity(ctx, wasRegistered, changed)
}

// newGoogleConditionalAccessConnectedActivity logs the addition on the first successful
// registration, and one edit for a change to a registered integration, even when the
// change replaced the registration.
func (svc *Service) newGoogleConditionalAccessConnectedActivity(ctx context.Context, wasRegistered, changed bool) error {
	var activity fleet.ActivityDetails
	switch {
	case !wasRegistered:
		activity = fleet.ActivityTypeAddedConditionalAccessIntegrationGoogle{}
	case changed:
		activity = fleet.ActivityTypeEditedConditionalAccessIntegrationGoogle{}
	default:
		return nil
	}
	if err := svc.NewActivity(ctx, authz.UserFromContext(ctx), activity); err != nil {
		return ctxerr.Wrapf(ctx, err, "create activity %s", activity.ActivityName())
	}
	return nil
}

// newGoogleConditionalAccessLeftActivity logs the deletion when a customer change dropped
// the previous registration and the new one failed, so nothing replaced it; the retry logs
// the addition. Its own failure is only logged: the caller returns the registration error.
func (svc *Service) newGoogleConditionalAccessLeftActivity(ctx context.Context) {
	deleted := fleet.ActivityTypeDeletedConditionalAccessIntegrationGoogle{}
	if err := svc.NewActivity(ctx, authz.UserFromContext(ctx), deleted); err != nil {
		svc.logger.ErrorContext(ctx, "create activity for deletion of google conditional access integration", "err", err)
	}
}

////////////////////////////////////////////////////////////////////////////////
// PATCH /api/_version_/fleet/conditional_access/google
////////////////////////////////////////////////////////////////////////////////

type updateGoogleConditionalAccessRequest struct {
	CustomerID        *string         `json:"customer_id"`
	AdminEmail        *string         `json:"admin_email"`
	ServiceAccountKey json.RawMessage `json:"service_account_key"`
}

func updateGoogleConditionalAccessEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*updateGoogleConditionalAccessRequest)
	if err := svc.UpdateGoogleConditionalAccess(ctx, req.CustomerID, req.AdminEmail, req.ServiceAccountKey); err != nil {
		return googleConditionalAccessResponse{Err: err}, nil
	}
	// Read back from the primary so replica lag doesn't show the state from before the update.
	settings, status, err := svc.GetGoogleConditionalAccess(ctxdb.RequirePrimary(ctx, true))
	if err != nil {
		return googleConditionalAccessResponse{Err: err}, nil
	}
	return newGoogleConditionalAccessResponse(settings, status), nil
}

func (svc *Service) UpdateGoogleConditionalAccess(ctx context.Context, customerID, adminEmail *string, serviceAccountKey json.RawMessage) error {
	if err := svc.authz.Authorize(ctx, &fleet.ConditionalAccessGoogleIntegration{}, fleet.ActionWrite); err != nil {
		return ctxerr.Wrap(ctx, err, "failed to authorize")
	}
	if lic, _ := license.FromContext(ctx); lic == nil || !lic.IsPremium() {
		return fleet.ErrMissingLicense
	}
	if svc.googleConditionalAccess == nil {
		return ctxerr.New(ctx, "google conditional access client is not configured")
	}

	ctx = ctxdb.RequirePrimary(ctx, true)
	appConfig, err := svc.ds.AppConfig(ctxdb.BypassCachedMysql(ctx, true))
	if err != nil {
		return ctxerr.Wrap(ctx, err, "load app config")
	}
	current := appConfig.Integrations.GoogleConditionalAccess
	if current == nil {
		return &fleet.BadRequestError{Message: "integration not found"}
	}

	settings := *current
	if customerID != nil {
		settings.CustomerID = *customerID
	}
	if adminEmail != nil {
		settings.AdminEmail = *adminEmail
	}
	invalid := &fleet.InvalidArgumentError{}
	if identity := svc.outboundIdentity(fleet.OutboundIdentityGoogleConditionalAccess); identity != nil {
		settings.ValidateServerManaged(invalid)
		if len(serviceAccountKey) > 0 && string(serviceAccountKey) != "null" {
			invalid.Append("service_account_key", googleConditionalAccessManagedMessage(identity, "service_account_key"))
		}
		if invalid.HasErrors() {
			return ctxerr.Wrap(ctx, invalid)
		}
		return svc.applyGoogleConditionalAccessSettings(ctx, appConfig, settings, nil, nil)
	}
	settings.Validate(invalid)
	if invalid.HasErrors() {
		return ctxerr.Wrap(ctx, invalid)
	}
	if svc.config.Server.PrivateKey == "" || testSetEmptyPrivateKey {
		return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("service_account_key", missingServerPrivateKeyMessage))
	}

	storedKey, err := svc.googleConditionalAccessKey(ctx)
	if err != nil {
		return err
	}
	key := []byte(serviceAccountKey)
	if len(key) == 0 || string(key) == "null" {
		key = storedKey
	}
	if len(key) == 0 {
		return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("service_account_key",
			"service_account_key is required because no service account key is stored"))
	}
	return svc.applyGoogleConditionalAccessSettings(ctx, appConfig, settings, key, storedKey)
}

////////////////////////////////////////////////////////////////////////////////
// GET /api/_version_/fleet/conditional_access/google
////////////////////////////////////////////////////////////////////////////////

func getGoogleConditionalAccessEndpoint(ctx context.Context, _ any, svc fleet.Service) (fleet.Errorer, error) {
	settings, status, err := svc.GetGoogleConditionalAccess(ctx)
	if err != nil {
		return googleConditionalAccessResponse{Err: err}, nil
	}
	return newGoogleConditionalAccessResponse(settings, status), nil
}

func (svc *Service) GetGoogleConditionalAccess(ctx context.Context) (*fleet.GoogleConditionalAccessIntegration, *fleet.ConditionalAccessGoogleStatus, error) {
	if err := svc.authz.Authorize(ctx, &fleet.AppConfig{}, fleet.ActionRead); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "failed to authorize")
	}
	if lic, _ := license.FromContext(ctx); lic == nil || !lic.IsPremium() {
		return nil, nil, nil
	}
	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "load app config")
	}
	status := &fleet.ConditionalAccessGoogleStatus{ManagedInServerConfig: svc.outboundIdentity(fleet.OutboundIdentityGoogleConditionalAccess) != nil}
	settings := appConfig.Integrations.GoogleConditionalAccess
	// The connection state and the key only exist while the integration is configured.
	if settings == nil {
		return nil, status, nil
	}

	integration, err := svc.googleConditionalAccessIntegration(ctx)
	if err != nil {
		return nil, nil, err
	}
	keyStored, err := svc.googleConditionalAccessKeyStored(ctx)
	if err != nil {
		return nil, nil, err
	}
	status.ServiceAccountKeyConfigured = keyStored
	if integration != nil {
		status.State = integration.State
		status.ErrorMessage = integration.ErrorMessage
	}
	return settings, status, nil
}

////////////////////////////////////////////////////////////////////////////////
// DELETE /api/_version_/fleet/conditional_access/google
////////////////////////////////////////////////////////////////////////////////

type deleteGoogleConditionalAccessResponse struct {
	Err error `json:"error,omitempty"`
}

func (r deleteGoogleConditionalAccessResponse) Error() error { return r.Err }

func deleteGoogleConditionalAccessEndpoint(ctx context.Context, _ any, svc fleet.Service) (fleet.Errorer, error) {
	if err := svc.DeleteGoogleConditionalAccess(ctx); err != nil {
		return deleteGoogleConditionalAccessResponse{Err: err}, nil
	}
	return deleteGoogleConditionalAccessResponse{}, nil
}

func (svc *Service) DeleteGoogleConditionalAccess(ctx context.Context) error {
	if err := svc.authz.Authorize(ctx, &fleet.ConditionalAccessGoogleIntegration{}, fleet.ActionWrite); err != nil {
		return ctxerr.Wrap(ctx, err, "failed to authorize")
	}
	if lic, _ := license.FromContext(ctx); lic == nil || !lic.IsPremium() {
		return fleet.ErrMissingLicense
	}

	ctx = ctxdb.RequirePrimary(ctx, true)
	existing, err := svc.googleConditionalAccessIntegration(ctx)
	if err != nil {
		return err
	}
	keyStored, err := svc.googleConditionalAccessKeyStored(ctx)
	if err != nil {
		return err
	}
	appConfig, err := svc.ds.AppConfig(ctxdb.BypassCachedMysql(ctx, true))
	if err != nil {
		return ctxerr.Wrap(ctx, err, "load app config")
	}
	current := appConfig.Integrations.GoogleConditionalAccess
	active := existing != nil && existing.State != fleet.ConditionalAccessGoogleStateDeleted
	if !active && !keyStored && current == nil {
		return &fleet.BadRequestError{Message: "integration not found"}
	}

	// A client that disconnects must not stop the removal halfway, which would leave
	// Fleet with a registration fleetdm.com no longer has.
	ctx = context.WithoutCancel(ctx)

	// The setting is cleared last, so a failed DELETE can be retried.
	if err := svc.removeGoogleConditionalAccess(ctx, appConfig.ServerSettings.ServerURL,
		googleConditionalAccessCustomerID(current), existing); err != nil {
		return err
	}
	if keyStored {
		if err := svc.deleteGoogleConditionalAccessKey(ctx); err != nil {
			return err
		}
	}
	if current != nil {
		appConfig.Integrations.GoogleConditionalAccess = nil
		if err := svc.ds.SaveAppConfig(ctx, appConfig); err != nil {
			return ctxerr.Wrap(ctx, err, "save app config")
		}
	}
	return nil
}

// removeGoogleConditionalAccess drops what fleetdm.com holds for the row's secret first,
// so a failure changes nothing and the customer is free for another server right away,
// then marks the row deleted. Nothing is unmarked in Google, and the device rows are kept
// for a re-add for the same customer.
func (svc *Service) removeGoogleConditionalAccess(
	ctx context.Context, serverURL, customerID string, existing *fleet.ConditionalAccessGoogleIntegration,
) error {
	if existing == nil || existing.State == fleet.ConditionalAccessGoogleStateDeleted {
		return nil
	}
	registered := existing.Registered()
	if existing.ProxyServerSecret != "" {
		if err := svc.deleteGoogleConditionalAccessRegistration(ctx, serverURL, customerID, existing.ProxyServerSecret); err != nil {
			return err
		}
	}
	if err := svc.saveGoogleConditionalAccessRow(ctx, nil, fleet.ConditionalAccessGoogleStateDeleted, nil); err != nil {
		return err
	}
	if registered {
		if err := svc.NewActivity(ctx, authz.UserFromContext(ctx), fleet.ActivityTypeDeletedConditionalAccessIntegrationGoogle{}); err != nil {
			return ctxerr.Wrap(ctx, err, "create activity for deletion of google conditional access integration")
		}
	}
	return nil
}

type googleConditionalAccessAction int

const (
	googleConditionalAccessNoop googleConditionalAccessAction = iota
	googleConditionalAccessConnect
	googleConditionalAccessRemove
)

// googleConditionalAccessPlan is the work an app config update implies for the
// integration, decided before the dry-run return so the delegation check can run in
// a dry run too.
type googleConditionalAccessPlan struct {
	action   googleConditionalAccessAction
	settings fleet.GoogleConditionalAccessIntegration
	existing *fleet.ConditionalAccessGoogleIntegration
	key      []byte
	// storeKey is set when key came with the update and replaces the stored key.
	storeKey bool
	// oldCustomerID and oldServerURL are the config's before the update, which an existing
	// registration was made with, so they are used to leave or remove it. serverURL is the
	// server URL after the update, used to register.
	oldCustomerID string
	oldServerURL  string
	serverURL     string
	// leftCustomer is set once a customer change has dropped the previous registration.
	leftCustomer bool
	// retry is set when the settings didn't change and a previous connection didn't
	// complete. A retry never fails the config update: its error is recorded as the
	// integration's error message instead, except for a Google outage, which skips the retry.
	retry       bool
	retryReason string
	// unanswered is the secret of a retried connection whose finish got no answer:
	// fleetdm.com is asked whether it completed, and no new connection is started.
	unanswered string
}

// copyGoogleConditionalAccessSettings returns a copy of the settings, nil for nil.
func copyGoogleConditionalAccessSettings(settings *fleet.GoogleConditionalAccessIntegration) *fleet.GoogleConditionalAccessIntegration {
	if settings == nil {
		return nil
	}
	settingsCopy := *settings
	return &settingsCopy
}

// mergeGoogleConditionalAccessSettings settles appConfig's google_conditional_access once
// the payload was decoded over it, and reports whether the payload carries the setting. A
// null or absent one keeps old, the settings before the decode. In overwrite mode (GitOps)
// a given object replaces them rather than merging, and a null one turns the integration
// off: fleetctl sends null when the YAML has none, while older fleetctl versions don't send
// the key at all.
func mergeGoogleConditionalAccessSettings(
	appConfig *fleet.AppConfig, old, given *fleet.GoogleConditionalAccessIntegration, overwrite bool, payload []byte,
) bool {
	cleared := overwrite && googleConditionalAccessInPayload(payload)
	switch {
	case given == nil && cleared:
		appConfig.Integrations.GoogleConditionalAccess = nil
	case given == nil:
		appConfig.Integrations.GoogleConditionalAccess = old
	case overwrite:
		replaced := *given
		appConfig.Integrations.GoogleConditionalAccess = &replaced
	}
	return given != nil || cleared
}

// dropGoogleConditionalAccessStatus removes the status from a config about to be saved: it
// is filled on read and never stored.
func dropGoogleConditionalAccessStatus(appConfig *fleet.AppConfig) {
	if appConfig.ConditionalAccess != nil {
		appConfig.ConditionalAccess.Google = nil
	}
}

// logGoogleConditionalAccessUpdateError logs the integration's error, if any, of an app
// config update that returns another error.
func (svc *Service) logGoogleConditionalAccessUpdateError(ctx context.Context, err error) {
	if err != nil {
		svc.logger.ErrorContext(ctx, "google conditional access update", "err", err)
	}
}

// planVerifiedGoogleConditionalAccess plans the work an app config update implies for the
// integration and verifies it with Google. There is no plan on Fleet Free.
func (svc *Service) planVerifiedGoogleConditionalAccess(
	ctx context.Context, premium bool, oldSettings, settings *fleet.GoogleConditionalAccessIntegration, requested bool,
	newKey []byte, oldServerURL, serverURL string,
) (*googleConditionalAccessPlan, error) {
	if !premium {
		return nil, nil
	}
	plan, err := svc.planGoogleConditionalAccess(ctx, oldSettings, settings, requested, newKey, oldServerURL, serverURL)
	if err != nil {
		return nil, err
	}
	if err := svc.verifyGoogleConditionalAccessPlan(ctx, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

// planGoogleConditionalAccess compares the desired settings with the config's and the
// connection state, so a GitOps run that resends the same settings makes no Google or
// fleetdm.com call. Only an update that carries the Google settings (requested) is
// planned, so an unrelated config change never reads the integration or depends on Google
// or fleetdm.com being reachable. Nil settings mean the integration is off, and nothing is
// read when it is off before and after the update.
func (svc *Service) planGoogleConditionalAccess(
	ctx context.Context, oldSettings, settings *fleet.GoogleConditionalAccessIntegration, requested bool,
	newKey []byte, oldServerURL, serverURL string,
) (*googleConditionalAccessPlan, error) {
	if !requested || (oldSettings == nil && settings == nil) {
		return nil, nil
	}
	if svc.googleConditionalAccess == nil {
		return nil, ctxerr.New(ctx, "google conditional access client is not configured")
	}
	ctx = ctxdb.RequirePrimary(ctx, true)
	existing, err := svc.googleConditionalAccessIntegration(ctx)
	if err != nil {
		return nil, err
	}
	plan := &googleConditionalAccessPlan{
		existing: existing, oldCustomerID: googleConditionalAccessCustomerID(oldSettings),
		oldServerURL: oldServerURL, serverURL: serverURL,
	}

	if settings == nil {
		plan.action = googleConditionalAccessRemove
		return plan, nil
	}
	plan.settings = *settings

	connected := googleConditionalAccessConnected(existing, oldSettings, *settings)
	if newKey == nil && connected {
		return plan, nil
	}
	if svc.outboundIdentity(fleet.OutboundIdentityGoogleConditionalAccess) != nil {
		// The bound profile is the credential, so there's no key to store or require.
		plan.action = googleConditionalAccessConnect
		plan.retry = oldSettings != nil && *oldSettings == *settings
		return plan, nil
	}
	key, err := svc.googleConditionalAccessKey(ctx)
	if err != nil {
		return nil, err
	}
	if newKey != nil {
		if sameGoogleServiceAccountKey(key, newKey) {
			if connected {
				return plan, nil
			}
		} else {
			plan.action = googleConditionalAccessConnect
			plan.key = newKey
			plan.storeKey = true
			return plan, nil
		}
	}
	if len(key) == 0 {
		// Removing the integration deletes its key, so adding it back needs a key too.
		return nil, ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("integrations.google_conditional_access.api_key_json",
			"api_key_json is required because no service account key is stored"))
	}
	plan.action = googleConditionalAccessConnect
	plan.key = key
	plan.retry = oldSettings != nil && *oldSettings == *settings
	return plan, nil
}

func (svc *Service) verifyGoogleConditionalAccessPlan(ctx context.Context, plan *googleConditionalAccessPlan) error {
	if plan == nil || plan.action != googleConditionalAccessConnect {
		return nil
	}
	needsProof := !googleConditionalAccessRegisteredFor(plan.existing, plan.oldCustomerID, plan.settings.CustomerID)
	if plan.retry {
		if secret := plan.existing.UnconfirmedSecret(); secret != "" {
			if plan.existing.State == fleet.ConditionalAccessGoogleStatePending {
				// A finish that got no answer: fleetdm.com is asked once whether it completed,
				// which doesn't depend on Google.
				plan.unanswered = secret
			} else {
				// fleetdm.com refused this connection. Fleet never signs a new proof by itself
				// for it, so only an admin's connect tries again.
				plan.action = googleConditionalAccessNoop
			}
			return nil
		}
		err := svc.checkGoogleDelegation(ctx, plan.settings, plan.key, needsProof)
		if _, outage := errors.AsType[*fleet.GatewayError](err); outage {
			// An outage says nothing about the connection, so its state is kept and the next
			// update retries.
			svc.logger.WarnContext(ctx, "skip google conditional access retry", "err", err)
			plan.action = googleConditionalAccessNoop
		} else if err != nil {
			plan.retryReason = err.Error()
		}
		return nil
	}
	return svc.verifyGoogleConditionalAccess(ctx, plan.settings, plan.key, "integrations.google_conditional_access", needsProof)
}

// applyGoogleConditionalAccessPlan does the part of the plan that must come before the
// app config is saved, so a failure leaves the config unchanged: leaving a changed or
// removed customer on fleetdm.com, and storing a new key. The removed integration's key
// is deleted by finishGoogleConditionalAccessPlan, so a failed save doesn't need a new
// key upload to add it back.
func (svc *Service) applyGoogleConditionalAccessPlan(ctx context.Context, plan *googleConditionalAccessPlan) error {
	if plan == nil {
		return nil
	}
	// As in the endpoints, a client that disconnects must not stop a change on fleetdm.com
	// before Fleet has recorded it.
	ctx = ctxdb.RequirePrimary(context.WithoutCancel(ctx), true)
	switch plan.action {
	case googleConditionalAccessRemove:
		return svc.removeGoogleConditionalAccess(ctx, plan.oldServerURL, plan.oldCustomerID, plan.existing)
	case googleConditionalAccessConnect:
		if plan.retry {
			return nil
		}
		if err := svc.leaveChangedGoogleConditionalAccessCustomer(ctx, plan); err != nil {
			return err
		}
		if plan.storeKey {
			// Stored before registering, so a failed registration is retried with this key.
			return svc.storeGoogleConditionalAccessKey(ctx, plan.key)
		}
	}
	return nil
}

// finishGoogleConditionalAccessPlan does the rest of the plan once the app config holds
// the new settings: a failed registration is recorded against the settings the config
// shows, and a removed integration's key is deleted only once the config says it is off.
func (svc *Service) finishGoogleConditionalAccessPlan(ctx context.Context, plan *googleConditionalAccessPlan) error {
	if plan == nil {
		return nil
	}
	// As in the endpoints, a client that disconnects must not stop a registration from
	// being saved, or dropped if the save fails.
	ctx = ctxdb.RequirePrimary(context.WithoutCancel(ctx), true)
	switch plan.action {
	case googleConditionalAccessRemove:
		return svc.deleteGoogleConditionalAccessKey(ctx)
	case googleConditionalAccessConnect:
	default:
		return nil
	}
	wasRegistered := plan.leftCustomer || plan.existing.Registered()
	if !plan.retry {
		if err := svc.registerGoogleConditionalAccess(ctx, plan.serverURL, plan.settings, plan.key, plan.existing); err != nil {
			if plan.leftCustomer {
				svc.newGoogleConditionalAccessLeftActivity(ctx)
			}
			return err
		}
		return svc.newGoogleConditionalAccessConnectedActivity(ctx, wasRegistered, true)
	}

	// A retry has the same customer as before, so there is no customer to leave.
	if plan.retryReason != "" {
		return svc.saveGoogleConditionalAccessRow(ctx, plan.existing, fleet.ConditionalAccessGoogleStateDelegationFailed, &plan.retryReason)
	}
	var connected bool
	var err error
	if plan.unanswered != "" {
		connected, err = svc.settleUnansweredGoogleConditionalAccessConnection(ctx, plan)
	} else {
		err = svc.registerGoogleConditionalAccess(ctx, plan.serverURL, plan.settings, plan.key, plan.existing)
		connected = err == nil
	}
	if connected && err == nil {
		err = svc.newGoogleConditionalAccessConnectedActivity(ctx, wasRegistered, false)
	}
	if err != nil {
		svc.logger.ErrorContext(ctx, "retry google conditional access connection", "err", err)
	}
	return nil
}

// leaveChangedGoogleConditionalAccessCustomer leaves the previous customer when the
// customer ID changed.
func (svc *Service) leaveChangedGoogleConditionalAccessCustomer(ctx context.Context, plan *googleConditionalAccessPlan) error {
	if plan.oldCustomerID == plan.settings.CustomerID {
		return nil
	}
	registered := plan.existing.Registered()
	if err := svc.leaveGoogleConditionalAccessCustomer(ctx, plan.oldServerURL, plan.oldCustomerID,
		googleConditionalAccessSecret(plan.existing)); err != nil {
		return err
	}
	plan.existing = nil
	plan.leftCustomer = registered
	return nil
}

// takeGoogleConditionalAccessKey clears the key from the settings, since it is stored in
// mdm_config_assets and never with the app config, and returns it when one was given.
func (svc *Service) takeGoogleConditionalAccessKey(gca *fleet.GoogleConditionalAccessIntegration, invalid *fleet.InvalidArgumentError) []byte {
	if gca == nil {
		return nil
	}
	key := gca.APIKeyJSON
	gca.APIKeyJSON = ""
	if !key.Provided() {
		return nil
	}
	if identity := svc.outboundIdentity(fleet.OutboundIdentityGoogleConditionalAccess); identity != nil {
		invalid.Append("integrations.google_conditional_access.api_key_json", googleConditionalAccessManagedMessage(identity, "api_key_json"))
		return nil
	}
	if svc.config.Server.PrivateKey == "" || testSetEmptyPrivateKey {
		invalid.Append("integrations.google_conditional_access.api_key_json", missingServerPrivateKeyMessage)
	}
	return []byte(key)
}

// GoogleConditionalAccessClient holds the fleetdm.com relay and the Cloud Identity
// client factory.
type GoogleConditionalAccessClient struct {
	Relay         conditional_access_google.Relay
	CloudIdentity conditional_access_google.CloudIdentityFactory
}

// googleConditionalAccessCredentials authenticate the Cloud Identity calls for settings as settings.AdminEmail: with identity, the outbound_identity profile the integration is bound to, or else with key (the stored service account key). A bound integration without an admin email calls Google as the profile's service account.
func googleConditionalAccessCredentials(identity outboundauth.Profile, settings fleet.GoogleConditionalAccessIntegration, key []byte) conditional_access_google.Credentials {
	creds := conditional_access_google.Credentials{CustomerID: settings.CustomerID, AdminEmail: settings.AdminEmail}
	if identity == nil {
		creds.ServiceAccountKey = key
		return creds
	}
	creds.Identity = identity
	return creds
}

// NewGoogleConditionalAccessClient accepts a plain HTTP relay in dev mode, for the
// mock relay.
func NewGoogleConditionalAccessClient(relayURI string, logger *slog.Logger) *GoogleConditionalAccessClient {
	var opts []conditional_access_google.RelayOption
	if dev_mode.IsEnabled {
		opts = append(opts, conditional_access_google.AllowHTTP())
	}
	return &GoogleConditionalAccessClient{
		Relay:         conditional_access_google.NewRelay(relayURI, opts...),
		CloudIdentity: conditional_access_google.NewCloudIdentityFactory(logger),
	}
}

// googleConditionalAccessConnected reports whether the integration is connected with
// settings, given the settings currently in the config.
func googleConditionalAccessConnected(
	existing *fleet.ConditionalAccessGoogleIntegration, current *fleet.GoogleConditionalAccessIntegration,
	settings fleet.GoogleConditionalAccessIntegration,
) bool {
	return existing != nil && existing.State == fleet.ConditionalAccessGoogleStateConnected &&
		current != nil && *current == settings
}

func googleConditionalAccessSecret(existing *fleet.ConditionalAccessGoogleIntegration) string {
	if existing == nil {
		return ""
	}
	return existing.ProxyServerSecret
}

// googleConditionalAccessRegisteredFor reports whether existing is the registration of
// customerID, given the customer it was made for.
func googleConditionalAccessRegisteredFor(existing *fleet.ConditionalAccessGoogleIntegration, registeredCustomerID, customerID string) bool {
	return existing.Registered() && registeredCustomerID == customerID
}

// googleConditionalAccessCustomerID is the customer a stored registration belongs to:
// the one the config names.
func googleConditionalAccessCustomerID(settings *fleet.GoogleConditionalAccessIntegration) string {
	if settings == nil {
		return ""
	}
	return settings.CustomerID
}

// checkGoogleDelegation's error message is shown to the admin. With needsProof, it also
// checks that Google issues the read-only token a proof asks for, so a delegation without
// that scope fails here with a clear message and nothing is sent to fleetdm.com.
func (svc *Service) checkGoogleDelegation(ctx context.Context, settings fleet.GoogleConditionalAccessIntegration, key []byte, needsProof bool) error {
	creds := googleConditionalAccessCredentials(svc.outboundIdentity(fleet.OutboundIdentityGoogleConditionalAccess), settings, key)
	if err := svc.checkGoogleDelegationScope(ctx, creds, "Couldn't connect to Google: ", ""); err != nil || !needsProof {
		return err
	}
	creds.ReadOnly = true
	suffix := ". Add " + conditional_access_google.DevicesReadOnlyScope + " to the service account's domain-wide delegation."
	if creds.AdminEmail == "" {
		// A bound service account without an admin email has no domain-wide delegation to add the scope to.
		suffix = ""
	}
	return svc.checkGoogleDelegationScope(ctx, creds, "Couldn't connect to Google with the read-only devices scope: ", suffix)
}

func (svc *Service) checkGoogleDelegationScope(ctx context.Context, creds conditional_access_google.Credentials, prefix, suffix string) error {
	rejected := func(err error) error {
		msg := err.Error()
		if suffix != "" {
			// Google's answer can be a sentence with its own period, and the suffix starts with one.
			msg = strings.TrimSuffix(msg, ".")
		}
		return errors.New(prefix + msg + suffix)
	}
	client, err := svc.googleConditionalAccess.CloudIdentity(ctx, creds)
	if err != nil {
		return rejected(err)
	}
	if err := client.CheckDelegation(ctx); err != nil {
		// An outage says nothing about the settings, so it isn't reported against them.
		if conditional_access_google.IsUnavailable(err) {
			return fleet.NewBadGatewayError("Couldn't verify the settings with Google", err)
		}
		return rejected(err)
	}
	return nil
}

func (svc *Service) verifyGoogleConditionalAccess(
	ctx context.Context, settings fleet.GoogleConditionalAccessIntegration, key []byte, field string, needsProof bool,
) error {
	if err := svc.checkGoogleDelegation(ctx, settings, key, needsProof); err != nil {
		if gwErr, ok := errors.AsType[*fleet.GatewayError](err); ok {
			return ctxerr.Wrap(ctx, gwErr, "check google delegation")
		}
		return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError(field, err.Error()))
	}
	return nil
}

// saveGoogleConditionalAccessRow saves the connection state, keeping the secret of
// registration (nil to drop it).
func (svc *Service) saveGoogleConditionalAccessRow(
	ctx context.Context, registration *fleet.ConditionalAccessGoogleIntegration,
	state fleet.ConditionalAccessGoogleState, errorMessage *string,
) error {
	row := &fleet.ConditionalAccessGoogleIntegration{State: state, ErrorMessage: errorMessage}
	if registration != nil {
		row.ProxyServerSecret = registration.ProxyServerSecret
	}
	if err := svc.ds.SaveGoogleConditionalAccessIntegration(ctx, row); err != nil {
		return ctxerr.Wrap(ctx, err, "save google conditional access integration")
	}
	return nil
}

// Placeholder copy for fleetdm.com's answers to starting and finishing a connection.
var googleConditionalAccessRelayMessages = map[conditional_access_google.RelayErrorCode]string{
	conditional_access_google.RelayErrorInvalidOrigin: "fleetdm.com didn't accept this Fleet server's URL. The server URL must use HTTPS " +
		"and a lowercase public hostname, not an IP address.",
	conditional_access_google.RelayErrorGoogleUnavailable: "fleetdm.com couldn't reach Google to check this server's proof. Try again.",
	conditional_access_google.RelayErrorAlreadyConnected: "This Google customer ID is already connected to another Fleet server. " +
		"If that server is gone, contact Fleet support.",
	conditional_access_google.RelayErrorProofRefused: "Google didn't accept this service account for the customer ID. Check the customer ID, " +
		"and check that the service account's domain-wide delegation includes " + conditional_access_google.DevicesReadOnlyScope + ".",
	conditional_access_google.RelayErrorProofInvalid:      "fleetdm.com couldn't use this server's proof. Check the server's clock and try again.",
	conditional_access_google.RelayErrorUnknownConnection: "The connection attempt expired. Try again.",
}

// googleConditionalAccessProofWithoutDelegationMessage is the admin's message when fleetdm.com refuses the proof of a bound service account without an admin email, which has no sub: fleetdm.com asks for one.
const googleConditionalAccessProofWithoutDelegationMessage = "fleetdm.com doesn't yet accept a proof from a service account without domain-wide delegation, so Google conditional access can't connect until it does. To connect with domain-wide delegation instead, add an admin email."

// googleConditionalAccessRelayAnswer is fleetdm.com's answer err with the message to show the admin instead of the one for its code. The answer, and so how the failure is recorded, is unchanged.
type googleConditionalAccessRelayAnswer struct {
	err     error
	message string
}

func (e *googleConditionalAccessRelayAnswer) Error() string { return e.err.Error() }

func (e *googleConditionalAccessRelayAnswer) Unwrap() error { return e.err }

// registerGoogleConditionalAccess registers with fleetdm.com unless existing is already
// registered, and saves the row. A connection an earlier attempt left unconfirmed is
// confirmed if fleetdm.com completed it, and dropped otherwise. Each new connection signs
// one proof with key, or as the service account of the outbound_identity profile the
// integration is bound to. Callers must have run the delegation check and left any
// previous customer, so existing is always for the customer of settings.
func (svc *Service) registerGoogleConditionalAccess(
	ctx context.Context, serverURL string, settings fleet.GoogleConditionalAccessIntegration, key []byte,
	existing *fleet.ConditionalAccessGoogleIntegration,
) error {
	if existing.Registered() {
		return svc.saveGoogleConditionalAccessRow(ctx, existing, fleet.ConditionalAccessGoogleStateConnected, nil)
	}
	relay := svc.googleConditionalAccess.Relay

	if pending := existing.UnconfirmedSecret(); pending != "" {
		state, err := svc.resolveGoogleConditionalAccessConnection(ctx, serverURL, settings.CustomerID, pending)
		if state == conditional_access_google.ConnectionConnected || err != nil {
			return err
		}
		if state == conditional_access_google.ConnectionPending {
			// This attempt replaces the secret, so its connection must not complete on
			// fleetdm.com afterwards.
			if err := svc.deleteGoogleConditionalAccessRegistration(ctx, serverURL, settings.CustomerID, pending); err != nil {
				return err
			}
		}
	}

	if err := svc.saveGoogleConditionalAccessRow(ctx, nil, fleet.ConditionalAccessGoogleStatePending, nil); err != nil {
		return err
	}
	conn, err := relay.StartConnection(ctx, serverURL, settings.CustomerID)
	if err != nil {
		return svc.failGoogleConditionalAccessConnection(ctx, "", err)
	}
	// The pending state marks the secret as not confirmed by fleetdm.com yet.
	row := &fleet.ConditionalAccessGoogleIntegration{
		ProxyServerSecret: conn.FleetServerSecret, State: fleet.ConditionalAccessGoogleStatePending,
	}
	if err := svc.ds.SaveGoogleConditionalAccessIntegration(ctx, row); err != nil {
		// Without its saved secret the connection could never be resolved or removed, so
		// drop it now. Best effort: an unfinished one expires on fleetdm.com by itself.
		dropErr := relay.Deregister(ctx, serverURL, settings.CustomerID, conn.FleetServerSecret)
		if dropErr != nil && !fleet.IsNotFound(dropErr) {
			svc.logger.WarnContext(ctx, "drop pending google conditional access connection on fleetdm.com", "err", dropErr)
		}
		return ctxerr.Wrap(ctx, err, "save google conditional access integration")
	}

	identity := svc.outboundIdentity(fleet.OutboundIdentityGoogleConditionalAccess)
	var proof string
	if identity != nil {
		proof, err = conditional_access_google.SignDevicesProofWithIdentity(ctx, identity, settings.AdminEmail, conn.Nonce)
	} else {
		proof, err = conditional_access_google.SignDevicesProof(key, settings.AdminEmail, conn.Nonce)
	}
	if err != nil {
		reason := "Couldn't sign the proof for fleetdm.com: " + err.Error()
		svc.recordGoogleConditionalAccessConnectionFailure(ctx, conn.FleetServerSecret,
			fleet.ConditionalAccessGoogleStateRegistrationFailed, reason)
		return ctxerr.Wrap(ctx, err, "sign proof for fleetdm.com")
	}
	if err := relay.FinishConnection(ctx, serverURL, settings.CustomerID, conn.FleetServerSecret, proof); err != nil {
		if identity != nil && settings.AdminEmail == "" && conditional_access_google.RelayErrorCodeOf(err) == conditional_access_google.RelayErrorProofInvalid {
			// The proof has no sub, which fleetdm.com refuses as invalid.
			err = &googleConditionalAccessRelayAnswer{err: err, message: googleConditionalAccessProofWithoutDelegationMessage}
		}
		return svc.failGoogleConditionalAccessConnection(ctx, conn.FleetServerSecret, err)
	}
	return svc.promoteGoogleConditionalAccess(ctx, serverURL, settings.CustomerID, conn.FleetServerSecret)
}

// resolveGoogleConditionalAccessConnection confirms the unconfirmed secret if fleetdm.com
// registered it, and returns what fleetdm.com has for it: connected, pending, or "" when
// it doesn't know the secret.
func (svc *Service) resolveGoogleConditionalAccessConnection(
	ctx context.Context, serverURL, customerID, pending string,
) (conditional_access_google.ConnectionState, error) {
	state, err := svc.googleConditionalAccess.Relay.ConnectionStatus(ctx, serverURL, pending)
	switch {
	case fleet.IsNotFound(err):
		return "", nil
	case err != nil:
		return "", ctxerr.Wrap(ctx, newFleetdmRelayError("Couldn't check the connection on fleetdm.com", err),
			"check connection on fleetdm.com")
	case state != conditional_access_google.ConnectionConnected:
		return state, nil
	}
	return state, svc.promoteGoogleConditionalAccess(ctx, serverURL, customerID, pending)
}

// settleUnansweredGoogleConditionalAccessConnection asks fleetdm.com whether the finish
// that got no answer completed, and reports whether it did. Otherwise the connection is
// recorded as failed, so later resends don't ask again; it's left as it is while
// fleetdm.com can't answer.
func (svc *Service) settleUnansweredGoogleConditionalAccessConnection(ctx context.Context, plan *googleConditionalAccessPlan) (bool, error) {
	state, err := svc.resolveGoogleConditionalAccessConnection(ctx, plan.serverURL, plan.settings.CustomerID, plan.unanswered)
	switch {
	case err != nil:
		return false, err
	case state == conditional_access_google.ConnectionConnected:
		return true, nil
	}
	// A connection still pending on fleetdm.com is left to expire there: it may be another
	// request's, between its start and its finish.
	if _, err := svc.ds.SetGoogleConditionalAccessIntegrationState(ctx, plan.unanswered,
		[]fleet.ConditionalAccessGoogleState{fleet.ConditionalAccessGoogleStatePending},
		fleet.ConditionalAccessGoogleStateRegistrationFailed, plan.existing.ErrorMessage); err != nil {
		return false, ctxerr.Wrap(ctx, err, "record unfinished google conditional access connection")
	}
	return false, nil
}

// promoteGoogleConditionalAccess marks the connection of secret as confirmed, unless
// another attempt replaced the secret since, which would leave this registration
// without it: it's dropped then.
func (svc *Service) promoteGoogleConditionalAccess(ctx context.Context, serverURL, customerID, secret string) error {
	promoted, err := svc.ds.SetGoogleConditionalAccessIntegrationState(ctx, secret,
		[]fleet.ConditionalAccessGoogleState{fleet.ConditionalAccessGoogleStatePending, fleet.ConditionalAccessGoogleStateRegistrationFailed},
		fleet.ConditionalAccessGoogleStateConnected, nil)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "confirm google conditional access secret")
	}
	if promoted {
		return nil
	}
	// A concurrent attempt may have confirmed this same secret, and its registration must
	// stay.
	row, err := svc.ds.GetGoogleConditionalAccessIntegration(ctxdb.RequirePrimary(ctx, true))
	if err == nil && row.Registered() && row.ProxyServerSecret == secret {
		return nil
	}
	if err := svc.googleConditionalAccess.Relay.Deregister(ctx, serverURL, customerID, secret); err != nil && !fleet.IsNotFound(err) {
		svc.logger.ErrorContext(ctx, "drop google conditional access registration that another attempt replaced", "err", err)
	}
	return ctxerr.Wrap(ctx, &fleet.ConflictError{
		Message: "Another attempt to connect Google conditional access changed the connection. Try again.",
	}, "confirm google conditional access secret")
}

// failGoogleConditionalAccessConnection records a failed start or finish for the admin and
// returns it. The row tells a resend of the same settings what to do: a secret in state
// pending is a finish fleetdm.com may have completed, since it didn't answer or its answer
// isn't a refusal, so the resend asks once. A secret in state registration_failed is a
// connection fleetdm.com refused, left for an admin. Without a secret, the resend starts
// a new connection.
func (svc *Service) failGoogleConditionalAccessConnection(ctx context.Context, unconfirmed string, err error) error {
	code := conditional_access_google.RelayErrorCodeOf(err)
	gwErr := newFleetdmRelayError("Couldn't register with fleetdm.com", err)
	if answer, ok := errors.AsType[*googleConditionalAccessRelayAnswer](err); ok {
		gwErr = fleet.NewBadGatewayError(answer.message, nil)
	} else if msg, ok := googleConditionalAccessRelayMessages[code]; ok {
		gwErr = fleet.NewBadGatewayError(msg, nil)
	}
	reason := gwErr.Error()
	failed := ctxerr.Wrap(ctx, gwErr, "connect with fleetdm.com")

	switch {
	case unconfirmed == "":
		// A start that failed leaves no secret to keep.
		row := &fleet.ConditionalAccessGoogleIntegration{
			State: fleet.ConditionalAccessGoogleStateRegistrationFailed, ErrorMessage: &reason,
		}
		if saveErr := svc.ds.SaveGoogleConditionalAccessIntegration(ctx, row); saveErr != nil {
			svc.logger.ErrorContext(ctx, "record google conditional access registration error", "err", saveErr)
		}
	case code == conditional_access_google.RelayErrorGoogleUnavailable:
		// fleetdm.com drops the connection without judging the proof when it can't reach
		// Google, so its secret goes too, in the update that checks the row still holds it.
		// A resend may have recorded the connection as failed while its finish was in flight.
		if _, dropErr := svc.ds.ClearGoogleConditionalAccessIntegrationSecret(ctx, unconfirmed,
			[]fleet.ConditionalAccessGoogleState{fleet.ConditionalAccessGoogleStatePending, fleet.ConditionalAccessGoogleStateRegistrationFailed},
			fleet.ConditionalAccessGoogleStateRegistrationFailed, &reason); dropErr != nil {
			svc.logger.ErrorContext(ctx, "record google conditional access registration error", "err", dropErr)
		}
	default:
		state := fleet.ConditionalAccessGoogleStatePending
		if conditional_access_google.RelayRefused(err) {
			state = fleet.ConditionalAccessGoogleStateRegistrationFailed
		}
		svc.recordGoogleConditionalAccessConnectionFailure(ctx, unconfirmed, state, reason)
	}
	return failed
}

// recordGoogleConditionalAccessConnectionFailure records why the connection of secret
// failed. A row that no longer holds that secret in state pending is left alone: another
// attempt replaced it while fleetdm.com was called.
func (svc *Service) recordGoogleConditionalAccessConnectionFailure(
	ctx context.Context, secret string, state fleet.ConditionalAccessGoogleState, reason string,
) {
	if _, err := svc.ds.SetGoogleConditionalAccessIntegrationState(ctx, secret,
		[]fleet.ConditionalAccessGoogleState{fleet.ConditionalAccessGoogleStatePending}, state, &reason); err != nil {
		svc.logger.ErrorContext(ctx, "record google conditional access registration error", "err", err)
	}
}

// leaveGoogleConditionalAccessCustomer drops what fleetdm.com holds for customerID's
// secret, so a failure changes nothing and keeps the secret for the retry. Google is left
// as it is, and the customer's device rows are left for the cron: deleting them here takes
// seconds on large fleets.
func (svc *Service) leaveGoogleConditionalAccessCustomer(ctx context.Context, serverURL, customerID, secret string) error {
	if secret == "" {
		return nil
	}
	if err := svc.deleteGoogleConditionalAccessRegistration(ctx, serverURL, customerID, secret); err != nil {
		return err
	}
	// The secret is no longer valid on fleetdm.com, so the row must not keep it.
	return svc.saveGoogleConditionalAccessRow(ctx, nil, fleet.ConditionalAccessGoogleStatePending, nil)
}

// deleteGoogleConditionalAccessRegistration has fleetdm.com delete the registration or
// the unfinished connection of secret. Fleet gives up a secret only after this succeeds,
// even one fleetdm.com refused: a registration left there without its secret keeps every
// server from connecting the customer.
func (svc *Service) deleteGoogleConditionalAccessRegistration(ctx context.Context, serverURL, customerID, secret string) error {
	if customerID == "" {
		// Can't happen while the config names the registration's customer.
		svc.logger.WarnContext(ctx, "google conditional access registration without a customer in the config, dropping it in Fleet only")
		return nil
	}
	if err := svc.googleConditionalAccess.Relay.Deregister(ctx, serverURL, customerID, secret); err != nil {
		if !fleet.IsNotFound(err) {
			return ctxerr.Wrap(ctx, newFleetdmRelayError("Couldn't delete the registration on fleetdm.com", err),
				"delete registration on fleetdm.com")
		}
		// A missing record on fleetdm.com must not block the removal in Fleet.
		svc.logger.WarnContext(ctx, "google conditional access registration not found on fleetdm.com, continuing")
	}
	return nil
}

// newFleetdmRelayError hides the relay's status behind a 502: a 401 from fleetdm.com
// would read as an expired Fleet session.
func newFleetdmRelayError(message string, err error) *fleet.GatewayError {
	return fleet.NewBadGatewayError(message, err)
}

func (svc *Service) saveGoogleConditionalAccessSettings(
	ctx context.Context, appConfig *fleet.AppConfig, settings fleet.GoogleConditionalAccessIntegration,
) error {
	if current := appConfig.Integrations.GoogleConditionalAccess; current != nil && *current == settings {
		return nil
	}
	appConfig.Integrations.GoogleConditionalAccess = &settings
	if err := svc.ds.SaveAppConfig(ctx, appConfig); err != nil {
		return ctxerr.Wrap(ctx, err, "save app config")
	}
	return nil
}

func (svc *Service) googleConditionalAccessIntegration(ctx context.Context) (*fleet.ConditionalAccessGoogleIntegration, error) {
	integration, err := svc.ds.GetGoogleConditionalAccessIntegration(ctx)
	if err != nil {
		if fleet.IsNotFound(err) {
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "load google conditional access integration")
	}
	return integration, nil
}

// googleConditionalAccessKeyStored checks hashes only, so reading the config doesn't
// decrypt the key.
func (svc *Service) googleConditionalAccessKeyStored(ctx context.Context) (bool, error) {
	hashes, err := svc.ds.GetAllMDMConfigAssetsHashes(ctx, []fleet.MDMAssetName{fleet.MDMAssetGoogleConditionalAccessServiceAccountKey})
	if err != nil {
		if fleet.IsNotFound(err) {
			return false, nil
		}
		return false, ctxerr.Wrap(ctx, err, "check google conditional access service account key")
	}
	_, ok := hashes[fleet.MDMAssetGoogleConditionalAccessServiceAccountKey]
	return ok, nil
}

func (svc *Service) googleConditionalAccessKey(ctx context.Context) ([]byte, error) {
	assets, err := svc.ds.GetAllMDMConfigAssetsByName(ctx,
		[]fleet.MDMAssetName{fleet.MDMAssetGoogleConditionalAccessServiceAccountKey}, nil)
	switch {
	case fleet.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, ctxerr.Wrap(ctx, err, "load google conditional access service account key")
	}
	return assets[fleet.MDMAssetGoogleConditionalAccessServiceAccountKey].Value, nil
}

func (svc *Service) storeGoogleConditionalAccessKey(ctx context.Context, key []byte) error {
	if err := svc.ds.ReplaceMDMConfigAssets(ctx, []fleet.MDMConfigAsset{{
		Name:  fleet.MDMAssetGoogleConditionalAccessServiceAccountKey,
		Value: key,
	}}, nil); err != nil {
		return ctxerr.Wrap(ctx, err, "store google conditional access service account key")
	}
	return nil
}

func (svc *Service) deleteGoogleConditionalAccessKey(ctx context.Context) error {
	if err := svc.ds.DeleteMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetGoogleConditionalAccessServiceAccountKey}); err != nil {
		return ctxerr.Wrap(ctx, err, "delete google conditional access service account key")
	}
	return nil
}

// sameGoogleServiceAccountKey compares the keys as JSON, so a GitOps run that resends the
// stored key with different formatting changes nothing.
func sameGoogleServiceAccountKey(a, b []byte) bool {
	var av, bv map[string]any
	if json.Unmarshal(a, &av) != nil || json.Unmarshal(b, &bv) != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(av, bv)
}
