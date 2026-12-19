package apple_mdm

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/reconcile"
	"github.com/fleetdm/fleet/v4/server/variables"
	"github.com/google/uuid"
)

// HoursToWaitForUserEnrollmentAfterDeviceEnrollment is how long the
// reconciler waits for a user-channel enrollment to materialise before
// failing user-scoped profile delivery on that host. Mirrors the
// constant the legacy service-package reconciler uses.
const HoursToWaitForUserEnrollmentAfterDeviceEnrollment = 2

// UserChannelMissingDetail is the detail stored on a user-scoped install that
// failed because the host has no user channel. ComputeDeclarationDeltas matches
// the stored text, so rewording it stops already failed rows from being retried.
const UserChannelMissingDetail = "This setting couldn't be enforced because the user channel doesn't exist for this host. Currently, Fleet creates the user channel for hosts that automatically enroll."

// EntityAppliesToHost is the SHARED top-level dispatcher for Apple MDM
// label-gated entities (profiles and declarations). It applies the Apple
// platform gate, then delegates the team + include/exclude label gates to
// the platform-neutral dispatcher in server/mdm/reconcile.
//
// entityOnHost reports whether the entity currently has an install-operation
// row on the host (any status); the shared dispatcher uses it to preserve the
// host's current state when a dynamic label's membership is still unknown.
//
// Both the batched profile and declaration reconcilers — and the per-host
// enrollment path — route through this function. The shared package is
// the single source of truth for "does this label-gated MDM entity apply
// to this host" so label / team semantics cannot drift across paths or
// platforms.
func EntityAppliesToHost(
	e fleet.AppleLabeledEntity,
	host *fleet.AppleHostReconcileInfo,
	hostLabels map[uint]struct{},
	entityOnHost bool,
) bool {
	if !IsEligiblePlatform(host.Platform) {
		return false
	}
	return reconcile.EntityAppliesToHost(e, host.EffectiveTeamID(), host.LabelUpdatedAt, hostLabels, entityOnHost)
}

// IsEligiblePlatform reports whether the host's platform is one of the
// Apple platforms this reconciler can manage.
func IsEligiblePlatform(platform string) bool {
	return fleet.IsApplePlatform(platform)
}

// profileChannelKey identifies where a profile is delivered on a host. The same
// identifier on the system and user channels are independent installs delivered to
// different enrollment IDs, so a removal on one channel must never be matched by an
// install on the other.
type profileChannelKey struct {
	hostUUID   string
	identifier string
	scope      fleet.PayloadScope
}

func channelKey(p *fleet.MDMAppleProfilePayload) profileChannelKey {
	return profileChannelKey{hostUUID: p.HostUUID, identifier: p.ProfileIdentifier, scope: p.Scope}
}

type hostCommandKey struct {
	hostUUID    string
	commandUUID string
}

// ComputeReconcileDeltas evaluates desired profile state for each host in
// the input set using the SHARED dispatcher, then diffs against current
// host_mdm_apple_profiles rows to produce install and remove sets.
func ComputeReconcileDeltas(
	hosts []*fleet.AppleHostReconcileInfo,
	hostLabels map[uint]map[uint]struct{},
	currentByHost map[string][]*fleet.MDMAppleProfilePayload,
	profilesByTeam map[uint][]*fleet.AppleProfileForReconcile,
	profilesWithBrokenLabels map[string]struct{},
	optInsByHost map[string]map[string]struct{},
) (toInstall, toRemove []*fleet.MDMAppleProfilePayload, optInChanges *fleet.MDMProfileOptInChanges) {
	optInChanges = &fleet.MDMProfileOptInChanges{
		Add:   make([]fleet.HostProfileUUID, 0),
		Purge: make([]fleet.HostProfileUUID, 0),
	}
	for _, host := range hosts {
		teamProfiles := profilesByTeam[host.EffectiveTeamID()]
		desired := make(map[string]*fleet.AppleProfileForReconcile, len(teamProfiles))

		labelsForHost := hostLabels[host.HostID]

		current := currentByHost[host.UUID]
		currentByProfile := make(map[string]*fleet.MDMAppleProfilePayload, len(current))
		for _, c := range current {
			currentByProfile[c.ProfileUUID] = c
		}

		installingChannels := make(map[profileChannelKey]struct{})

		optIns := optInsByHost[host.UUID]
		unknownMembershipOptIns := make(map[string]struct{})
		for _, p := range teamProfiles {
			c, present := currentByProfile[p.ProfileUUID]
			onHost := present && c.OperationType == fleet.MDMOperationTypeInstall // nolint:nilaway // the present check is what gates on existence therefore c can not be nil.

			adoptedFromOtherTeam := false
			if p.SelfService {
				// Self-service is macOS-only: never install or adopt it elsewhere. Any stray
				// opt-in is purged below since the profile is never desired.
				if !fleet.IsMacOSPlatform(host.Platform) {
					continue
				}
				if _, optedIn := optIns[p.ProfileUUID]; !optedIn {
					// the user did not manually opt-in to the profile, but it might be adopted from an installed profile from another team
					adoptedFromOtherTeam = adoptableFromAlreadyInstalled(current, p)
					if !adoptedFromOtherTeam {
						continue
					}
				}
			}

			if !EntityAppliesToHost(p, host, labelsForHost, onHost || adoptedFromOtherTeam) {
				// Opted in but held back only by unknown dynamic label membership: keep the opt-in.
				if p.SelfService {
					if _, optedIn := optIns[p.ProfileUUID]; optedIn && EntityAppliesToHost(p, host, labelsForHost, true) {
						unknownMembershipOptIns[p.ProfileUUID] = struct{}{}
					}
				}
				continue
			}
			desired[p.ProfileUUID] = p
			if adoptedFromOtherTeam {
				optInChanges.Add = append(optInChanges.Add, fleet.HostProfileUUID{HostUUID: host.UUID, ProfileUUID: p.ProfileUUID})
			}
		}

		// Purge any opt-in that is not in the desired set (might have lost it due to label scoping changes) and is not broken
		for profUUID := range optIns {
			if prof, ok := desired[profUUID]; ok {
				// check if the profile is no longer self-service, then purge
				if !prof.SelfService {
					optInChanges.Purge = append(optInChanges.Purge, fleet.HostProfileUUID{HostUUID: host.UUID, ProfileUUID: profUUID})
				}
				continue
			}
			if IsBrokenProfile(profUUID, profilesWithBrokenLabels) {
				continue
			}
			if _, unknown := unknownMembershipOptIns[profUUID]; unknown {
				continue
			}
			optInChanges.Purge = append(optInChanges.Purge, fleet.HostProfileUUID{HostUUID: host.UUID, ProfileUUID: profUUID})
		}

		for profUUID, p := range desired {
			c, present := currentByProfile[profUUID]
			needsInstall := false
			switch {
			case !present:
				needsInstall = true
			case !bytes.Equal(c.Checksum, p.Checksum):
				needsInstall = true
			case p.SecretsUpdatedAt != nil && (c.SecretsUpdatedAt == nil || c.SecretsUpdatedAt.Before(*p.SecretsUpdatedAt)):
				needsInstall = true
			case c.OperationType == "" || c.OperationType == fleet.MDMOperationTypeRemove:
				needsInstall = true
			case c.OperationType == fleet.MDMOperationTypeInstall && c.Status == nil:
				needsInstall = true
			}
			if !needsInstall {
				continue
			}

			// carry the current command UUID (if the profile already exists on the
			// host) so the reconciler can cancel the superseded command when it
			// enqueues the reinstall. A content edit puts the profile in toInstall
			// only (never toRemove), so this is the sole way the old command UUID
			// reaches ExecuteReconcileBatch.
			var prevCommandUUID string
			if present {
				prevCommandUUID = c.CommandUUID
			}

			installingChannels[profileChannelKey{hostUUID: host.UUID, identifier: p.ProfileIdentifier, scope: p.Scope}] = struct{}{}

			toInstall = append(toInstall, &fleet.MDMAppleProfilePayload{
				ProfileUUID:       p.ProfileUUID,
				ProfileIdentifier: p.ProfileIdentifier,
				ProfileName:       p.ProfileName,
				HostUUID:          host.UUID,
				HostPlatform:      host.Platform,
				Checksum:          p.Checksum,
				SecretsUpdatedAt:  p.SecretsUpdatedAt,
				Scope:             p.Scope,
				DeviceEnrolledAt:  host.DeviceEnrolledAt,
				CommandUUID:       prevCommandUUID,
			})
		}

		for profUUID, c := range currentByProfile {
			if _, stillDesired := desired[profUUID]; stillDesired {
				continue
			}
			// A removal already sent to the device is left alone so the reconciler
			// doesn't queue it a second time. The exception is when the same channel
			// is being installed again: deleting and re-adding a profile mints a new
			// profile UUID, so this row is never revisited on its own and its queued
			// RemoveProfile would strip the profile the admin just asked for. Carry it
			// through marked cancel-only.
			var cancelOnly bool
			if c.OperationType == fleet.MDMOperationTypeRemove && c.Status != nil {
				key := profileChannelKey{hostUUID: host.UUID, identifier: c.ProfileIdentifier, scope: c.Scope}
				if _, reinstalling := installingChannels[key]; !reinstalling {
					continue
				}
				cancelOnly = true
			}
			if IsBrokenProfile(profUUID, profilesWithBrokenLabels) {
				continue
			}

			toRemove = append(toRemove, &fleet.MDMAppleProfilePayload{
				ProfileUUID:        c.ProfileUUID,
				ProfileIdentifier:  c.ProfileIdentifier,
				ProfileName:        c.ProfileName,
				HostUUID:           host.UUID,
				HostPlatform:       host.Platform,
				Checksum:           c.Checksum,
				SecretsUpdatedAt:   c.SecretsUpdatedAt,
				Status:             c.Status,
				OperationType:      c.OperationType,
				Detail:             c.Detail,
				CommandUUID:        c.CommandUUID,
				IgnoreError:        c.IgnoreError,
				Scope:              c.Scope,
				DeviceEnrolledAt:   host.DeviceEnrolledAt,
				VariablesUpdatedAt: c.VariablesUpdatedAt,
				CancelOnly:         cancelOnly,
			})
		}
	}
	return toInstall, toRemove, optInChanges
}

