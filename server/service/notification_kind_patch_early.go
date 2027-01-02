package service

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	notifications_api "github.com/fleetdm/fleet/v4/server/notifications/api"
)

type patchDeadlineEarlyPayload struct {
	TargetUUID string    `json:"target_uuid"`
	Deadline   time.Time `json:"deadline"`
	TitleIDs   []uint    `json:"title_ids,omitempty"`
	Suppressed bool      `json:"suppressed,omitempty"`
}

func (svc *Service) patchNotificationReader(ctx context.Context) (notifications_api.NotificationReadService, error) {
	reader, ok := svc.notificationsSvc.(notifications_api.NotificationReadService)
	if !ok {
		return nil, ctxerr.New(ctx, "notifications service does not support reading notifications")
	}
	return reader, nil
}

func (svc *Service) ensureEarlyNotice(ctx context.Context, hostID uint, deadline, now time.Time) error {
	if deadline.Sub(now) < 2*time.Hour {
		return nil
	}
	target, err := svc.notificationsSvc.NotificationAwaitingDisplay(ctx, hostID, fleet.PatchDeadlineNotificationKind)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get early patch notice target")
	}
	if target == nil || target.NextAttemptAt == nil || !target.NextAttemptAt.Equal(deadline.Add(-time.Hour)) {
		return nil
	}
	apps, err := svc.ds.ListPatchNotificationApps(ctx, target.UUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list early patch notice apps")
	}
	reader, err := svc.patchNotificationReader(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get early patch notice reader")
	}
	rows, err := reader.ListHostNotifications(ctx, hostID, fleet.PatchDeadlineEarlyNotificationKind)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list early patch notices")
	}
	if len(unshownEarlyPatchApps(apps, rows, target.UUID)) == 0 {
		return nil
	}
	for _, row := range rows {
		var payload patchDeadlineEarlyPayload
		if err := json.Unmarshal(row.Payload, &payload); err != nil {
			return ctxerr.Wrap(ctx, err, "read early patch notice payload")
		}
		if payload.TargetUUID == target.UUID && row.DisplayedAt == nil &&
			(row.Status == notifications_api.EndUserNotificationPending || row.Status == notifications_api.EndUserNotificationDispatched) &&
			row.ExpiresAt != nil && row.ExpiresAt.After(now) {
			return nil
		}
	}
	payload, err := json.Marshal(patchDeadlineEarlyPayload{TargetUUID: target.UUID, Deadline: deadline.UTC()})
	if err != nil {
		return ctxerr.Wrap(ctx, err, "encode early patch notice payload")
	}
	expiresAt := now.Add(notifications_api.EndUserNotificationMaxLifetime)
	if cutoff := deadline.Add(-2 * time.Hour); cutoff.Before(expiresAt) {
		expiresAt = cutoff
	}
	_, err = svc.notificationsSvc.CreateNotification(ctx, &notifications_api.EndUserNotification{
		HostID: hostID, Kind: fleet.PatchDeadlineEarlyNotificationKind, Payload: payload,
		NextAttemptAt: &now, ExpiresAt: &expiresAt,
	})
	return ctxerr.Wrap(ctx, err, "create early patch notice")
}

func unshownEarlyPatchApps(apps []fleet.PatchNotificationAppDetail, rows []*notifications_api.EndUserNotification, targetUUID string) []fleet.PatchNotificationAppDetail {
	shown := make(map[uint]struct{})
	for _, row := range rows {
		var payload patchDeadlineEarlyPayload
		// Update now acts before fleetd reports the display, so an acted notice was shown without displayed_at.
		seen := row.DisplayedAt != nil || row.Status == notifications_api.EndUserNotificationActed
		if !seen || json.Unmarshal(row.Payload, &payload) != nil || payload.TargetUUID != targetUUID {
			continue
		}
		for _, id := range payload.TitleIDs {
			shown[id] = struct{}{}
		}
	}
	var unshown []fleet.PatchNotificationAppDetail
	for _, app := range apps {
		if _, ok := shown[app.SoftwareTitleID]; !ok {
			unshown = append(unshown, app)
		}
	}
	return unshown
}

type earlyPatchTargetNotFoundError struct{}

func (*earlyPatchTargetNotFoundError) Error() string    { return "patch deadline target not found" }
func (*earlyPatchTargetNotFoundError) IsNotFound() bool { return true }

