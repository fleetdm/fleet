package service

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/assets"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/google/uuid"
)

func (svc *Service) GetHost(ctx context.Context, id uint, opts fleet.HostDetailOptions) (*fleet.HostDetail, error) {
	// reuse GetHost, but include premium details
	opts.IncludeCVEScores = true
	opts.IncludePolicies = true
	opts.IncludeCriticalVulnerabilitiesCount = true
	return svc.Service.GetHost(ctx, id, opts)
}

func (svc *Service) GetHostByIDOrIdentifier(ctx context.Context, identifier string, opts fleet.HostDetailOptions) (*fleet.HostDetail, error) {
	// reuse GetHostByIDOrIdentifier, but include premium details
	opts.IncludeCVEScores = true
	opts.IncludePolicies = true
	opts.IncludeCriticalVulnerabilitiesCount = true
	return svc.Service.GetHostByIDOrIdentifier(ctx, identifier, opts)
}

func (svc *Service) OSVersions(ctx context.Context, teamID *uint, platform *string, name *string, version *string, opts fleet.ListOptions, _ bool,
	maxVulnerabilities *int,
) (*fleet.OSVersions, int, *fleet.PaginationMetadata, error) {
	// reuse OSVersions, but include premium options
	return svc.Service.OSVersions(ctx, teamID, platform, name, version, opts, true, maxVulnerabilities)
}

func (svc *Service) OSVersion(ctx context.Context, osID uint, teamID *uint, _ bool, maxVulnerabilities *int) (*fleet.OSVersion, *time.Time, error) {
	// reuse OSVersion, but include premium options
	return svc.Service.OSVersion(ctx, osID, teamID, true, maxVulnerabilities)
}

func (svc *Service) LockHost(ctx context.Context, hostID uint, viewPIN bool) (unlockPIN string, err error) {
	// First ensure the user has access to list hosts, then check the specific
	// host once team_id is loaded.
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return "", authz.GitOpsHostListError(ctx, err)
	}
	host, err := svc.ds.Host(ctx, hostID)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "get host lite")
	}

	// Authorize again with team loaded now that we have the host's team_id.
	// Authorize as "execute mdm_command", which is the correct access
	// requirement and is what happens for macOS platforms. Mask the failure as
	// not-found when the caller can't even read the host's MDM commands, so
	// host IDs outside their visibility can't be probed.
	notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(hostID), "lock host")
	if err := svc.authz.AuthorizeOrNotFound(ctx, fleet.MDMCommandAuthz{TeamID: host.TeamID}, fleet.ActionWrite, notFoundErr); err != nil {
		return "", authz.GitOpsMDMCommandError(ctx, host.TeamID, err)
	}

	// locking validations are based on the platform of the host
	switch host.FleetPlatform() {
	case "darwin", "ios", "ipados":
		if host.MDM.EnrollmentStatus != nil && fleet.IsPersonalEnrollmentStatus(*host.MDM.EnrollmentStatus) {
			return "", &fleet.BadRequestError{
				Message: fleet.CantLockPersonalHostsMessage,
			}
		}
		if host.MDM.EnrollmentStatus != nil && *host.MDM.EnrollmentStatus == fleet.MDMEnrollmentStatusManual &&
			(host.FleetPlatform() == "ios" || host.FleetPlatform() == "ipados") {
			return "", &fleet.BadRequestError{
				Message: fleet.CantLockManualIOSIpadOSHostsMessage,
			}
		}
		if err := svc.VerifyMDMAppleConfigured(ctx); err != nil {
			if errors.Is(err, fleet.ErrMDMNotConfigured) {
				err = fleet.NewInvalidArgumentError("host_id", fleet.AppleMDMNotConfiguredMessage).WithStatus(http.StatusBadRequest)
			}
			return "", ctxerr.Wrap(ctx, err, "check macOS MDM enabled")
		}

		// on macOS, the lock command requires the host to be MDM-enrolled in Fleet
		connected, err := svc.ds.IsHostConnectedToFleetMDM(ctx, host)
		if err != nil {
			return "", ctxerr.Wrap(ctx, err, "checking if host is connected to Fleet")
		}
		if !connected {
			return "", ctxerr.Wrap(
				ctx, fleet.NewInvalidArgumentError("host_id", "Can't lock the host because it doesn't have MDM turned on."),
			)
		}

	case "windows", "linux":
		if host.FleetPlatform() == "windows" {
			if err := svc.VerifyMDMWindowsConfigured(ctx); err != nil {
				if errors.Is(err, fleet.ErrMDMNotConfigured) {
					err = fleet.NewInvalidArgumentError("host_id", fleet.WindowsMDMNotConfiguredMessage).WithStatus(http.StatusBadRequest)
				}
				return "", ctxerr.Wrap(ctx, err, "check windows MDM enabled")
			}
		}
		hostOrbitInfo, err := svc.ds.GetHostOrbitInfo(ctx, host.ID)
		switch {
		case err != nil:
			// If not found, then do nothing. We do not know if this host has scripts enabled or not
			if !fleet.IsNotFound(err) {
				return "", ctxerr.Wrap(ctx, err, "get host orbit info")
			}
		case hostOrbitInfo.ScriptsEnabled != nil && !*hostOrbitInfo.ScriptsEnabled:
			return "", ctxerr.Wrap(
				ctx, fleet.NewInvalidArgumentError(
					"host_id", "Couldn't lock host. To lock, deploy the fleetd agent with --enable-scripts and refetch host vitals.",
				),
			)
		}

	case "tvos":
		// Apple TV has neither DeviceLock nor lost mode, so there is nothing to
		// send. Reject explicitly rather than falling through to the generic
		// "unsupported platform" error.
		return "", ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", fleet.CantLockTvOSHostsMessage))

	case "android":
		// Lock is supported for BYO and COBO. The Android Service.LockAndroidHost call enforces
		// that the host is enrolled (svc.ds.AndroidHostLiteByHostUUID -> NotFound otherwise).
		if err := svc.VerifyMDMAndroidConfigured(ctx); err != nil {
			if errors.Is(err, fleet.ErrMDMNotConfigured) {
				err = fleet.NewInvalidArgumentError("host_id", fleet.AndroidMDMNotConfiguredMessage).WithStatus(http.StatusBadRequest)
			}
			return "", ctxerr.Wrap(ctx, err, "check android MDM enabled")
		}
		connected, err := svc.ds.IsHostConnectedToFleetMDM(ctx, host)
		if err != nil {
			return "", ctxerr.Wrap(ctx, err, "checking if host is connected to Fleet")
		}
		if !connected {
			return "", ctxerr.Wrap(
				ctx, fleet.NewInvalidArgumentError("host_id", "Can't lock the host because it doesn't have MDM turned on."),
			)
		}

	default:
		return "", ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", fmt.Sprintf("Unsupported host platform: %s", host.Platform)))
	}

	// if there's a lock, unlock or wipe action pending, do not accept the lock
	// request. Read from the primary so an action committed by an earlier request isn't missed.
	lockWipe, err := svc.ds.GetHostLockWipeStatus(ctxdb.RequirePrimary(ctx, true), host)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "get host lock/wipe status")
	}

	switch {
	case lockWipe.IsPendingLock():
		return "", ctxerr.Wrap(
			ctx, fleet.NewInvalidArgumentError(
				"host_id", "Host has pending lock request. Host cannot be locked again until lock is complete.",
			),
		)
	case lockWipe.IsPendingUnlock():
		return "", ctxerr.Wrap(
			ctx, fleet.NewInvalidArgumentError(
				"host_id", "Host has pending unlock request. Host cannot be locked again until unlock is complete.",
			),
		)
	case lockWipe.IsPendingWipe():
		noun, participle := wipeOrResetWords(lockWipe)
		return "", ctxerr.Wrap(
			ctx,
			fleet.NewInvalidArgumentError("host_id",
				"Host has pending "+noun+" request. Cannot process lock requests once host is "+participle+"."),
		)
	case lockWipe.HostFleetPlatform == "android" && lockWipe.IsPendingClearPasscode():
		// On Android both are RESET_PASSWORD, so a clear landing after the lock would leave a stale PIN marked available.
		return "", ctxerr.Wrap(
			ctx, fleet.NewInvalidArgumentError(
				"host_id", "Host has pending clear passcode request. Host cannot be locked until clear passcode is complete.",
			),
		)
	case lockWipe.IsWiped():
		_, participle := wipeOrResetWords(lockWipe)
		return "", ctxerr.Wrap(
			ctx, fleet.NewInvalidArgumentError("host_id",
				"Host is "+participle+". Cannot process lock requests once host is "+participle+"."),
		)
	case lockWipe.IsLocked():
		return "", ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", "Host is already locked.").WithStatus(http.StatusConflict))
	}

	// all good, go ahead with queuing the lock request.
	return svc.enqueueLockHostRequest(ctx, host, lockWipe, viewPIN)
}