// IsBrokenProfile returns true if any label assignment on the profile
// references a deleted label. Used to skip removal of broken profiles
// (matches legacy behavior).
func IsBrokenProfile(profileUUID string, profilesWithBrokenLabel map[string]struct{}) bool {
	_, broken := profilesWithBrokenLabel[profileUUID]
	return broken
}

// IsBrokenDeclaration is the DDM equivalent of IsBrokenProfile.
func IsBrokenDeclaration(declUUID string, declsWithBrokenLabel map[string]struct{}) bool {
	_, broken := declsWithBrokenLabel[declUUID]
	return broken
}

// scopeOrDefaultDDM normalizes an empty scope to System (device channel) so
// pre-scope rows and callers that leave scope unset behave as device-scoped.
func scopeOrDefaultDDM(s fleet.PayloadScope) fleet.PayloadScope {
	if s == "" {
		return fleet.PayloadScopeSystem
	}
	return s
}

// adoptableFromAlreadyInstalled reports whether the host carries an identical same-identifier
// profile under a different profile UUID (a team transfer), in which case the
// self-service profile is adopted instead of the old one being removed.
func adoptableFromAlreadyInstalled(current []*fleet.MDMAppleProfilePayload, p *fleet.AppleProfileForReconcile) bool {
	for _, r := range current {
		if r.ProfileUUID == p.ProfileUUID ||
			r.OperationType != fleet.MDMOperationTypeInstall ||
			r.Status == nil || *r.Status == fleet.MDMDeliveryFailed ||
			r.ProfileIdentifier != p.ProfileIdentifier ||
			r.Scope != p.Scope ||
			!bytes.Equal(r.Checksum, p.Checksum) {
			continue
		}
		return true
	}
	return false
}

// canTakeOverState reports whether install p can take over the state of pp, the same-identifier row
// it replaces on the host, instead of being sent again: pp is delivered or on its way, with
// identical content.
func canTakeOverState(p, pp *fleet.MDMAppleProfilePayload) bool {
	// Never preserve the state of a cancel-only removal: it would stamp this
	// install as "removing" and point it at the command we are about to delete.
	return !pp.CancelOnly && pp.Status != nil && *pp.Status != fleet.MDMDeliveryFailed && bytes.Equal(pp.Checksum, p.Checksum)
}

// profileUUIDBoundVariables reports whether the profile's Fleet variables render its own UUID into
// what the device installs: the SCEP proxy URL the device requests its certificate from, or the
// renewal ID in the certificate's subject.
func profileUUIDBoundVariables(fleetVars []string) (proxyURL, renewalID bool) {
	for _, v := range fleetVars {
		switch {
		case v == string(fleet.FleetVarNDESSCEPProxyURL),
			strings.HasPrefix(v, string(fleet.FleetVarCustomSCEPProxyURLPrefix)),
			strings.HasPrefix(v, string(fleet.FleetVarSmallstepSCEPProxyURLPrefix)):
			proxyURL = true
		case v == string(fleet.FleetVarSCEPRenewalID), v == string(fleet.FleetVarCertificateRenewalID):
			renewalID = true
		}
	}
	return proxyURL, renewalID
}

