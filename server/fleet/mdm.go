package fleet

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	mdm_types "github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/google/uuid"
)

const (
	MDMPlatformApple     = "apple"
	MDMPlatformMicrosoft = "microsoft"

	MDMAppleDeclarationUUIDPrefix = "d"
	MDMAppleProfileUUIDPrefix     = "a"
	MDMWindowsProfileUUIDPrefix   = "w"
	MDMAndroidProfileUUIDPrefix   = "g"

	// RefetchMDMUnenrollCriticalQueryDuration is the duration to set the
	// RefetchCriticalQueriesUntil field when migrating a device from a
	// third-party MDM solution to Fleet.
	RefetchMDMUnenrollCriticalQueryDuration = 3 * time.Minute

	// MDMProfileProcessingKeyPrefix is used to indicate that a host is currently being processed for MDM profile installation.
	// We wrap the key in braces to make Redis hash the keys to the same slot, avoiding CrossSlot errors.
	MDMProfileProcessingKeyPrefix = "{mdm_profile_processing}" // + :hostUUID
	MDMProfileProcessingTTL       = 1 * time.Minute            // We use a low time here, to avoid letting it sit for too long in case of errors.

	AppleMDMCommandTypeClearPasscode = "ClearPasscode"

	OSUpdatesAlreadyConfiguredErrorMessage                       = "Couldn't add profile. OS updates are already configured. Remove the OS updates settings first."
	DiskEncryptionAlreadyEnforcedReason                          = "Disk encryption is already enforced. Turn off disk encryption enforcement first."
	DiskEncryptionAlreadyEnforcedErrorMessage                    = "Couldn't add profile. " + DiskEncryptionAlreadyEnforcedReason
	DiskEncryptionAlreadyEnforcedEditErrorMessage                = "Couldn't edit profile. " + DiskEncryptionAlreadyEnforcedReason
	DiskEncryptionEscrowAlreadyOnReason                          = "Disk encryption key escrow is already turned on. Turn off disk encryption key escrow first."
	DiskEncryptionEscrowAlreadyOnErrorMessage                    = "Couldn't add profile. " + DiskEncryptionEscrowAlreadyOnReason
	DiskEncryptionEscrowAlreadyOnEditErrorMessage                = "Couldn't edit profile. " + DiskEncryptionEscrowAlreadyOnReason
	DiskEncryptionProfileExistsErrorMessage                      = "Couldn't update disk encryption settings. A custom disk encryption profile already exists. Remove the custom profile first."
	CouldNotUpdateAppleOSSettingsWithCustomProfileErrorMessage   = "Couldn't update OS updates settings. A custom OS updates declaration profile already exists. Remove the custom profile first."
	CouldNotUpdateWindowsOSSettingsWithCustomProfileErrorMessage = "Couldn't update OS updates settings. A custom OS updates profile already exists. Remove the custom profile first."
	WindowsMDMNotTurnedOnMessage                                 = `Windows MDM isn’t turned on. This can be enabled by setting "controls.windows_mdm_enabled: true" in the default configuration. Visit https://fleetdm.com/guides/windows-mdm-setup and https://fleetdm.com/docs/configuration/yaml-files#controls to learn more about enabling MDM.`
)

// FleetVarName represents the name of a Fleet variable (without the FLEET_VAR_ prefix).
// It provides clearer semantics when used in function signatures and data structures.
type FleetVarName string

// Includes $FLEET_VAR prefix
func (n FleetVarName) WithPrefix() string {
	return fmt.Sprintf("$FLEET_VAR_%s", n)
}

// Includes ${FLEET_VAR_} braces
func (n FleetVarName) WithBraces() string {
	return fmt.Sprintf("${FLEET_VAR_%s}", n)
}

const (
	// FleetVarNDESSCEPChallenge and other variables are used as $FLEET_VAR_<VARIABLE_NAME>.
	// For example: $FLEET_VAR_NDES_SCEP_CHALLENGE
	// Currently, we assume the variables are fully unique and not substrings of each other.
	//
	// NOTE: if you add new variables, make sure you create a DB migration to insert them
	// in the fleet_variables table. At some point we should refactor those constants/regexp
	// and the FindFleetVariables logic to use the DB table instead of hardcoding them here
	// (not doing it now because of time constraints to finish the story for the release).

	// Host variables
	FleetVarHostHardwareSerial              FleetVarName = "HOST_HARDWARE_SERIAL"
	FleetVarHostEndUserIDPUsername          FleetVarName = "HOST_END_USER_IDP_USERNAME"
	FleetVarHostEndUserIDPUsernameLocalPart FleetVarName = "HOST_END_USER_IDP_USERNAME_LOCAL_PART"
	FleetVarHostEndUserIDPGroups            FleetVarName = "HOST_END_USER_IDP_GROUPS"
	FleetVarHostEndUserIDPDepartment        FleetVarName = "HOST_END_USER_IDP_DEPARTMENT"
	FleetVarHostEndUserIDPFullname          FleetVarName = "HOST_END_USER_IDP_FULL_NAME"
	FleetVarHostEndUserIDPExternalID        FleetVarName = "HOST_END_USER_IDP_EXTERNAL_ID"
	FleetVarHostUUID                        FleetVarName = "HOST_UUID"
	FleetVarHostPlatform                    FleetVarName = "HOST_PLATFORM"

	// FleetVarHostTargetOSVersion and FleetVarHostTargetOSDeadline are
	// Fleet-internal: they are only ever placed in Fleet's own OS-update
	// declaration when the platform's minimum_version is "latest", and are
	// resolved per host at declaration fetch time from host_mdm_apple_os_updates.
	// They are deliberately absent from the lists of variables admins may use in
	// their own profiles and declarations.
	FleetVarHostTargetOSVersion  FleetVarName = "HOST_TARGET_OS_VERSION"
	FleetVarHostTargetOSDeadline FleetVarName = "HOST_TARGET_OS_DEADLINE"

	// FleetVarPatchNotificationURL is Fleet-internal in the same way: resolved to
	// a notification's device page URL at fetch time, and deliberately absent
	// from FleetVarsSupportedInScripts since it carries a device auth token.
	FleetVarPatchNotificationURL FleetVarName = "PATCH_NOTIFICATION_URL"

	// FleetVarPSSODeviceRegistrationToken is the admin-facing variable placed in
	// the RegistrationToken key of a Fleet com.apple.extensiblesso (Platform SSO
	// v2) payload. It resolves to the FLEET_HOST_SECRET_ placeholder of the same
	// name at profile-send time and is expanded to a per-host, Fleet-signed JWT
	// at command-fetch time (so the token is never stored and never visible on
	// the /commands endpoint).
	FleetVarPSSODeviceRegistrationToken FleetVarName = "PSSO_DEVICE_REGISTRATION_TOKEN" // nolint:gosec // G101: variable name, not a credential

	// FleetVarEntraSignInSecret goes at the end of the Self-service web clip's URL, after EntraSignInSecretFragment.
	// It's filled in like FleetVarPSSODeviceRegistrationToken, and proves that the page was opened from the link on the
	// host and not by someone who only knows its UUID.
	FleetVarEntraSignInSecret FleetVarName = "ENTRA_SIGN_IN_SECRET" // nolint:gosec // G101: variable name, not a credential

	// FleetVarSilentMigrationSCEPChallenge marks the SCEP challenge in the FLEET_SILENT_MIGRATION_ENROLLMENT_PROFILE
	// env profile. It's replaced with the SCEP challenge host secret when renewals are sent, and is deliberately
	// absent from the variables allowed in configuration profiles, so uploads can't get an enrollment challenge.
	FleetVarSilentMigrationSCEPChallenge FleetVarName = "SILENT_MIGRATION_SCEP_CHALLENGE" // nolint:gosec // G101: variable name, not a credential

	// Certificate authority variables
	FleetVarNDESSCEPChallenge            FleetVarName = "NDES_SCEP_CHALLENGE"
	FleetVarNDESSCEPProxyURL             FleetVarName = "NDES_SCEP_PROXY_URL"
	FleetVarSCEPRenewalID                FleetVarName = "SCEP_RENEWAL_ID" // deprecated in favor of FleetVarCertificateRenewalID, but remains for back-compat
	FleetVarCertificateRenewalID         FleetVarName = "CERTIFICATE_RENEWAL_ID"
	FleetVarDigiCertDataPrefix           FleetVarName = "DIGICERT_DATA_"
	FleetVarDigiCertPasswordPrefix       FleetVarName = "DIGICERT_PASSWORD_" // nolint:gosec // G101: Potential hardcoded credentials
	FleetVarEJBCADataPrefix              FleetVarName = "EJBCA_DATA_"
	FleetVarEJBCAPasswordPrefix          FleetVarName = "EJBCA_PASSWORD_" // nolint:gosec // G101: Potential hardcoded credentials
	FleetVarCustomSCEPChallengePrefix    FleetVarName = "CUSTOM_SCEP_CHALLENGE_"
	FleetVarCustomSCEPProxyURLPrefix     FleetVarName = "CUSTOM_SCEP_PROXY_URL_"
	FleetVarSmallstepSCEPChallengePrefix FleetVarName = "SMALLSTEP_SCEP_CHALLENGE_"
	FleetVarSmallstepSCEPProxyURLPrefix  FleetVarName = "SMALLSTEP_SCEP_PROXY_URL_"
	FleetVarSCEPWindowsCertificateID     FleetVarName = "SCEP_WINDOWS_CERTIFICATE_ID" // nolint:gosec // G101: Potential hardcoded credentials

	// FleetVarConditionalAccessSCEPURL points a SCEP profile at Fleet's conditional access SCEP server. On Windows it
	// also marks the certificate as Fleet-tracked.
	FleetVarConditionalAccessSCEPURL FleetVarName = "CONDITIONAL_ACCESS_SCEP_URL"
	// FleetVarConditionalAccessSCEPChallenge is filled in with a one-time challenge for the host when the profile is
	// sent. Profiles written before it existed carry a global enroll secret instead.
	FleetVarConditionalAccessSCEPChallenge FleetVarName = "CONDITIONAL_ACCESS_SCEP_CHALLENGE" // nolint:gosec // G101: variable name, not a credential

	// OneTimeChallengeTTL is the time to live for one-time challenges.
	OneTimeChallengeTTL = 1 * time.Hour
)

// ChallengeScope is the delivery a one-time challenge is created for. A challenge is only accepted for the scope it
// was created with.
type ChallengeScope struct {
	HostUUID string
	// ProfileUUID is the profile UUID, or "g<certificate template ID>" for Android certificate templates.
	ProfileUUID string
	// CAName is empty for Android certificate templates, where the template already determines the CA.
	CAName string
}

// NDESNotConfiguredMsg is the failure detail for a $FLEET_VAR_NDES_SCEP_CHALLENGE
// reference when no NDES certificate authority is configured.
const NDESNotConfiguredMsg = "NDES is not configured. Fleet couldn't populate $FLEET_VAR_NDES_SCEP_CHALLENGE."