func (svc *Service) UnlockHost(ctx context.Context, hostID uint) (*fleet.HostUnlockResult, error) {
	// First ensure the user has access to list hosts, then check the specific
	// host once team_id is loaded.
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, authz.GitOpsHostListError(ctx, err)
	}
	host, err := svc.ds.HostLite(ctx, hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host lite")
	}

	// Authorize again with team loaded now that we have the host's team_id.
	// Authorize as "execute mdm_command", which is the correct access
	// requirement. Mask the failure as not-found when the caller can't even
	// read the host's MDM commands, so host IDs outside their visibility can't
	// be probed.
	notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(hostID), "unlock host")
	if err := svc.authz.AuthorizeOrNotFound(ctx, fleet.MDMCommandAuthz{TeamID: host.TeamID}, fleet.ActionWrite, notFoundErr); err != nil {
		return nil, authz.GitOpsMDMCommandError(ctx, host.TeamID, err)
	}

	// locking validations are based on the platform of the host
	switch host.FleetPlatform() {
	case "darwin", "ios", "ipados":
		// all good, no need to check if MDM enrolled, will validate later that it
		// is currently locked.

	case "tvos":
		// Apple TVs are never lockable, so there is nothing to unlock.
		return nil, ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", fleet.CantUnlockTvOSHostsMessage))

	case "windows", "linux":
		// on Windows and Linux, a script is used to unlock the host so scripts must
		// be enabled on the host
		if host.FleetPlatform() == "windows" {
			if err := svc.VerifyMDMWindowsConfigured(ctx); err != nil {
				if errors.Is(err, fleet.ErrMDMNotConfigured) {
					err = fleet.NewInvalidArgumentError("host_id", fleet.WindowsMDMNotConfiguredMessage).WithStatus(http.StatusBadRequest)
				}
				return nil, ctxerr.Wrap(ctx, err, "check windows MDM enabled")
			}
		}
		hostOrbitInfo, err := svc.ds.GetHostOrbitInfo(ctx, host.ID)
		switch {
		case err != nil:
			// If not found, then do nothing. We do not know if this host has scripts enabled or not
			if !fleet.IsNotFound(err) {
				return nil, ctxerr.Wrap(ctx, err, "get host orbit info")
			}
		case hostOrbitInfo.ScriptsEnabled != nil && !*hostOrbitInfo.ScriptsEnabled:
			return nil, ctxerr.Wrap(
				ctx, fleet.NewInvalidArgumentError(
					"host_id", "Couldn't unlock host. To unlock, deploy the fleetd agent with --enable-scripts and refetch host vitals.",
				),
			)
		}

	case "android":
		// Unlock only reads the stored PIN, so it doesn't require the host to still be connected to Fleet MDM (as with
		// macOS). A company-owned host that lost MDM still has a usable PIN, which matters for legal hold.
		if err := svc.VerifyMDMAndroidConfigured(ctx); err != nil {
			if errors.Is(err, fleet.ErrMDMNotConfigured) {
				err = fleet.NewInvalidArgumentError("host_id", fleet.AndroidMDMNotConfiguredMessage).WithStatus(http.StatusBadRequest)
			}
			return nil, ctxerr.Wrap(ctx, err, "check android MDM enabled")
		}

	default:
		return nil, ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", fmt.Sprintf("Unsupported host platform: %s", host.Platform)))
	}

	lockWipe, err := svc.ds.GetHostLockWipeStatus(ctx, host)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host lock/wipe status")
	}
	switch {
	case lockWipe.IsPendingLock():
		return nil, ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", "Host has pending lock request. Host cannot be unlocked until lock is complete."))
	case lockWipe.IsPendingUnlock():
		// MacOS machines are unlocked by typing the PIN into the machine. "Unlock" in this case
		// should just return the PIN as many times as needed.
		// Breaking here will fall through to call enqueueUnLockHostRequest which will return the PIN.
		if host.FleetPlatform() == "darwin" {
			break
		}
		return nil, ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", "Host has pending unlock request. The host will unlock when it comes online."))
	case lockWipe.IsPendingWipe():
		noun, participle := wipeOrResetWords(lockWipe)
		return nil, ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id",
			"Host has pending "+noun+" request. Cannot process unlock requests once host is "+participle+"."))
	case lockWipe.IsWiped():
		_, participle := wipeOrResetWords(lockWipe)
		return nil, ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id",
			"Host is "+participle+". Cannot process unlock requests once host is "+participle+"."))
	case lockWipe.HostFleetPlatform == "android" && !lockWipe.IsAndroidUnlockPINAvailable():
		// Android always reports unlocked (see HostLockWipeStatus.IsLocked), so whether there's a PIN to show decides it.
		return nil, ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", "Host is already unlocked.").WithStatus(http.StatusConflict))
	case lockWipe.HostFleetPlatform != "android" && lockWipe.IsUnlocked():
		return nil, ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", "Host is already unlocked.").WithStatus(http.StatusConflict))
	}

	// all good, go ahead with queuing the unlock request.
	return svc.enqueueUnlockHostRequest(ctx, host, lockWipe)
}

