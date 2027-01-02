package fleet

import (
	"context"
	"encoding/json"
	"time"

	"github.com/fleetdm/fleet/v4/server/activity/api"
)

// Priorities for the upcoming activities queue (higher activates first).
// User-initiated activities sit above Fleet-initiated ones (default 0) so a
// person acting on a host is never queued behind deferred policy-automation
// work, and setup experience outranks both.
const (
	UserInitiatedActivityPriority   = 10
	SetupExperienceActivityPriority = 100
)

// ActivityWriteService is the subset of the activity bounded context service
// used by the legacy service layer for write operations.
type ActivityWriteService interface {
	api.NewActivityService
	api.CleanupHostActivitiesService
}

// NewActivityFunc is the function signature for creating a new activity.
type NewActivityFunc func(ctx context.Context, user *User, activity ActivityDetails) error

// Activity is an alias for the canonical Activity type defined in server/activity/api.
type Activity = api.Activity

// UpcomingActivity is the augmented activity type used to return the list of
// upcoming (pending) activities for a host.
type UpcomingActivity struct {
	Activity

	// this struct used to have an additional field for upcoming activities, but
	// it has since been removed. Keeping the distinct struct as a useful type
	// indication that the value is an upcoming, not past, activity.
}

// WellKnownActionType defines the special actions that an upcoming activity
// may correspond to, such as Lock, Wipe, etc.
type WellKnownActionType int

// List of well-known action types.
const (
	WellKnownActionNone WellKnownActionType = iota
	WellKnownActionLock
	WellKnownActionUnlock
	WellKnownActionWipe
)

// UpcomingActivityMeta is the metadata related to a host's upcoming
// activity.
type UpcomingActivityMeta struct {
	// ExecutionID is the unique identifier of the activity.
	ExecutionID string `db:"execution_id"`
	// ActivatedAt is the timestamp when the activity was "activated" (made ready
	// to process by the host). Nil if not activated yet (still waiting for
	// previous activities to complete).
	ActivatedAt *time.Time `db:"activated_at"`
	// UpcomingActivityType is the string value of the "activity_type" enum
	// column of the upcoming_activities table.
	UpcomingActivityType string `db:"activity_type"`
	// WellKnownAction is the special action that this activity corresponds to,
	// if any (default is WellKnownActionNone).
	WellKnownAction WellKnownActionType `db:"well_known_action"`
}

// ReapedMDMInstall is an install that the stuck-queue reaper failed, carrying
// what the caller needs to finish recording it.
type ReapedMDMInstall struct {
	HostID      uint
	HostUUID    string
	CommandUUID string
	// User is nil when Fleet initiated the install rather than a person.
	User *User
	// Exactly one of the two activities is set. They are concrete types rather
	// than ActivityDetails because the caller sets FromSetupExperience on the
	// App Store one once it knows whether a setup experience step was updated.
	AppStoreActivity *ActivityInstalledAppStoreApp
	InHouseActivity  *ActivityTypeInstalledSoftware
}

// ActivityDetails is an alias for the canonical ActivityDetails interface defined in server/activity/api.
type ActivityDetails = api.ActivityDetails

type ActivityTypeEnabledActivityAutomations struct {
	WebhookUrl string `json:"webhook_url"`
}

func (a ActivityTypeEnabledActivityAutomations) ActivityName() string {
	return "enabled_activity_automations"
}

type ActivityTypeEditedActivityAutomations struct {
	WebhookUrl string `json:"webhook_url"`
}

func (a ActivityTypeEditedActivityAutomations) ActivityName() string {
	return "edited_activity_automations"
}

type ActivityTypeDisabledActivityAutomations struct{}

func (a ActivityTypeDisabledActivityAutomations) ActivityName() string {
	return "disabled_activity_automations"
}

// The 2017 pack activity types below are no longer emitted. They're kept so
// existing activities still render.

type ActivityTypeCreatedPack struct {
	ID   uint   `json:"pack_id"`
	Name string `json:"pack_name"`
}

func (a ActivityTypeCreatedPack) ActivityName() string {
	return "created_pack"
}

type ActivityTypeEditedPack struct {
	ID   uint   `json:"pack_id"`
	Name string `json:"pack_name"`
}

func (a ActivityTypeEditedPack) ActivityName() string {
	return "edited_pack"
}

type ActivityTypeDeletedPack struct {
	Name string `json:"pack_name"`
}

func (a ActivityTypeDeletedPack) ActivityName() string {
	return "deleted_pack"
}

type ActivityTypeAppliedSpecPack struct{}

func (a ActivityTypeAppliedSpecPack) ActivityName() string {
	return "applied_spec_pack"
}

type ActivityTypeCreatedPolicy struct {
	ID       uint    `json:"policy_id"`
	Name     string  `json:"policy_name"`
	TeamID   *int64  `json:"fleet_id,omitempty"`
	TeamName *string `json:"fleet_name,omitempty"`
}

func (a ActivityTypeCreatedPolicy) ActivityName() string {
	return "created_policy"
}

type ActivityTypeEditedPolicy struct {
	ID       uint    `json:"policy_id"`
	Name     string  `json:"policy_name"`
	TeamID   *int64  `json:"fleet_id,omitempty"`
	TeamName *string `json:"fleet_name,omitempty"`
}

func (a ActivityTypeEditedPolicy) ActivityName() string {
	return "edited_policy"
}

type ActivityTypeDeletedPolicy struct {
	ID       uint    `json:"policy_id"`
	Name     string  `json:"policy_name"`
	TeamID   *int64  `json:"fleet_id,omitempty"`
	TeamName *string `json:"fleet_name,omitempty"`
}

func (a ActivityTypeDeletedPolicy) ActivityName() string {
	return "deleted_policy"
}

type ActivityTypeResetPolicy struct {
	ID       uint    `json:"policy_id"`
	Name     string  `json:"policy_name"`
	TeamID   *int64  `json:"fleet_id,omitempty"`
	TeamName *string `json:"fleet_name,omitempty"`
	// HostID and HostDisplayName are set only when the reset was scoped to a single host.
	HostID          *uint   `json:"host_id,omitempty"`
	HostDisplayName *string `json:"host_display_name,omitempty"`
}

func (a ActivityTypeResetPolicy) ActivityName() string {
	return "reset_policy"
}

// HostIDs links a host-scoped reset to that host so it shows in the host's activity feed.
func (a ActivityTypeResetPolicy) HostIDs() []uint {
	if a.HostID == nil {
		return nil
	}
	return []uint{*a.HostID}
}

type ActivityTypeAppliedSpecPolicy struct {
	Policies []*PolicySpec `json:"policies"`
}

func (a ActivityTypeAppliedSpecPolicy) ActivityName() string {
	return "applied_spec_policy"
}

type ActivityTypeCreatedSavedQuery struct {
	ID       uint    `json:"report_id"`
	Name     string  `json:"report_name"`
	TeamID   int64   `json:"fleet_id"`
	TeamName *string `json:"fleet_name,omitempty"`
}

func (a ActivityTypeCreatedSavedQuery) ActivityName() string {
	return "created_saved_query"
}

type ActivityTypeEditedSavedQuery struct {
	ID       uint    `json:"report_id"`
	Name     string  `json:"report_name"`
	TeamID   int64   `json:"fleet_id"`
	TeamName *string `json:"fleet_name,omitempty"`
}

func (a ActivityTypeEditedSavedQuery) ActivityName() string {
	return "edited_saved_query"
}

type ActivityTypeDeletedSavedQuery struct {
	Name     string  `json:"report_name"`
	TeamID   int64   `json:"fleet_id"`
	TeamName *string `json:"fleet_name,omitempty"`
}

func (a ActivityTypeDeletedSavedQuery) ActivityName() string {
	return "deleted_saved_query"
}

type ActivityTypeDeletedMultipleSavedQuery struct {
	IDs      []uint  `json:"report_ids"`
	Teamid   int64   `json:"fleet_id"`
	TeamName *string `json:"fleet_name,omitempty"`
}

func (a ActivityTypeDeletedMultipleSavedQuery) ActivityName() string {
	return "deleted_multiple_saved_query"
}

type ActivityTypeAppliedSpecSavedQuery struct {
	Specs []*QuerySpec `json:"specs"`
}

func (a ActivityTypeAppliedSpecSavedQuery) ActivityName() string {
	return "applied_spec_saved_query"
}

type ActivityTypeCreatedTeam struct {
	ID   uint   `json:"fleet_id"`
	Name string `json:"fleet_name"`
}

func (a ActivityTypeCreatedTeam) ActivityName() string {
	return "created_fleet"
}

type ActivityTypeDeletedTeam struct {
	ID   uint   `json:"fleet_id"`
	Name string `json:"fleet_name"`
}

func (a ActivityTypeDeletedTeam) ActivityName() string {
	return "deleted_fleet"
}

type TeamActivityDetail struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

type ActivityTypeAppliedSpecTeam struct {
	Teams []TeamActivityDetail `json:"fleets"`
}

func (a ActivityTypeAppliedSpecTeam) ActivityName() string {
	return "applied_spec_fleet"
}

type ActivityTypeTransferredHostsToTeam struct {
	TeamID           *uint    `json:"fleet_id"`
	TeamName         *string  `json:"fleet_name"`
	HostIDs          []uint   `json:"host_ids"`
	HostDisplayNames []string `json:"host_display_names"`
}

func (a ActivityTypeTransferredHostsToTeam) ActivityName() string {
	return "transferred_hosts"
}

type ActivityTypeEditedAgentOptions struct {
	Global   bool    `json:"global"`
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeEditedAgentOptions) ActivityName() string {
	return "edited_agent_options"
}

type ActivityTypeLiveQuery struct {
	TargetsCount uint             `json:"targets_count"`
	QuerySQL     string           `json:"query"`
	QueryName    *string          `json:"report_name,omitempty"`
	Stats        *AggregatedStats `json:"stats,omitempty"`
}

func (a ActivityTypeLiveQuery) ActivityName() string {
	return "live_query"
}

type ActivityTypeUserAddedBySSO struct{}

func (a ActivityTypeUserAddedBySSO) ActivityName() string {
	return "user_added_by_sso"
}

type ActivityTypeUserLoggedIn struct {
	PublicIP string `json:"public_ip"`
}

func (a ActivityTypeUserLoggedIn) ActivityName() string {
	return "user_logged_in"
}

type ActivityTypeUserFailedLogin struct {
	Email    string `json:"email"`
	PublicIP string `json:"public_ip"`
}

func (a ActivityTypeUserFailedLogin) ActivityName() string {
	return "user_failed_login"
}

type ActivityTypeUserMFARequested struct {
	Email    string `json:"email"`
	PublicIP string `json:"public_ip"`
}

func (a ActivityTypeUserMFARequested) ActivityName() string {
	return "user_mfa_requested"
}

type ActivityTypeCreatedUser struct {
	UserID    uint   `json:"user_id"`
	UserName  string `json:"user_name"`
	UserEmail string `json:"user_email"`
}

func (a ActivityTypeCreatedUser) ActivityName() string {
	return "created_user"
}

type ActivityTypeDeletedUser struct {
	UserID               uint   `json:"user_id"`
	UserName             string `json:"user_name"`
	UserEmail            string `json:"user_email"`
	FromScimUserDeletion bool   `json:"-"`
}

func (a ActivityTypeDeletedUser) ActivityName() string {
	return "deleted_user"
}

func (a ActivityTypeDeletedUser) WasFromAutomation() bool {
	return a.FromScimUserDeletion
}

// ActivityTypeScimUserDeprovisionSkipped flags a SCIM deactivation or deletion
// that could not be matched to a Fleet user because the SCIM record has no
// email identifiers and no durable link — a corresponding Fleet account may
// remain active.
type ActivityTypeScimUserDeprovisionSkipped struct {
	ScimUserID   uint   `json:"scim_user_id"`
	ScimUserName string `json:"scim_user_name"`
}

func (a ActivityTypeScimUserDeprovisionSkipped) ActivityName() string {
	return "scim_user_deprovision_skipped"
}

func (a ActivityTypeScimUserDeprovisionSkipped) WasFromAutomation() bool {
	return true
}

type ActivityTypeDeletedHost struct {
	HostID           uint                   `json:"host_id"`
	HostDisplayName  string                 `json:"host_display_name"`
	HostSerial       string                 `json:"host_serial"`
	TriggeredBy      DeletedHostTriggeredBy `json:"triggered_by"`
	HostExpiryWindow *int                   `json:"host_expiry_window,omitempty"`
}

type DeletedHostTriggeredBy string

const (
	DeletedHostTriggeredByManual     DeletedHostTriggeredBy = "manual"
	DeletedHostTriggeredByExpiration DeletedHostTriggeredBy = "expiration"
)