// adoptionsToReinstall returns the installs that must be sent again even though they could take
// over the state of the identical profile they replace. The device holds that profile as rendered
// for the old profile UUID, so a pending install would request its certificate from a proxy URL
// that no longer resolves, and a certificate Fleet hasn't recorded yet carries a renewal ID that
// can never be matched to the new profile, so it would never be renewed.
func adoptionsToReinstall(
	ctx context.Context,
	ds fleet.Datastore,
	profileIntersection *ProfileBimap,
	toInstall []*fleet.MDMAppleProfilePayload,
	prefetchedContents map[string]mobileconfig.Mobileconfig,
) (map[*fleet.MDMAppleProfilePayload]struct{}, error) {
	type adoption struct{ install, replaced *fleet.MDMAppleProfilePayload }
	var adoptions []adoption
	missingContents := make(map[string]struct{})
	for _, p := range toInstall {
		pp, ok := profileIntersection.GetMatchingProfileInCurrentState(p)
		if !ok || pp == nil || !canTakeOverState(p, pp) {
			continue
		}
		adoptions = append(adoptions, adoption{install: p, replaced: pp})
		if _, ok := prefetchedContents[p.ProfileUUID]; !ok {
			missingContents[p.ProfileUUID] = struct{}{}
		}
	}
	if len(adoptions) == 0 {
		return nil, nil
	}

	// prefetchedContents is passed on as the complete set of install contents, so the missing ones
	// go in a separate map.
	contents := prefetchedContents
	if len(missingContents) > 0 {
		fetched, err := ds.GetMDMAppleProfilesContents(ctx, slices.Collect(maps.Keys(missingContents)))
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "getting contents of profiles adopted from another fleet")
		}
		contents = make(map[string]mobileconfig.Mobileconfig, len(prefetchedContents)+len(fetched))
		maps.Copy(contents, prefetchedContents)
		maps.Copy(contents, fetched)
	}

	type boundVariables struct{ proxyURL, renewalID bool }
	boundByProfile := make(map[string]boundVariables)
	reinstalls := make(map[*fleet.MDMAppleProfilePayload]struct{})
	var needsCertificate []adoption
	for _, a := range adoptions {
		bound, ok := boundByProfile[a.install.ProfileUUID]
		if !ok {
			bound.proxyURL, bound.renewalID = profileUUIDBoundVariables(variables.Find(string(contents[a.install.ProfileUUID])))
			boundByProfile[a.install.ProfileUUID] = bound
		}
		switch {
		case !bound.proxyURL && !bound.renewalID:
		case a.replaced.Status != nil && *a.replaced.Status == fleet.MDMDeliveryPending:
			reinstalls[a.install] = struct{}{}
		case bound.renewalID:
			// Only a renewal ID lets ingestion match the certificate to its profile and record its
			// dates, so without one a reinstall would not help.
			needsCertificate = append(needsCertificate, a)
		}
	}
	if len(needsCertificate) == 0 {
		return reinstalls, nil
	}

	hostProfiles := make([]fleet.HostProfileUUID, 0, len(needsCertificate))
	for _, a := range needsCertificate {
		hostProfiles = append(hostProfiles, fleet.HostProfileUUID{HostUUID: a.replaced.HostUUID, ProfileUUID: a.replaced.ProfileUUID})
	}
	certs, err := ds.ListMDMManagedCertificatesForHostProfiles(ctx, hostProfiles)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing certificates of profiles adopted from another fleet")
	}
	// A profile can reference several CAs: it is recorded only when every one of its certificates
	// has dates.
	recorded := make(map[fleet.HostProfileUUID]bool, len(certs))
	for _, c := range certs {
		key := fleet.HostProfileUUID{HostUUID: c.HostUUID, ProfileUUID: c.ProfileUUID}
		if prev, seen := recorded[key]; !seen || prev {
			recorded[key] = c.NotValidAfter != nil
		}
	}
	for _, a := range needsCertificate {
		if !recorded[fleet.HostProfileUUID{HostUUID: a.replaced.HostUUID, ProfileUUID: a.replaced.ProfileUUID}] {
			reinstalls[a.install] = struct{}{}
		}
	}
	return reinstalls, nil
}