func (svc *Service) WipeHost(ctx context.Context, hostID uint) error {
	// First ensure the user has access to list hosts, then check the specific
	// host once team_id is loaded.
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return authz.GitOpsHostListError(ctx, err)
	}
	host, err := svc.ds.Host(ctx, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host lite")
	}

	// Authorize again with team loaded now that we have the host's team_id.
	// Authorize as "execute mdm_command", which is the correct access
	// requirement and is what happens for macOS platforms. Mask the failure as
	// not-found when the caller can't even read the host's MDM commands, so
	// host IDs outside their visibility can't be probed.
	notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(hostID), "wipe host")
	if err := svc.authz.AuthorizeOrNotFound(ctx, fleet.MDMCommandAuthz{TeamID: host.TeamID}, fleet.ActionWrite, notFoundErr); err != nil {
		return authz.GitOpsMDMCommandError(ctx, host.TeamID, err)
	}

	// wipe validations are based on the platform of the host, Windows and macOS
	// require MDM to be enabled and the host to be MDM-enrolled in Fleet. Linux
	// uses scripts, not MDM.
	var requireMDM bool
	switch host.FleetPlatform() {
	case "darwin", "ios", "ipados", "tvos":
		if host.MDM.EnrollmentStatus != nil && fleet.IsPersonalEnrollmentStatus(*host.MDM.EnrollmentStatus) {
			return &fleet.BadRequestError{
				Message: fleet.CantWipePersonalHostsMessage,
			}
		}
		if err := svc.VerifyMDMAppleConfigured(ctx); err != nil {
			if errors.Is(err, fleet.ErrMDMNotConfigured) {
				err = fleet.NewInvalidArgumentError("host_id", fleet.AppleMDMNotConfiguredMessage).WithStatus(http.StatusBadRequest)
			}
			return ctxerr.Wrap(ctx, err, "check macOS MDM enabled")
		}
		requireMDM = true

	case "windows":
		if err := svc.VerifyMDMWindowsConfigured(ctx); err != nil {
			if errors.Is(err, fleet.ErrMDMNotConfigured) {
				err = fleet.NewInvalidArgumentError("host_id", fleet.WindowsMDMNotConfiguredMessage).WithStatus(http.StatusBadRequest)
			}
			return ctxerr.Wrap(ctx, err, "check windows MDM enabled")
		}
		requireMDM = true

	case "linux":
		// on linux, a script is used to wipe the host so scripts must be enabled on the host
		hostOrbitInfo, err := svc.ds.GetHostOrbitInfo(ctx, host.ID)
		switch {
		case err != nil:
			// If not found, then do nothing. We do not know if this host has scripts enabled or not
			if !fleet.IsNotFound(err) {
				return ctxerr.Wrap(ctx, err, "get host orbit info")
			}
		case hostOrbitInfo.ScriptsEnabled != nil && !*hostOrbitInfo.ScriptsEnabled:
			return ctxerr.Wrap(
				ctx, fleet.NewInvalidArgumentError(
					"host_id", "Couldn't wipe host. To wipe, deploy the fleetd agent with --enable-scripts and refetch host vitals.",
				),
			)
		}

	case "android":
		if err := fleet.ValidateAndroidWipeRequest(ctx, svc.ds, host); err != nil {
			return ctxerr.Wrap(ctx, err, "validate android wipe request")
		}
		requireMDM = true

	default:
		return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", fmt.Sprintf("Unsupported host platform: %s", host.Platform)))
	}

	if requireMDM {
		// the wipe command requires the host to be MDM-enrolled in Fleet
		connected, err := svc.ds.IsHostConnectedToFleetMDM(ctx, host)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "checking if host is connected to Fleet")
		}
		if !connected {
			return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", "Can't wipe the host because it doesn't have MDM turned on."))
		}
	}

	// validations based on host's actions status (pending lock, unlock, wipe)
	lockWipe, err := svc.ds.GetHostLockWipeStatus(ctx, host)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host lock/wipe status")
	}
	// A wipe takes over a reset the host hasn't picked up yet, or waits behind one it acknowledged, for when the reset is
	// interrupted (see WipeHostViaWindowsMDM).
	if !lockWipe.IsReset() || lockWipe.WipeQueuedAfterReset {
		if err := checkHostCanBeWiped(ctx, lockWipe, "wiped"); err != nil {
			return err
		}
	}

	// all good, go ahead with queuing the wipe request.
	return svc.enqueueWipeHostRequest(ctx, host, lockWipe)
}

// checkHostCanBeWiped rejects a wipe or a reset (participle "wiped" or "reset") while another lock, unlock, wipe or reset
// is pending, or once the host is locked, wiped or reset.
func checkHostCanBeWiped(ctx context.Context, lockWipe *fleet.HostLockWipeStatus, participle string) error {
	wipeNoun, wipeParticiple := wipeOrResetWords(lockWipe)
	switch {
	case lockWipe.IsPendingLock():
		return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", "Host has pending lock request. Host cannot be "+participle+" until lock is complete."))
	case lockWipe.IsPendingUnlock():
		return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", "Host has pending unlock request. Host cannot be "+participle+" until unlock is complete."))
	case lockWipe.WipeQueuedAfterReset:
		return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id",
			"Host has pending wipe request. The host will be wiped if the reset doesn't complete."))
	case lockWipe.IsPendingWipe():
		return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id",
			"Host has pending "+wipeNoun+" request. The host will be "+wipeParticiple+" when it comes online."))
	case lockWipe.IsLocked():
		return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", "Host is locked. Host cannot be "+participle+" until it is unlocked."))
	case lockWipe.IsWiped():
		return ctxerr.Wrap(ctx,
			fleet.NewInvalidArgumentError("host_id", "Host is already "+wipeParticiple+".").WithStatus(http.StatusConflict))
	}
	return nil
}

// wipeOrResetWords names the host's wipe command in error messages: a Windows reset is tracked as a wipe.
func wipeOrResetWords(lockWipe *fleet.HostLockWipeStatus) (noun, participle string) {
	if lockWipe.IsReset() {
		return "reset", "reset"
	}
	return "wipe", "wiped"
}