func (a ActivityTypeDeletedHost) ActivityName() string {
	return "deleted_host"
}

func (a ActivityTypeDeletedHost) WasFromAutomation() bool {
	return a.TriggeredBy == DeletedHostTriggeredByExpiration
}

type ActivityTypeChangedUserGlobalRole struct {
	UserID    uint   `json:"user_id"`
	UserName  string `json:"user_name"`
	UserEmail string `json:"user_email"`
	Role      string `json:"role"`
	JIT       bool   `json:"jit,omitempty"`
}

func (a ActivityTypeChangedUserGlobalRole) ActivityName() string {
	return "changed_user_global_role"
}

type ActivityTypeDeletedUserGlobalRole struct {
	UserID    uint   `json:"user_id"`
	UserName  string `json:"user_name"`
	UserEmail string `json:"user_email"`
	OldRole   string `json:"role"`
	JIT       bool   `json:"jit,omitempty"`
}

func (a ActivityTypeDeletedUserGlobalRole) ActivityName() string {
	return "deleted_user_global_role"
}

type ActivityTypeChangedUserTeamRole struct {
	UserID    uint   `json:"user_id"`
	UserName  string `json:"user_name"`
	UserEmail string `json:"user_email"`
	Role      string `json:"role"`
	TeamID    uint   `json:"fleet_id"`
	TeamName  string `json:"fleet_name"`
	JIT       bool   `json:"jit,omitempty"`
}

func (a ActivityTypeChangedUserTeamRole) ActivityName() string {
	return "changed_user_fleet_role"
}

type ActivityTypeDeletedUserTeamRole struct {
	UserID    uint   `json:"user_id"`
	UserName  string `json:"user_name"`
	UserEmail string `json:"user_email"`
	Role      string `json:"role"`
	TeamID    uint   `json:"fleet_id"`
	TeamName  string `json:"fleet_name"`
	JIT       bool   `json:"jit,omitempty"`
}

func (a ActivityTypeDeletedUserTeamRole) ActivityName() string {
	return "deleted_user_fleet_role"
}

type ActivityTypeFleetEnrolled struct {
	HostID          uint   `json:"host_id"`
	HostSerial      string `json:"host_serial"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeFleetEnrolled) ActivityName() string {
	return "fleet_enrolled"
}

// ActivityTypeHostEnrollmentRejected is recorded when an orbit or osquery
// enrollment is refused by the enroll secret or host identity certificate rules,
// or an automatic (ADE) enrollment is refused because the host's fleet requires
// end user authentication. Emission is rate-limited per host and reason by the
// service layer, since a stuck device retries every few minutes.
type ActivityTypeHostEnrollmentRejected struct {
	HostID          *uint  `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	HostSerial      string `json:"host_serial"`
	HostUUID        string `json:"host_uuid"`
	Platform        string `json:"platform"`
	EnrollmentPlane string `json:"enrollment_plane"`
	Reason          string `json:"reason"`
}

func (a ActivityTypeHostEnrollmentRejected) ActivityName() string {
	return "host_enrollment_rejected"
}

// HostIDs links the activity to the targeted host's timeline when that host is known.
func (a ActivityTypeHostEnrollmentRejected) HostIDs() []uint {
	if a.HostID == nil {
		return nil
	}
	return []uint{*a.HostID}
}

// WasFromAutomation marks the activity as Fleet-initiated: enrollment is
// refused by the server, never by a user.
func (a ActivityTypeHostEnrollmentRejected) WasFromAutomation() bool {
	return true
}

type ActivityTypeMDMEnrolled struct {
	// HostID is omitted when zero, which only happens for activities recorded before it was added to this struct.
	// Windows Entra automatic enrollments know neither the host nor its serial at enrollment time, so their activity
	// is deferred until the enrollment is linked to a host rather than recorded without one.
	HostID           uint    `json:"host_id,omitempty"`
	HostSerial       *string `json:"host_serial"`
	HostDisplayName  string  `json:"host_display_name"`
	InstalledFromDEP bool    `json:"installed_from_dep"`
	MDMPlatform      string  `json:"mdm_platform"`
	// EnrollmentID is the unique identifier for the MDM BYOD enrollments. It is nil for other enrollments.
	EnrollmentID *string `json:"enrollment_id"`
	Platform     string  `json:"platform"`
}

func (a ActivityTypeMDMEnrolled) ActivityName() string {
	return "mdm_enrolled"
}

// HostIDs links this activity to the host on the host details timeline. Returns nil when the host
// is unknown (eg the enrollment is being processed before the host record exists) so the global
// activity is still recorded but no activity_host_past row is inserted.
func (a ActivityTypeMDMEnrolled) HostIDs() []uint {
	if a.HostID == 0 {
		return nil
	}
	return []uint{a.HostID}
}

// TODO(BMAA): Should we add enrollment_id for BYOD unenrollments?
type ActivityTypeMDMUnenrolled struct {
	HostID           uint    `json:"host_id"`
	HostSerial       string  `json:"host_serial"`
	EnrollmentID     *string `json:"enrollment_id"`
	HostDisplayName  string  `json:"host_display_name"`
	InstalledFromDEP bool    `json:"installed_from_dep"`
	Platform         string  `json:"platform"`
}

func (a ActivityTypeMDMUnenrolled) ActivityName() string {
	return "mdm_unenrolled"
}

// HostIDs links this activity to the host on the host details timeline. Returns nil when the host
// is unknown (eg the host record was already deleted at unenroll time) so the global activity is
// still recorded but no activity_host_past row is inserted.
func (a ActivityTypeMDMUnenrolled) HostIDs() []uint {
	if a.HostID == 0 {
		return nil
	}
	return []uint{a.HostID}
}

type ActivityTypeEditedMacOSMinVersion struct {
	TeamID         *uint   `json:"fleet_id"`
	TeamName       *string `json:"fleet_name"`
	MinimumVersion string  `json:"minimum_version"`
	Deadline       string  `json:"deadline"`
}

func (a ActivityTypeEditedMacOSMinVersion) ActivityName() string {
	return "edited_macos_min_version"
}

type ActivityTypeEnabledMacosUpdateNewHosts struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeEnabledMacosUpdateNewHosts) ActivityName() string {
	return "enabled_macos_update_new_hosts"
}

type ActivityTypeDisabledMacosUpdateNewHosts struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeDisabledMacosUpdateNewHosts) ActivityName() string {
	return "disabled_macos_update_new_hosts"
}

type ActivityTypeEditedWindowsUpdates struct {
	TeamID          *uint   `json:"fleet_id"`
	TeamName        *string `json:"fleet_name"`
	DeadlineDays    *int    `json:"deadline_days"`
	GracePeriodDays *int    `json:"grace_period_days"`
}

func (a ActivityTypeEditedWindowsUpdates) ActivityName() string {
	return "edited_windows_updates"
}

type ActivityTypeEditedIOSMinVersion struct {
	TeamID         *uint   `json:"fleet_id"`
	TeamName       *string `json:"fleet_name"`
	MinimumVersion string  `json:"minimum_version"`
	Deadline       string  `json:"deadline"`
}

func (a ActivityTypeEditedIOSMinVersion) ActivityName() string {
	return "edited_ios_min_version"
}

type ActivityTypeEditedIPadOSMinVersion struct {
	TeamID         *uint   `json:"fleet_id"`
	TeamName       *string `json:"fleet_name"`
	MinimumVersion string  `json:"minimum_version"`
	Deadline       string  `json:"deadline"`
}

func (a ActivityTypeEditedIPadOSMinVersion) ActivityName() string {
	return "edited_ipados_min_version"
}

type ActivityTypeEditedTvOSMinVersion struct {
	TeamID         *uint   `json:"fleet_id"`
	TeamName       *string `json:"fleet_name"`
	MinimumVersion string  `json:"minimum_version"`
	Deadline       string  `json:"deadline"`
}

func (a ActivityTypeEditedTvOSMinVersion) ActivityName() string {
	return "edited_tvos_min_version"
}

type ActivityTypeReadHostDiskEncryptionKey struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeReadHostDiskEncryptionKey) ActivityName() string {
	return "read_host_disk_encryption_key"
}

func (a ActivityTypeReadHostDiskEncryptionKey) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeReadHostRecoveryLockPassword struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeReadHostRecoveryLockPassword) ActivityName() string {
	return "read_host_recovery_lock_password"
}

func (a ActivityTypeReadHostRecoveryLockPassword) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeRetrievedHostMyDeviceURL struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeRetrievedHostMyDeviceURL) ActivityName() string {
	return "retrieved_host_my_device_url"
}

func (a ActivityTypeRetrievedHostMyDeviceURL) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeCreatedMacosProfile struct {
	ProfileName       string  `json:"profile_name"`
	ProfileIdentifier string  `json:"profile_identifier"`
	TeamID            *uint   `json:"fleet_id"`
	TeamName          *string `json:"fleet_name"`
}

func (a ActivityTypeCreatedMacosProfile) ActivityName() string {
	return "created_macos_profile"
}

type ActivityTypeDeletedMacosProfile struct {
	ProfileName       string  `json:"profile_name"`
	ProfileIdentifier string  `json:"profile_identifier"`
	TeamID            *uint   `json:"fleet_id"`
	TeamName          *string `json:"fleet_name"`
}

func (a ActivityTypeDeletedMacosProfile) ActivityName() string {
	return "deleted_macos_profile"
}

type ActivityTypeEditedMacosProfile struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
	// ProfileName and ProfileIdentifier are set only when a single profile
	// was edited in place; fleetctl/GitOps batch edits omit them.
	ProfileName       string `json:"profile_name,omitempty"`
	ProfileIdentifier string `json:"profile_identifier,omitempty"`
}

func (a ActivityTypeEditedMacosProfile) ActivityName() string {
	return "edited_macos_profile"
}

type ActivityTypeChangedMacosSetupAssistant struct {
	Name     string  `json:"name"`
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeChangedMacosSetupAssistant) ActivityName() string {
	return "changed_macos_setup_assistant"
}

type ActivityTypeDeletedMacosSetupAssistant struct {
	Name     string  `json:"name"`
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeDeletedMacosSetupAssistant) ActivityName() string {
	return "deleted_macos_setup_assistant"
}

// ActivityTypeEditedDiskEncryptionSettings is recorded once per platform whose
// effective disk encryption settings changed. Activities recorded before Fleet
// 4.92, when one setting covered every platform, were migrated to this type
// with a null platform.
type ActivityTypeEditedDiskEncryptionSettings struct {
	FleetID   *uint   `json:"fleet_id"`
	FleetName *string `json:"fleet_name"`
	Platform  string  `json:"platform"` // "macos" | "windows" | "linux"
}

func (a ActivityTypeEditedDiskEncryptionSettings) ActivityName() string {
	return "edited_disk_encryption_settings"
}

type ActivityTypeSetHostRecoveryLockPassword struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeSetHostRecoveryLockPassword) ActivityName() string {
	return "set_host_recovery_lock_password"
}

func (a ActivityTypeSetHostRecoveryLockPassword) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeSetHostRecoveryLockPassword) WasFromAutomation() bool {
	return true
}

type ActivityTypeEnabledRecoveryLockPasswords struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeEnabledRecoveryLockPasswords) ActivityName() string {
	return "enabled_recovery_lock_passwords"
}

type ActivityTypeDisabledRecoveryLockPasswords struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeDisabledRecoveryLockPasswords) ActivityName() string {
	return "disabled_recovery_lock_passwords"
}

type ActivityTypeEditedHostNameTemplate struct {
	FleetID          *uint   `json:"fleet_id"`
	FleetName        *string `json:"fleet_name"`
	HostNameTemplate *string `json:"name_template"` // nil when the template was cleared
}

func (a ActivityTypeEditedHostNameTemplate) ActivityName() string {
	return "edited_host_name_template"
}

type ActivityTypeCreatedManagedLocalAccount struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeCreatedManagedLocalAccount) ActivityName() string {
	return "created_managed_local_account"
}

func (a ActivityTypeCreatedManagedLocalAccount) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeCreatedManagedLocalAccount) WasFromAutomation() bool {
	return true
}

// ActivityTypeCreatedDiskEncryptionPIN records that the person at the keyboard set the host's BitLocker startup PIN.
type ActivityTypeCreatedDiskEncryptionPIN struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeCreatedDiskEncryptionPIN) ActivityName() string {
	return "created_disk_encryption_pin"
}

func (a ActivityTypeCreatedDiskEncryptionPIN) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeViewedManagedLocalAccount struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeViewedManagedLocalAccount) ActivityName() string {
	return "read_managed_local_account"
}

