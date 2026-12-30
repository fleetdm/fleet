package service

import (
	"context"
	"errors"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
)

// TriggerCronSchedule attempts to trigger an ad-hoc run of the named cron schedule.
func (svc *Service) TriggerCronSchedule(ctx context.Context, name string) error {
	if err := svc.authz.Authorize(ctx, &fleet.CronSchedules{}, fleet.ActionWrite); err != nil {
		return err
	}
	return svc.cronSchedulesService.TriggerCronSchedule(ctx, name)
}

// TriggerPolicyMembershipCleanup starts the cleanup of the policy results that a policy change or delete invalidated.
// The change already requested the cleanup, so it is never lost, only delayed: if this fails, or a run already in
// progress has made its last pass over the pending requests, the schedule's periodic run does it. That conflict
// isn't an error.
func (svc *Service) TriggerPolicyMembershipCleanup(ctx context.Context) {
	svc.triggerAfterSave(ctx, fleet.CronPolicyMembershipCleanup)
}

// TriggerAppleMobileConditionalAccess requests an early run using the same lock
// and stored settings as the periodic Microsoft conditional access job.
func (svc *Service) TriggerAppleMobileConditionalAccess(ctx context.Context) {
	svc.triggerAfterSave(ctx, fleet.CronMicrosoftConditionalAccess)
}

// The change has already committed. If another run is busy or the trigger
// fails, the periodic schedule will pick up the change.
func (svc *Service) triggerAfterSave(ctx context.Context, name fleet.CronScheduleName) {
	err := svc.cronSchedulesService.TriggerCronSchedule(ctx, string(name))
	var conflict interface{ IsConflict() bool }
	if err == nil || errors.As(err, &conflict) {
		return
	}
	err = ctxerr.Wrap(ctx, err, "trigger "+string(name))
	svc.logger.ErrorContext(ctx, "trigger schedule after save", "schedule", name, "err", err)
	ctxerr.Handle(ctx, err)
}
