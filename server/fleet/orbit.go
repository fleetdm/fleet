package fleet

import (
	"encoding/json"
	"reflect"

	"github.com/fleetdm/fleet/v4/ee/pkg/hostidentity/types"
)

// OrbitConfigNotifications are notifications that the fleet server sends to
// fleetd (orbit) so that it can run commands or more generally react to this
// information.
type OrbitConfigNotifications struct {
	RenewEnrollmentProfile  bool `json:"renew_enrollment_profile,omitempty"`
	RotateDiskEncryptionKey bool `json:"rotate_disk_encryption_key,omitempty"`

	// NeedsMDMMigration is set to true if MDM is enabled for the host's
	// platform, MDM migration is enabled for that platform, and the host is
	// eligible for such a migration (e.g. it is enrolled in a third-party MDM
	// solution).
	NeedsMDMMigration bool `json:"needs_mdm_migration,omitempty"`

	// NeedsProgrammaticWindowsMDMEnrollment is sent as true if Windows MDM is
	// enabled and the device should be enrolled as far as the server knows (e.g.
	// it is running Windows, is not already enrolled, etc., see
	// host.IsEligibleForWindowsMDMEnrollment for the list of conditions).
	NeedsProgrammaticWindowsMDMEnrollment bool `json:"needs_programmatic_windows_mdm_enrollment,omitempty"`
	// WindowsMDMDiscoveryEndpoint is the URL to use as Windows MDM discovery. It
	// must be sent when NeedsProgrammaticWindowsMDMEnrollment is true so that
	// the device knows where to enroll.
	WindowsMDMDiscoveryEndpoint string `json:"windows_mdm_discovery_endpoint,omitempty"`

	// NeedsProgrammaticWindowsMDMUnenrollment is sent as true if Windows MDM is
	// disabled and the device was enrolled in Fleet's MDM (see
	// host.IsEligibleForWindowsMDMUnenrollment for the list of conditions).
	NeedsProgrammaticWindowsMDMUnenrollment bool `json:"needs_programmatic_windows_mdm_unenrollment,omitempty"`

	// WindowsMDMSyncRequest is set to true when the host's Windows MDM enrollment has queued commands awaiting delivery and the device should
	// start an OMA-DM session now (via deviceenroller) instead of waiting for its next scheduled poll. Only set for hosts whose fleetd
	// advertises CapabilityWindowsMDMSync. Older fleetd that does not understand this field ignores it.
	WindowsMDMSyncRequest bool `json:"windows_mdm_sync_request,omitempty"`

	// PendingScriptExecutionIDs lists the IDs of scripts that are pending
	// execution on that host. The scripts pending execution are those that
	// haven't received a result yet.
	PendingScriptExecutionIDs []string `json:"pending_script_execution_ids,omitempty"`

	// EnforceBitLockerEncryption is sent as true if Windows MDM is
	// enabled and the device should encrypt its disk volumes with BitLocker.
	EnforceBitLockerEncryption bool `json:"enforce_bitlocker_encryption,omitempty"`

	// BitLockerKeyEscrowed is sent when disk encryption is on and Fleet already holds a working recovery key for the host.
	// If EnforceBitLockerEncryption is also set and the volume is fully encrypted with exactly one recovery password, Orbit
	// sends that password instead of rotating it. If that fails, Orbit retries it for as long as this is set.
	BitLockerKeyEscrowed bool `json:"bitlocker_key_escrowed,omitempty"`

	// EnableBitLockerProtection tells Orbit that the volume is encrypted but its protection is off, and that it should
	// turn protection back on.
	EnableBitLockerProtection bool `json:"enable_bitlocker_protection,omitempty"`

	// BitLockerPINRequestPending tells fleetd on Windows that the end user has submitted a BitLocker startup PIN.
	BitLockerPINRequestPending bool `json:"bitlocker_pin_request_pending,omitempty"`

	// PendingSoftwareInstallerIDs contains a list of software install_ids queued for installation
	PendingSoftwareInstallerIDs []string `json:"pending_software_installer_ids,omitempty"`

	// RunSetupExperience indicates whether Orbit should run the Fleet setup experience
	// during macOS Setup Assistant.
	RunSetupExperience bool `json:"run_setup_experience,omitempty"`

	// CreateWindowsManagedLocalAccount tells fleetd on Windows to create the hidden managed local admin account and escrow its password.
	// Set for any Windows MDM host whose fleet has the setting enabled, not only during OOBE, for hosts whose fleetd advertises
	// CapabilityWindowsManagedLocalAccount, and until the host has escrowed a password for its current enrollment.
	CreateWindowsManagedLocalAccount bool `json:"create_windows_managed_local_account,omitempty"`

	// RunDiskEncryptionEscrow tells Orbit to prompt the end user to escrow disk
	// encryption data for Linux platforms where disk encryption is supported,
	// see EnforceBitLockerEncryption for Windows and RotateDiskEncryptionKey
	// for macOS.
	RunDiskEncryptionEscrow bool `json:"run_disk_encryption_escrow,omitempty"`
}