func (a ActivityTypeViewedManagedLocalAccount) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeEnabledManagedLocalAccount struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
	Platform string  `json:"platform,omitempty"`
}

func (a ActivityTypeEnabledManagedLocalAccount) ActivityName() string {
	return "enabled_managed_local_account"
}

type ActivityTypeDisabledManagedLocalAccount struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
	Platform string  `json:"platform,omitempty"`
}

func (a ActivityTypeDisabledManagedLocalAccount) ActivityName() string {
	return "disabled_managed_local_account"
}

type ActivityTypeEnabledGitOpsMode struct{}

func (a ActivityTypeEnabledGitOpsMode) ActivityName() string {
	return "enabled_gitops_mode"
}

type ActivityTypeDisabledGitOpsMode struct{}

func (a ActivityTypeDisabledGitOpsMode) ActivityName() string {
	return "disabled_gitops_mode"
}

type ActivityTypeEnabledSSOFleetDesktop struct{}

func (a ActivityTypeEnabledSSOFleetDesktop) ActivityName() string {
	return "enabled_sso_fleet_desktop"
}

type ActivityTypeDisabledSSOFleetDesktop struct{}

func (a ActivityTypeDisabledSSOFleetDesktop) ActivityName() string {
	return "disabled_sso_fleet_desktop"
}

// ActivityTypeChangedAIProvider is emitted when the AI provider changes, including back to Fleet's AI.
type ActivityTypeChangedAIProvider struct {
	Provider string `json:"provider"`
}

func (a ActivityTypeChangedAIProvider) ActivityName() string {
	return "changed_ai_provider"
}

// ActivityTypeEditedCustomAIProvider is emitted when the AI provider's API key or a model changes and the provider
// doesn't.  It never carries the key.
type ActivityTypeEditedCustomAIProvider struct {
	Provider string `json:"provider"`
}

func (a ActivityTypeEditedCustomAIProvider) ActivityName() string {
	return "edited_custom_ai_provider"
}

// ActivityTypeEditedAccountProvisioning is emitted whenever the Apple account
// provisioning (Platform SSO) settings actually change. It carries no details:
// the settings are global-only and the IdP client secret must never be logged.
type ActivityTypeEditedAccountProvisioning struct{}

func (a ActivityTypeEditedAccountProvisioning) ActivityName() string {
	return "edited_account_provisioning"
}

type ActivityTypeEnabledGitOpsException struct {
	Exception string `json:"exception"`
}

func (a ActivityTypeEnabledGitOpsException) ActivityName() string {
	return "enabled_gitops_exception"
}

type ActivityTypeDisabledGitOpsException struct {
	Exception string `json:"exception"`
}

func (a ActivityTypeDisabledGitOpsException) ActivityName() string {
	return "disabled_gitops_exception"
}

// ActivityTypeEnabledHistoricalDataset is emitted when collection of a chart
// historical dataset is enabled, either globally (FleetID/FleetName nil) or
// for a specific fleet. Dataset carries the public config sub-key (e.g.
// "uptime", "vulnerabilities"), not the internal dataset name.
type ActivityTypeEnabledHistoricalDataset struct {
	Dataset   string  `json:"dataset"`
	FleetID   *uint   `json:"fleet_id"`
	FleetName *string `json:"fleet_name"`
}

func (a ActivityTypeEnabledHistoricalDataset) ActivityName() string {
	return "enabled_historical_dataset"
}

// ActivityTypeDisabledHistoricalDataset is emitted when collection of a chart
// historical dataset is disabled, either globally (FleetID/FleetName nil) or
// for a specific fleet.
type ActivityTypeDisabledHistoricalDataset struct {
	Dataset   string  `json:"dataset"`
	FleetID   *uint   `json:"fleet_id"`
	FleetName *string `json:"fleet_name"`
}

func (a ActivityTypeDisabledHistoricalDataset) ActivityName() string {
	return "disabled_historical_dataset"
}

type ActivityTypeAddedBootstrapPackage struct {
	BootstrapPackageName string  `json:"bootstrap_package_name"`
	TeamID               *uint   `json:"fleet_id"`
	TeamName             *string `json:"fleet_name"`
}

func (a ActivityTypeAddedBootstrapPackage) ActivityName() string {
	return "added_bootstrap_package"
}

type ActivityTypeAddedEndUserAgreement struct {
	Platform MDMEULAPlatform `json:"platform"`
}

func (a ActivityTypeAddedEndUserAgreement) ActivityName() string {
	return "added_end_user_agreement"
}

type ActivityTypeDeletedEndUserAgreement struct {
	Platform MDMEULAPlatform `json:"platform"`
}

func (a ActivityTypeDeletedEndUserAgreement) ActivityName() string {
	return "deleted_end_user_agreement"
}

type ActivityTypeDeletedBootstrapPackage struct {
	BootstrapPackageName string  `json:"bootstrap_package_name"`
	TeamID               *uint   `json:"fleet_id"`
	TeamName             *string `json:"fleet_name"`
}

func (a ActivityTypeDeletedBootstrapPackage) ActivityName() string {
	return "deleted_bootstrap_package"
}

type ActivityTypeEnabledMacosSetupEndUserAuth struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeEnabledMacosSetupEndUserAuth) ActivityName() string {
	return "enabled_macos_setup_end_user_auth"
}

type ActivityTypeDisabledMacosSetupEndUserAuth struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeDisabledMacosSetupEndUserAuth) ActivityName() string {
	return "disabled_macos_setup_end_user_auth"
}

type ActivityTypeEnabledWindowsMDM struct{}

func (a ActivityTypeEnabledWindowsMDM) ActivityName() string {
	return "enabled_windows_mdm"
}

type ActivityTypeDisabledWindowsMDM struct{}

func (a ActivityTypeDisabledWindowsMDM) ActivityName() string {
	return "disabled_windows_mdm"
}

type ActivityTypeEnabledWindowsMDMMigration struct{}

func (a ActivityTypeEnabledWindowsMDMMigration) ActivityName() string {
	return "enabled_windows_mdm_migration"
}

type ActivityTypeDisabledWindowsMDMMigration struct{}

func (a ActivityTypeDisabledWindowsMDMMigration) ActivityName() string {
	return "disabled_windows_mdm_migration"
}

type ActivityTypeRanScript struct {
	HostID              uint    `json:"host_id"`
	HostDisplayName     string  `json:"host_display_name"`
	ScriptExecutionID   string  `json:"script_execution_id"`
	BatchExecutionID    *string `json:"batch_execution_id"`
	ScriptName          string  `json:"script_name"`
	Async               bool    `json:"async"`
	PolicyID            *uint   `json:"policy_id"`
	PolicyName          *string `json:"policy_name"`
	FromSetupExperience bool    `json:"from_setup_experience"`
}

func (a ActivityTypeRanScript) ActivityName() string {
	return "ran_script"
}

func (a ActivityTypeRanScript) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeRanScript) HostOnly() bool {
	return a.BatchExecutionID != nil
}

func (a ActivityTypeRanScript) WasFromAutomation() bool {
	return a.PolicyID != nil || a.FromSetupExperience
}

type ActivityTypeRanCustomMDMCommand struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	HostUUID        string `json:"host_uuid"`
	CommandUUID     string `json:"command_uuid"`
	RequestType     string `json:"request_type"`
	Platform        string `json:"platform"`
}

func (a ActivityTypeRanCustomMDMCommand) ActivityName() string {
	return "ran_custom_mdm_command"
}

func (a ActivityTypeRanCustomMDMCommand) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeRanCustomMDMCommand) HostOnly() bool {
	return false
}

type ActivityTypeAddedScript struct {
	ScriptName string  `json:"script_name"`
	TeamID     *uint   `json:"fleet_id"`
	TeamName   *string `json:"fleet_name"`
}

func (a ActivityTypeAddedScript) ActivityName() string {
	return "added_script"
}

type ActivityTypeUpdatedScript struct {
	ScriptName string  `json:"script_name"`
	TeamID     *uint   `json:"fleet_id"`
	TeamName   *string `json:"fleet_name"`
}

func (a ActivityTypeUpdatedScript) ActivityName() string {
	return "updated_script"
}

type ActivityTypeDeletedScript struct {
	ScriptName string  `json:"script_name"`
	TeamID     *uint   `json:"fleet_id"`
	TeamName   *string `json:"fleet_name"`
}

func (a ActivityTypeDeletedScript) ActivityName() string {
	return "deleted_script"
}

type ActivityTypeEditedScript struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeEditedScript) ActivityName() string {
	return "edited_script"
}

type ActivityTypeCreatedWindowsProfile struct {
	ProfileName string  `json:"profile_name"`
	TeamID      *uint   `json:"fleet_id"`
	TeamName    *string `json:"fleet_name"`
}

func (a ActivityTypeCreatedWindowsProfile) ActivityName() string {
	return "created_windows_profile"
}

type ActivityTypeDeletedWindowsProfile struct {
	ProfileName string  `json:"profile_name"`
	TeamID      *uint   `json:"fleet_id"`
	TeamName    *string `json:"fleet_name"`
}

func (a ActivityTypeDeletedWindowsProfile) ActivityName() string {
	return "deleted_windows_profile"
}

type ActivityTypeEditedWindowsProfile struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
	// ProfileName is set only when a single profile was edited in place;
	// fleetctl/GitOps batch edits omit it.
	ProfileName string `json:"profile_name,omitempty"`
}

func (a ActivityTypeEditedWindowsProfile) ActivityName() string {
	return "edited_windows_profile"
}

type ActivityTypeLockedHost struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	ViewPIN         bool   `json:"view_pin"`
}

func (a ActivityTypeLockedHost) ActivityName() string {
	return "locked_host"
}

func (a ActivityTypeLockedHost) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeUnlockedHost struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	HostPlatform    string `json:"host_platform"`
}

func (a ActivityTypeUnlockedHost) ActivityName() string {
	return "unlocked_host"
}

func (a ActivityTypeUnlockedHost) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeViewedHostUnlockPIN struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	HostPlatform    string `json:"host_platform"`
}

func (a ActivityTypeViewedHostUnlockPIN) ActivityName() string {
	return "viewed_host_unlock_pin"
}

func (a ActivityTypeViewedHostUnlockPIN) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeWipedHost struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	HostPlatform    string `json:"host_platform"`
}

func (a ActivityTypeWipedHost) ActivityName() string {
	return "wiped_host"
}

func (a ActivityTypeWipedHost) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeResetHost struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeResetHost) ActivityName() string {
	return "reset_host"
}

func (a ActivityTypeResetHost) HostIDs() []uint {
	return []uint{a.HostID}
}

// ActivityTypeFailedReset is logged when a Windows host reports that the reset command failed, or comes back from an
// interrupted reset without having been reset.
type ActivityTypeFailedReset struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeFailedReset) ActivityName() string {
	return "failed_reset"
}

func (a ActivityTypeFailedReset) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeFailedReset) WasFromAutomation() bool {
	return true
}

type ActivityTypeWipeFailedHost struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	HostPlatform    string `json:"host_platform"`
}

func (a ActivityTypeWipeFailedHost) ActivityName() string {
	return "failed_wipe"
}

func (a ActivityTypeWipeFailedHost) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeWipeFailedHost) WasFromAutomation() bool {
	return true
}

// ActivityTypeRotatedHostRecoveryLockPassword is for password rotation.
// Can be user-initiated (manual) or Fleet-initiated (auto-rotation after password viewed).
type ActivityTypeRotatedHostRecoveryLockPassword struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	FleetInitiated  bool   `json:"-"` // True for auto-rotation, not serialized
}

func (a ActivityTypeRotatedHostRecoveryLockPassword) ActivityName() string {
	return "rotated_host_recovery_lock_password"
}

func (a ActivityTypeRotatedHostRecoveryLockPassword) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeRotatedHostRecoveryLockPassword) WasFromAutomation() bool {
	return a.FleetInitiated
}

// ActivityTypeRotatedDiskEncryptionKey records that a user requested a FileVault key rotation. It is logged when the
// command is enqueued; the new key arriving is recorded by ActivityTypeEscrowedDiskEncryptionKey.
type ActivityTypeRotatedDiskEncryptionKey struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeRotatedDiskEncryptionKey) ActivityName() string {
	return "rotated_disk_encryption_key"
}

func (a ActivityTypeRotatedDiskEncryptionKey) HostIDs() []uint {
	return []uint{a.HostID}
}

// ActivityTypeFailedToRotateDiskEncryptionKey is always attributed to Fleet: the failure arrives from the device or
// from command delivery, outside any user context.
type ActivityTypeFailedToRotateDiskEncryptionKey struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	Detail          string `json:"detail,omitempty"`
}