// ComputeDeclarationDeltas is the DDM equivalent of ComputeReconcileDeltas.
// Uses the SAME shared dispatcher (EntityAppliesToHost) so profile and
// declaration label semantics cannot drift.
//
// Returns the host declaration rows to write plus the hosts whose declaration
// set changed, partitioned by channel. A DDM DeclarativeManagement command only
// needs to reach the channel(s) that actually changed, so device-scoped and
// user-scoped changes are tracked separately: a host that only changed on one
// channel is poked on that channel alone. A scope flip (a declaration whose
// PayloadScope changed) counts as a change on BOTH channels — the new channel
// installs it and the old channel drops it because its scoped declaration set
// no longer includes it.
func ComputeDeclarationDeltas(
	hosts []*fleet.AppleHostReconcileInfo,
	hostLabels map[uint]map[uint]struct{},
	currentByHost map[string][]*fleet.MDMAppleHostDeclaration,
	declsByTeam map[uint][]*fleet.AppleDeclarationForReconcile,
	declsWithBrokenLabel map[string]struct{},
) (changedDeviceHostUUIDs, changedUserHostUUIDs []string, declRowsToWrite []*fleet.MDMAppleHostDeclaration) {
	pendingStatus := fleet.MDMDeliveryPending
	deviceChanged := make(map[string]struct{})
	userChanged := make(map[string]struct{})

	markChanged := func(hostUUID string, scope fleet.PayloadScope) {
		if scopeOrDefaultDDM(scope) == fleet.PayloadScopeUser {
			userChanged[hostUUID] = struct{}{}
		} else {
			deviceChanged[hostUUID] = struct{}{}
		}
	}

	for _, host := range hosts {
		teamDecls := declsByTeam[host.EffectiveTeamID()]
		desired := make(map[string]*fleet.AppleDeclarationForReconcile, len(teamDecls))

		labelsForHost := hostLabels[host.HostID]

		current := currentByHost[host.UUID]
		currentByDecl := make(map[string]*fleet.MDMAppleHostDeclaration, len(current))
		for _, c := range current {
			currentByDecl[c.DeclarationUUID] = c
		}

		for _, d := range teamDecls {
			onHost := false
			if c, ok := currentByDecl[d.DeclarationUUID]; ok {
				onHost = c.OperationType == fleet.MDMOperationTypeInstall
			}
			if !EntityAppliesToHost(d, host, labelsForHost, onHost) {
				continue
			}
			desired[d.DeclarationUUID] = d
		}

		for declUUID, d := range desired {
			c, present := currentByDecl[declUUID]
			desiredScope := scopeOrDefaultDDM(d.Scope)
			needsInstall := false
			switch {
			case !present:
				needsInstall = true
			case scopeOrDefaultDDM(c.Scope) != desiredScope:
				// scope flip: re-deliver on the new channel; handled below by also
				// marking the previous channel changed so it drops the declaration.
				needsInstall = true
			case !bytes.Equal([]byte(c.Token), d.Token):
				needsInstall = true
			case d.SecretsUpdatedAt != nil && (c.SecretsUpdatedAt == nil || c.SecretsUpdatedAt.Before(*d.SecretsUpdatedAt)):
				needsInstall = true
			case d.AssetsUpdatedAt != nil && (c.AssetsUpdatedAt == nil || c.AssetsUpdatedAt.Before(*d.AssetsUpdatedAt)):
				// A referenced asset was edited (its uploaded_at moved forward)
				// since we last delivered this declaration to the host. Re-deliver
				// so the per-host effective token changes and the host re-fetches,
				// even though the declaration's own content/token is unchanged.
				needsInstall = true
			case d.ActivationUpdatedAt != nil && (c.ActivationUpdatedAt == nil || c.ActivationUpdatedAt.Before(*d.ActivationUpdatedAt)):
				// Same, for an edited custom activation. Editing only its predicate
				// leaves the declaration's own content untouched.
				needsInstall = true
			case d.ActivationUpdatedAt == nil && c.ActivationUpdatedAt != nil:
				// The custom activation was removed. Unlike an asset reference, it
				// lives in its own table, so the declaration's token is unchanged and
				// nothing else here would notice; without this the host keeps the old
				// activation and its predicate forever.
				needsInstall = true
			case c.OperationType == "" || c.OperationType == fleet.MDMOperationTypeRemove:
				needsInstall = true
			case c.OperationType == fleet.MDMOperationTypeInstall && c.Status == nil:
				needsInstall = true
			case host.HasUserChannel && c.Status != nil && *c.Status == fleet.MDMDeliveryFailed && c.Detail == UserChannelMissingDetail:
				// The user channel enrolled after the declaration failed for lack
				// of one. Any other failure stays failed.
				needsInstall = true
			}
			if !needsInstall {
				continue
			}

			row := &fleet.MDMAppleHostDeclaration{
				HostUUID:         host.UUID,
				DeclarationUUID:  d.DeclarationUUID,
				Name:             d.DeclarationName,
				Identifier:       d.DeclarationIdentifier,
				Status:           &pendingStatus,
				OperationType:    fleet.MDMOperationTypeInstall,
				Token:            string(d.Token),
				SecretsUpdatedAt: d.SecretsUpdatedAt,
				Scope:            desiredScope,
			}

			if d.HasFleetVariables {
				now := time.Now().UTC()
				row.VariablesUpdatedAt = &now
			}
			// Stamp the referenced assets' latest uploaded_at so the per-host
			// effective token folds it in (see fleet.EffectiveDDMToken) and stays
			// idempotent: on the next reconcile c.AssetsUpdatedAt equals this value
			// and no needless re-delivery is triggered.
			if d.AssetsUpdatedAt != nil {
				row.AssetsUpdatedAt = d.AssetsUpdatedAt
			}
			if d.ActivationUpdatedAt != nil {
				row.ActivationUpdatedAt = d.ActivationUpdatedAt
			}
			declRowsToWrite = append(declRowsToWrite, row)
			markChanged(host.UUID, desiredScope)
			if present {
				if prev := scopeOrDefaultDDM(c.Scope); prev != desiredScope {
					markChanged(host.UUID, prev)
				}
			}
		}

		for declUUID, c := range currentByDecl {
			if _, stillDesired := desired[declUUID]; stillDesired {
				continue
			}
			if c.OperationType == fleet.MDMOperationTypeRemove && c.Status != nil {
				continue
			}
			if IsBrokenDeclaration(declUUID, declsWithBrokenLabel) {
				continue
			}

			removeScope := scopeOrDefaultDDM(c.Scope)
			declRowsToWrite = append(declRowsToWrite, &fleet.MDMAppleHostDeclaration{
				HostUUID:         host.UUID,
				DeclarationUUID:  c.DeclarationUUID,
				Name:             c.Name,
				Identifier:       c.Identifier,
				Status:           &pendingStatus,
				OperationType:    fleet.MDMOperationTypeRemove,
				Token:            c.Token,
				SecretsUpdatedAt: c.SecretsUpdatedAt,
				Scope:            removeScope,
			})
			markChanged(host.UUID, removeScope)
		}
	}

	changedDeviceHostUUIDs = make([]string, 0, len(deviceChanged))
	for u := range deviceChanged {
		changedDeviceHostUUIDs = append(changedDeviceHostUUIDs, u)
	}
	changedUserHostUUIDs = make([]string, 0, len(userChanged))
	for u := range userChanged {
		changedUserHostUUIDs = append(changedUserHostUUIDs, u)
	}
	return changedDeviceHostUUIDs, changedUserHostUUIDs, declRowsToWrite
}