func validEarlyPatchTarget(ctx context.Context, ds fleet.Datastore, notifications notifications_api.NotificationReadService, notification *notifications_api.EndUserNotification) (*notifications_api.EndUserNotification, []fleet.PatchNotificationAppDetail, error) {
	// A replica can lag the app that was just displayed.
	ctx = ctxdb.RequirePrimary(ctx, true)
	var payload patchDeadlineEarlyPayload
	if err := json.Unmarshal(notification.Payload, &payload); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "read early patch notice payload")
	}
	target, err := notifications.GetNotification(ctx, payload.TargetUUID)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "get early patch notice target")
	}
	if target == nil || target.HostID != notification.HostID || target.Kind != fleet.PatchDeadlineNotificationKind ||
		(target.Status != notifications_api.EndUserNotificationPending && target.Status != notifications_api.EndUserNotificationDispatched) ||
		target.ExpiresAt == nil || !target.ExpiresAt.After(time.Now()) {
		return nil, nil, &earlyPatchTargetNotFoundError{}
	}
	apps, err := ds.ListPatchNotificationApps(ctx, target.UUID)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "list early patch notice target apps")
	}
	if !slices.ContainsFunc(apps, func(app fleet.PatchNotificationAppDetail) bool { return !app.PolicyOptionChanged }) {
		return nil, nil, &earlyPatchTargetNotFoundError{}
	}
	return target, apps, nil
}

func (svc *Service) setEarlyPatchNotificationPayloadForDisplay(ctx context.Context, notification *notifications_api.EndUserNotification) (string, bool) {
	// The app list follows a prune, and a replica can miss a notice displayed moments ago.
	ctx = ctxdb.RequirePrimary(ctx, true)
	// Expiry leaves the script queued, so an offline host fetches it on reconnect.
	if earlyPatchNoticeClosed(notification) {
		return "The early patch notice expired, so Fleet didn't show it.", true
	}
	var payload patchDeadlineEarlyPayload
	if err := json.Unmarshal(notification.Payload, &payload); err != nil {
		return "Fleet couldn't read the early patch notice.", false
	}
	reader, err := svc.patchNotificationReader(ctx)
	if err != nil {
		svc.logger.ErrorContext(ctx, "failed to get the early patch notice reader", "notification_uuid", notification.UUID, "err", err)
		return "Fleet couldn't load the patch deadline.", false
	}
	target, _, err := validEarlyPatchTarget(ctx, svc.ds, reader, notification)
	if err != nil && !fleet.IsNotFound(err) {
		return "Fleet couldn't load the patch deadline.", false
	}
	suppress := target == nil || fleet.IsNotFound(err)
	var rows []*notifications_api.EndUserNotification
	if target != nil && !suppress {
		if rows, err = reader.ListHostNotifications(ctx, notification.HostID, fleet.PatchDeadlineEarlyNotificationKind); err != nil {
			return "Fleet couldn't load earlier patch notices.", false
		}
	}
	var keptUpdated []uint
	if target != nil && !suppress && notification.DisplayedAt == nil {
		payload.TitleIDs = nil
		var openTitleIDs []uint
		for _, row := range rows {
			var open patchDeadlineEarlyPayload
			if row.UUID != notification.UUID && row.ExpiresAt != nil && row.ExpiresAt.After(time.Now()) &&
				json.Unmarshal(row.Payload, &open) == nil && open.TargetUUID == target.UUID {
				openTitleIDs = append(openTitleIDs, open.TitleIDs...)
			}
		}
		if _, keptUpdated, err = svc.prunePatchNotificationApps(ctx, notification.HostID, target.UUID, openTitleIDs); err != nil {
			return "Fleet couldn't remove the apps that are already updated from the notification.", false
		}
		if target.NextAttemptAt == nil {
			suppress = true
		} else {
			payload.Deadline = target.NextAttemptAt.Add(time.Hour).UTC()
		}
	}
	if !suppress && (payload.Deadline.Sub(time.Now().UTC()) < 2*time.Hour) {
		suppress = true
	}
	if target != nil && !suppress {
		apps, err := svc.ds.ListPatchNotificationApps(ctx, target.UUID)
		if err != nil {
			return "Fleet couldn't load the apps for the patch deadline.", false
		}
		suppress = len(unshownEarlyPatchApps(apps, rows, target.UUID)) == 0
		if !suppress && len(payload.TitleIDs) == 0 {
			// A joining app triggers a fresh notice listing every app on this deadline that still needs updating.
			for _, app := range apps {
				if !slices.Contains(keptUpdated, app.SoftwareTitleID) {
					payload.TitleIDs = append(payload.TitleIDs, app.SoftwareTitleID)
				}
			}
			suppress = len(payload.TitleIDs) == 0
		}
	}
	payload.Suppressed = suppress
	encoded, err := json.Marshal(payload)
	if err != nil || svc.notificationsSvc.SetNotificationPayload(ctx, notification.UUID, encoded) != nil {
		return "Fleet couldn't record which apps this notice shows.", false
	}
	if suppress {
		return "The patch deadline no longer needs an early notice, so Fleet didn't show it.", true
	}
	return "", false
}