func (a ActivityTypeFailedToRotateDiskEncryptionKey) ActivityName() string {
	return "failed_to_rotate_disk_encryption_key"
}

func (a ActivityTypeFailedToRotateDiskEncryptionKey) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeFailedToRotateDiskEncryptionKey) WasFromAutomation() bool {
	return true
}

// ActivityTypeRotatedManagedLocalAccountPassword records a managed-local-account
// password rotation. Manual rotations log with the calling user as actor;
// auto-rotations log with no user and FleetInitiated=true. Rotations that were
// deferred (UUID missing at click time) are logged once at click time with the
// user as actor — never re-logged when the cron finally completes them.
type ActivityTypeRotatedManagedLocalAccountPassword struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	FleetInitiated  bool   `json:"-"`
}

func (a ActivityTypeRotatedManagedLocalAccountPassword) ActivityName() string {
	return "rotated_managed_local_account_password"
}

func (a ActivityTypeRotatedManagedLocalAccountPassword) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeRotatedManagedLocalAccountPassword) WasFromAutomation() bool {
	return a.FleetInitiated
}

// ActivityTypeFailedToRotateManagedLocalAccountPassword records that the device reported it could not rotate the
// password. Always attributed to Fleet: the failure arrives from the device outside any user context.
type ActivityTypeFailedToRotateManagedLocalAccountPassword struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	// Detail is the reason the device reported, when it sent one. Only Windows reports one today: the macOS ack
	// carries no reason beyond the command status, so the field is absent there rather than filled with a placeholder.
	Detail string `json:"detail,omitempty"`
}

func (a ActivityTypeFailedToRotateManagedLocalAccountPassword) ActivityName() string {
	return "failed_to_rotate_managed_local_account_password"
}

func (a ActivityTypeFailedToRotateManagedLocalAccountPassword) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeFailedToRotateManagedLocalAccountPassword) WasFromAutomation() bool {
	return true
}

type ActivityTypeCreatedDeclarationProfile struct {
	ProfileName string  `json:"profile_name"`
	Identifier  string  `json:"identifier"`
	TeamID      *uint   `json:"fleet_id"`
	TeamName    *string `json:"fleet_name"`
}

func (a ActivityTypeCreatedDeclarationProfile) ActivityName() string {
	return "created_declaration_profile"
}

type ActivityTypeDeletedDeclarationProfile struct {
	ProfileName string  `json:"profile_name"`
	Identifier  string  `json:"identifier"`
	TeamID      *uint   `json:"fleet_id"`
	TeamName    *string `json:"fleet_name"`
}

func (a ActivityTypeDeletedDeclarationProfile) ActivityName() string {
	return "deleted_declaration_profile"
}

type ActivityTypeEditedDeclarationProfile struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
	// ProfileName and ProfileIdentifier are set only when a single
	// declaration was edited in place; fleetctl/GitOps batch edits omit them.
	ProfileName       string `json:"profile_name,omitempty"`
	ProfileIdentifier string `json:"profile_identifier,omitempty"`
}

func (a ActivityTypeEditedDeclarationProfile) ActivityName() string {
	return "edited_declaration_profile"
}

type ActivityTypeCreatedDeclarationAsset struct {
	AssetName string  `json:"asset_name"`
	TeamID    *uint   `json:"fleet_id"`
	TeamName  *string `json:"fleet_name"`
}

func (a ActivityTypeCreatedDeclarationAsset) ActivityName() string {
	return "created_apple_asset_declaration"
}

type ActivityTypeDeletedDeclarationAsset struct {
	AssetName string  `json:"asset_name"`
	TeamID    *uint   `json:"fleet_id"`
	TeamName  *string `json:"fleet_name"`
}

func (a ActivityTypeDeletedDeclarationAsset) ActivityName() string {
	return "deleted_apple_asset_declaration"
}

type ActivityTypeEditedDeclarationAsset struct {
	AssetName string  `json:"asset_name"`
	TeamID    *uint   `json:"fleet_id"`
	TeamName  *string `json:"fleet_name"`
}

func (a ActivityTypeEditedDeclarationAsset) ActivityName() string {
	return "edited_apple_asset_declaration"
}

type ActivityTypeResentConfigurationProfile struct {
	HostID          *uint   `json:"host_id"`
	HostDisplayName *string `json:"host_display_name"`
	ProfileName     string  `json:"profile_name"`
	ProfileUUID     string  `json:"profile_uuid"`
	PolicyID        *uint   `json:"policy_id"`   // null on manual resend
	PolicyName      *string `json:"policy_name"` // null on manual resend
}

func (a ActivityTypeResentConfigurationProfile) ActivityName() string {
	return "resent_configuration_profile"
}

func (a ActivityTypeResentConfigurationProfile) WasFromAutomation() bool {
	return a.PolicyID != nil
}

// HostIDs links the activity to the host whose profile was resent. Without it no
// activity_host_past row is written, and the activity is invisible to every feed that joins
// through that table — including the policy automation feed.
func (a ActivityTypeResentConfigurationProfile) HostIDs() []uint {
	if a.HostID == nil {
		return nil
	}
	return []uint{*a.HostID}
}

type ActivityTypeResentConfigurationProfileBatch struct {
	ProfileName string `json:"profile_name"`
	ProfileUUID string `json:"profile_uuid"`
	HostCount   int64  `json:"host_count"`
}

func (a ActivityTypeResentConfigurationProfileBatch) ActivityName() string {
	return "resent_configuration_profile_batch"
}

type ActivityTypeInstalledSoftware struct {
	HostID              uint    `json:"host_id"`
	HostDisplayName     string  `json:"host_display_name"`
	SoftwareTitle       string  `json:"software_title"`
	SoftwareDisplayName string  `json:"software_display_name"`
	SoftwarePackage     string  `json:"software_package"`
	HashSHA256          *string `json:"hash_sha256,omitempty"`
	SelfService         bool    `json:"self_service"`
	InstallUUID         string  `json:"install_uuid"`
	Status              string  `json:"status"`
	Source              *string `json:"source,omitempty"`
	PolicyID            *uint   `json:"policy_id"`
	PolicyName          *string `json:"policy_name"`
	FromSetupExperience bool    `json:"from_setup_experience"`
	CommandUUID         string  `json:"command_uuid,omitempty"`
	FailureReason       string  `json:"failure_reason,omitempty"`
	// SkippedInstall is set on any app-open skip; Status is then "failed_install".
	SkippedInstall bool `json:"skipped_install,omitempty"`
	// PatchWhenClosed, NotifyBeforePatching, and PatchDeadline are mutually
	// exclusive and only one is true on a given skip. They distinguish the three
	// skip variants so consumers can show the right explanation copy without
	// substring-matching pre_install_output (which the automation activities
	// endpoint returns raw, before EnhanceOutputDetails runs).
	PatchWhenClosed      bool `json:"patch_when_closed"`
	NotifyBeforePatching bool `json:"notify_before_patching,omitempty"`
	PatchDeadline        bool `json:"patch_deadline,omitempty"`
}

func (a ActivityTypeInstalledSoftware) ActivityName() string {
	return "installed_software"
}

func (a ActivityTypeInstalledSoftware) HostIDs() []uint {
	return []uint{a.HostID}
}

// HostOnly hides patch-when-closed skips from the global activity feed; they
// stay on the host activity feed. Skips fire on every policy re-eval while the
// app is open, which is too noisy globally.
func (a ActivityTypeInstalledSoftware) HostOnly() bool {
	return a.SkippedInstall
}

func (a ActivityTypeInstalledSoftware) WasFromAutomation() bool {
	return a.PolicyID != nil || a.FromSetupExperience
}

func (a ActivityTypeInstalledSoftware) MustActivateNextUpcomingActivity() bool {
	// for in-house apps, we only activate the next upcoming activity if the
	// installation failed, because if it succeeded (and in this case, it only
	// means the command to install succeeded), we only activate the next
	// activity when we verify the app is actually installed.
	return a.CommandUUID != "" && a.Status != string(SoftwareInstalled)
}

func (a ActivityTypeInstalledSoftware) ActivateNextUpcomingActivityArgs() (uint, string) {
	return a.HostID, a.CommandUUID
}

// NotifySoftwareTitle carries one app's identity in a notify-before-patching
// activity. DisplayName is nil unless an admin set a per-team override, so the
// renderer can distinguish "no override" from "override equals the raw name".
type NotifySoftwareTitle struct {
	Title       string  `json:"title"`
	DisplayName *string `json:"display_name,omitempty"`
	TitleID     uint    `json:"title_id,omitempty"`
}

type ActivityTypeNotifiedEndUserBeforePatching struct {
	HostID                uint   `json:"host_id"`
	HostDisplayName       string `json:"host_display_name"`
	PatchNotificationUUID string `json:"patch_notification_uuid"`
	// SoftwareTitles is the legacy flat list, kept so pre-override activity rows
	// still render. New activities also populate Software, which the UI prefers.
	SoftwareTitles    []string              `json:"software_titles"`
	Software          []NotifySoftwareTitle `json:"software,omitempty"`
	PolicyIDs         []uint                `json:"policy_ids"`
	TimeBefore        int                   `json:"time_before"`
	InstallAt         *time.Time            `json:"install_at"`
	Status            string                `json:"status"`
	ScriptExecutionID string                `json:"script_execution_id,omitempty"`
	// Notification script exit code. Lets the activities table render the failure
	// reason (e.g. screen locked) without a per-row fetch of the script result.
	ExitCode *int64 `json:"exit_code,omitempty"`
}

func (a ActivityTypeNotifiedEndUserBeforePatching) ActivityName() string {
	return "notified_end_user_before_patching"
}

func (a ActivityTypeNotifiedEndUserBeforePatching) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeNotifiedEndUserBeforePatching) WasFromAutomation() bool {
	return len(a.PolicyIDs) > 0
}

type ActivityTypeUninstalledSoftware struct {
	HostID              uint    `json:"host_id"`
	HostDisplayName     string  `json:"host_display_name"`
	SoftwareTitle       string  `json:"software_title"`
	SoftwareDisplayName string  `json:"software_display_name"`
	ExecutionID         string  `json:"script_execution_id"`
	SelfService         bool    `json:"self_service"`
	Status              string  `json:"status"`
	Source              *string `json:"source,omitempty"`
}

func (a ActivityTypeUninstalledSoftware) ActivityName() string {
	return "uninstalled_software"
}

func (a ActivityTypeUninstalledSoftware) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeInstalledAllSelfServiceSoftware struct {
	HostID                  uint    `json:"host_id"`
	HostDisplayName         string  `json:"host_display_name"`
	SelfServiceCategoryID   *uint   `json:"self_service_category_id"`
	SelfServiceCategoryName *string `json:"self_service_category_name"`
	SoftwareTitlesCount     uint    `json:"software_titles_count"`
}

func (a ActivityTypeInstalledAllSelfServiceSoftware) ActivityName() string {
	return "installed_all_self_service_software"
}

func (a ActivityTypeInstalledAllSelfServiceSoftware) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivitySoftwareLabel struct {
	Name string `json:"name"`
	ID   uint   `json:"id"`
}

type ActivityTypeAddedSoftware struct {
	SoftwareTitle       string                  `json:"software_title"`
	SoftwarePackage     string                  `json:"software_package"`
	TeamName            *string                 `json:"fleet_name"`
	TeamID              *uint                   `json:"fleet_id"`
	SelfService         bool                    `json:"self_service"`
	SoftwareTitleID     uint                    `json:"software_title_id"`
	SoftwareDisplayName string                  `json:"software_display_name"`
	LabelsIncludeAny    []ActivitySoftwareLabel `json:"labels_include_any,omitempty"`
	LabelsExcludeAny    []ActivitySoftwareLabel `json:"labels_exclude_any,omitempty"`
	LabelsIncludeAll    []ActivitySoftwareLabel `json:"labels_include_all,omitempty"`
}

func (a ActivityTypeAddedSoftware) ActivityName() string {
	return "added_software"
}

type ActivityTypeEditedSoftware struct {
	SoftwareTitle       string                  `json:"software_title"`
	SoftwarePackage     *string                 `json:"software_package"`
	TeamName            *string                 `json:"fleet_name"`
	TeamID              *uint                   `json:"fleet_id"`
	SelfService         bool                    `json:"self_service"`
	SoftwareIconURL     *string                 `json:"software_icon_url"`
	LabelsIncludeAny    []ActivitySoftwareLabel `json:"labels_include_any,omitempty"`
	LabelsExcludeAny    []ActivitySoftwareLabel `json:"labels_exclude_any,omitempty"`
	LabelsIncludeAll    []ActivitySoftwareLabel `json:"labels_include_all,omitempty"`
	SoftwareTitleID     uint                    `json:"software_title_id"`
	SoftwareDisplayName string                  `json:"software_display_name"`
	PinnedVersion       *string                 `json:"pinned_version"`
}