// ExecuteReconcileBatch runs the post-listing reconcile pipeline against
// the in-memory toInstall / toRemove sets produced by ComputeReconcileDeltas.
//
// Returns the list of successfully enqueued command UUIDs. Callers that
// don't care (the cron) can discard them. The per-host enrollment path
// uses them so the worker can wait on the commands it queued.
//
// Pass redisKeyValue == nil to skip the "host being set up" Redis check —
// the per-host enrollment path passes nil since by construction the host
// IS being set up and we explicitly want to install the profiles right now.
//
// caInstallBudget is the number of CA-variable profile installs still allowed; it is
// decremented as they are scheduled, and nil disables CA throttling entirely. It is a pointer
// rather than a plain limit because the batched cron drains several windows per tick and must
// share one budget across all of them — a per-call limit would multiply the issuance rate
// against the customer's CA by the number of windows drained.
func ExecuteReconcileBatch(
	ctx context.Context,
	ds fleet.Datastore,
	commander *MDMAppleCommander,
	redisKeyValue fleet.AdvancedKeyValueStore,
	logger *slog.Logger,
	appConfig *fleet.AppConfig,
	caInstallBudget *int,
	toInstall, toRemove []*fleet.MDMAppleProfilePayload,
) ([]string, error) {
	userEnrollmentMap := make(map[string]string)
	userEnrollmentsToHostUUIDsMap := make(map[string]string)

	getHostUserEnrollmentID := func(hostUUID string) (string, error) {
		userEnrollmentID, ok := userEnrollmentMap[hostUUID]
		if !ok {
			userNanoEnrollment, err := ds.GetNanoMDMUserEnrollment(ctx, hostUUID)
			if err != nil {
				return "", ctxerr.Wrap(ctx, err, "getting user enrollment for host")
			}
			if userNanoEnrollment != nil {
				userEnrollmentID = userNanoEnrollment.ID
			}
			userEnrollmentMap[hostUUID] = userEnrollmentID
			if userEnrollmentID != "" {
				userEnrollmentsToHostUUIDsMap[userEnrollmentID] = hostUUID
			}
		}
		return userEnrollmentID, nil
	}

	isAwaitingUserEnrollment := func(prof *fleet.MDMAppleProfilePayload) (bool, error) {
		if prof.Scope != fleet.PayloadScopeUser {
			return false, nil
		}
		userEnrollmentID, err := getHostUserEnrollmentID(prof.HostUUID)
		if userEnrollmentID != "" || err != nil {
			return false, err
		}
		if prof.DeviceEnrolledAt != nil && time.Since(*prof.DeviceEnrolledAt) < HoursToWaitForUserEnrollmentAfterDeviceEnrollment*time.Hour {
			return true, nil
		}
		return false, nil
	}

	hostProfiles := make([]*fleet.MDMAppleBulkUpsertHostProfilePayload, 0, len(toInstall)+len(toRemove))

	profileIntersection := NewProfileBimap()
	profileIntersection.IntersectByIdentifierAndHostUUID(toInstall, toRemove)

	hostProfilesToCleanup := []*fleet.MDMAppleProfilePayload{}
	installsToCancel := []*fleet.MDMAppleProfilePayload{}
	hostProfilesToInstallMap := make(map[fleet.HostProfileUUID]*fleet.MDMAppleBulkUpsertHostProfilePayload, len(toInstall))

	var caProfileUUIDs map[string]struct{}
	var prefetchedContents map[string]mobileconfig.Mobileconfig
	if caInstallBudget != nil {
		uniqueUUIDs := make(map[string]struct{}, len(toInstall))
		for _, p := range toInstall {
			uniqueUUIDs[p.ProfileUUID] = struct{}{}
		}
		uuids := make([]string, 0, len(uniqueUUIDs))
		for u := range uniqueUUIDs {
			uuids = append(uuids, u)
		}
		var err error
		prefetchedContents, err = ds.GetMDMAppleProfilesContents(ctx, uuids)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "getting profile contents for CA classification")
		}
		caProfileUUIDs = make(map[string]struct{}, len(prefetchedContents))
		for pUUID, content := range prefetchedContents {
			fleetVars := variables.Find(string(content))
			if fleet.HasCAVariables(fleetVars) {
				caProfileUUIDs[pUUID] = struct{}{}
			}
		}
	}

	// Captured for the throttle log below: the budget left when this batch started, which for a
	// drained tick is what remained after earlier windows, not the configured limit.
	var caBudgetAtEntry int
	if caInstallBudget != nil {
		caBudgetAtEntry = *caInstallBudget
	}
	throttledHostsByProfile := make(map[string][]string)
	installTargets, removeTargets := make(map[string]*fleet.CmdTarget), make(map[string]*fleet.CmdTarget)
	supersededCmdToEnrollmentIDs := make(map[string][]string)
	// Commands an install took over from the same-identifier profile it
	// replaces. The replaced row is cleaned up below, but its command must stay
	// queued: the install row now tracks it.
	adoptedCmds := make(map[hostCommandKey]struct{})
	reinstalls, err := adoptionsToReinstall(ctx, ds, profileIntersection, toInstall, prefetchedContents)
	if err != nil {
		return nil, err
	}

	for _, p := range toInstall {
		if pp, ok := profileIntersection.GetMatchingProfileInCurrentState(p); ok && pp != nil && canTakeOverState(p, pp) {
			if _, reinstall := reinstalls[p]; !reinstall {
				hp := &fleet.MDMAppleBulkUpsertHostProfilePayload{
					ProfileUUID:        p.ProfileUUID,
					HostUUID:           p.HostUUID,
					ProfileIdentifier:  p.ProfileIdentifier,
					ProfileName:        p.ProfileName,
					Checksum:           p.Checksum,
					SecretsUpdatedAt:   p.SecretsUpdatedAt,
					OperationType:      pp.OperationType,
					Status:             pp.Status,
					CommandUUID:        pp.CommandUUID,
					Detail:             pp.Detail,
					Scope:              pp.Scope,
					VariablesUpdatedAt: pp.VariablesUpdatedAt,
				}
				hostProfiles = append(hostProfiles, hp)
				hostProfilesToInstallMap[fleet.HostProfileUUID{HostUUID: p.HostUUID, ProfileUUID: p.ProfileUUID}] = hp
				pp.AdoptedByProfileUUID = p.ProfileUUID
				if pp.CommandUUID != "" {
					adoptedCmds[hostCommandKey{hostUUID: p.HostUUID, commandUUID: pp.CommandUUID}] = struct{}{}
				}
				continue
			}
		}

		wait, err := isAwaitingUserEnrollment(p)
		if err != nil {
			return nil, err
		}
		if wait {
			hp := &fleet.MDMAppleBulkUpsertHostProfilePayload{
				ProfileUUID:       p.ProfileUUID,
				HostUUID:          p.HostUUID,
				ProfileIdentifier: p.ProfileIdentifier,
				ProfileName:       p.ProfileName,
				Checksum:          p.Checksum,
				SecretsUpdatedAt:  p.SecretsUpdatedAt,
				OperationType:     fleet.MDMOperationTypeInstall,
				Status:            nil,
				Scope:             p.Scope,
			}
			hostProfiles = append(hostProfiles, hp)
			hostProfilesToInstallMap[fleet.HostProfileUUID{HostUUID: p.HostUUID, ProfileUUID: p.ProfileUUID}] = hp
			continue
		}

		recentlyEnrolled := p.DeviceEnrolledAt != nil && time.Since(*p.DeviceEnrolledAt) < 1*time.Hour
		_, isCA := caProfileUUIDs[p.ProfileUUID]
		isThrottledCA := caInstallBudget != nil && isCA && !recentlyEnrolled
		if isThrottledCA && *caInstallBudget <= 0 {
			throttledHostsByProfile[p.ProfileUUID] = append(throttledHostsByProfile[p.ProfileUUID], p.HostUUID)
			continue
		}

		target := installTargets[p.ProfileUUID]
		if target == nil {
			target = &fleet.CmdTarget{
				CmdUUID:           uuid.New().String(),
				ProfileIdentifier: p.ProfileIdentifier,
				ProfileName:       p.ProfileName,
			}
			installTargets[p.ProfileUUID] = target
		}

		var enrollmentID string
		if p.Scope == fleet.PayloadScopeUser {
			enrollmentID, err = getHostUserEnrollmentID(p.HostUUID)
			if err != nil {
				return nil, err
			}
			if enrollmentID == "" {
				var errorDetail string
				if fleet.IsAppleMDMOnlyPlatform(p.HostPlatform) {
					errorDetail = "This setting couldn't be enforced because the user channel isn't available on iOS, iPadOS, and tvOS hosts."
				} else {
					errorDetail = UserChannelMissingDetail
					logger.WarnContext(ctx, "host does not have a user enrollment, failing profile installation",
						"host_uuid", p.HostUUID, "profile_uuid", p.ProfileUUID, "profile_identifier", p.ProfileIdentifier)
				}

				hp := &fleet.MDMAppleBulkUpsertHostProfilePayload{
					ProfileUUID:       p.ProfileUUID,
					HostUUID:          p.HostUUID,
					OperationType:     fleet.MDMOperationTypeInstall,
					Status:            &fleet.MDMDeliveryFailed,
					Detail:            errorDetail,
					CommandUUID:       "",
					ProfileIdentifier: p.ProfileIdentifier,
					ProfileName:       p.ProfileName,
					Checksum:          p.Checksum,
					SecretsUpdatedAt:  p.SecretsUpdatedAt,
					Scope:             p.Scope,
				}
				hostProfiles = append(hostProfiles, hp)
				continue
			}
		} else {
			enrollmentID = p.HostUUID
		}
		target.EnrollmentIDs = append(target.EnrollmentIDs, enrollmentID)

		// cancel any previously-queued command this install supersedes (the old
		// command UUID is carried on the payload by ComputeReconcileDeltas)
		if p.CommandUUID != "" && p.CommandUUID != target.CmdUUID {
			supersededCmdToEnrollmentIDs[p.CommandUUID] = append(supersededCmdToEnrollmentIDs[p.CommandUUID], enrollmentID)
		}

		if isThrottledCA {
			*caInstallBudget--
		}

		hp := &fleet.MDMAppleBulkUpsertHostProfilePayload{
			ProfileUUID:       p.ProfileUUID,
			HostUUID:          p.HostUUID,
			OperationType:     fleet.MDMOperationTypeInstall,
			Status:            &fleet.MDMDeliveryPending,
			CommandUUID:       target.CmdUUID,
			ProfileIdentifier: p.ProfileIdentifier,
			ProfileName:       p.ProfileName,
			Checksum:          p.Checksum,
			SecretsUpdatedAt:  p.SecretsUpdatedAt,
			Scope:             p.Scope,
		}
		hostProfiles = append(hostProfiles, hp)
		hostProfilesToInstallMap[fleet.HostProfileUUID{HostUUID: p.HostUUID, ProfileUUID: p.ProfileUUID}] = hp
	}

	const throttleLogBatchSize = 1000
	for profileUUID, hostUUIDs := range throttledHostsByProfile {
		for i := 0; i < len(hostUUIDs); i += throttleLogBatchSize {
			end := min(i+throttleLogBatchSize, len(hostUUIDs))
			logger.InfoContext(
				ctx, "throttled CA certificate profile installation",
				"profile.uuid", profileUUID,
				"mdm.target.host.uuids", hostUUIDs[i:end],
				"mdm.certificate.profiles.limit", caBudgetAtEntry,
				"batch", fmt.Sprintf("%d-%d/%d", i+1, end, len(hostUUIDs)),
			)
		}
	}

	// built from toInstall as it arrives here, i.e. after the callers' platform and
	// scope filters have already dropped whatever they drop
	installingChannels := make(map[profileChannelKey]struct{}, len(toInstall))
	for _, p := range toInstall {
		installingChannels[channelKey(p)] = struct{}{}
	}

	for _, p := range toRemove {
		if p.CancelOnly {
			// These rows exist only to retract a queued RemoveProfile, so honour that
			// only while the install justifying it is still in this batch: the filters
			// above can drop an install after the deltas were computed. Without it,
			// leave the row untouched rather than queueing a removal for a profile the
			// host is meant to keep.
			if _, ok := installingChannels[channelKey(p)]; ok {
				hostProfilesToCleanup = append(hostProfilesToCleanup, p)
			}
			continue
		}
		if _, ok := profileIntersection.GetMatchingProfileInDesiredState(p); ok {
			hostProfilesToCleanup = append(hostProfilesToCleanup, p)
			continue
		}

		// Rows that go from install to remove keep their row (the upsert below
		// converts it in place) so the install-time has_acme_payload survives the
		// profile deletion; only their queued install command is cancelled. The
		// profile may be on the host, so the remove tolerates "profile not found".
		if p.FailedInstallOnHost() {
			if p.FailedVerificationOnHost() {
				installsToCancel = append(installsToCancel, p)
			}
			p.IgnoreError = true
		}
		if p.PendingInstallOnHost() {
			installsToCancel = append(installsToCancel, p)
			p.IgnoreError = true
		}
		if p.Status == nil && p.OperationType == fleet.MDMOperationTypeInstall {
			// a resend resets the row to NULL while the profile may still be on the
			// host, so always send the remove and tolerate "profile not found"
			p.IgnoreError = true
		}

		target := removeTargets[p.ProfileUUID]
		if target == nil {
			target = &fleet.CmdTarget{
				CmdUUID:           uuid.New().String(),
				ProfileIdentifier: p.ProfileIdentifier,
				ProfileName:       p.ProfileName,
			}
			removeTargets[p.ProfileUUID] = target
		}

		if p.Scope == fleet.PayloadScopeUser {
			userEnrollmentID, err := getHostUserEnrollmentID(p.HostUUID)
			if err != nil {
				return nil, err
			}
			if userEnrollmentID == "" {
				logger.WarnContext(ctx, "host does not have a user enrollment, cannot remove user scoped profile",
					"host_uuid", p.HostUUID, "profile_uuid", p.ProfileUUID, "profile_identifier", p.ProfileIdentifier)
				hostProfilesToCleanup = append(hostProfilesToCleanup, p)
				continue
			}
			target.EnrollmentIDs = append(target.EnrollmentIDs, userEnrollmentID)
		} else {
			target.EnrollmentIDs = append(target.EnrollmentIDs, p.HostUUID)
		}

		hostProfiles = append(hostProfiles, &fleet.MDMAppleBulkUpsertHostProfilePayload{
			ProfileUUID:       p.ProfileUUID,
			HostUUID:          p.HostUUID,
			OperationType:     fleet.MDMOperationTypeRemove,
			Status:            &fleet.MDMDeliveryPending,
			CommandUUID:       target.CmdUUID,
			ProfileIdentifier: p.ProfileIdentifier,
			ProfileName:       p.ProfileName,
			Checksum:          p.Checksum,
			SecretsUpdatedAt:  p.SecretsUpdatedAt,
			IgnoreError:       p.IgnoreError,
			Scope:             p.Scope,
		})
	}

	const isBeingSetupBatchSize = 1000
	for i := 0; redisKeyValue != nil && i < len(hostProfiles); i += isBeingSetupBatchSize {
		end := min(i+isBeingSetupBatchSize, len(hostProfiles))
		batch := hostProfiles[i:end]
		keyedHostUUIDs := make([]string, len(batch))
		hostUUIDToHostProfiles := make(map[string][]*fleet.MDMAppleBulkUpsertHostProfilePayload, len(batch))
		for j, hp := range batch {
			keyedHostUUIDs[j] = fleet.MDMProfileProcessingKeyPrefix + ":" + hp.HostUUID
			hostUUIDToHostProfiles[hp.HostUUID] = append(hostUUIDToHostProfiles[hp.HostUUID], hp)
		}

		setupHostUUIDs, err := redisKeyValue.MGet(ctx, keyedHostUUIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "filtering hosts being set up")
		}
		for keyedHostUUID, exists := range setupHostUUIDs {
			if exists != nil {
				hostUUID := strings.TrimPrefix(keyedHostUUID, fleet.MDMProfileProcessingKeyPrefix+":")
				logger.DebugContext(ctx, "skipping profile reconciliation for host being set up", "host_uuid", hostUUID)
				hps, ok := hostUUIDToHostProfiles[hostUUID]
				if !ok {
					logger.DebugContext(ctx, "expected host uuid to be present but was not, do not skip profile reconciliation", "host_uuid", hostUUID)
					continue
				}
				for _, hp := range hps {
					// The row no longer tracks the command, so let the cleanup cancel it.
					delete(adoptedCmds, hostCommandKey{hostUUID: hp.HostUUID, commandUUID: hp.CommandUUID})
					hp.Status = nil
					hp.CommandUUID = ""
					hostProfilesToInstallMap[fleet.HostProfileUUID{HostUUID: hp.HostUUID, ProfileUUID: hp.ProfileUUID}] = hp

					// Also remove this host from installTargets to prevent sending MDM commands for this host.
					// Note: user-scoped profiles use user enrollment IDs (not host UUIDs) in EnrollmentIDs, so
					// the removal below is a no-op for those profiles, which is acceptable, since they are not enqueued via the worker.
					if hp.OperationType == fleet.MDMOperationTypeInstall {
						if target, ok := installTargets[hp.ProfileUUID]; ok {
							var newEnrollmentIDs []string
							for _, id := range target.EnrollmentIDs {
								if id != hp.HostUUID {
									newEnrollmentIDs = append(newEnrollmentIDs, id)
								}
							}
							if len(newEnrollmentIDs) == 0 {
								delete(installTargets, hp.ProfileUUID)
							} else {
								target.EnrollmentIDs = newEnrollmentIDs
							}
						}
					}
				}
			}
		}
	}

	commandUUIDToHostIDsCleanupMap := make(map[string][]string)
	for _, hp := range slices.Concat(hostProfilesToCleanup, installsToCancel) {
		if _, adopted := adoptedCmds[hostCommandKey{hostUUID: hp.HostUUID, commandUUID: hp.CommandUUID}]; adopted {
			continue
		}
		if hp.CommandUUID != "" {
			if hp.Scope == fleet.PayloadScopeUser {
				// use the correct enrollment ID for user-scoped profiles.
				userEnrollmentID, err := getHostUserEnrollmentID(hp.HostUUID)
				if err != nil {
					return nil, err
				}
				if userEnrollmentID == "" {
					continue
				}
				commandUUIDToHostIDsCleanupMap[hp.CommandUUID] = append(commandUUIDToHostIDsCleanupMap[hp.CommandUUID], userEnrollmentID)
				continue
			}

			commandUUIDToHostIDsCleanupMap[hp.CommandUUID] = append(commandUUIDToHostIDsCleanupMap[hp.CommandUUID], hp.HostUUID)
		}
	}
	if len(commandUUIDToHostIDsCleanupMap) > 0 {
		if err := commander.BulkDeleteHostUserCommandsWithoutResults(ctx, commandUUIDToHostIDsCleanupMap); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "deleting nano commands without results")
		}
	}
	if len(supersededCmdToEnrollmentIDs) > 0 {
		if err := commander.BulkDeleteHostUserCommandsWithoutResults(ctx, supersededCmdToEnrollmentIDs); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "deleting superseded install commands")
		}
	}
	if err := ds.BulkDeleteMDMAppleHostsConfigProfiles(ctx, hostProfilesToCleanup); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "deleting profiles that didn't change")
	}

	// Defense in depth: the batch host query dedupes hosts by UUID at the
	// source, but any caller could still hand us a target whose EnrollmentIDs
	// contain the same ID twice (e.g. duplicate host rows sharing a UUID).
	// That would make the per-command INSERT into nano_enrollment_queue collide
	// on its (id, command_uuid) primary key and fail the whole enqueue, so
	// collapse duplicates before we build commands.
	var duplicateEnrollmentIDs int
	for _, target := range installTargets {
		var removed int
		target.EnrollmentIDs, removed = dedupeEnrollmentIDs(target.EnrollmentIDs)
		duplicateEnrollmentIDs += removed
	}
	for _, target := range removeTargets {
		var removed int
		target.EnrollmentIDs, removed = dedupeEnrollmentIDs(target.EnrollmentIDs)
		duplicateEnrollmentIDs += removed
	}
	if duplicateEnrollmentIDs > 0 {
		logger.WarnContext(ctx, "batched reconcile: removed duplicate enrollment IDs from command targets; likely duplicate host rows sharing a UUID",
			"removed", duplicateEnrollmentIDs)
	}

	logger.DebugContext(ctx, "batched reconcile: before bulk upsert",
		"host_profiles", len(hostProfiles),
		"install_targets", len(installTargets),
		"remove_targets", len(removeTargets),
		"cleanup", len(hostProfilesToCleanup))

	if err := ds.BulkUpsertMDMAppleHostProfiles(ctx, hostProfiles); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "updating host profiles")
	}

	enqueueResult, err := ProcessAndEnqueueProfiles(
		ctx,
		ds,
		logger,
		appConfig,
		commander,
		installTargets,
		removeTargets,
		hostProfilesToInstallMap,
		userEnrollmentsToHostUUIDsMap,
		prefetchedContents,
	)
	if err != nil {
		logger.ErrorContext(ctx, "batched reconcile: ProcessAndEnqueueProfiles returned error", "err", err)
		for _, hp := range hostProfiles {
			// An adopted command was queued before this batch and is still queued, so
			// the row keeps tracking it; resetting it would queue a duplicate install.
			if _, adopted := adoptedCmds[hostCommandKey{hostUUID: hp.HostUUID, commandUUID: hp.CommandUUID}]; adopted {
				continue
			}
			if hp.Status != nil && *hp.Status == fleet.MDMDeliveryPending {
				hp.Status = nil
				hp.CommandUUID = ""
			}
		}
		if err := ds.BulkUpsertMDMAppleHostProfiles(ctx, hostProfiles); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "reverting host profiles after failed enqueue")
		}
		return nil, ctxerr.Wrap(ctx, err, "processing and enqueuing profiles")
	}

	if enqueueResult != nil {
		logger.InfoContext(ctx, "batched reconcile: enqueue complete",
			"succeeded_cmds", len(enqueueResult.SucceededCmdUUIDs),
			"failed_cmds", len(enqueueResult.FailedCmdUUIDs))
		for cmdUUID, ferr := range enqueueResult.FailedCmdUUIDs {
			logger.WarnContext(ctx, "batched reconcile: failed command UUID",
				"cmd_uuid", cmdUUID, "err", ferr)
		}
	}

	hostProfsByCmdUUID := make(map[string][]*fleet.MDMAppleBulkUpsertHostProfilePayload, len(hostProfiles))
	for _, hp := range hostProfiles {
		if hp.CommandUUID != "" {
			hostProfsByCmdUUID[hp.CommandUUID] = append(hostProfsByCmdUUID[hp.CommandUUID], hp)
		}
	}

	var failed []*fleet.MDMAppleBulkUpsertHostProfilePayload
	for cmdUUID := range enqueueResult.FailedCmdUUIDs {
		for _, hp := range hostProfsByCmdUUID[cmdUUID] {
			hp.CommandUUID = ""
			hp.Status = nil
			failed = append(failed, hp)
		}
	}

	if err := ds.BulkUpsertMDMAppleHostProfiles(ctx, failed); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "reverting status of failed profiles")
	}

	return enqueueResult.SucceededCmdUUIDs, nil
}