func earlyPatchNoticeClosed(notification *notifications_api.EndUserNotification) bool {
	return notification.Status != notifications_api.EndUserNotificationPending && notification.Status != notifications_api.EndUserNotificationDispatched
}

func earlyPatchApps(apps []fleet.PatchNotificationAppDetail, titleIDs []uint) []fleet.PatchNotificationAppDetail {
	var selected []fleet.PatchNotificationAppDetail
	for _, app := range apps {
		if slices.Contains(titleIDs, app.SoftwareTitleID) {
			selected = append(selected, app)
		}
	}
	return selected
}

func (k *patchNotificationKind) renderEarlyView(ctx context.Context, notification *notifications_api.EndUserNotification, installsQueued bool) (*notifications_api.NotificationView, error) {
	ctx = ctxdb.RequirePrimary(ctx, true)
	target, apps, err := validEarlyPatchTarget(ctx, k.ds, k.notificationSvc, notification)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "render early patch notice")
	}
	var payload patchDeadlineEarlyPayload
	if err := json.Unmarshal(notification.Payload, &payload); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "read early patch notice payload")
	}
	apps = earlyPatchApps(apps, payload.TitleIDs)
	titleIDs := make([]uint, 0, len(apps))
	for _, app := range apps {
		titleIDs = append(titleIDs, app.SoftwareTitleID)
	}
	versions, err := k.ds.ListSoftwareTitleVersionsForHosts(ctx, []uint{notification.HostID}, titleIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list early patch notice software versions")
	}
	if installsQueued {
		// Update now queues nothing for these, so they show as updated rather than installing.
		_, _, updatedInInventory := splitUpdatedPatchNotificationApps(notification.HostID, apps, installedVersionsByTitle(versions), nil)
		for i := range apps {
			if slices.Contains(updatedInInventory, apps[i].SoftwareTitleID) {
				apps[i].UpdatedInInventory = true
			}
		}
	}
	if len(apps) == 0 {
		if err := k.notificationSvc.SetNotificationStatus(ctx, notification.UUID, notifications_api.EndUserNotificationFailed,
			new(notifications_api.EndUserNotificationReasonNothingToShow), []string{notifications_api.EndUserNotificationPending, notifications_api.EndUserNotificationDispatched}); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "render early patch notice")
		}
		return nil, ctxerr.Errorf(ctx, "patch notification %s lists no apps", notification.UUID)
	}
	config, err := k.ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app config for early patch notice")
	}
	token, err := k.ds.GetDeviceAuthTokenIfFresh(ctx, notification.HostID, hostDeviceAuthTokenTTL)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "render early patch notice")
	}
	var statuses map[uint]fleet.SoftwareInstallerStatus
	if installsQueued {
		statuses, err = k.ds.ListPatchNotificationAppInstallStatuses(ctx, target.UUID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "list early patch notice app install statuses")
		}
	}
	items := patchNotificationItems(apps, statuses, token, installsQueued)
	for i := range items {
		// The early notice's design says Installing..., while the 1-hour notice keeps Updating...
		if items[i].InstallStatus == string(fleet.SoftwareInstallPending) {
			items[i].Status = "Installing..."
		}
	}
	actions := []notifications_api.NotificationAction{{ID: patchNotificationActionDismiss, Label: "Hide"}}
	if !installsQueued {
		actions = []notifications_api.NotificationAction{{ID: patchNotificationActionRemind, Label: "Remind me later"}, {ID: patchNotificationActionUpdateNow, Label: "Update now"}}
	}
	return &notifications_api.NotificationView{
		UUID: notification.UUID, Title: "Save your work", Description: "", Items: items, Actions: actions, InstallAt: &payload.Deadline,
		OrgLogoURLLightMode: fleet.AbsolutizeLogoURL(config.OrgInfo.OrgLogoURLLightMode, config.ServerSettings.ServerURL),
		OrgLogoURLDarkMode:  fleet.AbsolutizeLogoURL(config.OrgInfo.OrgLogoURLDarkMode, config.ServerSettings.ServerURL),
	}, nil
}