func (a ActivityTypeEditedSoftware) ActivityName() string {
	return "edited_software"
}

type ActivityTypeDeletedSoftware struct {
	SoftwareTitle       string                  `json:"software_title"`
	SoftwarePackage     string                  `json:"software_package"`
	TeamName            *string                 `json:"fleet_name"`
	TeamID              *uint                   `json:"fleet_id"`
	SelfService         bool                    `json:"self_service"`
	SoftwareIconURL     *string                 `json:"software_icon_url"`
	SoftwareDisplayName string                  `json:"software_display_name"`
	LabelsIncludeAny    []ActivitySoftwareLabel `json:"labels_include_any,omitempty"`
	LabelsExcludeAny    []ActivitySoftwareLabel `json:"labels_exclude_any,omitempty"`
	LabelsIncludeAll    []ActivitySoftwareLabel `json:"labels_include_all,omitempty"`
}

func (a ActivityTypeDeletedSoftware) ActivityName() string {
	return "deleted_software"
}

type ActivityTypeChangedOrgLogo struct {
	Mode string `json:"mode"`
}

func (a ActivityTypeChangedOrgLogo) ActivityName() string {
	return "changed_org_logo"
}

type ActivityTypeDeletedOrgLogo struct {
	Mode string `json:"mode"`
}

func (a ActivityTypeDeletedOrgLogo) ActivityName() string {
	return "deleted_org_logo"
}

// LogRoleChangeActivities logs activities for each role change, globally and one for each change in teams.
// If jit is true, the activities are marked as originating from JIT (just-in-time) SSO provisioning.
func LogRoleChangeActivities(
	ctx context.Context, svc Service, adminUser *User, oldGlobalRole *string, oldTeamRoles []UserTeam, user *User, jit bool,
) error {
	if user.GlobalRole != nil && (oldGlobalRole == nil || *oldGlobalRole != *user.GlobalRole) {
		if err := svc.NewActivity(
			ctx,
			adminUser,
			ActivityTypeChangedUserGlobalRole{
				UserID:    user.ID,
				UserName:  user.Name,
				UserEmail: user.Email,
				Role:      *user.GlobalRole,
				JIT:       jit,
			},
		); err != nil {
			return err
		}
	}
	if user.GlobalRole == nil && oldGlobalRole != nil {
		if err := svc.NewActivity(
			ctx,
			adminUser,
			ActivityTypeDeletedUserGlobalRole{
				UserID:    user.ID,
				UserName:  user.Name,
				UserEmail: user.Email,
				OldRole:   *oldGlobalRole,
				JIT:       jit,
			},
		); err != nil {
			return err
		}
	}
	oldTeamsLookup := make(map[uint]UserTeam, len(oldTeamRoles))
	for _, t := range oldTeamRoles {
		oldTeamsLookup[t.ID] = t
	}

	newTeamsLookup := make(map[uint]struct{}, len(user.Teams))
	for _, t := range user.Teams {
		newTeamsLookup[t.ID] = struct{}{}
		o, ok := oldTeamsLookup[t.ID]
		if ok && o.Role == t.Role {
			continue
		}
		if err := svc.NewActivity(
			ctx,
			adminUser,
			ActivityTypeChangedUserTeamRole{
				UserID:    user.ID,
				UserName:  user.Name,
				UserEmail: user.Email,
				Role:      t.Role,
				TeamID:    t.ID,
				TeamName:  t.Name,
				JIT:       jit,
			},
		); err != nil {
			return err
		}
	}
	for _, o := range oldTeamRoles {
		if _, ok := newTeamsLookup[o.ID]; ok {
			continue
		}
		if err := svc.NewActivity(
			ctx,
			adminUser,
			ActivityTypeDeletedUserTeamRole{
				UserID:    user.ID,
				UserName:  user.Name,
				UserEmail: user.Email,
				Role:      o.Role,
				TeamID:    o.ID,
				TeamName:  o.Name,
				JIT:       jit,
			},
		); err != nil {
			return err
		}
	}
	return nil
}

type ActivityEnabledVPP struct {
	Location string `json:"location"`
}

func (a ActivityEnabledVPP) ActivityName() string {
	return "enabled_vpp"
}

type ActivityDisabledVPP struct {
	Location string `json:"location"`
}

func (a ActivityDisabledVPP) ActivityName() string {
	return "disabled_vpp"
}

type ActivityAddedAppStoreApp struct {
	SoftwareTitle       string                    `json:"software_title"`
	SoftwareTitleId     uint                      `json:"software_title_id"`
	SoftwareDisplayName string                    `json:"software_display_name"`
	AppStoreID          string                    `json:"app_store_id"`
	TeamName            *string                   `json:"fleet_name"`
	TeamID              *uint                     `json:"fleet_id"`
	Platform            InstallableDevicePlatform `json:"platform"`
	SelfService         bool                      `json:"self_service"`
	LabelsIncludeAny    []ActivitySoftwareLabel   `json:"labels_include_any,omitempty"`
	LabelsExcludeAny    []ActivitySoftwareLabel   `json:"labels_exclude_any,omitempty"`
	LabelsIncludeAll    []ActivitySoftwareLabel   `json:"labels_include_all,omitempty"`
	Configuration       json.RawMessage           `json:"configuration,omitempty"`
	AutoUpdateEnabled   *bool                     `json:"auto_update_enabled,omitempty"`
	AutoUpdateStartTime *string                   `json:"auto_update_window_start,omitempty"`
	AutoUpdateEndTime   *string                   `json:"auto_update_window_end,omitempty"`
	VersionName         string                    `json:"version_name"`

	// VPPToken is the token the app was added from. Nil for Google Play apps.
	VPPToken *ActivityVPPToken `json:"vpp_token"`
}

func (a ActivityAddedAppStoreApp) ActivityName() string {
	return "added_app_store_app"
}

type ActivityDeletedAppStoreApp struct {
	SoftwareTitle       string                    `json:"software_title"`
	SoftwareDisplayName string                    `json:"software_display_name"`
	AppStoreID          string                    `json:"app_store_id"`
	TeamName            *string                   `json:"fleet_name"`
	TeamID              *uint                     `json:"fleet_id"`
	Platform            InstallableDevicePlatform `json:"platform"`
	SoftwareIconURL     *string                   `json:"software_icon_url"`
	LabelsIncludeAny    []ActivitySoftwareLabel   `json:"labels_include_any,omitempty"`
	LabelsExcludeAny    []ActivitySoftwareLabel   `json:"labels_exclude_any,omitempty"`
	LabelsIncludeAll    []ActivitySoftwareLabel   `json:"labels_include_all,omitempty"`
	VersionName         string                    `json:"version_name"`
	// Configuration mirrors added/edited App Store app activities so the
	// activity-feed details modal renders the same fields regardless of which
	// verb triggered it. Docs addition to `audit-logs.md` lands in a separate PR.
	Configuration json.RawMessage `json:"configuration,omitempty"`
}

func (a ActivityDeletedAppStoreApp) ActivityName() string {
	return "deleted_app_store_app"
}

type ActivityInstalledAppStoreApp struct {
	HostID                  uint    `json:"host_id"`
	HostDisplayName         string  `json:"host_display_name"`
	SoftwareTitle           string  `json:"software_title"`
	SoftwareDisplayName     string  `json:"software_display_name"`
	AppStoreID              string  `json:"app_store_id"`
	CommandUUID             string  `json:"command_uuid"`
	InstallUUID             string  `json:"install_uuid,omitempty"`
	Status                  string  `json:"status,omitempty"`
	SelfService             bool    `json:"self_service"`
	PolicyID                *uint   `json:"policy_id"`
	PolicyName              *string `json:"policy_name"`
	HostPlatform            string  `json:"host_platform"`
	FromSetupExperience     bool    `json:"from_setup_experience"`
	FromAutoUpdate          bool    `json:"from_auto_update"`
	FailureReason           string  `json:"failure_reason,omitempty"`
	FromConfigurationResend bool    `json:"from_configuration_resend"`
	VersionName             string  `json:"version_name,omitempty"`

	// VPPToken is the token the install used. Nil for Google Play apps and after the token is deleted.
	VPPToken *ActivityVPPToken `json:"vpp_token"`
}

func (a ActivityInstalledAppStoreApp) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityInstalledAppStoreApp) ActivityName() string {
	return "installed_app_store_app"
}

func (a ActivityInstalledAppStoreApp) WasFromAutomation() bool {
	return a.PolicyID != nil || a.FromSetupExperience || a.FromAutoUpdate || a.FromConfigurationResend
}

func (a ActivityInstalledAppStoreApp) MustActivateNextUpcomingActivity() bool {
	// For VPP apps, we only activate the next upcoming activity if the installation
	// failed; successes are activated on install verification.
	// More info on the blank command UUID skip at https://github.com/fleetdm/fleet/pull/43437#discussion_r3074297749
	return a.CommandUUID != "" && a.Status != string(SoftwareInstalled)
}

func (a ActivityInstalledAppStoreApp) ActivateNextUpcomingActivityArgs() (uint, string) {
	return a.HostID, a.CommandUUID
}

type ActivityEditedAppStoreApp struct {
	SoftwareTitle       string                    `json:"software_title"`
	SoftwareTitleID     uint                      `json:"software_title_id"`
	AppStoreID          string                    `json:"app_store_id"`
	TeamName            *string                   `json:"fleet_name"`
	TeamID              *uint                     `json:"fleet_id"`
	Platform            InstallableDevicePlatform `json:"platform"`
	SelfService         bool                      `json:"self_service"`
	SoftwareIconURL     *string                   `json:"software_icon_url"`
	LabelsIncludeAny    []ActivitySoftwareLabel   `json:"labels_include_any,omitempty"`
	LabelsExcludeAny    []ActivitySoftwareLabel   `json:"labels_exclude_any,omitempty"`
	LabelsIncludeAll    []ActivitySoftwareLabel   `json:"labels_include_all,omitempty"`
	SoftwareDisplayName string                    `json:"software_display_name"`
	Configuration       json.RawMessage           `json:"configuration,omitempty"`
	AutoUpdateEnabled   *bool                     `json:"auto_update_enabled,omitempty"`
	AutoUpdateStartTime *string                   `json:"auto_update_window_start,omitempty"`
	AutoUpdateEndTime   *string                   `json:"auto_update_window_end,omitempty"`
	VersionName         string                    `json:"version_name"`

	// VPPToken is the token the app was added from. Nil for Google Play apps.
	VPPToken *ActivityVPPToken `json:"vpp_token"`
}

func (a ActivityEditedAppStoreApp) ActivityName() string {
	return "edited_app_store_app"
}

type ActivityAddedNDESSCEPProxy struct{}

func (a ActivityAddedNDESSCEPProxy) ActivityName() string {
	return "added_ndes_scep_proxy"
}

type ActivityDeletedNDESSCEPProxy struct{}

func (a ActivityDeletedNDESSCEPProxy) ActivityName() string {
	return "deleted_ndes_scep_proxy"
}

type ActivityEditedNDESSCEPProxy struct{}

func (a ActivityEditedNDESSCEPProxy) ActivityName() string {
	return "edited_ndes_scep_proxy"
}

type ActivityAddedCustomSCEPProxy struct {
	Name string `json:"name"`
}

func (a ActivityAddedCustomSCEPProxy) ActivityName() string {
	return "added_custom_scep_proxy"
}

type ActivityDeletedCustomSCEPProxy struct {
	Name string `json:"name"`
}

func (a ActivityDeletedCustomSCEPProxy) ActivityName() string {
	return "deleted_custom_scep_proxy"
}

type ActivityEditedCustomSCEPProxy struct {
	Name string `json:"name"`
}

func (a ActivityEditedCustomSCEPProxy) ActivityName() string {
	return "edited_custom_scep_proxy"
}

type ActivityAddedDigiCert struct {
	Name string `json:"name"`
}

func (a ActivityAddedDigiCert) ActivityName() string {
	return "added_digicert"
}

type ActivityDeletedDigiCert struct {
	Name string `json:"name"`
}

func (a ActivityDeletedDigiCert) ActivityName() string {
	return "deleted_digicert"
}

type ActivityEditedDigiCert struct {
	Name string `json:"name"`
}

func (a ActivityEditedDigiCert) ActivityName() string {
	return "edited_digicert"
}

type ActivityAddedHydrant struct {
	Name string `json:"name"`
}

func (a ActivityAddedHydrant) ActivityName() string {
	return "added_hydrant"
}

