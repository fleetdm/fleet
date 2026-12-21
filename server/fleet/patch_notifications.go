package fleet

import (
	"encoding/json"
	"time"
)

const (
	PatchNotificationKind         = "patch"
	PatchDeadlineNotificationKind = "patch_deadline"
)

// A row of patch_notifications. InstallAt is null until the first toast reaches the end user.
type PatchNotification struct {
	NotificationUUID string     `db:"notification_uuid"`
	InstallAt        *time.Time `db:"install_at"`
	// the notification's next_attempt_at: when Fleet last scheduled it to be sent
	NextAttemptAt *time.Time `db:"next_attempt_at"`
}

type PatchNotificationApp struct {
	PolicyID            *uint `db:"policy_id"`
	SoftwareTitleID     uint  `db:"software_title_id"`
	SoftwareInstallerID *uint `db:"software_installer_id"`
}

// A patch notification whose deadline is close enough that Fleet has something to do with it now:
// send the reminder, or force the install.
type PatchNotificationDue struct {
	NotificationUUID string          `db:"notification_uuid"`
	HostID           uint            `db:"host_id"`
	Status           string          `db:"status"`
	Payload          json.RawMessage `db:"payload"`
	DisplayedAt      *time.Time      `db:"displayed_at"`
	InstallAt        time.Time       `db:"install_at"`
	HostOnline       bool            `db:"host_online"`
}

type PatchNotificationAppDetail struct {
	// NotificationUUID is only set when the apps of several notifications are listed at once.
	NotificationUUID string `db:"notification_uuid"`
	// InstallerVersion is the version the installer would put on the host, empty when the installer
	// is gone.
	InstallerVersion string `db:"installer_version"`

	PolicyID            *uint  `db:"policy_id"`
	SoftwareTitleID     uint   `db:"software_title_id"`
	SoftwareInstallerID *uint  `db:"software_installer_id"`
	Name                string `db:"name"`
	DisplayName         string `db:"display_name"`
	// DisplayNameOverride is the raw per-team override, nil when no admin picked
	// one. Distinct from DisplayName, which COALESCEs to Name and so loses the
	// no-override signal when an override happens to equal the raw title.
	DisplayNameOverride *string `db:"display_name_override"`
	HasIcon             bool    `db:"has_icon"`
	InstallQueued       bool    `db:"install_queued"`
	UpdatedInInventory  bool    `db:"updated_in_inventory"`
	// PolicyOptionChanged is true when the app's policy no longer uses this notification's patch
	// option: Deadline turned off or the policy deleted for a deadline notification, Notify turned off
	// for a notify one. A notify notification keeps patching after its policy is deleted.
	PolicyOptionChanged bool `db:"policy_option_changed"`
	// CreatedAt is when the app was added to the notification
	CreatedAt time.Time `db:"created_at"`
}
