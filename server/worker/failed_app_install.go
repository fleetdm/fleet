package worker

import (
	"context"
	"encoding/json"
	"log/slog"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
)

// FailedAppInstall records the outcome of an App Store or in-house app install that Fleet failed when the host's queue reached
// it. The datastore that fails the install can't create activities.
type FailedAppInstall struct {
	Datastore      fleet.Datastore
	Log            *slog.Logger
	NewActivitySvc activity_api.NewActivityService
}

func (f *FailedAppInstall) Name() string {
	return fleet.FailedAppInstallJobName
}

func (f *FailedAppInstall) Run(ctx context.Context, argsJSON json.RawMessage) error {
	var args fleet.FailedAppInstallJobArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return ctxerr.Wrap(ctx, err, "unmarshal args")
	}

	// This never has to cancel the rest of the setup experience: that is only for macOS and Windows, and only iOS, iPadOS and
	// tvOS installs have a configuration.
	if _, err := f.Datastore.MaybeUpdateSetupExperienceVPPStatus(ctx, args.HostUUID, args.CommandUUID,
		fleet.SetupExperienceStatusFailure); err != nil {
		return ctxerr.Wrap(ctx, err, "update setup experience status of failed app install")
	}

	user, act, err := f.activity(ctx, args)
	switch {
	case fleet.IsNotFound(err) || (err == nil && act == nil):
		// The install was deleted since.
		return nil
	case err != nil:
		return ctxerr.Wrap(ctx, err, "get activity data of failed app install")
	}
	var actUser *activity_api.User
	if user != nil {
		actUser = &activity_api.User{ID: user.ID, Name: user.Name, Email: user.Email, Deleted: user.Deleted}
	}
	if err := f.NewActivitySvc.NewActivity(ctx, actUser, act); err != nil {
		return ctxerr.Wrap(ctx, err, "create activity for failed app install")
	}
	f.Log.InfoContext(ctx, "recorded app install that failed before it was sent to the host",
		"host_uuid", args.HostUUID, "command_uuid", args.CommandUUID, "reason", args.FailureReason)
	return nil
}

func (f *FailedAppInstall) activity(ctx context.Context, args fleet.FailedAppInstallJobArgs) (*fleet.User, fleet.ActivityDetails, error) {
	result := &mdm.CommandResults{CommandUUID: args.CommandUUID, Status: fleet.MDMAppleStatusError}
	if args.InHouse {
		user, act, err := f.Datastore.GetPastActivityDataForInHouseAppInstall(ctx, result)
		if err != nil || act == nil {
			return nil, nil, err
		}
		act.FromSetupExperience = args.FromSetupExperience
		act.FailureReason = args.FailureReason
		return user, act, nil
	}

	user, act, err := f.Datastore.GetPastActivityDataForVPPAppInstall(ctx, result)
	if err != nil || act == nil {
		return nil, nil, err
	}
	act.FromSetupExperience = args.FromSetupExperience
	act.FromAutoUpdate = args.FromAutoUpdate
	act.FromConfigurationResend = args.FromConfigurationResend
	act.FailureReason = args.FailureReason
	return user, act, nil
}