type ActivityDeletedHydrant struct {
	Name string `json:"name"`
}

func (a ActivityDeletedHydrant) ActivityName() string {
	return "deleted_hydrant"
}

type ActivityEditedHydrant struct {
	Name string `json:"name"`
}

func (a ActivityEditedHydrant) ActivityName() string {
	return "edited_hydrant"
}

type ActivityAddedCustomESTProxy struct {
	Name string `json:"name"`
}

func (a ActivityAddedCustomESTProxy) ActivityName() string {
	return "added_custom_est_proxy"
}

type ActivityDeletedCustomESTProxy struct {
	Name string `json:"name"`
}

func (a ActivityDeletedCustomESTProxy) ActivityName() string {
	return "deleted_custom_est_proxy"
}

type ActivityEditedCustomESTProxy struct {
	Name string `json:"name"`
}

func (a ActivityEditedCustomESTProxy) ActivityName() string {
	return "edited_custom_est_proxy"
}

type ActivityAddedSmallstep struct {
	Name string `json:"name"`
}

func (a ActivityAddedSmallstep) ActivityName() string {
	return "added_smallstep"
}

type ActivityDeletedSmallstep struct {
	Name string `json:"name"`
}

func (a ActivityDeletedSmallstep) ActivityName() string {
	return "deleted_smallstep"
}

type ActivityEditedSmallstep struct {
	Name string `json:"name"`
}

func (a ActivityEditedSmallstep) ActivityName() string {
	return "edited_smallstep"
}

type ActivityAddedEJBCA struct {
	Name string `json:"name"`
}

func (a ActivityAddedEJBCA) ActivityName() string {
	return "added_ejbca"
}

type ActivityDeletedEJBCA struct {
	Name string `json:"name"`
}

func (a ActivityDeletedEJBCA) ActivityName() string {
	return "deleted_ejbca"
}

type ActivityEditedEJBCA struct {
	Name string `json:"name"`
}

func (a ActivityEditedEJBCA) ActivityName() string {
	return "edited_ejbca"
}

type ActivityAddedGoogleCAS struct {
	Name string `json:"name"`
}

func (a ActivityAddedGoogleCAS) ActivityName() string {
	return "added_google_cas"
}

type ActivityDeletedGoogleCAS struct {
	Name string `json:"name"`
}

func (a ActivityDeletedGoogleCAS) ActivityName() string {
	return "deleted_google_cas"
}

type ActivityEditedGoogleCAS struct {
	Name string `json:"name"`
}

func (a ActivityEditedGoogleCAS) ActivityName() string {
	return "edited_google_cas"
}

type ActivityTypeEnabledAndroidMDM struct{}

func (a ActivityTypeEnabledAndroidMDM) ActivityName() string { return "enabled_android_mdm" }

type ActivityTypeDisabledAndroidMDM struct{}

func (a ActivityTypeDisabledAndroidMDM) ActivityName() string { return "disabled_android_mdm" }

type ActivityTypeCanceledRunScript struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	ScriptName      string `json:"script_name"`
}

func (a ActivityTypeCanceledRunScript) ActivityName() string {
	return "canceled_run_script"
}

func (a ActivityTypeCanceledRunScript) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeCanceledMDMCommand struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	// CommandType is the raw MDM request type, e.g. "DeviceLock".
	CommandType string `json:"command_type"`
}

func (a ActivityTypeCanceledMDMCommand) ActivityName() string {
	return "canceled_mdm_command"
}

func (a ActivityTypeCanceledMDMCommand) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeCanceledInstallSoftware struct {
	HostID              uint   `json:"host_id"`
	HostDisplayName     string `json:"host_display_name"`
	SoftwareTitle       string `json:"software_title"`
	SoftwareDisplayName string `json:"software_display_name"`
	SoftwareTitleID     uint   `json:"software_title_id"`
	FromSetupExperience bool   `json:"from_setup_experience"`
}

func (a ActivityTypeCanceledInstallSoftware) ActivityName() string {
	return "canceled_install_software"
}

func (a ActivityTypeCanceledInstallSoftware) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeCanceledInstallSoftware) WasFromAutomation() bool {
	return a.FromSetupExperience
}

type ActivityTypeCanceledUninstallSoftware struct {
	HostID              uint   `json:"host_id"`
	HostDisplayName     string `json:"host_display_name"`
	SoftwareTitle       string `json:"software_title"`
	SoftwareDisplayName string `json:"software_display_name"`
	SoftwareTitleID     uint   `json:"software_title_id"`
}

func (a ActivityTypeCanceledUninstallSoftware) ActivityName() string {
	return "canceled_uninstall_software"
}

func (a ActivityTypeCanceledUninstallSoftware) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityUninstalledAppStoreApp struct {
	HostID              uint   `json:"host_id"`
	HostDisplayName     string `json:"host_display_name"`
	SoftwareTitle       string `json:"software_title"`
	SoftwareDisplayName string `json:"software_display_name"`
	AppStoreID          string `json:"app_store_id"`
	ExecutionID         string `json:"script_execution_id"`
	SelfService         bool   `json:"self_service"`
	Status              string `json:"status"`
	HostPlatform        string `json:"host_platform"`
	VersionName         string `json:"version_name,omitempty"`
}

func (a ActivityUninstalledAppStoreApp) ActivityName() string {
	return "uninstalled_app_store_app"
}

func (a ActivityUninstalledAppStoreApp) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityCanceledUninstallAppStoreApp struct {
	HostID              uint   `json:"host_id"`
	HostDisplayName     string `json:"host_display_name"`
	SoftwareTitle       string `json:"software_title"`
	SoftwareDisplayName string `json:"software_display_name"`
	SoftwareTitleID     uint   `json:"software_title_id"`
	VersionName         string `json:"version_name,omitempty"`
}

func (a ActivityCanceledUninstallAppStoreApp) ActivityName() string {
	return "canceled_uninstall_app_store_app"
}

func (a ActivityCanceledUninstallAppStoreApp) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeCanceledInstallAppStoreApp struct {
	HostID              uint   `json:"host_id"`
	HostDisplayName     string `json:"host_display_name"`
	SoftwareTitle       string `json:"software_title"`
	SoftwareDisplayName string `json:"software_display_name"`
	SoftwareTitleID     uint   `json:"software_title_id"`
	FromSetupExperience bool   `json:"from_setup_experience"`
	VersionName         string `json:"version_name,omitempty"`
	HostPlatform        string `json:"host_platform"`
}

func (a ActivityTypeCanceledInstallAppStoreApp) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeCanceledInstallAppStoreApp) ActivityName() string {
	return "canceled_install_app_store_app"
}

func (a ActivityTypeCanceledInstallAppStoreApp) WasFromAutomation() bool {
	return a.FromSetupExperience
}

type ActivityTypeRanScriptBatch struct {
	ScriptName       string `json:"script_name"`
	BatchExecutionID string `json:"batch_execution_id"`
	HostCount        uint   `json:"host_count"`
	TeamID           *uint  `json:"fleet_id"`
}

func (a ActivityTypeRanScriptBatch) ActivityName() string {
	return "ran_script_batch"
}

type ActivityTypeBatchScriptScheduled struct {
	BatchExecutionID string     `json:"batch_execution_id"`
	ScriptName       *string    `json:"script_name,omitempty"`
	HostCount        uint       `json:"host_count"`
	TeamID           *uint      `json:"fleet_id"`
	NotBefore        *time.Time `json:"not_before"`
}

func (a ActivityTypeBatchScriptScheduled) ActivityName() string {
	return "scheduled_script_batch"
}

type ActivityTypeBatchScriptCanceled struct {
	BatchExecutionID string `json:"batch_execution_id"`
	ScriptName       string `json:"script_name"`
	HostCount        uint   `json:"host_count"`
	CanceledCount    uint   `json:"canceled_count"`
}

func (a ActivityTypeBatchScriptCanceled) ActivityName() string {
	return "canceled_script_batch"
}

type ActivityTypeAddedConditionalAccessIntegrationMicrosoft struct{}

func (a ActivityTypeAddedConditionalAccessIntegrationMicrosoft) ActivityName() string {
	return "added_conditional_access_integration_microsoft"
}

type ActivityTypeEditedConditionalAccessIntegrationMicrosoft EntraConditionalAccessSettings

func (a ActivityTypeEditedConditionalAccessIntegrationMicrosoft) ActivityName() string {
	return "edited_conditional_access_integration_microsoft"
}

type ActivityTypeDeletedConditionalAccessIntegrationMicrosoft struct{}

func (a ActivityTypeDeletedConditionalAccessIntegrationMicrosoft) ActivityName() string {
	return "deleted_conditional_access_integration_microsoft"
}

type ActivityTypeAddedConditionalAccessIntegrationGoogle struct{}

func (a ActivityTypeAddedConditionalAccessIntegrationGoogle) ActivityName() string {
	return "added_conditional_access_integration_google"
}

type ActivityTypeDeletedConditionalAccessIntegrationGoogle struct{}

func (a ActivityTypeDeletedConditionalAccessIntegrationGoogle) ActivityName() string {
	return "deleted_conditional_access_integration_google"
}

type ActivityTypeEditedConditionalAccessIntegrationGoogle struct{}

func (a ActivityTypeEditedConditionalAccessIntegrationGoogle) ActivityName() string {
	return "edited_conditional_access_integration_google"
}

type ActivityTypeAddedConditionalAccessOkta struct{}

func (a ActivityTypeAddedConditionalAccessOkta) ActivityName() string {
	return "added_conditional_access_okta"
}

type ActivityTypeDeletedConditionalAccessOkta struct{}

func (a ActivityTypeDeletedConditionalAccessOkta) ActivityName() string {
	return "deleted_conditional_access_okta"
}

type ActivityTypeAddedGoogleWorkspaceIntegration struct {
	Domain string `json:"domain"`
}

func (a ActivityTypeAddedGoogleWorkspaceIntegration) ActivityName() string {
	return "added_google_workspace_integration"
}

type ActivityTypeEditedGoogleWorkspaceIntegration struct {
	Domain string `json:"domain"`
}

func (a ActivityTypeEditedGoogleWorkspaceIntegration) ActivityName() string {
	return "edited_google_workspace_integration"
}

type ActivityTypeDeletedGoogleWorkspaceIntegration struct {
	Domain string `json:"domain"`
}

func (a ActivityTypeDeletedGoogleWorkspaceIntegration) ActivityName() string {
	return "deleted_google_workspace_integration"
}

type ActivityTypeEnabledConditionalAccessAutomations struct {
	TeamID   *uint  `json:"fleet_id"`
	TeamName string `json:"fleet_name"`
}

func (a ActivityTypeEnabledConditionalAccessAutomations) ActivityName() string {
	return "enabled_conditional_access_automations"
}

type ActivityTypeDisabledConditionalAccessAutomations struct {
	TeamID   *uint  `json:"fleet_id"`
	TeamName string `json:"fleet_name"`
}

func (a ActivityTypeDisabledConditionalAccessAutomations) ActivityName() string {
	return "disabled_conditional_access_automations"
}

type ActivityTypeUpdateConditionalAccessBypass struct {
	BypassDisabled bool `json:"bypass_disabled"`
}

func (a ActivityTypeUpdateConditionalAccessBypass) ActivityName() string {
	return "update_conditional_access_bypass"
}

type ActivityTypeHostBypassedConditionalAccess struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	IdPFullName     string `json:"idp_full_name"`
}

func (a ActivityTypeHostBypassedConditionalAccess) ActivityName() string {
	return "host_bypassed_conditional_access"
}

// ActivityTypeBoundHostToIdPAccount records a new or changed host <-> IdP
// account link.
type ActivityTypeBoundHostToIdPAccount struct {
	HostUUID string `json:"host_uuid"`
	// IdPEmail is the account the host is now linked to.
	IdPEmail string `json:"idp_email"`
	// ReplacedIdPEmail is the account the host was bound to beforehand, empty
	// when it had no binding.
	ReplacedIdPEmail string `json:"replaced_idp_email,omitempty"`
}

func (a ActivityTypeBoundHostToIdPAccount) ActivityName() string {
	return "bound_host_to_idp_account"
}

func (a ActivityTypeBoundHostToIdPAccount) WasFromAutomation() bool {
	return true
}

// ActivityTypeUnboundHostFromIdPAccount records the removal of a host's IdP
// account link.
type ActivityTypeUnboundHostFromIdPAccount struct {
	HostUUID string `json:"host_uuid"`
	// IdPEmail is the account the host was linked to.
	IdPEmail string `json:"idp_email"`
}

func (a ActivityTypeUnboundHostFromIdPAccount) ActivityName() string {
	return "unbound_host_from_idp_account"
}

