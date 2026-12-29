package fleet

import (
	"context"
	"errors"
	"fmt"
)

type SetupExperienceStatusResultStatus string

const (
	SetupExperienceStatusPending   SetupExperienceStatusResultStatus = "pending"
	SetupExperienceStatusRunning   SetupExperienceStatusResultStatus = "running"
	SetupExperienceStatusSuccess   SetupExperienceStatusResultStatus = "success"
	SetupExperienceStatusFailure   SetupExperienceStatusResultStatus = "failure"
	SetupExperienceStatusCancelled SetupExperienceStatusResultStatus = "cancelled"
)

func (s SetupExperienceStatusResultStatus) IsValid() bool {
	switch s {
	case SetupExperienceStatusPending, SetupExperienceStatusRunning, SetupExperienceStatusSuccess, SetupExperienceStatusFailure:
		return true
	default:
		return false
	}
}

func (s SetupExperienceStatusResultStatus) IsTerminalStatus() bool {
	switch s {
	case SetupExperienceStatusSuccess, SetupExperienceStatusFailure:
		return true
	default:
		return false
	}
}

// SetupExperienceStatusResult represents the status of a particular step in the setup
// experience process for a particular host. These steps can either be a software installer
// installation, a VPP app installation, an in-house app (.ipa) installation, or a script
// execution.
type SetupExperienceStatusResult struct {
	ID                              uint                              `db:"id" json:"-" `
	HostUUID                        string                            `db:"host_uuid" json:"-" `
	Name                            string                            `db:"name" json:"name,omitempty" `
	Status                          SetupExperienceStatusResultStatus `db:"status" json:"status,omitempty" `
	SoftwareInstallerID             *uint                             `db:"software_installer_id" json:"-" `
	HostSoftwareInstallsExecutionID *string                           `db:"host_software_installs_execution_id" json:"-" `
	VPPAppTeamID                    *uint                             `db:"vpp_app_team_id" json:"-" `
	VPPAppAdamID                    *string                           `db:"vpp_app_adam_id" json:"-"`
	VPPAppPlatform                  *string                           `db:"vpp_app_platform" json:"-"`
	// VPPAppVersionName is the admin-provided label of the targeted App Store
	// app version (e.g. "Production"). Populated by ListSetupExperienceResultsByHostUUID
	// via a JOIN on vpp_apps_teams. Nil for installer / in-house / script items.
	VPPAppVersionName       *string `db:"vpp_app_version_name" json:"-"`
	VPPAppVPPTokenID        *uint   `db:"vpp_app_vpp_token_id" json:"-"`
	NanoCommandUUID         *string `db:"nano_command_uuid" json:"-" `
	InHouseAppID            *uint   `db:"in_house_app_id" json:"-"`
	SetupExperienceScriptID *uint   `db:"setup_experience_script_id" json:"-" `
	ScriptContentID         *uint   `db:"script_content_id" json:"-"`
	ScriptExecutionID       *string `db:"script_execution_id" json:"execution_id,omitempty" `
	Error                   *string `db:"error" json:"error" `
	// PolicyGated marks a Windows/Linux setup-experience software item whose installer has at least one gating policy (a
	// non-patch team policy with an install-software automation pointing at the same installer). It is resolved server-side at
	// enqueue time and is internal (json:"-"). When set, the item is installed only if some in-scope gating policy
	// fails, and skipped if every one passes; the set of gating policies is derived from the installer at decision time.
	// False for un-gated items. It only ever qualifies a software-installer row.
	PolicyGated bool `db:"policy_gated" json:"-"`
	// SoftwareTitleID must be filled through a JOIN
	SoftwareTitleID *uint `json:"software_title_id,omitempty" db:"software_title_id"`
	// Source must be filled through a JOIN. It indicates the source of the software
	// (e.g., "sh_packages", "ps1_packages", "apps", etc.) and is used by the frontend
	// to determine appropriate UI display (e.g., "Run" vs "Install" verbs).
	Source *string `json:"source,omitempty" db:"source"`

	// DisplayName and IconURL are populated by ListSetupExperienceResultsByHostUUID and
	// are only used for display purposes in the UI.
	DisplayName string `json:"display_name,omitempty" db:"-"`
	IconURL     string `json:"icon_url,omitempty" db:"-"`
}