// HasCAVariables returns true if any of the given Fleet variable names
// (as returned by variables.Find, without the FLEET_VAR_ prefix) correspond
// to a certificate authority variable.
func HasCAVariables(fleetVars []string) bool {
	for _, v := range fleetVars {
		if v == string(FleetVarNDESSCEPChallenge) || v == string(FleetVarNDESSCEPProxyURL) ||
			v == string(FleetVarSCEPRenewalID) || v == string(FleetVarCertificateRenewalID) || v == string(FleetVarSCEPWindowsCertificateID) ||
			v == string(FleetVarConditionalAccessSCEPURL) || v == string(FleetVarConditionalAccessSCEPChallenge) ||
			strings.HasPrefix(v, string(FleetVarDigiCertDataPrefix)) || strings.HasPrefix(v, string(FleetVarDigiCertPasswordPrefix)) ||
			strings.HasPrefix(v, string(FleetVarEJBCADataPrefix)) || strings.HasPrefix(v, string(FleetVarEJBCAPasswordPrefix)) ||
			strings.HasPrefix(v, string(FleetVarCustomSCEPChallengePrefix)) || strings.HasPrefix(v, string(FleetVarCustomSCEPProxyURLPrefix)) ||
			strings.HasPrefix(v, string(FleetVarSmallstepSCEPChallengePrefix)) || strings.HasPrefix(v, string(FleetVarSmallstepSCEPProxyURLPrefix)) {
			return true
		}
	}
	return false
}

var (
	// Fleet variable regexp patterns
	FleetVarHostHardwareSerialRegexp              = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarHostHardwareSerial))
	FleetVarHostEndUserIDPUsernameRegexp          = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarHostEndUserIDPUsername))
	FleetVarHostEndUserIDPDepartmentRegexp        = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarHostEndUserIDPDepartment))
	FleetVarHostEndUserIDPUsernameLocalPartRegexp = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarHostEndUserIDPUsernameLocalPart))
	FleetVarHostEndUserIDPGroupsRegexp            = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarHostEndUserIDPGroups))
	FleetVarNDESSCEPChallengeRegexp               = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarNDESSCEPChallenge))
	FleetVarNDESSCEPProxyURLRegexp                = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarNDESSCEPProxyURL))
	FleetVarHostEndUserIDPFullnameRegexp          = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarHostEndUserIDPFullname))
	FleetVarHostEndUserIDPExternalIDRegexp        = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarHostEndUserIDPExternalID))
	// FleetVarRenewalIDRegexp matches either the preferred CERTIFICATE_RENEWAL_ID
	// or the legacy SCEP_RENEWAL_ID name. Use this for validation checks where
	// either form satisfies the requirement.
	FleetVarRenewalIDRegexp = regexp.MustCompile(fmt.Sprintf(
		`(\$FLEET_VAR_%[1]s)|(\${FLEET_VAR_%[1]s})|(\$FLEET_VAR_%[2]s)|(\${FLEET_VAR_%[2]s})`,
		FleetVarCertificateRenewalID, FleetVarSCEPRenewalID,
	))
	FleetVarHostUUIDRegexp                    = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarHostUUID))
	FleetVarHostPlatformRegexp                = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarHostPlatform))
	FleetVarSCEPWindowsCertificateIDRegexp    = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarSCEPWindowsCertificateID))
	FleetVarPSSODeviceRegistrationTokenRegexp = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarPSSODeviceRegistrationToken))
	// nolint:gosec // G101: variable name, not a credential
	FleetVarEntraSignInSecretRegexp        = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarEntraSignInSecret))
	FleetVarConditionalAccessSCEPURLRegexp = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarConditionalAccessSCEPURL))
	// nolint:gosec // G101: variable name, not a credential
	FleetVarConditionalAccessSCEPChallengeRegexp = regexp.MustCompile(fmt.Sprintf(`(\$FLEET_VAR_%s)|(\${FLEET_VAR_%[1]s})`, FleetVarConditionalAccessSCEPChallenge))

	IDPFleetVariables = []FleetVarName{
		FleetVarHostEndUserIDPUsername,
		FleetVarHostEndUserIDPUsernameLocalPart,
		FleetVarHostEndUserIDPGroups,
		FleetVarHostEndUserIDPDepartment,
		FleetVarHostEndUserIDPFullname,
		FleetVarHostEndUserIDPExternalID,
	}
	// FleetVarsSupportedInDigiCert lists the variables allowed in a DigiCert CA's common name, seat ID, and UPN.
	// The IdP variables come from IDPFleetVariables because that's the list the CA field substitution resolves.
	FleetVarsSupportedInDigiCert = slices.Concat([]FleetVarName{
		FleetVarHostHardwareSerial,
		FleetVarHostPlatform,
		FleetVarHostUUID,
	}, IDPFleetVariables)
	// FleetVarsSupportedInEJBCA lists the variables allowed in an EJBCA CA's common name, username template, and UPN.
	FleetVarsSupportedInEJBCA = FleetVarsSupportedInDigiCert
)

type AppleMDM struct {
	CommonName   string    `json:"common_name"`
	SerialNumber string    `json:"serial_number"`
	Issuer       string    `json:"issuer"`
	RenewDate    time.Time `json:"renew_date"`
}

func (a AppleMDM) AuthzType() string {
	return "mdm_apple"
}

type ABMToken struct {
	ID               uint      `db:"id" json:"id"`
	AppleID          string    `db:"apple_id" json:"apple_id"`
	OrganizationName string    `db:"organization_name" json:"org_name"`
	RenewAt          time.Time `db:"renew_at" json:"renew_date"`
	TermsExpired     bool      `db:"terms_expired" json:"terms_expired"`
	TokenInvalid     bool      `db:"token_invalid" json:"token_invalid"`
	// ServerUUID is Apple's identifier for this MDM server in Apple Business,
	// returned by the DEP AccountDetail API. Empty until fetched.
	ServerUUID string `db:"server_uuid" json:"mdm_server_uuid"`
	// IsDefault marks the token used for GetToken, and other cases where we need to pass a default token.
	IsDefault bool `db:"is_default" json:"default"`

	MacOSDefaultTeamID  *uint  `db:"macos_default_team_id" json:"-"`
	IOSDefaultTeamID    *uint  `db:"ios_default_team_id" json:"-"`
	IPadOSDefaultTeamID *uint  `db:"ipados_default_team_id" json:"-"`
	TvOSDefaultTeamID   *uint  `db:"tvos_default_team_id" json:"-"`
	BYODDefaultTeamID   *uint  `db:"byod_default_team_id" json:"-"`
	EncryptedToken      []byte `db:"token" json:"-"`
	EnrollmentURLToken  []byte `db:"enrollment_url_token" json:"-"`

	// MDMServerURL is not a database field, it is computed from the AppConfig's
	// Server URL and the static path to the MDM endpoint (using
	// apple_mdm.ResolveAppleMDMURL).
	MDMServerURL string `db:"-" json:"mdm_server_url"`

	// the following fields are not in the abm_tokens table, they must be queried
	// by a LEFT JOIN on the corresponding team, coalesced to "No team" if
	// null (no team).
	MacOSTeamName  string `db:"macos_team" json:"-"`
	IOSTeamName    string `db:"ios_team" json:"-"`
	IPadOSTeamName string `db:"ipados_team" json:"-"`
	TvOSTeamName   string `db:"tvos_team" json:"-"`
	BYODTeamName   string `db:"byod_team" json:"-"`

	// These fields are composed of the ID and name fields above, and are used in API responses.
	MacOSTeam  ABMTokenTeam `json:"macos_fleet"`
	IOSTeam    ABMTokenTeam `json:"ios_fleet"`
	IPadOSTeam ABMTokenTeam `json:"ipados_fleet"`
	TvOSTeam   ABMTokenTeam `json:"tvos_fleet"`
	BYODTeam   ABMTokenTeam `json:"byod_fleet"`
}

func (a ABMToken) AuthzType() string {
	return "mdm_apple"
}

// ABTokenTeamIDs are the per-platform default team ids submitted when updating
// an Apple Business token's team assignments. A nil or zero id means "Unassigned".
type ABTokenTeamIDs struct {
	MacOS  *uint
	IOS    *uint
	IPadOS *uint
	TvOS   *uint
	BYOD   *uint
}

// ABDefaultTeams holds the per-platform default teams configured on an Apple Business
// token. A nil entry means devices of that platform land in "Unassigned".
type ABDefaultTeams struct {
	MacOS  *Team
	IOS    *Team
	IPadOS *Team
	TvOS   *Team
}

// ForDeviceFamily returns the default team for a DEP sync device_family value.
// Anything unrecognized falls back to the macOS team, matching how Fleet types
// such devices as "darwin".
func (t ABDefaultTeams) ForDeviceFamily(deviceFamily string) *Team {
	switch deviceFamily {
	case "iPhone", "iPod":
		return t.IOS
	case "iPad":
		return t.IPadOS
	case DEPDeviceFamilyAppleTV:
		return t.TvOS
	default:
		return t.MacOS
	}
}

// All returns one entry per platform, in a fixed order. A nil entry means that
// platform has no default team, which callers read as "Unassigned" — devices of
// that family land there, so the nils are meaningful and not filtered out.
func (t ABDefaultTeams) All() []*Team {
	return []*Team{t.MacOS, t.IOS, t.IPadOS, t.TvOS}
}

type ABMTokenTeam struct {
	Name string `json:"name"`
	ID   uint   `json:"fleet_id"`
}

// PopulateTeams composes the per-platform fleet objects the API returns from the
// id and name columns, which are read separately (the ids live on abm_tokens,
// the names come from a LEFT JOIN on teams). A nil default fleet id means
// "Unassigned" and yields the zero id.
func (a *ABMToken) PopulateTeams() {
	a.MacOSTeam = ABMTokenTeam{Name: a.MacOSTeamName, ID: ptr.ValOrZero(a.MacOSDefaultTeamID)}
	a.IOSTeam = ABMTokenTeam{Name: a.IOSTeamName, ID: ptr.ValOrZero(a.IOSDefaultTeamID)}
	a.IPadOSTeam = ABMTokenTeam{Name: a.IPadOSTeamName, ID: ptr.ValOrZero(a.IPadOSDefaultTeamID)}
	a.TvOSTeam = ABMTokenTeam{Name: a.TvOSTeamName, ID: ptr.ValOrZero(a.TvOSDefaultTeamID)}
	a.BYODTeam = ABMTokenTeam{Name: a.BYODTeamName, ID: ptr.ValOrZero(a.BYODDefaultTeamID)}
}

// AppleCSR is the authorization subject of the Apple MDM setup endpoints.
type AppleCSR struct{}

func (a AppleCSR) AuthzType() string {
	return "mdm_apple"
}

// ABMTermsUpdater is the minimal interface required to get and update the
// AppConfig, and set an ABM token's terms_expired and token_invalid flags as
// required to handle the DEP API errors to indicate that Apple's terms have
// changed and must be accepted, or that the token itself was rejected.
// The Fleet Datastore satisfies this interface.
type ABMTermsUpdater interface {
	AppConfig(ctx context.Context) (*AppConfig, error)
	SaveAppConfig(ctx context.Context, info *AppConfig) error
	SetABMTokenTermsExpiredForOrgName(ctx context.Context, orgName string, expired bool) (wasSet bool, err error)
	CountABMTokensWithTermsExpired(ctx context.Context) (int, error)
	SetABMTokenInvalidForOrgName(ctx context.Context, orgName string, invalid bool) (wasSet bool, err error)
	IsABMTokenInvalidForOrgName(ctx context.Context, orgName string) (bool, error)
}