// OrbitConfigFallbackChangesHeader is the request header in which orbit
// reports the orbit config fields that its fallback poll found changed, i.e.
// that changed without the server nudging it: a comma-separated list of JSON
// field names, notifications fields prefixed with "notifications.".
const OrbitConfigFallbackChangesHeader = "X-Fleet-Orbit-Config-Fallback-Changes"

// OsqueryConfigFallbackChangeHeader is the osquery config request header in
// which orbit, serving osquery its config, reports that the config it fetched
// on its fallback poll had changed without the server nudging it.
const OsqueryConfigFallbackChangeHeader = "X-Fleet-Osquery-Config-Fallback-Change"

// IsQuiet reports whether the notifications ask orbit for nothing: no flag is
// set and no script or software installer is pending. Orbit receivers use the
// config poll as their clock while a flag is set, so only a quiet config lets
// a connected agent slow its polling down.
func (n OrbitConfigNotifications) IsQuiet() bool {
	if len(n.PendingScriptExecutionIDs) > 0 || len(n.PendingSoftwareInstallerIDs) > 0 {
		return false
	}
	n.PendingScriptExecutionIDs, n.PendingSoftwareInstallerIDs = nil, nil
	// Data accompanying NeedsProgrammaticWindowsMDMEnrollment, not a request.
	n.WindowsMDMDiscoveryEndpoint = ""
	// Says what Fleet holds. EnforceBitLockerEncryption is the request.
	n.BitLockerKeyEscrowed = false
	// Compared reflectively so a new field counts as a request by default.
	return reflect.DeepEqual(n, OrbitConfigNotifications{})
}

type OrbitConfig struct {
	ScriptExeTimeout int                      `json:"script_execution_timeout,omitempty"`
	Flags            json.RawMessage          `json:"command_line_startup_flags,omitempty"`
	Extensions       json.RawMessage          `json:"extensions,omitempty"`
	Notifications    OrbitConfigNotifications `json:"notifications,omitempty"`
	// UpdateChannels contains the TUF channels to use on fleetd components.
	//
	// If UpdateChannels is nil it means the server isn't using/setting this feature.
	UpdateChannels *OrbitUpdateChannels `json:"update_channels,omitempty"`
	// nil = no opinion (orbit keeps its current level); true/false sets it.
	DebugLogging *bool `json:"debug_logging,omitempty"`
	// WebSocketTransport, when set with Enabled=true, directs fleetd to open a
	// persistent WebSocket to the server as a check-in notification channel
	// (ADR-0011). Absent (nil) means disabled; old orbit versions ignore it.
	WebSocketTransport *OrbitWebSocketTransportConfig `json:"websocket_transport,omitempty"`
	// EntraDeviceTokenRequest, when set, asks fleetd on macOS or Windows to get an Entra ID token
	// proving the device's Entra device ID and post it to the server, for the Microsoft
	// "Conditional access" integration. Its values only change with the integration.
	EntraDeviceTokenRequest *OrbitEntraDeviceTokenRequest `json:"entra_device_token_request,omitempty"`
	// WindowsZeroTouch is set for a host that Fleet holds, or held, for Windows zero-touch setup. Absent for every other host.
	WindowsZeroTouch *OrbitWindowsZeroTouch `json:"windows_zero_touch,omitempty"`
}

// OrbitEntraDeviceTokenRequest holds the parameters of the Entra device token request.
type OrbitEntraDeviceTokenRequest struct {
	TenantID string `json:"tenant_id"`
	ClientID string `json:"client_id"`
	// Nonce binds the token to the host. It's prefixed with the host's hardware UUID.
	Nonce string `json:"nonce"`
}