func (s *SetupExperienceStatusResult) IsValid() error {
	var colsSet uint
	if s.SoftwareInstallerID != nil {
		colsSet++
		if s.NanoCommandUUID != nil || s.ScriptExecutionID != nil {
			return fmt.Errorf("invalid setup experience status row, software_installer_id set with incorrect secondary value column: %d", s.ID)
		}
	}
	if s.VPPAppTeamID != nil {
		colsSet++
		// Microsoft Store (Windows) versions install through fleetd and pair with the install execution ID; Apple and
		// Android versions pair with the MDM command.
		isWindows := s.VPPAppPlatform != nil && *s.VPPAppPlatform == string(WindowsPlatform)
		if s.ScriptExecutionID != nil || (isWindows && s.NanoCommandUUID != nil) || (!isWindows && s.HostSoftwareInstallsExecutionID != nil) {
			return fmt.Errorf("invalid setup experience status row, vpp_app_team set with incorrect secondary value column: %d", s.ID)
		}
	}
	if s.InHouseAppID != nil {
		// like VPP apps, in-house apps pair with nano_command_uuid
		colsSet++
		if s.HostSoftwareInstallsExecutionID != nil || s.ScriptExecutionID != nil {
			return fmt.Errorf("invalid setup experience status row, in_house_app_id set with incorrect secondary value column: %d", s.ID)
		}
	}
	if s.SetupExperienceScriptID != nil {
		colsSet++
		if s.HostSoftwareInstallsExecutionID != nil || s.NanoCommandUUID != nil {
			return fmt.Errorf("invalid setup experience status row, setip_experience_script_id set with incorrect secondary value column: %d", s.ID)
		}
	}
	if colsSet > 1 {
		return fmt.Errorf("invalid setup experience status row, multiple underlying value columns set: %d", s.ID)
	}
	if colsSet == 0 {
		return fmt.Errorf("invalid setup experience status row, no underlying value colunm set: %d", s.ID)
	}
	// policy_gated only ever qualifies a software-installer row (Windows/Linux gating); it must never appear on a VPP or script row.
	if s.PolicyGated && s.SoftwareInstallerID == nil {
		return fmt.Errorf("invalid setup experience status row, policy_gated set without software_installer_id: %d", s.ID)
	}

	return nil
}

func (s *SetupExperienceStatusResult) VPPAppID() (*VPPAppID, error) {
	if s.VPPAppAdamID == nil || s.VPPAppPlatform == nil {
		return nil, errors.New("not a VPP app")
	}

	return &VPPAppID{
		AdamID:   *s.VPPAppAdamID,
		Platform: InstallableDevicePlatform(*s.VPPAppPlatform),
	}, nil
}

// IsForScript indicates if this result is for a setup experience script step.
func (s *SetupExperienceStatusResult) IsForScript() bool {
	return s.SetupExperienceScriptID != nil
}

// IsForSoftware indicates if this result is for a setup experience software step: a software
// installer, a VPP app, or an in-house app.
func (s *SetupExperienceStatusResult) IsForSoftware() bool {
	return s.VPPAppTeamID != nil || s.SoftwareInstallerID != nil || s.InHouseAppID != nil
}

// IsForSoftwarePackage indicates if this result is for a setup experience software installer step.
func (s *SetupExperienceStatusResult) IsForSoftwarePackage() bool {
	return s.SoftwareInstallerID != nil
}

func (s *SetupExperienceStatusResult) IsForVPPApp() bool {
	return s.VPPAppTeamID != nil
}