// MDMIdPAccount contains account information of a third-party IdP that can be
// later used for MDM operations like creating local accounts.
type MDMIdPAccount struct {
	UUID     string `db:"uuid"`
	Username string `db:"username"`
	Fullname string `db:"fullname"`
	Email    string `db:"email"`
}

type MDMAppleBootstrapPackage struct {
	Name      string    `json:"name"`
	TeamID    uint      `json:"fleet_id" db:"team_id"`
	Bytes     []byte    `json:"bytes,omitempty" db:"bytes"`
	Sha256    []byte    `json:"sha256" db:"sha256"`
	Token     string    `json:"token"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
	UpdatedAt time.Time `json:"-" db:"updated_at"`
	// PackageFile, when set, is stored in the object store in place of Bytes.
	PackageFile io.ReadSeeker `json:"-" db:"-"`
}

func (bp MDMAppleBootstrapPackage) AuthzType() string {
	return "mdm_apple_bootstrap_package"
}

func (bp *MDMAppleBootstrapPackage) URL(host string) (string, error) {
	pkgURL, err := url.Parse(host)
	if err != nil {
		return "", err
	}
	pkgURL.Path = "/api/latest/fleet/bootstrap"
	pkgURL.RawQuery = fmt.Sprintf("token=%s", bp.Token)
	return pkgURL.String(), nil
}

// MDMEULAPlatform is a platform that can have its own EULA.
type MDMEULAPlatform string

const (
	MDMEULAPlatformDarwin  MDMEULAPlatform = "darwin"
	MDMEULAPlatformWindows MDMEULAPlatform = "windows"
)

// Validated returns the platform an EULA request acts on. Empty means darwin,
// so clients from before Windows EULAs keep working.
func (p MDMEULAPlatform) Validated() (MDMEULAPlatform, error) {
	switch p {
	case "":
		return MDMEULAPlatformDarwin, nil
	case MDMEULAPlatformDarwin, MDMEULAPlatformWindows:
		return p, nil
	default:
		return "", NewInvalidArgumentError("platform", `must be "darwin" or "windows"`)
	}
}

// ValidateEULAPlatform returns the platform an EULA request acts on, once
// that platform's MDM is turned on. The EULA routes serve both platforms, so
// route middleware can't check the MDM; the free and Premium builds share this.
func ValidateEULAPlatform(ctx context.Context, svc Service, platform MDMEULAPlatform) (MDMEULAPlatform, error) {
	platform, err := platform.Validated()
	if err != nil {
		return "", err
	}
	if platform == MDMEULAPlatformWindows {
		err = svc.VerifyMDMWindowsConfigured(ctx)
	} else {
		err = svc.VerifyMDMAppleConfigured(ctx) // Validated leaves only darwin
	}
	if err != nil {
		return "", err
	}
	return platform, nil
}

// MDMEULA represents an EULA (End User License Agreement) file.
type MDMEULA struct {
	Name      string    `json:"name"`
	Bytes     []byte    `json:"bytes"`
	Sha256    []byte    `json:"sha256" db:"sha256"`
	Token     string    `json:"token"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
	// Platform is reported in metadata, since the endpoints serve both.
	Platform MDMEULAPlatform `json:"platform,omitempty" db:"platform"`
}

// MDMEULAMetadataLookup is the cached result of looking up a platform's EULA
// metadata. A nil EULA records that none is uploaded: that is the usual answer,
// and caching it is what keeps the Windows terms page off the database.
type MDMEULAMetadataLookup struct {
	EULA *MDMEULA
}

// Clone implements Cloner.
func (l *MDMEULAMetadataLookup) Clone() (Cloner, error) {
	clone := &MDMEULAMetadataLookup{}
	if l.EULA != nil {
		eula := *l.EULA
		eula.Bytes = bytes.Clone(l.EULA.Bytes)
		eula.Sha256 = bytes.Clone(l.EULA.Sha256)
		clone.EULA = &eula
	}
	return clone, nil
}

// MaxEULAFileNameLength matches the eulas.name column, varchar(255).
const MaxEULAFileNameLength = 255

// MDMEULADefaultDarwinFileName names a macOS EULA whose uploaded name has nothing usable left after sanitizing. The
// content is always a PDF, so the extension holds.
const MDMEULADefaultDarwinFileName = "eula.pdf"

// AuthzType is the same for every platform: their EULAs have the same access.
func (e MDMEULA) AuthzType() string {
	return "mdm_eula"
}

// SanitizeEULAFileName returns the last element of an uploaded EULA file name,
// splitting on both "/" and "\", without control or format characters (such as
// a right-to-left override that disguises the extension). fleetctl
// generate-gitops writes the stored name to disk on any OS, so it must not
// carry a path. It returns "" when nothing usable is left.
func SanitizeEULAFileName(name string) string {
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name))
	if name == "." || name == ".." {
		return ""
	}
	return name
}

// ExpectedMDMProfile represents an MDM profile that is expected to be installed on a host.
type ExpectedMDMProfile struct {
	ProfileUUID string `db:"profile_uuid"`
	// Identifier is the unique identifier used by macOS profiles
	Identifier string `db:"identifier"`
	// Name is the unique name used by Windows profiles
	Name string `db:"name"`
	// EarliestInstallDate is the earliest updated_at of all team profiles with the same checksum.
	// It is used to assess the case where a host has installed a profile with the identifier
	// expected by the host's current team, but the host's install_date is earlier than the
	// updated_at expected by the host's current. This can happen, for example, if a host is
	// transferred to a team created after the host installed the profile. To avoid treating this as
	// a missing profile, we use the earliest_updated_at of all profiles with the same checksum.
	// Ideally, we would simply compare the checksums of the installed and expected profiles, but
	// the checksums are not available in the osquery profiles table.
	EarliestInstallDate time.Time `db:"earliest_install_date"`
	// RawProfile contains the raw profile contents
	RawProfile []byte `db:"raw_profile"`
	// CountProfileLabels is used to enable queries that filter based on profile <-> label mappings.
	CountProfileLabels uint `db:"count_profile_labels"`
	// CountHostLabels is used to enable queries that filter based on profile <-> label mappings.
	CountHostLabels uint `db:"count_host_labels"`
	// CountNonBrokenLabels is used to enable queries that filter based on profile <-> label mappings.
	CountNonBrokenLabels uint `db:"count_non_broken_labels"`
}

// IsWithinGracePeriod returns true if the host is within the grace period for the profile.
//
// The grace period is defined as 1 hour after the profile was updated. It is checked against the
// host's detail_updated_at timestamp to allow for the host to check in at least once before the
// profile is considered failed. If the host is online, it should report detail queries hourly by
// default. If the host is offline, it should report detail queries shortly after it comes back
// online.
//
// Note: The host detail timestamp is updated after the current set is ingested
// see https://github.com/fleetdm/fleet/blob/e9fd28717d474668ca626efbacdd0615d42b2e0a/server/service/osquery.go#L950
func (ep ExpectedMDMProfile) IsWithinGracePeriod(hostDetailUpdatedAt time.Time) bool {
	gracePeriod := 1 * time.Hour
	return hostDetailUpdatedAt.Before(ep.EarliestInstallDate.Add(gracePeriod))
}

// HostMDMProfileRetryCount represents the number of times Fleet has attempted to install
// the identified profile on a host.
type HostMDMProfileRetryCount struct {
	// Identifier is the unique identifier used by macOS profiles
	ProfileIdentifier string `db:"profile_identifier"`
	// ProfileName is the unique name used by Windows profiles
	ProfileName string `db:"profile_name"`
	Retries     uint   `db:"retries"`
}

// ProfileACMECommandResult bundles the gates needed to decide whether an
// InstallProfile ack should trigger a CertificateList refetch on macOS, and
// which channel to send it on. Computed in a single query keyed on
// (host_uuid, command_uuid).
type ProfileACMECommandResult struct {
	HostID         uint   `db:"host_id"`
	Platform       string `db:"platform"`
	ProfileUUID    string `db:"profile_uuid"`
	HasACMEPayload bool   `db:"has_acme_payload"`
	// Scope tells which channel installed the profile, hence which keychain its
	// ACME cert landed in.
	Scope PayloadScope `db:"scope"`
	// UserEnrollmentID is the host's active user-channel enrollment, resolved
	// only for user-scoped profiles. Empty when there is none.
	UserEnrollmentID string `db:"user_enrollment_id"`
}

// TeamIDSetter defines the method to set a TeamID value on a struct,
// which helps define authorization helpers based on teams.
type TeamIDSetter interface {
	SetTeamID(tid *uint)
}

// CommandEnqueueResult is the result of a command execution on enrolled Apple devices.
type CommandEnqueueResult struct {
	// CommandUUID is the unique identifier for the command.
	CommandUUID string `json:"command_uuid,omitempty"`
	// RequestType is the name of the command.
	RequestType string `json:"request_type,omitempty"`
	// FailedUUIDs is the list of host UUIDs that failed to receive the command.
	FailedUUIDs []string `json:"failed_uuids,omitempty"`
	// Platform is the platform of the hosts targeted by the command.
	// Current possible values are "darwin" or "windows".
	// Here "darwin" means "Apple" devices (iOS/iPadOS/macOS).
	Platform string `json:"platform"`
}

// MDMCommandAuthz is used to check user authorization to read/write an
// MDM command.
type MDMCommandAuthz struct {
	TeamID   *uint  `json:"fleet_id"` // required for authorization by team
	Platform string `json:"platform"` // Platform of the targeted host
}

// SetTeamID implements the TeamIDSetter interface.
func (m *MDMCommandAuthz) SetTeamID(tid *uint) {
	m.TeamID = tid
}

func (m MDMCommandAuthz) ExtraAuthz() (map[string]any, error) {
	return map[string]any{
		"is_apple_mobile": IsAppleMobilePlatform(m.Platform),
	}, nil
}

// AuthzType implements authz.AuthzTyper.
func (m MDMCommandAuthz) AuthzType() string {
	return "mdm_command"
}

// MDMCommandResult holds the result of a command execution provided by
// the target device.
type MDMCommandResult struct {
	// HostUUID is the MDM enrollment ID. Note: For Windows devices, host uuid is distinct from
	// device id.
	HostUUID string `json:"host_uuid" db:"host_uuid"`
	// CommandUUID is the unique identifier of the command.
	CommandUUID string `json:"command_uuid" db:"command_uuid"`
	// Status is the command status. One of Acknowledged, Error, or NotNow for
	// Apple, or 200, 400, etc for Windows.
	Status string `json:"status" db:"status"`
	// UpdatedAt is the last update timestamp of the command result.
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
	// RequestType is the command's request type, which is basically the
	// command name.
	RequestType string `json:"request_type" db:"request_type"`
	// Result is the original command result XML plist. If the status is Error, it will include the
	// ErrorChain key with more information.
	Result []byte `json:"result" db:"result"`
	// Hostname is not filled by the query, it is filled in the service layer
	// afterwards. To make that explicit, the db field tag is explicitly ignored.
	Hostname string `json:"hostname" db:"-"`
	// Payload is the contents of the command
	Payload []byte `json:"payload" db:"payload"`
	// Name is the optional human-readable name of the command, currently used for profile name when adding/removing
	Name *string `json:"name" db:"name"`
	// ResultsMetadata contains command-specific metadata.
	// VPP install commands include a "software_installed" boolean and
	// "vpp_verify_timeout_seconds" integer.
	ResultsMetadata map[string]any `json:"results_metadata,omitempty" db:"-"`
}