// OrbitWebSocketTransportConfig is the WebSocket transport directive delivered
// via the orbit config. A struct rather than a bare bool so future hints
// (ping interval, backoff tuning) can ride along without breaking old agents.
type OrbitWebSocketTransportConfig struct {
	Enabled bool `json:"enabled"`
	// OrbitConfigPollInterval, in seconds, is how often a connected agent
	// whose last config was quiet (see OrbitConfigNotifications.IsQuiet)
	// polls for its orbit config: the server nudges it on changes
	// (AgentWSMessageTypeOrbitConfig), so the poll is only a fallback. Unset
	// means the server doesn't send orbit/config nudges; agents keep their
	// default poll interval.
	OrbitConfigPollInterval *int `json:"orbit_config_poll_interval,omitempty"`
	// OsqueryConfigPollInterval, when set, directs orbit to serve osquery its
	// config (as osquery's config plugin), fetching it from the server when
	// nudged (AgentWSMessageTypeOsqueryConfig) and, while connected, every
	// OsqueryConfigPollInterval seconds as a fallback. Unset means osquery
	// fetches its config from the server directly.
	OsqueryConfigPollInterval *int `json:"osquery_config_poll_interval,omitempty"`
	// DesktopPollInterval, when set, directs orbit to relay desktop nudges
	// (AgentWSMessageTypeDesktop) and its connection state to Fleet Desktop,
	// which then stops pinging the server while orbit is connected and fetches
	// its summary when nudged and every DesktopPollInterval seconds as a
	// fallback. Unset means Fleet Desktop polls on its own.
	DesktopPollInterval *int `json:"desktop_poll_interval,omitempty"`
}

type OrbitConfigReceiver interface {
	Run(*OrbitConfig) error
}

type OrbitConfigReceiverFunc func(cfg *OrbitConfig) error

func (f OrbitConfigReceiverFunc) Run(cfg *OrbitConfig) error {
	return f(cfg)
}

// OrbitUpdateChannels hold the update channels that can be configured in fleetd agents.
type OrbitUpdateChannels struct {
	// Orbit holds the orbit channel.
	Orbit string `json:"orbit"`
	// Osqueryd holds the osqueryd channel.
	Osqueryd string `json:"osqueryd"`
	// Desktop holds the Fleet Desktop channel.
	Desktop string `json:"desktop"`
}

// OrbitHostInfo holds device information used during Orbit enroll.
type OrbitHostInfo struct {
	// HardwareUUID is the device's hardware UUID.
	HardwareUUID string
	// HardwareSerial is the device's serial number. Only set for
	// macOS and Linux hosts.
	HardwareSerial string
	// Hostname is the device hostname.
	Hostname string
	// Platform is the device's platform as defined by osquery's os_version table.
	Platform string
	// PlatformLike is the device's platform_like as defined by osquery's os_version table.
	// E.g. "debian" for Ubuntu hosts, "rhel" for Fedora hosts.
	PlatformLike string
	// OsqueryIdentifier holds the identifier that osqueryd will use in its enrollment.
	// This is mainly used for scenarios where hosts have duplicate hardware UUID (e.g. VMs)
	// and a different identifier is used for each host (e.g. osquery's "instance" flag).
	//
	// If not set, then the HardwareUUID is used/set as the osquery identifier.
	OsqueryIdentifier string
	// ComputerName is the device's friendly name (optional).
	ComputerName string
	// HardwareModel is the device's hardware model. For example: Standard PC (Q35 + ICH9, 2009)
	HardwareModel string
	// AutopilotDeviceID is the Windows Autopilot device ID (ZTDID) the device cached from its Autopilot profile. Empty
	// when the device has no Autopilot profile.
	AutopilotDeviceID string
	// WindowsZeroTouch is set when fleetd asks to be held for Windows zero-touch setup (see EnrollOrbitRequest).
	WindowsZeroTouch bool
	// WindowsZeroTouchInstallKey is the zero-touch install's install key (see EnrollOrbitRequest). It's a secret: never log it.
	WindowsZeroTouchInstallKey string
	// EntraIDToken is the enroll request's Entra ID token (see EnrollOrbitRequest). It isn't a host fact and
	// never reaches the datastore.
	EntraIDToken string
}