func (svc *Service) ResetHost(ctx context.Context, hostID uint) error {
	// Same authorization as WipeHost: list hosts first, then execute MDM commands on the host's fleet, masked as not
	// found when the caller can't see the host.
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return authz.GitOpsHostListError(ctx, err)
	}
	host, err := svc.ds.Host(ctx, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host")
	}
	notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(hostID), "reset host")
	if err := svc.authz.AuthorizeOrNotFound(ctx, fleet.MDMCommandAuthz{TeamID: host.TeamID}, fleet.ActionWrite, notFoundErr); err != nil {
		return authz.GitOpsMDMCommandError(ctx, host.TeamID, err)
	}

	if host.FleetPlatform() != "windows" {
		return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", "Reset is only available for Windows hosts."))
	}
	if err := svc.VerifyMDMWindowsConfigured(ctx); err != nil {
		if errors.Is(err, fleet.ErrMDMNotConfigured) {
			err = fleet.NewInvalidArgumentError("host_id", fleet.WindowsMDMNotConfiguredMessage).WithStatus(http.StatusBadRequest)
		}
		return ctxerr.Wrap(ctx, err, "check windows MDM enabled")
	}
	connected, err := svc.ds.IsHostConnectedToFleetMDM(ctx, host)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "checking if host is connected to Fleet")
	}
	if !connected {
		return ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", "Can't reset the host because it doesn't have MDM turned on."))
	}

	lockWipe, err := svc.ds.GetHostLockWipeStatus(ctx, host)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host lock/wipe status")
	}
	if err := checkHostCanBeWiped(ctx, lockWipe, "reset"); err != nil {
		return err
	}

	// Tracked through host_mdm_actions.wipe_ref like a wipe: the Windows MDM result handler and the re-enrollment check
	// for a host whose hardware ID is already enrolled both rely on it, and MDM re-enrollment clears it.
	cmd := microsoft_mdm.RemoteWipeCmd(fleet.WindowsRemoteWipePersistProvisionedData)
	if err := svc.ds.WipeHostViaWindowsMDM(ctx, host, cmd); err != nil {
		return ctxerr.Wrap(ctx, err, "enqueuing reset request for windows")
	}

	if err := svc.NewActivity(ctx, authz.UserFromContext(ctx), fleet.ActivityTypeResetHost{
		HostID:          host.ID,
		HostDisplayName: host.DisplayName(),
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "create activity for reset host request")
	}
	return nil
}

func (svc *Service) enqueueLockHostRequest(ctx context.Context, host *fleet.Host, lockStatus *fleet.HostLockWipeStatus, viewPIN bool) (
	unlockPIN string, err error,
) {
	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return "", fleet.ErrNoContext
	}

	activity := fleet.ActivityTypeLockedHost{
		HostID:          host.ID,
		HostDisplayName: host.DisplayName(),
	}

	switch lockStatus.HostFleetPlatform {
	case "darwin":
		lockCommandUUID := uuid.NewString()
		if unlockPIN, err = svc.mdmAppleCommander.DeviceLock(ctx, host, lockCommandUUID); err != nil {
			// A push failure leaves the lock enqueued for the next check-in.
			if _, pushFailed := errors.AsType[*apple_mdm.NotificationFailedError](err); !pushFailed {
				return "", ctxerr.Wrap(ctx, err, "enqueuing lock request for macOS")
			}
			svc.logger.WarnContext(ctx, "sending push notification for DeviceLock", "host_id", host.ID, "err", err)
		}
		activity.ViewPIN = viewPIN
	case "ios", "ipados":
		appCfg, err := svc.ds.AppConfig(ctx)
		if err != nil {
			return "", ctxerr.Wrap(ctx, err, "get app config")
		}
		lockCommandUUID := uuid.NewString()
		if err := svc.mdmAppleCommander.EnableLostMode(ctx, host, lockCommandUUID, appCfg.OrgInfo.OrgName); err != nil {
			if _, pushFailed := errors.AsType[*apple_mdm.NotificationFailedError](err); !pushFailed {
				return "", ctxerr.Wrap(ctx, err, "enabling lost mode for iOS/iPadOS")
			}
			svc.logger.WarnContext(ctx, "sending push notification for EnableLostMode", "host_id", host.ID, "err", err)
		}
	case "windows":
		// TODO(mna): svc.RunHostScript should be refactored so that we can reuse the
		// part starting with the validation of the script (just in case), the checks
		// that we don't enqueue over the limit, etc. for any other important
		// validation we may add over there and that we bypass here by enqueueing the
		// script directly in the datastore layer.
		if err := svc.ds.LockHostViaScript(ctx, &fleet.HostScriptRequestPayload{
			HostID:         host.ID,
			ScriptContents: string(windowsLockScript),
			UserID:         &vc.User.ID,
			SyncRequest:    false,
		}, host.FleetPlatform()); err != nil {
			return "", err
		}
	case "linux":
		// TODO(mna): svc.RunHostScript should be refactored so that we can reuse the
		// part starting with the validation of the script (just in case), the checks
		// that we don't enqueue over the limit, etc. for any other important
		// validation we may add over there and that we bypass here by enqueueing the
		// script directly in the datastore layer.
		if err := svc.ds.LockHostViaScript(ctx, &fleet.HostScriptRequestPayload{
			HostID:         host.ID,
			ScriptContents: string(linuxLockScript),
			UserID:         &vc.User.ID,
			SyncRequest:    false,
		}, host.FleetPlatform()); err != nil {
			return "", err
		}
	case "android":
		if unlockPIN, err = svc.androidModule.LockAndroidHost(ctx, host.ID); err != nil {
			return "", ctxerr.Wrap(ctx, err, "enqueuing lock request for android")
		}
		activity.ViewPIN = viewPIN
	}

	if err := svc.NewActivity(
		ctx,
		vc.User,
		activity,
	); err != nil {
		return "", ctxerr.Wrap(ctx, err, "create activity for lock host request")
	}

	return unlockPIN, nil
}