// MDMCommand represents an MDM command that has been enqueued for
// execution.
type MDMCommand struct {
	// HostUUID is the UUID of the host targeted by the command.
	HostUUID string `json:"host_uuid" db:"host_uuid"`
	// CommandUUID is the unique identifier of the command.
	CommandUUID string `json:"command_uuid" db:"command_uuid"`
	// UpdatedAt is the last update timestamp of the command result.
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
	// RequestType is the command's request type, which is basically the
	// command name.
	RequestType string `json:"request_type" db:"request_type"`
	// Status is the command status. One of Pending, Acknowledged, Error, or NotNow.
	Status string `json:"status" db:"status"`
	// Hostname is the hostname of the host that executed the command.
	Hostname string `json:"hostname" db:"hostname"`
	// TeamID is the host's team, null if the host is in no team. This is used
	// to authorize the user to see the command, it is not returned as part of
	// the response payload.
	TeamID *uint `json:"-" db:"team_id"`
	// Name is the optional human-readable name of the command, currently used for profile name when adding/removing
	Name *string `json:"name" db:"name"`
	// CommandStatus is the fleet computed field representing the status of the command
	// based on the MDM protocol status
	CommandStatus MDMCommandStatusFilter `json:"command_status" db:"command_status"`
}

// MDMCommandListOptions defines the options to control the list of MDM
// Commands to return. Although it only supports the standard list
// options for now, in the future we expect to add filtering options.
//
// https://github.com/fleetdm/fleet/issues/11008#issuecomment-1503466119
type MDMCommandListOptions struct {
	ListOptions
	Filters MDMCommandFilters
}

// Pagination bounds for the list-MDM-commands endpoint (GET /api/v1/fleet/commands).
const (
	// DefaultMDMCommandsPerPage is the per_page value used when none is specified on the request.
	DefaultMDMCommandsPerPage uint = 10
	// MaxMDMCommandsPerPage caps per_page so a single request can't scan an unbounded number of command rows.
	MaxMDMCommandsPerPage uint = 1000
	// MaxMDMCommandsPage caps the offset (page * per_page) so deep
	// traversal can't cause a timeout issue. Clients that need to walk the full set
	// should use cursor pagination via the after query parameter.
	MaxMDMCommandsPage uint = 100
)

type MDMCommandStatusFilter string

const (
	MDMCommandStatusFilterPending MDMCommandStatusFilter = "pending"
	MDMCommandStatusFilterRan     MDMCommandStatusFilter = "ran"
	MDMCommandStatusFilterFailed  MDMCommandStatusFilter = "failed"
)

var AllMDMCommandStatusFilters = []MDMCommandStatusFilter{
	MDMCommandStatusFilterPending,
	MDMCommandStatusFilterRan,
	MDMCommandStatusFilterFailed,
}

type MDMCommandFilters struct {
	HostIdentifier  string
	RequestType     string
	CommandStatuses []MDMCommandStatusFilter
}

type MDMPlatformsCounts struct {
	MacOS   uint `db:"macos" json:"macos"`
	Windows uint `db:"windows" json:"windows"`
	Linux   uint `db:"linux" json:"linux"`
}

type MDMDiskEncryptionSummary struct {
	Verified            MDMPlatformsCounts `db:"verified" json:"verified"`
	Verifying           MDMPlatformsCounts `db:"verifying" json:"verifying"`
	ActionRequired      MDMPlatformsCounts `db:"action_required" json:"action_required"`
	Enforcing           MDMPlatformsCounts `db:"enforcing" json:"enforcing"`
	Failed              MDMPlatformsCounts `db:"failed" json:"failed"`
	RemovingEnforcement MDMPlatformsCounts `db:"removing_enforcement" json:"removing_enforcement"`
}

// MDMProfilesSummary reports the number of hosts being managed with configuration
// profiles, disk encryption or certificate templates.
// Each host may be counted in only one of four mutually exclusive categories: Failed, Pending, Verifying, or Verified.
type MDMProfilesSummary struct {
	// Verified includes each host where Fleet has verified the installation of all the
	// profiles currently applicable to the host. If any of the profiles are pending, failed, or
	// subject to verification for the host, the host is not counted as verified.
	Verified uint `json:"verified" db:"verified"`
	// Verifying includes each host where the MDM service has successfully delivered all the
	// profiles currently applicable to the host. If any of the profiles are pending or failed for
	// the host, the host is not counted as verifying.
	Verifying uint `json:"verifying" db:"verifying"`
	// Pending includes each host that has not yet applied one or more of the profiles currently
	// applicable to the host. If a host failed to apply any profiles, it is not counted as pending.
	Pending uint `json:"pending" db:"pending"`
	// Failed includes each host that has failed to apply one or more of the profiles currently
	// applicable to the host.
	Failed uint `json:"failed" db:"failed"`
}

// HostMDMProfile is the status of an MDM profile on a host. It can be used to represent either
// a Windows or macOS profile.
type HostMDMProfile struct {
	HostUUID              string           `db:"-" json:"-"`
	CommandUUID           string           `db:"-" json:"-"`
	ProfileUUID           string           `db:"-" json:"profile_uuid"`
	Name                  string           `db:"-" json:"name"`
	Identifier            string           `db:"-" json:"-"`
	Status                *string          `db:"-" json:"status"` // MDMDeliveryStatus or CertificateTemplateStatus
	OperationType         MDMOperationType `db:"-" json:"operation_type"`
	Detail                string           `db:"-" json:"detail"`
	Platform              string           `db:"-" json:"platform"`
	Scope                 *string          `db:"-" json:"scope"` // Scope and ManagedLocalAccount will be null on unsupported platforms
	ManagedLocalAccount   *string          `db:"-" json:"managed_local_account"`
	CertificateTemplateID *uint            `db:"-" json:"certificate_template_id,omitempty"`
	// Retrying reports that Fleet is in the middle of automatically retrying this profile after a
	// failed install, which leaves it in an in-progress status with nothing else to distinguish it
	// from a first delivery. RetryCount is the number of retries already used and MaxRetries the
	// number allowed, for reporting which attempt is in flight. Note that RetryCount is also set by
	// a manual resend, so it does not on its own mean Fleet is retrying — use Retrying for that.
	// All three are only set for Android certificate templates, and only on installs: removals are
	// never retried.
	Retrying   *bool `db:"-" json:"retrying,omitempty"`
	RetryCount *uint `db:"-" json:"retry_count,omitempty"`
	MaxRetries *uint `db:"-" json:"max_retries,omitempty"`

	SelfService bool `db:"-" json:"self_service"`
	Hidden      bool `db:"-" json:"hidden"`
}

// MDMDeliveryStatus is the status of an MDM command to apply a profile
// to a device (whether it is installing or removing).
type MDMDeliveryStatus string

// List of possible MDMDeliveryStatus values. For a given host, the status
// of a profile can be either of those, or NULL. The meaning of the status is
// as follows:
//
//   - failed: the MDM command failed to apply, and it won't retry. This is
//     currently a terminal state. TODO(mna): for macOS currently we only retry if the
//     command failed to enqueue in ReconcileProfile (it resets the status to
//     NULL). A failure in the asynchronous actual response of the MDM command
//     (via MDMAppleCheckinAndCommandService.CommandAndReportResults) results in
//     a retry of mdm.MaxAppleProfileRetries times (or mdm.MaxWindowsProfileRetries for Windows) and if it still reports as failed
//     it will be set to failed permanently.
//
//   - verified: the MDM command was successfully applied, and Fleet has
//     independently verified the status. This is a terminal state.
//
//   - verifying: the MDM command was successfully applied, but Fleet has not
//     independently verified the status. This is an intermediate state,
//     it may transition to failed, pending, or NULL.
//
//   - pending: the cron job that executes the MDM commands to apply profiles
//     is processing this host, and the MDM command may even be enqueued. This
//     is a temporary state, it may transition to failed, verifying, or NULL.
//
//   - NULL: the status set for profiles that need to be applied to a host
//     (installed or removed), e.g. because the profile just got added to the
//     host's team, or because the host moved to a new team, etc. This is a
//     temporary state, it may transition to pending when the cron job runs to
//     apply the profile. It may also be simply deleted from the host's profiles
//     without the need to run an MDM command if the profile becomes unneeded and
//     that status is for an Install operation (e.g. the profile got deleted from
//     the team, or the host was moved to a team that doesn't apply that profile)
//     or vice-versa if that status is for a Remove but the profile becomes
//     required again. For the sake of statistics, as reported by
//     the summary endpoints/functions or for the list hosts filter, a NULL
//     status is equivalent to a Pending status.
var (
	MDMDeliveryFailed    MDMDeliveryStatus = "failed"
	MDMDeliveryVerified  MDMDeliveryStatus = "verified"
	MDMDeliveryVerifying MDMDeliveryStatus = "verifying"
	MDMDeliveryPending   MDMDeliveryStatus = "pending"
)

func (s MDMDeliveryStatus) IsValid() bool {
	switch s {
	case MDMDeliveryFailed, MDMDeliveryPending, MDMDeliveryVerifying, MDMDeliveryVerified:
		return true
	default:
		return false
	}
}

// StringPtr returns a pointer to the string representation of the status.
func (s *MDMDeliveryStatus) StringPtr() *string {
	if s == nil {
		return nil
	}
	str := string(*s)
	return &str
}

type MDMOperationType string

const (
	MDMOperationTypeInstall MDMOperationType = "install"
	MDMOperationTypeRemove  MDMOperationType = "remove"
)

func (o MDMOperationType) IsValid() bool {
	switch o {
	case MDMOperationTypeInstall, MDMOperationTypeRemove:
		return true
	default:
		return false
	}
}

// MDMConfigProfileAuthz is used to check user authorization to read/write an
// MDM configuration profile.
type MDMConfigProfileAuthz struct {
	TeamID *uint `json:"fleet_id"` // required for authorization by team
}

// AuthzType implements authz.AuthzTyper.
func (m MDMConfigProfileAuthz) AuthzType() string {
	return "mdm_config_profile"
}

// MDMConfigProfileLabelFilter filters configuration profiles by the labels
// they target. Each list matches profiles that target any of its labels.
type MDMConfigProfileLabelFilter struct {
	// LabelIDs matches profiles that include these labels (include all or include any).
	LabelIDs []uint
	// ExcludeLabelIDs matches profiles that exclude these labels.
	ExcludeLabelIDs []uint
}