// DatastoreEnrollOrbitConfig holds the configuration for datastore Orbit enrollment
type DatastoreEnrollOrbitConfig struct {
	IsMDMEnabled bool
	HostInfo     OrbitHostInfo
	OrbitNodeKey string
	TeamID       *uint
	IdentityCert *types.HostIdentityCertificate

	// OneTimeEnrollSecretID is set when the agent presented a one-time enroll
	// secret; the enrollment consumes it for the orbit plane.
	OneTimeEnrollSecretID *uint
	// RejectSharedSecretForAppleMDMHosts refuses a shared enroll secret that would
	// claim an Apple host enrolled in Fleet MDM or assigned to Fleet in ABM.
	RejectSharedSecretForAppleMDMHosts bool
	// RejectSharedSecretForWindowsMDMHosts refuses a shared enroll secret that would claim a Windows host enrolled in Fleet MDM.
	RejectSharedSecretForWindowsMDMHosts bool
	// RejectSharedSecretForAndroidMDMHosts refuses a shared enroll secret that would claim an Android host enrolled in Fleet MDM.
	RejectSharedSecretForAndroidMDMHosts bool

	// Created, when non-nil, is set to true if enrollment inserted a new hosts row.
	Created *bool
	// AgentEnrolledBefore, when non-nil, is set to true if the matched hosts row already had an orbit or osquery node key.
	AgentEnrolledBefore *bool

	// WindowsZeroTouchHold holds the host for Windows zero-touch setup, in the enrollment transaction.
	WindowsZeroTouchHold WindowsZeroTouchEnrollHold
}

// WindowsZeroTouchEnrollHold is how an orbit enrollment holds the host for Windows zero-touch setup.
type WindowsZeroTouchEnrollHold string

const (
	// WindowsZeroTouchEnrollHoldNone doesn't hold the host.
	WindowsZeroTouchEnrollHoldNone WindowsZeroTouchEnrollHold = ""
	// WindowsZeroTouchEnrollHoldNew holds a new host, or a host whose last setup ended. A host that's setting up keeps setting up.
	WindowsZeroTouchEnrollHoldNew WindowsZeroTouchEnrollHold = "new"
	// WindowsZeroTouchEnrollHoldAfterReset also holds a host that's setting up again. Used when the host acknowledged a Reset from Fleet, which
	// forgets its end user, and hasn't enrolled in Windows MDM again yet.
	WindowsZeroTouchEnrollHoldAfterReset WindowsZeroTouchEnrollHold = "after_reset"
)

// DatastoreEnrollOrbitOption is a functional option for configuring datastore Orbit enrollment
type DatastoreEnrollOrbitOption func(*DatastoreEnrollOrbitConfig)

// WithEnrollOrbitCreated sets *created to true when enrollment inserts a new hosts row
// rather than re-enrolling an existing one.
func WithEnrollOrbitCreated(created *bool) DatastoreEnrollOrbitOption {
	return func(c *DatastoreEnrollOrbitConfig) {
		c.Created = created
	}
}

// WithEnrollOrbitAgentEnrolledBefore sets *enrolled to true when enrollment matched a hosts row that orbit or osquery had
// already enrolled as.
func WithEnrollOrbitAgentEnrolledBefore(enrolled *bool) DatastoreEnrollOrbitOption {
	return func(c *DatastoreEnrollOrbitConfig) {
		c.AgentEnrolledBefore = enrolled
	}
}

// WithEnrollOrbitWindowsZeroTouchHold holds the host for Windows zero-touch setup.
func WithEnrollOrbitWindowsZeroTouchHold(hold WindowsZeroTouchEnrollHold) DatastoreEnrollOrbitOption {
	return func(c *DatastoreEnrollOrbitConfig) {
		c.WindowsZeroTouchHold = hold
	}
}

// WithEnrollOrbitMDMEnabled sets the MDM enabled flag for datastore Orbit enrollment
func WithEnrollOrbitMDMEnabled(enabled bool) DatastoreEnrollOrbitOption {
	return func(c *DatastoreEnrollOrbitConfig) {
		c.IsMDMEnabled = enabled
	}
}

// WithEnrollOrbitHostInfo sets the host information for datastore Orbit enrollment
func WithEnrollOrbitHostInfo(hostInfo OrbitHostInfo) DatastoreEnrollOrbitOption {
	return func(c *DatastoreEnrollOrbitConfig) {
		c.HostInfo = hostInfo
	}
}

