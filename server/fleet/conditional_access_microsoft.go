package fleet

import "time"

// ConditionalAccessMicrosoftIntegrations holds settings for a "Conditional access" integration.
type ConditionalAccessMicrosoftIntegration struct {
	// TenantID is the Entra's tenant ID.
	TenantID string `db:"tenant_id"`
	// ProxyServerSecret is the secret used to authenticate a Cloud instance.
	ProxyServerSecret string `db:"proxy_server_secret"`
	// SetupDone is true when the Entra admin has consented and the tenant has been provisioned.
	SetupDone bool `db:"setup_done"`
}

// AuthzType implements authz.AuthzTyper.
func (c *ConditionalAccessMicrosoftIntegration) AuthzType() string {
	return "conditional_access_microsoft"
}

// HostConditionalAccessStatus holds "Conditional access" status for a host.
type HostConditionalAccessStatus struct {
	// HostID is the host's ID.
	HostID uint `db:"host_id"`

	// DeviceID is Entra's Device ID assigned when the device first logs in to Entra (obtained using a detail query).
	DeviceID string `db:"device_id"`
	// DeviceID is Entra's User Principal Name that logged in the device (obtained using a detail query).
	UserPrincipalName string `db:"user_principal_name"`

	// Managed holds the last "DeviceManagementState" reported to Entra.
	// It is true if the host is MDM enrolled, false otherwise.
	//
	// This field is used to know if Fleet needs to update the status on Entra.
	Managed *bool `db:"managed"`
	// Compliant holds the last "complianceStatus" reported to Entra.
	// It is true if all configured policies are passing.
	//
	// This field is used to know if Fleet needs to update the status on Entra.
	Compliant *bool `db:"compliant"`

	// DisplayName is the host's display name to reported to Entra.
	DisplayName string `db:"display_name"`
	// OSVersion is the host's OS version reported to Entra
	OSVersion string `db:"os_version"`

	// UpdateCreateTimestamps holds the timestamps of the entry.
	UpdateCreateTimestamps
}

// EntraConditionalAccessSettings applies to iPhones and iPads across all fleets.
type EntraConditionalAccessSettings struct {
	EnableIOSIPadOS         bool `json:"enable_ios_ipados"`
	RequireAdditionalChecks bool `json:"require_additional_checks"`
}

// AppleMobileConditionalAccessHost combines the last reported Microsoft status
// with the current MDM enrollment of an iPhone or iPad.
type AppleMobileConditionalAccessHost struct {
	HostConditionalAccessStatus
	// HostDeleted is true for a host that was deleted before Entra was told that it's no longer managed.
	HostDeleted      bool       `db:"host_deleted"`
	Platform         string     `db:"platform"`
	TeamID           *uint      `db:"team_id"`
	ConnectedToFleet bool       `db:"connected_to_fleet"`
	LastCheckInTime  time.Time  `db:"last_check_in_time"`
	LastMDMCheckIn   *time.Time `db:"last_mdm_check_in"`
	LostModeEnabled  *bool      `db:"is_mdm_lost_mode_enabled"`
	// AccountDriven is true for a personal host enrolled with a work account. Apple doesn't let it
	// report Lost Mode.
	AccountDriven bool   `db:"account_driven"`
	HardwareModel string `db:"hardware_model"`
	// LatestOSVersion is the latest version Apple offers for HardwareModel. The sync sets it when
	// the host's fleet enforces the latest version, and leaves it empty when none is known.
	LatestOSVersion string `db:"-"`
}

// EntraSignInSecretFragment precedes the secret in the web clip's URL. Browsers don't send the
// part after "#" to servers, so the secret stays out of their logs.
const EntraSignInSecretFragment = "entra_sign_in_secret=" // nolint:gosec // G101: URL fragment name, not a credential

const (
	// MicrosoftConditionalAccessMaxRegistrationAttempts is how many sign-ins an iOS or
	// iPadOS host can start from the web clip without a register call within
	// MicrosoftConditionalAccessRegistrationWindow.
	MicrosoftConditionalAccessMaxRegistrationAttempts = 3
	MicrosoftConditionalAccessRegistrationWindow      = 24 * time.Hour
)

// AppleMobileConditionalAccessState is what decides whether an iOS or iPadOS host signs
// in to Microsoft from the web clip.
type AppleMobileConditionalAccessState struct {
	// Enrolled uses the same enrollment check as the iOS/iPadOS sync.
	Enrolled bool `db:"enrolled"`
	// Registered is true when the host has a verified Entra device ID from a sign-in made
	// since it last enrolled. A wipe usually changes the ID, so an older one can't be trusted
	// to be current.
	Registered bool `db:"registered"`
	// NonCompliant is true when Fleet's last report to Entra for that registration was
	// non-compliant. It is false until something is reported.
	NonCompliant bool `db:"non_compliant"`
}

// MicrosoftConditionalAccessWebClipState is what the Self-service web clip of an iOS or iPadOS
// host shows about Microsoft. At most one of them is true.
type MicrosoftConditionalAccessWebClipState struct {
	// SignInRequired shows the "Sign in to Microsoft" prompt.
	SignInRequired bool
	// NonCompliant shows the banner that says why work apps are blocked.
	NonCompliant bool
}

// MicrosoftConditionalAccessDeviceStatus is what the Self-service web clip of an iOS or
// iPadOS host gets when the end user selects "Sign in to Microsoft".
type MicrosoftConditionalAccessDeviceStatus struct {
	// SignInURL is fleetdm.com's sign-in page. It is empty when no sign-in is required, the
	// web clip's link doesn't have the host's current secret, or the host started too many
	// sign-ins without finishing one.
	SignInURL string `json:"sign_in_url,omitempty"`
}

// MicrosoftConditionalAccessRegistration is what fleetdm.com sends after an end user
// signed in to Microsoft from the web clip.
type MicrosoftConditionalAccessRegistration struct {
	Token   string `json:"token"`
	IDToken string `json:"id_token"`
}

// MicrosoftConditionalAccessRegisterResult tells fleetdm.com which result page to show.
type MicrosoftConditionalAccessRegisterResult string

const (
	MicrosoftConditionalAccessRegisterDone       MicrosoftConditionalAccessRegisterResult = "done"
	MicrosoftConditionalAccessRegisterNotAllowed MicrosoftConditionalAccessRegisterResult = "not_allowed"
	MicrosoftConditionalAccessRegisterError      MicrosoftConditionalAccessRegisterResult = "error"
)