func (svc *Service) enqueueUnlockHostRequest(ctx context.Context, host *fleet.Host, lockStatus *fleet.HostLockWipeStatus) (*fleet.HostUnlockResult, error) {
	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return nil, fleet.ErrNoContext
	}

	// Every platform except Android sends (or records) an unlock, so the host is locked with an unlock pending.
	res := &fleet.HostUnlockResult{DeviceStatus: fleet.DeviceStatusLocked, PendingAction: fleet.PendingActionUnlock}

	switch lockStatus.HostFleetPlatform {
	case "android":
		// Nothing is sent to the device: the end user unlocks with the PIN set on lock. The activity is logged before
		// the PIN is returned so that every view that succeeds is audited.
		if err := svc.NewActivity(ctx, vc.User, fleet.ActivityTypeViewedHostUnlockPIN{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
			HostPlatform:    host.Platform,
		}); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "create activity for viewed host unlock PIN")
		}
		return &fleet.HostUnlockResult{
			UnlockPIN:    lockStatus.UnlockPIN,
			LockedAt:     new(lockStatus.AndroidLockedAt()),
			DeviceStatus: fleet.DeviceStatusUnlocked,
		}, nil
	case "darwin":
		// Record the unlock request time if it was not already recorded.
		// It should be always recorded, since the UnlockRequestedAt time is created after the lock command is acknowledged.
		// This code is left here to catch potential issues.
		if lockStatus.UnlockRequestedAt.IsZero() {
			if err := svc.ds.UnlockHostManually(ctx, host.ID, host.FleetPlatform(), time.Now().UTC()); err != nil {
				return nil, err
			}
		}
		res.UnlockPIN = lockStatus.UnlockPIN
	case "ios", "ipados":
		err := svc.mdmAppleCommander.DisableLostMode(ctx, host, uuid.NewString())
		if err != nil {
			if _, pushFailed := errors.AsType[*apple_mdm.NotificationFailedError](err); !pushFailed {
				return nil, ctxerr.Wrap(ctx, err, "disabling lost mode for iOS/iPadOS")
			}
			svc.logger.WarnContext(ctx, "sending push notification for DisableLostMode", "host_id", host.ID, "err", err)
		}
	case "windows":
		// TODO(mna): svc.RunHostScript should be refactored so that we can reuse the
		// part starting with the validation of the script (just in case), the checks
		// that we don't enqueue over the limit, etc. for any other important
		// validation we may add over there and that we bypass here by enqueueing the
		// script directly in the datastore layer.
		if err := svc.ds.UnlockHostViaScript(ctx, &fleet.HostScriptRequestPayload{
			HostID:         host.ID,
			ScriptContents: string(windowsUnlockScript),
			UserID:         &vc.User.ID,
			SyncRequest:    false,
		}, host.FleetPlatform()); err != nil {
			return nil, err
		}
	case "linux":
		// TODO(mna): svc.RunHostScript should be refactored so that we can reuse the
		// part starting with the validation of the script (just in case), the checks
		// that we don't enqueue over the limit, etc. for any other important
		// validation we may add over there and that we bypass here by enqueueing the
		// script directly in the datastore layer.
		if err := svc.ds.UnlockHostViaScript(ctx, &fleet.HostScriptRequestPayload{
			HostID:         host.ID,
			ScriptContents: string(linuxUnlockScript),
			UserID:         &vc.User.ID,
			SyncRequest:    false,
		}, host.FleetPlatform()); err != nil {
			return nil, err
		}
	default:
		return nil, ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", fmt.Sprintf("Unsupported host platform: %s", host.Platform)))
	}

	if err := svc.NewActivity(
		ctx,
		vc.User,
		fleet.ActivityTypeUnlockedHost{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
			HostPlatform:    host.Platform,
		},
	); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "create activity for unlock host request")
	}

	return res, nil
}

func (svc *Service) enqueueWipeHostRequest(
	ctx context.Context,
	host *fleet.Host,
	wipeStatus *fleet.HostLockWipeStatus,
) error {
	vc, ok := viewer.FromContext(ctx)
	if !ok {
		return fleet.ErrNoContext
	}

	switch wipeStatus.HostFleetPlatform {
	case "darwin", "ios", "ipados", "tvos":
		wipeCommandUUID := uuid.NewString()
		if err := svc.mdmAppleCommander.EraseDevice(ctx, host, wipeCommandUUID); err != nil {
			if _, pushFailed := errors.AsType[*apple_mdm.NotificationFailedError](err); !pushFailed {
				return ctxerr.Wrap(ctx, err, "enqueuing wipe request for darwin")
			}
			svc.logger.WarnContext(ctx, "sending push notification for EraseDevice", "host_id", host.ID, "err", err)
		}

	case "windows":
		if err := svc.ds.WipeHostViaWindowsMDM(ctx, host, microsoft_mdm.RemoteWipeCmd(fleet.WindowsRemoteWipeProtected)); err != nil {
			return ctxerr.Wrap(ctx, err, "enqueuing wipe request for windows")
		}

	case "linux":
		// TODO(mna): svc.RunHostScript should be refactored so that we can reuse the
		// part starting with the validation of the script (just in case), the checks
		// that we don't enqueue over the limit, etc. for any other important
		// validation we may add over there and that we bypass here by enqueueing the
		// script directly in the datastore layer.
		if err := svc.ds.WipeHostViaScript(ctx, &fleet.HostScriptRequestPayload{
			HostID:         host.ID,
			ScriptContents: string(linuxWipeScript),
			UserID:         &vc.User.ID,
			SyncRequest:    false,
		}, host.FleetPlatform()); err != nil {
			return err
		}

	case "android":
		if err := svc.androidModule.WipeAndroidHost(ctx, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "enqueuing wipe request for android")
		}
	}

	if err := svc.NewActivity(
		ctx,
		vc.User,
		fleet.ActivityTypeWipedHost{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
			HostPlatform:    host.FleetPlatform(),
		},
	); err != nil {
		return ctxerr.Wrap(ctx, err, "create activity for wipe host request")
	}
	return nil
}