// MDMConfigProfilePayload is the platform-agnostic struct returned by
// endpoints that return MDM configuration profiles (get/list profiles).
type MDMConfigProfilePayload struct {
	ProfileUUID string `json:"profile_uuid" db:"profile_uuid"`
	TeamID      *uint  `json:"fleet_id" db:"team_id"` // null for no-team
	Name        string `json:"name" db:"name"`
	Description string `json:"description" db:"description"`
	Platform    string `json:"platform" db:"platform"`               // "windows", "android" or "darwin"
	Identifier  string `json:"identifier,omitempty" db:"identifier"` // only set for macOS
	Scope       string `json:"scope,omitempty" db:"scope"`           // only set for macOS, can be "System" or "User"
	// PayloadDisplayName is the name inside a .mobileconfig, which can differ
	// from Name once an admin renames the profile. Empty for other types.
	PayloadDisplayName string `json:"payload_display_name,omitempty" db:"-"`
	// Checksum is the following
	// - for Apple configuration profiles: the MD5 checksum of the profile contents
	// - for Apple device declarations: the MD5 checksum of the profile contents and secrets updated timestamp (if profile contains secret variables)
	// - for Windows: always empty
	Checksum         []byte                      `json:"checksum,omitempty" db:"checksum"`
	CreatedAt        time.Time                   `json:"created_at" db:"created_at"`
	UploadedAt       time.Time                   `json:"updated_at" db:"uploaded_at"` // NOTE: JSON field is still `updated_at` for historical reasons, would be an API breaking change
	LabelsIncludeAll []ConfigurationProfileLabel `json:"labels_include_all,omitempty" db:"-"`
	LabelsIncludeAny []ConfigurationProfileLabel `json:"labels_include_any,omitempty" db:"-"`
	LabelsExcludeAny []ConfigurationProfileLabel `json:"labels_exclude_any,omitempty" db:"-"`
	// Base64-encoded activation for declaration (DDM) profiles, null for any
	// other profile type and for declarations without a custom activation.
	Activation []byte `json:"activation" db:"-"`
	// SelfService is only supported for .mobileconfig profiles.
	SelfService bool `json:"self_service" db:"self_service"`
	Hidden      bool `json:"hidden" db:"hidden"`
}

// BatchModifyMDMConfigProfilePayload represents the payload for a config profile when
// performing a batch modify operation.
type BatchModifyMDMConfigProfilePayload struct {
	Profile []byte `json:"profile,omitempty"`
	Name    string `json:"name,omitempty"`
	// DisplayName is the older spelling of Name, kept for compatibility.
	DisplayName      string   `json:"display_name,omitempty"`
	Description      string   `json:"description,omitempty"`
	LabelsIncludeAll []string `json:"labels_include_all,omitempty"`
	LabelsIncludeAny []string `json:"labels_include_any,omitempty"`
	LabelsExcludeAny []string `json:"labels_exclude_any,omitempty"`
	SelfService      bool     `json:"self_service,omitempty"`
	Hidden           bool     `json:"hidden,omitempty"`
}

// MDMProfileBatchPayload represents the payload to batch-set the profiles for
// a team or no-team.
// MDMProfileChecksums holds the MD5 of a team's stored, unexpanded profile
// contents: Apple profiles by identifier, declarations and Windows profiles by
// name. Keys are lowercased, matching the columns' case-insensitive unique keys.
type MDMProfileChecksums struct {
	AppleByIdentifier  map[string][]byte
	DeclarationsByName map[string][]byte
	WindowsByName      map[string][]byte
}

type MDMProfileBatchPayload struct {
	Name string `json:"name,omitempty"`
	// DisplayName is the older spelling of Name on the public batch endpoint,
	// kept for compatibility. The service folds it into Name.
	DisplayName string `json:"display_name,omitempty"`
	Description string `json:"description,omitempty"`
	Contents    []byte `json:"contents,omitempty"`

	// Deprecated: Labels is the backwards-compatible way of specifying
	// LabelsIncludeAll.
	Labels           []string   `json:"labels,omitempty"`
	LabelsIncludeAll []string   `json:"labels_include_all,omitempty"`
	LabelsIncludeAny []string   `json:"labels_include_any,omitempty"`
	LabelsExcludeAny []string   `json:"labels_exclude_any,omitempty"`
	SecretsUpdatedAt *time.Time `json:"-"`

	// Base64-encoded custom activation, only valid for Apple declarations.
	Activation []byte `json:"activation,omitempty"`

	// SelfService is only valid for .mobileconfig profiles.
	SelfService bool `json:"self_service,omitempty"`
	Hidden      bool `json:"hidden,omitempty"`
}

func NewMDMConfigProfilePayloadFromWindows(cp *MDMWindowsConfigProfile) *MDMConfigProfilePayload {
	var tid *uint
	if cp.TeamID != nil && *cp.TeamID > 0 {
		tid = cp.TeamID
	}
	return &MDMConfigProfilePayload{
		ProfileUUID:      cp.ProfileUUID,
		TeamID:           tid,
		Name:             cp.Name,
		Description:      cp.Description,
		Platform:         "windows",
		Hidden:           cp.Hidden,
		CreatedAt:        cp.CreatedAt,
		UploadedAt:       cp.UploadedAt,
		LabelsIncludeAll: cp.LabelsIncludeAll,
		LabelsIncludeAny: cp.LabelsIncludeAny,
		LabelsExcludeAny: cp.LabelsExcludeAny,
	}
}

func NewMDMConfigProfilePayloadFromApple(cp *MDMAppleConfigProfile) *MDMConfigProfilePayload {
	var tid *uint
	if cp.TeamID != nil && *cp.TeamID > 0 {
		tid = cp.TeamID
	}
	return &MDMConfigProfilePayload{
		ProfileUUID:        cp.ProfileUUID,
		TeamID:             tid,
		Name:               cp.Name,
		Description:        cp.Description,
		PayloadDisplayName: PayloadDisplayNameFromMobileconfig(cp.Mobileconfig),
		Identifier:         cp.Identifier,
		Platform:           "darwin",
		Checksum:           cp.Checksum,
		CreatedAt:          cp.CreatedAt,
		UploadedAt:         cp.UploadedAt,
		Scope:              string(cp.Scope),
		SelfService:        cp.SelfService,
		Hidden:             cp.Hidden,
		LabelsIncludeAll:   cp.LabelsIncludeAll,
		LabelsIncludeAny:   cp.LabelsIncludeAny,
		LabelsExcludeAny:   cp.LabelsExcludeAny,
	}
}

func NewMDMConfigProfilePayloadFromAppleDDM(decl *MDMAppleDeclaration) *MDMConfigProfilePayload {
	var tid *uint
	if decl.TeamID != nil && *decl.TeamID > 0 {
		tid = decl.TeamID
	}
	payload := &MDMConfigProfilePayload{
		ProfileUUID:      decl.DeclarationUUID,
		TeamID:           tid,
		Name:             decl.Name,
		Description:      decl.Description,
		Identifier:       decl.Identifier,
		Platform:         "darwin",
		Checksum:         []byte(decl.Token),
		Hidden:           decl.Hidden,
		CreatedAt:        decl.CreatedAt,
		UploadedAt:       decl.UploadedAt,
		LabelsIncludeAll: decl.LabelsIncludeAll,
		LabelsIncludeAny: decl.LabelsIncludeAny,
		LabelsExcludeAny: decl.LabelsExcludeAny,
	}
	if decl.Activation != nil {
		payload.Activation = decl.Activation.RawJSON
	}
	return payload
}

func NewMDMConfigProfilePayloadFromAndroid(cp *MDMAndroidConfigProfile) *MDMConfigProfilePayload {
	var tid *uint
	if cp.TeamID != nil && *cp.TeamID > 0 {
		tid = cp.TeamID
	}
	return &MDMConfigProfilePayload{
		ProfileUUID:      cp.ProfileUUID,
		TeamID:           tid,
		Name:             cp.Name,
		Description:      cp.Description,
		Platform:         "android",
		Hidden:           cp.Hidden,
		CreatedAt:        cp.CreatedAt,
		UploadedAt:       cp.UploadedAt,
		LabelsIncludeAll: cp.LabelsIncludeAll,
		LabelsIncludeAny: cp.LabelsIncludeAny,
		LabelsExcludeAny: cp.LabelsExcludeAny,
	}
}

// MDMProfileSpec represents the spec used to define configuration
// profiles via yaml files.
type MDMProfileSpec struct {
	Path  string `json:"path,omitempty"`
	Paths string `json:"paths,omitempty"`

	// Name overrides the name derived from the file (PayloadDisplayName or
	// file name). Only valid for a single file, so not with a multi-file glob.
	Name string `json:"name,omitempty"`
	// Description is free text shown next to the profile name.
	Description string `json:"description,omitempty"`

	// Activation is a path to a custom activation JSON file, only valid
	// alongside an Apple declaration.
	Activation string `json:"activation,omitempty"`

	// SelfService is only valid for .mobileconfig profiles.
	SelfService bool `json:"self_service,omitempty"`
	Hidden      bool `json:"hidden,omitempty"`

	// Deprecated: the Labels field is now deprecated, it is superseded by
	// LabelsIncludeAll, so any value set via this field will be transferred to
	// LabelsIncludeAll.
	Labels []string `json:"labels,omitempty"`

	// LabelsIncludeAll is a list of label names that the host must be a member
	// of in order to receive the profile. It must be a member of all listed
	// labels.
	LabelsIncludeAll []string `json:"labels_include_all,omitempty"`
	// LabelsIncludeAny is a list of label names that the host must be a member
	// of in order to receive the profile. It may be a member of
	// any listed labels.
	LabelsIncludeAny []string `json:"labels_include_any,omitempty"`
	// LabelsExcludeAll is a list of label names that the host must not be a
	// member of in order to receive the profile. It must not be a member of any
	// of the listed labels.
	LabelsExcludeAny []string `json:"labels_exclude_any,omitempty"`
}

// Implement the SupportsFileInclude interface so that MDMProfileSpec
// can support globs in GitOps.

// GetBaseItem converts MDMProfileSpec's string Path/Paths to a BaseItem.
// Nil pointers are returned for empty strings.
func (p *MDMProfileSpec) GetBaseItem() BaseItem {
	var b BaseItem
	if p.Path != "" {
		path := p.Path
		b.Path = &path
	}
	if p.Paths != "" {
		paths := p.Paths
		b.Paths = &paths
	}
	return b
}

// SetBaseItem updates MDMProfileSpec's Path/Paths from a BaseItem.
// Nil pointers become empty strings.
func (p *MDMProfileSpec) SetBaseItem(v BaseItem) {
	if v.Path != nil {
		p.Path = *v.Path
	} else {
		p.Path = ""
	}
	if v.Paths != nil {
		p.Paths = *v.Paths
	} else {
		p.Paths = ""
	}
}

// UnmarshalJSON implements the json.Unmarshaler interface to add backwards
// compatibility to previous ways to define profile specs.
func (p *MDMProfileSpec) UnmarshalJSON(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if lookAhead := bytes.TrimSpace(data); len(lookAhead) > 0 && lookAhead[0] == '"' {
		var backwardsCompat string
		if err := json.Unmarshal(data, &backwardsCompat); err != nil {
			return fmt.Errorf("unmarshal profile spec. Error using old format: %w", err)
		}
		// replace the whole spec, as below: decoding into a reused slice
		// element would otherwise keep its name, description and labels
		*p = MDMProfileSpec{Path: backwardsCompat}
		return nil
	}

	// use an alias type to avoid recursively calling this function forever.
	type Alias MDMProfileSpec
	var aliasData Alias
	if err := json.Unmarshal(data, &aliasData); err != nil {
		return fmt.Errorf("unmarshal profile spec. Error using new format: %w", err)
	}
	// NOTE: we always want the newly unmarshaled profile spec to completely replace the old one
	// (rather than merging the new data into the old one).
	*p = MDMProfileSpec(aliasData)
	return nil
}

func (p *MDMProfileSpec) Clone() (Cloner, error) {
	return p.Copy(), nil
}