// WithEnrollOrbitNodeKey sets the orbit node key for datastore Orbit enrollment
func WithEnrollOrbitNodeKey(nodeKey string) DatastoreEnrollOrbitOption {
	return func(c *DatastoreEnrollOrbitConfig) {
		c.OrbitNodeKey = nodeKey
	}
}

// WithEnrollOrbitTeamID sets the team ID for datastore Orbit enrollment
func WithEnrollOrbitTeamID(teamID *uint) DatastoreEnrollOrbitOption {
	return func(c *DatastoreEnrollOrbitConfig) {
		c.TeamID = teamID
	}
}

func WithEnrollOrbitIdentityCert(identityCert *types.HostIdentityCertificate) DatastoreEnrollOrbitOption {
	return func(c *DatastoreEnrollOrbitConfig) {
		c.IdentityCert = identityCert
	}
}

func WithEnrollOrbitOneTimeEnrollSecret(id uint) DatastoreEnrollOrbitOption {
	return func(c *DatastoreEnrollOrbitConfig) {
		c.OneTimeEnrollSecretID = &id
	}
}

func WithEnrollOrbitRejectSharedSecretForAppleMDMHosts(reject bool) DatastoreEnrollOrbitOption {
	return func(c *DatastoreEnrollOrbitConfig) {
		c.RejectSharedSecretForAppleMDMHosts = reject
	}
}

func WithEnrollOrbitRejectSharedSecretForWindowsMDMHosts(reject bool) DatastoreEnrollOrbitOption {
	return func(c *DatastoreEnrollOrbitConfig) {
		c.RejectSharedSecretForWindowsMDMHosts = reject
	}
}

func WithEnrollOrbitRejectSharedSecretForAndroidMDMHosts(reject bool) DatastoreEnrollOrbitOption {
	return func(c *DatastoreEnrollOrbitConfig) {
		c.RejectSharedSecretForAndroidMDMHosts = reject
	}
}

// ExtensionInfo holds the data of a osquery extension to apply to an Orbit client.
type ExtensionInfo struct {
	// Platform is one of "windows", "linux" or "macos".
	Platform string `json:"platform"`
	// Channel is the select TUF channel to listen for updates.
	Channel string `json:"channel"`
	// Labels are the label names the host must be member of to run this extension.
	Labels []string `json:"labels,omitempty"`
}

// Extensions holds a set of extensions to apply to an Orbit client.
// The key of the map is the extension name (as defined on the TUF server).
type Extensions map[string]ExtensionInfo

// FilterByHostPlatform filters out extensions that are not targeted for hostPlatform.
// It supports host platforms reported by osquery (e.g. x86_64, aarch64, ARM)
// and by Go's runtime.GOOS (arm64 and amd64).
func (es *Extensions) FilterByHostPlatform(hostPlatform string, hostCPU string) {
	switch {
	case IsLinux(hostPlatform) && (hostCPU == "x86_64" || hostCPU == "amd64"):
		hostPlatform = "linux"
	case IsLinux(hostPlatform) && (hostCPU == "aarch64" || hostCPU == "arm64"):
		hostPlatform = "linux-arm64"
	case hostPlatform == "darwin":
		hostPlatform = "macos" // osquery uses "darwin", whereas the extensions feature uses "macos".
	case hostPlatform == "windows" && (hostCPU == "x86_64" || hostCPU == "amd64"):
		hostPlatform = "windows"
	case hostPlatform == "windows" && (hostCPU == "ARM" || hostCPU == "arm64"):
		hostPlatform = "windows-arm64"
	}
	for extensionName, extensionInfo := range *es {
		if hostPlatform != extensionInfo.Platform {
			delete(*es, extensionName)
		}
	}
}

// OrbitHostDiskEncryptionKeyPayload contains the disk encryption key for a host.
type OrbitHostDiskEncryptionKeyPayload struct {
	EncryptionKey []byte `json:"encryption_key"`
	ClientError   string `json:"client_error"`
}

// SetupExperienceInitResult is the payload returned when the orbit client manually initiates
// setup experience for non-darwin platforms.
type SetupExperienceInitResult struct {
	Enabled bool `json:"enabled"`
}