func (a ActivityTypeUnboundHostFromIdPAccount) WasFromAutomation() bool {
	return true
}

// ActivityTypeRefusedHostIdPAccountChange records an MDM SSO sign-in that would
// have taken over the IdP account of a host that had already enrolled.
type ActivityTypeRefusedHostIdPAccountChange struct {
	HostUUID string `json:"host_uuid"`
	// IdPEmail is the account that signed in and was not linked.
	IdPEmail string `json:"idp_email"`
	// ExistingIdPEmail is the account the host stays linked to.
	ExistingIdPEmail string `json:"existing_idp_email"`
}

func (a ActivityTypeRefusedHostIdPAccountChange) ActivityName() string {
	return "refused_host_idp_account_change"
}

func (a ActivityTypeRefusedHostIdPAccountChange) WasFromAutomation() bool {
	return true
}

type ActivityTypeEscrowedDiskEncryptionKey struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeEscrowedDiskEncryptionKey) ActivityName() string {
	return "escrowed_disk_encryption_key"
}

func (a ActivityTypeEscrowedDiskEncryptionKey) WasFromAutomation() bool {
	return true
}

type ActivityCreatedCustomVariable struct {
	CustomVariableID   uint   `json:"custom_variable_id"`
	CustomVariableName string `json:"custom_variable_name"`
}

func (a ActivityCreatedCustomVariable) ActivityName() string {
	return "created_custom_variable"
}

type ActivityUpdatedCustomVariable struct {
	CustomVariableName string `json:"custom_variable_name"`
}

func (a ActivityUpdatedCustomVariable) ActivityName() string {
	return "updated_custom_variable"
}

type ActivityDeletedCustomVariable struct {
	CustomVariableID   uint   `json:"custom_variable_id"`
	CustomVariableName string `json:"custom_variable_name"`
}

func (a ActivityDeletedCustomVariable) ActivityName() string {
	return "deleted_custom_variable"
}

type ActivityTypeCreatedCustomHostVital struct {
	CustomHostVitalID   uint   `json:"custom_host_vital_id"`
	CustomHostVitalName string `json:"custom_host_vital_name"`
}

func (a ActivityTypeCreatedCustomHostVital) ActivityName() string {
	return "created_custom_host_vital"
}

type ActivityTypeEditedCustomHostVital struct {
	CustomHostVitalID   uint   `json:"custom_host_vital_id"`
	CustomHostVitalName string `json:"custom_host_vital_name"`
}

func (a ActivityTypeEditedCustomHostVital) ActivityName() string {
	return "edited_custom_host_vital"
}

type ActivityTypeDeletedCustomHostVital struct {
	CustomHostVitalID   uint   `json:"custom_host_vital_id"`
	CustomHostVitalName string `json:"custom_host_vital_name"`
}

func (a ActivityTypeDeletedCustomHostVital) ActivityName() string {
	return "deleted_custom_host_vital"
}

type ActivityTypeEditedCustomHostVitalValue struct {
	HostID              uint   `json:"host_id"`
	HostDisplayName     string `json:"host_display_name"`
	CustomHostVitalID   uint   `json:"custom_host_vital_id"`
	CustomHostVitalName string `json:"custom_host_vital_name"`
}

func (a ActivityTypeEditedCustomHostVitalValue) ActivityName() string {
	return "edited_custom_host_vital_value"
}

func (a ActivityTypeEditedCustomHostVitalValue) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityEditedSetupExperienceSoftware struct {
	Platform string `json:"platform"`
	TeamID   uint   `json:"fleet_id"`
	TeamName string `json:"fleet_name"`
}

func (a ActivityEditedSetupExperienceSoftware) ActivityName() string {
	return "edited_setup_experience_software"
}

type ActivityCreatedSetupExperienceScript struct {
	FleetID    *uint   `json:"fleet_id"`
	FleetName  *string `json:"fleet_name"`
	ScriptName string  `json:"script_name"`
}

func (a ActivityCreatedSetupExperienceScript) ActivityName() string {
	return "created_setup_experience_script"
}

type ActivityDeletedSetupExperienceScript struct {
	FleetID    *uint   `json:"fleet_id"`
	FleetName  *string `json:"fleet_name"`
	ScriptName string  `json:"script_name"`
}

func (a ActivityDeletedSetupExperienceScript) ActivityName() string {
	return "deleted_setup_experience_script"
}

type ActivityTypeCreatedAndroidProfile struct {
	ProfileName string  `json:"profile_name"`
	TeamID      *uint   `json:"fleet_id"`
	TeamName    *string `json:"fleet_name"`
}

func (a ActivityTypeCreatedAndroidProfile) ActivityName() string {
	return "created_android_profile"
}

type ActivityTypeDeletedAndroidProfile struct {
	ProfileName string  `json:"profile_name"`
	TeamID      *uint   `json:"fleet_id"`
	TeamName    *string `json:"fleet_name"`
}

func (a ActivityTypeDeletedAndroidProfile) ActivityName() string {
	return "deleted_android_profile"
}

type ActivityTypeEditedAndroidProfile struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
	// ProfileName is set only when a single profile was edited in place;
	// fleetctl/GitOps batch edits omit it.
	ProfileName string `json:"profile_name,omitempty"`
}

func (a ActivityTypeEditedAndroidProfile) ActivityName() string {
	return "edited_android_profile"
}

type ActivityTypeEditedAndroidCertificate struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeEditedAndroidCertificate) ActivityName() string {
	return "edited_android_certificate"
}

type ActivityTypeResentCertificate struct {
	HostID                uint   `json:"host_id"`
	HostDisplayName       string `json:"host_display_name"`
	CertificateTemplateID uint   `json:"certificate_template_id"`
	CertificateName       string `json:"certificate_name"`
	Automated             bool   `json:"-"`
}

func (a ActivityTypeResentCertificate) ActivityName() string {
	return "resent_certificate"
}

func (a ActivityTypeResentCertificate) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeResentCertificate) WasFromAutomation() bool {
	return a.Automated
}

type ActivityTypeSetHostGoogleDeviceID struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	GoogleDeviceID  string `json:"google_device_id"`
	// GoogleEmail is the Google account that signed in. A sign-in is the only record of who
	// bound the host; a Fleet user setting the ID names no account.
	GoogleEmail string `json:"google_email,omitempty"`
	// Automated is set when the end user's Google sign-in or the sync cron bound the host,
	// not a Fleet user.
	Automated bool `json:"-"`
}

func (a ActivityTypeSetHostGoogleDeviceID) ActivityName() string {
	return "set_host_google_device_id"
}

func (a ActivityTypeSetHostGoogleDeviceID) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeSetHostGoogleDeviceID) WasFromAutomation() bool {
	return a.Automated
}

type ActivityTypeDeletedHostGoogleDeviceID struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	GoogleDeviceID  string `json:"google_device_id"`
}

func (a ActivityTypeDeletedHostGoogleDeviceID) ActivityName() string {
	return "deleted_host_google_device_id"
}

func (a ActivityTypeDeletedHostGoogleDeviceID) HostIDs() []uint {
	return []uint{a.HostID}
}

// ActivityTypeSetHostEntraDeviceID records the Entra device ID an iOS or iPadOS host got from a
// Microsoft sign-in in the Self-service web clip.
type ActivityTypeSetHostEntraDeviceID struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	EntraDeviceID   string `json:"entra_device_id"`
	// EntraUserPrincipalName is the Microsoft account that signed in.
	EntraUserPrincipalName string `json:"entra_user_principal_name"`
	// ReplacedEntraDeviceID is the host's previous ID, empty when it had none or it didn't change.
	ReplacedEntraDeviceID string `json:"replaced_entra_device_id,omitempty"`
}

func (a ActivityTypeSetHostEntraDeviceID) ActivityName() string {
	return "set_host_entra_device_id"
}

func (a ActivityTypeSetHostEntraDeviceID) HostIDs() []uint {
	return []uint{a.HostID}
}

// WasFromAutomation is always true: the end user signed in, not a Fleet user.
func (a ActivityTypeSetHostEntraDeviceID) WasFromAutomation() bool {
	return true
}

type ActivityTypeEditedHostIdpData struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	HostIdPUsername string `json:"host_idp_username"`
}

func (a ActivityTypeEditedHostIdpData) ActivityName() string {
	return "edited_host_idp_data"
}

type ActivityTypeAddedCertificate struct {
	Name     string  `json:"name"`
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeAddedCertificate) ActivityName() string {
	return "added_certificate"
}

type ActivityTypeDeletedCertificate struct {
	Name     string  `json:"name"`
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeDeletedCertificate) ActivityName() string {
	return "deleted_certificate"
}

type ActivityTypeAddedMicrosoftEntraTenant struct {
	TenantID string `json:"tenant_id"`
}

func (a ActivityTypeAddedMicrosoftEntraTenant) ActivityName() string {
	return "added_microsoft_entra_tenant"
}

type ActivityTypeDeletedMicrosoftEntraTenant struct {
	TenantID string `json:"tenant_id"`
}

func (a ActivityTypeDeletedMicrosoftEntraTenant) ActivityName() string {
	return "deleted_microsoft_entra_tenant"
}

type ActivityTypeAddedMicrosoftEntraClientID struct {
	ClientID string `json:"client_id"`
}

func (a ActivityTypeAddedMicrosoftEntraClientID) ActivityName() string {
	return "added_microsoft_entra_client_id"
}

type ActivityTypeDeletedMicrosoftEntraClientID struct {
	ClientID string `json:"client_id"`
}

func (a ActivityTypeDeletedMicrosoftEntraClientID) ActivityName() string {
	return "deleted_microsoft_entra_client_id"
}

// The three activities below track the Microsoft Graph credential Fleet uses to read Windows Autopilot devices. Only
// the tenant ID is recorded, which is sufficient.

type ActivityTypeAddedMicrosoftGraphCredential struct {
	TenantID string `json:"tenant_id"`
}

func (a ActivityTypeAddedMicrosoftGraphCredential) ActivityName() string {
	return "added_microsoft_graph_credential"
}

type ActivityTypeEditedMicrosoftGraphCredential struct {
	TenantID string `json:"tenant_id"`
}

func (a ActivityTypeEditedMicrosoftGraphCredential) ActivityName() string {
	return "edited_microsoft_graph_credential"
}

type ActivityTypeDeletedMicrosoftGraphCredential struct {
	TenantID string `json:"tenant_id"`
}

func (a ActivityTypeDeletedMicrosoftGraphCredential) ActivityName() string {
	return "deleted_microsoft_graph_credential"
}

// ActivityTypeEditedWindowsEnrollmentDefaultFleet is logged when the default fleet for new
// user-driven Windows MDM enrollments changes. Both fields are null when the default is cleared.
type ActivityTypeEditedWindowsEnrollmentDefaultFleet struct {
	FleetID   *uint   `json:"fleet_id"`
	FleetName *string `json:"fleet_name"`
}

func (a ActivityTypeEditedWindowsEnrollmentDefaultFleet) ActivityName() string {
	return "edited_windows_enrollment_default_fleet"
}

type ActivityTypeEditedEnrollSecrets struct {
	TeamID   *uint   `json:"fleet_id"`
	TeamName *string `json:"fleet_name"`
}

func (a ActivityTypeEditedEnrollSecrets) ActivityName() string {
	return "edited_enroll_secrets"
}

type ActivityTypeInstalledCertificate struct {
	HostID                uint   `json:"host_id"`
	HostDisplayName       string `json:"host_display_name"`
	CertificateTemplateID uint   `json:"certificate_template_id"`
	CertificateName       string `json:"certificate_name"`
	Status                string `json:"status"`
	Detail                string `json:"detail,omitempty"`
}

func (a ActivityTypeInstalledCertificate) ActivityName() string {
	return "installed_certificate"
}

func (a ActivityTypeInstalledCertificate) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeInstalledCertificate) WasFromAutomation() bool {
	return true
}

func (a ActivityTypeInstalledCertificate) HostOnly() bool {
	return true
}

type ActivityTypeClearedPasscode struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
}

func (a ActivityTypeClearedPasscode) ActivityName() string {
	return "cleared_passcode"
}

func (a ActivityTypeClearedPasscode) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeCanceledSetupExperience struct {
	HostID              uint   `json:"host_id"`
	HostDisplayName     string `json:"host_display_name"`
	SoftwareTitle       string `json:"software_title"`
	SoftwareDisplayName string `json:"software_display_name"`
	SoftwareTitleID     uint   `json:"software_title_id"`
}

func (a ActivityTypeCanceledSetupExperience) ActivityName() string {
	return "canceled_setup_experience"
}

