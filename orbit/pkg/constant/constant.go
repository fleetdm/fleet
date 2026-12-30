package constant

import "time"

const (
	// DefaultDirMode is the default file mode to apply to created directories.
	DefaultDirMode = 0o755
	// DefaultFileMode is the default file mode to apply to created files.
	DefaultFileMode = 0o600
	// DefaultWorldReadableFileMode is the default file mode to apply to files
	// that can be read by other processes.
	DefaultWorldReadableFileMode = 0o644
	// DefaultSystemdUnitMode is the required file mode to systemd unit files.
	DefaultSystemdUnitMode = DefaultWorldReadableFileMode
	// DesktopAppExecName is the name of Fleet's Desktop executable.
	//
	// We use fleet-desktop as name to properly identify the process when listing
	// running processes/tasks.
	DesktopAppExecName = "fleet-desktop"
	// DesktopTokenFileName is the filename on disk (in the orbit base dir) where we store the Fleet Desktop auth token
	DesktopTokenFileName = "identifier"
	// OrbitNodeKeyFileName is the filename on disk where we write the orbit node key to
	OrbitNodeKeyFileName = "secret-orbit-node-key.txt"
	// HardwareUUIDFileName is the filename on disk where we store the hardware UUID for migration detection
	HardwareUUIDFileName = "hardware-uuid.txt"
	// OrbitEnrollMaxRetries is the max number of retries when doing an enroll request.
	// We set it to 6 to allow the retry backoff to take effect.
	OrbitEnrollMaxRetries = 6
	// OrbitEnrollBackoffMultiplier is the multiplier to use for backing off between enroll retries.
	OrbitEnrollBackoffMultiplier = 2
	// OrbitEnrollRetrySleep is the duration to sleep between enroll retries.
	OrbitEnrollRetrySleep = 10 * time.Second
	// OsqueryPidfile is the file containing the PID of the running osqueryd process
	OsqueryPidfile = "osquery.pid"
	// OsqueryEnrollSecretFileName is the filename on disk where we write
	// the orbit enroll secret.
	OsqueryEnrollSecretFileName = "secret.txt"
	// SystemServiceName is the name of Orbit system service
	// The service name is used by the OS service management framework
	SystemServiceName = "Fleet osquery"
	// AgentDisplayName is the name end users see for the agent: the Windows Task Manager and Installed apps names.
	AgentDisplayName = "Fleet"
	// AgentLinuxProcessName is the agent's process name on Linux, lowercase like other Linux process names.
	AgentLinuxProcessName = "fleet"
	// AgentPublisher is the Manufacturer of fleetd's MSI and the company name of its Windows executables. Installed apps
	// shows it as the publisher, which tells fleetd's "Fleet" entry apart from other apps with that name.
	AgentPublisher = "Fleet Device Management (fleetdm.com)"
	// WindowsMSIUpgradeCode is the UpgradeCode of fleetd's MSI. Windows Installer finds the installed fleetd by it.
	WindowsMSIUpgradeCode = "B681CB20-107E-428A-9B14-2D3C1AFED244"
	// WindowsZeroTouchResetMarker is in the answer file fleetd keeps for a zero-touch reset, so only that one is ever replaced or
	// removed.
	WindowsZeroTouchResetMarker = "Written by fleetd for Windows zero-touch after a reset."
	// WindowsZeroTouchResetService is the service a zero-touch reset creates to install fleetd at boot, until it succeeds.
	WindowsZeroTouchResetService = "ZTInstall"
	// WindowsCredentialProviderCLSID is the COM class of the credential provider and filter that Windows zero-touch setup
	// registers. fleetd's uninstall unregisters it too: left registered without fleetd, it keeps the sign-in screen locked.
	WindowsCredentialProviderCLSID = "{1432F3C6-8A31-4495-B9CB-18FF99EBC971}" //nolint:gosec // G101 false positive: a class ID
	// WindowsSignInViewAccountName is the hidden local account that shows the sign-in page at the Windows sign-in screen
	// during zero-touch setup. Its comment marks it as fleetd's: fleetd and its uninstall leave other accounts alone.
	WindowsSignInViewAccountName    = "_fleetsignin"
	WindowsSignInViewAccountComment = "Fleet: shows the sign-in page at the Windows sign-in screen during setup"
	// WindowsZeroTouchSetupAccountName is the local account that the zero-touch unattend.xml creates. Its description marks it as
	// fleetd's, as for the account above. Windows' own tools allow at most 48 characters in a description.
	WindowsZeroTouchSetupAccountName        = "_fleetsetup"
	WindowsZeroTouchSetupAccountDescription = "Temporary account for Fleet zero-touch setup"
	// FleetTLSClientCertificateFileName is the name of the TLS client certificate file
	// used when connecting to the Fleet server.
	FleetTLSClientCertificateFileName = "fleet_client.crt"
	// FleetTLSClientKeyFileName is the name of the TLS client private key file
	// used when connecting to the Fleet server.
	FleetTLSClientKeyFileName = "fleet_client.key"
	// UpdateTLSClientCertificateFileName is the name of the TLS client certificate file
	// used when connecting to the update server.
	UpdateTLSClientCertificateFileName = "update_client.crt"
	// UpdateTLSClientKeyFileName is the name of the TLS client private key file
	// used when connecting to the update server.
	UpdateTLSClientKeyFileName = "update_client.key"
	// SilenceEnrollLogErrorEnvVer is an environment variable name for disabling enroll log errors
	SilenceEnrollLogErrorEnvVar = "FLEETD_SILENCE_ENROLL_ERROR"
	// ServerOverridesFileName is the name of the file in the root directory
	// that specifies the override configuration fetched from the server.
	ServerOverridesFileName = "server-overrides.json"
	// MigrationFileName is the name of the file used by fleetd to determine if the host is
	// partially through an MDM migration.
	MigrationFileName = "mdm_migration.txt"
	// MDMMigrationTypeManual indicates that the MDM migration is for a manually enrolled host.
	MDMMigrationTypeManual = "manual"
	// MDMMigrationTypeADE indicates that the MDM migration is for an ADE enrolled host.
	MDMMigrationTypeADE = "ade"
	// MDMMigrationTypePreSonoma indicates that the MDM migration is for a host on a macOS version < 14.
	MDMMigrationTypePreSonoma = "pre-sonoma"
	// MDMMigrationOfflineWatcherInterval is the interval at which the offline watcher checks for
	// the presence of the migration file.
	MDMMigrationOfflineWatcherInterval = 3 * time.Minute
	SonomaMajorVersion                 = 14

	// OrbitTUFTargetName is the target name of the orbit component of fleetd in TUF.
	OrbitTUFTargetName = "orbit"
	// OsqueryTUFTargetName is the target name of the osquery component of fleetd in TUF.
	OsqueryTUFTargetName = "osqueryd"
	// DesktopTUFTargetName is the target name of the Fleet Desktop component of fleetd in TUF.
	DesktopTUFTargetName = "desktop"
	// FleetURLFileName is the file where Fleet URL is stored after being read from Apple config profile.
	FleetURLFileName = "fleet_url.txt"

	// SetupExperienceComplete is a file created when Linux (and soon Windows) completes setup experience
	SetupExperienceFilename = "setup_experience.json"

	FleetHTTPSignatureCertificateFileName = "host_identity.crt"
	// FleetHTTPSignatureTPMKeyFileName is the filename for the TPM key used for HTTP signature authentication
	FleetHTTPSignatureTPMKeyFileName = "host_identity_tpm.pem"
	// FleetHTTPSignatureTPMKeyBackupFileName is the filename for the backup of the TPM key during renewal
	FleetHTTPSignatureTPMKeyBackupFileName = "host_identity_tpm.old.pem"

	// UnusedFlagKeyword is used by the MSI builder and installer to populate parameters, which cannot be empty.
	UnusedFlagKeyword = "dummy"
)
