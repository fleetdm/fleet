package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server"
	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	notifications_api "github.com/fleetdm/fleet/v4/server/notifications/api"
	"github.com/fleetdm/fleet/v4/server/ptr"
)

const (
	patchNotificationActionUpdateNow = "update_now"
	patchNotificationActionRemind    = "remind"
	patchNotificationActionDismiss   = "dismiss"
)

const (
	patchNotificationFirstNoticeBefore = time.Hour
	patchNotificationReminderBefore    = 5 * time.Minute

	// how many due patch notifications one cron pass reads
	duePatchNotificationBatchSize = 500
)

// Which of the two notices the host displays, set when orbit fetches the notification script.
var (
	patchNotificationFirstNoticePayload = json.RawMessage(`{"reminder":false}`)
	patchNotificationReminderPayload    = json.RawMessage(`{"reminder":true}`)
)

func shouldNotificationBeReminder(patchNotification *fleet.PatchNotification, now time.Time) bool {
	if patchNotification == nil || patchNotification.InstallAt == nil {
		return false
	}
	// If the deadline is more than 5 minutes away, the notification should be the 1 hour notice.
	if patchNotification.InstallAt.Sub(now) > patchNotificationReminderBefore {
		return false
	}
	// If the deadline has not passed and is within 5 minutes, the notification should be the 5 minute reminder.
	if now.Before(*patchNotification.InstallAt) {
		return true
	}
	// If the deadline has passed, the host ran the script late, so the notification should be the 1 hour notice.
	return false
}

// setPatchNotificationPayloadForDisplay readies a notification for the notice its script is about to
// show. nothingToShow means every app was already updated: the caller records failureMessage as the
// script's result, so the script never runs, then calls failPatchNotificationWithNothingToShow.
func (svc *Service) setPatchNotificationPayloadForDisplay(ctx context.Context, hostID uint, notificationUUID string) (failureMessage string, nothingToShow bool) {
	reader, err := svc.patchNotificationReader(ctx)
	if err != nil {
		svc.logger.ErrorContext(ctx, "failed to get the notification reader", "notification_uuid", notificationUUID, "err", err)
		return "Fleet couldn't load the notification this script belongs to.", false
	}
	notification, err := reader.GetNotification(ctx, notificationUUID)
	if err != nil {
		svc.logger.ErrorContext(ctx, "failed to get the notification a script belongs to", "notification_uuid", notificationUUID, "err", err)
		return "Fleet couldn't load the notification this script belongs to.", false
	}
	if notification.Kind == fleet.PatchDeadlineEarlyNotificationKind {
		return svc.setEarlyPatchNotificationPayloadForDisplay(ctx, notification)
	}
	patchNotification, err := svc.ds.GetPatchNotification(ctx, notificationUUID)
	if err != nil {
		svc.logger.ErrorContext(ctx, "failed to get the patch notification a script belongs to", "notification_uuid", notificationUUID, "err", err)
		return "Fleet couldn't load the notification this script belongs to.", false
	}
	if patchNotification == nil {
		return "", false
	}

	payload := patchNotificationFirstNoticePayload
	if shouldNotificationBeReminder(patchNotification, time.Now().UTC()) {
		payload = patchNotificationReminderPayload
	} else {
		remaining, _, err := svc.prunePatchNotificationApps(ctx, hostID, notificationUUID, nil)
		if err != nil {
			svc.logger.ErrorContext(ctx, "failed to prune the apps a patch notification no longer needs to update", "notification_uuid", notificationUUID, "err", err)
			return "Fleet couldn't remove the apps that are already updated from the notification.", false
		}
		// Running the script would open a toast that can't render and exit 31, which reads as a
		// failed notification for apps that were already updated.
		if remaining == 0 {
			return "Every app in the notification is already updated, so Fleet didn't show it.", true
		}
	}
	err = svc.notificationsSvc.SetNotificationPayload(ctx, notificationUUID, payload)
	if err != nil {
		svc.logger.ErrorContext(ctx, "failed to set the patch notification payload", "notification_uuid", notificationUUID, "err", err)
		return "Fleet couldn't record which notice this script shows.", false
	}
	return "", false
}

// failPatchNotificationWithNothingToShow runs after the script's stand-in result is recorded, since
// recording it puts the notification back in the queue under the stand-in exit code's reason.
func (svc *Service) failPatchNotificationWithNothingToShow(ctx context.Context, notificationUUID string) error {
	return ctxerr.Wrap(ctx, svc.ds.FailPatchNotificationWithNoApps(ctx, notificationUUID), "fail patch notification with nothing to show")
}