func (p *MDMProfileSpec) Copy() *MDMProfileSpec {
	if p == nil {
		return nil
	}

	clone := *p

	if len(p.Labels) > 0 {
		clone.Labels = make([]string, len(p.Labels))
		copy(clone.Labels, p.Labels)
	}
	if len(p.LabelsIncludeAll) > 0 {
		clone.LabelsIncludeAll = make([]string, len(p.LabelsIncludeAll))
		copy(clone.LabelsIncludeAll, p.LabelsIncludeAll)
	}
	if len(p.LabelsIncludeAny) > 0 {
		clone.LabelsIncludeAny = make([]string, len(p.LabelsIncludeAny))
		copy(clone.LabelsIncludeAny, p.LabelsIncludeAny)
	}
	if len(p.LabelsExcludeAny) > 0 {
		clone.LabelsExcludeAny = make([]string, len(p.LabelsExcludeAny))
		copy(clone.LabelsExcludeAny, p.LabelsExcludeAny)
	}

	return &clone
}

type MDMLabelsMode string

const (
	LabelsIncludeAll MDMLabelsMode = "labels_include_all"
	LabelsIncludeAny MDMLabelsMode = "labels_include_any"
	LabelsExcludeAny MDMLabelsMode = "labels_exclude_any"
)

type MDMAssetName string

const (
	// MDMAssetCACert is the name of the root CA certificate used by MDM, for
	// Apple this is the SCEP certificate, for Windows the WSTEP certificate
	MDMAssetCACert MDMAssetName = "ca_cert"
	// MDMAssetCAKey is the name of the root CA private key used by MDM, for
	// Apple this is the SCEP key, for Windows the WSTEP key
	MDMAssetCAKey MDMAssetName = "ca_key"
	// MDMAssetAPNSKey is the name of the APNs (Apple Push Notifications
	// service) private key used by MDM
	MDMAssetAPNSKey MDMAssetName = "apns_key"
	// MDMAssetAPNSCert is the name of the APNs (Apple Push Notifications
	// service) private key used by MDM
	MDMAssetAPNSCert MDMAssetName = "apns_cert"
	// MDMAssetABMKey is the name of the AB (Apple Business)
	// private key used to decrypt MDMAssetABMToken
	MDMAssetABMKey MDMAssetName = "abm_key"
	// MDMAssetABMCert is the name of the AB (Apple Business)
	// private key used to encrypt MDMAssetABMToken
	MDMAssetABMCert MDMAssetName = "abm_cert"
	// MDMAssetABMTokenDeprecated is an encrypted JSON file that contains a token
	// that can be used for the authentication process with the ABM API.
	//
	// Deprecated: ABM tokens are now stored in the abm_tokens table, they are
	// not in mdm_config_assets anymore.
	MDMAssetABMTokenDeprecated MDMAssetName = "abm_token"
	// MDMAssetSCEPChallenge defines the shared secret used to issue SCEP
	// certificatges to Apple devices.
	MDMAssetSCEPChallenge MDMAssetName = "scep_challenge"
	// MDMAssetVPPTokenDeprecated is the name of the token used by MDM to
	// authenticate to Apple's VPP service.
	//
	// Deprecated: VPP tokens are now stored in the vpp_tokens table, they are
	// not in mdm_config_assets anymore.
	MDMAssetVPPTokenDeprecated MDMAssetName = "vpp_token"
	// MDMAssetNDESPassword is the password used to retrieve SCEP challenge from
	// NDES SCEP server. It is used by Fleet's SCEP proxy.
	MDMAssetNDESPassword MDMAssetName = "ndes_password"
	// MDMAssetAndroidPubSubToken is the token used to authenticate the Android PubSub messages coming from Google.
	MDMAssetAndroidPubSubToken MDMAssetName = "android_pubsub_token" // nolint:gosec // Ignore G101: Potential hardcoded credentials
	// MDMAssetAndroidFleetServerSecret is the bearer token for Android requests sent to the fleetdm.com Android management proxy.
	MDMAssetAndroidFleetServerSecret MDMAssetName = "android_fleet_server_secret" // nolint:gosec // Ignore G101: Potential hardcoded credentials
	// MDMAssetHostIdentityCACert is the name of the root CA certificate used for host identity
	MDMAssetHostIdentityCACert MDMAssetName = "host_identity_ca_cert"
	// MDMAssetHostIdentityCAKey is the name of the root CA private key used for host identity
	MDMAssetHostIdentityCAKey MDMAssetName = "host_identity_ca_key"
	// MDMAssetConditionalAccessCACert is the name of the root CA certificate used for conditional access SCEP
	MDMAssetConditionalAccessCACert MDMAssetName = "conditional_access_ca_cert"
	// MDMAssetConditionalAccessCAKey is the name of the root CA private key used for conditional access SCEP
	MDMAssetConditionalAccessCAKey MDMAssetName = "conditional_access_ca_key"
	// MDMAssetConditionalAccessIDPCert is the certificate Fleet uses to sign SAML assertions as an IdP for conditional access
	MDMAssetConditionalAccessIDPCert MDMAssetName = "conditional_access_idp_cert"
	// MDMAssetConditionalAccessIDPKey is the private key Fleet uses to sign SAML assertions as an IdP for conditional access
	MDMAssetConditionalAccessIDPKey MDMAssetName = "conditional_access_idp_key"

	// MDMAssetVPPProxyBearerToken is the bearer token Fleet uses to communicate with the fleetdm.com VPP metadata proxy
	MDMAssetVPPProxyBearerToken MDMAssetName = "vpp_proxy_bearer_token" //nolint:gosec // no, this is not a credential
	// MDMAssetProfileGeneratorFleetServerSecret is the bearer token Fleet sends to the fleetdm.com configuration
	// profile generator when it has no unexpired Premium license to send instead.
	MDMAssetProfileGeneratorFleetServerSecret MDMAssetName = "profile_generator_fleet_server_secret" //nolint:gosec // no, this is not a credential
	// MDMAssetPSSOSigningKey is the EC P-256 private key Fleet uses to sign Platform SSO responses
	// and publishes via the PSSO JWKS endpoint for the Mac extension to verify.
	MDMAssetPSSOSigningKey MDMAssetName = "psso_signing_key" //nolint:gosec // private key, not a credential string
	// MDMAssetPSSOCACert is the self-signed Platform SSO CA certificate Fleet uses
	// to certify the provisioned unlock-key during key exchange. Its private key is
	// MDMAssetPSSOSigningKey; both are minted once when the feature is first configured.
	MDMAssetPSSOCACert MDMAssetName = "psso_ca_cert"
	// MDMAssetPSSOEncryptionKey is the EC P-256 private key Fleet uses to decrypt
	// the password the Mac extension encrypts "on the wire" (the embedded login
	// assertion). It is published as an ECDH-ES encryption key in the PSSO JWKS so
	// the extension can set it as loginRequestEncryptionPublicKey.
	MDMAssetPSSOEncryptionKey MDMAssetName = "psso_encryption_key" //nolint:gosec // private key, not a credential string
	// MDMAssetAppleAccountProvisioningIdPClientSecret is the OAuth ROPG IdP client
	// secret for the macOS account provisioning / Platform SSO feature. Stored
	// here (encrypted) rather than in the AppConfig JSON so the API never returns it.
	MDMAssetAppleAccountProvisioningIdPClientSecret MDMAssetName = "apple_account_provisioning_idp_client_secret" //nolint:gosec // stored credential, name is not itself a secret
	// MDMAssetAIProviderAPIKey is the API key for the customer's own AI provider, stored here (encrypted) rather than in
	// the AppConfig JSON so the API never returns it.
	MDMAssetAIProviderAPIKey MDMAssetName = "ai_provider_api_key" //nolint:gosec // stored credential, name is not itself a secret
	// MDMAssetGoogleConditionalAccessServiceAccountKey is the customer's Google
	// service account key JSON, delegated for the cloud-identity.devices scope.
	MDMAssetGoogleConditionalAccessServiceAccountKey MDMAssetName = "google_conditional_access_service_account_key" //nolint:gosec // stored credential, name is not itself a secret
)

type MDMConfigAsset struct {
	Name        MDMAssetName `db:"name"`
	Value       []byte       `db:"value"`
	MD5Checksum string       `db:"md5_checksum"`
}

func (m MDMConfigAsset) Clone() (Cloner, error) {
	return m.Copy(), nil
}

func (m MDMConfigAsset) Copy() MDMConfigAsset {
	var clone MDMConfigAsset

	clone.Name = m.Name
	clone.MD5Checksum = m.MD5Checksum

	if len(m.Value) > 0 {
		clone.Value = make([]byte, len(m.Value))
		copy(clone.Value, m.Value)
	}

	return clone
}

// ClassicMDMPlatform returns "darwin" or "windows" as MDM platforms derived
// from a host's platform (a raw hosts.platform value, or the collapsed one
// returned by Host.FleetPlatform), or "" for platforms that don't take part in
// the classic MDM command pipeline.
//
// Note that "darwin" as MDM platform means Apple (we keep it as "darwin"
// to keep backwards compatibility throughout the app).
//
// Android is deliberately not part of this list: Android hosts don't take part
// in the classic MDM command pipeline (raw XML/plist commands, the
// nano_commands and mdm_windows_commands listings, the mdmlifecycle hooks and
// the host_mdm turn-off/reset paths MDMTurnOff and MDMResetEnrollment). Android
// has its own commands table and its own unenroll path. To check whether Fleet
// can turn MDM on for a platform at all, use MDMTurnedOnSupported instead.
func ClassicMDMPlatform(hostPlatform string) string {
	switch hostPlatform {
	case "darwin", "ios", "ipados", "tvos":
		return "darwin"
	case "windows":
		return "windows"
	}
	return ""
}

// ClassicMDMSupported returns whether the given host platform takes part in the
// classic MDM command pipeline. It returns false for Android, see
// ClassicMDMPlatform for details.
func ClassicMDMSupported(hostPlatform string) bool {
	return ClassicMDMPlatform(hostPlatform) != ""
}

// MDMTurnedOnSupported returns whether Fleet supports any form of MDM
// enrollment for the given host platform, Android included. Use this for the
// checks that only care about MDM being turned on for the host, such as the
// "Can't <action> the host because it doesn't have MDM turned on." pre-checks.
func MDMTurnedOnSupported(hostPlatform string) bool {
	return ClassicMDMSupported(hostPlatform) || IsAndroidPlatform(hostPlatform)
}

// FilterMacOSOnlyProfilesFromIOSIPadOS will filter out profiles that are only for macOS devices
// if the profile target's platform is one of the MDM-only Apple platforms (ios/ipados/tvos).
func FilterMacOSOnlyProfilesFromIOSIPadOS(profiles []*MDMAppleProfilePayload) []*MDMAppleProfilePayload {
	i := 0
	for _, profilePayload := range profiles {
		if IsAppleMDMOnlyPlatform(profilePayload.HostPlatform) &&
			(profilePayload.ProfileName == mdm_types.FleetdConfigProfileName ||
				profilePayload.ProfileName == mdm_types.FleetFileVaultProfileName) {
			continue
		}
		profiles[i] = profilePayload
		i++
	}
	return profiles[:i]
}