// dedupeEnrollmentIDs removes duplicate enrollment IDs, preserving first-seen
// order, and reports how many it dropped. Duplicates would collide on the
// nano_enrollment_queue (id, command_uuid) primary key when the command is
// enqueued.
func dedupeEnrollmentIDs(ids []string) ([]string, int) {
	if len(ids) < 2 {
		return ids, 0
	}
	seen := make(map[string]struct{}, len(ids))
	out := ids[:0]
	var removed int
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			removed++
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, removed
}

// ReconcileProfilesForEnrollingHost is the per-host reconciler invoked
// after enrollment (typically by the apple_mdm worker post-DEP / post-
// manual-enrollment tasks). It reuses the shared compute/handlers/
// dispatcher so it can't drift from the batched cron reconciler on
// "what should be installed."
//
// Enrollment-specific differences from the batched cron path:
//
//   - User-scoped profiles are filtered out. The user channel typically
//     doesn't exist yet at this stage, and we don't want to write
//     Status=NULL rows for them here — the cron's isAwaitingUserEnrollment
//     path handles user-scoped delivery once the user channel materialises.
//   - The "host being set up" Redis check in ExecuteReconcileBatch is
//     skipped (redisKeyValue=nil) because by construction the host IS
//     being set up and we explicitly want its device-scoped profiles
//     installed immediately.
//   - CA throttling still applies through ExecuteReconcileBatch, but
//     freshly-enrolled hosts bypass it via the existing recentlyEnrolled
//     check.
//
// Returns the list of successfully enqueued command UUIDs so the worker
// can wait on them. Returns (nil, nil) when MDM is disabled, the host
// isn't enrolled, or there is no work to do.
func ReconcileProfilesForEnrollingHost(
	ctx context.Context,
	ds fleet.Datastore,
	commander *MDMAppleCommander,
	logger *slog.Logger,
	hostUUID string,
	certProfilesLimit int,
) ([]string, error) {
	appConfig, err := ds.AppConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading app config: %w", err)
	}
	if !appConfig.MDM.EnabledAndConfigured {
		return nil, nil
	}

	host, err := ds.GetAppleMDMHostForReconcile(ctx, hostUUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get apple mdm host for reconcile")
	}
	if host == nil {
		return nil, nil
	}

	// Load only profiles for this host's team (and global team_id=0) so
	// the per-host worker call doesn't scan every profile in the system.
	// In suites that accumulate profile rows across sub-tests without
	// cleanup, the unbounded "all profiles" query holds the connection
	// open longer and longer — observed as MySQL EOF / "invalid
	// connection" after many enrollments.
	teamProfiles, err := ds.ListAppleProfilesForReconcileByTeam(ctx, host.EffectiveTeamID())
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing apple profiles for reconcile by team")
	}

	profilesWithBrokenLabel := make(map[string]struct{})
	profilesByTeam := make(map[uint][]*fleet.AppleProfileForReconcile, 2)
	labelIDSet := make(map[uint]struct{})
	for _, p := range teamProfiles {
		profilesByTeam[p.TeamID] = append(profilesByTeam[p.TeamID], p)

		if p.HasBrokenLabel() {
			profilesWithBrokenLabel[p.ProfileUUID] = struct{}{}
		}

		for _, lr := range p.IncludeLabels {
			if lr.LabelID != nil {
				labelIDSet[*lr.LabelID] = struct{}{}
			}
		}
		for _, lr := range p.ExcludeLabels {
			if lr.LabelID != nil {
				labelIDSet[*lr.LabelID] = struct{}{}
			}
		}
	}
	labelIDs := make([]uint, 0, len(labelIDSet))
	for id := range labelIDSet {
		labelIDs = append(labelIDs, id)
	}

	hostLabels, err := ds.BulkGetHostLabelMemberships(ctx, []uint{host.HostID}, labelIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "bulk get host label memberships")
	}

	currentByHost, err := ds.BulkGetHostMDMAppleProfilesByUUIDs(ctx, []string{host.UUID})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "bulk get host mdm apple profiles")
	}

	optIns, err := ds.BulkGetHostMDMProfileOptIns(ctx, []string{host.UUID})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host mdm profile opt-ins")
	}

	toInstall, toRemove, optInChanges := ComputeReconcileDeltas(
		[]*fleet.AppleHostReconcileInfo{host}, hostLabels, currentByHost, profilesByTeam, profilesWithBrokenLabel, optIns,
	)
	toInstall = fleet.FilterMacOSOnlyProfilesFromIOSIPadOS(toInstall)

	// Defer user-scoped profile delivery to the cron — see function comment.
	toInstall = fleet.FilterOutUserScopedProfiles(toInstall)

	if len(optInChanges.Add) > 0 || len(optInChanges.Purge) > 0 {
		if err := ds.ApplyHostMDMProfileOptInChanges(ctx, optInChanges); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "applying host mdm profile opt-in changes")
		}
	}

	if len(toInstall) == 0 && len(toRemove) == 0 {
		return nil, nil
	}

	// This path reconciles a single host, so it gets a budget of its own rather than sharing
	// the cron's per-tick one. 0 means unlimited, which is a nil budget.
	var caInstallBudget *int
	if certProfilesLimit > 0 {
		caInstallBudget = new(certProfilesLimit)
	}

	return ExecuteReconcileBatch(
		ctx, ds, commander, nil, logger,
		appConfig, caInstallBudget, toInstall, toRemove,
	)
}