func (s *SetupExperienceStatusResult) ForMyDevicePage(token string) {
	// convert api style iconURL to device token URL
	if s.IconURL != "" && s.SoftwareTitleID != nil {
		if SoftwareTitleIconURLRegex.MatchString(s.IconURL) {
			icon := SoftwareTitleIcon{SoftwareTitleID: *s.SoftwareTitleID}
			deviceIconURL := icon.IconUrlWithDeviceToken(token)
			s.IconURL = deviceIconURL
		}
	}
}

type SetupExperienceBootstrapPackageResult struct {
	Name   string                    `json:"name"`
	Status MDMBootstrapPackageStatus `json:"status"`
}

type SetupExperienceConfigurationProfileResult struct {
	ProfileUUID string            `json:"profile_uuid"`
	Name        string            `json:"name"`
	Status      MDMDeliveryStatus `json:"status"`
}

type SetupExperienceAccountConfigurationResult struct {
	CommandUUID string `json:"command_uuid"`
	Status      string `json:"status"`
}

type SetupExperienceVPPInstallResult struct {
	HostUUID      string
	CommandUUID   string
	CommandStatus string
}

func (r SetupExperienceVPPInstallResult) SetupExperienceStatus() SetupExperienceStatusResultStatus {
	switch r.CommandStatus {
	case MDMAppleStatusAcknowledged:
		return SetupExperienceStatusSuccess
	case MDMAppleStatusError, MDMAppleStatusCommandFormatError:
		return SetupExperienceStatusFailure
	default:
		// TODO: is this what we want as the default, what about other possible statuses?
		return SetupExperienceStatusPending
	}
}

type SetupExperienceSoftwareInstallResult struct {
	HostUUID        string
	ExecutionID     string
	InstallerStatus SoftwareInstallerStatus
}

func (r SetupExperienceSoftwareInstallResult) SetupExperienceStatus() SetupExperienceStatusResultStatus {
	switch r.InstallerStatus {
	case SoftwareInstalled:
		return SetupExperienceStatusSuccess
	case SoftwareFailed, SoftwareInstallFailed:
		return SetupExperienceStatusFailure
	default:
		// TODO: is this what we want as the default, what about other possible statuses (uninstall)?
		return SetupExperienceStatusPending
	}
}

type SetupExperienceScriptResult struct {
	HostUUID    string
	ExecutionID string
	ExitCode    int
}

func (r SetupExperienceScriptResult) SetupExperienceStatus() SetupExperienceStatusResultStatus {
	if r.ExitCode == 0 {
		return SetupExperienceStatusSuccess
	}
	// TODO: what about other possible script statuses? seems like pending/running is never a
	// possibility here (exit code can't be null)?
	return SetupExperienceStatusFailure
}

// SetupExperienceStatusPayload is the payload we send to Orbit to tell it what the current status
// of the setup experience is for that host.
type SetupExperienceStatusPayload struct {
	Script                *SetupExperienceStatusResult                 `json:"script,omitempty"`
	Software              []*SetupExperienceStatusResult               `json:"software,omitempty"`
	BootstrapPackage      *SetupExperienceBootstrapPackageResult       `json:"bootstrap_package,omitempty" renameto:"macos_bootstrap_package"`
	ConfigurationProfiles []*SetupExperienceConfigurationProfileResult `json:"configuration_profiles,omitempty"`
	AccountConfiguration  *SetupExperienceAccountConfigurationResult   `json:"account_configuration,omitempty"`
	OrgLogoURL            string                                       `json:"org_logo_url"`
	RequireAllSoftware    bool                                         `json:"require_all_software"`
}

// IsSetupExperienceSupported returns whether "Setup experience" is supported for the host's platform.
// TODO: Setup Experience supports a wide range of platforms now but has a feature matrix where not all
// platforms support all features. May be worth refactoring to check for supported features instead
func IsSetupExperienceSupported(hostPlatform string) bool {
	return hostPlatform == "darwin" || IsAppleMDMOnlyPlatform(hostPlatform) ||
		hostPlatform == "windows" || hostPlatform == "android" || IsLinux(hostPlatform)
}