// FilterOutUserScopedProfiles returns a slice with only system-scoped profiles.
func FilterOutUserScopedProfiles(profiles []*MDMAppleProfilePayload) []*MDMAppleProfilePayload {
	var filtered []*MDMAppleProfilePayload
	for _, p := range profiles {
		if p.Scope != "User" {
			filtered = append(filtered, p)
		}
	}
	return filtered
}

// RefetchBaseCommandUUIDPrefix and below command prefixes are the prefixes used for MDM commands used to refetch information from iOS/iPadOS devices.
const (
	RefetchBaseCommandUUIDPrefix   = "REFETCH-"
	RefetchDeviceCommandUUIDPrefix = RefetchBaseCommandUUIDPrefix + "DEVICE-"
	RefetchAppsCommandUUIDPrefix   = RefetchBaseCommandUUIDPrefix + "APPS-"
	RefetchCertsCommandUUIDPrefix  = RefetchBaseCommandUUIDPrefix + "CERTS-"
)

// DeviceNameCommandUUIDPrefix is the prefix used for the MDM command that renames a device.
const DeviceNameCommandUUIDPrefix = "DEVNAME-"

func RefetchAppsCommandUUID() string {
	return RefetchAppsCommandUUIDPrefix + uuid.NewString()
}

// VerifySoftwareInstallVPPPrefix is the prefix used for MDM commands used to verify VPP app installs.
const VerifySoftwareInstallVPPPrefix = "VERIFY-VPP-INSTALLS-"

// VerifySoftwareInstallCommandUUID returns a UUID for a MDM command used to verify VPP app installs.
func VerifySoftwareInstallCommandUUID() string {
	return VerifySoftwareInstallVPPPrefix + uuid.NewString()
}

// AppleMDMCommandRetentionClass identifies a set of Fleet-generated commands
// eligible for cleanup. An empty UUIDPrefix matches any command of RequestType.
type AppleMDMCommandRetentionClass struct {
	RequestType string
	UUIDPrefix  string
}

// AppleMDMShortRetentionClasses are the recurring commands the cleanup deletes
// after the short retention window. The UUID prefixes separate Fleet's own
// inventory chatter from customer-run commands of the same request type, which
// fall under the standard window instead.
var AppleMDMShortRetentionClasses = []AppleMDMCommandRetentionClass{
	{RequestType: "DeviceInformation", UUIDPrefix: RefetchDeviceCommandUUIDPrefix},
	{RequestType: "InstalledApplicationList", UUIDPrefix: RefetchAppsCommandUUIDPrefix},
	{RequestType: "CertificateList", UUIDPrefix: RefetchCertsCommandUUIDPrefix},
	{RequestType: "Settings", UUIDPrefix: DeviceNameCommandUUIDPrefix},
	{RequestType: "InstalledApplicationList", UUIDPrefix: VerifySoftwareInstallVPPPrefix},
	{RequestType: "DeclarativeManagement"},
}

// AppleMDMStandardRetentionRequestTypes are the request types the cleanup
// deletes after the standard retention window. Any type not listed here or in
// the short classes is retained indefinitely, so a new feature's commands are
// kept until someone reviews them for deletion.
var AppleMDMStandardRetentionRequestTypes = []string{
	"InstallProfile", "RemoveProfile", "InstallApplication",
	"InstallEnterpriseApplication", "DeviceConfigured", "DeviceInformation",
	"InstalledApplicationList", "CertificateList", "ProfileList", "SecurityInfo",
	DeviceLocationCmdName, SetRecoveryLockCmdName, VerifyRecoveryLockCmdName, SetAutoAdminPasswordCmdName,
	"UserList", RotateFileVaultKeyCmdName,
}

// AppleMDMInactivePurgeDenylist lists request types whose deactivated queue rows
// are still read back afterwards (lock/wipe/lost-mode status), so the inactive
// purge must skip them even at active = 0.
var AppleMDMInactivePurgeDenylist = []string{
	"DeviceLock", "EraseDevice", EnableLostModeCmdName, DisableLostModeCmdName, AccountConfigurationCmdName,
}

// VPPTokenRaw is the representation of the decoded JSON object that is downloaded from ABM.
type VPPTokenRaw struct {
	OrgName string `json:"orgName"`
	Token   string `json:"token"`
	ExpDate string `json:"expDate"`
}

// VPPTokenData is the VPP data we store in the DB.
type VPPTokenData struct {
	// Location comes from an Apple API:
	// https://developer.apple.com/documentation/devicemanagement/client_config. It is the name of
	// the organization unit (formerly "location") in Apple Business that is associated with this
	// VPP token.
	Location string `json:"location"`

	// Token is the token that is downloaded from ABM. It is a base64 encoded JSON object with the
	// structure of `VPPTokenRaw`.
	Token string `json:"token"`

	// CountryCode is the lowercase ISO 3166-1 alpha-2 country code of the
	// Apple Business Manager account that owns this token (e.g. "us", "de").
	// It comes from the same /client/config endpoint as Location. May be
	// empty if the country lookup failed; the caller will lazy-backfill.
	CountryCode string `json:"country_code"`
}

const VPPTimeFormat = "2006-01-02T15:04:05Z0700"

// VPPTokenDB represents a VPP token record in the DB
type VPPTokenDB struct {
	ID        uint      `db:"id" json:"id"`
	OrgName   string    `db:"organization_name" json:"org_name"`
	Location  string    `db:"location" json:"location"`
	RenewDate time.Time `db:"renew_at" json:"renew_date"`
	// Token is the token dowloaded from ABM. It is the base64 encoded
	// JSON object with the structure of `VPPTokenRaw`
	Token string `db:"token" json:"-"`
	// CountryCode is the lowercase ISO 3166-1 alpha-2 country code of the
	// Apple Business Manager account that owns this token (e.g. "us", "de").
	// Populated from Apple's /client/config endpoint when the token is
	// uploaded; may be empty for tokens uploaded before this field was added,
	// in which case it is lazily backfilled.
	CountryCode string      `db:"country_code" json:"country_code"`
	Teams       []TeamTuple `json:"fleets"`
	CreatedAt   *time.Time  `db:"created_at" json:"created_at"`
}

// AvailableToTeam reports whether the token is assigned to teamID, directly or
// through "All fleets". teamID 0 is "No fleet".
func (t *VPPTokenDB) AvailableToTeam(teamID uint) bool {
	if t.Teams != nil && len(t.Teams) == 0 {
		return true
	}
	return slices.ContainsFunc(t.Teams, func(tt TeamTuple) bool { return tt.ID == teamID })
}

type TeamTuple struct {
	ID   uint   `json:"fleet_id"`
	Name string `json:"name"`
}

type NullTeamType string

const (
	// VPP token is inactive, only valid option if teamID is set.
	NullTeamNone NullTeamType = "none"
	// VPP token is available for all teams.
	NullTeamAllTeams NullTeamType = "allteams"
	// VPP token is available only for "No team" team.
	NullTeamNoTeam NullTeamType = "noteam"
)

type AppleDevice int

const (
	MacOS AppleDevice = iota
	IOS
	IPadOS
	TvOS
)

type InstallableDevicePlatform string

const (
	MacOSPlatform   InstallableDevicePlatform = "darwin"
	IOSPlatform     InstallableDevicePlatform = "ios"
	IPadOSPlatform  InstallableDevicePlatform = "ipados"
	TVOSPlatform    InstallableDevicePlatform = "tvos"
	AndroidPlatform InstallableDevicePlatform = "android"
	WindowsPlatform InstallableDevicePlatform = "windows"
)

var AppStoreAppsPlatforms = []InstallableDevicePlatform{IOSPlatform, IPadOSPlatform, TVOSPlatform, MacOSPlatform, AndroidPlatform, WindowsPlatform}

var ApplePlatforms = []InstallableDevicePlatform{IOSPlatform, IPadOSPlatform, TVOSPlatform, MacOSPlatform}

// AppleSoftwareSourceForPlatform returns the software.source value Fleet stores
// for apps inventoried from an Apple host, either through osquery (macOS) or an
// MDM InstalledApplicationList command (iOS/iPadOS/tvOS).
func AppleSoftwareSourceForPlatform(hostPlatform string) string {
	switch hostPlatform {
	case string(IOSPlatform):
		return "ios_apps"
	case string(IPadOSPlatform):
		return "ipados_apps"
	case string(TVOSPlatform):
		return "tvos_apps"
	default:
		return "apps"
	}
}

// SupportsAppStoreApps returns whether or not the given platform supports app store apps.
func (p InstallableDevicePlatform) SupportsAppStoreApps() bool {
	return slices.Contains(AppStoreAppsPlatforms, p)
}

// IsApplePlatform returns whether the platform is one of Apple's platforms: macOS, iOS, iPadOS or tvOS.
func (p InstallableDevicePlatform) IsApplePlatform() bool {
	return slices.Contains(ApplePlatforms, p)
}

// DisplayName returns the platform name shown to users, e.g. "iOS".
func (p InstallableDevicePlatform) DisplayName() string {
	if name, ok := hostNameTemplatePlatformDisplayNames[string(p)]; ok {
		return name
	}
	return string(p)
}

// SupportsManagedAppConfiguration reports whether the platform accepts a managed
// app configuration alongside an InstallApplication command. macOS does not.
func (p InstallableDevicePlatform) SupportsManagedAppConfiguration() bool {
	return p == IOSPlatform || p == IPadOSPlatform || p == TVOSPlatform
}

type AppleDevicesToRefetch struct {
	HostID               uint                   `db:"host_id"`
	UUID                 string                 `db:"uuid"`
	Platform             string                 `db:"platform"`
	InstalledFromDEP     bool                   `db:"installed_from_dep"`
	IsPersonalEnrollment bool                   `db:"is_personal_enrollment"`
	CommandsAlreadySent  MDMCommandsAlreadySent `db:"commands_already_sent"`
}

type MDMCommandsAlreadySent []string

func (c *MDMCommandsAlreadySent) Scan(src interface{}) error {
	if src == nil {
		return nil
	}

	raw, ok := src.([]byte)
	if !ok {
		return fmt.Errorf("unexpected type for MDMCommandsAlreadySent: %T", src)
	}
	// Filter out [null] command types which MySQL returns when there are no commands_already_sent.
	// For details, see: https://dev.mysql.com/doc/refman/8.4/en/aggregate-functions.html#function_json-arrayagg
	if string(raw) == "[null]" {
		*c = nil
		return nil
	}

	var commands MDMCommandsAlreadySent
	if err := json.Unmarshal(raw, &commands); err != nil {
		return err
	}
	*c = commands
	return nil
}

type HostMDMCommand struct {
	HostID      uint   `db:"host_id"`
	CommandType string `db:"command_type"`
	// CommandUUID is the queued command this tracking row refers to. Empty on
	// rows written before Fleet recorded it and by flows that have not adopted
	// it (e.g. VPP install verification); those rows keep the pre-UUID
	// semantics everywhere.
	CommandUUID string `db:"command_uuid"`
}

// MDMProfileUUIDFleetVariables represents the Fleet variables used by a
// profile identified by its UUID.
type MDMProfileUUIDFleetVariables struct {
	// ProfileUUID is the UUID of the profile or declaration.
	ProfileUUID string
	// FleetVariables is the (deduplicated) list of Fleet variables used by the
	// profile, without the "FLEET_VAR_" prefix (as returned by
	// FindFleetVariables).
	FleetVariables []FleetVarName
}

