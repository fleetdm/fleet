package service

import (
	"context"

	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
)

func (svc *Service) CancelWindowsZeroTouch(ctx context.Context, hostID uint) error {
	if err := svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList); err != nil {
		return authz.GitOpsHostListError(ctx, err)
	}
	host, err := svc.ds.HostLite(ctx, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host")
	}
	// The same access as locking the host: both change what the end user can do at the device. Masked as not found when
	// the caller can't see the host's MDM commands, so host IDs outside their visibility can't be probed.
	notFoundErr := ctxerr.Wrap(ctx, common_mysql.NotFound("Host").WithID(hostID), "cancel windows zero-touch")
	if err := svc.authz.AuthorizeOrNotFound(ctx, fleet.MDMCommandAuthz{TeamID: host.TeamID}, fleet.ActionWrite, notFoundErr); err != nil {
		return authz.GitOpsMDMCommandError(ctx, host.TeamID, err)
	}

	canceled, err := svc.ds.SetWindowsZeroTouchHostStatus(ctx, host.ID, fleet.WindowsZeroTouchCanceled)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "cancel windows zero-touch hold")
	}
	if !canceled {
		return &fleet.BadRequestError{Message: "This host isn't being set up at the Windows sign-in screen."}
	}

	if err := svc.NewActivity(ctx, authz.UserFromContext(ctx), fleet.ActivityTypeCanceledWindowsZeroTouch{
		HostID:          host.ID,
		HostDisplayName: host.DisplayName(),
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "create activity for canceled windows zero-touch")
	}
	return nil
}