// A notification can wait days for its 1 hour notice, so remove apps the host updated in the
// meantime before the notice names them. Returns how many apps are left.
// keepTitleIDs stay even when updated, because an open early notice renders its apps from this notification. The
// updated ones it keeps are returned.
func (svc *Service) prunePatchNotificationApps(ctx context.Context, hostID uint, notificationUUID string, keepTitleIDs []uint) (int, []uint, error) {
	appsByNotification, err := svc.ds.ListPatchNotificationAppsForNotifications(ctx, []string{notificationUUID})
	if err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "list patch notification apps")
	}
	apps := appsByNotification[notificationUUID]
	if len(apps) == 0 {
		return 0, nil, nil
	}

	softwareTitleIDs := make([]uint, 0, len(apps))
	for _, app := range apps {
		softwareTitleIDs = append(softwareTitleIDs, app.SoftwareTitleID)
	}
	versions, err := svc.ds.ListSoftwareTitleVersionsForHosts(ctx, []uint{hostID}, softwareTitleIDs)
	if err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "list host software versions")
	}
	installsByTitle, err := svc.ds.ListLastTitleInstallDataForHosts(ctx, []uint{hostID}, softwareTitleIDs)
	if err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "list host last title install data")
	}

	remaining, updatedTitleIDs, _ := splitUpdatedPatchNotificationApps(hostID, apps, installedVersionsByTitle(versions), installsByTitle)
	var kept, deleted []uint
	for _, id := range updatedTitleIDs {
		if slices.Contains(keepTitleIDs, id) {
			kept = append(kept, id)
		} else {
			deleted = append(deleted, id)
		}
	}
	if len(deleted) > 0 {
		if err := svc.ds.DeletePatchNotificationApps(ctx, notificationUUID, deleted); err != nil {
			return 0, nil, ctxerr.Wrap(ctx, err, "delete patch notification apps that no longer need updating")
		}
	}
	return len(remaining), kept, nil
}