// DeviceSetupExperienceStatusPayload holds the status of the "Setup experience" for a device.
type DeviceSetupExperienceStatusPayload struct {
	// Software holds the status of the software to install on the device.
	Software []*SetupExperienceStatusResult `json:"software,omitempty"`
	// Scripts holds the status of the scripts to run on the device.
	Scripts []*SetupExperienceStatusResult `json:"scripts,omitempty"`
	// ZeroTouchStatus is set for a Windows host set up with zero-touch. fleetd can fail setup for a reason no step shows,
	// such as a device profile still pending at the time limit, and the setup page on the sign-in screen needs to know.
	ZeroTouchStatus WindowsZeroTouchStatus `json:"zero_touch_status,omitempty"`
}

// HostUUIDForSetupExperience returns the host "UUID" to use during the "Setup experience"
// for a non-Apple host.
//
// The setup_experience_status_results uses the host's "UUID" as the host identifier because the table
// was created to implement "Setup experience" for macOS devices.
//
// On Windows/Linux devices there might be issues with duplicate hardware UUIDs, so for that reason we will instead
// use the host.OsqueryHostID as UUID. For Windows/Linux devices, the "Setup experience" will be triggered after orbit
// and osquery enrollment, thus host.OsqueryHostID will always be set and unique.
func HostUUIDForSetupExperience(host *Host) (string, error) {
	if host.Platform == string(MacOSPlatform) || IsAppleMDMOnlyPlatform(host.Platform) ||
		host.Platform == string(AndroidPlatform) {
		return host.UUID, nil
	}
	// Currently it seems this field is always set when orbit or osquery enroll,
	// to be safe we return an error when that's the case (instead of panicking).
	if host.OsqueryHostID == nil {
		return "", errors.New("missing osquery_host_id")
	}
	return *host.OsqueryHostID, nil
}

// HostIsInSetupExperience reports whether the host is still working through
// setup experience.
func HostIsInSetupExperience(ctx context.Context, ds Datastore, host *Host) (bool, error) {
	switch {
	case host.Platform == string(MacOSPlatform):
		inSetupExperience, err := ds.GetHostAwaitingConfiguration(ctx, host.UUID)
		if err != nil && !IsNotFound(err) {
			return false, fmt.Errorf("check if host is in setup experience: %w", err)
		}
		return inSetupExperience, nil

	case IsLinux(host.Platform) || host.Platform == "windows":
		hostUUID, err := HostUUIDForSetupExperience(host)
		if err != nil {
			return false, fmt.Errorf("get host's UUID for the setup experience: %w", err)
		}
		var teamID uint
		if host.TeamID != nil {
			teamID = *host.TeamID
		}
		inSetupExperience, err := hasSetupExperiencePendingOrRunningItems(ctx, ds, hostUUID, teamID)
		if err != nil && !IsNotFound(err) {
			return false, fmt.Errorf("check setup experience pending or running items: %w", err)
		}
		return inSetupExperience, nil

	default:
		return false, nil
	}
}

func hasSetupExperiencePendingOrRunningItems(ctx context.Context, ds Datastore, hostUUID string, teamID uint) (bool, error) {
	statuses, err := ds.ListSetupExperienceResultsByHostUUID(ctx, hostUUID, teamID)
	if err != nil {
		return false, fmt.Errorf("retrieving setup experience results: %w", err)
	}

	for _, status := range statuses {
		if err := status.IsValid(); err != nil {
			return false, fmt.Errorf("invalid row: %w", err)
		}

		switch status.Status {
		case SetupExperienceStatusPending, SetupExperienceStatusRunning:
			return true, nil
		}
	}
	return false, nil
}

type SetupExperienceCount struct {
	Installers  uint `db:"installers"`
	Scripts     uint `db:"scripts"`
	VPP         uint `db:"vpp"`
	InHouseApps uint `db:"in_house_apps"`
}

var SetupExperienceSupportedPlatforms = []string{
	"macos",
	"ios",
	"ipados",
	"tvos",
	"windows",
	"linux",
	"android",
}