func (a ActivityTypeCanceledSetupExperience) HostIDs() []uint {
	return []uint{a.HostID}
}

func (a ActivityTypeCanceledSetupExperience) WasFromAutomation() bool {
	return true
}

type ActivityTypeFailedEnrollmentProfileRenewal struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	CommandUUID     string `json:"command_uuid"`
}

func (a ActivityTypeFailedEnrollmentProfileRenewal) ActivityName() string {
	return "failed_enrollment_profile_renewal"
}

func (a ActivityTypeFailedEnrollmentProfileRenewal) WasFromAutomation() bool {
	return true
}

func (a ActivityTypeFailedEnrollmentProfileRenewal) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeCreatedLabel struct {
	ID        uint    `json:"label_id"`
	Name      string  `json:"label_name"`
	FleetID   *uint   `json:"fleet_id,omitempty"`
	FleetName *string `json:"fleet_name,omitempty"`
}

func (a ActivityTypeCreatedLabel) ActivityName() string {
	return "created_label"
}

type ActivityTypeEditedLabel struct {
	ID        uint    `json:"label_id"`
	Name      string  `json:"label_name"`
	FleetID   *uint   `json:"fleet_id,omitempty"`
	FleetName *string `json:"fleet_name,omitempty"`
}

func (a ActivityTypeEditedLabel) ActivityName() string {
	return "edited_label"
}

type ActivityTypeDeletedLabel struct {
	ID        uint    `json:"label_id"`
	Name      string  `json:"label_name"`
	FleetID   *uint   `json:"fleet_id,omitempty"`
	FleetName *string `json:"fleet_name,omitempty"`
}

func (a ActivityTypeDeletedLabel) ActivityName() string {
	return "deleted_label"
}

type ActivityTypeAddedLabelToHost struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	LabelID         uint   `json:"label_id"`
	LabelName       string `json:"label_name"`
}

func (a ActivityTypeAddedLabelToHost) ActivityName() string {
	return "added_label_to_host"
}

func (a ActivityTypeAddedLabelToHost) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeRemovedLabelFromHost struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	LabelID         uint   `json:"label_id"`
	LabelName       string `json:"label_name"`
}

func (a ActivityTypeRemovedLabelFromHost) ActivityName() string {
	return "removed_label_from_host"
}

func (a ActivityTypeRemovedLabelFromHost) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeAddedSelfServiceCategory struct {
	SelfServiceCategoryName string  `json:"self_service_category_name"`
	TeamID                  *uint   `json:"fleet_id"`
	TeamName                *string `json:"fleet_name"`
}

func (a ActivityTypeAddedSelfServiceCategory) ActivityName() string {
	return "added_self_service_category"
}

type ActivityTypeEditedSelfServiceCategory struct {
	SelfServiceCategoryName string  `json:"self_service_category_name"`
	TeamID                  *uint   `json:"fleet_id"`
	TeamName                *string `json:"fleet_name"`
}

func (a ActivityTypeEditedSelfServiceCategory) ActivityName() string {
	return "edited_self_service_category"
}

type ActivityTypeEditedPatchDeadlineSettings struct {
	TeamID   *uint    `json:"fleet_id"`
	TeamName *string  `json:"fleet_name"`
	Days     []string `json:"days"`
	Time     string   `json:"time"`
}

func (a ActivityTypeEditedPatchDeadlineSettings) ActivityName() string {
	return "edited_patch_deadline_settings"
}

type ActivityTypeDeletedSelfServiceCategory struct {
	SelfServiceCategoryName string  `json:"self_service_category_name"`
	TeamID                  *uint   `json:"fleet_id"`
	TeamName                *string `json:"fleet_name"`
}

func (a ActivityTypeDeletedSelfServiceCategory) ActivityName() string {
	return "deleted_self_service_category"
}

// ActivityTypeRanAutomationTicket is recorded when a failing-policy
// ticket automation (Jira or Zendesk) successfully creates the ticket. It is
// associated with every host the failing-policy job targeted. The Type field is
// "jira" or "zendesk". For Jira, TicketKey holds the issue key (e.g. "ENG-24");
// for Zendesk, TicketID holds the numeric ticket ID.
type ActivityTypeRanAutomationTicket struct {
	PolicyID   uint   `json:"policy_id"`
	HostIDList []uint `json:"-"`
	Type       string `json:"type"`
	TicketKey  string `json:"ticket_key,omitempty"`
	TicketID   int64  `json:"ticket_id,omitempty"`
}

func (a ActivityTypeRanAutomationTicket) ActivityName() string {
	return "ran_automation_ticket"
}

func (a ActivityTypeRanAutomationTicket) HostIDs() []uint {
	return a.HostIDList
}

func (a ActivityTypeRanAutomationTicket) WasFromAutomation() bool {
	return true
}

// ActivityTypeFailedAutomationTicket is recorded when a failing-policy
// ticket automation (Jira or Zendesk) can no longer create the ticket after the
// worker exhausts its retries. It is associated with every host the
// failing-policy job targeted. The Type field is "jira" or "zendesk".
type ActivityTypeFailedAutomationTicket struct {
	PolicyID      uint   `json:"policy_id"`
	HostIDList    []uint `json:"-"`
	Type          string `json:"type"`
	ErrorResponse string `json:"error_response"`
}

func (a ActivityTypeFailedAutomationTicket) ActivityName() string {
	return "failed_automation_ticket"
}

func (a ActivityTypeFailedAutomationTicket) HostIDs() []uint {
	return a.HostIDList
}

func (a ActivityTypeFailedAutomationTicket) WasFromAutomation() bool {
	return true
}

// ActivityTypeFailedCalendarPolicyAutomation is recorded when a failing-policy
// calendar (maintenance window) automation is rejected by the remote calendar
// provider while the events cron processes a host. One activity is recorded per
// failing calendar policy the host belongs to, associated with that host.
type ActivityTypeFailedAutomationCalendarEvent struct {
	PolicyID      uint   `json:"policy_id"`
	HostIDList    []uint `json:"-"`
	StatusCode    int    `json:"status_code,omitempty"`
	ErrorResponse string `json:"error_response"`
}

func (a ActivityTypeFailedAutomationCalendarEvent) ActivityName() string {
	return "failed_automation_calendar_event"
}

func (a ActivityTypeFailedAutomationCalendarEvent) HostIDs() []uint {
	return a.HostIDList
}

func (a ActivityTypeFailedAutomationCalendarEvent) WasFromAutomation() bool {
	return true
}

// ActivityTypeRanAutomationCalendarEvent is recorded when a failing-policy
// calendar (maintenance window) automation successfully creates a calendar
// event on the host's calendar while the events cron processes a host. One
// activity is recorded per failing calendar policy the host belongs to,
// associated with that host.
type ActivityTypeRanAutomationCalendarEvent struct {
	PolicyID   uint   `json:"policy_id"`
	HostIDList []uint `json:"-"`
}

func (a ActivityTypeRanAutomationCalendarEvent) ActivityName() string {
	return "ran_automation_calendar_event"
}

func (a ActivityTypeRanAutomationCalendarEvent) HostIDs() []uint {
	return a.HostIDList
}

func (a ActivityTypeRanAutomationCalendarEvent) WasFromAutomation() bool {
	return true
}

// ActivityTypeFailedAutomationWebhook is recorded when a failing-policy
// webhook automation send is rejected by the remote server. One activity is
// recorded per failed batch POST and is associated with every host in that
// batch.
type ActivityTypeFailedAutomationWebhook struct {
	PolicyID      uint   `json:"policy_id"`
	HostIDList    []uint `json:"-"`
	StatusCode    int    `json:"status_code,omitempty"`
	ErrorResponse string `json:"error_response"`
}

func (a ActivityTypeFailedAutomationWebhook) ActivityName() string {
	return "failed_automation_webhook"
}

func (a ActivityTypeFailedAutomationWebhook) HostIDs() []uint {
	return a.HostIDList
}

func (a ActivityTypeFailedAutomationWebhook) WasFromAutomation() bool {
	return true
}

// ActivityTypeRanAutomationWebhook is recorded when a failing-policy
// webhook automation batch POST is accepted by the remote server. One activity
// is recorded per successful batch POST and is associated with every host in
// that batch. The activity name is "ran_automation_webhook".
type ActivityTypeRanAutomationWebhook struct {
	PolicyID   uint   `json:"policy_id"`
	HostIDList []uint `json:"-"`
	StatusCode int    `json:"status_code,omitempty"`
}

func (a ActivityTypeRanAutomationWebhook) ActivityName() string {
	return "ran_automation_webhook"
}

func (a ActivityTypeRanAutomationWebhook) HostIDs() []uint {
	return a.HostIDList
}

func (a ActivityTypeRanAutomationWebhook) WasFromAutomation() bool {
	return true
}

// ActivityTypeFailedAutomationConditionalAccess is recorded when a
// failing-policy conditional access automation fails to push the host's
// compliance status to the remote provider. One activity is recorded per
// conditional-access policy configured for the host's team, associated with
// that host.
type ActivityTypeFailedAutomationConditionalAccess struct {
	PolicyID      uint   `json:"policy_id"`
	HostIDList    []uint `json:"-"`
	StatusCode    int    `json:"status_code,omitempty"`
	ErrorResponse string `json:"error_response"`
}

func (a ActivityTypeFailedAutomationConditionalAccess) ActivityName() string {
	return "failed_automation_conditional_access"
}

func (a ActivityTypeFailedAutomationConditionalAccess) HostIDs() []uint {
	return a.HostIDList
}

func (a ActivityTypeFailedAutomationConditionalAccess) WasFromAutomation() bool {
	return true
}

// ActivityTypeRanAutomationConditionalAccess is recorded when a
// failing-policy conditional access automation successfully pushes the host's
// compliance status to the remote provider as non-compliant, blocking single
// sign-on. One activity is recorded per conditional-access policy the host is
// failing, associated with that host.
type ActivityTypeRanAutomationConditionalAccess struct {
	PolicyID   uint   `json:"policy_id"`
	HostIDList []uint `json:"-"`
}

func (a ActivityTypeRanAutomationConditionalAccess) ActivityName() string {
	return "ran_automation_conditional_access"
}

func (a ActivityTypeRanAutomationConditionalAccess) HostIDs() []uint {
	return a.HostIDList
}

func (a ActivityTypeRanAutomationConditionalAccess) WasFromAutomation() bool {
	return true
}

type ActivityTypeReleasedDeviceFromAB struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	HostSerial      string `json:"host_serial"`
}

func (a ActivityTypeReleasedDeviceFromAB) ActivityName() string {
	return "released_from_ab"
}

func (a ActivityTypeReleasedDeviceFromAB) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeEnabledAppleBusinessOnlyEnrollment struct{}

func (a ActivityTypeEnabledAppleBusinessOnlyEnrollment) ActivityName() string {
	return "enabled_apple_business_only_enrollment"
}

type ActivityTypeDisabledAppleBusinessOnlyEnrollment struct{}

func (a ActivityTypeDisabledAppleBusinessOnlyEnrollment) ActivityName() string {
	return "disabled_apple_business_only_enrollment"
}

type ActivityTypeEnabledAndroidZeroTouchOnlyEnrollment struct{}

func (a ActivityTypeEnabledAndroidZeroTouchOnlyEnrollment) ActivityName() string {
	return "enabled_android_zero_touch_only_enrollment"
}

type ActivityTypeDisabledAndroidZeroTouchOnlyEnrollment struct{}

func (a ActivityTypeDisabledAndroidZeroTouchOnlyEnrollment) ActivityName() string {
	return "disabled_android_zero_touch_only_enrollment"
}

type ActivityTypeInstalledOptInConfigurationProfile struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	// SelfService indicates whether the end-user or the IT admin opted in to the profile.
	SelfService bool   `json:"self_service"`
	ProfileName string `json:"profile_name"`
}

func (a ActivityTypeInstalledOptInConfigurationProfile) ActivityName() string {
	return "installed_opt_in_configuration_profile"
}

func (a ActivityTypeInstalledOptInConfigurationProfile) HostIDs() []uint {
	return []uint{a.HostID}
}

type ActivityTypeUninstalledOptInConfigurationProfile struct {
	HostID          uint   `json:"host_id"`
	HostDisplayName string `json:"host_display_name"`
	// SelfService indicates whether the end-user or the IT admin opted out of the profile.
	SelfService bool   `json:"self_service"`
	ProfileName string `json:"profile_name"`
}

func (a ActivityTypeUninstalledOptInConfigurationProfile) ActivityName() string {
	return "uninstalled_opt_in_configuration_profile"
}

func (a ActivityTypeUninstalledOptInConfigurationProfile) HostIDs() []uint {
	return []uint{a.HostID}
}