func (svc *Service) RotateRecoveryLockPassword(ctx context.Context, hostID uint) error {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return authz.GitOpsHostListError(ctx, err)
	}
	host, err := svc.ds.Host(ctx, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host")
	}

	// Authorize again with team loaded now that we have the host's team_id.
	// Authorize as "execute mdm_command", which is the correct access
	// requirement. Mask the failure as not-found when the caller can't even
	// read the host's MDM commands, so host IDs outside their visibility can't
	// be probed.
	notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(hostID), "rotate recovery lock password")
	if err := svc.authz.AuthorizeOrNotFound(ctx, fleet.MDMCommandAuthz{TeamID: host.TeamID}, fleet.ActionWrite, notFoundErr); err != nil {
		return authz.GitOpsMDMCommandError(ctx, host.TeamID, err)
	}

	// Validate: must be Apple Silicon Mac (macOS with ARM CPU)
	if !host.IsAppleSilicon() {
		return &fleet.BadRequestError{
			Message: "Recovery lock password rotation is only supported on Apple Silicon Macs.",
		}
	}

	// Validate: must be MDM enrolled in Fleet
	connected, err := svc.ds.IsHostConnectedToFleetMDM(ctx, host)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "checking if host is connected to Fleet MDM")
	}
	if !connected {
		return &fleet.BadRequestError{
			Message: "Host must be enrolled in Fleet MDM to rotate the recovery lock password.",
		}
	}

	// Check if recovery lock password is enabled for this team/no-team
	appCfg, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get app config")
	}

	recoveryLockEnabled := false
	if host.TeamID != nil {
		team, err := svc.ds.TeamLite(ctx, *host.TeamID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get team")
		}
		recoveryLockEnabled = team.Config.MDM.EnableRecoveryLockPassword
	} else {
		recoveryLockEnabled = appCfg.MDM.EnableRecoveryLockPassword.Value
	}

	if !recoveryLockEnabled {
		return &fleet.BadRequestError{
			Message: "Recovery lock password is not enabled for this host's fleet.",
		}
	}

	// Get the current rotation status
	rotationStatus, err := svc.ds.GetRecoveryLockRotationStatus(ctx, host.UUID)
	if err != nil {
		if fleet.IsNotFound(err) {
			return &fleet.BadRequestError{
				Message: "Host does not have a recovery lock password to rotate.",
			}
		}
		return ctxerr.Wrap(ctx, err, "get recovery lock rotation status")
	}

	// Validate: must have an existing password
	if !rotationStatus.HasPassword {
		return &fleet.BadRequestError{
			Message: "Host does not have a recovery lock password to rotate.",
		}
	}

	// Validate: not already rotating
	if rotationStatus.HasPendingRotation {
		return &fleet.ConflictError{
			Message: "Recovery lock password rotation is already in progress for this host.",
		}
	}

	// Validate: must be in install operation (not remove)
	if rotationStatus.OperationType == string(fleet.MDMOperationTypeRemove) {
		return &fleet.BadRequestError{
			Message: "Cannot rotate recovery lock password while a clear operation is in progress.",
		}
	}

	// Validate: must have status verified or failed (not pending or NULL)
	status := ""
	if rotationStatus.Status != nil {
		status = *rotationStatus.Status
	}
	if status != string(fleet.MDMDeliveryVerified) && status != string(fleet.MDMDeliveryFailed) {
		return &fleet.BadRequestError{
			Message: "Cannot rotate recovery lock password while an operation is pending.",
		}
	}

	// Generate new password
	newPassword := apple_mdm.GenerateRecoveryLockPassword()
	setCmdUUID := uuid.NewString()
	// Store pending rotation
	if err := svc.ds.InitiateRecoveryLockRotation(ctx, host.UUID, setCmdUUID, newPassword); err != nil {
		return ctxerr.Wrap(ctx, err, "initiate recovery lock rotation")
	}

	// Enqueue MDM command
	if err := svc.mdmAppleCommander.RotateRecoveryLock(ctx, []string{host.UUID}, setCmdUUID); err != nil {
		// A push failure leaves the command enqueued for the next check-in, so the
		// rotation is still pending.
		if _, pushFailed := errors.AsType[*apple_mdm.NotificationFailedError](err); !pushFailed {
			if clearErr := svc.ds.ClearRecoveryLockRotation(ctx, host.UUID); clearErr != nil {
				svc.logger.ErrorContext(ctx, "clear recovery lock rotation after enqueue failure", "host_id", host.ID, "err", clearErr)
			}
			return ctxerr.Wrap(ctx, err, "enqueue recovery lock rotation command")
		}
		svc.logger.ErrorContext(ctx, "failed to notify device of recovery lock rotation", "host_id", host.ID, "err", err)
	}

	// Log activity
	vc, ok := viewer.FromContext(ctx)
	if ok {
		if err := svc.NewActivity(
			ctx,
			vc.User,
			fleet.ActivityTypeRotatedHostRecoveryLockPassword{
				HostID:          host.ID,
				HostDisplayName: host.DisplayName(),
			},
		); err != nil {
			return ctxerr.Wrap(ctx, err, "create activity for rotate recovery lock password")
		}
	}

	return nil
}

func (svc *Service) GetHostRecoveryLockPassword(ctx context.Context, hostID uint) (*fleet.HostRecoveryLockPassword, error) {
	// First ensure the user has access to list hosts, then check the specific
	// host once team_id is loaded.
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, err
	}

	host, err := svc.ds.Host(ctx, hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host")
	}

	// Permissions to read recovery lock passwords are exactly the same
	// as the ones required to read hosts.
	if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
		return nil, err
	}

	// Recovery lock is only supported on Apple Silicon macOS hosts
	if host.Platform != "darwin" || !strings.Contains(strings.ToLower(host.CPUType), "arm") {
		return nil, ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("host_id", "recovery lock is only available on Apple Silicon macOS hosts"), "check host platform and cpu type")
	}

	// Check that MDM is enabled
	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app config")
	}
	if !appConfig.MDM.EnabledAndConfigured {
		return nil, fleet.ErrMDMNotConfigured
	}

	password, err := svc.ds.GetHostRecoveryLockPassword(ctx, host.UUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host recovery lock password")
	}

	// we want to in most cases return the known password if applied on the device, even if another is in-flight.
	// the only scenario we don't want to return one, is when we don't have a password set at all (initial set in flight)
	if password.Password == nil {
		password.AutoRotateAt = nil
		return password, nil
	}

	// Create activity first. If this fails, we return an error before scheduling
	// rotation, ensuring we don't rotate passwords that were never returned to the user.
	if err := svc.NewActivity(
		ctx,
		authz.UserFromContext(ctx),
		fleet.ActivityTypeReadHostRecoveryLockPassword{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
		},
	); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "create activity for read host recovery lock password")
	}

	// early return before auto rotation, if the password is not verified or verifying, as we only rotate verified/verifying passwords.
	if password.Status == nil || (*password.Status != fleet.MDMDeliveryVerified && *password.Status != fleet.MDMDeliveryVerifying) {
		return password, nil
	}

	// Schedule auto-rotation by marking the password as viewed.
	// This sets auto_rotate_at to 1 hour from now.
	rotateAt, err := svc.ds.MarkRecoveryLockPasswordViewed(ctx, host.UUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "mark recovery lock password viewed")
	}
	if !rotateAt.IsZero() {
		password.AutoRotateAt = &rotateAt
	} else {
		// Rotation does not apply to this row's current state (e.g., it's
		// pending removal). Discard any stale auto_rotate_at loaded from the
		// DB — auto-rotation is gated on operation_type='install' and won't
		// actually fire, so reporting a rotation time would mislead the UI.
		password.AutoRotateAt = nil
	}

	return password, nil
}