// MDMProfileIdentifierFleetVariables represents the Fleet variables used by a
// profile identified by its identifier.
type MDMProfileIdentifierFleetVariables struct {
	// Identifier is the identifier of the profile. Because the profile identifier is not guaranteed
	// to be unique across platforms and types of profiles (e.g. Apple profiles vs declarations vs Windows
	// profiles), it must be prefixed with the same letter used for the UUID prefix of the profile type.
	// E.g. fleet.MDMAppleDeclarationUUIDPrefix.
	Identifier string
	// FleetVariables is the (deduplicated) list of Fleet variables used by the
	// profile, without the "FLEET_VAR_" prefix (as returned by
	// FindFleetVariables).
	FleetVariables []FleetVarName
}

// BatchResendMDMProfileFilters represents the filters to apply to hosts for
// batch-redelivery of an MDM profile.
type BatchResendMDMProfileFilters struct {
	ProfileStatus MDMDeliveryStatus
}

// MDMConfigProfileStatus represents the number of hosts in each status for a
// given configuration profile. See MDMProfilesSummary for more information on
// each status, this struct is the same except for a single profile.
type MDMConfigProfileStatus struct {
	Verified  uint `json:"verified" db:"verified"`
	Verifying uint `json:"verifying" db:"verifying"`
	Pending   uint `json:"pending" db:"pending"`
	Failed    uint `json:"failed" db:"failed"`
}

type MDMCommandResults interface {
	// Raw returns the raw bytes of the MDM command result XML.
	Raw() []byte
	// UUID returns the UUID of the command that returned these results.
	UUID() string
	// HostUUID returns the UUID of the host that ran the command and returned these results.
	HostUUID() string
}

type MDMCommandResultsHandler func(ctx context.Context, results MDMCommandResults) error

type HostMDMIdentifiers struct {
	ID             uint   `db:"id"`
	UUID           string `db:"uuid"`
	HardwareSerial string `db:"hardware_serial"`
	Hostname       string `db:"hostname"`
	Platform       string `db:"platform"`
	TeamID         *uint  `db:"team_id"`
}

type NanoMDMEnrollmentDetails struct {
	LastMDMEnrollmentTime  *time.Time `db:"authenticate_at"`
	LastMDMSeenTime        *time.Time `db:"last_seen_at"`
	HardwareAttested       bool       `db:"hardware_attested"`
	UnlockToken            *string    `db:"unlock_token"`
	BootstrapTokenEscrowed bool       `db:"bootstrap_token_escrowed"`
	// EnrollmentType is the MDM enrollment channel as reported by nanomdm, e.g.
	// "Device" or "User Enrollment (Device)".
	EnrollmentType string `db:"enrollment_type"`
	// Enabled is false after checkout, when last_seen_at still keeps updating.
	// Liveness-signal callers must ignore LastMDMSeenTime in that case.
	Enabled bool `db:"enabled"`
}

// MDM SSO initiator constants identify which enrollment flow initiated the SSO
// authentication. These values are stored in the SSO session and used in the
// callback to determine the correct behavior.
const (
	// SSOInitiatorOTAEnroll is used for OTA/BYOD enrollment flows (Android,
	// iPhone, iPad) initiated from the /enroll page.
	SSOInitiatorOTAEnroll = "ota_enroll"
	// SSOInitiatorOrbitSetupExperience is used when the Orbit agent opens the SSO
	// browser window during the macOS Setup Assistant, Windows enrollment or Linux enrollment.
	SSOInitiatorOrbitSetupExperience = "setup_experience"
	// SSOInitiatorAccountDrivenEnroll is used for Apple's native account-driven
	// MDM enrollment flow.
	SSOInitiatorAccountDrivenEnroll = "account_driven_enroll"
	// SSOInitiatorAppleMDMSSO is used for automatic MDM Apple enrollment SSO flow.
	SSOInitiatorAppleMDMSSO = "mdm_sso"
	// SSOInitiatorFleetDesktop is used when the Fleet Desktop "My device" page
	// requires the end user to authenticate with the IdP.
	SSOInitiatorFleetDesktop = "fleet_desktop"
)

// maxSSORelayStateLen is the cap the SAML 2.0 HTTP bindings put on RelayState.
const maxSSORelayStateLen = 80

// SSORelayState is a value Fleet asks the IdP to echo back with the SAML
// assertion. It survives a callback whose SSO session can no longer be loaded
type SSORelayState string

// SSORelayStateNone leaves RelayState off the AuthnRequest entirely.
const SSORelayStateNone = SSORelayState("")

// ParseSSORelayState turns the raw RelayState an IdP posted back into the
// initiator Fleet sent, or SSORelayStateNone when it echoed back nothing Fleet
// recognizes.
func ParseSSORelayState(raw string) SSORelayState {
	if len(raw) > maxSSORelayStateLen {
		return SSORelayStateNone
	}
	switch raw {
	case SSOInitiatorOTAEnroll, SSOInitiatorOrbitSetupExperience,
		SSOInitiatorAccountDrivenEnroll, SSOInitiatorAppleMDMSSO, SSOInitiatorFleetDesktop:
		return SSORelayState(raw)
	default:
		return SSORelayStateNone
	}
}

// ssoRelayStateNativePrefix marks the RelayState of a Fleet Desktop flow that
// returns to a native app. The SSO session ID follows it.
const ssoRelayStateNativePrefix = SSOInitiatorFleetDesktop + "_native:"

// NewSSONativeRelayState builds the RelayState for a Fleet Desktop flow that
// returns to a native app. The callback runs in the system browser, which
// never saw the handshake cookie, so RelayState carries the session ID. The
// ID is re-encoded as URL-safe base64 because IdPs don't all echo "+" and "/"
// back intact.
func NewSSONativeRelayState(sessionID string) (SSORelayState, error) {
	raw, err := base64.StdEncoding.Strict().DecodeString(sessionID)
	if err != nil {
		return SSORelayStateNone, fmt.Errorf("decode sso session id: %w", err)
	}
	return SSORelayState(ssoRelayStateNativePrefix + base64.RawURLEncoding.EncodeToString(raw)), nil
}

// ParseSSONativeRelayState returns the SSO session ID carried by a native
// Fleet Desktop RelayState. ok reports whether raw is one at all, even when
// the session ID in it is malformed, so the callback can still answer the app.
func ParseSSONativeRelayState(raw string) (sessionID string, ok bool) {
	if len(raw) > maxSSORelayStateLen {
		return "", false
	}
	encoded, ok := strings.CutPrefix(raw, ssoRelayStateNativePrefix)
	if !ok {
		return "", false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return "", true
	}
	return base64.StdEncoding.EncodeToString(decoded), true
}

// DeviceSSOInitiation is what a device needs to start the Fleet Desktop SSO
// flow: the IdP URL to navigate to, plus the handshake session that ties the
// eventual SAML callback back to this request.
type DeviceSSOInitiation struct {
	// IdPURL is the URL the browser must navigate to in order to authenticate.
	IdPURL string
	// SessionID identifies the SSO handshake session, carried to the SAML
	// callback by the __Host-FLEETSSOSESSIONID cookie. Empty for a native
	// callback flow, which carries it in RelayState instead.
	SessionID string
	// SessionDuration is how long the handshake session and its cookie stay
	// valid; both must use it so neither outlives the other.
	SessionDuration time.Duration
}

// DeviceSSOSession is minted after a successful IdP callback initiated from
// the Fleet Desktop "My device" page, and consumed by the device endpoint SSO
// gate. It is bound to the host whose device token started the flow, so one
// device's session cannot unlock another device's page in the same browser.
type DeviceSSOSession struct {
	HostID uint `json:"host_id"`
	// IdPAccountUUID identifies the mdm_idp_accounts row for the IdP identity
	// that completed the SAML flow.
	IdPAccountUUID string    `json:"idp_account_uuid"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// ValidateMDMProfileSpecs validates the label configuration for each profile spec: exactly one
// include mode may be set, no label may appear in both include and exclude lists, and the legacy
// Labels field is normalised to LabelsIncludeAll. Errors are accumulated into invalid.
func ValidateMDMProfileSpecs(invalid *InvalidArgumentError, prefix string, customSettings []MDMProfileSpec) {
	for i, prof := range customSettings {
		includeCount := 0
		for _, b := range []bool{len(prof.Labels) > 0, len(prof.LabelsIncludeAll) > 0, len(prof.LabelsIncludeAny) > 0} {
			if b {
				includeCount++
			}
		}
		if includeCount > 1 {
			invalid.Append(fmt.Sprintf("%s_settings.configuration_profiles", prefix),
				fmt.Sprintf(`Couldn't edit %s_settings.configuration_profiles. For each profile, only one of "labels_include_all", "labels_include_any" or "labels" can be included.`, prefix))
		}
		includeLabels := slices.Concat(prof.Labels, prof.LabelsIncludeAll, prof.LabelsIncludeAny)
		if overlap := LabelOverlap(includeLabels, prof.LabelsExcludeAny); overlap != "" {
			invalid.Append(fmt.Sprintf("%s_settings.configuration_profiles", prefix),
				fmt.Sprintf(`Couldn't edit %s_settings.configuration_profiles. Label %q cannot appear in both include and exclude lists.`, prefix, overlap))
		}
		if len(prof.Labels) > 0 {
			customSettings[i].LabelsIncludeAll = customSettings[i].Labels
			customSettings[i].Labels = nil
		}
	}
}

// GenerateRandom32ByteEntropyURLSafeToken generates a random 32-byte token
// and base64 encodes it in a URL safe way (without padding).
func GenerateRandom32ByteEntropyURLSafeToken() ([]byte, error) {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, fmt.Errorf("generating 32-byte token: %w", err)
	}
	urlEncodedToken := make([]byte, base64.RawURLEncoding.EncodedLen(len(token)))
	base64.RawURLEncoding.Encode(urlEncodedToken, token[:])
	return urlEncodedToken, nil
}

// MDMProfileMaxDescriptionLen matches the description column on the profile
// tables.
const MDMProfileMaxDescriptionLen = 1023

// ValidateMDMProfileName checks a profile name. It applies to every profile
// type; derived names (PayloadDisplayName, file name) go through it too so the
// limits are the same however the name was set.
func ValidateMDMProfileName(name string) error {
	if strings.TrimSpace(name) == "" {
		return NewInvalidArgumentError("name", "Profile name can't be empty.")
	}
	if utf8.RuneCountInString(name) > MaxProfileNameLength {
		return NewInvalidArgumentError("name", MaxProfileNameLengthErrMsg+".")
	}
	if len(ContainsPrefixVars(name, ServerSecretPrefix)) > 0 {
		return NewInvalidArgumentError("name", "Profile name can't contain FLEET_SECRET variables.")
	}
	if _, reserved := mdm_types.FleetReservedProfileNames()[name]; reserved {
		return NewInvalidArgumentError("name", fmt.Sprintf("Profile name %q is not allowed.", name))
	}
	return nil
}

// ValidateMDMProfileDescription checks an admin-provided profile description.
func ValidateMDMProfileDescription(description string) error {
	if utf8.RuneCountInString(description) > MDMProfileMaxDescriptionLen {
		return NewInvalidArgumentError("description", fmt.Sprintf("Profile description can't be longer than %d characters.", MDMProfileMaxDescriptionLen))
	}
	return nil
}