// PendingProfilesForHost returns the (toInstall, toRemove) deltas for a
// single host, including user-scoped profiles.
func PendingProfilesForHost(
	ctx context.Context,
	ds fleet.Datastore,
	hostUUID string,
) (toInstall, toRemove []*fleet.MDMAppleProfilePayload, err error) {
	host, err := ds.GetAppleMDMHostForReconcile(ctx, hostUUID)
	if err != nil || host == nil {
		return nil, nil, err
	}

	profs, err := ds.ListAppleProfilesForReconcileByTeam(ctx, host.EffectiveTeamID())
	if err != nil {
		return nil, nil, err
	}

	profilesWithBrokenLabel := make(map[string]struct{})
	profilesByTeam := make(map[uint][]*fleet.AppleProfileForReconcile, 2)
	labelIDSet := make(map[uint]struct{})
	for _, p := range profs {
		profilesByTeam[p.TeamID] = append(profilesByTeam[p.TeamID], p)

		if p.HasBrokenLabel() {
			profilesWithBrokenLabel[p.ProfileUUID] = struct{}{}
		}

		for _, lr := range p.IncludeLabels {
			if lr.LabelID != nil {
				labelIDSet[*lr.LabelID] = struct{}{}
			}
		}
		for _, lr := range p.ExcludeLabels {
			if lr.LabelID != nil {
				labelIDSet[*lr.LabelID] = struct{}{}
			}
		}
	}
	labelIDs := make([]uint, 0, len(labelIDSet))
	for id := range labelIDSet {
		labelIDs = append(labelIDs, id)
	}

	hostLabels, err := ds.BulkGetHostLabelMemberships(ctx, []uint{host.HostID}, labelIDs)
	if err != nil {
		return nil, nil, err
	}

	currentByHost, err := ds.BulkGetHostMDMAppleProfilesByUUIDs(ctx, []string{host.UUID})
	if err != nil {
		return nil, nil, err
	}

	optIns, err := ds.BulkGetHostMDMProfileOptIns(ctx, []string{host.UUID})
	if err != nil {
		return nil, nil, err
	}

	// While this can technically return optInChanges we refrain from updating here, and delegate it to the
	// cron reconciler, or the initial one-time ReconcileProfilesForEnrollingHost
	toInstall, toRemove, _ = ComputeReconcileDeltas(
		[]*fleet.AppleHostReconcileInfo{host}, hostLabels, currentByHost, profilesByTeam, profilesWithBrokenLabel,
		optIns,
	)
	toInstall = fleet.FilterMacOSOnlyProfilesFromIOSIPadOS(toInstall)

	return toInstall, toRemove, nil
}