func (svc *Service) RotateDiskEncryptionKey(ctx context.Context, hostID uint) error {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return err
	}
	host, err := svc.ds.Host(ctx, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host")
	}

	// Masked as not-found when the caller can't read the host's MDM commands, so
	// host IDs outside their visibility can't be probed.
	notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(hostID), "rotate disk encryption key")
	if err := svc.authz.AuthorizeOrNotFound(ctx, fleet.MDMCommandAuthz{TeamID: host.TeamID}, fleet.ActionRotateDiskEncryptionKey, notFoundErr); err != nil {
		return err
	}

	if host.FleetPlatform() != "darwin" {
		return &fleet.BadRequestError{Message: "Disk encryption key rotation is only supported on macOS hosts."}
	}
	if err := svc.VerifyMDMAppleConfigured(ctx); err != nil {
		return err
	}
	connected, err := svc.ds.IsHostConnectedToFleetMDM(ctx, host)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "checking if host is connected to Fleet MDM")
	}
	if !connected {
		return &fleet.BadRequestError{Message: "Host must be enrolled in Fleet MDM to rotate the disk encryption key."}
	}
	// A personal enrollment profile doesn't grant the access right the command needs.
	if host.MDM.EnrollmentStatus != nil && fleet.IsPersonalEnrollmentStatus(*host.MDM.EnrollmentStatus) {
		return &fleet.BadRequestError{Message: "Couldn't rotate disk encryption key. This command isn't available for personal hosts."}
	}

	// Escrow is the only required setting: FileVault may be turned on outside
	// Fleet, and the escrow payload is what makes the rotated key reach Fleet.
	diskEncryption, err := svc.ds.GetConfigEnableDiskEncryption(ctx, host.TeamID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get disk encryption config")
	}
	if !diskEncryption.MacOSEscrowEnabled {
		return fleet.NewUserMessageError(errors.New("Disk encryption key escrow is not turned on for this host's fleet."), http.StatusUnprocessableEntity)
	}

	key, err := svc.ds.GetHostDiskEncryptionKey(ctx, host.ID)
	switch {
	case fleet.IsNotFound(err):
		return fleet.NewUserMessageError(errors.New("Host does not have a disk encryption key to rotate."), http.StatusUnprocessableEntity)
	case err != nil:
		return ctxerr.Wrap(ctx, err, "get host disk encryption key")
	}
	if key.Base64Encrypted == "" {
		return fleet.NewUserMessageError(errors.New("Host does not have a disk encryption key to rotate."), http.StatusUnprocessableEntity)
	}

	alreadyInProgressErr := &fleet.ConflictError{Message: "Disk encryption key rotation is already in progress for this host."}
	if key.RotationCommandUUID != nil {
		inProgress, err := svc.ds.IsHostDiskEncryptionKeyRotationInProgress(ctx, host.ID, host.UUID, *key.RotationCommandUUID,
			fleet.DiskEncryptionKeyRotationStaleAfter)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "check pending disk encryption key rotation")
		}
		if inProgress {
			return alreadyInProgressErr
		}
		// The command is gone or finished without its result clearing the marker.
		// The clear applies only to this same stale marker, so if a concurrent
		// request replaced it first, this one conflicts.
		cleared, err := svc.ds.ClearStaleHostDiskEncryptionKeyRotationCommand(ctx, host.ID, *key.RotationCommandUUID,
			fleet.DiskEncryptionKeyRotationStaleAfter)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "clear stale disk encryption key rotation")
		}
		if !cleared {
			return alreadyInProgressErr
		}
	}

	// The current key is the command's unlock credential. If it no longer
	// decrypts despite the flag (the CA key changed), delivery fails and marks it
	// not decryptable, which prompts the end user to escrow a new one.
	if key.Decryptable == nil || !*key.Decryptable {
		return fleet.NewUserMessageError(errors.New("Couldn't rotate disk encryption key. The current key is not decryptable."), http.StatusUnprocessableEntity)
	}
	caCert, err := assets.X509Cert(ctx, svc.ds, fleet.MDMAssetCACert)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "load CA certificate for rotation reply")
	}

	cmdUUID := uuid.NewString()
	recorded, err := svc.ds.SetHostDiskEncryptionKeyRotationCommand(ctx, host.ID, cmdUUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "record pending disk encryption key rotation")
	}
	if !recorded {
		return alreadyInProgressErr
	}

	if err := svc.mdmAppleCommander.RotateFileVaultKey(ctx, host.UUID, cmdUUID, caCert.Raw); err != nil {
		// A push failure leaves the command enqueued for the next check-in, so the
		// rotation is still pending.
		if _, pushFailed := errors.AsType[*apple_mdm.NotificationFailedError](err); !pushFailed {
			if clearErr := svc.ds.ClearHostDiskEncryptionKeyRotationCommand(ctx, host.ID, cmdUUID); clearErr != nil {
				svc.logger.ErrorContext(ctx, "clear disk encryption key rotation after enqueue failure", "host_id", host.ID, "err", clearErr)
			}
			return ctxerr.Wrap(ctx, err, "enqueue RotateFileVaultKey command")
		}

		// if we queued it correctly, log the activity the device will eventually pick it up
		svc.logger.ErrorContext(ctx, "failed to notify device of disk encryption key rotation", "host_id", host.ID, "err", err)
	}

	if vc, ok := viewer.FromContext(ctx); ok {
		if err := svc.NewActivity(ctx, vc.User, fleet.ActivityTypeRotatedDiskEncryptionKey{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
		}); err != nil {
			return ctxerr.Wrap(ctx, err, "create activity for rotate disk encryption key")
		}
	}

	return nil
}

var (
	//go:embed embedded_scripts/windows_lock.ps1
	windowsLockScript []byte
	//go:embed embedded_scripts/windows_unlock.ps1
	windowsUnlockScript []byte
	//go:embed embedded_scripts/linux_lock.sh
	linuxLockScript []byte
	//go:embed embedded_scripts/linux_unlock.sh
	linuxUnlockScript []byte
	//go:embed embedded_scripts/linux_wipe.sh
	linuxWipeScript []byte
)

func (svc *Service) GetHostManagedAccountPassword(ctx context.Context, hostID uint) (*fleet.HostManagedLocalAccountPassword, error) {
	// First ensure the user has access to list hosts, then check the specific
	// host once team_id is loaded.
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return nil, err
	}
	host, err := svc.ds.HostLite(ctx, hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host lite")
	}
	if err := svc.authz.Authorize(ctx, host, fleet.ActionRead); err != nil {
		return nil, err
	}
	isWindows := fleet.IsWindowsPlatform(host.Platform)
	if !fleet.IsMacOSPlatform(host.Platform) && !isWindows {
		return nil, &fleet.BadRequestError{
			Message: "Host is not a macOS or Windows device.",
		}
	}

	acct, err := svc.ds.GetHostManagedLocalAccountStatus(ctx, host.UUID)
	if err != nil {
		if fleet.IsNotFound(err) {
			return nil, &fleet.BadRequestError{
				Message: "Host does not have a managed account.",
			}
		}
		return nil, ctxerr.Wrap(ctx, err, "get host managed account status")
	}
	if !acct.PasswordAvailable {
		return nil, &fleet.BadRequestError{
			Message: "Host's managed account password is not available.",
		}
	}

	pwd, err := svc.ds.GetHostManagedLocalAccountPassword(ctx, host.UUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host managed account password")
	}

	// Lets the modal render the pending-rotation banner on first open without a host-details refetch.
	pwd.PendingRotation = acct.PendingRotation

	// Log the activity before applying any view side-effects. If activity
	// creation fails the endpoint returns an error and the password is not
	// delivered, so we must not flip status/auto_rotate_at/initiated_by_fleet
	// (which could trigger an auto-rotation for a password the caller never
	// successfully received).
	if err := svc.NewActivity(ctx, authz.UserFromContext(ctx), fleet.ActivityTypeViewedManagedLocalAccount{
		HostID:          host.ID,
		HostDisplayName: host.DisplayName(),
	}); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "create viewed managed local account activity")
	}

	// Don't arm the timer over an in-flight rotation; the device is about to replace this password anyway.
	if acct.PendingRotation {
		return pwd, nil
	}

	// Start the auto-rotation timer (no-op for views inside the existing window)
	// and capture the resulting deadline. notFound here means a rotation is
	// currently in flight (pending_encrypted_password IS NOT NULL) — the
	// password is still readable and the in-flight rotation will refresh it, so
	// we leave AutoRotateAt nil and rely on PendingRotation for the UI signal.
	rotateAt, err := svc.ds.MarkManagedLocalAccountPasswordViewed(ctx, host.UUID)
	if err != nil && !fleet.IsNotFound(err) {
		return nil, ctxerr.Wrap(ctx, err, "mark managed local account password viewed")
	}
	if err == nil {
		pwd.AutoRotateAt = &rotateAt
	}

	return pwd, nil
}