func (k *patchNotificationKind) updateEarlyNow(ctx context.Context, notification *notifications_api.EndUserNotification) (*notifications_api.NotificationView, error) {
	if notification.Status != notifications_api.EndUserNotificationPending && notification.Status != notifications_api.EndUserNotificationDispatched {
		return nil, nil
	}
	if _, _, err := validEarlyPatchTarget(ctx, k.ds, k.notificationSvc, notification); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "validate early patch notice target before updating")
	}
	var payload patchDeadlineEarlyPayload
	if err := json.Unmarshal(notification.Payload, &payload); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "read early patch notice payload before updating")
	}
	claimed, err := k.notificationSvc.ActOnNotification(ctx, notification.UUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "act on early patch notice")
	}
	if !claimed {
		return k.renderEarlyView(ctx, notification, true)
	}
	err = k.ds.WithHostLock(ctx, notification.HostID, func(ctx context.Context) error {
		// A fleet transfer can commit between the check above and this lock, so read the apps again.
		_, current, err := validEarlyPatchTarget(ctx, k.ds, k.notificationSvc, notification)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "validate early patch notice target under host lock")
		}
		apps := earlyPatchApps(current, payload.TitleIDs)
		titleIDs := make([]uint, 0, len(apps))
		for _, app := range apps {
			titleIDs = append(titleIDs, app.SoftwareTitleID)
		}
		versions, err := k.ds.ListSoftwareTitleVersionsForHosts(ctx, []uint{notification.HostID}, titleIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "list early patch notice software versions before updating")
		}
		installs, err := k.ds.ListLastTitleInstallDataForHosts(ctx, []uint{notification.HostID}, titleIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "list early patch notice installs before updating")
		}
		// Queue only the apps renderEarlyView still lists.
		remaining, _, _ := splitUpdatedPatchNotificationApps(notification.HostID, apps, installedVersionsByTitle(versions), installs)
		_, err = k.queuePatchNotificationInstalls(ctx, payload.TargetUUID, notification.HostID, remaining, installs, false)
		return ctxerr.Wrap(ctx, err, "queue early patch notice installs")
	})
	if err != nil {
		// The next press skips the installs this one queued, because the install history reports them as pending.
		k.putPatchNotificationBack(ctx, notification)
		return nil, ctxerr.Wrap(ctx, err, "update early patch notice apps under host lock")
	}
	return k.renderEarlyView(ctx, notification, true)
}

func (k *patchNotificationKind) onEarlyOutcome(ctx context.Context, notification *notifications_api.EndUserNotification, outcome notifications_api.NotificationOutcome) error {
	var payload patchDeadlineEarlyPayload
	if err := json.Unmarshal(notification.Payload, &payload); err != nil {
		return ctxerr.Wrap(ctx, err, "read early patch notice payload")
	}
	if payload.Suppressed || (!outcome.Displayed && (earlyPatchNoticeClosed(notification) ||
		(notification.LastExitCode != nil && *notification.LastExitCode == outcome.ExitCode))) {
		return nil
	}
	_, apps, err := validEarlyPatchTarget(ctx, k.ds, k.notificationSvc, notification)
	if fleet.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return ctxerr.Wrap(ctx, err, "record early patch notice outcome")
	}
	if len(payload.TitleIDs) > 0 || outcome.Displayed {
		apps = earlyPatchApps(apps, payload.TitleIDs)
	}
	host, err := k.ds.HostLiteByID(ctx, notification.HostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "record early patch notice outcome")
	}
	activity := fleet.ActivityTypeNotifiedEndUserBeforePatching{
		HostID: notification.HostID, HostDisplayName: host.DisplayName(), PatchNotificationUUID: payload.TargetUUID,
		SoftwareTitles: []string{}, Software: []fleet.NotifySoftwareTitle{}, PolicyIDs: []uint{},
		Status: "failed", ScriptExecutionID: outcome.ExecutionID, ExitCode: &outcome.ExitCode,
	}
	if outcome.Displayed {
		activity.Status = "success"
	}
	activity.InstallAt = &payload.Deadline
	for _, app := range apps {
		activity.SoftwareTitles = append(activity.SoftwareTitles, app.Name)
		activity.Software = append(activity.Software, fleet.NotifySoftwareTitle{Title: app.Name, TitleID: app.SoftwareTitleID, DisplayName: app.DisplayNameOverride})
		if app.PolicyID != nil {
			activity.PolicyIDs = append(activity.PolicyIDs, *app.PolicyID)
		}
	}
	return ctxerr.Wrap(ctx, k.activities.NewActivity(ctx, nil, activity), "create early patch notice activity")
}