func patchNotificationIsReminder(payload json.RawMessage) (bool, error) {
	var decoded struct {
		Reminder bool `json:"reminder"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return false, err
	}
	return decoded.Reminder, nil
}

type patchNotificationActivityWriter interface {
	NewActivity(ctx context.Context, user *fleet.User, activity activity_api.ActivityDetails) error
}

// The patch kind doesn't own the notifications table, so delaying and acting on
// a notification go through the notifications context's service.
type patchNotificationService interface {
	notifications_api.DelayNotificationService
	notifications_api.NotificationReadService
	notifications_api.ActOnNotificationService
	notifications_api.SetNotificationStatusService
}

type patchNotificationKind struct {
	name            string
	ds              fleet.Datastore
	activities      patchNotificationActivityWriter
	notificationSvc patchNotificationService
	logger          *slog.Logger
}

type PatchNotificationKind interface {
	notifications_api.NotificationKind
	RemindAndInstallDuePatches(ctx context.Context) error
}

func NewPatchNotificationKind(
	name string,
	ds fleet.Datastore,
	activities patchNotificationActivityWriter,
	notificationSvc patchNotificationService,
	logger *slog.Logger,
) PatchNotificationKind {
	return &patchNotificationKind{
		name:            name,
		ds:              ds,
		activities:      activities,
		notificationSvc: notificationSvc,
		logger:          logger,
	}
}

func (k *patchNotificationKind) Name() string {
	return k.name
}

// nextPatchDeadline returns the first deadline whose 1 hour notice is still after now, in UTC.
// It returns false when days is empty.
func nextPatchDeadline(now time.Time, loc *time.Location, days []string, hour, minute int) (time.Time, bool) {
	local := now.In(loc)
	// 0 through 8 so a deadline a week out is a candidate when the nearest is too close. That can be
	// tomorrow's when the 1 hour notice falls before midnight.
	// Noon keeps a midnight DST gap from moving the day back.
	for i := 0; i <= 8; i++ {
		day := time.Date(local.Year(), local.Month(), local.Day()+i, 12, 0, 0, 0, loc)
		if !slices.Contains(days, strings.ToLower(day.Weekday().String())) {
			continue
		}
		deadline := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, loc)
		if deadline.Add(-patchNotificationFirstNoticeBefore).After(now) {
			return deadline.UTC(), true
		}
	}
	return time.Time{}, false
}

func (svc *Service) createPatchNotificationForEndUser(ctx context.Context, host *fleet.Host, install *fleet.HostSoftwareInstallerResult) error {
	if install.SoftwareTitleID == nil {
		svc.logger.InfoContext(ctx, "not notifying about a skipped patch for software with no title",
			"host_id", host.ID, "install_uuid", install.InstallUUID)
		return nil
	}

	// Orbit authenticates the host from a replica or the host cache, either of which can still show the fleet
	// it just left, so use the fleet read with the result.
	hostTeamID := ptr.ValOrZero(install.HostTeamID)

	// an install queued before a transfer can still skip after it
	if install.InstallerGlobalOrTeamID != nil && *install.InstallerGlobalOrTeamID != hostTeamID {
		svc.logger.InfoContext(ctx, "not notifying about a skipped patch whose installer is outside the host's fleet",
			"host_id", host.ID, "install_uuid", install.InstallUUID, "software_installer_id", ptr.ValOrZero(install.SoftwareInstallerID))
		return nil
	}

	kind := fleet.PatchNotificationKind
	var nextAttemptAt *time.Time
	if install.PatchDeadline {
		kind = fleet.PatchDeadlineNotificationKind
		if host.TimeZone == nil || *host.TimeZone == "" {
			svc.logger.DebugContext(ctx, "not scheduling patch deadline, host timezone unknown",
				"host_id", host.ID, "install_uuid", install.InstallUUID)
			return nil
		}
		loc, err := time.LoadLocation(*host.TimeZone)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "load host timezone")
		}
		settings, err := svc.ds.GetPatchDeadlineSettings(ctx, hostTeamID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get patch deadline settings")
		}
		hour, minute, err := parseHHMM(settings.Time)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "parse patch deadline time")
		}
		deadline, ok := nextPatchDeadline(time.Now().UTC(), loc, settings.Days, hour, minute)
		if !ok {
			return nil
		}
		firstNotice := deadline.Add(-patchNotificationFirstNoticeBefore)
		nextAttemptAt = &firstNotice
	}

	if nextAttemptAt != nil {
		return svc.ds.WithHostLock(ctx, host.ID, func(ctx context.Context) error {
			// Re-skips move undispatched rows after a timezone or settings change.
			if err := svc.notificationsSvc.RescheduleNotificationsAwaitingDispatch(ctx, host.ID, kind,
				*nextAttemptAt, nextAttemptAt.Add(notifications_api.EndUserNotificationMaxLifetime)); err != nil {
				return ctxerr.Wrap(ctx, err, "reschedule patch deadline notifications")
			}

			if err := svc.createOrJoinPatchNotification(ctx, host, install, kind, nextAttemptAt); err != nil {
				return err
			}
			return svc.ensureEarlyNotice(ctx, host.ID, nextAttemptAt.Add(patchNotificationFirstNoticeBefore), time.Now().UTC())
		})
	}
	return svc.createOrJoinPatchNotification(ctx, host, install, kind, nextAttemptAt)
}

func (svc *Service) createOrJoinPatchNotification(ctx context.Context, host *fleet.Host, install *fleet.HostSoftwareInstallerResult, kind string, nextAttemptAt *time.Time) error {
	exists, err := svc.ds.PatchNotificationExistsForApp(ctx, host.ID, *install.SoftwareTitleID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "check whether a patch notification exists for this app")
	}
	if exists {
		return nil
	}

	// Leave the app to the install already queued for it. The reported install's own queue row is
	// deleted by the time its result is recorded, so a pending install here is a different one, and
	// the title is the scope because one title can have an install queued against another installer.
	installsByTitle, err := svc.ds.ListLastTitleInstallDataForHosts(ctx, []uint{host.ID}, []uint{*install.SoftwareTitleID})
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list host last title install data for a skipped patch")
	}
	titleKey := fleet.HostSoftwareTitleKey{HostID: host.ID, SoftwareTitleID: *install.SoftwareTitleID}
	// an install carrying override_pre_install_query skips while the app is open, so it patches nothing
	installPending := slices.ContainsFunc(installsByTitle[titleKey], func(queued *fleet.HostLastInstallData) bool {
		return queued.Status != nil && *queued.Status == fleet.SoftwareInstallPending && !queued.OverridePreInstallQuery
	})
	if installPending {
		svc.logger.InfoContext(ctx, "not notifying about a skipped patch whose app already has an install queued",
			"host_id", host.ID, "install_uuid", install.InstallUUID, "software_title_id", *install.SoftwareTitleID)
		return nil
	}

	awaiting, err := svc.notificationsSvc.NotificationAwaitingDisplay(ctx, host.ID, kind)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get patch notification awaiting first dispatch for host")
	}
	// A deadline skip joins only a row scheduled for the same notice time.
	if awaiting != nil && nextAttemptAt != nil &&
		(awaiting.NextAttemptAt == nil || !awaiting.NextAttemptAt.Equal(*nextAttemptAt)) {
		awaiting = nil
	}
	if awaiting != nil {
		// Create a new notification rather than join one whose next toast is the 5 minute reminder.
		patchNotification, err := svc.ds.GetPatchNotification(ctx, awaiting.UUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get patch notification")
		}
		if shouldNotificationBeReminder(patchNotification, time.Now().UTC()) {
			awaiting = nil
		}
	}

	var notificationUUID string
	if awaiting != nil {
		notificationUUID = awaiting.UUID
	} else {
		expiresAt := time.Now().UTC().Add(notifications_api.EndUserNotificationMaxLifetime)
		if nextAttemptAt != nil {
			expiresAt = nextAttemptAt.Add(notifications_api.EndUserNotificationMaxLifetime)
		}

		created, err := svc.notificationsSvc.CreateNotification(ctx, &notifications_api.EndUserNotification{
			HostID:        host.ID,
			Kind:          kind,
			Payload:       patchNotificationFirstNoticePayload,
			NextAttemptAt: nextAttemptAt,
			ExpiresAt:     &expiresAt,
		})
		if err != nil {
			return ctxerr.Wrap(ctx, err, "create patch notification")
		}
		notificationUUID = created.UUID
	}

	if awaiting == nil {
		if err := svc.ds.NewPatchNotification(ctx, notificationUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "create patch notification record")
		}
	}

	// The app row goes last because it is what stops a later skip starting over: once it exists,
	// PatchNotificationExistsForApp returns true and this function returns early. Anything written
	// after it that failed would stay missing for the life of the notification. A notification left
	// with no apps is safe by comparison, since it is failed before display and the policy opens a new one.
	if err := svc.ds.AddPatchNotificationApp(ctx, notificationUUID, fleet.PatchNotificationApp{
		PolicyID:            install.PolicyID,
		SoftwareTitleID:     *install.SoftwareTitleID,
		SoftwareInstallerID: install.SoftwareInstallerID,
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "add patch notification app")
	}
	return nil
}

func (k *patchNotificationKind) Render(ctx context.Context, notification *notifications_api.EndUserNotification) (*notifications_api.NotificationView, error) {
	return k.renderView(ctx, notification, notification.Status == notifications_api.EndUserNotificationActed)
}

// installsQueued is passed in rather than read, so an action that just queued
// the installs can build the view it returns without reading its own write back.
func (k *patchNotificationKind) renderView(ctx context.Context, notification *notifications_api.EndUserNotification, installsQueued bool) (*notifications_api.NotificationView, error) {
	if k.name == fleet.PatchDeadlineEarlyNotificationKind {
		return k.renderEarlyView(ctx, notification, installsQueued)
	}
	apps, err := k.ds.ListPatchNotificationApps(ctx, notification.UUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list patch notification apps")
	}
	// Fail the notification because it has no apps to display, so Fleet stops sending it.
	if len(apps) == 0 {
		err = k.notificationSvc.SetNotificationStatus(ctx, notification.UUID,
			notifications_api.EndUserNotificationFailed,
			new(notifications_api.EndUserNotificationReasonNothingToShow),
			[]string{notifications_api.EndUserNotificationPending, notifications_api.EndUserNotificationDispatched})
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "fail patch notification with no apps")
		}
		return nil, ctxerr.Errorf(ctx, "patch notification %s lists no apps", notification.UUID)
	}

	appConfig, err := k.ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app config for patch notification")
	}

	// The request already authenticated with a token this host updated in the
	// last hour, and that is the same row this reads.
	deviceToken, err := k.ds.GetDeviceAuthTokenIfFresh(ctx, notification.HostID, hostDeviceAuthTokenTTL)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get device auth token for patch notification")
	}

	reminder, err := patchNotificationIsReminder(notification.Payload)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "read patch notification payload")
	}

	// Read each app's own install so an item shows where that install got to, not the notification's single acted flag.
	// Skip it until the installs are out, because nothing has been queued to report before then.
	var installStatusesByTitle map[uint]fleet.SoftwareInstallerStatus
	if installsQueued {
		installStatusesByTitle, err = k.ds.ListPatchNotificationAppInstallStatuses(ctx, notification.UUID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "list patch notification app install statuses")
		}
	}

	items := patchNotificationItems(apps, installStatusesByTitle, deviceToken, installsQueued)

	description := "These apps will close and update in **1 hour**."
	switch {
	case reminder && len(items) == 1:
		description = "This app will close and update in **5 minutes**."
	case reminder:
		description = "These apps will close and update in **5 minutes**."
	case len(items) == 1:
		description = "This app will close and update in **1 hour**."
	}

	hide := notifications_api.NotificationAction{ID: patchNotificationActionDismiss, Label: "Hide"}
	actions := []notifications_api.NotificationAction{hide}
	if !installsQueued {
		secondary := notifications_api.NotificationAction{ID: patchNotificationActionRemind, Label: "Remind me 5 minutes before"}
		if reminder {
			secondary = hide
		}
		actions = []notifications_api.NotificationAction{
			secondary,
			{ID: patchNotificationActionUpdateNow, Label: "Update now"},
		}
	}

	serverURL := appConfig.ServerSettings.ServerURL

	patchNotification, err := k.ds.GetPatchNotification(ctx, notification.UUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get patch notification")
	}
	var installAt *time.Time
	if patchNotification != nil {
		installAt = patchNotification.InstallAt
	}

	return &notifications_api.NotificationView{
		UUID:                notification.UUID,
		OrgLogoURLLightMode: fleet.AbsolutizeLogoURL(appConfig.OrgInfo.OrgLogoURLLightMode, serverURL),
		OrgLogoURLDarkMode:  fleet.AbsolutizeLogoURL(appConfig.OrgInfo.OrgLogoURLDarkMode, serverURL),
		Title:               "Save your work",
		Description:         description,
		Items:               items,
		Actions:             actions,
		InstallAt:           installAt,
	}, nil
}

func patchNotificationItems(apps []fleet.PatchNotificationAppDetail, installStatusesByTitle map[uint]fleet.SoftwareInstallerStatus, deviceToken string, installsQueued bool) []notifications_api.NotificationItem {
	items := make([]notifications_api.NotificationItem, 0, len(apps))
	for _, app := range apps {
		item := notifications_api.NotificationItem{
			SoftwareTitleID: app.SoftwareTitleID,
			Name:            app.Name,
			DisplayName:     app.DisplayName,
		}
		if app.HasIcon {
			icon := fleet.SoftwareTitleIcon{SoftwareTitleID: app.SoftwareTitleID}
			iconURL := icon.IconUrlWithDeviceToken(deviceToken)
			item.IconURL = &iconURL
		}
		// an app whose policy changed patch option is never installed, so it shows no progress
		if installsQueued && !app.PolicyOptionChanged {
			installStatus := installStatusesByTitle[app.SoftwareTitleID]
			// Fail an app whose installer was deleted, because no install was ever queued for it.
			if app.SoftwareInstallerID == nil {
				installStatus = fleet.SoftwareInstallFailed
			}
			if app.UpdatedInInventory {
				installStatus = fleet.SoftwareInstalled
			}

			switch installStatus {
			case fleet.SoftwareInstalled:
				item.InstallStatus = string(fleet.SoftwareInstalled)
				item.Status = "Updated"
			case fleet.SoftwareInstallFailed:
				item.InstallStatus = string(fleet.SoftwareInstallFailed)
				item.Status = "Failed"
			case "canceled_install":
				item.InstallStatus = ""
				item.Status = ""
			default:
				item.InstallStatus = string(fleet.SoftwareInstallPending)
				item.Status = "Updating..."
			}
		}
		items = append(items, item)
	}

	return items
}

func (k *patchNotificationKind) OnVerify(ctx context.Context, notification *notifications_api.EndUserNotification, displayedAt time.Time) error {
	return nil
}

func (k *patchNotificationKind) OnDelay(ctx context.Context, notification *notifications_api.EndUserNotification) (*notifications_api.NotificationView, error) {
	if k.name == fleet.PatchDeadlineEarlyNotificationKind {
		// Returning a view lets the page close without rendering a target that may have expired.
		return &notifications_api.NotificationView{UUID: notification.UUID}, nil
	}
	// RemindAndInstallDuePatches sends the reminder whatever the end user pressed, so the button only
	// has to close the toast, which the page does over the bridge. Leaving the row alone is also what
	// stops the button buying more time.
	return nil, nil
}

func (k *patchNotificationKind) RemindAndInstallDuePatches(ctx context.Context) error {
	now := time.Now().UTC()

	duePatches, err := k.ds.ListPatchNotificationsDue(ctx, now.Add(patchNotificationReminderBefore), duePatchNotificationBatchSize)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list patch notifications due")
	}
	if len(duePatches) == 0 {
		return nil
	}

	notificationUUIDs := make([]string, 0, len(duePatches))
	hostIDs := make([]uint, 0, len(duePatches))
	for _, duePatch := range duePatches {
		notificationUUIDs = append(notificationUUIDs, duePatch.NotificationUUID)
		hostIDs = append(hostIDs, duePatch.HostID)
	}

	// The apps, the inventory and the install history of every due patch in the batch, read up front so
	// the loop below does writes and installs rather than a handful of reads per notification.
	appsByNotification, err := k.ds.ListPatchNotificationAppsForNotifications(ctx, notificationUUIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list patch notification apps for the batch")
	}

	// The same title comes up once per host notified about it, so the IN list is deduplicated. The due
	// patches are walked rather than the map, which would put the list in a different order every pass.
	var softwareTitleIDs []uint
	for _, duePatch := range duePatches {
		for _, app := range appsByNotification[duePatch.NotificationUUID] {
			softwareTitleIDs = append(softwareTitleIDs, app.SoftwareTitleID)
		}
	}
	softwareTitleIDs = server.RemoveDuplicatesFromSlice(softwareTitleIDs)

	versions, err := k.ds.ListSoftwareTitleVersionsForHosts(ctx, hostIDs, softwareTitleIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list host software versions for the batch")
	}
	installedVersions := installedVersionsByTitle(versions)

	installsByTitle, err := k.ds.ListLastTitleInstallDataForHosts(ctx, hostIDs, softwareTitleIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list host last title install data for the batch")
	}

	// One notification failing must not hold up the rest of the batch.
	var errs []error
	for _, duePatch := range duePatches {
		err = k.remindOrInstallDuePatch(ctx, duePatch, appsByNotification[duePatch.NotificationUUID], installedVersions, installsByTitle, now)
		if err != nil {
			errs = append(errs, ctxerr.Wrapf(ctx, err, "notification_uuid=%s", duePatch.NotificationUUID))
		}
	}
	return errors.Join(errs...)
}

func (k *patchNotificationKind) remindOrInstallDuePatch(
	ctx context.Context,
	duePatch fleet.PatchNotificationDue,
	apps []fleet.PatchNotificationAppDetail,
	installedVersions map[fleet.HostSoftwareTitleKey][]string,
	installsByTitle map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData,
	now time.Time,
) error {
	notificationIsReminder, err := patchNotificationIsReminder(duePatch.Payload)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "read patch notification payload")
	}

	// Skip a notification not displayed since its last delay, a delay clears displayed_at.
	if duePatch.DisplayedAt == nil {
		return nil
	}

	// Handle an acted notification like a reminder even with the 1 hour notice payload, since Update now can be pressed on either notice.
	if !notificationIsReminder && duePatch.Status != notifications_api.EndUserNotificationActed {
		if duePatch.Status != notifications_api.EndUserNotificationDispatched {
			return nil
		}
	} else {
		if now.Before(duePatch.InstallAt) {
			// the reminder was displayed and its five minutes are not up
			return nil
		}

		// Delay an offline host instead of installing, and set the 1 hour notice payload so a reminder toast still open switches to the 1 hour copy.
		// Skip this for an acted notification, its installs were only partly queued and the rest are queued below.
		if !duePatch.HostOnline && duePatch.Status == notifications_api.EndUserNotificationDispatched {
			err = k.notificationSvc.DelayNotification(ctx, duePatch.NotificationUUID, now, patchNotificationFirstNoticePayload)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "send the patch notification again to an offline host")
			}
			return nil
		}
	}

	remaining, alreadyUpdatedTitleIDs, updatedInInventoryTitleIDs := splitUpdatedPatchNotificationApps(duePatch.HostID, apps, installedVersions, installsByTitle)

	if !notificationIsReminder && duePatch.Status != notifications_api.EndUserNotificationActed {
		// Render builds the toast from these rows, so updated apps stop being named
		if len(alreadyUpdatedTitleIDs) > 0 {
			err := k.ds.DeletePatchNotificationApps(ctx, duePatch.NotificationUUID, alreadyUpdatedTitleIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "delete patch notification apps that no longer need updating")
			}
		}

		// nothing left to update, so the notification closes instead of reminding
		if len(remaining) == 0 {
			_, err := k.notificationSvc.ActOnNotification(ctx, duePatch.NotificationUUID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "act on a patch notification with nothing left to update")
			}
		} else {
			// Delay to send the 5 minute reminder.
			err := k.notificationSvc.DelayNotification(ctx, duePatch.NotificationUUID, now, nil)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "send patch notification reminder")
			}
		}
		return nil
	}

	// Set the notification to acted before queueing, so an Update now press and this pass don't both queue the same installs
	actedInThisPass, err := k.notificationSvc.ActOnNotification(ctx, duePatch.NotificationUUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "act on patch notification")
	}
	// Return when an Update now press acted first, it queues the installs itself. Carry on when an earlier pass acted and stopped part way, to queue the installs it left.
	if !actedInThisPass && duePatch.Status != notifications_api.EndUserNotificationActed {
		return nil
	}

	// Record the apps the inventory shows as updated instead of deleting them, so the reminder on screen still lists them as updated
	err = k.ds.SetPatchNotificationAppsUpdatedInInventory(ctx, duePatch.NotificationUUID, updatedInInventoryTitleIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "set patch notification apps updated in inventory")
	}

	// Queue every other app, an app Fleet installed since it joined is set as queued without a new install.
	// Skip an app an earlier pass recorded as updated in inventory even if the inventory changed since, the toast already shows it as updated.
	appsToQueue := make([]fleet.PatchNotificationAppDetail, 0, len(apps))
	for _, app := range apps {
		if app.UpdatedInInventory || slices.Contains(updatedInInventoryTitleIDs, app.SoftwareTitleID) {
			continue
		}
		appsToQueue = append(appsToQueue, app)
	}
	_, err = k.queuePatchNotificationInstalls(ctx, duePatch.NotificationUUID, duePatch.HostID, appsToQueue, installsByTitle, true)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "queue patch notification installs at the deadline")
	}
	return nil
}

func installedVersionsByTitle(versions []fleet.HostSoftwareTitleVersion) map[fleet.HostSoftwareTitleKey][]string {
	installedVersions := make(map[fleet.HostSoftwareTitleKey][]string, len(versions))
	for _, version := range versions {
		key := fleet.HostSoftwareTitleKey{HostID: version.HostID, SoftwareTitleID: version.SoftwareTitleID}
		installedVersions[key] = append(installedVersions[key], version.Version)
	}
	return installedVersions
}

// splitUpdatedPatchNotificationApps leaves out the apps the host already updated, Fleet installed since they joined the notification,
// or whose policy no longer uses this notification's patch option, so nothing is queued for them
func splitUpdatedPatchNotificationApps(
	hostID uint,
	apps []fleet.PatchNotificationAppDetail,
	installedVersions map[fleet.HostSoftwareTitleKey][]string,
	installsByTitle map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData,
) (remaining []fleet.PatchNotificationAppDetail, alreadyUpdatedTitleIDs, updatedInInventoryTitleIDs []uint) {
	remaining = make([]fleet.PatchNotificationAppDetail, 0, len(apps))
	for _, app := range apps {
		if app.PolicyOptionChanged {
			alreadyUpdatedTitleIDs = append(alreadyUpdatedTitleIDs, app.SoftwareTitleID)
			continue
		}
		if app.SoftwareInstallerID == nil {
			remaining = append(remaining, app)
			continue
		}

		appKey := fleet.HostSoftwareTitleKey{HostID: hostID, SoftwareTitleID: app.SoftwareTitleID}

		// Count the app as updated when every version of it in the host's software inventory matches the installer's version
		installed := installedVersions[appKey]
		upToDate := len(installed) > 0
		for _, installedVersion := range installed {
			if installedVersion != app.InstallerVersion {
				upToDate = false
				break
			}
		}
		if upToDate {
			alreadyUpdatedTitleIDs = append(alreadyUpdatedTitleIDs, app.SoftwareTitleID)
			updatedInInventoryTitleIDs = append(updatedInInventoryTitleIDs, app.SoftwareTitleID)
			continue
		}

		var installedByFleet bool
		for _, install := range installsByTitle[appKey] {
			if install.Status != nil && *install.Status == fleet.SoftwareInstalled && install.UpdatedAt.After(app.CreatedAt) {
				installedByFleet = true
				break
			}
		}
		if installedByFleet {
			alreadyUpdatedTitleIDs = append(alreadyUpdatedTitleIDs, app.SoftwareTitleID)
			continue
		}
		remaining = append(remaining, app)
	}
	return remaining, alreadyUpdatedTitleIDs, updatedInInventoryTitleIDs
}

func (k *patchNotificationKind) OnAction(ctx context.Context, notification *notifications_api.EndUserNotification, actionID string) (*notifications_api.NotificationView, error) {
	switch actionID {
	case patchNotificationActionUpdateNow:
		if k.name == fleet.PatchDeadlineEarlyNotificationKind {
			return k.updateEarlyNow(ctx, notification)
		}
		return k.updateNow(ctx, notification)

	case patchNotificationActionRemind:
		return k.OnDelay(ctx, notification)

	case patchNotificationActionDismiss:
		if k.name == fleet.PatchDeadlineEarlyNotificationKind {
			return &notifications_api.NotificationView{UUID: notification.UUID}, nil
		}
		return nil, nil

	default:
		return nil, ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("action",
			fmt.Sprintf("%q is not something that can be done to a patch notification", actionID)))
	}
}

func (k *patchNotificationKind) updateNow(ctx context.Context, notification *notifications_api.EndUserNotification) (*notifications_api.NotificationView, error) {
	if notification.Status != notifications_api.EndUserNotificationPending &&
		notification.Status != notifications_api.EndUserNotificationDispatched {
		return nil, nil
	}

	// Mark the notification acted first, so two presses at once can't both queue installs.
	actedInThisRequest, err := k.notificationSvc.ActOnNotification(ctx, notification.UUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "act on patch notification")
	}
	if !actedInThisRequest {
		return k.renderView(ctx, notification, true)
	}

	// The deadline pass has the install history from the verify it just did. Update now has done no
	// such read, so it makes the same one: without it the pending check in the queue below cannot tell
	// "no install" from "not looked up".
	apps, err := k.ds.ListPatchNotificationApps(ctx, notification.UUID)
	if err != nil {
		// Nothing was queued, so undo the act above and let the next press try.
		k.putPatchNotificationBack(ctx, notification)
		return nil, ctxerr.Wrap(ctx, err, "list patch notification apps")
	}

	softwareTitleIDs := make([]uint, 0, len(apps))
	for _, app := range apps {
		softwareTitleIDs = append(softwareTitleIDs, app.SoftwareTitleID)
	}
	installsByTitle, err := k.ds.ListLastTitleInstallDataForHosts(ctx, []uint{notification.HostID}, softwareTitleIDs)
	if err != nil {
		k.putPatchNotificationBack(ctx, notification)
		return nil, ctxerr.Wrapf(ctx, err, "list host last title install data: host_id=%d", notification.HostID)
	}

	installsRecorded, queueErr := k.queuePatchNotificationInstalls(ctx, notification.UUID, notification.HostID, apps, installsByTitle, true)
	if queueErr != nil {
		// hand the notification back only when what went out was recorded, so the next press finishes the rest
		if installsRecorded {
			k.putPatchNotificationBack(ctx, notification)
		}
		return nil, queueErr
	}

	return k.renderView(ctx, notification, true)
}

func (k *patchNotificationKind) putPatchNotificationBack(ctx context.Context, notification *notifications_api.EndUserNotification) {
	err := k.notificationSvc.SetNotificationStatus(ctx, notification.UUID, notification.Status, nil, []string{notifications_api.EndUserNotificationActed})
	if err != nil {
		k.logger.ErrorContext(ctx, "failed to put the patch notification back",
			"notification_uuid", notification.UUID, "err", err)
	}
}

func (k *patchNotificationKind) queuePatchNotificationInstalls(
	ctx context.Context,
	notificationUUID string,
	hostID uint,
	apps []fleet.PatchNotificationAppDetail,
	installsByTitle map[fleet.HostSoftwareTitleKey][]*fleet.HostLastInstallData,
	markQueued bool,
) (installsRecorded bool, err error) {
	// install_queued records that an app has been dealt with, whether that meant queueing an install
	// or deciding not to. An app left unmarked is one this pass could not queue, which is what tells
	// a later pass the notification was acted on with installs still to go out.
	var queuedTitleIDs []uint
	var queueErrs []error
	for _, app := range apps {
		if app.SoftwareInstallerID == nil {
			k.logger.InfoContext(ctx, "skipping patch notification install for software with no installer",
				"notification_uuid", notificationUUID, "software_title_id", app.SoftwareTitleID)
			queuedTitleIDs = append(queuedTitleIDs, app.SoftwareTitleID)
			continue
		}
		// this app was dealt with by an earlier attempt
		if app.InstallQueued {
			continue
		}
		if app.PolicyOptionChanged {
			k.logger.InfoContext(ctx, "not installing a patch notification app whose policy changed its patch option",
				"notification_uuid", notificationUUID, "software_title_id", app.SoftwareTitleID)
			queuedTitleIDs = append(queuedTitleIDs, app.SoftwareTitleID)
			continue
		}

		// an install carrying override_pre_install_query would skip while the app is open, so it needs to be queued again
		titleKey := fleet.HostSoftwareTitleKey{HostID: hostID, SoftwareTitleID: app.SoftwareTitleID}
		installPending := slices.ContainsFunc(installsByTitle[titleKey], func(install *fleet.HostLastInstallData) bool {
			return install.Status != nil && *install.Status == fleet.SoftwareInstallPending && !install.OverridePreInstallQuery
		})
		if installPending {
			queuedTitleIDs = append(queuedTitleIDs, app.SoftwareTitleID)
			continue
		}

		// install history, not the host's inventory, which lags an install by minutes
		installedSinceJoining := slices.ContainsFunc(installsByTitle[titleKey], func(install *fleet.HostLastInstallData) bool {
			return install.Status != nil && *install.Status == fleet.SoftwareInstalled && install.UpdatedAt.After(app.CreatedAt)
		})
		if installedSinceJoining {
			k.logger.InfoContext(ctx, "not installing a patch notification app that was already updated",
				"notification_uuid", notificationUUID, "software_title_id", app.SoftwareTitleID)
			queuedTitleIDs = append(queuedTitleIDs, app.SoftwareTitleID)
			continue
		}

		// OverridePreInstallQuery stays false, so the app open check does not stop the install
		_, insertErr := k.ds.InsertSoftwareInstallRequest(ctx, hostID, *app.SoftwareInstallerID, fleet.HostSoftwareInstallOptions{PolicyID: app.PolicyID})
		if insertErr != nil {
			// One app Fleet cannot queue must not hold up the rest. This app stays unmarked below,
			// which is what brings the notification back to be finished.
			queueErrs = append(queueErrs, ctxerr.Wrapf(ctx, insertErr,
				"insert software install request: host_id=%d, software_installer_id=%d", hostID, *app.SoftwareInstallerID))
			continue
		}

		queuedTitleIDs = append(queuedTitleIDs, app.SoftwareTitleID)
	}

	// the installs are already out, so a failure here leaves them unrecorded and a second attempt would repeat them
	if !markQueued {
		return true, errors.Join(queueErrs...)
	}
	err = k.ds.SetPatchNotificationAppsQueued(ctx, notificationUUID, queuedTitleIDs)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "set patch notification apps queued")
	}
	return true, errors.Join(queueErrs...)
}

func (k *patchNotificationKind) OnOutcome(ctx context.Context, notification *notifications_api.EndUserNotification, outcome notifications_api.NotificationOutcome) error {
	if k.name == fleet.PatchDeadlineEarlyNotificationKind {
		return k.onEarlyOutcome(ctx, notification, outcome)
	}
	reminder, err := patchNotificationIsReminder(notification.Payload)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "read patch notification payload")
	}

	// bump the deadline by 5 minutes if another notification is already displayed so
	// the next attempt won't think it's past the deadline and show a 1 hour reminder
	if reminder && outcome.ExitCode == fleet.FleetDesktopExitCodeAnotherToastDisplayed &&
		notification.Status == notifications_api.EndUserNotificationDispatched {
		_, err = k.ds.SetPatchNotificationInstallAt(ctx, notification.UUID, time.Now().UTC().Add(patchNotificationReminderBefore))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "move patch notification install at after another toast was displayed")
		}
	}

	// A failing notification is retried every minute until it expires. Only the
	// first of a run of identical failures gets an activity, so a host with Fleet
	// Desktop closed does not fill the feed with the same failure.
	if !outcome.Displayed && notification.LastExitCode != nil && *notification.LastExitCode == outcome.ExitCode {
		return nil
	}

	apps, err := k.ds.ListPatchNotificationApps(ctx, notification.UUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list patch notification apps")
	}
	// With no apps left there was nothing to tell the end user, so a failed attempt names nothing
	// and only adds noise to the feed.
	if !outcome.Displayed && len(apps) == 0 {
		return nil
	}

	host, err := k.ds.HostLiteByID(ctx, notification.HostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get host for patch notification activity")
	}

	// A policy that was deleted leaves patch_notification_apps.policy_id null.
	// Snapshot the admin's raw per-team override via DisplayNameOverride, which
	// is nil only when no override exists. Checking app.DisplayName != app.Name
	// would conflate "no override" with "override explicitly equal to the raw
	// title" (e.g. the admin pinned "Microsoft.CompanyPortal" to preserve the
	// dotted form against the FE's WELL_KNOWN normalization) and silently drop
	// the admin's choice.
	softwareTitles := make([]string, 0, len(apps))
	software := make([]fleet.NotifySoftwareTitle, 0, len(apps))
	policyIDs := make([]uint, 0, len(apps))
	for _, app := range apps {
		softwareTitles = append(softwareTitles, app.Name)
		item := fleet.NotifySoftwareTitle{
			Title:   app.Name,
			TitleID: app.SoftwareTitleID,
		}
		if app.DisplayNameOverride != nil {
			item.DisplayName = new(*app.DisplayNameOverride)
		}
		software = append(software, item)
		if app.PolicyID != nil {
			policyIDs = append(policyIDs, *app.PolicyID)
		}
	}

	timeBefore := patchNotificationFirstNoticeBefore
	if reminder {
		timeBefore = patchNotificationReminderBefore
	}

	status := "failed"
	var installAt *time.Time
	if outcome.Displayed {
		status = "success"
	}
	// install_at follows displayed_at, which the notifications context only records while the
	// notification is still dispatched. A result from a superseded script arriving after a delay or
	// an update_now must not move install_at. notification.DisplayedAt is nil either way here, since
	// RecordOutcome loaded that copy before the outcome write.
	if outcome.Displayed && notification.Status == notifications_api.EndUserNotificationDispatched {
		deadline, err := k.ds.SetPatchNotificationInstallAt(ctx, notification.UUID, time.Now().UTC().Add(timeBefore))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "set patch notification install at")
		}
		installAt = &deadline
	}

	if err := k.activities.NewActivity(ctx, nil, fleet.ActivityTypeNotifiedEndUserBeforePatching{
		HostID:                notification.HostID,
		HostDisplayName:       host.DisplayName(),
		PatchNotificationUUID: notification.UUID,
		SoftwareTitles:        softwareTitles,
		Software:              software,
		PolicyIDs:             policyIDs,
		TimeBefore:            new(int(timeBefore.Seconds())),
		InstallAt:             installAt,
		Status:                status,
		ScriptExecutionID:     outcome.ExecutionID,
		ExitCode:              &outcome.ExitCode,
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "create activity for patch notification")
	}
	return nil
}