// RotateManagedLocalAccountPassword rotates the managed local admin (`_fleetadmin`) password.
//
// On macOS a new password is staged as a pending rotation and sent with SetAutoAdminPassword, or deferred to the cron
// when account_uuid has not arrived yet. On Windows fleetd owns the password, so a rotation request is recorded on the
// host's MDM enrollment and the next orbit config check-in asks the device to re-provision.
//
// The user-actor activity is logged immediately on both paths; the cron must not re-log it. A rotation already in
// flight is rejected with 400 BadRequest.
func (svc *Service) RotateManagedLocalAccountPassword(ctx context.Context, hostID uint) error {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return authz.GitOpsHostListError(ctx, err)
	}
	host, err := svc.ds.HostLite(ctx, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host lite")
	}
	// Authorize again with team loaded now that we have the host's team_id.
	// Authorize as "execute mdm_command", which is the correct access
	// requirement. Mask the failure as not-found when the caller can't even
	// read the host's MDM commands, so host IDs outside their visibility can't
	// be probed.
	notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(hostID), "rotate managed local account password")
	if err := svc.authz.AuthorizeOrNotFound(ctx, fleet.MDMCommandAuthz{TeamID: host.TeamID}, fleet.ActionWrite, notFoundErr); err != nil {
		return authz.GitOpsMDMCommandError(ctx, host.TeamID, err)
	}
	isWindows := fleet.IsWindowsPlatform(host.Platform)
	if !fleet.IsMacOSPlatform(host.Platform) && !isWindows {
		return &fleet.BadRequestError{Message: "Host is not a macOS or Windows device."}
	}

	acct, err := svc.ds.GetHostManagedLocalAccountStatus(ctx, host.UUID)
	if err != nil {
		if fleet.IsNotFound(err) {
			return &fleet.BadRequestError{Message: "Host does not have a managed account."}
		}
		return ctxerr.Wrap(ctx, err, "get host managed account status")
	}
	if !acct.PasswordAvailable {
		return &fleet.BadRequestError{Message: "Couldn’t rotate managed local account password. Please try again."}
	}
	if acct.PendingRotation {
		return &fleet.BadRequestError{Message: "Managed local account password rotation is already in progress for this host."}
	}

	if isWindows {
		return svc.rotateWindowsManagedLocalAccountPassword(ctx, host)
	}

	accountUUID, err := svc.ds.GetManagedLocalAccountUUID(ctx, host.UUID)
	if err != nil && !fleet.IsNotFound(err) {
		return ctxerr.Wrap(ctx, err, "get managed local account uuid")
	}

	// Defer if UUID isn't yet captured. The activity is logged with the calling
	// user as actor at click time, and the cron will execute the rotation later
	// without re-logging because initiated_by_fleet=0 on this row.
	if accountUUID == nil || *accountUUID == "" {
		if err := svc.logRotateManagedLocalAccountActivity(ctx, host); err != nil {
			return err
		}
		if err := svc.ds.MarkManagedLocalAccountRotationDeferred(ctx, host.UUID); err != nil {
			return ctxerr.Wrap(ctx, err, "mark managed local account rotation deferred")
		}
		return nil
	}

	_, sendErr, rollbackErr := apple_mdm.EnqueueManagedLocalAccountRotation(ctx, svc.ds, svc.mdmAppleCommander, host.UUID, *accountUUID)
	if sendErr != nil {
		// Race against the cron: a rotation snuck in between our
		// PendingRotation check and Initiate.
		if errors.Is(sendErr, fleet.ErrManagedLocalAccountRotationPending) {
			return &fleet.BadRequestError{Message: "Cannot rotate managed local account password while an operation is pending."}
		}
		// A push failure leaves the command enqueued for the next check-in, so the
		// rotation is still pending.
		if _, pushFailed := errors.AsType[*apple_mdm.NotificationFailedError](sendErr); !pushFailed {
			// Persistence failure (or pre-Initiate failure): pending state has been
			// rolled back so the user can retry cleanly. Skip activity logging.
			if rollbackErr != nil {
				svc.logger.ErrorContext(ctx, "failed to clear managed local account pending rotation after enqueue error",
					"host_uuid", host.UUID, "err", rollbackErr)
			}
			return ctxerr.Wrap(ctx, sendErr, "rotate managed local account password")
		}
		svc.logger.ErrorContext(ctx, "failed to notify device of managed local account rotation", "host_id", host.ID, "err", sendErr)
	}

	return svc.logRotateManagedLocalAccountActivity(ctx, host)
}

// rotateWindowsManagedLocalAccountPassword records the request that the host's next orbit config check-in turns into
// a re-provision notification. The activity is logged at request time, as on macOS.
func (svc *Service) rotateWindowsManagedLocalAccountPassword(ctx context.Context, host *fleet.Host) error {
	switch err := svc.ds.InitiateWindowsManagedLocalAccountRotation(ctx, host.UUID); {
	case err == nil:
	case errors.Is(err, fleet.ErrManagedLocalAccountRotationPending):
		// Raced with the cron or another request between the PendingRotation check above and here.
		return &fleet.BadRequestError{Message: "Cannot rotate managed local account password while an operation is pending."}
	case fleet.IsNotFound(err):
		// The account row was checked above, so notFound here means no Windows MDM enrollment.
		return &fleet.BadRequestError{Message: "Host does not have MDM turned on."}
	case errors.Is(err, fleet.ErrManagedLocalAccountNotEligible):
		return &fleet.BadRequestError{Message: "Couldn’t rotate managed local account password. Please try again."}
	default:
		return ctxerr.Wrap(ctx, err, "initiate windows managed local account rotation")
	}

	return svc.logRotateManagedLocalAccountActivity(ctx, host)
}

func (svc *Service) logRotateManagedLocalAccountActivity(ctx context.Context, host *fleet.Host) error {
	vc, ok := viewer.FromContext(ctx)
	var actor *fleet.User
	if ok {
		actor = vc.User
	}
	if err := svc.NewActivity(ctx, actor, fleet.ActivityTypeRotatedManagedLocalAccountPassword{
		HostID:          host.ID,
		HostDisplayName: host.DisplayName(),
		FleetInitiated:  false,
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "create rotated managed local account activity")
	}
	return nil
}
